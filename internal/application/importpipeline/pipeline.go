// 导入编排：串联 SpecImporter、Operation 提取与 Schema 转换，补入唯一权威 OperationCount。
// 可选 NetworkGuard 在成功与失败路径记录 dial/DNS，用于证明全程零网络访问。

// Package importpipeline orchestrates the local OpenAPI import chain for
// v0.1: local file import (REQ-0102) -> Operation extraction (REQ-0103) ->
// input schema conversion (REQ-0104) -> SpecSummary assembly (R-03).
//
// v0.2 adds Persister (persist.go): it takes an already-imported SpecDocument
// and writes the immutable SpecVersion plus all extracted Operations inside one
// UnitOfWork transaction, still with zero file or network access.
//
// It owns no I/O of its own. The local file importer is injected as an
// ImportFunc so the application layer never depends on internal/adapter/*
// (ADR-0002 / module-interfaces-v0.1.md §1.1). Every step is pure in-memory
// except the injected import, which is itself required to be local-only and
// zero-network; the optional ports.NetworkGuard is only threaded through so a
// test can prove zero dial/DNS calls (AR-09).
//
// The pipeline is deterministic and read-only with respect to its inputs:
// import, extraction and conversion are pure transformations, and Assemble
// copies only non-sensitive metadata. Running the same input twice yields
// byte-for-byte identical outcomes.
package importpipeline

import (
	"context"
	"sort"
	"strings"

	"github.com/api2mcp/gateway/internal/application/extractor"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/schemaconv"
	"github.com/api2mcp/gateway/internal/domain"
)

// Config is the minimal orchestration input. The composition root (T-13)
// maps it from platform/config; this package deliberately has no dependency on
// the config package.
type Config struct {
	// SpecFilePath is the local OpenAPI file to import. Surrounding
	// whitespace is ignored when validating and importing.
	SpecFilePath string
	// ConvertLimits bounds schema conversion. Both fields must be greater
	// than zero; this is an assembly error, not an INVALID_CONFIG.
	ConvertLimits schemaconv.ConvertLimits
}

// ImportFunc is injected by the composition root to wrap the local file
// importer. It keeps the application layer free of a reverse dependency on
// internal/adapter/openapi.
type ImportFunc func(ctx context.Context, path string) (*domain.SpecDocument, error)

// ImportPipeline is the orchestration port (module-interfaces-v0.1.md §3.4).
//
// RunWithDiagnostics is an additive extension: it returns the same outcome as
// Run plus the actionable, de-duplicated extraction/conversion warnings
// required by T-0104-6a evidence. It does not change the ImportOutcome
// contract fields.
type ImportPipeline interface {
	Run(ctx context.Context, cfg Config) (*ImportOutcome, error)
	RunWithDiagnostics(ctx context.Context, cfg Config) (*ImportOutcome, []domain.Warning, error)
}

// ImportOutcome is the orchestration result. It matches the three fields in
// module-interfaces-v0.1.md §3.4 exactly; do not add or remove fields.
type ImportOutcome struct {
	Summary     *domain.SpecSummary
	Operations  []domain.Operation
	Conversions map[string]domain.InputSchemaConversion
}

// Pipeline implements ImportPipeline. Its fields are set once at construction
// and are never mutated afterwards, so it is safe to share read-only.
type Pipeline struct {
	importSpec ImportFunc
	guard      ports.NetworkGuard
}

var _ ImportPipeline = (*Pipeline)(nil)

// New builds a pipeline. importSpec must not be nil; a nil value is reported
// as Internal/INTERNAL at Run time instead of panicking. guard may be nil
// (production): it is only forwarded to the converter so tests can assert
// zero network access.
func New(importSpec ImportFunc, guard ports.NetworkGuard) *Pipeline {
	return &Pipeline{importSpec: importSpec, guard: guard}
}

// Run executes the fixed import -> extract -> convert -> assemble sequence.
// Any step failure fails the whole run: the returned outcome is nil and no
// partial tools are produced.
func (p *Pipeline) Run(ctx context.Context, cfg Config) (*ImportOutcome, error) {
	outcome, _, err := p.run(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

// RunWithDiagnostics is Run plus the sorted, de-duplicated warnings produced
// by extraction and conversion.
func (p *Pipeline) RunWithDiagnostics(ctx context.Context, cfg Config) (*ImportOutcome, []domain.Warning, error) {
	return p.run(ctx, cfg)
}

func (p *Pipeline) run(ctx context.Context, cfg Config) (*ImportOutcome, []domain.Warning, error) {
	if err := validateConfig(p, cfg); err != nil {
		return nil, nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	path := strings.TrimSpace(cfg.SpecFilePath)

	doc, err := p.importSpec(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	if doc == nil {
		return nil, nil, internalError("import function returned a nil specification document")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	extraction, err := extractor.NewExtractor().Extract(ctx, doc)
	if err != nil {
		return nil, nil, err
	}
	if extraction == nil {
		return nil, nil, internalError("operation extraction returned a nil result")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	converter := schemaconv.NewConverter(doc, cfg.ConvertLimits, p.guard)
	conversions, conversionWarnings, err := converter.ConvertWithDiagnostics(ctx, extraction.Operations, cfg.ConvertLimits)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	outcome := &ImportOutcome{
		Summary:     Assemble(doc, extraction.Count),
		Operations:  extraction.Operations,
		Conversions: conversions,
	}
	return outcome, mergeWarnings(extraction.Warnings, conversionWarnings), nil
}

// Assemble fills the SpecSummary from the imported document plus the single
// authoritative Operation count (ExtractionResult.Count, R-03). It copies only
// non-sensitive metadata; the document body is never included.
func Assemble(doc *domain.SpecDocument, operationCount int) *domain.SpecSummary {
	if doc == nil {
		return nil
	}
	return &domain.SpecSummary{
		FilePath:       doc.Path,
		SHA256:         doc.SHA256,
		Title:          doc.Title,
		Version:        doc.Version,
		Format:         string(doc.Format),
		OpenAPIVersion: doc.OpenAPIVersion,
		SizeBytes:      doc.SizeBytes,
		OperationCount: operationCount,
	}
}

// validateConfig enforces the orchestration preconditions. They are assembly
// errors (Internal/INTERNAL), not INVALID_CONFIG: the caller is responsible for
// validating user configuration before wiring the pipeline.
func validateConfig(p *Pipeline, cfg Config) error {
	if p == nil {
		return internalError("import pipeline is not initialized")
	}
	if p.importSpec == nil {
		return internalError("import pipeline is missing an import function")
	}
	if strings.TrimSpace(cfg.SpecFilePath) == "" {
		return internalError("import pipeline requires a non-empty spec file path")
	}
	if cfg.ConvertLimits.MaxDepth <= 0 || cfg.ConvertLimits.MaxNodes <= 0 {
		return internalError("import pipeline requires positive conversion limits: max_depth and max_nodes must both be greater than zero")
	}
	return nil
}

// mergeWarnings combines warning groups into one deterministic slice: sorted
// by Location, then Code, then Message, with exact duplicates removed. It
// never mutates the input slices.
func mergeWarnings(groups ...[]domain.Warning) []domain.Warning {
	total := 0
	for _, group := range groups {
		total += len(group)
	}
	if total == 0 {
		return nil
	}

	combined := make([]domain.Warning, 0, total)
	for _, group := range groups {
		combined = append(combined, group...)
	}
	sort.Slice(combined, func(i, j int) bool {
		if combined[i].Location != combined[j].Location {
			return combined[i].Location < combined[j].Location
		}
		if combined[i].Code != combined[j].Code {
			return combined[i].Code < combined[j].Code
		}
		return combined[i].Message < combined[j].Message
	})

	out := make([]domain.Warning, 0, len(combined))
	for i, warning := range combined {
		if i > 0 && warning == combined[i-1] {
			continue
		}
		out = append(out, warning)
	}
	return out
}

func internalError(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  message,
	}
}
