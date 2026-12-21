package ent

import (
	"context"
	"strings"

	"entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/operation"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type operationRepository struct {
	db dbClient
}

func (r *operationRepository) List(ctx context.Context, specVersionID string, f ports.OperationFilter, p ports.Page) ([]domain.Operation, int, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, 0, err
	}
	apply := func(query *generated.OperationQuery) *generated.OperationQuery {
		query = query.Where(operation.SpecVersionIDEQ(specVersionID))
		if search := strings.TrimSpace(f.Search); search != "" {
			query = query.Where(operation.Or(
				operation.PathContainsFold(search),
				operation.OperationIDContainsFold(search),
				operation.SummaryContainsFold(search),
				operation.DescriptionContainsFold(search),
			))
		}
		if method := strings.TrimSpace(f.Method); method != "" {
			query = query.Where(operation.MethodEqualFold(method))
		}
		if f.UnsupportedOnly {
			query = query.Where(operation.UnsupportedNotNil())
		}
		return query
	}

	total, err := apply(r.db.operation.Query()).Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(p)
	rows, err := apply(r.db.operation.Query()).
		Order(
			operation.ByPath(sql.OrderAsc()),
			operation.ByMethod(sql.OrderAsc()),
			operation.ByID(sql.OrderAsc()),
		).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.Operation, 0, len(rows))
	for _, row := range rows {
		out = append(out, operationFromEnt(row))
	}
	return out, total, nil
}

func (r *operationRepository) Get(ctx context.Context, id string) (*domain.Operation, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.operation.Query().Where(operation.ID(id)).First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	op := operationFromEnt(e)
	return &op, nil
}

// CreateBatch inserts every operation for specVersionID with one generated
// Operation.CreateBulk call (REQ-0202/0203/0210, CR-V02-0002). An empty slice
// is a no-op; the specVersionID argument is authoritative for every row so an
// imported operation cannot be attached to a different SpecVersion. Errors are
// mapped to outward-safe persistence errors; atomicity is provided by the
// caller's UnitOfWork.Within transaction.
func (r *operationRepository) CreateBatch(ctx context.Context, specVersionID string, ops []domain.Operation) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if len(ops) == 0 {
		return nil
	}

	builders := make([]*generated.OperationCreate, 0, len(ops))
	for _, op := range ops {
		e := operationToEnt(op)
		builders = append(builders,
			r.db.operation.Create().
				SetID(e.ID).
				SetSpecVersionID(specVersionID).
				SetPath(e.Path).
				SetMethod(e.Method).
				SetOperationID(e.OperationID).
				SetSummary(e.Summary).
				SetDescription(e.Description).
				SetParameters(e.Parameters).
				SetRequestBody(e.RequestBody).
				SetResponses(e.Responses).
				SetSecurity(e.Security).
				SetDeprecated(e.Deprecated).
				SetCountKey(e.CountKey).
				SetUnsupported(e.Unsupported),
		)
	}
	if err := r.db.operation.CreateBulk(builders...).Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}
