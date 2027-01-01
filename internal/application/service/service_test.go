package service

import (
	"context"
	"errors"
	"testing"

	"github.com/api2mcp/gateway/internal/application/importpipeline"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type svcRepo struct {
	items map[string]*domain.ApiService
}

func (r *svcRepo) Create(_ context.Context, s *domain.ApiService) error {
	cp := *s
	r.items[s.ID] = &cp
	return nil
}
func (r *svcRepo) Get(_ context.Context, id string) (*domain.ApiService, error) {
	v, ok := r.items[id]
	if !ok {
		return nil, nil
	}
	cp := *v
	return &cp, nil
}
func (r *svcRepo) List(_ context.Context, q ports.ListQuery) ([]domain.ApiService, int, error) {
	out := make([]domain.ApiService, 0, len(r.items))
	for _, v := range r.items {
		out = append(out, *v)
	}
	return out, len(out), nil
}
func (r *svcRepo) Update(_ context.Context, s *domain.ApiService) error {
	cp := *s
	r.items[s.ID] = &cp
	return nil
}
func (r *svcRepo) UpdateActiveCredential(_ context.Context, s *domain.ApiService) error {
	v, ok := r.items[s.ID]
	if !ok {
		return nil
	}
	v.ActiveCredentialID = s.ActiveCredentialID
	v.UpdatedAt = s.UpdatedAt
	return nil
}
func (r *svcRepo) Delete(_ context.Context, id string) error {
	delete(r.items, id)
	return nil
}

type svcSpecs struct {
	items map[string][]domain.SpecVersion
}

func (r *svcSpecs) Create(_ context.Context, v *domain.SpecVersion) error {
	cp := *v
	r.items[v.ServiceID] = append(r.items[v.ServiceID], cp)
	return nil
}
func (r *svcSpecs) Get(_ context.Context, id string) (*domain.SpecVersion, error) {
	for _, list := range r.items {
		for i := range list {
			if list[i].ID == id {
				cp := list[i]
				return &cp, nil
			}
		}
	}
	return nil, nil
}
func (r *svcSpecs) List(_ context.Context, serviceID string) ([]domain.SpecVersion, error) {
	return append([]domain.SpecVersion(nil), r.items[serviceID]...), nil
}
func (r *svcSpecs) Exists(_ context.Context, serviceID, version string) (bool, error) {
	for _, s := range r.items[serviceID] {
		if s.Version == version {
			return true, nil
		}
	}
	return false, nil
}
func (r *svcSpecs) References(context.Context, string) ([]ports.Reference, error) { return nil, nil }

type svcOps struct{}

func (svcOps) List(context.Context, string, ports.OperationFilter, ports.Page) ([]domain.Operation, int, error) {
	return nil, 0, nil
}
func (svcOps) Get(context.Context, string) (*domain.Operation, error)        { return nil, nil }
func (svcOps) CreateBatch(context.Context, string, []domain.Operation) error { return nil }

type svcTools struct{}

func (svcTools) CreateDraft(context.Context, *domain.ToolDraft) error        { return nil }
func (svcTools) GetDraft(context.Context, string) (*domain.ToolDraft, error) { return nil, nil }
func (svcTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return nil, 0, nil
}
func (svcTools) UpdateDraft(context.Context, *domain.ToolDraft) error       { return nil }
func (svcTools) DeleteDraft(context.Context, string) error                  { return nil }
func (svcTools) ExistsByName(context.Context, string, string) (bool, error) { return false, nil }
func (svcTools) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	return nil
}
func (svcTools) LatestPublished(context.Context, string) (*domain.PublishedToolVersion, error) {
	return nil, nil
}
func (svcTools) References(context.Context, string) ([]ports.Reference, error) { return nil, nil }

type svcImporter struct {
	doc *domain.SpecDocument
	err error
}

func (i svcImporter) Import(context.Context, string, SpecImportLimits) (*domain.SpecDocument, error) {
	return i.doc, i.err
}

func newSvcFixture() (*UseCase, *svcRepo, *svcSpecs) {
	svcs := &svcRepo{items: map[string]*domain.ApiService{}}
	specs := &svcSpecs{items: map[string][]domain.SpecVersion{}}
	repos := ports.Repositories{
		Services: svcs, Specs: specs, Operations: svcOps{}, Tools: svcTools{},
	}
	u, err := NewUseCase(repos, svcImporter{})
	if err != nil {
		panic(err)
	}
	return u, svcs, specs
}

func TestServiceCRUDAndBaseURLValidation(t *testing.T) {
	u, _, _ := newSvcFixture()
	ctx := context.Background()
	created, err := u.Create(ctx, ServiceCreateInput{Name: "petstore", Description: "d", Tags: []string{"a"}, BaseURL: "http://127.0.0.1:9090/"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ID == "" || created.Status != domain.ServiceStatusActive || created.BaseURL != "http://127.0.0.1:9090" {
		t.Fatalf("created = %+v", created)
	}
	got, err := u.Get(ctx, created.ID)
	if err != nil || got.Name != "petstore" {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if err := u.Update(ctx, ServiceUpdateInput{ID: created.ID, Name: "petstore2", BaseURL: "https://example.com"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got, _ := u.Get(ctx, created.ID); got.Name != "petstore2" || got.BaseURL != "https://example.com" {
		t.Fatalf("after update = %+v", got)
	}
	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("Disable idempotent: %v", err)
	}
	if err := u.Enable(ctx, created.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := u.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestServiceCreateRejectsInvalidInput(t *testing.T) {
	u, _, _ := newSvcFixture()
	ctx := context.Background()
	cases := []ServiceCreateInput{
		{Name: "", BaseURL: "http://127.0.0.1:9090"},
		{Name: "x", BaseURL: ""},
		{Name: "x", BaseURL: "ftp://127.0.0.1"},
		{Name: "x", BaseURL: "http://user:pass@127.0.0.1:9090"},
		{Name: "x", BaseURL: "http://169.254.169.254/latest"},
		{Name: "x", BaseURL: "http://127.0.0.1:9090?x=1"},
	}
	for i, in := range cases {
		if _, err := u.Create(ctx, in); !domain.HasCode(err, domain.CodeInvalidArguments) {
			t.Fatalf("case %d: err=%v", i, err)
		}
	}
}

func TestServiceDeleteBlockedBySpecReference(t *testing.T) {
	u, _, specs := newSvcFixture()
	ctx := context.Background()
	created, _ := u.Create(ctx, ServiceCreateInput{Name: "svc", BaseURL: "http://127.0.0.1:9090"})
	specs.items[created.ID] = []domain.SpecVersion{{ID: "spec-1", ServiceID: created.ID, Version: "v1"}}
	err := u.Delete(ctx, created.ID)
	var ge *domain.GatewayError
	if !errors.As(err, &ge) || ge.Code != domain.CodeReferenceInUse || len(ge.Details) == 0 {
		t.Fatalf("delete error = %v", err)
	}
}

func TestServiceImportSpecRejectsDuplicateAndErrors(t *testing.T) {
	u, svcs, specs := newSvcFixture()
	ctx := context.Background()
	created, _ := u.Create(ctx, ServiceCreateInput{Name: "svc", BaseURL: "http://127.0.0.1:9090"})
	specs.items[created.ID] = []domain.SpecVersion{{ID: "spec-1", ServiceID: created.ID, Version: "v1"}}
	doc := &domain.SpecDocument{Path: "fixture.yaml", SHA256: "h", Format: domain.FormatYAML, RawSpec: []byte("x"), Data: map[string]any{}}
	uImp, err := NewUseCase(ports.Repositories{Services: svcs, Specs: specs, Operations: svcOps{}, Tools: svcTools{}}, svcImporter{doc: doc})
	if err != nil {
		t.Fatalf("NewUseCase: %v", err)
	}
	_, err = uImp.ImportSpec(ctx, SpecImportInput{ServiceID: created.ID, Version: "v1", Path: "testdata/openapi/petstore.json"})
	if !domain.HasCode(err, domain.CodeSpecVersionExists) {
		t.Fatalf("duplicate version err = %v", err)
	}
	if _, err := u.ImportSpec(ctx, SpecImportInput{ServiceID: created.ID, Version: "", Path: "x"}); !domain.HasCode(err, domain.CodeInvalidArguments) {
		t.Fatalf("missing version err = %v", err)
	}
	uBad, _ := NewUseCase(ports.Repositories{Services: &svcRepo{items: map[string]*domain.ApiService{}}, Specs: new(svcSpecs), Operations: svcOps{}, Tools: svcTools{}}, svcImporter{err: domain.NewError(domain.CategoryValidation, domain.CodeInvalidSpec, "bad spec")})
	badSvc := &domain.ApiService{ID: "s1", Name: "s", BaseURL: "http://127.0.0.1:9090", Status: domain.ServiceStatusActive}
	_ = uBad.repos.Services.Create(ctx, badSvc)
	if _, err := uBad.ImportSpec(ctx, SpecImportInput{ServiceID: "s1", Version: "v1", Path: "x"}); !domain.HasCode(err, domain.CodeInvalidSpec) {
		t.Fatalf("importer error = %v", err)
	}
	_ = importpipeline.PersistInput{}
}
