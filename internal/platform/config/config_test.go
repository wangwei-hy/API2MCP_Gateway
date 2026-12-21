package config

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

const relativeTestdataDir = "../../../testdata/config"

// testDatabaseURL is a syntactically valid PostgreSQL DSN used by test
// fixtures that were written before database_url became required in v0.2.
const testDatabaseURL = "postgres://gateway:test-password@127.0.0.1:5432/api2mcp?sslmode=disable"

// exampleDatabaseURL mirrors the placeholder database_url in config/example.yaml.
const exampleDatabaseURL = "postgres://CHANGE_ME:CHANGE_ME@127.0.0.1:5432/api2mcp?sslmode=disable"

func setTestDatabaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("API2MCP_DATABASE_URL", testDatabaseURL)
}

func fixturePath(name string) string {
	return filepath.Join(relativeTestdataDir, name)
}

// clearConfigEnv removes any API2MCP_* variables from the process
// environment for the duration of the test, so table results are
// deterministic regardless of the developer's shell.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, binding := range envBindings() {
		name := binding.name
		old, ok := os.LookupEnv(name)
		if !ok {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
		t.Cleanup(func() {
			if ok {
				_ = os.Setenv(name, old)
				return
			}
			_ = os.Unsetenv(name)
		})
	}
}

func validConfig() *Config {
	cfg := Default()
	cfg.UpstreamBaseURL = "http://127.0.0.1:9090"
	cfg.SpecFilePath = "testdata/openapi/petstore.json"
	cfg.DatabaseURL = testDatabaseURL
	return &cfg
}

func loadAndValidate(t *testing.T, path string) (*Config, error) {
	t.Helper()
	cfg, err := Load(context.Background(), path)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func requireConfigError(t *testing.T, err error, wantField string) *Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error for field %q, got nil", wantField)
	}
	var configErr *Error
	if !errors.As(err, &configErr) {
		t.Fatalf("expected *config.Error, got %T: %v", err, err)
	}
	if configErr.Field != wantField {
		t.Fatalf("field = %q, want %q (error: %v)", configErr.Field, wantField, err)
	}
	if configErr.Code() != CodeInvalidConfig {
		t.Fatalf("Code() = %q, want %q", configErr.Code(), CodeInvalidConfig)
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("errors.Is(err, ErrInvalidConfig) = false for %v", err)
	}
	if !strings.Contains(err.Error(), wantField) {
		t.Fatalf("error text %q does not contain field %q", err.Error(), wantField)
	}
	if !strings.Contains(err.Error(), CodeInvalidConfig) {
		t.Fatalf("error text %q does not contain %q", err.Error(), CodeInvalidConfig)
	}
	if strings.Contains(err.Error(), "INVALID_SPEC") {
		t.Fatalf("error text %q must not contain INVALID_SPEC", err.Error())
	}
	return configErr
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gateway.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func TestLoadDefaultsFromMinimalFile(t *testing.T) {
	clearConfigEnv(t)
	setTestDatabaseEnv(t)

	cfg, err := Load(context.Background(), fixturePath("minimal-required.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	want := Default()
	want.UpstreamBaseURL = "http://127.0.0.1:9090"
	want.SpecFilePath = "testdata/openapi/petstore.json"
	want.DatabaseURL = testDatabaseURL
	if !reflect.DeepEqual(*cfg, want) {
		t.Fatalf("config = %#v, want %#v", *cfg, want)
	}
}

func TestLoadEmptyPathUsesDefaults(t *testing.T) {
	clearConfigEnv(t)

	cfg, err := Load(context.Background(), "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Default()
	if !reflect.DeepEqual(*cfg, want) {
		t.Fatalf("config = %#v, want defaults %#v", *cfg, want)
	}
	// Required items have no default and must fail validation.
	err = cfg.Validate()
	requireConfigError(t, err, fieldUpstreamBaseURL)
}

func TestLoadEmptyPathWithRequiredEnv(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("API2MCP_UPSTREAM_BASE_URL", "http://127.0.0.1:9090")
	t.Setenv("API2MCP_SPEC_FILE_PATH", "testdata/openapi/petstore.json")
	setTestDatabaseEnv(t)

	cfg, err := Load(context.Background(), "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoadJSON(t *testing.T) {
	clearConfigEnv(t)
	setTestDatabaseEnv(t)

	jsonCfg, err := loadAndValidate(t, fixturePath("valid.json"))
	if err != nil {
		t.Fatalf("JSON config: %v", err)
	}
	yamlCfg, err := loadAndValidate(t, fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("YAML config: %v", err)
	}
	if !reflect.DeepEqual(*jsonCfg, *yamlCfg) {
		t.Fatalf("JSON config %#v differs from YAML config %#v", *jsonCfg, *yamlCfg)
	}
}

func TestLoadUnknownKeysAreIgnored(t *testing.T) {
	clearConfigEnv(t)
	setTestDatabaseEnv(t)

	cfg, err := loadAndValidate(t, fixturePath("with-credentials.yaml"))
	if err != nil {
		t.Fatalf("load with credentials: %v", err)
	}
	if cfg.UpstreamBaseURL != "http://svc:SECRET_URL_PASSWORD_0101@127.0.0.1:9090" {
		t.Fatalf("unexpected upstream URL: %q", cfg.UpstreamBaseURL)
	}
}

func TestLoadMissingFile(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), "does-not-exist.yaml")

	_, err := Load(context.Background(), path)
	requireConfigError(t, err, fieldConfigFile)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("errors.Is(err, fs.ErrNotExist) = false: %v", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error text does not identify the attempted path: %v", err)
	}
	t.Logf("missing file error: %v", err)
}

func TestLoadMalformedYAMLDoesNotEchoContent(t *testing.T) {
	clearConfigEnv(t)

	_, err := Load(context.Background(), fixturePath("invalid-syntax.yaml"))
	requireConfigError(t, err, fieldConfigFile)
	for _, forbidden := range []string{
		"SECRET_TOKEN_0101",
		"listen_address",
		"127.0.0.1:8080",
		"upstream_base_url",
		"Bearer",
	} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("error text leaks file content %q: %v", forbidden, err)
		}
	}
}

func TestLoadContextCanceled(t *testing.T) {
	clearConfigEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Load(ctx, fixturePath("valid.yaml"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestEnvOverridesAllFields(t *testing.T) {
	clearConfigEnv(t)

	env := map[string]string{
		"API2MCP_LISTEN_ADDRESS":              "127.0.0.1:9999",
		"API2MCP_LOG_LEVEL":                   "debug",
		"API2MCP_MCP_ENDPOINT":                "/tools",
		"API2MCP_HEALTH_ENDPOINT":             "/live",
		"API2MCP_UPSTREAM_BASE_URL":           "http://127.0.0.1:7070/api",
		"API2MCP_CONNECT_TIMEOUT":             "5s",
		"API2MCP_REQUEST_TIMEOUT":             "20s",
		"API2MCP_SPEC_FILE_PATH":              "other/spec.yaml",
		"API2MCP_SPEC_MAX_BYTES":              "2048",
		"API2MCP_SCHEMA_MAX_DEPTH":            "8",
		"API2MCP_SCHEMA_MAX_NODES":            "100",
		"API2MCP_MCP_MAX_REQUEST_BYTES":       "4096",
		"API2MCP_UPSTREAM_MAX_RESPONSE_BYTES": "8192",
		"API2MCP_REDIRECT_POLICY":             "deny",
		"API2MCP_API_BASE_PATH":               "/admin/api",
		"API2MCP_UI_BASE_PATH":                "/console",
		"API2MCP_MCP_PATH_PREFIX":             "/servers",
		"API2MCP_DATABASE_URL":                "postgres://gw:env-secret@db.internal:5432/gateway?sslmode=require",
		"API2MCP_DB_MAX_CONNS":                "25",
		"API2MCP_DB_CONNECT_TIMEOUT":          "7s",
		"API2MCP_DB_QUERY_TIMEOUT":            "15s",
		"API2MCP_ADMIN_MAX_REQUEST_BYTES":     "65536",
		"API2MCP_MIGRATE_ON_START":            "false",
	}
	for name, value := range env {
		t.Setenv(name, value)
	}

	cfg, err := loadAndValidate(t, fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("load and validate: %v", err)
	}
	want := Config{
		ListenAddress:            "127.0.0.1:9999",
		LogLevel:                 "debug",
		MCPEndpoint:              "/tools",
		HealthEndpoint:           "/live",
		UpstreamBaseURL:          "http://127.0.0.1:7070/api",
		ConnectTimeout:           5 * time.Second,
		RequestTimeout:           20 * time.Second,
		SpecFilePath:             "other/spec.yaml",
		SpecMaxBytes:             2048,
		SchemaMaxDepth:           8,
		SchemaMaxNodes:           100,
		MCPMaxRequestBytes:       4096,
		UpstreamMaxResponseBytes: 8192,
		RedirectPolicy:           "deny",
		APIBasePath:              "/admin/api",
		UIBasePath:               "/console",
		MCPPathPrefix:            "/servers",
		DatabaseURL:              "postgres://gw:env-secret@db.internal:5432/gateway?sslmode=require",
		DBMaxConns:               25,
		DBConnectTimeout:         7 * time.Second,
		DBQueryTimeout:           15 * time.Second,
		AdminMaxRequestBytes:     65536,
		MigrateOnStart:           false,
	}
	if !reflect.DeepEqual(*cfg, want) {
		t.Fatalf("config = %#v, want %#v", *cfg, want)
	}
}

func TestEnvEmptyValueOverridesFile(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("API2MCP_UPSTREAM_BASE_URL", "")

	cfg, err := Load(context.Background(), fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.UpstreamBaseURL != "" {
		t.Fatalf("UpstreamBaseURL = %q, want empty override", cfg.UpstreamBaseURL)
	}
	requireConfigError(t, cfg.Validate(), fieldUpstreamBaseURL)
}

func TestEnvInvalidDurationDoesNotEchoValue(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("API2MCP_CONNECT_TIMEOUT", "not-a-duration")

	_, err := Load(context.Background(), fixturePath("valid.yaml"))
	requireConfigError(t, err, fieldConnectTimeout)
	for _, forbidden := range []string{"not-a-duration", "API2MCP_CONNECT_TIMEOUT"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("error text leaks %q: %v", forbidden, err)
		}
	}
}

func TestEnvInvalidIntegerDoesNotEchoValue(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("API2MCP_SPEC_MAX_BYTES", "many")

	_, err := Load(context.Background(), fixturePath("valid.yaml"))
	requireConfigError(t, err, fieldSpecMaxBytes)
	if strings.Contains(err.Error(), "many") {
		t.Fatalf("error text leaks value: %v", err)
	}
}

func TestEnvUnknownKeyIsIgnored(t *testing.T) {
	clearConfigEnv(t)
	setTestDatabaseEnv(t)
	t.Setenv("API2MCP_AUTHORIZATION", "Bearer SECRET_TOKEN_0101")

	cfg, err := loadAndValidate(t, fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("load and validate: %v", err)
	}
	for _, field := range cfg.EffectiveLog() {
		if strings.Contains(field.Value, "SECRET_TOKEN_0101") {
			t.Fatalf("effective log leaked unknown environment value: %#v", field)
		}
	}
}

func TestV02Defaults(t *testing.T) {
	cfg := Default()
	checks := []struct {
		name string
		got  any
		want any
	}{
		{name: fieldAPIBasePath, got: cfg.APIBasePath, want: "/api/v1"},
		{name: fieldUIBasePath, got: cfg.UIBasePath, want: "/ui"},
		{name: fieldMCPPathPrefix, got: cfg.MCPPathPrefix, want: "/mcp"},
		{name: fieldDatabaseURL, got: cfg.DatabaseURL, want: ""},
		{name: fieldDBMaxConns, got: cfg.DBMaxConns, want: 10},
		{name: fieldDBConnectTimeout, got: cfg.DBConnectTimeout, want: 5 * time.Second},
		{name: fieldDBQueryTimeout, got: cfg.DBQueryTimeout, want: 10 * time.Second},
		{name: fieldAdminMaxRequestBytes, got: cfg.AdminMaxRequestBytes, want: int64(1048576)},
		{name: fieldMigrateOnStart, got: cfg.MigrateOnStart, want: true},
		{name: fieldListenAddress, got: cfg.ListenAddress, want: "127.0.0.1:8080"},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s default = %v, want %v", check.name, check.got, check.want)
		}
	}
}

func TestRequiredDatabaseURLMissing(t *testing.T) {
	clearConfigEnv(t)

	cfg, err := Load(context.Background(), fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	requireConfigError(t, cfg.Validate(), fieldDatabaseURL)
}

func TestDatabaseURLInvalidDSN(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{name: "empty", value: ""},
		{name: "whitespace", value: "   "},
		{name: "plain_text", value: "not-a-dsn"},
		{name: "unknown_scheme", value: "mysql://user:pass@127.0.0.1:3306/db"},
		{name: "missing_host", value: "postgres://user:pass@/api2mcp"},
		{name: "missing_host_colon", value: "postgres://"},
		{name: "keyword_without_target", value: "password=secret sslmode=disable"},
		{name: "keyword_malformed", value: "host=127.0.0.1 port"},
		{name: "keyword_empty_value", value: "host= dbname=api2mcp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.DatabaseURL = tc.value
			requireConfigError(t, cfg.Validate(), fieldDatabaseURL)
		})
	}
}

func TestDatabaseURLValidDSNShapes(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{name: "postgres_url", value: "postgres://user:pass@127.0.0.1:5432/api2mcp?sslmode=disable"},
		{name: "postgresql_url", value: "postgresql://gateway@db.internal/api2mcp"},
		{name: "keyword", value: "host=127.0.0.1 port=5432 user=gateway password=secret dbname=api2mcp sslmode=disable"},
		{name: "keyword_quoted", value: `host=127.0.0.1 dbname='api mcp' user=gateway password='s3cr3t value'`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.DatabaseURL = tc.value
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestEnvEmptyDatabaseURLIsRejected(t *testing.T) {
	clearConfigEnv(t)
	setTestDatabaseEnv(t)
	t.Setenv("API2MCP_DATABASE_URL", "")

	cfg, err := Load(context.Background(), fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	requireConfigError(t, cfg.Validate(), fieldDatabaseURL)
}

func TestLoadIsIdempotent(t *testing.T) {
	clearConfigEnv(t)
	first, err := Load(context.Background(), fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	second, err := Load(context.Background(), fixturePath("valid.yaml"))
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if !reflect.DeepEqual(*first, *second) {
		t.Fatalf("Load is not idempotent: %#v != %#v", *first, *second)
	}
}

func TestValidateIsIdempotentAndSideEffectFree(t *testing.T) {
	cfg := validConfig()
	before := *cfg
	if err := cfg.Validate(); err != nil {
		t.Fatalf("first Validate: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("second Validate: %v", err)
	}
	if !reflect.DeepEqual(*cfg, before) {
		t.Fatalf("Validate mutated config: %#v != %#v", *cfg, before)
	}

	invalid := validConfig()
	invalid.RequestTimeout = 0
	firstErr := invalid.Validate()
	secondErr := invalid.Validate()
	requireConfigError(t, firstErr, fieldRequestTimeout)
	requireConfigError(t, secondErr, fieldRequestTimeout)
}

func TestEnvBindingsCoverAllContractKeys(t *testing.T) {
	want := []string{
		fieldMCPMaxRequestBytes,
		fieldMCPEndpoint,
		fieldConnectTimeout,
		fieldHealthEndpoint,
		fieldListenAddress,
		fieldLogLevel,
		fieldRedirectPolicy,
		fieldRequestTimeout,
		fieldSchemaMaxDepth,
		fieldSchemaMaxNodes,
		fieldSpecFilePath,
		fieldSpecMaxBytes,
		fieldUpstreamBaseURL,
		fieldUpstreamMaxResponseBytes,
		fieldAPIBasePath,
		fieldUIBasePath,
		fieldMCPPathPrefix,
		fieldDatabaseURL,
		fieldDBMaxConns,
		fieldDBConnectTimeout,
		fieldDBQueryTimeout,
		fieldAdminMaxRequestBytes,
		fieldMigrateOnStart,
	}
	got := make([]string, 0, len(envBindings()))
	for _, binding := range envBindings() {
		got = append(got, binding.field)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env bindings = %v, want %v", got, want)
	}
}
