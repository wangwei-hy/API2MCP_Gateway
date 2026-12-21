// Package mcp adapter: v0.2 path-based MCP Server routing. The router always
// resolves the current persisted Endpoint, so Server creation/rename/enable/
// disable takes effect without restarting the process (A2-ARCH-03).
package mcp

import (
	"context"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ServerRouter maps an HTTP request path to an enabled McpServer.
type ServerRouter interface {
	Resolve(path string) (*domain.McpServer, error)
}

// Router resolves Endpoints through the persisted Server repository.
type Router struct {
	Servers ports.McpServerRepository
}

var _ ServerRouter = (*Router)(nil)

// NewRouter builds a Router from the injected repository bundle.
func NewRouter(repos ports.Repositories) (*Router, error) {
	if repos.Servers == nil {
		return nil, newInternalError("mcp server repository is required")
	}
	return &Router{Servers: repos.Servers}, nil
}

// Resolve returns the Server whose Endpoint equals path. No startup snapshot
// is cached: each request reads the repository. A missing Endpoint yields
// NOT_FOUND and a disabled Server yields SERVER_DISABLED, both without
// revealing associated Tool names or schemas (NFR-0209-2).
func (r *Router) Resolve(path string) (*domain.McpServer, error) {
	if r == nil || r.Servers == nil {
		return nil, newInternalError("mcp server repository is required")
	}
	server, err := r.Servers.GetByEndpoint(context.Background(), path)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "mcp server not found")
	}
	if !server.Enabled {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeServerDisabled, "mcp server is disabled")
	}
	return server, nil
}
