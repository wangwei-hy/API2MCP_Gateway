package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"
	"github.com/api2mcp/gateway/ent/mcpserver"
	"github.com/api2mcp/gateway/ent/servertoolassociation"
	"github.com/api2mcp/gateway/ent/tooldraft"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type mcpServerRepository struct {
	db dbClient
}

func (r *mcpServerRepository) Create(ctx context.Context, s *domain.McpServer) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if s == nil {
		return invalidArgumentError("mcp server is required")
	}
	e := mcpServerToEnt(*s)
	create := r.db.mcpServer.Create().
		SetID(e.ID).
		SetName(e.Name).
		SetEndpoint(e.Endpoint).
		SetTransport(e.Transport).
		SetEnabled(e.Enabled)
	if !e.CreatedAt.IsZero() {
		create.SetCreatedAt(e.CreatedAt)
	}
	if !e.UpdatedAt.IsZero() {
		create.SetUpdatedAt(e.UpdatedAt)
	}
	if _, err := create.Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *mcpServerRepository) Get(ctx context.Context, id string) (*domain.McpServer, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.mcpServer.Query().Where(mcpserver.ID(id)).First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	s := mcpServerFromEnt(e)
	return &s, nil
}

func (r *mcpServerRepository) GetByEndpoint(ctx context.Context, endpoint string) (*domain.McpServer, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.mcpServer.Query().Where(mcpserver.EndpointEQ(endpoint)).First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	s := mcpServerFromEnt(e)
	return &s, nil
}

func (r *mcpServerRepository) List(ctx context.Context, p ports.Page) ([]domain.McpServer, int, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, 0, err
	}
	total, err := r.db.mcpServer.Query().Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := r.db.mcpServer.Query().
		Order(mcpserver.ByCreatedAt(sql.OrderAsc()), mcpserver.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.McpServer, 0, len(rows))
	for _, row := range rows {
		out = append(out, mcpServerFromEnt(row))
	}
	return out, total, nil
}

func (r *mcpServerRepository) ExistsByName(ctx context.Context, name string) (bool, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return false, err
	}
	exists, err := r.db.mcpServer.Query().Where(mcpserver.NameEQ(name)).Exist(ctx)
	if err != nil {
		return false, mapPersistenceError(err)
	}
	return exists, nil
}

func (r *mcpServerRepository) ExistsByEndpoint(ctx context.Context, endpoint string) (bool, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return false, err
	}
	exists, err := r.db.mcpServer.Query().Where(mcpserver.EndpointEQ(endpoint)).Exist(ctx)
	if err != nil {
		return false, mapPersistenceError(err)
	}
	return exists, nil
}

func (r *mcpServerRepository) Update(ctx context.Context, s *domain.McpServer) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if s == nil {
		return invalidArgumentError("mcp server is required")
	}
	e := mcpServerToEnt(*s)
	update := r.db.mcpServer.UpdateOneID(s.ID).
		SetName(e.Name).
		SetEndpoint(e.Endpoint).
		SetTransport(e.Transport).
		SetEnabled(e.Enabled)
	if !e.UpdatedAt.IsZero() {
		update.SetUpdatedAt(e.UpdatedAt)
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *mcpServerRepository) Delete(ctx context.Context, id string) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	deleted, err := r.db.mcpServer.Delete().Where(mcpserver.ID(id)).Exec(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	if deleted == 0 {
		return newNotFoundError()
	}
	return nil
}

func (r *mcpServerRepository) Associate(ctx context.Context, serverID, toolID string) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	draft, err := r.db.toolDraft.Query().Where(tooldraft.ID(toolID)).First(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	id, err := newRepoID()
	if err != nil {
		return mapPersistenceError(err)
	}
	create := r.db.association.Create().
		SetID(id).
		SetServerID(serverID).
		SetToolID(toolID).
		SetToolName(draft.Name).
		SetCreatedAt(nowUTC())
	if _, err := create.Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *mcpServerRepository) ExistsNameInServer(ctx context.Context, serverID, name string) (bool, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return false, err
	}
	exists, err := r.db.association.Query().
		Where(
			servertoolassociation.ServerIDEQ(serverID),
			servertoolassociation.ToolNameEQ(name),
		).
		Exist(ctx)
	if err != nil {
		return false, mapPersistenceError(err)
	}
	return exists, nil
}

func (r *mcpServerRepository) Associations(ctx context.Context, serverID string) ([]domain.ServerToolAssociation, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	rows, err := r.db.association.Query().
		Where(servertoolassociation.ServerIDEQ(serverID)).
		Order(servertoolassociation.ByCreatedAt(sql.OrderAsc()), servertoolassociation.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.ServerToolAssociation, 0, len(rows))
	for _, row := range rows {
		out = append(out, serverToolAssociationFromEnt(row))
	}
	return out, nil
}

// DissolveOnDisable intentionally preserves historical association rows: the
// Ent schema has no association-state column and ToolDraft.Status is the sole
// authority for visibility (A2-ARCH-10). It still verifies database
// availability so calling it during a disable transaction cannot silently
// mask a persistence outage.
func (r *mcpServerRepository) DissolveOnDisable(ctx context.Context, toolID string) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = toolID
	return nil
}
