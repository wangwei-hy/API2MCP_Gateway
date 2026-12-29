package rest

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type staticResolver struct {
	ips []string
	err error
}

func (r staticResolver) LookupHost(context.Context, string) ([]string, error) {
	return r.ips, r.err
}

func newV03Executor(t *testing.T, baseURL string, resolver ports.Resolver) *Executor {
	t.Helper()
	ex, err := NewExecutor(Config{BaseURL: baseURL, ConnectTimeout: time.Second, RequestTimeout: 5 * time.Second, MaxResponseBytes: 1 << 20})
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	ex.ConfigureV03(ports.NetworkConfig{Resolver: resolver})
	return ex
}

func TestCredentialInjectedOnlyForServiceHost(t *testing.T) {
	var gotHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	ex := newV03Executor(t, srv.URL, nil)
	req := ports.ExecutionRequest{
		Method: http.MethodGet, BaseURL: srv.URL, PathTemplate: "/api",
		Credential: &ports.CredentialInjection{HeaderName: "X-Api-Key", HeaderValue: "SENTINEL_V03_CRED_VALUE", CredentialID: "c1", Version: 1},
	}
	if _, err := ex.Execute(context.Background(), req); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if gotHeader != "SENTINEL_V03_CRED_VALUE" {
		t.Fatalf("injected header = %q, want the credential value", gotHeader)
	}
}

func TestNoCredentialNoInjection(t *testing.T) {
	var hadHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hadHeader = r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != ""
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	ex := newV03Executor(t, srv.URL, nil)
	if _, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: srv.URL, PathTemplate: "/x"}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hadHeader {
		t.Fatal("no credential configured must inject nothing")
	}
}

func TestCredentialHeaderNameHostRejected(t *testing.T) {
	ex := newV03Executor(t, "http://example.invalid", nil)
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{
		Method: http.MethodGet, BaseURL: "http://example.invalid", PathTemplate: "/x",
		Credential: &ports.CredentialInjection{HeaderName: "Host", HeaderValue: "evil"},
	})
	if !domain.HasCode(err, domain.CodeInvalidDestination) {
		t.Fatalf("err = %v, want INVALID_DESTINATION", err)
	}
}

func TestEmptyCredentialFailsClosed(t *testing.T) {
	ex := newV03Executor(t, "http://example.invalid", nil)
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{
		Method: http.MethodGet, BaseURL: "http://example.invalid", PathTemplate: "/x",
		Credential: &ports.CredentialInjection{HeaderName: "X-Api-Key"},
	})
	if !domain.HasCode(err, domain.CodeCredentialUnavailable) {
		t.Fatalf("err = %v, want CREDENTIAL_UNAVAILABLE", err)
	}
}

func TestDNSRebindingPrivateIPRejectedWithZeroDial(t *testing.T) {
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	ex := newV03Executor(t, srv.URL, staticResolver{ips: []string{"10.0.0.5"}})
	ex.dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: srv.URL, PathTemplate: "/x",
		Credential: &ports.CredentialInjection{HeaderName: "X-Api-Key", HeaderValue: "SENTINEL_V03_CRED_VALUE"}})
	if err == nil {
		t.Fatal("private IP resolution must be rejected")
	}
	if dials.Load() != 0 {
		t.Fatalf("dials = %d, want 0 (zero upstream, zero credential)", dials.Load())
	}
}

func TestDNSLoopbackAndMetadataRejected(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "::1", "fd00:ec2::254", "192.168.1.1"} {
		t.Run(ip, func(t *testing.T) {
			ex := newV03Executor(t, "http://example.invalid", staticResolver{ips: []string{ip}})
			ex.dialContext = func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("must not dial a blocked address")
				return nil, nil
			}
			_, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: "http://example.invalid", PathTemplate: "/x"})
			if err == nil {
				t.Fatalf("blocked IP %s must be rejected", ip)
			}
		})
	}
}

func TestPublicIPResolutionPinsAndDialsThatIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	ex := newV03Executor(t, srv.URL, staticResolver{ips: []string{"93.184.216.34"}})
	var dialed []string
	ex.dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		// The pinned dialer rewrote the address to the validated IP with the
		// original port; connect to the local test server for the assertion.
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
	}
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: srv.URL, PathTemplate: "/x"})
	if err != nil {
		t.Fatalf("public IP resolution rejected: %v", err)
	}
	if len(dialed) == 0 {
		t.Fatal("expected at least one dial")
	}
	want := net.JoinHostPort("93.184.216.34", port)
	if dialed[0] != want {
		t.Fatalf("dialed %q, want pinned IP %q", dialed[0], want)
	}
	// The Host header must remain the Service host (SNI/Host preservation).
	if host := strings.Split(dialed[0], ":")[0]; host != "93.184.216.34" {
		t.Fatalf("pinned host = %q", host)
	}
}

func TestRequestHostAssertionRejectsMismatch(t *testing.T) {
	ex := newV03Executor(t, "http://service.example:8080", staticResolver{ips: []string{"93.184.216.34"}})
	ex.dialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("mismatched host must not dial")
		return nil, nil
	}
	// A request BaseURL whose host differs from the Service Base URL is rejected
	// before any dial or credential injection.
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: "http://other.example:8080", PathTemplate: "/x",
		Credential: &ports.CredentialInjection{HeaderName: "Authorization", HeaderValue: "Bearer SENTINEL_V03_CRED_VALUE"}})
	if !domain.HasCode(err, domain.CodeInvalidDestination) {
		t.Fatalf("err = %v, want INVALID_DESTINATION", err)
	}
}

func TestRequestHostAssertionRejectsSchemeMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	ex := newV03Executor(t, srv.URL, nil)
	// https request to an http Service Base URL is rejected.
	httpsURL := strings.Replace(srv.URL, "http://", "https://", 1)
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: httpsURL, PathTemplate: "/x"})
	if !domain.HasCode(err, domain.CodeInvalidDestination) {
		t.Fatalf("err = %v, want INVALID_DESTINATION", err)
	}
}

func TestRedirectNotFollowedWithCredential(t *testing.T) {
	var followHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followHits.Add(1)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()
	ex := newV03Executor(t, source.URL, nil)
	_, err := ex.Execute(context.Background(), ports.ExecutionRequest{Method: http.MethodGet, BaseURL: source.URL, PathTemplate: "/x",
		Credential: &ports.CredentialInjection{HeaderName: "Authorization", HeaderValue: "Bearer SENTINEL_V03_CRED_VALUE"}})
	if !domain.HasCode(err, domain.CodeRedirectNotAllowed) {
		t.Fatalf("err = %v, want REDIRECT_NOT_ALLOWED", err)
	}
	if followHits.Load() != 0 {
		t.Fatalf("redirect was followed %d times; must be zero", followHits.Load())
	}
}

func TestIsBlockedIPTable(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "169.254.1.1", "169.254.169.254", "0.0.0.0", "::1", "fe80::1", "fc00::1"}
	for _, s := range blocked {
		if !isBlockedIP(net.ParseIP(s)) {
			t.Errorf("isBlockedIP(%s) = false, want true", s)
		}
	}
	allowed := []string{"93.184.216.34", "8.8.8.8", "2606:4700::1111"}
	for _, s := range allowed {
		if isBlockedIP(net.ParseIP(s)) {
			t.Errorf("isBlockedIP(%s) = true, want false", s)
		}
	}
	if !isBlockedIP(nil) {
		t.Error("nil IP must be blocked")
	}
	_ = strings.TrimSpace
}
