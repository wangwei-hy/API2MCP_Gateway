package toolcall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/api2mcp/gateway/internal/adapter/openapi"
	"github.com/api2mcp/gateway/internal/application/importpipeline"
	"github.com/api2mcp/gateway/internal/application/schemaconv"
	"github.com/api2mcp/gateway/internal/domain"
)

const catalogFixtureDir = "../../../testdata/openapi"

func catalogFixturePath(name string) string {
	return filepath.Join(catalogFixtureDir, name)
}

func catalogImportLimits() openapi.ImportLimits {
	return openapi.ImportLimits{MaxBytes: 10 << 20, MaxDepth: 32, MaxNodes: 10000}
}

func catalogConvertLimits() schemaconv.ConvertLimits {
	return schemaconv.ConvertLimits{MaxDepth: 32, MaxNodes: 10000}
}

// runFixture drives the real import -> extract -> convert chain (only test
// code imports internal/adapter/openapi) and returns the pipeline's
// operations and conversions.
func runFixture(t *testing.T, path string) ([]domain.Operation, map[string]domain.InputSchemaConversion) {
	t.Helper()

	adapter := openapi.NewAdapter(catalogImportLimits(), nil)
	importSpec := func(ctx context.Context, p string) (*domain.SpecDocument, error) {
		return adapter.Import(ctx, p, catalogImportLimits())
	}
	pipeline := importpipeline.New(importSpec, nil)

	outcome, err := pipeline.Run(context.Background(), importpipeline.Config{
		SpecFilePath:  path,
		ConvertLimits: catalogConvertLimits(),
	})
	if err != nil {
		t.Fatalf("pipeline Run(%s): %v", path, err)
	}
	return outcome.Operations, outcome.Conversions
}

func containsReason(reasons []domain.DiagnosticReason, want domain.DiagnosticReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func requireCatalogInternal(t *testing.T, catalog *Catalog, err error) {
	t.Helper()
	if catalog != nil {
		t.Fatalf("invariant violation returned a non-nil catalog: %+v", catalog)
	}
	if err == nil {
		t.Fatal("expected an Internal/INTERNAL error, got nil")
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("expected *domain.GatewayError, got %T: %v", err, err)
	}
	if gatewayErr.Category != domain.CategoryInternal || gatewayErr.Code != domain.CodeInternal {
		t.Fatalf("category/code = %q/%q, want %q/%q",
			gatewayErr.Category, gatewayErr.Code, domain.CategoryInternal, domain.CodeInternal)
	}
	if gatewayErr.Message == "" {
		t.Fatal("internal error message must not be empty")
	}
}

// TestBuildCatalogFiltersSameNameParams is the T-0105-2 filtering half:
// GET /pets/{id} carries DuplicatePropertyName + SensitiveParameterName and
// must not enter the catalog, while GET /ok stays available.
func TestBuildCatalogFiltersSameNameParams(t *testing.T) {
	t.Parallel()

	ops, conversions := runFixture(t, catalogFixturePath("same-name-params.yaml"))

	filtered := conversions["GET /pets/{id}"]
	if !containsReason(filtered.Unsupported, domain.ReasonDuplicatePropertyName) {
		t.Fatalf("GET /pets/{id} Unsupported = %#v, want DuplicatePropertyName", filtered.Unsupported)
	}
	if !containsReason(filtered.Unsupported, domain.ReasonSensitiveParameterName) {
		t.Fatalf("GET /pets/{id} Unsupported = %#v, want SensitiveParameterName", filtered.Unsupported)
	}

	catalog, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog: %v", err)
	}
	if catalog.Len() != 1 {
		t.Fatalf("Len = %d, want 1 (only GET /ok); tools = %#v", catalog.Len(), catalog.List())
	}
	if _, ok := catalog.Lookup("getOk"); !ok {
		t.Fatal("clean GET /ok tool is missing from the catalog")
	}
	if _, ok := catalog.Lookup("getPetMixed"); ok {
		t.Fatal("operation with DuplicatePropertyName/SensitiveParameterName must be filtered")
	}
	for _, tool := range catalog.List() {
		if tool.OperationKey == "GET /pets/{id}" {
			t.Fatalf("filtered operation leaked into the catalog: %#v", tool)
		}
	}
}

// TestBuildCatalogKeepsDistinctBindings checks the four-location fixture
// (T-0104-6b): exactly one tool with four bindings.
func TestBuildCatalogKeepsDistinctBindings(t *testing.T) {
	t.Parallel()

	ops, conversions := runFixture(t, catalogFixturePath("distinct-bindings.yaml"))
	catalog, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog: %v", err)
	}
	if catalog.Len() != 1 {
		t.Fatalf("Len = %d, want 1; tools = %#v", catalog.Len(), catalog.List())
	}

	tool, ok := catalog.Lookup("updateItem")
	if !ok {
		t.Fatal("updateItem is missing from the catalog")
	}
	if tool.OperationKey != "POST /items/{id}" {
		t.Fatalf("OperationKey = %q, want POST /items/{id}", tool.OperationKey)
	}
	if len(tool.Bindings) != 4 {
		t.Fatalf("len(Bindings) = %d, want 4: %#v", len(tool.Bindings), tool.Bindings)
	}

	byName := make(map[string]domain.PropertyBinding, len(tool.Bindings))
	for _, binding := range tool.Bindings {
		byName[binding.Name] = binding
	}
	cases := []struct {
		name       string
		in         domain.ParameterIn
		required   bool
		bodySource bool
	}{
		{name: "id", in: domain.InPath, required: true},
		{name: "q", in: domain.InQuery},
		{name: "X-Trace-Tag", in: domain.InHeader},
		{name: "payload", in: domain.InBody, required: true, bodySource: true},
	}
	for _, tc := range cases {
		binding, exists := byName[tc.name]
		if !exists {
			t.Fatalf("binding %q is missing: %#v", tc.name, tool.Bindings)
		}
		if binding.In != tc.in {
			t.Fatalf("binding %q In = %q, want %q", tc.name, binding.In, tc.in)
		}
		if binding.Required != tc.required {
			t.Fatalf("binding %q Required = %v, want %v", tc.name, binding.Required, tc.required)
		}
		if tc.bodySource && binding.BodyPointer == "" {
			t.Fatalf("body binding %q has an empty BodyPointer", tc.name)
		}
		if !tc.bodySource && binding.BodyPointer != "" {
			t.Fatalf("non-body binding %q has a BodyPointer %q", tc.name, binding.BodyPointer)
		}
	}

	properties, ok := tool.InputSchema["properties"].(domain.JSONSchemaObject)
	if !ok || len(properties) != 4 {
		t.Fatalf("InputSchema.properties = %#v, want 4 entries", tool.InputSchema["properties"])
	}
}

// TestBuildCatalogFiltersCookieAndNonJSONBody covers the two marked
// operations of cookie-and-nonjson-body.yaml. The fixture also contains one
// clean operation (GET /sessions), so the full catalog keeps exactly that one;
// building only from the two marked operations yields an empty catalog.
func TestBuildCatalogFiltersCookieAndNonJSONBody(t *testing.T) {
	t.Parallel()

	ops, conversions := runFixture(t, catalogFixturePath("cookie-and-nonjson-body.yaml"))
	if len(ops) != 3 {
		t.Fatalf("len(ops) = %d, want 3", len(ops))
	}
	if !containsReason(conversions["GET /sessions/{sessionId}"].Unsupported, domain.ReasonCookieParam) {
		t.Fatalf("GET /sessions/{sessionId} Unsupported = %#v, want CookieParam", conversions["GET /sessions/{sessionId}"].Unsupported)
	}
	if !containsReason(conversions["POST /notes"].Unsupported, domain.ReasonNonJSONBody) {
		t.Fatalf("POST /notes Unsupported = %#v, want NonJSONBody", conversions["POST /notes"].Unsupported)
	}

	catalog, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog: %v", err)
	}
	if catalog.Len() != 1 {
		t.Fatalf("Len = %d, want 1 (only the clean GET /sessions); tools = %#v", catalog.Len(), catalog.List())
	}
	if _, ok := catalog.Lookup("listSessions"); !ok {
		t.Fatal("clean listSessions tool is missing from the catalog")
	}
	if _, ok := catalog.Lookup("getSession"); ok {
		t.Fatal("cookie-parameter operation must be filtered")
	}
	if _, ok := catalog.Lookup("uploadNote"); ok {
		t.Fatal("non-JSON-body operation must be filtered")
	}

	// The explicit T-0105-2 assertion: both marked operations together produce
	// an empty catalog.
	marked := make([]domain.Operation, 0, 2)
	for _, op := range ops {
		if len(conversions[op.CountKey].Unsupported) > 0 {
			marked = append(marked, op)
		}
	}
	if len(marked) != 2 {
		t.Fatalf("len(marked) = %d, want 2", len(marked))
	}
	markedCatalog, err := BuildCatalog(marked, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog(marked): %v", err)
	}
	if markedCatalog.Len() != 0 {
		t.Fatalf("marked-only catalog Len = %d, want 0: %#v", markedCatalog.Len(), markedCatalog.List())
	}
}

// TestBuildCatalogFiltersRemoteRefOnlyOperation uses a temporary document: an
// operation whose only marker is RemoteRef must not be exposed.
func TestBuildCatalogFiltersRemoteRefOnlyOperation(t *testing.T) {
	t.Parallel()

	const document = `openapi: "3.0.3"
info:
  title: Remote Only Operation
  version: "1.0.0"
paths:
  /local:
    get:
      operationId: getLocal
      responses:
        '200':
          description: OK
  /remote:
    post:
      operationId: postRemote
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: 'https://example.com/schemas/item.yaml#/Item'
      responses:
        '200':
          description: OK
`
	path := filepath.Join(t.TempDir(), "remote-only-operation.yaml")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("write temp document: %v", err)
	}

	ops, conversions := runFixture(t, path)
	remote := conversions["POST /remote"]
	if !containsReason(remote.Unsupported, domain.ReasonRemoteRef) {
		t.Fatalf("POST /remote Unsupported = %#v, want RemoteRef", remote.Unsupported)
	}
	if len(remote.Unsupported) != 1 {
		t.Fatalf("POST /remote Unsupported = %#v, want only RemoteRef", remote.Unsupported)
	}

	catalog, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog: %v", err)
	}
	if catalog.Len() != 1 {
		t.Fatalf("Len = %d, want 1; tools = %#v", catalog.Len(), catalog.List())
	}
	if _, ok := catalog.Lookup("getLocal"); !ok {
		t.Fatal("clean getLocal tool is missing")
	}
	if _, ok := catalog.Lookup("postRemote"); ok {
		t.Fatal("remote-ref-only operation must be filtered")
	}
}

func emptyConversion() domain.InputSchemaConversion {
	return domain.InputSchemaConversion{
		JSONSchema: domain.JSONSchemaObject{"type": "object", "properties": domain.JSONSchemaObject{}},
	}
}

// TestBuildCatalogRejectsDuplicateNames proves duplicate exposed names are an
// internal invariant violation, never a silent overwrite.
func TestBuildCatalogRejectsDuplicateNames(t *testing.T) {
	t.Parallel()

	ops := []domain.Operation{
		{Path: "/a", Method: "GET", OperationID: "duplicate", CountKey: "GET /a"},
		{Path: "/b", Method: "GET", OperationID: "duplicate", CountKey: "GET /b"},
	}
	conversions := map[string]domain.InputSchemaConversion{
		"GET /a": emptyConversion(),
		"GET /b": emptyConversion(),
	}
	catalog, err := BuildCatalog(ops, conversions)
	requireCatalogInternal(t, catalog, err)
}

// TestBuildCatalogRejectsMissingConversion proves a missing conversion entry
// is an internal invariant violation, not a silent skip.
func TestBuildCatalogRejectsMissingConversion(t *testing.T) {
	t.Parallel()

	ops := []domain.Operation{
		{Path: "/a", Method: "GET", OperationID: "getA", CountKey: "GET /a"},
	}
	catalog, err := BuildCatalog(ops, map[string]domain.InputSchemaConversion{})
	requireCatalogInternal(t, catalog, err)
}

// TestBuildCatalogRejectsEmptyName proves a malformed extraction result
// (empty operation id) is rejected instead of exposing a nameless tool.
func TestBuildCatalogRejectsEmptyName(t *testing.T) {
	t.Parallel()

	ops := []domain.Operation{
		{Path: "/a", Method: "GET", OperationID: "", CountKey: "GET /a"},
	}
	conversions := map[string]domain.InputSchemaConversion{"GET /a": emptyConversion()}
	catalog, err := BuildCatalog(ops, conversions)
	requireCatalogInternal(t, catalog, err)
}

// TestBuildCatalogListCopyAndOrder covers sorted output, copy semantics and
// Lookup hit/miss.
func TestBuildCatalogListCopyAndOrder(t *testing.T) {
	t.Parallel()

	ops := []domain.Operation{
		{Path: "/z", Method: "GET", OperationID: "zeta", CountKey: "GET /z"},
		{Path: "/a", Method: "GET", OperationID: "alpha", CountKey: "GET /a"},
	}
	conversions := map[string]domain.InputSchemaConversion{
		"GET /z": emptyConversion(),
		"GET /a": emptyConversion(),
	}

	catalog, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog: %v", err)
	}
	if catalog.Len() != 2 {
		t.Fatalf("Len = %d, want 2", catalog.Len())
	}

	list := catalog.List()
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Fatalf("List() = %#v, want [alpha zeta]", list)
	}

	// Mutating the returned slice must not affect later reads.
	list[0] = domain.ToolView{Name: "tampered"}
	list = append(list, domain.ToolView{Name: "appended"})
	again := catalog.List()
	if len(again) != 2 || again[0].Name != "alpha" || again[1].Name != "zeta" {
		t.Fatalf("catalog changed after mutating List() result: %#v", again)
	}
	if catalog.Len() != 2 {
		t.Fatalf("Len changed after mutating List() result: %d", catalog.Len())
	}

	tool, ok := catalog.Lookup("alpha")
	if !ok || tool.Name != "alpha" || tool.OperationKey != "GET /a" {
		t.Fatalf("Lookup(alpha) = %#v, %v", tool, ok)
	}
	if tool, ok := catalog.Lookup("missing"); ok || !reflect.DeepEqual(tool, domain.ToolView{}) {
		t.Fatalf("Lookup(missing) = %#v, %v; want zero, false", tool, ok)
	}
}

// TestBuildCatalogEmptyAndDescriptionFallback covers an empty input and the
// Summary -> Description fallback rule.
func TestBuildCatalogEmptyAndDescriptionFallback(t *testing.T) {
	t.Parallel()

	catalog, err := BuildCatalog(nil, nil)
	if err != nil {
		t.Fatalf("BuildCatalog(nil): %v", err)
	}
	if catalog.Len() != 0 || len(catalog.List()) != 0 {
		t.Fatalf("empty input produced tools: %#v", catalog.List())
	}
	if _, ok := catalog.Lookup("anything"); ok {
		t.Fatal("Lookup on an empty catalog must miss")
	}

	var nilCatalog *Catalog
	if nilCatalog.Len() != 0 || len(nilCatalog.List()) != 0 {
		t.Fatal("nil catalog must behave as empty")
	}
	if _, ok := nilCatalog.Lookup("anything"); ok {
		t.Fatal("Lookup on a nil catalog must miss")
	}

	ops := []domain.Operation{
		{Path: "/a", Method: "GET", OperationID: "fallback", CountKey: "GET /a", Summary: "", Description: "from description"},
		{Path: "/b", Method: "GET", OperationID: "primary", CountKey: "GET /b", Summary: "from summary", Description: "ignored"},
	}
	conversions := map[string]domain.InputSchemaConversion{
		"GET /a": emptyConversion(),
		"GET /b": emptyConversion(),
	}
	described, err := BuildCatalog(ops, conversions)
	if err != nil {
		t.Fatalf("BuildCatalog(described): %v", err)
	}
	if tool, _ := described.Lookup("fallback"); tool.Description != "from description" {
		t.Fatalf("fallback Description = %q, want %q", tool.Description, "from description")
	}
	if tool, _ := described.Lookup("primary"); tool.Description != "from summary" {
		t.Fatalf("primary Description = %q, want %q", tool.Description, "from summary")
	}
}

// TestToolViewHasNoStateOrVersion pins the immutable, stateless ToolView shape
// (ADR-0004): exactly five fields and no state/version field.
func TestToolViewHasNoStateOrVersion(t *testing.T) {
	t.Parallel()

	want := []string{"Name", "Description", "InputSchema", "Bindings", "OperationKey"}
	typ := reflect.TypeOf(domain.ToolView{})
	if typ.NumField() != len(want) {
		t.Fatalf("ToolView has %d fields, want %d: %v", typ.NumField(), len(want), typ)
	}
	for index, name := range want {
		if typ.Field(index).Name != name {
			t.Fatalf("ToolView field %d = %q, want %q", index, typ.Field(index).Name, name)
		}
	}
}
