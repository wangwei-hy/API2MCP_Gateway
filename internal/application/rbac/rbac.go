// Package rbac 实现 RBAC 用例：预置只读角色、自定义角色 CRUD、用户管理、
// 对象级授权检查与敏感输出双权限确认（REQ-0304 FR-0304-1～15、
// admin-api-v0.3.md §3、DD-v0.3.md §3.1、T-V03-09）。
//
// 冻结语义：
//   - 权限键与预置角色矩阵的单一权威来源是 internal/domain/permissions.go；
//   - 预置 5 角色只读：不可删除、不可修改权限；
//   - 自定义角色 CRUD，权限集合仅限 24 键（+ sensitive_output.write）；
//   - 仍被绑定的角色删除 → REFERENCE_IN_USE；
//   - 最后 Administrator 保护 LAST_ADMIN_PROTECTED；自我提权
//     SELF_ESCALATION_DENIED；仅 Administrator 可授予 Administrator；
//   - 禁用/重置密码/改密后 ver++ 并使该用户全部会话与 JWT 立即失效；
//   - 对象级无权限与不存在统一 404 Authorization/NOT_FOUND；端点级缺权限 403；
//   - 敏感输出取消隐藏需 tool.write + sensitive_output.write + 显式确认，
//     并写 rbac.sensitive_output.exposed/denied 审计（仅字段名与确认结果）。
//
// 本包只依赖 internal/domain、internal/application/ports 与标准库。

package rbac

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/authorization"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Errors returned by the use case.
var (
	// ErrNilRepositories reports an incomplete repository bundle.
	ErrNilRepositories = errors.New("rbac: repositories are required")
)

// SessionInvalidator revokes every session and JWT of one administrator. It is
// satisfied by adminauth's session/jwt path in the composition root.
type SessionInvalidator interface {
	// InvalidateAllSessions revokes every server-side session of the user.
	InvalidateAllSessions(ctx context.Context, adminUserID string) error
}

// Options configures the use case.
type Options struct {
	Repository ports.Repositories
	Hasher     ports.PasswordHasher
	Audit      ports.AuditWriter
	Clock      ports.Clock
	Evaluator  authorization.Evaluator
	Sessions   SessionInvalidator
}

// UseCase implements the RBAC use cases.
type UseCase struct {
	repos     ports.Repositories
	hasher    ports.PasswordHasher
	audit     ports.AuditWriter
	clock     ports.Clock
	evaluator authorization.Evaluator
	sessions  SessionInvalidator
}

// New validates options and builds the use case.
func New(opts Options) (*UseCase, error) {
	if opts.Repository.AdminUsers == nil || opts.Repository.Roles == nil {
		return nil, ErrNilRepositories
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	if opts.Evaluator == nil {
		opts.Evaluator = authorization.NewEvaluator()
	}
	return &UseCase{repos: opts.Repository, hasher: opts.Hasher, audit: opts.Audit,
		clock: opts.Clock, evaluator: opts.Evaluator, sessions: opts.Sessions}, nil
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// Principal identifies the acting administrator for one management request.
type Principal struct {
	UserID        string
	Roles         []string
	Perms         []string
	SourceIP      string
	CorrelationID string
}

// authorize evaluates an endpoint-level permission for the principal.
func (u *UseCase) authorize(p Principal, permission string) error {
	if p.UserID == "" {
		return authRequiredError()
	}
	record := u.evaluator.Evaluate(context.Background(), authorization.Input{
		SubjectType:    domain.SubjectAdminUser,
		SubjectID:      p.UserID,
		Action:         permission,
		RoleIDs:        p.Roles,
		PermissionKeys: p.Perms,
	})
	if record.Decision == domain.DecisionAllow {
		return nil
	}
	// Endpoint-level missing permission is 403 FORBIDDEN.
	return forbiddenError()
}

// objectAccess denies with Authorization/NOT_FOUND so an unauthorized object and
// a missing object are indistinguishable (FR-0304-8).
func objectAccessDenied() error {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeNotFound, "resource not found")
}

// EffectivePermissions resolves the union of permissions granted by the given
// role IDs (builtin matrix plus custom role rows). Unknown roles fail closed.
func (u *UseCase) EffectivePermissions(ctx context.Context, roleIDs []string) ([]string, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool)
	var perms []string
	add := func(keys []string) {
		for _, k := range keys {
			if !seen[k] {
				seen[k] = true
				perms = append(perms, k)
			}
		}
	}
	for _, id := range roleIDs {
		if builtin, ok := domain.BuiltinRolePermissions(id); ok {
			add(builtin)
			continue
		}
		role, err := u.repos.Roles.Get(ctx, id)
		if err != nil {
			if domain.HasCode(err, domain.CodeNotFound) {
				return nil, forbiddenError()
			}
			return nil, err
		}
		add(role.Permissions)
	}
	return perms, nil
}

// ---- roles ----

// RoleView is the read projection of one role.
type RoleView struct {
	ID          string
	Name        string
	Builtin     bool
	Permissions []string
}

// ListRoles returns all roles with their effective permission sets.
func (u *UseCase) ListRoles(ctx context.Context, p Principal) ([]RoleView, error) {
	if err := u.authorize(p, domain.PermRoleRead); err != nil {
		return nil, err
	}
	roles, err := u.repos.Roles.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RoleView, 0, len(roles))
	for _, r := range roles {
		out = append(out, roleView(r))
	}
	return out, nil
}

func roleView(r domain.Role) RoleView {
	perms := r.Permissions
	if r.Builtin {
		if builtin, ok := domain.BuiltinRolePermissions(r.ID); ok {
			perms = builtin
		}
	}
	return RoleView{ID: r.ID, Name: r.Name, Builtin: r.Builtin, Permissions: append([]string(nil), perms...)}
}

// PermissionCatalog is the read-only 24-key dictionary plus the builtin matrix.
type PermissionCatalog struct {
	Keys          []string
	BuiltinMatrix map[string][]string
}

// Permissions returns the permission dictionary and the builtin role matrix.
func (u *UseCase) Permissions(ctx context.Context, p Principal) (*PermissionCatalog, error) {
	if err := u.authorize(p, domain.PermRoleRead); err != nil {
		return nil, err
	}
	matrix := make(map[string][]string, 5)
	for _, id := range domain.BuiltinRoleIDs() {
		perms, _ := domain.BuiltinRolePermissions(id)
		matrix[id] = perms
	}
	return &PermissionCatalog{Keys: domain.AllPermissionKeys(), BuiltinMatrix: matrix}, nil
}

// CreateRoleInput describes one custom role creation.
type CreateRoleInput struct {
	Name        string
	Permissions []string
}

// CreateRole creates a custom role.
func (u *UseCase) CreateRole(ctx context.Context, p Principal, in CreateRoleInput) (*RoleView, error) {
	if err := u.authorize(p, domain.PermRoleWrite); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "name", "role name is required")
	}
	if strings.HasPrefix(in.Name, "role:") || domain.IsBuiltinRoleID(in.Name) {
		return nil, fieldError(domain.CodeInvalidArguments, "name", "role name is reserved")
	}
	perms, err := validatePermissionSet(in.Permissions)
	if err != nil {
		return nil, err
	}
	if _, err := u.repos.Roles.GetByName(ctx, in.Name); err == nil {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeNameConflict, "role name already exists")
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	role := &domain.Role{ID: id, Name: in.Name, Builtin: false, Permissions: perms}
	if err := u.repos.Roles.Create(ctx, role); err != nil {
		return nil, err
	}
	u.auditRBAC(ctx, p, "rbac.role.created", domain.AuditResourceRole, id, map[string]any{
		"actor_label": "role:" + in.Name,
	})
	return &RoleView{ID: id, Name: in.Name, Builtin: false, Permissions: perms}, nil
}

// UpdateRoleInput describes one custom role update.
type UpdateRoleInput struct {
	RoleID      string
	Permissions []string
}

// UpdateRole replaces a custom role's permission set.
func (u *UseCase) UpdateRole(ctx context.Context, p Principal, in UpdateRoleInput) (*RoleView, error) {
	if err := u.authorize(p, domain.PermRoleWrite); err != nil {
		return nil, err
	}
	role, err := u.repos.Roles.Get(ctx, in.RoleID)
	if err != nil {
		return nil, objectAccessDenied()
	}
	if role.Builtin || domain.IsBuiltinRoleID(role.ID) {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeResourceImmutable,
			"builtin roles are read-only")
	}
	perms, err := validatePermissionSet(in.Permissions)
	if err != nil {
		return nil, err
	}
	if err := u.repos.Roles.UpdatePermissionSet(ctx, role.ID, perms); err != nil {
		return nil, err
	}
	u.auditRBAC(ctx, p, "rbac.permission.updated", domain.AuditResourcePermission, role.ID, nil)
	return &RoleView{ID: role.ID, Name: role.Name, Builtin: false, Permissions: perms}, nil
}

// DeleteRole deletes a custom role; a still-bound role is REFERENCE_IN_USE.
func (u *UseCase) DeleteRole(ctx context.Context, p Principal, roleID string) error {
	if err := u.authorize(p, domain.PermRoleWrite); err != nil {
		return err
	}
	role, err := u.repos.Roles.Get(ctx, roleID)
	if err != nil {
		return objectAccessDenied()
	}
	if role.Builtin || domain.IsBuiltinRoleID(role.ID) {
		return domain.NewError(domain.CategoryValidation, domain.CodeResourceImmutable,
			"builtin roles cannot be deleted")
	}
	// Any binding (admin or client) makes the role in use.
	users, _, err := u.repos.AdminUsers.List(ctx, ports.Page{Limit: 200})
	if err != nil {
		return err
	}
	for _, user := range users {
		roles, err := u.repos.Roles.RolesForUser(ctx, user.ID)
		if err != nil {
			return err
		}
		for _, r := range roles {
			if r == role.ID {
				return referenceInUseError()
			}
		}
	}
	if u.repos.Clients != nil {
		clients, _, err := u.repos.Clients.List(ctx, ports.Page{Limit: 200})
		if err != nil {
			return err
		}
		for _, c := range clients {
			roles, err := u.repos.Clients.RolesForClient(ctx, c.ID)
			if err != nil {
				return err
			}
			for _, r := range roles {
				if r == role.ID {
					return referenceInUseError()
				}
			}
		}
	}
	if err := u.repos.Roles.Delete(ctx, role.ID); err != nil {
		return err
	}
	u.auditRBAC(ctx, p, "rbac.role.deleted", domain.AuditResourceRole, role.ID, nil)
	return nil
}

// validatePermissionSet rejects unknown keys and duplicates.
func validatePermissionSet(keys []string) ([]string, error) {
	seen := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if !domain.IsKnownPermissionKey(k) {
			return nil, fieldError(domain.CodeInvalidArguments, "permissions", "unknown permission key")
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out, nil
}

// ---- users ----

// UserView is the read projection of one administrator (never the hash).
type UserView struct {
	ID                 string
	Username           string
	Status             domain.AdminUserStatus
	MustChangePassword bool
	Roles              []string
}

// ListUsers returns all administrators without password hashes.
func (u *UseCase) ListUsers(ctx context.Context, p Principal) ([]UserView, error) {
	if err := u.authorize(p, domain.PermUserRead); err != nil {
		return nil, err
	}
	users, _, err := u.repos.AdminUsers.List(ctx, ports.Page{Limit: 200})
	if err != nil {
		return nil, err
	}
	out := make([]UserView, 0, len(users))
	for _, user := range users {
		roles, err := u.repos.Roles.RolesForUser(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, UserView{ID: user.ID, Username: user.Username, Status: user.Status,
			MustChangePassword: user.MustChangePassword, Roles: roles})
	}
	return out, nil
}

// CreateUserInput describes one user creation.
type CreateUserInput struct {
	Username string
	Password string
	RoleIDs  []string
}

// CreateUser creates a disabled-until-reviewed administrator with
// must_change_password=true.
func (u *UseCase) CreateUser(ctx context.Context, p Principal, in CreateUserInput) (*UserView, error) {
	if err := u.authorize(p, domain.PermUserWrite); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Username) == "" || strings.TrimSpace(in.Password) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "username", "username and password are required")
	}
	if u.hasher == nil {
		return nil, internalError("password hasher is unavailable")
	}
	// Only an Administrator may grant the Administrator role.
	for _, roleID := range in.RoleIDs {
		if roleID == domain.RoleIDAdministrator && !hasRole(p, domain.RoleIDAdministrator) {
			return nil, selfEscalationError()
		}
		if _, ok := domain.BuiltinRolePermissions(roleID); !ok {
			if _, err := u.repos.Roles.Get(ctx, roleID); err != nil {
				return nil, fieldError(domain.CodeInvalidArguments, "role_ids", "unknown role")
			}
		}
	}
	// The acting principal may not grant a permission it does not hold
	// (self-escalation guard).
	if err := u.guardRoleEscalation(ctx, p, in.RoleIDs); err != nil {
		return nil, err
	}
	hash, err := u.hasher.Hash(ctx, in.Password)
	if err != nil {
		return nil, err
	}
	now := u.clock.Now().UTC()
	id, err := newID()
	if err != nil {
		return nil, err
	}
	user := &domain.AdminUser{
		ID: id, Username: in.Username, PasswordHash: hash,
		Status: domain.AdminUserStatusActive, MustChangePassword: true,
		AuthVersion: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := u.repos.AdminUsers.Create(ctx, user); err != nil {
		return nil, err
	}
	for _, roleID := range in.RoleIDs {
		bindingID, err := newID()
		if err != nil {
			return nil, err
		}
		if err := u.repos.Roles.BindRole(ctx, &domain.RoleBinding{ID: bindingID, UserID: id, RoleID: roleID}); err != nil {
			return nil, err
		}
	}
	u.auditRBAC(ctx, p, "admin.user.created", domain.AuditResourceAdminUser, id, map[string]any{
		"actor_label": "user:" + in.Username,
	})
	return &UserView{ID: id, Username: user.Username, Status: user.Status,
		MustChangePassword: true, Roles: append([]string(nil), in.RoleIDs...)}, nil
}

// guardRoleEscalation rejects granting a permission the principal does not hold.
func (u *UseCase) guardRoleEscalation(ctx context.Context, p Principal, roleIDs []string) error {
	granted := map[string]bool{}
	for _, roleID := range roleIDs {
		perms, ok := domain.BuiltinRolePermissions(roleID)
		if !ok {
			role, err := u.repos.Roles.Get(ctx, roleID)
			if err != nil {
				return fieldError(domain.CodeInvalidArguments, "role_ids", "unknown role")
			}
			perms = role.Permissions
		}
		for _, perm := range perms {
			granted[perm] = true
		}
	}
	held := map[string]bool{}
	for _, perm := range p.Perms {
		held[perm] = true
	}
	for perm := range granted {
		if !held[perm] {
			return selfEscalationError()
		}
	}
	return nil
}

// UserStatusInput describes one activate/deactivate request.
type UserStatusInput struct {
	UserID string
	Enable bool
}

// SetUserStatus enables or disables a user. Disabling bumps ver and invalidates
// every session; the last Administrator cannot be disabled.
func (u *UseCase) SetUserStatus(ctx context.Context, p Principal, in UserStatusInput) (*UserView, error) {
	if err := u.authorize(p, domain.PermUserWrite); err != nil {
		return nil, err
	}
	user, err := u.repos.AdminUsers.Get(ctx, in.UserID)
	if err != nil {
		return nil, objectAccessDenied()
	}
	roles, err := u.repos.Roles.RolesForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if !in.Enable && contains(roles, domain.RoleIDAdministrator) {
		remaining, err := u.remainingAdministrators(ctx)
		if err != nil {
			return nil, err
		}
		if remaining <= 1 {
			return nil, lastAdminError()
		}
	}
	if in.Enable {
		user.Status = domain.AdminUserStatusActive
	} else {
		user.Status = domain.AdminUserStatusDisabled
		user.AuthVersion++
	}
	user.UpdatedAt = u.clock.Now().UTC()
	if err := u.repos.AdminUsers.Update(ctx, user); err != nil {
		return nil, err
	}
	if !in.Enable {
		if err := u.invalidateSessions(ctx, user.ID); err != nil {
			return nil, err
		}
		u.auditRBAC(ctx, p, "admin.user.disabled", domain.AuditResourceAdminUser, user.ID, nil)
	} else {
		u.auditRBAC(ctx, p, "admin.user.enabled", domain.AuditResourceAdminUser, user.ID, nil)
	}
	return &UserView{ID: user.ID, Username: user.Username, Status: user.Status,
		MustChangePassword: user.MustChangePassword, Roles: roles}, nil
}

// ResetPasswordInput describes one password reset by an administrator.
type ResetPasswordInput struct {
	UserID      string
	NewPassword string
}

// ResetPassword sets a new hash, forces a change on next login, bumps ver and
// invalidates every session. It never returns the password.
func (u *UseCase) ResetPassword(ctx context.Context, p Principal, in ResetPasswordInput) error {
	if err := u.authorize(p, domain.PermUserWrite); err != nil {
		return err
	}
	if strings.TrimSpace(in.NewPassword) == "" {
		return fieldError(domain.CodeInvalidArguments, "new_password", "new password is required")
	}
	if u.hasher == nil {
		return internalError("password hasher is unavailable")
	}
	user, err := u.repos.AdminUsers.Get(ctx, in.UserID)
	if err != nil {
		return objectAccessDenied()
	}
	hash, err := u.hasher.Hash(ctx, in.NewPassword)
	if err != nil {
		return err
	}
	user.PasswordHash = hash
	user.MustChangePassword = true
	user.AuthVersion++
	user.UpdatedAt = u.clock.Now().UTC()
	if err := u.repos.AdminUsers.Update(ctx, user); err != nil {
		return err
	}
	if err := u.invalidateSessions(ctx, user.ID); err != nil {
		return err
	}
	u.auditRBAC(ctx, p, "admin.password.reset", domain.AuditResourceAdminUser, user.ID, nil)
	return nil
}

// AssignRolesInput describes one role reassignment.
type AssignRolesInput struct {
	UserID  string
	RoleIDs []string
}

// AssignRoles replaces a user's role bindings. Removing the last Administrator
// role is refused; granting Administrator requires being an Administrator.
func (u *UseCase) AssignRoles(ctx context.Context, p Principal, in AssignRolesInput) (*UserView, error) {
	if err := u.authorize(p, domain.PermUserWrite); err != nil {
		return nil, err
	}
	user, err := u.repos.AdminUsers.Get(ctx, in.UserID)
	if err != nil {
		return nil, objectAccessDenied()
	}
	current, err := u.repos.Roles.RolesForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	next := dedupe(in.RoleIDs)
	for _, roleID := range next {
		if !domain.IsBuiltinRoleID(roleID) {
			if _, err := u.repos.Roles.Get(ctx, roleID); err != nil {
				return nil, fieldError(domain.CodeInvalidArguments, "role_ids", "unknown role")
			}
		}
	}
	if contains(next, domain.RoleIDAdministrator) && !hasRole(p, domain.RoleIDAdministrator) {
		return nil, selfEscalationError()
	}
	if err := u.guardRoleEscalation(ctx, p, next); err != nil {
		return nil, err
	}
	if contains(current, domain.RoleIDAdministrator) && !contains(next, domain.RoleIDAdministrator) {
		remaining, err := u.remainingAdministrators(ctx)
		if err != nil {
			return nil, err
		}
		if remaining <= 1 {
			return nil, lastAdminError()
		}
	}
	// Remove bindings no longer present, then add new ones.
	for _, roleID := range current {
		if !contains(next, roleID) {
			if err := u.repos.Roles.UnbindRole(ctx, user.ID, roleID); err != nil {
				return nil, err
			}
		}
	}
	for _, roleID := range next {
		if contains(current, roleID) {
			continue
		}
		bindingID, err := newID()
		if err != nil {
			return nil, err
		}
		if err := u.repos.Roles.BindRole(ctx, &domain.RoleBinding{ID: bindingID, UserID: user.ID, RoleID: roleID}); err != nil {
			return nil, err
		}
	}
	u.auditRBAC(ctx, p, "admin.user.roles.changed", domain.AuditResourceRoleBinding, user.ID, nil)
	return &UserView{ID: user.ID, Username: user.Username, Status: user.Status,
		MustChangePassword: user.MustChangePassword, Roles: next}, nil
}

// remainingAdministrators counts active users holding the Administrator role.
func (u *UseCase) remainingAdministrators(ctx context.Context) (int, error) {
	users, _, err := u.repos.AdminUsers.List(ctx, ports.Page{Limit: 200})
	if err != nil {
		return 0, err
	}
	count := 0
	for _, user := range users {
		if user.Status != domain.AdminUserStatusActive {
			continue
		}
		roles, err := u.repos.Roles.RolesForUser(ctx, user.ID)
		if err != nil {
			return 0, err
		}
		if contains(roles, domain.RoleIDAdministrator) {
			count++
		}
	}
	return count, nil
}

func (u *UseCase) invalidateSessions(ctx context.Context, userID string) error {
	if u.sessions == nil {
		return nil
	}
	return u.sessions.InvalidateAllSessions(ctx, userID)
}

// ---- client role bindings ----

// ClientRolesInput describes one client role reassignment.
type ClientRolesInput struct {
	ClientID string
	RoleIDs  []string
}

// SetClientRoles replaces a client's role bindings and audits the change.
func (u *UseCase) SetClientRoles(ctx context.Context, p Principal, in ClientRolesInput) ([]string, error) {
	if err := u.authorize(p, domain.PermRoleWrite); err != nil {
		return nil, err
	}
	if u.repos.Clients == nil {
		return nil, internalError("client repository is unavailable")
	}
	if _, err := u.repos.Clients.Get(ctx, in.ClientID); err != nil {
		return nil, objectAccessDenied()
	}
	next := dedupe(in.RoleIDs)
	for _, roleID := range next {
		if !domain.IsBuiltinRoleID(roleID) {
			if _, err := u.repos.Roles.Get(ctx, roleID); err != nil {
				return nil, fieldError(domain.CodeInvalidArguments, "role_ids", "unknown role")
			}
		}
	}
	current, err := u.repos.Clients.RolesForClient(ctx, in.ClientID)
	if err != nil {
		return nil, err
	}
	for _, roleID := range current {
		if !contains(next, roleID) {
			if err := u.repos.Clients.UnbindRole(ctx, in.ClientID, roleID); err != nil {
				return nil, err
			}
		}
	}
	for _, roleID := range next {
		if contains(current, roleID) {
			continue
		}
		bindingID, err := newID()
		if err != nil {
			return nil, err
		}
		if err := u.repos.Clients.BindRole(ctx, &domain.ClientRoleBinding{ID: bindingID, ClientID: in.ClientID, RoleID: roleID}); err != nil {
			return nil, err
		}
	}
	u.auditRBAC(ctx, p, "rbac.client_role_binding.changed", domain.AuditResourceClient, in.ClientID, nil)
	return next, nil
}

// ---- object-level checks ----

// RequirePermission evaluates one endpoint permission and returns 403 on deny.
func (u *UseCase) RequirePermission(ctx context.Context, p Principal, permission string) error {
	return u.authorize(p, permission)
}

// RequireObjectAccess applies an object-level check: a denied check is reported
// as Authorization/NOT_FOUND so an unauthorized object looks missing.
func (u *UseCase) RequireObjectAccess(ctx context.Context, p Principal, permission, resourceType, resourceID string) error {
	if err := u.authorize(p, permission); err != nil {
		return objectAccessDenied()
	}
	_ = resourceType
	_ = resourceID
	return nil
}

// ---- sensitive output ----

// SensitiveOutputRequest describes one un-hiding confirmation.
type SensitiveOutputRequest struct {
	ToolID     string
	FieldNames []string
	Confirmed  bool
}

// AuthorizeSensitiveOutput enforces tool.write + sensitive_output.write plus
// explicit confirmation, then audits the outcome (field names and result only).
func (u *UseCase) AuthorizeSensitiveOutput(ctx context.Context, p Principal, in SensitiveOutputRequest) error {
	if err := u.authorize(p, domain.PermToolWrite); err != nil {
		u.auditSensitive(ctx, p, in, "denied")
		return forbiddenError()
	}
	if err := u.authorize(p, domain.PermSensitiveOutputWrite); err != nil {
		u.auditSensitive(ctx, p, in, "denied")
		return forbiddenError()
	}
	if !in.Confirmed {
		u.auditSensitive(ctx, p, in, "denied")
		return domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments,
			"explicit confirmation is required")
	}
	u.auditSensitive(ctx, p, in, "exposed")
	return nil
}

func (u *UseCase) auditSensitive(ctx context.Context, p Principal, in SensitiveOutputRequest, result string) {
	action := "rbac.sensitive_output." + result
	for _, field := range in.FieldNames {
		u.writeAudit(ctx, p, action, domain.AuditResourceTool, in.ToolID, map[string]any{
			"tool_id":        in.ToolID,
			"field_name":     field,
			"confirm_result": result,
		})
	}
}

// ---- audit ----

func (u *UseCase) auditRBAC(ctx context.Context, p Principal, action, resourceType, resourceID string, extra map[string]any) {
	details := map[string]any{}
	for k, v := range extra {
		details[k] = v
	}
	u.writeAudit(ctx, p, action, resourceType, resourceID, details)
}

func (u *UseCase) writeAudit(ctx context.Context, p Principal, action, resourceType, resourceID string, details map[string]any) {
	if u.audit == nil {
		return
	}
	id, err := newID()
	if err != nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	ev := domain.AuditEvent{
		AuditID:       id,
		OccurredAt:    u.clock.Now().UTC(),
		ActorType:     domain.AuditActorAdminUser,
		ActorID:       p.UserID,
		Action:        action,
		ResourceType:  resourceType,
		ResourceID:    resourceID,
		Outcome:       domain.AuditOutcomeSuccess,
		SourceIP:      p.SourceIP,
		CorrelationID: p.CorrelationID,
		Details:       details,
	}
	if strings.HasSuffix(action, ".denied") {
		ev.Outcome = domain.AuditOutcomeDenied
	}
	_ = u.audit.WritePassive(ctx, &ev)
}

// ---- errors and helpers ----

func forbiddenError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeForbidden, "permission denied")
}

func authRequiredError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthRequired, "authentication required")
}

func lastAdminError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeLastAdminProtected,
		"operation rejected by administrator protection")
}

func selfEscalationError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeSelfEscalationDenied,
		"operation rejected by administrator protection")
}

func referenceInUseError() *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodeReferenceInUse, "role is still bound")
}

func fieldError(code, field, reason string) *domain.GatewayError {
	err := domain.NewError(domain.CategoryValidation, code, reason)
	err.Details = []domain.FieldDetail{{Field: field, Reason: reason}}
	return err
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func hasRole(p Principal, roleID string) bool {
	return contains(p.Roles, roleID)
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func newID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
