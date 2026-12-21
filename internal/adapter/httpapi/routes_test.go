package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/application/adminquery"
	"github.com/api2mcp/gateway/internal/application/browsing"
	"github.com/api2mcp/gateway/internal/application/design"
	"github.com/api2mcp/gateway/internal/application/mapping"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/servermgmt"
	"github.com/api2mcp/gateway/internal/application/service"
	"github.com/api2mcp/gateway/internal/application/testworkbench"
	"github.com/api2mcp/gateway/internal/domain"
)

// Minimal in-memory fakes implementing the real use case interfaces.

type rtServices struct {
	items   map[string]*domain.ApiService
	deleted bool
}

func (f *rtServices) Create(_ context.Context, in service.ServiceCreateInput) (*domain.ApiService, error) {
	if strings.TrimSpace(in.Name) == "" {
		e := domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "name required")
		return nil, e
	}
	svc := &domain.ApiService{ID: "s-" + in.Name, Name: in.Name, BaseURL: in.BaseURL, Status: domain.ServiceStatusActive}
	f.items[svc.ID] = svc
	return svc, nil
}
func (f *rtServices) Get(_ context.Context, id string) (*domain.ApiService, error) {
	if v, ok := f.items[id]; ok {
		return v, nil
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
}
func (f *rtServices) Update(_ context.Context, in service.ServiceUpdateInput) error {
	if _, ok := f.items[in.ID]; !ok {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	return nil
}
func (f *rtServices) Disable(_ context.Context, id string) error {
	if _, ok := f.items[id]; !ok {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	return nil
}
func (f *rtServices) Enable(_ context.Context, id string) error { return nil }
func (f *rtServices) Delete(_ context.Context, id string) error {
	if _, ok := f.items[id]; !ok {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "service not found")
	}
	f.deleted = true
	return nil
}
func (f *rtServices) ImportSpec(_ context.Context, in service.SpecImportInput) (*domain.SpecVersion, error) {
	if in.Version == "" {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "version required")
	}
	return &domain.SpecVersion{ID: "spec-1", ServiceID: in.ServiceID, Version: in.Version}, nil
}

type rtBrowsing struct{}

func (rtBrowsing) List(_ context.Context, _ string, _ ports.OperationFilter, p ports.Page) (browsing.OperationPage, error) {
	return browsing.OperationPage{Items: []domain.Operation{{ID: "op-1", Method: "GET", Path: "/pets"}}, Total: 1, Page: 1, Size: 10}, nil
}
func (rtBrowsing) Detail(_ context.Context, id string) (browsing.OperationDetail, error) {
	if id != "op-1" {
		return browsing.OperationDetail{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "operation not found")
	}
	return browsing.OperationDetail{Operation: domain.Operation{ID: "op-1"}, CanCreateTool: true}, nil
}

type rtServers struct {
	items map[string]*domain.McpServer
}

func (f *rtServers) Create(_ context.Context, in servermgmt.ServerCreateInput) (*domain.McpServer, error) {
	if in.Endpoint == "" {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "endpoint required")
	}
	srv := &domain.McpServer{ID: "srv-" + in.Name, Name: in.Name, Endpoint: in.Endpoint, Transport: "streamable_http", Enabled: true}
	f.items[srv.ID] = srv
	return srv, nil
}
func (f *rtServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	if v, ok := f.items[id]; ok {
		return v, nil
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
}
func (f *rtServers) List(_ context.Context, _ ports.Page) ([]domain.McpServer, int, error) {
	out := make([]domain.McpServer, 0, len(f.items))
	for _, v := range f.items {
		out = append(out, *v)
	}
	return out, len(out), nil
}
func (f *rtServers) Update(_ context.Context, in servermgmt.ServerUpdateInput) error { return nil }
func (f *rtServers) Enable(_ context.Context, id string) error                       { return nil }
func (f *rtServers) Disable(_ context.Context, id string) error                      { return nil }
func (f *rtServers) Delete(_ context.Context, id string) error                       { return nil }
func (f *rtServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *rtServers) Associate(_ context.Context, serverID, toolID string) error {
	if toolID == "conflict" {
		return domain.NewError(domain.CategoryValidation, domain.CodeNameConflict, "name conflict")
	}
	return nil
}
func (f *rtServers) ClientConfig(_ context.Context, id string) (servermgmt.ClientConfig, error) {
	srv, err := f.Get(nil, id)
	if err != nil {
		return servermgmt.ClientConfig{}, err
	}
	return servermgmt.ClientConfig{ServerID: srv.ID, ServerName: srv.Name, Endpoint: srv.Endpoint, Transport: "streamable_http", ProtocolVersion: "2025-06-18"}, nil
}

type rtAdmin struct{}

func (rtAdmin) Dashboard(context.Context) (adminquery.DashboardCounts, error) {
	return adminquery.DashboardCounts{Services: 2, Servers: 1, EnabledServers: 1}, nil
}
func (rtAdmin) List(_ context.Context, kind adminquery.ResourceKind, f adminquery.ListFilter, p ports.Page) (adminquery.ResourcePage, error) {
	if kind == adminquery.KindService && f.Search == "boom" {
		return adminquery.ResourcePage{}, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable")
	}
	return adminquery.ResourcePage{Items: []string{"item"}, Total: 1, Page: p.Offset/p.Limit + 1, Size: p.Limit}, nil
}

func newTestAPI() *API {
	uow := &rtUoW{
		drafts: map[string]*domain.ToolDraft{},
		params: map[string][]domain.ParameterMapping{},
		output: map[string][]domain.OutputMapping{},
	}
	return NewAPI(Dependencies{
		Services:  &rtServices{items: map[string]*domain.ApiService{}},
		Browsing:  rtBrowsing{},
		Servers:   &rtServers{items: map[string]*domain.McpServer{}},
		Admin:     rtAdmin{},
		Design:    &rtDesign{inner: design.NewUseCase(uow)},
		Mapping:   &rtMapping{inner: mapping.NewUseCase(uow)},
		Publish:   rtPublish{},
		Workbench: rtWorkbench{},
	})
}

// rtUoW provides a transaction-free repository bundle over the fake stores so
// the design/mapping use cases can serve reads (CR-V02-0007).
type rtUoW struct {
	drafts map[string]*domain.ToolDraft
	params map[string][]domain.ParameterMapping
	output map[string][]domain.OutputMapping
}

func (u *rtUoW) Within(_ context.Context, fn func(repos ports.Repositories) error) error {
	return fn(u.repos())
}

func (u *rtUoW) Repos() ports.Repositories {
	return u.repos()
}

func (u *rtUoW) repos() ports.Repositories {
	return ports.Repositories{
		Tools:             &rtToolRepo{u: u},
		ParameterMappings: &rtParamRepo{u: u},
		OutputMappings:    &rtOutputRepo{u: u},
		Servers:           rtUoWServers{},
	}
}

// rtUoWServers satisfies the target-server existence check in design.Create
// (CR-V02-0007): every ID resolves.
type rtUoWServers struct{}

func (rtUoWServers) Create(context.Context, *domain.McpServer) error { return nil }
func (rtUoWServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	return &domain.McpServer{ID: id, Name: "srv-" + id, Enabled: true}, nil
}
func (rtUoWServers) GetByEndpoint(context.Context, string) (*domain.McpServer, error) {
	return nil, nil
}
func (rtUoWServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	return nil, 0, nil
}
func (rtUoWServers) ExistsByName(context.Context, string) (bool, error)     { return false, nil }
func (rtUoWServers) ExistsByEndpoint(context.Context, string) (bool, error) { return false, nil }
func (rtUoWServers) Update(context.Context, *domain.McpServer) error        { return nil }
func (rtUoWServers) Delete(context.Context, string) error                   { return nil }
func (rtUoWServers) Associate(context.Context, string, string) error        { return nil }
func (rtUoWServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (rtUoWServers) Associations(context.Context, string) ([]domain.ServerToolAssociation, error) {
	return nil, nil
}
func (rtUoWServers) DissolveOnDisable(context.Context, string) error { return nil }

type rtToolRepo struct{ u *rtUoW }

func (r *rtToolRepo) CreateDraft(_ context.Context, d *domain.ToolDraft) error {
	r.u.drafts[d.ID] = d
	return nil
}
func (r *rtToolRepo) GetDraft(_ context.Context, id string) (*domain.ToolDraft, error) {
	d, ok := r.u.drafts[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "tool draft not found")
	}
	copied := *d
	return &copied, nil
}
func (r *rtToolRepo) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return nil, 0, nil
}
func (r *rtToolRepo) UpdateDraft(_ context.Context, d *domain.ToolDraft) error {
	r.u.drafts[d.ID] = d
	return nil
}
func (r *rtToolRepo) DeleteDraft(_ context.Context, id string) error {
	delete(r.u.drafts, id)
	return nil
}
func (r *rtToolRepo) ExistsByName(_ context.Context, serverID, name string) (bool, error) {
	for _, d := range r.u.drafts {
		if d.TargetServerID == serverID && d.Name == name {
			return true, nil
		}
	}
	return false, nil
}
func (r *rtToolRepo) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	return nil
}
func (r *rtToolRepo) LatestPublished(context.Context, string) (*domain.PublishedToolVersion, error) {
	return nil, nil
}
func (r *rtToolRepo) References(context.Context, string) ([]ports.Reference, error) {
	return nil, nil
}

type rtParamRepo struct{ u *rtUoW }

func (r *rtParamRepo) List(_ context.Context, draftID string) ([]domain.ParameterMapping, error) {
	return r.u.params[draftID], nil
}
func (r *rtParamRepo) Replace(_ context.Context, draftID string, ms []domain.ParameterMapping) error {
	r.u.params[draftID] = ms
	return nil
}

type rtOutputRepo struct{ u *rtUoW }

func (r *rtOutputRepo) List(_ context.Context, draftID string) ([]domain.OutputMapping, error) {
	return r.u.output[draftID], nil
}
func (r *rtOutputRepo) Replace(_ context.Context, draftID string, ms []domain.OutputMapping) error {
	r.u.output[draftID] = ms
	return nil
}

type rtDesign struct{ inner *design.UseCase }

func (d *rtDesign) Create(ctx context.Context, in design.DraftCreateInput) (*domain.ToolDraft, error) {
	return d.inner.Create(ctx, in)
}
func (d *rtDesign) Save(ctx context.Context, in design.DraftSaveInput) error {
	return d.inner.Save(ctx, in)
}
func (d *rtDesign) Get(ctx context.Context, draftID string) (*domain.ToolDraft, error) {
	return d.inner.Get(ctx, draftID)
}
func (d *rtDesign) Clone(ctx context.Context, draftID string) (*domain.ToolDraft, error) {
	return d.inner.Clone(ctx, draftID)
}
func (d *rtDesign) Delete(ctx context.Context, draftID string) error {
	return d.inner.Delete(ctx, draftID)
}

type rtMapping struct{ inner *mapping.UseCase }

func (m *rtMapping) SaveParams(ctx context.Context, draftID string, ms []domain.ParameterMapping) error {
	return m.inner.SaveParams(ctx, draftID, ms)
}
func (m *rtMapping) SaveOutput(ctx context.Context, draftID string, ms []domain.OutputMapping) error {
	return m.inner.SaveOutput(ctx, draftID, ms)
}

// SaveOutputConfirmed exposes the CR-V02-0011 confirmation path so the HTTP
// layer exercises the real mapping normalization in tests.
func (m *rtMapping) SaveOutputConfirmed(ctx context.Context, draftID string, ms []domain.OutputMapping, confirmSensitiveExposure bool) error {
	return m.inner.SaveOutputConfirmed(ctx, draftID, ms, confirmSensitiveExposure)
}
func (m *rtMapping) ListParams(ctx context.Context, draftID string) ([]domain.ParameterMapping, error) {
	return m.inner.ListParams(ctx, draftID)
}
func (m *rtMapping) ListOutput(ctx context.Context, draftID string) ([]domain.OutputMapping, error) {
	return m.inner.ListOutput(ctx, draftID)
}

type rtPublish struct{}

func (rtPublish) Publish(_ context.Context, draftID string) (*domain.PublishedToolVersion, error) {
	if strings.TrimSpace(draftID) == "" {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "draft id required")
	}
	if draftID == "bad-draft" {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodePublishValidationFailed, "publish validation failed")
	}
	ref := "petstore_key"
	return &domain.PublishedToolVersion{
		ID:      "pv-1",
		ToolID:  draftID,
		Version: 1,
		Snapshot: domain.ToolSnapshot{
			Name:              "getPet",
			InputSchema:       domain.JSONSchemaObject{"type": "object", "additionalProperties": false},
			Bindings:          []domain.PropertyBinding{{Name: "id", In: domain.InPath, Required: true}},
			ParameterMappings: []domain.ParameterMapping{{Name: "id", Location: domain.LocationPath, TargetField: "id"}},
			OutputMappings:    []domain.OutputMapping{{FieldPath: "id", NewName: "id"}},
			CredentialRefIDs:  []string{ref},
			ProtocolMetadata:  map[string]any{"protocol_version": "2025-06-18"},
		},
	}, nil
}
func (rtPublish) Disable(_ context.Context, draftID string) error {
	if draftID == "missing" {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "tool draft not found")
	}
	return nil
}

type rtWorkbench struct{}

func (rtWorkbench) Form(context.Context, string) (testworkbench.InputFormSchema, error) {
	return testworkbench.InputFormSchema{}, nil
}
func (rtWorkbench) Test(_ context.Context, in testworkbench.TestRunInput) (testworkbench.TestRunResult, error) {
	if in.Args == nil || len(in.Args) == 0 {
		return testworkbench.TestRunResult{
			ValidationStatus: testworkbench.ValidationFailed,
			DurationMS:       1,
			ErrorCategory:    domain.CategoryValidation,
			Test:             true,
		}, domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "arguments required")
	}
	return testworkbench.TestRunResult{
		ValidationStatus: testworkbench.ValidationPassed,
		UpstreamStatus:   200,
		DurationMS:       48,
		MappedOutput:     map[string]any{"id": 42},
		Test:             true,
		CorrelationID:    "0123456789abcdef0123456789abcdef",
	}, nil
}
func (rtWorkbench) Cancel(context.Context, string) error { return nil }

func do(api *API, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	api.Routes().ServeHTTP(rec, req)
	return rec
}

func TestServiceRoutes(t *testing.T) {
	api := newTestAPI()
	rec := do(api, http.MethodPost, "/api/v1/services", `{"name":"petstore","base_url":"http://127.0.0.1:9090"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "petstore") {
		t.Fatalf("create service: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/services/s-petstore", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get service: %d", rec.Code)
	}
	rec = do(api, http.MethodPatch, "/api/v1/services/s-petstore", `{"name":"petstore2","base_url":"http://127.0.0.1:9090"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch service: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodPost, "/api/v1/services/s-petstore/disable", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: %d", rec.Code)
	}
	rec = do(api, http.MethodPost, "/api/v1/services/s-petstore/enable", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("enable: %d", rec.Code)
	}
	rec = do(api, http.MethodPost, "/api/v1/services/s-petstore/specs", `{"version":"v1","local_path":"testdata/openapi/petstore.json"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "v1") {
		t.Fatalf("import spec: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodDelete, "/api/v1/services/s-petstore", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec = do(api, http.MethodGet, "/api/v1/services/missing", "")
	var body ErrBody
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusNotFound || body.Error.Code != domain.CodeNotFound {
		t.Fatalf("missing service: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodPost, "/api/v1/services", `{"name":"","base_url":""}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid service: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBrowsingAndAdminRoutes(t *testing.T) {
	api := newTestAPI()
	rec := do(api, http.MethodGet, "/api/v1/specs/spec-1/operations?page=1&size=10&method=GET", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/pets") {
		t.Fatalf("operations: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/operations/op-1", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"can_create_tool":true`) {
		t.Fatalf("operation detail: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/operations/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing operation: %d", rec.Code)
	}
	rec = do(api, http.MethodGet, "/api/v1/dashboard", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"services":2`) {
		t.Fatalf("dashboard: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/services?q=boom", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("db unavailable: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/services?page=2&size=5", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"page":2`) {
		t.Fatalf("pagination: %d %s", rec.Code, rec.Body.String())
	}
}

func TestServerRoutes(t *testing.T) {
	api := newTestAPI()
	rec := do(api, http.MethodPost, "/api/v1/servers", `{"name":"sales-mcp","endpoint":"/mcp/sales"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create server: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/servers", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sales-mcp") {
		t.Fatalf("list servers: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodPost, "/api/v1/servers/srv-sales-mcp/tools", `{"tool_id":"t-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("associate: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodPost, "/api/v1/servers/srv-sales-mcp/tools", `{"tool_id":"conflict"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("name conflict: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/servers/srv-sales-mcp/client-config", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "2025-06-18") || strings.Contains(strings.ToLower(rec.Body.String()), "token") {
		t.Fatalf("client config: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/api/v1/servers/srv-sales-mcp/enable", "/api/v1/servers/srv-sales-mcp/disable"} {
		rec = do(api, http.MethodPost, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
	rec = do(api, http.MethodDelete, "/api/v1/servers/srv-sales-mcp", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete server: %d", rec.Code)
	}
	rec = do(api, http.MethodGet, "/api/v1/tools", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("tools list: %d %s", rec.Code, rec.Body.String())
	}
}

func TestToolLifecycleRoutes(t *testing.T) {
	api := newTestAPI()

	// Create a draft (dto-v0.2.md §4.1).
	rec := do(api, http.MethodPost, "/api/v1/tools", `{"name":"getPet","description":"fetch a pet","target_server_id":"srv-1","source_operation_id":"op-1","source_spec_version_id":"spec-1","input_schema":{"type":"object","additionalProperties":false,"properties":{"id":{"type":"integer"}},"required":["id"]}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create draft: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID     string         `json:"id"`
		Status string         `json:"status"`
		Name   string         `json:"name"`
		Schema map[string]any `json:"input_schema"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if created.ID == "" || created.Status != "Draft" || created.Name != "getPet" || created.Schema["type"] != "object" {
		t.Fatalf("draft body incomplete: %s", rec.Body.String())
	}

	// Duplicate name on the same server -> NAME_CONFLICT 409.
	rec = do(api, http.MethodPost, "/api/v1/tools", `{"name":"getPet","target_server_id":"srv-1","source_operation_id":"op-1","source_spec_version_id":"spec-1"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate draft: %d %s", rec.Code, rec.Body.String())
	}

	// Get the draft.
	rec = do(api, http.MethodGet, "/api/v1/tools/"+created.ID, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"Draft"`) {
		t.Fatalf("get draft: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/tools/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing draft: %d", rec.Code)
	}

	// Save the draft (PATCH).
	rec = do(api, http.MethodPatch, "/api/v1/tools/"+created.ID, `{"name":"getPet","description":"updated","target_server_id":"srv-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save draft: %d %s", rec.Code, rec.Body.String())
	}

	// Save parameter mappings (PUT /params).
	rec = do(api, http.MethodPut, "/api/v1/tools/"+created.ID+"/params", `{"parameter_mappings":[{"name":"id","renamed_to":"petId","type":"integer","required":true,"location":"path","target_field":"id","hidden":false}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save params: %d %s", rec.Code, rec.Body.String())
	}
	// Invalid mapping -> 422 UNSUPPORTED_MAPPING.
	rec = do(api, http.MethodPut, "/api/v1/tools/"+created.ID+"/params", `{"parameter_mappings":[{"name":"secret_key","location":"header","target_field":"X-API-Key","hidden":true}]}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid params: %d %s", rec.Code, rec.Body.String())
	}

	// Save output mappings (PUT /output); sensitive forces hidden by default.
	rec = do(api, http.MethodPut, "/api/v1/tools/"+created.ID+"/output", `{"output_mappings":[{"field_path":"id","new_name":"id","hidden":false},{"field_path":"internalId","new_name":"internalId","hidden":true,"sensitive":true}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save output: %d %s", rec.Code, rec.Body.String())
	}

	// Read mappings back (GET /mappings).
	rec = do(api, http.MethodGet, "/api/v1/tools/"+created.ID+"/mappings", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"renamed_to":"petId"`) {
		t.Fatalf("mappings: %d %s", rec.Code, rec.Body.String())
	}

	// Test (POST /test): success body carries dto-v0.2.md §6 fields.
	rec = do(api, http.MethodPost, "/api/v1/tools/"+created.ID+"/test", `{"arguments":{"petId":42}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"validation_status":"passed"`) || !strings.Contains(rec.Body.String(), `"test":true`) {
		t.Fatalf("test success: %d %s", rec.Code, rec.Body.String())
	}
	// Validation failure is still HTTP 200 with failed status + zero upstream.
	rec = do(api, http.MethodPost, "/api/v1/tools/"+created.ID+"/test", `{"arguments":{}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"validation_status":"failed"`) {
		t.Fatalf("test failure: %d %s", rec.Code, rec.Body.String())
	}

	// Publish (POST /publish): immutable snapshot + tool_status.
	rec = do(api, http.MethodPost, "/api/v1/tools/"+created.ID+"/publish", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tool_status":"Published"`) || !strings.Contains(rec.Body.String(), `"credential_ref_ids":["petstore_key"]`) {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
	}
	// Publish validation failure -> 422 with field details.
	rec = do(api, http.MethodPost, "/api/v1/tools/bad-draft/publish", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("publish validation: %d %s", rec.Code, rec.Body.String())
	}

	// Disable (POST /disable).
	rec = do(api, http.MethodPost, "/api/v1/tools/"+created.ID+"/disable", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tool_status":"Disabled"`) {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodPost, "/api/v1/tools/missing/disable", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disable missing: %d", rec.Code)
	}

	// Delete (DELETE): no references -> 204.
	rec = do(api, http.MethodDelete, "/api/v1/tools/"+created.ID, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}

	// Lifecycle use cases not configured -> 503 for every /tools write route.
	bare := NewAPI(Dependencies{Admin: rtAdmin{}})
	rec = do(bare, http.MethodPost, "/api/v1/tools", `{}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired create: %d", rec.Code)
	}
	rec = do(bare, http.MethodPost, "/api/v1/tools/x/test", `{}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired test: %d", rec.Code)
	}
	rec = do(bare, http.MethodPost, "/api/v1/tools/x/publish", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired publish: %d", rec.Code)
	}
	rec = do(bare, http.MethodPost, "/api/v1/tools/x/disable", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired disable: %d", rec.Code)
	}
	rec = do(bare, http.MethodGet, "/api/v1/tools/x/mappings", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired mappings: %d", rec.Code)
	}
}
