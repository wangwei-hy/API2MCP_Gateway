// Client 身份、角色绑定、API Key 与 (iss,sub) → client_id 映射的 Ent 仓储
// （REQ-0302、ports.ClientRepository / ClientApiKeyRepository /
// ClientJwtIdentityMappingRepository、T-V03-10）。
//
// 仓储只做持久化：明文 API Key 生成与一次性返回、SHA-256 比较、前缀/末四位
// 展示、状态/过期/轮换判定与失败限速由 application/clientauth 决定。

package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"

	"github.com/api2mcp/gateway/ent/clientapikey"
	"github.com/api2mcp/gateway/ent/clientidentity"
	"github.com/api2mcp/gateway/ent/clientjwtidentitymapping"
	"github.com/api2mcp/gateway/ent/clientrolebinding"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// clientRepository persists stable runtime subjects and their role bindings.
type clientRepository struct {
	db dbClient
}

// Create inserts one client.
func (r *clientRepository) Create(ctx context.Context, c *domain.Client) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientToEnt(*c)
	if _, err := r.db.clientIdentity.Create().
		SetID(row.ID).
		SetName(row.Name).
		SetStatus(row.Status).
		SetCreatedAt(row.CreatedAt).
		SetUpdatedAt(row.UpdatedAt).
		Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Get loads one client by client_id.
func (r *clientRepository) Get(ctx context.Context, id string) (*domain.Client, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	row, err := r.db.clientIdentity.Get(ctx, id)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	c := clientFromEnt(row)
	return &c, nil
}

// List returns a page of clients.
func (r *clientRepository) List(ctx context.Context, p ports.Page) ([]domain.Client, int, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, 0, err
	}
	total, err := r.db.clientIdentity.Query().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := r.db.clientIdentity.Query().
		Order(clientidentity.ByCreatedAt(sql.OrderAsc()), clientidentity.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.Client, 0, len(rows))
	for _, row := range rows {
		out = append(out, clientFromEnt(row))
	}
	return out, total, nil
}

// Update persists a client's mutable metadata (name, status).
func (r *clientRepository) Update(ctx context.Context, c *domain.Client) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientToEnt(*c)
	if err := r.db.clientIdentity.UpdateOneID(row.ID).
		SetName(row.Name).
		SetStatus(row.Status).
		SetUpdatedAt(row.UpdatedAt).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Delete removes a client.
func (r *clientRepository) Delete(ctx context.Context, id string) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	if err := r.db.clientIdentity.DeleteOneID(id).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// RolesForClient returns the role IDs bound to a client.
func (r *clientRepository) RolesForClient(ctx context.Context, clientID string) ([]string, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.clientRoleBinding.Query().Where(clientrolebinding.ClientIDEQ(clientID)).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.RoleID)
	}
	return out, nil
}

// BindRole inserts one client role binding (insert-only).
func (r *clientRepository) BindRole(ctx context.Context, binding *domain.ClientRoleBinding) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientRoleBindingToEnt(*binding)
	if _, err := r.db.clientRoleBinding.Create().
		SetID(row.ID).
		SetClientID(row.ClientID).
		SetRoleID(row.RoleID).
		Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// UnbindRole deletes one client role binding.
func (r *clientRepository) UnbindRole(ctx context.Context, clientID, roleID string) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	if _, err := r.db.clientRoleBinding.Delete().
		Where(clientrolebinding.ClientIDEQ(clientID), clientrolebinding.RoleIDEQ(roleID)).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// clientApiKeyRepository persists API Key hashes and lifecycle state.
type clientApiKeyRepository struct {
	db dbClient
}

// Create inserts one API Key row (hash, prefix, last4 only).
func (r *clientApiKeyRepository) Create(ctx context.Context, k *domain.ClientApiKey) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientAPIKeyToEnt(*k)
	create := r.db.clientAPIKey.Create().
		SetID(row.ID).
		SetClientID(row.ClientID).
		SetName(row.Name).
		SetPrefix(row.Prefix).
		SetLast4(row.Last4).
		SetKeyHash(row.KeyHash).
		SetStatus(row.Status).
		SetRotation(row.Rotation).
		SetFailedCount(row.FailedCount)
	if row.ExpiresAt != nil {
		create = create.SetExpiresAt(*row.ExpiresAt)
	}
	if row.BackoffUntil != nil {
		create = create.SetBackoffUntil(*row.BackoffUntil)
	}
	if _, err := create.Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Get loads one API Key by row ID.
func (r *clientApiKeyRepository) Get(ctx context.Context, id string) (*domain.ClientApiKey, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	row, err := r.db.clientAPIKey.Get(ctx, id)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	k := clientAPIKeyFromEnt(row)
	return &k, nil
}

// GetByKeyHash loads one API Key by its SHA-256 hash.
func (r *clientApiKeyRepository) GetByKeyHash(ctx context.Context, keyHash string) (*domain.ClientApiKey, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	row, err := r.db.clientAPIKey.Query().Where(clientapikey.KeyHashEQ(keyHash)).Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	k := clientAPIKeyFromEnt(row)
	return &k, nil
}

// ListByClient returns every API Key of one client.
func (r *clientApiKeyRepository) ListByClient(ctx context.Context, clientID string) ([]domain.ClientApiKey, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.clientAPIKey.Query().Where(clientapikey.ClientIDEQ(clientID)).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.ClientApiKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, clientAPIKeyFromEnt(row))
	}
	return out, nil
}

// UpdateStatus persists only status, failed counter and backoff so it never
// overwrites key material written concurrently by rotation.
func (r *clientApiKeyRepository) UpdateStatus(ctx context.Context, k *domain.ClientApiKey) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientAPIKeyToEnt(*k)
	update := r.db.clientAPIKey.UpdateOneID(row.ID).
		SetStatus(row.Status).
		SetFailedCount(row.FailedCount)
	if row.BackoffUntil != nil {
		update = update.SetBackoffUntil(*row.BackoffUntil)
	} else {
		update = update.ClearBackoffUntil()
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// UpdateKeyMaterial persists prefix, key_hash, last4, rotation and status.
func (r *clientApiKeyRepository) UpdateKeyMaterial(ctx context.Context, k *domain.ClientApiKey) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientAPIKeyToEnt(*k)
	if err := r.db.clientAPIKey.UpdateOneID(row.ID).
		SetPrefix(row.Prefix).
		SetKeyHash(row.KeyHash).
		SetLast4(row.Last4).
		SetRotation(row.Rotation).
		SetStatus(row.Status).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// FindPrefixes lists keys sharing a display prefix (IP/prefix throttling).
func (r *clientApiKeyRepository) FindPrefixes(ctx context.Context, prefix string) ([]domain.ClientApiKey, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.clientAPIKey.Query().Where(clientapikey.PrefixEQ(prefix)).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.ClientApiKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, clientAPIKeyFromEnt(row))
	}
	return out, nil
}

// Delete removes one API Key.
func (r *clientApiKeyRepository) Delete(ctx context.Context, id string) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	if err := r.db.clientAPIKey.DeleteOneID(id).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// clientJwtIdentityMappingRepository persists (issuer, subject) → client_id.
type clientJwtIdentityMappingRepository struct {
	db dbClient
}

// Create inserts one mapping.
func (r *clientJwtIdentityMappingRepository) Create(ctx context.Context, m *domain.ClientJwtIdentityMapping) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientJWTMappingToEnt(*m)
	if _, err := r.db.clientJWTMapping.Create().
		SetID(row.ID).
		SetIssuer(row.Issuer).
		SetSubject(row.Subject).
		SetClientID(row.ClientID).
		SetConfigName(row.ConfigName).
		Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Get loads one mapping by id.
func (r *clientJwtIdentityMappingRepository) Get(ctx context.Context, id string) (*domain.ClientJwtIdentityMapping, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	row, err := r.db.clientJWTMapping.Get(ctx, id)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	m := clientJWTMappingFromEnt(row)
	return &m, nil
}

// List returns a page of mappings ordered by id.
func (r *clientJwtIdentityMappingRepository) List(ctx context.Context, p ports.Page) ([]domain.ClientJwtIdentityMapping, int, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, 0, err
	}
	total, err := r.db.clientJWTMapping.Query().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := r.db.clientJWTMapping.Query().
		Order(clientjwtidentitymapping.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.ClientJwtIdentityMapping, 0, len(rows))
	for _, row := range rows {
		out = append(out, clientJWTMappingFromEnt(row))
	}
	return out, total, nil
}

// GetBySubject loads the unique mapping for (issuer, subject).
func (r *clientJwtIdentityMappingRepository) GetBySubject(ctx context.Context, issuer, subject string) (*domain.ClientJwtIdentityMapping, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	row, err := r.db.clientJWTMapping.Query().
		Where(clientjwtidentitymapping.IssuerEQ(issuer), clientjwtidentitymapping.SubjectEQ(subject)).
		Only(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	m := clientJWTMappingFromEnt(row)
	return &m, nil
}

// ListByClient returns the mappings that resolve to one client.
func (r *clientJwtIdentityMappingRepository) ListByClient(ctx context.Context, clientID string) ([]domain.ClientJwtIdentityMapping, error) {
	if err := r.db.clientErr(); err != nil {
		return nil, err
	}
	rows, err := r.db.clientJWTMapping.Query().Where(clientjwtidentitymapping.ClientIDEQ(clientID)).All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.ClientJwtIdentityMapping, 0, len(rows))
	for _, row := range rows {
		out = append(out, clientJWTMappingFromEnt(row))
	}
	return out, nil
}

// Update persists mutable mapping fields.
func (r *clientJwtIdentityMappingRepository) Update(ctx context.Context, m *domain.ClientJwtIdentityMapping) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	row := clientJWTMappingToEnt(*m)
	if err := r.db.clientJWTMapping.UpdateOneID(row.ID).
		SetClientID(row.ClientID).
		SetConfigName(row.ConfigName).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// Delete removes one mapping.
func (r *clientJwtIdentityMappingRepository) Delete(ctx context.Context, id string) error {
	if err := r.db.clientErr(); err != nil {
		return err
	}
	if err := r.db.clientJWTMapping.DeleteOneID(id).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}
