// tools/call 用例：生成关联 ID、查 ToolCatalog、按已发布 Schema 校验并映射 ExecutionRequest。
// 按 CR-0004 矩阵发射 mcp/upstream/result 或单条 validation 事件；关联 ID 供应商失败时降级为非空 fallback ID。
// 日志写入失败不改变业务结果，上游失败与取消均不重试。

// tools/call is the runtime half of the MCP use case (REQ-0105). It looks up
// an immutable ToolView, validates the client arguments against the published
// input schema, maps the arguments onto the authoritative ports.ExecutionRequest
// and only then calls the injected ToolExecutor (module-interfaces-v0.1.md
// §4.1, DD-v0.1.md §3.5).
//
// Nothing in this file performs I/O itself: the upstream REST call is owned by
// internal/adapter/rest and log emission by internal/adapter/logging, both
// reached through ports. Unknown tools and invalid arguments never reach the
// executor (T-0105-2/T-0105-5).

package toolcall

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

const (
	// ProtocolVersion is the single MCP protocol version this gateway speaks.
	// It is fixed and never negotiated: the transport/SDK is configured with
	// exactly this version (spike-report-v0.1.md §4.1, ADR-0007).
	ProtocolVersion = "2025-06-18"
	// ServerName is the MCP serverInfo name (dto-v0.1.md §2).
	ServerName = "api2mcp-gateway"
	// ServerVersion is the MCP serverInfo version (dto-v0.1.md §2).
	ServerVersion = "v0.1"
)

// InitRequest is the client initialize request as seen by the use case. The
// request-side version is intentionally ignored: version negotiation belongs
// to the transport/SDK, and the server always answers with ProtocolVersion.
type InitRequest struct {
	ProtocolVersion string
}

// InitResult is the fixed initialize result (dto-v0.1.md §2).
type InitResult struct {
	ProtocolVersion string
	ServerName      string
	ServerVersion   string
}

// Content is one MCP tool result content item. Only "text" is produced in
// v0.1.
type Content struct {
	Type string
	Text string
}

// CallResult is the successful tools/call result (dto-v0.1.md §4).
type CallResult struct {
	Content []Content
}

// MCPUseCase is the transport-facing contract implemented by UseCase
// (module-interfaces-v0.1.md §4.1). The adapter package depends on this
// interface, not on the concrete runtime.
type MCPUseCase interface {
	Initialize(ctx context.Context, req InitRequest) (InitResult, error)
	ListTools(ctx context.Context) ([]domain.ToolView, error)
	Call(ctx context.Context, name string, args map[string]any) (CallResult, error)
	// ReportUnknownTool records the single validation failure event for a
	// tools/call the transport adapter rejected before Call (CR-0005). It
	// returns no value because the caller's error envelope is fixed and must
	// never depend on log emission.
	ReportUnknownTool(ctx context.Context, name string)
}

var _ MCPUseCase = (*UseCase)(nil)

// UseCase implements MCPUseCase over an immutable catalog plus the source
// operations and configuration needed to build an ExecutionRequest.
//
// The catalog and operation index are read-only after construction, so
// concurrent calls only share immutable data. The fallback counter is the only
// mutable field and is accessed atomically (ADR-0009).
type UseCase struct {
	catalog     *Catalog
	operations  map[string]domain.Operation
	baseURL     string
	executor    ports.ToolExecutor
	sink        ports.ExecutionEventSink
	correlation ports.CorrelationSupplier

	fallbackCounter atomic.Uint64
}

// NewUseCase wires the MCP runtime. It validates every invariant that would
// otherwise produce a misleading tool or a request that cannot be executed and
// reports violations as Internal/INTERNAL (a composition-root bug), never as a
// client-facing validation error.
//
// The operation index is keyed by Operation.CountKey. Every exposed ToolView
// must resolve to an operation whose Method is GET or POST and whose
// OperationID matches the tool name. Each ToolView's input schema property
// names must equal its binding names in both directions, binding names must be
// unique, and binding locations must be path/query/header/body (a cookie
// binding is an internal violation).
func NewUseCase(
	catalog *Catalog,
	operations []domain.Operation,
	baseURL string,
	executor ports.ToolExecutor,
	sink ports.ExecutionEventSink,
	correlation ports.CorrelationSupplier,
) (*UseCase, error) {
	if catalog == nil {
		return nil, internalError("tool catalog is required")
	}
	if executor == nil {
		return nil, internalError("tool executor is required")
	}
	if correlation == nil {
		return nil, internalError("correlation supplier is required")
	}
	if baseURL == "" {
		return nil, internalError("upstream base URL is required")
	}

	index := make(map[string]domain.Operation, len(operations))
	for _, op := range operations {
		if _, duplicate := index[op.CountKey]; duplicate {
			return nil, internalError("duplicate operation count key")
		}
		index[op.CountKey] = op
	}

	tools := catalog.List()
	for _, tool := range tools {
		op, ok := index[tool.OperationKey]
		if !ok {
			return nil, internalError("tool has no matching operation")
		}
		switch op.Method {
		case "GET", "POST":
		default:
			return nil, internalError("tool operation method must be GET or POST")
		}
		if op.OperationID != tool.Name {
			return nil, internalError("tool name does not match operation id")
		}
		if err := validateToolBindings(tool); err != nil {
			return nil, err
		}
	}

	return &UseCase{
		catalog:     catalog,
		operations:  index,
		baseURL:     baseURL,
		executor:    executor,
		sink:        sink,
		correlation: correlation,
	}, nil
}

// Initialize returns the fixed protocol version and server identity. The
// request-side version is ignored because the server never negotiates
// (ADR-0007).
func (u *UseCase) Initialize(_ context.Context, _ InitRequest) (InitResult, error) {
	return InitResult{
		ProtocolVersion: ProtocolVersion,
		ServerName:      ServerName,
		ServerVersion:   ServerVersion,
	}, nil
}

// ListTools returns the exposed tools sorted by name. The returned slice is a
// copy owned by the caller (Catalog.List semantics).
func (u *UseCase) ListTools(ctx context.Context) ([]domain.ToolView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return u.catalog.List(), nil
}

// Call validates and executes one tools/call invocation.
//
// Ordering is contractual: context check, correlation ID, catalog lookup,
// argument validation, request assembly, one mcp success event, then the
// executor call. A validation failure emits exactly one validation failure
// event and never reaches the executor (T-0105-2/T-0105-5, T-0107-1).
//
// Every path that reaches the executor emits an upstream event after Execute
// returns and a result event once the call terminates, all sharing the same
// correlation ID (T-ARCH-SEQ-1/T-ARCH-SEQ-2, CR-0004).
func (u *UseCase) Call(ctx context.Context, name string, args map[string]any) (CallResult, error) {
	started := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CallResult{}, err
	}

	correlationID := u.newCorrelationID()

	tool, ok := u.catalog.Lookup(name)
	if !ok {
		u.emit(ctx, domain.ExecutionEvent{
			CorrelationID: correlationID,
			Phase:         domain.PhaseValidation,
			Tool:          name,
			StartedAt:     started,
			DurationMS:    elapsedMS(started),
			ResultStatus:  domain.ResultFailure,
			ErrorCategory: domain.CategoryValidation,
		})
		// The client-supplied name is deliberately not echoed back.
		return CallResult{}, &domain.GatewayError{
			Category: domain.CategoryValidation,
			Code:     domain.CodeUnknownTool,
			Message:  "tool not found",
		}
	}

	if err := validateArguments(tool.InputSchema, args); err != nil {
		u.emitValidationFailure(ctx, correlationID, name, started)
		return CallResult{}, err
	}

	op := u.operations[tool.OperationKey]
	request, err := buildExecutionRequest(tool, op, args, u.baseURL)
	if err != nil {
		u.emitValidationFailure(ctx, correlationID, name, started)
		return CallResult{}, err
	}

	u.emit(ctx, domain.ExecutionEvent{
		CorrelationID: correlationID,
		Phase:         domain.PhaseMCP,
		Tool:          name,
		StartedAt:     started,
		DurationMS:    elapsedMS(started),
		ResultStatus:  domain.ResultSuccess,
	})

	// Measure only the executor round trip for the upstream phase; the result
	// phase reports the total call duration, both from the same entry time.
	upstreamStarted := time.Now()
	result, err := u.executor.Execute(ctx, request)
	upstreamDuration := elapsedMS(upstreamStarted)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			u.emitUpstreamFailure(ctx, correlationID, name, started, domain.CategoryUpstream, 0, upstreamDuration)
			u.emitResultFailure(ctx, correlationID, name, started, domain.CategoryUpstream, 0)
			return CallResult{}, err
		}
		var gatewayErr *domain.GatewayError
		if errors.As(err, &gatewayErr) {
			// Pass through unchanged: message and category are already
			// redacted and authoritative.
			u.emitUpstreamFailure(ctx, correlationID, name, started, gatewayErr.Category, gatewayErr.UpstreamStatus, upstreamDuration)
			u.emitResultFailure(ctx, correlationID, name, started, gatewayErr.Category, gatewayErr.UpstreamStatus)
			return CallResult{}, err
		}
		// Fixed message: err.Error() is never surfaced (it may contain
		// internal details or sensitive data).
		u.emitUpstreamFailure(ctx, correlationID, name, started, domain.CategoryInternal, 0, upstreamDuration)
		u.emitResultFailure(ctx, correlationID, name, started, domain.CategoryInternal, 0)
		return CallResult{}, internalError("upstream execution failed")
	}

	u.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseUpstream,
		Tool:           name,
		StartedAt:      started,
		DurationMS:     upstreamDuration,
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: result.StatusCode,
	})

	content, err := encodeCallResult(result)
	if err != nil {
		u.emitResultFailure(ctx, correlationID, name, started, domain.CategoryInternal, result.StatusCode)
		return CallResult{}, err
	}

	u.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseResult,
		Tool:           name,
		StartedAt:      started,
		DurationMS:     elapsedMS(started),
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: result.StatusCode,
	})
	return CallResult{Content: content}, nil
}

// ReportUnknownTool emits the one validation failure event that CR-0004 §2.1
// requires for an unknown tool call.
//
// The MCP transport adapter rejects a name that is not registered before the
// SDK dispatches to Call (spike-report-v0.1.md §4.4), so the equivalent branch
// at the top of Call is unreachable on the real wire path. This method emits
// the same event there: a fresh correlation ID (with the same non-empty
// fallback), phase validation, failure status, category Validation, the
// client-supplied tool name and no upstream status. Like every other
// emission, a nil sink is silent and a write failure never surfaces (CR-0005,
// NFR-0107-2).
func (u *UseCase) ReportUnknownTool(ctx context.Context, name string) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	u.emitValidationFailure(ctx, u.newCorrelationID(), name, started)
}

// newCorrelationID 为一次调用生成非空关联 ID；供应商出错或返回空串时
// 降级为带实例内原子序号的 fallback ID（CORRELATION_FALLBACK）。
func (u *UseCase) newCorrelationID() string {
	id, err := u.correlation.NewID()
	if err != nil || id == "" {
		return u.fallbackID()
	}
	return id
}

// fallbackID builds a non-empty degraded ID when the supplier fails
// (CORRELATION_FALLBACK). It is unique per process invocation via an atomic
// counter but is not a 128-bit random identifier.
func (u *UseCase) fallbackID() string {
	count := u.fallbackCounter.Add(1)
	return "fallback-" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10) + "-" + strconv.FormatUint(count, 10)
}

// emit 写入一条执行事件；sink 为 nil 或写入失败时静默降级，
// 绝不改变 tools/call 的业务结果（NFR-0107-2）。
func (u *UseCase) emit(ctx context.Context, event domain.ExecutionEvent) {
	if u.sink == nil {
		return
	}
	// A log write failure must never fail the business call (NFR-0107-2).
	_ = u.sink.Emit(ctx, event)
}

func (u *UseCase) emitValidationFailure(ctx context.Context, correlationID, tool string, started time.Time) {
	u.emit(ctx, domain.ExecutionEvent{
		CorrelationID: correlationID,
		Phase:         domain.PhaseValidation,
		Tool:          tool,
		StartedAt:     started,
		DurationMS:    elapsedMS(started),
		ResultStatus:  domain.ResultFailure,
		ErrorCategory: domain.CategoryValidation,
	})
}

// emitUpstreamFailure records the upstream phase event for a failed executor
// call. durationMS is the measured Execute round trip; upstreamStatus is emitted
// only when known (the log sink omits zero).
func (u *UseCase) emitUpstreamFailure(ctx context.Context, correlationID, tool string, started time.Time, category domain.ErrorCategory, upstreamStatus int, durationMS int64) {
	u.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseUpstream,
		Tool:           tool,
		StartedAt:      started,
		DurationMS:     nonNegativeMS(durationMS),
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  category,
		UpstreamStatus: upstreamStatus,
	})
}

// emitResultFailure records the terminal result phase event. Its duration is
// the total call time measured from the Call entry point.
func (u *UseCase) emitResultFailure(ctx context.Context, correlationID, tool string, started time.Time, category domain.ErrorCategory, upstreamStatus int) {
	u.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseResult,
		Tool:           tool,
		StartedAt:      started,
		DurationMS:     elapsedMS(started),
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  category,
		UpstreamStatus: upstreamStatus,
	})
}

// elapsedMS 返回自 started 起的非负毫秒数。
// nonNegativeMS 统一把负值钳制为 0，保证日志字段 duration_ms 合法。
func elapsedMS(started time.Time) int64 {
	return nonNegativeMS(time.Since(started).Milliseconds())
}

func nonNegativeMS(durationMS int64) int64 {
	if durationMS < 0 {
		return 0
	}
	return durationMS
}

// validateToolBindings enforces the bidirectional property/binding invariant
// described in module-interfaces-v0.1.md §2.1 and DD-v0.1.md §5.4.
func validateToolBindings(tool domain.ToolView) error {
	names := make(map[string]struct{}, len(tool.Bindings))
	for _, binding := range tool.Bindings {
		if binding.Name == "" {
			return internalError("tool binding name is empty")
		}
		if _, duplicate := names[binding.Name]; duplicate {
			return internalError("tool binding names must be unique")
		}
		switch binding.In {
		case domain.InPath, domain.InQuery, domain.InHeader, domain.InBody:
		case domain.InCookie:
			return internalError("tool binding location cookie is not supported")
		default:
			return internalError("tool binding location is invalid")
		}
		names[binding.Name] = struct{}{}
	}

	properties, err := schemaPropertyNames(tool.InputSchema)
	if err != nil {
		return err
	}
	if len(properties) != len(names) {
		return internalError("tool input schema properties and bindings must match")
	}
	for name := range properties {
		if _, ok := names[name]; !ok {
			return internalError("tool input schema property has no binding")
		}
	}
	for name := range names {
		if _, ok := properties[name]; !ok {
			return internalError("tool binding has no input schema property")
		}
	}
	return nil
}

func schemaPropertyNames(schema domain.JSONSchemaObject) (map[string]struct{}, error) {
	raw, ok := schema["properties"]
	if !ok || raw == nil {
		return map[string]struct{}{}, nil
	}
	var properties map[string]any
	switch typed := raw.(type) {
	case domain.JSONSchemaObject:
		properties = map[string]any(typed)
	case map[string]any:
		properties = typed
	default:
		return nil, internalError("tool input schema properties must be an object")
	}

	names := make(map[string]struct{}, len(properties))
	for name := range properties {
		names[name] = struct{}{}
	}
	return names, nil
}

// validateArguments validates args against the published input schema. A nil
// args value is treated as an empty object. Error messages only reference
// schema-side property names and constraints: client values and unknown extra
// field names are never echoed (T-0105-2/T-0105-5).
func validateArguments(schema domain.JSONSchemaObject, args map[string]any) *domain.GatewayError {
	if args == nil {
		args = map[string]any{}
	}
	return validateSchemaValue(map[string]any(schema), args, "")
}

// validateSchemaValue implements the v0.1 subset of JSON Schema keywords:
// type, properties, required, additionalProperties (only an explicit false
// rejects), items, enum, minimum and maximum. description/format are ignored;
// format is never strictly validated (R-11).
func validateSchemaValue(schema map[string]any, value any, propertyPath string) *domain.GatewayError {
	if schema == nil {
		return nil
	}

	if schemaType, ok := schema["type"].(string); ok {
		if err := validateType(schemaType, value, propertyPath); err != nil {
			return err
		}
	}

	if allowed, ok := schema["enum"].([]any); ok {
		if !matchesEnum(value, allowed) {
			return invalidArguments(propertyLabel(propertyPath, "must be one of the allowed values"))
		}
	}

	if number, ok := numericValue(value); ok {
		if minimum, ok := numericValue(schema["minimum"]); ok && number < minimum {
			return invalidArguments(propertyLabel(propertyPath, "must be greater than or equal to the minimum"))
		}
		if maximum, ok := numericValue(schema["maximum"]); ok && number > maximum {
			return invalidArguments(propertyLabel(propertyPath, "must be less than or equal to the maximum"))
		}
	}

	if object, ok := value.(map[string]any); ok {
		if err := validateObject(schema, object, propertyPath); err != nil {
			return err
		}
	}

	if items, ok := asSchemaObject(schema["items"]); ok {
		if elements, ok := sliceValues(value); ok {
			for _, element := range elements {
				if err := validateSchemaValue(items, element, propertyPath); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func validateType(schemaType string, value any, propertyPath string) *domain.GatewayError {
	switch schemaType {
	case "string":
		if _, ok := value.(string); !ok {
			return invalidArguments(propertyLabel(propertyPath, "must be a string"))
		}
	case "integer":
		if !isInteger(value) {
			return invalidArguments(propertyLabel(propertyPath, "must be an integer"))
		}
	case "number":
		if _, ok := numericValue(value); !ok {
			return invalidArguments(propertyLabel(propertyPath, "must be a number"))
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return invalidArguments(propertyLabel(propertyPath, "must be a boolean"))
		}
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return invalidArguments(propertyLabel(propertyPath, "must be an object"))
		}
	case "array":
		if _, ok := sliceValues(value); !ok {
			return invalidArguments(propertyLabel(propertyPath, "must be an array"))
		}
	}
	return nil
}

func validateObject(schema map[string]any, object map[string]any, propertyPath string) *domain.GatewayError {
	properties, _ := asProperties(schema["properties"])

	for _, name := range requiredNames(schema["required"]) {
		if _, present := object[name]; !present {
			return invalidArguments("property " + strconv.Quote(joinProperty(propertyPath, name)) + " is required")
		}
	}

	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value, present := object[name]
		if !present {
			continue
		}
		if err := validateSchemaValue(properties[name], value, joinProperty(propertyPath, name)); err != nil {
			return err
		}
	}

	if additional, ok := schema["additionalProperties"].(bool); ok && !additional {
		for name := range object {
			if _, known := properties[name]; !known {
				// The unknown field name is intentionally not included.
				return invalidArguments("unexpected additional argument")
			}
		}
	}

	return nil
}

func requiredNames(raw any) []string {
	switch typed := raw.(type) {
	case []any:
		names := make([]string, 0, len(typed))
		for _, value := range typed {
			if name, ok := value.(string); ok {
				names = append(names, name)
			}
		}
		return names
	case []string:
		return typed
	default:
		return nil
	}
}

func asProperties(raw any) (map[string]map[string]any, bool) {
	var source map[string]any
	switch typed := raw.(type) {
	case domain.JSONSchemaObject:
		source = map[string]any(typed)
	case map[string]any:
		source = typed
	default:
		return nil, false
	}

	properties := make(map[string]map[string]any, len(source))
	for name, value := range source {
		if schema, ok := asSchemaObject(value); ok {
			properties[name] = schema
		} else {
			properties[name] = nil
		}
	}
	return properties, true
}

func asSchemaObject(raw any) (map[string]any, bool) {
	switch typed := raw.(type) {
	case domain.JSONSchemaObject:
		return map[string]any(typed), true
	case map[string]any:
		return typed, true
	default:
		return nil, false
	}
}

func sliceValues(value any) ([]any, bool) {
	switch typed := value.(type) {
	case []any:
		return typed, true
	case []string:
		out := make([]any, len(typed))
		for index, element := range typed {
			out[index] = element
		}
		return out, true
	default:
		return nil, false
	}
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return number, true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return 0, false
		}
		return typed, true
	case float32:
		number := float64(typed)
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return 0, false
		}
		return number, true
	case int:
		return float64(typed), true
	case int8:
		return float64(typed), true
	case int16:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case uint:
		return float64(typed), true
	case uint8:
		return float64(typed), true
	case uint16:
		return float64(typed), true
	case uint32:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func isInteger(value any) bool {
	switch typed := value.(type) {
	case json.Number:
		// Prefer the exact int64 path so integers above 2^53 stay exact. Only
		// decimal/exponent forms fall back to float64, where values above 2^53
		// may lose precision (documented limitation).
		if _, err := typed.Int64(); err == nil {
			return true
		}
		number, ok := numericValue(typed)
		if !ok {
			return false
		}
		return math.Trunc(number) == number
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return false
		}
		return math.Trunc(typed) == typed
	case float32:
		number := float64(typed)
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return false
		}
		return math.Trunc(number) == number
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	default:
		return false
	}
}

func matchesEnum(value any, allowed []any) bool {
	for _, candidate := range allowed {
		if scalarEqual(value, candidate) {
			return true
		}
	}
	return false
}

func scalarEqual(left, right any) bool {
	if leftNumber, ok := numericValue(left); ok {
		if rightNumber, ok := numericValue(right); ok {
			return leftNumber == rightNumber
		}
		return false
	}
	switch typed := left.(type) {
	case string:
		other, ok := right.(string)
		return ok && typed == other
	case bool:
		other, ok := right.(bool)
		return ok && typed == other
	case nil:
		return right == nil
	default:
		return false
	}
}

func propertyLabel(propertyPath, constraint string) string {
	if propertyPath == "" {
		return constraint
	}
	return "property " + strconv.Quote(propertyPath) + " " + constraint
}

func joinProperty(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

func invalidArguments(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  message,
	}
}

// buildExecutionRequest maps validated arguments onto the authoritative
// ExecutionRequest. Path values are mandatory regardless of Required and are
// rejected when they stringify to a non-scalar or escape to "."/".." (CR-0002
// R1/P1). Only In=body bindings are placed in Body, only In=query in Query.
func buildExecutionRequest(tool domain.ToolView, op domain.Operation, args map[string]any, baseURL string) (ports.ExecutionRequest, error) {
	if args == nil {
		args = map[string]any{}
	}

	request := ports.ExecutionRequest{
		Method:       op.Method,
		BaseURL:      baseURL,
		PathTemplate: op.Path,
	}

	for _, binding := range tool.Bindings {
		switch binding.In {
		case domain.InPath:
			value, present := args[binding.Name]
			if !present {
				return request, invalidArguments("property " + strconv.Quote(binding.Name) + " is required")
			}
			pathValue, ok := stringifyScalar(value)
			if !ok {
				return request, invalidArguments("property " + strconv.Quote(binding.Name) + " must be a scalar value")
			}
			escaped := url.PathEscape(pathValue)
			if escaped == "." || escaped == ".." {
				return request, invalidArguments("property " + strconv.Quote(binding.Name) + " must not be a dot path segment")
			}
			if request.PathValues == nil {
				request.PathValues = make(map[string]string)
			}
			request.PathValues[binding.Name] = pathValue
		case domain.InQuery:
			if value, present := args[binding.Name]; present {
				if request.Query == nil {
					request.Query = make(map[string]any)
				}
				request.Query[binding.Name] = value
			}
		case domain.InHeader:
			if value, present := args[binding.Name]; present {
				headerValue, ok := stringifyScalar(value)
				if !ok {
					return request, invalidArguments("property " + strconv.Quote(binding.Name) + " must be a scalar value")
				}
				if request.Headers == nil {
					request.Headers = make(map[string]string)
				}
				request.Headers[binding.Name] = headerValue
			}
		case domain.InBody:
			if value, present := args[binding.Name]; present {
				if request.Body == nil {
					request.Body = make(map[string]any)
				}
				request.Body[binding.Name] = value
			}
		}
	}

	// Group bindings by location without aliasing or modifying the ToolView's
	// slice.
	for _, binding := range tool.Bindings {
		switch binding.In {
		case domain.InPath:
			request.PathBindings = append(request.PathBindings, binding)
		case domain.InQuery:
			request.QueryBindings = append(request.QueryBindings, binding)
		case domain.InHeader:
			request.HeaderBindings = append(request.HeaderBindings, binding)
		case domain.InBody:
			request.BodyBindings = append(request.BodyBindings, binding)
		}
	}

	return request, nil
}

// stringifyScalar renders a JSON scalar for a path or header value. json.Number
// keeps its exact literal; float64 uses the shortest decimal representation.
// null, arrays and objects are rejected.
func stringifyScalar(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case bool:
		return strconv.FormatBool(typed), true
	case json.Number:
		return typed.String(), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32), true
	case int:
		return strconv.Itoa(typed), true
	case int8:
		return strconv.FormatInt(int64(typed), 10), true
	case int16:
		return strconv.FormatInt(int64(typed), 10), true
	case int32:
		return strconv.FormatInt(int64(typed), 10), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case uint:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint8:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint16:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint32:
		return strconv.FormatUint(uint64(typed), 10), true
	case uint64:
		return strconv.FormatUint(typed, 10), true
	default:
		return "", false
	}
}

// encodeCallResult renders the stable text payload:
//
//	non-empty: {"status":<code>,"body":<body>}
//	empty:     {"status":<code>,"body":null,"empty":true}
//
// json.Marshal of the fixed struct keeps field order deterministic; Body is
// encoded by encoding/json, which sorts object keys.
func encodeCallResult(result ports.ExecutionResult) ([]Content, error) {
	return encodeCallResultBody(result, result.Body)
}

// encodeCallResultBody renders the same stable envelope as encodeCallResult
// while substituting the body produced by runtime output mapping
// (CR-V02-0009). Empty results keep the null body / empty:true envelope.
func encodeCallResultBody(result ports.ExecutionResult, mappedBody any) ([]Content, error) {
	type envelope struct {
		Status int  `json:"status"`
		Body   any  `json:"body"`
		Empty  bool `json:"empty,omitempty"`
	}

	var body any
	if !result.Empty {
		body = mappedBody
	}
	payload, err := json.Marshal(envelope{
		Status: result.StatusCode,
		Body:   body,
		Empty:  result.Empty,
	})
	if err != nil {
		return nil, internalError("cannot encode tool result")
	}
	return []Content{{Type: "text", Text: string(payload)}}, nil
}
