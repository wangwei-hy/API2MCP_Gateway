package rbac

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---- fakes ----

type memRoles struct {
	mu     sync.Mutex
	roles  map[string]*domain.Role
	byName map[string]string
	binds  map[string][]string
}

func newMemRoles() *memRoles {
	m := &memRoles{roles: map[string]*domain.Role{}, byName: map[string]string{}, binds: map[string][]string{}}
	for _, id := range domain.BuiltinRoleIDs() {
		name, _ := domain.BuiltinRoleName(id)
		perms, _ := domain.BuiltinRolePermissions(id)
		m.roles[id] = &domain.Role{ID: id, Name: name, Builtin: true, Permissions: perms}
		m.byName[name] = id
	}
	return m
}
func (m *memRoles) Create(_ context.Context, r *domain.Role) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clone := *r
	m.roles[r.ID] = &clone
	m.byName[r.Name] = r.ID
	return nil
}
func (m *memRoles) Get(_ context.Context, id string) (*domain.Role, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.roles[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *r
	return &clone, nil
}
func (m *memRoles) GetByName(_ context.Context, name string) (*domain.Role, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byName[name]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *m.roles[id]
	return &clone, nil
}
func (m *memRoles) List(context.Context) ([]domain.Role, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Role, 0, len(m.roles))
	for _, r := range m.roles {
		out = append(out, *r)
	}
	return out, nil
}
func (m *memRoles) UpdatePermissionSet(_ context.Context, id string, perms []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.roles[id]
	if !ok {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	r.Permissions = append([]string(nil), perms...)
	return nil
}
func (m *memRoles) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.roles, id)
	return nil
}
func (m *memRoles) PermissionKeys(context.Context) ([]string, error) {
	return domain.AllPermissionKeys(), nil
}
func (m *memRoles) RolesForUser(_ context.Context, uid string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.binds[uid]...), nil
}
func (m *memRoles) BindRole(_ context.Context, b *domain.RoleBinding) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.binds[b.UserID] = append(m.binds[b.UserID], b.RoleID)
	return nil
}
func (m *memRoles) UnbindRole(_ context.Context, uid, rid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.binds[uid][:0]
	for _, r := range m.binds[uid] {
		if r != rid {
			out = append(out, r)
		}
	}
	m.binds[uid] = out
	return nil
}

type memUsers struct {
	mu    sync.Mutex
	byID  map[string]*domain.AdminUser
	order []string
}

func newMemUsers() *memUsers {
	return &memUsers{byID: map[string]*domain.AdminUser{}}
}
func (m *memUsers) Create(_ context.Context, u *domain.AdminUser) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clone := *u
	m.byID[u.ID] = &clone
	m.order = append(m.order, u.ID)
	return nil
}
func (m *memUsers) Get(_ context.Context, id string) (*domain.AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *u
	return &clone, nil
}
func (m *memUsers) GetByUsername(context.Context, string) (*domain.AdminUser, error) {
	return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
}
func (m *memUsers) List(context.Context, ports.Page) ([]domain.AdminUser, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.AdminUser, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, *m.byID[id])
	}
	return out, len(out), nil
}
func (m *memUsers) Update(_ context.Context, u *domain.AdminUser) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clone := *u
	m.byID[u.ID] = &clone
	return nil
}
func (m *memUsers) Delete(context.Context, string) error { return nil }
func (m *memUsers) CountActiveAdministrators(context.Context) (int, error) {
	return len(m.byID), nil
}

type stubHasher struct{}

func (stubHasher) Hash(_ context.Context, p string) (string, error) { return "HASH:" + p, nil }
func (stubHasher) Verify(_ context.Context, h, p string) (bool, error) {
	return h == "HASH:"+p, nil
}

type fakeAudit struct {
	mu     sync.Mutex
	events []domain.AuditEvent
}

func (a *fakeAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, *e)
	return nil
}
func (a *fakeAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, *e)
	return nil
}
func (a *fakeAudit) find(action string) []domain.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []domain.AuditEvent
	for _, e := range a.events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

type fixedClock struct{}

func (fixedClock) Now() time.Time { return time.Unix(1797811200, 0).UTC() }

type fakeInvalidator struct{ ids []string }

func (f *fakeInvalidator) InvalidateAllSessions(_ context.Context, id string) error {
	f.ids = append(f.ids, id)
	return nil
}

func newUC(t *testing.T) (*UseCase, *memRoles, *memUsers, *fakeAudit, *fakeInvalidator) {
	t.Helper()
	roles := newMemRoles()
	users := newMemUsers()
	audit := &fakeAudit{}
	inv := &fakeInvalidator{}
	uc, err := New(Options{
		Repository: ports.Repositories{AdminUsers: users, Roles: roles},
		Hasher:     stubHasher{},
		Audit:      audit,
		Clock:      fixedClock{},
		Sessions:   inv,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return uc, roles, users, audit, inv
}

func adminPrincipal(id string) Principal {
	perms, _ := domain.BuiltinRolePermissions(domain.RoleIDAdministrator)
	return Principal{UserID: id, Roles: []string{domain.RoleIDAdministrator}, Perms: perms}
}

func TestBuiltinRolesAreReadOnly(t *testing.T) {
	uc, _, _, _, _ := newUC(t)
	p := adminPrincipal("adm-1")
	// Cannot update a builtin role's permissions.
	_, err := uc.UpdateRole(context.Background(), p, UpdateRoleInput{RoleID: domain.RoleIDAuditor, Permissions: []string{domain.PermUserWrite}})
	if err == nil {
		t.Fatal("builtin role update must be rejected")
	}
	// Cannot delete a builtin role.
	if err := uc.DeleteRole(context.Background(), p, domain.RoleIDAdministrator); err == nil {
		t.Fatal("builtin role delete must be rejected")
	}
}

func TestCustomRoleCRUD(t *testing.T) {
	uc, _, _, audit, _ := newUC(t)
	p := adminPrincipal("adm-1")
	created, err := uc.CreateRole(context.Background(), p, CreateRoleInput{Name: "audit-reader", Permissions: []string{domain.PermAuditRead}})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if created.Builtin {
		t.Fatal("custom role must not be builtin")
	}
	// Unknown permission key rejected.
	if _, err := uc.CreateRole(context.Background(), p, CreateRoleInput{Name: "bad", Permissions: []string{"not.a.perm"}}); err == nil {
		t.Fatal("unknown permission key must be rejected")
	}
	// Update changes permissions.
	updated, err := uc.UpdateRole(context.Background(), p, UpdateRoleInput{RoleID: created.ID, Permissions: []string{domain.PermAuditRead, domain.PermToolRead}})
	if err != nil {
		t.Fatalf("UpdateRole: %v", err)
	}
	if len(updated.Permissions) != 2 {
		t.Fatalf("permissions = %v", updated.Permissions)
	}
	// Bind the role to a user, then deleting it is REFERENCE_IN_USE.
	user, _ := uc.CreateUser(context.Background(), p, CreateUserInput{Username: "u1", Password: "pw", RoleIDs: []string{domain.RoleIDAuditor}})
	if _, err := uc.AssignRoles(context.Background(), p, AssignRolesInput{UserID: user.ID, RoleIDs: []string{domain.RoleIDAuditor, created.ID}}); err != nil {
		t.Fatalf("AssignRoles: %v", err)
	}
	if err := uc.DeleteRole(context.Background(), p, created.ID); !domain.HasCode(err, domain.CodeReferenceInUse) {
		t.Fatalf("bound role delete err = %v, want REFERENCE_IN_USE", err)
	}
	if len(audit.find("rbac.role.created")) != 1 || len(audit.find("rbac.permission.updated")) != 1 {
		t.Fatal("expected role/permission audits")
	}
}

func TestPermissionCatalogMatchesSingleSource(t *testing.T) {
	uc, _, _, _, _ := newUC(t)
	cat, err := uc.Permissions(context.Background(), adminPrincipal("adm-1"))
	if err != nil {
		t.Fatalf("Permissions: %v", err)
	}
	if len(cat.Keys) != len(domain.AllPermissionKeys()) {
		t.Fatalf("catalog keys = %d, want %d", len(cat.Keys), len(domain.AllPermissionKeys()))
	}
	if len(cat.BuiltinMatrix) != 5 {
		t.Fatalf("builtin matrix entries = %d, want 5", len(cat.BuiltinMatrix))
	}
	// Administrator has every key.
	if len(cat.BuiltinMatrix[domain.RoleIDAdministrator]) < len(cat.Keys) {
		t.Fatal("Administrator must hold every permission key")
	}
}

func TestDefaultDenyAndForbidden(t *testing.T) {
	uc, _, _, _, _ := newUC(t)
	// No roles / no permissions -> 403.
	auditorPerms, _ := domain.BuiltinRolePermissions(domain.RoleIDAuditor)
	p := Principal{UserID: "adm-2", Roles: []string{domain.RoleIDAuditor}, Perms: auditorPerms}
	_, err := uc.CreateRole(context.Background(), p, CreateRoleInput{Name: "x", Permissions: []string{domain.PermAuditRead}})
	if !domain.HasCode(err, domain.CodeForbidden) {
		t.Fatalf("err = %v, want FORBIDDEN", err)
	}
}

func TestLastAdministratorProtection(t *testing.T) {
	uc, _, _, _, inv := newUC(t)
	p := adminPrincipal("adm-1")
	first, _ := uc.CreateUser(context.Background(), p, CreateUserInput{Username: "root", Password: "pw", RoleIDs: []string{domain.RoleIDAdministrator}})
	// Only one administrator exists: disabling it is refused.
	if _, err := uc.SetUserStatus(context.Background(), p, UserStatusInput{UserID: first.ID, Enable: false}); !domain.HasCode(err, domain.CodeLastAdminProtected) {
		t.Fatalf("disable last admin err = %v, want LAST_ADMIN_PROTECTED", err)
	}
	// Removing its Administrator role is refused.
	if _, err := uc.AssignRoles(context.Background(), p, AssignRolesInput{UserID: first.ID, RoleIDs: []string{domain.RoleIDAuditor}}); !domain.HasCode(err, domain.CodeLastAdminProtected) {
		t.Fatalf("demote last admin err = %v, want LAST_ADMIN_PROTECTED", err)
	}
	// Add a second administrator, then disabling the first is allowed.
	second, _ := uc.CreateUser(context.Background(), p, CreateUserInput{Username: "root2", Password: "pw", RoleIDs: []string{domain.RoleIDAdministrator}})
	if _, err := uc.SetUserStatus(context.Background(), p, UserStatusInput{UserID: first.ID, Enable: false}); err != nil {
		t.Fatalf("disable with 2 admins: %v", err)
	}
	if len(inv.ids) != 1 {
		t.Fatalf("expected one session invalidation, got %v", inv.ids)
	}
	_ = second
}

func TestSelfEscalationDenied(t *testing.T) {
	uc, _, _, _, _ := newUC(t)
	// A non-administrator cannot grant the Administrator role.
	designerPerms, _ := domain.BuiltinRolePermissions(domain.RoleIDAPIDesigner)
	p := Principal{UserID: "adm-3", Roles: []string{domain.RoleIDAPIDesigner}, Perms: designerPerms}
	if _, err := uc.CreateUser(context.Background(), p, CreateUserInput{Username: "x", Password: "pw", RoleIDs: []string{domain.RoleIDAdministrator}}); err == nil {
		t.Fatal("non-administrator must not grant Administrator")
	}
	// Even an Administrator cannot grant a role carrying permissions it lacks.
	auditor := adminPrincipal("adm-1")
	auditor.Perms = []string{domain.PermRoleRead, domain.PermRoleWrite, domain.PermUserRead, domain.PermUserWrite}
	if _, err := uc.CreateUser(context.Background(), auditor, CreateUserInput{Username: "y", Password: "pw", RoleIDs: []string{domain.RoleIDAdministrator}}); !domain.HasCode(err, domain.CodeSelfEscalationDenied) {
		t.Fatalf("err = %v, want SELF_ESCALATION_DENIED", err)
	}
}

func TestResetPasswordBumpsVerAndInvalidates(t *testing.T) {
	uc, _, users, audit, inv := newUC(t)
	p := adminPrincipal("adm-1")
	user, _ := uc.CreateUser(context.Background(), p, CreateUserInput{Username: "u", Password: "pw", RoleIDs: []string{domain.RoleIDAuditor}})
	before := users.byID[user.ID]
	beforeVer := before.AuthVersion
	if err := uc.ResetPassword(context.Background(), p, ResetPasswordInput{UserID: user.ID, NewPassword: "newpw"}); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	after := users.byID[user.ID]
	if after.AuthVersion != beforeVer+1 {
		t.Fatalf("AuthVersion = %d, want %d", after.AuthVersion, beforeVer+1)
	}
	if !after.MustChangePassword {
		t.Fatal("reset must force a password change")
	}
	if len(inv.ids) != 1 {
		t.Fatal("reset must invalidate all sessions")
	}
	if len(audit.find("admin.password.reset")) != 1 {
		t.Fatal("expected admin.password.reset audit")
	}
}

func TestObjectLevelDeniedIsNotFound(t *testing.T) {
	uc, _, _, _, _ := newUC(t)
	auditorPerms, _ := domain.BuiltinRolePermissions(domain.RoleIDAuditor)
	p := Principal{UserID: "adm-4", Roles: []string{domain.RoleIDAuditor}, Perms: auditorPerms}
	err := uc.RequireObjectAccess(context.Background(), p, domain.PermUserWrite, "admin_user", "someone")
	if !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
	if cat, _ := domain.CategoryForFace(domain.FaceManagement, domain.CodeNotFound); cat != domain.CategoryAuthorization {
		t.Fatalf("NOT_FOUND category = %q, want Authorization", cat)
	}
}

func TestSensitiveOutputRequiresBothPermissionsAndConfirmation(t *testing.T) {
	uc, _, _, audit, _ := newUC(t)
	full := adminPrincipal("adm-1")
	// Success: both permissions + confirmation.
	if err := uc.AuthorizeSensitiveOutput(context.Background(), full, SensitiveOutputRequest{ToolID: "t1", FieldNames: []string{"secret"}, Confirmed: true}); err != nil {
		t.Fatalf("exposed should pass: %v", err)
	}
	if len(audit.find("rbac.sensitive_output.exposed")) != 1 {
		t.Fatal("expected exposed audit")
	}
	// Missing sensitive_output.write -> denied.
	onlyWrite := Principal{UserID: "adm-2", Roles: []string{domain.RoleIDAPIDesigner}, Perms: []string{domain.PermToolWrite}}
	if err := uc.AuthorizeSensitiveOutput(context.Background(), onlyWrite, SensitiveOutputRequest{ToolID: "t1", FieldNames: []string{"secret"}, Confirmed: true}); err == nil {
		t.Fatal("missing sensitive_output.write must be denied")
	}
	if len(audit.find("rbac.sensitive_output.denied")) == 0 {
		t.Fatal("expected denied audit")
	}
	// Confirmation missing -> denied.
	if err := uc.AuthorizeSensitiveOutput(context.Background(), full, SensitiveOutputRequest{ToolID: "t1", FieldNames: []string{"secret"}}); err == nil {
		t.Fatal("missing confirmation must be denied")
	}
	// Audit carries only the field name and result, never the value.
	for _, e := range audit.find("rbac.sensitive_output.exposed") {
		if _, ok := e.Details["field_value"]; ok {
			t.Fatal("sensitive audit must not carry field values")
		}
	}
}

func TestClientRoleBindingAudited(t *testing.T) {
	uc, _, _, audit, _ := newUC(t)
	uc.repos.Clients = &stubClients{ids: map[string]bool{"cli-1": true}}
	p := adminPrincipal("adm-1")
	roles, err := uc.SetClientRoles(context.Background(), p, ClientRolesInput{ClientID: "cli-1", RoleIDs: []string{domain.RoleIDAuditor}})
	if err != nil {
		t.Fatalf("SetClientRoles: %v", err)
	}
	if len(roles) != 1 || roles[0] != domain.RoleIDAuditor {
		t.Fatalf("roles = %v", roles)
	}
	if len(audit.find("rbac.client_role_binding.changed")) != 1 {
		t.Fatal("expected client role binding audit")
	}
}

type stubClients struct {
	ids   map[string]bool
	roles map[string][]string
}

func (s *stubClients) Create(context.Context, *domain.Client) error { return nil }
func (s *stubClients) Get(_ context.Context, id string) (*domain.Client, error) {
	if !s.ids[id] {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	return &domain.Client{ID: id, Status: "active"}, nil
}
func (s *stubClients) List(context.Context, ports.Page) ([]domain.Client, int, error) {
	return nil, 0, nil
}
func (s *stubClients) Update(context.Context, *domain.Client) error { return nil }
func (s *stubClients) Delete(context.Context, string) error         { return nil }
func (s *stubClients) RolesForClient(_ context.Context, id string) ([]string, error) {
	return append([]string(nil), s.roles[id]...), nil
}
func (s *stubClients) BindRole(_ context.Context, b *domain.ClientRoleBinding) error {
	if s.roles == nil {
		s.roles = map[string][]string{}
	}
	s.roles[b.ClientID] = append(s.roles[b.ClientID], b.RoleID)
	return nil
}
func (s *stubClients) UnbindRole(context.Context, string, string) error { return nil }
