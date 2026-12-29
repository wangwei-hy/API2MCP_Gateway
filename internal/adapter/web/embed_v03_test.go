// v0.3 web additions (T-V03-18): /login route, Audit nav and the deployment
// boundary disclaimers (single-tenant, confirmation advisory only).

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func v03Body(t *testing.T, path string) string {
	t.Helper()
	h, err := NewHandler("/ui")
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s status=%d", path, rec.Code)
	}
	return rec.Body.String()
}

func TestV03LoginRouteServesAppShell(t *testing.T) {
	body := v03Body(t, "/login")
	if !strings.Contains(body, "API2MCP Gateway") {
		t.Fatal("/login must serve the app shell")
	}
	if !strings.Contains(body, "app.js") {
		t.Fatal("/login must load app.js for the login form")
	}
}

func TestV03AuditNavPresent(t *testing.T) {
	body := v03Body(t, "/")
	if !strings.Contains(body, `href="/ui/audit"`) {
		t.Fatal("index must link the read-only Audit page")
	}
}

func TestV03DisclaimersPresent(t *testing.T) {
	body := v03Body(t, "/")
	for _, want := range []string{"单租户", "v0.8", "告知提醒", "不是访问控制", "安全边界"} {
		if !strings.Contains(body, want) {
			t.Fatalf("index missing disclaimer %q", want)
		}
	}
}

func TestV03NoCredentialPromises(t *testing.T) {
	body := strings.ToLower(v03Body(t, "/"))
	for _, bad := range []string{"tenant isolation is complete", "租户隔离已完成"} {
		if strings.Contains(body, bad) {
			t.Fatalf("index contains misleading promise %q", bad)
		}
	}
}
