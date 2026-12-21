package servermgmt

import (
	"context"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type smServers struct {
	items  map[string]*domain.McpServer
	assocs map[string][]domain.ServerToolAssociation
}

func (r *smServers) Create(_ context.Context, s *domain.McpServer) error {
	cp := *s
	r.items[s.ID] = &cp
	return nil
}
func (r *smServers) Get(_ context.Context, id string) (*domain.McpServer, error) {
	v, ok := r.items[id]
	if !ok {
		return nil, nil
	}
	cp := *v
	return &cp, nil
}
func (r *smServers) GetByEndpoint(_ context.Context, endpoint string) (*domain.McpServer, error) {
	for _, s := range r.items {
		if s.Endpoint == endpoint {
			return s, nil
		}
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
}
func (r *smServers) List(_ context.Context, p ports.Page) ([]domain.McpServer, int, error) {
	out := make([]domain.McpServer, 0, len(r.items))
	for _, s := range r.items {
		out = append(out, *s)
	}
	return out, len(out), nil
}
func (r *smServers) ExistsByName(_ context.Context, name string) (bool, error) {
	for _, s := range r.items {
		if s.Name == name {
			return true, nil
		}
	}
	return false, nil
}
func (r *smServers) ExistsByEndpoint(_ context.Context, endpoint string) (bool, error) {
	for _, s := range r.items {
		if s.Endpoint == endpoint {
			return true, nil
		}
	}
	return false, nil
}
func (r *smServers) Update(_ context.Context, s *domain.McpServer) error {
	cp := *s
	r.items[s.ID] = &cp
	return nil
}
func (r *smServers) Delete(_ context.Context, id string) error {
	delete(r.items, id)
	return nil
}
func (r *smServers) Associate(_ context.Context, serverID, toolID string) error {
	r.assocs[serverID] = append(r.assocs[serverID], domain.ServerToolAssociation{ID: "a", ServerID: serverID, ToolID: toolID})
	return nil
}
func (r *smServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (r *smServers) Associations(_ context.Context, serverID string) ([]domain.ServerToolAssociation, error) {
	return append([]domain.ServerToolAssociation(nil), r.assocs[serverID]...), nil
}
func (r *smServers) DissolveOnDisable(context.Context, string) error { return nil }

type smTools struct{ drafts map[string]*domain.ToolDraft }

func (r *smTools) CreateDraft(context.Context, *domain.ToolDraft) error { return nil }
func (r *smTools) GetDraft(_ context.Context, id string) (*domain.ToolDraft, error) {
	return r.drafts[id], nil
}
func (r *smTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	return nil, 0, nil
}
func (r *smTools) UpdateDraft(context.Context, *domain.ToolDraft) error       { return nil }
func (r *smTools) DeleteDraft(context.Context, string) error                  { return nil }
func (r *smTools) ExistsByName(context.Context, string, string) (bool, error) { return false, nil }
func (r *smTools) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	return nil
}
func (r *smTools) LatestPublished(context.Context, string) (*domain.PublishedToolVersion, error) {
	return nil, nil
}
func (r *smTools) References(context.Context, string) ([]ports.Reference, error) { return nil, nil }

func newSMFixture() (*UseCase, *smServers, *smTools) {
	servers := &smServers{items: map[string]*domain.McpServer{}, assocs: map[string][]domain.ServerToolAssociation{}}
	tools := &smTools{drafts: map[string]*domain.ToolDraft{
		"t-pub":   {ID: "t-pub", Name: "getPet", Status: domain.ToolStatusPublished},
		"t-dis":   {ID: "t-dis", Name: "other", Status: domain.ToolStatusDisabled},
		"t-other": {ID: "t-other", Name: "getPet2", Status: domain.ToolStatusPublished},
	}}
	u, err := NewUseCase(ports.Repositories{Servers: servers, Tools: tools})
	if err != nil {
		panic(err)
	}
	return u, servers, tools
}

func TestServerLifecycleAndEndpointValidation(t *testing.T) {
	u, _, _ := newSMFixture()
	ctx := context.Background()
	created, err := u.Create(ctx, ServerCreateInput{Name: "sales-mcp", Endpoint: "/mcp/sales/"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Endpoint != "/mcp/sales" || !created.Enabled || created.Transport != "streamable_http" {
		t.Fatalf("created = %+v", created)
	}
	if _, err := u.Create(ctx, ServerCreateInput{Name: "dup", Endpoint: "/mcp/sales"}); !domain.HasCode(err, domain.CodeEndpointConflict) {
		t.Fatalf("duplicate endpoint err = %v", err)
	}
	for _, ep := range []string{"", "mcp/sales", "/mcp/../x", "/healthz", "/api/v1/x", "/mcp/x?y=1"} {
		if _, err := u.Create(ctx, ServerCreateInput{Name: "bad", Endpoint: ep}); err == nil {
			t.Fatalf("endpoint %q must be rejected", ep)
		}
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
	if err := u.Update(ctx, ServerUpdateInput{ID: created.ID, Name: "support-mcp", Endpoint: "/mcp/support"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
}

func TestServerAssociateRules(t *testing.T) {
	u, _, _ := newSMFixture()
	ctx := context.Background()
	s1, _ := u.Create(ctx, ServerCreateInput{Name: "s1", Endpoint: "/mcp/s1"})
	if err := u.Associate(ctx, s1.ID, "t-pub"); err != nil {
		t.Fatalf("associate published: %v", err)
	}
	if err := u.Associate(ctx, s1.ID, "t-pub"); err != nil {
		t.Fatalf("re-associate must be idempotent: %v", err)
	}
	if err := u.Associate(ctx, s1.ID, "t-dis"); !domain.HasCode(err, domain.CodeToolNotPublished) {
		t.Fatalf("disabled tool err = %v", err)
	}
	if err := u.Associate(ctx, s1.ID, "t-other"); err != nil {
		t.Fatalf("different name allowed: %v", err)
	}
	// Name conflict: a second server with the same tool name
	u2, servers2, tools2 := newSMFixture()
	srv, _ := u2.Create(ctx, ServerCreateInput{Name: "s2", Endpoint: "/mcp/s2"})
	_ = servers2.Associate(ctx, srv.ID, "t-pub")
	tools2.drafts["t-pub2"] = &domain.ToolDraft{ID: "t-pub2", Name: "getPet", Status: domain.ToolStatusPublished}
	if err := u2.Associate(ctx, srv.ID, "t-pub2"); !domain.HasCode(err, domain.CodeNameConflict) {
		t.Fatalf("name conflict err = %v", err)
	}
}

func TestServerDeleteBlockedByAssociation(t *testing.T) {
	u, _, _ := newSMFixture()
	ctx := context.Background()
	s1, _ := u.Create(ctx, ServerCreateInput{Name: "s1", Endpoint: "/mcp/s1"})
	if err := u.Associate(ctx, s1.ID, "t-pub"); err != nil {
		t.Fatalf("associate: %v", err)
	}
	if err := u.Delete(ctx, s1.ID); !domain.HasCode(err, domain.CodeReferenceInUse) {
		t.Fatalf("delete associated err = %v", err)
	}
}

func TestServerClientConfigHasNoCredentials(t *testing.T) {
	u, _, _ := newSMFixture()
	ctx := context.Background()
	s1, _ := u.Create(ctx, ServerCreateInput{Name: "sales-mcp", Endpoint: "/mcp/sales"})
	cfg, err := u.ClientConfig(ctx, s1.ID)
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if cfg.ProtocolVersion != "2025-06-18" || cfg.Transport != "streamable_http" || !strings.Contains(cfg.Endpoint, "/mcp/sales") {
		t.Fatalf("cfg = %+v", cfg)
	}
	lower := strings.ToLower(cfg.ExampleConfig)
	for _, forbidden := range []string{"authorization", "token", "password", "secret"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("client config leaks %q: %s", forbidden, cfg.ExampleConfig)
		}
	}
	if _, err := u.ClientConfig(ctx, "missing"); !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("missing server err = %v", err)
	}
}
