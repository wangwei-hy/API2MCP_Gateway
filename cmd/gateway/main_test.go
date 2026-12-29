package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/platform/config"
)

// lockedBuffer is a goroutine-safe bytes.Buffer. The gateway writes startup
// records from the main goroutine and may write execution events from handler
// goroutines, so tests must not read a plain bytes.Buffer concurrently.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// configEnvNames is the complete API2MCP_* set. Tests unset them so a developer
// or CI environment cannot override a fixture.
var configEnvNames = []string{
	"API2MCP_LISTEN_ADDRESS",
	"API2MCP_LOG_LEVEL",
	"API2MCP_MCP_ENDPOINT",
	"API2MCP_HEALTH_ENDPOINT",
	"API2MCP_UPSTREAM_BASE_URL",
	"API2MCP_CONNECT_TIMEOUT",
	"API2MCP_REQUEST_TIMEOUT",
	"API2MCP_SPEC_FILE_PATH",
	"API2MCP_SPEC_MAX_BYTES",
	"API2MCP_SCHEMA_MAX_DEPTH",
	"API2MCP_SCHEMA_MAX_NODES",
	"API2MCP_MCP_MAX_REQUEST_BYTES",
	"API2MCP_UPSTREAM_MAX_RESPONSE_BYTES",
	"API2MCP_REDIRECT_POLICY",
	"API2MCP_API_BASE_PATH",
	"API2MCP_UI_BASE_PATH",
	"API2MCP_MCP_PATH_PREFIX",
	"API2MCP_DATABASE_URL",
	"API2MCP_DB_MAX_CONNS",
	"API2MCP_DB_CONNECT_TIMEOUT",
	"API2MCP_DB_QUERY_TIMEOUT",
	"API2MCP_ADMIN_MAX_REQUEST_BYTES",
	"API2MCP_MIGRATE_ON_START",
	"API2MCP_CREDENTIAL_MASTER_KEY",
	"API2MCP_BOOTSTRAP_ADMIN_USERNAME",
	"API2MCP_BOOTSTRAP_ADMIN_PASSWORD",
	"API2MCP_ADMIN_JWT_ISSUER",
	"API2MCP_ADMIN_JWT_AUDIENCE",
	"API2MCP_ADMIN_JWT_ALLOWED_ALGORITHMS",
	"API2MCP_ADMIN_JWT_SIGNING_KID",
	"API2MCP_ADMIN_JWT_KEYS_JSON",
	"API2MCP_ADMIN_JWT_TTL_SECONDS",
	"API2MCP_ADMIN_JWT_LEEWAY_SECONDS",
	"API2MCP_CLIENT_JWT_ISSUER",
	"API2MCP_CLIENT_JWT_AUDIENCE",
	"API2MCP_CLIENT_JWT_ALLOWED_ALGORITHMS",
	"API2MCP_CLIENT_JWT_KEYS_JSON",
	"API2MCP_CLIENT_JWT_LEEWAY_SECONDS",
	"API2MCP_JWT_LEEWAY_SECONDS",
	"API2MCP_SESSION_ABSOLUTE_SECONDS",
	"API2MCP_SESSION_IDLE_SECONDS",
	"API2MCP_ARGON2_MEMORY_KIB",
	"API2MCP_ARGON2_ITERATIONS",
	"API2MCP_ARGON2_PARALLELISM",
	"API2MCP_LOGIN_ACCOUNT_FAIL_THRESHOLD",
	"API2MCP_LOGIN_ACCOUNT_WINDOW_SECONDS",
	"API2MCP_LOGIN_ACCOUNT_LOCK_SECONDS",
	"API2MCP_LOGIN_IP_FAIL_THRESHOLD",
	"API2MCP_LOGIN_IP_WINDOW_SECONDS",
	"API2MCP_LOGIN_IP_BACKOFF_SECONDS",
	"API2MCP_APIKEY_FAIL_THRESHOLD",
	"API2MCP_APIKEY_FAIL_WINDOW_SECONDS",
	"API2MCP_APIKEY_FAIL_BACKOFF_SECONDS",
	"API2MCP_DEFAULT_RATE_LIMIT_PER_MINUTE",
	"API2MCP_RATE_LIMIT_WINDOW_SECONDS",
	"API2MCP_CSRF_COOKIE_NAME",
	"API2MCP_CSRF_HEADER_NAME",
	"API2MCP_SESSION_COOKIE_NAME",
}

var configurationFieldNames = []string{
	"listen_address",
	"log_level",
	"mcp_endpoint",
	"health_endpoint",
	"upstream_base_url",
	"connect_timeout",
	"request_timeout",
	"spec_file_path",
	"spec_max_bytes",
	"schema_max_depth",
	"schema_max_nodes",
	"mcp_max_request_bytes",
	"upstream_max_response_bytes",
	"redirect_policy",
	"api_base_path",
	"ui_base_path",
	"mcp_path_prefix",
	"database_url",
	"db_max_conns",
	"db_connect_timeout",
	"db_query_timeout",
	"admin_max_request_bytes",
	"migrate_on_start",
}

const testDatabaseURL = "postgres://gateway:test-password@127.0.0.1:5432/api2mcp?sslmode=disable"

const exampleDatabaseURL = "postgres://CHANGE_ME:CHANGE_ME@127.0.0.1:5432/api2mcp?sslmode=disable"

// integrationDatabaseURL returns the DSN for the start-up integration tests.
// Credentials come from the TEST_DATABASE_URL environment variable only
// (CR-V02-0006/0007 policy: no credentials in repository files). When the
// variable is absent, those tests are recorded as BLOCKED — they must not be
// skipped silently (no t.Skip), so they fail with an explicit reason instead.
func integrationDatabaseURL(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is not set: the startup integration tests require a real PostgreSQL DSN (see CR-V02-0006); without it they are BLOCKED, not passed")
	}
	return dsn
}

// clearConfigEnv removes every API2MCP_* variable for the duration of the test
// and restores the original values afterwards.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, name := range configEnvNames {
		previous, present := os.LookupEnv(name)
		if present {
			t.Cleanup(func() { _ = os.Setenv(name, previous) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv(name) })
		}
		_ = os.Unsetenv(name)
	}
}

// setV03StartupEnv provides the v0.3 required material (config-logging-v0.3
// §1) so startup reaches the behaviour under test instead of failing the
// fail-closed configuration gate.
func setV03StartupEnv(t *testing.T) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	adminKeys, _ := json.Marshal(map[string]map[string]string{
		"admin-sign-1": {
			"key_type": config.KeyTypeHMACSecret,
			"material": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32)),
		},
	})
	clientKeys, _ := json.Marshal(map[string]map[string]string{
		"client-rsa-1": {
			"key_type": config.KeyTypeRSAPublic,
			"material": base64.StdEncoding.EncodeToString(der),
		},
	})
	values := map[string]string{
		config.EnvCredentialMasterKey:    base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x2a}, 32)),
		config.EnvBootstrapAdminUsername: "test-admin",
		config.EnvBootstrapAdminPassword: "Test-Password-123!",
		config.EnvAdminJWTIssuer:         "api2mcp-admin",
		config.EnvAdminJWTAudience:       "api2mcp-admin-api",
		config.EnvAdminJWTAlgorithms:     "HS256",
		config.EnvAdminJWTSigningKID:     "admin-sign-1",
		config.EnvAdminJWTKeysJSON:       string(adminKeys),
		config.EnvClientJWTIssuer:        "api2mcp-client",
		config.EnvClientJWTAudience:      "api2mcp-mcp",
		config.EnvClientJWTAlgorithms:    "RS256",
		config.EnvClientJWTKeysJSON:      string(clientKeys),
	}
	for name, value := range values {
		t.Setenv(name, value)
	}
}

func petstorePath(t *testing.T) string {
	t.Helper()
	absolute, err := filepath.Abs(filepath.Join("..", "..", "testdata", "openapi", "petstore.json"))
	if err != nil {
		t.Fatalf("resolve petstore path: %v", err)
	}
	if _, err := os.Stat(absolute); err != nil {
		t.Fatalf("petstore fixture is missing: %v", err)
	}
	return absolute
}

// writeConfig writes a complete configuration file including the v0.2 items.
func writeConfig(t *testing.T, listenAddress, upstreamBaseURL, specFilePath, mcpEndpoint, healthEndpoint string) string {
	t.Helper()
	content := strings.Join([]string{
		"listen_address: " + listenAddress,
		"log_level: info",
		"mcp_endpoint: " + mcpEndpoint,
		"health_endpoint: " + healthEndpoint,
		"upstream_base_url: " + upstreamBaseURL,
		"connect_timeout: 3s",
		"request_timeout: 10s",
		`spec_file_path: "` + filepath.ToSlash(specFilePath) + `"`,
		"api_base_path: /api/v1",
		"ui_base_path: /ui",
		"mcp_path_prefix: /mcp",
		`database_url: "` + integrationDatabaseURL(t) + `"`,
		"db_max_conns: 10",
		"db_connect_timeout: 5s",
		"db_query_timeout: 10s",
		"admin_max_request_bytes: 1048576",
		"migrate_on_start: true",
		"spec_max_bytes: 10485760",
		"schema_max_depth: 32",
		"schema_max_nodes: 10000",
		"mcp_max_request_bytes: 1048576",
		"upstream_max_response_bytes: 10485760",
		"redirect_policy: deny",
		"",
	}, "\n")

	path := filepath.Join(t.TempDir(), "gateway.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write configuration: %v", err)
	}
	return path
}

// rewriteFixture copies a testdata configuration fixture, replacing the listen
// address and spec path so the process binds an ephemeral port and imports the
// real petstore document. testdata itself is never modified.
func rewriteFixture(t *testing.T, name, listenAddress, specFilePath string) string {
	t.Helper()
	source := filepath.Join("..", "..", "testdata", "config", name)
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}

	lines := strings.Split(string(raw), "\n")
	hasDatabaseURL := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "listen_address:"):
			lines[index] = "listen_address: " + listenAddress
		case strings.HasPrefix(trimmed, "spec_file_path:"):
			lines[index] = `spec_file_path: "` + filepath.ToSlash(specFilePath) + `"`
		case strings.HasPrefix(trimmed, "database_url:"):
			hasDatabaseURL = true
		}
	}
	if !hasDatabaseURL {
		// v0.1 fixtures predate database_url. Inject the integration DSN so
		// startup actually connects, while the fixture's own credential-shaped
		// unknown keys keep exercising redaction (CR-V02-0007).
		lines = append(lines, `database_url: "`+integrationDatabaseURL(t)+`"`)
	}
	path := filepath.Join(t.TempDir(), "gateway.yaml")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatalf("write rewritten fixture: %v", err)
	}
	return path
}

// startGateway runs the composition root in the background and waits for the
// bound address. The returned stop function shuts it down exactly once and
// reports the exit code.
func startGateway(t *testing.T, configPath string) (stdout, stderr *lockedBuffer, addr net.Addr, stop func() int) {
	t.Helper()
	stdout, stderr = &lockedBuffer{}, &lockedBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan net.Addr, 1)
	done := make(chan int, 1)

	go func() {
		done <- runWithOptions(ctx, []string{"-config", configPath}, stdout, stderr, startupOptions{
			onReady: func(bound net.Addr) { ready <- bound },
		})
	}()

	select {
	case addr = <-ready:
	case code := <-done:
		cancel()
		t.Fatalf("gateway exited before becoming ready: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatalf("gateway was not ready within 20s: stderr=%q", stderr.String())
	}

	var once sync.Once
	exitCode := 0
	stop = func() int {
		once.Do(func() {
			cancel()
			select {
			case exitCode = <-done:
			case <-time.After(20 * time.Second):
				t.Fatalf("gateway did not stop within 20s: stderr=%q", stderr.String())
			}
		})
		return exitCode
	}
	t.Cleanup(func() { _ = stop() })
	return stdout, stderr, addr, stop
}

func httpGet(t *testing.T, url string) (int, string) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read GET %s body: %v", url, err)
	}
	return response.StatusCode, string(body)
}

func firstJSONRecord(t *testing.T, output string) map[string]any {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("first output line is not a JSON record: %v (line=%q)", err, line)
		}
		return record
	}
	t.Fatalf("no JSON record in output %q", output)
	return nil
}

// TestInvalidConfigurationFailsFast covers T-0101-3: an invalid configuration
// exits 1 with the INVALID_CONFIG code, never INVALID_SPEC, and never leaks a
// SECRET_* sentinel.
func TestInvalidConfigurationFailsFast(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)

	cases := []struct {
		name       string
		configPath string
	}{
		{
			name:       "credentials as unknown keys with an empty upstream base URL",
			configPath: filepath.Join("..", "..", "testdata", "config", "with-credentials-invalid.yaml"),
		},
		{
			name:       "zero request timeout",
			configPath: filepath.Join("..", "..", "testdata", "config", "invalid-timeout-zero.yaml"),
		},
		{
			name:       "missing configuration file",
			configPath: filepath.Join(t.TempDir(), "does-not-exist.yaml"),
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			code := run(ctx, []string{"-config", testCase.configPath}, stdout, stderr)

			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
			}
			diagnostics := stderr.String()
			if !strings.Contains(diagnostics, config.CodeInvalidConfig) {
				t.Errorf("stderr does not contain %s: %q", config.CodeInvalidConfig, diagnostics)
			}
			if strings.Contains(diagnostics, "INVALID_SPEC") {
				t.Errorf("stderr must not mention INVALID_SPEC: %q", diagnostics)
			}
			if strings.Contains(diagnostics, "SECRET_") {
				t.Errorf("stderr leaked a credential sentinel: %q", diagnostics)
			}
			if stdout.String() != "" {
				t.Errorf("stdout must stay empty on a startup failure, got %q", stdout.String())
			}
		})
	}
}

// TestEnvironmentOnlyConfigurationFailsFast covers the empty -config path: an
// environment-only configuration with the required items missing must fail
// with INVALID_CONFIG.
func TestEnvironmentOnlyConfigurationFailsFast(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("API2MCP_UPSTREAM_BASE_URL", "")
	t.Setenv("API2MCP_SPEC_FILE_PATH", "")

	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	code := run(context.Background(), nil, stdout, stderr)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), config.CodeInvalidConfig) {
		t.Errorf("stderr does not contain %s: %q", config.CodeInvalidConfig, stderr.String())
	}
}

// TestRunStartsAndServesHealth covers T-0101-2: the process binds the
// configured address, serves /healthz with 200 {"status":"ok"}, writes the
// startup record with ts and all 14 configuration fields, and exits 0 after
// cancellation.
func TestRunStartsAndServesHealth(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)
	configPath := writeConfig(t, "127.0.0.1:0", "http://127.0.0.1:9", petstorePath(t), "/mcp", "/healthz")

	stdout, stderr, addr, stop := startGateway(t, configPath)

	status, body := httpGet(t, "http://"+addr.String()+"/healthz")
	if status != http.StatusOK {
		t.Errorf("/healthz status = %d, want 200", status)
	}
	if body != `{"status":"ok"}` {
		t.Errorf("/healthz body = %q, want %q", body, `{"status":"ok"}`)
	}

	record := firstJSONRecord(t, stdout.String())
	if !strings.Contains(stdout.String(), `"event":"`+startupEvent+`"`) {
		t.Errorf("stdout does not contain the startup event record: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), `"ts":`) {
		t.Errorf("stdout does not contain a ts field: %q", stdout.String())
	}
	if record["event"] != startupEvent {
		t.Errorf("startup event = %v, want %q", record["event"], startupEvent)
	}
	if record["level"] != "info" {
		t.Errorf("startup level = %v, want info", record["level"])
	}
	ts, ok := record["ts"].(string)
	if !ok || ts == "" {
		t.Fatalf("startup ts missing: %v", record["ts"])
	}
	if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		t.Errorf("startup ts is not RFC3339Nano: %v", err)
	}
	for _, field := range configurationFieldNames {
		if _, present := record[field]; !present {
			t.Errorf("startup record is missing configuration field %q", field)
		}
	}
	if record["listen_address"] != "127.0.0.1:0" {
		t.Errorf("startup listen_address = %v, want 127.0.0.1:0", record["listen_address"])
	}
	if record["spec_file_path"] != filepath.ToSlash(petstorePath(t)) {
		t.Errorf("startup spec_file_path = %v, want %q", record["spec_file_path"], filepath.ToSlash(petstorePath(t)))
	}

	output := stdout.String()
	if strings.Contains(output, startupWarningEvent) {
		t.Errorf("loopback startup must not emit a non-loopback warning: %q", output)
	}
	if strings.Contains(output, config.NonLoopbackWarningText) {
		t.Errorf("loopback startup must not contain the R-12 warning text")
	}

	if code := stop(); code != 0 {
		t.Fatalf("exit code after cancellation = %d, want 0; stderr=%q", code, stderr.String())
	}
	if stderr.String() != "" {
		t.Errorf("unexpected stderr: %q", stderr.String())
	}
}

// TestNonLoopbackWarning covers T-0101-4/R-12: a non-loopback listen address
// emits the warning record with the exact contract text regardless of
// log_level.
func TestNonLoopbackWarning(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)
	configPath := writeConfig(t, "0.0.0.0:0", "http://127.0.0.1:9", petstorePath(t), "/mcp", "/healthz")

	stdout, _, _, stop := startGateway(t, configPath)

	output := stdout.String()
	if !strings.Contains(output, `"event":"`+startupWarningEvent+`"`) {
		t.Fatalf("missing startup_warning record: %q", output)
	}
	if !strings.Contains(output, config.NonLoopbackWarningText) {
		t.Fatalf("warning record does not contain the contract text: %q", output)
	}

	records := parseJSONRecords(t, output)
	var warning map[string]any
	for _, record := range records {
		if record["event"] == startupWarningEvent {
			warning = record
			break
		}
	}
	if warning == nil {
		t.Fatalf("no startup_warning record found")
	}
	if warning["level"] != "warn" {
		t.Errorf("warning level = %v, want warn", warning["level"])
	}
	// config-logging-v0.3.md §1/§2: warning carries the frozen v0.3 marker and
	// the fixed message text as separate fields.
	if warning["warning"] != config.WarningNonLoopbackAuthNoTLS {
		t.Errorf("warning marker = %v, want %s", warning["warning"], config.WarningNonLoopbackAuthNoTLS)
	}
	if warning["message"] != config.NonLoopbackWarningText {
		t.Errorf("warning message = %v, want %q", warning["message"], config.NonLoopbackWarningText)
	}
	if warning["filterable"] != false {
		t.Errorf("warning record filterable = %v, want false", warning["filterable"])
	}

	if code := stop(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

// TestNonLoopbackWarningIgnoresLogLevel covers T-0201-7/T-0211-4: the fixed
// v0.2 warning is emitted even when log_level is "error".
func TestNonLoopbackWarningIgnoresLogLevel(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)
	configPath := writeConfig(t, "0.0.0.0:0", "http://127.0.0.1:9", petstorePath(t), "/mcp", "/healthz")
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read generated config: %v", err)
	}
	rewritten := strings.Replace(string(raw), "log_level: info", "log_level: error", 1)
	if rewritten == string(raw) {
		t.Fatal("generated config did not contain log_level: info")
	}
	if err := os.WriteFile(configPath, []byte(rewritten), 0o600); err != nil {
		t.Fatalf("rewrite generated config: %v", err)
	}

	stdout, _, _, stop := startGateway(t, configPath)
	output := stdout.String()
	if !strings.Contains(output, `"event":"`+startupWarningEvent+`"`) {
		t.Fatalf("missing startup_warning record with log_level=error: %q", output)
	}
	if !strings.Contains(output, `"warning":"`+config.WarningNonLoopbackAuthNoTLS+`"`) {
		t.Fatalf("warning record missing the %s marker with log_level=error: %q", config.WarningNonLoopbackAuthNoTLS, output)
	}
	if !strings.Contains(output, config.NonLoopbackAuthNoTLSWarningText) {
		t.Fatalf("warning record does not contain the v0.3 contract text: %q", output)
	}
	if code := stop(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

// TestMissingDatabaseURLFailsFast covers the v0.2 required database_url: an
// otherwise valid configuration without database_url exits 1 with
// INVALID_CONFIG naming the field and never leaking a value.
func TestMissingDatabaseURLFailsFast(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)
	t.Setenv("API2MCP_UPSTREAM_BASE_URL", "http://127.0.0.1:9")
	t.Setenv("API2MCP_SPEC_FILE_PATH", petstorePath(t))

	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	code := run(context.Background(), nil, stdout, stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
	}
	diagnostics := stderr.String()
	if !strings.Contains(diagnostics, config.CodeInvalidConfig) {
		t.Errorf("stderr does not contain %s: %q", config.CodeInvalidConfig, diagnostics)
	}
	if !strings.Contains(diagnostics, "database_url") {
		t.Errorf("stderr does not identify database_url: %q", diagnostics)
	}
	if stdout.String() != "" {
		t.Errorf("stdout must stay empty on a startup failure, got %q", stdout.String())
	}
}

// TestStartupLogRedactsCredentials covers T-0101-5/R-07: a configuration with
// credential-shaped unknown keys and URL user-info never leaks a sentinel value
// and logs the sanitized base URL.
func TestStartupLogRedactsCredentials(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)
	configPath := rewriteFixture(t, "with-credentials.yaml", "127.0.0.1:0", petstorePath(t))

	stdout, stderr, _, stop := startGateway(t, configPath)

	combined := stdout.String() + stderr.String()
	sentinels := []string{
		"SECRET_",
		"SECRET_TOKEN_0101",
		"SECRET_KEY_0101",
		"SECRET_PASSWORD_0101",
		"SECRET_URL_PASSWORD_0101",
		"SECRET_VALUE_0101",
		"SECRET_HEADER_0101",
		"SECRET_COOKIE_0101",
	}
	for _, sentinel := range sentinels {
		if strings.Contains(combined, sentinel) {
			t.Errorf("startup output leaked %q", sentinel)
		}
	}

	record := firstJSONRecord(t, stdout.String())
	baseURL, ok := record["upstream_base_url"].(string)
	if !ok {
		t.Fatalf("startup upstream_base_url is not a string: %v", record["upstream_base_url"])
	}
	if strings.Contains(baseURL, "@") {
		t.Errorf("logged upstream_base_url still contains user-info: %q", baseURL)
	}
	if baseURL != "http://127.0.0.1:9090" {
		t.Errorf("logged upstream_base_url = %q, want http://127.0.0.1:9090", baseURL)
	}
	databaseURL, ok := record["database_url"].(string)
	if !ok {
		t.Fatalf("startup database_url is not a string: %v", record["database_url"])
	}
	if strings.Contains(databaseURL, "@") || strings.Contains(databaseURL, "SECRET_") {
		t.Errorf("logged database_url still contains credentials: %q", databaseURL)
	}
	if strings.Contains(databaseURL, "://") {
		// URL-form DSN: user-info is dropped entirely, so the sanitized value
		// must equal the integration DSN without its user@ part.
		sanitized := integrationDatabaseURL(t)
		if idx := strings.Index(sanitized, "@"); idx >= 0 {
			schemeEnd := strings.Index(sanitized, "://") + 3
			sanitized = sanitized[:schemeEnd] + sanitized[idx+1:]
		}
		if databaseURL != sanitized {
			t.Errorf("logged database_url = %q, want sanitized %q", databaseURL, sanitized)
		}
	}

	if code := stop(); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
}

// TestListenAddressInUse covers T-0101-3: a port that cannot be bound exits 1
// with a locatable message and never panics.
func TestListenAddressInUse(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)

	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	defer func() { _ = occupied.Close() }()
	address := occupied.Addr().String()

	configPath := writeConfig(t, address, "http://127.0.0.1:9", petstorePath(t), "/mcp", "/healthz")

	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	code := run(ctx, []string{"-config", configPath}, stdout, stderr)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
	}
	diagnostics := stderr.String()
	if !strings.Contains(diagnostics, "fatal:") {
		t.Errorf("stderr is not a fatal diagnostic: %q", diagnostics)
	}
	if !strings.Contains(diagnostics, address) && !strings.Contains(diagnostics, "listen") {
		t.Errorf("stderr does not locate the listen failure: %q", diagnostics)
	}
	if strings.Contains(diagnostics, "SECRET_") {
		t.Errorf("stderr leaked a credential sentinel: %q", diagnostics)
	}
}

// TestDuplicateEndpointsFailAssembly covers the duplicate-endpoint assembly
// error: mcp_endpoint == health_endpoint exits 1 instead of panicking inside
// http.ServeMux.
func TestDuplicateEndpointsFailAssembly(t *testing.T) {
	clearConfigEnv(t)
	setV03StartupEnv(t)
	configPath := writeConfig(t, "127.0.0.1:0", "http://127.0.0.1:9", petstorePath(t), "/same", "/same")

	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	code := run(ctx, []string{"-config", configPath}, stdout, stderr)

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "health_endpoint") {
		t.Errorf("stderr does not identify the endpoint assembly error: %q", stderr.String())
	}
}

// TestHelpAndArgumentErrors covers the CLI contract: -h exits 0 with usage,
// while an unknown flag or a positional argument exits 2.
func TestHelpAndArgumentErrors(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantText string
	}{
		{name: "help", args: []string{"-h"}, wantCode: 0, wantText: "Usage:"},
		{name: "unknown flag", args: []string{"-nope"}, wantCode: 2, wantText: "flag provided but not defined"},
		{name: "positional argument", args: []string{"unexpected"}, wantCode: 2, wantText: "unexpected argument"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			stderr := &lockedBuffer{}
			code := run(context.Background(), testCase.args, io.Discard, stderr)
			if code != testCase.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, testCase.wantCode, stderr.String())
			}
			if !strings.Contains(stderr.String(), testCase.wantText) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), testCase.wantText)
			}
		})
	}
}

// TestExampleConfigMatchesContract is the mechanical half of T-0101-4: the
// shipped config/example.yaml loads into exactly the contractual defaults for
// the 12 optional items plus the two required items.
func TestExampleConfigMatchesContract(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join("..", "..", "config", "example.yaml")

	loaded, err := config.Load(context.Background(), path)
	if err != nil {
		t.Fatalf("load config/example.yaml: %v", err)
	}
	if err := loaded.Validate(); err != nil {
		t.Fatalf("config/example.yaml does not validate: %v", err)
	}

	expected := config.Default()
	expected.UpstreamBaseURL = "http://127.0.0.1:9090"
	expected.SpecFilePath = "testdata/openapi/petstore.json"
	expected.DatabaseURL = exampleDatabaseURL
	if *loaded != expected {
		t.Fatalf("config/example.yaml does not match the contractual defaults:\n got: %+v\nwant: %+v", *loaded, expected)
	}
}

// TestDependencyBoundaries is T-ARCH-DAG-1 evidence: go list -deps proves that
// the 0106/0107 implementations do not import the MCP runtime, the runtime does
// not import the REST/logging implementations, and cmd/gateway references all
// three.
func TestDependencyBoundaries(t *testing.T) {
	const modulePrefix = "github.com/api2mcp/gateway/"

	deps := func(pkg string) []string {
		t.Helper()
		command := exec.Command("go", "list", "-deps", pkg)
		output, err := command.Output()
		if err != nil {
			var exitErr *exec.ExitError
			if isExitError(err, &exitErr) {
				t.Fatalf("go list -deps %s failed: %v: %s", pkg, err, string(exitErr.Stderr))
			}
			t.Fatalf("go list -deps %s failed: %v", pkg, err)
		}
		return strings.Split(strings.TrimSpace(string(output)), "\n")
	}

	has := func(list []string, want string) bool {
		for _, entry := range list {
			if strings.TrimSpace(entry) == want {
				return true
			}
		}
		return false
	}

	assertAbsent := func(name string, list []string, forbidden string) {
		t.Helper()
		if has(list, modulePrefix+forbidden) {
			t.Errorf("%s must not depend on %s; go list -deps output:\n%s", name, forbidden, strings.Join(list, "\n"))
		}
	}
	assertPresent := func(name string, list []string, required string) {
		t.Helper()
		if !has(list, modulePrefix+required) {
			t.Errorf("%s must depend on %s; go list -deps output:\n%s", name, required, strings.Join(list, "\n"))
		}
	}

	restDeps := deps(modulePrefix + "internal/adapter/rest")
	assertAbsent("adapter/rest", restDeps, "internal/adapter/mcp")
	assertAbsent("adapter/rest", restDeps, "internal/application/toolcall")
	assertAbsent("adapter/rest", restDeps, "internal/adapter/logging")

	loggingDeps := deps(modulePrefix + "internal/adapter/logging")
	assertAbsent("adapter/logging", loggingDeps, "internal/adapter/mcp")
	assertAbsent("adapter/logging", loggingDeps, "internal/application/toolcall")
	assertAbsent("adapter/logging", loggingDeps, "internal/adapter/rest")

	toolcallDeps := deps(modulePrefix + "internal/application/toolcall")
	assertAbsent("application/toolcall", toolcallDeps, "internal/adapter/rest")
	assertAbsent("application/toolcall", toolcallDeps, "internal/adapter/logging")
	assertAbsent("application/toolcall", toolcallDeps, "internal/adapter/mcp")

	mainDeps := deps(modulePrefix + "cmd/gateway")
	assertPresent("cmd/gateway", mainDeps, "internal/adapter/rest")
	assertPresent("cmd/gateway", mainDeps, "internal/adapter/logging")
	assertPresent("cmd/gateway", mainDeps, "internal/adapter/mcp")
	assertPresent("cmd/gateway", mainDeps, "internal/application/toolcall")
	// v0.2 (CR-V02-0007): the composition root also wires the admin API, the
	// embedded UI and the Ent persistence adapter.
	assertPresent("cmd/gateway", mainDeps, "internal/adapter/httpapi")
	assertPresent("cmd/gateway", mainDeps, "internal/adapter/web")
	assertPresent("cmd/gateway", mainDeps, "internal/adapter/persistence/ent")

	// Management adapters must not import each other or the MCP runtime;
	// business rules stay in the application layer.
	httpapiDeps := deps(modulePrefix + "internal/adapter/httpapi")
	assertAbsent("adapter/httpapi", httpapiDeps, "internal/adapter/mcp")
	assertAbsent("adapter/httpapi", httpapiDeps, "internal/adapter/rest")
	assertAbsent("adapter/httpapi", httpapiDeps, "internal/adapter/persistence/ent")
	webDeps := deps(modulePrefix + "internal/adapter/web")
	assertAbsent("adapter/web", webDeps, "internal/adapter/httpapi")
	assertAbsent("adapter/web", webDeps, "internal/adapter/mcp")
	entDeps := deps(modulePrefix + "internal/adapter/persistence/ent")
	assertAbsent("persistence/ent", entDeps, "internal/adapter/mcp")
	assertAbsent("persistence/ent", entDeps, "internal/adapter/httpapi")
}

// parseJSONRecords decodes every non-empty JSON line of output.
func parseJSONRecords(t *testing.T, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("output line is not JSON: %v (line=%q)", err, line)
		}
		records = append(records, record)
	}
	return records
}

func isExitError(err error, target **exec.ExitError) bool {
	if exitErr, ok := err.(*exec.ExitError); ok {
		*target = exitErr
		return true
	}
	return false
}
