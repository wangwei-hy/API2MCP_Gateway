// 管理查询用例（REQ-0201/0202/0203/0204/0209/0210，module-interfaces-v0.2.md §3.2）。
// Dashboard 聚合计数与按资源类型的分页列表；只读、零网络。
package adminquery

import (
	"context"
	"sort"
	"strings"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// DashboardCounts is the Dashboard summary (admin-ui-v0.2 §2.4).
type DashboardCounts struct {
	Services          int `json:"services"`
	SpecVersions      int `json:"spec_versions"`
	ToolDrafts        int `json:"tool_drafts"`
	PublishedTools    int `json:"published_tools"`
	PublishedVersions int `json:"published_versions"`
	DisabledTools     int `json:"disabled_tools"`
	Servers           int `json:"servers"`
	EnabledServers    int `json:"enabled_servers"`
}

// ResourceKind identifies the list resource.
type ResourceKind string

const (
	KindService  ResourceKind = "service"
	KindServer   ResourceKind = "server"
	KindTool     ResourceKind = "tool"
	KindAnalysis ResourceKind = "spec"
)

// ListFilter carries optional search/status filters for list queries.
type ListFilter struct {
	Search string
	Status string
	Kind   string
}

// ResourcePage is the paginated list envelope (dto-v0.2 §2).
type ResourcePage struct {
	Items any `json:"items"`
	Total int `json:"total"`
	Page  int `json:"page"`
	Size  int `json:"size"`
}

// AdminQueryUseCase powers the admin dashboard and list pages (REQ-0201).
type AdminQueryUseCase interface {
	Dashboard(ctx context.Context) (DashboardCounts, error)
	List(ctx context.Context, kind ResourceKind, f ListFilter, p ports.Page) (ResourcePage, error)
}

// UseCase implements AdminQueryUseCase over the repository bundle.
type UseCase struct {
	repos ports.Repositories
}

var _ AdminQueryUseCase = (*UseCase)(nil)

// NewUseCase wires the admin query use case.
func NewUseCase(repos ports.Repositories) (*UseCase, error) {
	if repos.Services == nil || repos.Specs == nil || repos.Tools == nil || repos.Servers == nil {
		return nil, internalError("admin query repositories are incomplete")
	}
	return &UseCase{repos: repos}, nil
}

// Dashboard aggregates counts across the management data. Counts are computed
// from the repositories; no cache and no network.
func (u *UseCase) Dashboard(ctx context.Context) (DashboardCounts, error) {
	if u == nil {
		return DashboardCounts{}, internalError("admin query use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return DashboardCounts{}, err
	}
	var counts DashboardCounts

	allServices, serviceTotal, err := u.repos.Services.List(ctx, ports.ListQuery{Page: ports.Page{Offset: 0, Limit: 200}})
	if err != nil {
		return counts, err
	}
	counts.Services = serviceTotal
	for _, svc := range allServices {
		specs, err := u.repos.Specs.List(ctx, svc.ID)
		if err != nil {
			return counts, err
		}
		counts.SpecVersions += len(specs)
	}

	drafts, draftTotal, err := u.repos.Tools.ListDrafts(ctx, ports.DraftFilter{}, ports.Page{Offset: 0, Limit: 200})
	if err != nil {
		return counts, err
	}
	counts.ToolDrafts = draftTotal
	for _, d := range drafts {
		switch d.Status {
		case domain.ToolStatusPublished:
			counts.PublishedTools++
			if latest, err := u.repos.Tools.LatestPublished(ctx, d.ID); err == nil && latest != nil {
				counts.PublishedVersions++
			}
		case domain.ToolStatusDisabled:
			counts.DisabledTools++
		}
	}

	servers, serverTotal, err := u.repos.Servers.List(ctx, ports.Page{Offset: 0, Limit: 200})
	if err != nil {
		return counts, err
	}
	counts.Servers = serverTotal
	for _, s := range servers {
		if s.Enabled {
			counts.EnabledServers++
		}
	}
	return counts, nil
}

// List returns a paginated resource page for the requested kind.
func (u *UseCase) List(ctx context.Context, kind ResourceKind, f ListFilter, p ports.Page) (ResourcePage, error) {
	if u == nil {
		return ResourcePage{}, internalError("admin query use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return ResourcePage{}, err
	}
	page := normalizePage(p)
	switch strings.ToLower(string(kind)) {
	case string(KindService):
		items, total, err := u.repos.Services.List(ctx, ports.ListQuery{Search: f.Search, Status: domain.ServiceStatus(f.Status), Page: page})
		if err != nil {
			return ResourcePage{}, err
		}
		return ResourcePage{Items: items, Total: total, Page: pageNum(page), Size: page.Limit}, nil
	case string(KindServer):
		items, total, err := u.repos.Servers.List(ctx, page)
		if err != nil {
			return ResourcePage{}, err
		}
		return ResourcePage{Items: items, Total: total, Page: pageNum(page), Size: page.Limit}, nil
	case string(KindTool):
		items, total, err := u.repos.Tools.ListDrafts(ctx, ports.DraftFilter{Search: f.Search, Status: domain.ToolStatus(f.Status)}, page)
		if err != nil {
			return ResourcePage{}, err
		}
		return ResourcePage{Items: items, Total: total, Page: pageNum(page), Size: page.Limit}, nil
	default:
		return ResourcePage{}, fieldError(domain.CodeInvalidArguments, "kind", "unsupported resource kind")
	}
}

func normalizePage(p ports.Page) ports.Page {
	if p.Limit <= 0 {
		p.Limit = 20
	}
	if p.Limit > 200 {
		p.Limit = 200
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
	return p
}

func pageNum(p ports.Page) int { return p.Offset/p.Limit + 1 }

func fieldError(code, field, reason string) *domain.GatewayError {
	err := domain.NewError(domain.CategoryValidation, code, reason)
	err.Details = []domain.FieldDetail{{Field: field, Reason: reason}}
	return err
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

func normalize(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

var _ = sort.Strings
