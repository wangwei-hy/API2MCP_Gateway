package ent

import (
	"context"
	"strings"

	"entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/mcpserver"
	"github.com/api2mcp/gateway/ent/publishedtoolversion"
	"github.com/api2mcp/gateway/ent/servertoolassociation"
	"github.com/api2mcp/gateway/ent/tooldraft"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type toolRepository struct {
	db dbClient
}

func (r *toolRepository) CreateDraft(ctx context.Context, d *domain.ToolDraft) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if d == nil {
		return invalidArgumentError("tool draft is required")
	}
	e := toolDraftToEnt(*d)
	create := r.db.toolDraft.Create().
		SetID(e.ID).
		SetTargetServerID(e.TargetServerID).
		SetName(e.Name).
		SetDescription(e.Description).
		SetSourceOperationID(e.SourceOperationID).
		SetSourceSpecVersionID(e.SourceSpecVersionID).
		SetStatus(e.Status)
	if e.InputSchema != nil {
		create.SetInputSchema(e.InputSchema)
	}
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

func (r *toolRepository) GetDraft(ctx context.Context, id string) (*domain.ToolDraft, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.toolDraft.Query().Where(tooldraft.ID(id)).First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	d := toolDraftFromEnt(e)
	return &d, nil
}

func (r *toolRepository) ListDrafts(ctx context.Context, f ports.DraftFilter, p ports.Page) ([]domain.ToolDraft, int, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, 0, err
	}
	apply := func(query *generated.ToolDraftQuery) *generated.ToolDraftQuery {
		if f.ServerID != "" {
			query = query.Where(tooldraft.TargetServerIDEQ(f.ServerID))
		}
		if f.SpecVersionID != "" {
			query = query.Where(tooldraft.SourceSpecVersionIDEQ(f.SpecVersionID))
		}
		if f.OperationID != "" {
			query = query.Where(tooldraft.SourceOperationIDEQ(f.OperationID))
		}
		if f.Status != "" {
			query = query.Where(tooldraft.StatusEQ(string(f.Status)))
		}
		if search := strings.TrimSpace(f.Search); search != "" {
			query = query.Where(tooldraft.Or(
				tooldraft.NameContainsFold(search),
				tooldraft.DescriptionContainsFold(search),
			))
		}
		return query
	}

	total, err := apply(r.db.toolDraft.Query()).Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := apply(r.db.toolDraft.Query()).
		Order(tooldraft.ByCreatedAt(sql.OrderAsc()), tooldraft.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.ToolDraft, 0, len(rows))
	for _, row := range rows {
		out = append(out, toolDraftFromEnt(row))
	}
	return out, total, nil
}

func (r *toolRepository) UpdateDraft(ctx context.Context, d *domain.ToolDraft) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if d == nil {
		return invalidArgumentError("tool draft is required")
	}
	e := toolDraftToEnt(*d)
	update := r.db.toolDraft.UpdateOneID(d.ID).
		SetTargetServerID(e.TargetServerID).
		SetName(e.Name).
		SetDescription(e.Description).
		SetSourceOperationID(e.SourceOperationID).
		SetSourceSpecVersionID(e.SourceSpecVersionID).
		SetStatus(e.Status)
	if e.InputSchema != nil {
		update.SetInputSchema(e.InputSchema)
	}
	if !e.UpdatedAt.IsZero() {
		update.SetUpdatedAt(e.UpdatedAt)
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *toolRepository) DeleteDraft(ctx context.Context, id string) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	deleted, err := r.db.toolDraft.Delete().Where(tooldraft.ID(id)).Exec(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	if deleted == 0 {
		return newNotFoundError()
	}
	return nil
}

func (r *toolRepository) ExistsByName(ctx context.Context, serverID, name string) (bool, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return false, err
	}
	exists, err := r.db.toolDraft.Query().
		Where(tooldraft.TargetServerIDEQ(serverID), tooldraft.NameEQ(name)).
		Exist(ctx)
	if err != nil {
		return false, mapPersistenceError(err)
	}
	return exists, nil
}

func (r *toolRepository) CreatePublishedVersion(ctx context.Context, version *domain.PublishedToolVersion) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if version == nil {
		return invalidArgumentError("published tool version is required")
	}
	e, err := publishedToolVersionToEnt(*version)
	if err != nil {
		return mapPersistenceError(err)
	}
	create := r.db.publishedToolVersion.Create().
		SetID(e.ID).
		SetToolID(e.ToolID).
		SetVersion(e.Version).
		SetSnapshotJSON(e.SnapshotJSON)
	if !e.CreatedAt.IsZero() {
		create.SetCreatedAt(e.CreatedAt)
	}
	if _, err := create.Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *toolRepository) LatestPublished(ctx context.Context, toolID string) (*domain.PublishedToolVersion, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.publishedToolVersion.Query().
		Where(publishedtoolversion.ToolIDEQ(toolID)).
		Order(publishedtoolversion.ByVersion(sql.OrderDesc())).
		First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	v, err := publishedToolVersionFromEnt(e)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	return &v, nil
}

func (r *toolRepository) References(ctx context.Context, draftID string) ([]ports.Reference, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	associations, err := r.db.association.Query().
		Where(servertoolassociation.ToolIDEQ(draftID)).
		Order(servertoolassociation.ByCreatedAt(sql.OrderAsc()), servertoolassociation.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	references := make([]ports.Reference, 0, len(associations))
	if len(associations) == 0 {
		return references, nil
	}

	serverIDs := make([]string, 0, len(associations))
	seen := make(map[string]struct{}, len(associations))
	for _, association := range associations {
		if _, ok := seen[association.ServerID]; ok {
			continue
		}
		seen[association.ServerID] = struct{}{}
		serverIDs = append(serverIDs, association.ServerID)
	}
	serverNames := make(map[string]string, len(serverIDs))
	if len(serverIDs) > 0 {
		servers, err := r.db.mcpServer.Query().
			Where(mcpserver.IDIn(serverIDs...)).
			All(ctx)
		if err != nil {
			return nil, mapPersistenceError(err)
		}
		for _, server := range servers {
			serverNames[server.ID] = server.Name
		}
	}
	for _, association := range associations {
		references = append(references, ports.Reference{
			Kind: "mcp_server",
			ID:   association.ServerID,
			Name: serverNames[association.ServerID],
		})
	}
	return references, nil
}
