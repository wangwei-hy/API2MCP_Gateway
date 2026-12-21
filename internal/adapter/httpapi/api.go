package httpapi

import (
	"net/http"
	"strings"

	"github.com/api2mcp/gateway/internal/application/adminquery"
	"github.com/api2mcp/gateway/internal/application/browsing"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/servermgmt"
	"github.com/api2mcp/gateway/internal/application/service"
	"github.com/api2mcp/gateway/internal/domain"
)

// ServiceRoutes is the subset of ServiceUseCase used by the API.
type ServiceRoutes = service.ServiceUseCase

// BrowsingRoutes is the browsing use case contract consumed by the API.
type BrowsingRoutes = browsing.BrowsingUseCase

// ServerMgmtRoutes is the server management use case contract consumed by the API.
type ServerMgmtRoutes = servermgmt.ServerMgmtUseCase

// AdminQueryRoutes is the admin query use case contract consumed by the API.
type AdminQueryRoutes = adminquery.AdminQueryUseCase

// Dependencies bundles the use cases consumed by the API. Nil members disable
// the corresponding routes (returning 503) so partial wiring never panics.
type Dependencies struct {
	Services ServiceRoutes
	Browsing BrowsingRoutes
	Servers  ServerMgmtRoutes
	Admin    AdminQueryRoutes
	// Design/Mapping/Publish/Workbench are the Tool lifecycle use cases
	// (CR-V02-0007): nil members make the corresponding /tools routes 503.
	Design    DesignRoutes
	Mapping   MappingRoutes
	Publish   PublishRoutes
	Workbench TestWorkbenchRoutes

	// BasePath defaults to /api/v1 (config api_base_path).
	BasePath string
	// MaxBodyBytes defaults to 1 MiB (config admin_max_request_bytes).
	MaxBodyBytes int64
}

// API serves the management JSON endpoints.
type API struct {
	deps Dependencies
	mux  *http.ServeMux
}

// NewAPI builds the management API handler.
func NewAPI(deps Dependencies) *API {
	base := strings.TrimRight(strings.TrimSpace(deps.BasePath), "/")
	if base == "" || !strings.HasPrefix(base, "/") {
		base = "/api/v1"
	}
	deps.BasePath = base
	if deps.MaxBodyBytes <= 0 {
		deps.MaxBodyBytes = 1 << 20
	}
	a := &API{deps: deps}
	a.mux = http.NewServeMux()
	a.routes()
	return a
}

// Routes returns the http.Handler for the management API.
func (a *API) Routes() http.Handler { return a.mux }

// BasePath reports the configured API base path (CR-V02-0007): the
// composition root uses it for reserved-path collision checks.
func (a *API) BasePath() string { return a.deps.BasePath }

func (a *API) routes() {
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/dashboard", a.handleDashboard)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/services", a.handleListServices)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/services", a.handleCreateService)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/services/{id}", a.handleGetService)
	a.mux.HandleFunc("PATCH "+a.deps.BasePath+"/services/{id}", a.handleUpdateService)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/services/{id}/disable", a.handleDisableService)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/services/{id}/enable", a.handleEnableService)
	a.mux.HandleFunc("DELETE "+a.deps.BasePath+"/services/{id}", a.handleDeleteService)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/services/{id}/specs", a.handleImportSpec)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/specs/{id}/operations", a.handleListOperations)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/operations/{id}", a.handleOperationDetail)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/servers", a.handleListServers)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/servers", a.handleCreateServer)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/servers/{id}", a.handleGetServer)
	a.mux.HandleFunc("PATCH "+a.deps.BasePath+"/servers/{id}", a.handleUpdateServer)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/servers/{id}/enable", a.handleEnableServer)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/servers/{id}/disable", a.handleDisableServer)
	a.mux.HandleFunc("DELETE "+a.deps.BasePath+"/servers/{id}", a.handleDeleteServer)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/servers/{id}/tools", a.handleAssociateTool)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/servers/{id}/client-config", a.handleClientConfig)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/tools", a.handleListTools)
	// Tool lifecycle routes (CR-V02-0007, dto-v0.2.md §4/§6).
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/tools", a.handleCreateTool)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/tools/{id}", a.handleGetTool)
	a.mux.HandleFunc("PATCH "+a.deps.BasePath+"/tools/{id}", a.handleSaveTool)
	a.mux.HandleFunc("DELETE "+a.deps.BasePath+"/tools/{id}", a.handleDeleteTool)
	a.mux.HandleFunc("GET "+a.deps.BasePath+"/tools/{id}/mappings", a.handleGetMappings)
	a.mux.HandleFunc("PUT "+a.deps.BasePath+"/tools/{id}/params", a.handleSaveParams)
	a.mux.HandleFunc("PUT "+a.deps.BasePath+"/tools/{id}/output", a.handleSaveOutput)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/tools/{id}/test", a.handleTestTool)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/tools/{id}/publish", a.handlePublishTool)
	a.mux.HandleFunc("POST "+a.deps.BasePath+"/tools/{id}/disable", a.handleDisableTool)
}

func (a *API) requireServices(w http.ResponseWriter) bool {
	if a.deps.Services == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "service use case is not configured"))
		return false
	}
	return true
}

func (a *API) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if a.deps.Admin == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "admin query is not configured"))
		return
	}
	counts, err := a.deps.Admin.Dashboard(RequestContext(r))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, counts)
}

type serviceRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	BaseURL     string   `json:"base_url"`
}

func (a *API) handleListServices(w http.ResponseWriter, r *http.Request) {
	if a.deps.Admin == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "admin query is not configured"))
		return
	}
	page, size, offset := ParsePage(r)
	q := r.URL.Query()
	kind := adminquery.KindService
	res, err := a.deps.Admin.List(RequestContext(r), kind, adminquery.ListFilter{
		Search: strings.TrimSpace(q.Get("q")),
		Status: strings.TrimSpace(q.Get("status")),
	}, ports.Page{Offset: offset, Limit: size})
	if err != nil {
		WriteError(w, err)
		return
	}
	res.Page = page
	res.Size = size
	WriteJSON(w, http.StatusOK, res)
}

func (a *API) handleCreateService(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	var req serviceRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	svc, err := a.deps.Services.Create(RequestContext(r), service.ServiceCreateInput{
		Name: req.Name, Description: req.Description, Tags: req.Tags, BaseURL: req.BaseURL,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, svc)
}

func (a *API) handleGetService(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	svc, err := a.deps.Services.Get(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, svc)
}

func (a *API) handleUpdateService(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	var req serviceRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	err := a.deps.Services.Update(RequestContext(r), service.ServiceUpdateInput{
		ID: r.PathValue("id"), Name: req.Name, Description: req.Description, Tags: req.Tags, BaseURL: req.BaseURL,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
}

func (a *API) handleDisableService(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	if err := a.deps.Services.Disable(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "Disabled"})
}

func (a *API) handleEnableService(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	if err := a.deps.Services.Enable(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "Active"})
}

func (a *API) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	if err := a.deps.Services.Delete(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type specRequest struct {
	Version   string `json:"version"`
	LocalPath string `json:"local_path"`
}

func (a *API) handleImportSpec(w http.ResponseWriter, r *http.Request) {
	if !a.requireServices(w) {
		return
	}
	var req specRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	sv, err := a.deps.Services.ImportSpec(RequestContext(r), service.SpecImportInput{
		ServiceID: r.PathValue("id"), Version: req.Version, Path: req.LocalPath,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, sv)
}

func (a *API) handleListOperations(w http.ResponseWriter, r *http.Request) {
	if a.deps.Browsing == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "browsing use case is not configured"))
		return
	}
	page, size, offset := ParsePage(r)
	q := r.URL.Query()
	res, err := a.deps.Browsing.List(RequestContext(r), r.PathValue("id"), ports.OperationFilter{
		Search: strings.TrimSpace(q.Get("q")),
		Method: strings.TrimSpace(q.Get("method")),
	}, ports.Page{Offset: offset, Limit: size})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"items": res.Items, "total": res.Total, "page": page, "size": size,
	})
}

func (a *API) handleOperationDetail(w http.ResponseWriter, r *http.Request) {
	if a.deps.Browsing == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "browsing use case is not configured"))
		return
	}
	detail, err := a.deps.Browsing.Detail(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"operation": detail.Operation, "unsupported": detail.Unsupported, "can_create_tool": detail.CanCreateTool,
	})
}

func (a *API) handleListServers(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	page, size, offset := ParsePage(r)
	items, total, err := a.deps.Servers.List(RequestContext(r), ports.Page{Offset: offset, Limit: size})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "size": size})
}

type serverRequest struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}

func (a *API) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	var req serverRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	server, err := a.deps.Servers.Create(RequestContext(r), servermgmt.ServerCreateInput{Name: req.Name, Endpoint: req.Endpoint})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, server)
}

func (a *API) handleGetServer(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	server, err := a.deps.Servers.Get(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, server)
}

func (a *API) handleUpdateServer(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	var req serverRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	if err := a.deps.Servers.Update(RequestContext(r), servermgmt.ServerUpdateInput{ID: r.PathValue("id"), Name: req.Name, Endpoint: req.Endpoint}); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
}

func (a *API) handleEnableServer(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	if err := a.deps.Servers.Enable(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"enabled": true})
}

func (a *API) handleDisableServer(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	if err := a.deps.Servers.Disable(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"enabled": false})
}

func (a *API) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	if err := a.deps.Servers.Delete(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type associateRequest struct {
	ToolID string `json:"tool_id"`
}

func (a *API) handleAssociateTool(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	var req associateRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	if err := a.deps.Servers.Associate(RequestContext(r), r.PathValue("id"), strings.TrimSpace(req.ToolID)); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"associated": true})
}

func (a *API) handleClientConfig(w http.ResponseWriter, r *http.Request) {
	if a.deps.Servers == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "server management use case is not configured"))
		return
	}
	cfg, err := a.deps.Servers.ClientConfig(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, cfg)
}

func (a *API) handleListTools(w http.ResponseWriter, r *http.Request) {
	if a.deps.Admin == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "admin query is not configured"))
		return
	}
	page, size, offset := ParsePage(r)
	q := r.URL.Query()
	res, err := a.deps.Admin.List(RequestContext(r), adminquery.KindTool, adminquery.ListFilter{
		Search: strings.TrimSpace(q.Get("q")),
		Status: strings.TrimSpace(q.Get("status")),
	}, ports.Page{Offset: offset, Limit: size})
	if err != nil {
		WriteError(w, err)
		return
	}
	// Map the draft rows to the frozen snake_case DTO (dto-v0.2.md §4.1);
	// domain types intentionally carry no JSON tags.
	if drafts, ok := res.Items.([]domain.ToolDraft); ok {
		res.Items = newToolDraftViews(drafts)
	}
	res.Page = page
	res.Size = size
	WriteJSON(w, http.StatusOK, res)
}
