package design

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---------------------------------------------------------------------------
// In-memory fakes for ports.ToolRepository and ports.UnitOfWork. The fake
// UnitOfWork snapshots committed state at begin time and only publishes it on
// success, mirroring transaction rollback.
// ---------------------------------------------------------------------------

type fakeStore struct {
	drafts     map[string]domain.ToolDraft
	published  map[string][]domain.PublishedToolVersion
	references map[string][]ports.Reference
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		drafts:     make(map[string]domain.ToolDraft),
		published:  make(map[string][]domain.PublishedToolVersion),
		references: make(map[string][]ports.Reference),
	}
}

func (s *fakeStore) clone() *fakeStore {
	out := newFakeStore()
	for id, draft := range s.drafts {
		copied := draft
		copied.InputSchema = cloneSchema(draft.InputSchema)
		out.drafts[id] = copied
	}
	for id, versions := range s.published {
		copied := make([]domain.PublishedToolVersion, len(versions))
		for i, version := range versions {
			copied[i] = version
			copied[i].Snapshot = version.Snapshot.Clone()
		}
		out.published[id] = copied
	}
	for id, refs := range s.references {
		out.references[id] = append([]ports.Reference(nil), refs...)
	}
	return out
}

type existsCall struct {
	serverID string
	name     string
}

type fakeBackend struct {
	committed *fakeStore

	existsErr     error
	getErr        error
	getNil        bool
	createErr     error
	updateErr     error
	deleteErr     error
	referencesErr error
	latestErr     error
	commitErr     error

	existsFunc func(serverID, name string) (bool, error)
	onGet      func()
	onExists   func()

	existsCalls     []existsCall
	getCalls        int
	createCalls     int
	updateCalls     int
	deleteCalls     int
	referencesCalls int
	latestCalls     int
	publishedWrites int
}

type fakeTools struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.ToolRepository = (*fakeTools)(nil)

func (r *fakeTools) CreateDraft(ctx context.Context, d *domain.ToolDraft) error {
	r.backend.createCalls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.createErr != nil {
		return r.backend.createErr
	}
	if d == nil {
		return errors.New("fake: nil draft")
	}
	if _, exists := r.store.drafts[d.ID]; exists {
		return fmt.Errorf("fake: duplicate draft id %q", d.ID)
	}
	for _, existing := range r.store.drafts {
		if existing.TargetServerID == d.TargetServerID && existing.Name == d.Name {
			return fmt.Errorf("fake: duplicate name %q on server %q", d.Name, d.TargetServerID)
		}
	}
	stored := *d
	stored.InputSchema = cloneSchema(d.InputSchema)
	r.store.drafts[d.ID] = stored
	return nil
}

func (r *fakeTools) GetDraft(ctx context.Context, id string) (*domain.ToolDraft, error) {
	r.backend.getCalls++
	if r.backend.onGet != nil {
		r.backend.onGet()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.getErr != nil {
		return nil, r.backend.getErr
	}
	if r.backend.getNil {
		return nil, nil
	}
	draft, ok := r.store.drafts[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	copied := draft
	copied.InputSchema = cloneSchema(draft.InputSchema)
	return &copied, nil
}

func (r *fakeTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return nil, 0, errors.New("fake: ListDrafts is not used")
}

func (r *fakeTools) UpdateDraft(ctx context.Context, d *domain.ToolDraft) error {
	r.backend.updateCalls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.updateErr != nil {
		return r.backend.updateErr
	}
	if d == nil {
		return errors.New("fake: nil draft")
	}
	if _, ok := r.store.drafts[d.ID]; !ok {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	stored := *d
	stored.InputSchema = cloneSchema(d.InputSchema)
	r.store.drafts[d.ID] = stored
	return nil
}

func (r *fakeTools) DeleteDraft(ctx context.Context, id string) error {
	r.backend.deleteCalls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.deleteErr != nil {
		return r.backend.deleteErr
	}
	if _, ok := r.store.drafts[id]; !ok {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	delete(r.store.drafts, id)
	return nil
}

func (r *fakeTools) ExistsByName(ctx context.Context, serverID, name string) (bool, error) {
	r.backend.existsCalls = append(r.backend.existsCalls, existsCall{serverID: serverID, name: name})
	if r.backend.onExists != nil {
		r.backend.onExists()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.backend.existsErr != nil {
		return false, r.backend.existsErr
	}
	if r.backend.existsFunc != nil {
		return r.backend.existsFunc(serverID, name)
	}
	for _, existing := range r.store.drafts {
		if existing.TargetServerID == serverID && existing.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *fakeTools) CreatePublishedVersion(ctx context.Context, version *domain.PublishedToolVersion) error {
	r.backend.publishedWrites++
	if err := ctx.Err(); err != nil {
		return err
	}
	if version == nil {
		return errors.New("fake: nil published version")
	}
	r.store.published[version.ToolID] = append(r.store.published[version.ToolID], *version)
	return nil
}

func (r *fakeTools) LatestPublished(ctx context.Context, toolID string) (*domain.PublishedToolVersion, error) {
	r.backend.latestCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.latestErr != nil {
		return nil, r.backend.latestErr
	}
	versions := r.store.published[toolID]
	if len(versions) == 0 {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	latest := versions[0]
	for _, version := range versions[1:] {
		if version.Version > latest.Version {
			latest = version
		}
	}
	copied := latest
	copied.Snapshot = latest.Snapshot.Clone()
	return &copied, nil
}

func (r *fakeTools) References(ctx context.Context, draftID string) ([]ports.Reference, error) {
	r.backend.referencesCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.referencesErr != nil {
		return nil, r.backend.referencesErr
	}
	return append([]ports.Reference{}, r.store.references[draftID]...), nil
}

type fakeUoW struct {
	backend *fakeBackend

	withinCalls   int
	commitCalls   int
	rollbackCalls int

	withinErr    error
	withoutTools bool
}

var _ ports.UnitOfWork = (*fakeUoW)(nil)

// fakeDesignServers backs the target-server existence check in Create
// (CR-V02-0007). All known server IDs pass; anything else is NOT_FOUND.
type fakeDesignServers struct {
	backend *fakeBackend
}

func (s *fakeDesignServers) Create(context.Context, *domain.McpServer) error { return nil }
func (s *fakeDesignServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	if s.backend == nil || s.backend.getNil {
		return nil, nil
	}
	if s.backend.getErr != nil {
		return nil, s.backend.getErr
	}
	return &domain.McpServer{ID: id, Name: "srv-" + id, Enabled: true}, nil
}
func (s *fakeDesignServers) GetByEndpoint(context.Context, string) (*domain.McpServer, error) {
	return nil, nil
}
func (s *fakeDesignServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	return nil, 0, nil
}
func (s *fakeDesignServers) ExistsByName(context.Context, string) (bool, error) { return false, nil }
func (s *fakeDesignServers) ExistsByEndpoint(context.Context, string) (bool, error) {
	return false, nil
}
func (s *fakeDesignServers) Update(context.Context, *domain.McpServer) error { return nil }
func (s *fakeDesignServers) Delete(context.Context, string) error            { return nil }
func (s *fakeDesignServers) Associate(context.Context, string, string) error { return nil }
func (s *fakeDesignServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (s *fakeDesignServers) Associations(context.Context, string) ([]domain.ServerToolAssociation, error) {
	return nil, nil
}
func (s *fakeDesignServers) DissolveOnDisable(context.Context, string) error { return nil }

func (u *fakeUoW) Within(ctx context.Context, fn func(ports.Repositories) error) error {
	u.withinCalls++
	if u.withinErr != nil {
		return u.withinErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx := u.backend.committed.clone()
	repos := ports.Repositories{}
	if !u.withoutTools {
		repos.Tools = &fakeTools{backend: u.backend, store: tx}
	}
	// CR-V02-0007: Create validates that the target MCP Server exists before
	// writing the draft.
	repos.Servers = &fakeDesignServers{backend: u.backend}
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

// ---------------------------------------------------------------------------
// Test harness and helpers.
// ---------------------------------------------------------------------------

type harness struct {
	backend *fakeBackend
	uow     *fakeUoW
	uc      *UseCase
	nextID  int
}

var fixedNow = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func newHarness() *harness {
	backend := &fakeBackend{committed: newFakeStore()}
	uow := &fakeUoW{backend: backend}
	uc := NewUseCase(uow)
	h := &harness{backend: backend, uow: uow, uc: uc}
	uc.newID = func() (string, error) {
		h.nextID++
		return fmt.Sprintf("draft-%d", h.nextID), nil
	}
	uc.now = func() time.Time { return fixedNow }
	return h
}

func (h *harness) seedDraft(draft domain.ToolDraft) {
	h.backend.committed.drafts[draft.ID] = draft
}

func baseDraft(id string) domain.ToolDraft {
	return domain.ToolDraft{
		ID:                  id,
		TargetServerID:      "srv-1",
		Name:                "getPet",
		Description:         "fetch a pet",
		SourceOperationID:   "op-1",
		SourceSpecVersionID: "spec-1",
		Status:              domain.ToolStatusDraft,
		InputSchema: domain.JSONSchemaObject{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{"type": "string"},
			},
		},
		CreatedAt: fixedNow.Add(-time.Hour),
		UpdatedAt: fixedNow.Add(-time.Hour),
	}
}

func baseCreateInput() DraftCreateInput {
	return DraftCreateInput{
		TargetServerID:      "srv-1",
		Name:                "getPet",
		Description:         "fetch a pet",
		SourceOperationID:   "op-1",
		SourceSpecVersionID: "spec-1",
		InputSchema:         domain.JSONSchemaObject{"type": "object"},
	}
}

func requireGatewayError(t *testing.T, err error, category domain.ErrorCategory, code string) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %s/%s", category, code)
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("error type = %T, want *domain.GatewayError (%v)", err, err)
	}
	if gatewayErr.Category != category || gatewayErr.Code != code {
		t.Fatalf("error = %s/%s, want %s/%s (message=%q)", gatewayErr.Category, gatewayErr.Code, category, code, gatewayErr.Message)
	}
	if gatewayErr.Message == "" {
		t.Fatal("GatewayError.Message must not be empty")
	}
	if strings.Contains(gatewayErr.Message, "goroutine") || strings.Contains(gatewayErr.Message, "\n") {
		t.Fatalf("GatewayError.Message leaks stack/newline: %q", gatewayErr.Message)
	}
	return gatewayErr
}

func requireFieldDetail(t *testing.T, err *domain.GatewayError, field, substr string) {
	t.Helper()
	for _, detail := range err.Details {
		if detail.Field == field && strings.Contains(detail.Reason, substr) {
			return
		}
	}
	t.Fatalf("details = %+v, want field %q containing %q", err.Details, field, substr)
}

// ---------------------------------------------------------------------------
// Create.
// ---------------------------------------------------------------------------

func TestCreateDraftSuccess(t *testing.T) {
	h := newHarness()
	in := baseCreateInput()
	in.Description = "fetch a pet by id"

	draft, err := h.uc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if draft.ID != "draft-1" {
		t.Fatalf("draft.ID = %q, want draft-1", draft.ID)
	}
	if draft.TargetServerID != in.TargetServerID ||
		draft.Name != in.Name ||
		draft.Description != in.Description ||
		draft.SourceOperationID != in.SourceOperationID ||
		draft.SourceSpecVersionID != in.SourceSpecVersionID {
		t.Fatalf("draft fields = %+v, want input fields", draft)
	}
	if draft.Status != domain.ToolStatusDraft {
		t.Fatalf("draft.Status = %q, want Draft", draft.Status)
	}
	if !draft.CreatedAt.Equal(fixedNow) || !draft.UpdatedAt.Equal(fixedNow) {
		t.Fatalf("timestamps = %v/%v, want %v", draft.CreatedAt, draft.UpdatedAt, fixedNow)
	}
	if len(h.backend.existsCalls) != 1 || h.backend.existsCalls[0] != (existsCall{"srv-1", "getPet"}) {
		t.Fatalf("ExistsByName calls = %+v, want one on srv-1/getPet", h.backend.existsCalls)
	}
	if h.backend.createCalls != 1 || h.uow.withinCalls != 1 || h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
		t.Fatalf("calls: create=%d within=%d commit=%d rollback=%d", h.backend.createCalls, h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
	}
	stored, ok := h.backend.committed.drafts["draft-1"]
	if !ok {
		t.Fatal("created draft is missing from the committed store")
	}
	if stored.Status != domain.ToolStatusDraft || stored.Name != "getPet" {
		t.Fatalf("stored draft = %+v", stored)
	}

	// Returned schema and the input schema must not share mutable maps with
	// the stored draft.
	draft.InputSchema["type"] = "array"
	in.InputSchema["type"] = "string"
	if stored.InputSchema["type"] != "object" {
		t.Fatalf("stored InputSchema was mutated through returned/input schema: %v", stored.InputSchema["type"])
	}
}

func TestCreateDraftValidationTable(t *testing.T) {
	cases := []struct {
		name       string
		mutate     func(*DraftCreateInput)
		wantFields []string
	}{
		{
			name:       "missing_target_server",
			mutate:     func(in *DraftCreateInput) { in.TargetServerID = "" },
			wantFields: []string{"target_server_id"},
		},
		{
			name:       "blank_target_server",
			mutate:     func(in *DraftCreateInput) { in.TargetServerID = "   " },
			wantFields: []string{"target_server_id"},
		},
		{
			name:       "missing_name",
			mutate:     func(in *DraftCreateInput) { in.Name = "" },
			wantFields: []string{"name"},
		},
		{
			name:       "whitespace_name",
			mutate:     func(in *DraftCreateInput) { in.Name = "get pet" },
			wantFields: []string{"name"},
		},
		{
			name:       "control_char_name",
			mutate:     func(in *DraftCreateInput) { in.Name = "get\x00Pet" },
			wantFields: []string{"name"},
		},
		{
			name:       "missing_source_operation",
			mutate:     func(in *DraftCreateInput) { in.SourceOperationID = "" },
			wantFields: []string{"source_operation_id"},
		},
		{
			name:       "missing_source_spec_version",
			mutate:     func(in *DraftCreateInput) { in.SourceSpecVersionID = "  " },
			wantFields: []string{"source_spec_version_id"},
		},
		{
			name: "all_missing",
			mutate: func(in *DraftCreateInput) {
				*in = DraftCreateInput{}
			},
			wantFields: []string{"target_server_id", "name", "source_operation_id", "source_spec_version_id"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			in := baseCreateInput()
			tc.mutate(&in)
			draft, err := h.uc.Create(context.Background(), in)
			if draft != nil {
				t.Fatalf("Create() draft = %+v, want nil", draft)
			}
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
			for _, field := range tc.wantFields {
				requireFieldDetail(t, gatewayErr, field, "")
			}
			if h.uow.withinCalls != 0 || h.backend.existsCalls != nil || h.backend.createCalls != 0 {
				t.Fatalf("validation failure touched repositories: within=%d exists=%v create=%d", h.uow.withinCalls, h.backend.existsCalls, h.backend.createCalls)
			}
		})
	}
}

func TestToolNameConstraint(t *testing.T) {
	valid := []string{
		"getPet",
		"get_pet",
		"pet-get.v2",
		"A1_-.",
		"a",
		strings.Repeat("a", MaxToolNameLength),
	}
	for _, name := range valid {
		if !validToolName(name) {
			t.Errorf("validToolName(%q) = false, want true", name)
		}
	}

	invalid := []string{
		"",
		" ",
		"get pet",
		" getPet",
		"getPet ",
		"get\tpet",
		"get\npet",
		"get\rpet",
		"get\x7fPet",
		"get/pet",
		"get:pet",
		"get@pet",
		"getPét",
		strings.Repeat("a", MaxToolNameLength+1),
	}
	for _, name := range invalid {
		if validToolName(name) {
			t.Errorf("validToolName(%q) = true, want false", name)
		}
		h := newHarness()
		in := baseCreateInput()
		in.Name = name
		_, err := h.uc.Create(context.Background(), in)
		gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
		requireFieldDetail(t, gatewayErr, "name", "")
		if h.uow.withinCalls != 0 {
			t.Errorf("invalid name %q opened a transaction", name)
		}
	}
}

func TestCreateNameUniquenessPerTargetServer(t *testing.T) {
	h := newHarness()
	existing := baseDraft("existing")
	existing.TargetServerID = "srv-1"
	existing.Name = "getPet"
	h.seedDraft(existing)

	// Same target server: rejected with NAME_CONFLICT and a field-level detail.
	_, err := h.uc.Create(context.Background(), baseCreateInput())
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeNameConflict)
	requireFieldDetail(t, gatewayErr, "name", "")
	if h.backend.createCalls != 0 {
		t.Fatalf("CreateDraft called %d times on conflict, want 0", h.backend.createCalls)
	}
	if len(h.backend.committed.drafts) != 1 {
		t.Fatalf("draft count = %d, want 1 (no silent overwrite)", len(h.backend.committed.drafts))
	}
	if h.uow.rollbackCalls != 1 {
		t.Fatalf("rollbackCalls = %d, want 1", h.uow.rollbackCalls)
	}

	// Cross-server same name is allowed.
	cross := baseCreateInput()
	cross.TargetServerID = "srv-2"
	draft, err := h.uc.Create(context.Background(), cross)
	if err != nil {
		t.Fatalf("cross-server Create() error = %v", err)
	}
	if draft.TargetServerID != "srv-2" || draft.Name != "getPet" || draft.Status != domain.ToolStatusDraft {
		t.Fatalf("cross-server draft = %+v", draft)
	}
	if _, ok := h.backend.committed.drafts[draft.ID]; !ok {
		t.Fatal("cross-server draft was not persisted")
	}
}

// ---------------------------------------------------------------------------
// Save.
// ---------------------------------------------------------------------------

func TestSaveOnlyWritesDraftAndPreservesStatus(t *testing.T) {
	for _, status := range []domain.ToolStatus{
		domain.ToolStatusDraft,
		domain.ToolStatusPublished,
		domain.ToolStatusDisabled,
	} {
		t.Run(string(status), func(t *testing.T) {
			h := newHarness()
			original := baseDraft("d1")
			original.Status = status
			h.seedDraft(original)

			published := domain.PublishedToolVersion{
				ID:        "p1",
				ToolID:    "d1",
				Version:   1,
				CreatedAt: fixedNow.Add(-time.Hour),
				Snapshot: domain.ToolSnapshot{
					Name:        "getPet",
					Description: "v1 description",
					InputSchema: domain.JSONSchemaObject{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
				},
			}
			h.backend.committed.published["d1"] = []domain.PublishedToolVersion{published}
			beforePublished := h.backend.committed.published["d1"][0].Snapshot.Clone()

			err := h.uc.Save(context.Background(), DraftSaveInput{
				ID:          "d1",
				Name:        "getPetV2",
				Description: "updated description",
			})
			if err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			stored := h.backend.committed.drafts["d1"]
			if stored.Status != status {
				t.Fatalf("Status = %q, want unchanged %q", stored.Status, status)
			}
			if stored.Name != "getPetV2" || stored.Description != "updated description" {
				t.Fatalf("editable fields not saved: %+v", stored)
			}
			if stored.TargetServerID != original.TargetServerID ||
				stored.SourceOperationID != original.SourceOperationID ||
				stored.SourceSpecVersionID != original.SourceSpecVersionID ||
				!stored.CreatedAt.Equal(original.CreatedAt) {
				t.Fatalf("immutable draft fields changed: %+v", stored)
			}
			if !stored.UpdatedAt.Equal(fixedNow) {
				t.Fatalf("UpdatedAt = %v, want %v", stored.UpdatedAt, fixedNow)
			}
			if h.backend.createCalls != 0 || h.backend.updateCalls != 1 || h.backend.deleteCalls != 0 {
				t.Fatalf("calls: create=%d update=%d delete=%d", h.backend.createCalls, h.backend.updateCalls, h.backend.deleteCalls)
			}
			if h.backend.publishedWrites != 0 {
				t.Fatalf("publishedWrites = %d, want 0", h.backend.publishedWrites)
			}
			afterPublished := h.backend.committed.published["d1"]
			if len(afterPublished) != 1 {
				t.Fatalf("published versions = %d, want 1", len(afterPublished))
			}
			if !reflect.DeepEqual(afterPublished[0].Snapshot, beforePublished) {
				t.Fatalf("published snapshot changed: %+v", afterPublished[0].Snapshot)
			}
			if !afterPublished[0].CreatedAt.Equal(published.CreatedAt) {
				t.Fatal("published version metadata changed")
			}
		})
	}
}

func TestSaveNameConflictAndCrossServer(t *testing.T) {
	h := newHarness()
	draft := baseDraft("d1")
	h.seedDraft(draft)
	other := baseDraft("d2")
	other.Name = "otherTool"
	h.seedDraft(other)
	srv2Tool := baseDraft("d3")
	srv2Tool.TargetServerID = "srv-2"
	srv2Tool.Name = "getPet"
	h.seedDraft(srv2Tool)

	// Rename to an existing name on the same server -> NAME_CONFLICT, rollback.
	err := h.uc.Save(context.Background(), DraftSaveInput{ID: "d1", Name: "otherTool", Description: "x"})
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeNameConflict)
	requireFieldDetail(t, gatewayErr, "name", "")
	if h.backend.updateCalls != 0 || h.uow.rollbackCalls != 1 {
		t.Fatalf("updateCalls=%d rollbackCalls=%d, want 0/1", h.backend.updateCalls, h.uow.rollbackCalls)
	}
	if h.backend.committed.drafts["d1"].Name != "getPet" {
		t.Fatal("failed save modified the stored draft")
	}

	// Move to srv-2 where the same name already exists -> NAME_CONFLICT.
	err = h.uc.Save(context.Background(), DraftSaveInput{ID: "d1", TargetServerID: "srv-2", Name: "getPet", Description: "x"})
	requireGatewayError(t, err, domain.CategoryValidation, domain.CodeNameConflict)

	// Move to srv-3 where the name is free -> allowed.
	err = h.uc.Save(context.Background(), DraftSaveInput{ID: "d1", TargetServerID: "srv-3", Name: "getPet", Description: "moved"})
	if err != nil {
		t.Fatalf("Save() move error = %v", err)
	}
	if h.backend.committed.drafts["d1"].TargetServerID != "srv-3" || h.backend.committed.drafts["d1"].Description != "moved" {
		t.Fatalf("moved draft = %+v", h.backend.committed.drafts["d1"])
	}

	// Description-only save keeps the self-occupied name without a false
	// conflict and needs no name lookup.
	h.backend.existsCalls = nil
	err = h.uc.Save(context.Background(), DraftSaveInput{ID: "d1", Name: "getPet", Description: "desc only"})
	if err != nil {
		t.Fatalf("Save() description only error = %v", err)
	}
	if len(h.backend.existsCalls) != 0 {
		t.Fatalf("ExistsByName calls = %+v, want none when name/server unchanged", h.backend.existsCalls)
	}
}

func TestSaveValidationAndNotFound(t *testing.T) {
	cases := []struct {
		name       string
		seed       func(*harness)
		in         DraftSaveInput
		wantCode   string
		wantDetail string
	}{
		{
			name:       "missing_id",
			in:         DraftSaveInput{Name: "getPet"},
			wantCode:   domain.CodeInvalidArguments,
			wantDetail: "id",
		},
		{
			name:       "invalid_name",
			in:         DraftSaveInput{ID: "d1", Name: "bad name"},
			wantCode:   domain.CodeInvalidArguments,
			wantDetail: "name",
		},
		{
			name:       "blank_target_server",
			in:         DraftSaveInput{ID: "d1", TargetServerID: "  ", Name: "getPet"},
			wantCode:   domain.CodeInvalidArguments,
			wantDetail: "target_server_id",
		},
		{
			name: "stored_draft_without_target_server",
			seed: func(h *harness) {
				d := baseDraft("d1")
				d.TargetServerID = ""
				h.seedDraft(d)
			},
			in:         DraftSaveInput{ID: "d1", Name: "getPet"},
			wantCode:   domain.CodeInvalidArguments,
			wantDetail: "target_server_id",
		},
		{
			name:     "not_found",
			in:       DraftSaveInput{ID: "missing", Name: "getPet"},
			wantCode: domain.CodeNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			if tc.seed != nil {
				tc.seed(h)
			}
			err := h.uc.Save(context.Background(), tc.in)
			var category domain.ErrorCategory
			if tc.wantCode == domain.CodeNotFound {
				category = domain.CategoryInternal
			} else {
				category = domain.CategoryValidation
			}
			gatewayErr := requireGatewayError(t, err, category, tc.wantCode)
			if tc.wantDetail != "" {
				requireFieldDetail(t, gatewayErr, tc.wantDetail, "")
			}
			if h.backend.updateCalls != 0 {
				t.Fatalf("UpdateDraft called %d times, want 0", h.backend.updateCalls)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Clone.
// ---------------------------------------------------------------------------

func TestCloneCreatesNewDraft(t *testing.T) {
	h := newHarness()
	source := baseDraft("d1")
	source.Status = domain.ToolStatusPublished
	source.InputSchema = domain.JSONSchemaObject{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string", "enum": []any{"a", "b"}},
		},
	}
	h.seedDraft(source)
	h.backend.committed.published["d1"] = []domain.PublishedToolVersion{{
		ID: "p1", ToolID: "d1", Version: 1, CreatedAt: fixedNow.Add(-time.Hour),
		Snapshot: domain.ToolSnapshot{Name: "getPet", Description: "v1"},
	}}
	beforeSource := h.backend.committed.drafts["d1"]
	beforePublished := h.backend.committed.published["d1"][0].Snapshot.Clone()

	cloned, err := h.uc.Clone(context.Background(), "d1")
	if err != nil {
		t.Fatalf("Clone() error = %v", err)
	}
	if cloned.ID == source.ID || cloned.ID != "draft-1" {
		t.Fatalf("cloned.ID = %q, want fresh draft-1", cloned.ID)
	}
	if cloned.Status != domain.ToolStatusDraft {
		t.Fatalf("cloned.Status = %q, want Draft", cloned.Status)
	}
	if cloned.Name != "getPet_copy" {
		t.Fatalf("cloned.Name = %q, want getPet_copy", cloned.Name)
	}
	if cloned.TargetServerID != source.TargetServerID ||
		cloned.Description != source.Description ||
		cloned.SourceOperationID != source.SourceOperationID ||
		cloned.SourceSpecVersionID != source.SourceSpecVersionID {
		t.Fatalf("cloned content = %+v, want source content", cloned)
	}
	if !cloned.CreatedAt.Equal(fixedNow) || !cloned.UpdatedAt.Equal(fixedNow) {
		t.Fatalf("cloned timestamps = %v/%v, want %v", cloned.CreatedAt, cloned.UpdatedAt, fixedNow)
	}
	if len(h.backend.committed.drafts) != 2 {
		t.Fatalf("draft count = %d, want 2", len(h.backend.committed.drafts))
	}
	if !reflect.DeepEqual(h.backend.committed.drafts["d1"], beforeSource) {
		t.Fatal("Clone modified the source draft")
	}
	if !reflect.DeepEqual(h.backend.committed.published["d1"][0].Snapshot, beforePublished) {
		t.Fatal("Clone modified the published snapshot")
	}
	// Cloned schema is an independent deep copy.
	cloned.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] = "integer"
	if source.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] != "string" {
		t.Fatal("Clone shared InputSchema with source")
	}
	stored := h.backend.committed.drafts["draft-1"]
	if stored.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] != "string" {
		t.Fatal("stored clone schema was mutated through the returned draft")
	}

	// Next clone skips the already taken getPet_copy.
	second, err := h.uc.Clone(context.Background(), "d1")
	if err != nil {
		t.Fatalf("second Clone() error = %v", err)
	}
	if second.ID != "draft-2" || second.Name != "getPet_copy2" {
		t.Fatalf("second clone = id %q name %q, want draft-2/getPet_copy2", second.ID, second.Name)
	}
}

func TestCloneNameTruncationAndConflictExhaustion(t *testing.T) {
	h := newHarness()
	long := baseDraft("long")
	long.Name = strings.Repeat("a", MaxToolNameLength)
	h.seedDraft(long)

	cloned, err := h.uc.Clone(context.Background(), "long")
	if err != nil {
		t.Fatalf("Clone() long name error = %v", err)
	}
	if len(cloned.Name) > MaxToolNameLength || !validToolName(cloned.Name) || !strings.HasSuffix(cloned.Name, "_copy") {
		t.Fatalf("cloned long name = %q (len %d), want valid <=128 with _copy suffix", cloned.Name, len(cloned.Name))
	}

	h2 := newHarness()
	h2.seedDraft(baseDraft("d1"))
	h2.backend.existsFunc = func(serverID, name string) (bool, error) { return true, nil }
	_, err = h2.uc.Clone(context.Background(), "d1")
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeNameConflict)
	requireFieldDetail(t, gatewayErr, "name", "")
	if h2.backend.createCalls != 0 {
		t.Fatalf("CreateDraft called %d times, want 0", h2.backend.createCalls)
	}
	if len(h2.backend.existsCalls) != cloneNameMaxAttempts {
		t.Fatalf("ExistsByName calls = %d, want %d", len(h2.backend.existsCalls), cloneNameMaxAttempts)
	}
}

func TestCloneValidationAndNotFound(t *testing.T) {
	h := newHarness()
	_, err := h.uc.Clone(context.Background(), "  ")
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
	requireFieldDetail(t, gatewayErr, "id", "")
	if h.uow.withinCalls != 0 {
		t.Fatal("blank draft id opened a transaction")
	}

	_, err = h.uc.Clone(context.Background(), "missing")
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
}

// ---------------------------------------------------------------------------
// Delete.
// ---------------------------------------------------------------------------

func TestDeleteWithoutReferencesRemovesOnlyDraft(t *testing.T) {
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	otherPublished := []domain.PublishedToolVersion{{
		ID: "p-other", ToolID: "other", Version: 1, CreatedAt: fixedNow,
		Snapshot: domain.ToolSnapshot{Name: "other", Description: "online"},
	}}
	h.backend.committed.published["other"] = otherPublished
	beforePublished := h.backend.committed.published["other"][0].Snapshot.Clone()

	if err := h.uc.Delete(context.Background(), "d1"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, ok := h.backend.committed.drafts["d1"]; ok {
		t.Fatal("draft still present after Delete")
	}
	if h.backend.deleteCalls != 1 || h.backend.referencesCalls != 1 || h.backend.latestCalls != 1 {
		t.Fatalf("calls: delete=%d references=%d latest=%d", h.backend.deleteCalls, h.backend.referencesCalls, h.backend.latestCalls)
	}
	if h.uow.withinCalls != 1 || h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
		t.Fatalf("uow: within=%d commit=%d rollback=%d", h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
	}
	afterPublished := h.backend.committed.published["other"]
	if len(afterPublished) != 1 || !reflect.DeepEqual(afterPublished[0].Snapshot, beforePublished) {
		t.Fatal("Delete affected an unrelated published version")
	}
	if h.backend.publishedWrites != 0 {
		t.Fatalf("publishedWrites = %d, want 0", h.backend.publishedWrites)
	}
}

func TestDeleteReferenceChecks(t *testing.T) {
	cases := []struct {
		name       string
		references []ports.Reference
		published  []domain.PublishedToolVersion
		wantParts  []string
	}{
		{
			name:       "server_association",
			references: []ports.Reference{{Kind: "mcp_server", ID: "srv-1", Name: "sales"}},
			wantParts:  []string{"mcp_server", "sales", "srv-1"},
		},
		{
			name: "published_version",
			published: []domain.PublishedToolVersion{{
				ID: "p1", ToolID: "d1", Version: 1, CreatedAt: fixedNow,
				Snapshot: domain.ToolSnapshot{Name: "getPet", Description: "v1"},
			}},
			wantParts: []string{"published_tool_version", "v1", "p1"},
		},
		{
			name:       "association_and_published_version",
			references: []ports.Reference{{Kind: "mcp_server", ID: "srv-1", Name: "sales"}},
			published: []domain.PublishedToolVersion{{
				ID: "p1", ToolID: "d1", Version: 2, CreatedAt: fixedNow,
				Snapshot: domain.ToolSnapshot{Name: "getPet", Description: "v2"},
			}},
			wantParts: []string{"mcp_server", "published_tool_version", "v2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))
			h.backend.committed.references["d1"] = tc.references
			if len(tc.published) > 0 {
				h.backend.committed.published["d1"] = tc.published
			}
			beforePublished := make([]domain.PublishedToolVersion, len(tc.published))
			for i, v := range tc.published {
				beforePublished[i] = v
				beforePublished[i].Snapshot = v.Snapshot.Clone()
			}

			// Two callers (UI path and direct API path) call the same application
			// method; both must be rejected identically with no bypass.
			for attempt := 0; attempt < 2; attempt++ {
				err := h.uc.Delete(context.Background(), "d1")
				gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeReferenceInUse)
				for _, part := range tc.wantParts {
					if !strings.Contains(gatewayErr.Message, part) {
						t.Fatalf("message = %q, want part %q", gatewayErr.Message, part)
					}
					found := false
					for _, detail := range gatewayErr.Details {
						if detail.Field == "references" && strings.Contains(detail.Reason, part) {
							found = true
						}
					}
					if !found {
						t.Fatalf("details = %+v, want references detail containing %q", gatewayErr.Details, part)
					}
				}
			}
			if h.backend.deleteCalls != 0 {
				t.Fatalf("DeleteDraft called %d times, want 0", h.backend.deleteCalls)
			}
			if _, ok := h.backend.committed.drafts["d1"]; !ok {
				t.Fatal("referenced draft was deleted")
			}
			if h.uow.commitCalls != 0 || h.uow.rollbackCalls != 2 {
				t.Fatalf("uow commit=%d rollback=%d, want 0/2", h.uow.commitCalls, h.uow.rollbackCalls)
			}
			for i, v := range h.backend.committed.published["d1"] {
				if !reflect.DeepEqual(v.Snapshot, beforePublished[i].Snapshot) {
					t.Fatal("rejected Delete modified a published snapshot")
				}
			}
		})
	}
}

func TestDeleteValidationNotFoundAndRepositoryErrors(t *testing.T) {
	h := newHarness()
	err := h.uc.Delete(context.Background(), "")
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
	requireFieldDetail(t, gatewayErr, "id", "")
	if h.uow.withinCalls != 0 {
		t.Fatal("blank draft id opened a transaction")
	}

	err = h.uc.Delete(context.Background(), "missing")
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)

	// Unexpected repository errors are normalized to a generic Internal/INTERNAL
	// error without echoing internal details.
	h2 := newHarness()
	h2.seedDraft(baseDraft("d1"))
	h2.backend.referencesErr = errors.New("dial tcp secret-host:5432: connection refused")
	err = h2.uc.Delete(context.Background(), "d1")
	normalized := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	if strings.Contains(normalized.Message, "secret-host") || strings.Contains(normalized.Message, "connection refused") {
		t.Fatalf("normalized message leaks repository details: %q", normalized.Message)
	}
	if h2.backend.deleteCalls != 0 {
		t.Fatal("DeleteDraft called after reference lookup failure")
	}

	// LatestPublished failure other than NOT_FOUND aborts deletion.
	h3 := newHarness()
	h3.seedDraft(baseDraft("d1"))
	h3.backend.latestErr = errors.New("boom")
	err = h3.uc.Delete(context.Background(), "d1")
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	if h3.backend.deleteCalls != 0 {
		t.Fatal("DeleteDraft called after LatestPublished failure")
	}

	// GatewayError from a repository is preserved as an authoritative code.
	h4 := newHarness()
	h4.seedDraft(baseDraft("d1"))
	authoritative := domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable; verify database connectivity and retry")
	h4.backend.referencesErr = authoritative
	err = h4.uc.Delete(context.Background(), "d1")
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
}

// ---------------------------------------------------------------------------
// Defensive paths, reference formatting and schema copying.
// ---------------------------------------------------------------------------

func TestNilDraftAndNilContext(t *testing.T) {
	h := newHarness()
	h.backend.getNil = true
	err := h.uc.Save(context.Background(), DraftSaveInput{ID: "d1", Name: "getPet"})
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
	_, err = h.uc.Clone(context.Background(), "d1")
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)

	h2 := newHarness()
	// A nil context is treated as context.Background() rather than panicking.
	draft, err := h2.uc.Create(nil, baseCreateInput())
	if err != nil {
		t.Fatalf("Create(nil ctx) error = %v", err)
	}
	if draft.Status != domain.ToolStatusDraft {
		t.Fatalf("draft.Status = %q, want Draft", draft.Status)
	}
}

func TestDescribeReferenceFormats(t *testing.T) {
	cases := []struct {
		ref  ports.Reference
		want string
	}{
		{ports.Reference{Kind: "mcp_server", ID: "srv-1", Name: "sales"}, `mcp_server "sales" (id srv-1)`},
		{ports.Reference{Kind: "mcp_server", Name: "sales"}, `mcp_server "sales"`},
		{ports.Reference{Kind: "mcp_server", ID: "srv-1"}, "mcp_server srv-1"},
		{ports.Reference{}, "resource"},
	}
	for _, tc := range cases {
		if got := describeReference(tc.ref); got != tc.want {
			t.Errorf("describeReference(%+v) = %q, want %q", tc.ref, got, tc.want)
		}
	}
}

func TestCloneSchemaDeepCopiesSupportedShapes(t *testing.T) {
	original := domain.JSONSchemaObject{
		"type":       "object",
		"required":   []string{"id"},
		"enum":       []any{"a", map[string]any{"nested": []any{"x"}}},
		"oneOf":      []map[string]any{{"type": "string"}},
		"properties": domain.JSONSchemaObject{"id": map[string]any{"type": "string"}},
		"minLength":  1,
	}
	copied := cloneSchema(original)
	if !reflect.DeepEqual(copied, original) {
		t.Fatalf("cloneSchema() = %#v, want deep-equal copy", copied)
	}
	copied["enum"].([]any)[1].(map[string]any)["nested"].([]any)[0] = "y"
	copied["oneOf"].([]map[string]any)[0]["type"] = "integer"
	copied["properties"].(domain.JSONSchemaObject)["id"].(map[string]any)["type"] = "integer"
	if original["enum"].([]any)[1].(map[string]any)["nested"].([]any)[0] != "x" ||
		original["oneOf"].([]map[string]any)[0]["type"] != "string" ||
		original["properties"].(domain.JSONSchemaObject)["id"].(map[string]any)["type"] != "string" {
		t.Fatal("cloneSchema shared nested mutable containers with the original")
	}
	if cloneSchema(nil) != nil {
		t.Fatal("cloneSchema(nil) must return nil")
	}
}

// ---------------------------------------------------------------------------
// Transaction / error / cancellation behavior.
// ---------------------------------------------------------------------------

func TestRepositoryFailuresRollback(t *testing.T) {
	t.Run("create_failure_rolls_back", func(t *testing.T) {
		h := newHarness()
		h.backend.createErr = errors.New("write failed")
		_, err := h.uc.Create(context.Background(), baseCreateInput())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 || len(h.backend.committed.drafts) != 0 {
			t.Fatalf("rollback=%d commit=%d drafts=%d", h.uow.rollbackCalls, h.uow.commitCalls, len(h.backend.committed.drafts))
		}
	})
	t.Run("save_failure_rolls_back", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.updateErr = errors.New("write failed")
		err := h.uc.Save(context.Background(), DraftSaveInput{ID: "d1", Name: "newName"})
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if h.backend.committed.drafts["d1"].Name != "getPet" {
			t.Fatal("failed Save changed committed draft")
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
	t.Run("clone_failure_rolls_back", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.createErr = errors.New("write failed")
		_, err := h.uc.Clone(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if len(h.backend.committed.drafts) != 1 {
			t.Fatalf("draft count = %d, want 1", len(h.backend.committed.drafts))
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
	t.Run("delete_failure_rolls_back", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.deleteErr = errors.New("delete failed")
		err := h.uc.Delete(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if _, ok := h.backend.committed.drafts["d1"]; !ok {
			t.Fatal("failed Delete removed committed draft")
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
	t.Run("commit_failure_rolls_back", func(t *testing.T) {
		h := newHarness()
		h.backend.commitErr = errors.New("commit failed")
		_, err := h.uc.Create(context.Background(), baseCreateInput())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if len(h.backend.committed.drafts) != 0 {
			t.Fatal("commit failure left a committed draft")
		}
	})
	t.Run("missing_tool_repository", func(t *testing.T) {
		h := newHarness()
		h.uow.withoutTools = true
		_, err := h.uc.Create(context.Background(), baseCreateInput())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
	t.Run("nil_use_case_and_uow", func(t *testing.T) {
		var nilUseCase *UseCase
		_, err := nilUseCase.Create(context.Background(), baseCreateInput())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		err = nilUseCase.Save(context.Background(), DraftSaveInput{})
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		_, err = nilUseCase.Clone(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		err = nilUseCase.Delete(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)

		uc := NewUseCase(nil)
		err = uc.Delete(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
}

func TestIDGenerationFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		gen  func() (string, error)
	}{
		{"error", func() (string, error) { return "", errors.New("entropy unavailable") }},
		{"blank", func() (string, error) { return "   ", nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.uc.newID = tc.gen
			h.seedDraft(baseDraft("d1"))

			_, err := h.uc.Create(context.Background(), baseCreateInput())
			gatewayErr := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
			if strings.Contains(gatewayErr.Message, "entropy") {
				t.Fatalf("ID generation error leaked internals: %q", gatewayErr.Message)
			}
			_, err = h.uc.Clone(context.Background(), "d1")
			requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)

			if h.uow.withinCalls != 0 || h.backend.createCalls != 0 {
				t.Fatalf("ID failure touched repositories: within=%d create=%d", h.uow.withinCalls, h.backend.createCalls)
			}
			if len(h.backend.committed.drafts) != 1 {
				t.Fatalf("draft count = %d, want 1", len(h.backend.committed.drafts))
			}
		})
	}
}

func TestRandomIDProducesUniqueHexIDs(t *testing.T) {
	seen := make(map[string]struct{}, 16)
	for i := 0; i < 16; i++ {
		id, err := randomID()
		if err != nil {
			t.Fatalf("randomID() error = %v", err)
		}
		if len(id) != 32 {
			t.Fatalf("randomID() = %q (len %d), want 32 hex chars", id, len(id))
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("randomID() returned duplicate %q", id)
		}
		seen[id] = struct{}{}
	}
}

func TestContextCancellationAndDeadlineNoRetry(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()

	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"canceled", canceled, context.Canceled},
		{"deadline_exceeded", expired, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))

			_, err := h.uc.Create(tc.ctx, baseCreateInput())
			if !errors.Is(err, tc.want) {
				t.Fatalf("Create() error = %v, want %v", err, tc.want)
			}
			err = h.uc.Save(tc.ctx, DraftSaveInput{ID: "d1", Name: "newName"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Save() error = %v, want %v", err, tc.want)
			}
			_, err = h.uc.Clone(tc.ctx, "d1")
			if !errors.Is(err, tc.want) {
				t.Fatalf("Clone() error = %v, want %v", err, tc.want)
			}
			err = h.uc.Delete(tc.ctx, "d1")
			if !errors.Is(err, tc.want) {
				t.Fatalf("Delete() error = %v, want %v", err, tc.want)
			}
			if h.uow.withinCalls != 0 || h.backend.createCalls != 0 ||
				h.backend.updateCalls != 0 || h.backend.deleteCalls != 0 {
				t.Fatalf("canceled context touched repositories: within=%d create=%d update=%d delete=%d",
					h.uow.withinCalls, h.backend.createCalls, h.backend.updateCalls, h.backend.deleteCalls)
			}
		})
	}

	t.Run("canceled_inside_transaction_no_retry", func(t *testing.T) {
		h := newHarness()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onExists = func() { cancel() }

		_, err := h.uc.Create(ctx, baseCreateInput())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Create() error = %v, want context.Canceled", err)
		}
		if len(h.backend.existsCalls) != 1 {
			t.Fatalf("ExistsByName calls = %d, want exactly 1 (no retry)", len(h.backend.existsCalls))
		}
		if h.backend.createCalls != 0 {
			t.Fatalf("CreateDraft calls = %d, want 0", h.backend.createCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})

	t.Run("canceled_during_save_get_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onGet = func() { cancel() }

		err := h.uc.Save(ctx, DraftSaveInput{ID: "d1", Name: "newName"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Save() error = %v, want context.Canceled", err)
		}
		if h.backend.getCalls != 1 || h.backend.updateCalls != 0 {
			t.Fatalf("get=%d update=%d, want 1/0", h.backend.getCalls, h.backend.updateCalls)
		}
	})
}

// ---------------------------------------------------------------------------
// Static dependency boundary check.
// ---------------------------------------------------------------------------

func TestDesignPackageImportsAreNeutral(t *testing.T) {
	allowed := map[string]bool{
		"context":      true,
		"crypto/rand":  true,
		"encoding/hex": true,
		"errors":       true,
		"fmt":          true,
		"strings":      true,
		"time":         true,
		"github.com/api2mcp/gateway/internal/application/ports": true,
		"github.com/api2mcp/gateway/internal/domain":            true,
	}
	for _, file := range []string{"design.go", "inputs.go"} {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, imp := range parsed.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(path, "/adapter/") ||
				strings.Contains(path, "/ent") ||
				strings.HasPrefix(path, "entgo.io/") ||
				path == "net/http" ||
				strings.HasPrefix(path, "net/") ||
				strings.Contains(path, "modelcontextprotocol") {
				t.Errorf("%s imports forbidden dependency %q", file, path)
			}
			if !allowed[path] {
				t.Errorf("%s imports unexpected package %q", file, path)
			}
		}
	}
}
