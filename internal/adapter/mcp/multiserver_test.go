package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

type msFakeServers struct{ items map[string]*domain.McpServer }

func (f *msFakeServers) Create(context.Context, *domain.McpServer) error { return nil }
func (f *msFakeServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	return f.items[id], nil
}
func (f *msFakeServers) GetByEndpoint(_ context.Context, endpoint string) (*domain.McpServer, error) {
	for _, s := range f.items {
		if s.Endpoint == endpoint {
			return s, nil
		}
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
}
func (f *msFakeServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	return nil, 0, nil
}
func (f *msFakeServers) ExistsByName(context.Context, string) (bool, error)     { return false, nil }
func (f *msFakeServers) ExistsByEndpoint(context.Context, string) (bool, error) { return false, nil }
func (f *msFakeServers) Update(context.Context, *domain.McpServer) error        { return nil }
func (f *msFakeServers) Delete(context.Context, string) error                   { return nil }
func (f *msFakeServers) Associate(context.Context, string, string) error        { return nil }
func (f *msFakeServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *msFakeServers) Associations(context.Context, string) ([]domain.ServerToolAssociation, error) {
	return nil, nil
}
func (f *msFakeServers) DissolveOnDisable(context.Context, string) error { return nil }

type msFakeUC struct {
	tools        []domain.ToolView
	calls        int
	reportedName string
}

func (u *msFakeUC) ListTools(_ context.Context, _ string) ([]domain.ToolView, error) {
	return u.tools, nil
}
func (u *msFakeUC) Call(_ context.Context, in toolcall.ServerCallInput) (toolcall.CallResult, error) {
	u.calls++
	return toolcall.CallResult{Content: []toolcall.Content{{Type: "text", Text: in.Name}}}, nil
}
func (u *msFakeUC) ReportUnknownTool(_ context.Context, name string) { u.reportedName = name }

func TestRouterResolveUsesPersistedEndpointAndEnabledFlag(t *testing.T) {
	repo := &msFakeServers{items: map[string]*domain.McpServer{
		"srv-1": {ID: "srv-1", Endpoint: "/mcp/sales", Enabled: true},
	}}
	router, err := NewRouter(ports.Repositories{Servers: repo})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	got, err := router.Resolve("/mcp/sales")
	if err != nil || got.ID != "srv-1" {
		t.Fatalf("Resolve = %+v, %v", got, err)
	}
	if _, err := router.Resolve("/mcp/missing"); err == nil ||
		!strings.Contains(err.Error(), domain.CodeNotFound) {
		t.Fatalf("missing endpoint error = %v", err)
	}
	repo.items["srv-1"].Enabled = false
	if _, err := router.Resolve("/mcp/sales"); err == nil ||
		!strings.Contains(err.Error(), domain.CodeServerDisabled) {
		t.Fatalf("disabled server error = %v", err)
	}
	repo.items["srv-1"].Enabled = true
	repo.items["srv-1"].Endpoint = "/mcp/support"
	if _, err := router.Resolve("/mcp/sales"); err == nil {
		t.Fatal("renamed endpoint must stop resolving old path")
	}
	if got, err := router.Resolve("/mcp/support"); err != nil || got.ID != "srv-1" {
		t.Fatalf("renamed endpoint resolve = %+v, %v", got, err)
	}
}

func postRPC(t *testing.T, h http.Handler, session, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp/sales", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMultiServerHandlerInitializeAndToolsList(t *testing.T) {
	repo := &msFakeServers{items: map[string]*domain.McpServer{
		"srv-1": {ID: "srv-1", Endpoint: "/mcp/sales", Enabled: true},
	}}
	router, err := NewRouter(ports.Repositories{Servers: repo})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	uc := &msFakeUC{tools: []domain.ToolView{{
		Name:         "getPet",
		Description:  "Get a pet",
		InputSchema:  domain.JSONSchemaObject{"type": "object"},
		OperationKey: "op-1",
	}}}
	handler, err := NewMultiServerServer(router, uc, 1<<20)
	if err != nil {
		t.Fatalf("NewMultiServerServer: %v", err)
	}
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	rec := postRPC(t, handler.Handler(), "", initBody)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "2025-06-18") {
		t.Fatalf("initialize: code=%d body=%s", rec.Code, rec.Body.String())
	}
	session := rec.Header().Get("Mcp-Session-Id")
	if session == "" {
		t.Fatal("initialize must return a session id")
	}
	rec = postRPC(t, handler.Handler(), session, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "getPet") {
		t.Fatalf("tools/list: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMultiServerHandlerDisabledEndpointAndUnknownTool(t *testing.T) {
	repo := &msFakeServers{items: map[string]*domain.McpServer{
		"srv-1": {ID: "srv-1", Endpoint: "/mcp/sales", Enabled: true},
	}}
	router, err := NewRouter(ports.Repositories{Servers: repo})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	uc := &msFakeUC{}
	handler, err := NewMultiServerServer(router, uc, 1<<20)
	if err != nil {
		t.Fatalf("NewMultiServerServer: %v", err)
	}

	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	initRec := postRPC(t, handler.Handler(), "", initBody)
	session := initRec.Header().Get("Mcp-Session-Id")

	repo.items["srv-1"].Enabled = false
	rec := postRPC(t, handler.Handler(), "", initBody)
	if !strings.Contains(rec.Body.String(), domain.CodeServerDisabled) {
		t.Fatalf("disabled server must return SERVER_DISABLED: body=%s", rec.Body.String())
	}
	repo.items["srv-1"].Enabled = true

	rec = postRPC(t, handler.Handler(), session, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"noSuchTool","arguments":{}}}`)
	if !strings.Contains(rec.Body.String(), domain.CodeUnknownTool) {
		t.Fatalf("unknown tool data.code missing: body=%s", rec.Body.String())
	}
	if uc.reportedName != "noSuchTool" {
		t.Fatalf("ReportUnknownTool name = %q", uc.reportedName)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil && len(bytes.TrimSpace(rec.Body.Bytes())) > 0 {
		t.Fatalf("response is not JSON: %v", err)
	}
}
