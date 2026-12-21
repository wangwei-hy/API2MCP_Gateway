package config

import (
	"strings"
	"testing"
)

var expectedEffectiveFieldNames = []string{
	fieldListenAddress,
	fieldLogLevel,
	fieldMCPEndpoint,
	fieldHealthEndpoint,
	fieldUpstreamBaseURL,
	fieldConnectTimeout,
	fieldRequestTimeout,
	fieldSpecFilePath,
	fieldSpecMaxBytes,
	fieldSchemaMaxDepth,
	fieldSchemaMaxNodes,
	fieldMCPMaxRequestBytes,
	fieldUpstreamMaxResponseBytes,
	fieldRedirectPolicy,
	fieldAPIBasePath,
	fieldUIBasePath,
	fieldMCPPathPrefix,
	fieldDatabaseURL,
	fieldDBMaxConns,
	fieldDBConnectTimeout,
	fieldDBQueryTimeout,
	fieldAdminMaxRequestBytes,
	fieldMigrateOnStart,
	"non_loopback_warning",
}

func TestEffectiveLogShapeAndValues(t *testing.T) {
	cfg := validConfig()
	fields := cfg.EffectiveLog()
	if len(fields) != len(expectedEffectiveFieldNames) {
		t.Fatalf("EffectiveLog returned %d fields, want %d: %#v", len(fields), len(expectedEffectiveFieldNames), fields)
	}
	for i, wantName := range expectedEffectiveFieldNames {
		if fields[i].Name != wantName {
			t.Fatalf("field %d = %q, want %q", i, fields[i].Name, wantName)
		}
	}
	if got := fields[len(fields)-1].Value; got != "" {
		t.Fatalf("loopback non_loopback_warning = %q, want empty", got)
	}

	wantValues := map[string]string{
		fieldListenAddress:            "127.0.0.1:8080",
		fieldLogLevel:                 "info",
		fieldMCPEndpoint:              "/mcp",
		fieldHealthEndpoint:           "/healthz",
		fieldUpstreamBaseURL:          "http://127.0.0.1:9090",
		fieldConnectTimeout:           "3s",
		fieldRequestTimeout:           "10s",
		fieldSpecFilePath:             "testdata/openapi/petstore.json",
		fieldSpecMaxBytes:             "10485760",
		fieldSchemaMaxDepth:           "32",
		fieldSchemaMaxNodes:           "10000",
		fieldMCPMaxRequestBytes:       "1048576",
		fieldUpstreamMaxResponseBytes: "10485760",
		fieldRedirectPolicy:           "deny",
		fieldAPIBasePath:              "/api/v1",
		fieldUIBasePath:               "/ui",
		fieldMCPPathPrefix:            "/mcp",
		fieldDatabaseURL:              "postgres://127.0.0.1:5432/api2mcp?sslmode=disable",
		fieldDBMaxConns:               "10",
		fieldDBConnectTimeout:         "5s",
		fieldDBQueryTimeout:           "10s",
		fieldAdminMaxRequestBytes:     "1048576",
		fieldMigrateOnStart:           "true",
		"non_loopback_warning":        "",
	}
	for _, field := range fields {
		want, ok := wantValues[field.Name]
		if !ok {
			t.Fatalf("unexpected field %q", field.Name)
		}
		if field.Value != want {
			t.Fatalf("%s = %q, want %q", field.Name, field.Value, want)
		}
	}
}

func TestEffectiveLogNonLoopbackWarning(t *testing.T) {
	cases := []struct {
		address     string
		wantWarning string
	}{
		{address: "127.0.0.1:8080", wantWarning: ""},
		{address: "127.254.255.254:80", wantWarning: ""},
		{address: "[::1]:8080", wantWarning: ""},
		{address: "[::1%lo0]:8080", wantWarning: ""},
		{address: "0.0.0.0:8080", wantWarning: NonLoopbackWarningText},
		{address: ":8080", wantWarning: NonLoopbackWarningText},
		{address: "localhost:8080", wantWarning: NonLoopbackWarningText},
		{address: "example.com:80", wantWarning: NonLoopbackWarningText},
		{address: "[::]:8080", wantWarning: NonLoopbackWarningText},
		{address: "192.168.1.10:8080", wantWarning: NonLoopbackWarningText},
		{address: "not-an-address", wantWarning: NonLoopbackWarningText},
		{address: "", wantWarning: NonLoopbackWarningText},
	}
	for _, tc := range cases {
		t.Run(tc.address, func(t *testing.T) {
			cfg := Default()
			cfg.ListenAddress = tc.address
			fields := cfg.EffectiveLog()
			last := fields[len(fields)-1]
			if last.Name != "non_loopback_warning" {
				t.Fatalf("last field = %q", last.Name)
			}
			if last.Value != tc.wantWarning {
				t.Fatalf("warning = %q, want %q", last.Value, tc.wantWarning)
			}
		})
	}
}

func TestEffectiveLogDoesNotLeakCredentials(t *testing.T) {
	clearConfigEnv(t)
	setTestDatabaseEnv(t)
	cfg, err := loadAndValidate(t, fixturePath("with-credentials.yaml"))
	if err != nil {
		t.Fatalf("load and validate: %v", err)
	}
	fields := cfg.EffectiveLog()
	rendered := renderFields(fields)
	for _, forbidden := range []string{
		"SECRET_TOKEN_0101",
		"SECRET_KEY_0101",
		"SECRET_PASSWORD_0101",
		"SECRET_VALUE_0101",
		"SECRET_HEADER_0101",
		"SECRET_COOKIE_0101",
		"SECRET_URL_PASSWORD_0101",
		"svc:",
	} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("EffectiveLog leaked %q:\n%s", forbidden, rendered)
		}
	}
	for _, forbiddenName := range []string{
		"authorization", "api_key", "password", "client_secret", "x-api-key", "cookie",
	} {
		for _, field := range fields {
			if field.Name == forbiddenName {
				t.Fatalf("EffectiveLog included unknown key %q", forbiddenName)
			}
		}
	}
	if got := fieldValue(fields, fieldUpstreamBaseURL); got != "http://127.0.0.1:9090" {
		t.Fatalf("sanitized upstream_base_url = %q, want %q", got, "http://127.0.0.1:9090")
	}
}

func TestEffectiveLogRedactsSensitiveQueryValues(t *testing.T) {
	cfg := validConfig()
	cfg.UpstreamBaseURL = "https://api.example.com/v1?api_key=SECRET_KEY_0101&tenant=acme"
	value := fieldValue(cfg.EffectiveLog(), fieldUpstreamBaseURL)
	if strings.Contains(value, "SECRET_KEY_0101") {
		t.Fatalf("EffectiveLog leaked query credential: %q", value)
	}
	if !strings.Contains(value, "tenant=acme") {
		t.Fatalf("EffectiveLog dropped non-sensitive query value: %q", value)
	}
}

func TestEffectiveLogRedactsFragment(t *testing.T) {
	cfg := validConfig()
	cfg.UpstreamBaseURL = "https://api.example.com/v1#SECRET_TOKEN_0101"
	value := fieldValue(cfg.EffectiveLog(), fieldUpstreamBaseURL)
	if strings.Contains(value, "SECRET_TOKEN_0101") {
		t.Fatalf("EffectiveLog leaked URL fragment: %q", value)
	}
}

func TestEffectiveLogRedactsDatabaseURLCredentials(t *testing.T) {
	cases := []struct {
		name        string
		dsn         string
		wantContain string
	}{
		{
			name:        "url_form",
			dsn:         "postgres://svc:SECRET_DB_PASSWORD@db.internal:5432/api2mcp?sslmode=require&password=SECRET_DB_QUERY",
			wantContain: "db.internal:5432/api2mcp",
		},
		{
			name:        "keyword_form",
			dsn:         "host=db.internal port=5432 user=svc password=SECRET_DB_PASSWORD dbname=api2mcp sslmode=disable",
			wantContain: "db.internal",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.DatabaseURL = tc.dsn
			value := fieldValue(cfg.EffectiveLog(), fieldDatabaseURL)
			for _, forbidden := range []string{"SECRET_DB_PASSWORD", "SECRET_DB_QUERY", "svc:"} {
				if strings.Contains(value, forbidden) {
					t.Fatalf("EffectiveLog leaked %q in database_url: %q", forbidden, value)
				}
			}
			if !strings.Contains(value, tc.wantContain) {
				t.Fatalf("sanitized database_url = %q, want substring %q", value, tc.wantContain)
			}
		})
	}
}

func TestEffectiveLogMalformedDatabaseURLIsFullyRedacted(t *testing.T) {
	cfg := validConfig()
	cfg.DatabaseURL = "not a dsn with SECRET_DB_PASSWORD"
	value := fieldValue(cfg.EffectiveLog(), fieldDatabaseURL)
	if strings.Contains(value, "SECRET_DB_PASSWORD") {
		t.Fatalf("EffectiveLog leaked malformed database_url: %q", value)
	}
	if value != "[REDACTED]" {
		t.Fatalf("malformed database_url = %q, want [REDACTED]", value)
	}
}

func TestEffectiveLogNilConfig(t *testing.T) {
	var cfg *Config
	if fields := cfg.EffectiveLog(); fields != nil {
		t.Fatalf("nil config EffectiveLog = %#v, want nil", fields)
	}
}

func fieldValue(fields []Field, name string) string {
	for _, field := range fields {
		if field.Name == name {
			return field.Value
		}
	}
	return ""
}
