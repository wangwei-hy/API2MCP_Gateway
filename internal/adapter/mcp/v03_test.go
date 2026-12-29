package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/application/clientauth"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---- fakes ----

type v03FakeAuth struct {
	lastCred clientauth.RequestCredentials
	calls    int
}

func (a *v03FakeAuth) Authenticate(_ context.Context, cred clientauth.RequestCredentials) (*clientauth.Identity, error) {
	a.calls++
	a.lastCred = cred
	if cred.APIKey != "" && cred.BearerToken != "" {
		return nil, domain.NewError(domain.CategoryAuthentication, domain.CodeAuthAmbiguousCredential, "multiple credentials supplied")
	}
	if cred.APIKey == "" && cred.BearerToken == "" {
		return nil, domain.NewError(domain.CategoryAuthentication, domain.CodeAuthRequired, "authentication required")
	}
	if cred.APIKey == "good-key" || cred.BearerToken == "client-jwt" {
		return &clientauth.Identity{ClientID: "cli-1", Roles: []string{"role:tool-publisher"}}, nil
	}
	return nil, domain.NewError(domain.CategoryAuthentication, domain.CodeAuthInvalidCredential, "invalid credential")
}

type v03FakeUC struct {
	tools           []domain.ToolView
	hints           map[string]bool
	serviceDisabled bool
	listErr         error
	listRetryAfter  int
	callResult      toolcall.CallResult
	callErr         error
	callRetryAfter  int

	listCalls    int
	callCalls    int
	lastMethod   string
	lastClientID string
	lastRoles    []string
	lastCallName string
}

func (u *v03FakeUC) ListToolsForClient(_ context.Context, _ string, method, clientID string, roles []string) ([]domain.ToolView, map[string]bool, bool, int, error) {
	u.listCalls++
	u.lastMethod = method
	u.lastClientID = clientID
	u.lastRoles = roles
	if u.listErr != nil {
		return nil, nil, false, u.listRetryAfter, u.listErr
	}
	return u.tools, u.hints, u.serviceDisabled, 0, nil
}

func (u *v03FakeUC) CallForClient(_ context.Context, in toolcall.ServerCallInput, clientID string, roles []string) (toolcall.CallResult, int, error) {
	u.callCalls++
	u.lastCallName = in.Name
	u.lastClientID = clientID
	u.lastRoles = roles
	if u.callErr != nil {
		return toolcall.CallResult{}, u.callRetryAfter, u.callErr
	}
	return u.callResult, 0, nil
}

func v03TestHandler(t *testing.T, repo *msFakeServers, uc V03ServerToolUseCase, auth ClientAuthenticator, maxBytes int64) *httptest.Server {
	t.Helper()
	if repo == nil {
		repo = &msFakeServers{items: map[string]*domain.McpServer{
			"srv-1": {ID: "srv-1", Endpoint: "/mcp/sales", Enabled: true},
		}}
	}
	router, err := NewRouter(ports.Repositories{Servers: repo})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	server, err := NewV03MultiServerServer(router, uc, auth, maxBytes)
	if err != nil {
		t.Fatalf("NewV03MultiServerServer: %v", err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return httpServer
}

func v03Post(t *testing.T, url, body string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		request.Header.Set(k, v)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer response.Body.Close()
	payload := make([]byte, 0)
	buf := make([]byte, 4096)
	for {
		n, readErr := response.Body.Read(buf)
		if n > 0 {
			payload = append(payload, buf[:n]...)
		}
		if readErr != nil {
			break
		}
	}
	return response, payload
}

func v03InitBody() string {
	return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` +
		toolcall.ProtocolVersion + `","capabilities":{},"clientInfo":{"name":"v03","version":"1"}}}`
}

func v03Init(t *testing.T, url string, headers map[string]string) string {
	t.Helper()
	response, payload := v03Post(t, url, v03InitBody(), headers)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d body=%s", response.StatusCode, payload)
	}
	session := response.Header.Get("Mcp-Session-Id")
	if session == "" {
		t.Fatalf("initialize missing session: %s", payload)
	}
	return session
}

func v03AuthHeaders() map[string]string {
	return map[string]string{"X-API-Key": "good-key"}
}

func v03SessionHeaders(session string) map[string]string {
	h := v03AuthHeaders()
	h["Mcp-Session-Id"] = session
	return h
}

// ---- authentication ----

func TestV03UnauthenticatedRejectedBeforeProtocol(t *testing.T) {
	uc := &v03FakeUC{tools: []domain.ToolView{{Name: "secretTool", Description: "secret"}}}
	auth := &v03FakeAuth{}
	httpServer := v03TestHandler(t, nil, uc, auth, 1<<20)

	cases := []struct {
		name    string
		headers map[string]string
	}{
		{name: "missing", headers: nil},
		{name: "empty api key", headers: map[string]string{"X-API-Key": "   "}},
		{name: "empty bearer", headers: map[string]string{"Authorization": "Bearer "}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, body := range []string{
				v03InitBody(),
				`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
				`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"secretTool","arguments":{}}}`,
			} {
				response, payload := v03Post(t, httpServer.URL+"/mcp/sales", body, tc.headers)
				if response.StatusCode != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401: %s", response.StatusCode, payload)
				}
				if got := response.Header.Get("WWW-Authenticate"); got != mcpWWWAuthenticate {
					t.Fatalf("WWW-Authenticate = %q", got)
				}
				wire := decodeWireError(t, payload)
				if wire.Error.Code != codeAuthError {
					t.Fatalf("error.code = %d, want %d", wire.Error.Code, codeAuthError)
				}
				data := decodeErrorData(t, wire.Error.Data)
				if data.Category != string(domain.CategoryAuthentication) || data.Code != domain.CodeAuthRequired ||
					data.Message != "authentication required" {
					t.Fatalf("data = %+v", data)
				}
				if strings.Contains(string(payload), "secretTool") || strings.Contains(string(payload), "secret") {
					t.Fatalf("unauthenticated response leaked metadata: %s", payload)
				}
			}
		})
	}
	if uc.listCalls != 0 || uc.callCalls != 0 {
		t.Fatalf("use case reached before auth: list=%d call=%d", uc.listCalls, uc.callCalls)
	}
}

func TestV03DualCredentialRejected(t *testing.T) {
	uc := &v03FakeUC{}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	response, payload := v03Post(t, httpServer.URL+"/mcp/sales", v03InitBody(), map[string]string{
		"X-API-Key":     "good-key",
		"Authorization": "Bearer client-jwt",
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", response.StatusCode, payload)
	}
	if got := response.Header.Get("WWW-Authenticate"); got != "" {
		t.Fatalf("dual credential must not set WWW-Authenticate: %q", got)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != codeAuthError {
		t.Fatalf("error.code = %d, want %d", wire.Error.Code, codeAuthError)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Category != string(domain.CategoryAuthentication) || data.Code != domain.CodeAuthAmbiguousCredential ||
		data.Message != "multiple credentials supplied" {
		t.Fatalf("data = %+v", data)
	}
	if uc.listCalls != 0 || uc.callCalls != 0 {
		t.Fatalf("use case reached on dual credential: list=%d call=%d", uc.listCalls, uc.callCalls)
	}
}

func TestV03InvalidCredentialAndCrossFace(t *testing.T) {
	httpServer := v03TestHandler(t, nil, &v03FakeUC{}, &v03FakeAuth{}, 1<<20)
	for _, headers := range []map[string]string{
		{"X-API-Key": "bad-key"},
		{"Authorization": "Bearer admin-jwt"},
	} {
		response, payload := v03Post(t, httpServer.URL+"/mcp/sales", v03InitBody(), headers)
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", response.StatusCode, payload)
		}
		if got := response.Header.Get("WWW-Authenticate"); got != mcpWWWAuthenticate {
			t.Fatalf("WWW-Authenticate = %q", got)
		}
		wire := decodeWireError(t, payload)
		if wire.Error.Code != codeAuthError {
			t.Fatalf("error.code = %d, want %d", wire.Error.Code, codeAuthError)
		}
		data := decodeErrorData(t, wire.Error.Data)
		if data.Category != string(domain.CategoryAuthentication) || data.Code != domain.CodeAuthInvalidCredential ||
			data.Message != "invalid credential" {
			t.Fatalf("data = %+v", data)
		}
	}
}

// ---- tools/list annotations and filtering ----

func TestV03ToolsListAnnotationsAndFiltering(t *testing.T) {
	uc := &v03FakeUC{
		tools: []domain.ToolView{
			{Name: "highTool", Description: "High risk", InputSchema: domain.JSONSchemaObject{"type": "object"}},
			{Name: "lowTool", Description: "Low risk", InputSchema: domain.JSONSchemaObject{"type": "object"}},
		},
		hints: map[string]bool{"highTool": true, "lowTool": false},
	}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())

	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, v03SessionHeaders(session))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("tools/list status = %d body=%s", response.StatusCode, payload)
	}
	var result struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Annotations struct {
					DestructiveHint *bool `json:"destructiveHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode tools/list: %v (%s)", err, payload)
	}
	if len(result.Result.Tools) != 2 {
		t.Fatalf("tools = %+v", result.Result.Tools)
	}
	byName := map[string]struct {
		desc string
		hint *bool
	}{}
	for _, tool := range result.Result.Tools {
		byName[tool.Name] = struct {
			desc string
			hint *bool
		}{tool.Description, tool.Annotations.DestructiveHint}
	}
	high := byName["highTool"]
	if high.hint == nil || !*high.hint {
		t.Fatalf("highTool destructiveHint = %v, want true", high.hint)
	}
	if !strings.Contains(high.desc, destructiveWarning) {
		t.Fatalf("highTool description missing warning: %q", high.desc)
	}
	low := byName["lowTool"]
	if low.hint == nil || *low.hint {
		t.Fatalf("lowTool destructiveHint = %v, want false", low.hint)
	}
	if strings.Contains(low.desc, destructiveWarning) {
		t.Fatalf("lowTool description must not carry warning: %q", low.desc)
	}
	if uc.lastMethod != "tools/list" || uc.lastClientID != "cli-1" || len(uc.lastRoles) != 1 {
		t.Fatalf("identity not forwarded: method=%q client=%q roles=%v", uc.lastMethod, uc.lastClientID, uc.lastRoles)
	}
}

// ---- error contract ----

func TestV03UnknownToolIsByteIdenticalAndReachedUseCase(t *testing.T) {
	uc := &v03FakeUC{callErr: domain.NewError(domain.CategoryValidation, domain.CodeUnknownTool, "tool not found")}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())

	var bodies [][]byte
	for _, name := range []string{"missing", "unauthorized"} {
		body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`
		response, payload := v03Post(t, httpServer.URL+"/mcp/sales", body, v03SessionHeaders(session))
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404: %s", name, response.StatusCode, payload)
		}
		if got := response.Header.Get("WWW-Authenticate"); got != "" {
			t.Fatalf("unknown tool must not set WWW-Authenticate: %q", got)
		}
		wire := decodeWireError(t, payload)
		if wire.Error.Code != -32602 {
			t.Fatalf("error.code = %d, want -32602", wire.Error.Code)
		}
		data := decodeErrorData(t, wire.Error.Data)
		if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeUnknownTool ||
			data.Message != "tool not found" {
			t.Fatalf("data = %+v", data)
		}
		bodies = append(bodies, payload)
	}
	if string(bodies[0]) != string(bodies[1]) {
		t.Fatalf("unauthorized and missing tool responses differ:\n%s\n%s", bodies[0], bodies[1])
	}
	if uc.callCalls != 2 {
		t.Fatalf("CallForClient calls = %d, want 2 (adapter must not short-circuit policy)", uc.callCalls)
	}
}

func TestV03RateLimit429WithRetryAfter(t *testing.T) {
	uc := &v03FakeUC{
		callErr:        domain.NewError(domain.CategoryPolicy, domain.CodeRateLimitExceeded, "rate limit exceeded; retry later"),
		callRetryAfter: 60,
	}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())

	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"any","arguments":{}}}`,
		v03SessionHeaders(session))
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", response.StatusCode, payload)
	}
	if got := response.Header.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != codeRateLimitError {
		t.Fatalf("error.code = %d, want %d", wire.Error.Code, codeRateLimitError)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Category != string(domain.CategoryPolicy) || data.Code != domain.CodeRateLimitExceeded ||
		data.Message != "rate limit exceeded; retry later" {
		t.Fatalf("data = %+v", data)
	}
}

func TestV03RateLimitOnToolsList(t *testing.T) {
	uc := &v03FakeUC{
		listErr:        domain.NewError(domain.CategoryPolicy, domain.CodeRateLimitExceeded, "rate limit exceeded; retry later"),
		listRetryAfter: 30,
	}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	// initialize also builds the server; make the fake return tools for
	// initialize by using a separate list error only for tools/list.
	uc.listErr = nil
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())
	uc.listErr = domain.NewError(domain.CategoryPolicy, domain.CodeRateLimitExceeded, "rate limit exceeded; retry later")

	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":9,"method":"tools/list","params":{}}`, v03SessionHeaders(session))
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("tools/list status = %d, want 429: %s", response.StatusCode, payload)
	}
	if got := response.Header.Get("Retry-After"); got != "30" {
		t.Fatalf("Retry-After = %q, want 30", got)
	}
	wire := decodeWireError(t, payload)
	data := decodeErrorData(t, wire.Error.Data)
	if wire.Error.Code != codeRateLimitError || data.Code != domain.CodeRateLimitExceeded {
		t.Fatalf("wire = %+v data=%+v", wire, data)
	}
}

func TestV03CredentialUnavailable502(t *testing.T) {
	uc := &v03FakeUC{callErr: domain.NewError(domain.CategoryCredential, domain.CodeCredentialUnavailable, "upstream credential is unavailable")}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())
	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"any","arguments":{}}}`,
		v03SessionHeaders(session))
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502: %s", response.StatusCode, payload)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != codeCredentialError {
		t.Fatalf("error.code = %d, want %d", wire.Error.Code, codeCredentialError)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Category != string(domain.CategoryCredential) || data.Code != domain.CodeCredentialUnavailable ||
		data.Message != "upstream credential is unavailable" {
		t.Fatalf("data = %+v", data)
	}
}

func TestV03ServerDisabled409(t *testing.T) {
	repo := &msFakeServers{items: map[string]*domain.McpServer{
		"srv-1": {ID: "srv-1", Endpoint: "/mcp/sales", Enabled: false},
	}}
	uc := &v03FakeUC{}
	httpServer := v03TestHandler(t, repo, uc, &v03FakeAuth{}, 1<<20)
	for _, body := range []string{
		v03InitBody(),
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"any","arguments":{}}}`,
	} {
		response, payload := v03Post(t, httpServer.URL+"/mcp/sales", body, v03AuthHeaders())
		if response.StatusCode != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", response.StatusCode, payload)
		}
		wire := decodeWireError(t, payload)
		if wire.Error.Code != -32601 {
			t.Fatalf("error.code = %d, want -32601", wire.Error.Code)
		}
		data := decodeErrorData(t, wire.Error.Data)
		if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeServerDisabled ||
			data.Message != "mcp server is disabled" {
			t.Fatalf("data = %+v", data)
		}
	}
}

func TestV03ServiceDisabledOnlyOnToolsList(t *testing.T) {
	uc := &v03FakeUC{serviceDisabled: true}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())

	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, v03SessionHeaders(session))
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("tools/list status = %d, want 409: %s", response.StatusCode, payload)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != -32601 {
		t.Fatalf("error.code = %d, want -32601", wire.Error.Code)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Code != domain.CodeServiceDisabled || data.Message != "api service is disabled" {
		t.Fatalf("data = %+v", data)
	}

	// tools/call must stay UNKNOWN_TOOL, not SERVICE_DISABLED.
	uc.callErr = domain.NewError(domain.CategoryValidation, domain.CodeUnknownTool, "tool not found")
	response, payload = v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"any","arguments":{}}}`,
		v03SessionHeaders(session))
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("tools/call status = %d, want 404: %s", response.StatusCode, payload)
	}
	data = decodeErrorData(t, decodeWireError(t, payload).Error.Data)
	if data.Code != domain.CodeUnknownTool {
		t.Fatalf("tools/call data.code = %q, want UNKNOWN_TOOL", data.Code)
	}
}

func TestV03MalformedAndOversizedRequests(t *testing.T) {
	httpServer := v03TestHandler(t, nil, &v03FakeUC{}, &v03FakeAuth{}, 128)
	response, payload := v03Post(t, httpServer.URL+"/mcp/sales", `{"jsonrpc":"2.0",`, v03AuthHeaders())
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed status = %d, want 400: %s", response.StatusCode, payload)
	}
	wire := decodeWireError(t, payload)
	if wire.Error.Code != -32600 {
		t.Fatalf("malformed error.code = %d, want -32600", wire.Error.Code)
	}
	data := decodeErrorData(t, wire.Error.Data)
	if data.Code != domain.CodeMalformedRequest || data.Message != "malformed JSON-RPC request" {
		t.Fatalf("malformed data = %+v", data)
	}

	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{},"pad":"` + strings.Repeat("x", 512) + `"}`
	response, payload = v03Post(t, httpServer.URL+"/mcp/sales", big, v03AuthHeaders())
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413: %s", response.StatusCode, payload)
	}
	wire = decodeWireError(t, payload)
	data = decodeErrorData(t, wire.Error.Data)
	if wire.Error.Code != -32600 || data.Code != domain.CodeRequestTooLarge || data.Message != "request body too large" {
		t.Fatalf("oversized wire=%+v data=%+v", wire, data)
	}
}

func TestV03InvalidArgumentsAndInternalErrors(t *testing.T) {
	uc := &v03FakeUC{callErr: domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "field name is required")}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())
	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"any","arguments":{}}}`,
		v03SessionHeaders(session))
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid arguments status = %d, want 400: %s", response.StatusCode, payload)
	}
	wire := decodeWireError(t, payload)
	data := decodeErrorData(t, wire.Error.Data)
	if wire.Error.Code != -32602 || data.Code != domain.CodeInvalidArguments || data.Message != "field name is required" {
		t.Fatalf("invalid arguments wire=%+v data=%+v", wire, data)
	}

	uc.callErr = domain.NewError(domain.CategoryInternal, domain.CodeInternal, "internal error")
	response, payload = v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"any","arguments":{}}}`,
		v03SessionHeaders(session))
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("internal status = %d, want 500: %s", response.StatusCode, payload)
	}
	wire = decodeWireError(t, payload)
	data = decodeErrorData(t, wire.Error.Data)
	if wire.Error.Code != -32603 || data.Code != domain.CodeInternal {
		t.Fatalf("internal wire=%+v data=%+v", wire, data)
	}
}

func TestV03CallToolSuccess(t *testing.T) {
	uc := &v03FakeUC{callResult: toolcall.CallResult{Content: []toolcall.Content{{Type: "text", Text: `{"ok":true}`}}}}
	httpServer := v03TestHandler(t, nil, uc, &v03FakeAuth{}, 1<<20)
	session := v03Init(t, httpServer.URL+"/mcp/sales", v03AuthHeaders())
	response, payload := v03Post(t, httpServer.URL+"/mcp/sales",
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"any","arguments":{"a":1}}}`,
		v03SessionHeaders(session))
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
		t.Fatalf("decode call result: %v (%s)", err, payload)
	}
	if len(result.Result.Content) != 1 || result.Result.Content[0].Type != "text" ||
		result.Result.Content[0].Text != `{"ok":true}` {
		t.Fatalf("call result = %+v", result.Result.Content)
	}
	if uc.callCalls != 1 || uc.lastCallName != "any" {
		t.Fatalf("call forwarding = %d name=%q", uc.callCalls, uc.lastCallName)
	}
}
