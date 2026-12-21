package mapping

import (
	"context"
	"errors"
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
// In-memory fakes for ports.ToolRepository, mapping repositories, UnitOfWork.
// The fake UnitOfWork snapshots committed state at begin time and publishes it
// only on success, mirroring transaction rollback.
// ---------------------------------------------------------------------------

type fakeStore struct {
	drafts    map[string]domain.ToolDraft
	published map[string][]domain.PublishedToolVersion
	params    map[string][]domain.ParameterMapping
	outputs   map[string][]domain.OutputMapping
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		drafts:    make(map[string]domain.ToolDraft),
		published: make(map[string][]domain.PublishedToolVersion),
		params:    make(map[string][]domain.ParameterMapping),
		outputs:   make(map[string][]domain.OutputMapping),
	}
}

func (s *fakeStore) clone() *fakeStore {
	out := newFakeStore()
	for id, draft := range s.drafts {
		copied := draft
		if draft.InputSchema != nil {
			copied.InputSchema = domain.JSONSchemaObject(cloneStringAnyMap(map[string]any(draft.InputSchema)))
		}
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
	for id, ms := range s.params {
		out.params[id] = cloneParameterMappings(ms)
	}
	for id, ms := range s.outputs {
		copied := make([]domain.OutputMapping, len(ms))
		copy(copied, ms)
		out.outputs[id] = copied
	}
	return out
}

type fakeBackend struct {
	committed *fakeStore

	getErr             error
	getNil             bool
	paramReplaceErr    error
	outputReplaceErr   error
	commitErr          error
	onGet              func()
	onParamReplace     func()
	onOutputReplace    func()
	getCalls           int
	paramReplaceCalls  int
	outputReplaceCalls int
	publishedWrites    int
}

type fakeTools struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.ToolRepository = (*fakeTools)(nil)

func (r *fakeTools) CreateDraft(context.Context, *domain.ToolDraft) error {
	return errors.New("fake: CreateDraft is not used")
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
	if draft.InputSchema != nil {
		copied.InputSchema = domain.JSONSchemaObject(cloneStringAnyMap(map[string]any(draft.InputSchema)))
	}
	return &copied, nil
}

func (r *fakeTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return nil, 0, errors.New("fake: ListDrafts is not used")
}

func (r *fakeTools) UpdateDraft(context.Context, *domain.ToolDraft) error {
	return errors.New("fake: UpdateDraft is not used")
}

func (r *fakeTools) DeleteDraft(context.Context, string) error {
	return errors.New("fake: DeleteDraft is not used")
}

func (r *fakeTools) ExistsByName(context.Context, string, string) (bool, error) {
	return false, errors.New("fake: ExistsByName is not used")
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
	if err := ctx.Err(); err != nil {
		return nil, err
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

func (r *fakeTools) References(context.Context, string) ([]ports.Reference, error) {
	return nil, nil
}

type fakeParamRepo struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.ParameterMappingRepository = (*fakeParamRepo)(nil)

func (r *fakeParamRepo) List(ctx context.Context, draftID string) ([]domain.ParameterMapping, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return cloneParameterMappings(r.store.params[draftID]), nil
}

func (r *fakeParamRepo) Replace(ctx context.Context, draftID string, ms []domain.ParameterMapping) error {
	r.backend.paramReplaceCalls++
	if r.backend.onParamReplace != nil {
		r.backend.onParamReplace()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.paramReplaceErr != nil {
		return r.backend.paramReplaceErr
	}
	r.store.params[draftID] = cloneParameterMappings(ms)
	return nil
}

type fakeOutputRepo struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.OutputMappingRepository = (*fakeOutputRepo)(nil)

func (r *fakeOutputRepo) List(ctx context.Context, draftID string) ([]domain.OutputMapping, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source := r.store.outputs[draftID]
	out := make([]domain.OutputMapping, len(source))
	copy(out, source)
	return out, nil
}

func (r *fakeOutputRepo) Replace(ctx context.Context, draftID string, ms []domain.OutputMapping) error {
	r.backend.outputReplaceCalls++
	if r.backend.onOutputReplace != nil {
		r.backend.onOutputReplace()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.outputReplaceErr != nil {
		return r.backend.outputReplaceErr
	}
	copied := make([]domain.OutputMapping, len(ms))
	copy(copied, ms)
	r.store.outputs[draftID] = copied
	return nil
}

type fakeUoW struct {
	backend *fakeBackend

	withoutTools   bool
	withoutParams  bool
	withoutOutputs bool
	withinErr      error
	withinCalls    int
	commitCalls    int
	rollbackCalls  int
}

var _ ports.UnitOfWork = (*fakeUoW)(nil)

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
	if !u.withoutParams {
		repos.ParameterMappings = &fakeParamRepo{backend: u.backend, store: tx}
	}
	if !u.withoutOutputs {
		repos.OutputMappings = &fakeOutputRepo{backend: u.backend, store: tx}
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

// ---------------------------------------------------------------------------
// Harness and helpers.
// ---------------------------------------------------------------------------

type harness struct {
	backend *fakeBackend
	uow     *fakeUoW
	uc      *UseCase
}

var fixedNow = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func newHarness() *harness {
	backend := &fakeBackend{committed: newFakeStore()}
	uow := &fakeUoW{backend: backend}
	return &harness{backend: backend, uow: uow, uc: NewUseCase(uow)}
}

func (h *harness) seedDraft(draft domain.ToolDraft) {
	h.backend.committed.drafts[draft.ID] = draft
}

func (h *harness) seedParams(draftID string, ms []domain.ParameterMapping) {
	h.backend.committed.params[draftID] = cloneParameterMappings(ms)
}

func (h *harness) seedOutputs(draftID string, ms []domain.OutputMapping) {
	copied := make([]domain.OutputMapping, len(ms))
	copy(copied, ms)
	h.backend.committed.outputs[draftID] = copied
}

func (h *harness) seedPublished(draftID string, versions []domain.PublishedToolVersion) {
	copied := make([]domain.PublishedToolVersion, len(versions))
	for i, version := range versions {
		copied[i] = version
		copied[i].Snapshot = version.Snapshot.Clone()
	}
	h.backend.committed.published[draftID] = copied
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

func strPtr(s string) *string { return &s }

func validParameterMappings() []domain.ParameterMapping {
	return []domain.ParameterMapping{
		{
			Name:        "petId",
			RenamedTo:   "id",
			Type:        "integer",
			Required:    true,
			Location:    domain.LocationPath,
			TargetField: "petId",
		},
		{
			Name:        "owner",
			Type:        "string",
			Location:    domain.LocationPath,
			TargetField: "owner",
		},
		{
			Name:         "limit",
			Type:         "integer",
			DefaultValue: 10,
			EnumValues:   []any{10, 20},
			Location:     domain.LocationQuery,
			TargetField:  "limit",
		},
		{
			Name:         "lang",
			Type:         "string",
			DefaultValue: "en",
			Location:     domain.LocationHeader,
			TargetField:  "Accept-Language",
			Hidden:       true,
		},
		{
			Name:            "tenantKey",
			Type:            "string",
			Location:        domain.LocationHeader,
			TargetField:     "X-Tenant-Key",
			Hidden:          true,
			CredentialRefID: strPtr("cred_01"),
		},
		{
			Name:        "payload",
			RenamedTo:   "body",
			Type:        "object",
			Location:    domain.LocationBody,
			TargetField: "data.items[].name",
		},
	}
}

func validOutputMappings() []domain.OutputMapping {
	return []domain.OutputMapping{
		{FieldPath: "id", NewName: "id"},
		{FieldPath: "data.name", NewName: "name"},
		{FieldPath: "data.items[].name", NewName: "names"},
		{FieldPath: "internalId", NewName: "internalId", Hidden: true},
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
// SaveParams happy paths.
// ---------------------------------------------------------------------------

func TestSaveParamsSuccessFourLocationsAndHiddenValues(t *testing.T) {
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	ms := validParameterMappings()

	if err := h.uc.SaveParams(context.Background(), "d1", ms); err != nil {
		t.Fatalf("SaveParams() error = %v", err)
	}
	if h.uow.withinCalls != 1 || h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
		t.Fatalf("uow within=%d commit=%d rollback=%d", h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
	}
	if h.backend.getCalls != 1 || h.backend.paramReplaceCalls != 1 {
		t.Fatalf("get=%d replace=%d, want 1/1", h.backend.getCalls, h.backend.paramReplaceCalls)
	}
	if h.backend.publishedWrites != 0 {
		t.Fatalf("publishedWrites = %d, want 0", h.backend.publishedWrites)
	}
	stored, ok := h.backend.committed.params["d1"]
	if !ok {
		t.Fatal("saved parameter mappings are missing from the committed store")
	}
	if !reflect.DeepEqual(stored, ms) {
		t.Fatalf("stored mappings = %+v, want %+v", stored, ms)
	}
	draft := h.backend.committed.drafts["d1"]
	if !reflect.DeepEqual(draft, baseDraft("d1")) {
		t.Fatalf("SaveParams modified the tool draft: %+v", draft)
	}

	// The credential placeholder is stored as an identifier only; no value is
	// parsed, resolved or added anywhere.
	if stored[4].CredentialRefID == nil || *stored[4].CredentialRefID != "cred_01" {
		t.Fatalf("credential placeholder = %v, want cred_01", stored[4].CredentialRefID)
	}
}

func TestSaveParamsAcceptsAllValidCredentialRefIDs(t *testing.T) {
	for _, ref := range []string{"a", "cred_01", "abc-123", "A1_-", strings.Repeat("a", 64)} {
		t.Run(ref, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))
			ms := []domain.ParameterMapping{{
				Name:            "tenantKey",
				Location:        domain.LocationHeader,
				TargetField:     "X-Tenant-Key",
				Hidden:          true,
				CredentialRefID: strPtr(ref),
			}}
			if err := h.uc.SaveParams(context.Background(), "d1", ms); err != nil {
				t.Fatalf("SaveParams() ref %q error = %v", ref, err)
			}
		})
	}
}

func TestSaveParamsEmptyListClears(t *testing.T) {
	for _, tc := range []struct {
		name string
		ms   []domain.ParameterMapping
	}{
		{"nil_slice", nil},
		{"empty_slice", []domain.ParameterMapping{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))
			h.seedParams("d1", validParameterMappings())

			if err := h.uc.SaveParams(context.Background(), "d1", tc.ms); err != nil {
				t.Fatalf("SaveParams() error = %v", err)
			}
			if h.backend.paramReplaceCalls != 1 {
				t.Fatalf("Replace calls = %d, want 1", h.backend.paramReplaceCalls)
			}
			if got := h.backend.committed.params["d1"]; len(got) != 0 {
				t.Fatalf("stored mappings = %+v, want cleared", got)
			}
			if h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
				t.Fatalf("uow commit=%d rollback=%d", h.uow.commitCalls, h.uow.rollbackCalls)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// SaveParams validation table.
// ---------------------------------------------------------------------------

func TestSaveParamsValidationTable(t *testing.T) {
	validRef := "cred_01"
	cases := []struct {
		name       string
		mappings   []domain.ParameterMapping
		wantCode   string
		wantDetail string
		wantSubstr string
	}{
		{
			name:       "missing_name",
			mappings:   []domain.ParameterMapping{{Location: domain.LocationQuery, TargetField: "q"}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name:       "blank_name",
			mappings:   []domain.ParameterMapping{{Name: "   ", Location: domain.LocationQuery, TargetField: "q"}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].name",
		},
		{
			name:       "cookie_location",
			mappings:   []domain.ParameterMapping{{Name: "session", Location: domain.ParameterLocation("cookie"), TargetField: "session"}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name:       "empty_location",
			mappings:   []domain.ParameterMapping{{Name: "q", Location: domain.ParameterLocation(""), TargetField: "q"}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name:       "missing_target_field",
			mappings:   []domain.ParameterMapping{{Name: "q", Location: domain.LocationQuery}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name:       "blank_target_field",
			mappings:   []domain.ParameterMapping{{Name: "q", Location: domain.LocationQuery, TargetField: "  "}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "credential_ref_empty_string",
			mappings: []domain.ParameterMapping{{
				Name: "key", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, CredentialRefID: strPtr(""),
			}},
			wantCode:   domain.CodeInvalidCredentialRef,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name: "credential_ref_illegal_chars",
			mappings: []domain.ParameterMapping{{
				Name: "key", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, CredentialRefID: strPtr("bad id!"),
			}},
			wantCode:   domain.CodeInvalidCredentialRef,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name: "credential_ref_too_long",
			mappings: []domain.ParameterMapping{{
				Name: "key", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, CredentialRefID: strPtr(strings.Repeat("a", 65)),
			}},
			wantCode:   domain.CodeInvalidCredentialRef,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name: "credential_ref_dot",
			mappings: []domain.ParameterMapping{{
				Name: "key", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, CredentialRefID: strPtr("cred.01"),
			}},
			wantCode:   domain.CodeInvalidCredentialRef,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name: "hidden_sensitive_name_authorization",
			mappings: []domain.ParameterMapping{{
				Name: "Authorization", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, CredentialRefID: &validRef,
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].name",
		},
		{
			name: "hidden_sensitive_name_cookie",
			mappings: []domain.ParameterMapping{{
				Name: "Cookie", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, CredentialRefID: &validRef,
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].name",
		},
		{
			name: "hidden_sensitive_target_x_api_key",
			mappings: []domain.ParameterMapping{{
				Name: "tenantKey", Location: domain.LocationHeader, TargetField: "X-API-Key",
				Hidden: true, CredentialRefID: &validRef,
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "hidden_without_value_or_placeholder",
			mappings: []domain.ParameterMapping{{
				Name: "lang", Location: domain.LocationHeader, TargetField: "Accept-Language", Hidden: true,
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].hidden",
		},
		{
			name: "hidden_fixed_value_and_credential_ref",
			mappings: []domain.ParameterMapping{{
				Name: "key", Location: domain.LocationHeader, TargetField: "X-Tenant-Key",
				Hidden: true, DefaultValue: "fixed", CredentialRefID: &validRef,
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0]",
		},
		{
			name: "illegal_header_name_space",
			mappings: []domain.ParameterMapping{{
				Name: "lang", Location: domain.LocationHeader, TargetField: "Bad Header",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "illegal_header_name_colon",
			mappings: []domain.ParameterMapping{{
				Name: "lang", Location: domain.LocationHeader, TargetField: "X-Bad:Name",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "illegal_path_variable_slash",
			mappings: []domain.ParameterMapping{{
				Name: "id", Location: domain.LocationPath, TargetField: "a/b",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "illegal_path_variable_braces",
			mappings: []domain.ParameterMapping{{
				Name: "id", Location: domain.LocationPath, TargetField: "{id}",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "illegal_query_target",
			mappings: []domain.ParameterMapping{{
				Name: "q", Location: domain.LocationQuery, TargetField: "bad query",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "illegal_body_path_expression",
			mappings: []domain.ParameterMapping{{
				Name: "payload", Location: domain.LocationBody, TargetField: "data[?(@.id)]",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "illegal_body_path_empty_segment",
			mappings: []domain.ParameterMapping{{
				Name: "payload", Location: domain.LocationBody, TargetField: "data..name",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].target_field",
		},
		{
			name: "unsupported_type",
			mappings: []domain.ParameterMapping{{
				Name: "q", Type: "function", Location: domain.LocationQuery, TargetField: "q",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].type",
		},
		{
			name: "blank_renamed_to",
			mappings: []domain.ParameterMapping{{
				Name: "q", RenamedTo: "  ", Location: domain.LocationQuery, TargetField: "q",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].renamed_to",
		},
		{
			name: "illegal_renamed_to",
			mappings: []domain.ParameterMapping{{
				Name: "q", RenamedTo: "bad name", Location: domain.LocationQuery, TargetField: "q",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].renamed_to",
		},
		{
			name: "duplicate_parameter_name",
			mappings: []domain.ParameterMapping{
				{Name: "q", Location: domain.LocationQuery, TargetField: "q"},
				{Name: "q", Location: domain.LocationQuery, TargetField: "q2"},
			},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[1].name",
		},
		{
			name: "duplicate_effective_parameter_name",
			mappings: []domain.ParameterMapping{
				{Name: "petId", RenamedTo: "id", Location: domain.LocationPath, TargetField: "petId"},
				{Name: "otherId", RenamedTo: "id", Location: domain.LocationQuery, TargetField: "id"},
			},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[1].renamed_to",
		},
		{
			name: "duplicate_path_variable",
			mappings: []domain.ParameterMapping{
				{Name: "id", Location: domain.LocationPath, TargetField: "petId"},
				{Name: "petId", Location: domain.LocationPath, TargetField: "petId"},
			},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[1].target_field",
			wantSubstr: "same path variable",
		},
		{
			name: "sensitive_default_bearer",
			mappings: []domain.ParameterMapping{{
				Name: "q", Location: domain.LocationQuery, TargetField: "q",
				DefaultValue: "Bearer SECRET_TOKEN_0105",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].default_value",
		},
		{
			name: "sensitive_default_sentinel",
			mappings: []domain.ParameterMapping{{
				Name: "q", Location: domain.LocationQuery, TargetField: "q",
				DefaultValue: "SECRET_KEY_0105",
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].default_value",
		},
		{
			name: "sensitive_enum_pair",
			mappings: []domain.ParameterMapping{{
				Name: "q", Location: domain.LocationQuery, TargetField: "q",
				EnumValues: []any{"ok", "password=hunter2"},
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].enum_values",
		},
		{
			name: "sensitive_nested_default_map",
			mappings: []domain.ParameterMapping{{
				Name: "q", Location: domain.LocationQuery, TargetField: "q",
				DefaultValue: map[string]any{"nested": map[string]any{"password": "hunter2"}},
			}},
			wantCode:   domain.CodeUnsupportedMapping,
			wantDetail: "parameter_mappings[0].default_value",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))
			h.seedParams("d1", validParameterMappings())
			before := cloneParameterMappings(h.backend.committed.params["d1"])

			err := h.uc.SaveParams(context.Background(), "d1", tc.mappings)
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, tc.wantCode)
			requireFieldDetail(t, gatewayErr, tc.wantDetail, tc.wantSubstr)
			if tc.wantCode == domain.CodeInvalidCredentialRef {
				if strings.Contains(gatewayErr.Message, "bad id") || strings.Contains(gatewayErr.Message, "cred.01") {
					t.Fatalf("error message leaks credential ref value: %q", gatewayErr.Message)
				}
			}
			if h.backend.paramReplaceCalls != 0 {
				t.Fatalf("Replace called %d times, want 0", h.backend.paramReplaceCalls)
			}
			if h.backend.getCalls != 0 || h.uow.withinCalls != 0 {
				t.Fatalf("validation failure touched repositories: get=%d within=%d", h.backend.getCalls, h.uow.withinCalls)
			}
			if !reflect.DeepEqual(h.backend.committed.params["d1"], before) {
				t.Fatal("validation failure modified committed mappings")
			}
		})
	}
}

func TestSaveParamsMissingDraftIDRejected(t *testing.T) {
	for _, id := range []string{"", "   "} {
		h := newHarness()
		err := h.uc.SaveParams(context.Background(), id, validParameterMappings())
		gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
		requireFieldDetail(t, gatewayErr, "id", "")
		if h.uow.withinCalls != 0 {
			t.Fatal("blank draft id opened a transaction")
		}
	}
}

// ---------------------------------------------------------------------------
// SaveParams draft state, isolation, transaction and errors.
// ---------------------------------------------------------------------------

func TestSaveParamsRejectsNonDraftStatus(t *testing.T) {
	for _, status := range []domain.ToolStatus{domain.ToolStatusPublished, domain.ToolStatusDisabled} {
		t.Run(string(status), func(t *testing.T) {
			h := newHarness()
			draft := baseDraft("d1")
			draft.Status = status
			h.seedDraft(draft)
			h.seedParams("d1", validParameterMappings())
			before := cloneParameterMappings(h.backend.committed.params["d1"])

			err := h.uc.SaveParams(context.Background(), "d1", []domain.ParameterMapping{{
				Name: "q", Location: domain.LocationQuery, TargetField: "q",
			}})
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeResourceImmutable)
			requireFieldDetail(t, gatewayErr, "status", "")
			if h.backend.paramReplaceCalls != 0 {
				t.Fatalf("Replace called %d times, want 0", h.backend.paramReplaceCalls)
			}
			if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
				t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
			}
			if !reflect.DeepEqual(h.backend.committed.params["d1"], before) {
				t.Fatal("rejected save modified committed mappings")
			}
		})
	}
}

func TestSaveParamsDraftNotFoundAndNilDraft(t *testing.T) {
	t.Run("missing_draft", func(t *testing.T) {
		h := newHarness()
		err := h.uc.SaveParams(context.Background(), "missing", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
		if h.backend.paramReplaceCalls != 0 {
			t.Fatal("Replace called for missing draft")
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
	t.Run("nil_draft", func(t *testing.T) {
		h := newHarness()
		h.backend.getNil = true
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
		if h.backend.paramReplaceCalls != 0 {
			t.Fatal("Replace called for nil draft")
		}
	})
	t.Run("repository_not_found_is_translated", func(t *testing.T) {
		h := newHarness()
		h.backend.getErr = domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		gatewayErr := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
		if gatewayErr.Message != "tool draft not found" {
			t.Fatalf("message = %q, want tool draft not found", gatewayErr.Message)
		}
	})
	t.Run("unexpected_get_error_normalized", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.getErr = errors.New("dial tcp secret-host:5432: connection refused")
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		gatewayErr := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if strings.Contains(gatewayErr.Message, "secret-host") || strings.Contains(gatewayErr.Message, "connection refused") {
			t.Fatalf("normalized message leaks repository details: %q", gatewayErr.Message)
		}
		if h.backend.paramReplaceCalls != 0 || h.uow.rollbackCalls != 1 {
			t.Fatalf("replace=%d rollback=%d", h.backend.paramReplaceCalls, h.uow.rollbackCalls)
		}
	})
}

func TestSaveParamsDoesNotAffectPublishedVersions(t *testing.T) {
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	oldRef := "old_ref"
	version := domain.PublishedToolVersion{
		ID:        "p1",
		ToolID:    "d1",
		Version:   1,
		CreatedAt: fixedNow.Add(-time.Hour),
		Snapshot: domain.ToolSnapshot{
			Name:        "getPet",
			Description: "published v1",
			InputSchema: domain.JSONSchemaObject{"type": "object"},
			ParameterMappings: []domain.ParameterMapping{{
				Name: "id", Location: domain.LocationPath, TargetField: "id", Hidden: true, CredentialRefID: &oldRef,
			}},
			OutputMappings: []domain.OutputMapping{{FieldPath: "data.password", NewName: "password", Hidden: true, Sensitive: true}},
		},
	}
	h.seedPublished("d1", []domain.PublishedToolVersion{version})
	before := h.backend.committed.published["d1"][0].Snapshot.Clone()

	if err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings()); err != nil {
		t.Fatalf("SaveParams() error = %v", err)
	}
	if err := h.uc.SaveOutput(context.Background(), "d1", validOutputMappings()); err != nil {
		t.Fatalf("SaveOutput() error = %v", err)
	}
	if h.backend.publishedWrites != 0 {
		t.Fatalf("publishedWrites = %d, want 0", h.backend.publishedWrites)
	}
	after := h.backend.committed.published["d1"]
	if len(after) != 1 {
		t.Fatalf("published versions = %d, want 1", len(after))
	}
	if !reflect.DeepEqual(after[0].Snapshot, before) {
		t.Fatalf("published snapshot changed: %+v", after[0].Snapshot)
	}
	if !after[0].CreatedAt.Equal(version.CreatedAt) {
		t.Fatal("published version metadata changed")
	}
}

func TestSaveParamsRepositoryFailuresRollback(t *testing.T) {
	t.Run("replace_failure", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.seedParams("d1", validParameterMappings())
		before := cloneParameterMappings(h.backend.committed.params["d1"])
		h.backend.paramReplaceErr = errors.New("write failed")

		err := h.uc.SaveParams(context.Background(), "d1", []domain.ParameterMapping{{Name: "q", Location: domain.LocationQuery, TargetField: "q"}})
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if !reflect.DeepEqual(h.backend.committed.params["d1"], before) {
			t.Fatal("replace failure modified committed mappings")
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
	t.Run("commit_failure", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.commitErr = errors.New("commit failed")

		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if len(h.backend.committed.params["d1"]) != 0 {
			t.Fatal("commit failure left committed mappings")
		}
		if h.uow.rollbackCalls != 1 {
			t.Fatalf("rollbackCalls = %d, want 1", h.uow.rollbackCalls)
		}
	})
	t.Run("within_failure", func(t *testing.T) {
		h := newHarness()
		h.uow.withinErr = errors.New("begin failed")
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
	t.Run("missing_tools_repository", func(t *testing.T) {
		h := newHarness()
		h.uow.withoutTools = true
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
	t.Run("missing_parameter_mapping_repository", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.uow.withoutParams = true
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
	t.Run("authoritative_repository_error_preserved", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.paramReplaceErr = domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable; verify database connectivity and retry")
		err := h.uc.SaveParams(context.Background(), "d1", validParameterMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
	})
}

// ---------------------------------------------------------------------------
// SaveOutput happy paths.
// ---------------------------------------------------------------------------

func TestSaveOutputSuccessAndNestedArrayPath(t *testing.T) {
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	ms := validOutputMappings()
	ms = append(ms, domain.OutputMapping{FieldPath: "$.data.meta.owner", NewName: "owner"})

	if err := h.uc.SaveOutput(context.Background(), "d1", ms); err != nil {
		t.Fatalf("SaveOutput() error = %v", err)
	}
	if h.uow.withinCalls != 1 || h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
		t.Fatalf("uow within=%d commit=%d rollback=%d", h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
	}
	if h.backend.getCalls != 1 || h.backend.outputReplaceCalls != 1 {
		t.Fatalf("get=%d replace=%d, want 1/1", h.backend.getCalls, h.backend.outputReplaceCalls)
	}
	stored := h.backend.committed.outputs["d1"]
	if !reflect.DeepEqual(stored, ms) {
		t.Fatalf("stored output mappings = %+v, want %+v", stored, ms)
	}
	if h.backend.publishedWrites != 0 {
		t.Fatalf("publishedWrites = %d, want 0", h.backend.publishedWrites)
	}
}

func TestSaveOutputSensitiveFieldsDefaultHidden(t *testing.T) {
	cases := []domain.OutputMapping{
		{FieldPath: "password", NewName: "password", Hidden: false, Sensitive: false},
		{FieldPath: "data.accessToken", NewName: "accessToken", Hidden: false, Sensitive: false},
		{FieldPath: "headers.Authorization", NewName: "auth", Hidden: false, Sensitive: false},
		{FieldPath: "data.api_key", NewName: "apiKey", Hidden: false, Sensitive: false},
		{FieldPath: "data.internalId", NewName: "internalId", Hidden: false, Sensitive: true},
		{FieldPath: "data.name", NewName: "name", Hidden: false, Sensitive: false},
	}
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	input := make([]domain.OutputMapping, len(cases))
	copy(input, cases)

	if err := h.uc.SaveOutput(context.Background(), "d1", input); err != nil {
		t.Fatalf("SaveOutput() error = %v", err)
	}
	// Caller input slice must not be mutated by normalization.
	for i, original := range cases {
		if input[i] != original {
			t.Fatalf("SaveOutput mutated caller input at %d: %+v, want %+v", i, input[i], original)
		}
	}
	stored := h.backend.committed.outputs["d1"]
	if len(stored) != len(cases) {
		t.Fatalf("stored count = %d, want %d", len(stored), len(cases))
	}
	for i := 0; i < len(cases)-1; i++ {
		if !stored[i].Hidden {
			t.Fatalf("sensitive mapping %q was not default-hidden: %+v", stored[i].FieldPath, stored[i])
		}
		if !stored[i].Sensitive {
			t.Fatalf("sensitive mapping %q was not marked sensitive: %+v", stored[i].FieldPath, stored[i])
		}
	}
	last := stored[len(stored)-1]
	if last.Hidden || last.Sensitive {
		t.Fatalf("non-sensitive mapping was changed: %+v", last)
	}
}

func TestSaveOutputEmptyListClears(t *testing.T) {
	for _, tc := range []struct {
		name string
		ms   []domain.OutputMapping
	}{
		{"nil_slice", nil},
		{"empty_slice", []domain.OutputMapping{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))
			h.seedOutputs("d1", validOutputMappings())

			if err := h.uc.SaveOutput(context.Background(), "d1", tc.ms); err != nil {
				t.Fatalf("SaveOutput() error = %v", err)
			}
			if h.backend.outputReplaceCalls != 1 {
				t.Fatalf("Replace calls = %d, want 1", h.backend.outputReplaceCalls)
			}
			if got := h.backend.committed.outputs["d1"]; len(got) != 0 {
				t.Fatalf("stored output mappings = %+v, want cleared", got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// SaveOutput validation table.
// ---------------------------------------------------------------------------

func TestSaveOutputValidationTable(t *testing.T) {
	longPath := strings.Repeat("a", maxOutputPathLength+1)
	deepPath := strings.Repeat("a.", maxOutputPathDepth) + "a"
	cases := []struct {
		name       string
		mappings   []domain.OutputMapping
		wantDetail string
		wantSubstr string
	}{
		{
			name:       "empty_field_path",
			mappings:   []domain.OutputMapping{{NewName: "id"}},
			wantDetail: "output_mappings[0]",
		},
		{
			name:       "only_root_dollar",
			mappings:   []domain.OutputMapping{{FieldPath: "$", NewName: "id"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "leading_whitespace",
			mappings:   []domain.OutputMapping{{FieldPath: " id"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "trailing_whitespace",
			mappings:   []domain.OutputMapping{{FieldPath: "id "}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "empty_segment_double_dot",
			mappings:   []domain.OutputMapping{{FieldPath: "data..name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "recursive_descent",
			mappings:   []domain.OutputMapping{{FieldPath: "$..name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "leading_dot",
			mappings:   []domain.OutputMapping{{FieldPath: ".data"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "trailing_dot",
			mappings:   []domain.OutputMapping{{FieldPath: "data."}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "numeric_index_jsonpath",
			mappings:   []domain.OutputMapping{{FieldPath: "data.items[0].name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "wildcard_jsonpath",
			mappings:   []domain.OutputMapping{{FieldPath: "data.items[*].name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "filter_expression",
			mappings:   []domain.OutputMapping{{FieldPath: "data.items[?(@.id)].name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "jmespath_function",
			mappings:   []domain.OutputMapping{{FieldPath: "length(data)"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "script_expression",
			mappings:   []domain.OutputMapping{{FieldPath: "`data.name`"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "operator_expression",
			mappings:   []domain.OutputMapping{{FieldPath: "data|name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "space_in_path",
			mappings:   []domain.OutputMapping{{FieldPath: "data name"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "double_array_suffix",
			mappings:   []domain.OutputMapping{{FieldPath: "data.items[][]"}},
			wantDetail: "output_mappings[0].field_path",
		},
		{
			name:       "path_too_long",
			mappings:   []domain.OutputMapping{{FieldPath: longPath}},
			wantDetail: "output_mappings[0].field_path",
			wantSubstr: "too long",
		},
		{
			name:       "path_too_deep",
			mappings:   []domain.OutputMapping{{FieldPath: deepPath}},
			wantDetail: "output_mappings[0].field_path",
			wantSubstr: "depth",
		},
		{
			name:       "duplicate_field_path",
			mappings:   []domain.OutputMapping{{FieldPath: "id", NewName: "id"}, {FieldPath: "$.id", NewName: "otherId"}},
			wantDetail: "output_mappings[1].field_path",
		},
		{
			name:       "duplicate_new_name",
			mappings:   []domain.OutputMapping{{FieldPath: "id", NewName: "value"}, {FieldPath: "name", NewName: "value"}},
			wantDetail: "output_mappings[1].new_name",
		},
		{
			name:       "duplicate_effective_name",
			mappings:   []domain.OutputMapping{{FieldPath: "data.name", NewName: ""}, {FieldPath: "other", NewName: "name"}},
			wantDetail: "output_mappings[1].new_name",
		},
		{
			name:       "blank_new_name",
			mappings:   []domain.OutputMapping{{FieldPath: "id", NewName: "  "}},
			wantDetail: "output_mappings[0].new_name",
		},
		{
			name:       "invalid_new_name",
			mappings:   []domain.OutputMapping{{FieldPath: "id", NewName: "bad name"}},
			wantDetail: "output_mappings[0].new_name",
		},
		{
			name:       "invalid_new_name_expression",
			mappings:   []domain.OutputMapping{{FieldPath: "id", NewName: "length(id)"}},
			wantDetail: "output_mappings[0].new_name",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedDraft(baseDraft("d1"))
			h.seedOutputs("d1", validOutputMappings())
			before := append([]domain.OutputMapping(nil), h.backend.committed.outputs["d1"]...)

			err := h.uc.SaveOutput(context.Background(), "d1", tc.mappings)
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeUnsupportedMapping)
			requireFieldDetail(t, gatewayErr, tc.wantDetail, tc.wantSubstr)
			if h.backend.outputReplaceCalls != 0 {
				t.Fatalf("Replace called %d times, want 0", h.backend.outputReplaceCalls)
			}
			if h.uow.withinCalls != 0 || h.backend.getCalls != 0 {
				t.Fatalf("validation failure touched repositories: within=%d get=%d", h.uow.withinCalls, h.backend.getCalls)
			}
			if !reflect.DeepEqual(h.backend.committed.outputs["d1"], before) {
				t.Fatal("validation failure modified committed output mappings")
			}
		})
	}
}

func TestSaveOutputMissingDraftIDRejected(t *testing.T) {
	h := newHarness()
	err := h.uc.SaveOutput(context.Background(), "  ", validOutputMappings())
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
	requireFieldDetail(t, gatewayErr, "id", "")
	if h.uow.withinCalls != 0 {
		t.Fatal("blank draft id opened a transaction")
	}
}

func TestParseFieldPathAcceptedForms(t *testing.T) {
	cases := []struct {
		path     string
		wantNorm string
		depth    int
	}{
		{"id", "id", 1},
		{"data.name", "data.name", 2},
		{"data.items[].name", "data.items[].name", 3},
		{"$.data.items[].name", "data.items[].name", 3},
		{"a-b_c", "a-b_c", 1},
	}
	for _, tc := range cases {
		segments, normalized, err := parseFieldPath(tc.path)
		if err != nil {
			t.Fatalf("parseFieldPath(%q) error = %v", tc.path, err)
		}
		if normalized != tc.wantNorm {
			t.Fatalf("parseFieldPath(%q) normalized = %q, want %q", tc.path, normalized, tc.wantNorm)
		}
		if len(segments) != tc.depth {
			t.Fatalf("parseFieldPath(%q) depth = %d, want %d", tc.path, len(segments), tc.depth)
		}
	}
}

// ---------------------------------------------------------------------------
// SaveOutput draft state, isolation, transaction and errors.
// ---------------------------------------------------------------------------

func TestSaveOutputRejectsNonDraftStatus(t *testing.T) {
	for _, status := range []domain.ToolStatus{domain.ToolStatusPublished, domain.ToolStatusDisabled} {
		t.Run(string(status), func(t *testing.T) {
			h := newHarness()
			draft := baseDraft("d1")
			draft.Status = status
			h.seedDraft(draft)
			h.seedOutputs("d1", validOutputMappings())

			err := h.uc.SaveOutput(context.Background(), "d1", validOutputMappings())
			requireGatewayError(t, err, domain.CategoryValidation, domain.CodeResourceImmutable)
			if h.backend.outputReplaceCalls != 0 {
				t.Fatalf("Replace called %d times, want 0", h.backend.outputReplaceCalls)
			}
			if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
				t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
			}
		})
	}
}

func TestSaveOutputDraftNotFoundAndNilDraft(t *testing.T) {
	h := newHarness()
	err := h.uc.SaveOutput(context.Background(), "missing", validOutputMappings())
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
	if h.backend.outputReplaceCalls != 0 {
		t.Fatal("Replace called for missing draft")
	}

	h2 := newHarness()
	h2.backend.getNil = true
	err = h2.uc.SaveOutput(context.Background(), "d1", validOutputMappings())
	requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
	if h2.backend.outputReplaceCalls != 0 {
		t.Fatal("Replace called for nil draft")
	}
}

func TestSaveOutputRepositoryFailuresRollback(t *testing.T) {
	t.Run("replace_failure", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.seedOutputs("d1", validOutputMappings())
		before := append([]domain.OutputMapping(nil), h.backend.committed.outputs["d1"]...)
		h.backend.outputReplaceErr = errors.New("write failed")

		err := h.uc.SaveOutput(context.Background(), "d1", []domain.OutputMapping{{FieldPath: "id", NewName: "id"}})
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if !reflect.DeepEqual(h.backend.committed.outputs["d1"], before) {
			t.Fatal("replace failure modified committed output mappings")
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
	t.Run("commit_failure", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.commitErr = errors.New("commit failed")

		err := h.uc.SaveOutput(context.Background(), "d1", validOutputMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if len(h.backend.committed.outputs["d1"]) != 0 {
			t.Fatal("commit failure left committed output mappings")
		}
		if h.uow.rollbackCalls != 1 {
			t.Fatalf("rollbackCalls = %d, want 1", h.uow.rollbackCalls)
		}
	})
	t.Run("missing_tools_repository", func(t *testing.T) {
		h := newHarness()
		h.uow.withoutTools = true
		err := h.uc.SaveOutput(context.Background(), "d1", validOutputMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
	t.Run("missing_output_mapping_repository", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.uow.withoutOutputs = true
		err := h.uc.SaveOutput(context.Background(), "d1", validOutputMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
	t.Run("authoritative_error_preserved", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		h.backend.outputReplaceErr = domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable; verify database connectivity and retry")
		err := h.uc.SaveOutput(context.Background(), "d1", validOutputMappings())
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
	})
}

// ---------------------------------------------------------------------------
// Context cancellation, deadline, defensive nil paths and deep copies.
// ---------------------------------------------------------------------------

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

			if err := h.uc.SaveParams(tc.ctx, "d1", validParameterMappings()); !errors.Is(err, tc.want) {
				t.Fatalf("SaveParams() error = %v, want %v", err, tc.want)
			}
			if err := h.uc.SaveOutput(tc.ctx, "d1", validOutputMappings()); !errors.Is(err, tc.want) {
				t.Fatalf("SaveOutput() error = %v, want %v", err, tc.want)
			}
			if h.uow.withinCalls != 0 || h.backend.getCalls != 0 ||
				h.backend.paramReplaceCalls != 0 || h.backend.outputReplaceCalls != 0 {
				t.Fatalf("canceled context touched repositories: within=%d get=%d pReplace=%d oReplace=%d",
					h.uow.withinCalls, h.backend.getCalls, h.backend.paramReplaceCalls, h.backend.outputReplaceCalls)
			}
		})
	}

	t.Run("canceled_inside_get_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onGet = func() { cancel() }

		if err := h.uc.SaveParams(ctx, "d1", validParameterMappings()); !errors.Is(err, context.Canceled) {
			t.Fatalf("SaveParams() error = %v, want context.Canceled", err)
		}
		if h.backend.getCalls != 1 || h.backend.paramReplaceCalls != 0 {
			t.Fatalf("get=%d replace=%d, want 1/0", h.backend.getCalls, h.backend.paramReplaceCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})

	t.Run("canceled_inside_replace_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onParamReplace = func() { cancel() }

		if err := h.uc.SaveParams(ctx, "d1", validParameterMappings()); !errors.Is(err, context.Canceled) {
			t.Fatalf("SaveParams() error = %v, want context.Canceled", err)
		}
		if h.backend.paramReplaceCalls != 1 {
			t.Fatalf("Replace calls = %d, want exactly 1 (no retry)", h.backend.paramReplaceCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})

	t.Run("output_canceled_inside_replace_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedDraft(baseDraft("d1"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onOutputReplace = func() { cancel() }

		if err := h.uc.SaveOutput(ctx, "d1", validOutputMappings()); !errors.Is(err, context.Canceled) {
			t.Fatalf("SaveOutput() error = %v, want context.Canceled", err)
		}
		if h.backend.outputReplaceCalls != 1 {
			t.Fatalf("Replace calls = %d, want exactly 1 (no retry)", h.backend.outputReplaceCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})
}

func TestNilContextNilUseCaseAndNilUoW(t *testing.T) {
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	if err := h.uc.SaveParams(nil, "d1", validParameterMappings()); err != nil {
		t.Fatalf("SaveParams(nil ctx) error = %v", err)
	}
	if err := h.uc.SaveOutput(nil, "d1", validOutputMappings()); err != nil {
		t.Fatalf("SaveOutput(nil ctx) error = %v", err)
	}

	var nilUseCase *UseCase
	if err := nilUseCase.SaveParams(context.Background(), "d1", nil); err == nil {
		t.Fatal("nil use case SaveParams must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
	if err := nilUseCase.SaveOutput(context.Background(), "d1", nil); err == nil {
		t.Fatal("nil use case SaveOutput must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}

	uc := NewUseCase(nil)
	if err := uc.SaveParams(context.Background(), "d1", nil); err == nil {
		t.Fatal("nil uow SaveParams must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
	if err := uc.SaveOutput(context.Background(), "d1", nil); err == nil {
		t.Fatal("nil uow SaveOutput must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
}

func TestParameterMappingsClonedBeforePersist(t *testing.T) {
	h := newHarness()
	h.seedDraft(baseDraft("d1"))
	ref := "cred_01"
	ms := []domain.ParameterMapping{
		{
			Name:            "tenantKey",
			Location:        domain.LocationHeader,
			TargetField:     "X-Tenant-Key",
			Hidden:          true,
			EnumValues:      []any{map[string]any{"k": "v"}},
			CredentialRefID: &ref,
		},
		{
			Name:         "lang",
			Location:     domain.LocationHeader,
			TargetField:  "Accept-Language",
			Hidden:       true,
			DefaultValue: map[string]any{"nested": []any{"a"}},
		},
	}

	if err := h.uc.SaveParams(context.Background(), "d1", ms); err != nil {
		t.Fatalf("SaveParams() error = %v", err)
	}
	// Mutating the original map/slice/pointer must not reach the stored copy.
	ms[0].CredentialRefID = strPtr("changed")
	ms[0].EnumValues[0].(map[string]any)["k"] = "changed"
	ms[1].DefaultValue.(map[string]any)["nested"].([]any)[0] = "changed"
	if got := h.backend.committed.params["d1"][1].DefaultValue.(map[string]any)["nested"].([]any)[0]; got != "a" {
		t.Fatalf("stored default value shares state with caller: %v", got)
	}
	if got := h.backend.committed.params["d1"][0].EnumValues[0].(map[string]any)["k"]; got != "v" {
		t.Fatalf("stored enum value shares state with caller: %v", got)
	}
	if refStored := h.backend.committed.params["d1"][0].CredentialRefID; refStored == nil || *refStored != "cred_01" {
		t.Fatalf("stored credential ref = %v, want independent cred_01", refStored)
	}
}

// ---------------------------------------------------------------------------
// Static dependency boundary check.
// ---------------------------------------------------------------------------

func TestMappingPackageImportsAreNeutral(t *testing.T) {
	allowed := map[string]bool{
		"context": true,
		"errors":  true,
		"fmt":     true,
		"regexp":  true,
		"strings": true,
		"github.com/api2mcp/gateway/internal/application/ports": true,
		"github.com/api2mcp/gateway/internal/domain":            true,
	}
	for _, file := range []string{"mapping.go"} {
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
