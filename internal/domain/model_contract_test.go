package domain

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestStructContracts pins every domain struct to the field set approved in
// domain-model-v0.1.md. Reflection is used only to count and type exported
// fields; it never substitutes for compile-time references to constants.
func TestStructContracts(t *testing.T) {
	stringType := reflect.TypeOf("")
	intType := reflect.TypeOf(int(0))
	int64Type := reflect.TypeOf(int64(0))
	boolType := reflect.TypeOf(false)
	timeType := reflect.TypeOf(time.Time{})
	anyType := reflect.TypeOf((*any)(nil)).Elem()
	jsonPointerType := reflect.TypeOf(JSONPointer(""))
	jsonSchemaType := reflect.TypeOf(JSONSchemaObject{})
	specFormatType := reflect.TypeOf(SpecFormat(""))
	parameterInType := reflect.TypeOf(ParameterIn(""))
	diagnosticReasonType := reflect.TypeOf(DiagnosticReason(""))
	phaseType := reflect.TypeOf(ExecutionPhase(""))
	resultStatusType := reflect.TypeOf(ResultStatus(""))
	errorCategoryType := reflect.TypeOf(ErrorCategory(""))
	serviceStatusType := reflect.TypeOf(ServiceStatus(""))
	toolStatusType := reflect.TypeOf(ToolStatus(""))
	parameterLocationType := reflect.TypeOf(ParameterLocation(""))
	parseReportType := reflect.TypeOf(ParseReport{})
	toolSnapshotType := reflect.TypeOf(ToolSnapshot{})

	cases := []struct {
		name   string
		typ    reflect.Type
		fields map[string]reflect.Type
	}{
		{
			name: "SpecDocument",
			typ:  reflect.TypeOf(SpecDocument{}),
			fields: map[string]reflect.Type{
				"Path":               stringType,
				"SHA256":             stringType,
				"Title":              stringType,
				"Version":            stringType,
				"Format":             specFormatType,
				"OpenAPIVersion":     stringType,
				"Data":               reflect.TypeOf(map[string]any{}),
				"RawSpec":            reflect.TypeOf([]byte(nil)),
				"SizeBytes":          int64Type,
				"RemoteRefLocations": reflect.TypeOf([]JSONPointer{}),
			},
		},
		{
			name: "SpecSummary",
			typ:  reflect.TypeOf(SpecSummary{}),
			fields: map[string]reflect.Type{
				"FilePath":       stringType,
				"SHA256":         stringType,
				"Title":          stringType,
				"Version":        stringType,
				"Format":         stringType,
				"OpenAPIVersion": stringType,
				"SizeBytes":      int64Type,
				"OperationCount": intType,
			},
		},
		{
			name: "Parameter",
			typ:  reflect.TypeOf(Parameter{}),
			fields: map[string]reflect.Type{
				"Name":        stringType,
				"In":          parameterInType,
				"SchemaRef":   stringType,
				"Required":    boolType,
				"Description": stringType,
				"Unsupported": boolType,
			},
		},
		{
			name: "RequestBodyInfo",
			typ:  reflect.TypeOf(RequestBodyInfo{}),
			fields: map[string]reflect.Type{
				"MediaType": stringType,
				"SchemaRef": stringType,
				"Supported": boolType,
			},
		},
		{
			name: "ResponseInfo",
			typ:  reflect.TypeOf(ResponseInfo{}),
			fields: map[string]reflect.Type{
				"Status":      stringType,
				"Description": stringType,
				"SchemaRef":   stringType,
			},
		},
		{
			name: "SecurityRequirement",
			typ:  reflect.TypeOf(SecurityRequirement{}),
			fields: map[string]reflect.Type{
				"Scheme": stringType,
				"Scopes": reflect.TypeOf([]string{}),
			},
		},
		{
			name: "Operation",
			typ:  reflect.TypeOf(Operation{}),
			fields: map[string]reflect.Type{
				"ID":            stringType,
				"SpecVersionID": stringType,
				"Path":          stringType,
				"Method":        stringType,
				"OperationID":   stringType,
				"Summary":       stringType,
				"Description":   stringType,
				"Parameters":    reflect.TypeOf([]Parameter{}),
				"RequestBody":   reflect.TypeOf((*RequestBodyInfo)(nil)),
				"Responses":     reflect.TypeOf([]ResponseInfo{}),
				"Security":      reflect.TypeOf([]SecurityRequirement{}),
				"Deprecated":    boolType,
				"CountKey":      stringType,
				"Unsupported":   reflect.TypeOf([]DiagnosticReason{}),
			},
		},
		{
			name: "ToolView",
			typ:  reflect.TypeOf(ToolView{}),
			fields: map[string]reflect.Type{
				"Name":         stringType,
				"Description":  stringType,
				"InputSchema":  jsonSchemaType,
				"Bindings":     reflect.TypeOf([]PropertyBinding{}),
				"OperationKey": stringType,
			},
		},
		{
			name: "InputSchemaConversion",
			typ:  reflect.TypeOf(InputSchemaConversion{}),
			fields: map[string]reflect.Type{
				"JSONSchema":  jsonSchemaType,
				"Bindings":    reflect.TypeOf([]PropertyBinding{}),
				"Unsupported": reflect.TypeOf([]DiagnosticReason{}),
			},
		},
		{
			name: "PropertyBinding",
			typ:  reflect.TypeOf(PropertyBinding{}),
			fields: map[string]reflect.Type{
				"Name":        stringType,
				"In":          parameterInType,
				"BodyPointer": stringType,
				"Required":    boolType,
				"SourceRef":   stringType,
			},
		},
		{
			name: "Warning",
			typ:  reflect.TypeOf(Warning{}),
			fields: map[string]reflect.Type{
				"Code":     diagnosticReasonType,
				"Location": jsonPointerType,
				"Message":  stringType,
			},
		},
		{
			name: "ExecutionEvent",
			typ:  reflect.TypeOf(ExecutionEvent{}),
			fields: map[string]reflect.Type{
				"CorrelationID":  stringType,
				"Phase":          phaseType,
				"Tool":           stringType,
				"StartedAt":      timeType,
				"DurationMS":     int64Type,
				"ResultStatus":   resultStatusType,
				"ErrorCategory":  errorCategoryType,
				"UpstreamStatus": intType,
				// v0.2 optional fields (CR-V02-0004).
				"Test":       boolType,
				"ServerID":   stringType,
				"ServerName": stringType,
				"Warning":    stringType,
			},
		},
		{
			name: "GatewayError",
			typ:  reflect.TypeOf(GatewayError{}),
			fields: map[string]reflect.Type{
				"Category":       errorCategoryType,
				"Code":           stringType,
				"Message":        stringType,
				"Details":        reflect.TypeOf([]FieldDetail{}),
				"UpstreamStatus": intType,
			},
		},
		{
			name: "FieldDetail",
			typ:  reflect.TypeOf(FieldDetail{}),
			fields: map[string]reflect.Type{
				"Field":  stringType,
				"Reason": stringType,
			},
		},
		{
			name: "ApiService",
			typ:  reflect.TypeOf(ApiService{}),
			fields: map[string]reflect.Type{
				"ID":                 stringType,
				"Name":               stringType,
				"Description":        stringType,
				"Tags":               reflect.TypeOf([]string{}),
				"BaseURL":            stringType,
				"Status":             serviceStatusType,
				"CreatedAt":          timeType,
				"UpdatedAt":          timeType,
				"ActiveCredentialID": reflect.TypeOf((*string)(nil)),
			},
		},
		{
			name: "ParseReport",
			typ:  reflect.TypeOf(ParseReport{}),
			fields: map[string]reflect.Type{
				"Diagnostics": reflect.TypeOf([]DiagnosticReason{}),
			},
		},
		{
			name: "SpecVersion",
			typ:  reflect.TypeOf(SpecVersion{}),
			fields: map[string]reflect.Type{
				"ID":             stringType,
				"ServiceID":      stringType,
				"Version":        stringType,
				"RawSpec":        reflect.TypeOf([]byte{}),
				"SHA256":         stringType,
				"Title":          stringType,
				"Format":         stringType,
				"OpenAPIVersion": stringType,
				"SizeBytes":      int64Type,
				"ParseReport":    parseReportType,
				"CreatedAt":      timeType,
			},
		},
		{
			name: "ToolDraft",
			typ:  reflect.TypeOf(ToolDraft{}),
			fields: map[string]reflect.Type{
				"ID":                  stringType,
				"TargetServerID":      stringType,
				"Name":                stringType,
				"Description":         stringType,
				"SourceOperationID":   stringType,
				"SourceSpecVersionID": stringType,
				"Status":              toolStatusType,
				"InputSchema":         jsonSchemaType,
				"CreatedAt":           timeType,
				"UpdatedAt":           timeType,
			},
		},
		{
			name: "ToolSnapshot",
			typ:  reflect.TypeOf(ToolSnapshot{}),
			fields: map[string]reflect.Type{
				"Name":                stringType,
				"Description":         stringType,
				"InputSchema":         jsonSchemaType,
				"Bindings":            reflect.TypeOf([]PropertyBinding{}),
				"ParameterMappings":   reflect.TypeOf([]ParameterMapping{}),
				"OutputMappings":      reflect.TypeOf([]OutputMapping{}),
				"SourceOperationID":   stringType,
				"SourceSpecVersionID": stringType,
				"CredentialRefIDs":    reflect.TypeOf([]string{}),
				"ProtocolMetadata":    reflect.TypeOf(map[string]any{}),
			},
		},
		{
			name: "PublishedToolVersion",
			typ:  reflect.TypeOf(PublishedToolVersion{}),
			fields: map[string]reflect.Type{
				"ID":        stringType,
				"ToolID":    stringType,
				"Version":   intType,
				"Snapshot":  toolSnapshotType,
				"CreatedAt": timeType,
			},
		},
		{
			name: "ParameterMapping",
			typ:  reflect.TypeOf(ParameterMapping{}),
			fields: map[string]reflect.Type{
				"Name":            stringType,
				"RenamedTo":       stringType,
				"Type":            stringType,
				"Required":        boolType,
				"DefaultValue":    anyType,
				"EnumValues":      reflect.TypeOf([]any{}),
				"Location":        parameterLocationType,
				"TargetField":     stringType,
				"Hidden":          boolType,
				"CredentialRefID": reflect.TypeOf((*string)(nil)),
			},
		},
		{
			name: "OutputMapping",
			typ:  reflect.TypeOf(OutputMapping{}),
			fields: map[string]reflect.Type{
				"FieldPath": stringType,
				"NewName":   stringType,
				"Hidden":    boolType,
				"Sensitive": boolType,
			},
		},
		{
			name: "McpServer",
			typ:  reflect.TypeOf(McpServer{}),
			fields: map[string]reflect.Type{
				"ID":        stringType,
				"Name":      stringType,
				"Endpoint":  stringType,
				"Transport": stringType,
				"Enabled":   boolType,
				"CreatedAt": timeType,
				"UpdatedAt": timeType,
			},
		},
		{
			name: "ServerToolAssociation",
			typ:  reflect.TypeOf(ServerToolAssociation{}),
			fields: map[string]reflect.Type{
				"ID":        stringType,
				"ServerID":  stringType,
				"ToolID":    stringType,
				"CreatedAt": timeType,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := exportedFieldTypes(tc.typ)
			if len(got) != len(tc.fields) {
				t.Fatalf("%s has %d exported fields, want %d: %v", tc.name, len(got), len(tc.fields), fieldNames(got))
			}
			for name, wantType := range tc.fields {
				gotType, ok := got[name]
				if !ok {
					t.Errorf("%s is missing field %s", tc.name, name)
					continue
				}
				if gotType != wantType {
					t.Errorf("%s.%s has type %v, want %v", tc.name, name, gotType, wantType)
				}
			}
		})
	}
}

// TestOperationHasNoSecurityRaw pins the contract-over-DD decision: the
// approved contract uses []SecurityRequirement, and the DD sketch field
// SecurityRaw must not exist.
func TestOperationHasNoSecurityRaw(t *testing.T) {
	typ := reflect.TypeOf(Operation{})
	if _, ok := typ.FieldByName("SecurityRaw"); ok {
		t.Fatal("Operation must not define SecurityRaw; the contract uses []SecurityRequirement")
	}
	if got := len(exportedFieldTypes(typ)); got != 14 {
		t.Fatalf("Operation has %d exported fields, want 14", got)
	}
}

// TestExecutionEventHasExactlyTwelveFields guards T-0107-1 plus CR-V02-0004:
// the original eight v0.1 domain fields keep their names and types, and four
// optional v0.2 fields are added (12 total). StartedAt remains time.Time.
func TestExecutionEventHasExactlyTwelveFields(t *testing.T) {
	typ := reflect.TypeOf(ExecutionEvent{})
	got := exportedFieldTypes(typ)
	if len(got) != 12 {
		t.Fatalf("ExecutionEvent has %d exported fields, want 12: %v", len(got), fieldNames(got))
	}
	original := map[string]reflect.Type{
		"CorrelationID":  reflect.TypeOf(""),
		"Phase":          reflect.TypeOf(ExecutionPhase("")),
		"Tool":           reflect.TypeOf(""),
		"StartedAt":      reflect.TypeOf(time.Time{}),
		"DurationMS":     reflect.TypeOf(int64(0)),
		"ResultStatus":   reflect.TypeOf(ResultStatus("")),
		"ErrorCategory":  reflect.TypeOf(ErrorCategory("")),
		"UpstreamStatus": reflect.TypeOf(int(0)),
	}
	for name, want := range original {
		if got[name] != want {
			t.Errorf("ExecutionEvent.%s has type %v, want %v", name, got[name], want)
		}
	}
	v02Optional := map[string]reflect.Type{
		"Test":       reflect.TypeOf(false),
		"ServerID":   reflect.TypeOf(""),
		"ServerName": reflect.TypeOf(""),
		"Warning":    reflect.TypeOf(""),
	}
	for name, want := range v02Optional {
		if got[name] != want {
			t.Errorf("ExecutionEvent.%s has type %v, want optional v0.2 type %v", name, got[name], want)
		}
	}
	if got["StartedAt"] != reflect.TypeOf(time.Time{}) {
		t.Fatalf("ExecutionEvent.StartedAt has type %v, want time.Time", got["StartedAt"])
	}
}

// TestExecutionEventV02OptionalFieldsZeroValues pins CR-V02-0004: the four
// added fields are optional and default to their zero values, while a populated
// event keeps all 12 fields independently assignable.
func TestExecutionEventV02OptionalFieldsZeroValues(t *testing.T) {
	var zero ExecutionEvent
	if zero.Test {
		t.Fatal("ExecutionEvent.Test zero value = true, want false")
	}
	if zero.ServerID != "" || zero.ServerName != "" || zero.Warning != "" {
		t.Fatalf("ExecutionEvent optional string zero values = %q/%q/%q, want empty",
			zero.ServerID, zero.ServerName, zero.Warning)
	}

	populated := ExecutionEvent{
		CorrelationID:  "corr",
		Phase:          PhaseValidation,
		Tool:           "getPet",
		StartedAt:      time.Unix(0, 0).UTC(),
		DurationMS:     1,
		ResultStatus:   ResultFailure,
		ErrorCategory:  CategoryValidation,
		UpstreamStatus: 404,
		Test:           true,
		ServerID:       "srv-1",
		ServerName:     "sales-mcp",
		Warning:        "NON_LOOPBACK_NO_AUTH",
	}
	if !populated.Test || populated.ServerID != "srv-1" ||
		populated.ServerName != "sales-mcp" || populated.Warning != "NON_LOOPBACK_NO_AUTH" {
		t.Fatalf("ExecutionEvent v0.2 optional fields not populated: %+v", populated)
	}
	// The original eight v0.1 fields remain independently usable.
	if populated.CorrelationID != "corr" || populated.Phase != PhaseValidation ||
		populated.Tool != "getPet" || populated.DurationMS != 1 ||
		populated.ResultStatus != ResultFailure || populated.ErrorCategory != CategoryValidation ||
		populated.UpstreamStatus != 404 {
		t.Fatalf("ExecutionEvent v0.1 fields changed: %+v", populated)
	}
}

func TestTypeKinds(t *testing.T) {
	cases := []struct {
		name string
		typ  reflect.Type
		kind reflect.Kind
	}{
		{"JSONPointer", reflect.TypeOf(JSONPointer("")), reflect.String},
		{"JSONSchemaObject", reflect.TypeOf(JSONSchemaObject{}), reflect.Map},
		{"SpecFormat", reflect.TypeOf(SpecFormat("")), reflect.String},
		{"ParameterIn", reflect.TypeOf(ParameterIn("")), reflect.String},
		{"DiagnosticReason", reflect.TypeOf(DiagnosticReason("")), reflect.String},
		{"ExecutionPhase", reflect.TypeOf(ExecutionPhase("")), reflect.String},
		{"ResultStatus", reflect.TypeOf(ResultStatus("")), reflect.String},
		{"ErrorCategory", reflect.TypeOf(ErrorCategory("")), reflect.String},
		{"ServiceStatus", reflect.TypeOf(ServiceStatus("")), reflect.String},
		{"ToolStatus", reflect.TypeOf(ToolStatus("")), reflect.String},
		{"ParameterLocation", reflect.TypeOf(ParameterLocation("")), reflect.String},
	}
	for _, tc := range cases {
		if tc.typ.Kind() != tc.kind {
			t.Errorf("%s has kind %v, want %v", tc.name, tc.typ.Kind(), tc.kind)
		}
	}
}

// TestHistoricalCredentialRefPlaceholderSemantics pins CR-V03-0001 / ADR-0025:
// ParameterMapping.CredentialRefID stays a format-only placeholder for
// historical published snapshots. It is never resolved, never injected and
// never turned into a credential lookup; v0.3 runtime injection uses
// ApiService.ActiveCredentialID only.
func TestHistoricalCredentialRefPlaceholderSemantics(t *testing.T) {
	var placeholder *string
	ref := "legacy_key"
	placeholder = &ref
	m := ParameterMapping{Name: "k", Location: LocationPath, TargetField: "id", CredentialRefID: placeholder}
	if err := m.Validate(); err != nil {
		t.Fatalf("historical placeholder must remain valid: %v", err)
	}
	// The placeholder format is unchanged.
	if !ValidCredentialRefID(ref) {
		t.Fatal("historical credential_ref_id format must stay valid")
	}
	// It carries no value: the domain type is a pointer to a format string, and
	// historical snapshots keep their bytes.
	snap := ToolSnapshot{CredentialRefIDs: []string{ref}}
	if len(snap.CredentialRefIDs) != 1 || snap.CredentialRefIDs[0] != ref {
		t.Fatal("historical snapshot credential_ref_id bytes must be preserved")
	}
	// Runtime injection comes from ApiService.ActiveCredentialID, not this field.
	svc := ApiService{ID: "svc"}
	if svc.ActiveCredentialID != nil {
		t.Fatal("active_credential_id defaults to nil")
	}
}

func TestParameterInValues(t *testing.T) {
	cases := []struct {
		got  ParameterIn
		want string
	}{
		{InPath, "path"},
		{InQuery, "query"},
		{InHeader, "header"},
		{InCookie, "cookie"},
		{InBody, "body"},
	}
	assertUniqueValues(t, "ParameterIn", len(cases), func() []string {
		values := make([]string, 0, len(cases))
		for _, tc := range cases {
			if string(tc.got) != tc.want {
				t.Errorf("ParameterIn constant = %q, want %q", string(tc.got), tc.want)
			}
			values = append(values, string(tc.got))
		}
		return values
	}())
}

func TestSpecFormatValues(t *testing.T) {
	if string(FormatJSON) != "json" || string(FormatYAML) != "yaml" {
		t.Fatalf("SpecFormat values = %q/%q, want json/yaml", FormatJSON, FormatYAML)
	}
}

func TestExecutionPhaseAndResultStatusValues(t *testing.T) {
	phases := map[ExecutionPhase]string{
		PhaseMCP:        "mcp",
		PhaseValidation: "validation",
		PhaseUpstream:   "upstream",
		PhaseResult:     "result",
		PhaseOutput:     "output",
	}
	if len(phases) != 5 {
		t.Fatalf("ExecutionPhase has %d values, want 5", len(phases))
	}
	for got, want := range phases {
		if string(got) != want {
			t.Errorf("ExecutionPhase = %q, want %q", got, want)
		}
	}
	statuses := map[ResultStatus]string{ResultSuccess: "success", ResultFailure: "failure"}
	if len(statuses) != 2 {
		t.Fatalf("ResultStatus has %d values, want 2", len(statuses))
	}
	for got, want := range statuses {
		if string(got) != want {
			t.Errorf("ResultStatus = %q, want %q", got, want)
		}
	}
}

func TestDiagnosticReasonValues(t *testing.T) {
	cases := []struct {
		got  DiagnosticReason
		want string
	}{
		{ReasonRemoteRef, "RemoteRef"},
		{ReasonCookieParam, "CookieParam"},
		{ReasonNonJSONBody, "NonJSONBody"},
		{ReasonCompositionKeyword, "CompositionKeyword"},
		{ReasonCircularRef, "CircularRef"},
		{ReasonMissingRefTarget, "MissingRefTarget"},
		{ReasonDuplicatePropertyName, "DuplicatePropertyName"},
		{ReasonSensitiveParameterName, "SensitiveParameterName"},
		{ReasonMissingOrDerivedOperationID, "MissingOrDerivedOperationID"},
	}
	values := make([]string, 0, len(cases))
	for _, tc := range cases {
		if string(tc.got) != tc.want {
			t.Errorf("DiagnosticReason constant = %q, want %q", string(tc.got), tc.want)
		}
		values = append(values, string(tc.got))
	}
	assertUniqueValues(t, "DiagnosticReason", len(cases), values)
}

func TestDiagnosticReasonEnumIsComplete(t *testing.T) {
	consts := declaredConstNames(t, "DiagnosticReason")
	want := []string{
		"ReasonRemoteRef",
		"ReasonCookieParam",
		"ReasonNonJSONBody",
		"ReasonCompositionKeyword",
		"ReasonCircularRef",
		"ReasonMissingRefTarget",
		"ReasonDuplicatePropertyName",
		"ReasonSensitiveParameterName",
		"ReasonMissingOrDerivedOperationID",
	}
	assertSetEqual(t, "DiagnosticReason constants", consts, want)
}

func TestErrorCategoryValues(t *testing.T) {
	enabled := map[ErrorCategory]string{
		CategoryValidation:     "Validation",
		CategoryUpstream:       "Upstream",
		CategoryTransformation: "Transformation",
		CategoryInternal:       "Internal",
	}
	reserved := map[ErrorCategory]string{
		CategoryAuthentication: "Authentication",
		CategoryAuthorization:  "Authorization",
		CategoryPolicy:         "Policy",
		CategoryCredential:     "Credential",
	}
	if len(enabled) != 4 || len(reserved) != 4 {
		t.Fatalf("ErrorCategory must split 4 enabled + 4 reserved, got %d/%d", len(enabled), len(reserved))
	}
	seen := make(map[string]bool)
	for got, want := range enabled {
		if string(got) != want {
			t.Errorf("enabled ErrorCategory = %q, want %q", got, want)
		}
		seen[want] = true
	}
	for got, want := range reserved {
		if string(got) != want {
			t.Errorf("reserved ErrorCategory = %q, want %q", got, want)
		}
		if seen[want] {
			t.Errorf("duplicate ErrorCategory value %q", want)
		}
		seen[want] = true
	}
	if len(seen) != 8 {
		t.Fatalf("ErrorCategory has %d unique values, want 8", len(seen))
	}
}

func TestErrorCategoryEnumIsComplete(t *testing.T) {
	consts := declaredConstNames(t, "ErrorCategory")
	want := []string{
		"CategoryValidation",
		"CategoryUpstream",
		"CategoryTransformation",
		"CategoryInternal",
		"CategoryAuthentication",
		"CategoryAuthorization",
		"CategoryPolicy",
		"CategoryCredential",
	}
	assertSetEqual(t, "ErrorCategory constants", consts, want)
}

// TestNoLegacyUnsupportedReason statically asserts that the renamed legacy
// type UnsupportedReason and historical uppercase alias constants are absent.
// The AST is inspected instead of reflecting over values, because absence
// cannot be proven by reflection.
func TestNoLegacyUnsupportedReason(t *testing.T) {
	fileSet := token.NewFileSet()
	files := make([]*ast.File, 0, 2)
	for _, name := range []string{"model.go", "errors.go"} {
		file, err := parser.ParseFile(fileSet, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files = append(files, file)
	}

	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			switch gen.Tok {
			case token.TYPE:
				for _, spec := range gen.Specs {
					if typeSpec, ok := spec.(*ast.TypeSpec); ok && typeSpec.Name.Name == "UnsupportedReason" {
						t.Fatalf("%s declares forbidden legacy type UnsupportedReason", fileSet.Position(typeSpec.Pos()))
					}
				}
			case token.CONST:
				for _, spec := range gen.Specs {
					valueSpec, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, ident := range valueSpec.Names {
						if isLegacyAliasConstant(ident.Name) {
							t.Fatalf("%s declares forbidden legacy constant %s", fileSet.Position(ident.Pos()), ident.Name)
						}
					}
				}
			}
		}
	}
}

func TestErrorCodeConstants(t *testing.T) {
	cases := []struct {
		got  string
		want string
	}{
		{CodeUnknownTool, "UNKNOWN_TOOL"},
		{CodeInvalidArguments, "INVALID_ARGUMENTS"},
		{CodeMalformedRequest, "MALFORMED_REQUEST"},
		{CodeInvalidSpec, "INVALID_SPEC"},
		{CodeUnsupportedVersion, "UNSUPPORTED_VERSION"},
		{CodeInvalidConfig, "INVALID_CONFIG"},
		{CodeRequestTooLarge, "REQUEST_TOO_LARGE"},
		{CodeUpstreamConnectFailed, "UPSTREAM_CONNECT_FAILED"},
		{CodeConnectTimeout, "CONNECT_TIMEOUT"},
		{CodeUpstreamTimeout, "UPSTREAM_TIMEOUT"},
		{CodeUpstreamHTTPStatus, "UPSTREAM_HTTP_STATUS"},
		{CodeResponseTooLarge, "RESPONSE_TOO_LARGE"},
		{CodeInvalidDestination, "INVALID_DESTINATION"},
		{CodeRedirectNotAllowed, "REDIRECT_NOT_ALLOWED"},
		{CodeResponseDecode, "RESPONSE_DECODE"},
		{CodeInternal, "INTERNAL"},
		{CodeCorrelationFallback, "CORRELATION_FALLBACK"},
		{CodeNameConflict, "NAME_CONFLICT"},
		{CodeEndpointConflict, "ENDPOINT_CONFLICT"},
		{CodeSpecVersionExists, "SPEC_VERSION_EXISTS"},
		{CodeInvalidCredentialRef, "INVALID_CREDENTIAL_REF"},
		{CodeUnsupportedMapping, "UNSUPPORTED_MAPPING"},
		{CodePublishConflict, "PUBLISH_CONFLICT"},
		{CodeReferenceInUse, "REFERENCE_IN_USE"},
		{CodeResourceImmutable, "RESOURCE_IMMUTABLE"},
		{CodeToolNotPublished, "TOOL_NOT_PUBLISHED"},
		{CodeToolDisabled, "TOOL_DISABLED"},
		{CodeServerDisabled, "SERVER_DISABLED"},
		{CodeServiceDisabled, "SERVICE_DISABLED"},
		{CodePublishValidationFailed, "PUBLISH_VALIDATION_FAILED"},
		{CodeOutputMappingFailed, "OUTPUT_MAPPING_FAILED"},
		{CodeDatabaseUnavailable, "DATABASE_UNAVAILABLE"},
		{CodeNotFound, "NOT_FOUND"},
		// v0.3 (contracts-index-v0.3.md §2).
		{CodeAuthRequired, "AUTH_REQUIRED"},
		{CodeAuthInvalidCredential, "AUTH_INVALID_CREDENTIAL"},
		{CodeAuthAmbiguousCredential, "AUTH_AMBIGUOUS_CREDENTIAL"},
		{CodePasswordChangeRequired, "PASSWORD_CHANGE_REQUIRED"},
		{CodeForbidden, "FORBIDDEN"},
		{CodeCSRFInvalid, "CSRF_INVALID"},
		{CodeLastAdminProtected, "LAST_ADMIN_PROTECTED"},
		{CodeSelfEscalationDenied, "SELF_ESCALATION_DENIED"},
		{CodePolicyInvalid, "POLICY_INVALID"},
		{CodeRateLimitExceeded, "RATE_LIMIT_EXCEEDED"},
		{CodeCredentialUnavailable, "CREDENTIAL_UNAVAILABLE"},
	}
	values := make([]string, 0, len(cases))
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("error code constant = %q, want %q", tc.got, tc.want)
		}
		values = append(values, tc.got)
	}
	assertUniqueValues(t, "error code", len(cases), values)
}

// TestErrorCodeEnumIsComplete asserts exactly 17 Code* constants exist, so an
// accidentally added code cannot drift from the frozen v0.1 set.
func TestErrorCodeEnumIsComplete(t *testing.T) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "errors.go", nil, 0)
	if err != nil {
		t.Fatalf("parse errors.go: %v", err)
	}
	var consts []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, ident := range valueSpec.Names {
				if len(ident.Name) > len("Code") && ident.Name[:len("Code")] == "Code" {
					consts = append(consts, ident.Name)
				}
			}
		}
	}
	want := []string{
		"CodeUnknownTool",
		"CodeInvalidArguments",
		"CodeMalformedRequest",
		"CodeInvalidSpec",
		"CodeUnsupportedVersion",
		"CodeInvalidConfig",
		"CodeRequestTooLarge",
		"CodeUpstreamConnectFailed",
		"CodeConnectTimeout",
		"CodeUpstreamTimeout",
		"CodeUpstreamHTTPStatus",
		"CodeResponseTooLarge",
		"CodeInvalidDestination",
		"CodeRedirectNotAllowed",
		"CodeResponseDecode",
		"CodeInternal",
		"CodeCorrelationFallback",
		"CodeNameConflict",
		"CodeEndpointConflict",
		"CodeSpecVersionExists",
		"CodeInvalidCredentialRef",
		"CodeUnsupportedMapping",
		"CodePublishConflict",
		"CodeReferenceInUse",
		"CodeResourceImmutable",
		"CodeToolNotPublished",
		"CodeToolDisabled",
		"CodeServerDisabled",
		"CodeServiceDisabled",
		"CodePublishValidationFailed",
		"CodeOutputMappingFailed",
		"CodeDatabaseUnavailable",
		"CodeNotFound",
		"CodeAuthRequired",
		"CodeAuthInvalidCredential",
		"CodeAuthAmbiguousCredential",
		"CodePasswordChangeRequired",
		"CodeForbidden",
		"CodeCSRFInvalid",
		"CodeLastAdminProtected",
		"CodeSelfEscalationDenied",
		"CodePolicyInvalid",
		"CodeRateLimitExceeded",
		"CodeCredentialUnavailable",
	}
	assertSetEqual(t, "error code constants", consts, want)
}

func TestGatewayError(t *testing.T) {
	gatewayErr := &GatewayError{
		Category:       CategoryUpstream,
		Code:           CodeUpstreamTimeout,
		Message:        "upstream request timed out",
		UpstreamStatus: 504,
	}

	message := gatewayErr.Error()
	for _, want := range []string{"Upstream", CodeUpstreamTimeout, "upstream request timed out"} {
		if !strings.Contains(message, want) {
			t.Errorf("GatewayError.Error() = %q, missing %q", message, want)
		}
	}

	wrapped := fmt.Errorf("wrapped: %w", gatewayErr)
	var target *GatewayError
	if !errors.As(wrapped, &target) {
		t.Fatalf("errors.As could not retrieve *GatewayError from %v", wrapped)
	}
	if target.Code != CodeUpstreamTimeout {
		t.Fatalf("retrieved code = %q, want %q", target.Code, CodeUpstreamTimeout)
	}
	if !HasCode(wrapped, CodeUpstreamTimeout) {
		t.Fatal("HasCode returned false for a wrapped matching GatewayError")
	}
	if HasCode(wrapped, CodeInternal) {
		t.Fatal("HasCode returned true for a non-matching code")
	}
	if HasCode(nil, CodeInternal) {
		t.Fatal("HasCode returned true for nil error")
	}

	var nilErr *GatewayError
	if got := nilErr.Error(); got == "" {
		t.Fatal("nil GatewayError.Error() must return a safe non-empty string")
	}
}

func exportedFieldTypes(typ reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.PkgPath != "" {
			continue
		}
		fields[field.Name] = field.Type
	}
	return fields
}

func fieldNames(fields map[string]reflect.Type) []string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	return names
}

func assertUniqueValues(t *testing.T, label string, wantCount int, values []string) {
	t.Helper()
	if len(values) != wantCount {
		t.Fatalf("%s has %d values, want %d", label, len(values), wantCount)
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			t.Errorf("%s has duplicate value %q", label, value)
		}
		seen[value] = true
	}
}

func assertSetEqual(t *testing.T, label string, got, want []string) {
	t.Helper()
	gotSet := make(map[string]bool, len(got))
	for _, name := range got {
		gotSet[name] = true
	}
	wantSet := make(map[string]bool, len(want))
	for _, name := range want {
		wantSet[name] = true
	}
	if len(gotSet) != len(wantSet) {
		t.Fatalf("%s count = %d, want %d (got %v)", label, len(gotSet), len(wantSet), got)
	}
	for name := range wantSet {
		if !gotSet[name] {
			t.Errorf("%s is missing %s", label, name)
		}
	}
	for name := range gotSet {
		if !wantSet[name] {
			t.Errorf("%s has unexpected %s", label, name)
		}
	}
}

// declaredConstNames returns the names of constants explicitly typed as typ,
// scanning only the two domain source files.
func declaredConstNames(t *testing.T, typ string) []string {
	t.Helper()
	fileSet := token.NewFileSet()
	var names []string
	for _, name := range []string{"model.go", "errors.go"} {
		file, err := parser.ParseFile(fileSet, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				valueSpec, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				ident, ok := valueSpec.Type.(*ast.Ident)
				if !ok || ident.Name != typ {
					continue
				}
				for _, constName := range valueSpec.Names {
					names = append(names, constName.Name)
				}
			}
		}
	}
	return names
}

func isLegacyAliasConstant(name string) bool {
	switch name {
	case "IMPORT_SYNTAX",
		"REQUEST_TIMEOUT",
		"HTTP_STATUS",
		"UNSUPPORTED_STRUCTURE",
		"UNSUPPORTED_REF",
		"DUPLICATE_PROPERTY_NAME":
		return true
	default:
		return false
	}
}
