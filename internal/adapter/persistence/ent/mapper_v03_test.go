package ent

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// TestAuditRepositoryIsInsertOnly pins FR-0309-3: the audit repository type
// exposes Create/List only, never Update/Delete.
func TestAuditRepositoryIsInsertOnly(t *testing.T) {
	typ := reflect.TypeOf(&auditEventRepository{})
	forbidden := []string{"Update", "Delete", "DeleteOne", "UpdateOne"}
	for _, name := range forbidden {
		if _, ok := typ.MethodByName(name); ok {
			t.Fatalf("auditEventRepository must not expose %s", name)
		}
	}
	for _, want := range []string{"Create", "List"} {
		if _, ok := typ.MethodByName(want); !ok {
			t.Fatalf("auditEventRepository must expose %s", want)
		}
	}
	// It satisfies the insert-only port.
	var _ ports.AuditEventRepository = (*auditEventRepository)(nil)
}

func TestAuditRepositoriesWithoutDBReturnUnavailable(t *testing.T) {
	repo := &auditEventRepository{}
	if err := repo.Create(context.Background(), &domain.AuditEvent{AuditID: "a"}); !errors.Is(err, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "")) &&
		!domain.HasCode(err, domain.CodeDatabaseUnavailable) {
		t.Fatalf("Create without db = %v, want DATABASE_UNAVAILABLE", err)
	}
	if _, _, err := repo.List(context.Background(), ports.AuditQuery{}, ports.Page{}); !domain.HasCode(err, domain.CodeDatabaseUnavailable) {
		t.Fatalf("List without db = %v, want DATABASE_UNAVAILABLE", err)
	}
}

// TestAuditEventMapperRoundTrip pins the domain↔Ent mapping including the
// audit_id storage key and the nullable confirmation_required / policy_version.
func TestAuditEventMapperRoundTrip(t *testing.T) {
	now := time.Unix(1797811200, 0).UTC()
	policyVersion := int64(7)
	confirmation := true
	ev := domain.AuditEvent{
		AuditID:              "aud-xyz",
		OccurredAt:           now,
		ActorType:            domain.AuditActorAdminUser,
		ActorID:              "adm-1",
		Action:               "tool.published",
		ResourceType:         domain.AuditResourceTool,
		ResourceID:           "tool-1",
		Outcome:              domain.AuditOutcomeSuccess,
		ReasonCode:           "",
		PolicyVersion:        &policyVersion,
		ConfirmationRequired: &confirmation,
		Test:                 true,
		SourceIP:             "127.0.0.1",
		UserAgent:            "ua",
		CorrelationID:        "corr-1",
		Details:              map[string]any{"tool_version": int64(3), "tool_id": "tool-1"},
	}
	row := auditEventToEnt(ev)
	if row.ID != ev.AuditID {
		t.Fatalf("id = %q, want audit id %q", row.ID, ev.AuditID)
	}
	back := auditEventFromEnt(row)
	if back.AuditID != ev.AuditID || !back.OccurredAt.Equal(now) ||
		back.ActorType != domain.AuditActorAdminUser || back.Outcome != domain.AuditOutcomeSuccess ||
		back.PolicyVersion == nil || *back.PolicyVersion != 7 ||
		back.ConfirmationRequired == nil || !*back.ConfirmationRequired || !back.Test {
		t.Fatalf("round trip mismatch: %+v", back)
	}
	if back.UserIdentity != nil {
		t.Fatal("user_identity must remain nil/N/A in v0.3")
	}
	if back.Details["tool_id"] != "tool-1" {
		t.Fatalf("details not preserved: %+v", back.Details)
	}
	// Nil pointers stay nil.
	row2 := auditEventToEnt(domain.AuditEvent{AuditID: "b"})
	if row2.PolicyVersion != nil || row2.ConfirmationRequired != nil {
		t.Fatal("nil optional pointers must stay nil")
	}
}

// TestV03MapperCoverage ensures every v0.3 entity has a from/to mapper (PR-V03-17).
func TestV03MapperCoverage(t *testing.T) {
	now := time.Unix(1797811200, 0).UTC()

	user := domain.AdminUser{ID: "u1", Username: "admin", PasswordHash: "h", Status: domain.AdminUserStatusActive,
		AuthVersion: 2, CreatedAt: now, UpdatedAt: now}
	if got := adminUserFromEnt(adminUserToEnt(user)); got.Username != "admin" || got.AuthVersion != 2 {
		t.Fatalf("admin user round trip: %+v", got)
	}

	sess := domain.AdminSession{ID: "s1", AdminUserID: "u1", TokenHash: "th", CSRFTokenHash: "ch",
		AbsoluteExpiresAt: now, IdleExpiresAt: now, LastSeenAt: now}
	if got := adminSessionFromEnt(adminSessionToEnt(sess)); got.TokenHash != "th" || got.AdminUserID != "u1" {
		t.Fatalf("admin session round trip: %+v", got)
	}

	role := domain.Role{ID: domain.RoleIDAdministrator, Name: "Administrator", Builtin: true,
		Permissions: []string{"tool.read", "tool.write"}}
	row := roleToEnt(role)
	if got := roleFromEnt(row, []string{"tool.read", "tool.write"}); got.Permissions[0] != "tool.read" || !got.Builtin {
		t.Fatalf("role round trip: %+v", got)
	}

	rb := domain.RoleBinding{ID: "rb1", UserID: "u1", RoleID: domain.RoleIDAdministrator}
	if got := roleBindingFromEnt(roleBindingToEnt(rb)); got.RoleID != domain.RoleIDAdministrator {
		t.Fatalf("role binding round trip: %+v", got)
	}

	client := domain.Client{ID: "c1", Name: "svc", Status: "active", CreatedAt: now, UpdatedAt: now}
	if got := clientFromEnt(clientToEnt(client)); got.Status != "active" || got.Name != "svc" {
		t.Fatalf("client round trip: %+v", got)
	}

	crb := domain.ClientRoleBinding{ID: "crb1", ClientID: "c1", RoleID: domain.RoleIDAuditor}
	if got := clientRoleBindingFromEnt(clientRoleBindingToEnt(crb)); got.ClientID != "c1" {
		t.Fatalf("client role binding round trip: %+v", got)
	}

	exp := now.Add(time.Hour)
	key := domain.ClientApiKey{ID: "k1", ClientID: "c1", Name: "k", Prefix: "pre", Last4: "0001",
		KeyHash: "hash", Status: domain.ClientApiKeyStatusActive, ExpiresAt: &exp, Rotation: 1}
	if got := clientAPIKeyFromEnt(clientAPIKeyToEnt(key)); got.KeyHash != "hash" || got.ExpiresAt == nil {
		t.Fatalf("api key round trip: %+v", got)
	}

	mapping := domain.ClientJwtIdentityMapping{ID: "m1", Issuer: "iss", Subject: "sub", ClientID: "c1"}
	if got := clientJWTMappingFromEnt(clientJWTMappingToEnt(mapping)); got.ConfigName != domain.DefaultClientJWTConfigName {
		t.Fatalf("mapping default config_name = %q", got.ConfigName)
	}

	policy := domain.MigrationDefaultToolPolicy("tool-1")
	policy.AllowRoles = []string{domain.RoleIDAuditor}
	if got := toolPolicyFromEnt(toolPolicyToEnt("tp1", policy)); got.AllowRoles[0] != domain.RoleIDAuditor || got.Source != domain.ToolPolicySourceMigration {
		t.Fatalf("tool policy round trip: %+v", got)
	}

	cred := domain.Credential{ID: "cr1", Name: "n", Type: domain.CredTypeBearer, Status: domain.CredentialStatusActive,
		ActiveVersion: 2, CreatedAt: now, UpdatedAt: now}
	if got := credentialFromEnt(credentialToEnt(cred)); got.Type != domain.CredTypeBearer || got.ActiveVersion != 2 {
		t.Fatalf("credential round trip: %+v", got)
	}

	version := domain.CredentialVersion{CredentialID: "cr1", Version: 2, Ciphertext: []byte{1, 2}, Nonce: []byte{3}, CreatedAt: now}
	if got := credentialVersionFromEnt(credentialVersionToEnt("cv1", version)); len(got.Ciphertext) != 2 || got.Version != 2 {
		t.Fatalf("credential version round trip: %+v", got)
	}

	svc := domain.ApiService{ID: "svc1", Name: "n", Status: domain.ServiceStatusActive, CreatedAt: now, UpdatedAt: now}
	credID := "cr1"
	svc.ActiveCredentialID = &credID
	if got := apiServiceFromEnt(apiServiceToEnt(svc)); got.ActiveCredentialID == nil || *got.ActiveCredentialID != "cr1" {
		t.Fatalf("api service active credential round trip: %+v", got)
	}
}

// TestGeneratedV03TypesExist guards against a schema regeneration dropping a
// mapped entity.
func TestGeneratedV03TypesExist(t *testing.T) {
	for name, v := range map[string]any{
		"AdminUser":                generated.AdminUser{},
		"AdminSession":             generated.AdminSession{},
		"Role":                     generated.Role{},
		"Permission":               generated.Permission{},
		"RoleBinding":              generated.RoleBinding{},
		"ClientIdentity":           generated.ClientIdentity{},
		"ClientRoleBinding":        generated.ClientRoleBinding{},
		"ClientApiKey":             generated.ClientApiKey{},
		"ClientJwtIdentityMapping": generated.ClientJwtIdentityMapping{},
		"ToolPolicy":               generated.ToolPolicy{},
		"Credential":               generated.Credential{},
		"CredentialVersion":        generated.CredentialVersion{},
		"AuditEvent":               generated.AuditEvent{},
	} {
		if reflect.TypeOf(v).Name() == "" {
			t.Fatalf("generated type %s missing", name)
		}
	}
}
