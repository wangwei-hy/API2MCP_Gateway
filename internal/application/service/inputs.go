// API Service 用例输入与本地 Spec 导入抽象（REQ-0202）。
// 本包只依赖标准库、domain、ports 与 importpipeline；OpenAPI 导入实现由
// 组合根通过 SpecImporter 注入，避免 application 反向依赖 adapter/openapi。

package service

import (
	"context"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ServiceCreateInput is the validated input for creating an ApiService
// (REQ-0202 FR-0202-1). Name and BaseURL are required; Description and Tags are
// optional. Same-name services are allowed (domain-model-v0.2.md §2).
type ServiceCreateInput struct {
	Name        string
	Description string
	Tags        []string
	BaseURL     string
}

// ServiceUpdateInput replaces the editable metadata of an existing service
// (REQ-0202 FR-0202-3). ID, Name and BaseURL are required. Status is changed
// only through Disable/Enable. A BaseURL change is accepted here; the UI owns
// the second-confirmation experience, while the application layer records the
// update and keeps published Tool versions untouched.
type ServiceUpdateInput struct {
	ID          string
	Name        string
	Description string
	Tags        []string
	BaseURL     string
}

// SpecImportLimits bounds one local OpenAPI import (config-v0.2.md §2). The
// concrete importer owns the actual enforcement; these values are passed
// through unchanged.
type SpecImportLimits struct {
	MaxBytes int64
	MaxDepth int
	MaxNodes int
}

// Default import limits mirror config-v0.2.md §2. They are local constants so
// this package keeps no dependency on platform/config.
const (
	DefaultSpecMaxBytes = int64(10 * 1024 * 1024)
	DefaultSchemaDepth  = 32
	DefaultSchemaNodes  = 10000
)

// SpecImporter imports one local OpenAPI document. Implementations must never
// access the network; T-V02-13 adapts adapter/openapi.Adapter to this
// interface at the composition root.
type SpecImporter interface {
	Import(ctx context.Context, path string, limits SpecImportLimits) (*domain.SpecDocument, error)
}

// SpecImporterFunc adapts a function to SpecImporter.
type SpecImporterFunc func(ctx context.Context, path string, limits SpecImportLimits) (*domain.SpecDocument, error)

// Import implements SpecImporter.
func (f SpecImporterFunc) Import(ctx context.Context, path string, limits SpecImportLimits) (*domain.SpecDocument, error) {
	return f(ctx, path, limits)
}

// Option customizes a UseCase.
type Option func(*UseCase)

// WithImportLimits overrides the default local Spec import limits.
func WithImportLimits(limits SpecImportLimits) Option {
	return func(u *UseCase) {
		if limits.MaxBytes > 0 && limits.MaxDepth > 0 && limits.MaxNodes > 0 {
			u.limits = limits
		}
	}
}

// WithOperationLog injects the v0.2 management operation log sink
// (log-fields-v0.2.md §5, NFR-0202-3, CR-V02-0011). A nil sink disables
// operation logging; a write failure degrades and never fails the operation.
func WithOperationLog(sink ports.OperationEventSink) Option {
	return func(u *UseCase) {
		u.opLog = sink
	}
}
