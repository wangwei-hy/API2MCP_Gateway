// 导入持久化编排：把已导入的 SpecDocument 在一个事务内写成不可变 SpecVersion
// 与全部提取出的 Operation。本文件不读取文件、不访问网络，只依赖 domain、ports
// 与 extractor；远程 $ref 只保留诊断标记，绝不解析或访问。

package importpipeline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/extractor"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// PersistInput describes one already-imported document to persist for a
// service version (REQ-0202/0203/0210). SpecVersionID is optional: when empty,
// Persist generates a random 128-bit hex identifier.
type PersistInput struct {
	SpecVersionID string
	ServiceID     string
	Version       string
	Document      *domain.SpecDocument
}

// PersistOutcome is the durable import result consumed by the admin API
// (T-V02-12): the immutable SpecVersion, the authoritative Operation count and
// the non-fatal diagnostics. Diagnostics are marker values only and never
// replace GatewayError.Code.
type PersistOutcome struct {
	SpecVersion    *domain.SpecVersion
	SpecVersionID  string
	OperationCount int
	WarningCount   int
	Warnings       []domain.Warning
	Diagnostics    []domain.DiagnosticReason
}

// Persister orchestrates SpecVersion/Operation persistence through the
// UnitOfWork port. It owns no file or network I/O; the document must already
// be imported (with RawSpec, SHA256 and diagnostic markers populated).
type Persister struct {
	uow   ports.UnitOfWork
	newID func() (string, error)
	now   func() time.Time
}

// NewPersister builds a persister backed by uow. A nil uow is reported as
// Internal/INTERNAL at Persist time instead of panicking.
func NewPersister(uow ports.UnitOfWork) *Persister {
	return &Persister{
		uow:   uow,
		newID: randomID,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

// PersistDocument is a convenience wrapper around Persist with a generated
// SpecVersion identifier.
func (p *Persister) PersistDocument(ctx context.Context, serviceID, version string, doc *domain.SpecDocument) (*PersistOutcome, error) {
	return p.Persist(ctx, PersistInput{
		ServiceID: serviceID,
		Version:   version,
		Document:  doc,
	})
}

// Persist writes one immutable SpecVersion and all extracted Operations inside
// a single UnitOfWork.Within transaction:
//
//  1. reject a duplicate (service_id, version) with SPEC_VERSION_EXISTS;
//  2. extract Operations from the already-imported document;
//  3. create the SpecVersion with RawSpec/SHA256/ParseReport diagnostics;
//  4. insert every Operation via OperationRepository.CreateBatch.
//
// Any failure rolls the whole transaction back: no partial SpecVersion or
// Operation rows remain. Extraction and diagnostics are deterministic; only the
// generated identifiers are random.
func (p *Persister) Persist(ctx context.Context, in PersistInput) (*PersistOutcome, error) {
	if err := validatePersistInput(p, in); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	specVersionID := in.SpecVersionID
	if specVersionID == "" {
		generated, err := p.generateID()
		if err != nil {
			return nil, internalError("failed to generate a spec version identifier")
		}
		specVersionID = generated
	}

	var outcome *PersistOutcome
	err := p.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Specs == nil || repos.Operations == nil {
			return internalError("import persistence requires spec version and operation repositories")
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		exists, err := repos.Specs.Exists(ctx, in.ServiceID, in.Version)
		if err != nil {
			return err
		}
		if exists {
			return specVersionExistsError()
		}

		extraction, err := extractor.NewExtractor().Extract(ctx, in.Document)
		if err != nil {
			return err
		}
		if extraction == nil {
			return internalError("operation extraction returned a nil result")
		}

		operations, err := p.assignOperations(extraction.Operations, specVersionID)
		if err != nil {
			return err
		}
		warnings := mergeWarnings(extraction.Warnings)
		diagnostics := collectDiagnostics(warnings, operations)

		specVersion := &domain.SpecVersion{
			ID:             specVersionID,
			ServiceID:      in.ServiceID,
			Version:        in.Version,
			RawSpec:        append([]byte(nil), in.Document.RawSpec...),
			SHA256:         in.Document.SHA256,
			Title:          in.Document.Title,
			Format:         string(in.Document.Format),
			OpenAPIVersion: in.Document.OpenAPIVersion,
			SizeBytes:      in.Document.SizeBytes,
			ParseReport:    domain.ParseReport{Diagnostics: diagnostics},
			CreatedAt:      p.nowUTC(),
		}
		if err := repos.Specs.Create(ctx, specVersion); err != nil {
			return err
		}
		if err := repos.Operations.CreateBatch(ctx, specVersionID, operations); err != nil {
			return err
		}

		outcome = &PersistOutcome{
			SpecVersion:    specVersion,
			SpecVersionID:  specVersionID,
			OperationCount: len(operations),
			WarningCount:   len(warnings),
			Warnings:       warnings,
			Diagnostics:    diagnostics,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if outcome == nil {
		return nil, internalError("import persistence completed without a result")
	}
	return outcome, nil
}

// assignOperations copies the extracted operations, assigning each a fresh ID
// and the authoritative SpecVersionID while preserving every extracted field,
// CountKey and diagnostic markers.
func (p *Persister) assignOperations(source []domain.Operation, specVersionID string) ([]domain.Operation, error) {
	if len(source) == 0 {
		return nil, nil
	}
	out := make([]domain.Operation, len(source))
	seen := make(map[string]struct{}, len(source))
	for i, op := range source {
		id, err := p.generateID()
		if err != nil {
			return nil, internalError("failed to generate an operation identifier")
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, internalError("generated operation identifier is not unique")
		}
		seen[id] = struct{}{}
		op.ID = id
		op.SpecVersionID = specVersionID
		out[i] = op
	}
	return out, nil
}

func (p *Persister) generateID() (string, error) {
	if p.newID == nil {
		return randomID()
	}
	id, err := p.newID()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(id) == "" {
		return "", domain.NewError(domain.CategoryInternal, domain.CodeInternal, "generated identifier is empty")
	}
	return id, nil
}

func (p *Persister) nowUTC() time.Time {
	if p.now == nil {
		return time.Now().UTC()
	}
	return p.now()
}

func validatePersistInput(p *Persister, in PersistInput) error {
	if p == nil {
		return internalError("import persister is not initialized")
	}
	if p.uow == nil {
		return internalError("import persister is missing a unit of work")
	}
	if strings.TrimSpace(in.ServiceID) == "" {
		return invalidFieldError("service_id", "service id is required")
	}
	if strings.TrimSpace(in.Version) == "" {
		return invalidFieldError("version", "spec version is required")
	}
	if in.SpecVersionID != "" && strings.TrimSpace(in.SpecVersionID) == "" {
		return invalidFieldError("spec_version_id", "spec version id must not be blank")
	}
	if in.Document == nil {
		return invalidDocumentFieldError("document", "missing specification document")
	}
	if in.Document.Data == nil {
		return invalidDocumentFieldError("document", "missing specification document data")
	}
	if len(in.Document.RawSpec) == 0 {
		return invalidDocumentFieldError("raw_spec", "specification document raw bytes are required")
	}
	if strings.TrimSpace(in.Document.SHA256) == "" {
		return invalidDocumentFieldError("sha256", "specification document sha256 is required")
	}
	if strings.TrimSpace(string(in.Document.Format)) == "" {
		return invalidDocumentFieldError("format", "specification document format is required")
	}
	return nil
}

func invalidFieldError(field, message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  message,
		Details:  []domain.FieldDetail{{Field: field, Reason: message}},
	}
}

func invalidDocumentFieldError(field, message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidSpec,
		Message:  message,
		Details:  []domain.FieldDetail{{Field: field, Reason: message}},
	}
}

func specVersionExistsError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeSpecVersionExists,
		Message:  "spec version already exists for this service; imported versions are immutable and cannot be overwritten",
		Details:  []domain.FieldDetail{{Field: "version", Reason: "a spec version with this version number already exists for this service"}},
	}
}

// collectDiagnostics returns the sorted, de-duplicated diagnostic markers found
// during extraction: warning codes plus each Operation's Unsupported markers.
func collectDiagnostics(warnings []domain.Warning, operations []domain.Operation) []domain.DiagnosticReason {
	set := make(map[domain.DiagnosticReason]struct{})
	for _, warning := range warnings {
		if warning.Code != "" {
			set[warning.Code] = struct{}{}
		}
	}
	for _, op := range operations {
		for _, reason := range op.Unsupported {
			if reason != "" {
				set[reason] = struct{}{}
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]domain.DiagnosticReason, 0, len(set))
	for reason := range set {
		out = append(out, reason)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
