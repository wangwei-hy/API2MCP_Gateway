// 管理端 Tool 生命周期 JSON API（REQ-0204/0205/0206/0207/0208，
// dto-v0.2.md §4/§6、admin-ui-v0.2.md §5）。只做 DTO 解析与错误映射；
// 全部业务判定（名称唯一、映射语义、发布五项校验、可见性）在 application 层。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/design"
	"github.com/api2mcp/gateway/internal/application/mapping"
	"github.com/api2mcp/gateway/internal/application/publish"
	"github.com/api2mcp/gateway/internal/application/testworkbench"
	"github.com/api2mcp/gateway/internal/domain"
)

// DesignRoutes is the tool draft design use case contract consumed by the API.
type DesignRoutes = design.DesignUseCase

// MappingRoutes is the mapping use case contract consumed by the API.
type MappingRoutes = mapping.MappingUseCase

// PublishRoutes is the publish use case contract consumed by the API.
type PublishRoutes = publish.PublishUseCase

// TestWorkbenchRoutes is the test workbench use case contract consumed by the
// API. testworkbench.UseCase implements it; the alias keeps route code
// decoupled from the concrete type.
type TestWorkbenchRoutes interface {
	Form(ctx context.Context, draftID string) (testworkbench.InputFormSchema, error)
	Test(ctx context.Context, in testworkbench.TestRunInput) (testworkbench.TestRunResult, error)
	Cancel(ctx context.Context, runID string) error
}

func (a *API) requireDesign(w http.ResponseWriter) bool {
	if a.deps.Design == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "tool design use case is not configured"))
		return false
	}
	return true
}

func (a *API) requireMapping(w http.ResponseWriter) bool {
	if a.deps.Mapping == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "mapping use case is not configured"))
		return false
	}
	return true
}

func (a *API) requirePublish(w http.ResponseWriter) bool {
	if a.deps.Publish == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "publish use case is not configured"))
		return false
	}
	return true
}

func (a *API) requireWorkbench(w http.ResponseWriter) bool {
	if a.deps.Workbench == nil {
		WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "test workbench use case is not configured"))
		return false
	}
	return true
}

// toolCreateRequest is the POST /tools body (dto-v0.2.md §4.1).
type toolCreateRequest struct {
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	TargetServerID      string          `json:"target_server_id"`
	SourceOperationID   string          `json:"source_operation_id"`
	SourceSpecVersionID string          `json:"source_spec_version_id"`
	InputSchema         json.RawMessage `json:"input_schema"`
}

// toolDraftView is the draft DTO (dto-v0.2.md §4.1). Field names are the
// frozen snake_case management API names; domain types carry no JSON tags by
// contract, so the adapter performs the explicit mapping.
type toolDraftView struct {
	ID                  string          `json:"id"`
	TargetServerID      string          `json:"target_server_id"`
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	SourceOperationID   string          `json:"source_operation_id"`
	SourceSpecVersionID string          `json:"source_spec_version_id"`
	Status              string          `json:"status"`
	InputSchema         json.RawMessage `json:"input_schema"`
	CreatedAt           string          `json:"created_at"`
	UpdatedAt           string          `json:"updated_at"`
}

func newToolDraftView(d *domain.ToolDraft) toolDraftView {
	schema := json.RawMessage("null")
	if d != nil && d.InputSchema != nil {
		if encoded, err := json.Marshal(map[string]any(d.InputSchema)); err == nil {
			schema = encoded
		}
	}
	status := ""
	if d != nil {
		status = string(d.Status)
	}
	createdAt, updatedAt := "", ""
	if d != nil {
		createdAt = d.CreatedAt.UTC().Format(timeRFC3339)
		updatedAt = d.UpdatedAt.UTC().Format(timeRFC3339)
	}
	return toolDraftView{
		ID:                  d.ID,
		TargetServerID:      d.TargetServerID,
		Name:                d.Name,
		Description:         d.Description,
		SourceOperationID:   d.SourceOperationID,
		SourceSpecVersionID: d.SourceSpecVersionID,
		Status:              status,
		InputSchema:         schema,
		CreatedAt:           createdAt,
		UpdatedAt:           updatedAt,
	}
}

// newToolDraftViews maps a whole draft page; nil items keep the empty slots so
// the JSON array length matches the repository page.
func newToolDraftViews(drafts []domain.ToolDraft) []toolDraftView {
	if drafts == nil {
		return []toolDraftView{}
	}
	views := make([]toolDraftView, 0, len(drafts))
	for i := range drafts {
		views = append(views, newToolDraftView(&drafts[i]))
	}
	return views
}

// decodeSchemaObject converts the request's input_schema JSON into the domain
// JSONSchemaObject. Blank bodies mean "no schema yet" and stay absent so the
// publish-time validation reports the actionable field error.
func decodeSchemaObject(raw json.RawMessage) (domain.JSONSchemaObject, error) {
	if len(strings.TrimSpace(string(raw))) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var schema domain.JSONSchemaObject
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fieldError("input_schema must be a JSON object")
	}
	if schema == nil {
		return nil, fieldError("input_schema must be a JSON object")
	}
	return schema, nil
}

func (a *API) handleCreateTool(w http.ResponseWriter, r *http.Request) {
	if !a.requireDesign(w) {
		return
	}
	var req toolCreateRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	schema, err := decodeSchemaObject(req.InputSchema)
	if err != nil {
		WriteError(w, err)
		return
	}
	draft, err := a.deps.Design.Create(RequestContext(r), design.DraftCreateInput{
		Name:                req.Name,
		Description:         req.Description,
		TargetServerID:      req.TargetServerID,
		SourceOperationID:   req.SourceOperationID,
		SourceSpecVersionID: req.SourceSpecVersionID,
		InputSchema:         schema,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, newToolDraftView(draft))
}

const timeRFC3339 = time.RFC3339

func (a *API) handleGetTool(w http.ResponseWriter, r *http.Request) {
	if !a.requireDesign(w) {
		return
	}
	draft, err := a.deps.Design.Get(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, newToolDraftView(draft))
}

// toolSaveRequest is the PATCH /tools/{id} body (dto-v0.2.md §4.1). Status is
// deliberately absent: publishing/disabling belong to their own endpoints.
type toolSaveRequest struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	TargetServerID string `json:"target_server_id"`
}

func (a *API) handleSaveTool(w http.ResponseWriter, r *http.Request) {
	if !a.requireDesign(w) {
		return
	}
	var req toolSaveRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	if err := a.deps.Design.Save(RequestContext(r), design.DraftSaveInput{
		ID:             r.PathValue("id"),
		Name:           req.Name,
		Description:    req.Description,
		TargetServerID: req.TargetServerID,
	}); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
}

func (a *API) handleDeleteTool(w http.ResponseWriter, r *http.Request) {
	if !a.requireDesign(w) {
		return
	}
	if err := a.deps.Design.Delete(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mappingsView is the GET /tools/{id}/mappings response (dto-v0.2.md §4.1).
type mappingsView struct {
	ParameterMappings []parameterMappingDTO `json:"parameter_mappings"`
	OutputMappings    []outputMappingDTO    `json:"output_mappings"`
}

// parameterMappingDTO mirrors domain.ParameterMapping with the frozen
// snake_case names (dto-v0.2.md §4.2).
type parameterMappingDTO struct {
	Name            string  `json:"name"`
	RenamedTo       string  `json:"renamed_to"`
	Type            string  `json:"type"`
	Required        bool    `json:"required"`
	DefaultValue    any     `json:"default_value,omitempty"`
	EnumValues      []any   `json:"enum_values,omitempty"`
	Location        string  `json:"location"`
	TargetField     string  `json:"target_field"`
	Hidden          bool    `json:"hidden"`
	CredentialRefID *string `json:"credential_ref_id,omitempty"`
}

// outputMappingDTO mirrors domain.OutputMapping (dto-v0.2.md §4.2).
type outputMappingDTO struct {
	FieldPath string `json:"field_path"`
	NewName   string `json:"new_name"`
	Hidden    bool   `json:"hidden"`
	Sensitive bool   `json:"sensitive"`
}

func newMappingsView(params []domain.ParameterMapping, outputs []domain.OutputMapping) mappingsView {
	if params == nil {
		params = []domain.ParameterMapping{}
	}
	if outputs == nil {
		outputs = []domain.OutputMapping{}
	}
	paramDTOs := make([]parameterMappingDTO, 0, len(params))
	for _, m := range params {
		enum := m.EnumValues
		if enum == nil {
			enum = []any{}
		}
		paramDTOs = append(paramDTOs, parameterMappingDTO{
			Name:            m.Name,
			RenamedTo:       m.RenamedTo,
			Type:            m.Type,
			Required:        m.Required,
			DefaultValue:    m.DefaultValue,
			EnumValues:      enum,
			Location:        string(m.Location),
			TargetField:     m.TargetField,
			Hidden:          m.Hidden,
			CredentialRefID: m.CredentialRefID,
		})
	}
	outputDTOs := make([]outputMappingDTO, 0, len(outputs))
	for _, m := range outputs {
		outputDTOs = append(outputDTOs, outputMappingDTO{
			FieldPath: m.FieldPath,
			NewName:   m.NewName,
			Hidden:    m.Hidden,
			Sensitive: m.Sensitive,
		})
	}
	return mappingsView{ParameterMappings: paramDTOs, OutputMappings: outputDTOs}
}

func (a *API) handleGetMappings(w http.ResponseWriter, r *http.Request) {
	if !a.requireMapping(w) {
		return
	}
	params, err := a.deps.Mapping.ListParams(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	outputs, err := a.deps.Mapping.ListOutput(RequestContext(r), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, newMappingsView(params, outputs))
}

// paramsRequest is the PUT /tools/{id}/params body (dto-v0.2.md §4.2). The
// array is replaced as a whole; unknown fields are rejected.
type paramsRequest struct {
	ParameterMappings []parameterMappingDTO `json:"parameter_mappings"`
}

func (a *API) handleSaveParams(w http.ResponseWriter, r *http.Request) {
	if !a.requireMapping(w) {
		return
	}
	var req paramsRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	ms := make([]domain.ParameterMapping, 0, len(req.ParameterMappings))
	for _, dto := range req.ParameterMappings {
		ms = append(ms, domain.ParameterMapping{
			Name:            dto.Name,
			RenamedTo:       dto.RenamedTo,
			Type:            dto.Type,
			Required:        dto.Required,
			DefaultValue:    dto.DefaultValue,
			EnumValues:      dto.EnumValues,
			Location:        domain.ParameterLocation(dto.Location),
			TargetField:     dto.TargetField,
			Hidden:          dto.Hidden,
			CredentialRefID: dto.CredentialRefID,
		})
	}
	if err := a.deps.Mapping.SaveParams(RequestContext(r), r.PathValue("id"), ms); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"saved": true})
}

// outputRequest is the PUT /tools/{id}/output body (dto-v0.2.md §4.2).
// ConfirmSensitiveExposure is the explicit second confirmation required to
// un-hide sensitive output fields (FR-0206-4, CR-V02-0011); without it the
// default-hidden policy still applies.
type outputRequest struct {
	OutputMappings           []outputMappingDTO `json:"output_mappings"`
	ConfirmSensitiveExposure bool               `json:"confirm_sensitive_exposure,omitempty"`
}

// outputConfirmationSaver is implemented by mapping use cases that support the
// explicit sensitive-exposure confirmation path (CR-V02-0011).
type outputConfirmationSaver interface {
	SaveOutputConfirmed(ctx context.Context, draftID string, ms []domain.OutputMapping, confirmSensitiveExposure bool) error
}

func (a *API) handleSaveOutput(w http.ResponseWriter, r *http.Request) {
	if !a.requireMapping(w) {
		return
	}
	var req outputRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	ms := make([]domain.OutputMapping, 0, len(req.OutputMappings))
	for _, dto := range req.OutputMappings {
		ms = append(ms, domain.OutputMapping{
			FieldPath: dto.FieldPath,
			NewName:   dto.NewName,
			Hidden:    dto.Hidden,
			Sensitive: dto.Sensitive,
		})
	}
	var err error
	if req.ConfirmSensitiveExposure {
		confirmer, ok := a.deps.Mapping.(outputConfirmationSaver)
		if !ok {
			WriteError(w, domain.NewError(domain.CategoryInternal, domain.CodeInternal, "mapping use case does not support sensitive exposure confirmation"))
			return
		}
		err = confirmer.SaveOutputConfirmed(RequestContext(r), r.PathValue("id"), ms, true)
	} else {
		err = a.deps.Mapping.SaveOutput(RequestContext(r), r.PathValue("id"), ms)
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"saved": true})
}

// testRequest is the POST /tools/{id}/test body (dto-v0.2.md §6). UseNumber
// decoding (DecodeJSON) keeps integer fidelity for upstream calls.
type testRequest struct {
	Arguments map[string]any `json:"arguments"`
	RunID     string         `json:"run_id"`
}

func (a *API) handleTestTool(w http.ResponseWriter, r *http.Request) {
	if !a.requireWorkbench(w) {
		return
	}
	var req testRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		WriteError(w, err)
		return
	}
	// v0.3 gate: step 0 draft visibility, fail-closed draft policy view and
	// the isolated test:{admin_user_id} rate limit (T-V03-17). Infrastructure
	// errors surface as contract errors; the shared Test path still reports
	// structured results for validation/upstream failures.
	if a.v03Mode() && a.deps.Testbench != nil {
		cred := requestCredentialsFrom(r)
		if err := a.deps.Testbench(r.Context(), r.PathValue("id"), adminUserID(r), cred.SourceIP, cred.CorrelationID); err != nil {
			writeV03Error(w, err)
			return
		}
	}
	result, err := a.deps.Workbench.Test(RequestContext(r), testworkbench.TestRunInput{
		DraftID: r.PathValue("id"),
		RunID:   req.RunID,
		Args:    req.Arguments,
	})
	if err != nil {
		// The structured result is still reported (dto-v0.2.md §6): failures
		// carry validation_status/upstream_status/error_category and are never
		// disguised as success.
		WriteJSON(w, http.StatusOK, newTestResultView(result))
		return
	}
	WriteJSON(w, http.StatusOK, newTestResultView(result))
}

// testResultView is the TestRunResult DTO (dto-v0.2.md §6). ErrorCategory is
// omitted on success; upstream_status is omitted when no upstream request was
// attempted (zero-upstream guarantee).
type testResultView struct {
	ValidationStatus string          `json:"validation_status"`
	UpstreamStatus   int             `json:"upstream_status,omitempty"`
	DurationMS       int64           `json:"duration_ms"`
	MappedOutput     any             `json:"mapped_output,omitempty"`
	ErrorCategory    string          `json:"error_category,omitempty"`
	Test             bool            `json:"test"`
	CorrelationID    string          `json:"correlation_id"`
	Result           json.RawMessage `json:"result,omitempty"`
}

func newTestResultView(result testworkbench.TestRunResult) testResultView {
	view := testResultView{
		ValidationStatus: string(result.ValidationStatus),
		UpstreamStatus:   result.UpstreamStatus,
		DurationMS:       result.DurationMS,
		ErrorCategory:    string(result.ErrorCategory),
		Test:             result.Test,
		CorrelationID:    result.CorrelationID,
	}
	if result.MappedOutput != nil {
		if encoded, err := json.Marshal(result.MappedOutput); err == nil {
			view.MappedOutput = json.RawMessage(encoded)
		}
	}
	return view
}

func (a *API) handlePublishTool(w http.ResponseWriter, r *http.Request) {
	if !a.requirePublish(w) {
		return
	}
	toolID := r.PathValue("id")
	if !a.requireToolHighRiskRole(w, r, toolID) {
		return
	}
	version, err := a.deps.Publish.Publish(RequestContext(r), toolID)
	if err != nil {
		WriteError(w, err)
		return
	}
	resp := publishResponse(version)
	if a.v03Mode() {
		resp["status"] = domain.ToolStatusPublished
		resp["policy_version"] = a.currentPolicyVersion(r, toolID)
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (a *API) handleDisableTool(w http.ResponseWriter, r *http.Request) {
	if !a.requirePublish(w) {
		return
	}
	if !a.requireToolHighRiskRole(w, r, r.PathValue("id")) {
		return
	}
	if err := a.deps.Publish.Disable(RequestContext(r), r.PathValue("id")); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"tool_status": "Disabled", "status": "Disabled"})
}

// publishResponse is the POST /tools/{id}/publish response (dto-v0.2.md §4.3):
// the immutable published version plus the draft's new status.
func publishResponse(version *domain.PublishedToolVersion) map[string]any {
	if version == nil {
		return map[string]any{"tool_status": domain.ToolStatusPublished}
	}
	snapshot := version.Snapshot
	schema := json.RawMessage("null")
	if snapshot.InputSchema != nil {
		if encoded, err := json.Marshal(map[string]any(snapshot.InputSchema)); err == nil {
			schema = encoded
		}
	}
	refs := snapshot.CredentialRefIDs
	if refs == nil {
		refs = []string{}
	}
	bindings := snapshot.Bindings
	if bindings == nil {
		bindings = []domain.PropertyBinding{}
	}
	mappingDTOs := newMappingsView(snapshot.ParameterMappings, snapshot.OutputMappings)
	return map[string]any{
		"published_version": map[string]any{
			"id":         version.ID,
			"tool_id":    version.ToolID,
			"version":    version.Version,
			"created_at": version.CreatedAt.UTC().Format(timeRFC3339),
			"snapshot": map[string]any{
				"name":                   snapshot.Name,
				"description":            snapshot.Description,
				"input_schema":           schema,
				"bindings":               bindings,
				"parameter_mappings":     mappingDTOs.ParameterMappings,
				"output_mappings":        mappingDTOs.OutputMappings,
				"source_operation_id":    snapshot.SourceOperationID,
				"source_spec_version_id": snapshot.SourceSpecVersionID,
				"credential_ref_ids":     refs,
				"protocol_metadata":      snapshot.ProtocolMetadata,
			},
		},
		"tool_status": domain.ToolStatusPublished,
	}
}
