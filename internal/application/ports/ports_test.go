package ports_test

import (
	"context"
	"errors"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// fakeExecutor is the kind of in-test implementation T-ARCH-DAG-2 injects:
// callers see only ports.ToolExecutor, never adapter/rest.
type fakeExecutor struct {
	got    ports.ExecutionRequest
	result ports.ExecutionResult
	err    error
}

func (f *fakeExecutor) Execute(_ context.Context, req ports.ExecutionRequest) (ports.ExecutionResult, error) {
	f.got = req
	return f.result, f.err
}

type fakeSink struct {
	events []domain.ExecutionEvent
	err    error
}

func (f *fakeSink) Emit(_ context.Context, event domain.ExecutionEvent) error {
	f.events = append(f.events, event)
	return f.err
}

var (
	_ ports.ToolExecutor        = (*fakeExecutor)(nil)
	_ ports.ExecutionEventSink  = (*fakeSink)(nil)
	_ ports.CorrelationSupplier = correlationSupplierStub{}
)

type correlationSupplierStub struct{}

func (correlationSupplierStub) NewID() (string, error) {
	return "0123456789abcdef0123456789abcdef", nil
}

func TestToolExecutorInjectionPreservesRequestAndResult(t *testing.T) {
	t.Parallel()

	req := ports.ExecutionRequest{
		Method:       "GET",
		BaseURL:      "http://127.0.0.1:8081",
		PathTemplate: "/pets/{id}",
		Query:        map[string]any{"verbose": "true"},
		Headers:      map[string]string{"X-Trace-Tag": "trace-1"},
		Body:         nil,
		PathBindings: []domain.PropertyBinding{
			{Name: "id", In: domain.InPath, Required: true},
		},
		QueryBindings: []domain.PropertyBinding{
			{Name: "verbose", In: domain.InQuery, Required: false},
		},
		HeaderBindings: []domain.PropertyBinding{
			{Name: "X-Trace-Tag", In: domain.InHeader, Required: false},
		},
		BodyBindings: []domain.PropertyBinding{
			{Name: "payload", In: domain.InBody, BodyPointer: "/payload", Required: false},
		},
	}
	want := ports.ExecutionResult{
		StatusCode: 200,
		Body:       map[string]any{"id": "1"},
		Empty:      false,
		DurationMS: 42,
	}
	fake := &fakeExecutor{result: want}

	var executor ports.ToolExecutor = fake
	got, err := executor.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}
	if got.StatusCode != want.StatusCode || got.Empty != want.Empty || got.DurationMS != want.DurationMS {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
	if got.Body["id"] != "1" {
		t.Fatalf("result body = %+v, want id=1", got.Body)
	}

	if fake.got.Method != "GET" || fake.got.BaseURL != "http://127.0.0.1:8081" || fake.got.PathTemplate != "/pets/{id}" {
		t.Fatalf("request scalars not passed through: %+v", fake.got)
	}
	if len(fake.got.PathBindings) != 1 || fake.got.PathBindings[0].Name != "id" || fake.got.PathBindings[0].In != domain.InPath {
		t.Fatalf("PathBindings not passed through: %+v", fake.got.PathBindings)
	}
	if len(fake.got.QueryBindings) != 1 || len(fake.got.HeaderBindings) != 1 || len(fake.got.BodyBindings) != 1 {
		t.Fatalf("bindings not passed through: %+v", fake.got)
	}
}

func TestToolExecutorErrorIsReturnedToCaller(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("upstream connect failed")
	fake := &fakeExecutor{err: sentinel}

	var executor ports.ToolExecutor = fake
	_, err := executor.Execute(context.Background(), ports.ExecutionRequest{})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want %v", err, sentinel)
	}
}

func TestExecutionEventSinkInjectionReceivesEvents(t *testing.T) {
	t.Parallel()

	sink := &fakeSink{}
	event := domain.ExecutionEvent{
		CorrelationID: "0123456789abcdef0123456789abcdef",
		Phase:         domain.PhaseUpstream,
		Tool:          "getPetById",
		ResultStatus:  domain.ResultSuccess,
		DurationMS:    42,
	}

	var port ports.ExecutionEventSink = sink
	if err := port.Emit(context.Background(), event); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}
	if len(sink.events) != 1 || sink.events[0].CorrelationID != event.CorrelationID {
		t.Fatalf("events = %+v, want one event with correlation ID %q", sink.events, event.CorrelationID)
	}
}
