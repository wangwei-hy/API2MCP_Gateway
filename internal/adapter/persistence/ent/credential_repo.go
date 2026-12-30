// ToolPolicy 与 Credential 的 Ent 仓储
// （ports.ToolPolicyRepository / ports.CredentialRepository、T-V03-11）。
//
// ToolPolicy 的授权/风险求值与 policy_version 原子递增由 application/policy
// （T-V03-12）决定；本仓储只做持久化。Credential 明文与密文分离存储：元数据在
// credentials，密文与 nonce 在只插不改的 credential_versions。

package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"

	"github.com/api2mcp/gateway/ent/credential"
	"github.com/api2mcp/gateway/ent/credentialversion"
	"github.com/api2mcp/gateway/ent/toolpolicy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// toolPolicyRepository persists the single ToolPolicy object per Tool.
type toolPolicyRepository struct {
	db dbClient
}

// Create inserts one ToolPolicy.
func (r *toolPolicyRepository) Create(ctx context.Context, p *domain.ToolPolicy) error {
	if err := r.db.policyErr(); err != nil {
		return err
	}
	if p == nil {
		return newDatabaseUnavailableError()
	}
	id, err := newRepoID()
	if err != nil {
		return newDatabaseUnavailableError()
	}
	row := toolPolicyToEnt(id, *p)
	create := r.db.toolPolicy.Create().
		SetID(row.ID).
		SetToolID(row.ToolID).
		SetRiskLevel(row.RiskLevel).
		SetAllowRoles(row.AllowRoles).
		SetAllowClientIds(row.AllowClientIds).
		SetDenyClientIds(row.DenyClientIds).
		SetAllowAllAuthenticated(row.AllowAllAuthenticated).
		SetRateLimitPerMinute(row.RateLimitPerMinute).
		SetConfirmationRequired(row.ConfirmationRequired).
		SetPolicyVersion(row.PolicyVersion).
		SetSource(row.Source).
		SetUpdatedAt(row.UpdatedAt)
	if err := create.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// GetByTool loads the policy owned by one Tool.
func (r *toolPolicyRepository) GetByTool(ctx context.Context, toolID string) (*domain.ToolPolicy, error) {
	if err := r.db.policyErr(); err != nil {
		return nil, err
	}
	row, err := r.db.toolPolicy.Query().Where(toolpolicy.ToolIDEQ(toolID)).Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	p := toolPolicyFromEnt(row)
	return &p, nil
}

// Update replaces the mutable policy fields. policy_version is advanced by the
// application layer and written as-is.
func (r *toolPolicyRepository) Update(ctx context.Context, p *domain.ToolPolicy) error {
	if err := r.db.policyErr(); err != nil {
		return err
	}
	row, err := r.db.toolPolicy.Query().Where(toolpolicy.ToolIDEQ(p.ToolID)).Only(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	to := toolPolicyToEnt(row.ID, *p)
	if err := r.db.toolPolicy.UpdateOneID(to.ID).
		SetRiskLevel(to.RiskLevel).
		SetAllowRoles(to.AllowRoles).
		SetAllowClientIds(to.AllowClientIds).
		SetDenyClientIds(to.DenyClientIds).
		SetAllowAllAuthenticated(to.AllowAllAuthenticated).
		SetRateLimitPerMinute(to.RateLimitPerMinute).
		SetConfirmationRequired(to.ConfirmationRequired).
		SetPolicyVersion(to.PolicyVersion).
		SetSource(to.Source).
		SetUpdatedAt(to.UpdatedAt).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// ListBySource returns a page of policies with the given source.
func (r *toolPolicyRepository) ListBySource(ctx context.Context, source domain.ToolPolicySource, p ports.Page) ([]domain.ToolPolicy, int, error) {
	if err := r.db.policyErr(); err != nil {
		return nil, 0, err
	}
	query := r.db.toolPolicy.Query().Where(toolpolicy.SourceEQ(string(source)))
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := query.Order(toolpolicy.ByToolID(sql.OrderAsc())).Offset(offset).Limit(limit).All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.ToolPolicy, 0, len(rows))
	for _, row := range rows {
		out = append(out, toolPolicyFromEnt(row))
	}
	return out, total, nil
}

// Delete removes the policy of one Tool.
func (r *toolPolicyRepository) Delete(ctx context.Context, toolID string) error {
	if err := r.db.policyErr(); err != nil {
		return err
	}
	if _, err := r.db.toolPolicy.Delete().Where(toolpolicy.ToolIDEQ(toolID)).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// credentialRepository persists credential metadata and immutable versions.
type credentialRepository struct {
	db dbClient
}

// Create inserts credential metadata (no secret material).
func (r *credentialRepository) Create(ctx context.Context, c *domain.Credential) error {
	if err := r.db.credentialErr(); err != nil {
		return err
	}
	if c == nil {
		return newDatabaseUnavailableError()
	}
	row := credentialToEnt(*c)
	create := r.db.credential.Create().
		SetID(row.ID).
		SetName(row.Name).
		SetType(row.Type).
		SetHeaderName(row.HeaderName).
		SetStatus(row.Status).
		SetActiveVersion(row.ActiveVersion).
		SetCreatedAt(row.CreatedAt).
		SetUpdatedAt(row.UpdatedAt)
	if row.LastUsedAt != nil {
		create = create.SetLastUsedAt(*row.LastUsedAt)
	}
	if err := create.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Get loads credential metadata.
func (r *credentialRepository) Get(ctx context.Context, id string) (*domain.Credential, error) {
	if err := r.db.credentialErr(); err != nil {
		return nil, err
	}
	row, err := r.db.credential.Get(ctx, id)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	c := credentialFromEnt(row)
	return &c, nil
}

// List returns a page of credentials (metadata only).
func (r *credentialRepository) List(ctx context.Context, p ports.Page) ([]domain.Credential, int, error) {
	if err := r.db.credentialErr(); err != nil {
		return nil, 0, err
	}
	total, err := r.db.credential.Query().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := r.db.credential.Query().
		Order(credential.ByCreatedAt(sql.OrderAsc()), credential.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.Credential, 0, len(rows))
	for _, row := range rows {
		out = append(out, credentialFromEnt(row))
	}
	return out, total, nil
}

// Update persists mutable metadata. The type column is never written.
func (r *credentialRepository) Update(ctx context.Context, c *domain.Credential) error {
	if err := r.db.credentialErr(); err != nil {
		return err
	}
	row := credentialToEnt(*c)
	update := r.db.credential.UpdateOneID(row.ID).
		SetName(row.Name).
		SetHeaderName(row.HeaderName).
		SetStatus(row.Status).
		SetActiveVersion(row.ActiveVersion).
		SetUpdatedAt(row.UpdatedAt)
	if row.LastUsedAt != nil {
		update = update.SetLastUsedAt(*row.LastUsedAt)
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Delete removes credential metadata.
func (r *credentialRepository) Delete(ctx context.Context, id string) error {
	if err := r.db.credentialErr(); err != nil {
		return err
	}
	if err := r.db.credential.DeleteOneID(id).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// CreateVersion inserts one immutable encrypted credential version.
func (r *credentialRepository) CreateVersion(ctx context.Context, v *domain.CredentialVersion) error {
	if err := r.db.credentialErr(); err != nil {
		return err
	}
	id, err := newRepoID()
	if err != nil {
		return newDatabaseUnavailableError()
	}
	row := credentialVersionToEnt(id, *v)
	if err := r.db.credentialVersion.Create().
		SetID(row.ID).
		SetCredentialID(row.CredentialID).
		SetVersion(row.Version).
		SetCiphertext(row.Ciphertext).
		SetNonce(row.Nonce).
		SetCreatedAt(row.CreatedAt).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// GetActiveVersion returns the encrypted version referenced by the credential's
// active version.
func (r *credentialRepository) GetActiveVersion(ctx context.Context, credentialID string) (*domain.CredentialVersion, error) {
	if err := r.db.credentialErr(); err != nil {
		return nil, err
	}
	cred, err := r.db.credential.Get(ctx, credentialID)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	row, err := r.db.credentialVersion.Query().
		Where(credentialversion.CredentialIDEQ(credentialID), credentialversion.VersionEQ(cred.ActiveVersion)).
		Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	v := credentialVersionFromEnt(row)
	return &v, nil
}

// References reports services still referencing a credential so deletion can be
// rejected with REFERENCE_IN_USE.
func (r *credentialRepository) References(ctx context.Context, credentialID string) ([]ports.Reference, error) {
	if err := r.db.err(); err != nil {
		return nil, err
	}
	services, err := r.db.apiService.Query().All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	var refs []ports.Reference
	for _, svc := range services {
		if svc.ActiveCredentialID != nil && *svc.ActiveCredentialID == credentialID {
			refs = append(refs, ports.Reference{Kind: "api_service", ID: svc.ID, Name: svc.Name})
		}
	}
	return refs, nil
}
