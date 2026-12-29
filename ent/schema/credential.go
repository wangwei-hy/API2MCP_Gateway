// Credential Schema（REQ-0303）：上游凭证元数据与活动版本。
// 约束：unique(id)；index(status)；type 创建后不可变（api_key|basic|bearer）；
// 密文保存在 CredentialVersion，不在本表存储明文。

package schema

import (
	"errors"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	// CredentialTypeAPIKey is an API key injected into a configurable header.
	CredentialTypeAPIKey = "api_key"
	// CredentialTypeBasic is HTTP Basic credentials injected as Authorization.
	CredentialTypeBasic = "basic"
	// CredentialTypeBearer is a Bearer token injected as Authorization.
	CredentialTypeBearer = "bearer"

	// CredentialStatusActive is the enabled credential status.
	CredentialStatusActive = "active"
	// CredentialStatusDisabled is the disabled credential status.
	CredentialStatusDisabled = "disabled"
)

// Credential is the metadata of one upstream credential. The secret value is
// stored encrypted in CredentialVersion.
type Credential struct {
	ent.Schema
}

// Fields of the Credential.
func (Credential) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.String("type").
			Immutable().
			NotEmpty().
			Validate(func(v string) error {
				switch v {
				case CredentialTypeAPIKey, CredentialTypeBasic, CredentialTypeBearer:
					return nil
				default:
					return errors.New("credential.type must be api_key, basic or bearer")
				}
			}),
		field.String("header_name").
			Default(""),
		field.String("status").
			Default(CredentialStatusActive).
			Validate(func(v string) error {
				if v != CredentialStatusActive && v != CredentialStatusDisabled {
					return errors.New("credential.status must be active or disabled")
				}
				return nil
			}),
		field.Int64("active_version").
			Default(1).
			Validate(func(v int64) error {
				if v < 1 {
					return errors.New("credential.active_version must be at least 1")
				}
				return nil
			}),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
		field.Time("updated_at").
			Default(utcNow).
			UpdateDefault(utcNow),
		field.Time("last_used_at").
			Optional().
			Nillable(),
	}
}

// Indexes of the Credential.
func (Credential) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status"),
	}
}
