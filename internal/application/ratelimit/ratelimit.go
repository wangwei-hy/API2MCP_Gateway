// Package ratelimit implements the v0.3 minimal fixed-window rate limit
// (REQ-0307 FR-0307-5, rate-limit-v0.3.md §2/§4, T-V03-13).
//
// The counter is injected through ports.RateLimitCounter (decide-then-advance,
// atomic) and time comes from ports.Clock. This package only orchestrates the
// key/limit selection and the rate-limit rejection audit; the in-memory store
// lives in internal/platform/ratelimitstore.
package ratelimit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Options configures a UseCase.
type Options struct {
	Counter      ports.RateLimitCounter
	Audit        ports.AuditWriter
	Clock        ports.Clock
	DefaultLimit int
	Window       time.Duration
}

// UseCase performs fixed-window rate-limit checks for runtime and testbench
// calls.
type UseCase struct {
	opts Options
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// New validates dependencies and applies contract defaults.
func New(opts Options) (*UseCase, error) {
	if opts.Counter == nil {
		return nil, errors.New("ratelimit: counter is required")
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	if opts.DefaultLimit <= 0 {
		opts.DefaultLimit = domain.DefaultRateLimitPerMinute
	}
	if opts.Window <= 0 {
		opts.Window = 60 * time.Second
	}
	return &UseCase{opts: opts}, nil
}

// Input identifies one rate-limit decision.
type Input struct {
	// SubjectKey is client_id or "test:{admin_user_id}".
	SubjectKey string
	ToolID     string
	// Policy supplies rate_limit_per_minute (0 means global default).
	Policy *domain.ToolPolicy
	// ActorType/ActorID identify the audit subject (client or admin_user).
	ActorType domain.AuditActorType
	ActorID   string
	Test      bool
	SourceIP  string
	// CorrelationID and ConfirmationRequired are copied to the audit event.
	CorrelationID        string
	ConfirmationRequired bool
}

// Decision is the outcome of one rate-limit check.
type Decision struct {
	Allowed     bool
	Limit       int
	Window      time.Duration
	WindowStart time.Time
	WindowEnd   time.Time
	RetryAfter  time.Duration
	Key         string
}

// Allow checks the fixed window. A rejected request never advances the count
// (guaranteed by the injected counter). When rejected, a passive audit event
// with exactly the four evidence keys is written; audit failure does not
// change the 429 outcome.
func (u *UseCase) Allow(ctx context.Context, in Input) (Decision, error) {
	limit := u.opts.DefaultLimit
	if in.Policy != nil && in.Policy.RateLimitPerMinute > 0 {
		limit = in.Policy.RateLimitPerMinute
	}
	key := in.SubjectKey + "|" + in.ToolID
	res, err := u.opts.Counter.Allow(ctx, key, limit, u.opts.Window)
	if err != nil {
		return Decision{}, domain.NewError(domain.CategoryInternal, domain.CodeInternal, "rate limit evaluation failed")
	}
	out := Decision{
		Allowed:     res.Allowed,
		Limit:       res.Limit,
		Window:      u.opts.Window,
		WindowStart: res.WindowStart,
		WindowEnd:   res.WindowEnd,
		RetryAfter:  res.RetryAfter,
		Key:         key,
	}
	if !res.Allowed {
		u.auditRejected(ctx, in, out)
	}
	return out, nil
}

// SubjectKeySummary is the frozen audit summary: hex(sha256(subject_key))[:12].
func SubjectKeySummary(subjectKey string) string {
	sum := sha256.Sum256([]byte(subjectKey))
	return hex.EncodeToString(sum[:])[:12]
}

// TestSubjectKey is the fixed workbench subject key test:{admin_user_id}
// (rate-limit-v0.3.md §2), isolated from production client_id keys.
func TestSubjectKey(adminUserID string) string {
	return "test:" + adminUserID
}

func (u *UseCase) auditRejected(ctx context.Context, in Input, d Decision) {
	if u.opts.Audit == nil {
		return
	}
	version := int64(0)
	if in.Policy != nil {
		version = in.Policy.PolicyVersion
	}
	retry := int(d.RetryAfter / time.Second)
	if retry < 1 {
		retry = 1
	}
	details := map[string]any{
		"subject_key_summary": SubjectKeySummary(in.SubjectKey),
		"rate_limit":          d.Limit,
		"window_start":        d.WindowStart.Unix(),
		"retry_after":         retry,
	}
	event := &domain.AuditEvent{
		AuditID:       newAuditID(),
		OccurredAt:    u.opts.Clock.Now().UTC(),
		ActorType:     in.ActorType,
		ActorID:       in.ActorID,
		Action:        domain.AuditActionRateLimitRejected,
		ResourceType:  domain.AuditResourceTool,
		ResourceID:    in.ToolID,
		Outcome:       domain.AuditOutcomeDenied,
		ReasonCode:    domain.ReasonRateLimitRejected,
		Test:          in.Test,
		SourceIP:      in.SourceIP,
		CorrelationID: in.CorrelationID,
		Details:       details,
	}
	if version > 0 {
		v := version
		event.PolicyVersion = &v
	}
	c := in.ConfirmationRequired
	event.ConfirmationRequired = &c
	_ = u.opts.Audit.WritePassive(ctx, event)
}

func newAuditID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "audit-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(b[:])
}
