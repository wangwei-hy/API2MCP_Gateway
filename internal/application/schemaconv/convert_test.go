package schemaconv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/api2mcp/gateway/internal/application/extractor"
	"github.com/api2mcp/gateway/internal/domain"
)

// updateGolden rewrites the checked-in golden files. It is a test flag, never a
// skip: ordinary runs always compare real bytes.
var updateGolden = flag.Bool("update-golden", false, "rewrite golden files under testdata/golden")

// ---------------------------------------------------------------------------
// Stable JSON projection (no omitempty: every key is present).
// ---------------------------------------------------------------------------

type conversionProjection struct {
	Schema      domain.JSONSchemaObject `json:"schema"`
	Bindings    []bindingProjection     `json:"bindings"`
	Unsupported []string                `json:"unsupported"`
}

type bindingProjection struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	BodyPointer string `json:"body_pointer"`
	Required    bool   `json:"required"`
	SourceRef   string `json:"source_ref"`
}

type warningProjection struct {
	Code     string `json:"code"`
	Location string `json:"location"`
	Message  string `json:"message"`
}

type resultProjection struct {
	Conversions map[string]conversionProjection `json:"conversions"`
	Warnings    []warningProjection             `json:"warnings"`
}

func projectConversion(conv domain.InputSchemaConversion) conversionProjection {
	projected := conversionProjection{
		Schema:      conv.JSONSchema,
		Bindings:    make([]bindingProjection, 0, len(conv.Bindings)),
		Unsupported: make([]string, 0, len(conv.Unsupported)),
	}
	for _, binding := range conv.Bindings {
		projected.Bindings = append(projected.Bindings, bindingProjection{
			Name:        binding.Name,
			In:          string(binding.In),
			BodyPointer: binding.BodyPointer,
			Required:    binding.Required,
			SourceRef:   binding.SourceRef,
		})
	}
	for _, reason := range conv.Unsupported {
		projected.Unsupported = append(projected.Unsupported, string(reason))
	}
	return projected
}

func projectResults(conversions map[string]domain.InputSchemaConversion, warnings []domain.Warning) resultProjection {
	projected := resultProjection{
		Conversions: make(map[string]conversionProjection, len(conversions)),
		Warnings:    make([]warningProjection, 0, len(warnings)),
	}
	for key, conv := range conversions {
		projected.Conversions[key] = projectConversion(conv)
	}
	for _, warning := range warnings {
		projected.Warnings = append(projected.Warnings, warningProjection{
			Code:     string(warning.Code),
			Location: string(warning.Location),
			Message:  warning.Message,
		})
	}
	return projected
}

func canonicalConversion(t *testing.T, conv domain.InputSchemaConversion) []byte {
	t.Helper()
	data, err := json.MarshalIndent(projectConversion(conv), "", "  ")
	if err != nil {
		t.Fatalf("marshal conversion projection: %v", err)
	}
	return append(data, '\n')
}

func canonicalResults(t *testing.T, conversions map[string]domain.InputSchemaConversion, warnings []domain.Warning) []byte {
	t.Helper()
	data, err := json.MarshalIndent(projectResults(conversions, warnings), "", "  ")
	if err != nil {
		t.Fatalf("marshal result projection: %v", err)
	}
	return append(data, '\n')
}

// ---------------------------------------------------------------------------
// Fixture loading and conversion helpers. Tests may use encoding/json and
// yaml.v3 but never import internal/adapter/*.
// ---------------------------------------------------------------------------

func fixturePath(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "openapi", name)
}

func goldenPath(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "golden", name)
}

func loadFixtureDocument(t *testing.T, name string) *domain.SpecDocument {
	t.Helper()
	path := fixturePath(name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return documentFromBytes(t, path, name, raw)
}

func documentFromBytes(t *testing.T, path, name string, raw []byte) *domain.SpecDocument {
	t.Helper()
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

func defaultLimits() ConvertLimits {
	return ConvertLimits{MaxDepth: 32, MaxNodes: 10000}
}

func extractOperations(t *testing.T, doc *domain.SpecDocument) []domain.Operation {
	t.Helper()
	result, err := extractor.NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract operations: %v", err)
	}
	return result.Operations
}

func findOperation(t *testing.T, ops []domain.Operation, method, path string) domain.Operation {
	t.Helper()
	for _, op := range ops {
		if op.Method == method && op.Path == path {
			return op
		}
	}
	t.Fatalf("operation %s %s not found", method, path)
	return domain.Operation{}
}

// countingGuard proves the converter never dials or resolves. It is never
// expected to be called.
type countingGuard struct {
	dials    int
	resolves int
}

func (g *countingGuard) Dial(context.Context, string, string) error {
	g.dials++
	return nil
}

func (g *countingGuard) Resolve(context.Context, string) error {
	g.resolves++
	return nil
}

func (g *countingGuard) assertUnused(t *testing.T) {
	t.Helper()
	if g.dials != 0 || g.resolves != 0 {
		t.Fatalf("conversion performed network access: dial=%d resolve=%d", g.dials, g.resolves)
	}
}

func convertDocument(t *testing.T, doc *domain.SpecDocument, defaults, limits ConvertLimits) (map[string]domain.InputSchemaConversion, []domain.Warning, *countingGuard) {
	t.Helper()
	guard := &countingGuard{}
	ops := extractOperations(t, doc)
	conversions, warnings, err := NewConverter(doc, defaults, guard).ConvertWithDiagnostics(context.Background(), ops, limits)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	guard.assertUnused(t)
	return conversions, warnings, guard
}

// ---------------------------------------------------------------------------
// Schema and binding assertion helpers.
// ---------------------------------------------------------------------------

func objectValue(t *testing.T, value any) domain.JSONSchemaObject {
	t.Helper()
	switch node := value.(type) {
	case domain.JSONSchemaObject:
		return node
	case map[string]any:
		return domain.JSONSchemaObject(node)
	default:
		t.Fatalf("value of type %T is not a schema object", value)
		return nil
	}
}

func propertiesOf(t *testing.T, conv domain.InputSchemaConversion) domain.JSONSchemaObject {
	t.Helper()
	return objectValue(t, conv.JSONSchema["properties"])
}

func propertyOf(t *testing.T, properties domain.JSONSchemaObject, name string) domain.JSONSchemaObject {
	t.Helper()
	raw, exists := properties[name]
	if !exists {
		t.Fatalf("property %q not found in %#v", name, properties)
	}
	return objectValue(t, raw)
}

func assertSchemaValue(t *testing.T, schema domain.JSONSchemaObject, key string, want any) {
	t.Helper()
	got, exists := schema[key]
	if !exists {
		t.Fatalf("schema is missing %q: %#v", key, schema)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("schema[%q] = %#v, want %#v", key, got, want)
	}
}

func assertStringList(t *testing.T, value any, want []string) {
	t.Helper()
	var got []string
	switch list := value.(type) {
	case nil:
		got = nil
	case []any:
		got = make([]string, 0, len(list))
		for _, item := range list {
			text, ok := item.(string)
			if !ok {
				t.Fatalf("required list contains non-string %T", item)
			}
			got = append(got, text)
		}
	case []string:
		got = append([]string{}, list...)
	default:
		t.Fatalf("value of type %T is not a string list", value)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("string list = %#v, want %#v", got, want)
	}
}

func bindingByName(t *testing.T, conv domain.InputSchemaConversion, name string) domain.PropertyBinding {
	t.Helper()
	for _, binding := range conv.Bindings {
		if binding.Name == name {
			return binding
		}
	}
	t.Fatalf("binding %q not found in %#v", name, conv.Bindings)
	return domain.PropertyBinding{}
}

func assertBinding(t *testing.T, conv domain.InputSchemaConversion, name string, wantIn domain.ParameterIn, wantRequired bool, wantSourceRef, wantBodyPointer string) {
	t.Helper()
	binding := bindingByName(t, conv, name)
	if binding.In != wantIn {
		t.Fatalf("binding %q In = %q, want %q", name, binding.In, wantIn)
	}
	if binding.Required != wantRequired {
		t.Fatalf("binding %q Required = %v, want %v", name, binding.Required, wantRequired)
	}
	if binding.SourceRef != wantSourceRef {
		t.Fatalf("binding %q SourceRef = %q, want %q", name, binding.SourceRef, wantSourceRef)
	}
	if binding.BodyPointer != wantBodyPointer {
		t.Fatalf("binding %q BodyPointer = %q, want %q", name, binding.BodyPointer, wantBodyPointer)
	}
}

func containsReason(reasons []domain.DiagnosticReason, want domain.DiagnosticReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func warningsWithCode(warnings []domain.Warning, code domain.DiagnosticReason) []domain.Warning {
	out := make([]domain.Warning, 0)
	for _, warning := range warnings {
		if warning.Code == code {
			out = append(out, warning)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// T-0104-1 — every supported structure against the golden schema.
// ---------------------------------------------------------------------------

func TestConvertTypesAllAgainstGolden(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "types-all.yaml")
	conversions, warnings, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})
	conv, ok := conversions["POST /items"]
	if !ok {
		t.Fatalf("missing conversion for POST /items: %#v", conversions)
	}

	compareGolden(t, "tool-input-schema.types-all.json", canonicalConversion(t, conv))

	assertSchemaValue(t, conv.JSONSchema, "type", "object")
	assertSchemaValue(t, conv.JSONSchema, "additionalProperties", false)
	assertStringList(t, conv.JSONSchema["required"], []string{"name", "nested"})

	properties := propertiesOf(t, conv)
	wantNames := []string{
		"X-Trace-Tag", "active", "count", "created_at", "kind",
		"limit", "name", "nested", "ratio", "tags",
	}
	gotNames := make([]string, 0, len(properties))
	for name := range properties {
		gotNames = append(gotNames, name)
	}
	sort.Strings(gotNames)
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("root property names = %#v, want %#v", gotNames, wantNames)
	}

	limit := propertyOf(t, properties, "limit")
	assertSchemaValue(t, limit, "type", "integer")
	assertSchemaValue(t, limit, "minimum", float64(1))
	assertSchemaValue(t, limit, "maximum", float64(100))
	assertSchemaValue(t, limit, "description", "Maximum number of items")

	traceTag := propertyOf(t, properties, "X-Trace-Tag")
	assertSchemaValue(t, traceTag, "type", "string")
	assertSchemaValue(t, traceTag, "description", "Caller trace tag")

	name := propertyOf(t, properties, "name")
	assertSchemaValue(t, name, "type", "string")
	assertSchemaValue(t, name, "description", "Item name")

	count := propertyOf(t, properties, "count")
	assertSchemaValue(t, count, "type", "integer")
	assertSchemaValue(t, count, "minimum", float64(0))
	assertSchemaValue(t, count, "maximum", float64(10))

	ratio := propertyOf(t, properties, "ratio")
	assertSchemaValue(t, ratio, "type", "number")
	assertSchemaValue(t, ratio, "minimum", float64(0.5))
	assertSchemaValue(t, ratio, "maximum", float64(1.5))

	active := propertyOf(t, properties, "active")
	assertSchemaValue(t, active, "type", "boolean")

	tags := propertyOf(t, properties, "tags")
	assertSchemaValue(t, tags, "type", "array")
	tagItems := objectValue(t, tags["items"])
	assertSchemaValue(t, tagItems, "type", "string")

	kind := propertyOf(t, properties, "kind")
	assertSchemaValue(t, kind, "type", "string")
	assertSchemaValue(t, kind, "enum", []any{"alpha", "beta"})

	createdAt := propertyOf(t, properties, "created_at")
	assertSchemaValue(t, createdAt, "type", "string")
	assertSchemaValue(t, createdAt, "format", "date-time")

	nested := propertyOf(t, properties, "nested")
	assertSchemaValue(t, nested, "type", "object")
	assertStringList(t, nested["required"], []string{"id"})
	nestedProperties := objectValue(t, nested["properties"])
	assertSchemaValue(t, propertyOf(t, nestedProperties, "id"), "type", "string")

	if len(conv.Unsupported) != 0 {
		t.Fatalf("Unsupported = %#v, want empty", conv.Unsupported)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v, want empty", warnings)
	}

	if len(conv.Bindings) != len(properties) {
		t.Fatalf("bindings = %d, properties = %d; want one-to-one", len(conv.Bindings), len(properties))
	}

	bodyPrefix := "/paths/~1items/post/requestBody/content/application~1json/schema/properties/"
	assertBinding(t, conv, "limit", domain.InQuery, false, "", "")
	assertBinding(t, conv, "X-Trace-Tag", domain.InHeader, false, "", "")
	assertBinding(t, conv, "name", domain.InBody, true, "", bodyPrefix+"name")
	assertBinding(t, conv, "count", domain.InBody, false, "", bodyPrefix+"count")
	assertBinding(t, conv, "ratio", domain.InBody, false, "", bodyPrefix+"ratio")
	assertBinding(t, conv, "active", domain.InBody, false, "", bodyPrefix+"active")
	assertBinding(t, conv, "tags", domain.InBody, false, "", bodyPrefix+"tags")
	assertBinding(t, conv, "kind", domain.InBody, false, "", bodyPrefix+"kind")
	assertBinding(t, conv, "created_at", domain.InBody, false, "", bodyPrefix+"created_at")
	assertBinding(t, conv, "nested", domain.InBody, true, "", bodyPrefix+"nested")
}

// ---------------------------------------------------------------------------
// T-0104-2 — local $ref resolution equals the inline schema.
// ---------------------------------------------------------------------------

func TestConvertLocalRefEqualsInline(t *testing.T) {
	t.Parallel()

	refDoc := loadFixtureDocument(t, "local-ref.yaml")
	inlineDoc := loadFixtureDocument(t, "local-ref-inline.yaml")
	refConversions, refWarnings, _ := convertDocument(t, refDoc, defaultLimits(), ConvertLimits{})
	inlineConversions, inlineWarnings, _ := convertDocument(t, inlineDoc, defaultLimits(), ConvertLimits{})

	refConv := refConversions["POST /items"]
	inlineConv := inlineConversions["POST /items"]

	if !reflect.DeepEqual(refConv.JSONSchema, inlineConv.JSONSchema) {
		t.Fatalf("local $ref schema differs from inline schema\nref:    %#v\ninline: %#v", refConv.JSONSchema, inlineConv.JSONSchema)
	}
	if len(refWarnings) != 0 || len(inlineWarnings) != 0 {
		t.Fatalf("unexpected warnings: ref=%#v inline=%#v", refWarnings, inlineWarnings)
	}
	if len(refConv.Bindings) != 2 || len(inlineConv.Bindings) != 2 {
		t.Fatalf("bindings = %d/%d, want 2/2", len(refConv.Bindings), len(inlineConv.Bindings))
	}

	refProperties := propertiesOf(t, refConv)
	inlineProperties := propertiesOf(t, inlineConv)
	if !reflect.DeepEqual(refProperties, inlineProperties) {
		t.Fatalf("local $ref properties differ from inline properties")
	}

	// BodyPointer is necessarily location-specific: only the logical binding
	// fields (name/in/required) must be identical across the two documents.
	for _, name := range []string{"name", "qty"} {
		refBinding := bindingByName(t, refConv, name)
		inlineBinding := bindingByName(t, inlineConv, name)
		if refBinding.Name != inlineBinding.Name || refBinding.In != inlineBinding.In || refBinding.Required != inlineBinding.Required {
			t.Fatalf("binding %q differs between local $ref and inline: ref=%#v inline=%#v", name, refBinding, inlineBinding)
		}
		if refBinding.BodyPointer == "" || inlineBinding.BodyPointer == "" {
			t.Fatalf("binding %q BodyPointer must be non-empty: ref=%q inline=%q", name, refBinding.BodyPointer, inlineBinding.BodyPointer)
		}
		if refBinding.SourceRef != "#/components/schemas/CreateItem" {
			t.Fatalf("local $ref binding %q SourceRef = %q, want #/components/schemas/CreateItem", name, refBinding.SourceRef)
		}
		if inlineBinding.SourceRef != "" {
			t.Fatalf("inline binding %q SourceRef = %q, want empty", name, inlineBinding.SourceRef)
		}
	}

	if got, want := bindingByName(t, refConv, "name").BodyPointer, "/components/schemas/CreateItem/properties/name"; got != want {
		t.Fatalf("local $ref BodyPointer = %q, want %q", got, want)
	}
	if got, want := bindingByName(t, inlineConv, "name").BodyPointer, "/paths/~1items/post/requestBody/content/application~1json/schema/properties/name"; got != want {
		t.Fatalf("inline BodyPointer = %q, want %q", got, want)
	}
	if !hasPrefix(bindingByName(t, refConv, "qty").BodyPointer, "/components/schemas/CreateItem/properties/") {
		t.Fatalf("local $ref qty BodyPointer = %q, want the CreateItem target", bindingByName(t, refConv, "qty").BodyPointer)
	}

	// Required name comes from the referenced object.
	assertStringList(t, refConv.JSONSchema["required"], []string{"name"})
	assertStringList(t, inlineConv.JSONSchema["required"], []string{"name"})
}

func hasPrefix(value, prefix string) bool {
	return strings.HasPrefix(value, prefix)
}

// ---------------------------------------------------------------------------
// T-0104-3 — remote $ref, circular/missing refs, depth and node limits.
// ---------------------------------------------------------------------------

func TestConvertRemoteRefSkipsBodyWithoutNetwork(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "remote-body.yaml")
	content := []byte(`openapi: "3.0.3"
info:
  title: Remote Body Sample
  version: "1.0.0"
paths:
  /remote:
    post:
      operationId: createRemote
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: 'https://example.com/schemas/item.json#/Item'
      responses:
        '201':
          description: Created
`)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write remote fixture: %v", err)
	}

	doc := documentFromBytes(t, path, "remote-body.yaml", content)
	guard := &countingGuard{}
	ops := extractOperations(t, doc)
	conversions, warnings, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(context.Background(), ops, ConvertLimits{})
	if err != nil {
		t.Fatalf("convert remote body: %v", err)
	}
	guard.assertUnused(t)

	conv, ok := conversions["POST /remote"]
	if !ok {
		t.Fatalf("missing conversion for POST /remote")
	}
	if !containsReason(conv.Unsupported, domain.ReasonRemoteRef) {
		t.Fatalf("Unsupported = %#v, want RemoteRef", conv.Unsupported)
	}
	if properties := propertiesOf(t, conv); len(properties) != 0 {
		t.Fatalf("body properties = %#v, want none (remote $ref skipped)", properties)
	}
	if len(conv.Bindings) != 0 {
		t.Fatalf("bindings = %#v, want none", conv.Bindings)
	}
	remoteWarnings := warningsWithCode(warnings, domain.ReasonRemoteRef)
	if len(remoteWarnings) == 0 {
		t.Fatalf("warnings = %#v, want a RemoteRef warning", warnings)
	}
	for _, warning := range remoteWarnings {
		if strings.Contains(warning.Message, "https://") {
			t.Fatalf("warning message echoes the remote URL: %q", warning.Message)
		}
	}
}

func TestConvertCircularAndMissingRefs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		fixture  string
		contains string
	}{
		{name: "circular", fixture: "circular-ref.yaml", contains: "circular"},
		{name: "missing target", fixture: "missing-ref-target.yaml", contains: "does not exist"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			doc := loadFixtureDocument(t, test.fixture)
			guard := &countingGuard{}
			ops := extractOperations(t, doc)
			_, _, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(context.Background(), ops, ConvertLimits{})
			if err == nil {
				t.Fatalf("convert %s: expected INVALID_SPEC, got nil", test.fixture)
			}
			if !domain.HasCode(err, domain.CodeInvalidSpec) {
				t.Fatalf("convert %s: error = %v, want INVALID_SPEC", test.fixture, err)
			}
			if !strings.Contains(err.Error(), test.contains) {
				t.Fatalf("convert %s: error = %q, want substring %q", test.fixture, err.Error(), test.contains)
			}
			guard.assertUnused(t)
		})
	}
}

func TestConvertDepthAndNodeLimits(t *testing.T) {
	t.Parallel()

	const levels = 40
	doc := &domain.SpecDocument{Path: "deep-body.yaml", Data: deepBodyDocument(levels)}
	ops := extractOperations(t, doc)
	if len(ops) != 1 {
		t.Fatalf("extracted %d operations, want 1", len(ops))
	}

	t.Run("depth limit", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		_, _, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(
			context.Background(), ops, ConvertLimits{MaxDepth: 8, MaxNodes: 100000})
		if !domain.HasCode(err, domain.CodeInvalidSpec) {
			t.Fatalf("depth limit error = %v, want INVALID_SPEC", err)
		}
		if !strings.Contains(err.Error(), "nesting depth") {
			t.Fatalf("depth limit error = %q, want a nesting-depth message", err.Error())
		}
		guard.assertUnused(t)
	})

	t.Run("node limit", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		_, _, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(
			context.Background(), ops, ConvertLimits{MaxDepth: 100000, MaxNodes: 5})
		if !domain.HasCode(err, domain.CodeInvalidSpec) {
			t.Fatalf("node limit error = %v, want INVALID_SPEC", err)
		}
		if !strings.Contains(err.Error(), "node count") {
			t.Fatalf("node limit error = %q, want a node-count message", err.Error())
		}
		guard.assertUnused(t)
	})

	t.Run("generous limits succeed", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		conversions, _, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(
			context.Background(), ops, ConvertLimits{MaxDepth: 1000, MaxNodes: 100000})
		if err != nil {
			t.Fatalf("deep document with generous limits: %v", err)
		}
		if len(conversions) != 1 {
			t.Fatalf("conversions = %d, want 1", len(conversions))
		}
		guard.assertUnused(t)
	})
}

func TestConvertDeepNestedFixtureHasNoOperations(t *testing.T) {
	t.Parallel()

	// deep-nested.yaml has an empty paths object. It proves that an empty
	// operation list converts cleanly; it does not exercise conversion depth
	// (the depth cases above construct an operation programmatically).
	doc := loadFixtureDocument(t, "deep-nested.yaml")
	guard := &countingGuard{}
	ops := extractOperations(t, doc)
	if len(ops) != 0 {
		t.Fatalf("deep-nested.yaml operations = %d, want 0", len(ops))
	}
	conversions, warnings, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(context.Background(), ops, ConvertLimits{})
	if err != nil {
		t.Fatalf("convert deep-nested.yaml: %v", err)
	}
	if len(conversions) != 0 {
		t.Fatalf("conversions = %#v, want empty", conversions)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v, want empty", warnings)
	}
	guard.assertUnused(t)
}

// deepBodyDocument builds a document with a request body nested `levels` deep.
func deepBodyDocument(levels int) map[string]any {
	current := any(map[string]any{"type": "string"})
	for i := levels; i >= 1; i-- {
		current = map[string]any{
			"type": "object",
			"properties": map[string]any{
				fmt.Sprintf("level%02d", i): current,
			},
		}
	}
	bodySchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"root": current,
		},
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   "Deep Body Sample",
			"version": "1.0.0",
		},
		"paths": map[string]any{
			"/deep": map[string]any{
				"post": map[string]any{
					"operationId": "createDeep",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{"schema": bodySchema},
						},
					},
					"responses": map[string]any{
						"201": map[string]any{"description": "Created"},
					},
				},
			},
		},
	}
}

// ---------------------------------------------------------------------------
// T-0104-4 — allOf/oneOf/anyOf are marked and omitted, never silently
// downgraded.
// ---------------------------------------------------------------------------

func TestConvertCompositionKeywords(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "allof-oneof-anyof.yaml")
	conversions, warnings, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})
	conv := conversions["POST /composed"]

	if !containsReason(conv.Unsupported, domain.ReasonCompositionKeyword) {
		t.Fatalf("Unsupported = %#v, want CompositionKeyword", conv.Unsupported)
	}

	properties := propertiesOf(t, conv)
	if _, exists := properties["normal"]; !exists {
		t.Fatalf("normal property was dropped: %#v", properties)
	}
	for _, name := range []string{"all", "one", "any"} {
		if _, exists := properties[name]; exists {
			t.Fatalf("composition property %q was not omitted", name)
		}
		for _, binding := range conv.Bindings {
			if binding.Name == name {
				t.Fatalf("composition property %q still has a binding", name)
			}
		}
	}

	compositionWarnings := warningsWithCode(warnings, domain.ReasonCompositionKeyword)
	if len(compositionWarnings) != 3 {
		t.Fatalf("CompositionKeyword warnings = %d, want 3: %#v", len(compositionWarnings), compositionWarnings)
	}
	gotLocations := make([]string, 0, len(compositionWarnings))
	for _, warning := range compositionWarnings {
		gotLocations = append(gotLocations, string(warning.Location))
	}
	sort.Strings(gotLocations)
	wantLocations := []string{
		"/paths/~1composed/post/requestBody/content/application~1json/schema/properties/all",
		"/paths/~1composed/post/requestBody/content/application~1json/schema/properties/any",
		"/paths/~1composed/post/requestBody/content/application~1json/schema/properties/one",
	}
	if !reflect.DeepEqual(gotLocations, wantLocations) {
		t.Fatalf("composition warning locations = %#v, want %#v", gotLocations, wantLocations)
	}
}

// ---------------------------------------------------------------------------
// T-0104-5 (conversion part only) — byte-for-byte determinism.
// ---------------------------------------------------------------------------

func TestConvertDeterministic(t *testing.T) {
	t.Parallel()

	for _, fixture := range []string{"types-all.yaml", "distinct-bindings.yaml", "same-name-params.yaml"} {
		fixture := fixture
		t.Run(fixture, func(t *testing.T) {
			t.Parallel()

			doc := loadFixtureDocument(t, fixture)
			ops := extractOperations(t, doc)
			before := append([]domain.Operation(nil), ops...)

			var baseline []byte
			for run := 0; run < 5; run++ {
				guard := &countingGuard{}
				conversions, warnings, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(context.Background(), ops, ConvertLimits{})
				if err != nil {
					t.Fatalf("run %d: convert: %v", run, err)
				}
				guard.assertUnused(t)
				serialized := canonicalResults(t, conversions, warnings)
				if run == 0 {
					baseline = serialized
					continue
				}
				if !bytes.Equal(serialized, baseline) {
					t.Fatalf("run %d is not byte-identical to run 0\n--- run 0 ---\n%s\n--- run %d ---\n%s", run, baseline, run, serialized)
				}
			}

			if !reflect.DeepEqual(ops, before) {
				t.Fatal("conversion modified the input operations slice")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// T-0104-6a (conversion part only) — duplicate names are marked, warned and
// removed, never renamed or silently overwritten.
// ---------------------------------------------------------------------------

func TestConvertDuplicatePropertyNames(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "same-name-params.yaml")
	conversions, warnings, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})
	conv := conversions["GET /pets/{id}"]

	if !containsReason(conv.Unsupported, domain.ReasonDuplicatePropertyName) {
		t.Fatalf("Unsupported = %#v, want DuplicatePropertyName", conv.Unsupported)
	}
	// token is also in the AR-01 sensitive set; the conversion reports both
	// independent rules rather than letting one hide the other.
	if !containsReason(conv.Unsupported, domain.ReasonSensitiveParameterName) {
		t.Fatalf("Unsupported = %#v, want SensitiveParameterName for token", conv.Unsupported)
	}

	properties := propertiesOf(t, conv)
	if len(properties) != 0 {
		t.Fatalf("properties = %#v, want none (all four names removed)", properties)
	}
	if len(conv.Bindings) != 0 {
		t.Fatalf("bindings = %#v, want none", conv.Bindings)
	}
	for name := range properties {
		if name != "id" && name != "token" {
			t.Fatalf("unexpected renamed property %q", name)
		}
	}

	operationPointer := "/paths/~1pets~1{id}/get"
	var idWarning, tokenWarning *domain.Warning
	for i := range warnings {
		warning := &warnings[i]
		if warning.Code != domain.ReasonDuplicatePropertyName {
			continue
		}
		if string(warning.Location) != operationPointer {
			t.Fatalf("duplicate warning Location = %q, want %q", warning.Location, operationPointer)
		}
		switch {
		case strings.Contains(warning.Message, `"id"`):
			idWarning = warning
		case strings.Contains(warning.Message, `"token"`):
			tokenWarning = warning
		}
	}
	if idWarning == nil || !strings.Contains(idWarning.Message, "path") || !strings.Contains(idWarning.Message, "query") {
		t.Fatalf("id duplicate warning missing/incomplete: %#v", idWarning)
	}
	if tokenWarning == nil || !strings.Contains(tokenWarning.Message, "header") || !strings.Contains(tokenWarning.Message, "body") {
		t.Fatalf("token duplicate warning missing/incomplete: %#v", tokenWarning)
	}

	// The clean operation still converts normally.
	okConv := conversions["GET /ok"]
	okProperties := propertiesOf(t, okConv)
	if _, exists := okProperties["q"]; !exists {
		t.Fatalf("clean operation lost its property: %#v", okProperties)
	}
	if len(okConv.Unsupported) != 0 {
		t.Fatalf("clean operation Unsupported = %#v, want empty", okConv.Unsupported)
	}
}

// ---------------------------------------------------------------------------
// T-0104-6b (conversion part only) — four distinct locations map correctly.
// ---------------------------------------------------------------------------

func TestConvertDistinctBindings(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "distinct-bindings.yaml")
	conversions, warnings, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})
	conv := conversions["POST /items/{id}"]

	if len(conv.Unsupported) != 0 {
		t.Fatalf("Unsupported = %#v, want empty (X-Trace-Tag is not sensitive)", conv.Unsupported)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v, want empty", warnings)
	}

	properties := propertiesOf(t, conv)
	if len(properties) != 4 {
		t.Fatalf("properties = %#v, want 4", properties)
	}
	if len(conv.Bindings) != 4 {
		t.Fatalf("bindings = %d, want 4", len(conv.Bindings))
	}
	gotNames := make([]string, 0, len(conv.Bindings))
	for _, binding := range conv.Bindings {
		gotNames = append(gotNames, binding.Name)
	}
	wantNames := []string{"X-Trace-Tag", "id", "payload", "q"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("binding names = %#v, want sorted %#v", gotNames, wantNames)
	}

	bodyPointer := "/paths/~1items~1{id}/post/requestBody/content/application~1json/schema/properties/payload"
	assertBinding(t, conv, "X-Trace-Tag", domain.InHeader, false, "", "")
	assertBinding(t, conv, "id", domain.InPath, true, "", "")
	assertBinding(t, conv, "payload", domain.InBody, true, "", bodyPointer)
	assertBinding(t, conv, "q", domain.InQuery, false, "", "")

	for _, name := range wantNames {
		if _, exists := properties[name]; !exists {
			t.Fatalf("property %q missing from schema", name)
		}
	}
}

// ---------------------------------------------------------------------------
// T-0104-7 (conversion part only) — format is recorded, not validated.
// ---------------------------------------------------------------------------

func TestConvertBadFormatRecorded(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "bad-format.yaml")
	conversions, _, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})
	conv := conversions["GET /birthdays"]
	birthday := propertyOf(t, propertiesOf(t, conv), "birthday")
	assertSchemaValue(t, birthday, "type", "string")
	assertSchemaValue(t, birthday, "format", "date-time")
	binding := bindingByName(t, conv, "birthday")
	if binding.In != domain.InQuery || binding.BodyPointer != "" {
		t.Fatalf("birthday binding = %#v, want query without body pointer", binding)
	}
}

// ---------------------------------------------------------------------------
// Input validation and limit fallback.
// ---------------------------------------------------------------------------

func TestConvertRejectsMissingDocument(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		doc  *domain.SpecDocument
	}{
		{name: "nil document", doc: nil},
		{name: "nil data", doc: &domain.SpecDocument{Path: "empty.yaml"}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			guard := &countingGuard{}
			_, err := NewConverter(test.doc, defaultLimits(), guard).Convert(context.Background(), nil, ConvertLimits{})
			if !domain.HasCode(err, domain.CodeInvalidSpec) {
				t.Fatalf("error = %v, want INVALID_SPEC", err)
			}
			guard.assertUnused(t)
		})
	}
}

func TestConvertCancelledContext(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "types-all.yaml")
	ops := extractOperations(t, doc)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewConverter(doc, defaultLimits(), nil).Convert(ctx, ops, ConvertLimits{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestConvertEmptyOperations(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "types-all.yaml")
	guard := &countingGuard{}
	conversions, warnings, err := NewConverter(doc, defaultLimits(), guard).ConvertWithDiagnostics(context.Background(), nil, ConvertLimits{})
	if err != nil {
		t.Fatalf("convert empty operations: %v", err)
	}
	if conversions == nil || len(conversions) != 0 {
		t.Fatalf("conversions = %#v, want an empty map", conversions)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %#v, want empty", warnings)
	}
	guard.assertUnused(t)
}

func TestConvertLimitFallback(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "types-all.yaml")
	ops := extractOperations(t, doc)

	t.Run("invalid request uses defaults", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		conversions, err := NewConverter(doc, defaultLimits(), guard).Convert(context.Background(), ops, ConvertLimits{})
		if err != nil {
			t.Fatalf("convert with defaults: %v", err)
		}
		if len(conversions) == 0 {
			t.Fatal("no conversions produced")
		}
		guard.assertUnused(t)
	})

	t.Run("partially valid request falls back to defaults", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		_, err := NewConverter(doc, defaultLimits(), guard).Convert(context.Background(), ops, ConvertLimits{MaxDepth: 1, MaxNodes: 0})
		if err != nil {
			t.Fatalf("partially valid limits should fall back to defaults: %v", err)
		}
		guard.assertUnused(t)
	})

	t.Run("valid request wins over defaults", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		_, err := NewConverter(doc, defaultLimits(), guard).Convert(context.Background(), ops, ConvertLimits{MaxDepth: 64, MaxNodes: 1})
		if !domain.HasCode(err, domain.CodeInvalidSpec) {
			t.Fatalf("error = %v, want INVALID_SPEC from the requested node limit", err)
		}
		guard.assertUnused(t)
	})

	t.Run("both invalid is internal", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		_, err := NewConverter(doc, ConvertLimits{}, guard).Convert(context.Background(), ops, ConvertLimits{})
		if !domain.HasCode(err, domain.CodeInternal) {
			t.Fatalf("error = %v, want INTERNAL", err)
		}
		guard.assertUnused(t)
	})
}

// ---------------------------------------------------------------------------
// Skipping rules: cookie parameters and non-JSON request bodies.
// ---------------------------------------------------------------------------

func TestConvertSkipsCookieAndNonJSONBody(t *testing.T) {
	t.Parallel()

	doc := loadFixtureDocument(t, "cookie-and-nonjson-body.yaml")
	conversions, _, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})

	sessionConv := conversions["GET /sessions/{sessionId}"]
	sessionProperties := propertiesOf(t, sessionConv)
	if _, exists := sessionProperties["theme"]; exists {
		t.Fatalf("cookie parameter theme leaked into the tool schema: %#v", sessionProperties)
	}
	if _, exists := sessionProperties["sessionId"]; !exists {
		t.Fatalf("path parameter sessionId is missing: %#v", sessionProperties)
	}
	if !containsReason(sessionConv.Unsupported, domain.ReasonCookieParam) {
		t.Fatalf("Unsupported = %#v, want the upstream CookieParam marker preserved", sessionConv.Unsupported)
	}

	noteConv := conversions["POST /notes"]
	if properties := propertiesOf(t, noteConv); len(properties) != 0 {
		t.Fatalf("non-JSON body produced properties: %#v", properties)
	}
	if !containsReason(noteConv.Unsupported, domain.ReasonNonJSONBody) {
		t.Fatalf("Unsupported = %#v, want the upstream NonJSONBody marker preserved", noteConv.Unsupported)
	}
}

// ---------------------------------------------------------------------------
// Explicit INVALID_SPEC cases.
// ---------------------------------------------------------------------------

func TestConvertRejectsUnsupportedSchemaStructures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		docData   map[string]any
		operation domain.Operation
		contains  string
	}{
		{
			name:    "parameter without schema",
			docData: map[string]any{},
			operation: domain.Operation{
				Path: "/x", Method: "GET", CountKey: "GET /x",
				Parameters: []domain.Parameter{{Name: "q", In: domain.InQuery}},
			},
			contains: "parameter-level $ref",
		},
		{
			name: "body schema is not an object",
			docData: map[string]any{
				"components": map[string]any{
					"schemas": map[string]any{
						"Body": map[string]any{"type": "string"},
					},
				},
			},
			operation: domain.Operation{
				Path: "/x", Method: "POST", CountKey: "POST /x",
				RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Body", Supported: true},
			},
			contains: "not an object",
		},
		{
			name: "tuple items",
			docData: map[string]any{
				"components": map[string]any{
					"schemas": map[string]any{
						"Body": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"values": map[string]any{
									"type":  "array",
									"items": []any{map[string]any{"type": "string"}},
								},
							},
						},
					},
				},
			},
			operation: domain.Operation{
				Path: "/x", Method: "POST", CountKey: "POST /x",
				RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Body", Supported: true},
			},
			contains: "tuple-style",
		},
		{
			name: "unknown type",
			docData: map[string]any{
				"components": map[string]any{
					"schemas": map[string]any{
						"Body": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"weird": map[string]any{"type": "null"},
							},
						},
					},
				},
			},
			operation: domain.Operation{
				Path: "/x", Method: "POST", CountKey: "POST /x",
				RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Body", Supported: true},
			},
			contains: "unsupported type",
		},
		{
			name: "type is an array",
			docData: map[string]any{
				"components": map[string]any{
					"schemas": map[string]any{
						"Body": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"multi": map[string]any{"type": []any{"string", "null"}},
							},
						},
					},
				},
			},
			operation: domain.Operation{
				Path: "/x", Method: "POST", CountKey: "POST /x",
				RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Body", Supported: true},
			},
			contains: "\"type\" must be a string",
		},
		{
			name:    "empty body schema reference",
			docData: map[string]any{},
			operation: domain.Operation{
				Path: "/x", Method: "POST", CountKey: "POST /x",
				RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "", Supported: true},
			},
			contains: "schema reference is empty",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			doc := &domain.SpecDocument{Path: "memory.yaml", Data: test.docData}
			guard := &countingGuard{}
			_, err := NewConverter(doc, defaultLimits(), guard).Convert(context.Background(), []domain.Operation{test.operation}, ConvertLimits{})
			if !domain.HasCode(err, domain.CodeInvalidSpec) {
				t.Fatalf("error = %v, want INVALID_SPEC", err)
			}
			if !strings.Contains(err.Error(), test.contains) {
				t.Fatalf("error = %q, want substring %q", err.Error(), test.contains)
			}
			guard.assertUnused(t)
		})
	}
}

// ---------------------------------------------------------------------------
// Keyword boundary and unsupported-reason merging.
// ---------------------------------------------------------------------------

func TestConvertDropsUnsupportedKeywords(t *testing.T) {
	t.Parallel()

	docData := map[string]any{
		"components": map[string]any{
			"schemas": map[string]any{
				"Body": map[string]any{
					"type":                 "object",
					"additionalProperties": true,
					"properties": map[string]any{
						"name": map[string]any{
							"type":      "string",
							"minLength": float64(1),
							"maxLength": float64(5),
							"pattern":   "^[a-z]+$",
							"default":   "x",
							"nullable":  true,
							"example":   "abc",
							"readOnly":  true,
							"x-custom":  float64(1),
						},
					},
				},
			},
		},
	}
	doc := &domain.SpecDocument{Path: "memory.yaml", Data: docData}
	op := domain.Operation{
		Path: "/x", Method: "POST", CountKey: "POST /x",
		RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Body", Supported: true},
	}
	conversions, _, err := NewConverter(doc, defaultLimits(), nil).ConvertWithDiagnostics(context.Background(), []domain.Operation{op}, ConvertLimits{})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	name := propertyOf(t, propertiesOf(t, conversions["POST /x"]), "name")
	want := domain.JSONSchemaObject{"type": "string"}
	if !reflect.DeepEqual(name, want) {
		t.Fatalf("property schema = %#v, want only the supported keyword set %#v", name, want)
	}
}

func TestConvertMergesOperationUnsupported(t *testing.T) {
	t.Parallel()

	doc := &domain.SpecDocument{Path: "memory.yaml", Data: map[string]any{}}
	op := domain.Operation{
		Path: "/x", Method: "GET", CountKey: "GET /x",
		Unsupported: []domain.DiagnosticReason{
			domain.ReasonRemoteRef,
			domain.ReasonCookieParam,
			domain.ReasonRemoteRef,
		},
	}
	conversions, err := NewConverter(doc, defaultLimits(), nil).Convert(context.Background(), []domain.Operation{op}, ConvertLimits{})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	conv := conversions["GET /x"]
	want := []domain.DiagnosticReason{domain.ReasonCookieParam, domain.ReasonRemoteRef}
	if !reflect.DeepEqual(conv.Unsupported, want) {
		t.Fatalf("Unsupported = %#v, want de-duplicated %#v", conv.Unsupported, want)
	}
}

func TestConvertBadFormatDoesNotValidateValues(t *testing.T) {
	t.Parallel()

	// The converter only records format. No value validation is attempted
	// here; this assertion documents the v0.1 boundary (T-0104-7 keeps the
	// strong-validation assertion in T-0105).
	doc := loadFixtureDocument(t, "bad-format.yaml")
	conversions, _, _ := convertDocument(t, doc, defaultLimits(), ConvertLimits{})
	birthday := propertyOf(t, propertiesOf(t, conversions["GET /birthdays"]), "birthday")
	if _, exists := birthday["pattern"]; exists {
		t.Fatalf("unexpected validation keyword: %#v", birthday)
	}
}
