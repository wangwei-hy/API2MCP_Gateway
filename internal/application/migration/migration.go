// Package migration 实现 v0.3 启动期幂等迁移：预置权限/角色种子、引导管理员、
// v0.2 已发布 Tool 的默认 ToolPolicy 生成，以及迁移默认策略警示判定
// （REQ-0301 FR-0301-3、REQ-0307 FR-0307-10、domain-model-v0.3.md §4、T-V03-07）。
//
// 冻结语义：
//   - 全部步骤幂等：重复执行不重复插入、不重复写审计、不改变 policy_version；
//   - 种子与默认策略使用固定值，绝无默认口令或默认密钥；
//   - 无管理员且未提供引导账号 → 启动失败（fail-closed）；
//   - 引导管理员 must_change_password=true，写 admin.bootstrap 审计（关键写入）；
//   - 每个新生成的迁移默认策略写 policy.migration_default 审计（关键写入）；
//   - 存在 source=migration 策略时输出固定警示，复核为 source=admin 后停止。
//
// 本包只依赖 internal/domain、internal/application/ports 与标准库。

package migration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Errors returned by the migration.
var (
	// ErrNoAdministrator reports an empty administrator table with no
	// bootstrap credentials (fail-closed startup).
	ErrNoAdministrator = errors.New("migration: no administrator exists and no bootstrap credentials were provided")
	// ErrNilUnitOfWork reports a missing transaction boundary.
	ErrNilUnitOfWork = errors.New("migration: unit of work is required")
	// ErrNilPasswordHasher reports a missing password hasher for bootstrap.
	ErrNilPasswordHasher = errors.New("migration: password hasher is required for bootstrap")
	// ErrNilAuditWriter reports a missing critical audit writer.
	ErrNilAuditWriter = errors.New("migration: audit writer is required")
)

// Options configures the migration.
type Options struct {
	// BootstrapUsername / BootstrapPassword are read only when the database has
	// no administrator. Both empty means "no bootstrap" (valid only when an
	// administrator already exists).
	BootstrapUsername string
	BootstrapPassword string
	// Clock supplies timestamps.
	Clock ports.Clock
	// PasswordHasher turns the bootstrap password into an Argon2id hash.
	PasswordHasher ports.PasswordHasher
	// Audit is the critical audit writer. Core writes must be transactional.
	Audit ports.AuditWriter
}

// Result reports what the migration actually changed. All counts are 0 on a
// repeat run.
type Result struct {
	PermissionsSeeded    int
	RolesSeeded          int
	AdminBootstrapped    bool
	PoliciesMigrated     int
	MigrationPolicyCount int
}

// Migrator applies the v0.3 startup migration.
type Migrator struct {
	uow  ports.UnitOfWork
	opts Options
}

// New builds a Migrator. The UnitOfWork is required.
func New(uow ports.UnitOfWork, opts Options) (*Migrator, error) {
	if uow == nil {
		return nil, ErrNilUnitOfWork
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	return &Migrator{uow: uow, opts: opts}, nil
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// Run executes every migration step in one transaction and returns the
// summary. Any failure rolls back the whole migration.
func (m *Migrator) Run(ctx context.Context) (Result, error) {
	var result Result
	err := m.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Roles == nil || repos.AdminUsers == nil || repos.ToolPolicies == nil || repos.Tools == nil {
			return errors.New("migration: repository bundle is incomplete")
		}
		seeded, err := m.seedPermissionsAndRoles(ctx, repos)
		if err != nil {
			return err
		}
		result.PermissionsSeeded = seeded.permissions
		result.RolesSeeded = seeded.roles

		bootstrapped, err := m.bootstrapAdministrator(ctx, repos)
		if err != nil {
			return err
		}
		result.AdminBootstrapped = bootstrapped

		migrated, err := m.migrateDefaultPolicies(ctx, repos)
		if err != nil {
			return err
		}
		result.PoliciesMigrated = migrated
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	// Count remaining migration-default policies in a fresh read so the caller
	// can emit the fixed warning.
	count, err := m.CountMigrationPolicies(ctx)
	if err != nil {
		return Result{}, err
	}
	result.MigrationPolicyCount = count
	return result, nil
}

// CountMigrationPolicies counts Tools whose policy is still source=migration.
func (m *Migrator) CountMigrationPolicies(ctx context.Context) (int, error) {
	var total int
	err := m.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.ToolPolicies == nil {
			return errors.New("migration: tool policy repository is required")
		}
		count, total2, err := repos.ToolPolicies.ListBySource(ctx, domain.ToolPolicySourceMigration, ports.Page{Limit: 1})
		_ = count
		if err != nil {
			return err
		}
		total = total2
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

type seedCounts struct {
	permissions int
	roles       int
}

// builtinRoles defines the 5 frozen read-only roles and their permission sets
// (REQ-0304).
// seedPermissionsAndRoles inserts the permission dictionary and builtin roles
// idempotently. Both the dictionary and the builtin matrix come from the single
// authoritative source in internal/domain/permissions.go (T-V03-09).
func (m *Migrator) seedPermissionsAndRoles(ctx context.Context, repos ports.Repositories) (seedCounts, error) {
	var counts seedCounts
	if seeder, ok := repos.Roles.(interface {
		SeedPermissions(context.Context, []string) error
	}); ok {
		before, err := repos.Roles.PermissionKeys(ctx)
		if err != nil {
			return counts, err
		}
		if err := seeder.SeedPermissions(ctx, domain.AllPermissionKeys()); err != nil {
			return counts, err
		}
		counts.permissions = len(domain.AllPermissionKeys()) - len(before)
	}

	for _, roleID := range domain.BuiltinRoleIDs() {
		_, err := repos.Roles.Get(ctx, roleID)
		if err == nil {
			continue // already seeded
		}
		if !domain.HasCode(err, domain.CodeNotFound) {
			return counts, err
		}
		name, _ := domain.BuiltinRoleName(roleID)
		perms, _ := domain.BuiltinRolePermissions(roleID)
		if err := repos.Roles.Create(ctx, &domain.Role{
			ID:          roleID,
			Name:        name,
			Builtin:     true,
			Permissions: perms,
		}); err != nil {
			return counts, err
		}
		counts.roles++
	}
	return counts, nil
}

// bootstrapAdministrator creates the initial administrator only when the
// database is empty. It never creates a default account.
func (m *Migrator) bootstrapAdministrator(ctx context.Context, repos ports.Repositories) (bool, error) {
	users, total, err := repos.AdminUsers.List(ctx, ports.Page{Limit: 1})
	_ = users
	if err != nil {
		return false, err
	}
	if total > 0 {
		return false, nil
	}
	username := m.opts.BootstrapUsername
	password := m.opts.BootstrapPassword
	if username == "" || password == "" {
		return false, ErrNoAdministrator
	}
	if m.opts.PasswordHasher == nil {
		return false, ErrNilPasswordHasher
	}
	hash, err := m.opts.PasswordHasher.Hash(ctx, password)
	if err != nil {
		return false, err
	}
	now := m.opts.Clock.Now().UTC()
	id, err := randomID()
	if err != nil {
		return false, err
	}
	user := &domain.AdminUser{
		ID:                 id,
		Username:           username,
		PasswordHash:       hash,
		Status:             domain.AdminUserStatusActive,
		MustChangePassword: true,
		AuthVersion:        1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := repos.AdminUsers.Create(ctx, user); err != nil {
		return false, err
	}
	// Bind the Administrator role.
	bindingID, err := randomID()
	if err != nil {
		return false, err
	}
	if err := repos.Roles.BindRole(ctx, &domain.RoleBinding{
		ID: bindingID, UserID: id, RoleID: domain.RoleIDAdministrator,
	}); err != nil {
		return false, err
	}
	// Critical audit: admin.bootstrap (in the same transaction).
	if m.opts.Audit != nil {
		auditID, err := randomID()
		if err != nil {
			return false, err
		}
		ev := domain.AuditEvent{
			AuditID:      auditID,
			OccurredAt:   now,
			ActorType:    domain.AuditActorSystem,
			ActorID:      "system",
			Action:       "admin.bootstrap",
			ResourceType: domain.AuditResourceAdminUser,
			ResourceID:   id,
			Outcome:      domain.AuditOutcomeSuccess,
			SourceIP:     "",
			Details:      map[string]any{"actor_label": "bootstrap"},
		}
		if err := m.opts.Audit.WriteCritical(ctx, &ev); err != nil {
			return false, err
		}
	}
	return true, nil
}

// migrateDefaultPolicies generates the frozen v0.2 default ToolPolicy for each
// published Tool that has no policy yet. Existing policies (including
// source=admin) are never modified.
func (m *Migrator) migrateDefaultPolicies(ctx context.Context, repos ports.Repositories) (int, error) {
	migrated := 0
	// Iterate published Tool drafts through the ToolRepository.
	if repos.Tools == nil {
		return 0, errors.New("migration: tool repository is required")
	}
	page := ports.Page{Offset: 0, Limit: 200}
	for {
		drafts, total, err := repos.Tools.ListDrafts(ctx, ports.DraftFilter{Status: domain.ToolStatusPublished}, page)
		if err != nil {
			return migrated, err
		}
		if len(drafts) == 0 {
			break
		}
		for _, draft := range drafts {
			_, err := repos.ToolPolicies.GetByTool(ctx, draft.ID)
			if err == nil {
				continue // policy already exists (admin or migration); leave it
			}
			if !domain.HasCode(err, domain.CodeNotFound) {
				return migrated, err
			}
			now := m.opts.Clock.Now().UTC()
			policy := domain.MigrationDefaultToolPolicy(draft.ID)
			policy.UpdatedAt = now
			if err := repos.ToolPolicies.Create(ctx, &policy); err != nil {
				return migrated, err
			}
			migrated++
			if m.opts.Audit != nil {
				auditID, err := randomID()
				if err != nil {
					return migrated, err
				}
				ev := domain.AuditEvent{
					AuditID:       auditID,
					OccurredAt:    now,
					ActorType:     domain.AuditActorSystem,
					ActorID:       "system",
					Action:        "policy.migration_default",
					ResourceType:  domain.AuditResourceTool,
					ResourceID:    draft.ID,
					Outcome:       domain.AuditOutcomeSuccess,
					PolicyVersion: int64Ptr(1),
					Details: map[string]any{
						"tool_id":        draft.ID,
						"policy_version": int64(1),
						"source":         string(domain.ToolPolicySourceMigration),
					},
				}
				if err := m.opts.Audit.WriteCritical(ctx, &ev); err != nil {
					return migrated, err
				}
			}
		}
		if len(drafts) < page.Limit || page.Offset+len(drafts) >= total {
			break
		}
		page.Offset += len(drafts)
	}
	return migrated, nil
}

func int64Ptr(v int64) *int64 { return &v }

func randomID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("migration: id generation failed: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
