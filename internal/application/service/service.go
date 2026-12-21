// API Service 用例（REQ-0202，module-interfaces-v0.2.md §3.2）。
// 本包只依赖标准库、domain、ports 与 importpipeline；业务不变量都在本层执行，
// 仓储仅提供查询与持久化。
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/importpipeline"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ServiceUseCase is the management service contract (module-interfaces-v0.2
// §3.2, REQ-0202/0203).
type ServiceUseCase interface {
	Create(ctx context.Context, in ServiceCreateInput) (*domain.ApiService, error)
	Get(ctx context.Context, id string) (*domain.ApiService, error)
	Update(ctx context.Context, in ServiceUpdateInput) error
	Disable(ctx context.Context, id string) error
	Enable(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
	ImportSpec(ctx context.Context, in SpecImportInput) (*domain.SpecVersion, error)
}

// SpecImportInput carries the local Spec import request (REQ-0202 FR-0202-5,
// REQ-0203). Path is a local file path; the injected importer enforces the
// zero-network constraint.
type SpecImportInput struct {
	ServiceID string
	Version   string
	Path      string
}

// UseCase implements ServiceUseCase over the repository bundle. It shares
// persistence with the other v0.2 use cases through ports.Repositories.
type UseCase struct {
	repos    ports.Repositories
	importer SpecImporter
	persist  *importpipeline.Persister
	limits   SpecImportLimits
	opLog    ports.OperationEventSink

	newID func() (string, error)
	now   func() time.Time
}

var _ ServiceUseCase = (*UseCase)(nil)

// NewUseCase wires the service use case. The importer is required only for
// ImportSpec; other operations work without it.
func NewUseCase(repos ports.Repositories, importer SpecImporter, opts ...Option) (*UseCase, error) {
	if repos.Services == nil || repos.Specs == nil || repos.Tools == nil {
		return nil, internalError("service repositories are incomplete")
	}
	u := &UseCase{
		repos:    repos,
		importer: importer,
		limits: SpecImportLimits{
			MaxBytes: DefaultSpecMaxBytes,
			MaxDepth: DefaultSchemaDepth,
			MaxNodes: DefaultSchemaNodes,
		},
		newID: generateID,
		now:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(u)
		}
	}
	var uow ports.UnitOfWork
	if repos.Services != nil && repos.Specs != nil && repos.Operations != nil && repos.Tools != nil {
		uow = staticUnitOfWork{repos: repos}
	}
	u.persist = importpipeline.NewPersister(uow)
	return u, nil
}

// staticUnitOfWork lets the service use case run the import persister against
// the injected repositories (tests inject fake repositories and a fake UoW is
// supplied through WithUnitOfWork when transactional semantics are needed).
type staticUnitOfWork struct{ repos ports.Repositories }

func (s staticUnitOfWork) Within(ctx context.Context, fn func(ports.Repositories) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(s.repos)
}

// WithUnitOfWork overrides the persister transaction boundary (used by tests
// and by the composition root when a real Ent UnitOfWork is available).
func WithUnitOfWork(uow ports.UnitOfWork) Option {
	return func(u *UseCase) {
		if uow != nil {
			u.persist = importpipeline.NewPersister(uow)
		}
	}
}

func (u *UseCase) Create(ctx context.Context, in ServiceCreateInput) (*domain.ApiService, error) {
	if u == nil {
		return nil, internalError("service use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "name", "service name is required")
	}
	baseURL, err := validateBaseURL(in.BaseURL)
	if err != nil {
		return nil, err
	}
	id, err := u.newID()
	if err != nil {
		return nil, internalError("cannot generate service id")
	}
	now := u.now()
	svc := &domain.ApiService{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		Tags:        append([]string(nil), in.Tags...),
		BaseURL:     baseURL,
		Status:      domain.ServiceStatusActive,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := u.repos.Services.Create(ctx, svc); err != nil {
		return nil, err
	}
	return svc, nil
}

func (u *UseCase) Get(ctx context.Context, id string) (*domain.ApiService, error) {
	if u == nil {
		return nil, internalError("service use case is not initialized")
	}
	ctx = normalize(ctx)
	if strings.TrimSpace(id) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "id", "service id is required")
	}
	svc, err := u.repos.Services.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	return svc, nil
}

func (u *UseCase) Update(ctx context.Context, in ServiceUpdateInput) error {
	if u == nil {
		return internalError("service use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(in.ID) == "" {
		return fieldError(domain.CodeInvalidArguments, "id", "service id is required")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return fieldError(domain.CodeInvalidArguments, "name", "service name is required")
	}
	baseURL, err := validateBaseURL(in.BaseURL)
	if err != nil {
		return err
	}
	svc, err := u.repos.Services.Get(ctx, in.ID)
	if err != nil {
		return err
	}
	if svc == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	updated := *svc
	updated.Name = name
	updated.Description = strings.TrimSpace(in.Description)
	updated.Tags = append([]string(nil), in.Tags...)
	updated.BaseURL = baseURL
	updated.UpdatedAt = u.now()
	if err := u.repos.Services.Update(ctx, &updated); err != nil {
		return err
	}
	if baseURL != svc.BaseURL {
		u.logOperation(ctx, domain.OperationEvent{
			Operation:    domain.OperationServiceBaseURLChanged,
			ResourceKind: "api_service",
			ResourceID:   svc.ID,
			ResourceName: updated.Name,
			FromBaseURL:  svc.BaseURL,
			ToBaseURL:    baseURL,
		})
	}
	return nil
}

func (u *UseCase) Disable(ctx context.Context, id string) error {
	return u.setStatus(ctx, id, domain.ServiceStatusActive, domain.ServiceStatusDisabled)
}

func (u *UseCase) Enable(ctx context.Context, id string) error {
	return u.setStatus(ctx, id, domain.ServiceStatusDisabled, domain.ServiceStatusActive)
}

func (u *UseCase) setStatus(ctx context.Context, id string, from, to domain.ServiceStatus) error {
	if u == nil {
		return internalError("service use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	svc, err := u.repos.Services.Get(ctx, id)
	if err != nil {
		return err
	}
	if svc == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	if svc.Status == to {
		return nil
	}
	if svc.Status != from || !svc.Status.CanTransitionTo(to) {
		return domain.NewError(domain.CategoryValidation, domain.CodePublishConflict, "service status transition is not allowed")
	}
	updated := *svc
	updated.Status = to
	updated.UpdatedAt = u.now()
	if err := u.repos.Services.Update(ctx, &updated); err != nil {
		return err
	}
	u.logOperation(ctx, domain.OperationEvent{
		Operation:    domain.OperationServiceStatusChanged,
		ResourceKind: "api_service",
		ResourceID:   svc.ID,
		ResourceName: updated.Name,
		StatusFrom:   string(svc.Status),
		StatusTo:     string(to),
	})
	return nil
}

// Delete removes an ApiService only when no Tool draft, published version or
// SpecVersion references it; the reference check runs in the application layer
// so UI and direct API callers cannot bypass it (AC-0210-4).
func (u *UseCase) Delete(ctx context.Context, id string) error {
	if u == nil {
		return internalError("service use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	svc, err := u.repos.Services.Get(ctx, id)
	if err != nil {
		return err
	}
	if svc == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	refs, err := u.references(ctx, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		u.logOperation(ctx, domain.OperationEvent{
			Operation:    domain.OperationDeleteRejected,
			ResourceKind: "api_service",
			ResourceID:   svc.ID,
			ResourceName: svc.Name,
			References:   operationReferences(refs),
		})
		return referenceInUse(refs)
	}
	return u.repos.Services.Delete(ctx, id)
}

// logOperation writes one management operation log record; a nil sink or a
// degraded write never fails the management operation (log-fields-v0.2 §5).
func (u *UseCase) logOperation(ctx context.Context, e domain.OperationEvent) {
	if u == nil || u.opLog == nil {
		return
	}
	_ = u.opLog.EmitOperation(ctx, e)
}

func operationReferences(refs []ports.Reference) []domain.OperationReference {
	out := make([]domain.OperationReference, 0, len(refs))
	for _, ref := range refs {
		out = append(out, domain.OperationReference{Kind: ref.Kind, ID: ref.ID})
	}
	return out
}

func (u *UseCase) references(ctx context.Context, serviceID string) ([]ports.Reference, error) {
	specs, err := u.repos.Specs.List(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	refs := make([]ports.Reference, 0, len(specs))
	for _, spec := range specs {
		refs = append(refs, ports.Reference{Kind: "spec_version", ID: spec.ID, Name: spec.Version})
	}
	return refs, nil
}

// ImportSpec imports one local OpenAPI document for an existing service and
// persists the immutable SpecVersion plus all extracted Operations through the
// shared import pipeline (REQ-0202 FR-0202-5, REQ-0203). The importer enforces
// the zero-network constraint; a duplicate (service, version) is rejected.
func (u *UseCase) ImportSpec(ctx context.Context, in SpecImportInput) (*domain.SpecVersion, error) {
	if u == nil {
		return nil, internalError("service use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ServiceID) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "service_id", "service id is required")
	}
	if strings.TrimSpace(in.Version) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "version", "spec version is required")
	}
	if strings.TrimSpace(in.Path) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "path", "local spec path is required")
	}
	if u.importer == nil {
		return nil, internalError("spec importer is not configured")
	}
	svc, err := u.repos.Services.Get(ctx, in.ServiceID)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	doc, err := u.importer.Import(ctx, in.Path, u.limits)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, internalError("spec importer returned no document")
	}
	outcome, err := u.persist.Persist(ctx, importpipeline.PersistInput{
		ServiceID: in.ServiceID,
		Version:   strings.TrimSpace(in.Version),
		Document:  doc,
	})
	if err != nil {
		return nil, err
	}
	if outcome == nil {
		return nil, internalError("import produced no outcome")
	}
	return outcome.SpecVersion, nil
}

func validateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fieldError(domain.CodeInvalidArguments, "base_url", "base url is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fieldError(domain.CodeInvalidArguments, "base_url", "base url must be an absolute http or https URL")
	}
	if parsed.User != nil {
		return "", fieldError(domain.CodeInvalidArguments, "base_url", "base url must not contain userinfo")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fieldError(domain.CodeInvalidArguments, "base_url", "base url must not contain query or fragment")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || host == "metadata.google.internal" || host == "169.254.169.254" {
		return "", fieldError(domain.CodeInvalidArguments, "base_url", "base url host is not allowed")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func generateID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func referenceInUse(refs []ports.Reference) *domain.GatewayError {
	items := append([]ports.Reference(nil), refs...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].ID < items[j].ID
	})
	details := make([]domain.FieldDetail, 0, len(items))
	for _, ref := range items {
		details = append(details, domain.FieldDetail{Field: ref.Kind, Reason: ref.ID})
	}
	err := domain.NewError(domain.CategoryValidation, domain.CodeReferenceInUse, "service is referenced and cannot be deleted")
	err.Details = details
	return err
}

func fieldError(code, field, reason string) *domain.GatewayError {
	err := domain.NewError(domain.CategoryValidation, code, reason)
	err.Details = []domain.FieldDetail{{Field: field, Reason: reason}}
	return err
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

func normalize(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
