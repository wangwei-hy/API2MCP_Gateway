package toolcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// --- fakes -----------------------------------------------------------------

type callFakeExecutor struct {
	mu       sync.Mutex
	requests []ports.ExecutionRequest
	result   ports.ExecutionResult
	err      error
}

func (f *callFakeExecutor) Execute(_ context.Context, req ports.ExecutionRequest) (ports.ExecutionResult, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	if f.err != nil {
		return ports.ExecutionResult{}, f.err
	}
	return f.result, nil
}

func (f *callFakeExecutor) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *callFakeExecutor) last() ports.ExecutionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return ports.ExecutionRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *callFakeExecutor) all() []ports.ExecutionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.ExecutionRequest, len(f.requests))
	copy(out, f.requests)
	return out
}

type callRecordingSink struct {
	mu     sync.Mutex
	events []domain.ExecutionEvent
	err    error
}

func (s *callRecordingSink) Emit(_ context.Context, event domain.ExecutionEvent) error {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	return s.err
}

func (s *callRecordingSink) snapshot() []domain.ExecutionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.ExecutionEvent, len(s.events))
	copy(out, s.events)
	return out
}

type callFakeCorrelation struct {
	mu      sync.Mutex
	next    int
	err     error
	emptyID bool
}

func (c *callFakeCorrelation) NewID() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return "", c.err
	}
	if c.emptyID {
		return "", nil
	}
	c.next++
	return fmt.Sprintf("corr-%03d", c.next), nil
}

// --- helpers ---------------------------------------------------------------

func callBuildCatalog(t *testing.T, ops []domain.Operation, conversions map[string]domain.InputSchemaConversion) *Catalog {
	t.Helper()
	catalog, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog: %v", err)
	}
	return catalog
}

func callSingleOperation(name, method, path string, schema domain.JSONSchemaObject, bindings []domain.PropertyBinding) ([]domain.Operation, map[string]domain.InputSchemaConversion) {
	op := domain.Operation{
		Path:        path,
		Method:      method,
		OperationID: name,
		Summary:     "test tool " + name,
		CountKey:    method + " " + path,
	}
	conversions := map[string]domain.InputSchemaConversion{
		op.CountKey: {JSONSchema: schema, Bindings: bindings},
	}
	return []domain.Operation{op}, conversions
}

func callNewUseCase(t *testing.T, ops []domain.Operation, conversions map[string]domain.InputSchemaConversion, executor ports.ToolExecutor, sink ports.ExecutionEventSink, corr ports.CorrelationSupplier) *UseCase {
	t.Helper()
	catalog := callBuildCatalog(t, ops, conversions)
	useCase, err := NewUseCase(catalog, ops, "http://upstream.test", executor, sink, corr)
	if err != nil {
		t.Fatalf("NewUseCase: %v", err)
	}
	return useCase
}

func callObjectSchema(properties map[string]any, required []string, additionalAllowed bool) domain.JSONSchemaObject {
	props := domain.JSONSchemaObject{}
	for name, schema := range properties {
		props[name] = schema
	}
	schema := domain.JSONSchemaObject{"type": "object", "properties": props}
	if !additionalAllowed {
		schema["additionalProperties"] = false
	}
	if len(required) > 0 {
		requiredList := make([]any, len(required))
		for index, name := range required {
			requiredList[index] = name
		}
		schema["required"] = requiredList
	}
	return schema
}

func callBindings(properties map[string]any, in domain.ParameterIn) []domain.PropertyBinding {
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	// Deterministic order for tests.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	bindings := make([]domain.PropertyBinding, 0, len(names))
	for _, name := range names {
		bindings = append(bindings, domain.PropertyBinding{Name: name, In: in, Required: true})
	}
	return bindings
}

func callRequireGatewayError(t *testing.T, err error, category domain.ErrorCategory, code string) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s/%s, got nil", category, code)
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("expected *domain.GatewayError, got %T: %v", err, err)
	}
	if gatewayErr.Category != category || gatewayErr.Code != code {
		t.Fatalf("category/code = %q/%q, want %q/%q", gatewayErr.Category, gatewayErr.Code, category, code)
	}
	return gatewayErr
}

func callRequireInternal(t *testing.T, err error) {
	t.Helper()
	gatewayErr := callRequireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	if gatewayErr.Message == "" {
		t.Fatal("internal error message must not be empty")
	}
}

func callErrMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// callRequireEventPhases asserts the exact ordered phase sequence.
func callRequireEventPhases(t *testing.T, events []domain.ExecutionEvent, want ...domain.ExecutionPhase) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("events = %d, want %d: %#v", len(events), len(want), events)
	}
	for index, phase := range want {
		if events[index].Phase != phase {
			t.Fatalf("event[%d].phase = %q, want %q (events=%#v)", index, events[index].Phase, phase, events)
		}
	}
}

// callRequireSharedCorrelation asserts every event carries the same non-empty
// correlation ID and returns it (T-0107-1 / T-ARCH-SEQ-2 evidence).
func callRequireSharedCorrelation(t *testing.T, events []domain.ExecutionEvent) string {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("no events to correlate")
	}
	id := events[0].CorrelationID
	if id == "" {
		t.Fatalf("correlation ID is empty: %#v", events)
	}
	for index, event := range events {
		if event.CorrelationID != id {
			t.Fatalf("event[%d].correlation_id = %q, want %q", index, event.CorrelationID, id)
		}
	}
	return id
}

// callRequireEventTiming asserts started_at is set and duration_ms is never
// negative on every event.
func callRequireEventTiming(t *testing.T, events []domain.ExecutionEvent) {
	t.Helper()
	for index, event := range events {
		if event.StartedAt.IsZero() {
			t.Fatalf("event[%d] has zero started_at: %#v", index, event)
		}
		if event.DurationMS < 0 {
			t.Fatalf("event[%d].duration_ms = %d, want >= 0", index, event.DurationMS)
		}
	}
}

// --- constructor -----------------------------------------------------------

func TestNewUseCaseValidation(t *testing.T) {
	executor := &callFakeExecutor{}
	corr := &callFakeCorrelation{}
	validSchema := callObjectSchema(map[string]any{"id": domain.JSONSchemaObject{"type": "string"}}, nil, false)
	validBindings := []domain.PropertyBinding{{Name: "id", In: domain.InPath, Required: true}}
	validOps, validConvs := callSingleOperation("getThing", "GET", "/things/{id}", validSchema, validBindings)
	validCatalog := callBuildCatalog(t, validOps, validConvs)

	rawCatalog := func(tools ...domain.ToolView) *Catalog {
		byName := make(map[string]int, len(tools))
		for index, tool := range tools {
			byName[tool.Name] = index
		}
		return &Catalog{tools: tools, byName: byName}
	}

	baseOps := []domain.Operation{{Path: "/a", Method: "GET", OperationID: "getA", CountKey: "GET /a"}}
	baseConvs := map[string]domain.InputSchemaConversion{
		"GET /a": {JSONSchema: callObjectSchema(map[string]any{"a": domain.JSONSchemaObject{"type": "string"}}, nil, false), Bindings: []domain.PropertyBinding{{Name: "a", In: domain.InQuery}}},
	}
	baseCatalog := callBuildCatalog(t, baseOps, baseConvs)

	cases := []struct {
		name    string
		catalog *Catalog
		ops     []domain.Operation
		base    string
		exec    ports.ToolExecutor
		sink    ports.ExecutionEventSink
		corr    ports.CorrelationSupplier
	}{
		{name: "nil catalog", catalog: nil, ops: validOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "nil executor", catalog: validCatalog, ops: validOps, base: "http://upstream.test", exec: nil, corr: corr},
		{name: "nil correlation", catalog: validCatalog, ops: validOps, base: "http://upstream.test", exec: executor, corr: nil},
		{name: "empty base url", catalog: validCatalog, ops: validOps, base: "", exec: executor, corr: corr},
		{name: "duplicate count key", catalog: callBuildCatalog(t, nil, nil), ops: []domain.Operation{baseOps[0], baseOps[0]}, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "missing operation", catalog: baseCatalog, ops: nil, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "invalid method", catalog: rawCatalog(domain.ToolView{Name: "putA", OperationKey: "PUT /a"}), ops: []domain.Operation{{Path: "/a", Method: "PUT", OperationID: "putA", CountKey: "PUT /a"}}, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "schema property without binding", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: callObjectSchema(map[string]any{"a": domain.JSONSchemaObject{"type": "string"}}, nil, false)}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "binding without schema property", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: callObjectSchema(nil, nil, false), Bindings: []domain.PropertyBinding{{Name: "a", In: domain.InQuery}}}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "cookie binding", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: callObjectSchema(map[string]any{"a": domain.JSONSchemaObject{"type": "string"}}, nil, false), Bindings: []domain.PropertyBinding{{Name: "a", In: domain.InCookie}}}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "duplicate binding name", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: callObjectSchema(map[string]any{"a": domain.JSONSchemaObject{"type": "string"}}, nil, false), Bindings: []domain.PropertyBinding{{Name: "a", In: domain.InQuery}, {Name: "a", In: domain.InHeader}}}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "empty binding name", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: callObjectSchema(map[string]any{"": domain.JSONSchemaObject{"type": "string"}}, nil, false), Bindings: []domain.PropertyBinding{{Name: "", In: domain.InQuery}}}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "invalid binding location", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: callObjectSchema(map[string]any{"a": domain.JSONSchemaObject{"type": "string"}}, nil, false), Bindings: []domain.PropertyBinding{{Name: "a", In: domain.ParameterIn("form")}}}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "properties not an object", catalog: rawCatalog(domain.ToolView{Name: "getA", OperationKey: "GET /a", InputSchema: domain.JSONSchemaObject{"type": "object", "properties": "bad"}, Bindings: []domain.PropertyBinding{{Name: "a", In: domain.InQuery}}}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
		{name: "name mismatch", catalog: rawCatalog(domain.ToolView{Name: "otherName", OperationKey: "GET /a"}), ops: baseOps, base: "http://upstream.test", exec: executor, corr: corr},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useCase, err := NewUseCase(tc.catalog, tc.ops, tc.base, tc.exec, tc.sink, tc.corr)
			if useCase != nil {
				t.Fatalf("expected nil use case, got %+v", useCase)
			}
			callRequireInternal(t, err)
		})
	}

	// Empty catalog and nil sink are valid; operations may be empty.
	emptyCatalog := callBuildCatalog(t, nil, nil)
	useCase, err := NewUseCase(emptyCatalog, nil, "http://upstream.test", executor, nil, corr)
	if err != nil {
		t.Fatalf("NewUseCase(empty, nil sink): %v", err)
	}
	if useCase == nil || useCase.catalog != emptyCatalog {
		t.Fatalf("unexpected use case: %+v", useCase)
	}
}

// --- initialize / list -----------------------------------------------------

func TestInitializeAndListTools(t *testing.T) {
	executor := &callFakeExecutor{}
	corr := &callFakeCorrelation{}
	schema := callObjectSchema(nil, nil, false)
	ops := []domain.Operation{
		{Path: "/z", Method: "GET", OperationID: "zeta", CountKey: "GET /z"},
		{Path: "/a", Method: "GET", OperationID: "alpha", CountKey: "GET /a"},
	}
	conversions := map[string]domain.InputSchemaConversion{
		"GET /z": {JSONSchema: schema},
		"GET /a": {JSONSchema: schema},
	}
	useCase := callNewUseCase(t, ops, conversions, executor, nil, corr)

	result, err := useCase.Initialize(context.Background(), InitRequest{ProtocolVersion: "9999-01-01"})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if result.ProtocolVersion != ProtocolVersion || result.ServerName != ServerName || result.ServerVersion != ServerVersion {
		t.Fatalf("Initialize = %+v, want fixed constants", result)
	}
	if ProtocolVersion != "2025-06-18" || ServerName != "api2mcp-gateway" || ServerVersion != "v0.1" {
		t.Fatalf("frozen constants changed: %q/%q/%q", ProtocolVersion, ServerName, ServerVersion)
	}

	tools, err := useCase.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "alpha" || tools[1].Name != "zeta" {
		t.Fatalf("ListTools = %#v, want [alpha zeta]", tools)
	}
	tools[0] = domain.ToolView{Name: "tampered"}
	again, err := useCase.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools again: %v", err)
	}
	if again[0].Name != "alpha" {
		t.Fatalf("ListTools result was not a copy: %#v", again)
	}

	// nil context is treated as background.
	if _, err := useCase.ListTools(nil); err != nil {
		t.Fatalf("ListTools(nil): %v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := useCase.ListTools(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListTools(cancelled) error = %v, want context.Canceled", err)
	}
}

// --- unknown tool ----------------------------------------------------------

func TestCallUnknownTool(t *testing.T) {
	executor := &callFakeExecutor{}
	sink := &callRecordingSink{}
	corr := &callFakeCorrelation{}
	schema := callObjectSchema(nil, nil, false)

	// One operation is filtered by a diagnostic marker; its name must still
	// behave as unknown and be absent from tools/list.
	ops := []domain.Operation{
		{Path: "/visible", Method: "GET", OperationID: "visible", CountKey: "GET /visible"},
		{Path: "/filtered", Method: "GET", OperationID: "filteredTool", CountKey: "GET /filtered"},
	}
	conversions := map[string]domain.InputSchemaConversion{
		"GET /visible":  {JSONSchema: schema},
		"GET /filtered": {JSONSchema: schema, Unsupported: []domain.DiagnosticReason{domain.ReasonDuplicatePropertyName}},
	}
	useCase := callNewUseCase(t, ops, conversions, executor, sink, corr)

	for _, name := range []string{"missing", "filteredTool"} {
		sink.events = nil
		result, err := useCase.Call(context.Background(), name, nil)
		if result.Content != nil {
			t.Fatalf("%s: unexpected content %#v", name, result.Content)
		}
		gatewayErr := callRequireGatewayError(t, err, domain.CategoryValidation, domain.CodeUnknownTool)
		if strings.Contains(gatewayErr.Message, name) || strings.Contains(gatewayErr.Error(), name) {
			t.Fatalf("%s: unknown tool error echoed the client name: %q", name, gatewayErr.Error())
		}
		if executor.count() != 0 {
			t.Fatalf("%s: executor was called %d times, want 0", name, executor.count())
		}
		events := sink.snapshot()
		if len(events) != 1 {
			t.Fatalf("%s: events = %d, want 1: %#v", name, len(events), events)
		}
		event := events[0]
		if event.Phase != domain.PhaseValidation || event.ResultStatus != domain.ResultFailure ||
			event.ErrorCategory != domain.CategoryValidation || event.Tool != name {
			t.Fatalf("%s: unexpected event %+v", name, event)
		}
		if event.CorrelationID == "" || event.StartedAt.IsZero() || event.DurationMS < 0 {
			t.Fatalf("%s: invalid event metadata %+v", name, event)
		}
	}
}

// TestReportUnknownTool covers the adapter-side validation event added in
// CR-0005: the transport short-circuits unknown tools before Call, so this
// method is the only producer of the CR-0004 §2.1 "unknown tool" event.
func TestReportUnknownTool(t *testing.T) {
	ops, conversions := callSingleOperation("getThing", "GET", "/things", callObjectSchema(nil, nil, false), nil)
	const unknown = "noSuchTool"

	newUseCase := func(t *testing.T, sink ports.ExecutionEventSink, corr ports.CorrelationSupplier) (*UseCase, *callFakeExecutor) {
		t.Helper()
		executor := &callFakeExecutor{}
		return callNewUseCase(t, ops, conversions, executor, sink, corr), executor
	}

	t.Run("emits one validation failure", func(t *testing.T) {
		sink := &callRecordingSink{}
		useCase, executor := newUseCase(t, sink, &callFakeCorrelation{})
		started := time.Now()

		useCase.ReportUnknownTool(context.Background(), unknown)

		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseValidation)
		event := events[0]
		if event.ResultStatus != domain.ResultFailure {
			t.Fatalf("result_status = %q, want failure", event.ResultStatus)
		}
		if event.ErrorCategory != domain.CategoryValidation {
			t.Fatalf("error_category = %q, want Validation", event.ErrorCategory)
		}
		if event.Tool != unknown {
			t.Fatalf("tool = %q, want %q", event.Tool, unknown)
		}
		if event.CorrelationID != "corr-001" {
			t.Fatalf("correlation_id = %q, want corr-001", event.CorrelationID)
		}
		if event.UpstreamStatus != 0 {
			t.Fatalf("upstream_status = %d, want 0 (absent)", event.UpstreamStatus)
		}
		if event.StartedAt.IsZero() || event.StartedAt.Before(started) {
			t.Fatalf("started_at = %v, want >= %v", event.StartedAt, started)
		}
		callRequireEventTiming(t, events)
		if executor.count() != 0 {
			t.Fatalf("unknown tool reached the executor %d times, want 0", executor.count())
		}
	})

	t.Run("nil context is tolerated", func(t *testing.T) {
		sink := &callRecordingSink{}
		useCase, _ := newUseCase(t, sink, &callFakeCorrelation{})

		useCase.ReportUnknownTool(nil, unknown) //nolint:staticcheck // nil context is an explicit degraded input

		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseValidation)
		callRequireSharedCorrelation(t, events)
	})

	t.Run("correlation supplier failure degrades to a non-empty fallback", func(t *testing.T) {
		for _, corr := range []*callFakeCorrelation{
			{err: errors.New("random source failed")},
			{emptyID: true},
		} {
			sink := &callRecordingSink{}
			useCase, _ := newUseCase(t, sink, corr)

			useCase.ReportUnknownTool(context.Background(), unknown)

			events := sink.snapshot()
			callRequireEventPhases(t, events, domain.PhaseValidation)
			id := callRequireSharedCorrelation(t, events)
			if !strings.HasPrefix(id, "fallback-") || strings.Contains(id, "corr-") {
				t.Fatalf("degraded correlation ID = %q, want fallback- prefix", id)
			}
		}
	})

	t.Run("nil sink does not panic", func(t *testing.T) {
		useCase, executor := newUseCase(t, nil, &callFakeCorrelation{})
		useCase.ReportUnknownTool(context.Background(), unknown)
		if executor.count() != 0 {
			t.Fatalf("executor calls = %d, want 0", executor.count())
		}
	})

	t.Run("sink write failure is swallowed", func(t *testing.T) {
		sink := &callRecordingSink{err: errors.New("log write failed")}
		useCase, _ := newUseCase(t, sink, &callFakeCorrelation{})

		useCase.ReportUnknownTool(context.Background(), unknown)

		// The sink records before returning its error; the method itself has
		// no error channel, so a write failure cannot reach the client.
		if events := sink.snapshot(); len(events) != 1 {
			t.Fatalf("events = %d, want 1: %#v", len(events), events)
		}
	})

	t.Run("concurrent reports keep distinct non-empty IDs", func(t *testing.T) {
		sink := &callRecordingSink{}
		useCase, _ := newUseCase(t, sink, &callFakeCorrelation{})

		const reports = 25
		var wait sync.WaitGroup
		wait.Add(reports)
		for index := 0; index < reports; index++ {
			go func() {
				defer wait.Done()
				useCase.ReportUnknownTool(context.Background(), unknown)
			}()
		}
		wait.Wait()

		events := sink.snapshot()
		if len(events) != reports {
			t.Fatalf("events = %d, want %d", len(events), reports)
		}
		seen := make(map[string]struct{}, reports)
		for _, event := range events {
			if event.CorrelationID == "" {
				t.Fatalf("empty correlation ID in %#v", event)
			}
			seen[event.CorrelationID] = struct{}{}
			if event.Phase != domain.PhaseValidation || event.ResultStatus != domain.ResultFailure ||
				event.ErrorCategory != domain.CategoryValidation || event.Tool != unknown {
				t.Fatalf("unexpected event %+v", event)
			}
		}
		if len(seen) != reports {
			t.Fatalf("distinct correlation IDs = %d, want %d", len(seen), reports)
		}
	})
}

func TestCallContextCancelledBeforeWork(t *testing.T) {
	executor := &callFakeExecutor{}
	sink := &callRecordingSink{}
	corr := &callFakeCorrelation{}
	ops, conversions := callSingleOperation("getThing", "GET", "/things", callObjectSchema(nil, nil, false), nil)
	useCase := callNewUseCase(t, ops, conversions, executor, sink, corr)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := useCase.Call(cancelled, "getThing", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call(cancelled) error = %v, want context.Canceled", err)
	}
	if executor.count() != 0 || len(sink.snapshot()) != 0 {
		t.Fatalf("cancelled call performed work: exec=%d events=%d", executor.count(), len(sink.snapshot()))
	}
}

// --- argument validation ---------------------------------------------------

func callValidationTool(t *testing.T) (*UseCase, *callFakeExecutor, *callRecordingSink, string) {
	t.Helper()
	properties := map[string]any{
		"name":       domain.JSONSchemaObject{"type": "string"},
		"count":      domain.JSONSchemaObject{"type": "integer", "minimum": 0, "maximum": 10},
		"ratio":      domain.JSONSchemaObject{"type": "number", "minimum": 0.5, "maximum": 1.5},
		"active":     domain.JSONSchemaObject{"type": "boolean"},
		"tags":       domain.JSONSchemaObject{"type": "array", "items": domain.JSONSchemaObject{"type": "string"}},
		"kind":       domain.JSONSchemaObject{"type": "string", "enum": []any{"alpha", "beta"}},
		"nested":     domain.JSONSchemaObject{"type": "object", "properties": domain.JSONSchemaObject{"id": domain.JSONSchemaObject{"type": "string"}}, "required": []any{"id"}},
		"created_at": domain.JSONSchemaObject{"type": "string", "format": "date-time"},
	}
	schema := callObjectSchema(properties, []string{"name", "nested"}, false)
	bindings := callBindings(properties, domain.InBody)
	ops, conversions := callSingleOperation("createThing", "POST", "/things", schema, bindings)
	executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 201, Body: map[string]any{"ok": true}}}
	sink := &callRecordingSink{}
	useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
	return useCase, executor, sink, "corr-001"
}

func callValidArgs() map[string]any {
	return map[string]any{
		"name":       "thing",
		"count":      json.Number("5"),
		"ratio":      json.Number("1.0"),
		"active":     true,
		"tags":       []any{"a", "b"},
		"kind":       "alpha",
		"nested":     map[string]any{"id": "nested-id"},
		"created_at": "not-a-real-date",
	}
}

func TestCallArgumentValidationTable(t *testing.T) {
	invalid := []struct {
		name    string
		mutate  func(map[string]any)
		message string
	}{
		{name: "nil args is empty object", mutate: func(args map[string]any) {
			for key := range args {
				delete(args, key)
			}
		}, message: "is required"},
		{name: "missing required", mutate: func(args map[string]any) { delete(args, "name") }, message: "is required"},
		{name: "string type", mutate: func(args map[string]any) { args["name"] = 7 }, message: "must be a string"},
		{name: "integer rejects fraction", mutate: func(args map[string]any) { args["count"] = 3.5 }, message: "must be an integer"},
		{name: "integer rejects number fraction", mutate: func(args map[string]any) { args["count"] = json.Number("3.5") }, message: "must be an integer"},
		{name: "number type", mutate: func(args map[string]any) { args["ratio"] = "1.2" }, message: "must be a number"},
		{name: "boolean type", mutate: func(args map[string]any) { args["active"] = "true" }, message: "must be a boolean"},
		{name: "array type", mutate: func(args map[string]any) { args["tags"] = map[string]any{} }, message: "must be an array"},
		{name: "object type", mutate: func(args map[string]any) { args["nested"] = []any{} }, message: "must be an object"},
		{name: "enum", mutate: func(args map[string]any) { args["kind"] = "gamma" }, message: "allowed values"},
		{name: "minimum", mutate: func(args map[string]any) { args["count"] = -1 }, message: "minimum"},
		{name: "maximum", mutate: func(args map[string]any) { args["count"] = 11 }, message: "maximum"},
		{name: "number maximum", mutate: func(args map[string]any) { args["ratio"] = 2.0 }, message: "maximum"},
		{name: "items", mutate: func(args map[string]any) { args["tags"] = []any{"a", 7} }, message: "must be a string"},
		{name: "nested required", mutate: func(args map[string]any) { args["nested"] = map[string]any{} }, message: "nested.id"},
		{name: "nested type", mutate: func(args map[string]any) { args["nested"] = map[string]any{"id": 1} }, message: "nested.id"},
		{name: "additional property", mutate: func(args map[string]any) { args["extra"] = true }, message: "additional"},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			useCase, executor, sink, _ := callValidationTool(t)
			args := callValidArgs()
			tc.mutate(args)
			result, err := useCase.Call(context.Background(), "createThing", args)
			if result.Content != nil {
				t.Fatalf("unexpected content: %#v", result.Content)
			}
			gatewayErr := callRequireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
			if !strings.Contains(gatewayErr.Message, tc.message) {
				t.Fatalf("message = %q, want substring %q", gatewayErr.Message, tc.message)
			}
			if executor.count() != 0 {
				t.Fatalf("executor called %d times, want 0", executor.count())
			}
			events := sink.snapshot()
			if len(events) != 1 || events[0].Phase != domain.PhaseValidation ||
				events[0].ResultStatus != domain.ResultFailure ||
				events[0].ErrorCategory != domain.CategoryValidation {
				t.Fatalf("events = %#v, want one validation failure", events)
			}
		})
	}

	// args == nil is treated as an empty object (required fields then fail).
	useCase, executor, sink, _ := callValidationTool(t)
	if _, err := useCase.Call(context.Background(), "createThing", nil); err == nil {
		t.Fatal("nil args with required fields must fail")
	}
	if executor.count() != 0 || len(sink.snapshot()) != 1 {
		t.Fatalf("nil args performed work: exec=%d events=%d", executor.count(), len(sink.snapshot()))
	}

	valid := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "all valid", mutate: func(map[string]any) {}},
		{name: "format is not validated", mutate: func(args map[string]any) { args["created_at"] = "still-not-a-date"; args["kind"] = "beta" }},
		{name: "float integer is accepted", mutate: func(args map[string]any) { args["count"] = 3.0 }},
		{name: "json integer is accepted", mutate: func(args map[string]any) { args["count"] = json.Number("10") }},
		{name: "nested extra property is allowed", mutate: func(args map[string]any) { args["nested"] = map[string]any{"id": "x", "extra": "allowed"} }},
		{name: "empty array is accepted", mutate: func(args map[string]any) { args["tags"] = []any{} }},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			useCase, executor, sink, _ := callValidationTool(t)
			args := callValidArgs()
			tc.mutate(args)
			result, err := useCase.Call(context.Background(), "createThing", args)
			if err != nil {
				t.Fatalf("Call: %v", err)
			}
			if len(result.Content) != 1 || result.Content[0].Type != "text" {
				t.Fatalf("result = %#v, want one text content", result)
			}
			if executor.count() != 1 {
				t.Fatalf("executor called %d times, want 1", executor.count())
			}
			events := sink.snapshot()
			callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
			callRequireSharedCorrelation(t, events)
			callRequireEventTiming(t, events)
			if events[0].ResultStatus != domain.ResultSuccess {
				t.Fatalf("mcp event = %+v, want success", events[0])
			}
			if events[1].ResultStatus != domain.ResultSuccess || events[1].UpstreamStatus != 201 ||
				events[1].ErrorCategory != "" {
				t.Fatalf("upstream event = %+v, want success/201", events[1])
			}
			if events[2].ResultStatus != domain.ResultSuccess || events[2].UpstreamStatus != 201 ||
				events[2].ErrorCategory != "" {
				t.Fatalf("result event = %+v, want success/201", events[2])
			}
		})
	}
}

func TestValidationErrorsDoNotEchoClientValues(t *testing.T) {
	useCase, executor, _, _ := callValidationTool(t)

	cases := []map[string]any{
		{"name": "SUPER_SECRET_NAME", "count": "SUPER_SECRET_COUNT", "nested": map[string]any{"id": "x"}},
		{"name": "n", "count": 1, "kind": "SUPER_SECRET_ENUM", "nested": map[string]any{"id": "x"}},
		{"name": "n", "count": 1, "nested": map[string]any{"id": "x"}, "SUPER_SECRET_EXTRA": "SUPER_SECRET_VALUE"},
	}
	for index, args := range cases {
		_, err := useCase.Call(context.Background(), "createThing", args)
		message := callErrMsg(err)
		for _, sentinel := range []string{"SUPER_SECRET_NAME", "SUPER_SECRET_COUNT", "SUPER_SECRET_ENUM", "SUPER_SECRET_EXTRA", "SUPER_SECRET_VALUE"} {
			if strings.Contains(message, sentinel) {
				t.Fatalf("case %d: error echoed client data %q: %q", index, sentinel, message)
			}
		}
	}
	if executor.count() != 0 {
		t.Fatalf("executor called %d times, want 0", executor.count())
	}
}

// --- request assembly ------------------------------------------------------

func TestCallPathValuesAndNumericFidelity(t *testing.T) {
	properties := map[string]any{
		"id":    domain.JSONSchemaObject{"type": "integer"},
		"n":     domain.JSONSchemaObject{"type": "integer"},
		"ratio": domain.JSONSchemaObject{"type": "number"},
		"flag":  domain.JSONSchemaObject{"type": "boolean"},
	}
	schema := callObjectSchema(properties, []string{"id"}, false)
	bindings := []domain.PropertyBinding{
		{Name: "id", In: domain.InPath, Required: true},
		{Name: "n", In: domain.InQuery},
		{Name: "ratio", In: domain.InPath},
		{Name: "flag", In: domain.InHeader},
	}
	ops, conversions := callSingleOperation("getThing", "GET", "/things/{id}/{ratio}", schema, bindings)
	executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200, Body: map[string]any{}}}
	useCase := callNewUseCase(t, ops, conversions, executor, nil, &callFakeCorrelation{})

	large := json.Number("9007199254740993")
	_, err := useCase.Call(context.Background(), "getThing", map[string]any{
		"id":    large,
		"n":     large,
		"ratio": 3.0,
		"flag":  true,
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	request := executor.last()
	if request.PathValues["id"] != "9007199254740993" {
		t.Fatalf("PathValues[id] = %q, want exact literal", request.PathValues["id"])
	}
	if request.PathValues["ratio"] != "3" {
		t.Fatalf("PathValues[ratio] = %q, want %q", request.PathValues["ratio"], "3")
	}
	if request.Headers["flag"] != "true" {
		t.Fatalf("Headers[flag] = %q, want true", request.Headers["flag"])
	}
	if request.Query["n"] != large {
		t.Fatalf("Query[n] = %#v, want json.Number literal %q", request.Query["n"], large.String())
	}
	if number, ok := request.Query["n"].(json.Number); !ok || number.String() != large.String() {
		t.Fatalf("Query[n] lost its literal: %#v", request.Query["n"])
	}
}

func TestCallRejectsInvalidPathValues(t *testing.T) {
	cases := []struct {
		name        string
		valueSchema domain.JSONSchemaObject
		value       any
		required    []string
	}{
		{name: "dot", valueSchema: domain.JSONSchemaObject{"type": "string"}, value: "."},
		{name: "dot dot", valueSchema: domain.JSONSchemaObject{"type": "string"}, value: ".."},
		{name: "array", valueSchema: domain.JSONSchemaObject{"type": "array", "items": domain.JSONSchemaObject{"type": "string"}}, value: []any{"x"}},
		{name: "object", valueSchema: domain.JSONSchemaObject{"type": "object"}, value: map[string]any{"a": "b"}},
		{name: "null", valueSchema: domain.JSONSchemaObject{}, value: nil},
		{name: "missing unrequired", valueSchema: domain.JSONSchemaObject{"type": "string"}, value: nil, required: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			properties := map[string]any{"id": tc.valueSchema}
			schema := callObjectSchema(properties, tc.required, false)
			bindings := []domain.PropertyBinding{{Name: "id", In: domain.InPath}}
			ops, conversions := callSingleOperation("getThing", "GET", "/things/{id}", schema, bindings)
			executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
			sink := &callRecordingSink{}
			useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})

			args := map[string]any{}
			if tc.name != "missing unrequired" {
				args["id"] = tc.value
			}
			_, err := useCase.Call(context.Background(), "getThing", args)
			callRequireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
			if executor.count() != 0 {
				t.Fatalf("executor called %d times, want 0", executor.count())
			}
			if events := sink.snapshot(); len(events) != 1 || events[0].Phase != domain.PhaseValidation {
				t.Fatalf("events = %#v, want one validation failure", events)
			}
		})
	}
}

func TestCallBuildsFourBindingGroups(t *testing.T) {
	properties := map[string]any{
		"id":          domain.JSONSchemaObject{"type": "string"},
		"q":           domain.JSONSchemaObject{"type": "array", "items": domain.JSONSchemaObject{"type": "string"}},
		"X-Trace-Tag": domain.JSONSchemaObject{"type": "integer"},
		"payload":     domain.JSONSchemaObject{"type": "object", "properties": domain.JSONSchemaObject{"a": domain.JSONSchemaObject{"type": "string"}}},
	}
	schema := callObjectSchema(properties, []string{"id", "payload"}, false)
	bindings := []domain.PropertyBinding{
		{Name: "id", In: domain.InPath, Required: true},
		{Name: "q", In: domain.InQuery},
		{Name: "X-Trace-Tag", In: domain.InHeader},
		{Name: "payload", In: domain.InBody, Required: true},
	}
	ops, conversions := callSingleOperation("updateItem", "POST", "/items/{id}", schema, bindings)
	executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"ok": true}}}
	useCase := callNewUseCase(t, ops, conversions, executor, nil, &callFakeCorrelation{})

	payload := map[string]any{"a": "value"}
	_, err := useCase.Call(context.Background(), "updateItem", map[string]any{
		"id":          "42",
		"q":           []any{"one", "two"},
		"X-Trace-Tag": json.Number("9007199254740993"),
		"payload":     payload,
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}

	request := executor.last()
	if request.Method != "POST" || request.BaseURL != "http://upstream.test" || request.PathTemplate != "/items/{id}" {
		t.Fatalf("request header fields = %#v", request)
	}
	if !reflect.DeepEqual(request.PathValues, map[string]string{"id": "42"}) {
		t.Fatalf("PathValues = %#v", request.PathValues)
	}
	if len(request.Query) != 1 || !reflect.DeepEqual(request.Query["q"], []any{"one", "two"}) {
		t.Fatalf("Query = %#v, want only q", request.Query)
	}
	if _, present := request.Query["id"]; present {
		t.Fatal("path value leaked into Query")
	}
	if !reflect.DeepEqual(request.Headers, map[string]string{"X-Trace-Tag": "9007199254740993"}) {
		t.Fatalf("Headers = %#v", request.Headers)
	}
	if len(request.Body) != 1 || !reflect.DeepEqual(request.Body["payload"], payload) {
		t.Fatalf("Body = %#v, want only payload", request.Body)
	}
	if _, present := request.Body["id"]; present {
		t.Fatal("path value leaked into Body")
	}
	if len(request.PathBindings) != 1 || request.PathBindings[0].Name != "id" {
		t.Fatalf("PathBindings = %#v", request.PathBindings)
	}
	if len(request.QueryBindings) != 1 || request.QueryBindings[0].Name != "q" {
		t.Fatalf("QueryBindings = %#v", request.QueryBindings)
	}
	if len(request.HeaderBindings) != 1 || request.HeaderBindings[0].Name != "X-Trace-Tag" {
		t.Fatalf("HeaderBindings = %#v", request.HeaderBindings)
	}
	if len(request.BodyBindings) != 1 || request.BodyBindings[0].Name != "payload" {
		t.Fatalf("BodyBindings = %#v", request.BodyBindings)
	}

	// The ToolView's binding slice must not be aliased or modified.
	original, _ := useCase.catalog.Lookup("updateItem")
	if len(original.Bindings) != 4 {
		t.Fatalf("catalog bindings were modified: %#v", original.Bindings)
	}
	request.PathBindings[0].Name = "tampered"
	if again, _ := useCase.catalog.Lookup("updateItem"); again.Bindings[0].Name != "id" {
		t.Fatalf("request aliases the catalog binding slice: %#v", again.Bindings)
	}
}

func TestCallWithoutBodyBindingsLeavesBodyNil(t *testing.T) {
	properties := map[string]any{"q": domain.JSONSchemaObject{"type": "string"}}
	schema := callObjectSchema(properties, nil, false)
	bindings := []domain.PropertyBinding{{Name: "q", In: domain.InQuery}}
	ops, conversions := callSingleOperation("listThings", "GET", "/things", schema, bindings)
	executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
	useCase := callNewUseCase(t, ops, conversions, executor, nil, &callFakeCorrelation{})

	if _, err := useCase.Call(context.Background(), "listThings", map[string]any{"q": "x"}); err != nil {
		t.Fatalf("Call: %v", err)
	}
	request := executor.last()
	if request.Body != nil {
		t.Fatalf("Body = %#v, want nil", request.Body)
	}
	if request.PathValues != nil || request.Headers != nil {
		t.Fatalf("unexpected maps: path=%#v headers=%#v", request.PathValues, request.Headers)
	}
	if len(request.PathBindings) != 0 || len(request.HeaderBindings) != 0 || len(request.BodyBindings) != 0 {
		t.Fatalf("unexpected binding groups: %#v", request)
	}
}

// --- executor errors and results ------------------------------------------

func TestCallExecutorErrorMapping(t *testing.T) {
	ops, conversions := callSingleOperation("getThing", "GET", "/things", callObjectSchema(nil, nil, false), nil)

	t.Run("gateway error passthrough", func(t *testing.T) {
		gatewayErr := &domain.GatewayError{
			Category:       domain.CategoryUpstream,
			Code:           domain.CodeUpstreamHTTPStatus,
			Message:        "upstream HTTP status",
			UpstreamStatus: 503,
		}
		executor := &callFakeExecutor{err: gatewayErr}
		sink := &callRecordingSink{}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		_, err := useCase.Call(context.Background(), "getThing", nil)
		if err != gatewayErr {
			t.Fatalf("error was wrapped: got %#v want the original pointer %#v", err, gatewayErr)
		}
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		callRequireSharedCorrelation(t, events)
		callRequireEventTiming(t, events)
		if events[0].ResultStatus != domain.ResultSuccess {
			t.Fatalf("mcp event = %+v, want success", events[0])
		}
		for index := 1; index < len(events); index++ {
			if events[index].ResultStatus != domain.ResultFailure ||
				events[index].ErrorCategory != domain.CategoryUpstream ||
				events[index].UpstreamStatus != 503 {
				t.Fatalf("event[%d] = %+v, want failure Upstream/503", index, events[index])
			}
		}
	})

	t.Run("generic error becomes internal", func(t *testing.T) {
		executor := &callFakeExecutor{err: errors.New("BOOM_SECRET_INTERNAL_DETAIL")}
		sink := &callRecordingSink{}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		_, err := useCase.Call(context.Background(), "getThing", nil)
		gatewayErr := callRequireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if strings.Contains(gatewayErr.Message, "BOOM_SECRET_INTERNAL_DETAIL") {
			t.Fatalf("internal error leaked the original error: %q", gatewayErr.Message)
		}
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		callRequireSharedCorrelation(t, events)
		callRequireEventTiming(t, events)
		for index := 1; index < len(events); index++ {
			if events[index].ResultStatus != domain.ResultFailure ||
				events[index].ErrorCategory != domain.CategoryInternal {
				t.Fatalf("event[%d] = %+v, want failure Internal", index, events[index])
			}
		}
	})

	for _, contextErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run("context "+contextErr.Error(), func(t *testing.T) {
			executor := &callFakeExecutor{err: contextErr}
			sink := &callRecordingSink{}
			useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
			_, err := useCase.Call(context.Background(), "getThing", nil)
			if !errors.Is(err, contextErr) {
				t.Fatalf("error = %v, want %v", err, contextErr)
			}
			if executor.count() != 1 {
				t.Fatalf("executor calls = %d, want 1 (no retry)", executor.count())
			}
			events := sink.snapshot()
			callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
			callRequireSharedCorrelation(t, events)
			callRequireEventTiming(t, events)
			for index := 1; index < len(events); index++ {
				if events[index].ResultStatus != domain.ResultFailure ||
					events[index].ErrorCategory != domain.CategoryUpstream ||
					events[index].UpstreamStatus != 0 {
					t.Fatalf("event[%d] = %+v, want failure Upstream without status", index, events[index])
				}
			}
		})
	}
}

func TestCallResultEnvelope(t *testing.T) {
	ops, conversions := callSingleOperation("getThing", "GET", "/things", callObjectSchema(nil, nil, false), nil)
	cases := []struct {
		name   string
		result ports.ExecutionResult
		text   string
	}{
		{name: "json body", result: ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"id": "7"}}, text: `{"status":200,"body":{"id":"7"}}`},
		{name: "nil body", result: ports.ExecutionResult{StatusCode: 200, Body: nil}, text: `{"status":200,"body":null}`},
		{name: "empty", result: ports.ExecutionResult{StatusCode: 204, Body: nil, Empty: true}, text: `{"status":204,"body":null,"empty":true}`},
		{name: "sorted object keys", result: ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"b": 2, "a": 1}}, text: `{"status":200,"body":{"a":1,"b":2}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			executor := &callFakeExecutor{result: tc.result}
			useCase := callNewUseCase(t, ops, conversions, executor, nil, &callFakeCorrelation{})
			result, err := useCase.Call(context.Background(), "getThing", nil)
			if err != nil {
				t.Fatalf("Call: %v", err)
			}
			if len(result.Content) != 1 || result.Content[0].Type != "text" || result.Content[0].Text != tc.text {
				t.Fatalf("result = %#v, want text %q", result.Content, tc.text)
			}
		})
	}

	t.Run("unencodable body", func(t *testing.T) {
		executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"bad": func() {}}}}
		useCase := callNewUseCase(t, ops, conversions, executor, nil, &callFakeCorrelation{})
		_, err := useCase.Call(context.Background(), "getThing", nil)
		callRequireInternal(t, err)
	})
}

// --- events and correlation ------------------------------------------------

func TestCallEventSemantics(t *testing.T) {
	ops, conversions := callSingleOperation("getThing", "GET", "/things", callObjectSchema(nil, nil, false), nil)

	t.Run("success emits mcp upstream result", func(t *testing.T) {
		executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
		sink := &callRecordingSink{}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		started := time.Now()
		if _, err := useCase.Call(context.Background(), "getThing", nil); err != nil {
			t.Fatalf("Call: %v", err)
		}
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		if id := callRequireSharedCorrelation(t, events); id != "corr-001" {
			t.Fatalf("correlation = %q, want corr-001", id)
		}
		callRequireEventTiming(t, events)
		for index, event := range events {
			if event.Tool != "getThing" || event.ResultStatus != domain.ResultSuccess ||
				event.ErrorCategory != "" {
				t.Fatalf("event[%d] = %+v, want success without category", index, event)
			}
			if event.StartedAt.Before(started) {
				t.Fatalf("event[%d].started_at = %v, want >= call start %v", index, event.StartedAt, started)
			}
		}
		if events[1].UpstreamStatus != 200 || events[2].UpstreamStatus != 200 {
			t.Fatalf("upstream status = %d/%d, want 200/200", events[1].UpstreamStatus, events[2].UpstreamStatus)
		}
	})

	t.Run("upstream http status emits three failures", func(t *testing.T) {
		gatewayErr := &domain.GatewayError{
			Category:       domain.CategoryUpstream,
			Code:           domain.CodeUpstreamHTTPStatus,
			Message:        "upstream HTTP status",
			UpstreamStatus: 503,
		}
		executor := &callFakeExecutor{err: gatewayErr}
		sink := &callRecordingSink{}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		_, err := useCase.Call(context.Background(), "getThing", nil)
		if err != gatewayErr {
			t.Fatalf("error = %#v, want original GatewayError", err)
		}
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		callRequireSharedCorrelation(t, events)
		callRequireEventTiming(t, events)
		for index := 1; index < len(events); index++ {
			if events[index].ResultStatus != domain.ResultFailure ||
				events[index].ErrorCategory != domain.CategoryUpstream ||
				events[index].UpstreamStatus != 503 {
				t.Fatalf("event[%d] = %+v, want failure Upstream/503", index, events[index])
			}
		}
	})

	t.Run("upstream gateway error without status omits it", func(t *testing.T) {
		gatewayErr := &domain.GatewayError{
			Category: domain.CategoryUpstream,
			Code:     domain.CodeUpstreamTimeout,
			Message:  "upstream timeout",
		}
		executor := &callFakeExecutor{err: gatewayErr}
		sink := &callRecordingSink{}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		_, err := useCase.Call(context.Background(), "getThing", nil)
		if err != gatewayErr {
			t.Fatalf("error = %#v, want original GatewayError", err)
		}
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		callRequireSharedCorrelation(t, events)
		callRequireEventTiming(t, events)
		for index := 1; index < len(events); index++ {
			if events[index].ResultStatus != domain.ResultFailure ||
				events[index].ErrorCategory != domain.CategoryUpstream ||
				events[index].UpstreamStatus != 0 {
				t.Fatalf("event[%d] = %+v, want failure Upstream without status", index, events[index])
			}
		}
	})

	t.Run("encoding failure emits internal result", func(t *testing.T) {
		executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"bad": func() {}}}}
		sink := &callRecordingSink{}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		_, err := useCase.Call(context.Background(), "getThing", nil)
		callRequireInternal(t, err)
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		callRequireSharedCorrelation(t, events)
		callRequireEventTiming(t, events)
		if events[1].ResultStatus != domain.ResultSuccess || events[1].UpstreamStatus != 200 {
			t.Fatalf("upstream event = %+v, want success/200", events[1])
		}
		if events[2].ResultStatus != domain.ResultFailure ||
			events[2].ErrorCategory != domain.CategoryInternal || events[2].UpstreamStatus != 200 {
			t.Fatalf("result event = %+v, want failure Internal/200", events[2])
		}
	})

	t.Run("nil sink does not panic", func(t *testing.T) {
		executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
		useCase := callNewUseCase(t, ops, conversions, executor, nil, &callFakeCorrelation{})
		if _, err := useCase.Call(context.Background(), "getThing", nil); err != nil {
			t.Fatalf("Call: %v", err)
		}
	})

	t.Run("sink error does not fail the call", func(t *testing.T) {
		executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
		sink := &callRecordingSink{err: errors.New("log write failed")}
		useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})
		result, err := useCase.Call(context.Background(), "getThing", nil)
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		if len(result.Content) != 1 {
			t.Fatalf("result = %#v", result)
		}
		events := sink.snapshot()
		callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
		callRequireSharedCorrelation(t, events)
	})

	t.Run("correlation failure degrades without failing", func(t *testing.T) {
		for _, corr := range []*callFakeCorrelation{
			{err: errors.New("random source failed")},
			{emptyID: true},
		} {
			executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
			sink := &callRecordingSink{}
			useCase := callNewUseCase(t, ops, conversions, executor, sink, corr)
			if _, err := useCase.Call(context.Background(), "getThing", nil); err != nil {
				t.Fatalf("Call: %v", err)
			}
			events := sink.snapshot()
			callRequireEventPhases(t, events, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
			id := callRequireSharedCorrelation(t, events)
			if !strings.HasPrefix(id, "fallback-") || strings.Contains(id, "corr-") {
				t.Fatalf("degraded correlation ID = %q, want fallback- prefix", id)
			}
		}
	})
}

// --- concurrency -----------------------------------------------------------

func TestCallConcurrentInvocationsDoNotMixData(t *testing.T) {
	properties := map[string]any{"v": domain.JSONSchemaObject{"type": "string"}}
	schema := callObjectSchema(properties, []string{"v"}, false)
	bindings := []domain.PropertyBinding{{Name: "v", In: domain.InQuery}}
	ops, conversions := callSingleOperation("getThing", "GET", "/things", schema, bindings)
	executor := &callFakeExecutor{result: ports.ExecutionResult{StatusCode: 200}}
	sink := &callRecordingSink{}
	useCase := callNewUseCase(t, ops, conversions, executor, sink, &callFakeCorrelation{})

	const calls = 50
	var wait sync.WaitGroup
	wait.Add(calls)
	for index := 0; index < calls; index++ {
		go func(index int) {
			defer wait.Done()
			value := fmt.Sprintf("value-%02d", index)
			result, err := useCase.Call(context.Background(), "getThing", map[string]any{"v": value})
			if err != nil {
				t.Errorf("Call(%d): %v", index, err)
				return
			}
			if len(result.Content) != 1 {
				t.Errorf("Call(%d) result = %#v", index, result)
			}
		}(index)
	}
	wait.Wait()

	requests := executor.all()
	if len(requests) != calls {
		t.Fatalf("executor calls = %d, want %d", len(requests), calls)
	}
	seen := make(map[string]struct{}, calls)
	for _, request := range requests {
		if len(request.Query) != 1 {
			t.Fatalf("request query = %#v, want exactly v", request.Query)
		}
		value, ok := request.Query["v"].(string)
		if !ok || !strings.HasPrefix(value, "value-") {
			t.Fatalf("request query v = %#v", request.Query["v"])
		}
		seen[value] = struct{}{}
	}
	if len(seen) != calls {
		t.Fatalf("saw %d distinct values, want %d", len(seen), calls)
	}
	events := sink.snapshot()
	if len(events) != calls*3 {
		t.Fatalf("events = %d, want %d", len(events), calls*3)
	}
	byCorrelation := make(map[string][]domain.ExecutionEvent, calls)
	for _, event := range events {
		byCorrelation[event.CorrelationID] = append(byCorrelation[event.CorrelationID], event)
	}
	if len(byCorrelation) != calls {
		t.Fatalf("correlation groups = %d, want %d", len(byCorrelation), calls)
	}
	for id, group := range byCorrelation {
		if id == "" {
			t.Fatal("empty correlation ID in concurrent run")
		}
		callRequireEventPhases(t, group, domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult)
	}
}

// --- helper branch coverage ------------------------------------------------

func TestStringifyScalarAllScalarTypes(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
		ok   bool
	}{
		{name: "string", in: "value", want: "value", ok: true},
		{name: "bool true", in: true, want: "true", ok: true},
		{name: "bool false", in: false, want: "false", ok: true},
		{name: "json number literal", in: json.Number("9007199254740993"), want: "9007199254740993", ok: true},
		{name: "float64 integral", in: 3.0, want: "3", ok: true},
		{name: "float64 fraction", in: 1.25, want: "1.25", ok: true},
		{name: "float32", in: float32(1.5), want: "1.5", ok: true},
		{name: "int", in: int(-5), want: "-5", ok: true},
		{name: "int8", in: int8(-5), want: "-5", ok: true},
		{name: "int16", in: int16(-5), want: "-5", ok: true},
		{name: "int32", in: int32(-5), want: "-5", ok: true},
		{name: "int64", in: int64(-5), want: "-5", ok: true},
		{name: "uint", in: uint(5), want: "5", ok: true},
		{name: "uint8", in: uint8(5), want: "5", ok: true},
		{name: "uint16", in: uint16(5), want: "5", ok: true},
		{name: "uint32", in: uint32(5), want: "5", ok: true},
		{name: "uint64", in: uint64(5), want: "5", ok: true},
		{name: "nil", in: nil, want: "", ok: false},
		{name: "array", in: []any{1}, want: "", ok: false},
		{name: "object", in: map[string]any{"a": 1}, want: "", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := stringifyScalar(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("stringifyScalar(%#v) = %q/%v, want %q/%v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestNumericValueAndIsInteger(t *testing.T) {
	numeric := []any{
		json.Number("1"), json.Number("1e3"),
		float64(1), float32(1),
		int(1), int8(1), int16(1), int32(1), int64(1),
		uint(1), uint8(1), uint16(1), uint32(1), uint64(1),
	}
	for _, value := range numeric {
		if _, ok := numericValue(value); !ok {
			t.Fatalf("numericValue(%#v) = false, want true", value)
		}
		if !isInteger(value) {
			t.Fatalf("isInteger(%#v) = false, want true", value)
		}
	}

	nonNumeric := []any{"1", true, nil, []any{}, map[string]any{}}
	for _, value := range nonNumeric {
		if _, ok := numericValue(value); ok {
			t.Fatalf("numericValue(%#v) = true, want false", value)
		}
		if isInteger(value) {
			t.Fatalf("isInteger(%#v) = true, want false", value)
		}
	}

	notIntegers := []any{
		json.Number("1.5"), float64(1.5), float32(1.5),
		math.NaN(), math.Inf(1), math.Inf(-1),
	}
	for _, value := range notIntegers {
		if isInteger(value) {
			t.Fatalf("isInteger(%#v) = true, want false", value)
		}
	}

	if _, ok := numericValue(json.Number("not-a-number")); ok {
		t.Fatal("numericValue(invalid json.Number) = true, want false")
	}
	if _, ok := numericValue(float32(math.Inf(1))); ok {
		t.Fatal("numericValue(+Inf float32) = true, want false")
	}
}

func TestScalarEqualVariants(t *testing.T) {
	cases := []struct {
		name  string
		left  any
		right any
		want  bool
	}{
		{name: "numbers across types", left: json.Number("1"), right: float64(1), want: true},
		{name: "numbers unequal", left: json.Number("1"), right: int64(2), want: false},
		{name: "number vs string", left: json.Number("1"), right: "1", want: false},
		{name: "strings equal", left: "a", right: "a", want: true},
		{name: "strings unequal", left: "a", right: "b", want: false},
		{name: "string vs bool", left: "a", right: true, want: false},
		{name: "bools equal", left: true, right: true, want: true},
		{name: "bools unequal", left: true, right: false, want: false},
		{name: "nil equal", left: nil, right: nil, want: true},
		{name: "nil vs zero", left: nil, right: 0, want: false},
		{name: "non scalar", left: []any{}, right: []any{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scalarEqual(tc.left, tc.right); got != tc.want {
				t.Fatalf("scalarEqual(%#v, %#v) = %v, want %v", tc.left, tc.right, got, tc.want)
			}
		})
	}
}

func TestSliceValuesAndSchemaHelpers(t *testing.T) {
	if values, ok := sliceValues([]any{1, "a"}); !ok || len(values) != 2 {
		t.Fatalf("sliceValues([]any) = %#v/%v", values, ok)
	}
	if values, ok := sliceValues([]string{"a", "b"}); !ok || len(values) != 2 || values[0] != "a" {
		t.Fatalf("sliceValues([]string) = %#v/%v", values, ok)
	}
	if _, ok := sliceValues("a"); ok {
		t.Fatal("sliceValues(string) = true, want false")
	}

	if schema, ok := asSchemaObject(domain.JSONSchemaObject{"type": "object"}); !ok || schema["type"] != "object" {
		t.Fatalf("asSchemaObject(domain.JSONSchemaObject) = %#v/%v", schema, ok)
	}
	if _, ok := asSchemaObject(map[string]any{"type": "object"}); !ok {
		t.Fatal("asSchemaObject(map[string]any) = false, want true")
	}
	if _, ok := asSchemaObject("bad"); ok {
		t.Fatal("asSchemaObject(string) = true, want false")
	}

	properties, ok := asProperties(domain.JSONSchemaObject{
		"a": domain.JSONSchemaObject{"type": "string"},
		"b": "not-an-object",
	})
	if !ok || len(properties) != 2 {
		t.Fatalf("asProperties = %#v/%v", properties, ok)
	}
	if properties["a"] == nil || properties["b"] != nil {
		t.Fatalf("asProperties values = %#v", properties)
	}
	if _, ok := asProperties("bad"); ok {
		t.Fatal("asProperties(string) = true, want false")
	}

	names := requiredNames([]any{"a", 1, "b"})
	if len(names) != 2 || names[0] != "a" || names[1] != "b" {
		t.Fatalf("requiredNames([]any) = %#v", names)
	}
	if names := requiredNames([]string{"a"}); len(names) != 1 || names[0] != "a" {
		t.Fatalf("requiredNames([]string) = %#v", names)
	}
	if names := requiredNames("bad"); names != nil {
		t.Fatalf("requiredNames(string) = %#v, want nil", names)
	}

	if got := propertyLabel("", "is required"); got != "is required" {
		t.Fatalf("propertyLabel(empty) = %q", got)
	}
	if got := propertyLabel("nested.id", "must be a string"); got != `property "nested.id" must be a string` {
		t.Fatalf("propertyLabel(path) = %q", got)
	}
}

func TestSchemaPropertyNamesVariants(t *testing.T) {
	names, err := schemaPropertyNames(domain.JSONSchemaObject{"type": "object"})
	if err != nil || len(names) != 0 {
		t.Fatalf("missing properties = %#v/%v", names, err)
	}
	names, err = schemaPropertyNames(domain.JSONSchemaObject{
		"properties": domain.JSONSchemaObject{"a": domain.JSONSchemaObject{}},
	})
	if err != nil || len(names) != 1 {
		t.Fatalf("domain properties = %#v/%v", names, err)
	}
	names, err = schemaPropertyNames(domain.JSONSchemaObject{
		"properties": map[string]any{"a": map[string]any{}},
	})
	if err != nil || len(names) != 1 {
		t.Fatalf("map properties = %#v/%v", names, err)
	}
	if _, err := schemaPropertyNames(domain.JSONSchemaObject{"properties": "bad"}); err == nil {
		t.Fatal("properties as string must be an internal error")
	}
}

func TestElapsedMSNeverNegative(t *testing.T) {
	if got := elapsedMS(time.Now().Add(time.Hour)); got != 0 {
		t.Fatalf("elapsedMS(future) = %d, want 0", got)
	}
	if got := elapsedMS(time.Now().Add(-time.Second)); got < 0 {
		t.Fatalf("elapsedMS(past) = %d, want >= 0", got)
	}
}

func TestFallbackIDsAreUniqueUnderConcurrency(t *testing.T) {
	useCase := &UseCase{}
	const count = 100
	var wait sync.WaitGroup
	wait.Add(count)
	results := make(chan string, count)
	for index := 0; index < count; index++ {
		go func() {
			defer wait.Done()
			results <- useCase.fallbackID()
		}()
	}
	wait.Wait()
	close(results)

	seen := make(map[string]struct{}, count)
	for id := range results {
		if !strings.HasPrefix(id, "fallback-") {
			t.Fatalf("fallback ID %q has no prefix", id)
		}
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("duplicate fallback ID %q", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != count {
		t.Fatalf("unique IDs = %d, want %d", len(seen), count)
	}
}
