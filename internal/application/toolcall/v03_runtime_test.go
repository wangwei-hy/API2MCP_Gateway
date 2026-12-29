// v0.3 runtime chain unit tests (T-V03-17): step 0 visibility equivalence,
// policy deny → UNKNOWN_TOOL, rate limit → 429 with Retry-After, and the
// Service-disabled tools/list degeneration.

package toolcall

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/ratelimit"
	"github.com/api2mcp/gateway/internal/domain"
)

type fakePolicyRepo struct{ items map[string]*domain.ToolPolicy }

func (f *fakePolicyRepo) Create(context.Context, *domain.ToolPolicy) error { return nil }
func (f *fakePolicyRepo) Update(context.Context, *domain.ToolPolicy) error { return nil }
func (f *fakePolicyRepo) Delete(context.Context, string) error             { return nil }
func (f *fakePolicyRepo) ListBySource(context.Context, domain.ToolPolicySource, ports.Page) ([]domain.ToolPolicy, int, error) {
	return nil, 0, nil
}
func (f *fakePolicyRepo) GetByTool(_ context.Context, toolID string) (*domain.ToolPolicy, error) {
	if p, ok := f.items[toolID]; ok {
		clone := *p
		return &clone, nil
	}
	return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "policy not found")
}
func (f *fakePolicyRepo) CountMigrationDefaults(context.Context) (int, error) { return 0, nil }
func (f *fakePolicyRepo) ListMigrationDefaults(context.Context) ([]domain.ToolPolicy, error) {
	return nil, nil
}

type fakeRoleRepo struct{}

func (fakeRoleRepo) Create(context.Context, *domain.Role) error                  { return nil }
func (fakeRoleRepo) Get(context.Context, string) (*domain.Role, error)           { return nil, nil }
func (fakeRoleRepo) GetByName(context.Context, string) (*domain.Role, error)     { return nil, nil }
func (fakeRoleRepo) List(context.Context) ([]domain.Role, error)                 { return nil, nil }
func (fakeRoleRepo) UpdatePermissionSet(context.Context, string, []string) error { return nil }
func (fakeRoleRepo) Delete(context.Context, string) error                        { return nil }
func (fakeRoleRepo) PermissionKeys(context.Context) ([]string, error)            { return nil, nil }
func (fakeRoleRepo) RolesForUser(context.Context, string) ([]string, error)      { return nil, nil }
func (fakeRoleRepo) BindRole(context.Context, *domain.RoleBinding) error         { return nil }
func (fakeRoleRepo) UnbindRole(context.Context, string, string) error            { return nil }

type fakeClientRepo struct{}

func (fakeClientRepo) Create(context.Context, *domain.Client) error        { return nil }
func (fakeClientRepo) Get(context.Context, string) (*domain.Client, error) { return nil, nil }
func (fakeClientRepo) List(context.Context, ports.Page) ([]domain.Client, int, error) {
	return nil, 0, nil
}
func (fakeClientRepo) Update(context.Context, *domain.Client) error              { return nil }
func (fakeClientRepo) Delete(context.Context, string) error                      { return nil }
func (fakeClientRepo) RolesForClient(context.Context, string) ([]string, error)  { return nil, nil }
func (fakeClientRepo) BindRole(context.Context, *domain.ClientRoleBinding) error { return nil }
func (fakeClientRepo) UnbindRole(context.Context, string, string) error          { return nil }

type countingCounter struct {
	ports.RateLimitCounter
	counts map[string]int
}

func (c *countingCounter) Allow(_ context.Context, key string, limit int, window time.Duration) (ports.RateLimitResult, error) {
	next := c.counts[key] + 1
	if next <= limit {
		c.counts[key] = next
	}
	return ports.RateLimitResult{
		Allowed:     next <= limit,
		Count:       next,
		Limit:       limit,
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(0, 0).UTC().Add(window),
		RetryAfter:  window,
	}, nil
}

type fakeAuditWriter struct{ events []domain.AuditEvent }

func (a *fakeAuditWriter) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	a.events = append(a.events, *e)
	return nil
}
func (a *fakeAuditWriter) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.events = append(a.events, *e)
	return nil
}

func v03RuntimeFixture(t *testing.T, policyItems map[string]*domain.ToolPolicy, limit int) (*ServerUseCase, *recordingExecutor, *fakeAuditWriter, *countingCounter, *fakeTools, *fakeServers) {
	t.Helper()
	uc, exec, _, tools, servers := serverFixture()
	policies := &fakePolicyRepo{items: policyItems}
	policyUC, err := policy.New(policy.Options{
		Policies: policies, Roles: fakeRoleRepo{}, Clients: fakeClientRepo{},
		Audit: &fakeAuditWriter{}, Clock: fakeV03Clock{},
	})
	if err != nil {
		t.Fatalf("policy.New: %v", err)
	}
	counter := &countingCounter{counts: map[string]int{}}
	audit := &fakeAuditWriter{}
	rl, err := ratelimit.New(ratelimit.Options{Counter: counter, Audit: audit, Clock: fakeV03Clock{}, DefaultLimit: limit})
	if err != nil {
		t.Fatalf("ratelimit.New: %v", err)
	}
	uc.SetV03Runtime(&V03Runtime{Policy: policyUC, RateLimit: rl})
	return uc, exec, audit, counter, tools, servers
}

type fakeV03Clock struct{}

func (fakeV03Clock) Now() time.Time { return time.Unix(1797811200, 0).UTC() }

func allowPolicy() *domain.ToolPolicy {
	return &domain.ToolPolicy{ToolID: "tool-1", RiskLevel: domain.RiskLow, AllowAllAuthenticated: true,
		RateLimitPerMinute: 0, PolicyVersion: 1, Source: domain.ToolPolicySourceAdmin}
}

func TestV03CallPolicyDenyIsUnknownTool(t *testing.T) {
	denied := allowPolicy()
	denied.AllowAllAuthenticated = false
	denied.AllowClientIDs = []string{"cli-other"}
	uc, exec, _, _, _, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{"tool-1": denied}, 120)
	_, _, err := uc.CallForClient(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}}, "cli-1", nil)
	if !hasCode(err, domain.CodeUnknownTool) {
		t.Fatalf("policy deny err = %v, want UNKNOWN_TOOL", err)
	}
	if exec.calls != 0 {
		t.Fatalf("policy deny reached upstream: %d", exec.calls)
	}
}

func TestV03CallMissingPolicyIsUnknownTool(t *testing.T) {
	uc, exec, _, _, _, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{}, 120)
	_, _, err := uc.CallForClient(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}}, "cli-1", nil)
	if !hasCode(err, domain.CodeUnknownTool) {
		t.Fatalf("missing policy err = %v, want UNKNOWN_TOOL", err)
	}
	if exec.calls != 0 {
		t.Fatalf("missing policy reached upstream: %d", exec.calls)
	}
}

func TestV03CallRateLimitReturns429AndDoesNotAdvance(t *testing.T) {
	uc, exec, audit, counter, _, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{"tool-1": allowPolicy()}, 2)
	for i := 0; i < 2; i++ {
		if _, _, err := uc.CallForClient(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}}, "cli-1", nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	_, retryAfter, err := uc.CallForClient(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}}, "cli-1", nil)
	if !hasCode(err, domain.CodeRateLimitExceeded) {
		t.Fatalf("over-limit err = %v, want RATE_LIMIT_EXCEEDED", err)
	}
	if retryAfter < 1 {
		t.Fatalf("Retry-After seconds = %d, want >=1", retryAfter)
	}
	if exec.calls != 2 {
		t.Fatalf("upstream calls = %d, want 2 (rejection is zero-upstream)", exec.calls)
	}
	found := false
	for _, e := range audit.events {
		if e.Action == "ratelimit.rejected" {
			found = true
			if e.Test {
				t.Fatal("production rejection must not carry test=true")
			}
			if len(e.Details) != 4 {
				t.Fatalf("details keys = %d, want 4", len(e.Details))
			}
			if _, ok := e.Details["limit"]; ok {
				t.Fatal("details must not carry the retired `limit` key")
			}
			for _, key := range []string{"subject_key_summary", "rate_limit", "window_start", "retry_after"} {
				if v, ok := e.Details[key]; !ok || v == "" || v == nil {
					t.Fatalf("details key %q missing or empty", key)
				}
			}
		}
	}
	if !found {
		t.Fatal("ratelimit.rejected audit not written")
	}
	if counter.counts["cli-1|tool-1"] != 2 {
		t.Fatalf("counter sees %d allowed, want 2 (rejections must not advance)", counter.counts["cli-1|tool-1"])
	}
}

func TestV03CallInvisibleToolIsUnknownToolWithoutPolicyAudit(t *testing.T) {
	uc, exec, audit, _, tools, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{"tool-1": allowPolicy()}, 120)
	tools.drafts["tool-1"].Status = domain.ToolStatusDisabled
	_, _, err := uc.CallForClient(context.Background(), ServerCallInput{ServerID: "srv-1", Name: "getPet", Args: map[string]any{"id": "42"}}, "cli-1", nil)
	if !hasCode(err, domain.CodeUnknownTool) {
		t.Fatalf("disabled tool err = %v, want UNKNOWN_TOOL", err)
	}
	if exec.calls != 0 {
		t.Fatalf("disabled tool reached upstream: %d", exec.calls)
	}
	for _, e := range audit.events {
		if strings.HasPrefix(e.Action, "policy.") || e.Action == "ratelimit.rejected" {
			t.Fatalf("step 0 failure must not write policy audit: %s", e.Action)
		}
	}
}

func TestV03ListToolsFiltersPolicyDenials(t *testing.T) {
	allowed := allowPolicy()
	uc, _, _, _, _, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{"tool-1": allowed}, 120)

	views, hints, serviceDisabled, _, err := uc.ListToolsForClient(context.Background(), "srv-1", "tools/list", "cli-1", nil)
	if err != nil || len(views) != 1 || serviceDisabled {
		t.Fatalf("allowed list = %+v hints=%v disabled=%v err=%v", views, hints, serviceDisabled, err)
	}
	if hints["getPet"] {
		t.Fatal("Low risk without confirmation must not hint destructive")
	}

	denied := allowPolicy()
	denied.AllowAllAuthenticated = false
	denied.AllowClientIDs = []string{"cli-other"}
	uc2, _, _, _, _, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{"tool-1": denied}, 120)
	views, _, _, _, err = uc2.ListToolsForClient(context.Background(), "srv-1", "tools/list", "cli-1", nil)
	if err != nil || len(views) != 0 {
		t.Fatalf("denied list = %+v err=%v", views, err)
	}
}

func TestV03HighRiskHint(t *testing.T) {
	high := &domain.ToolPolicy{ToolID: "tool-1", RiskLevel: domain.RiskHigh,
		AllowRoles: []string{domain.RoleIDAdministrator}, ConfirmationRequired: true,
		RateLimitPerMinute: 10, PolicyVersion: 1, Source: domain.ToolPolicySourceAdmin}
	uc, _, _, _, _, _ := v03RuntimeFixture(t, map[string]*domain.ToolPolicy{"tool-1": high}, 120)
	views, hints, _, _, err := uc.ListToolsForClient(context.Background(), "srv-1", "tools/list", "cli-1", []string{domain.RoleIDAdministrator})
	if err != nil || len(views) != 1 {
		t.Fatalf("high-risk list = %+v err=%v", views, err)
	}
	if !hints["getPet"] {
		t.Fatal("High risk with confirmation_required must hint destructive=true")
	}
}
