// CredentialVersion Schema（REQ-0303）：凭证密文版本（AES-256-GCM + nonce）。
// 约束：unique(credential_id, version)；index(credential_id)；只插不改；
// 旧版本不再可读取或使用。

package schema

import (
	"errors"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// CredentialVersion is one immutable encrypted credential version. All fields
// are immutable and the repository exposes insert/list/get only.
type CredentialVersion struct {
	ent.Schema
}

// Fields of the CredentialVersion.
func (CredentialVersion) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("credential_id").
			Immutable().
			NotEmpty(),
		field.Int64("version").
			Immutable().
			Validate(func(v int64) error {
				if v < 1 {
					return errors.New("credential_version.version must be at least 1")
				}
				return nil
			}),
		field.Bytes("ciphertext").
			Immutable().
			NotEmpty(),
		field.Bytes("nonce").
			Immutable().
			NotEmpty(),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
	}
}

// Indexes of the CredentialVersion.
func (CredentialVersion) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("credential_id", "version").Unique(),
		index.Fields("credential_id"),
	}
}
