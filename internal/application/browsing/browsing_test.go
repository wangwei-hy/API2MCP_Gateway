package browsing

import (
	"context"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type brSpecs struct {
	items map[string]*domain.SpecVersion
}

func (r *brSpecs) Create(context.Context, *domain.SpecVersion) error { return nil }
func (r *brSpecs) Get(_ context.Context, id string) (*domain.SpecVersion, error) {
	return r.items[id], nil
}
func (r *brSpecs) List(context.Context, string) ([]domain.SpecVersion, error) { return nil, nil }
func (r *brSpecs) Exists(context.Context, string, string) (bool, error)       { return false, nil }
func (r *brSpecs) References(context.Context, string) ([]ports.Reference, error) {
	return nil, nil
}

type brOps struct{ items map[string]*domain.Operation }

func (r *brOps) List(_ context.Context, specVersionID string, f ports.OperationFilter, p ports.Page) ([]domain.Operation, int, error) {
	out := []domain.Operation{}
	for _, op := range r.items {
		if op.SpecVersionID != specVersionID {
			continue
		}
		if f.Method != "" && op.Method != f.Method {
			continue
		}
		out = append(out, *op)
	}
	return out, len(out), nil
}
func (r *brOps) Get(_ context.Context, id string) (*domain.Operation, error)   { return r.items[id], nil }
func (r *brOps) CreateBatch(context.Context, string, []domain.Operation) error { return nil }

func newBrFixture() (*UseCase, *brOps) {
	ops := &brOps{items: map[string]*domain.Operation{
		"op-1": {ID: "op-1", SpecVersionID: "spec-1", Method: "GET", Path: "/pets/{id}", OperationID: "getPet"},
		"op-2": {ID: "op-2", SpecVersionID: "spec-1", Method: "POST", Path: "/pets", OperationID: "createPet", Unsupported: []domain.DiagnosticReason{domain.ReasonCookieParam}},
	}}
	u, err := NewUseCase(ports.Repositories{
		Specs:      &brSpecs{items: map[string]*domain.SpecVersion{"spec-1": {ID: "spec-1", ServiceID: "svc-1", Version: "v1"}}},
		Operations: ops,
	})
	if err != nil {
		panic(err)
	}
	return u, ops
}

func TestBrowsingListAndFilters(t *testing.T) {
	u, _ := newBrFixture()
	ctx := context.Background()
	page, err := u.List(ctx, "spec-1", ports.OperationFilter{}, ports.Page{Limit: 10})
	if err != nil || page.Total != 2 || page.Page != 1 || page.Size != 10 {
		t.Fatalf("List = %+v, %v", page, err)
	}
	page, err = u.List(ctx, "spec-1", ports.OperationFilter{Method: "GET"}, ports.Page{Limit: 10})
	if err != nil || page.Total != 1 || page.Items[0].ID != "op-1" {
		t.Fatalf("method filter = %+v, %v", page, err)
	}
	if _, err := u.List(ctx, "spec-missing", ports.OperationFilter{}, ports.Page{}); !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("missing spec err = %v", err)
	}
	if _, err := u.List(ctx, "", ports.OperationFilter{}, ports.Page{}); !domain.HasCode(err, domain.CodeInvalidArguments) {
		t.Fatalf("empty spec err = %v", err)
	}
}

func TestBrowsingDetailMarksUnsupported(t *testing.T) {
	u, _ := newBrFixture()
	detail, err := u.Detail(context.Background(), "op-2")
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if detail.CanCreateTool || len(detail.Unsupported) != 1 || detail.Unsupported[0] != domain.ReasonCookieParam {
		t.Fatalf("detail = %+v", detail)
	}
	detail, err = u.Detail(context.Background(), "op-1")
	if err != nil || !detail.CanCreateTool {
		t.Fatalf("op-1 detail = %+v, %v", detail, err)
	}
	if _, err := u.Detail(context.Background(), "missing"); !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("missing detail err = %v", err)
	}
}

func TestBrowsingHonorsCanceledContext(t *testing.T) {
	u, _ := newBrFixture()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := u.List(ctx, "spec-1", ports.OperationFilter{}, ports.Page{}); err == nil {
		t.Fatal("expected ctx error")
	}
	if _, err := u.Detail(ctx, "op-1"); err == nil {
		t.Fatal("expected ctx error")
	}
}
