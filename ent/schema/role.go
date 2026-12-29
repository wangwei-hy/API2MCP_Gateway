// Role Schema（REQ-0304）：预置只读角色与自定义角色元数据。
// 约束：unique(name)。5 个预置角色 builtin=true 且权限只读。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Role is one RBAC role. Builtin roles are read-only and cannot be deleted.
type Role struct {
	ent.Schema
}

// Fields of the Role.
func (Role) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.Bool("builtin").
			Default(false),
		field.String("description").
			Default(""),
		// permissions stores a custom role's explicit permission keys. It is
		// empty for builtin roles, whose matrix is frozen in
		// internal/domain/permissions.go (U3-CONTRACT-03 schema calibration).
		field.JSON("permissions", []string{}).
			Optional(),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
		field.Time("updated_at").
			Default(utcNow).
			UpdateDefault(utcNow),
	}
}

// Indexes of the Role.
func (Role) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("name").Unique(),
	}
}
