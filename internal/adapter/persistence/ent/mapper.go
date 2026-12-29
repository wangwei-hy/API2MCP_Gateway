// Ent <-> domain mappers for the v0.2 persistence adapter (ADR-0012).
//
// This file is the only conversion boundary between generated Ent types and
// domain types. Ent generated code is never edited by hand.
package ent

import (
	"encoding/json"
	"errors"
	"fmt"

	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/internal/domain"
)

func apiServiceFromEnt(e *generated.ApiService) domain.ApiService {
	if e == nil {
		return domain.ApiService{}
	}
	return domain.ApiService{
		ID:                 e.ID,
		Name:               e.Name,
		Description:        e.Description,
		Tags:               cloneStrings(e.Tags),
		BaseURL:            e.BaseURL,
		Status:             domain.ServiceStatus(e.Status),
		CreatedAt:          e.CreatedAt,
		UpdatedAt:          e.UpdatedAt,
		ActiveCredentialID: cloneStringPtr(e.ActiveCredentialID),
	}
}

func apiServiceToEnt(s domain.ApiService) *generated.ApiService {
	return &generated.ApiService{
		ID:                 s.ID,
		Name:               s.Name,
		Description:        s.Description,
		Tags:               cloneStrings(s.Tags),
		BaseURL:            s.BaseURL,
		Status:             string(s.Status),
		CreatedAt:          s.CreatedAt,
		UpdatedAt:          s.UpdatedAt,
		ActiveCredentialID: cloneStringPtr(s.ActiveCredentialID),
	}
}

func specVersionFromEnt(e *generated.SpecVersion) domain.SpecVersion {
	if e == nil {
		return domain.SpecVersion{}
	}
	return domain.SpecVersion{
		ID:             e.ID,
		ServiceID:      e.ServiceID,
		Version:        e.Version,
		RawSpec:        cloneBytes(e.RawSpec),
		SHA256:         e.Sha256,
		Title:          e.Title,
		Format:         e.Format,
		OpenAPIVersion: e.OpenapiVersion,
		SizeBytes:      e.SizeBytes,
		ParseReport:    parseReportFromEnt(e.ParseReport),
		CreatedAt:      e.CreatedAt,
	}
}

func specVersionToEnt(v domain.SpecVersion) *generated.SpecVersion {
	return &generated.SpecVersion{
		ID:             v.ID,
		ServiceID:      v.ServiceID,
		Version:        v.Version,
		RawSpec:        cloneBytes(v.RawSpec),
		Sha256:         v.SHA256,
		Title:          v.Title,
		Format:         v.Format,
		OpenapiVersion: v.OpenAPIVersion,
		SizeBytes:      v.SizeBytes,
		ParseReport:    parseReportToEnt(v.ParseReport),
		CreatedAt:      v.CreatedAt,
	}
}

func parseReportToEnt(report domain.ParseReport) map[string]any {
	if len(report.Diagnostics) == 0 {
		return map[string]any{"diagnostics": []string{}}
	}
	diagnostics := make([]string, len(report.Diagnostics))
	for i, reason := range report.Diagnostics {
		diagnostics[i] = string(reason)
	}
	return map[string]any{"diagnostics": diagnostics}
}

func parseReportFromEnt(m map[string]any) domain.ParseReport {
	if len(m) == 0 {
		return domain.ParseReport{}
	}
	raw, ok := m["diagnostics"]
	if !ok || raw == nil {
		return domain.ParseReport{}
	}
	values := stringSliceFromAny(raw)
	if len(values) == 0 {
		return domain.ParseReport{}
	}
	diagnostics := make([]domain.DiagnosticReason, len(values))
	for i, value := range values {
		diagnostics[i] = domain.DiagnosticReason(value)
	}
	return domain.ParseReport{Diagnostics: diagnostics}
}

func operationFromEnt(e *generated.Operation) domain.Operation {
	if e == nil {
		return domain.Operation{}
	}
	return domain.Operation{
		ID:            e.ID,
		SpecVersionID: e.SpecVersionID,
		Path:          e.Path,
		Method:        e.Method,
		OperationID:   e.OperationID,
		Summary:       e.Summary,
		Description:   e.Description,
		Parameters:    parametersFromEnt(e.Parameters),
		RequestBody:   requestBodyFromEnt(e.RequestBody),
		Responses:     responsesFromEnt(e.Responses),
		Security:      securityFromEnt(e.Security),
		Deprecated:    e.Deprecated,
		CountKey:      e.CountKey,
		Unsupported:   diagnosticReasonsFromStrings(e.Unsupported),
	}
}

func operationToEnt(op domain.Operation) *generated.Operation {
	return &generated.Operation{
		ID:            op.ID,
		SpecVersionID: op.SpecVersionID,
		Path:          op.Path,
		Method:        op.Method,
		OperationID:   op.OperationID,
		Summary:       op.Summary,
		Description:   op.Description,
		Parameters:    parametersToEnt(op.Parameters),
		RequestBody:   requestBodyToEnt(op.RequestBody),
		Responses:     responsesToEnt(op.Responses),
		Security:      securityToEnt(op.Security),
		Deprecated:    op.Deprecated,
		CountKey:      op.CountKey,
		Unsupported:   diagnosticReasonsToStrings(op.Unsupported),
	}
}

func parametersToEnt(parameters []domain.Parameter) []map[string]any {
	if parameters == nil {
		return nil
	}
	out := make([]map[string]any, len(parameters))
	for i, p := range parameters {
		out[i] = map[string]any{
			"name":        p.Name,
			"in":          string(p.In),
			"schema_ref":  p.SchemaRef,
			"required":    p.Required,
			"description": p.Description,
			"unsupported": p.Unsupported,
		}
	}
	return out
}

func parametersFromEnt(items []map[string]any) []domain.Parameter {
	if len(items) == 0 {
		return nil
	}
	out := make([]domain.Parameter, len(items))
	for i, m := range items {
		out[i] = domain.Parameter{
			Name:        mapString(m, "name"),
			In:          domain.ParameterIn(mapString(m, "in")),
			SchemaRef:   mapString(m, "schema_ref"),
			Required:    mapBool(m, "required"),
			Description: mapString(m, "description"),
			Unsupported: mapBool(m, "unsupported"),
		}
	}
	return out
}

func requestBodyToEnt(body *domain.RequestBodyInfo) map[string]any {
	if body == nil {
		return nil
	}
	return map[string]any{
		"media_type": body.MediaType,
		"schema_ref": body.SchemaRef,
		"supported":  body.Supported,
	}
}

func requestBodyFromEnt(m map[string]any) *domain.RequestBodyInfo {
	if len(m) == 0 {
		return nil
	}
	return &domain.RequestBodyInfo{
		MediaType: mapString(m, "media_type"),
		SchemaRef: mapString(m, "schema_ref"),
		Supported: mapBool(m, "supported"),
	}
}

func responsesToEnt(responses []domain.ResponseInfo) []map[string]any {
	if responses == nil {
		return nil
	}
	out := make([]map[string]any, len(responses))
	for i, r := range responses {
		out[i] = map[string]any{
			"status":      r.Status,
			"description": r.Description,
			"schema_ref":  r.SchemaRef,
		}
	}
	return out
}

func responsesFromEnt(items []map[string]any) []domain.ResponseInfo {
	if len(items) == 0 {
		return nil
	}
	out := make([]domain.ResponseInfo, len(items))
	for i, m := range items {
		out[i] = domain.ResponseInfo{
			Status:      mapString(m, "status"),
			Description: mapString(m, "description"),
			SchemaRef:   mapString(m, "schema_ref"),
		}
	}
	return out
}

func securityToEnt(requirements []domain.SecurityRequirement) []map[string]any {
	if requirements == nil {
		return nil
	}
	out := make([]map[string]any, len(requirements))
	for i, r := range requirements {
		out[i] = map[string]any{
			"scheme": r.Scheme,
			"scopes": cloneStrings(r.Scopes),
		}
	}
	return out
}

func securityFromEnt(items []map[string]any) []domain.SecurityRequirement {
	if len(items) == 0 {
		return nil
	}
	out := make([]domain.SecurityRequirement, len(items))
	for i, m := range items {
		out[i] = domain.SecurityRequirement{
			Scheme: mapString(m, "scheme"),
			Scopes: stringSliceFromAny(m["scopes"]),
		}
	}
	return out
}

func diagnosticReasonsToStrings(reasons []domain.DiagnosticReason) []string {
	if reasons == nil {
		return nil
	}
	out := make([]string, len(reasons))
	for i, reason := range reasons {
		out[i] = string(reason)
	}
	return out
}

func diagnosticReasonsFromStrings(values []string) []domain.DiagnosticReason {
	if len(values) == 0 {
		return nil
	}
	out := make([]domain.DiagnosticReason, len(values))
	for i, value := range values {
		out[i] = domain.DiagnosticReason(value)
	}
	return out
}

func toolDraftFromEnt(e *generated.ToolDraft) domain.ToolDraft {
	if e == nil {
		return domain.ToolDraft{}
	}
	var schema domain.JSONSchemaObject
	if e.InputSchema != nil {
		schema = domain.JSONSchemaObject(cloneStringAnyMap(e.InputSchema))
	}
	return domain.ToolDraft{
		ID:                  e.ID,
		TargetServerID:      e.TargetServerID,
		Name:                e.Name,
		Description:         e.Description,
		SourceOperationID:   e.SourceOperationID,
		SourceSpecVersionID: e.SourceSpecVersionID,
		Status:              domain.ToolStatus(e.Status),
		InputSchema:         schema,
		CreatedAt:           e.CreatedAt,
		UpdatedAt:           e.UpdatedAt,
	}
}

func toolDraftToEnt(d domain.ToolDraft) *generated.ToolDraft {
	var schema map[string]any
	if d.InputSchema != nil {
		schema = cloneStringAnyMap(d.InputSchema)
	}
	return &generated.ToolDraft{
		ID:                  d.ID,
		TargetServerID:      d.TargetServerID,
		Name:                d.Name,
		Description:         d.Description,
		SourceOperationID:   d.SourceOperationID,
		SourceSpecVersionID: d.SourceSpecVersionID,
		Status:              string(d.Status),
		InputSchema:         schema,
		CreatedAt:           d.CreatedAt,
		UpdatedAt:           d.UpdatedAt,
	}
}

func parameterMappingFromEnt(e *generated.ParameterMapping) domain.ParameterMapping {
	if e == nil {
		return domain.ParameterMapping{}
	}
	var credentialRef *string
	if e.CredentialRefID != nil {
		ref := *e.CredentialRefID
		credentialRef = &ref
	}
	var defaultValue any
	if e.DefaultValue != nil {
		defaultValue = cloneAny(e.DefaultValue)
	}
	var enumValues []any
	if e.EnumValues != nil {
		enumValues = make([]any, len(e.EnumValues))
		for i, value := range e.EnumValues {
			enumValues[i] = cloneAny(value)
		}
	}
	return domain.ParameterMapping{
		Name:            e.Name,
		RenamedTo:       e.RenamedTo,
		Type:            e.Type,
		Required:        e.Required,
		DefaultValue:    defaultValue,
		EnumValues:      enumValues,
		Location:        domain.ParameterLocation(e.Location),
		TargetField:     e.TargetField,
		Hidden:          e.Hidden,
		CredentialRefID: credentialRef,
	}
}

func parameterMappingToEnt(draftID, id string, m domain.ParameterMapping) *generated.ParameterMapping {
	var credentialRef *string
	if m.CredentialRefID != nil {
		ref := *m.CredentialRefID
		credentialRef = &ref
	}
	var enumValues []interface{}
	if m.EnumValues != nil {
		enumValues = make([]interface{}, len(m.EnumValues))
		for i, value := range m.EnumValues {
			enumValues[i] = cloneAny(value)
		}
	}
	return &generated.ParameterMapping{
		ID:              id,
		ToolDraftID:     draftID,
		Name:            m.Name,
		RenamedTo:       m.RenamedTo,
		Type:            m.Type,
		Required:        m.Required,
		DefaultValue:    cloneAny(m.DefaultValue),
		EnumValues:      enumValues,
		Location:        string(m.Location),
		TargetField:     m.TargetField,
		Hidden:          m.Hidden,
		CredentialRefID: credentialRef,
	}
}

func outputMappingFromEnt(e *generated.OutputMapping) domain.OutputMapping {
	if e == nil {
		return domain.OutputMapping{}
	}
	return domain.OutputMapping{
		FieldPath: e.FieldPath,
		NewName:   e.NewName,
		Hidden:    e.Hidden,
		Sensitive: e.Sensitive,
	}
}

func outputMappingToEnt(draftID, id string, m domain.OutputMapping) *generated.OutputMapping {
	return &generated.OutputMapping{
		ID:          id,
		ToolDraftID: draftID,
		FieldPath:   m.FieldPath,
		NewName:     m.NewName,
		Hidden:      m.Hidden,
		Sensitive:   m.Sensitive,
	}
}

func toolSnapshotToEnt(snapshot domain.ToolSnapshot) (map[string]any, error) {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("marshal tool snapshot: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode tool snapshot map: %w", err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func toolSnapshotFromEnt(m map[string]any) (domain.ToolSnapshot, error) {
	if m == nil {
		return domain.ToolSnapshot{}, errors.New("published tool snapshot is missing")
	}
	data, err := json.Marshal(m)
	if err != nil {
		return domain.ToolSnapshot{}, fmt.Errorf("marshal tool snapshot map: %w", err)
	}
	var snapshot domain.ToolSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return domain.ToolSnapshot{}, fmt.Errorf("decode tool snapshot: %w", err)
	}
	return snapshot, nil
}

func publishedToolVersionFromEnt(e *generated.PublishedToolVersion) (domain.PublishedToolVersion, error) {
	if e == nil {
		return domain.PublishedToolVersion{}, nil
	}
	snapshot, err := toolSnapshotFromEnt(e.SnapshotJSON)
	if err != nil {
		return domain.PublishedToolVersion{}, err
	}
	return domain.PublishedToolVersion{
		ID:        e.ID,
		ToolID:    e.ToolID,
		Version:   e.Version,
		Snapshot:  snapshot,
		CreatedAt: e.CreatedAt,
	}, nil
}

func publishedToolVersionToEnt(v domain.PublishedToolVersion) (*generated.PublishedToolVersion, error) {
	snapshot, err := toolSnapshotToEnt(v.Snapshot)
	if err != nil {
		return nil, err
	}
	return &generated.PublishedToolVersion{
		ID:           v.ID,
		ToolID:       v.ToolID,
		Version:      v.Version,
		SnapshotJSON: snapshot,
		CreatedAt:    v.CreatedAt,
	}, nil
}

func mcpServerFromEnt(e *generated.McpServer) domain.McpServer {
	if e == nil {
		return domain.McpServer{}
	}
	return domain.McpServer{
		ID:        e.ID,
		Name:      e.Name,
		Endpoint:  e.Endpoint,
		Transport: e.Transport,
		Enabled:   e.Enabled,
		CreatedAt: e.CreatedAt,
		UpdatedAt: e.UpdatedAt,
	}
}

func mcpServerToEnt(s domain.McpServer) *generated.McpServer {
	return &generated.McpServer{
		ID:        s.ID,
		Name:      s.Name,
		Endpoint:  s.Endpoint,
		Transport: s.Transport,
		Enabled:   s.Enabled,
		CreatedAt: s.CreatedAt,
		UpdatedAt: s.UpdatedAt,
	}
}

func serverToolAssociationFromEnt(e *generated.ServerToolAssociation) domain.ServerToolAssociation {
	if e == nil {
		return domain.ServerToolAssociation{}
	}
	return domain.ServerToolAssociation{
		ID:        e.ID,
		ServerID:  e.ServerID,
		ToolID:    e.ToolID,
		CreatedAt: e.CreatedAt,
	}
}

func serverToolAssociationToEnt(a domain.ServerToolAssociation, toolName string) *generated.ServerToolAssociation {
	return &generated.ServerToolAssociation{
		ID:        a.ID,
		ServerID:  a.ServerID,
		ToolID:    a.ToolID,
		ToolName:  toolName,
		CreatedAt: a.CreatedAt,
	}
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	return append([]string(nil), in...)
}

func cloneBytes(in []byte) []byte {
	if in == nil {
		return nil
	}
	return append([]byte(nil), in...)
}

func cloneStringAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneStringAnyMap(typed)
	case domain.JSONSchemaObject:
		return cloneStringAnyMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneAny(item)
		}
		return out
	case []string:
		return cloneStrings(typed)
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for i, item := range typed {
			out[i] = cloneStringAnyMap(item)
		}
		return out
	default:
		return v
	}
}

func mapString(m map[string]any, key string) string {
	value, ok := m[key]
	if !ok || value == nil {
		return ""
	}
	s, _ := value.(string)
	return s
}

func mapBool(m map[string]any, key string) bool {
	value, ok := m[key]
	if !ok || value == nil {
		return false
	}
	b, _ := value.(bool)
	return b
}

func stringSliceFromAny(value any) []string {
	switch typed := value.(type) {
	case nil:
		return nil
	case []string:
		return cloneStrings(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}
