// 真实 PostgreSQL 集成测试（CR-V03-0006）：验证 v0.3 写入路径在真实 PG 的
// NOT NULL 主键约束下可用 —— toolPolicyRepository.Create / credentialRepository.CreateVersion
// 必须为 id 赋值并成功持久化。
//
// DSN 仅来自 TEST_DATABASE_URL 环境变量（沿用 cmd/gateway/main_test.go 约定：
// 未设置即失败，不得跳过）。

package ent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	entgo "entgo.io/ent/dialect/sql"
	_ "github.com/lib/pq"

	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/credentialversion"
	"github.com/api2mcp/gateway/ent/toolpolicy"
	"github.com/api2mcp/gateway/internal/application/audit"
	"github.com/api2mcp/gateway/internal/application/clientauth"
	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/service"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

// pgIntegrationClient opens a real PostgreSQL Ent client and applies the
// idempotent Ent migration. Tests fail (never skip) when TEST_DATABASE_URL is
// absent.
func pgIntegrationClient(t *testing.T) (*generated.Client, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is not set: the PostgreSQL integration tests require a real DSN (CR-V03-0006); without it they are BLOCKED, not passed")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		t.Fatalf("ping postgres: %v", err)
	}
	client := generated.NewClient(generated.Driver(entgo.OpenDB("postgres", db)))
	if err := Migrate(ctx, client); err != nil {
		_ = db.Close()
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = db.Close()
	})
	return client, db
}

// pgTestPrefix returns a per-test random lowercase hex prefix so rows created
// by one run never collide with existing data.
func pgTestPrefix(t *testing.T) string {
	t.Helper()
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("generate test prefix: %v", err)
	}
	return "pgtest-" + hex.EncodeToString(raw[:])
}

func TestPGToolPolicyCreateAndUpdate(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	toolID := prefix + "-tool"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM tool_policies WHERE tool_id = $1", toolID)
	})

	policy := domain.ToolPolicy{
		ToolID:                toolID,
		RiskLevel:             domain.RiskMedium,
		AllowRoles:            []string{},
		AllowClientIDs:        []string{},
		DenyClientIDs:         []string{},
		AllowAllAuthenticated: true,
		RateLimitPerMinute:    60,
		ConfirmationRequired:  false,
		PolicyVersion:         1,
		Source:                domain.ToolPolicySourceAdmin,
		UpdatedAt:             time.Now().UTC(),
	}
	if err := repos.ToolPolicies.Create(ctx, &policy); err != nil {
		t.Fatalf("ToolPolicies.Create = %v, want nil", err)
	}

	found, err := client.ToolPolicy.Query().
		Where(toolpolicy.ToolIDEQ(toolID)).
		Only(ctx)
	if err != nil {
		t.Fatalf("query tool_policies: %v", err)
	}
	assertRepoID(t, "tool_policies.id", found.ID)

	// Update must persist the version change on the existing row.
	policy.RiskLevel = domain.RiskHigh
	policy.PolicyVersion = 2
	policy.AllowAllAuthenticated = false
	if err := repos.ToolPolicies.Update(ctx, &policy); err != nil {
		t.Fatalf("ToolPolicies.Update = %v, want nil", err)
	}
	updated, err := client.ToolPolicy.Query().
		Where(toolpolicy.ToolIDEQ(toolID)).
		Only(ctx)
	if err != nil {
		t.Fatalf("query tool_policies after update: %v", err)
	}
	if updated.PolicyVersion != 2 || updated.RiskLevel != string(domain.RiskHigh) {
		t.Fatalf("after update: policy_version=%d risk_level=%q, want 2/%q",
			updated.PolicyVersion, updated.RiskLevel, domain.RiskHigh)
	}
	if updated.ID != found.ID {
		t.Fatalf("update changed id: got %q, want %q", updated.ID, found.ID)
	}
}

func TestPGCredentialCreateAndCreateVersion(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	credID := prefix + "-cred"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM credential_versions WHERE credential_id = $1", credID)
		_, _ = db.ExecContext(ctx, "DELETE FROM credentials WHERE id = $1", credID)
	})

	now := time.Now().UTC()
	cred := domain.Credential{
		ID:            credID,
		Name:          prefix + "-name",
		Type:          domain.CredTypeAPIKey,
		HeaderName:    "X-API-Key",
		Status:        domain.CredentialStatusActive,
		ActiveVersion: 1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := repos.Credentials.Create(ctx, &cred); err != nil {
		t.Fatalf("Credentials.Create = %v, want nil", err)
	}

	version := domain.CredentialVersion{
		CredentialID: credID,
		Version:      1,
		Ciphertext:   []byte("ciphertext-bytes"),
		Nonce:        []byte("nonce-bytes"),
		CreatedAt:    now,
	}
	if err := repos.Credentials.CreateVersion(ctx, &version); err != nil {
		t.Fatalf("Credentials.CreateVersion = %v, want nil", err)
	}

	found, err := client.CredentialVersion.Query().
		Where(credentialversion.CredentialIDEQ(credID), credentialversion.VersionEQ(1)).
		Only(ctx)
	if err != nil {
		t.Fatalf("query credential_versions: %v", err)
	}
	assertRepoID(t, "credential_versions.id", found.ID)
}

type pgTestJWTVerifier struct{}

func (pgTestJWTVerifier) Verify(context.Context, string) (ports.TokenClaims, error) {
	return ports.TokenClaims{}, nil
}

type pgTestFailureLimiter struct{}

func (pgTestFailureLimiter) Allow(context.Context, string, string) (bool, time.Duration, error) {
	return true, 0, nil
}
func (pgTestFailureLimiter) RecordFailure(context.Context, string, string) error { return nil }
func (pgTestFailureLimiter) Reset(context.Context, string, string) error         { return nil }

func pgTestHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func TestPGAPIKeyRotationPersistsHashAndPrefix(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	clientID := prefix + "-client"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM client_api_keys WHERE client_id = $1", clientID)
		_, _ = db.ExecContext(ctx, "DELETE FROM clients WHERE id = $1", clientID)
	})

	now := time.Now().UTC()
	if err := repos.Clients.Create(ctx, &domain.Client{
		ID: clientID, Name: prefix + "-name", Status: "active", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Clients.Create = %v, want nil", err)
	}
	uc, err := clientauth.New(clientauth.Options{
		Repository: repos,
		JWT:        pgTestJWTVerifier{},
		Limiter:    pgTestFailureLimiter{},
	})
	if err != nil {
		t.Fatalf("clientauth.New = %v", err)
	}
	created, err := uc.CreateAPIKey(ctx, clientauth.CreateAPIKeyInput{ClientID: clientID, Name: prefix + "-key"})
	if err != nil {
		t.Fatalf("CreateAPIKey = %v, want nil", err)
	}
	oldHash := pgTestHash(created.APIKey)
	if _, err := repos.ClientAPIKeys.GetByKeyHash(ctx, oldHash); err != nil {
		t.Fatalf("GetByKeyHash(old) = %v, want nil", err)
	}

	rotated, err := uc.RotateAPIKey(ctx, created.ID, "", "")
	if err != nil {
		t.Fatalf("RotateAPIKey = %v, want nil", err)
	}
	if rotated.Rotation != 2 {
		t.Fatalf("rotated rotation = %d, want 2", rotated.Rotation)
	}
	newHash := pgTestHash(rotated.APIKey)
	if _, err := repos.ClientAPIKeys.GetByKeyHash(ctx, oldHash); err == nil {
		t.Fatal("GetByKeyHash(old) = nil, want old hash to stop resolving")
	} else if !domain.HasCode(err, domain.CodeNotFound) {
		t.Fatalf("GetByKeyHash(old) = %v, want NOT_FOUND", err)
	}
	got, err := repos.ClientAPIKeys.GetByKeyHash(ctx, newHash)
	if err != nil {
		t.Fatalf("GetByKeyHash(new) = %v, want nil", err)
	}
	if got.ID != created.ID {
		t.Fatalf("GetByKeyHash(new).ID = %q, want %q", got.ID, created.ID)
	}
	if got.Rotation != 2 {
		t.Fatalf("persisted rotation = %d, want 2", got.Rotation)
	}
	if got.Prefix != rotated.Prefix || got.Prefix != rotated.APIKey[:8] {
		t.Fatalf("persisted prefix = %q, want %q", got.Prefix, rotated.Prefix)
	}
	if got.Last4 != rotated.APIKey[len(rotated.APIKey)-4:] {
		t.Fatalf("persisted last4 = %q, want %q", got.Last4, rotated.APIKey[len(rotated.APIKey)-4:])
	}
}

func TestPGServiceActiveCredentialBindingPersists(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	serviceID := prefix + "-svc"
	credID := prefix + "-cred"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM api_services WHERE id = $1", serviceID)
	})

	now := time.Now().UTC()
	if err := repos.Services.Create(ctx, &domain.ApiService{
		ID: serviceID, Name: prefix + "-name", BaseURL: "https://example.invalid",
		Status: domain.ServiceStatusActive, Tags: []string{}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Services.Create = %v, want nil", err)
	}
	svc, err := repos.Services.Get(ctx, serviceID)
	if err != nil {
		t.Fatalf("Services.Get = %v, want nil", err)
	}
	if svc.ActiveCredentialID != nil {
		t.Fatalf("initial ActiveCredentialID = %v, want nil", *svc.ActiveCredentialID)
	}
	bound := credID
	svc.ActiveCredentialID = &bound
	if err := repos.Services.UpdateActiveCredential(ctx, svc); err != nil {
		t.Fatalf("Services.UpdateActiveCredential(bind) = %v, want nil", err)
	}
	got, err := repos.Services.Get(ctx, serviceID)
	if err != nil {
		t.Fatalf("Services.Get after bind = %v, want nil", err)
	}
	if got.ActiveCredentialID == nil || *got.ActiveCredentialID != credID {
		t.Fatalf("ActiveCredentialID after bind = %v, want %q", got.ActiveCredentialID, credID)
	}
	got.ActiveCredentialID = nil
	if err := repos.Services.UpdateActiveCredential(ctx, got); err != nil {
		t.Fatalf("Services.UpdateActiveCredential(unbind) = %v, want nil", err)
	}
	got, err = repos.Services.Get(ctx, serviceID)
	if err != nil {
		t.Fatalf("Services.Get after unbind = %v, want nil", err)
	}
	if got.ActiveCredentialID != nil {
		t.Fatalf("ActiveCredentialID after unbind = %v, want nil", *got.ActiveCredentialID)
	}
}

func TestPGAPIKeyStatusUpdatePreservesKeyMaterial(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	clientID := prefix + "-client"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM client_api_keys WHERE client_id = $1", clientID)
		_, _ = db.ExecContext(ctx, "DELETE FROM clients WHERE id = $1", clientID)
	})

	now := time.Now().UTC()
	if err := repos.Clients.Create(ctx, &domain.Client{
		ID: clientID, Name: prefix + "-name", Status: "active", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Clients.Create = %v, want nil", err)
	}
	uc, err := clientauth.New(clientauth.Options{
		Repository: repos,
		JWT:        pgTestJWTVerifier{},
		Limiter:    pgTestFailureLimiter{},
	})
	if err != nil {
		t.Fatalf("clientauth.New = %v", err)
	}
	created, err := uc.CreateAPIKey(ctx, clientauth.CreateAPIKeyInput{ClientID: clientID, Name: prefix + "-key"})
	if err != nil {
		t.Fatalf("CreateAPIKey = %v, want nil", err)
	}
	oldHash := pgTestHash(created.APIKey)
	rotated, err := uc.RotateAPIKey(ctx, created.ID, "", "")
	if err != nil {
		t.Fatalf("RotateAPIKey = %v, want nil", err)
	}
	newHash := pgTestHash(rotated.APIKey)

	if err := uc.SetAPIKeyStatus(ctx, created.ID, false, "127.0.0.1", prefix+"-disable"); err != nil {
		t.Fatalf("SetAPIKeyStatus(false) = %v, want nil", err)
	}
	if _, err := repos.ClientAPIKeys.GetByKeyHash(ctx, oldHash); err == nil {
		t.Fatal("old hash resolved after status update, want NOT_FOUND")
	}
	got, err := repos.ClientAPIKeys.GetByKeyHash(ctx, newHash)
	if err != nil {
		t.Fatalf("GetByKeyHash(new) after disable = %v, want nil", err)
	}
	if got.Status != domain.ClientApiKeyStatusDisabled {
		t.Fatalf("status after disable = %q, want %q", got.Status, domain.ClientApiKeyStatusDisabled)
	}
	if got.Prefix != rotated.Prefix || got.Last4 != rotated.Last4 || got.Rotation != rotated.Rotation {
		t.Fatalf("disable overwrote key material: %+v, want prefix=%q last4=%q rotation=%d",
			got, rotated.Prefix, rotated.Last4, rotated.Rotation)
	}

	if err := uc.SetAPIKeyStatus(ctx, created.ID, true, "127.0.0.1", prefix+"-enable"); err != nil {
		t.Fatalf("SetAPIKeyStatus(true) = %v, want nil", err)
	}
	got, err = repos.ClientAPIKeys.GetByKeyHash(ctx, newHash)
	if err != nil {
		t.Fatalf("GetByKeyHash(new) after enable = %v, want nil", err)
	}
	if got.Status != domain.ClientApiKeyStatusActive || got.Rotation != 2 ||
		got.Prefix != rotated.Prefix || got.Last4 != rotated.Last4 {
		t.Fatalf("enable overwrote key material: %+v", got)
	}
}

func TestPGServiceBindingSurvivesMetadataAndStatusUpdates(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	credID := prefix + "-cred"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM credentials WHERE id = $1", credID)
	})

	now := time.Now().UTC()
	if err := repos.Credentials.Create(ctx, &domain.Credential{
		ID: credID, Name: prefix + "-cred-name", Type: domain.CredTypeAPIKey,
		HeaderName: "X-API-Key", Status: domain.CredentialStatusActive,
		ActiveVersion: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Credentials.Create = %v, want nil", err)
	}
	uc, err := service.NewUseCase(repos, nil)
	if err != nil {
		t.Fatalf("service.NewUseCase = %v", err)
	}
	svc, err := uc.Create(ctx, service.ServiceCreateInput{
		Name: prefix + "-svc", BaseURL: "https://example.invalid",
	})
	if err != nil {
		t.Fatalf("service.Create = %v, want nil", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM api_services WHERE id = $1", svc.ID)
	})

	bound, err := uc.BindCredential(ctx, service.BindCredentialInput{ServiceID: svc.ID, CredentialID: credID})
	if err != nil {
		t.Fatalf("BindCredential = %v, want nil", err)
	}
	if bound.ActiveCredentialID == nil || *bound.ActiveCredentialID != credID {
		t.Fatalf("bound ActiveCredentialID = %v, want %q", bound.ActiveCredentialID, credID)
	}

	if err := uc.Update(ctx, service.ServiceUpdateInput{
		ID: svc.ID, Name: prefix + "-renamed", Description: "updated", BaseURL: "https://example.invalid",
	}); err != nil {
		t.Fatalf("service.Update = %v, want nil", err)
	}
	if err := uc.Disable(ctx, svc.ID); err != nil {
		t.Fatalf("service.Disable = %v, want nil", err)
	}
	if err := uc.Enable(ctx, svc.ID); err != nil {
		t.Fatalf("service.Enable = %v, want nil", err)
	}
	got, err := uc.Get(ctx, svc.ID)
	if err != nil {
		t.Fatalf("service.Get = %v, want nil", err)
	}
	if got.Name != prefix+"-renamed" || got.Description != "updated" ||
		got.Status != domain.ServiceStatusActive {
		t.Fatalf("metadata/status not updated: %+v", got)
	}
	if got.ActiveCredentialID == nil || *got.ActiveCredentialID != credID {
		t.Fatalf("ActiveCredentialID after update/disable/enable = %v, want %q", got.ActiveCredentialID, credID)
	}

	unbound, err := uc.UnbindCredential(ctx, svc.ID)
	if err != nil {
		t.Fatalf("UnbindCredential = %v, want nil", err)
	}
	if unbound.ActiveCredentialID != nil {
		t.Fatalf("unbound ActiveCredentialID = %v, want nil", *unbound.ActiveCredentialID)
	}
	got, err = uc.Get(ctx, svc.ID)
	if err != nil {
		t.Fatalf("service.Get after unbind = %v, want nil", err)
	}
	if got.ActiveCredentialID != nil {
		t.Fatalf("ActiveCredentialID after unbind = %v, want nil", *got.ActiveCredentialID)
	}
}

type pgAuditRow struct {
	action               string
	test                 bool
	actorType            string
	actorID              string
	sourceIP             string
	correlationID        string
	reasonCode           string
	policyVersion        sql.NullInt64
	confirmationRequired sql.NullBool
	toolID               sql.NullString
}

func pgQueryAuditEvent(t *testing.T, db *sql.DB, resourceID, action string) pgAuditRow {
	t.Helper()
	var r pgAuditRow
	err := db.QueryRowContext(context.Background(),
		`SELECT action, test, actor_type, actor_id, source_ip, correlation_id,
		        policy_version, confirmation_required, reason_code, details->>'tool_id'
		   FROM audit_events
		  WHERE resource_id = $1 AND action = $2`, resourceID, action).
		Scan(&r.action, &r.test, &r.actorType, &r.actorID, &r.sourceIP, &r.correlationID,
			&r.policyVersion, &r.confirmationRequired, &r.reasonCode, &r.toolID)
	if err != nil {
		t.Fatalf("query audit_events(%s,%s): %v", resourceID, action, err)
	}
	return r
}

func TestPGTestbenchAuditPersists(t *testing.T) {
	client, db := pgIntegrationClient(t)
	ctx := context.Background()
	repos := NewRepositories(client)
	prefix := pgTestPrefix(t)
	adminID := prefix + "-admin"
	allowTool := prefix + "-allow"
	invalidTool := prefix + "-invalid"
	missingTool := prefix + "-missing"

	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DELETE FROM audit_events WHERE actor_id = $1", adminID)
		_, _ = db.ExecContext(ctx, "DELETE FROM tool_policies WHERE tool_id = $1", allowTool)
		_, _ = db.ExecContext(ctx, "DELETE FROM tool_policies WHERE tool_id = $1", invalidTool)
	})

	writer, err := audit.NewWriter(repos.AuditEvents, audit.Options{Redactor: redact.Containment{}})
	if err != nil {
		t.Fatalf("audit.NewWriter = %v", err)
	}
	uc, err := policy.New(policy.Options{Policies: repos.ToolPolicies, Audit: writer})
	if err != nil {
		t.Fatalf("policy.New = %v", err)
	}

	now := time.Now().UTC()
	valid := domain.ToolPolicy{
		ToolID: allowTool, RiskLevel: domain.RiskMedium,
		AllowRoles: []string{}, AllowClientIDs: []string{}, DenyClientIDs: []string{},
		AllowAllAuthenticated: true, RateLimitPerMinute: 60, ConfirmationRequired: true,
		PolicyVersion: 2, Source: domain.ToolPolicySourceAdmin, UpdatedAt: now,
	}
	if err := repos.ToolPolicies.Create(ctx, &valid); err != nil {
		t.Fatalf("ToolPolicies.Create(valid) = %v, want nil", err)
	}
	invalid := domain.ToolPolicy{
		ToolID: invalidTool, RiskLevel: domain.RiskHigh,
		AllowRoles: []string{}, AllowClientIDs: []string{}, DenyClientIDs: []string{},
		AllowAllAuthenticated: true, RateLimitPerMinute: 60, ConfirmationRequired: false,
		PolicyVersion: 3, Source: domain.ToolPolicySourceAdmin, UpdatedAt: now,
	}
	if err := repos.ToolPolicies.Create(ctx, &invalid); err != nil {
		t.Fatalf("ToolPolicies.Create(invalid) = %v, want nil", err)
	}

	uc.AuditTestbenchAllow(ctx, adminID, allowTool, "127.0.0.1", "corr-allow", &valid)
	uc.AuditTestbenchInvalidDenied(ctx, adminID, invalidTool, "127.0.0.2", "corr-invalid")
	uc.AuditTestbenchInvalidDenied(ctx, adminID, missingTool, "127.0.0.3", "corr-missing")

	allow := pgQueryAuditEvent(t, db, allowTool, string(domain.AuditActionPolicyDecisionAllow))
	if !allow.test || allow.actorType != string(domain.AuditActorAdminUser) || allow.actorID != adminID ||
		allow.sourceIP != "127.0.0.1" || allow.correlationID != "corr-allow" ||
		!allow.policyVersion.Valid || allow.policyVersion.Int64 != 2 ||
		!allow.confirmationRequired.Valid || !allow.confirmationRequired.Bool ||
		allow.reasonCode != "" || !allow.toolID.Valid || allow.toolID.String != allowTool {
		t.Fatalf("allow audit row wrong: %+v", allow)
	}

	inv := pgQueryAuditEvent(t, db, invalidTool, string(domain.AuditActionPolicyInvalidDenied))
	if !inv.test || inv.actorType != string(domain.AuditActorAdminUser) || inv.actorID != adminID ||
		inv.sourceIP != "127.0.0.2" || inv.correlationID != "corr-invalid" ||
		!inv.policyVersion.Valid || inv.policyVersion.Int64 != 3 ||
		inv.confirmationRequired.Valid || inv.reasonCode != domain.ReasonPolicyInvalid ||
		!inv.toolID.Valid || inv.toolID.String != invalidTool {
		t.Fatalf("invalid audit row wrong: %+v", inv)
	}

	missing := pgQueryAuditEvent(t, db, missingTool, string(domain.AuditActionPolicyInvalidDenied))
	if !missing.test || missing.actorType != string(domain.AuditActorAdminUser) || missing.actorID != adminID ||
		missing.sourceIP != "127.0.0.3" || missing.correlationID != "corr-missing" ||
		missing.policyVersion.Valid || missing.confirmationRequired.Valid ||
		missing.reasonCode != domain.ReasonPolicyMissing ||
		!missing.toolID.Valid || missing.toolID.String != missingTool {
		t.Fatalf("missing audit row wrong: %+v", missing)
	}
}

// assertRepoID enforces the newRepoID format: 32 lowercase hex characters.
func assertRepoID(t *testing.T, label, id string) {
	t.Helper()
	if id == "" {
		t.Fatalf("%s is empty, want 32 hex characters", label)
	}
	if len(id) != 32 {
		t.Fatalf("%s = %q (len %d), want 32 hex characters", label, id, len(id))
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatalf("%s = %q is not valid hex: %v", label, id, err)
	}
}

// Ensure the repository implementations satisfy the ports used by the tests.
var _ ports.ToolPolicyRepository = (*toolPolicyRepository)(nil)
var _ ports.CredentialRepository = (*credentialRepository)(nil)
