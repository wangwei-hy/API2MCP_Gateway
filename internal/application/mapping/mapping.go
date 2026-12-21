// 参数映射与输出映射用例（REQ-0205/REQ-0206）：只写草稿态映射，
// 校验语义在应用层完成，持久化经 UnitOfWork.Within 的事务内整组替换。
// 本文件不访问 controller/adapter、不解析凭证值、不影响已发布版本。

// Package mapping implements the parameter and output mapping use cases
// (REQ-0205/REQ-0206, module-interfaces-v0.2.md §3.4). It depends only on the
// standard library, internal/domain and internal/application/ports.
//
// SaveParams and SaveOutput verify that the target Tool draft exists and is
// still in Status=Draft, apply the application-level mapping invariants
// (supported locations/field paths, unique Tool parameter names, unique Path
// variable bindings, CredentialRefID format, sensitive-name policy, sensitive
// output default-hidden policy and unsupported-expression rejection), and then
// replace the full mapping set inside one UnitOfWork.Within transaction. The
// repository ports only persist; all business decisions stay here.
package mapping

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Bounds for output mapping field paths (NFR-0206-1). They bound the work done
// while validating a path and reject pathological payloads early.
const (
	maxOutputPathLength = 512
	maxOutputPathDepth  = 32
)

// MappingUseCase is the approved application interface for parameter and output
// mapping (module-interfaces-v0.2.md §3.4). ListParams/ListOutput are
// CR-V02-0007 read-only additions so the management API can serve
// GET /tools/{id}/mappings from the same use case.
type MappingUseCase interface {
	SaveParams(ctx context.Context, draftID string, ms []domain.ParameterMapping) error
	SaveOutput(ctx context.Context, draftID string, ms []domain.OutputMapping) error
	ListParams(ctx context.Context, draftID string) ([]domain.ParameterMapping, error)
	ListOutput(ctx context.Context, draftID string) ([]domain.OutputMapping, error)
}

// UseCase implements MappingUseCase through the UnitOfWork port. It owns no
// I/O and never imports adapter, transport or persistence packages directly.
type UseCase struct {
	uow   ports.UnitOfWork
	opLog ports.OperationEventSink
}

// Option customizes a mapping UseCase.
type Option func(*UseCase)

// WithOperationLog injects the v0.2 management operation log sink
// (log-fields-v0.2.md §5, FR-0206-4, CR-V02-0011). A nil sink disables the
// log; a write failure degrades and never fails the mapping operation.
func WithOperationLog(sink ports.OperationEventSink) Option {
	return func(u *UseCase) {
		u.opLog = sink
	}
}

var _ MappingUseCase = (*UseCase)(nil)

// NewUseCase builds a mapping use case backed by uow. A nil uow is reported as
// Internal/INTERNAL at call time instead of panicking.
func NewUseCase(uow ports.UnitOfWork, opts ...Option) *UseCase {
	u := &UseCase{uow: uow}
	for _, opt := range opts {
		if opt != nil {
			opt(u)
		}
	}
	return u
}

// SaveParams validates the full parameter mapping set and replaces the mapping
// rows of one Draft Tool inside a single UnitOfWork.Within transaction. The
// draft must exist and remain in Status=Draft; Published and Disabled drafts
// are rejected with RESOURCE_IMMUTABLE. Published versions are never touched,
// so draft edits stay isolated from published snapshots (FR-0205-7).
func (u *UseCase) SaveParams(ctx context.Context, draftID string, ms []domain.ParameterMapping) error {
	if err := u.ready(); err != nil {
		return err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(draftID) == "" {
		return fieldError(domain.CodeInvalidArguments, "id", "tool draft id is required")
	}
	if err := validateParameterMappings(ms); err != nil {
		return err
	}
	stored := cloneParameterMappings(ms)

	err := u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil || repos.ParameterMappings == nil {
			return internalError("mapping use case requires tool and parameter mapping repositories")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		draft, err := repos.Tools.GetDraft(ctx, draftID)
		if err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if draft == nil {
			return notFoundError()
		}
		if draft.Status != domain.ToolStatusDraft {
			return draftNotEditableError(draft.Status)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return repos.ParameterMappings.Replace(ctx, draftID, stored)
	})
	if err != nil {
		return normalizeError(err)
	}
	return nil
}

// SaveOutput validates and normalizes the full output mapping set and replaces
// the output mapping rows of one Draft Tool inside a single UnitOfWork.Within
// transaction. Sensitive output fields are forced to Hidden=true (default
// hidden, FR-0206-4) without mutating the caller's slice. The draft must exist
// and remain in Status=Draft; Published and Disabled drafts are rejected with
// RESOURCE_IMMUTABLE, and published snapshots are never modified.
func (u *UseCase) SaveOutput(ctx context.Context, draftID string, ms []domain.OutputMapping) error {
	return u.saveOutput(ctx, draftID, ms, false)
}

// SaveOutputConfirmed is the explicit-confirmation variant of SaveOutput used
// when the caller confirms un-hiding sensitive output fields (FR-0206-4,
// log-fields-v0.2 §5, CR-V02-0011). With confirmSensitiveExposure=true the
// submitted Hidden value of a sensitive field is honoured instead of being
// forced hidden, and every exposed sensitive field is recorded in the
// management operation log with the confirmed mark. Without confirmation the
// default-hidden rule still applies.
func (u *UseCase) SaveOutputConfirmed(ctx context.Context, draftID string, ms []domain.OutputMapping, confirmSensitiveExposure bool) error {
	return u.saveOutput(ctx, draftID, ms, confirmSensitiveExposure)
}

func (u *UseCase) saveOutput(ctx context.Context, draftID string, ms []domain.OutputMapping, confirmSensitiveExposure bool) error {
	if err := u.ready(); err != nil {
		return err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(draftID) == "" {
		return fieldError(domain.CodeInvalidArguments, "id", "tool draft id is required")
	}
	normalized, err := normalizeOutputMappingsWithConfirmation(ms, confirmSensitiveExposure)
	if err != nil {
		return err
	}

	err = u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil || repos.OutputMappings == nil {
			return internalError("mapping use case requires tool and output mapping repositories")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		draft, err := repos.Tools.GetDraft(ctx, draftID)
		if err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if draft == nil {
			return notFoundError()
		}
		if draft.Status != domain.ToolStatusDraft {
			return draftNotEditableError(draft.Status)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return repos.OutputMappings.Replace(ctx, draftID, normalized)
	})
	if err != nil {
		return normalizeError(err)
	}
	for _, m := range normalized {
		if m.Sensitive && !m.Hidden {
			u.logOperation(ctx, domain.OperationEvent{
				Operation:    domain.OperationSensitiveFieldExposed,
				ResourceKind: "tool_draft",
				ResourceID:   draftID,
				Field:        m.FieldPath,
				Confirmed:    confirmSensitiveExposure,
			})
		}
	}
	return nil
}

// logOperation writes one management operation log record; a nil sink or a
// degraded write never fails the mapping operation (log-fields-v0.2 §5).
func (u *UseCase) logOperation(ctx context.Context, e domain.OperationEvent) {
	if u == nil || u.opLog == nil {
		return
	}
	_ = u.opLog.EmitOperation(ctx, e)
}

// reposIfAvailable returns the transaction-free repository bundle when the
// UnitOfWork exposes one (ports.RepositoryProvider, CR-V02-0007). Read-only
// mapping listing uses it for single-draft reads; a UnitOfWork that only
// supports Within reports ok=false and the caller maps that to
// Internal/INTERNAL.
func (u *UseCase) reposIfAvailable() (ports.Repositories, bool) {
	if u == nil || u.uow == nil {
		return ports.Repositories{}, false
	}
	if provider, ok := u.uow.(ports.RepositoryProvider); ok {
		return provider.Repos(), true
	}
	return ports.Repositories{}, false
}

// ListParams returns the current parameter mappings of one draft (CR-V02-0007).
// The read touches a single draft's rows and never writes, so it runs outside
// a transaction; a missing draft becomes NOT_FOUND.
func (u *UseCase) ListParams(ctx context.Context, draftID string) ([]domain.ParameterMapping, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(draftID) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "id", "tool draft id is required")
	}
	repos, ok := u.reposIfAvailable()
	if !ok || repos.ParameterMappings == nil || repos.Tools == nil {
		return nil, internalError("mapping use case requires tool and parameter mapping repositories")
	}
	if _, err := repos.Tools.GetDraft(ctx, draftID); err != nil {
		return nil, translateNotFound(err, "tool draft not found")
	}
	ms, err := repos.ParameterMappings.List(ctx, draftID)
	if err != nil {
		return nil, normalizeError(err)
	}
	if ms == nil {
		ms = []domain.ParameterMapping{}
	}
	return cloneParameterMappings(ms), nil
}

// ListOutput returns the current output mappings of one draft (CR-V02-0007).
func (u *UseCase) ListOutput(ctx context.Context, draftID string) ([]domain.OutputMapping, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(draftID) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "id", "tool draft id is required")
	}
	repos, ok := u.reposIfAvailable()
	if !ok || repos.OutputMappings == nil || repos.Tools == nil {
		return nil, internalError("mapping use case requires tool and output mapping repositories")
	}
	if _, err := repos.Tools.GetDraft(ctx, draftID); err != nil {
		return nil, translateNotFound(err, "tool draft not found")
	}
	ms, err := repos.OutputMappings.List(ctx, draftID)
	if err != nil {
		return nil, normalizeError(err)
	}
	if ms == nil {
		ms = []domain.OutputMapping{}
	}
	return append([]domain.OutputMapping(nil), ms...), nil
}

func (u *UseCase) ready() error {
	if u == nil {
		return internalError("mapping use case is not initialized")
	}
	if u.uow == nil {
		return internalError("mapping use case is missing a unit of work")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Parameter mapping validation.
// ---------------------------------------------------------------------------

func validateParameterMappings(ms []domain.ParameterMapping) error {
	names := make(map[string]int, len(ms))
	effectiveNames := make(map[string]int, len(ms))
	pathVariables := make(map[string]int)

	for i, m := range ms {
		prefix := fmt.Sprintf("parameter_mappings[%d]", i)

		if err := m.Validate(); err != nil {
			return withDetail(err, prefix, mappingErrorMessage(err))
		}
		if strings.TrimSpace(m.Name) == "" {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".name", "parameter mapping name is required")
		}
		if m.RenamedTo != "" {
			if strings.TrimSpace(m.RenamedTo) == "" {
				return fieldError(domain.CodeUnsupportedMapping, prefix+".renamed_to", "renamed tool parameter name must not be blank")
			}
			if !validToolParameterName(m.RenamedTo) {
				return fieldError(domain.CodeUnsupportedMapping, prefix+".renamed_to", "renamed tool parameter name contains unsupported characters")
			}
		}
		if strings.TrimSpace(m.TargetField) == "" {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".target_field", "parameter mapping target field is required")
		}
		if m.Type != "" && !validParameterType(m.Type) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".type", "parameter type is not supported")
		}
		if err := validateParameterTarget(m, prefix); err != nil {
			return err
		}
		if m.Hidden && isSensitiveFieldName(m.Name) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".name", "hidden parameter name matches a sensitive field and cannot be saved")
		}
		if m.Hidden && isSensitiveFieldName(m.TargetField) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".target_field", "hidden parameter target matches a sensitive field and cannot be saved")
		}
		if m.Hidden && m.DefaultValue == nil && m.CredentialRefID == nil {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".hidden", "hidden parameter requires a fixed default value or a credential reference placeholder")
		}
		if containsSensitiveValue(m.DefaultValue) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".default_value", "default value must not contain credential-shaped content")
		}
		if containsSensitiveValue(m.EnumValues) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".enum_values", "enum values must not contain credential-shaped content")
		}

		if prev, duplicate := names[m.Name]; duplicate {
			return fieldError(
				domain.CodeUnsupportedMapping,
				prefix+".name",
				fmt.Sprintf("duplicate tool parameter name in the same tool; first defined at index %d", prev),
			)
		}
		names[m.Name] = i

		effective := m.RenamedTo
		if effective == "" {
			effective = m.Name
		}
		if prev, duplicate := effectiveNames[effective]; duplicate {
			return fieldError(
				domain.CodeUnsupportedMapping,
				prefix+".renamed_to",
				fmt.Sprintf("duplicate tool input parameter name in the same tool; first defined at index %d", prev),
			)
		}
		effectiveNames[effective] = i

		if m.Location == domain.LocationPath {
			if prev, duplicate := pathVariables[m.TargetField]; duplicate {
				return fieldError(
					domain.CodeUnsupportedMapping,
					prefix+".target_field",
					fmt.Sprintf("two parameters map to the same path variable; first defined at index %d", prev),
				)
			}
			pathVariables[m.TargetField] = i
		}
	}
	return nil
}

func validateParameterTarget(m domain.ParameterMapping, prefix string) error {
	switch m.Location {
	case domain.LocationPath:
		if !validPathVariableName(m.TargetField) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".target_field", "path target field must be a valid path variable name")
		}
	case domain.LocationQuery:
		if !validQueryTargetField(m.TargetField) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".target_field", "query target field contains unsupported characters")
		}
	case domain.LocationHeader:
		if !validHTTPHeaderName(m.TargetField) {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".target_field", "header target field must be a valid HTTP header name")
		}
	case domain.LocationBody:
		if _, _, err := parseFieldPath(m.TargetField); err != nil {
			return fieldError(domain.CodeUnsupportedMapping, prefix+".target_field", "body target field must be a valid JSON field path")
		}
	default:
		return fieldError(domain.CodeUnsupportedMapping, prefix+".location", "parameter mapping location must be path, query, header or body")
	}
	return nil
}

func validParameterType(t string) bool {
	switch t {
	case "string", "integer", "number", "boolean", "object", "array":
		return true
	default:
		return false
	}
}

func validToolParameterName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if isNameRune(r, true) {
			continue
		}
		return false
	}
	return true
}

func validPathVariableName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if isNameRune(r, true) {
			continue
		}
		return false
	}
	return true
}

func validQueryTargetField(field string) bool {
	if field == "" || strings.TrimSpace(field) != field {
		return false
	}
	for _, r := range field {
		switch {
		case isNameRune(r, true):
		case r == '.' || r == '[' || r == ']':
		default:
			return false
		}
	}
	return true
}

// validHTTPHeaderName checks the RFC 7230 token production (1*tchar). It
// rejects whitespace, control characters, colon and header separators, which is
// how illegal header mappings are surfaced as UNSUPPORTED_MAPPING.
func validHTTPHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)):
		default:
			return false
		}
	}
	return true
}

// isNameRune reports whether r is accepted in simple names and field path
// segments. Dots and brackets are handled separately by callers.
func isNameRune(r rune, allowHyphen bool) bool {
	switch {
	case r >= 'a' && r <= 'z':
		return true
	case r >= 'A' && r <= 'Z':
		return true
	case r >= '0' && r <= '9':
		return true
	case r == '_':
		return true
	case allowHyphen && r == '-':
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// Output mapping validation and normalization.
// ---------------------------------------------------------------------------

func normalizeOutputMappings(ms []domain.OutputMapping) ([]domain.OutputMapping, error) {
	return normalizeOutputMappingsWithConfirmation(ms, false)
}

func normalizeOutputMappingsWithConfirmation(ms []domain.OutputMapping, confirmSensitiveExposure bool) ([]domain.OutputMapping, error) {
	out := make([]domain.OutputMapping, len(ms))
	fieldPaths := make(map[string]int, len(ms))
	outputNames := make(map[string]int, len(ms))

	for i, m := range ms {
		prefix := fmt.Sprintf("output_mappings[%d]", i)

		if err := m.Validate(); err != nil {
			return nil, withDetail(err, prefix, mappingErrorMessage(err))
		}
		segments, canonical, err := parseFieldPath(m.FieldPath)
		if err != nil {
			return nil, fieldError(domain.CodeUnsupportedMapping, prefix+".field_path", err.Error())
		}
		if prev, duplicate := fieldPaths[canonical]; duplicate {
			return nil, fieldError(
				domain.CodeUnsupportedMapping,
				prefix+".field_path",
				fmt.Sprintf("duplicate output mapping field path; first defined at index %d", prev),
			)
		}
		fieldPaths[canonical] = i

		if m.NewName != "" {
			if strings.TrimSpace(m.NewName) == "" {
				return nil, fieldError(domain.CodeUnsupportedMapping, prefix+".new_name", "output field new name must not be blank")
			}
			if !validOutputName(m.NewName) {
				return nil, fieldError(domain.CodeUnsupportedMapping, prefix+".new_name", "output field new name contains unsupported characters")
			}
		}
		effective := m.NewName
		if effective == "" {
			effective = segments[len(segments)-1]
		}
		if prev, duplicate := outputNames[effective]; duplicate {
			return nil, fieldError(
				domain.CodeUnsupportedMapping,
				prefix+".new_name",
				fmt.Sprintf("duplicate output field name in the same tool; first defined at index %d", prev),
			)
		}
		outputNames[effective] = i

		normalized := m
		if m.Sensitive || pathContainsSensitiveName(segments) || (m.NewName != "" && isSensitiveFieldName(m.NewName)) {
			normalized.Sensitive = true
			if !confirmSensitiveExposure {
				normalized.Hidden = true
			}
		}
		out[i] = normalized
	}
	return out, nil
}

// fieldPathSegment is one parsed segment of a contract-supported field path.
// array marks a segment carrying the trailing "[]" array projection marker.
type fieldPathSegment struct {
	name  string
	array bool
}

// parseFieldPath validates the contract-supported output field path grammar:
// dot-separated object segments with an optional trailing array marker "[]" on
// any segment (for example "data.items[].name"). The optional leading "$." root
// prefix is accepted. Full JSONPath/JMESPath syntax (filters, wildcards,
// numeric indexes, recursive descent, scripts, operators or whitespace) is
// rejected so unsupported expressions are never silently saved (FR-0206-5).
func parseFieldPath(path string) ([]string, string, error) {
	parsed, normalized, err := parseFieldPathSegments(path)
	if err != nil {
		return nil, "", err
	}
	segments := make([]string, len(parsed))
	for i, segment := range parsed {
		segments[i] = segment.name
	}
	return segments, normalized, nil
}

// parseFieldPathSegments is the shared parser behind save-time validation and
// runtime output mapping application (CR-V02-0009). It returns the same
// validation errors as parseFieldPath and additionally records which segments
// carried the "[]" array marker.
func parseFieldPathSegments(path string) ([]fieldPathSegment, string, error) {
	if path == "" {
		return nil, "", errors.New("output mapping field path is required")
	}
	if len(path) > maxOutputPathLength {
		return nil, "", errors.New("output mapping field path is too long")
	}
	if strings.TrimSpace(path) != path {
		return nil, "", errors.New("output mapping field path must not contain leading or trailing whitespace")
	}
	normalized := path
	switch {
	case strings.HasPrefix(normalized, "$."):
		normalized = normalized[2:]
	case strings.HasPrefix(normalized, "$"):
		return nil, "", errors.New("unsupported output mapping expression")
	}
	if normalized == "" {
		return nil, "", errors.New("output mapping field path is required")
	}
	parts := strings.Split(normalized, ".")
	if len(parts) > maxOutputPathDepth {
		return nil, "", errors.New("output mapping field path exceeds the supported depth")
	}
	segments := make([]fieldPathSegment, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, "", errors.New("output mapping field path contains an empty segment")
		}
		base := strings.TrimSuffix(part, "[]")
		if base == "" {
			return nil, "", errors.New("output mapping field path contains an empty segment")
		}
		if !validOutputName(base) {
			return nil, "", errors.New("output mapping field path contains unsupported syntax")
		}
		segments = append(segments, fieldPathSegment{name: base, array: base != part})
	}
	return segments, normalized, nil
}

func validOutputName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if isNameRune(r, true) {
			continue
		}
		return false
	}
	return true
}

func pathContainsSensitiveName(segments []string) bool {
	for _, segment := range segments {
		if isSensitiveFieldName(segment) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Sensitive-name and credential-shaped value detection.
//
// This mirrors the shared platform/redact name set without importing platform
// (the application layer stays limited to stdlib + ports + domain). Values are
// never echoed in errors.
// ---------------------------------------------------------------------------

var (
	bearerValuePattern     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=\-]+`)
	secretSentinelPattern  = regexp.MustCompile(`\bSECRET_[A-Za-z0-9_]+`)
	sensitivePairPattern   = regexp.MustCompile(`(?i)\b(set-cookie|x-api-key|api-key|api_key|authorization|cookie|token|password|secret|credential)\s*[:=]\s*[^\s&,;'"}\)]+`)
	fieldNameSeparatorRune = func(r rune) bool {
		switch r {
		case '-', '_', '.', ' ', '\t':
			return true
		default:
			return false
		}
	}
)

func isSensitiveFieldName(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "" {
		return false
	}
	if isSensitiveCompact(compactFieldName(normalized)) {
		return true
	}
	for _, segment := range strings.FieldsFunc(normalized, fieldNameSeparatorRune) {
		if isSensitiveSegment(segment) {
			return true
		}
	}
	return false
}

func compactFieldName(name string) string {
	return strings.Map(func(r rune) rune {
		if fieldNameSeparatorRune(r) {
			return -1
		}
		return r
	}, name)
}

func isSensitiveCompact(compact string) bool {
	switch compact {
	case "authorization", "cookie", "setcookie", "apikey", "xapikey",
		"token", "password", "secret", "credential":
		return true
	}
	for _, suffix := range []string{"token", "password", "secret", "credential", "apikey"} {
		if strings.HasSuffix(compact, suffix) {
			return true
		}
	}
	return strings.HasPrefix(compact, "authorization")
}

func isSensitiveSegment(segment string) bool {
	switch segment {
	case "authorization", "cookie", "token", "password", "secret", "credential":
		return true
	default:
		return false
	}
}

func isSensitiveValueString(value string) bool {
	if value == "" {
		return false
	}
	return bearerValuePattern.MatchString(value) ||
		secretSentinelPattern.MatchString(value) ||
		sensitivePairPattern.MatchString(value)
}

func containsSensitiveValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return isSensitiveValueString(typed)
	case []any:
		for _, item := range typed {
			if containsSensitiveValue(item) {
				return true
			}
		}
		return false
	case []string:
		for _, item := range typed {
			if isSensitiveValueString(item) {
				return true
			}
		}
		return false
	case map[string]any:
		for key, item := range typed {
			if isSensitiveFieldName(key) || containsSensitiveValue(item) {
				return true
			}
		}
		return false
	case domain.JSONSchemaObject:
		return containsSensitiveValue(map[string]any(typed))
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// Errors, copying and small helpers.
// ---------------------------------------------------------------------------

func draftNotEditableError(status domain.ToolStatus) *domain.GatewayError {
	reason := fmt.Sprintf("tool draft status is %s; mappings can only be modified while the tool is in Draft status", status)
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeResourceImmutable,
		Message:  "published or disabled tool mappings are immutable in v0.2",
		Details:  []domain.FieldDetail{{Field: "status", Reason: reason}},
	}
}

func fieldError(code, field, reason string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     code,
		Message:  reason,
		Details:  []domain.FieldDetail{{Field: field, Reason: reason}},
	}
}

// withDetail preserves the domain authoritative code and message from Validate
// and attaches a field/index location so the error stays actionable.
func withDetail(err error, field, reason string) error {
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil {
		copied := *gatewayErr
		copied.Details = append(append([]domain.FieldDetail(nil), gatewayErr.Details...), domain.FieldDetail{
			Field:  field,
			Reason: reason,
		})
		return &copied
	}
	return err
}

func mappingErrorMessage(err error) string {
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil && gatewayErr.Message != "" {
		return gatewayErr.Message
	}
	return "mapping is invalid"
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
	return internalError("tool mapping operation failed")
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func cloneParameterMappings(ms []domain.ParameterMapping) []domain.ParameterMapping {
	if ms == nil {
		return nil
	}
	out := make([]domain.ParameterMapping, len(ms))
	for i, m := range ms {
		copied := m
		if m.CredentialRefID != nil {
			ref := *m.CredentialRefID
			copied.CredentialRefID = &ref
		}
		if m.DefaultValue != nil {
			copied.DefaultValue = cloneAny(m.DefaultValue)
		}
		if m.EnumValues != nil {
			copied.EnumValues = make([]any, len(m.EnumValues))
			for j, item := range m.EnumValues {
				copied.EnumValues[j] = cloneAny(item)
			}
		}
		out[i] = copied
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
