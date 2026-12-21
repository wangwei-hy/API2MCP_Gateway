package importpipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/adapter/openapi"
	"github.com/api2mcp/gateway/internal/application/extractor"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---------------------------------------------------------------------------
// In-memory fake repositories and unit of work for persistence orchestration.
// The fake UnitOfWork snapshots the committed store at begin time and only
// replaces it on success, mirroring the real transaction rollback contract.
// ---------------------------------------------------------------------------

type persistStore struct {
	specs map[string]domain.SpecVersion
	ops   map[string]domain.Operation
}

func newPersistStore() *persistStore {
	return &persistStore{
		specs: make(map[string]domain.SpecVersion),
		ops:   make(map[string]domain.Operation),
	}
}

func (s *persistStore) clone() *persistStore {
	out := newPersistStore()
	for id, version := range s.specs {
		copied := version
		copied.RawSpec = append([]byte(nil), version.RawSpec...)
		if version.ParseReport.Diagnostics != nil {
			copied.ParseReport.Diagnostics = append([]domain.DiagnosticReason(nil), version.ParseReport.Diagnostics...)
		}
		out.specs[id] = copied
	}
	for id, op := range s.ops {
		out.ops[id] = op
	}
	return out
}

func (s *persistStore) opsForSpec(specVersionID string) []domain.Operation {
	out := make([]domain.Operation, 0, len(s.ops))
	for _, op := range s.ops {
		if op.SpecVersionID == specVersionID {
			out = append(out, op)
		}
	}
	return out
}

type persistBackend struct {
	committed *persistStore

	existsErr     error
	specCreateErr error
	batchErr      error
	beginErr      error
	commitErr     error

	existsCalls            int
	specCreateCalls        int
	batchCalls             int
	lastBatchSpecVersionID string
	lastBatchOps           []domain.Operation
	lastCreatedSpec        *domain.SpecVersion
}

func newPersistBackend() *persistBackend {
	return &persistBackend{committed: newPersistStore()}
}

type persistUoW struct {
	backend       *persistBackend
	withinCalls   int
	commitCalls   int
	rollbackCalls int
}

var _ ports.UnitOfWork = (*persistUoW)(nil)

func (u *persistUoW) Within(ctx context.Context, fn func(ports.Repositories) error) error {
	u.withinCalls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if u.backend.beginErr != nil {
		return u.backend.beginErr
	}
	tx := u.backend.committed.clone()
	repos := ports.Repositories{
		Specs:      &persistSpecRepo{backend: u.backend, store: tx},
		Operations: &persistOperationRepo{backend: u.backend, store: tx},
	}
	if err := fn(repos); err != nil {
		u.rollbackCalls++
		return err
	}
	if u.backend.commitErr != nil {
		u.rollbackCalls++
		return u.backend.commitErr
	}
	u.backend.committed = tx
	u.commitCalls++
	return nil
}

type persistSpecRepo struct {
	backend *persistBackend
	store   *persistStore
}

var _ ports.SpecVersionRepository = (*persistSpecRepo)(nil)

func (r *persistSpecRepo) Create(ctx context.Context, v *domain.SpecVersion) error {
	r.backend.specCreateCalls++
	r.backend.lastCreatedSpec = v
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.specCreateErr != nil {
		return r.backend.specCreateErr
	}
	if v == nil {
		return errors.New("fake: nil spec version")
	}
	if _, exists := r.store.specs[v.ID]; exists {
		return fmt.Errorf("fake: duplicate spec version id %q", v.ID)
	}
	for _, existing := range r.store.specs {
		if existing.ServiceID == v.ServiceID && existing.Version == v.Version {
			return fmt.Errorf("fake: duplicate service/version %q/%q", v.ServiceID, v.Version)
		}
	}
	stored := *v
	stored.RawSpec = append([]byte(nil), v.RawSpec...)
	if v.ParseReport.Diagnostics != nil {
		stored.ParseReport.Diagnostics = append([]domain.DiagnosticReason(nil), v.ParseReport.Diagnostics...)
	}
	r.store.specs[v.ID] = stored
	return nil
}

func (r *persistSpecRepo) Get(context.Context, string) (*domain.SpecVersion, error) {
	return nil, errors.New("fake: spec Get is not used")
}

func (r *persistSpecRepo) List(context.Context, string) ([]domain.SpecVersion, error) {
	return nil, errors.New("fake: spec List is not used")
}

func (r *persistSpecRepo) Exists(ctx context.Context, serviceID, version string) (bool, error) {
	r.backend.existsCalls++
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.backend.existsErr != nil {
		return false, r.backend.existsErr
	}
	for _, existing := range r.store.specs {
		if existing.ServiceID == serviceID && existing.Version == version {
			return true, nil
		}
	}
	return false, nil
}

func (r *persistSpecRepo) References(context.Context, string) ([]ports.Reference, error) {
	return nil, errors.New("fake: spec References is not used")
}

type persistOperationRepo struct {
	backend *persistBackend
	store   *persistStore
}

var _ ports.OperationRepository = (*persistOperationRepo)(nil)

func (r *persistOperationRepo) List(context.Context, string, ports.OperationFilter, ports.Page) ([]domain.Operation, int, error) {
	return nil, 0, errors.New("fake: operation List is not used")
}

func (r *persistOperationRepo) Get(context.Context, string) (*domain.Operation, error) {
	return nil, errors.New("fake: operation Get is not used")
}

func (r *persistOperationRepo) CreateBatch(ctx context.Context, specVersionID string, ops []domain.Operation) error {
	r.backend.batchCalls++
	r.backend.lastBatchSpecVersionID = specVersionID
	r.backend.lastBatchOps = append([]domain.Operation(nil), ops...)
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.batchErr != nil {
		return r.backend.batchErr
	}
	if _, ok := r.store.specs[specVersionID]; !ok {
		return fmt.Errorf("fake: spec version %q is missing", specVersionID)
	}
	for _, op := range ops {
		if op.ID == "" {
			return fmt.Errorf("fake: operation for %q has an empty id", op.CountKey)
		}
		if op.SpecVersionID != specVersionID {
			return fmt.Errorf("fake: operation %q belongs to %q, want %q", op.ID, op.SpecVersionID, specVersionID)
		}
		if _, exists := r.store.ops[op.ID]; exists {
			return fmt.Errorf("fake: duplicate operation id %q", op.ID)
		}
		stored := op
		stored.SpecVersionID = specVersionID
		r.store.ops[op.ID] = stored
	}
	return nil
}

func loadPersistFixture(t *testing.T, name string, guard ports.NetworkGuard) *domain.SpecDocument {
	t.Helper()
	adapter := openapi.NewAdapter(defaultImportLimits(), guard)
	doc, err := adapter.Import(context.Background(), fixturePath(name), defaultImportLimits())
	if err != nil {
		t.Fatalf("import fixture %s: %v", name, err)
	}
	return doc
}

func minimalPersistDocument() *domain.SpecDocument {
	raw := []byte(`{"openapi":"3.0.3","info":{"title":"Empty","version":"1.0.0"},"paths":{}}`)
	sum := sha256.Sum256(raw)
	return &domain.SpecDocument{
		Path:           "/local/empty.json",
		SHA256:         hex.EncodeToString(sum[:]),
		Title:          "Empty",
		Version:        "1.0.0",
		Format:         domain.FormatJSON,
		OpenAPIVersion: "3.0.3",
		Data: map[string]any{
			"paths": map[string]any{},
		},
		RawSpec:   append([]byte(nil), raw...),
		SizeBytes: int64(len(raw)),
	}
}

func assertOperationsMatchExtraction(t *testing.T, stored []domain.Operation, want []domain.Operation, specVersionID string) {
	t.Helper()
	if len(stored) != len(want) {
		t.Fatalf("stored operation count = %d, want %d", len(stored), len(want))
	}
	byKey := make(map[string]domain.Operation, len(stored))
	ids := make(map[string]struct{}, len(stored))
	for _, op := range stored {
		if op.ID == "" {
			t.Fatalf("stored operation %q has an empty ID", op.CountKey)
		}
		if op.SpecVersionID != specVersionID {
			t.Fatalf("operation %q SpecVersionID = %q, want %q", op.ID, op.SpecVersionID, specVersionID)
		}
		if _, duplicate := ids[op.ID]; duplicate {
			t.Fatalf("duplicate operation id %q", op.ID)
		}
		ids[op.ID] = struct{}{}
		if _, duplicate := byKey[op.CountKey]; duplicate {
			t.Fatalf("duplicate operation CountKey %q", op.CountKey)
		}
		byKey[op.CountKey] = op
	}
	for _, expected := range want {
		got, ok := byKey[expected.CountKey]
		if !ok {
			t.Fatalf("operation %q was not persisted", expected.CountKey)
		}
		wantCopy := expected
		wantCopy.ID = got.ID
		wantCopy.SpecVersionID = got.SpecVersionID
		if !reflect.DeepEqual(got, wantCopy) {
			t.Fatalf("persisted operation %q differs from extraction\n got: %#v\nwant: %#v", expected.CountKey, got, wantCopy)
		}
	}
}

func TestPersistWritesSpecVersionAndAllOperations(t *testing.T) {
	t.Parallel()

	guard := &countingGuard{}
	doc := loadPersistFixture(t, "petstore.json", guard)
	backend := newPersistBackend()
	uow := &persistUoW{backend: backend}
	persister := NewPersister(uow)

	outcome, err := persister.PersistDocument(context.Background(), "svc-1", "1.0.0", doc)
	if err != nil {
		t.Fatalf("PersistDocument: %v", err)
	}
	if outcome == nil {
		t.Fatal("PersistDocument returned a nil outcome")
	}
	if uow.withinCalls != 1 || uow.commitCalls != 1 || uow.rollbackCalls != 0 {
		t.Fatalf("uow calls = within %d commit %d rollback %d, want 1/1/0",
			uow.withinCalls, uow.commitCalls, uow.rollbackCalls)
	}
	if backend.existsCalls != 1 || backend.specCreateCalls != 1 || backend.batchCalls != 1 {
		t.Fatalf("repo calls = exists %d create %d batch %d, want 1/1/1",
			backend.existsCalls, backend.specCreateCalls, backend.batchCalls)
	}

	if len(backend.committed.specs) != 1 {
		t.Fatalf("persisted spec version count = %d, want 1", len(backend.committed.specs))
	}
	if outcome.SpecVersionID == "" {
		t.Fatal("outcome SpecVersionID is empty")
	}
	if outcome.SpecVersion == nil || outcome.SpecVersion.ID != outcome.SpecVersionID {
		t.Fatalf("outcome SpecVersion = %#v, want ID %q", outcome.SpecVersion, outcome.SpecVersionID)
	}

	spec := backend.committed.specs[outcome.SpecVersionID]
	if spec.ID != outcome.SpecVersionID {
		t.Fatalf("stored spec ID = %q, want %q", spec.ID, outcome.SpecVersionID)
	}
	if spec.ServiceID != "svc-1" || spec.Version != "1.0.0" {
		t.Fatalf("stored service/version = %q/%q, want svc-1/1.0.0", spec.ServiceID, spec.Version)
	}
	if !bytes.Equal(spec.RawSpec, doc.RawSpec) {
		t.Fatal("stored RawSpec does not equal the imported document RawSpec")
	}
	if spec.SHA256 != doc.SHA256 || spec.Title != doc.Title ||
		spec.Format != string(doc.Format) || spec.OpenAPIVersion != doc.OpenAPIVersion ||
		spec.SizeBytes != doc.SizeBytes {
		t.Fatalf("stored spec metadata differs from imported document: %+v", spec)
	}
	if spec.CreatedAt.IsZero() {
		t.Fatal("stored CreatedAt is zero")
	}
	if spec.CreatedAt.Location() != time.UTC {
		t.Fatalf("stored CreatedAt location = %v, want UTC", spec.CreatedAt.Location())
	}
	if len(spec.ParseReport.Diagnostics) != 0 {
		t.Fatalf("unexpected parse diagnostics for petstore: %#v", spec.ParseReport.Diagnostics)
	}
	if outcome.OperationCount != 3 || outcome.WarningCount != 0 ||
		len(outcome.Warnings) != 0 || len(outcome.Diagnostics) != 0 {
		t.Fatalf("outcome summary = count %d warnings %d/%v diagnostics %v",
			outcome.OperationCount, outcome.WarningCount, outcome.Warnings, outcome.Diagnostics)
	}

	storedOps := backend.committed.opsForSpec(spec.ID)
	if len(storedOps) != 3 || len(backend.committed.ops) != 3 {
		t.Fatalf("persisted operation count = %d (total %d), want 3", len(storedOps), len(backend.committed.ops))
	}
	if backend.lastBatchSpecVersionID != spec.ID || len(backend.lastBatchOps) != 3 {
		t.Fatalf("CreateBatch received specVersionID %q and %d ops, want %q and 3",
			backend.lastBatchSpecVersionID, len(backend.lastBatchOps), spec.ID)
	}

	extraction, err := extractor.NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("reference extraction: %v", err)
	}
	assertOperationsMatchExtraction(t, storedOps, extraction.Operations, spec.ID)

	// The SpecVersion RawSpec must be an independent copy, not an alias of the
	// imported document buffer.
	originalRaw := append([]byte(nil), doc.RawSpec...)
	doc.RawSpec[0] = 'X'
	if !bytes.Equal(backend.lastCreatedSpec.RawSpec, originalRaw) {
		t.Fatal("persisted SpecVersion.RawSpec shares memory with SpecDocument.RawSpec")
	}

	if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
		t.Fatalf("zero-network violation: dial=%d resolve=%d", dials, resolves)
	}
}

func TestPersistRejectsDuplicateSpecVersionWithoutOverwrite(t *testing.T) {
	t.Parallel()

	guard := &countingGuard{}
	firstDoc := loadPersistFixture(t, "petstore.json", guard)
	secondDoc := loadPersistFixture(t, "petstore.yaml", guard)
	backend := newPersistBackend()
	uow := &persistUoW{backend: backend}
	persister := NewPersister(uow)

	if _, err := persister.PersistDocument(context.Background(), "svc-dup", "1.0.0", firstDoc); err != nil {
		t.Fatalf("first PersistDocument: %v", err)
	}
	if secondDoc.SHA256 == firstDoc.SHA256 {
		t.Fatal("fixture precondition failed: petstore.json and petstore.yaml must have different digests")
	}
	var originalSpec domain.SpecVersion
	for _, spec := range backend.committed.specs {
		originalSpec = spec
	}
	originalOps := make(map[string]domain.Operation, len(backend.committed.ops))
	for id, op := range backend.committed.ops {
		originalOps[id] = op
	}
	originalRaw := append([]byte(nil), originalSpec.RawSpec...)

	outcome, err := persister.PersistDocument(context.Background(), "svc-dup", "1.0.0", secondDoc)
	if outcome != nil {
		t.Fatalf("duplicate import returned an outcome: %+v", outcome)
	}
	if !domain.HasCode(err, domain.CodeSpecVersionExists) {
		t.Fatalf("duplicate import error = %v, want SPEC_VERSION_EXISTS", err)
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("duplicate import error type = %T, want *domain.GatewayError", err)
	}
	if gatewayErr.Category != domain.CategoryValidation {
		t.Fatalf("duplicate import category = %q, want Validation", gatewayErr.Category)
	}
	if len(gatewayErr.Details) == 0 || gatewayErr.Details[0].Field != "version" {
		t.Fatalf("duplicate import details = %#v, want field-level version detail", gatewayErr.Details)
	}

	if backend.existsCalls != 2 || backend.specCreateCalls != 1 || backend.batchCalls != 1 {
		t.Fatalf("repo calls after duplicate = exists %d create %d batch %d, want 2/1/1",
			backend.existsCalls, backend.specCreateCalls, backend.batchCalls)
	}
	if uow.commitCalls != 1 || uow.rollbackCalls != 1 {
		t.Fatalf("uow calls after duplicate = commit %d rollback %d, want 1/1", uow.commitCalls, uow.rollbackCalls)
	}
	if len(backend.committed.specs) != 1 || len(backend.committed.ops) != 3 {
		t.Fatalf("duplicate import changed stored rows: specs=%d ops=%d",
			len(backend.committed.specs), len(backend.committed.ops))
	}
	storedSpec := backend.committed.specs[originalSpec.ID]
	if storedSpec.SHA256 != originalSpec.SHA256 || !bytes.Equal(storedSpec.RawSpec, originalRaw) {
		t.Fatal("duplicate import overwrote the original SpecVersion content")
	}
	if !reflect.DeepEqual(backend.committed.ops, originalOps) {
		t.Fatal("duplicate import changed the original operations")
	}
	if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
		t.Fatalf("zero-network violation: dial=%d resolve=%d", dials, resolves)
	}
}

func TestPersistRollsBackOnUnitOfWorkFailure(t *testing.T) {
	t.Parallel()

	dbUnavailable := func() error {
		return domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable")
	}
	cases := []struct {
		name              string
		configure         func(*persistBackend)
		wantSpecCreate    int
		wantBatch         int
		wantCommit        int
		wantRollbackCalls int
	}{
		{
			name:              "exists failure",
			configure:         func(b *persistBackend) { b.existsErr = dbUnavailable() },
			wantSpecCreate:    0,
			wantBatch:         0,
			wantCommit:        0,
			wantRollbackCalls: 1,
		},
		{
			name:              "spec create failure",
			configure:         func(b *persistBackend) { b.specCreateErr = dbUnavailable() },
			wantSpecCreate:    1,
			wantBatch:         0,
			wantCommit:        0,
			wantRollbackCalls: 1,
		},
		{
			name:              "operation batch failure",
			configure:         func(b *persistBackend) { b.batchErr = dbUnavailable() },
			wantSpecCreate:    1,
			wantBatch:         1,
			wantCommit:        0,
			wantRollbackCalls: 1,
		},
		{
			name:              "commit failure",
			configure:         func(b *persistBackend) { b.commitErr = dbUnavailable() },
			wantSpecCreate:    1,
			wantBatch:         1,
			wantCommit:        0,
			wantRollbackCalls: 1,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			guard := &countingGuard{}
			doc := loadPersistFixture(t, "petstore.json", guard)
			backend := newPersistBackend()
			tc.configure(backend)
			uow := &persistUoW{backend: backend}

			outcome, err := NewPersister(uow).PersistDocument(context.Background(), "svc-fail", "1.0.0", doc)
			if outcome != nil {
				t.Fatalf("failed persistence returned an outcome: %+v", outcome)
			}
			if !domain.HasCode(err, domain.CodeDatabaseUnavailable) {
				t.Fatalf("persistence error = %v, want DATABASE_UNAVAILABLE", err)
			}
			if backend.specCreateCalls != tc.wantSpecCreate || backend.batchCalls != tc.wantBatch {
				t.Fatalf("repo calls = create %d batch %d, want %d/%d",
					backend.specCreateCalls, backend.batchCalls, tc.wantSpecCreate, tc.wantBatch)
			}
			if uow.commitCalls != tc.wantCommit || uow.rollbackCalls != tc.wantRollbackCalls {
				t.Fatalf("uow calls = commit %d rollback %d, want %d/%d",
					uow.commitCalls, uow.rollbackCalls, tc.wantCommit, tc.wantRollbackCalls)
			}
			if len(backend.committed.specs) != 0 || len(backend.committed.ops) != 0 {
				t.Fatalf("failed persistence left partial rows: specs=%d ops=%d",
					len(backend.committed.specs), len(backend.committed.ops))
			}
			if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
				t.Fatalf("zero-network violation: dial=%d resolve=%d", dials, resolves)
			}
		})
	}
}

func TestPersistEmptyOperationsKeepsSpecVersionOnly(t *testing.T) {
	t.Parallel()

	doc := minimalPersistDocument()
	backend := newPersistBackend()
	uow := &persistUoW{backend: backend}
	persister := NewPersister(uow)

	outcome, err := persister.Persist(context.Background(), PersistInput{
		SpecVersionID: "spec-empty",
		ServiceID:     "svc-empty",
		Version:       "0.1.0",
		Document:      doc,
	})
	if err != nil {
		t.Fatalf("Persist: %v", err)
	}
	if outcome == nil {
		t.Fatal("Persist returned a nil outcome")
	}
	if outcome.SpecVersionID != "spec-empty" || outcome.OperationCount != 0 ||
		outcome.WarningCount != 0 || len(outcome.Warnings) != 0 || len(outcome.Diagnostics) != 0 {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if len(backend.committed.specs) != 1 || len(backend.committed.ops) != 0 {
		t.Fatalf("stored rows = specs %d ops %d, want 1/0",
			len(backend.committed.specs), len(backend.committed.ops))
	}
	spec := backend.committed.specs["spec-empty"]
	if spec.ServiceID != "svc-empty" || spec.Version != "0.1.0" ||
		!bytes.Equal(spec.RawSpec, doc.RawSpec) || spec.SHA256 != doc.SHA256 ||
		spec.Format != string(doc.Format) || spec.OpenAPIVersion != doc.OpenAPIVersion ||
		spec.SizeBytes != doc.SizeBytes {
		t.Fatalf("stored spec version differs: %+v", spec)
	}
	if len(spec.ParseReport.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %#v", spec.ParseReport.Diagnostics)
	}
	if backend.batchCalls != 1 || backend.lastBatchSpecVersionID != "spec-empty" || len(backend.lastBatchOps) != 0 {
		t.Fatalf("CreateBatch calls = %d with spec %q and %d ops, want 1/%q/0",
			backend.batchCalls, backend.lastBatchSpecVersionID, len(backend.lastBatchOps), "spec-empty")
	}
	if uow.commitCalls != 1 || uow.rollbackCalls != 0 {
		t.Fatalf("uow calls = commit %d rollback %d, want 1/0", uow.commitCalls, uow.rollbackCalls)
	}
}

func TestPersistPreservesDiagnosticsAndUnsupportedMarkers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		file          string
		wantMarkers   []domain.DiagnosticReason
		wantOpMarkers map[string][]domain.DiagnosticReason
		wantWarnings  bool
	}{
		{
			file:        "cookie-and-nonjson-body.yaml",
			wantMarkers: []domain.DiagnosticReason{domain.ReasonCookieParam, domain.ReasonNonJSONBody},
			wantOpMarkers: map[string][]domain.DiagnosticReason{
				"GET /sessions/{sessionId}": {domain.ReasonCookieParam},
				"POST /notes":               {domain.ReasonNonJSONBody},
			},
			wantWarnings: false,
		},
		{
			file:         "missing-duplicate-opid.yaml",
			wantMarkers:  []domain.DiagnosticReason{domain.ReasonMissingOrDerivedOperationID},
			wantWarnings: true,
		},
		{
			file:         "remote-ref.yaml",
			wantMarkers:  []domain.DiagnosticReason{domain.ReasonRemoteRef},
			wantWarnings: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			guard := &countingGuard{}
			doc := loadPersistFixture(t, tc.file, guard)
			backend := newPersistBackend()
			uow := &persistUoW{backend: backend}

			outcome, err := NewPersister(uow).PersistDocument(context.Background(), "svc-diag", "1.0.0", doc)
			if err != nil {
				t.Fatalf("PersistDocument: %v", err)
			}
			if !reflect.DeepEqual(outcome.Diagnostics, tc.wantMarkers) {
				t.Fatalf("diagnostics = %#v, want %#v", outcome.Diagnostics, tc.wantMarkers)
			}
			if outcome.WarningCount != len(outcome.Warnings) {
				t.Fatalf("WarningCount = %d, len(Warnings) = %d", outcome.WarningCount, len(outcome.Warnings))
			}
			if tc.wantWarnings && outcome.WarningCount == 0 {
				t.Fatal("expected actionable extraction warnings")
			}
			if !tc.wantWarnings && outcome.WarningCount != 0 {
				t.Fatalf("unexpected warnings: %#v", outcome.Warnings)
			}

			spec := backend.committed.specs[outcome.SpecVersionID]
			if !reflect.DeepEqual(spec.ParseReport.Diagnostics, outcome.Diagnostics) {
				t.Fatalf("stored ParseReport.Diagnostics = %#v, want %#v",
					spec.ParseReport.Diagnostics, outcome.Diagnostics)
			}

			storedOps := backend.committed.opsForSpec(spec.ID)
			extraction, err := extractor.NewExtractor().Extract(context.Background(), doc)
			if err != nil {
				t.Fatalf("reference extraction: %v", err)
			}
			assertOperationsMatchExtraction(t, storedOps, extraction.Operations, spec.ID)
			if outcome.OperationCount != len(extraction.Operations) {
				t.Fatalf("OperationCount = %d, want %d", outcome.OperationCount, len(extraction.Operations))
			}

			for countKey, markers := range tc.wantOpMarkers {
				found := false
				for _, op := range storedOps {
					if op.CountKey != countKey {
						continue
					}
					found = true
					if !reflect.DeepEqual(op.Unsupported, markers) {
						t.Fatalf("operation %q Unsupported = %#v, want %#v", countKey, op.Unsupported, markers)
					}
				}
				if !found {
					t.Fatalf("operation %q was not persisted", countKey)
				}
			}

			if dials, resolves := guard.counts(); dials != 0 || resolves != 0 {
				t.Fatalf("zero-network violation: dial=%d resolve=%d", dials, resolves)
			}
		})
	}
}

func TestPersistValidationRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    func() PersistInput
		wantCode string
	}{
		{
			name: "missing service id",
			input: func() PersistInput {
				return PersistInput{Version: "1.0.0", Document: minimalPersistDocument()}
			},
			wantCode: domain.CodeInvalidArguments,
		},
		{
			name: "blank service id",
			input: func() PersistInput {
				return PersistInput{ServiceID: "  \t", Version: "1.0.0", Document: minimalPersistDocument()}
			},
			wantCode: domain.CodeInvalidArguments,
		},
		{
			name: "missing version",
			input: func() PersistInput {
				return PersistInput{ServiceID: "svc", Document: minimalPersistDocument()}
			},
			wantCode: domain.CodeInvalidArguments,
		},
		{
			name: "blank spec version id",
			input: func() PersistInput {
				return PersistInput{SpecVersionID: "   ", ServiceID: "svc", Version: "1.0.0", Document: minimalPersistDocument()}
			},
			wantCode: domain.CodeInvalidArguments,
		},
		{
			name: "nil document",
			input: func() PersistInput {
				return PersistInput{ServiceID: "svc", Version: "1.0.0"}
			},
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name: "missing data",
			input: func() PersistInput {
				doc := minimalPersistDocument()
				doc.Data = nil
				return PersistInput{ServiceID: "svc", Version: "1.0.0", Document: doc}
			},
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name: "missing raw spec",
			input: func() PersistInput {
				doc := minimalPersistDocument()
				doc.RawSpec = nil
				return PersistInput{ServiceID: "svc", Version: "1.0.0", Document: doc}
			},
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name: "missing sha256",
			input: func() PersistInput {
				doc := minimalPersistDocument()
				doc.SHA256 = ""
				return PersistInput{ServiceID: "svc", Version: "1.0.0", Document: doc}
			},
			wantCode: domain.CodeInvalidSpec,
		},
		{
			name: "missing format",
			input: func() PersistInput {
				doc := minimalPersistDocument()
				doc.Format = ""
				return PersistInput{ServiceID: "svc", Version: "1.0.0", Document: doc}
			},
			wantCode: domain.CodeInvalidSpec,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			backend := newPersistBackend()
			uow := &persistUoW{backend: backend}
			outcome, err := NewPersister(uow).Persist(context.Background(), tc.input())
			if outcome != nil {
				t.Fatalf("invalid input returned an outcome: %+v", outcome)
			}
			if !domain.HasCode(err, tc.wantCode) {
				t.Fatalf("error = %v, want code %s", err, tc.wantCode)
			}
			if uow.withinCalls != 0 || backend.existsCalls != 0 ||
				len(backend.committed.specs) != 0 || len(backend.committed.ops) != 0 {
				t.Fatalf("invalid input touched persistence: within=%d exists=%d specs=%d ops=%d",
					uow.withinCalls, backend.existsCalls,
					len(backend.committed.specs), len(backend.committed.ops))
			}
		})
	}

	t.Run("nil persister", func(t *testing.T) {
		t.Parallel()
		var persister *Persister
		outcome, err := persister.Persist(context.Background(), PersistInput{
			ServiceID: "svc", Version: "1.0.0", Document: minimalPersistDocument(),
		})
		if outcome != nil {
			t.Fatalf("nil persister returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
	})

	t.Run("nil unit of work", func(t *testing.T) {
		t.Parallel()
		outcome, err := NewPersister(nil).Persist(context.Background(), PersistInput{
			ServiceID: "svc", Version: "1.0.0", Document: minimalPersistDocument(),
		})
		if outcome != nil {
			t.Fatalf("nil uow returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
	})
}

func TestPersistCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	backend := newPersistBackend()
	uow := &persistUoW{backend: backend}
	outcome, err := NewPersister(uow).PersistDocument(ctx, "svc", "1.0.0", minimalPersistDocument())
	if outcome != nil {
		t.Fatalf("canceled Persist returned an outcome: %+v", outcome)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Persist error = %v, want context.Canceled", err)
	}
	if uow.withinCalls != 0 || backend.existsCalls != 0 ||
		len(backend.committed.specs) != 0 || len(backend.committed.ops) != 0 {
		t.Fatalf("canceled Persist touched persistence: within=%d exists=%d",
			uow.withinCalls, backend.existsCalls)
	}
}

func TestPersistIdentifierGenerationFailure(t *testing.T) {
	t.Parallel()

	t.Run("spec version id", func(t *testing.T) {
		t.Parallel()
		backend := newPersistBackend()
		uow := &persistUoW{backend: backend}
		persister := NewPersister(uow)
		persister.newID = func() (string, error) { return "", errors.New("rng failed") }

		outcome, err := persister.PersistDocument(context.Background(), "svc", "1.0.0", minimalPersistDocument())
		if outcome != nil {
			t.Fatalf("id failure returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
		if uow.withinCalls != 0 || len(backend.committed.specs) != 0 || len(backend.committed.ops) != 0 {
			t.Fatalf("id failure touched persistence: within=%d", uow.withinCalls)
		}
	})

	t.Run("operation id", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		doc := loadPersistFixture(t, "petstore.json", guard)
		backend := newPersistBackend()
		uow := &persistUoW{backend: backend}
		persister := NewPersister(uow)
		calls := 0
		persister.newID = func() (string, error) {
			calls++
			if calls == 1 {
				return "op-1", nil
			}
			return "", errors.New("rng failed")
		}

		outcome, err := persister.Persist(context.Background(), PersistInput{
			SpecVersionID: "spec-fixed",
			ServiceID:     "svc",
			Version:       "1.0.0",
			Document:      doc,
		})
		if outcome != nil {
			t.Fatalf("operation id failure returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
		if uow.commitCalls != 0 || uow.rollbackCalls != 1 {
			t.Fatalf("uow calls = commit %d rollback %d, want 0/1", uow.commitCalls, uow.rollbackCalls)
		}
		if len(backend.committed.specs) != 0 || len(backend.committed.ops) != 0 {
			t.Fatalf("operation id failure left partial rows: specs=%d ops=%d",
				len(backend.committed.specs), len(backend.committed.ops))
		}
	})

	t.Run("duplicate generated operation id", func(t *testing.T) {
		t.Parallel()
		guard := &countingGuard{}
		doc := loadPersistFixture(t, "petstore.json", guard)
		backend := newPersistBackend()
		uow := &persistUoW{backend: backend}
		persister := NewPersister(uow)
		persister.newID = func() (string, error) { return "same-id", nil }

		outcome, err := persister.Persist(context.Background(), PersistInput{
			SpecVersionID: "spec-fixed",
			ServiceID:     "svc",
			Version:       "1.0.0",
			Document:      doc,
		})
		if outcome != nil {
			t.Fatalf("duplicate id returned an outcome: %+v", outcome)
		}
		requireInternalCode(t, err)
		if len(backend.committed.specs) != 0 || len(backend.committed.ops) != 0 {
			t.Fatal("duplicate generated id left partial rows")
		}
	})
}

// TestPersistProductionFileKeepsNoIOBoundary pins persist.go to application-level
// packages only: no os/file, net/http, or adapter import may appear there.
func TestPersistProductionFileKeepsNoIOBoundary(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "persist.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse persist.go: %v", err)
	}
	allowed := map[string]bool{
		"context":      true,
		"crypto/rand":  true,
		"encoding/hex": true,
		"sort":         true,
		"strings":      true,
		"time":         true,
		"github.com/api2mcp/gateway/internal/application/extractor": true,
		"github.com/api2mcp/gateway/internal/application/ports":     true,
		"github.com/api2mcp/gateway/internal/domain":                true,
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if !allowed[path] {
			t.Errorf("persist.go imports disallowed package %q", path)
		}
	}
}
