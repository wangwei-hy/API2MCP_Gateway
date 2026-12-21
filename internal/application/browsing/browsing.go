// Operation 浏览用例（REQ-0203，module-interfaces-v0.2.md §3.2）。
// 只读、零网络：列表与详情均来自已持久化的 Operation。
package browsing

import (
	"context"
	"strings"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// OperationPage is the paginated Operation list result (dto-v0.2.md).
type OperationPage struct {
	Items []domain.Operation
	Total int
	Page  int
	Size  int
}

// OperationDetail is the Operation detail view including diagnostic markers.
type OperationDetail struct {
	Operation     domain.Operation
	Unsupported   []domain.DiagnosticReason
	CanCreateTool bool
}

// BrowsingUseCase lists and inspects Operations (REQ-0203).
type BrowsingUseCase interface {
	List(ctx context.Context, specVersionID string, f ports.OperationFilter, p ports.Page) (OperationPage, error)
	Detail(ctx context.Context, operationID string) (OperationDetail, error)
}

// UseCase implements BrowsingUseCase over the repository bundle.
type UseCase struct {
	specs ports.SpecVersionRepository
	ops   ports.OperationRepository
}

var _ BrowsingUseCase = (*UseCase)(nil)

// NewUseCase wires the browsing use case.
func NewUseCase(repos ports.Repositories) (*UseCase, error) {
	if repos.Operations == nil || repos.Specs == nil {
		return nil, internalError("browsing repositories are incomplete")
	}
	return &UseCase{specs: repos.Specs, ops: repos.Operations}, nil
}

// List returns one page of Operations for a SpecVersion. Search/method filters
// are passed through; unsupported operations are visible but carry their
// diagnostic markers so the UI offers no "create Tool" entry (FR-0203-4).
func (u *UseCase) List(ctx context.Context, specVersionID string, f ports.OperationFilter, p ports.Page) (OperationPage, error) {
	if u == nil {
		return OperationPage{}, internalError("browsing use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return OperationPage{}, err
	}
	if strings.TrimSpace(specVersionID) == "" {
		return OperationPage{}, fieldError(domain.CodeInvalidArguments, "spec_version_id", "spec version id is required")
	}
	spec, err := u.specs.Get(ctx, specVersionID)
	if err != nil {
		return OperationPage{}, err
	}
	if spec == nil {
		return OperationPage{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "spec version not found")
	}
	page := normalizePage(p)
	items, total, err := u.ops.List(ctx, specVersionID, f, page)
	if err != nil {
		return OperationPage{}, err
	}
	return OperationPage{
		Items: items,
		Total: total,
		Page:  pageNumber(page),
		Size:  page.Limit,
	}, nil
}

// Detail returns one Operation with its diagnostic markers. Unsupported
// operations expose CanCreateTool=false; markers never become GatewayError
// codes (error-model-v0.2 §3.5).
func (u *UseCase) Detail(ctx context.Context, operationID string) (OperationDetail, error) {
	if u == nil {
		return OperationDetail{}, internalError("browsing use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return OperationDetail{}, err
	}
	if strings.TrimSpace(operationID) == "" {
		return OperationDetail{}, fieldError(domain.CodeInvalidArguments, "operation_id", "operation id is required")
	}
	op, err := u.ops.Get(ctx, operationID)
	if err != nil {
		return OperationDetail{}, err
	}
	if op == nil {
		return OperationDetail{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "operation not found")
	}
	markers := append([]domain.DiagnosticReason(nil), op.Unsupported...)
	return OperationDetail{
		Operation:     *op,
		Unsupported:   markers,
		CanCreateTool: len(markers) == 0,
	}, nil
}

func normalizePage(p ports.Page) ports.Page {
	if p.Limit <= 0 {
		p.Limit = 50
	}
	if p.Limit > 200 {
		p.Limit = 200
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
	return p
}

func pageNumber(p ports.Page) int {
	return p.Offset/p.Limit + 1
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
