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
