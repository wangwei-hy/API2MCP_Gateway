// Permission Schema（REQ-0304）：24 权限键字典（种子数据，只插不改）。
// 约束：unique(key)；所有字段不可变；仓储不暴露 Update/Delete。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Permission is one immutable permission-key dictionary entry. The contract
// table lists key and description; an opaque immutable id is added as the
// global v0.3 primary-key rule (U3-CONTRACT-03 schema calibration).
type Permission struct {
	ent.Schema
}

// Fields of the Permission.
func (Permission) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("key").
			Immutable().
			NotEmpty(),
		field.String("description").
			Default("").
			Immutable(),
	}
}

// Indexes of the Permission.
func (Permission) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("key").Unique(),
	}
}
