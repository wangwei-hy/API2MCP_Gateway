// Package audit 实现 v0.3 安全审计事件的只插写入器与被动/主动写分级
// （REQ-0309 FR-0309-1～6、audit-event-v0.3.md §1-§5、T-V03-06）。
//
// 冻结语义：
//   - 只插不改：本包只创建事件，没有 Update/Delete 路径；
//   - details 23 键白名单、单事件 ≤16 键、JSON ≤4096 B、单文本 ≤512 B、
//     user_agent ≤256，校验顺序 redact → 白名单 → ≤16 → ratelimit 恰好 4 → 长度；
//   - 关键写入（凭证创建/轮换、Tool 发布/停用、风险确认、权限/角色/用户管理、
//     审计查询自身）与业务写同事务，失败即回滚；
//   - 被动写入（登录失败、认证失败、授权拒绝、限流拒绝）失败不阻断业务响应；
//   - 构造与写入各做一次 platform/redact 扫描，防止二次转载敏感值。
//
// 本包只依赖 internal/domain、internal/application/ports 与标准库。

package audit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Errors returned by the writer. They carry no event payload.
var (
	// ErrNilRepository reports a writer constructed without a repository.
	ErrNilRepository = errors.New("audit: repository is required")
	// ErrNilRedactor reports a writer without a redaction scanner; audit
	// details validation fails closed in that case.
	ErrNilRedactor = errors.New("audit: redactor is required")
	// ErrInvalidEvent reports an event that violates a contract invariant.
	ErrInvalidEvent = errors.New("audit: invalid audit event")
)

// Writer is the insert-only audit writer.
type Writer struct {
	repo     ports.AuditEventRepository
	redactor domain.AuditRedactor
	clock    ports.Clock
}

// Options configures a Writer.
type Options struct {
	// Redactor performs the pre-write redaction scan. It is required; a nil
	// redactor makes validation fail closed.
	Redactor domain.AuditRedactor
	// Clock supplies occurred_at when the event leaves it zero.
	Clock ports.Clock
}

// NewWriter builds a Writer over an insert-only repository.
func NewWriter(repo ports.AuditEventRepository, opts Options) (*Writer, error) {
	if repo == nil {
		return nil, ErrNilRepository
	}
	w := &Writer{repo: repo, redactor: opts.Redactor, clock: opts.Clock}
	if w.clock == nil {
		w.clock = systemClock{}
	}
	return w, nil
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// Validate applies the frozen audit validation order (audit-event-v0.3.md §3,
// V3A2-07) and returns the normalized event. It never writes a partial event.
//
// Order:
//  1. platform/redact pattern scan over user_agent and details;
//  2. allowlist filter of details keys;
//  3. per-event ≤16 details keys;
//  4. ratelimit.rejected exactly 4 non-empty keys;
//  5. total JSON ≤4096 B and each text value ≤512 B.
func (w *Writer) Validate(e domain.AuditEvent) (domain.AuditEvent, error) {
	if w.redactor == nil {
		return domain.AuditEvent{}, ErrNilRedactor
	}
	out := e
	// user_agent is truncated to ≤256 characters before the redaction scan.
	out.UserAgent = domain.TruncateAuditUserAgent(out.UserAgent)
	// 1 may be folded into domain.ValidateAuditDetails which performs the
	// scan first; the user_agent scan is done here explicitly.
	if w.redactor.ContainsSensitive(out.UserAgent) {
		return domain.AuditEvent{}, ErrInvalidEvent
	}
	if err := domain.ValidateAuditDetails(out.Action, out.Details, w.redactor); err != nil {
		return domain.AuditEvent{}, err
	}
	// Then the structural invariants (user_identity nil, enums, sizes).
	if err := out.Validate(); err != nil {
		return domain.AuditEvent{}, err
	}
	if out.OccurredAt.IsZero() {
		out.OccurredAt = w.clock.Now().UTC()
	}
	return out, nil
}

// WriteCritical writes an audit event inside the caller's transaction. A
// returned error must be propagated so the business write rolls back
// (FR-0309-6). It never silently drops a critical event.
func (w *Writer) WriteCritical(ctx context.Context, event *domain.AuditEvent) error {
	if w == nil || w.repo == nil {
		return ErrNilRepository
	}
	if event == nil {
		return ErrInvalidEvent
	}
	validated, err := w.Validate(*event)
	if err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := w.repo.Create(ctx, &validated); err != nil {
		return err
	}
	return nil
}

// WritePassive writes a best-effort audit event. A failure is returned so the
// caller can log it, but the caller must not abort the business response
// (FR-0309-6 "被动写入失败不阻断").
func (w *Writer) WritePassive(ctx context.Context, event *domain.AuditEvent) error {
	if w == nil || w.repo == nil {
		return ErrNilRepository
	}
	if event == nil {
		return ErrInvalidEvent
	}
	validated, err := w.Validate(*event)
	if err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if err := w.repo.Create(ctx, &validated); err != nil {
		return err
	}
	return nil
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// SessionQuery is the audit read side (audit-event-v0.3.md §6): filters,
// pagination with size<=200, span<=90 days, stable ordering
// occurred_at DESC, audit_id DESC. The read itself writes one audit.read event.
type SessionQuery struct {
	Query ports.AuditQuery
	Page  ports.Page
}

// MaxQuerySize and MaxSpan are the frozen read limits.
const (
	MaxQuerySize     = 200
	DefaultQuerySize = 50
	MaxQuerySpan     = 90 * 24 * time.Hour
)

// ValidateQuery normalizes and validates an audit read request.
func ValidateQuery(q SessionQuery, now time.Time) (SessionQuery, error) {
	out := q
	if out.Page.Limit <= 0 {
		out.Page.Limit = DefaultQuerySize
	}
	if out.Page.Limit > MaxQuerySize {
		out.Page.Limit = MaxQuerySize
	}
	if out.Page.Offset < 0 {
		out.Page.Offset = 0
	}
	if q.Query.From != nil && q.Query.To != nil {
		if q.Query.To.Before(*q.Query.From) {
			return SessionQuery{}, ErrInvalidEvent
		}
		if q.Query.To.Sub(*q.Query.From) > MaxQuerySpan {
			return SessionQuery{}, ErrInvalidEvent
		}
	}
	if q.Query.From != nil && now.Sub(*q.Query.From) > MaxQuerySpan {
		return SessionQuery{}, ErrInvalidEvent
	}
	return out, nil
}

// Reader serves audit reads and records one audit.read event per query.
type Reader struct {
	repo   ports.AuditEventRepository
	writer *Writer
	clock  ports.Clock
}

// NewReader builds an audit reader. The writer is used to record audit.read.
func NewReader(repo ports.AuditEventRepository, writer *Writer, clk ports.Clock) (*Reader, error) {
	if repo == nil || writer == nil {
		return nil, ErrNilRepository
	}
	if clk == nil {
		clk = systemClock{}
	}
	return &Reader{repo: repo, writer: writer, clock: clk}, nil
}

// List validates the query, runs the read and writes one audit.read event.
// The returned events are the audit rows; the read event itself is written
// after a successful read (and a read-event failure does not lose the results,
// but is returned so the caller can log it).
func (r *Reader) List(ctx context.Context, q SessionQuery, actorType domain.AuditActorType, actorID, correlationID string) ([]domain.AuditEvent, int, error) {
	normalized, err := ValidateQuery(q, r.clock.Now())
	if err != nil {
		return nil, 0, err
	}
	events, total, err := r.repo.List(ctx, normalized.Query, normalized.Page)
	if err != nil {
		return nil, 0, err
	}
	id, err := newAuditID()
	if err != nil {
		return events, total, err
	}
	readErr := r.writer.WritePassive(ctx, &domain.AuditEvent{
		AuditID:       id,
		OccurredAt:    r.clock.Now().UTC(),
		ActorType:     actorType,
		ActorID:       actorID,
		Action:        "audit.read",
		ResourceType:  domain.AuditResourceAudit,
		ResourceID:    "",
		Outcome:       domain.AuditOutcomeSuccess,
		CorrelationID: correlationID,
		Details:       readDetails(normalized.Query),
	})
	return events, total, readErr
}

// readDetails records only the filter key names, never their values.
func readDetails(q ports.AuditQuery) map[string]any {
	keys := make([]string, 0, 9)
	if q.From != nil {
		keys = append(keys, "from")
	}
	if q.To != nil {
		keys = append(keys, "to")
	}
	if q.ActorType != "" {
		keys = append(keys, "actor_type")
	}
	if q.ActorID != "" {
		keys = append(keys, "actor_id")
	}
	if q.Action != "" {
		keys = append(keys, "action")
	}
	if q.ResourceType != "" {
		keys = append(keys, "resource_type")
	}
	if q.ResourceID != "" {
		keys = append(keys, "resource_id")
	}
	if q.Outcome != "" {
		keys = append(keys, "outcome")
	}
	if q.Test != nil {
		keys = append(keys, "test")
	}
	if len(keys) == 0 {
		return map[string]any{}
	}
	return map[string]any{"query_filter_keys": keys}
}

// newAuditID returns a 128-bit random audit identity (hex).
func newAuditID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("audit: audit id generation failed: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
