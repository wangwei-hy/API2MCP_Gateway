package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFourAreasServeIndex(t *testing.T) {
	h, err := NewHandler("/ui")
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	handler := h.Routes()
	for _, p := range []string{"/", "/ui/services", "/ui/tools", "/ui/servers"} {
		rec := get(handler, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d", p, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "API2MCP Gateway") || !strings.Contains(body, "/assets/app.js") {
			t.Fatalf("%s did not serve the app shell", p)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("%s content-type=%s", p, ct)
		}
	}
	if h.BasePath() != "/ui" {
		t.Fatalf("BasePath = %q", h.BasePath())
	}
}

func TestAssetsServed(t *testing.T) {
	h, err := NewHandler("/ui")
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	for _, asset := range []string{"/assets/app.js", "/assets/app.css"} {
		rec := get(h.Routes(), asset)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("%s status=%d len=%d", asset, rec.Code, rec.Body.Len())
		}
	}
}

func TestUnknownPathIs404(t *testing.T) {
	h, _ := NewHandler("/ui")
	rec := get(h.Routes(), "/ui/unknown")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path status=%d", rec.Code)
	}
}

func TestDefaultAndCustomBasePath(t *testing.T) {
	h, _ := NewHandler("")
	if h.BasePath() != "/ui" {
		t.Fatalf("default base = %q, want /ui", h.BasePath())
	}
	custom, _ := NewHandler("/admin")
	rec := get(custom.Routes(), "/admin/tools")
	if rec.Code != http.StatusOK {
		t.Fatalf("custom base status=%d", rec.Code)
	}
}

func TestIndexContainsNavigationAndNoSecrets(t *testing.T) {
	h, _ := NewHandler("/ui")
	body := get(h.Routes(), "/").Body.String()
	for _, want := range []string{"Dashboard", "API Registry", "Tool Designer", "MCP Server"} {
		if !strings.Contains(body, want) {
			t.Fatalf("index missing navigation %q", want)
		}
	}
	lower := strings.ToLower(body)
	for _, bad := range []string{"password", "secret", "authorization"} {
		if strings.Contains(lower, bad) {
			t.Fatalf("index contains %q", bad)
		}
	}
}
