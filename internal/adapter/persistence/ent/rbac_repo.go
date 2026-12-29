// 角色、权限字典与角色绑定的 Ent 仓储（REQ-0304、ports.RoleRepository）。
//
// 仓储只做持久化：内置角色只读、最后管理员保护、自我提权拒绝等策略由
// application/rbac 决定。

package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"

	"github.com/api2mcp/gateway/ent/permission"
	"github.com/api2mcp/gateway/ent/role"
	"github.com/api2mcp/gateway/ent/rolebinding"
	"github.com/api2mcp/gateway/internal/domain"
)

// roleRepository persists roles, the permission dictionary and role bindings.
type roleRepository struct {
	db dbClient
}

// Create inserts one role. Custom roles persist their explicit permission set
// in the role's permissions column; builtin roles keep an empty column because
// their matrix is frozen in internal/domain/permissions.go.
func (r *roleRepository) Create(ctx context.Context, v *domain.Role) error {
	if err := r.db.adminErr(); err != nil {
		return err
	}
	if v == nil {
		return newDatabaseUnavailableError()
	}
	row := roleToEnt(*v)
	perms := v.Permissions
	if v.Builtin {
		perms = []string{}
	}
	if _, err := r.db.role.Create().
		SetID(row.ID).
		SetName(row.Name).
		SetBuiltin(row.Builtin).
		SetDescription(row.Description).
		SetPermissions(perms).
		Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Get loads one role with its permission set.
func (r *roleRepository) Get(ctx context.Context, id string) (*domain.Role, error) {
	if err := r.db.adminErr(); err != nil {
		return nil, err
	}
	row, err := r.db.role.Get(ctx, id)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	perms, err := r.rolePermissions(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	v := roleFromEnt(row, perms)
	return &v, nil
}

// GetByName loads a role by exact name.
func (r *roleRepository) GetByName(ctx context.Context, name string) (*domain.Role, error) {
	if err := r.db.adminErr(); err != nil {
		return nil, err
	}
	row, err := r.db.role.Query().Where(role.NameEQ(name)).Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	perms, err := r.rolePermissions(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	v := roleFromEnt(row, perms)
	return &v, nil
}

// List returns every role.
func (r *roleRepository) List(ctx context.Context) ([]domain.Role, error) {
	if err := r.db.adminErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.role.Query().Order(role.ByID(sql.OrderAsc())).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.Role, 0, len(rows))
	for _, row := range rows {
		perms, err := r.rolePermissions(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, roleFromEnt(row, perms))
	}
	return out, nil
}

// UpdatePermissionSet replaces a custom role's permission set. Builtin roles
// are rejected by the application layer before this call.
func (r *roleRepository) UpdatePermissionSet(ctx context.Context, roleID string, permissions []string) error {
	if err := r.db.adminErr(); err != nil {
		return err
	}
	if err := r.db.role.UpdateOneID(roleID).SetPermissions(permissions).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Delete removes a custom role.
func (r *roleRepository) Delete(ctx context.Context, id string) error {
	if err := r.db.adminErr(); err != nil {
		return err
	}
	if err := r.db.role.DeleteOneID(id).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// PermissionKeys returns the immutable permission dictionary. When the
// dictionary has not been seeded yet it falls back to the frozen set so a fresh
// install and a migrated install agree.
func (r *roleRepository) PermissionKeys(ctx context.Context) ([]string, error) {
	if err := r.db.adminErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.permission.Query().Order(permission.ByKey(sql.OrderAsc())).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	if len(rows) == 0 {
		return domain.AllPermissionKeys(), nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Key)
	}
	return out, nil
}

// SeedPermissions inserts the frozen permission dictionary rows that are
// missing. It is idempotent and insert-only (the dictionary is immutable).
func (r *roleRepository) SeedPermissions(ctx context.Context, keys []string) error {
	if err := r.db.adminErr(); err != nil {
		return err
	}
	for _, key := range keys {
		if !domain.IsKnownPermissionKey(key) {
			return domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, "unknown permission key")
		}
	}
	existing, err := r.db.permission.Query().All(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	have := make(map[string]bool, len(existing))
	for _, row := range existing {
		have[row.Key] = true
	}
	for _, key := range keys {
		if have[key] {
			continue
		}
		if _, err := r.db.permission.Create().SetID("perm:" + key).SetKey(key).Save(ctx); err != nil {
			return mapPersistenceError(err)
		}
	}
	return nil
}

// RolesForUser returns the role IDs bound to an administrator.
func (r *roleRepository) RolesForUser(ctx context.Context, adminUserID string) ([]string, error) {
	if err := r.db.adminErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.roleBinding.Query().Where(rolebinding.UserIDEQ(adminUserID)).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.RoleID)
	}
	return out, nil
}

// BindRole inserts one role binding (insert-only).
func (r *roleRepository) BindRole(ctx context.Context, binding *domain.RoleBinding) error {
	if err := r.db.adminErr(); err != nil {
		return err
	}
	if binding == nil {
		return newDatabaseUnavailableError()
	}
	row := roleBindingToEnt(*binding)
	if _, err := r.db.roleBinding.Create().
		SetID(row.ID).
		SetUserID(row.UserID).
		SetRoleID(row.RoleID).
		Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// UnbindRole deletes one role binding.
func (r *roleRepository) UnbindRole(ctx context.Context, adminUserID, roleID string) error {
	if err := r.db.adminErr(); err != nil {
		return err
	}
	if _, err := r.db.roleBinding.Delete().
		Where(rolebinding.UserIDEQ(adminUserID), rolebinding.RoleIDEQ(roleID)).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// rolePermissions returns the role's effective permission keys. Builtin roles
// resolve to the frozen FR-0304-5 matrix; custom roles return their stored set.
func (r *roleRepository) rolePermissions(ctx context.Context, roleID string) ([]string, error) {
	if perms, ok := domain.BuiltinRolePermissions(roleID); ok {
		return perms, nil
	}
	row, err := r.db.role.Get(ctx, roleID)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	return cloneStrings(row.Permissions), nil
}
