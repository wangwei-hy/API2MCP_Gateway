// RoleBinding Schema（REQ-0304）：管理员用户与角色的绑定。
// 约束：unique(user_id, role_id)；index(role_id)；只插/删（无更新路径）。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// RoleBinding links one AdminUser to one Role. Bindings are insert/delete
// only and every field is immutable.
type RoleBinding struct {
	ent.Schema
}

// Fields of the RoleBinding.
func (RoleBinding) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("user_id").
			Immutable().
			NotEmpty(),
		field.String("role_id").
			Immutable().
			NotEmpty(),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
	}
}

// Indexes of the RoleBinding.
func (RoleBinding) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "role_id").Unique(),
		index.Fields("role_id"),
	}
}
