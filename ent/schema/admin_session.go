// AdminSession Schema（REQ-0301）：服务端管理员会话。
// 约束：unique(token_hash)；index(admin_user_id)；index(absolute_expires_at)；
// 仅存令牌哈希、CSRF 令牌哈希、绝对/空闲过期与撤销标记。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AdminSession is one server-side administrator session. Token hashes are
// immutable once the session is created.
type AdminSession struct {
	ent.Schema
}

// Fields of the AdminSession.
func (AdminSession) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("admin_user_id").
			Immutable().
			NotEmpty(),
		field.String("token_hash").
			Immutable().
			NotEmpty(),
		field.String("csrf_token_hash").
			Immutable().
			NotEmpty(),
		field.Time("absolute_expires_at"),
		field.Time("last_seen_at").
			Default(utcNow),
		field.Time("idle_expires_at"),
		field.Bool("revoked").
			Default(false),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
	}
}

// Indexes of the AdminSession.
func (AdminSession) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("token_hash").Unique(),
		index.Fields("admin_user_id"),
		index.Fields("absolute_expires_at"),
	}
}
