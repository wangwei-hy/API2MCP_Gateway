package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

// --- fake use case ---------------------------------------------------------

type recordedCall struct {
	name string
	args map[string]any
}

type fakeMCPUseCase struct {
	mu      sync.Mutex
	tools   []domain.ToolView
	listErr error
	calls   []recordedCall
	callFn  func(name string, args map[string]any) (toolcall.CallResult, error)
	// unknownTools records every ReportUnknownTool call (CR-0005).
	unknownTools []string
}

func (f *fakeMCPUseCase) Initialize(_ context.Context, _ toolcall.InitRequest) (toolcall.InitResult, error) {
	return toolcall.InitResult{
		ProtocolVersion: toolcall.ProtocolVersion,
		ServerName:      toolcall.ServerName,
		ServerVersion:   toolcall.ServerVersion,
	}, nil
}

func (f *fakeMCPUseCase) ListTools(_ context.Context) ([]domain.ToolView, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.ToolView, len(f.tools))
	copy(out, f.tools)
	return out, nil
}

func (f *fakeMCPUseCase) Call(_ context.Context, name string, args map[string]any) (toolcall.CallResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{name: name, args: args})
	f.mu.Unlock()

	if f.callFn != nil {
		return f.callFn(name, args)
	}
	return toolcall.CallResult{
		Content: []toolcall.Content{{Type: "text", Text: `{"status":200,"body":{"ok":true}}`}},
	}, nil
}

func (f *fakeMCPUseCase) callNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, 0, len(f.calls))
	for _, call := range f.calls {
		names = append(names, call.name)
	}
	return names
}

func (f *fakeMCPUseCase) lastArgs() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return nil
	}
	return f.calls[len(f.calls)-1].args
}

// ReportUnknownTool records the reported name; the adapter must call it exactly
// once per unknown-tool rejection (CR-0005).
func (f *fakeMCPUseCase) ReportUnknownTool(_ context.Context, name string) {
	f.mu.Lock()
	f.unknownTools = append(f.unknownTools, name)
	f.mu.Unlock()
}

func (f *fakeMCPUseCase) reportedUnknownTools() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.unknownTools))
	copy(out, f.unknownTools)
	return out
}

// --- helpers ---------------------------------------------------------------

func testInputSchema() domain.JSONSchemaObject {
	return domain.JSONSchemaObject{
		"type": "object",
		"properties": domain.JSONSchemaObject{
			"message": domain.JSONSchemaObject{"type": "string"},
			"count":   domain.JSONSchemaObject{"type": "integer"},
		},
		"required":             []any{"message"},
		"additionalProperties": false,
	}
}

func testTool(name string) domain.ToolView {
	return domain.ToolView{
		Name:        name,
		Description: "test tool " + name,
		InputSchema: testInputSchema(),
	}
}

func defaultFake() *fakeMCPUseCase {
	return &fakeMCPUseCase{
		tools: []domain.ToolView{testTool("echo")},
		callFn: func(name string, args map[string]any) (toolcall.CallResult, error) {
			switch name {
			case "echo":
				return toolcall.CallResult{
					Content: []toolcall.Content{{Type: "text", Text: `{"status":200,"body":{"message":"hi"}}`}},
				}, nil
			case "reject":
				return toolcall.CallResult{}, &domain.GatewayError{
					Category: domain.CategoryValidation,
					Code:     domain.CodeInvalidArguments,
					Message:  `property "count" must be an integer`,
				}
			case "upstream":
				return toolcall.CallResult{}, &domain.GatewayError{
					Category:       domain.CategoryUpstream,
					Code:           domain.CodeUpstreamHTTPStatus,
					Message:        "upstream returned a non-2xx status",
					UpstreamStatus: 503,
				}
			case "generic":
				return toolcall.CallResult{}, errors.New("BOOM_SECRET_INTERNAL_DETAIL")
			default:
				return toolcall.CallResult{}, &domain.GatewayError{
					Category: domain.CategoryValidation,
					Code:     domain.CodeUnknownTool,
					Message:  "tool not found",
				}
			}
		},
	}
}

func requireInternalError(t *testing.T, err error) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("error type = %T, want *domain.GatewayError", err)
	}
	if gatewayErr.Category != domain.CategoryInternal || gatewayErr.Code != domain.CodeInternal {
		t.Fatalf("category/code = %q/%q, want %q/%q",
			gatewayErr.Category, gatewayErr.Code, domain.CategoryInternal, domain.CodeInternal)
	}
	if gatewayErr.Message == "" {
		t.Fatal("internal error message must not be empty")
	}
	return gatewayErr
}

func newMCPTestServer(t *testing.T, svc toolcall.MCPUseCase, maxBytes int64) (*Server, *httptest.Server) {
	t.Helper()
	server, err := NewServer("/mcp", svc, maxBytes)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return server, httpServer
}

func connectTestClient(t *testing.T, httpServer *httptest.Server) *sdk.ClientSession {
	t.Helper()
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "v0.1"}, nil)
	transport := &sdk.StreamableClientTransport{
		Endpoint:             httpServer.URL,
		HTTPClient:           httpServer.Client(),
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	session, err := client.Connect(ctx, transport, &sdk.ClientSessionOptions{ProtocolVersion: toolcall.ProtocolVersion})
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func doRawPost(t *testing.T, endpoint, body string, extraHeaders map[string]string) (*http.Response, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	for name, value := range extraHeaders {
		request.Header.Set(name, value)
	}
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return response, payload
}

type wireErrorPayload struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   struct {
		Code    int64           `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

func decodeWireError(t *testing.T, body []byte) wireErrorPayload {
	t.Helper()
	var payload wireErrorPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode JSON-RPC error %s: %v", body, err)
	}
	if payload.JSONRPC != "2.0" {
		t.Fatalf("jsonrpc = %q, want 2.0", payload.JSONRPC)
	}
	if payload.Error.Code == 0 {
		t.Fatalf("error.code missing in %s", body)
	}
	if payload.Error.Message == "" {
		t.Fatalf("error.message missing in %s", body)
	}
	return payload
}

func rawInitialize(t *testing.T, endpoint string) string {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` +
		toolcall.ProtocolVersion + `","clientInfo":{"name":"raw","version":"0"},"capabilities":{}}}`
	response, payload := doRawPost(t, endpoint, body, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d, body = %s", response.StatusCode, payload)
	}
	sessionID := response.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatalf("initialize did not return Mcp-Session-Id: %s", payload)
	}
	return sessionID
}

// --- constructor -----------------------------------------------------------

func TestNewServerValidation(t *testing.T) {
	valid := defaultFake()

	cases := []struct {
		name     string
		endpoint string
		svc      toolcall.MCPUseCase
		maxBytes int64
	}{
		{name: "nil use case", endpoint: "/mcp", svc: nil, maxBytes: 1024},
		{name: "empty endpoint", endpoint: "", svc: valid, maxBytes: 1024},
		{name: "relative endpoint", endpoint: "mcp", svc: valid, maxBytes: 1024},
		{name: "absolute URL", endpoint: "http://example.test/mcp", svc: valid, maxBytes: 1024},
		{name: "zero max bytes", endpoint: "/mcp", svc: valid, maxBytes: 0},
		{name: "negative max bytes", endpoint: "/mcp", svc: valid, maxBytes: -1},
		{name: "list tools failure", endpoint: "/mcp", svc: &fakeMCPUseCase{listErr: errors.New("LIST_FAILED_SECRET")}, maxBytes: 1024},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, err := NewServer(tc.endpoint, tc.svc, tc.maxBytes)
			if server != nil {
				t.Fatalf("NewServer returned %+v, want nil", server)
			}
			gatewayErr := requireInternalError(t, err)
			if strings.Contains(gatewayErr.Message, "LIST_FAILED_SECRET") {
				t.Fatalf("assembly error leaked the cause: %q", gatewayErr.Message)
			}
		})
	}

	t.Run("schema marshal failure", func(t *testing.T) {
		svc := &fakeMCPUseCase{tools: []domain.ToolView{{
			Name:        "broken",
			InputSchema: domain.JSONSchemaObject{"type": make(chan int)},
		}}}
		if _, err := NewServer("/mcp", svc, 1024); err == nil {
			t.Fatal("expected an error for an unmarshalable input schema")
		} else {
			requireInternalError(t, err)
		}
	})
}

func TestNewServerSuccessAndAccessors(t *testing.T) {
	svc := defaultFake()
	server, err := NewServer("/custom/mcp", svc, 4096)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if server == nil {
		t.Fatal("NewServer returned nil")
	}
	if got := server.Path(); got != "/custom/mcp" {
		t.Fatalf("Path() = %q, want /custom/mcp", got)
	}
	if server.Handler() == nil {
		t.Fatal("Handler() returned nil")
	}

	var nilServer *Server
	if got := nilServer.Path(); got != "" {
		t.Fatalf("nil Path() = %q, want empty", got)
	}
	recorder := httptest.NewRecorder()
	nilServer.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("nil Handler status = %d, want 404", recorder.Code)
	}
}

func TestNewServerEmptyToolList(t *testing.T) {
	server, err := NewServer("/mcp", &fakeMCPUseCase{}, 4096)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if server == nil {
		t.Fatal("NewServer returned nil")
	}
}

// --- initialize / tools/list ----------------------------------------------

func TestInitializeCapabilitiesAndProtocolVersion(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)
	session := connectTestClient(t, httpServer)

	result := session.InitializeResult()
	if result == nil {
		t.Fatal("InitializeResult is nil")
	}
	if result.ProtocolVersion != toolcall.ProtocolVersion {
		t.Fatalf("protocolVersion = %q, want %q", result.ProtocolVersion, toolcall.ProtocolVersion)
	}
	if toolcall.ProtocolVersion != "2025-06-18" {
		t.Fatalf("frozen protocol constant changed: %q", toolcall.ProtocolVersion)
	}
	if result.ServerInfo == nil {
		t.Fatal("ServerInfo is nil")
	}
	if result.ServerInfo.Name != toolcall.ServerName || result.ServerInfo.Version != toolcall.ServerVersion {
		t.Fatalf("serverInfo = %+v, want %q/%q", result.ServerInfo, toolcall.ServerName, toolcall.ServerVersion)
	}

	capabilities := result.Capabilities
	if capabilities == nil {
		t.Fatal("Capabilities is nil")
	}
	if capabilities.Tools == nil {
		t.Fatal("tools capability is missing")
	}
	if capabilities.Tools.ListChanged {
		t.Fatal("tools.listChanged must be false")
	}
	if capabilities.Logging != nil || capabilities.Prompts != nil || capabilities.Resources != nil ||
		capabilities.Completions != nil || len(capabilities.Experimental) != 0 || len(capabilities.Extensions) != 0 {
		t.Fatalf("unexpected capabilities advertised: %+v", capabilities)
	}
}

func TestListToolsExposesRegisteredTools(t *testing.T) {
	svc := &fakeMCPUseCase{tools: []domain.ToolView{testTool("alpha"), testTool("zeta")}}
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	session := connectTestClient(t, httpServer)

	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(result.Tools) != 2 {
		t.Fatalf("tools = %d, want 2: %+v", len(result.Tools), result.Tools)
	}
	if result.Tools[0].Name != "alpha" || result.Tools[1].Name != "zeta" {
		t.Fatalf("tool names = %q/%q, want alpha/zeta", result.Tools[0].Name, result.Tools[1].Name)
	}
	if result.Tools[0].Description != "test tool alpha" {
		t.Fatalf("description = %q", result.Tools[0].Description)
	}
	schema, ok := result.Tools[0].InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map[string]any", result.Tools[0].InputSchema)
	}
	if schema["type"] != "object" {
		t.Fatalf("schema type = %v, want object", schema["type"])
	}
	if _, ok := schema["properties"]; !ok {
		t.Fatalf("schema properties missing: %#v", schema)
	}
}

// --- tools/call ------------------------------------------------------------

func TestCallToolSuccess(t *testing.T) {
	svc := defaultFake()
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	session := connectTestClient(t, httpServer)

	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"message": "hi"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result.IsError {
		t.Fatalf("CallTool returned IsError=true: %+v", result)
	}
	if len(result.Content) != 1 {
		t.Fatalf("content items = %d, want 1: %+v", len(result.Content), result.Content)
	}
	text, ok := result.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("content type = %T, want *TextContent", result.Content[0])
	}
	if text.Text != `{"status":200,"body":{"message":"hi"}}` {
		t.Fatalf("text = %q", text.Text)
	}
	if names := svc.callNames(); len(names) != 1 || names[0] != "echo" {
		t.Fatalf("use case calls = %v, want [echo]", names)
	}
	if got := svc.lastArgs(); got["message"] != "hi" {
		t.Fatalf("args = %#v", got)
	}
}

func TestCallToolPreservesLargeIntegerLiteral(t *testing.T) {
	svc := defaultFake()
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	session := connectTestClient(t, httpServer)

	_, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"message": "hi", "big": int64(9007199254740993)},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	args := svc.lastArgs()
	number, ok := args["big"].(json.Number)
	if !ok {
		t.Fatalf("args[big] type = %T, want json.Number", args["big"])
	}
	if number.String() != "9007199254740993" {
		t.Fatalf("args[big] = %q, want exact literal", number.String())
	}
}

func TestCallToolUnknownTool(t *testing.T) {
	svc := defaultFake()
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	session := connectTestClient(t, httpServer)

	_, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "missing-secret-tool"})
	if err == nil {
		t.Fatal("expected an error for an unknown tool")
	}
	var wireErr *jsonrpc.Error
	if !errors.As(err, &wireErr) {
		t.Fatalf("error type = %T, want *jsonrpc.Error: %v", err, err)
	}
	if wireErr.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("code = %d, want %d", wireErr.Code, jsonrpc.CodeInvalidParams)
	}
	if strings.Contains(wireErr.Message, "missing-secret-tool") {
		t.Fatalf("message echoed the client tool name: %q", wireErr.Message)
	}
	data := decodeErrorData(t, wireErr.Data)
	if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeUnknownTool {
		t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
	}
	if data.Message == "" || strings.Contains(data.Message, "missing-secret-tool") {
		t.Fatalf("data message = %q", data.Message)
	}
	if names := svc.callNames(); len(names) != 0 {
		t.Fatalf("unknown tool reached the use case: %v", names)
	}
	reported := svc.reportedUnknownTools()
	if len(reported) != 1 || reported[0] != "missing-secret-tool" {
		t.Fatalf("ReportUnknownTool calls = %v, want exactly one for the unknown tool", reported)
	}
}

func TestCallToolErrorMapping(t *testing.T) {
	svc := &fakeMCPUseCase{
		tools: []domain.ToolView{testTool("echo"), testTool("reject"), testTool("upstream"), testTool("generic")},
		callFn: func(name string, _ map[string]any) (toolcall.CallResult, error) {
			switch name {
			case "reject":
				return toolcall.CallResult{}, &domain.GatewayError{
					Category: domain.CategoryValidation,
					Code:     domain.CodeInvalidArguments,
					Message:  `property "count" must be an integer`,
				}
			case "upstream":
				return toolcall.CallResult{}, &domain.GatewayError{
					Category:       domain.CategoryUpstream,
					Code:           domain.CodeUpstreamHTTPStatus,
					Message:        "upstream returned a non-2xx status",
					UpstreamStatus: 503,
				}
			case "generic":
				return toolcall.CallResult{}, errors.New("BOOM_SECRET_INTERNAL_DETAIL")
			default:
				return toolcall.CallResult{}, nil
			}
		},
	}
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	session := connectTestClient(t, httpServer)

	t.Run("invalid arguments", func(t *testing.T) {
		_, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "reject"})
		var wireErr *jsonrpc.Error
		if !errors.As(err, &wireErr) {
			t.Fatalf("error type = %T: %v", err, err)
		}
		if wireErr.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("code = %d, want %d", wireErr.Code, jsonrpc.CodeInvalidParams)
		}
		data := decodeErrorData(t, wireErr.Data)
		if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeInvalidArguments {
			t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
		}
	})

	t.Run("upstream status", func(t *testing.T) {
		_, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "upstream"})
		var wireErr *jsonrpc.Error
		if !errors.As(err, &wireErr) {
			t.Fatalf("error type = %T: %v", err, err)
		}
		if wireErr.Code != jsonrpc.CodeInternalError {
			t.Fatalf("code = %d, want %d", wireErr.Code, jsonrpc.CodeInternalError)
		}
		data := decodeErrorData(t, wireErr.Data)
		if data.Category != string(domain.CategoryUpstream) || data.Code != domain.CodeUpstreamHTTPStatus {
			t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
		}
		if data.UpstreamStatus != 503 {
			t.Fatalf("data upstream_status = %d, want 503", data.UpstreamStatus)
		}
	})

	t.Run("generic error is redacted", func(t *testing.T) {
		_, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "generic"})
		var wireErr *jsonrpc.Error
		if !errors.As(err, &wireErr) {
			t.Fatalf("error type = %T: %v", err, err)
		}
		if strings.Contains(wireErr.Message, "BOOM_SECRET_INTERNAL_DETAIL") {
			t.Fatalf("message leaked the cause: %q", wireErr.Message)
		}
		data := decodeErrorData(t, wireErr.Data)
		if data.Category != string(domain.CategoryInternal) || data.Code != domain.CodeInternal {
			t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
		}
	})
}

// --- argument decoding -----------------------------------------------------

func TestDecodeArguments(t *testing.T) {
	cases := []struct {
		name    string
		req     *sdk.CallToolRequest
		wantNil bool
		wantErr bool
	}{
		{name: "nil request", req: nil, wantErr: true},
		{name: "nil params", req: &sdk.CallToolRequest{}, wantErr: true},
		{name: "empty arguments", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{}}, wantNil: true},
		{name: "null arguments", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage("null")}}, wantNil: true},
		{name: "whitespace arguments", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage("  \n\t ")}}, wantNil: true},
		{name: "object arguments", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(`{"a":1}`)}}},
		{name: "array root", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(`[1,2]`)}}, wantErr: true},
		{name: "string root", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(`"text"`)}}, wantErr: true},
		{name: "number root", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(`42`)}}, wantErr: true},
		{name: "boolean root", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(`true`)}}, wantErr: true},
		{name: "invalid json", req: &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(`{"a":`)}}, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, err := decodeArguments(tc.req)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("decodeArguments = %#v, want error", args)
				}
				var gatewayErr *domain.GatewayError
				if !errors.As(err, &gatewayErr) {
					t.Fatalf("error type = %T, want *domain.GatewayError", err)
				}
				if gatewayErr.Category != domain.CategoryValidation || gatewayErr.Code != domain.CodeInvalidArguments {
					t.Fatalf("category/code = %q/%q", gatewayErr.Category, gatewayErr.Code)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeArguments: %v", err)
			}
			if tc.wantNil {
				if args != nil {
					t.Fatalf("args = %#v, want nil", args)
				}
				return
			}
			if args == nil {
				t.Fatal("args = nil, want object")
			}
		})
	}
}

func TestDecodeArgumentsUsesNumber(t *testing.T) {
	req := &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{Arguments: json.RawMessage(
		`{"big":9007199254740993,"n":1.5,"s":"x","b":true,"arr":[1,2],"obj":{"k":"v"},"null":null}`,
	)}}
	args, err := decodeArguments(req)
	if err != nil {
		t.Fatalf("decodeArguments: %v", err)
	}

	big, ok := args["big"].(json.Number)
	if !ok || big.String() != "9007199254740993" {
		t.Fatalf("args[big] = %#v, want exact json.Number", args["big"])
	}
	number, ok := args["n"].(json.Number)
	if !ok || number.String() != "1.5" {
		t.Fatalf("args[n] = %#v, want json.Number 1.5", args["n"])
	}
	if args["s"] != "x" || args["b"] != true || args["null"] != nil {
		t.Fatalf("scalar decoding = %#v", args)
	}
	if _, ok := args["arr"].([]any); !ok {
		t.Fatalf("args[arr] = %T, want []any", args["arr"])
	}
	if _, ok := args["obj"].(map[string]any); !ok {
		t.Fatalf("args[obj] = %T, want map[string]any", args["obj"])
	}
}

// --- HTTP contract errors --------------------------------------------------

func TestBodyLimitReturnsJSONRPCError(t *testing.T) {
	const maxBytes = 256
	_, httpServer := newMCPTestServer(t, defaultFake(), maxBytes)

	body := `{"jsonrpc":"2.0","id":7,"method":"ping","params":{},"padding":"` + strings.Repeat("x", maxBytes*2) + `"}`
	response, payload := doRawPost(t, httpServer.URL, body, nil)

	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d: %s", response.StatusCode, http.StatusRequestEntityTooLarge, payload)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != jsonrpc.CodeInvalidRequest {
		t.Fatalf("error.code = %d, want %d", wire.Error.Code, jsonrpc.CodeInvalidRequest)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeRequestTooLarge {
		t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
	}
}

func TestMalformedJSONRPC(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)

	cases := []struct {
		name string
		body string
	}{
		{name: "truncated object", body: `{"jsonrpc":"2.0",`},
		{name: "plain text", body: `not json at all`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, nil)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			wire := decodeWireError(t, payload)
			if wire.Error.Code != jsonrpc.CodeParseError {
				t.Fatalf("error.code = %d, want %d", wire.Error.Code, jsonrpc.CodeParseError)
			}
			data := decodeErrorData(t, wire.Error.Data)
			if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeMalformedRequest {
				t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
			}
		})
	}
}

func TestUnsupportedMethodReturnsMalformedRequest(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)

	body := `{"jsonrpc":"2.0","id":"req-9","method":"resources/list","params":{}}`
	response, payload := doRawPost(t, httpServer.URL, body, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != jsonrpc.CodeInvalidRequest {
		t.Fatalf("error.code = %d, want %d", wire.Error.Code, jsonrpc.CodeInvalidRequest)
	}
	if got := string(wire.ID); got != `"req-9"` {
		t.Fatalf("id = %s, want \"req-9\"", got)
	}
	if strings.Contains(wire.Error.Message, "resources/list") {
		t.Fatalf("message echoed the unsupported method: %q", wire.Error.Message)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeMalformedRequest {
		t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
	}
}

// TestEnvelopeRejectsMalformedRequests covers the transport-level defects
// found by an independent HTTP probe: the SDK decodes JSON-RPC before
// receiving middleware, so malformed messages must be rejected by the outer
// wrapper with a contract error object (HTTP 200, code -32600, data.code
// MALFORMED_REQUEST) and no echo of methods, payloads or Go type names.
func TestEnvelopeRejectsMalformedRequests(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)
	sessionID := rawInitialize(t, httpServer.URL)
	headers := map[string]string{
		"Mcp-Session-Id":       sessionID,
		"Mcp-Protocol-Version": toolcall.ProtocolVersion,
	}

	cases := []struct {
		name      string
		body      string
		wantID    string
		forbidden []string
	}{
		{
			name:      "A tools/call without params",
			body:      `{"jsonrpc":"2.0","id":11,"method":"tools/call"}`,
			wantID:    "11",
			forbidden: []string{"tools/call", "missing required", "params"},
		},
		{
			name:      "C tools/call with non-string name",
			body:      `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":123}}`,
			wantID:    "12",
			forbidden: []string{"CallToolParams", "mcp.", "unmarshal", "123", "tools/call", "name"},
		},
		{
			name:      "C tools/call with non-object arguments",
			body:      `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"echo","arguments":[1]}}`,
			wantID:    "13",
			forbidden: []string{"CallToolParams", "mcp.", "unmarshal", "tools/call", "echo"},
		},
		{
			name:      "E tools/list with string params",
			body:      `{"jsonrpc":"2.0","id":14,"method":"tools/list","params":"x"}`,
			wantID:    "14",
			forbidden: []string{"ListToolsParams", "mcp.", "unmarshal", `"x"`, "tools/list"},
		},
		{
			name:      "H batch array",
			body:      `[{"jsonrpc":"2.0","id":18,"method":"tools/list"}]`,
			wantID:    "null",
			forbidden: []string{"tools/list", "batch"},
		},
		{
			name:      "I object id",
			body:      `{"jsonrpc":"2.0","id":{"a":1},"method":"ping","params":{}}`,
			wantID:    "null",
			forbidden: []string{"map[string]interface", "invalid ID", `"a"`},
		},
		{
			name:      "M initialize without params",
			body:      `{"jsonrpc":"2.0","id":30,"method":"initialize"}`,
			wantID:    "30",
			forbidden: []string{"initialize", "missing required"},
		},
		{
			name:      "N initialize with string params",
			body:      `{"jsonrpc":"2.0","id":31,"method":"initialize","params":"x"}`,
			wantID:    "31",
			forbidden: []string{"initializeParamsV2", "mcp.", "unmarshal", `"x"`, "initialize"},
		},
		{
			name:      "Q ping with string params",
			body:      `{"jsonrpc":"2.0","id":32,"method":"ping","params":"x"}`,
			wantID:    "32",
			forbidden: []string{"PingParams", "mcp.", "unmarshal", `"x"`, "ping"},
		},
		{
			name:      "R wrong jsonrpc version",
			body:      `{"jsonrpc":"1.0","id":33,"method":"ping","params":{}}`,
			wantID:    "33",
			forbidden: []string{"1.0", "version tag"},
		},
		{
			name:      "S missing jsonrpc",
			body:      `{"id":34,"method":"ping","params":{}}`,
			wantID:    "34",
			forbidden: []string{"invalid message version"},
		},
		{
			name:      "T boolean id",
			body:      `{"jsonrpc":"2.0","id":true,"method":"ping","params":{}}`,
			wantID:    "null",
			forbidden: []string{"bool", "invalid ID"},
		},
		{
			name:      "U non-string method",
			body:      `{"jsonrpc":"2.0","id":36,"method":123,"params":{}}`,
			wantID:    "36",
			forbidden: []string{"Go value of type", "cannot unmarshal", "123"},
		},
		{
			name:      "missing method",
			body:      `{"jsonrpc":"2.0","id":37,"params":{}}`,
			wantID:    "37",
			forbidden: []string{"method is required", "silently"},
		},
		{
			name:      "non-object root",
			body:      `"not-a-request"`,
			wantID:    "null",
			forbidden: []string{"not-a-request"},
		},
		{
			name:      "request method without id",
			body:      `{"jsonrpc":"2.0","method":"tools/list"}`,
			wantID:    "null",
			forbidden: []string{"tools/list"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, headers)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			if got := response.Header.Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json: %s", got, payload)
			}
			wire := decodeWireError(t, payload)
			if wire.Error.Code != jsonrpc.CodeInvalidRequest {
				t.Fatalf("error.code = %d, want %d: %s", wire.Error.Code, jsonrpc.CodeInvalidRequest, payload)
			}
			if got := string(wire.ID); got != tc.wantID {
				t.Fatalf("id = %s, want %s: %s", got, tc.wantID, payload)
			}
			data := decodeErrorData(t, wire.Error.Data)
			if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeMalformedRequest {
				t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
			}
			if data.Message == "" {
				t.Fatal("data.message is empty")
			}
			for _, token := range tc.forbidden {
				if strings.Contains(string(payload), token) {
					t.Fatalf("response leaked %q: %s", token, payload)
				}
			}
		})
	}
}

// TestNotificationHandling asserts known client notifications still reach the
// SDK, unknown ones are acknowledged with an empty 202, and neither path
// echoes the method name.
func TestNotificationHandling(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)

	known := []struct {
		method string
		body   string
	}{
		{method: "notifications/initialized", body: `{"jsonrpc":"2.0","method":"notifications/initialized"}`},
		{method: "notifications/cancelled", body: `{"jsonrpc":"2.0","method":"notifications/cancelled"}`},
		{method: "notifications/progress", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"t","progress":1}}`},
		{method: "notifications/roots/list_changed", body: `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`},
	}
	for _, tc := range known {
		t.Run(tc.method, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, nil)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, http.StatusAccepted, payload)
			}
			if len(payload) != 0 {
				t.Fatalf("body = %s, want empty", payload)
			}
		})
	}

	t.Run("unknown notification", func(t *testing.T) {
		body := `{"jsonrpc":"2.0","method":"notifications/whatever"}`
		response, payload := doRawPost(t, httpServer.URL, body, nil)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want %d: %s", response.StatusCode, http.StatusAccepted, payload)
		}
		if len(payload) != 0 {
			t.Fatalf("body = %s, want empty", payload)
		}
		if strings.Contains(string(payload), "whatever") {
			t.Fatalf("body echoed the method: %s", payload)
		}
	})

	t.Run("known notification with session keeps handshake usable", func(t *testing.T) {
		sessionID := rawInitialize(t, httpServer.URL)
		headers := map[string]string{
			"Mcp-Session-Id":       sessionID,
			"Mcp-Protocol-Version": toolcall.ProtocolVersion,
		}
		response, payload := doRawPost(t, httpServer.URL,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`, headers)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want %d: %s", response.StatusCode, http.StatusAccepted, payload)
		}
		if len(payload) != 0 {
			t.Fatalf("body = %s, want empty", payload)
		}

		response, payload = doRawPost(t, httpServer.URL,
			`{"jsonrpc":"2.0","id":71,"method":"tools/list","params":{}}`, headers)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("tools/list status = %d, want 200: %s", response.StatusCode, payload)
		}
		var result struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(payload, &result); err != nil {
			t.Fatalf("decode result: %v (%s)", err, payload)
		}
		if len(result.Result.Tools) != 1 || result.Result.Tools[0].Name != "echo" {
			t.Fatalf("tools = %+v, want [echo]", result.Result.Tools)
		}
	})
}

// TestValidRequestsPassEnvelope ensures the envelope pre-check does not reject
// valid request shapes.
func TestValidRequestsPassEnvelope(t *testing.T) {
	svc := defaultFake()
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	sessionID := rawInitialize(t, httpServer.URL)
	headers := map[string]string{
		"Mcp-Session-Id":       sessionID,
		"Mcp-Protocol-Version": toolcall.ProtocolVersion,
	}

	cases := []struct {
		name string
		body string
	}{
		{name: "tools/list without params", body: `{"jsonrpc":"2.0","id":81,"method":"tools/list"}`},
		{name: "tools/list null params", body: `{"jsonrpc":"2.0","id":82,"method":"tools/list","params":null}`},
		{name: "ping without params", body: `{"jsonrpc":"2.0","id":83,"method":"ping"}`},
		{name: "ping object params", body: `{"jsonrpc":"2.0","id":84,"method":"ping","params":{}}`},
		{name: "tools/call null arguments", body: `{"jsonrpc":"2.0","id":85,"method":"tools/call","params":{"name":"echo","arguments":null}}`},
		{name: "tools/call string id", body: `{"jsonrpc":"2.0","id":"call-86","method":"tools/call","params":{"name":"echo","arguments":{"message":"hi"}}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, headers)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			var envelope struct {
				Error  json.RawMessage `json:"error"`
				Result json.RawMessage `json:"result"`
			}
			if err := json.Unmarshal(payload, &envelope); err != nil {
				t.Fatalf("decode response: %v (%s)", err, payload)
			}
			if len(envelope.Error) != 0 {
				t.Fatalf("unexpected JSON-RPC error: %s", payload)
			}
			if len(envelope.Result) == 0 {
				t.Fatalf("missing result: %s", payload)
			}
		})
	}
}

func TestSessionScopedCallsOverRawHTTP(t *testing.T) {
	svc := defaultFake()
	svc.tools = []domain.ToolView{testTool("echo")}
	_, httpServer := newMCPTestServer(t, svc, 1<<20)

	sessionID := rawInitialize(t, httpServer.URL)
	headers := map[string]string{
		"Mcp-Session-Id":       sessionID,
		"Mcp-Protocol-Version": toolcall.ProtocolVersion,
	}

	t.Run("unknown tool", func(t *testing.T) {
		before := len(svc.reportedUnknownTools())
		body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope","arguments":{}}}`
		response, payload := doRawPost(t, httpServer.URL, body, headers)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
		}
		wire := decodeWireError(t, payload)
		data := decodeErrorData(t, wire.Error.Data)
		if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeUnknownTool {
			t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
		}
		reported := svc.reportedUnknownTools()
		if len(reported) != before+1 || reported[len(reported)-1] != "nope" {
			t.Fatalf("ReportUnknownTool calls = %v, want one additional for nope", reported)
		}
		if names := svc.callNames(); len(names) != 0 {
			t.Fatalf("unknown tool reached the use case: %v", names)
		}
	})

	t.Run("successful call", func(t *testing.T) {
		before := len(svc.reportedUnknownTools())
		body := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"message":"raw"}}}`
		response, payload := doRawPost(t, httpServer.URL, body, headers)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
		}
		var result struct {
			Result struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(payload, &result); err != nil {
			t.Fatalf("decode result: %v (%s)", err, payload)
		}
		if len(result.Result.Content) != 1 || result.Result.Content[0].Type != "text" {
			t.Fatalf("result content = %+v", result.Result.Content)
		}
		if result.Result.Content[0].Text != `{"status":200,"body":{"message":"hi"}}` {
			t.Fatalf("text = %q", result.Result.Content[0].Text)
		}
		if reported := svc.reportedUnknownTools(); len(reported) != before {
			t.Fatalf("known tool reported as unknown: %v", reported)
		}
	})
}

func TestGetAndDeleteAreNotMisclassified(t *testing.T) {
	server, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			request, err := http.NewRequest(method, httpServer.URL, nil)
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			response, err := httpServer.Client().Do(request)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer response.Body.Close()
			payload, err := io.ReadAll(io.LimitReader(response.Body, 8192))
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			if strings.Contains(string(payload), `"code":"`+domain.CodeMalformedRequest+`"`) ||
				strings.Contains(string(payload), `"code":"`+domain.CodeRequestTooLarge+`"`) {
				t.Fatalf("%s was misclassified by the gateway wrapper: %s", method, payload)
			}
			if response.StatusCode == http.StatusOK {
				t.Fatalf("%s unexpectedly succeeded: %s", method, payload)
			}
		})
	}

	if server.Path() != "/mcp" {
		t.Fatalf("Path() = %q", server.Path())
	}
}

func TestHandlerIsPathIndependent(t *testing.T) {
	server, err := NewServer("/mcp", defaultFake(), 1<<20)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/custom/mcp", server.Handler())
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` +
		toolcall.ProtocolVersion + `","clientInfo":{"name":"raw","version":"0"},"capabilities":{}}}`
	response, payload := doRawPost(t, httpServer.URL+"/custom/mcp", body, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
	}
	var result struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode result: %v (%s)", err, payload)
	}
	if result.Result.ProtocolVersion != toolcall.ProtocolVersion {
		t.Fatalf("protocolVersion = %q", result.Result.ProtocolVersion)
	}
}

// TestUnsupportedMethodNotificationPrefix documents that notifications are not
// rejected by the method allow-list guard.
func TestSupportedMethodClassification(t *testing.T) {
	supported := []string{
		methodInitialize,
		methodPing,
		methodToolsList,
		methodToolsCall,
		notificationPrefix + "initialized",
		notificationPrefix + "cancelled",
	}
	for _, method := range supported {
		if !isSupportedMethod(method) {
			t.Fatalf("isSupportedMethod(%q) = false, want true", method)
		}
	}
	unsupported := []string{
		"resources/list",
		"prompts/list",
		"logging/setLevel",
		"completion/complete",
		"",
	}
	for _, method := range unsupported {
		if isSupportedMethod(method) {
			t.Fatalf("isSupportedMethod(%q) = true, want false", method)
		}
	}
}

// TestValidateEnvelope unit-tests the pre-SDK decision table.
func TestValidateEnvelope(t *testing.T) {
	allowed := []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":"a","method":"tools/list","params":{"cursor":"c"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`,
	}
	for _, body := range allowed {
		if envelopeErr, intercepted := validateEnvelope([]byte(body)); intercepted {
			t.Fatalf("validateEnvelope(%s) intercepted: %+v", body, envelopeErr)
		}
	}

	rejected := []struct {
		body   string
		silent bool
	}{
		{body: `[]`},
		{body: `null`},
		{body: `{"jsonrpc":"2.0","id":1}`},
		{body: `{"jsonrpc":"2.0","id":1,"method":""}`},
		{body: `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`},
		{body: `{"jsonrpc":"2.0","id":1.5,"method":"nope"}`},
		{body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":""}}`},
		{body: `{"jsonrpc":"2.0","method":"notifications/unknown"}`, silent: true},
		{body: `{"jsonrpc":"2.0","method":"ping"}`},
	}
	for _, tc := range rejected {
		envelopeErr, intercepted := validateEnvelope([]byte(tc.body))
		if !intercepted || envelopeErr == nil {
			t.Fatalf("validateEnvelope(%s) not intercepted", tc.body)
		}
		if envelopeErr.silent != tc.silent {
			t.Fatalf("validateEnvelope(%s).silent = %v, want %v", tc.body, envelopeErr.silent, tc.silent)
		}
		if !tc.silent && envelopeErr.message == "" {
			t.Fatalf("validateEnvelope(%s) has no message", tc.body)
		}
	}
}

// TestEnvelopeFieldLevelRejections covers the second-round defects found by an
// independent field-level probe: the SDK's own params decode failures surface
// as code 0 errors that echo Go type names and payload fragments, and a
// numeric id that does not fit int64 escapes as a plain-text HTTP 400. Every
// case must instead produce the frozen gateway contract error.
func TestEnvelopeFieldLevelRejections(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)
	sessionID := rawInitialize(t, httpServer.URL)
	sessionHeaders := map[string]string{
		"Mcp-Session-Id":       sessionID,
		"Mcp-Protocol-Version": toolcall.ProtocolVersion,
	}

	cases := []struct {
		name    string
		body    string
		wantID  string
		headers map[string]string
	}{
		{
			name:   "initialize protocolVersion number",
			body:   `{"jsonrpc":"2.0","id":101,"method":"initialize","params":{"protocolVersion":123,"capabilities":{}}}`,
			wantID: "101",
		},
		{
			name:   "initialize capabilities string",
			body:   `{"jsonrpc":"2.0","id":102,"method":"initialize","params":{"protocolVersion":"` + toolcall.ProtocolVersion + `","capabilities":"x"}}`,
			wantID: "102",
		},
		{
			name:   "initialize clientInfo number",
			body:   `{"jsonrpc":"2.0","id":103,"method":"initialize","params":{"protocolVersion":"` + toolcall.ProtocolVersion + `","clientInfo":5}}`,
			wantID: "103",
		},
		{
			name:   "initialize _meta number",
			body:   `{"jsonrpc":"2.0","id":104,"method":"initialize","params":{"protocolVersion":"` + toolcall.ProtocolVersion + `","_meta":123}}`,
			wantID: "104",
		},
		{
			name:    "tools/list cursor number",
			body:    `{"jsonrpc":"2.0","id":105,"method":"tools/list","params":{"cursor":123}}`,
			wantID:  "105",
			headers: sessionHeaders,
		},
		{
			name:    "tools/list _meta number",
			body:    `{"jsonrpc":"2.0","id":106,"method":"tools/list","params":{"_meta":123}}`,
			wantID:  "106",
			headers: sessionHeaders,
		},
		{
			name:    "tools/call _meta number",
			body:    `{"jsonrpc":"2.0","id":107,"method":"tools/call","params":{"name":"echo","arguments":{},"_meta":123}}`,
			wantID:  "107",
			headers: sessionHeaders,
		},
		{
			name:    "ping _meta number",
			body:    `{"jsonrpc":"2.0","id":108,"method":"ping","params":{"_meta":123}}`,
			wantID:  "108",
			headers: sessionHeaders,
		},
		{
			name:    "id overflow",
			body:    `{"jsonrpc":"2.0","id":1e999,"method":"ping","params":{}}`,
			wantID:  "null",
			headers: sessionHeaders,
		},
		{
			name:    "id fraction",
			body:    `{"jsonrpc":"2.0","id":1.5,"method":"ping","params":{}}`,
			wantID:  "null",
			headers: sessionHeaders,
		},
	}

	forbidden := []string{
		"mcp.", "initializeParams", "clientCapabilities", "Implementation",
		"CallToolParams", "ListToolsParams", "PingParams",
		"unmarshal", "Go value of type", "cannot unmarshal",
		"protocolVersion", "capabilities", "clientInfo", "cursor", "_meta",
		"1e999", "malformed payload", "invalid numeric ID",
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, tc.headers)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			if got := response.Header.Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json: %s", got, payload)
			}
			wire := decodeWireError(t, payload)
			if wire.Error.Code != jsonrpc.CodeInvalidRequest {
				t.Fatalf("error.code = %d, want %d: %s", wire.Error.Code, jsonrpc.CodeInvalidRequest, payload)
			}
			if got := string(wire.ID); got != tc.wantID {
				t.Fatalf("id = %s, want %s: %s", got, tc.wantID, payload)
			}
			data := decodeErrorData(t, wire.Error.Data)
			if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeMalformedRequest {
				t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
			}
			if data.Message == "" {
				t.Fatal("data.message is empty")
			}
			for _, token := range forbidden {
				if strings.Contains(string(payload), token) {
					t.Fatalf("response leaked %q: %s", token, payload)
				}
			}
		})
	}
}

// TestNotificationParamsValidation proves malformed known-notification params
// are intercepted silently (empty 202) instead of reaching the SDK, which
// answers them with a plain-text HTTP 400.
func TestNotificationParamsValidation(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)

	invalid := []struct {
		name string
		body string
	}{
		{name: "progress without params", body: `{"jsonrpc":"2.0","method":"notifications/progress"}`},
		{name: "progress string params", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":"x"}`},
		{name: "progress without token", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progress":1}}`},
		{name: "progress without progress", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"t"}}`},
		{name: "progress object token", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":{"k":1},"progress":1}}`},
		{name: "progress string progress", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"t","progress":"x"}}`},
		{name: "progress _meta number", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"t","progress":1,"_meta":123}}`},
		{name: "cancelled without params", body: `{"jsonrpc":"2.0","method":"notifications/cancelled"}`},
		{name: "cancelled string params", body: `{"jsonrpc":"2.0","method":"notifications/cancelled","params":"x"}`},
		{name: "cancelled missing requestId", body: `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{}}`},
		{name: "cancelled object requestId", body: `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":{"k":1}}}`},
		{name: "initialized _meta number", body: `{"jsonrpc":"2.0","method":"notifications/initialized","params":{"_meta":123}}`},
		{name: "roots _meta number", body: `{"jsonrpc":"2.0","method":"notifications/roots/list_changed","params":{"_meta":123}}`},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, nil)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, http.StatusAccepted, payload)
			}
			if len(payload) != 0 {
				t.Fatalf("body = %s, want empty", payload)
			}
			// The interception itself is asserted at the unit level below;
			// externally the SDK's plain-text 400 is the regression signal.
			if strings.Contains(string(payload), "mcp.") || strings.Contains(string(payload), "unmarshal") {
				t.Fatalf("response leaked internals: %s", payload)
			}
		})
	}

	valid := []struct {
		name string
		body string
	}{
		{name: "initialized without params", body: `{"jsonrpc":"2.0","method":"notifications/initialized"}`},
		{name: "initialized object params", body: `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`},
		{name: "roots without params", body: `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`},
		{name: "progress string token", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"t","progress":1}}`},
		{name: "progress numeric token", body: `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":7,"progress":1.5,"message":"half","total":2}}`},
		{name: "cancelled string requestId", body: `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"req-1","reason":"done"}}`},
		{name: "cancelled numeric requestId", body: `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, nil)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, http.StatusAccepted, payload)
			}
			if len(payload) != 0 {
				t.Fatalf("body = %s, want empty", payload)
			}
		})
	}

	// Unit-level assertions: malformed known notifications are intercepted and
	// marked silent; valid ones are forwarded unchanged.
	for _, tc := range invalid {
		envelopeErr, intercepted := validateEnvelope([]byte(tc.body))
		if !intercepted || envelopeErr == nil || !envelopeErr.silent {
			t.Fatalf("validateEnvelope(%s) = %+v, intercepted=%v, want silent interception", tc.body, envelopeErr, intercepted)
		}
	}
	for _, tc := range valid {
		if envelopeErr, intercepted := validateEnvelope([]byte(tc.body)); intercepted {
			t.Fatalf("validateEnvelope(%s) intercepted: %+v", tc.body, envelopeErr)
		}
	}
}

// TestEnvelopeFieldLevelAllowsValidParams guards against over-rejection from
// the SDK-type pre-check.
func TestEnvelopeFieldLevelAllowsValidParams(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)

	initializeBodies := []struct {
		name string
		body string
	}{
		{name: "initialize empty params", body: `{"jsonrpc":"2.0","id":201,"method":"initialize","params":{}}`},
		{
			name: "initialize full params",
			body: `{"jsonrpc":"2.0","id":202,"method":"initialize","params":{"protocolVersion":"` + toolcall.ProtocolVersion +
				`","capabilities":{"roots":{"listChanged":true}},"clientInfo":{"name":"probe","version":"1"},"_meta":{}}}`,
		},
	}
	for _, tc := range initializeBodies {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, nil)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			var envelope struct {
				Error  json.RawMessage `json:"error"`
				Result struct {
					ProtocolVersion string `json:"protocolVersion"`
				} `json:"result"`
			}
			if err := json.Unmarshal(payload, &envelope); err != nil {
				t.Fatalf("decode response: %v (%s)", err, payload)
			}
			if len(envelope.Error) != 0 {
				t.Fatalf("unexpected JSON-RPC error: %s", payload)
			}
			if envelope.Result.ProtocolVersion == "" {
				t.Fatalf("missing protocolVersion result: %s", payload)
			}
		})
	}

	sessionID := rawInitialize(t, httpServer.URL)
	sessionHeaders := map[string]string{
		"Mcp-Session-Id":       sessionID,
		"Mcp-Protocol-Version": toolcall.ProtocolVersion,
	}

	requestBodies := []struct {
		name string
		body string
	}{
		{name: "tools/list empty params", body: `{"jsonrpc":"2.0","id":203,"method":"tools/list","params":{}}`},
		{name: "tools/list _meta object", body: `{"jsonrpc":"2.0","id":204,"method":"tools/list","params":{"_meta":{}}}`},
		{name: "tools/list null params", body: `{"jsonrpc":"2.0","id":206,"method":"tools/list","params":null}`},
		{name: "ping _meta object", body: `{"jsonrpc":"2.0","id":207,"method":"ping","params":{"_meta":{}}}`},
		{name: "ping null params", body: `{"jsonrpc":"2.0","id":208,"method":"ping","params":null}`},
		{name: "tools/call _meta object", body: `{"jsonrpc":"2.0","id":209,"method":"tools/call","params":{"name":"echo","arguments":{"message":"hi"},"_meta":{}}}`},
		{
			name: "tools/call progress token",
			body: `{"jsonrpc":"2.0","id":210,"method":"tools/call","params":{"name":"echo","arguments":{"message":"hi"},"_meta":{"progressToken":9}}}`,
		},
	}
	for _, tc := range requestBodies {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, sessionHeaders)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			var envelope struct {
				Error  json.RawMessage `json:"error"`
				Result json.RawMessage `json:"result"`
			}
			if err := json.Unmarshal(payload, &envelope); err != nil {
				t.Fatalf("decode response: %v (%s)", err, payload)
			}
			if len(envelope.Error) != 0 {
				t.Fatalf("unexpected JSON-RPC error: %s", payload)
			}
			if len(envelope.Result) == 0 {
				t.Fatalf("missing result: %s", payload)
			}
		})
	}

	// A string cursor is shape-legal at the envelope layer. The SDK rejects an
	// unknown opaque cursor; the adapter must forward it (not return the
	// envelope MALFORMED_REQUEST) and give that error the gateway data shape.
	t.Run("tools/list string cursor forwarded", func(t *testing.T) {
		body := `{"jsonrpc":"2.0","id":205,"method":"tools/list","params":{"cursor":"abc"}}`
		if envelopeErr, intercepted := validateEnvelope([]byte(body)); intercepted {
			t.Fatalf("envelope intercepted a string cursor: %+v", envelopeErr)
		}
		response, payload := doRawPost(t, httpServer.URL, body, sessionHeaders)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
		}
		if got := response.Header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json: %s", got, payload)
		}
		wire := decodeWireError(t, payload)
		if wire.Error.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("error.code = %d, want %d: %s", wire.Error.Code, jsonrpc.CodeInvalidParams, payload)
		}
		data := decodeErrorData(t, wire.Error.Data)
		if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeInvalidArguments {
			t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
		}
	})
}

// TestEmptyRequestBodyReturnsJSONRPCError covers the empty-body leak: the SDK
// answers a body-less POST with plain-text HTTP 400, so the wrapper must map it
// to the same contract parse error used for whitespace-only bodies.
func TestEmptyRequestBodyReturnsJSONRPCError(t *testing.T) {
	_, httpServer := newMCPTestServer(t, defaultFake(), 1<<20)
	sessionID := rawInitialize(t, httpServer.URL)
	sessionHeaders := map[string]string{
		"Mcp-Session-Id":       sessionID,
		"Mcp-Protocol-Version": toolcall.ProtocolVersion,
	}

	cases := []struct {
		name    string
		body    string
		headers map[string]string
	}{
		{name: "empty body", body: ""},
		{name: "empty body with session", body: "", headers: sessionHeaders},
		{name: "space body", body: "   "},
		{name: "newline body", body: "\n"},
		{name: "crlf whitespace body", body: "\r\n\t", headers: sessionHeaders},
	}

	forbidden := []string{
		"text/plain", "non-empty body", "mcp.", "unmarshal",
		"Go value of type", "cannot unmarshal",
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, payload := doRawPost(t, httpServer.URL, tc.body, tc.headers)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
			}
			if got := response.Header.Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json: %s", got, payload)
			}
			wire := decodeWireError(t, payload)
			if wire.Error.Code != jsonrpc.CodeParseError {
				t.Fatalf("error.code = %d, want %d: %s", wire.Error.Code, jsonrpc.CodeParseError, payload)
			}
			if got := string(wire.ID); got != "null" {
				t.Fatalf("id = %s, want null: %s", got, payload)
			}
			data := decodeErrorData(t, wire.Error.Data)
			if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeMalformedRequest {
				t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
			}
			if data.Message != malformedRequestMessage {
				t.Fatalf("data.message = %q, want %q", data.Message, malformedRequestMessage)
			}
			for _, token := range forbidden {
				if strings.Contains(string(payload), token) {
					t.Fatalf("response leaked %q: %s", token, payload)
				}
			}
		})
	}

	t.Run("GET empty body is not intercepted", func(t *testing.T) {
		request, err := http.NewRequest(http.MethodGet, httpServer.URL, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		response, err := httpServer.Client().Do(request)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		defer response.Body.Close()
		payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		if strings.Contains(string(payload), "-32700") {
			t.Fatalf("GET empty body was intercepted as a parse error: status=%d body=%s", response.StatusCode, payload)
		}
	})

	t.Run("valid tools/list unaffected", func(t *testing.T) {
		response, payload := doRawPost(t, httpServer.URL,
			`{"jsonrpc":"2.0","id":301,"method":"tools/list","params":{}}`, sessionHeaders)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
		}
		var envelope struct {
			Error  json.RawMessage `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(payload, &envelope); err != nil {
			t.Fatalf("decode response: %v (%s)", err, payload)
		}
		if len(envelope.Error) != 0 || len(envelope.Result) == 0 {
			t.Fatalf("unexpected response: %s", payload)
		}
	})

	t.Run("valid tools/call unaffected", func(t *testing.T) {
		response, payload := doRawPost(t, httpServer.URL,
			`{"jsonrpc":"2.0","id":302,"method":"tools/call","params":{"name":"echo","arguments":{"message":"hi"}}}`, sessionHeaders)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
		}
		var envelope struct {
			Error  json.RawMessage `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(payload, &envelope); err != nil {
			t.Fatalf("decode response: %v (%s)", err, payload)
		}
		if len(envelope.Error) != 0 || len(envelope.Result) == 0 {
			t.Fatalf("unexpected response: %s", payload)
		}
	})
}

// failingReadCloser fails every Read so the wrapper's body I/O error branch can
// be exercised; httptest cannot inject a failing server-side body.
type failingReadCloser struct {
	err error
}

func (f failingReadCloser) Read(_ []byte) (int, error) { return 0, f.err }
func (f failingReadCloser) Close() error               { return nil }

// TestWrapReadErrorReturnsJSONRPCError asserts a body read failure is mapped
// like other malformed input (HTTP 200, parse error, no leaked cause).
func TestWrapReadErrorReturnsJSONRPCError(t *testing.T) {
	server := &Server{endpoint: "/mcp"}
	innerCalled := false
	handler := server.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		innerCalled = true
	}), 1024)

	request := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	request.Body = failingReadCloser{err: errors.New("BOOM_READ_SECRET")}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if innerCalled {
		t.Fatal("read failure reached the SDK handler")
	}
	response := recorder.Result()
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", response.StatusCode, payload)
	}
	if got := response.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json: %s", got, payload)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != jsonrpc.CodeParseError {
		t.Fatalf("error.code = %d, want %d: %s", wire.Error.Code, jsonrpc.CodeParseError, payload)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeMalformedRequest {
		t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
	}
	if strings.Contains(string(payload), "BOOM_READ_SECRET") {
		t.Fatalf("response leaked the read error: %s", payload)
	}
}

// TestHelpersDoNotPanic ensures the fake recorder stays race-free when the
// server handler runs concurrently.
func TestConcurrentToolCalls(t *testing.T) {
	svc := defaultFake()
	_, httpServer := newMCPTestServer(t, svc, 1<<20)
	session := connectTestClient(t, httpServer)

	const calls = 20
	var wait sync.WaitGroup
	wait.Add(calls)
	for index := 0; index < calls; index++ {
		go func(index int) {
			defer wait.Done()
			_, err := session.CallTool(context.Background(), &sdk.CallToolParams{
				Name:      "echo",
				Arguments: map[string]any{"message": fmt.Sprintf("m-%02d", index)},
			})
			if err != nil {
				t.Errorf("CallTool(%d): %v", index, err)
			}
		}(index)
	}
	wait.Wait()

	if names := svc.callNames(); len(names) != calls {
		t.Fatalf("use case calls = %d, want %d", len(names), calls)
	}
}
