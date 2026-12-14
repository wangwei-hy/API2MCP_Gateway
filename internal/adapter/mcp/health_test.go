package mcp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

func TestNewHealthEndpointResolution(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		want     string
	}{
		{name: "empty uses contractual default", endpoint: "", want: "/healthz"},
		{name: "custom absolute path", endpoint: "/live", want: "/live"},
		{name: "root path", endpoint: "/", want: "/"},
		{name: "nested absolute path", endpoint: "/internal/healthz", want: "/internal/healthz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			health, err := NewHealth(tc.endpoint)
			if err != nil {
				t.Fatalf("NewHealth(%q): %v", tc.endpoint, err)
			}
			if health == nil {
				t.Fatalf("NewHealth(%q) = nil", tc.endpoint)
			}
			if got := health.Path(); got != tc.want {
				t.Fatalf("Path() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewHealthRejectsRelativeEndpoint(t *testing.T) {
	for _, endpoint := range []string{"healthz", "live/health", "./healthz", "http://example.test/healthz"} {
		t.Run(endpoint, func(t *testing.T) {
			health, err := NewHealth(endpoint)
			if health != nil {
				t.Fatalf("NewHealth(%q) = %+v, want nil", endpoint, health)
			}
			var gatewayErr *domain.GatewayError
			if !errors.As(err, &gatewayErr) {
				t.Fatalf("error type = %T, want *domain.GatewayError", err)
			}
			if gatewayErr.Category != domain.CategoryInternal || gatewayErr.Code != domain.CodeInternal {
				t.Fatalf("category/code = %q/%q, want %q/%q",
					gatewayErr.Category, gatewayErr.Code, domain.CategoryInternal, domain.CodeInternal)
			}
			if gatewayErr.Message == "" {
				t.Fatal("assembly error message must not be empty")
			}
		})
	}
}

func TestHealthHandlerGet(t *testing.T) {
	health, err := NewHealth("/healthz")
	if err != nil {
		t.Fatalf("NewHealth: %v", err)
	}

	recorder := httptest.NewRecorder()
	health.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	response := recorder.Result()
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.StatusCode)
	}
	if got := response.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if got := recorder.Body.String(); got != `{"status":"ok"}` {
		t.Fatalf("body = %q, want %q", got, `{"status":"ok"}`)
	}
}

func TestHealthHandlerMethodNotAllowed(t *testing.T) {
	health, err := NewHealth("/healthz")
	if err != nil {
		t.Fatalf("NewHealth: %v", err)
	}
	handler := health.Handler()

	for _, method := range []string{
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodHead,
		http.MethodOptions,
	} {
		t.Run(method, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(method, "/healthz", nil))
			response := recorder.Result()
			defer response.Body.Close()

			if response.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("%s status = %d, want 405", method, response.StatusCode)
			}
			if got := response.Header.Get("Allow"); got != http.MethodGet {
				t.Fatalf("Allow = %q, want GET", got)
			}
			if recorder.Body.Len() != 0 {
				t.Fatalf("%s body = %q, want empty", method, recorder.Body.String())
			}
		})
	}
}

func TestHealthHandlerIsPathIndependent(t *testing.T) {
	health, err := NewHealth("/healthz")
	if err != nil {
		t.Fatalf("NewHealth: %v", err)
	}
	handler := health.Handler()

	for _, path := range []string{"/", "/anything", "/mounted/elsewhere"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, recorder.Code)
		}
	}
}

func TestNilHealthReceiver(t *testing.T) {
	var health *Health
	if got := health.Path(); got != "" {
		t.Fatalf("Path() = %q, want empty", got)
	}

	recorder := httptest.NewRecorder()
	health.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("nil receiver handler status = %d, want 200", recorder.Code)
	}
}
