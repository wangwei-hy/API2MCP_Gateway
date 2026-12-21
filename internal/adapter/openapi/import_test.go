package openapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

// relativeTestdataDir points from internal/adapter/openapi to the repository
// testdata directory; it keeps the tests independent of the process cwd.
const relativeTestdataDir = "../../../testdata/openapi"

func fixturePath(name string) string {
	return filepath.Join(relativeTestdataDir, name)
}

func defaultTestLimits() ImportLimits {
	return ImportLimits{MaxBytes: 10 << 20, MaxDepth: 32, MaxNodes: 10000}
}

// importNoPanic calls Import while turning any panic into a test failure, as
// required by NFR-0102-2 / T-0102-1.
func importNoPanic(t *testing.T, adapter *Adapter, path string, limits ImportLimits) (*domain.SpecDocument, error) {
	t.Helper()
	var (
		doc *domain.SpecDocument
		err error
	)
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("Import(%q) panicked: %v", path, recovered)
			}
		}()
		doc, err = adapter.Import(context.Background(), path, limits)
	}()
	return doc, err
}

// requireValidationCode asserts a *domain.GatewayError with the given outward
// code and category Validation, and returns it for message assertions.
func requireValidationCode(t *testing.T, err error, wantCode string) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", wantCode)
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("expected *domain.GatewayError, got %T: %v", err, err)
	}
	if gatewayErr.Category != domain.CategoryValidation {
		t.Fatalf("category = %q, want %q", gatewayErr.Category, domain.CategoryValidation)
	}
	if gatewayErr.Code != wantCode {
		t.Fatalf("code = %q, want %q (message: %s)", gatewayErr.Code, wantCode, gatewayErr.Message)
	}
	if gatewayErr.Message == "" {
		t.Fatal("error message must not be empty")
	}
	return gatewayErr
}

func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp file %q: %v", path, err)
	}
	return path
}

// TestImportTableDriven is T-0102-1: the checked-in valid and invalid fixtures
// are parsed and mapped to stable error codes.
func TestImportTableDriven(t *testing.T) {
	t.Parallel()

	adapter := NewAdapter(defaultTestLimits(), nil)
	cases := []struct {
		name    string
		file    string
		wantErr string
		wantFmt domain.SpecFormat
	}{
		{name: "petstore_json", file: "petstore.json", wantFmt: domain.FormatJSON},
		{name: "petstore_yaml", file: "petstore.yaml", wantFmt: domain.FormatYAML},
		{name: "springboot_yaml", file: "springboot-sample.yaml", wantFmt: domain.FormatYAML},
		{name: "invalid_syntax", file: "invalid-syntax.yaml", wantErr: domain.CodeInvalidSpec},
		{name: "invalid_version", file: "invalid-version-2.0.yaml", wantErr: domain.CodeUnsupportedVersion},
		{name: "missing_info", file: "missing-info.yaml", wantErr: domain.CodeInvalidSpec},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := fixturePath(tc.file)
			doc, err := importNoPanic(t, adapter, path, defaultTestLimits())
			if tc.wantErr != "" {
				requireValidationCode(t, err, tc.wantErr)
				if doc != nil {
					t.Fatalf("failed import returned a non-nil document: %+v", doc)
				}
				return
			}

			if err != nil {
				t.Fatalf("expected success for %s, got %v", tc.file, err)
			}
			if doc == nil {
				t.Fatal("successful import returned a nil document")
			}
			if doc.Format != tc.wantFmt {
				t.Fatalf("format = %q, want %q", doc.Format, tc.wantFmt)
			}
			if doc.Path != path {
				t.Fatalf("path = %q, want %q", doc.Path, path)
			}
			if doc.OpenAPIVersion == "" || doc.Title == "" || doc.Version == "" {
				t.Fatalf("incomplete document metadata: %+v", doc)
			}
		})
	}

	t.Run("invalid_syntax_reports_position", func(t *testing.T) {
		t.Parallel()
		_, err := importNoPanic(t, adapter, fixturePath("invalid-syntax.yaml"), defaultTestLimits())
		gatewayErr := requireValidationCode(t, err, domain.CodeInvalidSpec)
		if !strings.Contains(gatewayErr.Message, "line") {
			t.Fatalf("syntax error message should carry a line position, got %q", gatewayErr.Message)
		}
	})
}

// TestImportTempFiles is the t.TempDir half of T-0102-1 plus a few contract
// edge cases that are easier to express inline than as fixtures.
func TestImportTempFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	adapter := NewAdapter(defaultTestLimits(), nil)

	t.Run("valid_3_1_json", func(t *testing.T) {
		t.Parallel()
		path := writeTempFile(t, dir, "valid-3.1.json",
			`{"openapi":"3.1.0","info":{"title":"Three One","version":"2.0.0"},"paths":{}}`)
		doc, err := importNoPanic(t, adapter, path, defaultTestLimits())
		if err != nil {
			t.Fatalf("expected 3.1 document to import, got %v", err)
		}
		if doc.OpenAPIVersion != "3.1.0" {
			t.Fatalf("OpenAPIVersion = %q, want 3.1.0", doc.OpenAPIVersion)
		}
		if doc.Format != domain.FormatJSON {
			t.Fatalf("Format = %q, want json", doc.Format)
		}
	})

	t.Run("invalid_json", func(t *testing.T) {
		t.Parallel()
		path := writeTempFile(t, dir, "invalid.json",
			"{\n  \"openapi\": \"3.0.3\",\n")
		_, err := importNoPanic(t, adapter, path, defaultTestLimits())
		gatewayErr := requireValidationCode(t, err, domain.CodeInvalidSpec)
		if !strings.Contains(gatewayErr.Message, "line") {
			t.Fatalf("JSON error message should carry a line position, got %q", gatewayErr.Message)
		}
	})

	t.Run("top_level_not_object", func(t *testing.T) {
		t.Parallel()
		path := writeTempFile(t, dir, "array.json", `[]`)
		_, err := importNoPanic(t, adapter, path, defaultTestLimits())
		requireValidationCode(t, err, domain.CodeInvalidSpec)
	})

	t.Run("empty_file", func(t *testing.T) {
		t.Parallel()
		path := writeTempFile(t, dir, "empty.yaml", "")
		_, err := importNoPanic(t, adapter, path, defaultTestLimits())
		gatewayErr := requireValidationCode(t, err, domain.CodeInvalidSpec)
		if !strings.Contains(gatewayErr.Message, "empty") {
			t.Fatalf("empty file message = %q, want it to mention emptiness", gatewayErr.Message)
		}
	})

	t.Run("missing_file", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(dir, "does-not-exist.yaml")
		_, err := importNoPanic(t, adapter, path, defaultTestLimits())
		gatewayErr := requireValidationCode(t, err, domain.CodeInvalidSpec)
		if !strings.Contains(gatewayErr.Message, path) {
			t.Fatalf("missing file message = %q, want it to include the path", gatewayErr.Message)
		}
	})

	t.Run("non_string_mapping_key", func(t *testing.T) {
		t.Parallel()
		path := writeTempFile(t, dir, "non-string-key.yaml",
			"openapi: \"3.0.3\"\ninfo:\n  title: t\n  version: \"1\"\npaths: {}\ncomponents:\n  schemas:\n    X:\n      1: value\n")
		_, err := importNoPanic(t, adapter, path, defaultTestLimits())
		requireValidationCode(t, err, domain.CodeInvalidSpec)
	})
}

// TestImportStructuralValidation exercises every base-field validation branch
// and asserts the stable INVALID_SPEC / UNSUPPORTED_VERSION split.
func TestImportStructuralValidation(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	adapter := NewAdapter(defaultTestLimits(), nil)
	cases := []struct {
		name     string
		document string
		wantCode string
	}{
		{
			name:     "missing_openapi",
			document: `{"info":{"title":"t","version":"1"},"paths":{}}`,
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name:     "openapi_not_string",
			document: `{"openapi":3.0,"info":{"title":"t","version":"1"},"paths":{}}`,
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name:     "unsupported_minor_version",
			document: `{"openapi":"3.2.0","info":{"title":"t","version":"1"},"paths":{}}`,
			wantCode: domain.CodeUnsupportedVersion,
		},
		{
			name:     "info_not_object",
			document: `{"openapi":"3.0.3","info":"nope","paths":{}}`,
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name:     "empty_title",
			document: `{"openapi":"3.0.3","info":{"title":"","version":"1"},"paths":{}}`,
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name:     "missing_document_version",
			document: `{"openapi":"3.0.3","info":{"title":"t"},"paths":{}}`,
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name:     "paths_not_object",
			document: `{"openapi":"3.0.3","info":{"title":"t","version":"1"},"paths":[]}`,
			wantCode: domain.CodeInvalidSpec,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeTempFile(t, dir, tc.name+".json", tc.document)
			_, err := importNoPanic(t, adapter, path, defaultTestLimits())
			requireValidationCode(t, err, tc.wantCode)
		})
	}
}

// TestImportNormalizesYAMLNumbers verifies YAML integers and floats are
// normalized to float64 so Data uses exactly the JSON value set.
func TestImportNormalizesYAMLNumbers(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	adapter := NewAdapter(defaultTestLimits(), nil)
	path := writeTempFile(t, dir, "numbers.yaml", `openapi: "3.0.3"
info:
  title: Numbers
  version: "1"
paths: {}
x-values:
  integer: 42
  big: 1234567890123
  float: 1.5
  boolean: true
  nothing: null
  list: [1, 2.5]
`)

	doc, err := importNoPanic(t, adapter, path, defaultTestLimits())
	if err != nil {
		t.Fatalf("import numbers.yaml: %v", err)
	}

	values, ok := doc.Data["x-values"].(map[string]any)
	if !ok {
		t.Fatalf("x-values = %T, want map[string]any", doc.Data["x-values"])
	}
	if got, ok := values["integer"].(float64); !ok || got != 42 {
		t.Errorf("integer = %#v, want float64(42)", values["integer"])
	}
	if got, ok := values["big"].(float64); !ok || got != 1234567890123 {
		t.Errorf("big = %#v, want float64(1234567890123)", values["big"])
	}
	if got, ok := values["float"].(float64); !ok || got != 1.5 {
		t.Errorf("float = %#v, want float64(1.5)", values["float"])
	}
	if got, ok := values["boolean"].(bool); !ok || !got {
		t.Errorf("boolean = %#v, want true", values["boolean"])
	}
	if values["nothing"] != nil {
		t.Errorf("nothing = %#v, want nil", values["nothing"])
	}
	list, ok := values["list"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("list = %#v, want 2-element []any", values["list"])
	}
	if got, ok := list[0].(float64); !ok || got != 1 {
		t.Errorf("list[0] = %#v, want float64(1)", list[0])
	}
	if got, ok := list[1].(float64); !ok || got != 2.5 {
		t.Errorf("list[1] = %#v, want float64(2.5)", list[1])
	}
}

// TestImportRejectsUnsupportedYAMLValues locks the explicit rejection of YAML
// values outside the normalized JSON set (for example an implicit timestamp),
// instead of silently inventing a conversion.
func TestImportRejectsUnsupportedYAMLValues(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	adapter := NewAdapter(defaultTestLimits(), nil)
	path := writeTempFile(t, dir, "timestamp.yaml", `openapi: "3.0.3"
info:
  title: Timestamp
  version: "1"
paths: {}
x-when: 2026-12-07T10:00:00Z
`)

	_, err := importNoPanic(t, adapter, path, defaultTestLimits())
	requireValidationCode(t, err, domain.CodeInvalidSpec)
}

// TestImportDetectsFormatByContent covers the unknown-extension fallback
// (JSON sniffed before YAML).
func TestImportDetectsFormatByContent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	adapter := NewAdapter(defaultTestLimits(), nil)

	jsonPath := writeTempFile(t, dir, "spec-no-extension",
		`{"openapi":"3.0.3","info":{"title":"Sniffed JSON","version":"1"},"paths":{}}`)
	jsonDoc, err := importNoPanic(t, adapter, jsonPath, defaultTestLimits())
	if err != nil {
		t.Fatalf("expected JSON content to import, got %v", err)
	}
	if jsonDoc.Format != domain.FormatJSON {
		t.Fatalf("Format = %q, want json", jsonDoc.Format)
	}

	yamlPath := writeTempFile(t, dir, "spec-no-extension-yaml",
		"openapi: \"3.0.3\"\ninfo:\n  title: Sniffed YAML\n  version: \"1\"\npaths: {}\n")
	yamlDoc, err := importNoPanic(t, adapter, yamlPath, defaultTestLimits())
	if err != nil {
		t.Fatalf("expected YAML content to import, got %v", err)
	}
	if yamlDoc.Format != domain.FormatYAML {
		t.Fatalf("Format = %q, want yaml", yamlDoc.Format)
	}
}

// TestImportLimitsResolution covers constructor-default fallback and the
// defensive internal error when neither limit set is valid.
func TestImportLimitsResolution(t *testing.T) {
	t.Parallel()

	t.Run("falls_back_to_constructor_defaults", func(t *testing.T) {
		t.Parallel()
		adapter := NewAdapter(defaultTestLimits(), nil)
		doc, err := importNoPanic(t, adapter, fixturePath("petstore.json"), ImportLimits{})
		if err != nil {
			t.Fatalf("expected constructor defaults to be used, got %v", err)
		}
		if doc == nil {
			t.Fatal("expected a document")
		}
	})

	t.Run("rejects_when_both_sets_invalid", func(t *testing.T) {
		t.Parallel()
		adapter := NewAdapter(ImportLimits{}, nil)
		_, err := importNoPanic(t, adapter, fixturePath("petstore.json"), ImportLimits{MaxBytes: 0, MaxDepth: -1, MaxNodes: 0})
		if err == nil {
			t.Fatal("expected an error for invalid limits")
		}
		var gatewayErr *domain.GatewayError
		if !errors.As(err, &gatewayErr) {
			t.Fatalf("expected *domain.GatewayError, got %T", err)
		}
		if gatewayErr.Category != domain.CategoryInternal || gatewayErr.Code != domain.CodeInternal {
			t.Fatalf("category/code = %q/%q, want Internal/INTERNAL", gatewayErr.Category, gatewayErr.Code)
		}
	})
}

// TestImportHonorsContextCancellation proves a cancelled context is returned
// as ctx.Err() rather than being converted into a GatewayError.
func TestImportHonorsContextCancellation(t *testing.T) {
	t.Parallel()

	adapter := NewAdapter(defaultTestLimits(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	doc, err := adapter.Import(ctx, fixturePath("petstore.json"), defaultTestLimits())
	if doc != nil {
		t.Fatalf("cancelled import returned a document: %+v", doc)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

// rawSpecGuard records any attempt the importer makes to dial or resolve DNS.
type rawSpecGuard struct {
	dials    int
	resolves int
}

func (g *rawSpecGuard) Dial(context.Context, string, string) error {
	g.dials++
	return errors.New("unexpected dial from importer")
}

func (g *rawSpecGuard) Resolve(context.Context, string) error {
	g.resolves++
	return errors.New("unexpected DNS resolution from importer")
}

// TestImportRawSpecExactLocalBytesAndZeroNetwork covers the CR-V02-0002 carrier
// contract: RawSpec is the exact local file content (same bytes as SHA256 and
// SizeBytes), is obtained with zero network activity, and does not enter the
// non-sensitive SpecSummary.
func TestImportRawSpecExactLocalBytesAndZeroNetwork(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	content := "# raw bytes must be preserved exactly\r\nopenapi: \"3.0.3\"\r\ninfo:\r\n  title: Raw Spec\r\n  version: \"1\"\r\npaths: {}\r\n"
	path := writeTempFile(t, dir, "raw-spec.yaml", content)

	guard := &rawSpecGuard{}
	adapter := NewAdapter(defaultTestLimits(), guard)
	doc, err := importNoPanic(t, adapter, path, defaultTestLimits())
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if !bytes.Equal(doc.RawSpec, []byte(content)) {
		t.Fatalf("RawSpec = %q, want exact file bytes %q", doc.RawSpec, content)
	}
	if doc.SizeBytes != int64(len(content)) {
		t.Fatalf("SizeBytes = %d, want %d", doc.SizeBytes, len(content))
	}
	sum := sha256.Sum256([]byte(content))
	if doc.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("SHA256 = %q, want sha256 of raw bytes %x", doc.SHA256, sum)
	}
	if guard.dials != 0 || guard.resolves != 0 {
		t.Fatalf("import performed network activity: dial=%d resolve=%d", guard.dials, guard.resolves)
	}

	summary := NewSpecSummary(doc)
	requireSummaryHasNoBody(t, summary)
	if summary.SHA256 != doc.SHA256 || summary.SizeBytes != doc.SizeBytes {
		t.Fatalf("summary = %+v does not mirror doc metadata", summary)
	}
}

// TestImportSummary is T-0102-3: real fixtures import, metadata is correct,
// SHA-256 matches independently computed constants, and the summary carries no
// document body.
func TestImportSummary(t *testing.T) {
	t.Parallel()

	const (
		petstoreJSONSHA = "5fd94491dba5a1f7cfbe67f100be4b8bea9e44c3da44d8e31a47bf07b5249051"
		petstoreYAMLSHA = "9d6ff0cc33ada57fd70c111ee1f69086b2a8c144cec756ea98150507f7e4c6e0"
		springbootSHA   = "3e71c5a2f175385ed0be2dd317bb346096f2ed120ed0b073d2d8ef9a037e1bee"
	)

	cases := []struct {
		name    string
		file    string
		title   string
		version string
		format  domain.SpecFormat
		sha256  string
	}{
		{
			name: "petstore_json", file: "petstore.json", title: "Petstore", version: "1.0.0",
			format: domain.FormatJSON, sha256: petstoreJSONSHA,
		},
		{
			name: "petstore_yaml", file: "petstore.yaml", title: "Petstore", version: "1.0.0",
			format: domain.FormatYAML, sha256: petstoreYAMLSHA,
		},
		{
			name: "springboot_yaml", file: "springboot-sample.yaml", title: "Spring Boot Sample API", version: "1.0.0",
			format: domain.FormatYAML, sha256: springbootSHA,
		},
	}

	adapter := NewAdapter(defaultTestLimits(), nil)
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := fixturePath(tc.file)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}

			doc, err := importNoPanic(t, adapter, path, defaultTestLimits())
			if err != nil {
				t.Fatalf("import failed: %v", err)
			}

			if doc.Path != path {
				t.Errorf("Path = %q, want %q", doc.Path, path)
			}
			if doc.Title != tc.title {
				t.Errorf("Title = %q, want %q", doc.Title, tc.title)
			}
			if doc.Version != tc.version {
				t.Errorf("Version = %q, want %q", doc.Version, tc.version)
			}
			if doc.OpenAPIVersion != "3.0.3" {
				t.Errorf("OpenAPIVersion = %q, want 3.0.3", doc.OpenAPIVersion)
			}
			if doc.Format != tc.format {
				t.Errorf("Format = %q, want %q", doc.Format, tc.format)
			}
			if doc.SizeBytes != int64(len(raw)) {
				t.Errorf("SizeBytes = %d, want %d", doc.SizeBytes, len(raw))
			}
			if doc.SHA256 != tc.sha256 {
				t.Errorf("SHA256 = %q, want %q", doc.SHA256, tc.sha256)
			}
			if len(doc.RawSpec) != len(raw) {
				t.Fatalf("RawSpec length = %d, want %d", len(doc.RawSpec), len(raw))
			}
			if !bytes.Equal(doc.RawSpec, raw) {
				t.Fatal("RawSpec must equal the exact local file bytes")
			}
			if got := sha256.Sum256(doc.RawSpec); hex.EncodeToString(got[:]) != doc.SHA256 {
				t.Errorf("SHA256(RawSpec) = %x, want doc.SHA256 %q", got, doc.SHA256)
			}
			if strings.HasPrefix(strings.ToLower(string(doc.RawSpec)), "http://") ||
				strings.HasPrefix(strings.ToLower(string(doc.RawSpec)), "https://") {
				t.Fatal("RawSpec must hold local file bytes, never a URL")
			}

			summary := NewSpecSummary(doc)
			if summary.FilePath != doc.Path || summary.SHA256 != doc.SHA256 ||
				summary.Title != doc.Title || summary.Version != doc.Version ||
				summary.Format != string(doc.Format) || summary.OpenAPIVersion != doc.OpenAPIVersion ||
				summary.SizeBytes != doc.SizeBytes {
				t.Fatalf("summary fields do not mirror the document: %+v", summary)
			}
			if summary.OperationCount != 0 {
				t.Fatalf("OperationCount = %d, want 0 (authoritative count belongs to REQ-0103)", summary.OperationCount)
			}
			requireSummaryHasNoBody(t, summary)
		})
	}

	if got := NewSpecSummary(nil); got != (domain.SpecSummary{}) {
		t.Fatalf("NewSpecSummary(nil) = %+v, want zero value", got)
	}
}

// requireSummaryHasNoBody asserts the summary struct is metadata-only: it has
// exactly the contractual fields and no document payload field.
func requireSummaryHasNoBody(t *testing.T, summary domain.SpecSummary) {
	t.Helper()

	wantFields := map[string]bool{
		"FilePath": true, "SHA256": true, "Title": true, "Version": true,
		"Format": true, "OpenAPIVersion": true, "SizeBytes": true, "OperationCount": true,
	}
	typ := reflect.TypeOf(summary)
	if typ.NumField() != len(wantFields) {
		t.Fatalf("SpecSummary has %d fields, want %d", typ.NumField(), len(wantFields))
	}
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if !wantFields[name] {
			t.Fatalf("unexpected SpecSummary field %q", name)
		}
		if name == "Data" || name == "Body" || name == "Content" {
			t.Fatalf("SpecSummary must not carry a document body field %q", name)
		}
	}
}

// TestImportBoundaries is T-0102-4: oversize, deep and wide documents are
// rejected with bounded resources and no panic.
func TestImportBoundaries(t *testing.T) {
	t.Parallel()

	adapter := NewAdapter(defaultTestLimits(), nil)

	t.Run("oversize_file", func(t *testing.T) {
		t.Parallel()
		limits := defaultTestLimits()
		limits.MaxBytes = 1024

		doc, err := importNoPanic(t, adapter, fixturePath("oversize.yaml"), limits)
		requireValidationCode(t, err, domain.CodeRequestTooLarge)
		if doc != nil {
			t.Fatalf("oversize import returned a document: %+v", doc)
		}
	})

	t.Run("deep_nesting", func(t *testing.T) {
		t.Parallel()
		limits := defaultTestLimits()
		limits.MaxDepth = 8

		doc, err := importNoPanic(t, adapter, fixturePath("deep-nested.yaml"), limits)
		gatewayErr := requireValidationCode(t, err, domain.CodeInvalidSpec)
		if !strings.Contains(gatewayErr.Message, "depth") {
			t.Fatalf("depth rejection message = %q, want it to mention depth", gatewayErr.Message)
		}
		if doc != nil {
			t.Fatalf("deep import returned a document: %+v", doc)
		}
	})

	t.Run("node_count", func(t *testing.T) {
		t.Parallel()
		limits := defaultTestLimits()
		limits.MaxNodes = 5

		doc, err := importNoPanic(t, adapter, fixturePath("petstore.json"), limits)
		gatewayErr := requireValidationCode(t, err, domain.CodeInvalidSpec)
		if !strings.Contains(gatewayErr.Message, "node") {
			t.Fatalf("node rejection message = %q, want it to mention node", gatewayErr.Message)
		}
		if doc != nil {
			t.Fatalf("node-limited import returned a document: %+v", doc)
		}
	})
}
