package main

import (
	"context"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/ratelimit"
	"github.com/api2mcp/gateway/internal/domain"
)

type benchAudit struct {
	events []domain.AuditEvent
}

func (a *benchAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	a.events = append(a.events, *e)
	return nil
}
func (a *benchAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.events = append(a.events, *e)
	return nil
}

type benchPolicyRepo struct {
	items map[string]*domain.ToolPolicy
}

func (r *benchPolicyRepo) Create(_ context.Context, p *domain.ToolPolicy) error {
	if r.items == nil {
		r.items = map[string]*domain.ToolPolicy{}
	}
	c := *p
	r.items[p.ToolID] = &c
	return nil
}
func (r *benchPolicyRepo) GetByTool(_ context.Context, toolID string) (*domain.ToolPolicy, error) {
	if p, ok := r.items[toolID]; ok {
		c := *p
		return &c, nil
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "not found")
}
func (r *benchPolicyRepo) Update(_ context.Context, p *domain.ToolPolicy) error {
	c := *p
	r.items[p.ToolID] = &c
	return nil
}
func (r *benchPolicyRepo) ListBySource(context.Context, domain.ToolPolicySource, ports.Page) ([]domain.ToolPolicy, int, error) {
	return nil, 0, nil
}
func (r *benchPolicyRepo) Delete(_ context.Context, toolID string) error {
	delete(r.items, toolID)
	return nil
}

type benchToolRepo struct {
	ports.ToolRepository
	draft *domain.ToolDraft
}

func (r benchToolRepo) GetDraft(context.Context, string) (*domain.ToolDraft, error) {
	return r.draft, nil
}

type benchServerRepo struct {
	ports.McpServerRepository
	server *domain.McpServer
}

func (r benchServerRepo) Get(context.Context, string) (*domain.McpServer, error) {
	return r.server, nil
}

type benchSpecRepo struct {
	ports.SpecVersionRepository
	spec *domain.SpecVersion
}

func (r benchSpecRepo) Get(context.Context, string) (*domain.SpecVersion, error) {
	return r.spec, nil
}

type benchServiceRepo struct {
	ports.ApiServiceRepository
	service *domain.ApiService
}

func (r benchServiceRepo) Get(context.Context, string) (*domain.ApiService, error) {
	return r.service, nil
}

type benchCounter struct {
	allowed bool
}

func (c benchCounter) Allow(_ context.Context, _ string, limit int, window time.Duration) (ports.RateLimitResult, error) {
	now := time.Now().UTC()
	return ports.RateLimitResult{
		Allowed: c.allowed, Limit: limit, WindowStart: now, WindowEnd: now.Add(window),
		RetryAfter: window,
	}, nil
}

func newBenchGateDeps(t *testing.T, polRepo *benchPolicyRepo, audit *benchAudit, limitAllowed bool) testbenchGateDeps {
	t.Helper()
	policyUC, err := policy.New(policy.Options{Policies: polRepo, Audit: audit})
	if err != nil {
		t.Fatalf("policy.New: %v", err)
	}
	limitUC, err := ratelimit.New(ratelimit.Options{Counter: benchCounter{allowed: limitAllowed}, Audit: audit})
	if err != nil {
		t.Fatalf("ratelimit.New: %v", err)
	}
	return testbenchGateDeps{
		Tools:     benchToolRepo{draft: &domain.ToolDraft{ID: "tool-1", TargetServerID: "srv-1", SourceSpecVersionID: "spec-1"}},
		Servers:   benchServerRepo{server: &domain.McpServer{ID: "srv-1", Enabled: true}},
		Specs:     benchSpecRepo{spec: &domain.SpecVersion{ID: "spec-1", ServiceID: "svc-1"}},
		Services:  benchServiceRepo{service: &domain.ApiService{ID: "svc-1", Status: domain.ServiceStatusActive}},
		Policy:    policyUC,
		RateLimit: limitUC,
	}
}

func TestV03TestbenchGateWritesAllowAudit(t *testing.T) {
	audit := &benchAudit{}
	polRepo := &benchPolicyRepo{items: map[string]*domain.ToolPolicy{
		"tool-1": {
			ToolID: "tool-1", RiskLevel: domain.RiskMedium, AllowAllAuthenticated: true,
			ConfirmationRequired: true, PolicyVersion: 2, Source: domain.ToolPolicySourceAdmin,
		},
	}}
	deps := newBenchGateDeps(t, polRepo, audit, true)
	if err := v03TestbenchGate(context.Background(), deps, "tool-1", "adm-1", "127.0.0.1", "corr-1"); err != nil {
		t.Fatalf("gate = %v, want nil", err)
	}
	if len(audit.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(audit.events))
	}
	ev := audit.events[0]
	if ev.Action != domain.AuditActionPolicyDecisionAllow || ev.Outcome != domain.AuditOutcomeSuccess ||
		ev.ActorType != domain.AuditActorAdminUser || ev.ActorID != "adm-1" || !ev.Test ||
		ev.ResourceType != domain.AuditResourceTool || ev.ResourceID != "tool-1" ||
		ev.SourceIP != "127.0.0.1" || ev.CorrelationID != "corr-1" || ev.ReasonCode != "" ||
		ev.PolicyVersion == nil || *ev.PolicyVersion != 2 ||
		ev.ConfirmationRequired == nil || !*ev.ConfirmationRequired ||
		len(ev.Details) != 1 || ev.Details["tool_id"] != "tool-1" {
		t.Fatalf("allow audit fields wrong: %+v", ev)
	}
}

func TestV03TestbenchGateWritesInvalidAudit(t *testing.T) {
	audit := &benchAudit{}
	polRepo := &benchPolicyRepo{}
	deps := newBenchGateDeps(t, polRepo, audit, true)
	err := v03TestbenchGate(context.Background(), deps, "tool-1", "adm-1", "127.0.0.1", "corr-1")
	if !domain.HasCode(err, domain.CodePolicyInvalid) {
		t.Fatalf("gate err = %v, want POLICY_INVALID", err)
	}
	if len(audit.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(audit.events))
	}
	ev := audit.events[0]
	if ev.Action != domain.AuditActionPolicyInvalidDenied || ev.Outcome != domain.AuditOutcomeDenied ||
		ev.ActorType != domain.AuditActorAdminUser || ev.ActorID != "adm-1" || !ev.Test ||
		ev.ResourceType != domain.AuditResourceTool || ev.ResourceID != "tool-1" ||
		ev.ReasonCode != domain.ReasonPolicyMissing || ev.PolicyVersion != nil ||
		ev.SourceIP != "127.0.0.1" || ev.CorrelationID != "corr-1" ||
		len(ev.Details) != 1 || ev.Details["tool_id"] != "tool-1" {
		t.Fatalf("invalid audit fields wrong: %+v", ev)
	}
}

func TestV03TestbenchGateWritesInvalidPolicyAuditWithVersion(t *testing.T) {
	audit := &benchAudit{}
	polRepo := &benchPolicyRepo{items: map[string]*domain.ToolPolicy{
		"tool-1": {
			ToolID: "tool-1", RiskLevel: domain.RiskHigh, AllowAllAuthenticated: true,
			PolicyVersion: 3, Source: domain.ToolPolicySourceAdmin,
		},
	}}
	deps := newBenchGateDeps(t, polRepo, audit, true)
	err := v03TestbenchGate(context.Background(), deps, "tool-1", "adm-1", "127.0.0.1", "corr-1")
	if !domain.HasCode(err, domain.CodePolicyInvalid) {
		t.Fatalf("gate err = %v, want POLICY_INVALID", err)
	}
	if len(audit.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(audit.events))
	}
	ev := audit.events[0]
	if ev.Action != domain.AuditActionPolicyInvalidDenied ||
		ev.ReasonCode != domain.ReasonPolicyInvalid || ev.PolicyVersion == nil || *ev.PolicyVersion != 3 ||
		ev.SourceIP != "127.0.0.1" || ev.CorrelationID != "corr-1" || !ev.Test {
		t.Fatalf("invalid policy audit fields wrong: %+v", ev)
	}
}

func TestV03TestbenchGateNilPolicyFailsClosed(t *testing.T) {
	deps := newBenchGateDeps(t, &benchPolicyRepo{}, &benchAudit{}, true)
	deps.Policy = nil
	err := v03TestbenchGate(context.Background(), deps, "tool-1", "adm-1", "127.0.0.1", "corr-1")
	if !domain.HasCode(err, domain.CodePolicyInvalid) {
		t.Fatalf("gate err = %v, want POLICY_INVALID", err)
	}
}

func TestV03TestbenchGateRateLimitRejectIsNotDuplicated(t *testing.T) {
	audit := &benchAudit{}
	polRepo := &benchPolicyRepo{items: map[string]*domain.ToolPolicy{
		"tool-1": {
			ToolID: "tool-1", RiskLevel: domain.RiskMedium, AllowAllAuthenticated: true,
			PolicyVersion: 1, Source: domain.ToolPolicySourceAdmin,
		},
	}}
	deps := newBenchGateDeps(t, polRepo, audit, false)
	err := v03TestbenchGate(context.Background(), deps, "tool-1", "adm-1", "127.0.0.1", "corr-1")
	if !domain.HasCode(err, domain.CodeRateLimitExceeded) {
		t.Fatalf("gate err = %v, want RATE_LIMIT_EXCEEDED", err)
	}
	allow, rejected := 0, 0
	for _, ev := range audit.events {
		switch ev.Action {
		case domain.AuditActionPolicyDecisionAllow:
			allow++
		case domain.AuditActionRateLimitRejected:
			rejected++
		}
	}
	if allow != 1 || rejected != 1 {
		t.Fatalf("allow=%d rejected=%d, want 1/1", allow, rejected)
	}
}
