package config

import (
	"strings"
	"testing"
)

// TestContractFixtures locks the checked-in fixtures to their intended
// outcome. This is the fixture half of T-0101-1.
func TestContractFixtures(t *testing.T) {
	cases := []struct {
		file      string
		wantField string // empty means the fixture must load and validate
	}{
		{file: "valid.yaml"},
		{file: "valid.json"},
		{file: "minimal-required.yaml"},
		{file: "non-loopback-warning.yaml"},
		{file: "with-credentials.yaml"},
		{file: "invalid-timeout-zero.yaml", wantField: fieldRequestTimeout},
		{file: "invalid-baseurl-empty.yaml", wantField: fieldUpstreamBaseURL},
		{file: "invalid-listen-empty.yaml", wantField: fieldListenAddress},
		{file: "invalid-listen-unparseable.yaml", wantField: fieldListenAddress},
		{file: "invalid-log-level.yaml", wantField: fieldLogLevel},
		{file: "invalid-endpoint-relative.yaml", wantField: fieldMCPEndpoint},
		{file: "invalid-baseurl-relative.yaml", wantField: fieldUpstreamBaseURL},
		{file: "invalid-baseurl-scheme.yaml", wantField: fieldUpstreamBaseURL},
		{file: "invalid-timeout-negative.yaml", wantField: fieldConnectTimeout},
		{file: "invalid-timeout-nonnumeric.yaml", wantField: fieldRequestTimeout},
		{file: "invalid-redirect-policy.yaml", wantField: fieldRedirectPolicy},
		{file: "invalid-syntax.yaml", wantField: fieldConfigFile},
		{file: "with-credentials-invalid.yaml", wantField: fieldUpstreamBaseURL},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			clearConfigEnv(t)
			setTestDatabaseEnv(t)
			_, err := loadAndValidate(t, fixturePath(tc.file))
			if tc.wantField == "" {
				if err != nil {
					t.Fatalf("expected valid fixture, got %v", err)
				}
				return
			}
			requireConfigError(t, err, tc.wantField)
		})
	}
}

func TestCredentialFixturesNeverLeakSentinels(t *testing.T) {
	sentinels := []string{
		"SECRET_TOKEN_0101",
		"SECRET_KEY_0101",
		"SECRET_PASSWORD_0101",
		"SECRET_VALUE_0101",
		"SECRET_HEADER_0101",
		"SECRET_COOKIE_0101",
		"SECRET_URL_PASSWORD_0101",
	}

	t.Run("valid_effective_log", func(t *testing.T) {
		clearConfigEnv(t)
		setTestDatabaseEnv(t)
		cfg, err := loadAndValidate(t, fixturePath("with-credentials.yaml"))
		if err != nil {
			t.Fatalf("load and validate: %v", err)
		}
		effective := renderFields(cfg.EffectiveLog())
		assertNoSentinels(t, "EffectiveLog", effective, sentinels)
	})

	t.Run("invalid_error_text", func(t *testing.T) {
		clearConfigEnv(t)
		setTestDatabaseEnv(t)
		_, err := loadAndValidate(t, fixturePath("with-credentials-invalid.yaml"))
		if err == nil {
			t.Fatal("expected invalid configuration")
		}
		assertNoSentinels(t, "error text", err.Error(), sentinels)
	})

	t.Run("database_url_effective_log", func(t *testing.T) {
		clearConfigEnv(t)
		t.Setenv("API2MCP_DATABASE_URL", "postgres://svc:SECRET_PASSWORD_0101@127.0.0.1:5432/api2mcp?sslmode=disable&password=SECRET_KEY_0101")
		cfg, err := loadAndValidate(t, fixturePath("with-credentials.yaml"))
		if err != nil {
			t.Fatalf("load and validate: %v", err)
		}
		effective := renderFields(cfg.EffectiveLog())
		assertNoSentinels(t, "EffectiveLog database_url", effective, sentinels)
	})

	t.Run("database_url_invalid_error_text", func(t *testing.T) {
		clearConfigEnv(t)
		t.Setenv("API2MCP_DATABASE_URL", "postgres://svc:SECRET_PASSWORD_0101@/api2mcp")
		cfg, err := loadAndValidate(t, fixturePath("valid.yaml"))
		if err == nil {
			t.Fatal("expected invalid configuration")
		}
		_ = cfg
		assertNoSentinels(t, "error text database_url", err.Error(), sentinels)
	})
}

func renderFields(fields []Field) string {
	var builder strings.Builder
	for _, field := range fields {
		builder.WriteString(field.Name)
		builder.WriteByte('=')
		builder.WriteString(field.Value)
		builder.WriteByte('\n')
	}
	return builder.String()
}

func assertNoSentinels(t *testing.T, where, haystack string, sentinels []string) {
	t.Helper()
	for _, sentinel := range sentinels {
		if strings.Contains(haystack, sentinel) {
			t.Fatalf("%s leaked sentinel %q:\n%s", where, sentinel, haystack)
		}
	}
}
