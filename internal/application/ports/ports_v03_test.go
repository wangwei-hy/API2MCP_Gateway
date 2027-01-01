package ports_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Compile-time proof that every v0.3 port can be implemented without any
// adapter, Ent, HTTP or MCP dependency. Methods panic because the stubs are
// never invoked.
var (
	_ ports.AdminUserRepository                = (*stubAdminUsers)(nil)
	_ ports.AdminSessionRepository             = (*stubAdminSessions)(nil)
	_ ports.RoleRepository                     = (*stubRoles)(nil)
	_ ports.ClientRepository                   = (*stubClients)(nil)
	_ ports.ClientApiKeyRepository             = (*stubClientAPIKeys)(nil)
	_ ports.ClientJwtIdentityMappingRepository = (*stubClientJWTMappings)(nil)
	_ ports.ToolPolicyRepository               = (*stubToolPolicies)(nil)
	_ ports.CredentialRepository               = (*stubCredentials)(nil)
	_ ports.AuditEventRepository               = (*stubAuditEvents)(nil)

	_ ports.Clock            = (*stubClock)(nil)
	_ ports.PasswordHasher   = (*stubHasher)(nil)
	_ ports.TokenVerifier    = (*stubVerifier)(nil)
	_ ports.CredentialCipher = (*stubCipher)(nil)
	_ ports.SessionStore     = (*stubSessionStore)(nil)
	_ ports.LoginRateLimiter = (*stubLoginLimiter)(nil)
	_ ports.RateLimitCounter = (*stubRateLimitCounter)(nil)
	_ ports.AuditWriter      = (*stubAuditWriter)(nil)
	_ ports.Resolver         = (*stubResolver)(nil)
	_ ports.DialContext      = (*stubDialer)(nil)
)

type stubAdminUsers struct{}

func (*stubAdminUsers) Create(context.Context, *domain.AdminUser) error { panic("unused") }
func (*stubAdminUsers) Get(context.Context, string) (*domain.AdminUser, error) {
	panic("unused")
}
func (*stubAdminUsers) GetByUsername(context.Context, string) (*domain.AdminUser, error) {
	panic("unused")
}
func (*stubAdminUsers) List(context.Context, ports.Page) ([]domain.AdminUser, int, error) {
	panic("unused")
}
func (*stubAdminUsers) Update(context.Context, *domain.AdminUser) error { panic("unused") }
func (*stubAdminUsers) Delete(context.Context, string) error            { panic("unused") }
func (*stubAdminUsers) CountActiveAdministrators(context.Context) (int, error) {
	panic("unused")
}

type stubAdminSessions struct{}

func (*stubAdminSessions) Create(context.Context, *domain.AdminSession) error { panic("unused") }
func (*stubAdminSessions) GetByTokenHash(context.Context, string) (*domain.AdminSession, error) {
	panic("unused")
}
func (*stubAdminSessions) ListByUser(context.Context, string) ([]domain.AdminSession, error) {
	panic("unused")
}
func (*stubAdminSessions) Touch(context.Context, string, time.Time, time.Time) error {
	panic("unused")
}
func (*stubAdminSessions) Revoke(context.Context, string) error           { panic("unused") }
func (*stubAdminSessions) RevokeAllForUser(context.Context, string) error { panic("unused") }
func (*stubAdminSessions) DeleteExpired(context.Context, time.Time) error { panic("unused") }

type stubRoles struct{}

func (*stubRoles) Create(context.Context, *domain.Role) error        { panic("unused") }
func (*stubRoles) Get(context.Context, string) (*domain.Role, error) { panic("unused") }
func (*stubRoles) GetByName(context.Context, string) (*domain.Role, error) {
	panic("unused")
}
func (*stubRoles) List(context.Context) ([]domain.Role, error) { panic("unused") }
func (*stubRoles) UpdatePermissionSet(context.Context, string, []string) error {
	panic("unused")
}
func (*stubRoles) Delete(context.Context, string) error { panic("unused") }
func (*stubRoles) PermissionKeys(context.Context) ([]string, error) {
	panic("unused")
}
func (*stubRoles) RolesForUser(context.Context, string) ([]string, error) {
	panic("unused")
}
func (*stubRoles) BindRole(context.Context, *domain.RoleBinding) error { panic("unused") }
func (*stubRoles) UnbindRole(context.Context, string, string) error    { panic("unused") }

type stubClients struct{}

func (*stubClients) Create(context.Context, *domain.Client) error { panic("unused") }
func (*stubClients) Get(context.Context, string) (*domain.Client, error) {
	panic("unused")
}
func (*stubClients) List(context.Context, ports.Page) ([]domain.Client, int, error) {
	panic("unused")
}
func (*stubClients) Update(context.Context, *domain.Client) error { panic("unused") }
func (*stubClients) Delete(context.Context, string) error         { panic("unused") }
func (*stubClients) RolesForClient(context.Context, string) ([]string, error) {
	panic("unused")
}
func (*stubClients) BindRole(context.Context, *domain.ClientRoleBinding) error { panic("unused") }
func (*stubClients) UnbindRole(context.Context, string, string) error          { panic("unused") }

type stubClientAPIKeys struct{}

func (*stubClientAPIKeys) Create(context.Context, *domain.ClientApiKey) error { panic("unused") }
func (*stubClientAPIKeys) Get(context.Context, string) (*domain.ClientApiKey, error) {
	panic("unused")
}
func (*stubClientAPIKeys) GetByKeyHash(context.Context, string) (*domain.ClientApiKey, error) {
	panic("unused")
}
func (*stubClientAPIKeys) ListByClient(context.Context, string) ([]domain.ClientApiKey, error) {
	panic("unused")
}
func (*stubClientAPIKeys) UpdateStatus(context.Context, *domain.ClientApiKey) error {
	panic("unused")
}
func (*stubClientAPIKeys) UpdateKeyMaterial(context.Context, *domain.ClientApiKey) error {
	panic("unused")
}
func (*stubClientAPIKeys) FindPrefixes(context.Context, string) ([]domain.ClientApiKey, error) {
	panic("unused")
}
func (*stubClientAPIKeys) Delete(context.Context, string) error { panic("unused") }

type stubClientJWTMappings struct{}

func (*stubClientJWTMappings) Create(context.Context, *domain.ClientJwtIdentityMapping) error {
	panic("unused")
}
func (*stubClientJWTMappings) Get(context.Context, string) (*domain.ClientJwtIdentityMapping, error) {
	panic("unused")
}
func (*stubClientJWTMappings) GetBySubject(context.Context, string, string) (*domain.ClientJwtIdentityMapping, error) {
	panic("unused")
}
func (*stubClientJWTMappings) List(context.Context, ports.Page) ([]domain.ClientJwtIdentityMapping, int, error) {
	panic("unused")
}
func (*stubClientJWTMappings) ListByClient(context.Context, string) ([]domain.ClientJwtIdentityMapping, error) {
	panic("unused")
}
func (*stubClientJWTMappings) Update(context.Context, *domain.ClientJwtIdentityMapping) error {
	panic("unused")
}
func (*stubClientJWTMappings) Delete(context.Context, string) error { panic("unused") }

type stubToolPolicies struct{}

func (*stubToolPolicies) Create(context.Context, *domain.ToolPolicy) error { panic("unused") }
func (*stubToolPolicies) GetByTool(context.Context, string) (*domain.ToolPolicy, error) {
	panic("unused")
}
func (*stubToolPolicies) Update(context.Context, *domain.ToolPolicy) error { panic("unused") }
func (*stubToolPolicies) ListBySource(context.Context, domain.ToolPolicySource, ports.Page) ([]domain.ToolPolicy, int, error) {
	panic("unused")
}
func (*stubToolPolicies) Delete(context.Context, string) error { panic("unused") }

type stubCredentials struct{}

func (*stubCredentials) Create(context.Context, *domain.Credential) error { panic("unused") }
func (*stubCredentials) Get(context.Context, string) (*domain.Credential, error) {
	panic("unused")
}
func (*stubCredentials) List(context.Context, ports.Page) ([]domain.Credential, int, error) {
	panic("unused")
}
func (*stubCredentials) Update(context.Context, *domain.Credential) error { panic("unused") }
func (*stubCredentials) Delete(context.Context, string) error             { panic("unused") }
func (*stubCredentials) CreateVersion(context.Context, *domain.CredentialVersion) error {
	panic("unused")
}
func (*stubCredentials) GetActiveVersion(context.Context, string) (*domain.CredentialVersion, error) {
	panic("unused")
}
func (*stubCredentials) References(context.Context, string) ([]ports.Reference, error) {
	panic("unused")
}

type stubAuditEvents struct{}

func (*stubAuditEvents) Create(context.Context, *domain.AuditEvent) error { panic("unused") }
func (*stubAuditEvents) List(context.Context, ports.AuditQuery, ports.Page) ([]domain.AuditEvent, int, error) {
	panic("unused")
}

type stubClock struct{}

func (*stubClock) Now() time.Time { return time.Unix(0, 0).UTC() }

type stubHasher struct{}

func (*stubHasher) Hash(context.Context, string) (string, error) { panic("unused") }
func (*stubHasher) Verify(context.Context, string, string) (bool, error) {
	panic("unused")
}

type stubVerifier struct{}

func (*stubVerifier) Verify(context.Context, string) (ports.TokenClaims, error) {
	panic("unused")
}

type stubCipher struct{}

func (*stubCipher) Encrypt(context.Context, []byte, []byte) ([]byte, []byte, error) {
	panic("unused")
}
func (*stubCipher) Decrypt(context.Context, []byte, []byte, []byte) ([]byte, error) {
	panic("unused")
}

type stubSessionStore struct{}

func (*stubSessionStore) CreateSession(context.Context, string, time.Time) (ports.SessionTokens, error) {
	panic("unused")
}
func (*stubSessionStore) Resolve(context.Context, string) (*domain.AdminSession, error) {
	panic("unused")
}
func (*stubSessionStore) Revoke(context.Context, string) error { panic("unused") }

type stubLoginLimiter struct{}

func (*stubLoginLimiter) Allow(context.Context, string, string) (bool, time.Duration, error) {
	panic("unused")
}
func (*stubLoginLimiter) RecordFailure(context.Context, string, string) error { panic("unused") }
func (*stubLoginLimiter) Reset(context.Context, string, string) error         { panic("unused") }

type stubRateLimitCounter struct{}

func (*stubRateLimitCounter) Allow(context.Context, string, int, time.Duration) (ports.RateLimitResult, error) {
	panic("unused")
}

type stubAuditWriter struct{}

func (*stubAuditWriter) WriteCritical(context.Context, *domain.AuditEvent) error { panic("unused") }
func (*stubAuditWriter) WritePassive(context.Context, *domain.AuditEvent) error  { panic("unused") }

type stubResolver struct{}

func (*stubResolver) LookupHost(context.Context, string) ([]string, error) { panic("unused") }

type stubDialer struct{}

func (*stubDialer) DialContext(context.Context, string, string) (ports.Conn, error) {
	panic("unused")
}

// TestRepositoriesBundleV03Fields pins the Repositories bundle so a v0.3
// repository cannot be silently dropped. The bundle is consumed inside
// UnitOfWork, so no interface signature changed.
func TestRepositoriesBundleV03Fields(t *testing.T) {
	reposType := reflect.TypeOf(ports.Repositories{})
	want := map[string]reflect.Type{
		"AdminUsers":            reflect.TypeOf((*ports.AdminUserRepository)(nil)).Elem(),
		"AdminSessions":         reflect.TypeOf((*ports.AdminSessionRepository)(nil)).Elem(),
		"Roles":                 reflect.TypeOf((*ports.RoleRepository)(nil)).Elem(),
		"Clients":               reflect.TypeOf((*ports.ClientRepository)(nil)).Elem(),
		"ClientAPIKeys":         reflect.TypeOf((*ports.ClientApiKeyRepository)(nil)).Elem(),
		"ClientJWTIdentityMaps": reflect.TypeOf((*ports.ClientJwtIdentityMappingRepository)(nil)).Elem(),
		"ToolPolicies":          reflect.TypeOf((*ports.ToolPolicyRepository)(nil)).Elem(),
		"Credentials":           reflect.TypeOf((*ports.CredentialRepository)(nil)).Elem(),
		"AuditEvents":           reflect.TypeOf((*ports.AuditEventRepository)(nil)).Elem(),
	}
	for name, wantType := range want {
		f, ok := reposType.FieldByName(name)
		if !ok {
			t.Fatalf("ports.Repositories missing v0.3 field %s", name)
		}
		if f.Type != wantType {
			t.Fatalf("ports.Repositories.%s = %v, want %v", name, f.Type, wantType)
		}
	}
}

// TestAuditRepositoryIsInsertOnly enforces FR-0309-3: the audit port exposes
// no mutation path.
func TestAuditRepositoryIsInsertOnly(t *testing.T) {
	repo := reflect.TypeOf((*ports.AuditEventRepository)(nil)).Elem()
	for i := 0; i < repo.NumMethod(); i++ {
		switch repo.Method(i).Name {
		case "Create", "List":
		default:
			t.Fatalf("AuditEventRepository must only expose Create/List, found %s", repo.Method(i).Name)
		}
	}
}

// TestV03PortSignaturesAreNeutral applies the same neutral-package and
// context-first rules to every v0.3 port.
func TestV03PortSignaturesAreNeutral(t *testing.T) {
	interfaces := []reflect.Type{
		reflect.TypeOf((*ports.AdminUserRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.AdminSessionRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.RoleRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.ClientRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.ClientApiKeyRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.ClientJwtIdentityMappingRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.ToolPolicyRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.CredentialRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.AuditEventRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.PasswordHasher)(nil)).Elem(),
		reflect.TypeOf((*ports.TokenVerifier)(nil)).Elem(),
		reflect.TypeOf((*ports.CredentialCipher)(nil)).Elem(),
		reflect.TypeOf((*ports.SessionStore)(nil)).Elem(),
		reflect.TypeOf((*ports.LoginRateLimiter)(nil)).Elem(),
		reflect.TypeOf((*ports.RateLimitCounter)(nil)).Elem(),
		reflect.TypeOf((*ports.AuditWriter)(nil)).Elem(),
		reflect.TypeOf((*ports.Resolver)(nil)).Elem(),
		reflect.TypeOf((*ports.DialContext)(nil)).Elem(),
	}
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()

	for _, iface := range interfaces {
		for i := 0; i < iface.NumMethod(); i++ {
			method := iface.Method(i)
			if method.Type.NumIn() == 0 || method.Type.In(0) != ctxType {
				t.Errorf("%s.%s must take context.Context as first parameter", iface.Name(), method.Name)
			}
			for in := 0; in < method.Type.NumIn(); in++ {
				if pkg := method.Type.In(in).PkgPath(); pkg != "" {
					assertNeutralPackage(t, iface.Name()+"."+method.Name, pkg)
				}
			}
			for out := 0; out < method.Type.NumOut(); out++ {
				if pkg := method.Type.Out(out).PkgPath(); pkg != "" {
					assertNeutralPackage(t, iface.Name()+"."+method.Name, pkg)
				}
			}
		}
	}
}

// TestClockPortIsUTCInjectable pins G-08: Clock returns time.Time and has no
// other method, so a fake clock can drive every time-dependent decision.
func TestClockPortIsUTCInjectable(t *testing.T) {
	clockType := reflect.TypeOf((*ports.Clock)(nil)).Elem()
	if clockType.NumMethod() != 1 || clockType.Method(0).Name != "Now" {
		t.Fatalf("ports.Clock must expose exactly Now(); got %d methods", clockType.NumMethod())
	}
	now := clockType.Method(0).Type
	if now.NumIn() != 0 || now.NumOut() != 1 || now.Out(0) != reflect.TypeOf(time.Time{}) {
		t.Fatalf("ports.Clock.Now signature = %v, want func() time.Time", now)
	}
}

// TestSSRFPortsAreInjectable pins G-09 / PR-V03-08: Resolver and DialContext
// are standalone methods (no SSRF gadget leaks into the repository ports), so
// T-V03-11 can wire them without touching ports.go.
func TestSSRFPortsAreInjectable(t *testing.T) {
	resolver := reflect.TypeOf((*ports.Resolver)(nil)).Elem()
	lookup, ok := resolver.MethodByName("LookupHost")
	if !ok {
		t.Fatal("Resolver must expose LookupHost")
	}
	if lookup.Type.NumOut() != 2 || lookup.Type.Out(0) != reflect.TypeOf([]string(nil)) {
		t.Fatalf("Resolver.LookupHost signature = %v, want ([]string, error)", lookup.Type)
	}
	dialer := reflect.TypeOf((*ports.DialContext)(nil)).Elem()
	dial, ok := dialer.MethodByName("DialContext")
	if !ok {
		t.Fatal("DialContext must expose DialContext")
	}
	if dial.Type.In(0) != reflect.TypeOf((*context.Context)(nil)).Elem() {
		t.Fatalf("DialContext.DialContext first parameter = %v, want context.Context", dial.Type.In(0))
	}
	if _, ok := dialer.MethodByName("Resolve"); ok {
		t.Fatal("DialContext must not duplicate the Resolver surface")
	}

	var cfg ports.NetworkConfig
	if cfg.Guard != nil || cfg.Resolver != nil || cfg.Dialer != nil {
		t.Fatal("zero NetworkConfig must inject nothing")
	}
	_ = ports.NetworkConfig{Guard: (*stubGuard)(nil), Resolver: (*stubResolver)(nil), Dialer: (*stubDialer)(nil)}
}

type stubGuard struct{}

func (*stubGuard) Dial(context.Context, string, string) error { panic("unused") }
func (*stubGuard) Resolve(context.Context, string) error      { panic("unused") }

// TestV03PortValueTypesAreNeutral pins the neutral helper types.
func TestV03PortValueTypesAreNeutral(t *testing.T) {
	var _ ports.TokenClaims = ports.TokenClaims{Issuer: "i", Audience: []string{"a"}, Subject: "s", KeyID: "k", Version: 1}
	var _ ports.SessionTokens = ports.SessionTokens{SessionToken: "s", CSRFToken: "c"}
	var _ ports.RateLimitResult = ports.RateLimitResult{Allowed: true, Count: 1, Limit: 120, WindowStart: time.Unix(0, 0), WindowEnd: time.Unix(60, 0), RetryAfter: time.Second}
	var _ ports.AuditQuery = ports.AuditQuery{ActorType: domain.AuditActorClient, Action: "tool.published", Outcome: domain.AuditOutcomeSuccess,
		From: nil, To: nil, ActorID: "c", ResourceType: "tool", ResourceID: "t", Test: nil}
}

var _ = strings.TrimSpace
