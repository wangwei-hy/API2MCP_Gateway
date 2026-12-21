package rest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/adapter/openapi"
	"github.com/api2mcp/gateway/internal/application/extractor"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/schemaconv"
	"github.com/api2mcp/gateway/internal/domain"
)

const (
	openAPIFixtureDir    = "../../../testdata/openapi"
	upstreamResponsesDir = "../../../testdata/e2e/upstream-responses"
)

// ---------------------------------------------------------------------------
// Shared helpers.
// ---------------------------------------------------------------------------

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return parsed
}

func newExecutor(t *testing.T, baseURL string, mutate func(*Config)) *Executor {
	t.Helper()
	cfg := Config{
		BaseURL:          baseURL,
		ConnectTimeout:   500 * time.Millisecond,
		RequestTimeout:   2 * time.Second,
		MaxResponseBytes: 1 << 20,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	executor, err := NewExecutor(cfg)
	if err != nil {
		t.Fatalf("NewExecutor(%+v): %v", cfg, err)
	}
	t.Cleanup(executor.client.CloseIdleConnections)
	return executor
}

func newCountingServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *int32) {
	t.Helper()
	var count int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&count, 1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &count
}

func requireGatewayError(t *testing.T, err error, category domain.ErrorCategory, code string) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s/%s, got nil", category, code)
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("expected *domain.GatewayError, got %T: %v", err, err)
	}
	if gatewayErr.Category != category || gatewayErr.Code != code {
		t.Fatalf("got %s/%s (%s), want %s/%s", gatewayErr.Category, gatewayErr.Code, gatewayErr.Message, category, code)
	}
	if strings.TrimSpace(gatewayErr.Message) == "" {
		t.Fatal("GatewayError.Message must not be empty")
	}
	return gatewayErr
}

func pathBinding(name string) domain.PropertyBinding {
	return domain.PropertyBinding{Name: name, In: domain.InPath, Required: true}
}

func getRequest(baseURL, template string) ports.ExecutionRequest {
	return ports.ExecutionRequest{Method: http.MethodGet, BaseURL: baseURL, PathTemplate: template}
}

func headerValues(headers map[string][]string, name string) []string {
	for key, values := range headers {
		if strings.EqualFold(key, name) {
			return values
		}
	}
	return nil
}

// blockingDialer records every dial and refuses it, so an unexpected outbound
// attempt fails fast instead of touching the network. Same-package tests set
// Executor.dialContext to it.
type blockingDialer struct {
	mu    sync.Mutex
	addrs []string
}

func (d *blockingDialer) dial(_ context.Context, _, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.addrs = append(d.addrs, addr)
	d.mu.Unlock()
	return nil, errors.New("outbound dial blocked by test")
}

func (d *blockingDialer) snapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.addrs...)
}

func (d *blockingDialer) count() int {
	return len(d.snapshot())
}

// restrictedDialer only permits the trusted test server address. Any redirect
// follow-up is recorded and refused.
type restrictedDialer struct {
	mu      sync.Mutex
	allowed string
	addrs   []string
}

func (d *restrictedDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.addrs = append(d.addrs, addr)
	d.mu.Unlock()
	if addr != d.allowed {
		return nil, errors.New("outbound dial blocked by test")
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, network, addr)
}

func (d *restrictedDialer) snapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.addrs...)
}

func installBlockingDial(executor *Executor) *blockingDialer {
	dialer := &blockingDialer{}
	executor.dialContext = dialer.dial
	return dialer
}

// ---------------------------------------------------------------------------
// Construction.
// ---------------------------------------------------------------------------

func TestNewExecutorValidation(t *testing.T) {
	t.Parallel()

	valid := Config{
		BaseURL:          "http://127.0.0.1:8080",
		ConnectTimeout:   time.Second,
		RequestTimeout:   time.Second,
		MaxResponseBytes: 1024,
	}
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "empty base url", mutate: func(c *Config) { c.BaseURL = "" }},
		{name: "relative base url", mutate: func(c *Config) { c.BaseURL = "/pets" }},
		{name: "unsupported scheme", mutate: func(c *Config) { c.BaseURL = "ftp://example.test" }},
		{name: "file scheme", mutate: func(c *Config) { c.BaseURL = "file:///etc/passwd" }},
		{name: "empty host", mutate: func(c *Config) { c.BaseURL = "http://" }},
		{name: "zero connect timeout", mutate: func(c *Config) { c.ConnectTimeout = 0 }},
		{name: "negative connect timeout", mutate: func(c *Config) { c.ConnectTimeout = -time.Second }},
		{name: "zero request timeout", mutate: func(c *Config) { c.RequestTimeout = 0 }},
		{name: "zero max response bytes", mutate: func(c *Config) { c.MaxResponseBytes = 0 }},
		{name: "negative max response bytes", mutate: func(c *Config) { c.MaxResponseBytes = -1 }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := valid
			tc.mutate(&cfg)
			executor, err := NewExecutor(cfg)
			if executor != nil {
				t.Fatalf("NewExecutor returned non-nil executor for invalid config")
			}
			requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		})
	}

	t.Run("valid config", func(t *testing.T) {
		t.Parallel()
		executor, err := NewExecutor(valid)
		if err != nil {
			t.Fatalf("NewExecutor(valid): %v", err)
		}
		if executor == nil {
			t.Fatal("NewExecutor(valid) returned nil executor")
		}
		executor.client.CloseIdleConnections()
	})

	t.Run("error does not echo the base url", func(t *testing.T) {
		t.Parallel()
		cfg := valid
		cfg.BaseURL = "http://secret.internal.example:8443"
		cfg.ConnectTimeout = 0
		_, err := NewExecutor(cfg)
		gatewayErr := requireGatewayError(t, err, domain.CategoryInternal, domain.CodeInternal)
		if strings.Contains(gatewayErr.Message, "secret.internal.example") {
			t.Fatalf("error message leaked the base URL: %q", gatewayErr.Message)
		}
	})
}

// ---------------------------------------------------------------------------
// Method validation.
// ---------------------------------------------------------------------------

func TestExecuteMethodValidation(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)

	for _, method := range []string{"", "get", "Put", "DELETE", "PATCH", "HEAD", "OPTIONS"} {
		_, err := executor.Execute(context.Background(), ports.ExecutionRequest{
			Method:       method,
			BaseURL:      server.URL,
			PathTemplate: "/x",
		})
		requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
	}

	if got := atomic.LoadInt32(count); got != 0 {
		t.Fatalf("upstream hit count = %d, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// Mapping: path/query/header/body.
// ---------------------------------------------------------------------------

type echoResponse struct {
	Method      string              `json:"method"`
	Path        string              `json:"path"`
	EscapedPath string              `json:"escaped_path"`
	RawQuery    string              `json:"raw_query"`
	Query       map[string][]string `json:"query"`
	Headers     map[string][]string `json:"headers"`
	Body        json.RawMessage     `json:"body"`
	BodyRaw     string              `json:"body_raw"`
}

func newEchoServer(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	return newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var bodyJSON any
		if len(body) > 0 {
			_ = json.Unmarshal(body, &bodyJSON)
		}
		response := map[string]any{
			"method":       r.Method,
			"path":         r.URL.Path,
			"escaped_path": r.URL.EscapedPath(),
			"raw_query":    r.URL.RawQuery,
			"query":        r.URL.Query(),
			"headers":      r.Header,
			"body":         bodyJSON,
			"body_raw":     string(body),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	})
}

func decodeEcho(t *testing.T, body map[string]any) echoResponse {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal echo body: %v", err)
	}
	var echo echoResponse
	if err := json.Unmarshal(raw, &echo); err != nil {
		t.Fatalf("decode echo body: %v", err)
	}
	return echo
}

func TestExecuteGETMapping(t *testing.T) {
	server, count := newEchoServer(t)
	executor := newExecutor(t, server.URL, nil)

	request := ports.ExecutionRequest{
		Method:       http.MethodGet,
		BaseURL:      server.URL,
		PathTemplate: "/pets/{id}",
		PathValues:   map[string]string{"id": "10"},
		PathBindings: []domain.PropertyBinding{pathBinding("id")},
		Query: map[string]any{
			"verbose": true,
			"ratio":   float64(0.5),
			"big":     json.Number("9007199254740993"),
			"tag":     "hello world",
			"multi":   []any{"a", json.Number("2"), true},
		},
		Headers: map[string]string{"X-Trace-Tag": "trace-1"},
	}

	result, err := executor.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d, want 200", result.StatusCode)
	}
	if result.Empty {
		t.Fatal("Empty = true, want false")
	}
	if result.DurationMS < 0 {
		t.Fatalf("DurationMS = %d, want >= 0", result.DurationMS)
	}
	echo := decodeEcho(t, result.Body)

	if echo.Method != http.MethodGet {
		t.Fatalf("upstream method = %q, want GET", echo.Method)
	}
	if echo.Path != "/pets/10" {
		t.Fatalf("upstream path = %q, want /pets/10", echo.Path)
	}
	if echo.EscapedPath != "/pets/10" {
		t.Fatalf("upstream escaped path = %q, want /pets/10", echo.EscapedPath)
	}

	wantQuery := map[string][]string{
		"verbose": {"true"},
		"ratio":   {"0.5"},
		"big":     {"9007199254740993"},
		"tag":     {"hello world"},
		"multi":   {"a", "2", "true"},
	}
	for name, want := range wantQuery {
		if got := echo.Query[name]; !reflect.DeepEqual(got, want) {
			t.Fatalf("query %q = %#v, want %#v (raw query %q)", name, got, want, echo.RawQuery)
		}
	}
	if got := headerValues(echo.Headers, "X-Trace-Tag"); !reflect.DeepEqual(got, []string{"trace-1"}) {
		t.Fatalf("X-Trace-Tag = %#v, want [trace-1]", got)
	}
	if echo.BodyRaw != "" {
		t.Fatalf("GET body = %q, want empty", echo.BodyRaw)
	}

	// Inbound client headers do not exist in this API, so the only headers the
	// upstream may see are the configured ones plus net/http defaults.
	for _, sensitive := range []string{"Authorization", "Cookie", "X-API-Key"} {
		if got := headerValues(echo.Headers, sensitive); len(got) != 0 {
			t.Fatalf("upstream unexpectedly received %s = %#v", sensitive, got)
		}
	}

	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("upstream hit count = %d, want 1", got)
	}
}

func TestExecuteConfiguredSensitiveHeaderIsSent(t *testing.T) {
	server, _ := newEchoServer(t)
	executor := newExecutor(t, server.URL, nil)

	request := ports.ExecutionRequest{
		Method:       http.MethodGet,
		BaseURL:      server.URL,
		PathTemplate: "/echo",
		Headers: map[string]string{
			"Authorization": "Bearer configured-value",
			"X-API-Key":     "configured-key",
			"Cookie":        "configured=cookie",
		},
	}
	result, err := executor.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	echo := decodeEcho(t, result.Body)

	if got := headerValues(echo.Headers, "Authorization"); !reflect.DeepEqual(got, []string{"Bearer configured-value"}) {
		t.Fatalf("Authorization = %#v", got)
	}
	if got := headerValues(echo.Headers, "X-API-Key"); !reflect.DeepEqual(got, []string{"configured-key"}) {
		t.Fatalf("X-API-Key = %#v", got)
	}
	if got := headerValues(echo.Headers, "Cookie"); !reflect.DeepEqual(got, []string{"configured=cookie"}) {
		t.Fatalf("Cookie = %#v", got)
	}
}

func TestExecutePOSTMapping(t *testing.T) {
	server, count := newEchoServer(t)
	executor := newExecutor(t, server.URL, nil)

	request := ports.ExecutionRequest{
		Method:       http.MethodPost,
		BaseURL:      server.URL,
		PathTemplate: "/pets/{id}",
		PathValues:   map[string]string{"id": "42"},
		PathBindings: []domain.PropertyBinding{pathBinding("id")},
		Headers:      map[string]string{"X-Trace-Tag": "post-1"},
		Body: map[string]any{
			"name":   "Fido",
			"age":    json.Number("9007199254740993"),
			"active": true,
		},
	}

	result, err := executor.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	echo := decodeEcho(t, result.Body)

	if echo.Method != http.MethodPost {
		t.Fatalf("upstream method = %q, want POST", echo.Method)
	}
	if echo.Path != "/pets/42" {
		t.Fatalf("upstream path = %q, want /pets/42", echo.Path)
	}
	if got := headerValues(echo.Headers, "Content-Type"); !reflect.DeepEqual(got, []string{"application/json"}) {
		t.Fatalf("Content-Type = %#v, want application/json", got)
	}
	if !strings.Contains(echo.BodyRaw, `"age":9007199254740993`) {
		t.Fatalf("body %q lost json.Number precision", echo.BodyRaw)
	}
	var received map[string]any
	decoder := json.NewDecoder(strings.NewReader(echo.BodyRaw))
	decoder.UseNumber()
	if err := decoder.Decode(&received); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if received["name"] != "Fido" {
		t.Fatalf("body.name = %#v", received["name"])
	}
	if received["active"] != true {
		t.Fatalf("body.active = %#v", received["active"])
	}
	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("upstream hit count = %d, want 1", got)
	}
}

func TestExecutePathEscaping(t *testing.T) {
	server, _ := newEchoServer(t)
	executor := newExecutor(t, server.URL, nil)

	const pathValue = "a/b c%d 猫"
	request := ports.ExecutionRequest{
		Method:       http.MethodGet,
		BaseURL:      server.URL,
		PathTemplate: "/files/{name}",
		PathValues:   map[string]string{"name": pathValue},
		PathBindings: []domain.PropertyBinding{pathBinding("name")},
	}
	result, err := executor.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	echo := decodeEcho(t, result.Body)

	const wantEscaped = "/files/a%2Fb%20c%25d%20%E7%8C%AB"
	if echo.EscapedPath != wantEscaped {
		t.Fatalf("escaped path = %q, want %q", echo.EscapedPath, wantEscaped)
	}
	if echo.Path != "/files/a/b c%d 猫" {
		t.Fatalf("path = %q, want decoded path", echo.Path)
	}
}

func TestExecuteRepeatedPlaceholder(t *testing.T) {
	server, _ := newEchoServer(t)
	executor := newExecutor(t, server.URL, nil)

	request := ports.ExecutionRequest{
		Method:       http.MethodGet,
		BaseURL:      server.URL,
		PathTemplate: "/pairs/{id}/{id}",
		PathValues:   map[string]string{"id": "7"},
		PathBindings: []domain.PropertyBinding{pathBinding("id")},
	}
	result, err := executor.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	echo := decodeEcho(t, result.Body)
	if echo.Path != "/pairs/7/7" {
		t.Fatalf("path = %q, want /pairs/7/7", echo.Path)
	}
}

// ---------------------------------------------------------------------------
// Pre-outbound validation: path values, query, headers, body.
// ---------------------------------------------------------------------------

func TestExecutePathValueValidation(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)

	cases := []struct {
		name string
		req  ports.ExecutionRequest
	}{
		{
			name: "missing path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
			},
		},
		{
			name: "empty path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": ""},
			},
		},
		{
			name: "extra path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": "1", "other": "2"},
			},
		},
		{
			name: "binding without placeholder",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": "1"},
			},
		},
		{
			name: "placeholder without binding",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
			},
		},
		{
			name: "unmatched open brace",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id",
			},
		},
		{
			name: "stray close brace",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/id}",
			},
		},
		{
			name: "empty placeholder",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{}",
			},
		},
		{
			name: "duplicate path binding",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id"), pathBinding("id")},
				PathValues:   map[string]string{"id": "1"},
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			_, err := executor.Execute(context.Background(), tc.req)
			requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
		})
	}

	if got := atomic.LoadInt32(count); got != 0 {
		t.Fatalf("upstream hit count = %d, want 0", got)
	}
}

func TestExecuteQueryValidation(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)

	invalid := []any{
		int(1),
		int64(1),
		uint(1),
		nil,
		map[string]any{"a": 1},
		[]string{"a"},
		[]any{int(1)},
		[]any{[]any{"nested"}},
	}
	for _, value := range invalid {
		request := getRequest(server.URL, "/x")
		request.Query = map[string]any{"q": value}
		_, err := executor.Execute(context.Background(), request)
		requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
	}

	if got := atomic.LoadInt32(count); got != 0 {
		t.Fatalf("upstream hit count = %d, want 0", got)
	}
}

func TestExecuteHeaderValidation(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)

	cases := []struct {
		name   string
		header string
		value  string
	}{
		{name: "space in name", header: "Bad Header", value: "x"},
		{name: "colon in name", header: "X-Bad:", value: "x"},
		{name: "newline in name", header: "X-Bad\n", value: "x"},
		{name: "empty name", header: "", value: "x"},
		{name: "crlf value", header: "X-Test", value: "a\r\nX-Injected: 1"},
		{name: "lf value", header: "X-Test", value: "a\nb"},
		{name: "nul value", header: "X-Test", value: "a\x00b"},
		{name: "control value", header: "X-Test", value: "a\x01b"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			request := getRequest(server.URL, "/x")
			request.Headers = map[string]string{tc.header: tc.value}
			_, err := executor.Execute(context.Background(), request)
			requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)
		})
	}

	if got := atomic.LoadInt32(count); got != 0 {
		t.Fatalf("upstream hit count = %d, want 0", got)
	}
}

func TestExecuteBodyMarshalError(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)

	request := ports.ExecutionRequest{
		Method:       http.MethodPost,
		BaseURL:      server.URL,
		PathTemplate: "/x",
		Body:         map[string]any{"bad": func() {}},
	}
	_, err := executor.Execute(context.Background(), request)
	requireGatewayError(t, err, domain.CategoryValidation, domain.CodeInvalidArguments)

	if got := atomic.LoadInt32(count); got != 0 {
		t.Fatalf("upstream hit count = %d, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// Final destination assertion (AR-02).
// ---------------------------------------------------------------------------

func TestExecuteDestinationValidation(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)
	dialer := installBlockingDial(executor)

	cases := []struct {
		name string
		req  ports.ExecutionRequest
	}{
		{
			name: "at sign host reinterpretation",
			req:  getRequest(server.URL, "@evil.example/x"),
		},
		{
			name: "absolute url template",
			req:  getRequest(server.URL, "http://evil.example/x"),
		},
		{
			name: "dot dot template",
			req:  getRequest(server.URL, "/a/../b"),
		},
		{
			name: "single dot template",
			req:  getRequest(server.URL, "/a/./b"),
		},
		{
			name: "encoded dot dot template",
			req:  getRequest(server.URL, "/pets/%2e%2e/x"),
		},
		{
			name: "encoded slash dot dot template",
			req:  getRequest(server.URL, "/..%2Fetc"),
		},
		{
			name: "dot dot path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": ".."},
			},
		},
		{
			name: "single dot path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": "."},
			},
		},
		{
			name: "encoded dot dot path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": "%2e%2e"},
			},
		},
		{
			name: "double encoded dot dot path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": "%252e%252e"},
			},
		},
		{
			name: "encoded slash traversal path value",
			req: ports.ExecutionRequest{
				Method: http.MethodGet, BaseURL: server.URL, PathTemplate: "/pets/{id}",
				PathBindings: []domain.PropertyBinding{pathBinding("id")},
				PathValues:   map[string]string{"id": "%2F..%2Fetc"},
			},
		},
		{
			name: "file scheme request base url",
			req:  getRequest("file:///etc/passwd", "/x"),
		},
		{
			name: "request base url with userinfo",
			req:  getRequest("http://user:secret@127.0.0.1:8080", "/x"),
		},
		{
			name: "request base url with empty host",
			req:  getRequest("http://", "/x"),
		},
		{
			name: "relative request base url",
			req:  getRequest("/relative/base", "/x"),
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			_, err := executor.Execute(context.Background(), tc.req)
			requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeInvalidDestination)
		})
	}

	if got := atomic.LoadInt32(count); got != 0 {
		t.Fatalf("upstream hit count = %d, want 0", got)
	}
	if got := dialer.count(); got != 0 {
		t.Fatalf("dial count = %d, want 0 (addresses: %v)", got, dialer.snapshot())
	}
}

func TestAssertDestinationUsesRequestBaseURLHost(t *testing.T) {
	t.Parallel()

	executor := newExecutor(t, "http://configured.example:8080", nil)
	const requestBaseURL = "http://service.example:9091"
	cases := []struct {
		name     string
		finalURL string
		template string
		baseURL  string
		wantErr  bool
	}{
		{
			name:     "matching request base host",
			finalURL: "http://service.example:9091/pets",
			template: "/pets",
			baseURL:  requestBaseURL,
		},
		{
			name:     "matching host but different port",
			finalURL: "http://service.example:9090/pets",
			template: "/pets",
			baseURL:  requestBaseURL,
			wantErr:  true,
		},
		{
			name:     "configured host is not allowed when request base is set",
			finalURL: "http://configured.example:8080/pets",
			template: "/pets",
			baseURL:  requestBaseURL,
			wantErr:  true,
		},
		{
			name:     "absolute template host differs from request base",
			finalURL: "http://evil.example/pets",
			template: "http://evil.example/pets",
			baseURL:  requestBaseURL,
			wantErr:  true,
		},
		{
			name:     "empty request base falls back to configured host",
			finalURL: "http://configured.example:8080/pets",
			template: "/pets",
			baseURL:  "",
		},
		{
			name:     "empty request base rejects other hosts",
			finalURL: "http://service.example:9091/pets",
			template: "/pets",
			baseURL:  "",
			wantErr:  true,
		},
		{
			name:     "request base with userinfo",
			finalURL: "http://service.example:9091/pets",
			template: "/pets",
			baseURL:  "http://user:secret@service.example:9091",
			wantErr:  true,
		},
		{
			name:     "request base with non-http scheme",
			finalURL: "http://service.example:9091/pets",
			template: "/pets",
			baseURL:  "ftp://service.example:9091",
			wantErr:  true,
		},
		{
			name:     "request base with empty host",
			finalURL: "http://service.example:9091/pets",
			template: "/pets",
			baseURL:  "http://",
			wantErr:  true,
		},
		{
			name:     "relative request base",
			finalURL: "http://service.example:9091/pets",
			template: "/pets",
			baseURL:  "/service",
			wantErr:  true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := executor.assertDestination(mustParseURL(t, tc.finalURL), tc.template, tc.baseURL)
			if tc.wantErr {
				requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeInvalidDestination)
				return
			}
			if err != nil {
				t.Fatalf("assertDestination: %v", err)
			}
		})
	}
}

func TestExecuteUsesRequestBaseURLHost(t *testing.T) {
	serverA, countA := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"server":"A"}`)
	})
	serverB, countB := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"server":"B"}`)
	})
	executor := newExecutor(t, serverA.URL, nil)

	result, err := executor.Execute(context.Background(), getRequest(serverB.URL, "/echo"))
	if err != nil {
		t.Fatalf("Execute with request BaseURL B: %v", err)
	}
	if got := result.Body["server"]; got != "B" {
		t.Fatalf("upstream response server = %#v, want B", got)
	}
	if got := atomic.LoadInt32(countB); got != 1 {
		t.Fatalf("request BaseURL server hit count = %d, want 1", got)
	}
	if got := atomic.LoadInt32(countA); got != 0 {
		t.Fatalf("configured server hit count = %d, want 0", got)
	}
}

func TestExecuteEmptyRequestBaseURLFallsBackToConfiguredBaseURL(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"configured":true}`)
	})
	executor := newExecutor(t, server.URL, nil)

	request := ports.ExecutionRequest{
		Method:       http.MethodGet,
		BaseURL:      "",
		PathTemplate: "/pets",
	}
	result, err := executor.Execute(context.Background(), request)
	if err != nil {
		t.Fatalf("Execute with empty request BaseURL: %v", err)
	}
	if got := result.Body["configured"]; got != true {
		t.Fatalf("upstream response configured = %#v, want true", got)
	}
	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("configured upstream hit count = %d, want 1", got)
	}

	t.Run("absolute template cannot override fallback host", func(t *testing.T) {
		server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		executor := newExecutor(t, server.URL, nil)
		dialer := installBlockingDial(executor)

		_, err := executor.Execute(context.Background(), ports.ExecutionRequest{
			Method:       http.MethodGet,
			BaseURL:      "",
			PathTemplate: "@evil.example/x",
		})
		requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeInvalidDestination)
		if got := atomic.LoadInt32(count); got != 0 {
			t.Fatalf("upstream hit count = %d, want 0", got)
		}
		if got := dialer.count(); got != 0 {
			t.Fatalf("dial count = %d, want 0 (addresses: %v)", got, dialer.snapshot())
		}
	})
}

// ---------------------------------------------------------------------------
// Redirects.
// ---------------------------------------------------------------------------

func TestExecuteRedirectNotFollowed(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		location string
	}{
		{name: "metadata 302", status: http.StatusFound, location: "http://169.254.169.254/latest/meta-data/"},
		{name: "loopback 307", status: http.StatusTemporaryRedirect, location: "http://127.0.0.1/redirect-target"},
		{name: "private 301", status: http.StatusMovedPermanently, location: "http://10.0.0.1/redirect-target"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", tc.location)
				w.WriteHeader(tc.status)
			})
			executor := newExecutor(t, server.URL, nil)
			trusted := strings.TrimPrefix(server.URL, "http://")
			dialer := &restrictedDialer{allowed: trusted}
			executor.dialContext = dialer.dial

			_, err := executor.Execute(context.Background(), getRequest(server.URL, "/redirect"))
			requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeRedirectNotAllowed)

			if got := atomic.LoadInt32(count); got != 1 {
				t.Fatalf("upstream hit count = %d, want 1", got)
			}
			time.Sleep(150 * time.Millisecond)
			if got := atomic.LoadInt32(count); got != 1 {
				t.Fatalf("upstream hit count after wait = %d, want 1 (redirect followed)", got)
			}
			for _, addr := range dialer.snapshot() {
				if addr != trusted {
					t.Fatalf("unexpected dial to %q (redirect followed); allowed %q", addr, trusted)
				}
			}
		})
	}

	t.Run("local target not contacted", func(t *testing.T) {
		target, targetCount := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", target.URL+"/next")
			w.WriteHeader(http.StatusFound)
		})
		executor := newExecutor(t, server.URL, nil)

		_, err := executor.Execute(context.Background(), getRequest(server.URL, "/redirect"))
		requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeRedirectNotAllowed)

		if got := atomic.LoadInt32(count); got != 1 {
			t.Fatalf("redirecting server hit count = %d, want 1", got)
		}
		if got := atomic.LoadInt32(targetCount); got != 0 {
			t.Fatalf("redirect target hit count = %d, want 0", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Timeouts, connection failures and cancellation.
// ---------------------------------------------------------------------------

func TestExecuteRequestTimeout(t *testing.T) {
	server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	})
	executor := newExecutor(t, server.URL, func(c *Config) {
		c.RequestTimeout = 50 * time.Millisecond
	})

	start := time.Now()
	_, err := executor.Execute(context.Background(), getRequest(server.URL, "/slow"))
	elapsed := time.Since(start)

	requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeUpstreamTimeout)
	if elapsed > 2*time.Second {
		t.Fatalf("request timeout took %v, expected roughly 50ms", elapsed)
	}
	if got := atomic.LoadInt32(count); got != 1 {
		t.Fatalf("upstream hit count = %d, want 1", got)
	}
}

func TestExecuteConnectionFailure(t *testing.T) {
	executor := newExecutor(t, "http://127.0.0.1:1", func(c *Config) {
		c.ConnectTimeout = 200 * time.Millisecond
		c.RequestTimeout = time.Second
	})

	_, err := executor.Execute(context.Background(), getRequest("http://127.0.0.1:1", "/x"))
	requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeUpstreamConnectFailed)
}

type timeoutTestError struct{}

func (timeoutTestError) Error() string   { return "timeout" }
func (timeoutTestError) Timeout() bool   { return true }
func (timeoutTestError) Temporary() bool { return true }

func TestClassifyTransportError(t *testing.T) {
	t.Parallel()

	t.Run("dial timeout", func(t *testing.T) {
		t.Parallel()
		err := &net.OpError{Op: "dial", Net: "tcp", Err: timeoutTestError{}}
		requireGatewayError(t, classifyTransportError(context.Background(), err), domain.CategoryUpstream, domain.CodeConnectTimeout)
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		t.Parallel()
		requireGatewayError(t, classifyTransportError(context.Background(), context.DeadlineExceeded), domain.CategoryUpstream, domain.CodeUpstreamTimeout)
	})

	t.Run("non dial net timeout", func(t *testing.T) {
		t.Parallel()
		err := &net.OpError{Op: "read", Net: "tcp", Err: timeoutTestError{}}
		requireGatewayError(t, classifyTransportError(context.Background(), err), domain.CategoryUpstream, domain.CodeUpstreamTimeout)
	})

	t.Run("connection refused", func(t *testing.T) {
		t.Parallel()
		err := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		requireGatewayError(t, classifyTransportError(context.Background(), err), domain.CategoryUpstream, domain.CodeUpstreamConnectFailed)
	})

	t.Run("dial error without timeout", func(t *testing.T) {
		t.Parallel()
		requireGatewayError(t, classifyTransportError(context.Background(), errors.New("dns failure")), domain.CategoryUpstream, domain.CodeUpstreamConnectFailed)
	})

	t.Run("parent canceled wins", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := classifyTransportError(ctx, &net.OpError{Op: "dial", Err: timeoutTestError{}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("classifyTransportError() = %v, want context.Canceled", err)
		}
	})
}

func TestClassifyReadError(t *testing.T) {
	t.Parallel()

	t.Run("parent canceled wins", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := classifyReadError(ctx, errors.New("read failed"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("classifyReadError() = %v, want context.Canceled", err)
		}
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		t.Parallel()
		requireGatewayError(t, classifyReadError(context.Background(), context.DeadlineExceeded), domain.CategoryUpstream, domain.CodeUpstreamTimeout)
	})

	t.Run("net timeout", func(t *testing.T) {
		t.Parallel()
		requireGatewayError(t, classifyReadError(context.Background(), timeoutTestError{}), domain.CategoryUpstream, domain.CodeUpstreamTimeout)
	})

	t.Run("unexpected read failure", func(t *testing.T) {
		t.Parallel()
		requireGatewayError(t, classifyReadError(context.Background(), errors.New("reset")), domain.CategoryInternal, domain.CodeInternal)
	})
}

func TestExecuteCancellation(t *testing.T) {
	t.Run("parent canceled", func(t *testing.T) {
		requestStarted := make(chan struct{})
		handlerDone := make(chan struct{})
		var startOnce sync.Once
		var doneOnce sync.Once

		server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
			startOnce.Do(func() { close(requestStarted) })
			<-r.Context().Done()
			doneOnce.Do(func() { close(handlerDone) })
		})
		executor := newExecutor(t, server.URL, func(c *Config) {
			c.RequestTimeout = 5 * time.Second
		})

		before := runtime.NumGoroutine()
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() {
			_, err := executor.Execute(ctx, getRequest(server.URL, "/slow"))
			result <- err
		}()

		select {
		case <-requestStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("upstream request did not start")
		}
		cancel()

		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Execute error = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Execute did not return after cancellation")
		}

		select {
		case <-handlerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("upstream handler did not observe cancellation")
		}

		time.Sleep(150 * time.Millisecond)
		if got := atomic.LoadInt32(count); got != 1 {
			t.Fatalf("upstream hit count = %d, want 1 (cancel must not retry)", got)
		}
		if after := runtime.NumGoroutine(); after > before+10 {
			t.Fatalf("goroutine count grew from %d to %d after cancellation", before, after)
		}
	})

	t.Run("parent deadline", func(t *testing.T) {
		server, _ := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		})
		executor := newExecutor(t, server.URL, func(c *Config) {
			c.RequestTimeout = 5 * time.Second
		})

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := executor.Execute(ctx, getRequest(server.URL, "/slow"))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Execute error = %v, want context.DeadlineExceeded", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Response limits, status codes and decoding.
// ---------------------------------------------------------------------------

func TestExecuteResponseTooLarge(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(upstreamResponsesDir, "large.json"))
	if err != nil {
		t.Fatalf("read large.json: %v", err)
	}
	if int64(len(data)) <= 64 {
		t.Fatalf("large.json is %d bytes, want > 64", len(data))
	}

	// net/http drains and reuses a connection when the body is closed before
	// EOF, so the observable evidence of Body.Close() is the connection
	// returning to idle (or being closed), not necessarily StateClosed.
	var released int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateIdle || state == http.StateClosed {
			atomic.AddInt32(&released, 1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)

	executor := newExecutor(t, server.URL, func(c *Config) {
		c.MaxResponseBytes = 64
	})
	_, err = executor.Execute(context.Background(), getRequest(server.URL, "/large"))
	requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeResponseTooLarge)

	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&released) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if atomic.LoadInt32(&released) == 0 {
		t.Fatal("response body was not closed/released after RESPONSE_TOO_LARGE")
	}
}

func TestExecuteResponseSizeBoundary(t *testing.T) {
	// 64-byte and 65-byte valid JSON objects exercise the exact LimitReader
	// boundary (MaxResponseBytes = 64).
	body64 := `{"k":"` + strings.Repeat("a", 56) + `"}`
	body65 := `{"k":"` + strings.Repeat("a", 57) + `"}`
	if len(body64) != 64 || len(body65) != 65 {
		t.Fatalf("test fixture lengths = %d, %d; want 64, 65", len(body64), len(body65))
	}

	cases := []struct {
		name    string
		body    string
		wantToo bool
	}{
		{name: "exactly max", body: body64},
		{name: "one over max", body: body65, wantToo: true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			})
			executor := newExecutor(t, server.URL, func(c *Config) {
				c.MaxResponseBytes = 64
			})
			result, err := executor.Execute(context.Background(), getRequest(server.URL, "/body"))
			if tc.wantToo {
				requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeResponseTooLarge)
				return
			}
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result.Empty {
				t.Fatal("Empty = true, want false")
			}
			if result.Body == nil {
				t.Fatal("Body = nil, want decoded object")
			}
		})
	}
}

type responseDescriptor struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

func newDescriptorServer(t *testing.T, name string) (*httptest.Server, *int32) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(upstreamResponsesDir, name))
	if err != nil {
		t.Fatalf("read response fixture %s: %v", name, err)
	}
	var descriptor responseDescriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		t.Fatalf("decode response fixture %s: %v", name, err)
	}
	return newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		for key, value := range descriptor.Headers {
			w.Header().Set(key, value)
		}
		w.WriteHeader(descriptor.Status)
		if descriptor.Body != "" {
			_, _ = io.WriteString(w, descriptor.Body)
		}
	})
}

func newRawFixtureServer(t *testing.T, name, contentType string) (*httptest.Server, *int32) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(upstreamResponsesDir, name))
	if err != nil {
		t.Fatalf("read response fixture %s: %v", name, err)
	}
	return newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})
}

func TestExecuteStatusAndDecode(t *testing.T) {
	cases := []struct {
		name         string
		fixture      string
		rawFixture   string
		contentType  string
		status       int
		body         string
		wantStatus   int
		wantEmpty    bool
		wantBody     map[string]any
		wantCategory domain.ErrorCategory
		wantCode     string
	}{
		{
			name: "400", fixture: "4xx.json", wantStatus: http.StatusBadRequest,
			wantCategory: domain.CategoryUpstream, wantCode: domain.CodeUpstreamHTTPStatus,
		},
		{
			name: "500", fixture: "5xx.json", wantStatus: http.StatusInternalServerError,
			wantCategory: domain.CategoryUpstream, wantCode: domain.CodeUpstreamHTTPStatus,
		},
		{
			name: "non json text", rawFixture: "non-json.txt", contentType: "text/plain", wantStatus: http.StatusOK,
			wantCategory: domain.CategoryTransformation, wantCode: domain.CodeResponseDecode,
		},
		{
			name: "json array root", contentType: "application/json", status: http.StatusOK, wantStatus: http.StatusOK, body: `[1,2]`,
			wantCategory: domain.CategoryTransformation, wantCode: domain.CodeResponseDecode,
		},
		{
			name: "json null root", contentType: "application/json", status: http.StatusOK, wantStatus: http.StatusOK, body: `null`,
			wantCategory: domain.CategoryTransformation, wantCode: domain.CodeResponseDecode,
		},
		{
			name: "json whitespace", contentType: "application/json", status: http.StatusOK, wantStatus: http.StatusOK, body: "   ",
			wantCategory: domain.CategoryTransformation, wantCode: domain.CodeResponseDecode,
		},
		{
			name: "empty object", contentType: "application/json", status: http.StatusOK, wantStatus: http.StatusOK, body: `{}`,
			wantBody: map[string]any{},
		},
		{
			name: "object body", fixture: "200-json.json", wantStatus: http.StatusOK,
			wantBody: map[string]any{"ok": true},
		},
		{
			name: "204 empty", fixture: "204-empty.json", wantStatus: http.StatusNoContent, wantEmpty: true,
		},
		{
			name: "200 empty", fixture: "200-empty.json", wantStatus: http.StatusOK, wantEmpty: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var (
				server *httptest.Server
				count  *int32
			)
			switch {
			case tc.fixture != "":
				server, count = newDescriptorServer(t, tc.fixture)
			case tc.rawFixture != "":
				server, count = newRawFixtureServer(t, tc.rawFixture, tc.contentType)
			default:
				status := tc.status
				body := tc.body
				contentType := tc.contentType
				server, count = newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
					if contentType != "" {
						w.Header().Set("Content-Type", contentType)
					}
					w.WriteHeader(status)
					_, _ = io.WriteString(w, body)
				})
			}

			executor := newExecutor(t, server.URL, nil)
			result, err := executor.Execute(context.Background(), getRequest(server.URL, "/response"))

			if tc.wantCode != "" {
				gatewayErr := requireGatewayError(t, err, tc.wantCategory, tc.wantCode)
				if tc.wantCode == domain.CodeUpstreamHTTPStatus {
					if gatewayErr.UpstreamStatus != tc.wantStatus {
						t.Fatalf("UpstreamStatus = %d, want %d", gatewayErr.UpstreamStatus, tc.wantStatus)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result.StatusCode != tc.wantStatus {
				t.Fatalf("StatusCode = %d, want %d", result.StatusCode, tc.wantStatus)
			}
			if result.Empty != tc.wantEmpty {
				t.Fatalf("Empty = %v, want %v", result.Empty, tc.wantEmpty)
			}
			if tc.wantEmpty && result.Body != nil {
				t.Fatalf("Body = %#v, want nil for empty response", result.Body)
			}
			if !tc.wantEmpty && !reflect.DeepEqual(result.Body, tc.wantBody) {
				t.Fatalf("Body = %#v, want %#v", result.Body, tc.wantBody)
			}
			if result.DurationMS < 0 {
				t.Fatalf("DurationMS = %d, want >= 0", result.DurationMS)
			}
			if got := atomic.LoadInt32(count); got != 1 {
				t.Fatalf("upstream hit count = %d, want 1", got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// No retry (POST count must be exactly one).
// ---------------------------------------------------------------------------

func TestExecutePostNoRetry(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
			}
		})
		executor := newExecutor(t, server.URL, func(c *Config) {
			c.RequestTimeout = 50 * time.Millisecond
		})

		request := ports.ExecutionRequest{Method: http.MethodPost, BaseURL: server.URL, PathTemplate: "/slow"}
		_, err := executor.Execute(context.Background(), request)
		requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeUpstreamTimeout)

		time.Sleep(150 * time.Millisecond)
		if got := atomic.LoadInt32(count); got != 1 {
			t.Fatalf("POST upstream hit count = %d, want exactly 1", got)
		}
	})

	t.Run("http 500", func(t *testing.T) {
		server, count := newDescriptorServer(t, "5xx.json")
		executor := newExecutor(t, server.URL, nil)

		request := ports.ExecutionRequest{Method: http.MethodPost, BaseURL: server.URL, PathTemplate: "/fail"}
		_, err := executor.Execute(context.Background(), request)
		requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeUpstreamHTTPStatus)

		time.Sleep(150 * time.Millisecond)
		if got := atomic.LoadInt32(count); got != 1 {
			t.Fatalf("POST upstream hit count = %d, want exactly 1", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Fixture evidence: sensitive names and malicious path templates.
// ---------------------------------------------------------------------------

func importOpenAPIFixture(t *testing.T, name string) *domain.SpecDocument {
	t.Helper()
	limits := openapi.ImportLimits{MaxBytes: 10 << 20, MaxDepth: 32, MaxNodes: 10000}
	path := filepath.Join(openAPIFixtureDir, name)
	doc, err := openapi.NewAdapter(limits, nil).Import(context.Background(), path, limits)
	if err != nil {
		t.Fatalf("import fixture %s: %v", name, err)
	}
	return doc
}

func TestSensitiveNameFixture(t *testing.T) {
	doc := importOpenAPIFixture(t, "sensitive-name-params.yaml")

	extraction, err := extractor.NewExtractor().Extract(context.Background(), doc)
	if err != nil {
		t.Fatalf("extract operations: %v", err)
	}
	conversions, warnings, err := schemaconv.NewConverter(
		doc,
		schemaconv.ConvertLimits{MaxDepth: 32, MaxNodes: 10000},
		nil,
	).ConvertWithDiagnostics(context.Background(), extraction.Operations, schemaconv.ConvertLimits{})
	if err != nil {
		t.Fatalf("convert operations: %v", err)
	}

	secure, ok := conversions["GET /secure"]
	if !ok {
		t.Fatalf("missing GET /secure conversion; got keys %v", conversionKeys(conversions))
	}
	if !containsReason(secure.Unsupported, domain.ReasonSensitiveParameterName) {
		t.Fatalf("GET /secure Unsupported = %#v, want SensitiveParameterName", secure.Unsupported)
	}
	if !containsWarningCode(warnings, domain.ReasonSensitiveParameterName) {
		t.Fatalf("warnings = %#v, want a SensitiveParameterName warning", warnings)
	}

	names := make(map[string]struct{}, len(secure.Bindings))
	for _, binding := range secure.Bindings {
		names[binding.Name] = struct{}{}
	}
	if _, exists := names["Authorization"]; exists {
		t.Fatal("Authorization binding was not filtered")
	}
	if _, exists := names["api_key"]; exists {
		t.Fatal("api_key binding was not filtered")
	}
	if _, exists := names["q"]; !exists {
		t.Fatalf("q binding missing; got %v", names)
	}

	clean, ok := conversions["GET /ok"]
	if !ok {
		t.Fatalf("missing GET /ok conversion; got keys %v", conversionKeys(conversions))
	}
	if len(clean.Unsupported) != 0 {
		t.Fatalf("GET /ok Unsupported = %#v, want empty", clean.Unsupported)
	}
}

func TestMaliciousPathFixtures(t *testing.T) {
	cases := []struct {
		fixture  string
		wantPath string
	}{
		{fixture: "malicious-path-atsign.yaml", wantPath: "@evil.example/x"},
		{fixture: "malicious-path-absolute.yaml", wantPath: "http://evil.example/x"},
		{fixture: "malicious-path-dotdot.yaml", wantPath: "/a/../b"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.fixture, func(t *testing.T) {
			doc := importOpenAPIFixture(t, tc.fixture)
			extraction, err := extractor.NewExtractor().Extract(context.Background(), doc)
			if err != nil {
				t.Fatalf("extract fixture: %v", err)
			}
			if len(extraction.Operations) != 1 {
				t.Fatalf("operations = %d, want 1", len(extraction.Operations))
			}
			operation := extraction.Operations[0]
			if operation.Path != tc.wantPath {
				t.Fatalf("fixture path = %q, want %q", operation.Path, tc.wantPath)
			}

			server, count := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})
			executor := newExecutor(t, server.URL, nil)
			dialer := installBlockingDial(executor)

			request := ports.ExecutionRequest{
				Method:       operation.Method,
				BaseURL:      server.URL,
				PathTemplate: operation.Path,
			}
			for _, parameter := range operation.Parameters {
				if parameter.In != domain.InPath {
					continue
				}
				if request.PathValues == nil {
					request.PathValues = make(map[string]string)
				}
				request.PathValues[parameter.Name] = "1"
				request.PathBindings = append(request.PathBindings, pathBinding(parameter.Name))
			}

			_, err = executor.Execute(context.Background(), request)
			requireGatewayError(t, err, domain.CategoryUpstream, domain.CodeInvalidDestination)

			if got := atomic.LoadInt32(count); got != 0 {
				t.Fatalf("upstream hit count = %d, want 0", got)
			}
			if got := dialer.count(); got != 0 {
				t.Fatalf("dial count = %d, want 0 (addresses: %v)", got, dialer.snapshot())
			}
		})
	}
}

func conversionKeys(conversions map[string]domain.InputSchemaConversion) []string {
	keys := make([]string, 0, len(conversions))
	for key := range conversions {
		keys = append(keys, key)
	}
	return keys
}

func containsReason(reasons []domain.DiagnosticReason, want domain.DiagnosticReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func containsWarningCode(warnings []domain.Warning, want domain.DiagnosticReason) bool {
	for _, warning := range warnings {
		if warning.Code == want {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Helper-level unit tests (branches that are hard to reach through HTTP).
// ---------------------------------------------------------------------------

func TestStringifyQueryValue(t *testing.T) {
	t.Parallel()

	valid := []struct {
		name  string
		value any
		want  []string
	}{
		{name: "string", value: "x", want: []string{"x"}},
		{name: "number", value: json.Number("9007199254740993"), want: []string{"9007199254740993"}},
		{name: "bool true", value: true, want: []string{"true"}},
		{name: "bool false", value: false, want: []string{"false"}},
		{name: "float64", value: float64(0.5), want: []string{"0.5"}},
		{name: "float64 integer", value: float64(42), want: []string{"42"}},
		{name: "array", value: []any{"a", json.Number("2"), true, float64(0.5)}, want: []string{"a", "2", "true", "0.5"}},
		{name: "empty array", value: []any{}, want: []string{}},
	}
	for _, tc := range valid {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := stringifyQueryValue(tc.value)
			if err != nil {
				t.Fatalf("stringifyQueryValue(%#v): %v", tc.value, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("stringifyQueryValue(%#v) = %#v, want %#v", tc.value, got, tc.want)
			}
		})
	}

	invalid := []any{int(1), int64(1), nil, map[string]any{"a": 1}, []string{"a"}, []any{int(1)}}
	for _, value := range invalid {
		if _, err := stringifyQueryValue(value); err == nil {
			t.Fatalf("stringifyQueryValue(%#v) succeeded, want error", value)
		}
	}
}

func TestPathSegmentHelpers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		value       string
		wantDot     bool
		wantEncoded bool
	}{
		{value: "", wantDot: false, wantEncoded: false},
		{value: "a/b", wantDot: false, wantEncoded: false},
		{value: ".", wantDot: true, wantEncoded: true},
		{value: "..", wantDot: true, wantEncoded: true},
		{value: "a/../b", wantDot: true, wantEncoded: true},
		{value: "a/./b", wantDot: true, wantEncoded: true},
		{value: `a\..\b`, wantDot: true, wantEncoded: true},
		{value: "%2e%2e", wantDot: false, wantEncoded: true},
		{value: "%2E%2E", wantDot: false, wantEncoded: true},
		{value: "%252e%252e", wantDot: false, wantEncoded: true},
		{value: "a%2F..%2Fb", wantDot: false, wantEncoded: true},
		{value: "a/b c%d 猫", wantDot: false, wantEncoded: false},
		{value: "50%", wantDot: false, wantEncoded: false},
	}
	for _, tc := range cases {
		if got := pathHasDotSegment(tc.value); got != tc.wantDot {
			t.Fatalf("pathHasDotSegment(%q) = %v, want %v", tc.value, got, tc.wantDot)
		}
		if got := decodedPathHasDotSegment(tc.value); got != tc.wantEncoded {
			t.Fatalf("decodedPathHasDotSegment(%q) = %v, want %v", tc.value, got, tc.wantEncoded)
		}
		if got := pathValueHasDotSegment(tc.value); got != (tc.wantDot || tc.wantEncoded) {
			t.Fatalf("pathValueHasDotSegment(%q) = %v", tc.value, got)
		}
	}
}

func TestHeaderHelpers(t *testing.T) {
	t.Parallel()

	validNames := []string{"X-Trace-Tag", "Authorization", "a", "!#$%&'*+-.^_`|~", "X-API-Key"}
	for _, name := range validNames {
		if !validHeaderName(name) {
			t.Fatalf("validHeaderName(%q) = false, want true", name)
		}
	}
	invalidNames := []string{"", "Bad Header", "X-Bad:", "X-Bad\n", "X/Bad", "X(Bad)"}
	for _, name := range invalidNames {
		if validHeaderName(name) {
			t.Fatalf("validHeaderName(%q) = true, want false", name)
		}
	}

	validValues := []string{"", "value", "a\tb", "Bearer token"}
	for _, value := range validValues {
		if !validHeaderValue(value) {
			t.Fatalf("validHeaderValue(%q) = false, want true", value)
		}
	}
	invalidValues := []string{"a\rb", "a\nb", "a\x00b", "a\x01b", "a\x7fb"}
	for _, value := range invalidValues {
		if validHeaderValue(value) {
			t.Fatalf("validHeaderValue(%q) = true, want false", value)
		}
	}
}

func TestElapsedMillisecondsNonNegative(t *testing.T) {
	t.Parallel()
	if got := elapsedMilliseconds(time.Now().Add(time.Hour)); got < 0 {
		t.Fatalf("elapsedMilliseconds(future) = %d, want >= 0", got)
	}
}

func TestExecuteNilContext(t *testing.T) {
	server, _ := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	executor := newExecutor(t, server.URL, nil)

	//lint:ignore SA1012 nil context is an explicit defensive-input test
	_, err := executor.Execute(nil, getRequest(server.URL, "/x"))
	if err != nil {
		t.Fatalf("Execute(nil context): %v", err)
	}
}
