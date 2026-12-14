package extractor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/api2mcp/gateway/internal/domain"
)

// updateGolden rewrites the checked-in golden files. It is a test flag, never
// a skip: ordinary runs always compare real bytes.
var updateGolden = flag.Bool("update-golden", false, "rewrite golden files under testdata/golden")

// ---------------------------------------------------------------------------
// Stable JSON projection (snake_case, aligned with dto-v0.1.md §5/§7).
// No omitempty: every key is present, including zero values, so T-0103-5 can
// prove that the ten fields are never silently dropped.
// ---------------------------------------------------------------------------

type extractionProjection struct {
	Operations []operationProjection `json:"operations"`
	Count      int                   `json:"count"`
	Warnings   []warningProjection   `json:"warnings"`
}

type operationProjection struct {
	Path        string                 `json:"path"`
	Method      string                 `json:"method"`
	OperationID string                 `json:"operation_id"`
	Summary     string                 `json:"summary"`
	Description string                 `json:"description"`
	Parameters  []parameterProjection  `json:"parameters"`
	RequestBody *requestBodyProjection `json:"request_body"`
	Responses   []responseProjection   `json:"responses"`
	Security    []securityProjection   `json:"security"`
	Deprecated  bool                   `json:"deprecated"`
	CountKey    string                 `json:"count_key"`
	Unsupported []string               `json:"unsupported"`
}

type parameterProjection struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	SchemaRef   string `json:"schema_ref"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
	Unsupported bool   `json:"unsupported"`
}

type requestBodyProjection struct {
	MediaType string `json:"media_type"`
	SchemaRef string `json:"schema_ref"`
	Supported bool   `json:"supported"`
}

type responseProjection struct {
	Status      string `json:"status"`
	Description string `json:"description"`
	SchemaRef   string `json:"schema_ref"`
}

type securityProjection struct {
	Scheme string   `json:"scheme"`
	Scopes []string `json:"scopes"`
}

type warningProjection struct {
	Code     string `json:"code"`
	Location string `json:"location"`
	Message  string `json:"message"`
}

func projectResult(result *ExtractionResult) extractionProjection {
	projected := extractionProjection{Count: result.Count}
	for _, op := range result.Operations {
		projected.Operations = append(projected.Operations, projectOperation(op))
	}
	for _, warning := range result.Warnings {
		projected.Warnings = append(projected.Warnings, warningProjection{
			Code:     string(warning.Code),
			Location: string(warning.Location),
			Message:  warning.Message,
		})
	}
	return projected
}

func projectOperation(op domain.Operation) operationProjection {
	projected := operationProjection{
		Path:        op.Path,
		Method:      op.Method,
		OperationID: op.OperationID,
		Summary:     op.Summary,
		Description: op.Description,
		Deprecated:  op.Deprecated,
		CountKey:    op.CountKey,
	}
	if op.Parameters != nil {
		projected.Parameters = make([]parameterProjection, 0, len(op.Parameters))
		for _, param := range op.Parameters {
			projected.Parameters = append(projected.Parameters, parameterProjection{
				Name:        param.Name,
				In:          string(param.In),
				SchemaRef:   param.SchemaRef,
				Required:    param.Required,
				Description: param.Description,
				Unsupported: param.Unsupported,
			})
		}
	}
	if op.RequestBody != nil {
		projected.RequestBody = &requestBodyProjection{
			MediaType: op.RequestBody.MediaType,
			SchemaRef: op.RequestBody.SchemaRef,
			Supported: op.RequestBody.Supported,
		}
	}
	if op.Responses != nil {
		projected.Responses = make([]responseProjection, 0, len(op.Responses))
		for _, response := range op.Responses {
			projected.Responses = append(projected.Responses, responseProjection{
				Status:      response.Status,
				Description: response.Description,
				SchemaRef:   response.SchemaRef,
			})
		}
	}
	if op.Security != nil {
		projected.Security = make([]securityProjection, 0, len(op.Security))
		for _, requirement := range op.Security {
			entry := securityProjection{Scheme: requirement.Scheme}
			if requirement.Scopes != nil {
				entry.Scopes = append([]string{}, requirement.Scopes...)
			}
			projected.Security = append(projected.Security, entry)
		}
	}
	if op.Unsupported != nil {
		projected.Unsupported = make([]string, 0, len(op.Unsupported))
		for _, reason := range op.Unsupported {
			projected.Unsupported = append(projected.Unsupported, string(reason))
		}
	}
	return projected
}

func canonicalJSON(t *testing.T, result *ExtractionResult) []byte {
	t.Helper()
	data, err := json.MarshalIndent(projectResult(result), "", "  ")
	if err != nil {
		t.Fatalf("marshal projection: %v", err)
	}
	return append(data, '\n')
}

// ---------------------------------------------------------------------------
// Fixture loading. Tests may use encoding/json and yaml.v3, but the extractor
// itself only imports the standard library and internal/domain.
// ---------------------------------------------------------------------------

func fixturePath(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "openapi", name)
}

func goldenPath(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "golden", name)
}

func loadDocument(t *testing.T, name string) *domain.SpecDocument {
	t.Helper()
	path := fixturePath(name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var data map[string]any
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json":
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode JSON fixture %s: %v", name, err)
		}
	case ".yaml", ".yml":
		if err := yaml.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode YAML fixture %s: %v", name, err)
		}
		data = normalizeYAMLNumbers(data).(map[string]any)
	default:
		t.Fatalf("unsupported fixture extension %q", name)
	}
	return &domain.SpecDocument{Path: path, Data: data}
}

// normalizeYAMLNumbers makes YAML numbers behave like encoding/json numbers:
// every numeric value is a float64.
func normalizeYAMLNumbers(value any) any {
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			node[key] = normalizeYAMLNumbers(child)
		}
		return node
	case []any:
		for index, child := range node {
			node[index] = normalizeYAMLNumbers(child)
		}
		return node
	case int:
		return float64(node)
	case int64:
		return float64(node)
	case uint64:
		return float64(node)
	case float32:
		return float64(node)
	default:
		return value
	}
}

func compareGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := goldenPath(name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create golden dir: %v", err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("write golden %s: %v", name, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update-golden to create it)", name, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden %s mismatch\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func findOperation(t *testing.T, result *ExtractionResult, method, path string) domain.Operation {
	t.Helper()
	for _, op := range result.Operations {
		if op.Method == method && op.Path == path {
			return op
		}
	}
	t.Fatalf("operation %s %s not found in %#v", method, path, result.Operations)
	return domain.Operation{}
}

func findParameter(op domain.Operation, name string, in domain.ParameterIn) (domain.Parameter, bool) {
	for _, param := range op.Parameters {
		if param.Name == name && param.In == in {
			return param, true
		}
	}
	return domain.Parameter{}, false
}

func containsReason(reasons []domain.DiagnosticReason, want domain.DiagnosticReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

// documentParameterSchemaType reads the source document independently of the
// extractor and returns the declared schema "type" for an operation parameter.
func documentParameterSchemaType(t *testing.T, doc *domain.SpecDocument, method, path, name string) string {
	t.Helper()
	paths, ok := doc.Data["paths"].(map[string]any)
	if !ok {
		t.Fatalf("fixture has no paths object")
	}
	item, ok := paths[path].(map[string]any)
	if !ok {
		t.Fatalf("fixture has no path item %q", path)
	}
	operation, ok := item[strings.ToLower(method)].(map[string]any)
	if !ok {
		t.Fatalf("fixture has no operation %s %s", method, path)
	}
	parameters, ok := operation["parameters"].([]any)
	if !ok {
		t.Fatalf("operation %s %s has no parameters array", method, path)
	}
	for _, rawParam := range parameters {
		param, ok := rawParam.(map[string]any)
		if !ok {
			continue
		}
		paramName, _ := param["name"].(string)
		if paramName != name {
			continue
		}
		schema, ok := param["schema"].(map[string]any)
		if !ok {
			t.Fatalf("parameter %q has no schema object", name)
		}
		value, _ := schema["type"].(string)
		return value
	}
	t.Fatalf("parameter %q not found in source %s %s", name, method, path)
	return ""
}

// ---------------------------------------------------------------------------
// T-0103-1 — extraction count/path/method/parameters against golden.
// ---------------------------------------------------------------------------

func TestExtractPetstoreAndSpringBoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		fixture     string
		golden      string
		wantCount   int
		wantMethods map[string]string
		typeChecks  []struct {
			method   string
			path     string
			param    string
			wantType string
		}
	}{
		{
			name:      "petstore",
			fixture:   "petstore.json",
			golden:    "operation-extraction.petstore.json",
			wantCount: 3,
			wantMethods: map[string]string{
				"/pets":      "GET",
				"/pets/{id}": "GET",
			},
			typeChecks: []struct {
				method   string
				path     string
				param    string
				wantType string
			}{
				{method: "GET", path: "/pets", param: "limit", wantType: "integer"},
				{method: "GET", path: "/pets/{id}", param: "id", wantType: "string"},
			},
		},
		{
			name:      "springboot",
			fixture:   "springboot-sample.yaml",
			golden:    "operation-extraction.springboot.json",
			wantCount: 3,
			typeChecks: []struct {
				method   string
				path     string
				param    string
				wantType string
			}{
				{method: "GET", path: "/api/v1/users/{id}", param: "id", wantType: "integer"},
			},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			doc := loadDocument(t, test.fixture)
			result, err := NewExtractor().Extract(context.Background(), doc)
			if err != nil {
				t.Fatalf("extract %s: %v", test.fixture, err)
			}
			if result.Count != test.wantCount {
				t.Fatalf("Count = %d, want %d", result.Count, test.wantCount)
			}
			if len(result.Operations) != test.wantCount {
				t.Fatalf("len(Operations) = %d, want %d", len(result.Operations), test.wantCount)
			}
			for i := 1; i < len(result.Operations); i++ {
				previous := result.Operations[i-1]
				current := result.Operations[i]
				if previous.Path > current.Path || (previous.Path == current.Path && previous.Method > current.Method) {
					t.Fatalf("operations not sorted at %d: %s %s before %s %s", i, previous.Path, previous.Method, current.Path, current.Method)
				}
			}
			for path, method := range test.wantMethods {
				findOperation(t, result, method, path)
			}
			for _, check := range test.typeChecks {
				got := documentParameterSchemaType(t, doc, check.method, check.path, check.param)
				if got != check.wantType {
					t.Fatalf("source schema type for %s %s parameter %q = %q, want %q", check.method, check.path, check.param, got, check.wantType)
				}
			}

			compareGolden(t, test.golden, canonicalJSON(t, result))
		})
	}
}

// ---------------------------------------------------------------------------
// T-0103-2 — missing/duplicate operationId derivation.
// ---------------------------------------------------------------------------

func TestExtractMissingAndDuplicateOperationID(t *testing.T) {
	t.Parallel()

	doc := loadDocument(t, "missing-duplicate-opid.yaml")
	result, err := NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract missing-duplicate-opid.yaml: %v", err)
	}
	if result.Count != 3 {
		t.Fatalf("Count = %d, want 3", result.Count)
	}

	wantByCountKey := map[string]string{
		"POST /orders":              "POST /orders",
		"GET /pets/{petId}":         "GET /pets/{petId}",
		"GET /pets/{petId}/friends": "GET /pets/{petId}/friends",
	}
	seen := make(map[string]struct{})
	for _, op := range result.Operations {
		want, ok := wantByCountKey[op.CountKey]
		if !ok {
			t.Fatalf("unexpected CountKey %q", op.CountKey)
		}
		if op.CountKey != op.Method+" "+op.Path {
			t.Fatalf("CountKey %q != Method + \" \" + Path for %s %s", op.CountKey, op.Method, op.Path)
		}
		if op.OperationID != want {
			t.Fatalf("OperationID for %s = %q, want exact derived %q", op.CountKey, op.OperationID, want)
		}
		if op.OperationID == "getPet" {
			t.Fatalf("duplicate source operationId leaked into OperationID for %s", op.CountKey)
		}
		if _, duplicate := seen[op.OperationID]; duplicate {
			t.Fatalf("derived OperationID %q is not unique", op.OperationID)
		}
		seen[op.OperationID] = struct{}{}
	}
	if len(seen) != 3 {
		t.Fatalf("derived OperationID count = %d, want 3", len(seen))
	}

	var operationIDWarnings []domain.Warning
	for _, warning := range result.Warnings {
		if warning.Code == domain.ReasonMissingOrDerivedOperationID {
			operationIDWarnings = append(operationIDWarnings, warning)
		}
	}
	if len(operationIDWarnings) != 3 {
		t.Fatalf("operationId warnings = %d, want 3: %#v", len(operationIDWarnings), operationIDWarnings)
	}
	wantWarnings := []struct {
		location string
		contains string
	}{
		{location: "/paths/~1orders/post", contains: "missing"},
		{location: "/paths/~1pets~1{petId}/get", contains: `"getPet"`},
		{location: "/paths/~1pets~1{petId}~1friends/get", contains: `"getPet"`},
	}
	for index, want := range wantWarnings {
		got := operationIDWarnings[index]
		if string(got.Location) != want.location {
			t.Fatalf("warning[%d].Location = %q, want %q", index, got.Location, want.location)
		}
		if !strings.Contains(got.Message, want.contains) {
			t.Fatalf("warning[%d].Message = %q, want substring %q", index, got.Message, want.contains)
		}
		if got.Code != domain.ReasonMissingOrDerivedOperationID {
			t.Fatalf("warning[%d].Code = %q, want %q", index, got.Code, domain.ReasonMissingOrDerivedOperationID)
		}
	}

	first := canonicalJSON(t, result)
	second, err := NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("second extract: %v", err)
	}
	if !bytes.Equal(first, canonicalJSON(t, second)) {
		t.Fatal("repeated extraction of duplicate operationIds is not byte-identical")
	}

	compareGolden(t, "operation-extraction.duplicate-opid.golden.json", first)
}

// ---------------------------------------------------------------------------
// T-0103-3 — unsupported markers: cookie, non-JSON body, remote $ref.
// ---------------------------------------------------------------------------

func TestExtractUnsupportedMarkers(t *testing.T) {
	t.Parallel()

	t.Run("cookie parameter and non-JSON body", func(t *testing.T) {
		t.Parallel()

		doc := loadDocument(t, "cookie-and-nonjson-body.yaml")
		result, err := NewExtractor().Extract(context.Background(), doc)
		if err != nil {
			t.Fatalf("extract cookie-and-nonjson-body.yaml: %v", err)
		}
		if result.Count != 3 {
			t.Fatalf("Count = %d, want 3", result.Count)
		}

		sessionOp := findOperation(t, result, "GET", "/sessions/{sessionId}")
		cookieParam, ok := findParameter(sessionOp, "theme", domain.InCookie)
		if !ok {
			t.Fatalf("cookie parameter theme not extracted: %#v", sessionOp.Parameters)
		}
		if !cookieParam.Unsupported {
			t.Fatal("cookie parameter must be marked Unsupported")
		}
		if !containsReason(sessionOp.Unsupported, domain.ReasonCookieParam) {
			t.Fatalf("operation Unsupported = %#v, want CookieParam", sessionOp.Unsupported)
		}
		pathParam, ok := findParameter(sessionOp, "sessionId", domain.InPath)
		if !ok {
			t.Fatalf("path parameter sessionId not extracted")
		}
		if pathParam.Unsupported {
			t.Fatal("path parameter must not be marked Unsupported")
		}

		noteOp := findOperation(t, result, "POST", "/notes")
		if noteOp.RequestBody == nil {
			t.Fatal("text/plain requestBody was dropped")
		}
		if noteOp.RequestBody.MediaType != "text/plain" {
			t.Fatalf("requestBody MediaType = %q, want text/plain", noteOp.RequestBody.MediaType)
		}
		if noteOp.RequestBody.Supported {
			t.Fatal("text/plain requestBody must be Supported=false")
		}
		if !containsReason(noteOp.Unsupported, domain.ReasonNonJSONBody) {
			t.Fatalf("operation Unsupported = %#v, want NonJSONBody", noteOp.Unsupported)
		}

		listOp := findOperation(t, result, "GET", "/sessions")
		if len(listOp.Unsupported) != 0 {
			t.Fatalf("normal GET operation was marked unsupported: %#v", listOp.Unsupported)
		}
	})

	t.Run("remote ref locations only recorded in warnings", func(t *testing.T) {
		t.Parallel()

		doc := loadDocument(t, "remote-ref.yaml")
		wantLocations := []domain.JSONPointer{
			"/components/schemas/ExternalFile/$ref",
			"/components/schemas/ExternalHttp/$ref",
			"/components/schemas/ExternalHttps/$ref",
			"/components/schemas/ExternalProtocolRelative/$ref",
			"/components/schemas/ExternalRelative/$ref",
		}
		doc.RemoteRefLocations = append([]domain.JSONPointer(nil), wantLocations...)

		result, err := NewExtractor().Extract(context.Background(), doc)
		if err != nil {
			t.Fatalf("extract remote-ref.yaml: %v", err)
		}
		if result.Count != 1 {
			t.Fatalf("Count = %d, want 1", result.Count)
		}
		op := findOperation(t, result, "GET", "/pets")
		if containsReason(op.Unsupported, domain.ReasonRemoteRef) {
			t.Fatalf("operation with only local refs was wrongly marked RemoteRef: %#v", op.Unsupported)
		}

		if len(result.Warnings) != len(wantLocations) {
			t.Fatalf("warnings = %d, want %d: %#v", len(result.Warnings), len(wantLocations), result.Warnings)
		}
		for index, warning := range result.Warnings {
			if warning.Code != domain.ReasonRemoteRef {
				t.Fatalf("warning[%d].Code = %q, want RemoteRef", index, warning.Code)
			}
			if warning.Location != wantLocations[index] {
				t.Fatalf("warning[%d].Location = %q, want %q", index, warning.Location, wantLocations[index])
			}
			if warning.Message == "" {
				t.Fatalf("warning[%d] has an empty message", index)
			}
		}
	})

	t.Run("direct remote ref inside operation subtree", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		path := filepath.Join(dir, "direct-remote.yaml")
		content := `openapi: "3.0.3"
info:
  title: Direct Remote
  version: "1.0.0"
paths:
  /remote:
    get:
      operationId: remoteOp
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                $ref: 'https://example.com/schema.json#/X'
`
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write temp fixture: %v", err)
		}
		doc := &domain.SpecDocument{Path: path, Data: nil}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read temp fixture: %v", err)
		}
		var data map[string]any
		if err := yaml.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode temp fixture: %v", err)
		}
		doc.Data = normalizeYAMLNumbers(data).(map[string]any)

		result, err := NewExtractor().Extract(context.Background(), doc)
		if err != nil {
			t.Fatalf("extract direct remote fixture: %v", err)
		}
		op := findOperation(t, result, "GET", "/remote")
		if !containsReason(op.Unsupported, domain.ReasonRemoteRef) {
			t.Fatalf("operation with a direct https $ref is not marked RemoteRef: %#v", op.Unsupported)
		}
	})
}

// ---------------------------------------------------------------------------
// T-0103-4 — repeated extraction is byte-identical.
// ---------------------------------------------------------------------------

func TestExtractDeterministic(t *testing.T) {
	t.Parallel()

	fixtures := []string{
		"petstore.json",
		"springboot-sample.yaml",
		"missing-duplicate-opid.yaml",
	}
	for _, fixture := range fixtures {
		fixture := fixture
		t.Run(fixture, func(t *testing.T) {
			t.Parallel()

			doc := loadDocument(t, fixture)
			extractor := NewExtractor()
			var first []byte
			for attempt := 0; attempt < 5; attempt++ {
				result, err := extractor.Extract(context.Background(), doc)
				if err != nil {
					t.Fatalf("extract attempt %d: %v", attempt, err)
				}
				got := canonicalJSON(t, result)
				if attempt == 0 {
					first = got
					continue
				}
				if !bytes.Equal(first, got) {
					t.Fatalf("serialized result changed on attempt %d for %s", attempt, fixture)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// T-0103-5 — ten fields are always represented, missing values stay zero.
// ---------------------------------------------------------------------------

func TestExtractTenFields(t *testing.T) {
	t.Parallel()

	t.Run("ten-fields fixture", func(t *testing.T) {
		t.Parallel()

		doc := loadDocument(t, "ten-fields.yaml")
		result, err := NewExtractor().Extract(context.Background(), doc)
		if err != nil {
			t.Fatalf("extract ten-fields.yaml: %v", err)
		}
		if result.Count != 2 {
			t.Fatalf("Count = %d, want 2", result.Count)
		}
		for _, op := range result.Operations {
			assertTenFieldKeys(t, op)
		}

		full := findOperation(t, result, "POST", "/widgets")
		if full.Path != "/widgets" || full.Method != "POST" || full.OperationID != "createWidget" {
			t.Fatalf("full operation identity = %#v", full)
		}
		if full.Summary == "" || full.Description == "" {
			t.Fatalf("full operation summary/description were not extracted: %#v", full)
		}
		if len(full.Parameters) != 1 || full.Parameters[0].Name != "traceId" || full.Parameters[0].In != domain.InHeader {
			t.Fatalf("full operation parameters = %#v", full.Parameters)
		}
		if full.RequestBody == nil || !full.RequestBody.Supported || full.RequestBody.SchemaRef != "#/components/schemas/Widget" {
			t.Fatalf("full operation requestBody = %#v", full.RequestBody)
		}
		if len(full.Responses) != 1 || full.Responses[0].Status != "201" || full.Responses[0].SchemaRef != "#/components/schemas/Widget" {
			t.Fatalf("full operation responses = %#v", full.Responses)
		}
		if len(full.Security) != 1 || full.Security[0].Scheme != "ApiKey" {
			t.Fatalf("full operation security = %#v", full.Security)
		}
		if full.Security[0].Scopes == nil || len(full.Security[0].Scopes) != 0 {
			t.Fatalf("empty security scope array = %#v, want empty non-nil slice", full.Security[0].Scopes)
		}
		if !full.Deprecated {
			t.Fatal("full operation deprecated = false, want true")
		}

		minimal := findOperation(t, result, "GET", "/minimal")
		if minimal.OperationID != "GET /minimal" {
			t.Fatalf("minimal OperationID = %q, want derived CountKey", minimal.OperationID)
		}
		if minimal.Summary != "" || minimal.Description != "" {
			t.Fatalf("minimal summary/description fabricated text: %#v", minimal)
		}
		if minimal.Parameters != nil || minimal.RequestBody != nil || minimal.Responses != nil || minimal.Security != nil {
			t.Fatalf("minimal optional fields are not zero values: %#v", minimal)
		}
		if minimal.Deprecated {
			t.Fatal("minimal deprecated = true, want false")
		}

		var minimalWarning *domain.Warning
		for index := range result.Warnings {
			warning := &result.Warnings[index]
			if warning.Location == "/paths/~1minimal/get" {
				minimalWarning = warning
			}
		}
		if minimalWarning == nil {
			t.Fatal("minimal operation has no MissingOrDerivedOperationID warning")
		}
		if minimalWarning.Code != domain.ReasonMissingOrDerivedOperationID {
			t.Fatalf("minimal warning code = %q", minimalWarning.Code)
		}
		if !strings.Contains(minimalWarning.Message, "missing") {
			t.Fatalf("minimal warning message = %q, want missing context", minimalWarning.Message)
		}

		compareGolden(t, "operation-extraction.ten-fields.json", canonicalJSON(t, result))
	})

	t.Run("petstore operations expose all keys", func(t *testing.T) {
		t.Parallel()

		doc := loadDocument(t, "petstore.json")
		result, err := NewExtractor().Extract(context.Background(), doc)
		if err != nil {
			t.Fatalf("extract petstore.json: %v", err)
		}
		for _, op := range result.Operations {
			assertTenFieldKeys(t, op)
		}

		listOp := findOperation(t, result, "GET", "/pets")
		if listOp.Description != "" || listOp.Security != nil || listOp.Deprecated || listOp.RequestBody != nil {
			t.Fatalf("absent optional fields are not zero values: %#v", listOp)
		}
	})
}

// assertTenFieldKeys proves every one of the ten fields plus count_key and
// unsupported is present in the serialized projection, even when zero.
func assertTenFieldKeys(t *testing.T, op domain.Operation) {
	t.Helper()
	raw, err := json.Marshal(projectOperation(op))
	if err != nil {
		t.Fatalf("marshal operation projection: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("unmarshal operation projection: %v", err)
	}
	required := []string{
		"path", "method", "operation_id", "summary", "description",
		"parameters", "request_body", "responses", "security", "deprecated",
		"count_key", "unsupported",
	}
	if len(object) != len(required) {
		t.Fatalf("projection keys = %d, want %d: %s", len(object), len(required), raw)
	}
	for _, key := range required {
		if _, ok := object[key]; !ok {
			t.Fatalf("projection is missing key %q: %s", key, raw)
		}
	}
}

// ---------------------------------------------------------------------------
// Additional contract guards required by the REQ-0103 baseline.
// ---------------------------------------------------------------------------

func TestExtractRejectsNilDocument(t *testing.T) {
	t.Parallel()

	extractor := NewExtractor()
	documents := []*domain.SpecDocument{
		nil,
		{},
		{Data: nil},
	}
	for index, doc := range documents {
		_, err := extractor.Extract(context.Background(), doc)
		var gatewayErr *domain.GatewayError
		if !errors.As(err, &gatewayErr) {
			t.Fatalf("document[%d] error = %v, want *domain.GatewayError", index, err)
		}
		if gatewayErr.Category != domain.CategoryValidation {
			t.Fatalf("document[%d] category = %q, want Validation", index, gatewayErr.Category)
		}
		if gatewayErr.Code != domain.CodeInvalidSpec {
			t.Fatalf("document[%d] code = %q, want INVALID_SPEC", index, gatewayErr.Code)
		}
	}
}

func TestExtractHonorsCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	doc := loadDocument(t, "petstore.json")
	_, err := NewExtractor().Extract(ctx, doc)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestExtractRequestBodyLocalRef(t *testing.T) {
	t.Parallel()

	doc := &domain.SpecDocument{Data: map[string]any{
		"paths": map[string]any{
			"/things": map[string]any{
				"post": map[string]any{
					"operationId": "createThing",
					"requestBody": map[string]any{
						"$ref": "#/components/requestBodies/ThingBody",
					},
					"responses": map[string]any{},
				},
			},
		},
		"components": map[string]any{
			"requestBodies": map[string]any{
				"ThingBody": map[string]any{
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"$ref": "#/components/schemas/Thing",
							},
						},
					},
				},
			},
		},
	}}

	result, err := NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract local requestBody ref: %v", err)
	}
	op := findOperation(t, result, "POST", "/things")
	if op.RequestBody == nil {
		t.Fatal("local requestBody $ref was not resolved")
	}
	if op.RequestBody.MediaType != "application/json" || !op.RequestBody.Supported {
		t.Fatalf("resolved requestBody = %#v", op.RequestBody)
	}
	if op.RequestBody.SchemaRef != "#/components/schemas/Thing" {
		t.Fatalf("resolved requestBody SchemaRef = %q", op.RequestBody.SchemaRef)
	}
}

func TestExtractMissingRequestBodyRefTarget(t *testing.T) {
	t.Parallel()

	doc := &domain.SpecDocument{Data: map[string]any{
		"paths": map[string]any{
			"/things": map[string]any{
				"post": map[string]any{
					"operationId": "createThing",
					"requestBody": map[string]any{
						"$ref": "#/components/requestBodies/Missing",
					},
					"responses": map[string]any{},
				},
			},
		},
	}}

	result, err := NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract missing requestBody ref: %v", err)
	}
	op := findOperation(t, result, "POST", "/things")
	if !containsReason(op.Unsupported, domain.ReasonMissingRefTarget) {
		t.Fatalf("operation Unsupported = %#v, want MissingRefTarget", op.Unsupported)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("warnings = %#v, want one MissingRefTarget", result.Warnings)
	}
	warning := result.Warnings[0]
	if warning.Code != domain.ReasonMissingRefTarget {
		t.Fatalf("warning code = %q", warning.Code)
	}
	if warning.Location != "/paths/~1things/post/requestBody" {
		t.Fatalf("warning location = %q", warning.Location)
	}
}

func TestExtractSecurityFallback(t *testing.T) {
	t.Parallel()

	doc := &domain.SpecDocument{Data: map[string]any{
		"security": []any{
			map[string]any{"RootAuth": []any{"read"}},
		},
		"paths": map[string]any{
			"/inherited": map[string]any{
				"get": map[string]any{
					"operationId": "inherited",
					"responses":   map[string]any{},
				},
			},
			"/overridden": map[string]any{
				"get": map[string]any{
					"operationId": "overridden",
					"security": []any{
						map[string]any{"OpAuth": []any{}},
					},
					"responses": map[string]any{},
				},
			},
			"/empty": map[string]any{
				"get": map[string]any{
					"operationId": "empty",
					"security":    []any{},
					"responses":   map[string]any{},
				},
			},
		},
	}}

	result, err := NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract security fallback: %v", err)
	}

	inherited := findOperation(t, result, "GET", "/inherited")
	if len(inherited.Security) != 1 || inherited.Security[0].Scheme != "RootAuth" {
		t.Fatalf("inherited security = %#v", inherited.Security)
	}
	if len(inherited.Security[0].Scopes) != 1 || inherited.Security[0].Scopes[0] != "read" {
		t.Fatalf("inherited scopes = %#v", inherited.Security[0].Scopes)
	}

	overridden := findOperation(t, result, "GET", "/overridden")
	if len(overridden.Security) != 1 || overridden.Security[0].Scheme != "OpAuth" {
		t.Fatalf("overridden security = %#v", overridden.Security)
	}

	empty := findOperation(t, result, "GET", "/empty")
	if empty.Security != nil {
		t.Fatalf("operation-level empty security must not fall back to root: %#v", empty.Security)
	}
}

func TestExtractParameterMergeAndUnknownLocation(t *testing.T) {
	t.Parallel()

	doc := &domain.SpecDocument{Data: map[string]any{
		"paths": map[string]any{
			"/items/{itemId}": map[string]any{
				"parameters": []any{
					map[string]any{
						"name":     "itemId",
						"in":       "path",
						"required": true,
						"schema":   map[string]any{"type": "string"},
					},
					map[string]any{
						"name":        "shared",
						"in":          "query",
						"required":    false,
						"description": "path-level",
						"schema":      map[string]any{"type": "string"},
					},
					map[string]any{
						"name":   "weird",
						"in":     "formData",
						"schema": map[string]any{"type": "string"},
					},
				},
				"post": map[string]any{
					"operationId": "createItem",
					"parameters": []any{
						map[string]any{
							"name":        "shared",
							"in":          "query",
							"required":    true,
							"description": "operation-level",
							"schema":      map[string]any{"type": "integer"},
						},
					},
					"requestBody": map[string]any{
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/Item"},
							},
						},
					},
					"responses": map[string]any{},
				},
			},
		},
	}}

	result, err := NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract parameter merge: %v", err)
	}
	op := findOperation(t, result, "POST", "/items/{itemId}")
	if len(op.Parameters) != 2 {
		t.Fatalf("parameters = %#v, want path itemId + merged shared only", op.Parameters)
	}

	itemID, ok := findParameter(op, "itemId", domain.InPath)
	if !ok {
		t.Fatal("path-level itemId parameter was dropped")
	}
	if !itemID.Required || itemID.SchemaRef != "/paths/~1items~1{itemId}/parameters/0/schema" {
		t.Fatalf("path-level parameter = %#v", itemID)
	}

	shared, ok := findParameter(op, "shared", domain.InQuery)
	if !ok {
		t.Fatal("merged query parameter shared was dropped")
	}
	if !shared.Required || shared.Description != "operation-level" {
		t.Fatalf("operation-level parameter did not override path-level: %#v", shared)
	}
	if shared.SchemaRef != "/paths/~1items~1{itemId}/post/parameters/0/schema" {
		t.Fatalf("operation-level parameter SchemaRef = %q", shared.SchemaRef)
	}

	if _, ok := findParameter(op, "weird", domain.ParameterIn("formData")); ok {
		t.Fatal("unknown parameter location must be skipped")
	}
	if len(op.Unsupported) != 0 {
		t.Fatalf("unknown parameter location must not add a marker: %#v", op.Unsupported)
	}

	if op.RequestBody == nil || op.RequestBody.MediaType != "application/json" || !op.RequestBody.Supported {
		t.Fatalf("request body = %#v", op.RequestBody)
	}
	if op.RequestBody.SchemaRef != "#/components/schemas/Item" {
		t.Fatalf("request body SchemaRef = %q", op.RequestBody.SchemaRef)
	}
}

func TestSelectMediaType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		content  map[string]any
		want     string
		wantJSON bool
	}{
		{
			name: "exact application json wins",
			content: map[string]any{
				"text/plain":                      map[string]any{},
				"application/json":                map[string]any{},
				"application/vnd.api+json":        map[string]any{},
				"application/json; charset=utf-8": map[string]any{},
			},
			want:     "application/json",
			wantJSON: true,
		},
		{
			name: "json suffix lexicographic",
			content: map[string]any{
				"text/plain":             map[string]any{},
				"application/vnd.z+json": map[string]any{},
				"application/vnd.a+json": map[string]any{},
			},
			want:     "application/vnd.a+json",
			wantJSON: true,
		},
		{
			name: "json with parameters is case insensitive",
			content: map[string]any{
				"Application/JSON; charset=utf-8": map[string]any{},
				"text/plain":                      map[string]any{},
			},
			want:     "Application/JSON; charset=utf-8",
			wantJSON: true,
		},
		{
			name: "non json lexicographic",
			content: map[string]any{
				"text/plain":      map[string]any{},
				"application/xml": map[string]any{},
			},
			want:     "application/xml",
			wantJSON: false,
		},
		{
			name:     "empty content",
			content:  map[string]any{},
			want:     "",
			wantJSON: false,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, gotJSON := selectMediaType(test.content)
			if got != test.want || gotJSON != test.wantJSON {
				t.Fatalf("selectMediaType() = (%q, %v), want (%q, %v)", got, gotJSON, test.want, test.wantJSON)
			}
		})
	}
}
