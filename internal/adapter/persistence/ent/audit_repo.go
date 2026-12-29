// AuditEvent 的只插仓储（REQ-0309 FR-0309-3/8、audit-event-v0.3.md §4/§6、
// T-V03-06）。
//
// 冻结语义：
//   - 只暴露 Create 与 List；不存在 Update 或 Delete 方法；
//   - 查询过滤参数走白名单，绝不做字符串拼接；排序固定为
//     occurred_at DESC, audit_id DESC；分页 size<=200、跨度<=90 天由应用层
//     强制，这里再做一次防御性钳制；
//   - 返回的 domain 值不含原始 SQL、堆栈或敏感载荷。

package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"

	"github.com/api2mcp/gateway/ent/auditevent"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// auditEventRepository is the insert-only audit store.
type auditEventRepository struct {
	db dbClient
}

// Create inserts one immutable audit event. Any failure is returned so a
// critical write can roll the business transaction back.
func (r *auditEventRepository) Create(ctx context.Context, e *domain.AuditEvent) error {
	if err := r.db.auditErr(); err != nil {
		return err
	}
	if e == nil {
		return newDatabaseUnavailableError()
	}
	row := auditEventToEnt(*e)
	if err := r.db.auditEvent.Create().SetID(row.ID).
		SetOccurredAt(row.OccurredAt).
		SetActorType(row.ActorType).
		SetActorID(row.ActorID).
		SetAction(row.Action).
		SetResourceType(row.ResourceType).
		SetResourceID(row.ResourceID).
		SetOutcome(row.Outcome).
		SetReasonCode(row.ReasonCode).
		SetNillablePolicyVersion(row.PolicyVersion).
		SetNillableConfirmationRequired(row.ConfirmationRequired).
		SetTest(row.Test).
		SetNillableUserIdentity(row.UserIdentity).
		SetSourceIP(row.SourceIP).
		SetUserAgent(row.UserAgent).
		SetCorrelationID(row.CorrelationID).
		SetDetails(row.Details).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// List returns audit events matching the whitelisted filters, ordered by
// occurred_at DESC, audit_id DESC.
func (r *auditEventRepository) List(ctx context.Context, f ports.AuditQuery, p ports.Page) ([]domain.AuditEvent, int, error) {
	if err := r.db.auditErr(); err != nil {
		return nil, 0, err
	}
	q := r.db.auditEvent.Query()
	// Whitelisted filters only. AuditQuery fields are typed, so a caller
	// cannot inject a column name.
	if f.AuditID != "" {
		q = q.Where(auditevent.IDEQ(f.AuditID))
	}
	if f.From != nil {
		q = q.Where(auditevent.OccurredAtGTE(f.From.UTC()))
	}
	if f.To != nil {
		q = q.Where(auditevent.OccurredAtLTE(f.To.UTC()))
	}
	if f.ActorType != "" {
		q = q.Where(auditevent.ActorTypeEQ(string(f.ActorType)))
	}
	if f.ActorID != "" {
		q = q.Where(auditevent.ActorIDEQ(f.ActorID))
	}
	if f.Action != "" {
		q = q.Where(auditevent.ActionEQ(f.Action))
	}
	if f.ResourceType != "" {
		q = q.Where(auditevent.ResourceTypeEQ(f.ResourceType))
	}
	if f.ResourceID != "" {
		q = q.Where(auditevent.ResourceIDEQ(f.ResourceID))
	}
	if f.Outcome != "" {
		q = q.Where(auditevent.OutcomeEQ(string(f.Outcome)))
	}
	if f.Test != nil {
		q = q.Where(auditevent.TestEQ(*f.Test))
	}

	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}

	offset, limit := pageBounds(p)
	rows, err := q.
		Order(auditevent.ByOccurredAt(sql.OrderDesc()), auditevent.ByID(sql.OrderDesc())).
		Limit(limit).
		Offset(offset).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.AuditEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, auditEventFromEnt(row))
	}
	return out, total, nil
}
