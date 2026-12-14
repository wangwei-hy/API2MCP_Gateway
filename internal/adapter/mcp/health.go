// 提供仅接受 GET 的 /healthz 健康探针，返回固定 JSON；其他方法返回 405 与 Allow: GET。
// 该 handler 不访问领域层或上游，只用于本地就绪检查。

// Package mcp is the REQ-0105 transport adapter. It exposes the fixed-version
// MCP Streamable HTTP prototype and a stateless health endpoint, both as plain
// http.Handlers so the composition root can mount them on any mux
// (module-interfaces-v0.1.md §4.2).
//
// The package depends only on internal/domain, internal/application/ports and
// internal/application/toolcall (through toolcall.MCPUseCase). It never
// imports adapter/rest, adapter/logging, adapter/openapi or
// application/importpipeline (ADR-0002).
package mcp

import (
	"io"
	"net/http"
)

// Health is the stateless liveness probe handler (REQ-0101). It performs no
// I/O and holds no mutable state.
type Health struct {
	path string
}

// NewHealth builds the health handler for endpoint. An empty endpoint means
// the contractual default "/healthz" (DD-v0.1.md §2.2).
//
// A non-empty endpoint that is not an absolute path is an assembly error
// (Internal/INTERNAL): the configuration validator rejects it before startup,
// so reaching this branch means the composition root was wired incorrectly.
// NewHealth never panics for runtime input.
func NewHealth(endpoint string) (*Health, error) {
	if endpoint == "" {
		endpoint = "/healthz"
	}
	if endpoint[0] != '/' {
		return nil, newInternalError("health endpoint must be an absolute path")
	}
	return &Health{path: endpoint}, nil
}

// Path reports the configured health endpoint path.
func (h *Health) Path() string {
	if h == nil {
		return ""
	}
	return h.path
}

// Handler returns the path-independent health handler. GET returns
// 200 {"status":"ok"}; every other method returns 405 with Allow: GET.
func (h *Health) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
}
