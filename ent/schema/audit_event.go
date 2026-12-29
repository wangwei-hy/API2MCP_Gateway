// AuditEvent Schema（REQ-0309）：安全审计事件，只插不改。
// 约束：unique(audit_id)；多维查询索引；所有字段不可变；仓储不暴露 Update/Delete。
// 契约表以 audit_id 作为不透明主键列，因此 Ent 的 id 字段映射 StorageKey
// audit_id，保证表中不存在额外的 id 列（U3-CONTRACT-03 Schema 校准）。

package schema

import (
	"errors"
	"unicode/utf8"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	AuditActorTypeAdminUser = "admin_user"
	AuditActorTypeClient    = "client"
	AuditActorTypeSystem    = "system"
	AuditActorTypeAnonymous = "anonymous"

	AuditOutcomeSuccess = "success"
	AuditOutcomeDenied  = "denied"
	AuditOutcomeFailure = "failure"
)

// AuditEvent is one immutable security audit event.
type AuditEvent struct {
	ent.Schema
}

// Fields of the AuditEvent.
func (AuditEvent) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty().
			StorageKey("audit_id"),
		field.Time("occurred_at").
			Default(utcNow).
			Immutable(),
		field.String("actor_type").
			Immutable().
			NotEmpty().
			Validate(func(v string) error {
				switch v {
				case AuditActorTypeAdminUser, AuditActorTypeClient,
					AuditActorTypeSystem, AuditActorTypeAnonymous:
					return nil
				default:
					return errors.New("audit_event.actor_type must be admin_user, client, system or anonymous")
				}
			}),
		field.String("actor_id").
			Default("").
			Immutable(),
		field.String("action").
			Immutable().
			NotEmpty(),
		field.String("resource_type").
			Immutable().
			NotEmpty(),
		field.String("resource_id").
			Default("").
			Immutable(),
		field.String("outcome").
			Immutable().
			NotEmpty().
			Validate(func(v string) error {
				switch v {
				case AuditOutcomeSuccess, AuditOutcomeDenied, AuditOutcomeFailure:
					return nil
				default:
					return errors.New("audit_event.outcome must be success, denied or failure")
				}
			}),
		field.String("reason_code").
			Default("").
			Immutable(),
		field.Int64("policy_version").
			Optional().
			Nillable().
			Immutable().
			Validate(func(v int64) error {
				if v < 1 {
					return errors.New("audit_event.policy_version must be at least 1")
				}
				return nil
			}),
		field.Bool("confirmation_required").
			Optional().
			Nillable().
			Immutable(),
		field.Bool("test").
			Default(false).
			Immutable(),
		field.String("user_identity").
			Optional().
			Nillable().
			Immutable().
			Validate(func(string) error {
				return errors.New("audit_event.user_identity must be null in v0.3")
			}),
		field.String("source_ip").
			Default("").
			Immutable(),
		field.String("user_agent").
			Default("").
			Immutable().
			Validate(func(v string) error {
				if utf8.RuneCountInString(v) > 256 {
					return errors.New("audit_event.user_agent must be at most 256 characters")
				}
				return nil
			}),
		field.String("correlation_id").
			Default("").
			Immutable(),
		field.JSON("details", map[string]any{}).
			Optional().
			Immutable(),
	}
}

// Indexes of the AuditEvent. The id field is stored as audit_id, so the
// (occurred_at, id) index is created over (occurred_at, audit_id).
func (AuditEvent) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("occurred_at", "id"),
		index.Fields("actor_type", "actor_id", "occurred_at"),
		index.Fields("action", "occurred_at"),
		index.Fields("resource_type", "resource_id"),
		index.Fields("outcome"),
		index.Fields("test", "occurred_at"),
	}
}
