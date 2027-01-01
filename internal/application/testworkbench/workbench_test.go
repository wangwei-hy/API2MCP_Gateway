package testworkbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---- fakes ---------------------------------------------------------------

type fakeServices struct {
	mu    sync.Mutex
	items map[string]*domain.ApiService
}

func (f *fakeServices) Create(context.Context, *domain.ApiService) error { return nil }
func (f *fakeServices) Get(_ context.Context, id string) (*domain.ApiService, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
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

type fakeOps struct {
	items map[string]*domain.Operation
}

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
	mu            sync.Mutex
	drafts        map[string]*domain.ToolDraft
	published     map[string]*domain.PublishedToolVersion
	getDraftCalls int
}

func (f *fakeTools) CreateDraft(context.Context, *domain.ToolDraft) error { return nil }
func (f *fakeTools) GetDraft(_ context.Context, id string) (*domain.ToolDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getDraftCalls++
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
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.published[toolID], nil
}
func (f *fakeTools) References(context.Context, string) ([]ports.Reference, error) {
	return nil, nil
}
func (f *fakeTools) getDraftCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getDraftCalls
}

type fakeServers struct {
	items  map[string]*domain.McpServer
	assocs map[string][]domain.ServerToolAssociation
}

func (f *fakeServers) Create(context.Context, *domain.McpServer) error { return nil }
func (f *fakeServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	return f.items[id], nil
}
func (f *fakeServers) GetByEndpoint(context.Context, string) (*domain.McpServer, error) {
	return nil, nil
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

type recordingExecutor struct {
	mu      sync.Mutex
	calls   int
	reqs    []ports.ExecutionRequest
	execute func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error)
}

func (e *recordingExecutor) Execute(ctx context.Context, req ports.ExecutionRequest) (ports.ExecutionResult, error) {
	e.mu.Lock()
	e.calls++
	e.reqs = append(e.reqs, req)
	execute := e.execute
	e.mu.Unlock()
	if execute != nil {
		return execute(ctx, req)
	}
	return ports.ExecutionResult{StatusCode: 200, Body: map[string]any{"id": "42"}, DurationMS: 1}, nil
}

func (e *recordingExecutor) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

func (e *recordingExecutor) requests() []ports.ExecutionRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]ports.ExecutionRequest(nil), e.reqs...)
}

type recordingSink struct {
	mu     sync.Mutex
	events []domain.ExecutionEvent
}

func (s *recordingSink) Emit(_ context.Context, event domain.ExecutionEvent) error {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	return nil
}

func (s *recordingSink) snapshot() []domain.ExecutionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.ExecutionEvent(nil), s.events...)
}

type sequenceCorrelation struct {
	mu sync.Mutex
	n  int
}

func (c *sequenceCorrelation) NewID() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return fmt.Sprintf("corr-test-%d", c.n), nil
}

type spyPolicy struct {
	mu      sync.Mutex
	calls   int
	subject ports.SubjectPlaceholder
	action  ports.Action
	allow   bool
	err     error
}

func (p *spyPolicy) Check(_ context.Context, subject ports.SubjectPlaceholder, action ports.Action) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.subject = subject
	p.action = action
	return p.allow, p.err
}

func (p *spyPolicy) snapshot() (calls int, subject ports.SubjectPlaceholder, action ports.Action) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.subject, p.action
}

// ---- fixture -------------------------------------------------------------

func testInputSchema() domain.JSONSchemaObject {
	return domain.JSONSchemaObject{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string", "description": "Pet id"},
		},
		"required":             []any{"id"},
		"additionalProperties": false,
	}
}

func formInputSchema() domain.JSONSchemaObject {
	return domain.JSONSchemaObject{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string", "description": "Pet id"},
			"kind": map[string]any{
				"type": "string",
				"enum": []any{"cat", "dog"},
			},
			"limit": map[string]any{
				"type":        "integer",
				"default":     10,
				"description": "Maximum results",
			},
		},
		"required":             []any{"id"},
		"additionalProperties": false,
	}
}

type testFixture struct {
	uc      *UseCase
	caller  *toolcall.ServerUseCase
	exec    *recordingExecutor
	sink    *recordingSink
	tools   *fakeTools
	servers *fakeServers
	authz   *spyPolicy
	repos   ports.Repositories
}

func newFixture(t *testing.T) *testFixture {
	t.Helper()
	return newFixtureWithAuthz(t, &spyPolicy{allow: true})
}

func newFixtureWithAuthz(t *testing.T, authz ports.AuthorizationPolicy) *testFixture {
	t.Helper()

	spy, _ := authz.(*spyPolicy)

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
			"tool-pub": {
				ID:                  "tool-pub",
				TargetServerID:      "srv-1",
				Name:                "getPet",
				Description:         "Get a pet",
				SourceOperationID:   "op-1",
				SourceSpecVersionID: "spec-1",
				Status:              domain.ToolStatusPublished,
				InputSchema:         testInputSchema(),
			},
			"tool-draft": {
				ID:                  "tool-draft",
				TargetServerID:      "srv-1",
				Name:                "getPetDraft",
				Description:         "Draft tool",
				SourceOperationID:   "op-1",
				SourceSpecVersionID: "spec-1",
				Status:              domain.ToolStatusDraft,
				InputSchema:         formInputSchema(),
			},
		},
		published: map[string]*domain.PublishedToolVersion{
			"tool-pub": {ID: "pub-1", ToolID: "tool-pub", Version: 1, Snapshot: domain.ToolSnapshot{
				Name:                "getPet",
				Description:         "Get a pet",
				InputSchema:         testInputSchema(),
				Bindings:            []domain.PropertyBinding{{Name: "id", In: domain.InPath, Required: true}},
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
			"srv-1": {
				{ID: "a-1", ServerID: "srv-1", ToolID: "tool-pub"},
				{ID: "a-2", ServerID: "srv-1", ToolID: "tool-draft"},
			},
		},
	}

	params := &fakeParamMappings{params: map[string][]domain.ParameterMapping{
		"tool-pub":   {{Name: "id", Location: domain.LocationPath, TargetField: "id", Required: true}},
		"tool-draft": {{Name: "id", Location: domain.LocationPath, TargetField: "id", Required: true}},
	}}
	repos := ports.Repositories{
		Services:          services,
		Specs:             specs,
		Operations:        ops,
		Tools:             tools,
		ParameterMappings: params,
		OutputMappings:    &fakeOutputMappings{items: map[string][]domain.OutputMapping{}},
		Servers:           servers,
	}
	exec := &recordingExecutor{}
	sink := &recordingSink{}
	caller, err := toolcall.NewServerUseCase(repos, exec, sink, &sequenceCorrelation{})
	if err != nil {
		t.Fatalf("NewServerUseCase: %v", err)
	}
	if authz == nil {
		authz = &spyPolicy{allow: true}
		spy = authz.(*spyPolicy)
	}
	uc, err := NewUseCase(repos, caller, authz)
	if err != nil {
		t.Fatalf("NewUseCase: %v", err)
	}
	return &testFixture{
		uc:      uc,
		caller:  caller,
		exec:    exec,
		sink:    sink,
		tools:   tools,
		servers: servers,
		authz:   spy,
		repos:   repos,
	}
}

// ---- helpers -------------------------------------------------------------

func assertGatewayCode(t *testing.T, err error, wantCode string) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected GatewayError %s, got nil", wantCode)
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("expected *domain.GatewayError, got %T: %v", err, err)
	}
	if gatewayErr.Code != wantCode {
		t.Fatalf("error code = %q, want %q (error: %v)", gatewayErr.Code, wantCode, err)
	}
	return gatewayErr
}

func assertErrorDetailField(t *testing.T, gatewayErr *domain.GatewayError, wantField string) {
	t.Helper()
	if len(gatewayErr.Details) == 0 {
		t.Fatalf("expected field-level details on error %+v", gatewayErr)
	}
	for _, detail := range gatewayErr.Details {
		if detail.Field == wantField && detail.Reason != "" {
			return
		}
	}
	t.Fatalf("details = %+v, want field %q with a reason", gatewayErr.Details, wantField)
}

func assertAllEventsTestMeta(t *testing.T, events []domain.ExecutionEvent, wantTest bool, wantCorrelation string) {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("expected at least one execution event")
	}
	for i, event := range events {
		if event.Test != wantTest {
			t.Fatalf("event %d test = %v, want %v", i, event.Test, wantTest)
		}
		if event.ServerID != "srv-1" || event.ServerName != "sales-mcp" {
			t.Fatalf("event %d server meta = (%q,%q), want (srv-1,sales-mcp)", i, event.ServerID, event.ServerName)
		}
		if wantCorrelation != "" && event.CorrelationID != wantCorrelation {
			t.Fatalf("event %d correlation_id = %q, want %q", i, event.CorrelationID, wantCorrelation)
		}
		if event.CorrelationID == "" {
			t.Fatalf("event %d correlation_id is empty", i)
		}
	}
}

// ---- Form tests ----------------------------------------------------------

func TestFormRendersInputSchemaFieldsWithZeroUpstream(t *testing.T) {
	fx := newFixture(t)

	form, err := fx.uc.Form(context.Background(), "tool-draft")
	if err != nil {
		t.Fatalf("Form: %v", err)
	}
	want := InputFormSchema{
		DraftID:     "tool-draft",
		ToolName:    "getPetDraft",
		Description: "Draft tool",
		Fields: []InputFormField{
			{Name: "id", Type: "string", Required: true, Description: "Pet id"},
			{Name: "kind", Type: "string", EnumValues: []any{"cat", "dog"}},
			{Name: "limit", Type: "integer", DefaultValue: 10, Description: "Maximum results"},
		},
	}
	if !reflect.DeepEqual(form, want) {
		t.Fatalf("Form schema mismatch:\n got: %#v\nwant: %#v", form, want)
	}
	if got := fx.exec.count(); got != 0 {
		t.Fatalf("Form must not call upstream, got %d executor calls", got)
	}
	if events := fx.sink.snapshot(); len(events) != 0 {
		t.Fatalf("Form must not emit events, got %+v", events)
	}
	if got := fx.tools.getDraftCallCount(); got != 1 {
		t.Fatalf("GetDraft calls = %d, want 1", got)
	}
	if calls, _, _ := fx.authz.snapshot(); calls != 0 {
		t.Fatalf("Form must not invoke authorization policy, got %d calls", calls)
	}
}

func TestFormRejectsMissingOrNonDraftWithExplicitError(t *testing.T) {
	tests := []struct {
		name       string
		draftID    string
		ctx        func() context.Context
		setup      func(*testFixture)
		wantCode   string
		wantField  string
		wantCancel bool
	}{
		{
			name:      "empty draft id",
			draftID:   "   ",
			wantCode:  domain.CodeInvalidArguments,
			wantField: "draft_id",
		},
		{
			name:     "missing draft",
			draftID:  "tool-missing",
			wantCode: domain.CodeNotFound,
		},
		{
			name:      "published draft is not editable",
			draftID:   "tool-pub",
			wantCode:  domain.CodeInvalidArguments,
			wantField: "status",
		},
		{
			name:    "malformed schema properties",
			draftID: "tool-bad-schema",
			setup: func(fx *testFixture) {
				fx.tools.drafts["tool-bad-schema"] = &domain.ToolDraft{
					ID:          "tool-bad-schema",
					Name:        "bad",
					Status:      domain.ToolStatusDraft,
					InputSchema: domain.JSONSchemaObject{"properties": "not-an-object"},
				}
			},
			wantCode: domain.CodeInternal,
		},
		{
			name:       "canceled context",
			draftID:    "tool-draft",
			ctx:        canceledContext,
			wantCancel: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t)
			if tt.setup != nil {
				tt.setup(fx)
			}
			ctx := context.Background()
			if tt.ctx != nil {
				ctx = tt.ctx()
			}
			_, err := fx.uc.Form(ctx, tt.draftID)
			if tt.wantCancel {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Form canceled error = %v, want context.Canceled", err)
				}
			} else {
				gatewayErr := assertGatewayCode(t, err, tt.wantCode)
				if tt.wantField != "" {
					assertErrorDetailField(t, gatewayErr, tt.wantField)
				}
			}
			if got := fx.exec.count(); got != 0 {
				t.Fatalf("Form error path must not call upstream, got %d", got)
			}
			if events := fx.sink.snapshot(); len(events) != 0 {
				t.Fatalf("Form error path must not emit events, got %+v", events)
			}
		})
	}
}

func canceledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// ---- Test: validation ----------------------------------------------------

func TestTestRejectsInvalidOrMissingInputBeforeUpstream(t *testing.T) {
	tests := []struct {
		name            string
		input           TestRunInput
		wantCode        string
		wantField       string
		wantValidation  ValidationStatus
		wantCategory    domain.ErrorCategory
		forbiddenInText string
	}{
		{
			name:           "empty draft id",
			input:          TestRunInput{DraftID: "  ", Args: map[string]any{"id": "42"}},
			wantCode:       domain.CodeInvalidArguments,
			wantField:      "draft_id",
			wantValidation: ValidationFailed,
			wantCategory:   domain.CategoryValidation,
		},
		{
			name:           "missing draft",
			input:          TestRunInput{DraftID: "tool-missing", Args: map[string]any{"id": "42"}},
			wantCode:       domain.CodeNotFound,
			wantValidation: ValidationFailed,
			wantCategory:   domain.CategoryInternal,
		},
		{
			name:           "missing required field",
			input:          TestRunInput{DraftID: "tool-pub", Args: map[string]any{}},
			wantCode:       domain.CodeInvalidArguments,
			wantField:      "id",
			wantValidation: ValidationFailed,
			wantCategory:   domain.CategoryValidation,
		},
		{
			name:           "wrong field type",
			input:          TestRunInput{DraftID: "tool-pub", Args: map[string]any{"id": 42}},
			wantCode:       domain.CodeInvalidArguments,
			wantField:      "id",
			wantValidation: ValidationFailed,
			wantCategory:   domain.CategoryValidation,
		},
		{
			name:            "extra field is rejected without echoing its name",
			input:           TestRunInput{DraftID: "tool-pub", Args: map[string]any{"id": "42", "clientExtraField": "SECRET_EXTRA"}},
			wantCode:        domain.CodeInvalidArguments,
			wantField:       "arguments",
			wantValidation:  ValidationFailed,
			wantCategory:    domain.CategoryValidation,
			forbiddenInText: "clientExtraField",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t)
			result, err := fx.uc.Test(context.Background(), tt.input)

			gatewayErr := assertGatewayCode(t, err, tt.wantCode)
			if tt.wantField != "" {
				assertErrorDetailField(t, gatewayErr, tt.wantField)
			}
			if tt.forbiddenInText != "" && strings.Contains(err.Error(), tt.forbiddenInText) {
				t.Fatalf("error leaked client-supplied field name: %v", err)
			}
			if result.ValidationStatus != tt.wantValidation {
				t.Fatalf("ValidationStatus = %q, want %q", result.ValidationStatus, tt.wantValidation)
			}
			if result.ErrorCategory != tt.wantCategory {
				t.Fatalf("ErrorCategory = %q, want %q", result.ErrorCategory, tt.wantCategory)
			}
			if !result.Test {
				t.Fatal("TestRunResult.Test = false, want true")
			}
			if result.UpstreamStatus != 0 {
				t.Fatalf("UpstreamStatus = %d, want 0", result.UpstreamStatus)
			}
			if got := fx.exec.count(); got != 0 {
				t.Fatalf("validation failure must not call upstream, got %d calls", got)
			}
			if events := fx.sink.snapshot(); len(events) != 0 {
				t.Fatalf("validation failure must not invoke Call/events, got %+v", events)
			}
		})
	}
}

func TestTestUnpublishedDraftCanRunBeforePublish(t *testing.T) {
	fx := newFixture(t)

	result, err := fx.uc.Test(context.Background(), TestRunInput{
		DraftID: "tool-draft",
		Args:    map[string]any{"id": "42"},
	})
	if err != nil {
		t.Fatalf("draft test must run before publish: %v", err)
	}
	if result.ValidationStatus != ValidationPassed || !result.Test || result.CorrelationID == "" {
		t.Fatalf("result = %+v, want passed test result with correlation id", result)
	}
	if got := fx.exec.count(); got != 1 {
		t.Fatalf("draft test upstream calls = %d, want 1", got)
	}
	events := fx.sink.snapshot()
	if len(events) != 4 {
		t.Fatalf("expected four phase events, got %+v", events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	for i, phase := range wantPhases {
		if events[i].Phase != phase {
			t.Fatalf("event %d phase = %q, want %q", i, events[i].Phase, phase)
		}
	}
	assertAllEventsTestMeta(t, events, true, result.CorrelationID)
}

// ---- Test: success and shared path --------------------------------------

func TestTestSuccessSharesProductionChainAndMarksEvents(t *testing.T) {
	fx := newFixture(t)

	result, err := fx.uc.Test(context.Background(), TestRunInput{
		DraftID: "tool-pub",
		Args:    map[string]any{"id": "42"},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if result.ValidationStatus != ValidationPassed {
		t.Fatalf("ValidationStatus = %q, want passed", result.ValidationStatus)
	}
	if result.UpstreamStatus != 200 {
		t.Fatalf("UpstreamStatus = %d, want 200", result.UpstreamStatus)
	}
	if result.DurationMS < 0 {
		t.Fatalf("DurationMS = %d, want >= 0", result.DurationMS)
	}
	wantOutput := map[string]any{"id": "42"}
	if !reflect.DeepEqual(result.MappedOutput, wantOutput) {
		t.Fatalf("MappedOutput = %#v, want %#v", result.MappedOutput, wantOutput)
	}
	if result.ErrorCategory != "" {
		t.Fatalf("ErrorCategory = %q, want empty on success", result.ErrorCategory)
	}
	if !result.Test {
		t.Fatal("TestRunResult.Test = false, want true")
	}
	if result.CorrelationID == "" {
		t.Fatal("TestRunResult.CorrelationID is empty")
	}

	calls, subject, action := fx.authz.snapshot()
	if calls != 1 {
		t.Fatalf("authorization policy calls = %d, want 1", calls)
	}
	if action != ActionTestCall {
		t.Fatalf("authorization action = %q, want %q", action, ActionTestCall)
	}
	if subject != (ports.SubjectPlaceholder{}) {
		t.Fatalf("authorization subject = %+v, want zero placeholder", subject)
	}

	if got := fx.exec.count(); got != 1 {
		t.Fatalf("executor calls = %d, want 1", got)
	}
	reqs := fx.exec.requests()
	testReq := reqs[0]
	if testReq.Method != "GET" || testReq.BaseURL != "http://127.0.0.1:9090" ||
		testReq.PathTemplate != "/pets/{id}" || testReq.PathValues["id"] != "42" {
		t.Fatalf("unexpected test execution request: %+v", testReq)
	}

	events := fx.sink.snapshot()
	if len(events) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(events), events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	for i, phase := range wantPhases {
		if events[i].Phase != phase {
			t.Fatalf("event %d phase = %q, want %q", i, events[i].Phase, phase)
		}
		if events[i].ResultStatus != domain.ResultSuccess {
			t.Fatalf("event %d result_status = %q, want success", i, events[i].ResultStatus)
		}
	}
	if events[1].UpstreamStatus != 200 || events[2].UpstreamStatus != 200 || events[3].UpstreamStatus != 200 {
		t.Fatalf("upstream status events = %d/%d/%d, want 200/200/200", events[1].UpstreamStatus, events[2].UpstreamStatus, events[3].UpstreamStatus)
	}
	assertAllEventsTestMeta(t, events, true, result.CorrelationID)

	// Production call on the same tool must use the identical mapping and
	// execution chain, but without the test flag and with its own correlation
	// ID (FR-0207-3/5, AC-0207-3, T-0207-5).
	prodResult, prodErr := fx.caller.Call(context.Background(), toolcall.ServerCallInput{
		ServerID: "srv-1",
		Name:     "getPet",
		Args:     map[string]any{"id": "42"},
	})
	if prodErr != nil {
		t.Fatalf("production Call: %v", prodErr)
	}
	if len(prodResult.Content) != 1 {
		t.Fatalf("production result content = %+v", prodResult.Content)
	}
	if got := fx.exec.count(); got != 2 {
		t.Fatalf("executor calls after production call = %d, want 2", got)
	}
	allReqs := fx.exec.requests()
	if !reflect.DeepEqual(allReqs[0], allReqs[1]) {
		t.Fatalf("test and production requests differ:\n test: %+v\n prod: %+v", allReqs[0], allReqs[1])
	}
	allEvents := fx.sink.snapshot()
	if len(allEvents) != 8 {
		t.Fatalf("expected 8 events after production call, got %d", len(allEvents))
	}
	prodEvents := allEvents[4:]
	assertAllEventsTestMeta(t, prodEvents, false, "")
	if prodEvents[0].CorrelationID == result.CorrelationID {
		t.Fatalf("production call reused test correlation ID %q; each call must be independent", result.CorrelationID)
	}
}

func TestTestMappedOutputComesFromRuntimeOutputMapping(t *testing.T) {
	fx := newFixture(t)
	fx.repos.OutputMappings.(*fakeOutputMappings).items["tool-draft"] = []domain.OutputMapping{
		{FieldPath: "id"},
		{FieldPath: "data.items[].name", NewName: "names"},
		{FieldPath: "status", Hidden: true},
	}
	fx.exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
		return ports.ExecutionResult{
			StatusCode: 200,
			Body: map[string]any{
				"id":     "42",
				"status": "available",
				"data": map[string]any{
					"items": []any{
						map[string]any{"name": "alpha", "extra": "SECRET_EXTRA"},
						map[string]any{"extra": "SECRET_MISSING"},
						map[string]any{"name": "beta"},
					},
				},
			},
		}, nil
	}

	result, err := fx.uc.Test(context.Background(), TestRunInput{
		DraftID: "tool-draft",
		Args:    map[string]any{"id": "42"},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	want := map[string]any{
		"id":    "42",
		"names": []any{"alpha", "beta"},
	}
	if !reflect.DeepEqual(result.MappedOutput, want) {
		t.Fatalf("MappedOutput = %#v, want %#v", result.MappedOutput, want)
	}
	encoded, err := json.Marshal(result.MappedOutput)
	if err != nil {
		t.Fatalf("json.Marshal MappedOutput: %v", err)
	}
	for _, forbidden := range []string{"available", "SECRET_EXTRA", "SECRET_MISSING"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("MappedOutput leaked unmapped value %q: %s", forbidden, encoded)
		}
	}
	events := fx.sink.snapshot()
	if len(events) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(events), events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseOutput, domain.PhaseResult}
	for i, phase := range wantPhases {
		if events[i].Phase != phase {
			t.Fatalf("event %d phase = %q, want %q", i, events[i].Phase, phase)
		}
	}
	assertAllEventsTestMeta(t, events, true, result.CorrelationID)
}

func TestTestOutputMappingFailureIsSanitizedWithoutRawPayload(t *testing.T) {
	fx := newFixture(t)
	fx.repos.OutputMappings.(*fakeOutputMappings).items["tool-draft"] = []domain.OutputMapping{
		{FieldPath: "id", NewName: "same"},
		{FieldPath: "name", NewName: "same"},
	}
	fx.exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
		return ports.ExecutionResult{
			StatusCode: 200,
			Body: map[string]any{
				"id":         "SECRET_PAYLOAD_SENTINEL",
				"name":       "SECRET_NAME_SENTINEL",
				"otherField": "SECRET_OTHER_SENTINEL",
			},
		}, nil
	}

	result, err := fx.uc.Test(context.Background(), TestRunInput{
		DraftID: "tool-draft",
		Args:    map[string]any{"id": "42"},
	})
	gatewayErr := assertGatewayCode(t, err, domain.CodeInternal)
	if gatewayErr.Category != domain.CategoryInternal {
		t.Fatalf("error category = %q, want Internal", gatewayErr.Category)
	}
	for _, sentinel := range []string{
		"SECRET_PAYLOAD_SENTINEL", "SECRET_NAME_SENTINEL", "SECRET_OTHER_SENTINEL",
	} {
		if strings.Contains(err.Error(), sentinel) {
			t.Fatalf("mapping error leaked %q: %v", sentinel, err)
		}
	}
	if result.MappedOutput != nil {
		t.Fatalf("MappedOutput = %#v, want nil on mapping failure", result.MappedOutput)
	}
	if result.ErrorCategory != domain.CategoryInternal {
		t.Fatalf("ErrorCategory = %q, want Internal", result.ErrorCategory)
	}
	events := fx.sink.snapshot()
	if len(events) != 4 {
		t.Fatalf("expected 4 events, got %d: %+v", len(events), events)
	}
	if events[2].Phase != domain.PhaseOutput || events[2].ResultStatus != domain.ResultFailure ||
		events[2].ErrorCategory != domain.CategoryInternal {
		t.Fatalf("output event = %+v, want failure Internal", events[2])
	}
	if events[3].Phase != domain.PhaseResult || events[3].ResultStatus != domain.ResultFailure {
		t.Fatalf("result event = %+v, want failure", events[3])
	}
	assertAllEventsTestMeta(t, events, true, result.CorrelationID)
}

// ---- Test: failure categories -------------------------------------------

func TestTestFailureCategoriesAndEvents(t *testing.T) {
	tests := []struct {
		name          string
		executeErr    error
		wantCategory  domain.ErrorCategory
		wantStatus    int
		wantCode      string
		wantIsTimeout bool
		forbiddenText string
	}{
		{
			name:         "upstream 4xx",
			executeErr:   &domain.GatewayError{Category: domain.CategoryUpstream, Code: domain.CodeUpstreamHTTPStatus, Message: "upstream status", UpstreamStatus: 404},
			wantCategory: domain.CategoryUpstream,
			wantStatus:   404,
			wantCode:     domain.CodeUpstreamHTTPStatus,
		},
		{
			name:         "upstream 5xx",
			executeErr:   &domain.GatewayError{Category: domain.CategoryUpstream, Code: domain.CodeUpstreamHTTPStatus, Message: "upstream status", UpstreamStatus: 503},
			wantCategory: domain.CategoryUpstream,
			wantStatus:   503,
			wantCode:     domain.CodeUpstreamHTTPStatus,
		},
		{
			name:          "upstream timeout",
			executeErr:    context.DeadlineExceeded,
			wantCategory:  domain.CategoryUpstream,
			wantStatus:    0,
			wantIsTimeout: true,
		},
		{
			name:          "unexpected executor error is sanitized",
			executeErr:    errors.New("synthetic SECRET_PAYLOAD failure"),
			wantCategory:  domain.CategoryInternal,
			wantStatus:    0,
			wantCode:      domain.CodeInternal,
			forbiddenText: "SECRET_PAYLOAD",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			fx := newFixture(t)
			execErr := tt.executeErr
			fx.exec.execute = func(context.Context, ports.ExecutionRequest) (ports.ExecutionResult, error) {
				return ports.ExecutionResult{}, execErr
			}

			result, err := fx.uc.Test(context.Background(), TestRunInput{
				DraftID: "tool-pub",
				Args:    map[string]any{"id": "42"},
			})
			if err == nil {
				t.Fatal("expected test call error")
			}
			if tt.wantIsTimeout {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("error = %v, want context.DeadlineExceeded", err)
				}
			} else {
				assertGatewayCode(t, err, tt.wantCode)
			}
			if tt.forbiddenText != "" && strings.Contains(err.Error(), tt.forbiddenText) {
				t.Fatalf("error leaked internal detail: %v", err)
			}

			if result.ValidationStatus != ValidationPassed {
				t.Fatalf("ValidationStatus = %q, want passed", result.ValidationStatus)
			}
			if result.UpstreamStatus != tt.wantStatus {
				t.Fatalf("UpstreamStatus = %d, want %d", result.UpstreamStatus, tt.wantStatus)
			}
			if result.ErrorCategory != tt.wantCategory {
				t.Fatalf("ErrorCategory = %q, want %q", result.ErrorCategory, tt.wantCategory)
			}
			if !result.Test || result.CorrelationID == "" {
				t.Fatalf("result meta = %+v, want test=true with correlation id", result)
			}
			if got := fx.exec.count(); got != 1 {
				t.Fatalf("executor calls = %d, want 1 (no retry)", got)
			}

			events := fx.sink.snapshot()
			if len(events) != 3 {
				t.Fatalf("expected 3 events (mcp+upstream+result), got %d: %+v", len(events), events)
			}
			wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult}
			for i, phase := range wantPhases {
				if events[i].Phase != phase {
					t.Fatalf("event %d phase = %q, want %q", i, events[i].Phase, phase)
				}
			}
			for _, index := range []int{1, 2} {
				if events[index].ResultStatus != domain.ResultFailure {
					t.Fatalf("event %d result_status = %q, want failure", index, events[index].ResultStatus)
				}
				if events[index].ErrorCategory != tt.wantCategory {
					t.Fatalf("event %d error_category = %q, want %q", index, events[index].ErrorCategory, tt.wantCategory)
				}
				if events[index].UpstreamStatus != tt.wantStatus {
					t.Fatalf("event %d upstream_status = %d, want %d", index, events[index].UpstreamStatus, tt.wantStatus)
				}
			}
			assertAllEventsTestMeta(t, events, true, result.CorrelationID)
		})
	}
}

// ---- Cancel and context propagation -------------------------------------

func TestCancelPropagatesToExecutorWithoutRetry(t *testing.T) {
	fx := newFixture(t)

	started := make(chan struct{})
	var once sync.Once
	fx.exec.execute = func(ctx context.Context, _ ports.ExecutionRequest) (ports.ExecutionResult, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return ports.ExecutionResult{}, ctx.Err()
	}

	type outcome struct {
		result TestRunResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := fx.uc.Test(context.Background(), TestRunInput{
			DraftID: "tool-pub",
			RunID:   "run-1",
			Args:    map[string]any{"id": "42"},
		})
		done <- outcome{result: result, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not start")
	}

	if err := fx.uc.Cancel(context.Background(), "run-1"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	var got outcome
	select {
	case got = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Test did not return after Cancel")
	}

	if !errors.Is(got.err, context.Canceled) {
		t.Fatalf("cancelled test error = %v, want context.Canceled", got.err)
	}
	if got.result.ValidationStatus != ValidationPassed {
		t.Fatalf("ValidationStatus = %q, want passed", got.result.ValidationStatus)
	}
	if got.result.ErrorCategory != domain.CategoryUpstream {
		t.Fatalf("ErrorCategory = %q, want Upstream", got.result.ErrorCategory)
	}
	if !got.result.Test || got.result.CorrelationID == "" {
		t.Fatalf("result meta = %+v, want test=true with correlation id", got.result)
	}
	if got.result.UpstreamStatus != 0 {
		t.Fatalf("UpstreamStatus = %d, want 0", got.result.UpstreamStatus)
	}

	if count := fx.exec.count(); count != 1 {
		t.Fatalf("executor calls = %d, want 1 (no retry after cancel)", count)
	}
	time.Sleep(10 * time.Millisecond)
	if count := fx.exec.count(); count != 1 {
		t.Fatalf("executor calls after cancellation settled = %d, want 1 (no extra upstream request)", count)
	}

	events := fx.sink.snapshot()
	if len(events) != 3 {
		t.Fatalf("expected 3 events (mcp+upstream+result), got %d: %+v", len(events), events)
	}
	wantPhases := []domain.ExecutionPhase{domain.PhaseMCP, domain.PhaseUpstream, domain.PhaseResult}
	for i, phase := range wantPhases {
		if events[i].Phase != phase {
			t.Fatalf("event %d phase = %q, want %q", i, events[i].Phase, phase)
		}
	}
	if events[1].ResultStatus != domain.ResultFailure || events[2].ResultStatus != domain.ResultFailure {
		t.Fatalf("cancel failure events statuses = %q/%q, want failure/failure", events[1].ResultStatus, events[2].ResultStatus)
	}
	if events[1].ErrorCategory != domain.CategoryUpstream || events[2].ErrorCategory != domain.CategoryUpstream {
		t.Fatalf("cancel failure categories = %q/%q, want Upstream/Upstream", events[1].ErrorCategory, events[2].ErrorCategory)
	}
	assertAllEventsTestMeta(t, events, true, got.result.CorrelationID)

	// Cancelling an already finished run is an idempotent no-op.
	if err := fx.uc.Cancel(context.Background(), "run-1"); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
}

func TestTestHonorsCallerContextCancellationWithoutRetry(t *testing.T) {
	fx := newFixture(t)

	started := make(chan struct{})
	var once sync.Once
	fx.exec.execute = func(ctx context.Context, _ ports.ExecutionRequest) (ports.ExecutionResult, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return ports.ExecutionResult{}, ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		result TestRunResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := fx.uc.Test(ctx, TestRunInput{
			DraftID: "tool-pub",
			Args:    map[string]any{"id": "42"},
		})
		done <- outcome{result: result, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not start")
	}
	cancel()

	var got outcome
	select {
	case got = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Test did not return after context cancellation")
	}
	if !errors.Is(got.err, context.Canceled) {
		t.Fatalf("canceled context error = %v, want context.Canceled", got.err)
	}
	if got.result.ErrorCategory != domain.CategoryUpstream {
		t.Fatalf("ErrorCategory = %q, want Upstream", got.result.ErrorCategory)
	}
	if !got.result.Test || got.result.CorrelationID == "" {
		t.Fatalf("result meta = %+v, want test=true with correlation id", got.result)
	}
	if count := fx.exec.count(); count != 1 {
		t.Fatalf("executor calls = %d, want 1 (no retry)", count)
	}
	events := fx.sink.snapshot()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d: %+v", len(events), events)
	}
	assertAllEventsTestMeta(t, events, true, got.result.CorrelationID)
}

func TestTestCanceledContextBeforeCallHasZeroUpstream(t *testing.T) {
	fx := newFixture(t)

	result, err := fx.uc.Test(canceledContext(), TestRunInput{
		DraftID: "tool-pub",
		Args:    map[string]any{"id": "42"},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if !result.Test {
		t.Fatal("TestRunResult.Test = false, want true")
	}
	if got := fx.exec.count(); got != 0 {
		t.Fatalf("canceled context must not call upstream, got %d calls", got)
	}
	if events := fx.sink.snapshot(); len(events) != 0 {
		t.Fatalf("canceled context must not emit events, got %+v", events)
	}
	if calls, _, _ := fx.authz.snapshot(); calls != 0 {
		t.Fatalf("canceled context must not invoke authorization policy, got %d calls", calls)
	}
}

func TestCancelValidationAndUnknownRun(t *testing.T) {
	fx := newFixture(t)

	for _, runID := range []string{"", "   "} {
		err := fx.uc.Cancel(context.Background(), runID)
		gatewayErr := assertGatewayCode(t, err, domain.CodeInvalidArguments)
		assertErrorDetailField(t, gatewayErr, "run_id")
	}

	if err := fx.uc.Cancel(context.Background(), "never-started"); err != nil {
		t.Fatalf("Cancel unknown run = %v, want nil no-op", err)
	}

	if err := fx.uc.Cancel(canceledContext(), "run-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Cancel with canceled ctx = %v, want context.Canceled", err)
	}

	if got := fx.exec.count(); got != 0 {
		t.Fatalf("Cancel must not call upstream, got %d calls", got)
	}
}

// ---- Authorization placeholder ------------------------------------------

func TestAuthorizationPlaceholderNoopAndFailClosed(t *testing.T) {
	t.Run("noop policy never intercepts", func(t *testing.T) {
		fx := newFixtureWithAuthz(t, ports.NoopAuthorizationPolicy{})
		result, err := fx.uc.Test(context.Background(), TestRunInput{
			DraftID: "tool-pub",
			Args:    map[string]any{"id": "42"},
		})
		if err != nil {
			t.Fatalf("Test with noop policy: %v", err)
		}
		if result.ValidationStatus != ValidationPassed || !result.Test {
			t.Fatalf("unexpected result: %+v", result)
		}
		if got := fx.exec.count(); got != 1 {
			t.Fatalf("executor calls = %d, want 1", got)
		}
	})

	tests := []struct {
		name  string
		allow bool
		err   error
	}{
		{name: "policy denies", allow: false},
		{name: "policy error", allow: true, err: errors.New("policy SECRET_POLICY error")},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			policy := &spyPolicy{allow: tt.allow, err: tt.err}
			fx := newFixtureWithAuthz(t, policy)

			result, err := fx.uc.Test(context.Background(), TestRunInput{
				DraftID: "tool-pub",
				Args:    map[string]any{"id": "42"},
			})
			gatewayErr := assertGatewayCode(t, err, domain.CodeInternal)
			if strings.Contains(gatewayErr.Message, "SECRET_POLICY") {
				t.Fatalf("authorization error leaked internal detail: %v", gatewayErr)
			}
			if !result.Test || result.ErrorCategory != domain.CategoryInternal {
				t.Fatalf("unexpected failure result: %+v", result)
			}
			if got := fx.exec.count(); got != 0 {
				t.Fatalf("denied test must not call upstream, got %d calls", got)
			}
			if events := fx.sink.snapshot(); len(events) != 0 {
				t.Fatalf("denied test must not emit execution events, got %+v", events)
			}
			calls, _, action := policy.snapshot()
			if calls != 1 || action != ActionTestCall {
				t.Fatalf("policy calls/action = %d/%q, want 1/%q", calls, action, ActionTestCall)
			}
		})
	}
}

// ---- schema validation helpers ------------------------------------------

func TestValidateTestArgumentsSupportsSchemaSubset(t *testing.T) {
	schema := domain.JSONSchemaObject{
		"type": "object",
		"properties": map[string]any{
			"kind":  map[string]any{"type": "string", "enum": []any{"cat", "dog"}},
			"count": map[string]any{"type": "integer", "minimum": 1, "maximum": 5},
			"ratio": map[string]any{"type": "number"},
			"flag":  map[string]any{"type": "boolean"},
			"tags":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"nested": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"name": map[string]any{"type": "string"}},
				"required":             []any{"name"},
				"additionalProperties": false,
			},
		},
		"required":             []any{"kind"},
		"additionalProperties": false,
	}

	tests := []struct {
		name            string
		args            map[string]any
		wantField       string
		wantReasonPart  string
		wantNoError     bool
		forbiddenInText string
	}{
		{
			name: "all supported types pass",
			args: map[string]any{
				"kind":   "cat",
				"count":  5,
				"ratio":  1.5,
				"flag":   true,
				"tags":   []any{"a", "b"},
				"nested": map[string]any{"name": "x"},
			},
			wantNoError: true,
		},
		{
			name:        "second enum value passes",
			args:        map[string]any{"kind": "dog"},
			wantNoError: true,
		},
		{
			name:        "integral float and json.Number pass",
			args:        map[string]any{"kind": "cat", "count": float64(2), "ratio": json.Number("3.5")},
			wantNoError: true,
		},
		{
			name:        "json.Number integral passes integer schema",
			args:        map[string]any{"kind": "cat", "count": json.Number("3")},
			wantNoError: true,
		},
		{
			name:           "nil args treated as empty object",
			args:           nil,
			wantField:      "kind",
			wantReasonPart: "required",
		},
		{
			name:           "enum rejects unknown value",
			args:           map[string]any{"kind": "bird"},
			wantField:      "kind",
			wantReasonPart: "allowed values",
		},
		{
			name:           "enum rejects wrong scalar type",
			args:           map[string]any{"kind": 1},
			wantField:      "kind",
			wantReasonPart: "string",
		},
		{
			name:           "integer rejects fractional float",
			args:           map[string]any{"kind": "cat", "count": 1.5},
			wantField:      "count",
			wantReasonPart: "integer",
		},
		{
			name:           "integer rejects fractional json.Number",
			args:           map[string]any{"kind": "cat", "count": json.Number("1.5")},
			wantField:      "count",
			wantReasonPart: "integer",
		},
		{
			name:           "integer rejects string",
			args:           map[string]any{"kind": "cat", "count": "2"},
			wantField:      "count",
			wantReasonPart: "integer",
		},
		{
			name:           "minimum is enforced",
			args:           map[string]any{"kind": "cat", "count": 0},
			wantField:      "count",
			wantReasonPart: "minimum",
		},
		{
			name:           "maximum is enforced",
			args:           map[string]any{"kind": "cat", "count": 9},
			wantField:      "count",
			wantReasonPart: "maximum",
		},
		{
			name:           "boolean rejects string",
			args:           map[string]any{"kind": "cat", "flag": "yes"},
			wantField:      "flag",
			wantReasonPart: "boolean",
		},
		{
			name:           "array rejects non-array",
			args:           map[string]any{"kind": "cat", "tags": "x"},
			wantField:      "tags",
			wantReasonPart: "array",
		},
		{
			name:           "array items are validated",
			args:           map[string]any{"kind": "cat", "tags": []any{1}},
			wantField:      "tags",
			wantReasonPart: "string",
		},
		{
			name:           "nested required field",
			args:           map[string]any{"kind": "cat", "nested": map[string]any{}},
			wantField:      "nested.name",
			wantReasonPart: "required",
		},
		{
			name:            "nested unknown field is not echoed",
			args:            map[string]any{"kind": "cat", "nested": map[string]any{"name": "x", "secretNestedKey": "SECRET"}},
			wantField:       "arguments",
			wantReasonPart:  "additional",
			forbiddenInText: "secretNestedKey",
		},
		{
			name:            "top-level unknown field is not echoed",
			args:            map[string]any{"kind": "cat", "secretTopKey": "SECRET"},
			wantField:       "arguments",
			wantReasonPart:  "additional",
			forbiddenInText: "secretTopKey",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			err := validateTestArguments(schema, tt.args)
			if tt.wantNoError {
				if err != nil {
					t.Fatalf("validateTestArguments = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected validation error, got nil")
			}
			if err.Category != domain.CategoryValidation || err.Code != domain.CodeInvalidArguments {
				t.Fatalf("error = %s/%s, want Validation/INVALID_ARGUMENTS", err.Category, err.Code)
			}
			if tt.wantField != "" {
				assertErrorDetailField(t, err, tt.wantField)
			}
			if tt.wantReasonPart != "" && !strings.Contains(err.Error(), tt.wantReasonPart) {
				t.Fatalf("error message %q does not contain %q", err.Message, tt.wantReasonPart)
			}
			if tt.forbiddenInText != "" && strings.Contains(err.Error(), tt.forbiddenInText) {
				t.Fatalf("error leaked client-supplied field name: %v", err)
			}
		})
	}
}

// ---- fake caller error handling -----------------------------------------

type fakeParamMappings struct {
	params map[string][]domain.ParameterMapping
}

func (f *fakeParamMappings) List(_ context.Context, draftID string) ([]domain.ParameterMapping, error) {
	return f.params[draftID], nil
}
func (f *fakeParamMappings) Replace(context.Context, string, []domain.ParameterMapping) error {
	return nil
}

type fakeOutputMappings struct {
	items map[string][]domain.OutputMapping
}

func (f *fakeOutputMappings) List(_ context.Context, draftID string) ([]domain.OutputMapping, error) {
	return f.items[draftID], nil
}
func (f *fakeOutputMappings) Replace(context.Context, string, []domain.OutputMapping) error {
	return nil
}

type stubCaller struct {
	correlationID string
	result        toolcall.CallResult
	err           error
	calls         int
	lastInput     toolcall.ServerCallInput
	lastDraftID   string
}

func (s *stubCaller) Call(_ context.Context, in toolcall.ServerCallInput) (toolcall.CallResult, error) {
	s.calls++
	s.lastInput = in
	return s.result, s.err
}

func (s *stubCaller) CallDraft(_ context.Context, in toolcall.DraftCallInput) (toolcall.CallResult, error) {
	s.calls++
	s.lastDraftID = in.DraftID
	return s.result, s.err
}

func (s *stubCaller) NewCorrelationID() string { return s.correlationID }

func TestTestHandlesMalformedCallerResultWithoutLeakingPayload(t *testing.T) {
	fx := newFixture(t)
	stub := &stubCaller{
		correlationID: "corr-stub",
		result: toolcall.CallResult{Content: []toolcall.Content{{
			Type: "text",
			Text: "not-json-SECRET_RAW_PAYLOAD",
		}}},
	}
	uc, err := NewUseCase(fx.repos, stub, &spyPolicy{allow: true})
	if err != nil {
		t.Fatalf("NewUseCase: %v", err)
	}

	result, err := uc.Test(context.Background(), TestRunInput{
		DraftID: "tool-pub",
		Args:    map[string]any{"id": "42"},
	})
	gatewayErr := assertGatewayCode(t, err, domain.CodeInternal)
	if strings.Contains(gatewayErr.Message, "SECRET_RAW_PAYLOAD") || strings.Contains(gatewayErr.Message, "not-json") {
		t.Fatalf("error leaked raw payload: %v", gatewayErr)
	}
	if result.ValidationStatus != ValidationPassed {
		t.Fatalf("ValidationStatus = %q, want passed", result.ValidationStatus)
	}
	if result.ErrorCategory != domain.CategoryInternal {
		t.Fatalf("ErrorCategory = %q, want Internal", result.ErrorCategory)
	}
	if !result.Test || result.CorrelationID != "corr-stub" {
		t.Fatalf("result meta = %+v, want test=true with corr-stub", result)
	}
	if stub.calls != 1 {
		t.Fatalf("caller calls = %d, want 1 (no retry)", stub.calls)
	}
	if stub.lastDraftID != "tool-pub" {
		t.Fatalf("caller draft input = %q, want tool-pub", stub.lastDraftID)
	}
	if got := fx.exec.count(); got != 0 {
		t.Fatalf("stub caller path must not touch executor, got %d", got)
	}
}

func TestTestRejectsEmptyCorrelationIDBeforeCall(t *testing.T) {
	fx := newFixture(t)
	stub := &stubCaller{}
	uc, err := NewUseCase(fx.repos, stub, &spyPolicy{allow: true})
	if err != nil {
		t.Fatalf("NewUseCase: %v", err)
	}

	result, err := uc.Test(context.Background(), TestRunInput{
		DraftID: "tool-pub",
		Args:    map[string]any{"id": "42"},
	})
	assertGatewayCode(t, err, domain.CodeInternal)
	if stub.calls != 0 {
		t.Fatalf("caller must not be invoked without correlation id, got %d calls", stub.calls)
	}
	if result.ErrorCategory != domain.CategoryInternal || !result.Test {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.CorrelationID != "" {
		t.Fatalf("CorrelationID = %q, want empty when unavailable", result.CorrelationID)
	}
}

// ---- construction and import boundary -----------------------------------

func TestNewUseCaseRejectsIncompleteDependencies(t *testing.T) {
	fx := newFixture(t)
	validTools := &fakeTools{}

	tests := []struct {
		name   string
		repos  ports.Repositories
		caller Caller
		authz  ports.AuthorizationPolicy
	}{
		{name: "missing tool repository", repos: ports.Repositories{}, caller: fx.caller, authz: ports.NoopAuthorizationPolicy{}},
		{name: "missing caller", repos: ports.Repositories{Tools: validTools}, caller: nil, authz: ports.NoopAuthorizationPolicy{}},
		{name: "missing authz", repos: ports.Repositories{Tools: validTools}, caller: fx.caller, authz: nil},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewUseCase(tt.repos, tt.caller, tt.authz); !domain.HasCode(err, domain.CodeInternal) {
				t.Fatalf("NewUseCase error = %v, want INTERNAL", err)
			}
		})
	}
}

// TestStaticImportBoundary enforces T-ARCH-V2-DAG for this package: only the
// standard library, internal/application/ports, internal/domain and
// internal/application/toolcall may be imported. Adapters, platform packages
// and other application packages are forbidden.
func TestStaticImportBoundary(t *testing.T) {
	allowedInternal := map[string]bool{
		"github.com/api2mcp/gateway/internal/application/ports":    true,
		"github.com/api2mcp/gateway/internal/domain":               true,
		"github.com/api2mcp/gateway/internal/application/toolcall": true,
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	scanned := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		scanned++
		file, err := parser.ParseFile(token.NewFileSet(), entry.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		for _, imported := range file.Imports {
			path := strings.Trim(imported.Path.Value, `"`)
			if isStdlibImportPath(path) {
				continue
			}
			if allowedInternal[path] {
				continue
			}
			t.Errorf("%s imports disallowed package %q", entry.Name(), path)
		}
	}
	if scanned == 0 {
		t.Fatal("no Go files scanned in testworkbench package")
	}
}

func isStdlibImportPath(path string) bool {
	first := path
	if index := strings.IndexByte(path, '/'); index >= 0 {
		first = path[:index]
	}
	return !strings.Contains(first, ".")
}
