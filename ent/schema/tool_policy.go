// ToolPolicy Schema（REQ-0306/0307）：每个 Tool 唯一的策略对象（授权+风险+确认+限流）。
// 约束：unique(tool_id)；index(source)。不存在第二套授权/风险字段。
// 契约表省略 id；按全局不透明主键规则增加不可变 id（U3-CONTRACT-03 Schema 校准）。

package schema

import (
	"errors"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	// ToolPolicyRiskUnclassified marks a draft policy that cannot be published.
	ToolPolicyRiskUnclassified = "unclassified"
	// ToolPolicyRiskLow is the Low risk level.
	ToolPolicyRiskLow = "Low"
	// ToolPolicyRiskMedium is the Medium risk level.
	ToolPolicyRiskMedium = "Medium"
	// ToolPolicyRiskHigh is the High risk level.
	ToolPolicyRiskHigh = "High"
	// ToolPolicyRiskCritical is the Critical risk level.
	ToolPolicyRiskCritical = "Critical"

	// ToolPolicySourceAdmin marks an explicit administrator update.
	ToolPolicySourceAdmin = "admin"
	// ToolPolicySourceMigration marks a generated v0.2 migration default policy.
	ToolPolicySourceMigration = "migration"
)

// ToolPolicy is the single authorization, risk, confirmation and rate-limit
// object owned by one Tool.
type ToolPolicy struct {
	ent.Schema
}

// Fields of the ToolPolicy.
func (ToolPolicy) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("tool_id").
			NotEmpty(),
		field.String("risk_level").
			Default(ToolPolicyRiskUnclassified).
			Validate(func(v string) error {
				switch v {
				case ToolPolicyRiskUnclassified, ToolPolicyRiskLow, ToolPolicyRiskMedium,
					ToolPolicyRiskHigh, ToolPolicyRiskCritical:
					return nil
				default:
					return errors.New("tool_policy.risk_level must be unclassified, Low, Medium, High or Critical")
				}
			}),
		field.JSON("allow_roles", []string{}).
			Optional(),
		field.JSON("allow_client_ids", []string{}).
			Optional(),
		field.JSON("deny_client_ids", []string{}).
			Optional(),
		field.Bool("allow_all_authenticated").
			Default(false),
		field.Int("rate_limit_per_minute").
			Default(0).
			Validate(func(v int) error {
				if v < 0 || v > 10000 {
					return errors.New("tool_policy.rate_limit_per_minute must be between 0 and 10000")
				}
				return nil
			}),
		field.Bool("confirmation_required").
			Default(false),
		field.Int64("policy_version").
			Default(1).
			Validate(func(v int64) error {
				if v < 1 {
					return errors.New("tool_policy.policy_version must be at least 1")
				}
				return nil
			}),
		field.String("source").
			Default(ToolPolicySourceMigration).
			Validate(func(v string) error {
				if v != ToolPolicySourceAdmin && v != ToolPolicySourceMigration {
					return errors.New("tool_policy.source must be admin or migration")
				}
				return nil
			}),
		field.Time("updated_at").
			Default(utcNow).
			UpdateDefault(utcNow),
	}
}

// Indexes of the ToolPolicy.
func (ToolPolicy) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tool_id").Unique(),
		index.Fields("source"),
	}
}
