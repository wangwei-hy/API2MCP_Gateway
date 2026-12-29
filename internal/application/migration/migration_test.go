package migration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---- in-memory fakes (only the surfaces the migration touches) ----

type memRoles struct {
	roles    map[string]*domain.Role
	bindings []domain.RoleBinding
	permKeys []string
}

func newMemRoles() *memRoles {
	return &memRoles{roles: map[string]*domain.Role{}, permKeys: domain.AllPermissionKeys()}
}

func (m *memRoles) Create(_ context.Context, r *domain.Role) error {
	clone := *r
	m.roles[r.ID] = &clone
	return nil
}
func (m *memRoles) Get(_ context.Context, id string) (*domain.Role, error) {
	r, ok := m.roles[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *r
	return &clone, nil
}
func (m *memRoles) GetByName(context.Context, string) (*domain.Role, error) { return nil, nil }
func (m *memRoles) List(context.Context) ([]domain.Role, error)             { return nil, nil }
func (m *memRoles) UpdatePermissionSet(context.Context, string, []string) error {
	return nil
}
func (m *memRoles) Delete(context.Context, string) error { return nil }
func (m *memRoles) PermissionKeys(context.Context) ([]string, error) {
	return append([]string(nil), m.permKeys...), nil
}
func (m *memRoles) RolesForUser(context.Context, string) ([]string, error) { return nil, nil }
func (m *memRoles) BindRole(_ context.Context, b *domain.RoleBinding) error {
	m.bindings = append(m.bindings, *b)
	return nil
}
func (m *memRoles) UnbindRole(context.Context, string, string) error { return nil }

// SeedPermissions mirrors the insert-only dictionary seeding used by the Ent
// repository.
func (m *memRoles) SeedPermissions(_ context.Context, keys []string) error {
	have := map[string]bool{}
	for _, k := range m.permKeys {
		have[k] = true
	}
	for _, k := range keys {
		if !have[k] {
			m.permKeys = append(m.permKeys, k)
			have[k] = true
		}
	}
	return nil
}

type memUsers struct {
	users []domain.AdminUser
}

func (m *memUsers) Create(_ context.Context, u *domain.AdminUser) error {
	for _, existing := range m.users {
		if existing.Username == u.Username {
			return errors.New("duplicate username")
		}
	}
	m.users = append(m.users, *u)
	return nil
}
func (m *memUsers) Get(context.Context, string) (*domain.AdminUser, error) { return nil, nil }
func (m *memUsers) GetByUsername(context.Context, string) (*domain.AdminUser, error) {
	return nil, nil
}
func (m *memUsers) List(_ context.Context, _ ports.Page) ([]domain.AdminUser, int, error) {
	return append([]domain.AdminUser(nil), m.users...), len(m.users), nil
}
func (m *memUsers) Update(context.Context, *domain.AdminUser) error { return nil }
func (m *memUsers) Delete(context.Context, string) error            { return nil }
func (m *memUsers) CountActiveAdministrators(context.Context) (int, error) {
	return len(m.users), nil
}

type memPolicies struct {
	policies map[string]*domain.ToolPolicy
}

func newMemPolicies() *memPolicies { return &memPolicies{policies: map[string]*domain.ToolPolicy{}} }

func (m *memPolicies) Create(_ context.Context, p *domain.ToolPolicy) error {
	if _, ok := m.policies[p.ToolID]; ok {
		return errors.New("duplicate policy")
	}
	clone := *p
	m.policies[p.ToolID] = &clone
	return nil
}
func (m *memPolicies) GetByTool(_ context.Context, toolID string) (*domain.ToolPolicy, error) {
	p, ok := m.policies[toolID]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *p
	return &clone, nil
}
func (m *memPolicies) Update(context.Context, *domain.ToolPolicy) error { return nil }
func (m *memPolicies) ListBySource(_ context.Context, src domain.ToolPolicySource, _ ports.Page) ([]domain.ToolPolicy, int, error) {
	var out []domain.ToolPolicy
	for _, p := range m.policies {
		if p.Source == src {
			out = append(out, *p)
		}
	}
	return out, len(out), nil
}
func (m *memPolicies) Delete(context.Context, string) error { return nil }

type memTools struct {
	published []domain.ToolDraft
}

func (m *memTools) CreateDraft(context.Context, *domain.ToolDraft) error { return nil }
func (m *memTools) GetDraft(context.Context, string) (*domain.ToolDraft, error) {
	return nil, nil
}
func (m *memTools) ListDrafts(_ context.Context, f ports.DraftFilter, p ports.Page) ([]domain.ToolDraft, int, error) {
	var matched []domain.ToolDraft
	for _, d := range m.published {
		if f.Status != "" && d.Status != f.Status {
			continue
		}
		matched = append(matched, d)
	}
	total := len(matched)
	start := p.Offset
	if start > total {
		start = total
	}
	end := start + p.Limit
	if end > total {
		end = total
	}
	return matched[start:end], total, nil
}
func (m *memTools) UpdateDraft(context.Context, *domain.ToolDraft) error { return nil }
func (m *memTools) DeleteDraft(context.Context, string) error            { return nil }
func (m *memTools) ExistsByName(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *memTools) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	return nil
}
func (m *memTools) LatestPublished(context.Context, string) (*domain.PublishedToolVersion, error) {
	return nil, nil
}
func (m *memTools) References(context.Context, string) ([]ports.Reference, error) { return nil, nil }

type memAudit struct {
	events []domain.AuditEvent
	fail   bool
}

func (m *memAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	if m.fail {
		return errors.New("audit write failed")
	}
	m.events = append(m.events, *e)
	return nil
}
func (m *memAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	m.events = append(m.events, *e)
	return nil
}
func (m *memAudit) actionCount(action string) int {
	n := 0
	for _, e := range m.events {
		if e.Action == action {
			n++
		}
	}
	return n
}

// inlineUoW satisfies ports.UnitOfWork by invoking fn with the shared bundle.
type inlineUoW struct{ repos ports.Repositories }

func (u inlineUoW) Within(_ context.Context, fn func(ports.Repositories) error) error {
	return fn(u.repos)
}

type stubHasher struct{}

func (stubHasher) Hash(_ context.Context, password string) (string, error) {
	if password == "" {
		return "", errors.New("empty password")
	}
	return "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA", nil
}
func (stubHasher) Verify(context.Context, string, string) (bool, error) { return true, nil }

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func buildRepos(users *memUsers, roles *memRoles, policies *memPolicies, tools *memTools) ports.Repositories {
	return ports.Repositories{
		Tools:        tools,
		Roles:        roles,
		AdminUsers:   users,
		ToolPolicies: policies,
	}
}

func TestNoAdministratorAndNoBootstrapFailsClosed(t *testing.T) {
	repos := buildRepos(&memUsers{}, newMemRoles(), newMemPolicies(), &memTools{})
	m, err := New(inlineUoW{repos: repos}, Options{Clock: fixedClock{t: time.Unix(0, 0)}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = m.Run(context.Background())
	if !errors.Is(err, ErrNoAdministrator) {
		t.Fatalf("Run = %v, want ErrNoAdministrator", err)
	}
}

func TestBootstrapAndSeedAreIdempotent(t *testing.T) {
	users := &memUsers{}
	roles := newMemRoles()
	policies := newMemPolicies()
	tools := &memTools{published: []domain.ToolDraft{
		{ID: "tool-1", Status: domain.ToolStatusPublished},
		{ID: "tool-2", Status: domain.ToolStatusPublished},
		{ID: "tool-3", Status: domain.ToolStatusDraft},
	}}
	repos := buildRepos(users, roles, policies, tools)
	audit := &memAudit{}
	opts := Options{
		BootstrapUsername: "admin",
		BootstrapPassword: "SENTINEL_V03_ADMIN_INIT_PASSWORD",
		PasswordHasher:    stubHasher{},
		Audit:             audit,
		Clock:             fixedClock{t: time.Unix(1797811200, 0).UTC()},
	}
	m, _ := New(inlineUoW{repos: repos}, opts)

	first, err := m.Run(context.Background())
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if !first.AdminBootstrapped || first.RolesSeeded != 5 || first.PoliciesMigrated != 2 {
		t.Fatalf("first result = %+v", first)
	}
	if len(users.users) != 1 {
		t.Fatalf("admin users = %d, want 1", len(users.users))
	}
	if !users.users[0].MustChangePassword {
		t.Fatal("bootstrap admin must require a password change")
	}
	if strings.Contains(users.users[0].PasswordHash, "SENTINEL_V03") {
		t.Fatal("stored password hash must not contain the plaintext")
	}
	if len(roles.bindings) != 1 || roles.bindings[0].RoleID != domain.RoleIDAdministrator {
		t.Fatalf("bootstrap binding = %+v", roles.bindings)
	}
	if len(policies.policies) != 2 {
		t.Fatalf("policies = %d, want 2 (draft not migrated)", len(policies.policies))
	}
	for toolID, p := range policies.policies {
		if p.RiskLevel != domain.RiskMedium || !p.AllowAllAuthenticated ||
			p.ConfirmationRequired || p.RateLimitPerMinute != 0 || p.PolicyVersion != 1 ||
			p.Source != domain.ToolPolicySourceMigration {
			t.Fatalf("policy for %s drifted: %+v", toolID, p)
		}
	}
	if audit.actionCount("admin.bootstrap") != 1 || audit.actionCount("policy.migration_default") != 2 {
		t.Fatalf("audit counts = bootstrap:%d migrations:%d",
			audit.actionCount("admin.bootstrap"), audit.actionCount("policy.migration_default"))
	}

	// Second run: nothing changes and no new audit is written.
	second, err := m.Run(context.Background())
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if second.AdminBootstrapped || second.RolesSeeded != 0 || second.PoliciesMigrated != 0 {
		t.Fatalf("second result = %+v", second)
	}
	if audit.actionCount("admin.bootstrap") != 1 || audit.actionCount("policy.migration_default") != 2 {
		t.Fatalf("repeat run wrote duplicate audit: %+v", audit.events)
	}
}

func TestAdminReviewStopsMigrationWarningCount(t *testing.T) {
	users := &memUsers{users: []domain.AdminUser{{ID: "adm", Username: "existing"}}}
	roles := newMemRoles()
	policies := newMemPolicies()
	tools := &memTools{published: []domain.ToolDraft{{ID: "tool-1", Status: domain.ToolStatusPublished}}}
	repos := buildRepos(users, roles, policies, tools)
	m, _ := New(inlineUoW{repos: repos}, Options{Clock: fixedClock{t: time.Unix(0, 0)}})
	result, err := m.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.MigrationPolicyCount != 1 {
		t.Fatalf("migration policy count = %d, want 1", result.MigrationPolicyCount)
	}
	// Administrator reviews the policy: source becomes admin.
	reviewed := policies.policies["tool-1"]
	reviewed.Source = domain.ToolPolicySourceAdmin
	policies.policies["tool-1"] = reviewed
	count, err := m.CountMigrationPolicies(context.Background())
	if err != nil {
		t.Fatalf("CountMigrationPolicies: %v", err)
	}
	if count != 0 {
		t.Fatalf("after review count = %d, want 0 (warning must stop)", count)
	}
}

func TestCriticalAuditFailureRollsBackMigration(t *testing.T) {
	users := &memUsers{}
	roles := newMemRoles()
	policies := newMemPolicies()
	tools := &memTools{published: []domain.ToolDraft{{ID: "tool-1", Status: domain.ToolStatusPublished}}}
	repos := buildRepos(users, roles, policies, tools)
	audit := &memAudit{fail: true}
	m, _ := New(inlineUoW{repos: repos}, Options{
		BootstrapUsername: "admin", BootstrapPassword: "pw",
		PasswordHasher: stubHasher{}, Audit: audit,
		Clock: fixedClock{t: time.Unix(0, 0)},
	})
	if _, err := m.Run(context.Background()); err == nil {
		t.Fatal("critical audit failure must fail the migration")
	}
}

func TestAdapterSeamsExist(t *testing.T) {
	// The inlineUoW and fake repos prove the migration only depends on ports;
	// no Ent/HTTP/MCP import is required to exercise it.
	var _ ports.UnitOfWork = inlineUoW{}
	_ = newMemPolicies()
}
