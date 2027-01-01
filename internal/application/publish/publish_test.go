package publish

import (
	"context"
	"encoding/json"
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
// In-memory fakes for all ports used by the publish use case. The fake
// UnitOfWork snapshots committed state at begin time and publishes it only on
// success, mirroring transaction rollback.
// ---------------------------------------------------------------------------

type fakeStore struct {
	drafts      map[string]domain.ToolDraft
	published   map[string][]domain.PublishedToolVersion
	params      map[string][]domain.ParameterMapping
	outputs     map[string][]domain.OutputMapping
	operations  map[string]domain.Operation
	specs       map[string]domain.SpecVersion
	services    map[string]domain.ApiService
	policies    map[string]domain.ToolPolicy
	credentials map[string]domain.Credential
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		drafts:      make(map[string]domain.ToolDraft),
		published:   make(map[string][]domain.PublishedToolVersion),
		params:      make(map[string][]domain.ParameterMapping),
		outputs:     make(map[string][]domain.OutputMapping),
		operations:  make(map[string]domain.Operation),
		specs:       make(map[string]domain.SpecVersion),
		services:    make(map[string]domain.ApiService),
		policies:    make(map[string]domain.ToolPolicy),
		credentials: make(map[string]domain.Credential),
	}
}

func (s *fakeStore) clone() *fakeStore {
	out := newFakeStore()
	for id, draft := range s.drafts {
		copied := draft
		if draft.InputSchema != nil {
			copied.InputSchema = cloneSchema(draft.InputSchema)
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
	for id, op := range s.operations {
		out.operations[id] = op
	}
	for id, spec := range s.specs {
		out.specs[id] = spec
	}
	for id, service := range s.services {
		out.services[id] = service
	}
	for id, policy := range s.policies {
		out.policies[id] = policy
	}
	for id, credential := range s.credentials {
		out.credentials[id] = credential
	}
	return out
}

type fakeBackend struct {
	committed *fakeStore

	getErr               error
	getNil               bool
	listParamsErr        error
	listOutputsErr       error
	opGetErr             error
	specGetErr           error
	serviceGetErr        error
	credentialGetErr     error
	credentialVersionErr error
	latestErr            error
	createPublishedErr   error
	updateDraftErr       error
	dissolveErr          error
	commitErr            error

	onGetDraft        func()
	onListParams      func()
	onGetOperation    func()
	onCreatePublished func()
	onUpdateDraft     func()
	onDissolve        func()

	getDraftCalls        int
	listParamsCalls      int
	listOutputsCalls     int
	opGetCalls           int
	specGetCalls         int
	serviceGetCalls      int
	latestCalls          int
	createPublishedCalls int
	updateDraftCalls     int
	dissolveCalls        int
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
	r.backend.getDraftCalls++
	if r.backend.onGetDraft != nil {
		r.backend.onGetDraft()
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
	r.backend.updateDraftCalls++
	if r.backend.onUpdateDraft != nil {
		r.backend.onUpdateDraft()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.updateDraftErr != nil {
		return r.backend.updateDraftErr
	}
	if d == nil {
		return errors.New("fake: nil tool draft")
	}
	copied := *d
	copied.InputSchema = cloneSchema(d.InputSchema)
	r.store.drafts[d.ID] = copied
	return nil
}

func (r *fakeTools) DeleteDraft(context.Context, string) error {
	return errors.New("fake: DeleteDraft is not used")
}

func (r *fakeTools) ExistsByName(context.Context, string, string) (bool, error) {
	return false, errors.New("fake: ExistsByName is not used")
}

func (r *fakeTools) CreatePublishedVersion(ctx context.Context, version *domain.PublishedToolVersion) error {
	r.backend.createPublishedCalls++
	if r.backend.onCreatePublished != nil {
		r.backend.onCreatePublished()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.createPublishedErr != nil {
		return r.backend.createPublishedErr
	}
	if version == nil {
		return errors.New("fake: nil published version")
	}
	stored := *version
	stored.Snapshot = version.Snapshot.Clone()
	r.store.published[version.ToolID] = append(r.store.published[version.ToolID], stored)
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

func (r *fakeTools) References(context.Context, string) ([]ports.Reference, error) {
	return nil, errors.New("fake: References is not used")
}

type fakeParamRepo struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.ParameterMappingRepository = (*fakeParamRepo)(nil)

func (r *fakeParamRepo) List(ctx context.Context, draftID string) ([]domain.ParameterMapping, error) {
	r.backend.listParamsCalls++
	if r.backend.onListParams != nil {
		r.backend.onListParams()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.listParamsErr != nil {
		return nil, r.backend.listParamsErr
	}
	return cloneParameterMappings(r.store.params[draftID]), nil
}

func (r *fakeParamRepo) Replace(context.Context, string, []domain.ParameterMapping) error {
	return errors.New("fake: Replace is not used")
}

type fakeOutputRepo struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.OutputMappingRepository = (*fakeOutputRepo)(nil)

func (r *fakeOutputRepo) List(ctx context.Context, draftID string) ([]domain.OutputMapping, error) {
	r.backend.listOutputsCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.listOutputsErr != nil {
		return nil, r.backend.listOutputsErr
	}
	source := r.store.outputs[draftID]
	out := make([]domain.OutputMapping, len(source))
	copy(out, source)
	return out, nil
}

func (r *fakeOutputRepo) Replace(context.Context, string, []domain.OutputMapping) error {
	return errors.New("fake: Replace is not used")
}

type fakeOperations struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.OperationRepository = (*fakeOperations)(nil)

func (r *fakeOperations) List(context.Context, string, ports.OperationFilter, ports.Page) ([]domain.Operation, int, error) {
	return nil, 0, errors.New("fake: List is not used")
}

func (r *fakeOperations) Get(ctx context.Context, id string) (*domain.Operation, error) {
	r.backend.opGetCalls++
	if r.backend.onGetOperation != nil {
		r.backend.onGetOperation()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.opGetErr != nil {
		return nil, r.backend.opGetErr
	}
	op, ok := r.store.operations[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	copied := op
	return &copied, nil
}

func (r *fakeOperations) CreateBatch(context.Context, string, []domain.Operation) error {
	return errors.New("fake: CreateBatch is not used")
}

type fakeSpecs struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.SpecVersionRepository = (*fakeSpecs)(nil)

func (r *fakeSpecs) Create(context.Context, *domain.SpecVersion) error {
	return errors.New("fake: Create is not used")
}

func (r *fakeSpecs) Get(ctx context.Context, id string) (*domain.SpecVersion, error) {
	r.backend.specGetCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.specGetErr != nil {
		return nil, r.backend.specGetErr
	}
	spec, ok := r.store.specs[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	copied := spec
	return &copied, nil
}

func (r *fakeSpecs) List(context.Context, string) ([]domain.SpecVersion, error) {
	return nil, errors.New("fake: List is not used")
}

func (r *fakeSpecs) Exists(context.Context, string, string) (bool, error) {
	return false, errors.New("fake: Exists is not used")
}

func (r *fakeSpecs) References(context.Context, string) ([]ports.Reference, error) {
	return nil, errors.New("fake: References is not used")
}

type fakeServices struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.ApiServiceRepository = (*fakeServices)(nil)

func (r *fakeServices) Create(context.Context, *domain.ApiService) error {
	return errors.New("fake: Create is not used")
}

func (r *fakeServices) Get(ctx context.Context, id string) (*domain.ApiService, error) {
	r.backend.serviceGetCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.backend.serviceGetErr != nil {
		return nil, r.backend.serviceGetErr
	}
	service, ok := r.store.services[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	copied := service
	return &copied, nil
}

func (r *fakeServices) List(context.Context, ports.ListQuery) ([]domain.ApiService, int, error) {
	return nil, 0, errors.New("fake: List is not used")
}

func (r *fakeServices) Update(context.Context, *domain.ApiService) error {
	return errors.New("fake: Update is not used")
}

func (r *fakeServices) UpdateActiveCredential(context.Context, *domain.ApiService) error {
	return errors.New("fake: UpdateActiveCredential is not used")
}

func (r *fakeServices) Delete(context.Context, string) error {
	return errors.New("fake: Delete is not used")
}

type fakePolicies struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.ToolPolicyRepository = (*fakePolicies)(nil)

func (r *fakePolicies) Create(_ context.Context, p *domain.ToolPolicy) error {
	if p == nil {
		return errors.New("fake: nil policy")
	}
	r.store.policies[p.ToolID] = *p
	return nil
}

func (r *fakePolicies) GetByTool(_ context.Context, toolID string) (*domain.ToolPolicy, error) {
	if r.backend.getErr != nil {
		return nil, r.backend.getErr
	}
	policy, ok := r.store.policies[toolID]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	copied := policy
	return &copied, nil
}

func (r *fakePolicies) Update(_ context.Context, p *domain.ToolPolicy) error {
	if p == nil {
		return errors.New("fake: nil policy")
	}
	r.store.policies[p.ToolID] = *p
	return nil
}

func (r *fakePolicies) ListBySource(context.Context, domain.ToolPolicySource, ports.Page) ([]domain.ToolPolicy, int, error) {
	return nil, 0, errors.New("fake: ListBySource is not used")
}

func (r *fakePolicies) Delete(_ context.Context, toolID string) error {
	delete(r.store.policies, toolID)
	return nil
}

type fakeCredentials struct {
	backend *fakeBackend
	store   *fakeStore
}

var _ ports.CredentialRepository = (*fakeCredentials)(nil)

func (r *fakeCredentials) Create(context.Context, *domain.Credential) error {
	return errors.New("fake: Create is not used")
}

func (r *fakeCredentials) Get(_ context.Context, id string) (*domain.Credential, error) {
	if r.backend.serviceGetErr != nil && r.backend.credentialGetErr == nil {
		// fall through: credential lookups are independent of service errors
	}
	if r.backend.credentialGetErr != nil {
		return nil, r.backend.credentialGetErr
	}
	credential, ok := r.store.credentials[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	copied := credential
	return &copied, nil
}

func (r *fakeCredentials) List(context.Context, ports.Page) ([]domain.Credential, int, error) {
	return nil, 0, errors.New("fake: List is not used")
}

func (r *fakeCredentials) Update(context.Context, *domain.Credential) error {
	return errors.New("fake: Update is not used")
}

func (r *fakeCredentials) Delete(context.Context, string) error {
	return errors.New("fake: Delete is not used")
}

func (r *fakeCredentials) CreateVersion(context.Context, *domain.CredentialVersion) error {
	return errors.New("fake: CreateVersion is not used")
}

func (r *fakeCredentials) GetActiveVersion(_ context.Context, credentialID string) (*domain.CredentialVersion, error) {
	if r.backend.credentialVersionErr != nil {
		return nil, r.backend.credentialVersionErr
	}
	credential, ok := r.store.credentials[credentialID]
	if !ok || credential.ActiveVersion < 1 {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	return &domain.CredentialVersion{
		CredentialID: credentialID,
		Version:      credential.ActiveVersion,
		Ciphertext:   []byte{1, 2, 3},
		Nonce:        []byte{4, 5, 6},
		CreatedAt:    fixedNow,
	}, nil
}

func (r *fakeCredentials) References(context.Context, string) ([]ports.Reference, error) {
	return nil, errors.New("fake: References is not used")
}

type fakeServers struct {
	backend *fakeBackend
}

var _ ports.McpServerRepository = (*fakeServers)(nil)

func (r *fakeServers) Create(context.Context, *domain.McpServer) error {
	return errors.New("fake: Create is not used")
}

func (r *fakeServers) Get(context.Context, string) (*domain.McpServer, error) {
	return nil, errors.New("fake: Get is not used")
}

func (r *fakeServers) GetByEndpoint(context.Context, string) (*domain.McpServer, error) {
	return nil, errors.New("fake: GetByEndpoint is not used")
}

func (r *fakeServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	return nil, 0, errors.New("fake: List is not used")
}

func (r *fakeServers) ExistsByName(context.Context, string) (bool, error) {
	return false, errors.New("fake: ExistsByName is not used")
}

func (r *fakeServers) ExistsByEndpoint(context.Context, string) (bool, error) {
	return false, errors.New("fake: ExistsByEndpoint is not used")
}

func (r *fakeServers) Update(context.Context, *domain.McpServer) error {
	return errors.New("fake: Update is not used")
}

func (r *fakeServers) Delete(context.Context, string) error {
	return errors.New("fake: Delete is not used")
}

func (r *fakeServers) Associate(context.Context, string, string) error {
	return errors.New("fake: Associate is not used")
}

func (r *fakeServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, errors.New("fake: ExistsNameInServer is not used")
}

func (r *fakeServers) Associations(context.Context, string) ([]domain.ServerToolAssociation, error) {
	return nil, errors.New("fake: Associations is not used")
}

func (r *fakeServers) DissolveOnDisable(ctx context.Context, toolID string) error {
	r.backend.dissolveCalls++
	if r.backend.onDissolve != nil {
		r.backend.onDissolve()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.backend.dissolveErr != nil {
		return r.backend.dissolveErr
	}
	_ = toolID
	return nil
}

type fakeUoW struct {
	backend *fakeBackend

	withoutTools       bool
	withoutParams      bool
	withoutOutputs     bool
	withoutOperations  bool
	withoutSpecs       bool
	withoutServices    bool
	withoutServers     bool
	withoutPolicies    bool
	withoutCredentials bool
	withinErr          error
	withinCalls        int
	commitCalls        int
	rollbackCalls      int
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
	if !u.withoutOperations {
		repos.Operations = &fakeOperations{backend: u.backend, store: tx}
	}
	if !u.withoutSpecs {
		repos.Specs = &fakeSpecs{backend: u.backend, store: tx}
	}
	if !u.withoutServices {
		repos.Services = &fakeServices{backend: u.backend, store: tx}
	}
	if !u.withoutServers {
		repos.Servers = &fakeServers{backend: u.backend}
	}
	if !u.withoutPolicies {
		repos.ToolPolicies = &fakePolicies{backend: u.backend, store: tx}
	}
	if !u.withoutCredentials {
		repos.Credentials = &fakeCredentials{backend: u.backend, store: tx}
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
// Harness and fixture helpers.
// ---------------------------------------------------------------------------

var fixedNow = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

type harness struct {
	backend *fakeBackend
	uow     *fakeUoW
	uc      *UseCase
	nextID  int
}

func newHarness() *harness {
	backend := &fakeBackend{committed: newFakeStore()}
	uow := &fakeUoW{backend: backend}
	uc := NewUseCase(uow)
	h := &harness{backend: backend, uow: uow, uc: uc}
	uc.newID = func() (string, error) {
		h.nextID++
		return fmt.Sprintf("pub-%d", h.nextID), nil
	}
	uc.now = func() time.Time { return fixedNow }
	return h
}

func strPtr(s string) *string { return &s }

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
				"id":    map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer"},
			},
			"required":             []any{"id"},
			"additionalProperties": false,
		},
		CreatedAt: fixedNow.Add(-time.Hour),
		UpdatedAt: fixedNow.Add(-time.Hour),
	}
}

func baseOperation() domain.Operation {
	return domain.Operation{
		ID:            "op-1",
		SpecVersionID: "spec-1",
		Path:          "/pets/{petId}",
		Method:        "GET",
		OperationID:   "getPet",
		Parameters: []domain.Parameter{
			{Name: "petId", In: domain.InPath, Required: true},
			{Name: "limit", In: domain.InQuery},
		},
	}
}

func baseMappings() []domain.ParameterMapping {
	return []domain.ParameterMapping{
		{
			Name:        "petId",
			RenamedTo:   "id",
			Type:        "string",
			Required:    true,
			Location:    domain.LocationPath,
			TargetField: "petId",
		},
		{
			Name:        "limit",
			Type:        "integer",
			Location:    domain.LocationQuery,
			TargetField: "limit",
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
			Name:         "tenantKey",
			Type:         "string",
			Location:     domain.LocationHeader,
			TargetField:  "X-Tenant-Key",
			Hidden:       true,
			DefaultValue: "fixed-tenant",
		},
	}
}

func baseOutputs() []domain.OutputMapping {
	return []domain.OutputMapping{
		{FieldPath: "id", NewName: "id"},
		{FieldPath: "data.name", NewName: "name"},
		{FieldPath: "data.items[].name", NewName: "names"},
		{FieldPath: "internalId", NewName: "internalId", Hidden: true},
	}
}

// basePolicy returns the publishable Medium-risk policy for the fixture draft
// (P8/P9 pass: Medium with allow-all and no confirmation requirement).
func basePolicy(toolID string) domain.ToolPolicy {
	return domain.ToolPolicy{
		ToolID:                toolID,
		RiskLevel:             domain.RiskMedium,
		AllowRoles:            []string{},
		AllowClientIDs:        []string{},
		DenyClientIDs:         []string{},
		AllowAllAuthenticated: true,
		RateLimitPerMinute:    0,
		ConfirmationRequired:  false,
		PolicyVersion:         1,
		Source:                domain.ToolPolicySourceAdmin,
	}
}

func (h *harness) seedFixture() {
	h.seedDraft(baseDraft("d1"))
	h.seedParams("d1", baseMappings())
	h.seedOutputs("d1", baseOutputs())
	h.seedOperation(baseOperation())
	h.seedSpec(domain.SpecVersion{ID: "spec-1", ServiceID: "svc-1", Version: "1.0.0"})
	h.seedService(domain.ApiService{ID: "svc-1", Name: "pets", Status: domain.ServiceStatusActive})
	h.seedPolicy(basePolicy("d1"))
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

func (h *harness) seedPublished(toolID string, versions []domain.PublishedToolVersion) {
	copied := make([]domain.PublishedToolVersion, len(versions))
	for i, version := range versions {
		copied[i] = version
		copied[i].Snapshot = version.Snapshot.Clone()
	}
	h.backend.committed.published[toolID] = copied
}

func (h *harness) seedOperation(op domain.Operation) {
	h.backend.committed.operations[op.ID] = op
}

func (h *harness) seedSpec(spec domain.SpecVersion) {
	h.backend.committed.specs[spec.ID] = spec
}

func (h *harness) seedService(service domain.ApiService) {
	h.backend.committed.services[service.ID] = service
}

func (h *harness) seedPolicy(p domain.ToolPolicy) {
	h.backend.committed.policies[p.ToolID] = p
}

func (h *harness) seedCredential(c domain.Credential) {
	h.backend.committed.credentials[c.ID] = c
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
		t.Fatalf("error = %s/%s, want %s/%s (message=%q, details=%+v)",
			gatewayErr.Category, gatewayErr.Code, category, code, gatewayErr.Message, gatewayErr.Details)
	}
	if gatewayErr.Message == "" {
		t.Fatal("GatewayError.Message must not be empty")
	}
	if strings.Contains(gatewayErr.Message, "goroutine") || strings.Contains(gatewayErr.Message, "\n") {
		t.Fatalf("GatewayError.Message leaks stack/newline: %q", gatewayErr.Message)
	}
	return gatewayErr
}

func hasDetail(details []domain.FieldDetail, field, substr string) bool {
	for _, detail := range details {
		if detail.Field == field && strings.Contains(detail.Reason, substr) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Publish success: snapshot content, version number and state transition.
// ---------------------------------------------------------------------------

func TestPublishSuccessBuildsImmutableSnapshotAndUpdatesStatus(t *testing.T) {
	h := newHarness()
	h.seedFixture()

	got, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if h.uow.withinCalls != 1 || h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
		t.Fatalf("uow within=%d commit=%d rollback=%d", h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
	}
	if h.backend.createPublishedCalls != 1 || h.backend.updateDraftCalls != 1 {
		t.Fatalf("createPublished=%d updateDraft=%d, want 1/1", h.backend.createPublishedCalls, h.backend.updateDraftCalls)
	}

	if got.ID != "pub-1" || got.ToolID != "d1" || got.Version != 1 || !got.CreatedAt.Equal(fixedNow) {
		t.Fatalf("published version identity = %+v", got)
	}

	snapshot := got.Snapshot
	if snapshot.Name != "getPet" || snapshot.Description != "fetch a pet" {
		t.Fatalf("snapshot name/description = %q/%q", snapshot.Name, snapshot.Description)
	}
	if snapshot.SourceOperationID != "op-1" || snapshot.SourceSpecVersionID != "spec-1" {
		t.Fatalf("snapshot source = %q/%q", snapshot.SourceOperationID, snapshot.SourceSpecVersionID)
	}
	if len(snapshot.CredentialRefIDs) != 0 {
		t.Fatalf("CredentialRefIDs = %v, want empty under P6 (CR-V03-0001)", snapshot.CredentialRefIDs)
	}
	if snapshot.ProtocolMetadata["protocol_version"] != "2025-06-18" {
		t.Fatalf("protocol_version = %v", snapshot.ProtocolMetadata["protocol_version"])
	}
	if snapshot.ProtocolMetadata["transport"] != domain.McpServerTransportStreamableHTTP {
		t.Fatalf("transport = %v", snapshot.ProtocolMetadata["transport"])
	}

	// Hidden parameter names must not appear in the snapshot input schema.
	props := snapshot.InputSchema["properties"].(map[string]any)
	if _, exists := props["lang"]; exists {
		t.Fatal("hidden parameter lang leaked into snapshot input schema")
	}
	if _, exists := props["tenantKey"]; exists {
		t.Fatal("hidden parameter tenantKey leaked into snapshot input schema")
	}
	if _, exists := props["id"]; !exists {
		t.Fatal("visible input property id is missing from snapshot input schema")
	}

	// Bindings cover only visible mappings, in mapping order.
	if len(snapshot.Bindings) != 2 {
		t.Fatalf("Bindings = %+v, want 2 visible bindings", snapshot.Bindings)
	}
	if snapshot.Bindings[0].Name != "id" || snapshot.Bindings[0].In != domain.InPath || !snapshot.Bindings[0].Required {
		t.Fatalf("Bindings[0] = %+v", snapshot.Bindings[0])
	}
	if snapshot.Bindings[1].Name != "limit" || snapshot.Bindings[1].In != domain.InQuery {
		t.Fatalf("Bindings[1] = %+v", snapshot.Bindings[1])
	}

	if len(snapshot.ParameterMappings) != 4 {
		t.Fatalf("ParameterMappings len = %d, want 4", len(snapshot.ParameterMappings))
	}
	if ref := snapshot.ParameterMappings[3].CredentialRefID; ref != nil {
		t.Fatalf("snapshot credential placeholder = %v, want nil under P6 (CR-V03-0001)", ref)
	}
	if len(snapshot.OutputMappings) != 4 {
		t.Fatalf("OutputMappings len = %d, want 4", len(snapshot.OutputMappings))
	}

	// Snapshot has no Status/Enabled fields and serialized JSON has no such keys.
	snapshotType := reflect.TypeOf(domain.ToolSnapshot{})
	for _, forbidden := range []string{"Status", "Enabled"} {
		if _, exists := snapshotType.FieldByName(forbidden); exists {
			t.Fatalf("ToolSnapshot must not define %s", forbidden)
		}
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	for key := range decoded {
		lower := strings.ToLower(key)
		if lower == "status" || lower == "enabled" {
			t.Fatalf("ToolSnapshot JSON must not carry %q: %s", key, raw)
		}
	}

	// Draft is Published and UpdatedAt advanced.
	draft := h.backend.committed.drafts["d1"]
	if draft.Status != domain.ToolStatusPublished {
		t.Fatalf("draft status = %q, want Published", draft.Status)
	}
	if !draft.UpdatedAt.Equal(fixedNow) {
		t.Fatalf("draft UpdatedAt = %v, want %v", draft.UpdatedAt, fixedNow)
	}
	stored := h.backend.committed.published["d1"]
	if len(stored) != 1 || stored[0].Version != 1 || stored[0].ID != "pub-1" {
		t.Fatalf("stored published versions = %+v", stored)
	}
	if !reflect.DeepEqual(stored[0].Snapshot, snapshot) {
		t.Fatalf("stored snapshot differs from returned snapshot")
	}
}

func TestPublishRequiredHiddenFixedValueSatisfiesCompleteness(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	op := baseOperation()
	op.Parameters = append(op.Parameters, domain.Parameter{Name: "Accept-Language", In: domain.InHeader, Required: true})
	h.seedOperation(op)
	ms := baseMappings()
	ms[2].TargetField = "Accept-Language"
	ms[2].DefaultValue = "en"
	h.seedParams("d1", ms)

	if _, err := h.uc.Publish(context.Background(), "d1"); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
}

func TestPublishDisabledDraftCreatesNextVersion(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	draft := baseDraft("d1")
	draft.Status = domain.ToolStatusDisabled
	h.seedDraft(draft)
	existing := domain.PublishedToolVersion{
		ID:        "pub-old",
		ToolID:    "d1",
		Version:   3,
		Snapshot:  domain.ToolSnapshot{Name: "oldName"},
		CreatedAt: fixedNow.Add(-time.Hour),
	}
	h.seedPublished("d1", []domain.PublishedToolVersion{existing})

	got, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if got.Version != 4 || got.ID != "pub-1" {
		t.Fatalf("new version = %+v, want version 4", got)
	}
	if h.backend.committed.drafts["d1"].Status != domain.ToolStatusPublished {
		t.Fatal("draft status must become Published after republish")
	}
	versions := h.backend.committed.published["d1"]
	if len(versions) != 2 {
		t.Fatalf("published versions len = %d, want 2", len(versions))
	}
	if versions[0].ID != "pub-old" || versions[0].Version != 3 || versions[0].Snapshot.Name != "oldName" {
		t.Fatalf("historical version was modified: %+v", versions[0])
	}
}

// ---------------------------------------------------------------------------
// Five pre-publish validations: itemized failures with zero writes.
// ---------------------------------------------------------------------------

func TestPublishValidationFailuresProduceNoWrites(t *testing.T) {
	type mutation func(h *harness)

	cases := []struct {
		name       string
		mutate     mutation
		wantField  string
		wantSubstr string
	}{
		// (a) InputSchema invalid.
		{
			name: "input_schema_missing",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.InputSchema = nil
				h.seedDraft(d)
			},
			wantField: "input_schema", wantSubstr: "required",
		},
		{
			name: "input_schema_wrong_type",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.InputSchema["type"] = "array"
				h.seedDraft(d)
			},
			wantField: "input_schema.type", wantSubstr: "object",
		},
		{
			name: "input_schema_additional_properties_true",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.InputSchema["additionalProperties"] = true
				h.seedDraft(d)
			},
			wantField: "input_schema.additionalProperties", wantSubstr: "false",
		},
		{
			name: "input_schema_additional_properties_missing",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				delete(d.InputSchema, "additionalProperties")
				h.seedDraft(d)
			},
			wantField: "input_schema.additionalProperties", wantSubstr: "false",
		},
		{
			name: "input_schema_properties_not_object",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.InputSchema["properties"] = []string{"id"}
				h.seedDraft(d)
			},
			wantField: "input_schema.properties", wantSubstr: "object",
		},
		{
			name: "input_schema_required_unknown_property",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.InputSchema["required"] = []any{"id", "missing"}
				h.seedDraft(d)
			},
			wantField: "input_schema.required", wantSubstr: "missing",
		},
		{
			name: "input_schema_required_not_array",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.InputSchema["required"] = "id"
				h.seedDraft(d)
			},
			wantField: "input_schema.required", wantSubstr: "array",
		},

		// (b) Parameter mapping completeness.
		{
			name: "parameter_required_mapping_missing",
			mutate: func(h *harness) {
				ms := baseMappings()
				h.seedParams("d1", ms[1:])
			},
			wantField: "parameter_mappings", wantSubstr: "petId",
		},
		{
			name: "parameter_duplicate_path_variable",
			mutate: func(h *harness) {
				ms := baseMappings()
				dup := ms[0]
				dup.Name = "petId2"
				dup.RenamedTo = "id2"
				ms = append(ms, dup)
				h.seedParams("d1", ms)
			},
			wantField: "parameter_mappings[4].target_field", wantSubstr: "same path variable",
		},
		{
			name: "parameter_hidden_without_value",
			mutate: func(h *harness) {
				ms := baseMappings()
				ms[2].DefaultValue = nil
				h.seedParams("d1", ms)
			},
			wantField: "parameter_mappings[2].hidden", wantSubstr: "fixed default value",
		},
		{
			name: "parameter_hidden_hidden_without_any_value_for_required_upstream",
			mutate: func(h *harness) {
				ms := baseMappings()
				ms[1].Hidden = true
				ms[1].DefaultValue = nil
				h.seedParams("d1", ms)
				op := baseOperation()
				op.Parameters[1].Required = true
				h.seedOperation(op)
			},
			wantField: "parameter_mappings[1].hidden", wantSubstr: "fixed default value",
		},
		{
			name: "parameter_invalid_location",
			mutate: func(h *harness) {
				ms := baseMappings()
				ms[1].Location = domain.ParameterLocation("cookie")
				h.seedParams("d1", ms)
			},
			wantField: "parameter_mappings[1].location", wantSubstr: "location",
		},
		{
			name: "parameter_duplicate_effective_name",
			mutate: func(h *harness) {
				ms := baseMappings()
				dup := ms[1]
				dup.Name = "limit2"
				dup.RenamedTo = "limit"
				ms = append(ms, dup)
				h.seedParams("d1", ms)
			},
			wantField: "parameter_mappings[4].renamed_to", wantSubstr: "duplicate",
		},

		// (c) Output mapping validity.
		{
			name: "output_empty_field_path",
			mutate: func(h *harness) {
				h.seedOutputs("d1", []domain.OutputMapping{{FieldPath: "", NewName: "x"}})
			},
			wantField: "output_mappings[0].field_path", wantSubstr: "required",
		},
		{
			name: "output_unsupported_expression",
			mutate: func(h *harness) {
				h.seedOutputs("d1", []domain.OutputMapping{{FieldPath: "$..name", NewName: "name"}})
			},
			wantField: "output_mappings[0].field_path", wantSubstr: "empty segment",
		},
		{
			name: "output_duplicate_new_name",
			mutate: func(h *harness) {
				h.seedOutputs("d1", []domain.OutputMapping{
					{FieldPath: "data.name", NewName: "shared"},
					{FieldPath: "data.other", NewName: "shared"},
				})
			},
			wantField: "output_mappings[1].new_name", wantSubstr: "duplicate",
		},
		{
			name: "output_duplicate_field_path",
			mutate: func(h *harness) {
				h.seedOutputs("d1", []domain.OutputMapping{
					{FieldPath: "data.name", NewName: "a"},
					{FieldPath: "data.name", NewName: "b"},
				})
			},
			wantField: "output_mappings[1].field_path", wantSubstr: "duplicate",
		},
		{
			name: "output_sensitive_not_hidden",
			mutate: func(h *harness) {
				h.seedOutputs("d1", []domain.OutputMapping{
					{FieldPath: "password", NewName: "password", Sensitive: true, Hidden: false},
				})
			},
			wantField: "output_mappings[0].hidden", wantSubstr: "hidden",
		},
		{
			name: "output_sensitive_name_not_marked_hidden",
			mutate: func(h *harness) {
				h.seedOutputs("d1", []domain.OutputMapping{
					{FieldPath: "data.token", NewName: "token"},
				})
			},
			wantField: "output_mappings[0].hidden", wantSubstr: "sensitive",
		},

		// (d) Source Operation / SpecVersion existence and service state.
		{
			name: "source_operation_missing",
			mutate: func(h *harness) {
				delete(h.backend.committed.operations, "op-1")
			},
			wantField: "source_operation_id", wantSubstr: "does not exist",
		},
		{
			name: "source_spec_version_missing",
			mutate: func(h *harness) {
				delete(h.backend.committed.specs, "spec-1")
			},
			wantField: "source_spec_version_id", wantSubstr: "does not exist",
		},
		{
			name: "source_operation_wrong_spec",
			mutate: func(h *harness) {
				op := baseOperation()
				op.SpecVersionID = "spec-other"
				h.seedOperation(op)
			},
			wantField: "source_operation_id", wantSubstr: "does not belong",
		},
		{
			name: "source_service_disabled",
			mutate: func(h *harness) {
				h.seedService(domain.ApiService{ID: "svc-1", Name: "pets", Status: domain.ServiceStatusDisabled})
			},
			wantField: "source_service", wantSubstr: "disabled",
		},
		{
			name: "source_service_missing",
			mutate: func(h *harness) {
				delete(h.backend.committed.services, "svc-1")
			},
			wantField: "source_service", wantSubstr: "does not exist",
		},
		{
			name: "source_operation_id_blank",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.SourceOperationID = ""
				h.seedDraft(d)
			},
			wantField: "source_operation_id", wantSubstr: "required",
		},
		{
			name: "source_spec_version_id_blank",
			mutate: func(h *harness) {
				d := baseDraft("d1")
				d.SourceSpecVersionID = ""
				h.seedDraft(d)
			},
			wantField: "source_spec_version_id", wantSubstr: "required",
		},

		// P6 (v0.3; replaces v0.2 (e) per CR-V03-0001): any non-empty Tool-level
		// credential reference placeholder fails publish validation.
		{
			name: "credential_ref_non_empty_rejected",
			mutate: func(h *harness) {
				ms := baseMappings()
				ms[3].CredentialRefID = strPtr("cred_01")
				h.seedParams("d1", ms)
			},
			wantField: "parameter_mappings[3].credential_ref_id", wantSubstr: "no longer valid",
		},
		{
			name: "credential_ref_bad_chars_rejected",
			mutate: func(h *harness) {
				ms := baseMappings()
				ms[3].CredentialRefID = strPtr("bad ref!")
				h.seedParams("d1", ms)
			},
			wantField: "parameter_mappings[3].credential_ref_id", wantSubstr: "no longer valid",
		},

		// P8: a missing or unconfirmed ToolPolicy fails publish validation.
		{
			name: "policy_missing",
			mutate: func(h *harness) {
				delete(h.backend.committed.policies, "d1")
			},
			wantField: "policy.risk_level", wantSubstr: "confirmed ToolPolicy is required",
		},
		{
			name: "policy_unclassified",
			mutate: func(h *harness) {
				pol := basePolicy("d1")
				pol.RiskLevel = domain.RiskUnclassified
				h.seedPolicy(pol)
			},
			wantField: "policy.risk_level", wantSubstr: "risk confirmation or valid policy required",
		},
		{
			name: "policy_high_with_allow_all",
			mutate: func(h *harness) {
				pol := basePolicy("d1")
				pol.RiskLevel = domain.RiskHigh
				pol.AllowAllAuthenticated = true
				h.seedPolicy(pol)
			},
			wantField: "policy.risk_level", wantSubstr: "risk confirmation or valid policy required",
		},
		{
			name: "policy_critical_without_rate_limit",
			mutate: func(h *harness) {
				pol := basePolicy("d1")
				pol.RiskLevel = domain.RiskCritical
				pol.AllowAllAuthenticated = false
				pol.AllowRoles = []string{"role:security-administrator"}
				pol.ConfirmationRequired = true
				h.seedPolicy(pol)
			},
			wantField: "policy.risk_level", wantSubstr: "risk confirmation or valid policy required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedFixture()
			tc.mutate(h)
			beforeDraft := h.backend.committed.drafts["d1"]

			got, err := h.uc.Publish(context.Background(), "d1")
			if got != nil {
				t.Fatalf("Publish() result = %+v, want nil", got)
			}
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishValidationFailed)
			if len(gatewayErr.Details) == 0 {
				t.Fatal("PUBLISH_VALIDATION_FAILED must carry field-level details")
			}
			if !hasDetail(gatewayErr.Details, tc.wantField, tc.wantSubstr) {
				t.Fatalf("details = %+v, want field %q containing %q", gatewayErr.Details, tc.wantField, tc.wantSubstr)
			}
			if h.uow.withinCalls != 1 || h.uow.commitCalls != 0 || h.uow.rollbackCalls != 1 {
				t.Fatalf("uow within=%d commit=%d rollback=%d, want 1/0/1",
					h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
			}
			if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
				t.Fatalf("validation failure wrote state: createPublished=%d updateDraft=%d",
					h.backend.createPublishedCalls, h.backend.updateDraftCalls)
			}
			if len(h.backend.committed.published["d1"]) != 0 {
				t.Fatalf("validation failure persisted versions: %+v", h.backend.committed.published["d1"])
			}
			if !reflect.DeepEqual(h.backend.committed.drafts["d1"], beforeDraft) {
				t.Fatalf("validation failure mutated draft: %+v", h.backend.committed.drafts["d1"])
			}
		})
	}
}

func TestPublishCollectsMultipleValidationDetails(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	draft := baseDraft("d1")
	draft.InputSchema["additionalProperties"] = true
	h.seedDraft(draft)
	ms := baseMappings()
	ms[3].CredentialRefID = strPtr("bad ref")
	h.seedParams("d1", ms)
	h.seedOutputs("d1", []domain.OutputMapping{{FieldPath: "", NewName: "x"}})

	_, err := h.uc.Publish(context.Background(), "d1")
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishValidationFailed)
	if len(gatewayErr.Details) < 3 {
		t.Fatalf("details = %+v, want at least 3 collected failures", gatewayErr.Details)
	}
	if !hasDetail(gatewayErr.Details, "input_schema.additionalProperties", "false") {
		t.Fatalf("missing input schema detail: %+v", gatewayErr.Details)
	}
	if !hasDetail(gatewayErr.Details, "parameter_mappings[3].credential_ref_id", "credential reference") ||
		!hasDetail(gatewayErr.Details, "parameter_mappings[3].credential_ref_id", "no longer valid") {
		t.Fatalf("missing credential detail: %+v", gatewayErr.Details)
	}
	if !hasDetail(gatewayErr.Details, "output_mappings[0].field_path", "required") {
		t.Fatalf("missing output mapping detail: %+v", gatewayErr.Details)
	}
	if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
		t.Fatal("multi-error validation must not write")
	}
}

// ---------------------------------------------------------------------------
// State transitions: Published rejected, invalid disable transitions rejected.
// ---------------------------------------------------------------------------

func TestPublishAlreadyPublishedRejectedWithImmutable(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	draft := baseDraft("d1")
	draft.Status = domain.ToolStatusPublished
	h.seedDraft(draft)

	got, err := h.uc.Publish(context.Background(), "d1")
	if got != nil {
		t.Fatalf("Publish() result = %+v, want nil", got)
	}
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodeResourceImmutable)
	if !hasDetail(gatewayErr.Details, "status", "Published") {
		t.Fatalf("details = %+v, want status detail", gatewayErr.Details)
	}
	if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
		t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
	}
	if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 || h.backend.latestCalls != 0 {
		t.Fatalf("rejected publish wrote state: create=%d update=%d latest=%d",
			h.backend.createPublishedCalls, h.backend.updateDraftCalls, h.backend.latestCalls)
	}
}

func TestPublishUnknownStatusRejectedWithPublishConflict(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	draft := baseDraft("d1")
	draft.Status = domain.ToolStatus("Bogus")
	h.seedDraft(draft)

	_, err := h.uc.Publish(context.Background(), "d1")
	requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishConflict)
	if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
		t.Fatal("rejected publish wrote state")
	}
}

// ---------------------------------------------------------------------------
// Transaction failures roll back without partial state.
// ---------------------------------------------------------------------------

func TestPublishTransactionFailureRollsBack(t *testing.T) {
	dbUnavailable := domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable; verify database connectivity and retry")

	t.Run("create_published_failure", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.createPublishedErr = dbUnavailable

		got, err := h.uc.Publish(context.Background(), "d1")
		if got != nil {
			t.Fatalf("Publish() result = %+v, want nil", got)
		}
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.uow.commitCalls != 0 || h.uow.rollbackCalls != 1 {
			t.Fatalf("commit=%d rollback=%d, want 0/1", h.uow.commitCalls, h.uow.rollbackCalls)
		}
		if h.backend.updateDraftCalls != 0 {
			t.Fatalf("UpdateDraft calls = %d, want 0 after failed version write", h.backend.updateDraftCalls)
		}
		if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDraft {
			t.Fatal("draft status must stay Draft after rollback")
		}
		if len(h.backend.committed.published["d1"]) != 0 {
			t.Fatalf("partial published version committed: %+v", h.backend.committed.published["d1"])
		}
	})

	t.Run("update_draft_failure_rolls_back_version", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.updateDraftErr = dbUnavailable

		got, err := h.uc.Publish(context.Background(), "d1")
		if got != nil {
			t.Fatalf("Publish() result = %+v, want nil", got)
		}
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.backend.createPublishedCalls != 1 || h.backend.updateDraftCalls != 1 {
			t.Fatalf("create=%d update=%d, want 1/1", h.backend.createPublishedCalls, h.backend.updateDraftCalls)
		}
		if h.uow.commitCalls != 0 || h.uow.rollbackCalls != 1 {
			t.Fatalf("commit=%d rollback=%d, want 0/1", h.uow.commitCalls, h.uow.rollbackCalls)
		}
		if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDraft {
			t.Fatal("draft status must stay Draft after rollback")
		}
		if len(h.backend.committed.published["d1"]) != 0 {
			t.Fatalf("partial published version committed: %+v", h.backend.committed.published["d1"])
		}
	})

	t.Run("commit_failure_rolls_back_all", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.commitErr = dbUnavailable

		got, err := h.uc.Publish(context.Background(), "d1")
		if got != nil {
			t.Fatalf("Publish() result = %+v, want nil", got)
		}
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
		if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDraft {
			t.Fatal("draft status must stay Draft after commit failure")
		}
		if len(h.backend.committed.published["d1"]) != 0 {
			t.Fatalf("published versions committed on commit failure: %+v", h.backend.committed.published["d1"])
		}
	})

	t.Run("latest_published_failure_aborts_before_write", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.latestErr = dbUnavailable

		got, err := h.uc.Publish(context.Background(), "d1")
		if got != nil {
			t.Fatalf("Publish() result = %+v, want nil", got)
		}
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
			t.Fatalf("wrote state after latest lookup failure: create=%d update=%d",
				h.backend.createPublishedCalls, h.backend.updateDraftCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})

	t.Run("within_failure_passthrough", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.uow.withinErr = dbUnavailable

		_, err := h.uc.Publish(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
			t.Fatal("wrote state after unit-of-work failure")
		}
	})

	t.Run("unexpected_repository_error_mapped_internal", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.createPublishedErr = errors.New("raw driver failure with internals")

		_, err := h.uc.Publish(context.Background(), "d1")
		gatewayErr := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if strings.Contains(gatewayErr.Message, "raw driver") {
			t.Fatalf("internal error leaked repository detail: %q", gatewayErr.Message)
		}
	})
}

func TestPublishRequiresRepositoriesAndValidID(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(h *harness)
	}{
		{"missing_tools", func(h *harness) { h.uow.withoutTools = true }},
		{"missing_parameter_mappings", func(h *harness) { h.uow.withoutParams = true }},
		{"missing_output_mappings", func(h *harness) { h.uow.withoutOutputs = true }},
		{"missing_operations", func(h *harness) { h.uow.withoutOperations = true }},
		{"missing_specs", func(h *harness) { h.uow.withoutSpecs = true }},
		{"missing_services", func(h *harness) { h.uow.withoutServices = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedFixture()
			tc.arrange(h)
			_, err := h.uc.Publish(context.Background(), "d1")
			requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
			if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
				t.Fatal("missing repository must not write")
			}
		})
	}

	t.Run("blank_draft_id", func(t *testing.T) {
		h := newHarness()
		_, err := h.uc.Publish(context.Background(), "   ")
		requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
		if h.uow.withinCalls != 0 {
			t.Fatal("blank draft id must not start a transaction")
		}
	})

	t.Run("draft_not_found", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		delete(h.backend.committed.drafts, "d1")
		_, err := h.uc.Publish(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})

	t.Run("draft_nil", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.getNil = true
		_, err := h.uc.Publish(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
	})

	t.Run("repo_get_not_found_translated", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.getErr = domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
		_, err := h.uc.Publish(context.Background(), "d1")
		gatewayErr := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
		if !strings.Contains(gatewayErr.Message, "tool draft") {
			t.Fatalf("not found message = %q, want tool draft context", gatewayErr.Message)
		}
	})
}

// ---------------------------------------------------------------------------
// Disable transitions and optional DissolveOnDisable hook.
// ---------------------------------------------------------------------------

func TestDisablePublishedTransitionsAndCallsDissolve(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	draft := baseDraft("d1")
	draft.Status = domain.ToolStatusPublished
	draft.UpdatedAt = fixedNow.Add(-time.Minute)
	h.seedDraft(draft)
	h.seedPublished("d1", []domain.PublishedToolVersion{
		{ID: "pub-1", ToolID: "d1", Version: 1, Snapshot: domain.ToolSnapshot{Name: "getPet"}},
	})

	if err := h.uc.Disable(context.Background(), "d1"); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if h.uow.withinCalls != 1 || h.uow.commitCalls != 1 || h.uow.rollbackCalls != 0 {
		t.Fatalf("uow within=%d commit=%d rollback=%d", h.uow.withinCalls, h.uow.commitCalls, h.uow.rollbackCalls)
	}
	if h.backend.updateDraftCalls != 1 {
		t.Fatalf("UpdateDraft calls = %d, want 1", h.backend.updateDraftCalls)
	}
	if h.backend.dissolveCalls != 1 {
		t.Fatalf("DissolveOnDisable calls = %d, want 1", h.backend.dissolveCalls)
	}
	updated := h.backend.committed.drafts["d1"]
	if updated.Status != domain.ToolStatusDisabled {
		t.Fatalf("draft status = %q, want Disabled", updated.Status)
	}
	if !updated.UpdatedAt.Equal(fixedNow) {
		t.Fatalf("UpdatedAt = %v, want %v", updated.UpdatedAt, fixedNow)
	}
	// Historical published versions are retained untouched.
	versions := h.backend.committed.published["d1"]
	if len(versions) != 1 || versions[0].ID != "pub-1" || versions[0].Snapshot.Name != "getPet" {
		t.Fatalf("published history altered on disable: %+v", versions)
	}
}

func TestDisableWithoutServerRepositorySucceeds(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	draft := baseDraft("d1")
	draft.Status = domain.ToolStatusPublished
	h.seedDraft(draft)
	h.uow.withoutServers = true

	if err := h.uc.Disable(context.Background(), "d1"); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDisabled {
		t.Fatal("draft status must become Disabled without a server repository")
	}
	if h.backend.dissolveCalls != 0 {
		t.Fatalf("DissolveOnDisable calls = %d, want 0", h.backend.dissolveCalls)
	}
}

func TestDisableRejectsInvalidTransitions(t *testing.T) {
	for _, status := range []domain.ToolStatus{
		domain.ToolStatusDraft,
		domain.ToolStatusDisabled,
		domain.ToolStatus("Bogus"),
	} {
		t.Run(string(status), func(t *testing.T) {
			h := newHarness()
			h.seedFixture()
			draft := baseDraft("d1")
			draft.Status = status
			h.seedDraft(draft)

			err := h.uc.Disable(context.Background(), "d1")
			requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishConflict)
			if h.backend.updateDraftCalls != 0 || h.backend.dissolveCalls != 0 {
				t.Fatalf("invalid disable wrote state: update=%d dissolve=%d",
					h.backend.updateDraftCalls, h.backend.dissolveCalls)
			}
			if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
				t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
			}
			if h.backend.committed.drafts["d1"].Status != status {
				t.Fatal("invalid disable mutated draft status")
			}
		})
	}
}

func TestDisableFailurePathsRollBack(t *testing.T) {
	dbUnavailable := domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "database unavailable; verify database connectivity and retry")

	t.Run("dissolve_failure_rolls_back_status", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		draft := baseDraft("d1")
		draft.Status = domain.ToolStatusPublished
		h.seedDraft(draft)
		h.backend.dissolveErr = dbUnavailable

		err := h.uc.Disable(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.uow.commitCalls != 0 || h.uow.rollbackCalls != 1 {
			t.Fatalf("commit=%d rollback=%d, want 0/1", h.uow.commitCalls, h.uow.rollbackCalls)
		}
		if h.backend.committed.drafts["d1"].Status != domain.ToolStatusPublished {
			t.Fatal("draft status must stay Published after dissolve failure")
		}
	})

	t.Run("update_failure_no_dissolve", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		draft := baseDraft("d1")
		draft.Status = domain.ToolStatusPublished
		h.seedDraft(draft)
		h.backend.updateDraftErr = dbUnavailable

		err := h.uc.Disable(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeDatabaseUnavailable)
		if h.backend.dissolveCalls != 0 {
			t.Fatalf("DissolveOnDisable calls = %d, want 0 after update failure", h.backend.dissolveCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
	})

	t.Run("not_found", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		err := h.uc.Disable(context.Background(), "missing")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
		if h.backend.updateDraftCalls != 0 {
			t.Fatal("missing draft must not update")
		}
	})

	t.Run("nil_draft", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.backend.getNil = true
		err := h.uc.Disable(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeNotFound)
	})

	t.Run("blank_id", func(t *testing.T) {
		h := newHarness()
		err := h.uc.Disable(context.Background(), " ")
		requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
		if h.uow.withinCalls != 0 {
			t.Fatal("blank id must not start a transaction")
		}
	})

	t.Run("missing_tool_repository", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.uow.withoutTools = true
		err := h.uc.Disable(context.Background(), "d1")
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	})
}

// ---------------------------------------------------------------------------
// Republish after disable, draft isolation and published immutability.
// ---------------------------------------------------------------------------

func TestRepublishAfterDisableCreatesNewVersionAndKeepsHistoryImmutable(t *testing.T) {
	h := newHarness()
	h.seedFixture()

	v1, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("first Publish() error = %v", err)
	}
	if v1.Version != 1 {
		t.Fatalf("first version = %d, want 1", v1.Version)
	}

	// Simulate draft edits after publish: draft and mappings change, published
	// snapshot must remain unaffected.
	draft := h.backend.committed.drafts["d1"]
	draft.Name = "getPetV2"
	draft.Description = "fetch a pet v2"
	draft.InputSchema["properties"].(map[string]any)["extra"] = map[string]any{"type": "string"}
	h.backend.committed.drafts["d1"] = draft
	ms := baseMappings()
	ms[0].RenamedTo = "id"
	h.backend.committed.params["d1"] = cloneParameterMappings(ms)
	h.backend.committed.outputs["d1"] = []domain.OutputMapping{
		{FieldPath: "id", NewName: "id"},
		{FieldPath: "data.title", NewName: "title"},
	}

	storedV1 := h.backend.committed.published["d1"][0]
	if storedV1.Snapshot.Name != "getPet" || storedV1.Snapshot.Description != "fetch a pet" {
		t.Fatalf("v1 snapshot changed after draft edit: %+v", storedV1.Snapshot)
	}
	if _, exists := storedV1.Snapshot.InputSchema["properties"].(map[string]any)["extra"]; exists {
		t.Fatal("v1 snapshot input schema changed after draft edit")
	}

	if err := h.uc.Disable(context.Background(), "d1"); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDisabled {
		t.Fatal("draft status must be Disabled")
	}

	v2, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("second Publish() error = %v", err)
	}
	if v2.Version != 2 || v2.ID != "pub-2" {
		t.Fatalf("second version = %+v, want version 2 / pub-2", v2)
	}
	if v2.Snapshot.Name != "getPetV2" || v2.Snapshot.Description != "fetch a pet v2" {
		t.Fatalf("v2 snapshot = %+v, want edited content", v2.Snapshot)
	}
	if _, exists := v2.Snapshot.InputSchema["properties"].(map[string]any)["extra"]; !exists {
		t.Fatal("v2 snapshot must include edited draft input schema")
	}
	if h.backend.committed.drafts["d1"].Status != domain.ToolStatusPublished {
		t.Fatal("draft status must return to Published after republish")
	}

	versions := h.backend.committed.published["d1"]
	if len(versions) != 2 {
		t.Fatalf("published versions len = %d, want 2", len(versions))
	}
	if versions[0].Version != 1 || versions[0].Snapshot.Name != "getPet" || versions[0].ID != "pub-1" {
		t.Fatalf("v1 history mutated after republish: %+v", versions[0])
	}
	if versions[1].Version != 2 || versions[1].Snapshot.Name != "getPetV2" {
		t.Fatalf("v2 stored = %+v", versions[1])
	}
}

func TestPublishedSnapshotIsDeepCopiedFromDraftAndMappings(t *testing.T) {
	h := newHarness()
	h.seedFixture()

	got, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}

	// Mutating the returned result must not mutate the stored version.
	got.Snapshot.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] = "number"
	got.Snapshot.ParameterMappings[0].RenamedTo = "changed"
	got.Snapshot.OutputMappings[0].NewName = "changed"
	got.Snapshot.ProtocolMetadata["protocol_version"] = "changed"
	stored := h.backend.committed.published["d1"][0].Snapshot
	if stored.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] != "string" {
		t.Fatal("stored snapshot input schema shares state with returned result")
	}
	if stored.ParameterMappings[0].RenamedTo != "id" {
		t.Fatal("stored snapshot parameter mappings share state with returned result")
	}
	if stored.OutputMappings[0].NewName != "id" {
		t.Fatal("stored snapshot output mappings share state with returned result")
	}
	if stored.ProtocolMetadata["protocol_version"] != "2025-06-18" {
		t.Fatal("stored snapshot protocol metadata shares state with returned result")
	}

	// Mutating committed draft after publish must not mutate stored snapshot.
	draft := h.backend.committed.drafts["d1"]
	draft.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] = "integer"
	h.backend.committed.drafts["d1"] = draft
	h.backend.committed.params["d1"][0].RenamedTo = "changedAgain"
	h.backend.committed.params["d1"][3].DefaultValue = "changedValue"
	storedAgain := h.backend.committed.published["d1"][0].Snapshot
	if storedAgain.InputSchema["properties"].(map[string]any)["id"].(map[string]any)["type"] != "string" {
		t.Fatal("stored snapshot input schema shares state with draft")
	}
	if storedAgain.ParameterMappings[0].RenamedTo != "id" {
		t.Fatal("stored snapshot parameter mappings share state with mapping store")
	}
	if storedAgain.ParameterMappings[3].CredentialRefID != nil {
		t.Fatal("stored snapshot credential placeholder must stay nil under P6")
	}
	if storedAgain.ParameterMappings[3].DefaultValue == nil || storedAgain.ParameterMappings[3].DefaultValue == "changedValue" {
		t.Fatal("stored snapshot default value shares state with mapping store")
	}
}

func TestPublishCredentialRefIDsAreRejectedByP6(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	ms := baseMappings()
	ms = append(ms,
		domain.ParameterMapping{
			Name: "otherKey", Location: domain.LocationHeader, TargetField: "X-Other-Key",
			Hidden: true, CredentialRefID: strPtr("cred_00"),
		},
		domain.ParameterMapping{
			Name: "dupKey", Location: domain.LocationHeader, TargetField: "X-Dup-Key",
			Hidden: true, CredentialRefID: strPtr("cred_01"),
		},
	)
	h.seedParams("d1", ms)

	_, err := h.uc.Publish(context.Background(), "d1")
	gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishValidationFailed)
	// All three placeholder mappings are reported (mapping 3 + the two added).
	if !hasDetail(gatewayErr.Details, "parameter_mappings[4].credential_ref_id", "no longer valid") ||
		!hasDetail(gatewayErr.Details, "parameter_mappings[5].credential_ref_id", "no longer valid") {
		t.Fatalf("details = %+v, want both added placeholders rejected", gatewayErr.Details)
	}
	if len(h.backend.committed.published["d1"]) != 0 {
		t.Fatal("P6 failure must not write a published version")
	}
}

// ---------------------------------------------------------------------------
// Context cancellation, deadline, nil context, nil use case and nil UoW.
// ---------------------------------------------------------------------------

func TestPublishContextCancellationAndDeadlineNoRetry(t *testing.T) {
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
			h.seedFixture()

			if _, err := h.uc.Publish(tc.ctx, "d1"); !errors.Is(err, tc.want) {
				t.Fatalf("Publish() error = %v, want %v", err, tc.want)
			}
			if err := h.uc.Disable(tc.ctx, "d1"); !errors.Is(err, tc.want) {
				t.Fatalf("Disable() error = %v, want %v", err, tc.want)
			}
			if h.uow.withinCalls != 0 || h.backend.getDraftCalls != 0 ||
				h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
				t.Fatalf("canceled context touched repositories: within=%d get=%d create=%d update=%d",
					h.uow.withinCalls, h.backend.getDraftCalls, h.backend.createPublishedCalls, h.backend.updateDraftCalls)
			}
		})
	}

	t.Run("canceled_inside_get_draft_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onGetDraft = func() { cancel() }

		if _, err := h.uc.Publish(ctx, "d1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Publish() error = %v, want context.Canceled", err)
		}
		if h.backend.getDraftCalls != 1 || h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
			t.Fatalf("get=%d create=%d update=%d, want 1/0/0",
				h.backend.getDraftCalls, h.backend.createPublishedCalls, h.backend.updateDraftCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}

		if err := h.uc.Disable(ctx, "d1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Disable() error = %v, want context.Canceled", err)
		}
	})

	t.Run("canceled_inside_list_mappings_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onListParams = func() { cancel() }

		if _, err := h.uc.Publish(ctx, "d1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Publish() error = %v, want context.Canceled", err)
		}
		if h.backend.listParamsCalls != 1 || h.backend.listOutputsCalls != 0 {
			t.Fatalf("listParams=%d listOutputs=%d, want 1/0",
				h.backend.listParamsCalls, h.backend.listOutputsCalls)
		}
		if h.backend.createPublishedCalls != 0 || h.backend.updateDraftCalls != 0 {
			t.Fatal("canceled publish wrote state")
		}
	})

	t.Run("canceled_inside_create_published_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onCreatePublished = func() { cancel() }

		if _, err := h.uc.Publish(ctx, "d1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Publish() error = %v, want context.Canceled", err)
		}
		if h.backend.createPublishedCalls != 1 {
			t.Fatalf("CreatePublishedVersion calls = %d, want exactly 1 (no retry)", h.backend.createPublishedCalls)
		}
		if h.backend.updateDraftCalls != 0 {
			t.Fatalf("UpdateDraft calls = %d, want 0", h.backend.updateDraftCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
		if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDraft {
			t.Fatal("draft status must stay Draft after canceled publish")
		}
		if len(h.backend.committed.published["d1"]) != 0 {
			t.Fatal("canceled publish committed a version")
		}
	})

	t.Run("canceled_inside_get_operation_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		draft := baseDraft("d1")
		draft.Status = domain.ToolStatusDraft
		h.seedDraft(draft)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onGetOperation = func() { cancel() }

		if _, err := h.uc.Publish(ctx, "d1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Publish() error = %v, want context.Canceled", err)
		}
		if h.backend.opGetCalls != 1 || h.backend.createPublishedCalls != 0 {
			t.Fatalf("opGet=%d create=%d, want 1/0", h.backend.opGetCalls, h.backend.createPublishedCalls)
		}
	})

	t.Run("canceled_inside_dissolve_no_retry", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		draft := baseDraft("d1")
		draft.Status = domain.ToolStatusPublished
		h.seedDraft(draft)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.backend.onDissolve = func() { cancel() }

		if err := h.uc.Disable(ctx, "d1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Disable() error = %v, want context.Canceled", err)
		}
		if h.backend.dissolveCalls != 1 {
			t.Fatalf("DissolveOnDisable calls = %d, want exactly 1 (no retry)", h.backend.dissolveCalls)
		}
		if h.uow.rollbackCalls != 1 || h.uow.commitCalls != 0 {
			t.Fatalf("rollback=%d commit=%d, want 1/0", h.uow.rollbackCalls, h.uow.commitCalls)
		}
		if h.backend.committed.drafts["d1"].Status != domain.ToolStatusPublished {
			t.Fatal("draft status must stay Published after canceled disable")
		}
	})
}

func TestPublishNilContextNilUseCaseAndNilUoW(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	if _, err := h.uc.Publish(nil, "d1"); err != nil {
		t.Fatalf("Publish(nil ctx) error = %v", err)
	}
	if err := h.uc.Disable(nil, "d1"); err != nil {
		t.Fatalf("Disable(nil ctx) error = %v", err)
	}

	var nilUseCase *UseCase
	if _, err := nilUseCase.Publish(context.Background(), "d1"); err == nil {
		t.Fatal("nil use case Publish must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
	if err := nilUseCase.Disable(context.Background(), "d1"); err == nil {
		t.Fatal("nil use case Disable must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}

	uc := NewUseCase(nil)
	if _, err := uc.Publish(context.Background(), "d1"); err == nil {
		t.Fatal("nil uow Publish must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
	if err := uc.Disable(context.Background(), "d1"); err == nil {
		t.Fatal("nil uow Disable must fail")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
}

func TestPublishIDGeneratorFailureAndEmptyID(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	h.uc.newID = func() (string, error) { return "", errors.New("entropy failure") }
	if _, err := h.uc.Publish(context.Background(), "d1"); err == nil {
		t.Fatal("Publish() must fail when identifier generation fails")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
	if h.uow.withinCalls != 0 {
		t.Fatal("identifier generation failure must not start a transaction")
	}

	h2 := newHarness()
	h2.seedFixture()
	h2.uc.newID = func() (string, error) { return "  ", nil }
	if _, err := h2.uc.Publish(context.Background(), "d1"); err == nil {
		t.Fatal("Publish() must fail on empty identifier")
	} else {
		requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
	}
}

// ---------------------------------------------------------------------------
// Static dependency boundary check.
// ---------------------------------------------------------------------------

func TestPublishPackageImportsAreNeutral(t *testing.T) {
	allowed := map[string]bool{
		"context":      true,
		"crypto/rand":  true,
		"encoding/hex": true,
		"errors":       true,
		"fmt":          true,
		"sort":         true,
		"strings":      true,
		"time":         true,
		"github.com/api2mcp/gateway/internal/application/ports": true,
		"github.com/api2mcp/gateway/internal/domain":            true,
	}
	for _, file := range []string{"publish.go"} {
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

// ---------------------------------------------------------------------------
// v0.3 checklist: P5 header collision, P7 service credential, P9 risk bounds
// and the tool.published audit event (publish-validation-v0.3.md §2/§3).
// ---------------------------------------------------------------------------

func TestPublishP5CredentialHeaderCollisionRejected(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cred   domain.Credential
		header string
	}{
		{"api_key_header", domain.Credential{ID: "cred-1", Type: domain.CredTypeAPIKey, HeaderName: "X-Api-Key", Status: domain.CredentialStatusActive, ActiveVersion: 1}, "X-Api-Key"},
		{"api_key_header_case_insensitive", domain.Credential{ID: "cred-1", Type: domain.CredTypeAPIKey, HeaderName: "X-Api-Key", Status: domain.CredentialStatusActive, ActiveVersion: 1}, "x-api-key"},
		{"bearer_authorization", domain.Credential{ID: "cred-1", Type: domain.CredTypeBearer, Status: domain.CredentialStatusActive, ActiveVersion: 1}, "Authorization"},
		{"basic_authorization", domain.Credential{ID: "cred-1", Type: domain.CredTypeBasic, Status: domain.CredentialStatusActive, ActiveVersion: 1}, "authorization"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedFixture()
			h.seedCredential(tc.cred)
			credID := tc.cred.ID
			h.seedService(domain.ApiService{ID: "svc-1", Name: "pets", Status: domain.ServiceStatusActive, ActiveCredentialID: &credID})
			ms := baseMappings()
			ms[2].TargetField = tc.header
			h.seedParams("d1", ms)

			_, err := h.uc.Publish(context.Background(), "d1")
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishValidationFailed)
			if !hasDetail(gatewayErr.Details, "parameter_mappings[2].target_field", "service credential") {
				t.Fatalf("details = %+v, want P5 collision detail", gatewayErr.Details)
			}
			if len(h.backend.committed.published["d1"]) != 0 {
				t.Fatal("P5 failure must not write")
			}
		})
	}
}

func TestPublishP5NoCredentialMeansNoCollisionCheck(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	// No active credential on the service: same header maps freely.
	if _, err := h.uc.Publish(context.Background(), "d1"); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
}

func TestPublishP7ServiceCredentialStates(t *testing.T) {
	cases := []struct {
		name       string
		credential *domain.Credential
		wantSubstr string
	}{
		{"missing", nil, "does not exist"},
		{"disabled", &domain.Credential{ID: "cred-1", Type: domain.CredTypeAPIKey, HeaderName: "X-Api-Key", Status: domain.CredentialStatusDisabled, ActiveVersion: 1}, "disabled or has no active version"},
		{"no_active_version", &domain.Credential{ID: "cred-1", Type: domain.CredTypeAPIKey, HeaderName: "X-Api-Key", Status: domain.CredentialStatusActive, ActiveVersion: 0}, "disabled or has no active version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.seedFixture()
			if tc.credential != nil {
				h.seedCredential(*tc.credential)
			}
			credID := "cred-1"
			h.seedService(domain.ApiService{ID: "svc-1", Name: "pets", Status: domain.ServiceStatusActive, ActiveCredentialID: &credID})

			_, err := h.uc.Publish(context.Background(), "d1")
			gatewayErr := requireGatewayError(t, err, domain.CategoryValidation, domain.CodePublishValidationFailed)
			if !hasDetail(gatewayErr.Details, "service.active_credential_id", tc.wantSubstr) {
				t.Fatalf("details = %+v, want %q", gatewayErr.Details, tc.wantSubstr)
			}
		})
	}

	t.Run("active_credential_passes", func(t *testing.T) {
		h := newHarness()
		h.seedFixture()
		h.seedCredential(domain.Credential{ID: "cred-1", Type: domain.CredTypeAPIKey, HeaderName: "X-Api-Key", Status: domain.CredentialStatusActive, ActiveVersion: 1})
		credID := "cred-1"
		h.seedService(domain.ApiService{ID: "svc-1", Name: "pets", Status: domain.ServiceStatusActive, ActiveCredentialID: &credID})
		if _, err := h.uc.Publish(context.Background(), "d1"); err != nil {
			t.Fatalf("Publish() error = %v", err)
		}
	})

	t.Run("no_credential_configured_passes", func(t *testing.T) {
		// V3A2-09: a service without an active credential is not an error.
		h := newHarness()
		h.seedFixture()
		if _, err := h.uc.Publish(context.Background(), "d1"); err != nil {
			t.Fatalf("Publish() error = %v", err)
		}
	})
}

type recordingAudit struct {
	events  []*domain.AuditEvent
	failErr error
}

func (a *recordingAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	if a.failErr != nil {
		return a.failErr
	}
	a.events = append(a.events, e)
	return nil
}

func (a *recordingAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.events = append(a.events, e)
	return nil
}

func TestPublishAuditToolPublishedWrittenInTransaction(t *testing.T) {
	h := newHarness()
	audit := &recordingAudit{}
	h.uc.audit = audit
	h.seedFixture()

	got, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if len(audit.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(audit.events))
	}
	ev := audit.events[0]
	if ev.Action != "tool.published" || ev.ResourceType != domain.AuditResourceTool || ev.ResourceID != "d1" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.Outcome != domain.AuditOutcomeSuccess || ev.ActorType != domain.AuditActorSystem {
		t.Fatalf("event actor/outcome = %+v", ev)
	}
	if ev.Details["tool_version"] != got.Version || ev.Details["tool_id"] != "d1" {
		t.Fatalf("details = %+v", ev.Details)
	}
	if ev.PolicyVersion == nil || *ev.PolicyVersion != 1 {
		t.Fatalf("policy_version = %v, want 1", ev.PolicyVersion)
	}
	if h.uow.commitCalls != 1 {
		t.Fatalf("commit calls = %d, want 1 (audit written inside tx)", h.uow.commitCalls)
	}
}

func TestPublishAuditFailureRollsBackPublish(t *testing.T) {
	h := newHarness()
	audit := &recordingAudit{failErr: errors.New("audit store down")}
	h.uc.audit = audit
	h.seedFixture()

	_, err := h.uc.Publish(context.Background(), "d1")
	if err == nil {
		t.Fatal("audit failure must fail the publish (fail-closed)")
	}
	if h.uow.commitCalls != 0 {
		t.Fatalf("commit calls = %d, want 0", h.uow.commitCalls)
	}
	if h.backend.committed.drafts["d1"].Status != domain.ToolStatusDraft {
		t.Fatal("draft must stay Draft after audit failure rollback")
	}
	if len(h.backend.committed.published["d1"]) != 0 {
		t.Fatalf("published versions committed despite audit failure: %+v", h.backend.committed.published["d1"])
	}
}

func TestPublishP9HighCriticalPolicyConstraints(t *testing.T) {
	h := newHarness()
	h.seedFixture()
	pol := basePolicy("d1")
	pol.RiskLevel = domain.RiskHigh
	pol.AllowAllAuthenticated = false
	pol.AllowRoles = []string{"role:security-administrator"}
	pol.ConfirmationRequired = true
	h.seedPolicy(pol)

	got, err := h.uc.Publish(context.Background(), "d1")
	if err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if got.Snapshot.CredentialRefIDs != nil {
		t.Fatalf("CredentialRefIDs = %v, want nil", got.Snapshot.CredentialRefIDs)
	}
}
