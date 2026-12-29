// Package web serves the embedded management UI (REQ-0201, ADR-0015).
//
// The UI is a static, dependency-free single-page application embedded into
// the binary via go:embed. It is only an operations entry point: every
// validation and business rule is delegated to the management JSON API
// (internal/adapter/httpapi), which calls the application layer (V2R-08).
//
// Routes (admin-ui-v0.2.md §2):
//
//	/            -> Dashboard (served index.html)
//	/ui/services -> API Registry (client-side route -> index.html)
//	/ui/tools    -> Tool Designer (client-side route -> index.html)
//	/ui/servers  -> MCP Server (client-side route -> index.html)
//	/ui/audit    -> Audit (read-only, client-side route -> index.html)
//	/login       -> Login (anonymous static page -> index.html)
//	/assets/*    -> embedded static assets (app.js, app.css)
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed static
var assets embed.FS

const (
	basePathDefault = "/ui"
	assetsPrefix    = "/assets/"
)

// Handler is the UI http.Handler.
type Handler struct {
	uiBasePath string
	static     http.Handler
	index      []byte
}

// NewHandler builds the UI handler. uiBasePath defaults to /ui and must be an
// absolute path (config ui_base_path). static assets are served under /assets/.
func NewHandler(uiBasePath string) (*Handler, error) {
	base := strings.TrimRight(strings.TrimSpace(uiBasePath), "/")
	if base == "" || !strings.HasPrefix(base, "/") {
		base = basePathDefault
	}
	sub, err := fs.Sub(assets, "static")
	if err != nil {
		return nil, err
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		return nil, err
	}
	return &Handler{
		uiBasePath: base,
		static:     http.StripPrefix(assetsPrefix, http.FileServer(http.FS(sub))),
		index:      index,
	}, nil
}

// BasePath reports the configured UI base path (/ui).
func (h *Handler) BasePath() string {
	if h == nil {
		return basePathDefault
	}
	return h.uiBasePath
}

// Routes returns the http.Handler serving the UI and its assets.
func (h *Handler) Routes() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r == nil {
			http.NotFound(w, r)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, assetsPrefix):
			h.static.ServeHTTP(w, r)
		case h.isAppRoute(r.URL.Path):
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(h.index)
		default:
			http.NotFound(w, r)
		}
	})
}

// isAppRoute reports whether the path is one of the four functional areas that
// the single-page application renders client-side.
func (h *Handler) isAppRoute(p string) bool {
	clean := path.Clean(p)
	if clean == "/" || clean == "/index.html" {
		return true
	}
	if clean == h.uiBasePath || clean == "/login" {
		return true
	}
	for _, area := range []string{"/services", "/tools", "/servers", "/audit"} {
		if clean == h.uiBasePath+area {
			return true
		}
	}
	return false
}
