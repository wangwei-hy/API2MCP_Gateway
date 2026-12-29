// Client、API Key 展示、JWT 映射的 v0.3 管理用例
// （admin-api-v0.3.md §4、T-V03-15）。业务判定保持在 application 层，
// adaptation 只做 DTO 解析与错误映射。

package clientauth

import (
	"context"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ManagedClient is the read projection of one Client with its role bindings.
type ManagedClient struct {
	ID        string
	Name      string
	Status    string
	Roles     []string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// APIKeyMetadata is the metadata-only API Key view (never plaintext/hash).
type APIKeyMetadata struct {
	ID        string
	ClientID  string
	Name      string
	Prefix    string
	Last4     string
	Status    domain.ClientApiKeyStatus
	ExpiresAt *time.Time
	Rotation  int
}

// UpdateClientInput describes a partial Client metadata update.
type UpdateClientInput struct {
	ID            string
	Name          *string
	Status        *string
	ActorID       string
	SourceIP      string
	CorrelationID string
}

// CreateJWTMappingInput describes one (iss, sub) -> client_id mapping.
type CreateJWTMappingInput struct {
	Issuer        string
	Subject       string
	ClientID      string
	ConfigName    *string
	ActorID       string
	SourceIP      string
	CorrelationID string
}

// UpdateJWTMappingInput describes a rebind/config_name update.
type UpdateJWTMappingInput struct {
	ID            string
	ClientID      *string
	ConfigName    *string
	ActorID       string
	SourceIP      string
	CorrelationID string
}

func managementNotFound() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeNotFound, "resource not found")
}

func managementConflict(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodeNameConflict, message)
}

func (u *UseCase) clientView(ctx context.Context, c domain.Client) (ManagedClient, error) {
	roles, err := u.repos.Clients.RolesForClient(ctx, c.ID)
	if err != nil {
		return ManagedClient{}, err
	}
	if roles == nil {
		roles = []string{}
	}
	return ManagedClient{ID: c.ID, Name: c.Name, Status: c.Status, Roles: roles, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}, nil
}

// ListClients returns a page of Clients with role bindings.
func (u *UseCase) ListClients(ctx context.Context, p ports.Page) ([]ManagedClient, int, error) {
	rows, total, err := u.repos.Clients.List(ctx, p)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ManagedClient, 0, len(rows))
	for _, c := range rows {
		v, err := u.clientView(ctx, c)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, nil
}

// GetClient returns one Client with role bindings.
func (u *UseCase) GetClient(ctx context.Context, id string) (*ManagedClient, error) {
	c, err := u.repos.Clients.Get(ctx, id)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, managementNotFound()
		}
		return nil, err
	}
	v, err := u.clientView(ctx, *c)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// CreateClient creates a stable runtime subject.
func (u *UseCase) CreateClient(ctx context.Context, name, actorID, sourceIP, correlationID string) (*ManagedClient, error) {
	if strings.TrimSpace(name) == "" {
		return nil, invalidArgumentsError("client name is required")
	}
	now := u.clock.Now().UTC()
	c := &domain.Client{ID: newRowID(), Name: name, Status: "active", CreatedAt: now, UpdatedAt: now}
	if err := u.repos.Clients.Create(ctx, c); err != nil {
		return nil, err
	}
	u.writeAudit(ctx, domain.AuditActorAdminUser, actorID, "client.created", domain.AuditResourceClient, c.ID, "",
		sourceIP, "", correlationID, map[string]any{"client_id": c.ID})
	return &ManagedClient{ID: c.ID, Name: c.Name, Status: c.Status, Roles: []string{}, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}, nil
}

// UpdateClient updates Client name/status metadata.
func (u *UseCase) UpdateClient(ctx context.Context, in UpdateClientInput) (*ManagedClient, error) {
	c, err := u.repos.Clients.Get(ctx, in.ID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, managementNotFound()
		}
		return nil, err
	}
	if in.Name != nil {
		if strings.TrimSpace(*in.Name) == "" {
			return nil, invalidArgumentsError("client name is required")
		}
		c.Name = *in.Name
	}
	if in.Status != nil {
		if *in.Status != "active" && *in.Status != "disabled" {
			return nil, invalidArgumentsError("client status must be active or disabled")
		}
		c.Status = *in.Status
	}
	c.UpdatedAt = u.clock.Now().UTC()
	if err := u.repos.Clients.Update(ctx, c); err != nil {
		return nil, err
	}
	u.writeAudit(ctx, domain.AuditActorAdminUser, in.ActorID, "client.updated", domain.AuditResourceClient, c.ID, "",
		in.SourceIP, "", in.CorrelationID, map[string]any{"client_id": c.ID})
	v, err := u.clientView(ctx, *c)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// DeleteClient removes an unreferenced Client.
func (u *UseCase) DeleteClient(ctx context.Context, id, actorID, sourceIP, correlationID string) error {
	if _, err := u.repos.Clients.Get(ctx, id); err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return managementNotFound()
		}
		return err
	}
	keys, err := u.repos.ClientAPIKeys.ListByClient(ctx, id)
	if err != nil {
		return err
	}
	mappings, err := u.repos.ClientJWTIdentityMaps.ListByClient(ctx, id)
	if err != nil {
		return err
	}
	if len(keys) > 0 || len(mappings) > 0 {
		return domain.NewError(domain.CategoryValidation, domain.CodeReferenceInUse, "client is still referenced")
	}
	if err := u.repos.Clients.Delete(ctx, id); err != nil {
		return err
	}
	u.writeAudit(ctx, domain.AuditActorAdminUser, actorID, "client.deleted", domain.AuditResourceClient, id, "",
		sourceIP, "", correlationID, map[string]any{"client_id": id})
	return nil
}

// ListAPIKeys returns metadata-only API Keys, optionally filtered by client.
func (u *UseCase) ListAPIKeys(ctx context.Context, clientID string, p ports.Page) ([]APIKeyMetadata, int, error) {
	var keys []domain.ClientApiKey
	if strings.TrimSpace(clientID) != "" {
		if _, err := u.repos.Clients.Get(ctx, clientID); err != nil {
			if domain.HasCode(err, domain.CodeNotFound) {
				return nil, 0, managementNotFound()
			}
			return nil, 0, err
		}
		rows, err := u.repos.ClientAPIKeys.ListByClient(ctx, clientID)
		if err != nil {
			return nil, 0, err
		}
		keys = rows
	} else {
		clients, _, err := u.repos.Clients.List(ctx, ports.Page{Limit: 200})
		if err != nil {
			return nil, 0, err
		}
		for _, c := range clients {
			rows, err := u.repos.ClientAPIKeys.ListByClient(ctx, c.ID)
			if err != nil {
				return nil, 0, err
			}
			keys = append(keys, rows...)
		}
	}
	total := len(keys)
	offset := p.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if p.Limit > 0 && offset+p.Limit < end {
		end = offset + p.Limit
	}
	out := make([]APIKeyMetadata, 0, end-offset)
	for _, k := range keys[offset:end] {
		out = append(out, APIKeyMetadata{ID: k.ID, ClientID: k.ClientID, Name: k.Name, Prefix: k.Prefix,
			Last4: k.Last4, Status: k.Status, ExpiresAt: k.ExpiresAt, Rotation: k.Rotation})
	}
	return out, total, nil
}

// ListJWTMappings returns a page of (iss, sub) mappings.
func (u *UseCase) ListJWTMappings(ctx context.Context, p ports.Page) ([]domain.ClientJwtIdentityMapping, int, error) {
	return u.repos.ClientJWTIdentityMaps.List(ctx, p)
}

// GetJWTMapping returns one mapping by id.
func (u *UseCase) GetJWTMapping(ctx context.Context, id string) (*domain.ClientJwtIdentityMapping, error) {
	m, err := u.repos.ClientJWTIdentityMaps.Get(ctx, id)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, managementNotFound()
		}
		return nil, err
	}
	return m, nil
}

// CreateJWTMapping registers one unique (iss, sub) mapping. It never creates a
// Client implicitly.
func (u *UseCase) CreateJWTMapping(ctx context.Context, in CreateJWTMappingInput) (*domain.ClientJwtIdentityMapping, error) {
	if strings.TrimSpace(in.Issuer) == "" || strings.TrimSpace(in.Subject) == "" {
		return nil, invalidArgumentsError("issuer and subject are required")
	}
	configName := domain.DefaultClientJWTConfigName
	if in.ConfigName != nil {
		configName = *in.ConfigName
	}
	if !domain.ValidClientJWTConfigName(configName) {
		return nil, invalidArgumentsError("config_name is invalid")
	}
	if _, err := u.repos.Clients.Get(ctx, in.ClientID); err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, managementNotFound()
		}
		return nil, err
	}
	if existing, err := u.repos.ClientJWTIdentityMaps.GetBySubject(ctx, in.Issuer, in.Subject); err == nil && existing != nil {
		return nil, managementConflict("mapping already exists for issuer and subject")
	} else if err != nil && !domain.HasCode(err, domain.CodeNotFound) {
		return nil, err
	}
	m := &domain.ClientJwtIdentityMapping{ID: newRowID(), Issuer: in.Issuer, Subject: in.Subject, ClientID: in.ClientID, ConfigName: configName}
	if err := u.repos.ClientJWTIdentityMaps.Create(ctx, m); err != nil {
		return nil, err
	}
	u.writeAudit(ctx, domain.AuditActorAdminUser, in.ActorID, "jwt_mapping.created", domain.AuditResourceJWTMapping, m.ID, "",
		in.SourceIP, "", in.CorrelationID, map[string]any{"mapping_issuer": m.Issuer, "client_id": m.ClientID})
	return m, nil
}

// UpdateJWTMapping rebinds a mapping or changes config_name; a no-op PATCH
// writes no audit event (V3A2-04).
func (u *UseCase) UpdateJWTMapping(ctx context.Context, in UpdateJWTMappingInput) (*domain.ClientJwtIdentityMapping, error) {
	m, err := u.repos.ClientJWTIdentityMaps.Get(ctx, in.ID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, managementNotFound()
		}
		return nil, err
	}
	changed := false
	if in.ClientID != nil && *in.ClientID != m.ClientID {
		if _, err := u.repos.Clients.Get(ctx, *in.ClientID); err != nil {
			if domain.HasCode(err, domain.CodeNotFound) {
				return nil, managementNotFound()
			}
			return nil, err
		}
		m.ClientID = *in.ClientID
		changed = true
	}
	if in.ConfigName != nil && *in.ConfigName != m.ConfigName {
		if !domain.ValidClientJWTConfigName(*in.ConfigName) {
			return nil, invalidArgumentsError("config_name is invalid")
		}
		m.ConfigName = *in.ConfigName
		changed = true
	}
	if !changed {
		return m, nil
	}
	if err := u.repos.ClientJWTIdentityMaps.Update(ctx, m); err != nil {
		return nil, err
	}
	u.writeAudit(ctx, domain.AuditActorAdminUser, in.ActorID, "jwt_mapping.updated", domain.AuditResourceJWTMapping, m.ID, "",
		in.SourceIP, "", in.CorrelationID, map[string]any{
			"client_id": m.ClientID, "mapping_issuer": m.Issuer,
		})
	return m, nil
}

// DeleteJWTMapping removes one mapping.
func (u *UseCase) DeleteJWTMapping(ctx context.Context, id, actorID, sourceIP, correlationID string) error {
	m, err := u.repos.ClientJWTIdentityMaps.Get(ctx, id)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return managementNotFound()
		}
		return err
	}
	if err := u.repos.ClientJWTIdentityMaps.Delete(ctx, id); err != nil {
		return err
	}
	u.writeAudit(ctx, domain.AuditActorAdminUser, actorID, "jwt_mapping.deleted", domain.AuditResourceJWTMapping, id, "",
		sourceIP, "", correlationID, map[string]any{"mapping_issuer": m.Issuer, "client_id": m.ClientID})
	return nil
}
