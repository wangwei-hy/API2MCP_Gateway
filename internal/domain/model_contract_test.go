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
	jsonPointerType := reflect.TypeOf(JSONPointer(""))
	jsonSchemaType := reflect.TypeOf(JSONSchemaObject{})
	specFormatType := reflect.TypeOf(SpecFormat(""))
	parameterInType := reflect.TypeOf(ParameterIn(""))
	diagnosticReasonType := reflect.TypeOf(DiagnosticReason(""))
	phaseType := reflect.TypeOf(ExecutionPhase(""))
	resultStatusType := reflect.TypeOf(ResultStatus(""))
	errorCategoryType := reflect.TypeOf(ErrorCategory(""))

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
				"Path":        stringType,
				"Method":      stringType,
				"OperationID": stringType,
				"Summary":     stringType,
				"Description": stringType,
				"Parameters":  reflect.TypeOf([]Parameter{}),
				"RequestBody": reflect.TypeOf((*RequestBodyInfo)(nil)),
				"Responses":   reflect.TypeOf([]ResponseInfo{}),
				"Security":    reflect.TypeOf([]SecurityRequirement{}),
				"Deprecated":  boolType,
				"CountKey":    stringType,
				"Unsupported": reflect.TypeOf([]DiagnosticReason{}),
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
			},
		},
		{
			name: "GatewayError",
			typ:  reflect.TypeOf(GatewayError{}),
			fields: map[string]reflect.Type{
				"Category":       errorCategoryType,
				"Code":           stringType,
				"Message":        stringType,
				"UpstreamStatus": intType,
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
	if got := len(exportedFieldTypes(typ)); got != 12 {
		t.Fatalf("Operation has %d exported fields, want 12", got)
	}
}

// TestExecutionEventHasExactlyEightFields guards T-0107-1: eight domain
// fields, no ninth field, and StartedAt is time.Time.
func TestExecutionEventHasExactlyEightFields(t *testing.T) {
	typ := reflect.TypeOf(ExecutionEvent{})
	got := exportedFieldTypes(typ)
	if len(got) != 8 {
		t.Fatalf("ExecutionEvent has %d exported fields, want 8: %v", len(got), fieldNames(got))
	}
	if got["StartedAt"] != reflect.TypeOf(time.Time{}) {
		t.Fatalf("ExecutionEvent.StartedAt has type %v, want time.Time", got["StartedAt"])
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
	}
	for _, tc := range cases {
		if tc.typ.Kind() != tc.kind {
			t.Errorf("%s has kind %v, want %v", tc.name, tc.typ.Kind(), tc.kind)
		}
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
	}
	if len(phases) != 4 {
		t.Fatalf("ExecutionPhase has %d values, want 4", len(phases))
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
