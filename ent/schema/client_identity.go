// ClientIdentity Schema（REQ-0302）：稳定运行主体 client_id 元数据。
// 约束：unique(id)；index(status)。
//
// 说明：Ent 预声明标识符包含 "Client"（生成客户端类型），因此 Go schema 类型
// 名使用 ClientIdentity，表名显式映射为 clients（U3-CONTRACT-03 Schema 校准）。

package schema

import (
	"errors"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	// ClientStatusActive is the enabled client status.
	ClientStatusActive = "active"
	// ClientStatusDisabled is the disabled client status.
	ClientStatusDisabled = "disabled"
)

// ClientIdentity is one stable runtime subject. The opaque client_id is the
// unique identity used by policies, roles, rate limits and audits.
type ClientIdentity struct {
	ent.Schema
}

// Annotations maps the schema to the contract table name clients.
func (ClientIdentity) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "clients"},
	}
}

// Fields of the ClientIdentity.
func (ClientIdentity) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.String("status").
			Default(ClientStatusActive).
			Validate(func(v string) error {
				if v != ClientStatusActive && v != ClientStatusDisabled {
					return errors.New("client.status must be active or disabled")
				}
				return nil
			}),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
		field.Time("updated_at").
			Default(utcNow).
			UpdateDefault(utcNow),
	}
}

// Indexes of the ClientIdentity.
func (ClientIdentity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status"),
	}
}
