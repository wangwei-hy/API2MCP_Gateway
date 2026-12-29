// ClientApiKey Schema（REQ-0302）：API Key 哈希、前缀/末四位与生命周期状态。
// 约束：unique(key_hash)；index(client_id)；index(prefix)；key_hash 不可变；
// 明文永不落库。

package schema

import (
	"errors"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	// ClientApiKeyStatusActive is the enabled API Key status.
	ClientApiKeyStatusActive = "active"
	// ClientApiKeyStatusDisabled is the disabled API Key status.
	ClientApiKeyStatusDisabled = "disabled"
)

// ClientApiKey stores only the SHA-256 hash and display prefix/last4 of one
// API Key. The plaintext value is returned once and never persisted.
type ClientApiKey struct {
	ent.Schema
}

// Fields of the ClientApiKey.
func (ClientApiKey) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("client_id").
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.String("prefix").
			NotEmpty(),
		field.String("last4").
			Default(""),
		field.String("key_hash").
			Immutable().
			NotEmpty(),
		field.String("status").
			Default(ClientApiKeyStatusActive).
			Validate(func(v string) error {
				if v != ClientApiKeyStatusActive && v != ClientApiKeyStatusDisabled {
					return errors.New("client_api_key.status must be active or disabled")
				}
				return nil
			}),
		field.Time("expires_at").
			Optional().
			Nillable(),
		field.Int("rotation").
			Default(1).
			Validate(func(v int) error {
				if v < 1 {
					return errors.New("client_api_key.rotation must be at least 1")
				}
				return nil
			}),
		field.Int("failed_count").
			Default(0).
			Validate(func(v int) error {
				if v < 0 {
					return errors.New("client_api_key.failed_count must not be negative")
				}
				return nil
			}),
		field.Time("backoff_until").
			Optional().
			Nillable(),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
	}
}

// Indexes of the ClientApiKey.
func (ClientApiKey) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("key_hash").Unique(),
		index.Fields("client_id"),
		index.Fields("prefix"),
	}
}
