// AdminUser Schema（REQ-0301/0304）：管理员账号、Argon2id 口令哈希与锁定状态。
// 约束：unique(username)；index(status)；id 不可变；口令哈希不含明文。

package schema

import (
	"errors"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

const (
	// AdminUserStatusActive is the enabled administrator status.
	AdminUserStatusActive = "active"
	// AdminUserStatusDisabled is the disabled administrator status.
	AdminUserStatusDisabled = "disabled"
)

// AdminUser is one administrator account. PasswordHash stores only the
// Argon2id encoded hash, never a plaintext password.
type AdminUser struct {
	ent.Schema
}

// Fields of the AdminUser.
func (AdminUser) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("username").
			NotEmpty(),
		field.String("password_hash").
			NotEmpty(),
		field.String("status").
			Default(AdminUserStatusActive).
			Validate(func(v string) error {
				if v != AdminUserStatusActive && v != AdminUserStatusDisabled {
					return errors.New("admin_user.status must be active or disabled")
				}
				return nil
			}),
		field.Bool("must_change_password").
			Default(false),
		field.Int64("auth_version").
			Default(1).
			Validate(func(v int64) error {
				if v < 1 {
					return errors.New("admin_user.auth_version must be at least 1")
				}
				return nil
			}),
		field.Int("failed_login_count").
			Default(0).
			Validate(func(v int) error {
				if v < 0 {
					return errors.New("admin_user.failed_login_count must not be negative")
				}
				return nil
			}),
		field.Time("locked_until").
			Optional().
			Nillable(),
		field.Time("created_at").
			Default(utcNow).
			Immutable(),
		field.Time("updated_at").
			Default(utcNow).
			UpdateDefault(utcNow),
	}
}

// Indexes of the AdminUser.
func (AdminUser) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("username").Unique(),
		index.Fields("status"),
	}
}
