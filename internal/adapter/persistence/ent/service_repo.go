package ent

import (
	"context"
	"strings"

	"entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/apiservice"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type apiServiceRepository struct {
	db dbClient
}

func (r *apiServiceRepository) Create(ctx context.Context, s *domain.ApiService) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if s == nil {
		return invalidArgumentError("api service is required")
	}
	e := apiServiceToEnt(*s)
	create := r.db.apiService.Create().
		SetID(e.ID).
		SetName(e.Name).
		SetDescription(e.Description).
		SetTags(e.Tags).
		SetBaseURL(e.BaseURL).
		SetStatus(e.Status)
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

func (r *apiServiceRepository) Get(ctx context.Context, id string) (*domain.ApiService, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, err
	}
	e, err := r.db.apiService.Query().Where(apiservice.ID(id)).First(ctx)
	if err != nil {
		return nil, mapPersistenceError(err)
	}
	s := apiServiceFromEnt(e)
	return &s, nil
}

func (r *apiServiceRepository) List(ctx context.Context, q ports.ListQuery) ([]domain.ApiService, int, error) {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return nil, 0, err
	}
	apply := func(query *generated.ApiServiceQuery) *generated.ApiServiceQuery {
		if search := strings.TrimSpace(q.Search); search != "" {
			query = query.Where(apiservice.Or(
				apiservice.NameContainsFold(search),
				apiservice.DescriptionContainsFold(search),
				apiservice.BaseURLContainsFold(search),
			))
		}
		if q.Status != "" {
			query = query.Where(apiservice.StatusEQ(string(q.Status)))
		}
		return query
	}

	total, err := apply(r.db.apiService.Query()).Count(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	offset, limit := pageBounds(q.Page)
	rows, err := apply(r.db.apiService.Query()).
		Order(apiservice.ByCreatedAt(sql.OrderAsc()), apiservice.ByID(sql.OrderAsc())).
		Offset(offset).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, 0, mapPersistenceError(err)
	}
	out := make([]domain.ApiService, 0, len(rows))
	for _, row := range rows {
		out = append(out, apiServiceFromEnt(row))
	}
	return out, total, nil
}

func (r *apiServiceRepository) Update(ctx context.Context, s *domain.ApiService) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if s == nil {
		return invalidArgumentError("api service is required")
	}
	e := apiServiceToEnt(*s)
	update := r.db.apiService.UpdateOneID(s.ID).
		SetName(e.Name).
		SetDescription(e.Description).
		SetTags(e.Tags).
		SetBaseURL(e.BaseURL).
		SetStatus(e.Status)
	if !e.UpdatedAt.IsZero() {
		update.SetUpdatedAt(e.UpdatedAt)
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

// UpdateActiveCredential persists only the active credential binding so it
// never overwrites metadata or status written concurrently.
func (r *apiServiceRepository) UpdateActiveCredential(ctx context.Context, s *domain.ApiService) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	if s == nil {
		return invalidArgumentError("api service is required")
	}
	e := apiServiceToEnt(*s)
	update := r.db.apiService.UpdateOneID(s.ID)
	if e.ActiveCredentialID != nil {
		update = update.SetActiveCredentialID(*e.ActiveCredentialID)
	} else {
		update = update.ClearActiveCredentialID()
	}
	if !e.UpdatedAt.IsZero() {
		update.SetUpdatedAt(e.UpdatedAt)
	}
	if err := update.Exec(ctx); err != nil {
		return mapPersistenceError(err)
	}
	return nil
}

func (r *apiServiceRepository) Delete(ctx context.Context, id string) error {
	ctx = normalizeContext(ctx)
	if err := r.db.err(); err != nil {
		return err
	}
	deleted, err := r.db.apiService.Delete().Where(apiservice.ID(id)).Exec(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	if deleted == 0 {
		return newNotFoundError()
	}
	return nil
}
