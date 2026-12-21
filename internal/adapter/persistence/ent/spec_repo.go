package ent

import (
	"context"
	"fmt"

	"entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/publishedtoolversion"
	"github.com/api2mcp/gateway/ent/specversion"
	"github.com/api2mcp/gateway/ent/tooldraft"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type specVersionRepository struct {
	db dbClient
}

func (r *specVersionRepository) Create(ctx context.Context, v *domain.SpecVersion) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if v == nil {
		return invalidArgumentError("spec version is required")
	}
	e := specVersionToEnt(*v)
	create := r.db.specVersion.Create().
		SetID(e.ID).
		SetServiceID(e.ServiceID).
		SetVersion(e.Version).
		SetRawSpec(e.RawSpec).
		SetSha256(e.Sha256).
		SetTitle(e.Title).
		SetFormat(e.Format).
		SetOpenapiVersion(e.OpenapiVersion).
		SetSizeBytes(e.SizeBytes).
		SetParseReport(e.ParseReport)
	if !e.CreatedAt.IsZero() {
		create.SetCreatedAt(e.CreatedAt)
	}
	if _, err := create.Save(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *specVersionRepository) Get(ctx context.Context, id string) (*domain.SpecVersion, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.specVersion.Query().Where(specversion.ID(id)).First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	v := specVersionFromEnt(e)
	return &v, nil
}

func (r *specVersionRepository) List(ctx context.Context, serviceID string) ([]domain.SpecVersion, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	apply := func(query *generated.SpecVersionQuery) *generated.SpecVersionQuery {
		if serviceID != "" {
			query = query.Where(specversion.ServiceIDEQ(serviceID))
		}
		return query
	}
	rows, err := apply(r.db.specVersion.Query()).
		Order(specversion.ByCreatedAt(sql.OrderAsc()), specversion.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.SpecVersion, 0, len(rows))
	for _, row := range rows {
		out = append(out, specVersionFromEnt(row))
	}
	return out, nil
}

func (r *specVersionRepository) Exists(ctx context.Context, serviceID, version string) (bool, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return false, err
	}
	exists, err := r.db.specVersion.Query().
		Where(specversion.ServiceIDEQ(serviceID), specversion.VersionEQ(version)).
		Exist(ctx)
	if err != nil {
		return false, mapPersistenceError(err)
	}
	return exists, nil
}

func (r *specVersionRepository) References(ctx context.Context, id string) ([]ports.Reference, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	drafts, err := r.db.toolDraft.Query().
		Where(tooldraft.SourceSpecVersionIDEQ(id)).
		Order(tooldraft.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	references := make([]ports.Reference, 0, len(drafts))
	if len(drafts) == 0 {
		return references, nil
	}

	draftIDs := make([]string, 0, len(drafts))
	draftNames := make(map[string]string, len(drafts))
	for _, draft := range drafts {
		draftIDs = append(draftIDs, draft.ID)
		draftNames[draft.ID] = draft.Name
		references = append(references, ports.Reference{
			Kind: "tool_draft",
			ID:   draft.ID,
			Name: draft.Name,
		})
	}

	versions, err := r.db.publishedToolVersion.Query().
		Where(publishedtoolversion.ToolIDIn(draftIDs...)).
		Order(
			publishedtoolversion.ByToolID(sql.OrderAsc()),
			publishedtoolversion.ByVersion(sql.OrderAsc()),
			publishedtoolversion.ByID(sql.OrderAsc()),
		).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	for _, version := range versions {
		name := fmt.Sprintf("v%d", version.Version)
		if draftName := draftNames[version.ToolID]; draftName != "" {
			name = fmt.Sprintf("%s@v%d", draftName, version.Version)
		}
		references = append(references, ports.Reference{
			Kind: "published_tool_version",
			ID:   version.ID,
			Name: name,
		})
	}
	return references, nil
}
