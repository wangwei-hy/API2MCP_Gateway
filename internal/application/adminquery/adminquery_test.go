package adminquery

import (
	"context"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type aqServices struct{ items []domain.ApiService }

func (r *aqServices) Create(context.Context, *domain.ApiService) error        { return nil }
func (r *aqServices) Get(context.Context, string) (*domain.ApiService, error) { return nil, nil }
func (r *aqServices) List(_ context.Context, q ports.ListQuery) ([]domain.ApiService, int, error) {
	return r.items, len(r.items), nil
}
func (r *aqServices) Update(context.Context, *domain.ApiService) error { return nil }
func (r *aqServices) UpdateActiveCredential(context.Context, *domain.ApiService) error {
	return nil
}
func (r *aqServices) Delete(context.Context, string) error { return nil }

type aqSpecs struct {
	byService map[string][]domain.SpecVersion
}

func (r *aqSpecs) Create(context.Context, *domain.SpecVersion) error        { return nil }
func (r *aqSpecs) Get(context.Context, string) (*domain.SpecVersion, error) { return nil, nil }
func (r *aqSpecs) List(_ context.Context, serviceID string) ([]domain.SpecVersion, error) {
	return r.byService[serviceID], nil
}
func (r *aqSpecs) Exists(context.Context, string, string) (bool, error) { return false, nil }
func (r *aqSpecs) References(context.Context, string) ([]ports.Reference, error) {
	return nil, nil
}

type aqOps struct{}

func (aqOps) List(context.Context, string, ports.OperationFilter, ports.Page) ([]domain.Operation, int, error) {
	return nil, 0, nil
}
func (aqOps) Get(context.Context, string) (*domain.Operation, error)        { return nil, nil }
func (aqOps) CreateBatch(context.Context, string, []domain.Operation) error { return nil }

type aqTools struct {
	drafts    []domain.ToolDraft
	published map[string]*domain.PublishedToolVersion
}

func (r *aqTools) CreateDraft(context.Context, *domain.ToolDraft) error        { return nil }
func (r *aqTools) GetDraft(context.Context, string) (*domain.ToolDraft, error) { return nil, nil }
func (r *aqTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return r.drafts, len(r.drafts), nil
}
func (r *aqTools) UpdateDraft(context.Context, *domain.ToolDraft) error       { return nil }
func (r *aqTools) DeleteDraft(context.Context, string) error                  { return nil }
func (r *aqTools) ExistsByName(context.Context, string, string) (bool, error) { return false, nil }
func (r *aqTools) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	return nil
}
func (r *aqTools) LatestPublished(_ context.Context, toolID string) (*domain.PublishedToolVersion, error) {
	return r.published[toolID], nil
}
func (r *aqTools) References(context.Context, string) ([]ports.Reference, error) { return nil, nil }

type aqServers struct{ items []domain.McpServer }

func (r *aqServers) Create(context.Context, *domain.McpServer) error        { return nil }
func (r *aqServers) Get(context.Context, string) (*domain.McpServer, error) { return nil, nil }
func (r *aqServers) GetByEndpoint(context.Context, string) (*domain.McpServer, error) {
	return nil, nil
}
func (r *aqServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	return r.items, len(r.items), nil
}
func (r *aqServers) ExistsByName(context.Context, string) (bool, error)     { return false, nil }
func (r *aqServers) ExistsByEndpoint(context.Context, string) (bool, error) { return false, nil }
func (r *aqServers) Update(context.Context, *domain.McpServer) error        { return nil }
func (r *aqServers) Delete(context.Context, string) error                   { return nil }
func (r *aqServers) Associate(context.Context, string, string) error        { return nil }
func (r *aqServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (r *aqServers) Associations(context.Context, string) ([]domain.ServerToolAssociation, error) {
	return nil, nil
}
func (r *aqServers) DissolveOnDisable(context.Context, string) error { return nil }

func newAQFixture() *UseCase {
	u, err := NewUseCase(ports.Repositories{
		Services:   &aqServices{items: []domain.ApiService{{ID: "s1"}, {ID: "s2"}}},
		Specs:      &aqSpecs{byService: map[string][]domain.SpecVersion{"s1": {{ID: "v1", ServiceID: "s1"}, {ID: "v2", ServiceID: "s1"}}, "s2": {{ID: "v3", ServiceID: "s2"}}}},
		Operations: aqOps{},
		Tools: &aqTools{
			drafts: []domain.ToolDraft{
				{ID: "t1", Status: domain.ToolStatusPublished},
				{ID: "t2", Status: domain.ToolStatusDisabled},
				{ID: "t3", Status: domain.ToolStatusDraft},
			},
			published: map[string]*domain.PublishedToolVersion{"t1": {ID: "p1", ToolID: "t1", Version: 1}},
		},
		Servers: &aqServers{items: []domain.McpServer{{ID: "srv1", Enabled: true}, {ID: "srv2", Enabled: false}}},
	})
	if err != nil {
		panic(err)
	}
	return u
}

func TestDashboardCounts(t *testing.T) {
	u := newAQFixture()
	counts, err := u.Dashboard(context.Background())
	if err != nil {
		t.Fatalf("Dashboard: %v", err)
	}
	if counts.Services != 2 || counts.SpecVersions != 3 || counts.ToolDrafts != 3 ||
		counts.PublishedTools != 1 || counts.PublishedVersions != 1 || counts.DisabledTools != 1 ||
		counts.Servers != 2 || counts.EnabledServers != 1 {
		t.Fatalf("counts = %+v", counts)
	}
}

func TestAdminListKindsAndUnknownKind(t *testing.T) {
	u := newAQFixture()
	ctx := context.Background()
	for _, kind := range []ResourceKind{KindService, KindServer, KindTool} {
		res, err := u.List(ctx, kind, ListFilter{}, ports.Page{Offset: 0, Limit: 10})
		if err != nil || res.Total == 0 || res.Page != 1 {
			t.Fatalf("kind %s: res=%+v err=%v", kind, res, err)
		}
	}
	if _, err := u.List(ctx, ResourceKind("bogus"), ListFilter{}, ports.Page{}); !domain.HasCode(err, domain.CodeInvalidArguments) {
		t.Fatalf("unknown kind err = %v", err)
	}
}
