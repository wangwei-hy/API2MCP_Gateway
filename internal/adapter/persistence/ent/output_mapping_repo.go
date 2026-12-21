package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/outputmapping"
	"github.com/api2mcp/gateway/internal/domain"
)

type outputMappingRepository struct {
	db dbClient
}

// List returns the output mappings owned by draftID ordered by ID so callers
// get a stable result without relying on database order.
func (r *outputMappingRepository) List(ctx context.Context, draftID string) ([]domain.OutputMapping, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := r.db.outputMapping.Query().
		Where(outputmapping.ToolDraftIDEQ(draftID)).
		Order(outputmapping.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.OutputMapping, 0, len(rows))
	for _, row := range rows {
		out = append(out, outputMappingFromEnt(row))
	}
	return out, nil
}

// Replace deletes every existing mapping for draftID and inserts ms in one
// batch on the same dbClient (inside UnitOfWork.Within this is one
// transaction). An empty ms only deletes, which clears the mapping set
// (CR-V02-0003). draftID is authoritative for every inserted row.
func (r *outputMappingRepository) Replace(ctx context.Context, draftID string, ms []domain.OutputMapping) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := r.db.outputMapping.Delete().
		Where(outputmapping.ToolDraftIDEQ(draftID)).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	if len(ms) == 0 {
		return nil
	}

	builders := make([]*generated.OutputMappingCreate, 0, len(ms))
	for _, m := range ms {
		id, err := newRepoID()
		if err != nil {
			return mapPersistenceError(err)
		}
		e := outputMappingToEnt(draftID, id, m)
		builders = append(builders,
			r.db.outputMapping.Create().
				SetID(e.ID).
				SetToolDraftID(draftID).
				SetFieldPath(e.FieldPath).
				SetNewName(e.NewName).
				SetHidden(e.Hidden).
				SetSensitive(e.Sensitive),
		)
	}
	if err := r.db.outputMapping.CreateBulk(builders...).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}
