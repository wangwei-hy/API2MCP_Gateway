// Tool 草稿设计用例（REQ-0204）：创建、保存、复制与删除草稿。
// 名称唯一性、必填性、引用检查与状态不变式均在应用层强制；写操作在
// UnitOfWork.Within 的同一事务内完成。草稿编辑只写 ToolDraft，不触碰已发布版本。

package design

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// MaxToolNameLength is the MCP Tool name length limit enforced by the official
// Go MCP SDK (validateToolName). Only ASCII letters, digits, '_', '-' and '.'
// are accepted; whitespace and control characters are rejected (FR-0204-3).
const MaxToolNameLength = 128

// cloneNameMaxAttempts bounds the deterministic clone-name search. The first
// candidate is "<name>_copy"; subsequent candidates add a numeric suffix.
const cloneNameMaxAttempts = 100

// DesignUseCase is the approved application interface for Tool draft design
// (module-interfaces-v0.2.md §3.4). Get is a CR-V02-0007 read-only addition so
// the management API can serve GET /tools/{id} from the same use case.
type DesignUseCase interface {
	Create(ctx context.Context, in DraftCreateInput) (*domain.ToolDraft, error)
	Save(ctx context.Context, in DraftSaveInput) error
	Get(ctx context.Context, draftID string) (*domain.ToolDraft, error)
	Clone(ctx context.Context, draftID string) (*domain.ToolDraft, error)
	Delete(ctx context.Context, draftID string) error
}

// UseCase implements DesignUseCase through the repository ports. It owns no
// I/O and never touches adapters directly.
type UseCase struct {
	uow   ports.UnitOfWork
	newID func() (string, error)
	now   func() time.Time
}

// reposIfAvailable returns the transaction-free repository bundle when the
// UnitOfWork exposes one (ports.RepositoryProvider, CR-V02-0007). Read-only
// use cases use it for single row reads; a UnitOfWork that only supports
// Within reports ok=false and the caller maps that to Internal/INTERNAL.
func (u *UseCase) reposIfAvailable() (ports.Repositories, bool) {
	if u == nil || u.uow == nil {
		return ports.Repositories{}, false
	}
	if provider, ok := u.uow.(ports.RepositoryProvider); ok {
		return provider.Repos(), true
	}
	return ports.Repositories{}, false
}

var _ DesignUseCase = (*UseCase)(nil)

// NewUseCase builds a design use case backed by uow. A nil uow is reported as
// Internal/INTERNAL at call time instead of panicking.
func NewUseCase(uow ports.UnitOfWork) *UseCase {
	return &UseCase{
		uow:   uow,
		newID: randomID,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

// Create validates the required fields, enforces per-target-server name
// uniqueness and persists a new ToolDraft in Status=Draft. The whole check and
// write runs inside one UnitOfWork.Within transaction.
func (u *UseCase) Create(ctx context.Context, in DraftCreateInput) (*domain.ToolDraft, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateCreateInput(in); err != nil {
		return nil, err
	}

	id, err := u.generateID()
	if err != nil {
		return nil, internalError("failed to generate a tool draft identifier")
	}

	var created *domain.ToolDraft
	err = u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil {
			return internalError("design use case requires a tool repository")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		exists, err := repos.Tools.ExistsByName(ctx, in.TargetServerID, in.Name)
		if err != nil {
			return err
		}
		if exists {
			return nameConflictError()
		}
		// The target MCP Server must exist (CR-V02-0007): the FK constraint
		// would otherwise surface as an opaque Internal error at write time.
		if repos.Servers == nil {
			return internalError("design use case requires a server repository")
		}
		server, err := repos.Servers.Get(ctx, in.TargetServerID)
		if err != nil {
			return translateNotFound(err, "target MCP server does not exist")
		}
		if server == nil {
			return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "target MCP server does not exist")
		}
		now := u.nowUTC()
		draft := domain.ToolDraft{
			ID:                  id,
			TargetServerID:      in.TargetServerID,
			Name:                in.Name,
			Description:         in.Description,
			SourceOperationID:   in.SourceOperationID,
			SourceSpecVersionID: in.SourceSpecVersionID,
			Status:              domain.ToolStatusDraft,
			InputSchema:         cloneSchema(in.InputSchema),
			CreatedAt:           now,
			UpdatedAt:           now,
		}
		if err := repos.Tools.CreateDraft(ctx, &draft); err != nil {
			return err
		}
		result := draft
		result.InputSchema = cloneSchema(draft.InputSchema)
		created = &result
		return nil
	})
	if err != nil {
		return nil, normalizeError(err)
	}
	if created == nil {
		return nil, internalError("tool draft creation completed without a result")
	}
	return created, nil
}

// Save updates only the editable draft fields. Status is preserved exactly:
// publishing and disabling belong to the publish use case (REQ-0208). The
// loaded draft is read, the name uniqueness check (when name or target server
// changes) and the update share one UnitOfWork.Within transaction. Published
// versions are never touched, so FR-0204-5 isolation holds by construction.
func (u *UseCase) Save(ctx context.Context, in DraftSaveInput) error {
	if err := u.ready(); err != nil {
		return err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateSaveInput(in); err != nil {
		return err
	}

	err := u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil {
			return internalError("design use case requires a tool repository")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		draft, err := repos.Tools.GetDraft(ctx, in.ID)
		if err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if draft == nil {
			return notFoundError()
		}
		updated := *draft
		if in.TargetServerID != "" {
			updated.TargetServerID = in.TargetServerID
		}
		if strings.TrimSpace(updated.TargetServerID) == "" {
			return fieldValidationError(
				"target_server_id",
				"target MCP server is required; a tool draft cannot be saved without one",
			)
		}
		serverChanged := updated.TargetServerID != draft.TargetServerID
		nameChanged := in.Name != draft.Name
		// ExistsByName cannot exclude the draft itself, so the check runs only
		// when the (target_server_id, name) pair actually changes. An unchanged
		// pair is already occupied by this draft only.
		if serverChanged || nameChanged {
			exists, err := repos.Tools.ExistsByName(ctx, updated.TargetServerID, in.Name)
			if err != nil {
				return err
			}
			if exists {
				return nameConflictError()
			}
		}
		updated.Name = in.Name
		updated.Description = in.Description
		updated.UpdatedAt = u.nowUTC()
		if err := repos.Tools.UpdateDraft(ctx, &updated); err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		return nil
	})
	if err != nil {
		return normalizeError(err)
	}
	return nil
}

// Get returns one Tool draft by ID (CR-V02-0007). The read runs outside a
// transaction because it touches a single row and never writes; a missing
// draft becomes NOT_FOUND and repository failures are surfaced unchanged.
func (u *UseCase) Get(ctx context.Context, draftID string) (*domain.ToolDraft, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(draftID) == "" {
		return nil, fieldValidationError("id", "tool draft id is required")
	}
	repos, ok := u.reposIfAvailable()
	if !ok || repos.Tools == nil {
		return nil, internalError("design use case requires a tool repository")
	}
	draft, err := repos.Tools.GetDraft(ctx, draftID)
	if err != nil {
		return nil, translateNotFound(err, "tool draft not found")
	}
	if draft == nil {
		return nil, notFoundError()
	}
	result := *draft
	result.InputSchema = cloneSchema(draft.InputSchema)
	return &result, nil
}

// Clone copies a draft's editable content into a new draft with a new ID and
// Status reset to Draft. Because a draft cannot share its name with itself on
// the same target server, Clone generates the next free deterministic name
// ("<name>_copy", "<name>_copy2", ...) and checks every candidate with
// ExistsByName inside the same transaction as CreateDraft. Exhausting the
// bounded candidate list returns NAME_CONFLICT. The source draft and any
// published versions are never modified.
func (u *UseCase) Clone(ctx context.Context, draftID string) (*domain.ToolDraft, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(draftID) == "" {
		return nil, fieldValidationError("id", "tool draft id is required")
	}

	id, err := u.generateID()
	if err != nil {
		return nil, internalError("failed to generate a tool draft identifier")
	}

	var cloned *domain.ToolDraft
	err = u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil {
			return internalError("design use case requires a tool repository")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		source, err := repos.Tools.GetDraft(ctx, draftID)
		if err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if source == nil {
			return notFoundError()
		}
		name, err := u.nextCloneName(ctx, repos, source.TargetServerID, source.Name)
		if err != nil {
			return err
		}
		now := u.nowUTC()
		draft := domain.ToolDraft{
			ID:                  id,
			TargetServerID:      source.TargetServerID,
			Name:                name,
			Description:         source.Description,
			SourceOperationID:   source.SourceOperationID,
			SourceSpecVersionID: source.SourceSpecVersionID,
			Status:              domain.ToolStatusDraft,
			InputSchema:         cloneSchema(source.InputSchema),
			CreatedAt:           now,
			UpdatedAt:           now,
		}
		if err := repos.Tools.CreateDraft(ctx, &draft); err != nil {
			return err
		}
		result := draft
		result.InputSchema = cloneSchema(draft.InputSchema)
		cloned = &result
		return nil
	})
	if err != nil {
		return nil, normalizeError(err)
	}
	if cloned == nil {
		return nil, internalError("tool draft clone completed without a result")
	}
	return cloned, nil
}

// Delete enforces reference checks in the application layer before deleting
// only the draft record. Any MCP Server association (reported by
// Tools.References) or existing published version (LatestPublished) rejects the
// deletion with REFERENCE_IN_USE and an actionable reference list; UI
// confirmation is presentation-only and cannot bypass this rule. The reference
// checks and DeleteDraft share one UnitOfWork.Within transaction, and no
// published version is ever deleted or modified.
func (u *UseCase) Delete(ctx context.Context, draftID string) error {
	if err := u.ready(); err != nil {
		return err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(draftID) == "" {
		return fieldValidationError("id", "tool draft id is required")
	}

	err := u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil {
			return internalError("design use case requires a tool repository")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		references, err := repos.Tools.References(ctx, draftID)
		if err != nil {
			return err
		}
		refs := append([]ports.Reference(nil), references...)

		latest, err := repos.Tools.LatestPublished(ctx, draftID)
		if err != nil {
			if domain.HasCode(err, domain.CodeNotFound) {
				latest = nil
			} else {
				return err
			}
		}
		if latest != nil {
			refs = append(refs, ports.Reference{
				Kind: "published_tool_version",
				ID:   latest.ID,
				Name: fmt.Sprintf("v%d", latest.Version),
			})
		}
		if len(refs) > 0 {
			return referenceInUseError(refs)
		}
		if err := repos.Tools.DeleteDraft(ctx, draftID); err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		return nil
	})
	if err != nil {
		return normalizeError(err)
	}
	return nil
}

func (u *UseCase) nextCloneName(ctx context.Context, repos ports.Repositories, serverID, base string) (string, error) {
	if !validToolName(base) {
		return "", internalError("stored tool draft has an invalid name")
	}
	for attempt := 1; attempt <= cloneNameMaxAttempts; attempt++ {
		suffix := "_copy"
		if attempt > 1 {
			suffix = fmt.Sprintf("_copy%d", attempt)
		}
		prefix := base
		if maxPrefix := MaxToolNameLength - len(suffix); len(prefix) > maxPrefix {
			prefix = prefix[:maxPrefix]
		}
		candidate := prefix + suffix
		exists, err := repos.Tools.ExistsByName(ctx, serverID, candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", nameConflictError()
}

func (u *UseCase) ready() error {
	if u == nil {
		return internalError("design use case is not initialized")
	}
	if u.uow == nil {
		return internalError("design use case is missing a unit of work")
	}
	return nil
}

func (u *UseCase) generateID() (string, error) {
	generator := u.newID
	if generator == nil {
		generator = randomID
	}
	id, err := generator()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(id) == "" {
		return "", errors.New("generated identifier is empty")
	}
	return id, nil
}

func (u *UseCase) nowUTC() time.Time {
	if u.now == nil {
		return time.Now().UTC()
	}
	return u.now()
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func validateCreateInput(in DraftCreateInput) error {
	var details []domain.FieldDetail
	if strings.TrimSpace(in.TargetServerID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "target_server_id",
			Reason: "target MCP server is required; a tool draft cannot be saved without one",
		})
	}
	details = append(details, validateToolNameDetails(in.Name)...)
	if strings.TrimSpace(in.SourceOperationID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "source_operation_id",
			Reason: "source operation id is required",
		})
	}
	if strings.TrimSpace(in.SourceSpecVersionID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "source_spec_version_id",
			Reason: "source spec version id is required",
		})
	}
	if len(details) > 0 {
		return validationError(details)
	}
	return nil
}

func validateSaveInput(in DraftSaveInput) error {
	var details []domain.FieldDetail
	if strings.TrimSpace(in.ID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "id",
			Reason: "tool draft id is required",
		})
	}
	if in.TargetServerID != "" && strings.TrimSpace(in.TargetServerID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "target_server_id",
			Reason: "target MCP server must not be blank; omit it to keep the current server",
		})
	}
	details = append(details, validateToolNameDetails(in.Name)...)
	if len(details) > 0 {
		return validationError(details)
	}
	return nil
}

func validateToolNameDetails(name string) []domain.FieldDetail {
	if name == "" {
		return []domain.FieldDetail{{
			Field:  "name",
			Reason: "tool name is required",
		}}
	}
	if len(name) > MaxToolNameLength {
		return []domain.FieldDetail{{
			Field:  "name",
			Reason: fmt.Sprintf("tool name must be at most %d characters", MaxToolNameLength),
		}}
	}
	if !validToolName(name) {
		return []domain.FieldDetail{{
			Field:  "name",
			Reason: "tool name must contain only ASCII letters, digits, '_', '-' and '.' without whitespace or control characters",
		}}
	}
	return nil
}

func validToolName(name string) bool {
	if name == "" || len(name) > MaxToolNameLength {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.':
		default:
			return false
		}
	}
	return true
}

func validationError(details []domain.FieldDetail) *domain.GatewayError {
	message := "tool draft input is invalid"
	if len(details) == 1 {
		message = details[0].Reason
	}
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  message,
		Details:  details,
	}
}

func fieldValidationError(field, reason string) *domain.GatewayError {
	return validationError([]domain.FieldDetail{{Field: field, Reason: reason}})
}

func nameConflictError() *domain.GatewayError {
	reason := "a tool with this name already exists on the target MCP server"
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeNameConflict,
		Message:  reason,
		Details:  []domain.FieldDetail{{Field: "name", Reason: reason}},
	}
}

func referenceInUseError(references []ports.Reference) *domain.GatewayError {
	labels := make([]string, 0, len(references))
	details := make([]domain.FieldDetail, 0, len(references))
	for _, ref := range references {
		label := describeReference(ref)
		labels = append(labels, label)
		details = append(details, domain.FieldDetail{
			Field:  "references",
			Reason: label,
		})
	}
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeReferenceInUse,
		Message:  "tool draft is referenced by other resources and cannot be deleted: " + strings.Join(labels, "; "),
		Details:  details,
	}
}

func describeReference(ref ports.Reference) string {
	kind := ref.Kind
	if kind == "" {
		kind = "resource"
	}
	switch {
	case ref.Name != "" && ref.ID != "":
		return fmt.Sprintf("%s %q (id %s)", kind, ref.Name, ref.ID)
	case ref.Name != "":
		return fmt.Sprintf("%s %q", kind, ref.Name)
	case ref.ID != "":
		return fmt.Sprintf("%s %s", kind, ref.ID)
	default:
		return kind
	}
}

func notFoundError() *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "tool draft not found")
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

// translateNotFound replaces a repository NOT_FOUND with an actionable
// draft-specific message while preserving every other error unchanged.
func translateNotFound(err error, message string) error {
	if err == nil {
		return nil
	}
	if domain.HasCode(err, domain.CodeNotFound) {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, message)
	}
	return err
}

// normalizeError preserves context cancellation/deadline errors and outward
// GatewayErrors, and maps any unexpected repository error to a generic
// Internal/INTERNAL message without leaking internal details.
func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) {
		return err
	}
	return internalError("tool draft operation failed")
}

func cloneSchema(schema domain.JSONSchemaObject) domain.JSONSchemaObject {
	if schema == nil {
		return nil
	}
	return domain.JSONSchemaObject(cloneStringAnyMap(map[string]any(schema)))
}

func cloneStringAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneStringAnyMap(typed)
	case domain.JSONSchemaObject:
		return domain.JSONSchemaObject(cloneStringAnyMap(map[string]any(typed)))
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneAny(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for i, item := range typed {
			out[i] = cloneStringAnyMap(item)
		}
		return out
	default:
		return v
	}
}
