// 管理员账号与会话的 Ent 仓储（REQ-0301、ports.AdminUserRepository /
// ports.AdminSessionRepository、T-V03-08）。
//
// 仓储只做持久化：口令校验、锁定策略、会话有效期与 CSRF 一律由
// application/adminauth 决定。用户名精确字节匹配（不做大小写折叠）。

package ent

import (
	"context"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/api2mcp/gateway/ent/adminsession"
	"github.com/api2mcp/gateway/ent/adminuser"
	"github.com/api2mcp/gateway/ent/rolebinding"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// adminUserRepository persists administrator accounts.
type adminUserRepository struct {
	db dbClient
}

// Create inserts a new administrator account.
func (r *adminUserRepository) Create(ctx context.Context, u *domain.AdminUser) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if u == nil {
		return newDatabaseUnavailableError()
	}
	row := adminUserToEnt(*u)
	create := r.db.adminUser.Create().
		SetID(row.ID).
		SetUsername(row.Username).
		SetPasswordHash(row.PasswordHash).
		SetStatus(row.Status).
		SetMustChangePassword(row.MustChangePassword).
		SetAuthVersion(row.AuthVersion).
		SetFailedLoginCount(row.FailedLoginCount).
		SetCreatedAt(row.CreatedAt).
		SetUpdatedAt(row.UpdatedAt)
	if row.LockedUntil != nil {
		create = create.SetLockedUntil(*row.LockedUntil)
	}
	if err := create.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Get loads one administrator by ID.
func (r *adminUserRepository) Get(ctx context.Context, id string) (*domain.AdminUser, error) {
	if err := r.db.err(); err != nil {
		return nil, err
	}
	row, err := r.db.adminUser.Get(ctx, id)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	u := adminUserFromEnt(row)
	return &u, nil
}

// GetByUsername loads one administrator by exact username bytes.
func (r *adminUserRepository) GetByUsername(ctx context.Context, username string) (*domain.AdminUser, error) {
	if err := r.db.err(); err != nil {
		return nil, err
	}
	row, err := r.db.adminUser.Query().Where(adminuser.UsernameEQ(username)).Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	u := adminUserFromEnt(row)
	return &u, nil
}

// List returns a page of administrators.
func (r *adminUserRepository) List(ctx context.Context, p ports.Page) ([]domain.AdminUser, int, error) {
	if err := r.db.err(); err != nil {
		return nil, 0, err
	}
	total, err := r.db.adminUser.Query().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := r.db.adminUser.Query().
		Order(adminuser.ByCreatedAt(sql.OrderAsc()), adminuser.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.AdminUser, 0, len(rows))
	for _, row := range rows {
		out = append(out, adminUserFromEnt(row))
	}
	return out, total, nil
}

// Update persists mutable fields (hash, status, ver, lock counters). The
// username column is never written.
func (r *adminUserRepository) Update(ctx context.Context, u *domain.AdminUser) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if u == nil {
		return newDatabaseUnavailableError()
	}
	row := adminUserToEnt(*u)
	update := r.db.adminUser.UpdateOneID(row.ID).
		SetPasswordHash(row.PasswordHash).
		SetStatus(row.Status).
		SetMustChangePassword(row.MustChangePassword).
		SetAuthVersion(row.AuthVersion).
		SetFailedLoginCount(row.FailedLoginCount).
		SetUpdatedAt(row.UpdatedAt)
	if row.LockedUntil != nil {
		update = update.SetLockedUntil(*row.LockedUntil)
	} else {
		update = update.ClearLockedUntil()
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Delete removes an administrator account.
func (r *adminUserRepository) Delete(ctx context.Context, id string) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if err := r.db.adminUser.DeleteOneID(id).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// CountActiveAdministrators counts enabled users holding the Administrator
// role; it backs last-administrator protection.
func (r *adminUserRepository) CountActiveAdministrators(ctx context.Context) (int, error) {
	if err := r.db.err(); err != nil {
		return 0, err
	}
	rows, err := r.db.adminUser.Query().Where(adminuser.StatusEQ(string(domain.AdminUserStatusActive))).All(ctx)
	if err != nil {
		return 0, mapPersistenceError(err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	active := make(map[string]bool, len(rows))
	for _, row := range rows {
		active[row.ID] = true
	}
	bindings, err := r.db.roleBinding.Query().Where(rolebinding.RoleIDEQ(domain.RoleIDAdministrator)).All(ctx)
	if err != nil {
		return 0, mapPersistenceError(err)
	}
	count := 0
	seen := map[string]bool{}
	for _, b := range bindings {
		if active[b.UserID] && !seen[b.UserID] {
			seen[b.UserID] = true
			count++
		}
	}
	return count, nil
}

// adminSessionRepository persists server-side administrator sessions.
type adminSessionRepository struct {
	db dbClient
}

// Create inserts a new session (token hashes only).
func (r *adminSessionRepository) Create(ctx context.Context, s *domain.AdminSession) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if s == nil {
		return newDatabaseUnavailableError()
	}
	row := adminSessionToEnt(*s)
	if err := r.db.adminSession.Create().
		SetID(row.ID).
		SetAdminUserID(row.AdminUserID).
		SetTokenHash(row.TokenHash).
		SetCsrfTokenHash(row.CsrfTokenHash).
		SetAbsoluteExpiresAt(row.AbsoluteExpiresAt).
		SetLastSeenAt(row.LastSeenAt).
		SetIdleExpiresAt(row.IdleExpiresAt).
		SetRevoked(row.Revoked).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// GetByTokenHash loads a session by its SHA-256 token hash.
func (r *adminSessionRepository) GetByTokenHash(ctx context.Context, tokenHash string) (*domain.AdminSession, error) {
	if err := r.db.err(); err != nil {
		return nil, err
	}
	row, err := r.db.adminSession.Query().Where(adminsession.TokenHashEQ(tokenHash)).Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	s := adminSessionFromEnt(row)
	return &s, nil
}

// ListByUser returns all sessions of one administrator.
func (r *adminSessionRepository) ListByUser(ctx context.Context, adminUserID string) ([]domain.AdminSession, error) {
	if err := r.db.err(); err != nil {
		return nil, err
	}
	rows, err := r.db.adminSession.Query().Where(adminsession.AdminUserIDEQ(adminUserID)).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.AdminSession, 0, len(rows))
	for _, row := range rows {
		out = append(out, adminSessionFromEnt(row))
	}
	return out, nil
}

// Touch updates liveness timestamps.
func (r *adminSessionRepository) Touch(ctx context.Context, id string, lastSeen, idleExpires time.Time) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if err := r.db.adminSession.UpdateOneID(id).
		SetLastSeenAt(lastSeen.UTC()).
		SetIdleExpiresAt(idleExpires.UTC()).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Revoke marks one session revoked.
func (r *adminSessionRepository) Revoke(ctx context.Context, id string) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if err := r.db.adminSession.UpdateOneID(id).SetRevoked(true).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// RevokeAllForUser revokes every session of a user.
func (r *adminSessionRepository) RevokeAllForUser(ctx context.Context, adminUserID string) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if err := r.db.adminSession.Update().Where(adminsession.AdminUserIDEQ(adminUserID)).SetRevoked(true).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// DeleteExpired removes sessions whose absolute expiry is before the cutoff.
func (r *adminSessionRepository) DeleteExpired(ctx context.Context, before time.Time) error {
	if err := r.db.err(); err != nil {
		return err
	}
	if _, err := r.db.adminSession.Delete().
		Where(adminsession.AbsoluteExpiresAtLT(before.UTC())).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}
