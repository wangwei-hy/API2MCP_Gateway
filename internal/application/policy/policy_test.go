package policy

import (
	"context"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type fakePolicyRepo struct {
	items map[string]*domain.ToolPolicy
}

func (r *fakePolicyRepo) Create(_ context.Context, p *domain.ToolPolicy) error {
	if r.items == nil {
		r.items = map[string]*domain.ToolPolicy{}
	}
	c := *p
	r.items[p.ToolID] = &c
	return nil
}
func (r *fakePolicyRepo) GetByTool(_ context.Context, toolID string) (*domain.ToolPolicy, error) {
	if p, ok := r.items[toolID]; ok {
		c := *p
		return &c, nil
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "not found")
}
func (r *fakePolicyRepo) Update(_ context.Context, p *domain.ToolPolicy) error {
	c := *p
	r.items[p.ToolID] = &c
	return nil
}
func (r *fakePolicyRepo) ListBySource(context.Context, domain.ToolPolicySource, ports.Page) ([]domain.ToolPolicy, int, error) {
	return nil, 0, nil
}
func (r *fakePolicyRepo) Delete(_ context.Context, toolID string) error {
	delete(r.items, toolID)
	return nil
}

type fakeAudit struct {
	critical int
	passive  int
	last     *domain.AuditEvent
}

func (a *fakeAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	a.critical++
	a.last = e
	return nil
}
func (a *fakeAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.passive++
	a.last = e
	return nil
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func newTestUseCase(t *testing.T, repo *fakePolicyRepo, audit *fakeAudit) *UseCase {
	t.Helper()
	u, err := New(Options{Policies: repo, Audit: audit, Clock: fixedClock{t: time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return u
}

func TestUpsertPolicyVersionAndIdempotency(t *testing.T) {
	repo := &fakePolicyRepo{}
	audit := &fakeAudit{}
	u := newTestUseCase(t, repo, audit)
	in := PolicyInput{RiskLevel: "Medium", AllowAllAuthenticated: true, RateLimitPerMinute: 0}
	p1, err := u.UpsertPolicy(context.Background(), "adm-1", "tool-1", in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if p1.PolicyVersion != 1 || p1.Source != domain.ToolPolicySourceAdmin {
		t.Fatalf("unexpected policy: %+v", p1)
	}
	p2, err := u.UpsertPolicy(context.Background(), "adm-1", "tool-1", in)
	if err != nil {
		t.Fatalf("idempotent: %v", err)
	}
	if p2.PolicyVersion != 1 {
		t.Fatalf("idempotent save bumped version to %d", p2.PolicyVersion)
	}
	in.RiskLevel = "High"
	in.AllowAllAuthenticated = false
	in.AllowRoles = []string{"role:security-administrator"}
	in.ConfirmationRequired = true
	p3, err := u.UpsertPolicy(context.Background(), "adm-1", "tool-1", in)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if p3.PolicyVersion != 2 || p3.RiskLevel != domain.RiskHigh {
		t.Fatalf("update policy = %+v", p3)
	}
	if audit.critical == 0 {
		t.Fatal("expected critical policy.updated audit")
	}
}

func TestEvaluateMissingAndDenyAndAllow(t *testing.T) {
	repo := &fakePolicyRepo{}
	audit := &fakeAudit{}
	u := newTestUseCase(t, repo, audit)
	// Missing policy fails closed.
	rec, pol, err := u.Evaluate(context.Background(), EvalInput{SubjectType: domain.SubjectClient, SubjectID: "c1", ClientID: "c1", Action: "tool.call", ToolID: "missing"})
	if err != nil || rec.Decision != domain.DecisionDeny || rec.ReasonCode != domain.ReasonPolicyMissing || pol != nil {
		t.Fatalf("missing: rec=%+v pol=%v err=%v", rec, pol, err)
	}
	// Allow-all policy allows an authenticated client.
	if _, err := u.UpsertPolicy(context.Background(), "adm-1", "tool-1", PolicyInput{RiskLevel: "Medium", AllowAllAuthenticated: true}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	rec, _, err = u.Evaluate(context.Background(), EvalInput{SubjectType: domain.SubjectClient, SubjectID: "c1", ClientID: "c1", Action: "tool.call", ToolID: "tool-1"})
	if err != nil || rec.Decision != domain.DecisionAllow {
		t.Fatalf("allow: rec=%+v err=%v", rec, err)
	}
	// Deny list is evaluated before allow (using a policy with a client ref
	// requires a client repo; here we validate that a policy without allow
	// rules denies by default).
	if _, err := u.UpsertPolicy(context.Background(), "adm-1", "tool-2", PolicyInput{RiskLevel: "Medium"}); err != nil {
		t.Fatalf("seed2: %v", err)
	}
	rec, _, err = u.Evaluate(context.Background(), EvalInput{SubjectType: domain.SubjectClient, SubjectID: "c1", ClientID: "c1", Action: "tool.call", ToolID: "tool-2"})
	if err != nil || rec.Decision != domain.DecisionDeny || rec.ReasonCode != domain.ReasonPolicyNotAllowed {
		t.Fatalf("default deny: rec=%+v err=%v", rec, err)
	}
}

func TestEvaluateHighRiskAndDraftView(t *testing.T) {
	repo := &fakePolicyRepo{}
	audit := &fakeAudit{}
	u := newTestUseCase(t, repo, audit)
	// High risk with allow-all is rejected even when saved.
	if _, err := u.UpsertPolicy(context.Background(), "adm-1", "tool-h", PolicyInput{RiskLevel: "High", AllowAllAuthenticated: true}); err == nil {
		t.Fatal("High with allow-all must be rejected")
	}
	// A draft High policy with allow-all (seeded directly) fails closed on view.
	repo.items = map[string]*domain.ToolPolicy{}
	repo.items["tool-h"] = &domain.ToolPolicy{ToolID: "tool-h", RiskLevel: domain.RiskHigh, AllowAllAuthenticated: true, Source: domain.ToolPolicySourceAdmin, PolicyVersion: 1}
	if _, err := u.DraftPolicyView(context.Background(), "tool-h"); err == nil {
		t.Fatal("draft High with allow-all must fail closed")
	}
	// unclassified draft fails closed.
	repo.items["tool-u"] = &domain.ToolPolicy{ToolID: "tool-u", RiskLevel: domain.RiskUnclassified, Source: domain.ToolPolicySourceAdmin, PolicyVersion: 1}
	if _, err := u.DraftPolicyView(context.Background(), "tool-u"); err == nil {
		t.Fatal("unclassified draft must fail closed")
	}
}
