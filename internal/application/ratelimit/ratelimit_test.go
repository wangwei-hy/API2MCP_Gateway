package ratelimit

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/ratelimitstore"
)

type fakeAudit struct {
	mu       sync.Mutex
	passive  int
	critical int
	events   []*domain.AuditEvent
	fail     bool
}

func (a *fakeAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.critical++
	a.events = append(a.events, e)
	return nil
}

func (a *fakeAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.passive++
	a.events = append(a.events, e)
	if a.fail {
		return errors.New("audit down")
	}
	return nil
}

type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *stepClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type failingCounter struct{}

func (failingCounter) Allow(context.Context, string, int, time.Duration) (ports.RateLimitResult, error) {
	return ports.RateLimitResult{}, errors.New("counter down")
}

func newCase(t *testing.T, clk *stepClock, audit *fakeAudit) *UseCase {
	t.Helper()
	counter := ratelimitstore.New(clk.Now)
	u, err := New(Options{Counter: counter, Audit: audit, Clock: clk})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return u
}

func TestFixedWindowBoundaryAndRetryAfterNonMinuteAligned(t *testing.T) {
	// 2026-12-22T00:00:00Z = 1797811200 (aligned to 60s).
	base := time.Unix(1797811200, 0).UTC()
	cases := []struct {
		name      string
		offset    time.Duration
		wantStart int64
		wantRetry time.Duration
	}{
		{"aligned start", 0, 1797811200, 60 * time.Second},
		{"17s in", 17 * time.Second, 1797811200, 43 * time.Second},
		{"last second", 59 * time.Second, 1797811200, 1 * time.Second},
		{"next window", 60 * time.Second, 1797811260, 60 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clk := &stepClock{t: base.Add(tc.offset)}
			u := newCase(t, clk, &fakeAudit{})
			d, err := u.Allow(context.Background(), Input{SubjectKey: "client-1", ToolID: "tool-1"})
			if err != nil {
				t.Fatalf("Allow: %v", err)
			}
			if !d.Allowed || d.Limit != domain.DefaultRateLimitPerMinute {
				t.Fatalf("decision = %+v", d)
			}
			if d.WindowStart.Unix() != tc.wantStart {
				t.Fatalf("window_start = %d, want %d", d.WindowStart.Unix(), tc.wantStart)
			}
			if d.RetryAfter != tc.wantRetry {
				t.Fatalf("retry_after = %s, want %s", d.RetryAfter, tc.wantRetry)
			}
		})
	}
}

func TestKeyIsolationAndWindowReset(t *testing.T) {
	base := time.Unix(1797811200, 0).UTC()
	clk := &stepClock{t: base}
	audit := &fakeAudit{}
	u := newCase(t, clk, audit)
	pol := &domain.ToolPolicy{ToolID: "t1", RateLimitPerMinute: 2, PolicyVersion: 3}
	for i := 0; i < 2; i++ {
		d, err := u.Allow(context.Background(), Input{SubjectKey: "client-1", ToolID: "t1", Policy: pol})
		if err != nil || !d.Allowed || d.Limit != 2 {
			t.Fatalf("req %d = (%+v,%v)", i, d, err)
		}
	}
	// Third over limit -> rejected, no advance. Drain -> still rejected.
	for i := 0; i < 3; i++ {
		d, err := u.Allow(context.Background(), Input{SubjectKey: "client-1", ToolID: "t1", Policy: pol})
		if err != nil || d.Allowed {
			t.Fatalf("over-limit %d = (%+v,%v)", i, d, err)
		}
		if d.RetryAfter != 60*time.Second {
			t.Fatalf("retry_after = %s", d.RetryAfter)
		}
	}
	// Other client / other tool unaffected.
	if d, _ := u.Allow(context.Background(), Input{SubjectKey: "client-2", ToolID: "t1", Policy: pol}); !d.Allowed {
		t.Fatal("other client must not be affected")
	}
	if d, _ := u.Allow(context.Background(), Input{SubjectKey: "client-1", ToolID: "t2", Policy: pol}); !d.Allowed {
		t.Fatal("other tool must not be affected")
	}
	// Next window resets the count.
	clk.Set(base.Add(60 * time.Second))
	if d, err := u.Allow(context.Background(), Input{SubjectKey: "client-1", ToolID: "t1", Policy: pol}); err != nil || !d.Allowed {
		t.Fatalf("after reset = (%+v,%v)", d, err)
	}
	if audit.passive != 3 {
		t.Fatalf("rejected audits = %d, want 3", audit.passive)
	}
}

func TestDefaultLimitAndCriticalPolicyLimit(t *testing.T) {
	clk := &stepClock{t: time.Unix(1797811200, 0).UTC()}
	u := newCase(t, clk, &fakeAudit{})
	// No policy (or 0) -> global default.
	d, err := u.Allow(context.Background(), Input{SubjectKey: "c", ToolID: "t"})
	if err != nil || d.Limit != domain.DefaultRateLimitPerMinute {
		t.Fatalf("default limit = %+v err=%v", d, err)
	}
	d, err = u.Allow(context.Background(), Input{SubjectKey: "c", ToolID: "t", Policy: &domain.ToolPolicy{RateLimitPerMinute: 0}})
	if err != nil || d.Limit != domain.DefaultRateLimitPerMinute {
		t.Fatalf("zero policy limit = %+v err=%v", d, err)
	}
	// Explicit policy value wins (Critical must be > 0 at publish time).
	d, err = u.Allow(context.Background(), Input{SubjectKey: "c", ToolID: "t2", Policy: &domain.ToolPolicy{RiskLevel: domain.RiskCritical, RateLimitPerMinute: 5}})
	if err != nil || d.Limit != 5 {
		t.Fatalf("policy limit = %+v err=%v", d, err)
	}
}

func TestWorkbenchKeyIsolatedFromProduction(t *testing.T) {
	clk := &stepClock{t: time.Unix(1797811200, 0).UTC()}
	audit := &fakeAudit{}
	u := newCase(t, clk, audit)
	pol := &domain.ToolPolicy{ToolID: "t1", RateLimitPerMinute: 1, PolicyVersion: 4}
	in := Input{SubjectKey: TestSubjectKey("adm-1"), ToolID: "t1", Policy: pol,
		ActorType: domain.AuditActorAdminUser, ActorID: "adm-1", Test: true}
	if TestSubjectKey("adm-1") != "test:adm-1" {
		t.Fatalf("test subject key = %q", TestSubjectKey("adm-1"))
	}
	if d, _ := u.Allow(context.Background(), in); !d.Allowed {
		t.Fatal("first workbench call must pass")
	}
	if d, _ := u.Allow(context.Background(), in); d.Allowed {
		t.Fatal("second workbench call must be limited")
	}
	// Production client key for the same tool is a separate counter.
	if d, _ := u.Allow(context.Background(), Input{SubjectKey: "client-1", ToolID: "t1", Policy: pol}); !d.Allowed {
		t.Fatal("production key must be isolated from test key")
	}
	if audit.passive != 1 {
		t.Fatalf("audits = %d, want 1", audit.passive)
	}
	ev := audit.events[0]
	if ev.Action != domain.AuditActionRateLimitRejected || ev.Outcome != domain.AuditOutcomeDenied ||
		ev.ReasonCode != domain.ReasonRateLimitRejected || !ev.Test ||
		ev.ActorType != domain.AuditActorAdminUser || ev.ActorID != "adm-1" {
		t.Fatalf("audit event = %+v", ev)
	}
}

func TestRejectionAuditHasExactlyFourEvidenceKeys(t *testing.T) {
	clk := &stepClock{t: time.Unix(1797811200, 0).UTC().Add(23 * time.Second)}
	audit := &fakeAudit{}
	u := newCase(t, clk, audit)
	pol := &domain.ToolPolicy{ToolID: "t1", RateLimitPerMinute: 1, PolicyVersion: 7}
	in := Input{SubjectKey: "client-1", ToolID: "t1", Policy: pol,
		ActorType: domain.AuditActorClient, ActorID: "client-1", CorrelationID: "corr-1",
		ConfirmationRequired: true, SourceIP: "203.0.113.5"}
	_, _ = u.Allow(context.Background(), in)
	_, _ = u.Allow(context.Background(), in)
	if len(audit.events) != 1 {
		t.Fatalf("events = %d, want 1", len(audit.events))
	}
	ev := audit.events[0]
	if len(ev.Details) != 4 {
		t.Fatalf("details keys = %v, want exactly 4", keys(ev.Details))
	}
	if ev.Details["subject_key_summary"] != SubjectKeySummary("client-1") ||
		ev.Details["rate_limit"] != 1 ||
		ev.Details["window_start"] != int64(1797811200) ||
		ev.Details["retry_after"] != 37 {
		t.Fatalf("details = %+v", ev.Details)
	}
	if _, ok := ev.Details["limit"]; ok {
		t.Fatal("details must not use the retired limit key")
	}
	if ev.PolicyVersion == nil || *ev.PolicyVersion != 7 {
		t.Fatalf("policy_version = %v", ev.PolicyVersion)
	}
	if ev.ConfirmationRequired == nil || !*ev.ConfirmationRequired || ev.Test || ev.CorrelationID != "corr-1" {
		t.Fatalf("event metadata = %+v", ev)
	}
}

func TestAuditFailureDoesNotChangeRejection(t *testing.T) {
	clk := &stepClock{t: time.Unix(1797811200, 0).UTC()}
	audit := &fakeAudit{fail: true}
	u := newCase(t, clk, audit)
	pol := &domain.ToolPolicy{ToolID: "t1", RateLimitPerMinute: 1, PolicyVersion: 1}
	in := Input{SubjectKey: "c", ToolID: "t1", Policy: pol}
	_, _ = u.Allow(context.Background(), in)
	d, err := u.Allow(context.Background(), in)
	if err != nil || d.Allowed {
		t.Fatalf("rejected decision must stand: %+v err=%v", d, err)
	}
	if audit.passive != 1 {
		t.Fatalf("audit attempted = %d, want 1", audit.passive)
	}
}

func TestCounterFailureFailsClosed(t *testing.T) {
	clk := &stepClock{t: time.Unix(1797811200, 0).UTC()}
	audit := &fakeAudit{}
	u, err := New(Options{Counter: failingCounter{}, Audit: audit, Clock: clk})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d, err := u.Allow(context.Background(), Input{SubjectKey: "c", ToolID: "t"})
	if err == nil {
		t.Fatalf("counter failure must fail closed, got %+v", d)
	}
	if !domain.HasCode(err, domain.CodeInternal) {
		t.Fatalf("error = %v, want INTERNAL", err)
	}
	if d.Allowed {
		t.Fatal("decision must not allow on failure")
	}
	if audit.passive != 0 {
		t.Fatalf("no audit on infrastructure failure, got %d", audit.passive)
	}
}

func TestConcurrentDecideThenAdvanceAllowsExactlyLimit(t *testing.T) {
	const (
		limit = 3
		n     = 50
	)
	clk := &stepClock{t: time.Unix(1797811200, 0).UTC()}
	u := newCase(t, clk, &fakeAudit{})
	pol := &domain.ToolPolicy{ToolID: "t1", RateLimitPerMinute: limit, PolicyVersion: 1}
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := u.Allow(context.Background(), Input{SubjectKey: "c", ToolID: "t1", Policy: pol})
			if err != nil {
				return
			}
			if d.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != limit {
		t.Fatalf("allowed = %d, want min(limit,N)=%d", allowed, limit)
	}
}

func TestRetryAfterMonotonicWithinWindowAndBounds(t *testing.T) {
	// Non-minute-aligned start (17s past the minute).
	base := time.Unix(1797811200, 0).UTC().Add(17 * time.Second)
	clk := &stepClock{t: base}
	u := newCase(t, clk, &fakeAudit{})
	pol := &domain.ToolPolicy{ToolID: "t1", RateLimitPerMinute: 1, PolicyVersion: 1}
	in := Input{SubjectKey: "c", ToolID: "t1", Policy: pol}
	_, _ = u.Allow(context.Background(), in)
	var prev time.Duration
	for sec := 0; sec < 43; sec++ {
		clk.Set(base.Add(time.Duration(sec) * time.Second))
		d, err := u.Allow(context.Background(), in)
		if err != nil || d.Allowed {
			t.Fatalf("t+%ds = (%+v,%v)", sec, d, err)
		}
		if d.RetryAfter < time.Second || d.RetryAfter > 60*time.Second {
			t.Fatalf("t+%ds retry_after %s outside [1s,60s]", sec, d.RetryAfter)
		}
		if sec > 0 && d.RetryAfter > prev {
			t.Fatalf("t+%ds retry_after increased: %s > %s", sec, d.RetryAfter, prev)
		}
		prev = d.RetryAfter
	}
	if prev != time.Second {
		t.Fatalf("last second retry_after = %s, want 1s", prev)
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
