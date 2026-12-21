// 中立端口定义：ToolExecutor、ExecutionEventSink、CorrelationSupplier 与测试专用 NetworkGuard。
// 只依赖 domain 与标准库，禁止 import 任何 adapter 实现，以保持依赖方向。

// Package ports defines the neutral in-process interfaces that decouple the
// caller (REQ-0105 MCP runtime) from the implementations (REQ-0106 REST
// adapter and REQ-0107 logging adapter). It is the dependency-inversion
// boundary described by ADR-0002 and module-interfaces-v0.1.md §2.
//
// Only the standard library and internal/domain may be imported here. In
// particular, ports must never import an adapter or platform package; doing so
// would reintroduce the import cycles ADR-0002 removed.
package ports

import (
	"context"

	"github.com/api2mcp/gateway/internal/domain"
)

// ToolExecutor executes one upstream REST call (semantics owned by REQ-0105,
// implementation owned by REQ-0106, adapter/rest).
//
// Implementations must not retry GET or POST requests, must not follow
// redirects, and must not forward inbound client headers
// (module-interfaces-v0.1.md §2.1, ADR-0006, ADR-0008).
type ToolExecutor interface {
	Execute(ctx context.Context, req ExecutionRequest) (ExecutionResult, error)
}

// ExecutionRequest is the authoritative in-process representation of one
// upstream request. It is a Go struct, not a JSON DTO; dto-v0.1.md §5 defines
// a snake_case DTO only for golden-file and log representation (AR-08). Its
// fields correspond one-to-one to that DTO:
//
//	Method       -> method
//	BaseURL      -> base_url
//	PathTemplate -> path_template
//	PathValues   -> path_values
//	Query        -> query
//	Headers      -> headers
//	Body         -> body
//	PathBindings   -> path_bindings
//	QueryBindings  -> query_bindings
//	HeaderBindings -> header_bindings
//	BodyBindings   -> body_bindings
//
// Method, BaseURL and PathTemplate are required. Query, Headers, Body and the
// binding slices may be empty, but must stay consistent with the ToolView the
// request was built from. PathTemplate keeps its "{}" placeholders; path
// parameters are filled in by the executor after url.PathEscape.
//
// PathValues carries only In=path binding values. Its key set must equal the
// Name set of PathBindings; every In=path value is mandatory regardless of
// Required (a placeholder can never be left empty). toolcall.Call stringifies
// the values and rejects values that escape to "." or ".." (CR-0002).
type ExecutionRequest struct {
	Method       string
	BaseURL      string
	PathTemplate string
	PathValues   map[string]string

	Query   map[string]any
	Headers map[string]string
	Body    map[string]any

	PathBindings   []domain.PropertyBinding
	QueryBindings  []domain.PropertyBinding
	HeaderBindings []domain.PropertyBinding
	BodyBindings   []domain.PropertyBinding
}

// ExecutionResult is the outcome of one upstream call. Its fields map
// one-to-one to the ExecutionResult DTO in dto-v0.1.md §5:
//
//	StatusCode -> status_code (upstream HTTP status code, kept for results and logs)
//	Body       -> body        (decoded JSON; nil for a 2xx empty body)
//	Empty      -> empty       (true for a 2xx empty body, including 204)
//	DurationMS -> duration_ms (elapsed milliseconds, always >= 0)
type ExecutionResult struct {
	StatusCode int
	Body       map[string]any
	Empty      bool
	DurationMS int64
}

// ExecutionEventSink receives execution events (semantics and implementation
// owned by REQ-0107, adapter/logging).
//
// A write failure must never fail the business call; callers treat it as a
// degraded log write. Implementations must redact every value before writing
// and must never return an error that contains sensitive content
// (module-interfaces-v0.1.md §2.2, ADR-0009).
type ExecutionEventSink interface {
	Emit(ctx context.Context, e domain.ExecutionEvent) error
}

// OperationEventSink receives v0.2 management operation logs
// (log-fields-v0.2.md §5, DD-v0.2.md §9, CR-V02-0011).
//
// Operation logs are internal structured logs, not the v0.3 audit table, and
// carry no user subject field. A write failure must never fail the management
// operation: callers treat it as a degraded log write. Implementations must
// redact every value before writing, including Base URLs.
type OperationEventSink interface {
	EmitOperation(ctx context.Context, e domain.OperationEvent) error
}

// CorrelationSupplier creates the 128-bit random correlation ID for one
// tools/call invocation (module-interfaces-v0.1.md §2.3).
//
// Every call must be independent and concurrency-safe. Implementations must
// not return an empty ID; a failure is surfaced as an error so the caller can
// degrade to a non-empty fallback ID (CORRELATION_FALLBACK, ADR-0009).
type CorrelationSupplier interface {
	NewID() (string, error)
}

// NetworkGuard is a test-only injection point for proving that a code path
// performs zero network access, including DNS resolution (AR-09). Production
// passes nil, which means real network behavior. A zero-network test that has
// no hook available must be recorded as BLOCKED, never PASS
// (module-interfaces-v0.1.md §3.1, implementation-plan-v0.1.md §6.4).
//
// Implementations used in tests may record the call and return nil, or reject
// it with an error. Dial receives the network and address that would be
// dialed; Resolve receives the host that would be resolved.
type NetworkGuard interface {
	Dial(ctx context.Context, network, addr string) error
	Resolve(ctx context.Context, host string) error
}

// Page is the zero-based pagination window used by v0.2 repository ports.
// Offset must be >= 0; Limit <= 0 asks the repository for its default page
// size. Implementations clamp invalid values rather than failing so callers
// can safely pass DTO pagination input.
type Page struct {
	Offset int
	Limit  int
}

// ListQuery filters ApiService listings. Search matches name, description or
// base URL case-insensitively; empty Status means no status filter.
type ListQuery struct {
	Search string
	Status domain.ServiceStatus
	Page   Page
}

// OperationFilter filters Operation listings within one SpecVersion. Search
// matches path, operation ID, summary or description case-insensitively;
// empty Method means no method filter; UnsupportedOnly keeps only operations
// carrying at least one diagnostic marker.
type OperationFilter struct {
	Search          string
	Method          string
	UnsupportedOnly bool
}

// DraftFilter filters ToolDraft listings. Empty fields mean no filter.
type DraftFilter struct {
	ServerID      string
	SpecVersionID string
	OperationID   string
	Status        domain.ToolStatus
	Search        string
}

// Reference describes one resource that references a resource pending
// deletion. It is used by application-layer REFERENCE_IN_USE checks.
type Reference struct {
	Kind string
	ID   string
	Name string
}

// SubjectPlaceholder is the reserved subject shape for the v0.2 no-op
// AuthorizationPolicy. v0.2 has no user system or RBAC; it carries no
// credentials and must never be used to fabricate authorization behavior.
type SubjectPlaceholder struct {
	ID string
}

// Action is the reserved action identifier passed to AuthorizationPolicy.
type Action string

// ApiServiceRepository persists ApiService records (module-interfaces-v0.2
// §2). Repositories execute queries and writes only; authorization and
// business invariants (uniqueness, reference checks, state transitions) are
// enforced in the application layer.
type ApiServiceRepository interface {
	Create(ctx context.Context, s *domain.ApiService) error
	Get(ctx context.Context, id string) (*domain.ApiService, error)
	List(ctx context.Context, q ListQuery) ([]domain.ApiService, int, error)
	Update(ctx context.Context, s *domain.ApiService) error
	Delete(ctx context.Context, id string) error
}

// SpecVersionRepository persists immutable SpecVersion records.
type SpecVersionRepository interface {
	Create(ctx context.Context, v *domain.SpecVersion) error
	Get(ctx context.Context, id string) (*domain.SpecVersion, error)
	List(ctx context.Context, serviceID string) ([]domain.SpecVersion, error)
	Exists(ctx context.Context, serviceID, version string) (bool, error)
	References(ctx context.Context, id string) ([]Reference, error)
}

// OperationRepository provides read access to extracted operations and batch
// write access used by import persistence. CreateBatch is exposed both
// directly and through Repositories.Operations inside UnitOfWork.Within so
// the import orchestration can persist every extracted operation atomically.
type OperationRepository interface {
	List(ctx context.Context, specVersionID string, f OperationFilter, p Page) ([]domain.Operation, int, error)
	Get(ctx context.Context, id string) (*domain.Operation, error)
	// CreateBatch inserts ops for specVersionID in one batch (import
	// persistence, REQ-0202/0203/0210, CR-V02-0002). An empty ops slice is a
	// no-op; failures are mapped by the repository (DATABASE_UNAVAILABLE etc.)
	// and callers rely on UnitOfWork.Within for rollback. Every inserted
	// operation is owned by specVersionID regardless of the per-operation
	// SpecVersionID value.
	CreateBatch(ctx context.Context, specVersionID string, ops []domain.Operation) error
}

// ToolRepository persists Tool drafts and immutable published versions.
type ToolRepository interface {
	CreateDraft(ctx context.Context, d *domain.ToolDraft) error
	GetDraft(ctx context.Context, id string) (*domain.ToolDraft, error)
	ListDrafts(ctx context.Context, f DraftFilter, p Page) ([]domain.ToolDraft, int, error)
	UpdateDraft(ctx context.Context, d *domain.ToolDraft) error
	DeleteDraft(ctx context.Context, id string) error
	ExistsByName(ctx context.Context, serverID, name string) (bool, error)
	CreatePublishedVersion(ctx context.Context, version *domain.PublishedToolVersion) error
	LatestPublished(ctx context.Context, toolID string) (*domain.PublishedToolVersion, error)
	References(ctx context.Context, draftID string) ([]Reference, error)
}

// McpServerRepository persists McpServer records and Server-Tool
// associations.
type McpServerRepository interface {
	Create(ctx context.Context, s *domain.McpServer) error
	Get(ctx context.Context, id string) (*domain.McpServer, error)
	GetByEndpoint(ctx context.Context, endpoint string) (*domain.McpServer, error)
	List(ctx context.Context, p Page) ([]domain.McpServer, int, error)
	ExistsByName(ctx context.Context, name string) (bool, error)
	ExistsByEndpoint(ctx context.Context, endpoint string) (bool, error)
	Update(ctx context.Context, s *domain.McpServer) error
	Delete(ctx context.Context, id string) error
	// Associate records a Server-Tool association only. Business invariants
	// (Tool state, per-server name uniqueness) are decided by the application
	// layer.
	Associate(ctx context.Context, serverID, toolID string) error
	// ExistsNameInServer reports whether the server already has an associated
	// Tool with the given name; the application decides NAME_CONFLICT.
	ExistsNameInServer(ctx context.Context, serverID, name string) (bool, error)
	Associations(ctx context.Context, serverID string) ([]domain.ServerToolAssociation, error)
	// DissolveOnDisable is the optional disable-time association hook. The
	// only authority for visibility is ToolDraft.Status; historical
	// association rows are retained in v0.2 (A2-ARCH-10).
	DissolveOnDisable(ctx context.Context, toolID string) error
}

// ParameterMappingRepository persists the parameter mappings owned by one
// Tool draft (REQ-0205, module-interfaces-v0.2 §2, CR-V02-0003).
// Replace atomically replaces the full mapping set for draftID: an empty slice
// clears the existing set. Validation of mapping semantics (unsupported
// locations, sensitive names, CredentialRefID format) stays in the application
// layer; the repository only persists and returns domain values.
type ParameterMappingRepository interface {
	List(ctx context.Context, draftID string) ([]domain.ParameterMapping, error)
	Replace(ctx context.Context, draftID string, ms []domain.ParameterMapping) error
}

// OutputMappingRepository persists the output mappings owned by one Tool draft
// (REQ-0206, module-interfaces-v0.2 §2, CR-V02-0003). Replace atomically
// replaces the full mapping set for draftID: an empty slice clears the existing
// set. Mapping semantics (paths, rename uniqueness, sensitivity policy) stay in
// the application layer.
type OutputMappingRepository interface {
	List(ctx context.Context, draftID string) ([]domain.OutputMapping, error)
	Replace(ctx context.Context, draftID string, ms []domain.OutputMapping) error
}

// Repositories bundles the v0.2 repository ports. A UnitOfWork supplies a
// bundle whose operations all share one transaction.
type Repositories struct {
	Services          ApiServiceRepository
	Specs             SpecVersionRepository
	Operations        OperationRepository
	Tools             ToolRepository
	ParameterMappings ParameterMappingRepository
	OutputMappings    OutputMappingRepository
	Servers           McpServerRepository
}

// UnitOfWork defines the transaction boundary. A failed fn rolls back every
// write performed through repos; a successful fn commits. All queries and
// writes inside fn share the same transaction context.
type UnitOfWork interface {
	Within(ctx context.Context, fn func(repos Repositories) error) error
}

// RepositoryProvider is an optional UnitOfWork extension (CR-V02-0007): a
// transaction-free repository bundle for single-row, read-only management
// queries. Implementations must return repositories whose reads are safe
// outside a transaction; nil means the unit of work only supports Within.
type RepositoryProvider interface {
	Repos() Repositories
}

// AuthorizationPolicy is the v0.2 no-op authorization placeholder
// (FR-0207-7/V2R-15). A non-no-op policy is deferred to v0.3 and must cover
// test calls as well as production calls.
type AuthorizationPolicy interface {
	Check(ctx context.Context, subject SubjectPlaceholder, action Action) (bool, error)
}

// NoopAuthorizationPolicy is the v0.2 placeholder policy: it never denies a
// call and never fabricates authorization errors.
type NoopAuthorizationPolicy struct{}

// Check always allows the action.
func (NoopAuthorizationPolicy) Check(context.Context, SubjectPlaceholder, Action) (bool, error) {
	return true, nil
}
