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
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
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
