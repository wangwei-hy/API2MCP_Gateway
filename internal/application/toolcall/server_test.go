package toolcall

import (
	"context"
	"errors"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type fakeServices struct{ items map[string]*domain.ApiService }

func (f *fakeServices) Create(context.Context, *domain.ApiService) error { return nil }
func (f *fakeServices) Get(_ context.Context, id string) (*domain.ApiService, error) {
	return f.items[id], nil
}
func (f *fakeServices) List(context.Context, ports.ListQuery) ([]domain.ApiService, int, error) {
	return nil, 0, nil
}
func (f *fakeServices) Update(context.Context, *domain.ApiService) error { return nil }
func (f *fakeServices) UpdateActiveCredential(context.Context, *domain.ApiService) error {
	return nil
}
func (f *fakeServices) Delete(context.Context, string) error { return nil }

type fakeSpecs struct {
	items map[string]*domain.SpecVersion
}

func (f *fakeSpecs) Create(context.Context, *domain.SpecVersion) error { return nil }
func (f *fakeSpecs) Get(_ context.Context, id string) (*domain.SpecVersion, error) {
	return f.items[id], nil
}
func (f *fakeSpecs) List(context.Context, string) ([]domain.SpecVersion, error) { return nil, nil }
func (f *fakeSpecs) Exists(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *fakeSpecs) References(context.Context, string) ([]ports.Reference, error) {
	return nil, nil
}

type fakeOps struct{ items map[string]*domain.Operation }

func (f *fakeOps) List(context.Context, string, ports.OperationFilter, ports.Page) ([]domain.Operation, int, error) {
	return nil, 0, nil
}
func (f *fakeOps) Get(_ context.Context, id string) (*domain.Operation, error) {
	return f.items[id], nil
}
func (f *fakeOps) CreateBatch(context.Context, string, []domain.Operation) error {
	return nil
}

type fakeTools struct {
	drafts     map[string]*domain.ToolDraft
	published  map[string]*domain.PublishedToolVersion
	references map[string][]ports.Reference
}

func (f *fakeTools) CreateDraft(context.Context, *domain.ToolDraft) error { return nil }
func (f *fakeTools) GetDraft(_ context.Context, id string) (*domain.ToolDraft, error) {
	return f.drafts[id], nil
}
func (f *fakeTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return nil, 0, nil
}
func (f *fakeTools) UpdateDraft(context.Context, *domain.ToolDraft) error { return nil }
func (f *fakeTools) DeleteDraft(context.Context, string) error            { return nil }
func (f *fakeTools) ExistsByName(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *fakeTools) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	return nil
}
func (f *fakeTools) LatestPublished(_ context.Context, toolID string) (*domain.PublishedToolVersion, error) {
	return f.published[toolID], nil
}
func (f *fakeTools) References(_ context.Context, id string) ([]ports.Reference, error) {
	return f.references[id], nil
}

type fakeServers struct {
	items  map[string]*domain.McpServer
	assocs map[string][]domain.ServerToolAssociation
}

func (f *fakeServers) Create(context.Context, *domain.McpServer) error { return nil }
func (f *fakeServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	return f.items[id], nil
}
func (f *fakeServers) GetByEndpoint(_ context.Context, endpoint string) (*domain.McpServer, error) {
	for _, s := range f.items {
		if s.Endpoint == endpoint {
			return s, nil
		}
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
}
func (f *fakeServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	return nil, 0, nil
}
func (f *fakeServers) ExistsByName(context.Context, string) (bool, error)     { return false, nil }
func (f *fakeServers) ExistsByEndpoint(context.Context, string) (bool, error) { return false, nil }
func (f *fakeServers) Update(context.Context, *domain.McpServer) error        { return nil }
func (f *fakeServers) Delete(context.Context, string) error                   { return nil }
func (f *fakeServers) Associate(context.Context, string, string) error        { return nil }
func (f *fakeServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *fakeServers) Associations(_ context.Context, serverID string) ([]domain.ServerToolAssociation, error) {
	return f.assocs[serverID], nil
}
func (f *fakeServers) DissolveOnDisable(context.Context, string) error { return nil }

type fakeParamMappings struct {
	items map[string][]domain.ParameterMapping
}

func (f *fakeParamMappings) List(_ context.Context, draftID string) ([]domain.ParameterMapping, error) {
	return f.items[draftID], nil
}
func (f *fakeParamMappings) Replace(context.Context, string, []domain.ParameterMapping) error {
	return nil
}

type fakeOutputMappings struct {
	items map[string][]domain.OutputMapping
}

func (f *fakeOutputMappings) List(_ context.Context, draftID string) ([]domain.OutputMapping, error) {
	if f == nil || f.items == nil {
		return nil, nil
	}
	return f.items[draftID], nil
}
func (f *fakeOutputMappings) Replace(context.Context, string, []domain.OutputMapping) error {
	return nil
}

type recordingExecutor struct {
	calls   int
	reqs    []ports.ExecutionRequest
	execute func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error)
}

func (e *recordingExecutor) Execute(ctx context.Context, req ports.ExecutionRequest) (ports.ExecutionResult, error) {
	e.calls++
	e.reqs = append(e.reqs, req)
	if e.execute != nil {
		return e.execute(ctx, req)
	}
	return ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"id": "42"}, DurationMS: 1}, nil
}

type recordingSink struct{ events []domain.ExecutionEvent }

func (s *recordingSink) Emit(_ context.Context, e domain.ExecutionEvent) error {
	s.events = append(s.events, e)
	return nil
}

type fixedCorrelation struct{}

func (fixedCorrelation) NewID() (string, error) { return "corr-v02", nil }

func serverFixture() (*ServerUseCase, *recordingExecutor, *recordingSink, *fakeTools, *fakeServers) {
	services := &fakeServices{items: map[string]*domain.ApiService{
		"svc-1": {ID: "svc-1", Name: "petstore", BaseURL: "http://127.0.0.1:9090", Status: domain.ServiceStatusActive},
	}}
	specs := &fakeSpecs{items: map[string]*domain.SpecVersion{
		"spec-1": {ID: "spec-1", ServiceID: "svc-1", Version: "v1"},
	}}
	ops := &fakeOps{items: map[string]*domain.Operation{
		"op-1": {ID: "op-1", SpecVersionID: "spec-1", Method: "GET", Path: "/pets/{id}", OperationID: "getPet", CountKey: "GET /pets/{id}"},
	}}
	tools := &fakeTools{
		drafts: map[string]*domain.ToolDraft{
			"tool-1": {ID: "tool-1", TargetServerID: "srv-1", Name: "getPet", SourceOperationID: "op-1", SourceSpecVersionID: "spec-1", Status: domain.ToolStatusPublished,
				InputSchema: domain.JSONSchemaObject{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}}},
		},
		published: map[string]*domain.PublishedToolVersion{
			"tool-1": {ID: "pub-1", ToolID: "tool-1", Version: 1, Snapshot: domain.ToolSnapshot{
				Name:                "getPet",
				Description:         "Get a pet",
				InputSchema:         domain.JSONSchemaObject{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"}},
				Bindings:            []domain.PropertyBinding{{Name: "id", In: domain.InPath}},
				SourceOperationID:   "op-1",
				SourceSpecVersionID: "spec-1",
			}},
		},
	}
	servers := &fakeServers{
		items: map[string]*domain.McpServer{
			"srv-1": {ID: "srv-1", Name: "sales-mcp", Endpoint: "/mcp/sales", Enabled: true},
		},
		assocs: map[string][]domain.ServerToolAssociation{
			"srv-1": {{ID: "a-1", ServerID: "srv-1", ToolID: "tool-1"}},
		},
	}
	repos := ports.Repositories{
		Services:   services,
		Specs:      specs,
		Operations: ops,
		Tools:      tools,
		ParameterMappings: &fakeParamMappings{items: map[string][]domain.ParameterMapping{
			"tool-1": {{Name: "id", Location: domain.LocationPath, TargetField: "id", Required: true}},
		}},
		OutputMappings: &fakeOutputMappings{items: map[string][]domain.OutputMapping{}},
		Servers:        servers,
	}
	exec := &recordingExecutor{}
	sink := &recordingSink{}
	uc, err := NewServerUseCase(repos, exec, sink, fixedCorrelation{})
	if err != nil {
		panic(err)
	}
	return uc, exec, sink, tools, servers
}

func TestServerListToolsVisiblePublishedOnly(t *testing.T) {
	uc, _, _, tools, servers := serverFixture()
	views, err := uc.ListTools(context.Background(), "srv-1")
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(views) != 1 || views[0].Name != "getPet" || views[0].Description != "Get a pet" {
		t.Fatalf("unexpected visible tools: %+v", views)
	}
	if views[0].OperationKey != "op-1" || len(views[0].Bindings) != 1 {
		t.Fatalf("snapshot content not propagated: %+v", views[0])
	}

	tools.drafts["tool-1"].Status = domain.ToolStatusDisabled
	views, err = uc.ListTools(context.Background(), "srv-1")
	if err != nil || len(views) != 0 {
		t.Fatalf("disabled tool must be removed: views=%+v err=%v", views, err)
	}

	tools.drafts["tool-1"].Status = domain.ToolStatusPublished
	servers.items["srv-1"].Enabled = false
	if _, err := uc.ListTools(context.Background(), "srv-1"); !hasCode(err, domain.CodeServerDisabled) {
		t.Fatalf("disabled server error = %v", err)
	}
}

func hasCode(err error, code string) bool {
	var ge *domain.GatewayError
	return errors.As(err, &ge) && ge.Code == code
}

func TestServerCallSuccessAndThreePhaseEvents(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	result, err := uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(result.Content) != 1 || exec.calls != 1 {
		t.Fatalf("unexpected result/executor calls: %+v calls=%d", result, exec.calls)
	}
	req := exec.reqs[0]
	if req.Method != "GET" || req.BaseURL != "http://127.0.0.1:9090" || req.PathTemplate != "/pets/{id}" || req.PathValues["id"] != "42" {
		t.Fatalf("unexpected execution request: %+v", req)
	}
	if len(sink.events) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(sink.events), sink.events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	for i, phase := range wantPhases {
		if sink.events[i].Phase != phase || sink.events[i].CorrelationID != "corr-v02" {
			t.Fatalf("event %d mismatch: %+v", i, sink.events[i])
		}
	}
	assertServerEventMeta(t, sink.events, false)
}

func TestServerCallTestFlagPropagatesToAllEvents(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	result, err := uc.Call(context.Background(), ServerCallInput{
		ServerID: "srv-1",
		Name:     "getPet",
		Args:     map[string]any{"id": "42"},
		Test:     true,
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(result.Content) != 1 || exec.calls != 1 {
		t.Fatalf("unexpected result/executor calls: %+v calls=%d", result, exec.calls)
	}
	if len(sink.events) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(sink.events), sink.events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	for i, phase := range wantPhases {
		if sink.events[i].Phase != phase || sink.events[i].CorrelationID != "corr-v02" {
			t.Fatalf("event %d mismatch: %+v", i, sink.events[i])
		}
	}
	assertServerEventMeta(t, sink.events, true)
}

func TestServerCallUnknownToolZeroUpstream(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	_, err := uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "noSuchTool", Args: map[string]any{}, Test: true})
	if !hasCode(err, domain.CodeUnknownTool) {
		t.Fatalf("unknown tool error = %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("unknown tool must not call upstream, got %d", exec.calls)
	}
	if len(sink.events) != 1 || sink.events[0].Phase != domain.PhaseValidation ||
		sink.events[0].ErrorCategory != domain.CategoryValidation {
		t.Fatalf("expected one validation event, got %+v", sink.events)
	}
	assertServerEventMeta(t, sink.events, true)
}

func TestServerCallInvalidArgumentsZeroUpstream(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	_, err := uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{}, Test: true})
	if !hasCode(err, domain.CodeInvalidArguments) {
		t.Fatalf("invalid arguments error = %v", err)
	}
	if exec.calls != 0 || len(sink.events) != 1 || sink.events[0].Phase != domain.PhaseValidation {
		t.Fatalf("invalid arguments must fail before upstream: calls=%d events=%+v", exec.calls, sink.events)
	}
	assertServerEventMeta(t, sink.events, true)
}

func TestCallDraftSuccessMarksAllEventsAsTest(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	result, err := uc.CallDraft(context.Background(), DraftCallInput{DraftID: "tool-1", Args: map[string]any{"id": "42"}})
	if err != nil {
		t.Fatalf("CallDraft: %v", err)
	}
	if len(result.Content) != 1 || exec.calls != 1 {
		t.Fatalf("draft call result/executor calls: %+v calls=%d", result, exec.calls)
	}
	if len(sink.events) != 4 {
		t.Fatalf("expected 4 events, got %+v", sink.events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	for i, e := range sink.events {
		if e.Phase != wantPhases[i] {
			t.Fatalf("event %d phase = %q, want %q", i, e.Phase, wantPhases[i])
		}
		if !e.Test || e.CorrelationID != "corr-v02" || e.ServerID != "srv-1" || e.ServerName != "sales-mcp" {
			t.Fatalf("event %d missing test/server meta: %+v", i, e)
		}
	}
}

func TestCallDraftInvalidArgumentsZeroUpstream(t *testing.T) {
	uc, exec, sink, _, _ := serverFixture()
	_, err := uc.CallDraft(context.Background(), DraftCallInput{DraftID: "tool-1", Args: map[string]any{}})
	if !hasCode(err, domain.CodeInvalidArguments) || exec.calls != 0 {
		t.Fatalf("draft invalid args: err=%v upstream_calls=%d", err, exec.calls)
	}
	if len(sink.events) != 1 || sink.events[0].Phase != domain.PhaseValidation || !sink.events[0].Test {
		t.Fatalf("expected one validation event with test flag, got %+v", sink.events)
	}
}

func TestServerCallDisabledToolHasNoUpstream(t *testing.T) {
	uc, exec, sink, tools, _ := serverFixture()
	tools.drafts["tool-1"].Status = domain.ToolStatusDisabled
	_, err := uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}})
	if !hasCode(err, domain.CodeUnknownTool) || exec.calls != 0 {
		t.Fatalf("disabled tool error=%v upstream_calls=%d", err, exec.calls)
	}
	if len(sink.events) != 1 {
		t.Fatalf("expected one validation event for invisible tool, got %+v", sink.events)
	}
	assertServerEventMeta(t, sink.events, false)
}

func TestServerCallDisabledServerReturnsErrorWithoutEvents(t *testing.T) {
	uc, exec, sink, _, servers := serverFixture()
	servers.items["srv-1"].Enabled = false
	_, err := uc.Call(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}, Test: true})
	if !hasCode(err, domain.CodeServerDisabled) || exec.calls != 0 {
		t.Fatalf("disabled server error=%v upstream_calls=%d", err, exec.calls)
	}
	if len(sink.events) != 0 {
		t.Fatalf("disabled server must not emit execution events, got %+v", sink.events)
	}
}

func TestServerCallExecutionFailuresCarryServerAndTestMeta(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantCat    domain.ErrorCategory
		wantStatus int
	}{
		{
			name:       "upstream status",
			err:        &domain.GatewayError{Category: domain.CategoryUpstream, Code: domain.CodeUpstreamHTTPStatus, Message: "upstream status", UpstreamStatus: 503},
			wantCat:    domain.CategoryUpstream,
			wantStatus: 503,
		},
		{
			name:    "context canceled",
			err:     context.Canceled,
			wantCat: domain.CategoryUpstream,
		},
		{
			name:    "unexpected internal error",
			err:     errors.New("synthetic executor failure"),
			wantCat: domain.CategoryInternal,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			uc, exec, sink, _, _ := serverFixture()
			exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
				return ports.ExecutionResult{}, tt.err
			}
			_, err := uc.Call(context.Background(), ServerCallInput{
				ServerID: "srv-1",
				Name:     "getPet",
				Args:     map[string]any{"id": "42"},
				Test:     true,
			})
			if err == nil {
				t.Fatal("expected execution error")
			}
			if exec.calls != 1 {
				t.Fatalf("executor calls = %d, want 1 (no retry)", exec.calls)
			}
			if len(sink.events) != 3 {
				t.Fatalf("expected 3 events (mcp+upstream+result), got %d: %+v", len(sink.events), sink.events)
			}
			wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult}
			for i, phase := range wantPhases {
				if sink.events[i].Phase != phase {
					t.Fatalf("event %d phase = %q, want %q", i, sink.events[i].Phase, phase)
				}
			}
			if sink.events[1].ErrorCategory != tt.wantCat || sink.events[2].ErrorCategory != tt.wantCat {
				t.Fatalf("failure categories = %q/%q, want %q", sink.events[1].ErrorCategory, sink.events[2].ErrorCategory, tt.wantCat)
			}
			if sink.events[1].UpstreamStatus != tt.wantStatus || sink.events[2].UpstreamStatus != tt.wantStatus {
				t.Fatalf("failure upstream status = %d/%d, want %d", sink.events[1].UpstreamStatus, sink.events[2].UpstreamStatus, tt.wantStatus)
			}
			assertServerEventMeta(t, sink.events, true)
		})
	}
}

func TestWithCorrelationIDEdgeCases(t *testing.T) {
	tests := []struct {
		name       string
		ctx        context.Context
		id         string
		wantID     string
		wantSame   bool
		wantNonNil bool
	}{
		{
			name:       "empty id leaves context unchanged",
			ctx:        context.Background(),
			id:         "",
			wantID:     "",
			wantSame:   true,
			wantNonNil: true,
		},
		{
			name:       "nil context with non-empty id binds background",
			ctx:        nil,
			id:         "corr-x",
			wantID:     "corr-x",
			wantNonNil: true,
		},
		{
			name:       "nil context with empty id stays nil",
			ctx:        nil,
			id:         "",
			wantID:     "",
			wantNonNil: false,
		},
		{
			name:       "existing id can be replaced",
			ctx:        WithCorrelationID(context.Background(), "corr-old"),
			id:         "corr-new",
			wantID:     "corr-new",
			wantNonNil: true,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			gotCtx := WithCorrelationID(tt.ctx, tt.id)
			if tt.wantNonNil && gotCtx == nil {
				t.Fatal("WithCorrelationID returned nil context")
			}
			if tt.wantSame && gotCtx != tt.ctx {
				t.Fatal("WithCorrelationID changed context for empty id")
			}
			if got := correlationIDFromContext(gotCtx); got != tt.wantID {
				t.Fatalf("correlationIDFromContext = %q, want %q", got, tt.wantID)
			}
		})
	}
	if got := correlationIDFromContext(nil); got != "" {
		t.Fatalf("correlationIDFromContext(nil) = %q, want empty", got)
	}
}

func assertServerEventMeta(t *testing.T, events []domain.ExecutionEvent, wantTest bool) {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("expected at least one event")
	}
	correlationID := events[0].CorrelationID
	if correlationID == "" {
		t.Fatal("event correlation_id must not be empty")
	}
	for i, event := range events {
		if event.ServerID != "srv-1" || event.ServerName != "sales-mcp" {
			t.Fatalf("event %d server meta = (%q,%q), want (srv-1,sales-mcp)", i, event.ServerID, event.ServerName)
		}
		if event.Test != wantTest {
			t.Fatalf("event %d test = %v, want %v", i, event.Test, wantTest)
		}
		if event.CorrelationID != correlationID {
			t.Fatalf("event %d correlation_id = %q, want %q", i, event.CorrelationID, correlationID)
		}
	}
}

func TestServerCallUsesBoundCorrelationIDForEveryBranch(t *testing.T) {
	tests := []struct {
		name string
		in   ServerCallInput
	}{
		{
			name: "success",
			in:   ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}, Test: true},
		},
		{
			name: "invalid arguments",
			in:   ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{}, Test: true},
		},
		{
			name: "unknown tool",
			in:   ServerCallInput{ServerID: "srv-1", Name: "noSuchTool", Args: map[string]any{}, Test: true},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			uc, _, sink, _, _ := serverFixture()
			if got := uc.NewCorrelationID(); got != "corr-v02" {
				t.Fatalf("NewCorrelationID() = %q, want corr-v02", got)
			}
			ctx := WithCorrelationID(context.Background(), "bound-corr-1")
			_, _ = uc.Call(ctx, tt.in)
			if len(sink.events) == 0 {
				t.Fatal("expected at least one event")
			}
			for i, event := range sink.events {
				if event.CorrelationID != "bound-corr-1" {
					t.Fatalf("event %d correlation_id = %q, want bound-corr-1", i, event.CorrelationID)
				}
				if !event.Test {
					t.Fatalf("event %d test = false, want true", i)
				}
			}
		})
	}
}
