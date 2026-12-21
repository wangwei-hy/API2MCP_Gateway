package toolcall

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type serverTestEnvelope struct {
	Status int  `json:"status"`
	Body   any  `json:"body"`
	Empty  bool `json:"empty"`
}

func decodeServerTestEnvelope(t *testing.T, result CallResult) (serverTestEnvelope, string) {
	t.Helper()
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("result content = %+v, want one text item", result.Content)
	}
	text := result.Content[0].Text
	var envelope serverTestEnvelope
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		t.Fatalf("decode result envelope %q: %v", text, err)
	}
	return envelope, text
}

func assertOutputEvent(t *testing.T, events []domain.ExecutionEvent, index int, wantStatus int, wantTest bool) {
	t.Helper()
	if index >= len(events) {
		t.Fatalf("events = %+v, want output event at index %d", events, index)
	}
	event := events[index]
	if event.Phase != domain.PhaseOutput {
		t.Fatalf("event[%d].phase = %q, want output", index, event.Phase)
	}
	if event.ResultStatus != domain.ResultSuccess {
		t.Fatalf("event[%d].result_status = %q, want success", index, event.ResultStatus)
	}
	if event.ErrorCategory != "" {
		t.Fatalf("event[%d].error_category = %q, want empty", index, event.ErrorCategory)
	}
	if event.UpstreamStatus != wantStatus {
		t.Fatalf("event[%d].upstream_status = %d, want %d", index, event.UpstreamStatus, wantStatus)
	}
	if event.Test != wantTest || event.ServerID != "srv-1" || event.ServerName != "sales-mcp" {
		t.Fatalf("event[%d] meta = %+v, want test=%v server=srv-1/sales-mcp", index, event, wantTest)
	}
	if event.CorrelationID != "corr-v02" || event.StartedAt.IsZero() || event.DurationMS < 0 {
		t.Fatalf("event[%d] timing/correlation = %+v", index, event)
	}
}

func TestServerCallAppliesPublishedSnapshotOutputMappings(t *testing.T) {
	uc, exec, sink, tools, _ := serverFixture()
	tools.published["tool-1"].Snapshot.OutputMappings = []domain.OutputMapping{
		{FieldPath: "id"},
		{FieldPath: "name"},
		{FieldPath: "internalId", Hidden: true},
	}
	exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
		return ports.ExecutionResult{
			StatusCode: 200,
			Body: map[string]any{
				"id":         "42",
				"name":       "pet-42",
				"status":     "available",
				"internalId": "internal-secret-value",
			},
		}, nil
	}

	result, err := uc.Call(context.Background(), ServerCallInput{
		ServerID: "srv-1",
		Name:     "getPet",
		Args:     map[string]any{"id": "42"},
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	envelope, text := decodeServerTestEnvelope(t, result)
	if envelope.Status != 200 || envelope.Empty {
		t.Fatalf("envelope meta = %+v", envelope)
	}
	wantBody := map[string]any{"id": "42", "name": "pet-42"}
	if !reflect.DeepEqual(envelope.Body, wantBody) {
		t.Fatalf("mapped body = %#v, want %#v", envelope.Body, wantBody)
	}
	for _, forbidden := range []string{"available", "internalId", "internal-secret-value"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("tool result leaked unmapped field %q: %s", forbidden, text)
		}
	}
	if exec.calls != 1 {
		t.Fatalf("executor calls = %d, want 1", exec.calls)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	if len(sink.events) != len(wantPhases) {
		t.Fatalf("events = %+v, want phases %v", sink.events, wantPhases)
	}
	for i, phase := range wantPhases {
		if sink.events[i].Phase != phase {
			t.Fatalf("event[%d].phase = %q, want %q", i, sink.events[i].Phase, phase)
		}
	}
	assertOutputEvent(t, sink.events, 2, 200, false)
	if sink.events[3].ResultStatus != domain.ResultSuccess || sink.events[3].UpstreamStatus != 200 {
		t.Fatalf("result event = %+v, want success/200", sink.events[3])
	}
}

func TestCallDraftAppliesDraftOutputMappings(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	uc.repos.OutputMappings.(*fakeOutputMappings).items["tool-1"] = []domain.OutputMapping{
		{FieldPath: "data.items[].name", NewName: "names"},
		{FieldPath: "$.id"},
	}
	exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
		return ports.ExecutionResult{
			StatusCode: 200,
			Body: map[string]any{
				"id": "42",
				"data": map[string]any{
					"items": []any{
						map[string]any{"name": "a", "extra": 1},
						map[string]any{"extra": 2},
						map[string]any{"name": "b"},
					},
					"status": "ignored",
				},
			},
		}, nil
	}

	result, err := uc.CallDraft(context.Background(), DraftCallInput{DraftID: "tool-1", Args: map[string]any{"id": "42"}})
	if err != nil {
		t.Fatalf("CallDraft: %v", err)
	}
	envelope, text := decodeServerTestEnvelope(t, result)
	wantBody := map[string]any{"names": []any{"a", "b"}, "id": "42"}
	if !reflect.DeepEqual(envelope.Body, wantBody) {
		t.Fatalf("mapped body = %#v, want %#v", envelope.Body, wantBody)
	}
	if strings.Contains(text, "ignored") || strings.Contains(text, "extra") {
		t.Fatalf("draft result leaked unmapped fields: %s", text)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	if len(sink.events) != len(wantPhases) {
		t.Fatalf("events = %+v, want phases %v", sink.events, wantPhases)
	}
	for i, phase := range wantPhases {
		if sink.events[i].Phase != phase {
			t.Fatalf("event[%d].phase = %q, want %q", i, sink.events[i].Phase, phase)
		}
	}
	assertOutputEvent(t, sink.events, 2, 200, true)
}

func TestServerCallEmptyMappingsKeepV01EnvelopeAndEmitOutputEvent(t *testing.T) {
	tests := []struct {
		name string
		call func(*ServerUseCase) (CallResult, error)
	}{
		{
			name: "production call",
			call: func(uc *ServerUseCase) (CallResult, error) {
				return uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}})
			},
		},
		{
			name: "draft call",
			call: func(uc *ServerUseCase) (CallResult, error) {
				return uc.CallDraft(context.Background(), DraftCallInput{DraftID: "tool-1", Args: map[string]any{"id": "42"}})
			},
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			uc, exec, sink, _, _ := serverFixture()
			exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
				return ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"b": 2, "a": 1}}, nil
			}
			result, err := tc.call(uc)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if len(result.Content) != 1 || result.Content[0].Text != `{"status":200,"body":{"a":1,"b":2}}` {
				t.Fatalf("result = %+v, want v0.1 passthrough envelope", result.Content)
			}
			if len(sink.events) != 4 {
				t.Fatalf("events = %+v, want 4 including output", sink.events)
			}
			assertOutputEvent(t, sink.events, 2, 200, tc.name == "draft call")
		})
	}
}

func TestServerCallEmptyResultEnvelopePreservedWithMappings(t *testing.T) {
	for _, draft := range []bool{false, true} {
		name := "production call"
		if draft {
			name = "draft call"
		}
		t.Run(name, func(t *testing.T) {
			uc, exec, sink, tools, _ := serverFixture()
			mappings := []domain.OutputMapping{{FieldPath: "id"}}
			tools.published["tool-1"].Snapshot.OutputMappings = mappings
			uc.repos.OutputMappings.(*fakeOutputMappings).items["tool-1"] = mappings
			exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
				return ports.ExecutionResult{StatusCode: 204, Body: nil, Empty: true}, nil
			}

			var (
				result CallResult
				err    error
			)
			if draft {
				result, err = uc.CallDraft(context.Background(), DraftCallInput{DraftID: "tool-1", Args: map[string]any{"id": "42"}})
			} else {
				result, err = uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}})
			}
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if len(result.Content) != 1 || result.Content[0].Text != `{"status":204,"body":null,"empty":true}` {
				t.Fatalf("result = %+v, want empty envelope preserved", result.Content)
			}
			if len(sink.events) != 4 {
				t.Fatalf("events = %+v, want 4 including output", sink.events)
			}
			assertOutputEvent(t, sink.events, 2, 204, draft)
		})
	}
}

func TestOutputMappingFailureReturnsInternalWithoutLeakingPayload(t *testing.T) {
	invalid := []domain.OutputMapping{
		{FieldPath: "id", NewName: "duplicate"},
		{FieldPath: "name", NewName: "duplicate"},
	}
	tests := []struct {
		name string
		call func(*ServerUseCase) (CallResult, error)
		set  func(*ServerUseCase, *fakeTools)
	}{
		{
			name: "published snapshot",
			set: func(uc *ServerUseCase, tools *fakeTools) {
				tools.published["tool-1"].Snapshot.OutputMappings = invalid
			},
			call: func(uc *ServerUseCase) (CallResult, error) {
				return uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}, Test: true})
			},
		},
		{
			name: "draft mappings",
			set: func(uc *ServerUseCase, _ *fakeTools) {
				uc.repos.OutputMappings.(*fakeOutputMappings).items["tool-1"] = invalid
			},
			call: func(uc *ServerUseCase) (CallResult, error) {
				return uc.CallDraft(context.Background(), DraftCallInput{DraftID: "tool-1", Args: map[string]any{"id": "42"}})
			},
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			uc, exec, sink, tools, _ := serverFixture()
			tc.set(uc, tools)
			exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
				return ports.ExecutionResult{
					StatusCode: 200,
					Body: map[string]any{
						"id":         "SECRET_PAYLOAD_SENTINEL",
						"name":       "SECRET_FIELD_SENTINEL",
						"status":     "SECRET_STATUS_SENTINEL",
						"otherValue": "SECRET_OTHER_SENTINEL",
					},
				}, nil
			}

			result, err := tc.call(uc)
			if result.Content != nil {
				t.Fatalf("failed mapping returned content: %+v", result.Content)
			}
			var gatewayErr *domain.GatewayError
			if !errors.As(err, &gatewayErr) {
				t.Fatalf("error = %T %v, want *domain.GatewayError", err, err)
			}
			if gatewayErr.Category != domain.CategoryInternal || gatewayErr.Code != domain.CodeInternal {
				t.Fatalf("error = %s/%s, want Internal/INTERNAL", gatewayErr.Category, gatewayErr.Code)
			}
			if gatewayErr.Message != "output mapping failed" {
				t.Fatalf("error message = %q, want fixed output mapping failed", gatewayErr.Message)
			}
			for _, sentinel := range []string{
				"SECRET_PAYLOAD_SENTINEL", "SECRET_FIELD_SENTINEL",
				"SECRET_STATUS_SENTINEL", "SECRET_OTHER_SENTINEL",
			} {
				if strings.Contains(err.Error(), sentinel) {
					t.Fatalf("mapping error leaked payload sentinel %q: %v", sentinel, err)
				}
			}

			if exec.calls != 1 {
				t.Fatalf("executor calls = %d, want 1 (no retry)", exec.calls)
			}
			if len(sink.events) != 4 {
				t.Fatalf("events = %+v, want mcp+upstream+output failure+result failure", sink.events)
			}
			wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
			for i, phase := range wantPhases {
				if sink.events[i].Phase != phase {
					t.Fatalf("event[%d].phase = %q, want %q", i, sink.events[i].Phase, phase)
				}
			}
			outputEvent := sink.events[2]
			if outputEvent.ResultStatus != domain.ResultFailure ||
				outputEvent.ErrorCategory != domain.CategoryInternal ||
				outputEvent.UpstreamStatus != 200 {
				t.Fatalf("output failure event = %+v, want failure Internal/200", outputEvent)
			}
			resultEvent := sink.events[3]
			if resultEvent.ResultStatus != domain.ResultFailure ||
				resultEvent.ErrorCategory != domain.CategoryInternal ||
				resultEvent.UpstreamStatus != 200 {
				t.Fatalf("result failure event = %+v, want failure Internal/200", resultEvent)
			}
			for i, event := range sink.events {
				if event.CorrelationID != "corr-v02" || event.ServerID != "srv-1" || event.ServerName != "sales-mcp" {
					t.Fatalf("event[%d] meta = %+v", i, event)
				}
				if event.Tool != "getPet" {
					t.Fatalf("event[%d].tool = %q, want getPet", i, event.Tool)
				}
				if !event.Test {
					t.Fatalf("event[%d].test = false, want true", i)
				}
			}
		})
	}
}
