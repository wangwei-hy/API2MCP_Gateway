package domain

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestSpecDocumentRawSpecCarrier locks the CR-V02-0002 import carrier: the
// domain SpecDocument exposes RawSpec []byte for local file bytes while Data
// keeps its normalized-map meaning, and SpecSummary never carries raw content.
func TestSpecDocumentRawSpecCarrier(t *testing.T) {
	docType := reflect.TypeOf(SpecDocument{})
	rawField, ok := docType.FieldByName("RawSpec")
	if !ok {
		t.Fatal("SpecDocument must expose RawSpec (CR-V02-0002)")
	}
	if rawField.Type != reflect.TypeOf([]byte(nil)) {
		t.Fatalf("SpecDocument.RawSpec type = %v, want []byte", rawField.Type)
	}
	dataField, ok := docType.FieldByName("Data")
	if !ok || dataField.Type != reflect.TypeOf(map[string]any(nil)) {
		t.Fatalf("SpecDocument.Data = %v, want map[string]any", dataField.Type)
	}
	if got := docType.NumField(); got != 10 {
		t.Fatalf("SpecDocument has %d fields, want 10", got)
	}

	summaryType := reflect.TypeOf(SpecSummary{})
	for i := 0; i < summaryType.NumField(); i++ {
		switch name := summaryType.Field(i).Name; name {
		case "RawSpec", "Data", "Content", "Body":
			t.Fatalf("SpecSummary must not expose %s (only metadata leaves domain)", name)
		}
	}
}

func TestToolStatusStateMachine(t *testing.T) {
	cases := []struct {
		name string
		from ToolStatus
		to   ToolStatus
		want bool
	}{
		{"draft_to_published", ToolStatusDraft, ToolStatusPublished, true},
		{"published_to_disabled", ToolStatusPublished, ToolStatusDisabled, true},
		{"disabled_to_published", ToolStatusDisabled, ToolStatusPublished, true},
		{"draft_to_disabled", ToolStatusDraft, ToolStatusDisabled, false},
		{"draft_to_draft", ToolStatusDraft, ToolStatusDraft, false},
		{"published_to_published", ToolStatusPublished, ToolStatusPublished, false},
		{"published_to_draft", ToolStatusPublished, ToolStatusDraft, false},
		{"disabled_to_disabled", ToolStatusDisabled, ToolStatusDisabled, false},
		{"disabled_to_draft", ToolStatusDisabled, ToolStatusDraft, false},
		{"unknown_to_published", ToolStatus("enabled"), ToolStatusPublished, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.from.CanTransitionTo(tc.to); got != tc.want {
				t.Fatalf("%s -> %s = %v, want %v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestToolStatusValuesAndHelpers(t *testing.T) {
	cases := []struct {
		status      ToolStatus
		wantValid   bool
		wantPublish bool
		wantDisable bool
	}{
		{ToolStatusDraft, true, false, false},
		{ToolStatusPublished, true, true, false},
		{ToolStatusDisabled, true, false, true},
		{ToolStatus("Enabled"), false, false, false},
		{ToolStatus(""), false, false, false},
	}
	for _, tc := range cases {
		if got := tc.status.Valid(); got != tc.wantValid {
			t.Errorf("ToolStatus(%q).Valid() = %v, want %v", tc.status, got, tc.wantValid)
		}
		if got := tc.status.IsPublished(); got != tc.wantPublish {
			t.Errorf("ToolStatus(%q).IsPublished() = %v, want %v", tc.status, got, tc.wantPublish)
		}
		if got := tc.status.IsDisabled(); got != tc.wantDisable {
			t.Errorf("ToolStatus(%q).IsDisabled() = %v, want %v", tc.status, got, tc.wantDisable)
		}
	}
}

func TestServiceStatusStateMachine(t *testing.T) {
	cases := []struct {
		from ServiceStatus
		to   ServiceStatus
		want bool
	}{
		{ServiceStatusActive, ServiceStatusDisabled, true},
		{ServiceStatusDisabled, ServiceStatusActive, true},
		{ServiceStatusActive, ServiceStatusActive, false},
		{ServiceStatusDisabled, ServiceStatusDisabled, false},
		{ServiceStatus("Enabled"), ServiceStatusActive, false},
	}
	for _, tc := range cases {
		if got := tc.from.CanTransitionTo(tc.to); got != tc.want {
			t.Errorf("%s -> %s = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
	if !ServiceStatusActive.Valid() || !ServiceStatusDisabled.Valid() || ServiceStatus("active").Valid() {
		t.Fatal("ServiceStatus.Valid must accept only Active and Disabled")
	}
}

func TestToolDraftHasSingleStatusWithoutEnabled(t *testing.T) {
	typ := reflect.TypeOf(ToolDraft{})
	fields := exportedFieldTypes(typ)
	if _, ok := fields["Status"]; !ok {
		t.Fatal("ToolDraft must have Status")
	}
	if _, ok := fields["Enabled"]; ok {
		t.Fatal("ToolDraft must not have a separate Enabled field (ADR-0013/V2R-04)")
	}
	if fields["Status"] != reflect.TypeOf(ToolStatus("")) {
		t.Fatalf("ToolDraft.Status has type %v, want domain.ToolStatus", fields["Status"])
	}
}

func TestToolSnapshotHasNoMutableStatusOrEnabled(t *testing.T) {
	typ := reflect.TypeOf(ToolSnapshot{})
	fields := exportedFieldTypes(typ)
	for _, forbidden := range []string{"Status", "Enabled"} {
		if _, ok := fields[forbidden]; ok {
			t.Fatalf("ToolSnapshot must not define %s (A2-ARCH-01)", forbidden)
		}
	}
	if len(fields) != 10 {
		t.Fatalf("ToolSnapshot has %d exported fields, want 10", len(fields))
	}
}

func TestToolSnapshotCloneSharesNoMutableState(t *testing.T) {
	cred := "secret_ref"
	original := ToolSnapshot{
		Name:        "getPet",
		Description: "fetch pet",
		InputSchema: JSONSchemaObject{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{"type": "string"},
			},
		},
		Bindings: []PropertyBinding{{Name: "id", In: InPath, Required: true}},
		ParameterMappings: []ParameterMapping{{
			Name:            "id",
			Location:        LocationPath,
			TargetField:     "id",
			Hidden:          true,
			DefaultValue:    map[string]any{"nested": []any{"a"}},
			EnumValues:      []any{map[string]any{"k": "v"}},
			CredentialRefID: &cred,
		}},
		OutputMappings:      []OutputMapping{{FieldPath: "$.id", NewName: "id"}},
		SourceOperationID:   "op-1",
		SourceSpecVersionID: "spec-1",
		CredentialRefIDs:    []string{"secret_ref"},
		ProtocolMetadata:    map[string]any{"nested": map[string]any{"x": []any{"y"}}},
	}

	clone := original.Clone()

	// Mutate every mutable graph reachable from the clone.
	clone.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] = "integer"
	clone.Bindings[0].Required = false
	clone.ParameterMappings[0].TargetField = "changed"
	clone.ParameterMappings[0].DefaultValue.(map[string]any)["nested"].([]any)[0] = "z"
	clone.ParameterMappings[0].EnumValues[0].(map[string]any)["k"] = "changed"
	*clone.ParameterMappings[0].CredentialRefID = "changed"
	clone.OutputMappings[0].NewName = "changed"
	clone.CredentialRefIDs[0] = "changed"
	clone.ProtocolMetadata["nested"].(map[string]any)["x"].([]any)[0] = "changed"

	if original.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] != "string" {
		t.Fatal("Clone shared InputSchema map with original")
	}
	if !original.Bindings[0].Required {
		t.Fatal("Clone shared Bindings slice with original")
	}
	if original.ParameterMappings[0].TargetField != "id" {
		t.Fatal("Clone shared ParameterMappings slice with original")
	}
	if original.ParameterMappings[0].DefaultValue.(map[string]any)["nested"].([]any)[0] != "a" {
		t.Fatal("Clone shared DefaultValue nested slice with original")
	}
	if original.ParameterMappings[0].EnumValues[0].(map[string]any)["k"] != "v" {
		t.Fatal("Clone shared EnumValues nested map with original")
	}
	if *original.ParameterMappings[0].CredentialRefID != "secret_ref" {
		t.Fatal("Clone shared CredentialRefID pointer with original")
	}
	if original.OutputMappings[0].NewName != "id" {
		t.Fatal("Clone shared OutputMappings slice with original")
	}
	if original.CredentialRefIDs[0] != "secret_ref" {
		t.Fatal("Clone shared CredentialRefIDs slice with original")
	}
	if original.ProtocolMetadata["nested"].(map[string]any)["x"].([]any)[0] != "y" {
		t.Fatal("Clone shared ProtocolMetadata nested slice with original")
	}
}

func TestVisiblePredicate(t *testing.T) {
	activeService := ApiService{ID: "svc", Status: ServiceStatusActive}
	disabledService := ApiService{ID: "svc", Status: ServiceStatusDisabled}
	enabledServer := McpServer{ID: "srv", Enabled: true}
	disabledServer := McpServer{ID: "srv", Enabled: false}
	publishedTool := ToolDraft{ID: "t", Status: ToolStatusPublished}
	draftTool := ToolDraft{ID: "t", Status: ToolStatusDraft}
	disabledTool := ToolDraft{ID: "t", Status: ToolStatusDisabled}

	cases := []struct {
		name        string
		tool        ToolDraft
		server      McpServer
		association bool
		service     ApiService
		want        bool
	}{
		{"all_conditions_hold", publishedTool, enabledServer, true, activeService, true},
		{"server_disabled", publishedTool, disabledServer, true, activeService, false},
		{"tool_draft", draftTool, enabledServer, true, activeService, false},
		{"tool_disabled", disabledTool, enabledServer, true, activeService, false},
		{"no_association", publishedTool, enabledServer, false, activeService, false},
		{"service_disabled", publishedTool, enabledServer, true, disabledService, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Visible(tc.tool, tc.server, tc.association, tc.service); got != tc.want {
				t.Fatalf("Visible = %v, want %v", got, tc.want)
			}
		})
	}
	if !ServiceActive(activeService) || ServiceActive(disabledService) {
		t.Fatal("ServiceActive must be true only for Active services")
	}
}

func TestErrorCodeCategoryClassification(t *testing.T) {
	cases := []struct {
		code string
		want ErrorCategory
	}{
		{CodeUnknownTool, CategoryValidation},
		{CodeInvalidArguments, CategoryValidation},
		{CodeMalformedRequest, CategoryValidation},
		{CodeInvalidSpec, CategoryValidation},
		{CodeUnsupportedVersion, CategoryValidation},
		{CodeInvalidConfig, CategoryValidation},
		{CodeRequestTooLarge, CategoryValidation},
		{CodeUpstreamConnectFailed, CategoryUpstream},
		{CodeConnectTimeout, CategoryUpstream},
		{CodeUpstreamTimeout, CategoryUpstream},
		{CodeUpstreamHTTPStatus, CategoryUpstream},
		{CodeResponseTooLarge, CategoryUpstream},
		{CodeInvalidDestination, CategoryUpstream},
		{CodeRedirectNotAllowed, CategoryUpstream},
		{CodeResponseDecode, CategoryTransformation},
		{CodeOutputMappingFailed, CategoryTransformation},
		{CodeInternal, CategoryInternal},
		{CodeCorrelationFallback, CategoryInternal},
		{CodeNameConflict, CategoryValidation},
		{CodeEndpointConflict, CategoryValidation},
		{CodeSpecVersionExists, CategoryValidation},
		{CodeInvalidCredentialRef, CategoryValidation},
		{CodeUnsupportedMapping, CategoryValidation},
		{CodePublishConflict, CategoryValidation},
		{CodeReferenceInUse, CategoryValidation},
		{CodeResourceImmutable, CategoryValidation},
		{CodeToolNotPublished, CategoryValidation},
		{CodeToolDisabled, CategoryValidation},
		{CodeServerDisabled, CategoryValidation},
		{CodeServiceDisabled, CategoryValidation},
		{CodePublishValidationFailed, CategoryValidation},
		{CodeDatabaseUnavailable, CategoryInternal},
		{CodeNotFound, CategoryInternal},
	}
	for _, tc := range cases {
		got, ok := CategoryOf(tc.code)
		if !ok {
			t.Errorf("CategoryOf(%q) not classified", tc.code)
			continue
		}
		if got != tc.want {
			t.Errorf("CategoryOf(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
	if _, ok := CategoryOf("NOT_A_CODE"); ok {
		t.Fatal("CategoryOf must reject unknown codes")
	}
	if _, ok := CategoryOf("RemoteRef"); ok {
		t.Fatal("DiagnosticReason must never be classified as a GatewayError code")
	}
}

func TestValidCredentialRefID(t *testing.T) {
	longValid := strings.Repeat("a", 64)
	cases := []struct {
		id   string
		want bool
	}{
		{"a", true},
		{"petstore_key", true},
		{"A1_-", true},
		{longValid, true},
		{"", false},
		{"bad key", false},
		{"bad.key", false},
		{strings.Repeat("a", 65), false},
		{"key/1", false},
	}
	for _, tc := range cases {
		if got := ValidCredentialRefID(tc.id); got != tc.want {
			t.Errorf("ValidCredentialRefID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestParameterMappingValidate(t *testing.T) {
	validRef := "petstore_key"
	invalidRef := "bad key"
	cases := []struct {
		name     string
		mapping  ParameterMapping
		wantCode string
	}{
		{
			name:    "valid_path",
			mapping: ParameterMapping{Name: "id", Location: LocationPath, TargetField: "id"},
		},
		{
			name:    "valid_hidden_fixed_value",
			mapping: ParameterMapping{Name: "lang", Location: LocationHeader, TargetField: "Accept-Language", Hidden: true, DefaultValue: "en"},
		},
		{
			name:    "valid_hidden_credential_placeholder",
			mapping: ParameterMapping{Name: "apiKey", Location: LocationHeader, TargetField: "X-API-Key", Hidden: true, CredentialRefID: &validRef},
		},
		{
			name:     "missing_name",
			mapping:  ParameterMapping{Location: LocationQuery, TargetField: "q"},
			wantCode: CodeUnsupportedMapping,
		},
		{
			name:     "invalid_location",
			mapping:  ParameterMapping{Name: "c", Location: ParameterLocation("cookie"), TargetField: "c"},
			wantCode: CodeUnsupportedMapping,
		},
		{
			name:     "missing_target_field",
			mapping:  ParameterMapping{Name: "q", Location: LocationQuery},
			wantCode: CodeUnsupportedMapping,
		},
		{
			name:     "invalid_credential_ref",
			mapping:  ParameterMapping{Name: "key", Location: LocationHeader, TargetField: "X-Key", Hidden: true, CredentialRefID: &invalidRef},
			wantCode: CodeInvalidCredentialRef,
		},
		{
			name:     "hidden_value_and_credential_ref_mutually_exclusive",
			mapping:  ParameterMapping{Name: "key", Location: LocationHeader, TargetField: "X-Key", Hidden: true, DefaultValue: "fixed", CredentialRefID: &validRef},
			wantCode: CodeUnsupportedMapping,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.mapping.Validate()
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("Validate() returned unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() = nil, want code %s", tc.wantCode)
			}
			if !HasCode(err, tc.wantCode) {
				t.Fatalf("Validate() error = %v, want code %s", err, tc.wantCode)
			}
			var gatewayErr *GatewayError
			if !errors.As(err, &gatewayErr) {
				t.Fatalf("Validate() error must be *GatewayError, got %T", err)
			}
			if gatewayErr.Category != CategoryValidation {
				t.Fatalf("category = %q, want Validation", gatewayErr.Category)
			}
		})
	}
}

func TestOutputMappingValidate(t *testing.T) {
	if err := (OutputMapping{FieldPath: "$.id", NewName: "id"}).Validate(); err != nil {
		t.Fatalf("valid output mapping rejected: %v", err)
	}
	err := (OutputMapping{FieldPath: ""}).Validate()
	if !HasCode(err, CodeUnsupportedMapping) {
		t.Fatalf("empty field path error = %v, want %s", err, CodeUnsupportedMapping)
	}
}

func TestGatewayErrorDetailsAndRedactedRendering(t *testing.T) {
	err := &GatewayError{
		Category: CategoryValidation,
		Code:     CodePublishValidationFailed,
		Message:  "publish validation failed",
		Details: []FieldDetail{
			{Field: "input_schema", Reason: "additionalProperties must be false"},
			{Field: "credential_ref_id", Reason: "invalid placeholder format"},
		},
	}
	if len(err.Details) != 2 {
		t.Fatalf("details = %d, want 2", len(err.Details))
	}
	wrapped := errors.Join(errors.New("outer"), err)
	if !HasCode(wrapped, CodePublishValidationFailed) {
		t.Fatal("HasCode could not find wrapped GatewayError")
	}
	rendered := err.Error()
	if !strings.Contains(rendered, "Validation") || !strings.Contains(rendered, CodePublishValidationFailed) {
		t.Fatalf("Error() = %q, missing category or code", rendered)
	}
	if strings.Contains(rendered, "\n") || strings.Contains(rendered, "goroutine") {
		t.Fatalf("Error() must not contain stack traces: %q", rendered)
	}
}
