package audit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

type fakeRepo struct {
	rows      []domain.AuditEvent
	createErr error
	listErr   error
	lastQuery ports.AuditQuery
	lastPage  ports.Page
}

func (r *fakeRepo) Create(_ context.Context, e *domain.AuditEvent) error {
	if r.createErr != nil {
		return r.createErr
	}
	r.rows = append(r.rows, *e)
	return nil
}

func (r *fakeRepo) List(_ context.Context, q ports.AuditQuery, p ports.Page) ([]domain.AuditEvent, int, error) {
	r.lastQuery, r.lastPage = q, p
	if r.listErr != nil {
		return nil, 0, r.listErr
	}
	return r.rows, len(r.rows), nil
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func validEvent() domain.AuditEvent {
	return domain.AuditEvent{
		AuditID:      "aud-1",
		ActorType:    domain.AuditActorClient,
		ActorID:      "cli-1",
		Action:       "client.authn.success",
		ResourceType: domain.AuditResourceClient,
		ResourceID:   "cli-1",
		Outcome:      domain.AuditOutcomeSuccess,
		Details:      map[string]any{"client_id": "cli-1", "reason_detail": "OK"},
	}
}

func TestWriterValidatesOrderAndWrites(t *testing.T) {
	repo := &fakeRepo{}
	now := time.Unix(1797811200, 0).UTC()
	w, err := NewWriter(repo, Options{Redactor: redact.Containment{}, Clock: fixedClock{t: now}})
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	ev := validEvent()
	if err := w.WriteCritical(context.Background(), &ev); err != nil {
		t.Fatalf("WriteCritical: %v", err)
	}
	if len(repo.rows) != 1 || !repo.rows[0].OccurredAt.Equal(now) {
		t.Fatalf("event not written with occurred_at: %+v", repo.rows)
	}
}

func TestWriterRejectsInvalidDetails(t *testing.T) {
	repo := &fakeRepo{}
	w, _ := NewWriter(repo, Options{Redactor: redact.Containment{}})
	cases := []struct {
		name    string
		details map[string]any
		action  string
	}{
		{"unknown key", map[string]any{"password": "x"}, "client.authn.success"},
		{"sensitive value", map[string]any{"client_id": "SENTINEL_V03_LEAK"}, "client.authn.success"},
		{"rate limit not four keys", map[string]any{"rate_limit": 1, "window_start": 1}, "ratelimit.rejected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := validEvent()
			ev.Action = tc.action
			ev.Details = tc.details
			if err := w.WritePassive(context.Background(), &ev); err == nil {
				t.Fatal("invalid details must be rejected")
			}
			if len(repo.rows) != 0 {
				t.Fatal("no partial event must be written")
			}
		})
	}
}

func TestWriterRequiresRedactor(t *testing.T) {
	if _, err := NewWriter(nil, Options{}); !errors.Is(err, ErrNilRepository) {
		t.Fatalf("nil repo = %v, want ErrNilRepository", err)
	}
	repo := &fakeRepo{}
	w, err := NewWriter(repo, Options{})
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	ev2 := validEvent()
	if err := w.WritePassive(context.Background(), &ev2); !errors.Is(err, ErrNilRedactor) {
		t.Fatalf("nil redactor = %v, want ErrNilRedactor", err)
	}
}

func TestCriticalWriteFailureIsPropagated(t *testing.T) {
	repo := &fakeRepo{createErr: domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "db down")}
	w, _ := NewWriter(repo, Options{Redactor: redact.Containment{}})
	ev := validEvent()
	err := w.WriteCritical(context.Background(), &ev)
	if err == nil {
		t.Fatal("critical write failure must be returned so the business write rolls back")
	}
	if !domain.HasCode(err, domain.CodeDatabaseUnavailable) {
		t.Fatalf("error not preserved: %v", err)
	}
}

func TestPassiveWriteFailureIsReturnedButNotFatal(t *testing.T) {
	repo := &fakeRepo{createErr: errors.New("sink down")}
	w, _ := NewWriter(repo, Options{Redactor: redact.Containment{}})
	ev := validEvent()
	err := w.WritePassive(context.Background(), &ev)
	if err == nil {
		t.Fatal("passive write failure must be surfaced")
	}
	// The caller can ignore it; the writer itself never panics.
}

func TestUserAgentTruncatedBeforeScan(t *testing.T) {
	repo := &fakeRepo{}
	w, _ := NewWriter(repo, Options{Redactor: redact.Containment{}})
	ev := validEvent()
	ev.UserAgent = strings.Repeat("a", 300)
	if err := w.WritePassive(context.Background(), &ev); err != nil {
		t.Fatalf("long user_agent must be truncated, not rejected: %v", err)
	}
	if got := len([]rune(repo.rows[0].UserAgent)); got != domain.MaxAuditUserAgent {
		t.Fatalf("stored user_agent length = %d, want %d", got, domain.MaxAuditUserAgent)
	}
}

func TestValidateQuery(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	from := now.Add(-200 * 24 * time.Hour)
	if _, err := ValidateQuery(SessionQuery{Query: ports.AuditQuery{From: &from}}, now); err == nil {
		t.Fatal("span >90 days must be rejected")
	}
	to := now.Add(-24 * time.Hour)
	okFrom := now.Add(-30 * 24 * time.Hour)
	normalized, err := ValidateQuery(SessionQuery{Query: ports.AuditQuery{From: &okFrom, To: &to}}, now)
	if err != nil {
		t.Fatalf("ValidateQuery: %v", err)
	}
	if normalized.Page.Limit != DefaultQuerySize {
		t.Fatalf("default limit = %d", normalized.Page.Limit)
	}
	big := validateForTest(t, SessionQuery{Page: ports.Page{Limit: 500}}, now)
	if big.Page.Limit != MaxQuerySize {
		t.Fatalf("limit clamped to %d, want %d", big.Page.Limit, MaxQuerySize)
	}
}

func validateForTest(t *testing.T, q SessionQuery, now time.Time) SessionQuery {
	t.Helper()
	out, err := ValidateQuery(q, now)
	if err != nil {
		t.Fatalf("ValidateQuery: %v", err)
	}
	return out
}

func TestReaderWritesAuditRead(t *testing.T) {
	repo := &fakeRepo{rows: []domain.AuditEvent{validEvent()}}
	now := time.Unix(1797811200, 0).UTC()
	w, _ := NewWriter(repo, Options{Redactor: redact.Containment{}, Clock: fixedClock{t: now}})
	r, err := NewReader(repo, w, fixedClock{t: now})
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	events, total, err := r.List(context.Background(), SessionQuery{}, domain.AuditActorAdminUser, "adm-1", "corr-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 1 || len(events) != 1 {
		t.Fatalf("List = (%d,%d), want (1,1)", len(events), total)
	}
	found := false
	for _, e := range repo.rows {
		if e.Action == "audit.read" {
			found = true
			if e.ActorType != domain.AuditActorAdminUser || e.ActorID != "adm-1" {
				t.Fatalf("audit.read actor wrong: %+v", e)
			}
		}
	}
	if !found {
		t.Fatal("audit read must itself be audited")
	}
}
