// ClientRoleBinding Schema（REQ-0302/0304）：Client 与角色的绑定。
// 约束：unique(client_id, role_id)；index(role_id)；只插/删（无更新路径）。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ClientRoleBinding links one Client to one Role. Bindings are insert/delete
// only and every field is immutable.
type ClientRoleBinding struct {
	ent.Schema
}

// Fields of the ClientRoleBinding.
func (ClientRoleBinding) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("client_id").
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

// Indexes of the ClientRoleBinding.
func (ClientRoleBinding) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("client_id", "role_id").Unique(),
		index.Fields("role_id"),
	}
}
