package importpipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/api2mcp/gateway/internal/adapter/openapi"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/schemaconv"
	"github.com/api2mcp/gateway/internal/domain"
)

const fixtureDir = "../../../testdata/openapi"

func fixturePath(name string) string {
	return filepath.Join(fixtureDir, name)
}

func defaultImportLimits() openapi.ImportLimits {
	return openapi.ImportLimits{MaxBytes: 10 << 20, MaxDepth: 32, MaxNodes: 10000}
}

func defaultConvertLimits() schemaconv.ConvertLimits {
	return schemaconv.ConvertLimits{MaxDepth: 32, MaxNodes: 10000}
}

func baseConfig(path string) Config {
	return Config{SpecFilePath: path, ConvertLimits: defaultConvertLimits()}
}

// countingGuard records dial/DNS attempts so a zero-network assertion is real
// rather than implied.
type countingGuard struct {
	mu       sync.Mutex
	dials    int
	resolves int
}

var _ ports.NetworkGuard = (*countingGuard)(nil)

func (g *countingGuard) Dial(ctx context.Context, network, addr string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dials++
	return nil
}

func (g *countingGuard) Resolve(ctx context.Context, host string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resolves++
	return nil
}

func (g *countingGuard) counts() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dials, g.resolves
}

// newTestPipeline wires the real local-file importer into the pipeline, which
// is exactly how the composition root will inject it. Only test code imports
// internal/adapter/openapi.
func newTestPipeline(t *testing.T, guard ports.NetworkGuard) *Pipeline {
	t.Helper()
	adapter := openapi.NewAdapter(defaultImportLimits(), guard)
	importSpec := func(ctx context.Context, path string) (*domain.SpecDocument, error) {
		return adapter.Import(ctx, path, defaultImportLimits())
	}
	return New(importSpec, guard)
}

func requireInternalCode(t *testing.T, err error) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error, got nil")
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
	return gatewayErr
}

// TestPipelineRunPetstoreSummaries is T-0102-3: the real fixtures run through
// the whole chain and produce the frozen summary metadata, with the Operation
// count sourced only from extraction.
func TestPipelineRunPetstoreSummaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		file   string
		sha256 string
		title  string
		format string
		size   int64
		keys   []string
	}{
		{
			file:   "petstore.json",
			sha256: "5fd94491dba5a1f7cfbe67f100be4b8bea9e44c3da44d8e31a47bf07b5249051",
			title:  "Petstore",
			format: "json",
			size:   2330,
			keys:   []string{"GET /pets", "POST /pets", "GET /pets/{id}"},
		},
		{
			file:   "petstore.yaml",
			sha256: "9d6ff0cc33ada57fd70c111ee1f69086b2a8c144cec756ea98150507f7e4c6e0",
			title:  "Petstore",
			format: "yaml",
			size:   1469,
			keys:   []string{"GET /pets", "POST /pets", "GET /pets/{id}"},
		},
		{
			file:   "springboot-sample.yaml",
			sha256: "3e71c5a2f175385ed0be2dd317bb346096f2ed120ed0b073d2d8ef9a037e1bee",
			title:  "Spring Boot Sample API",
			format: "yaml",
			size:   1389,
			keys:   []string{"GET /api/v1/users", "POST /api/v1/users", "GET /api/v1/users/{id}"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			guard := &countingGuard{}
			pipeline := newTestPipeline(t, guard)
			path := fixturePath(tc.file)

			outcome, err := pipeline.Run(context.Background(), baseConfig(path))
			if err != nil {
				t.Fatalf("Run(%s): %v", tc.file, err)
			}
			if outcome == nil {
				t.Fatal("successful Run returned a nil outcome")
			}
			if outcome.Summary == nil {
				t.Fatal("successful Run returned a nil summary")
			}

			summary := outcome.Summary
			if summary.FilePath != path {
				t.Fatalf("FilePath = %q, want %q", summary.FilePath, path)
			}
			if summary.SHA256 != tc.sha256 {
				t.Fatalf("SHA256 = %q, want %q", summary.SHA256, tc.sha256)
			}
			if summary.SizeBytes != tc.size {
				t.Fatalf("SizeBytes = %d, want %d", summary.SizeBytes, tc.size)
			}
			if summary.Title != tc.title {
				t.Fatalf("Title = %q, want %q", summary.Title, tc.title)
			}
			if summary.Version != "1.0.0" {
				t.Fatalf("Version = %q, want 1.0.0", summary.Version)
			}
			if summary.OpenAPIVersion != "3.0.3" {
				t.Fatalf("OpenAPIVersion = %q, want 3.0.3", summary.OpenAPIVersion)
			}
			if summary.Format != tc.format {
				t.Fatalf("Format = %q, want %q", summary.Format, tc.format)
			}
			if summary.OperationCount != 3 {
				t.Fatalf("OperationCount = %d, want 3", summary.OperationCount)
			}
			if len(outcome.Operations) != 3 {
				t.Fatalf("len(Operations) = %d, want 3", len(outcome.Operations))
			}
			if len(outcome.Conversions) != 3 {
				t.Fatalf("len(Conversions) = %d, want 3", len(outcome.Conversions))
			}
			for _, key := range tc.keys {
				if _, ok := outcome.Conversions[key]; !ok {
					t.Fatalf("missing conversion key %q (have %#v)", key, conversionKeys(outcome.Conversions))
				}
			}
			assertSummaryShape(t, summary)

			if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
				t.Fatalf("zero-network violation: dial=%d resolve=%d", dials, resolves)
			}
		})
	}
}

func conversionKeys(conversions map[string]domain.InputSchemaConversion) []string {
	keys := make([]string, 0, len(conversions))
	for key := range conversions {
		keys = append(keys, key)
	}
	return keys
}

// assertSummaryShape proves the summary is the exact eight-field metadata
// struct: it can hold no document body or request/response payload.
func assertSummaryShape(t *testing.T, summary *domain.SpecSummary) {
	t.Helper()
	want := []string{
		"FilePath", "SHA256", "Title", "Version",
		"Format", "OpenAPIVersion", "SizeBytes", "OperationCount",
	}
	typ := reflect.TypeOf(*summary)
	if typ.NumField() != len(want) {
		t.Fatalf("SpecSummary has %d fields, want %d: %v", typ.NumField(), len(want), typ)
	}
	for index, name := range want {
		if typ.Field(index).Name != name {
			t.Fatalf("SpecSummary field %d = %q, want %q", index, typ.Field(index).Name, name)
		}
	}
}

// TestPipelineFailurePropagation proves that a failing step fails the whole
// run: outcome is nil and the authoritative error code is preserved.
func TestPipelineFailurePropagation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		file string
		code string
	}{
		{file: "invalid-syntax.yaml", code: domain.CodeInvalidSpec},
		{file: "invalid-version-2.0.yaml", code: domain.CodeUnsupportedVersion},
		{file: "missing-info.yaml", code: domain.CodeInvalidSpec},
		{file: "circular-ref.yaml", code: domain.CodeInvalidSpec},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			guard := &countingGuard{}
			pipeline := newTestPipeline(t, guard)

			outcome, err := pipeline.Run(context.Background(), baseConfig(fixturePath(tc.file)))
			if outcome != nil {
				t.Fatalf("failed Run returned a non-nil outcome: %+v", outcome)
			}
			if err == nil {
				t.Fatalf("Run(%s) returned nil error", tc.file)
			}
			if !domain.HasCode(err, tc.code) {
				t.Fatalf("Run(%s) error = %v, want code %s", tc.file, err, tc.code)
			}
			var gatewayErr *domain.GatewayError
			if !errors.As(err, &gatewayErr) || gatewayErr.Message == "" {
				t.Fatalf("Run(%s) error lacks a GatewayError message: %v", tc.file, err)
			}

			outcome, warnings, diagErr := pipeline.RunWithDiagnostics(context.Background(), baseConfig(fixturePath(tc.file)))
			if outcome != nil || warnings != nil {
				t.Fatalf("failed RunWithDiagnostics returned partial results: outcome=%+v warnings=%+v", outcome, warnings)
			}
			if !domain.HasCode(diagErr, tc.code) {
				t.Fatalf("RunWithDiagnostics(%s) error = %v, want code %s", tc.file, diagErr, tc.code)
			}

			if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
				t.Fatalf("zero-network violation: dial=%d resolve=%d", dials, resolves)
			}
		})
	}
}

// TestPipelineOperationCountIsAuthoritative pins OperationCount to the
// extraction count, not to conversions or any other tally. The fixture has a
// missing and a duplicated operationId, all of which still extract.
func TestPipelineOperationCountIsAuthoritative(t *testing.T) {
	t.Parallel()

	pipeline := newTestPipeline(t, &countingGuard{})
	outcome, err := pipeline.Run(context.Background(), baseConfig(fixturePath("missing-duplicate-opid.yaml")))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Summary.OperationCount != 3 {
		t.Fatalf("OperationCount = %d, want 3", outcome.Summary.OperationCount)
	}
	if len(outcome.Operations) != 3 {
		t.Fatalf("len(Operations) = %d, want 3", len(outcome.Operations))
	}
	if len(outcome.Conversions) != 3 {
		t.Fatalf("len(Conversions) = %d, want 3", len(outcome.Conversions))
	}
	for _, op := range outcome.Operations {
		if _, ok := outcome.Conversions[op.CountKey]; !ok {
			t.Fatalf("conversion keyed by CountKey %q is missing", op.CountKey)
		}
	}
	// Missing and duplicated operationIds are derived from CountKey, never
	// taken from the raw (possibly colliding) document id.
	for _, op := range outcome.Operations {
		if op.Path == "/pets/{petId}" && op.OperationID != "GET /pets/{petId}" {
			t.Fatalf("duplicate operationId was not derived: %q", op.OperationID)
		}
		if op.Path == "/orders" && op.OperationID != "POST /orders" {
			t.Fatalf("missing operationId was not derived: %q", op.OperationID)
		}
	}
}

// TestPipelineRunWithDiagnostics covers the actionable warning merge and the
// Run/RunWithDiagnostics outcome equivalence (T-0104-6a evidence).
func TestPipelineRunWithDiagnostics(t *testing.T) {
	t.Parallel()

	pipeline := newTestPipeline(t, &countingGuard{})
	path := fixturePath("same-name-params.yaml")

	outcome, warnings, err := pipeline.RunWithDiagnostics(context.Background(), baseConfig(path))
	if err != nil {
		t.Fatalf("RunWithDiagnostics: %v", err)
	}
	if outcome == nil || len(warnings) == 0 {
		t.Fatalf("expected outcome and warnings, got outcome=%+v warnings=%+v", outcome, warnings)
	}
	if !hasWarningCode(warnings, domain.ReasonDuplicatePropertyName) {
		t.Fatalf("warnings lack DuplicatePropertyName: %#v", warnings)
	}
	if !hasWarningCode(warnings, domain.ReasonSensitiveParameterName) {
		t.Fatalf("warnings lack SensitiveParameterName: %#v", warnings)
	}
	for _, warning := range warnings {
		if warning.Location == "" {
			t.Fatalf("warning %#v has an empty Location; it must be locatable", warning)
		}
	}
	assertWarningsSortedAndUnique(t, warnings)

	runOutcome, err := pipeline.Run(context.Background(), baseConfig(path))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	diagBytes, err := json.Marshal(outcome)
	if err != nil {
		t.Fatalf("marshal RunWithDiagnostics outcome: %v", err)
	}
	runBytes, err := json.Marshal(runOutcome)
	if err != nil {
		t.Fatalf("marshal Run outcome: %v", err)
	}
	if !bytes.Equal(diagBytes, runBytes) {
		t.Fatalf("Run and RunWithDiagnostics outcomes differ\n--- RunWithDiagnostics ---\n%s\n--- Run ---\n%s", diagBytes, runBytes)
	}
}

func hasWarningCode(warnings []domain.Warning, code domain.DiagnosticReason) bool {
	for _, warning := range warnings {
		if warning.Code == code {
			return true
		}
	}
	return false
}

func assertWarningsSortedAndUnique(t *testing.T, warnings []domain.Warning) {
	t.Helper()
	for i := 1; i < len(warnings); i++ {
		previous, current := warnings[i-1], warnings[i]
		if previous == current {
			t.Fatalf("duplicate warning at index %d: %#v", i, current)
		}
		if previous.Location > current.Location {
			t.Fatalf("warnings not sorted by Location at index %d: %q > %q", i, previous.Location, current.Location)
		}
		if previous.Location == current.Location && previous.Code > current.Code {
			t.Fatalf("warnings not sorted by Code at index %d: %q > %q", i, previous.Code, current.Code)
		}
		if previous.Location == current.Location && previous.Code == current.Code && previous.Message > current.Message {
			t.Fatalf("warnings not sorted by Message at index %d", i)
		}
	}
}

// TestMergeWarnings proves the merge helper sorts and de-duplicates without
// mutating its inputs.
func TestMergeWarnings(t *testing.T) {
	t.Parallel()

	first := []domain.Warning{
		{Code: domain.ReasonRemoteRef, Location: "/z", Message: "same"},
		{Code: domain.ReasonDuplicatePropertyName, Location: "/a", Message: "b"},
	}
	second := []domain.Warning{
		{Code: domain.ReasonRemoteRef, Location: "/z", Message: "same"},
		{Code: domain.ReasonCookieParam, Location: "/a", Message: "a"},
	}
	firstCopy := append([]domain.Warning{}, first...)
	secondCopy := append([]domain.Warning{}, second...)

	got := mergeWarnings(first, second)
	want := []domain.Warning{
		{Code: domain.ReasonCookieParam, Location: "/a", Message: "a"},
		{Code: domain.ReasonDuplicatePropertyName, Location: "/a", Message: "b"},
		{Code: domain.ReasonRemoteRef, Location: "/z", Message: "same"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeWarnings = %#v, want %#v", got, want)
	}
	if !reflect.DeepEqual(first, firstCopy) || !reflect.DeepEqual(second, secondCopy) {
		t.Fatal("mergeWarnings mutated its input slices")
	}
	if got := mergeWarnings(nil, nil); got != nil {
		t.Fatalf("mergeWarnings(empty) = %#v, want nil", got)
	}
}

// TestPipelineConfigValidation covers the assembly-error preconditions.
func TestPipelineConfigValidation(t *testing.T) {
	t.Parallel()

	pipeline := newTestPipeline(t, nil)
	valid := baseConfig(fixturePath("petstore.json"))

	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "empty path", cfg: Config{SpecFilePath: "", ConvertLimits: defaultConvertLimits()}},
		{name: "whitespace path", cfg: Config{SpecFilePath: "   \t\n", ConvertLimits: defaultConvertLimits()}},
		{name: "zero max depth", cfg: Config{SpecFilePath: valid.SpecFilePath, ConvertLimits: schemaconv.ConvertLimits{MaxDepth: 0, MaxNodes: 10}}},
		{name: "zero max nodes", cfg: Config{SpecFilePath: valid.SpecFilePath, ConvertLimits: schemaconv.ConvertLimits{MaxDepth: 10, MaxNodes: 0}}},
		{name: "negative limits", cfg: Config{SpecFilePath: valid.SpecFilePath, ConvertLimits: schemaconv.ConvertLimits{MaxDepth: -1, MaxNodes: -1}}},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outcome, err := pipeline.Run(context.Background(), tc.cfg)
			if outcome != nil {
				t.Fatalf("invalid config returned an outcome: %+v", outcome)
			}
			requireInternalCode(t, err)

			outcome, warnings, err := pipeline.RunWithDiagnostics(context.Background(), tc.cfg)
			if outcome != nil || warnings != nil {
				t.Fatalf("invalid config returned partial results: outcome=%+v warnings=%+v", outcome, warnings)
			}
			requireInternalCode(t, err)
		})
	}

	t.Run("nil import function", func(t *testing.T) {
		t.Parallel()
		outcome, err := New(nil, nil).Run(context.Background(), valid)
		if outcome != nil {
			t.Fatalf("nil import function returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
	})

	t.Run("nil pipeline", func(t *testing.T) {
		t.Parallel()
		var nilPipeline *Pipeline
		outcome, err := nilPipeline.Run(context.Background(), valid)
		if outcome != nil {
			t.Fatalf("nil pipeline returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
	})
}

// TestPipelineCanceledContext proves cancellation wins over doing work and is
// surfaced as context.Canceled (not wrapped in a GatewayError).
func TestPipelineCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	pipeline := newTestPipeline(t, &countingGuard{})
	outcome, err := pipeline.Run(ctx, baseConfig(fixturePath("petstore.json")))
	if outcome != nil {
		t.Fatalf("canceled Run returned an outcome: %+v", outcome)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}

	outcome, warnings, err := pipeline.RunWithDiagnostics(ctx, baseConfig(fixturePath("petstore.json")))
	if outcome != nil || warnings != nil {
		t.Fatalf("canceled RunWithDiagnostics returned partial results: outcome=%+v warnings=%+v", outcome, warnings)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunWithDiagnostics error = %v, want context.Canceled", err)
	}
}

// TestPipelineRepeatedRunsAreByteIdentical proves determinism over five runs.
func TestPipelineRepeatedRunsAreByteIdentical(t *testing.T) {
	t.Parallel()

	pipeline := newTestPipeline(t, &countingGuard{})
	cfg := baseConfig(fixturePath("petstore.yaml"))

	var first []byte
	for run := 0; run < 5; run++ {
		outcome, err := pipeline.Run(context.Background(), cfg)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		data, err := json.Marshal(outcome)
		if err != nil {
			t.Fatalf("run %d marshal: %v", run, err)
		}
		if run == 0 {
			first = data
			continue
		}
		if !bytes.Equal(data, first) {
			t.Fatalf("run %d outcome differs\n--- got ---\n%s\n--- want ---\n%s", run, data, first)
		}
	}
}

// TestPipelineZeroNetwork includes remote-ref.yaml to prove remote $refs are
// never fetched, plus a failure path.
func TestPipelineZeroNetwork(t *testing.T) {
	t.Parallel()

	guard := &countingGuard{}
	pipeline := newTestPipeline(t, guard)

	if _, err := pipeline.Run(context.Background(), baseConfig(fixturePath("petstore.json"))); err != nil {
		t.Fatalf("petstore Run: %v", err)
	}
	if _, err := pipeline.Run(context.Background(), baseConfig(fixturePath("remote-ref.yaml"))); err != nil {
		t.Fatalf("remote-ref Run: %v", err)
	}
	if _, err := pipeline.Run(context.Background(), baseConfig(fixturePath("invalid-syntax.yaml"))); err == nil {
		t.Fatal("invalid-syntax Run unexpectedly succeeded")
	}

	if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
		t.Fatalf("zero-network violation after success and failure: dial=%d resolve=%d", dials, resolves)
	}
}

// TestAssemble copies only metadata and never the document body.
func TestAssemble(t *testing.T) {
	t.Parallel()

	doc := &domain.SpecDocument{
		Path:           "/local/spec.yaml",
		SHA256:         "abc123",
		Title:          "Title",
		Version:        "9.9.9",
		Format:         domain.FormatYAML,
		OpenAPIVersion: "3.1.0",
		SizeBytes:      4242,
		Data:           map[string]any{"paths": map[string]any{}, "secret": "must-not-leak"},
	}

	summary := Assemble(doc, 7)
	if summary == nil {
		t.Fatal("Assemble returned nil")
	}
	if summary.FilePath != doc.Path || summary.SHA256 != doc.SHA256 ||
		summary.Title != doc.Title || summary.Version != doc.Version ||
		summary.Format != string(doc.Format) || summary.OpenAPIVersion != doc.OpenAPIVersion ||
		summary.SizeBytes != doc.SizeBytes || summary.OperationCount != 7 {
		t.Fatalf("Assemble copied fields incorrectly: %+v", summary)
	}
	assertSummaryShape(t, summary)

	if Assemble(nil, 3) != nil {
		t.Fatal("Assemble(nil) must return nil")
	}
}
