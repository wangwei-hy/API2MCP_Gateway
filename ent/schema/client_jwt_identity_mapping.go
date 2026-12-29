// ClientJwtIdentityMapping Schema（REQ-0302）：(issuer, subject) → client_id
// 预置唯一映射。config_name 仅审计/运营分组标签，不参与验签配置选择；
// 可选带默认（省略写入 "default"），正则 ^[a-z][a-z0-9:_-]{0,63}$，禁 admin 前缀。

package schema

import (
	"errors"
	"regexp"
	"strings"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	// DefaultClientJWTConfigName is written when config_name is omitted.
	DefaultClientJWTConfigName = "default"
)

var clientJWTConfigNamePattern = regexp.MustCompile(`^[a-z][a-z0-9:_-]{0,63}$`)

// ClientJwtIdentityMapping maps one stable (issuer, subject) pair to one
// Client. config_name is an audit/operations grouping label only.
type ClientJwtIdentityMapping struct {
	ent.Schema
}

// Fields of the ClientJwtIdentityMapping.
func (ClientJwtIdentityMapping) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("issuer").
			NotEmpty(),
		field.String("subject").
			NotEmpty(),
		field.String("client_id").
			NotEmpty(),
		field.String("config_name").
			Default(DefaultClientJWTConfigName).
			Validate(func(v string) error {
				if !clientJWTConfigNamePattern.MatchString(v) {
					return errors.New("client_jwt_identity_mapping.config_name must match ^[a-z][a-z0-9:_-]{0,63}$")
				}
				if strings.HasPrefix(v, "admin") {
					return errors.New("client_jwt_identity_mapping.config_name must not use the admin prefix")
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

// Indexes of the ClientJwtIdentityMapping.
func (ClientJwtIdentityMapping) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("issuer", "subject").Unique(),
		index.Fields("client_id"),
	}
}
