package ent

import (
	"context"

	"entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/parametermapping"
	"github.com/api2mcp/gateway/internal/domain"
)

type parameterMappingRepository struct {
	db dbClient
}

// List returns the parameter mappings owned by draftID ordered by ID so callers
// get a stable result without relying on database order.
func (r *parameterMappingRepository) List(ctx context.Context, draftID string) ([]domain.ParameterMapping, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := r.db.parameterMapping.Query().
		Where(parametermapping.ToolDraftIDEQ(draftID)).
		Order(parametermapping.ByID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	out := make([]domain.ParameterMapping, 0, len(rows))
	for _, row := range rows {
		out = append(out, parameterMappingFromEnt(row))
	}
	return out, nil
}

// Replace deletes every existing mapping for draftID and inserts ms in one
// batch on the same dbClient (inside UnitOfWork.Within this is one
// transaction). An empty ms only deletes, which clears the mapping set
// (CR-V02-0003). draftID is authoritative for every inserted row.
func (r *parameterMappingRepository) Replace(ctx context.Context, draftID string, ms []domain.ParameterMapping) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := r.db.parameterMapping.Delete().
		Where(parametermapping.ToolDraftIDEQ(draftID)).
		Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	if len(ms) == 0 {
		return nil
	}

	builders := make([]*generated.ParameterMappingCreate, 0, len(ms))
	for _, m := range ms {
		id, err := newRepoID()
		if err != nil {
			return mapPersistenceError(err)
		}
		e := parameterMappingToEnt(draftID, id, m)
		create := r.db.parameterMapping.Create().
			SetID(e.ID).
			SetToolDraftID(draftID).
			SetName(e.Name).
			SetRenamedTo(e.RenamedTo).
			SetType(e.Type).
			SetRequired(e.Required).
			SetLocation(e.Location).
			SetTargetField(e.TargetField).
			SetHidden(e.Hidden).
			SetNillableCredentialRefID(e.CredentialRefID)
		if e.DefaultValue != nil {
			create.SetDefaultValue(e.DefaultValue)
		}
		if e.EnumValues != nil {
			create.SetEnumValues(e.EnumValues)
		}
		builders = append(builders, create)
	}
	if err := r.db.parameterMapping.CreateBulk(builders...).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}
