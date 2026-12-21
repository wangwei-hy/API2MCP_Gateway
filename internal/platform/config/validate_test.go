package config

import (
	"errors"
	"strings"
	"testing"
)

var baseConfigPairs = [][2]string{
	{fieldListenAddress, "127.0.0.1:8080"},
	{fieldLogLevel, "info"},
	{fieldMCPEndpoint, "/mcp"},
	{fieldHealthEndpoint, "/healthz"},
	{fieldUpstreamBaseURL, "http://127.0.0.1:9090"},
	{fieldConnectTimeout, "3s"},
	{fieldRequestTimeout, "10s"},
	{fieldSpecFilePath, "testdata/openapi/petstore.json"},
	{fieldSpecMaxBytes, "10485760"},
	{fieldSchemaMaxDepth, "32"},
	{fieldSchemaMaxNodes, "10000"},
	{fieldMCPMaxRequestBytes, "1048576"},
	{fieldUpstreamMaxResponseBytes, "10485760"},
	{fieldRedirectPolicy, "deny"},
	{fieldAPIBasePath, "/api/v1"},
	{fieldUIBasePath, "/ui"},
	{fieldMCPPathPrefix, "/mcp"},
	{fieldDatabaseURL, "postgres://gateway:test-password@127.0.0.1:5432/api2mcp?sslmode=disable"},
	{fieldDBMaxConns, "10"},
	{fieldDBConnectTimeout, "5s"},
	{fieldDBQueryTimeout, "10s"},
	{fieldAdminMaxRequestBytes, "1048576"},
	{fieldMigrateOnStart, "true"},
}

func yamlWith(overrides map[string]string) string {
	var builder strings.Builder
	for _, pair := range baseConfigPairs {
		value := pair[1]
		if override, ok := overrides[pair[0]]; ok {
			value = override
		}
		builder.WriteString(pair[0])
		builder.WriteString(": ")
		builder.WriteString(value)
		builder.WriteByte('\n')
	}
	return builder.String()
}

func TestValidateAcceptsValidConfiguration(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "defaults_plus_required", mutate: func(*Config) {}},
		{name: "loopback_127_8", mutate: func(c *Config) { c.ListenAddress = "127.255.1.9:80" }},
		{name: "loopback_ipv6", mutate: func(c *Config) { c.ListenAddress = "[::1]:8080" }},
		{name: "empty_host_is_parseable", mutate: func(c *Config) { c.ListenAddress = ":8080" }},
		{name: "port_zero_is_parseable", mutate: func(c *Config) { c.ListenAddress = "127.0.0.1:0" }},
		{name: "https_upstream", mutate: func(c *Config) { c.UpstreamBaseURL = "https://api.example.com/v1" }},
		{name: "uppercase_scheme", mutate: func(c *Config) { c.UpstreamBaseURL = "HTTP://127.0.0.1:9090" }},
		{name: "endpoint_with_segments", mutate: func(c *Config) { c.MCPEndpoint = "/v1/mcp" }},
		{name: "large_positive_limits", mutate: func(c *Config) {
			c.SpecMaxBytes = 1
			c.SchemaMaxDepth = 1
			c.SchemaMaxNodes = 1
			c.MCPMaxRequestBytes = 1
			c.UpstreamMaxResponseBytes = 1
			c.AdminMaxRequestBytes = 1
			c.DBMaxConns = 1
		}},
		{name: "keyword_dsn", mutate: func(c *Config) {
			c.DatabaseURL = "host=127.0.0.1 port=5432 user=gateway password=secret dbname=api2mcp sslmode=disable"
		}},
		{name: "migrate_on_start_false", mutate: func(c *Config) { c.MigrateOnStart = false }},
		{name: "path_style_api_base", mutate: func(c *Config) { c.APIBasePath = "/api/v2/admin" }},
		{name: "path_style_ui_base", mutate: func(c *Config) { c.UIBasePath = "/console" }},
		{name: "path_style_mcp_prefix", mutate: func(c *Config) { c.MCPPathPrefix = "/servers" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(cfg)
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestValidateRejectsInvalidConfiguration(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*Config)
		wantField string
	}{
		{name: "listen_address_empty", mutate: func(c *Config) { c.ListenAddress = "" }, wantField: fieldListenAddress},
		{name: "listen_address_whitespace", mutate: func(c *Config) { c.ListenAddress = " " }, wantField: fieldListenAddress},
		{name: "listen_address_unparseable", mutate: func(c *Config) { c.ListenAddress = "not-an-address" }, wantField: fieldListenAddress},
		{name: "listen_address_missing_port", mutate: func(c *Config) { c.ListenAddress = "127.0.0.1:" }, wantField: fieldListenAddress},
		{name: "listen_address_non_numeric_port", mutate: func(c *Config) { c.ListenAddress = "127.0.0.1:http" }, wantField: fieldListenAddress},
		{name: "listen_address_port_out_of_range", mutate: func(c *Config) { c.ListenAddress = "127.0.0.1:65536" }, wantField: fieldListenAddress},
		{name: "log_level_invalid", mutate: func(c *Config) { c.LogLevel = "trace" }, wantField: fieldLogLevel},
		{name: "log_level_case_sensitive", mutate: func(c *Config) { c.LogLevel = "INFO" }, wantField: fieldLogLevel},
		{name: "log_level_empty", mutate: func(c *Config) { c.LogLevel = "" }, wantField: fieldLogLevel},
		{name: "mcp_endpoint_empty", mutate: func(c *Config) { c.MCPEndpoint = "" }, wantField: fieldMCPEndpoint},
		{name: "mcp_endpoint_relative", mutate: func(c *Config) { c.MCPEndpoint = "mcp" }, wantField: fieldMCPEndpoint},
		{name: "health_endpoint_empty", mutate: func(c *Config) { c.HealthEndpoint = "" }, wantField: fieldHealthEndpoint},
		{name: "health_endpoint_relative", mutate: func(c *Config) { c.HealthEndpoint = "healthz" }, wantField: fieldHealthEndpoint},
		{name: "baseurl_empty", mutate: func(c *Config) { c.UpstreamBaseURL = "" }, wantField: fieldUpstreamBaseURL},
		{name: "baseurl_whitespace", mutate: func(c *Config) { c.UpstreamBaseURL = "   " }, wantField: fieldUpstreamBaseURL},
		{name: "baseurl_relative", mutate: func(c *Config) { c.UpstreamBaseURL = "/api" }, wantField: fieldUpstreamBaseURL},
		{name: "baseurl_scheme_relative", mutate: func(c *Config) { c.UpstreamBaseURL = "//127.0.0.1:9090" }, wantField: fieldUpstreamBaseURL},
		{name: "baseurl_ftp", mutate: func(c *Config) { c.UpstreamBaseURL = "ftp://127.0.0.1:9090" }, wantField: fieldUpstreamBaseURL},
		{name: "baseurl_missing_host", mutate: func(c *Config) { c.UpstreamBaseURL = "http://" }, wantField: fieldUpstreamBaseURL},
		{name: "baseurl_opaque", mutate: func(c *Config) { c.UpstreamBaseURL = "http:127.0.0.1:9090" }, wantField: fieldUpstreamBaseURL},
		{name: "connect_timeout_zero", mutate: func(c *Config) { c.ConnectTimeout = 0 }, wantField: fieldConnectTimeout},
		{name: "connect_timeout_negative", mutate: func(c *Config) { c.ConnectTimeout = -1 }, wantField: fieldConnectTimeout},
		{name: "request_timeout_zero", mutate: func(c *Config) { c.RequestTimeout = 0 }, wantField: fieldRequestTimeout},
		{name: "request_timeout_negative", mutate: func(c *Config) { c.RequestTimeout = -1 }, wantField: fieldRequestTimeout},
		{name: "spec_file_path_empty", mutate: func(c *Config) { c.SpecFilePath = "" }, wantField: fieldSpecFilePath},
		{name: "spec_file_path_whitespace", mutate: func(c *Config) { c.SpecFilePath = "  " }, wantField: fieldSpecFilePath},
		{name: "spec_max_bytes_zero", mutate: func(c *Config) { c.SpecMaxBytes = 0 }, wantField: fieldSpecMaxBytes},
		{name: "spec_max_bytes_negative", mutate: func(c *Config) { c.SpecMaxBytes = -1 }, wantField: fieldSpecMaxBytes},
		{name: "schema_max_depth_zero", mutate: func(c *Config) { c.SchemaMaxDepth = 0 }, wantField: fieldSchemaMaxDepth},
		{name: "schema_max_depth_negative", mutate: func(c *Config) { c.SchemaMaxDepth = -1 }, wantField: fieldSchemaMaxDepth},
		{name: "schema_max_nodes_zero", mutate: func(c *Config) { c.SchemaMaxNodes = 0 }, wantField: fieldSchemaMaxNodes},
		{name: "schema_max_nodes_negative", mutate: func(c *Config) { c.SchemaMaxNodes = -1 }, wantField: fieldSchemaMaxNodes},
		{name: "mcp_max_request_bytes_zero", mutate: func(c *Config) { c.MCPMaxRequestBytes = 0 }, wantField: fieldMCPMaxRequestBytes},
		{name: "mcp_max_request_bytes_negative", mutate: func(c *Config) { c.MCPMaxRequestBytes = -1 }, wantField: fieldMCPMaxRequestBytes},
		{name: "upstream_max_response_bytes_zero", mutate: func(c *Config) { c.UpstreamMaxResponseBytes = 0 }, wantField: fieldUpstreamMaxResponseBytes},
		{name: "upstream_max_response_bytes_negative", mutate: func(c *Config) { c.UpstreamMaxResponseBytes = -1 }, wantField: fieldUpstreamMaxResponseBytes},
		{name: "redirect_policy_empty", mutate: func(c *Config) { c.RedirectPolicy = "" }, wantField: fieldRedirectPolicy},
		{name: "redirect_policy_same_host", mutate: func(c *Config) { c.RedirectPolicy = "same-host" }, wantField: fieldRedirectPolicy},
		{name: "api_base_path_empty", mutate: func(c *Config) { c.APIBasePath = "" }, wantField: fieldAPIBasePath},
		{name: "api_base_path_relative", mutate: func(c *Config) { c.APIBasePath = "api/v1" }, wantField: fieldAPIBasePath},
		{name: "ui_base_path_empty", mutate: func(c *Config) { c.UIBasePath = "" }, wantField: fieldUIBasePath},
		{name: "ui_base_path_relative", mutate: func(c *Config) { c.UIBasePath = "ui" }, wantField: fieldUIBasePath},
		{name: "mcp_path_prefix_empty", mutate: func(c *Config) { c.MCPPathPrefix = "" }, wantField: fieldMCPPathPrefix},
		{name: "mcp_path_prefix_relative", mutate: func(c *Config) { c.MCPPathPrefix = "mcp" }, wantField: fieldMCPPathPrefix},
		{name: "database_url_empty", mutate: func(c *Config) { c.DatabaseURL = "" }, wantField: fieldDatabaseURL},
		{name: "database_url_whitespace", mutate: func(c *Config) { c.DatabaseURL = "   " }, wantField: fieldDatabaseURL},
		{name: "database_url_plain_text", mutate: func(c *Config) { c.DatabaseURL = "not-a-dsn" }, wantField: fieldDatabaseURL},
		{name: "database_url_wrong_scheme", mutate: func(c *Config) { c.DatabaseURL = "mysql://u:p@127.0.0.1/db" }, wantField: fieldDatabaseURL},
		{name: "database_url_missing_host", mutate: func(c *Config) { c.DatabaseURL = "postgres://user:pass@/api2mcp" }, wantField: fieldDatabaseURL},
		{name: "database_url_keyword_no_target", mutate: func(c *Config) { c.DatabaseURL = "password=secret" }, wantField: fieldDatabaseURL},
		{name: "db_max_conns_zero", mutate: func(c *Config) { c.DBMaxConns = 0 }, wantField: fieldDBMaxConns},
		{name: "db_max_conns_negative", mutate: func(c *Config) { c.DBMaxConns = -1 }, wantField: fieldDBMaxConns},
		{name: "db_connect_timeout_zero", mutate: func(c *Config) { c.DBConnectTimeout = 0 }, wantField: fieldDBConnectTimeout},
		{name: "db_connect_timeout_negative", mutate: func(c *Config) { c.DBConnectTimeout = -1 }, wantField: fieldDBConnectTimeout},
		{name: "db_query_timeout_zero", mutate: func(c *Config) { c.DBQueryTimeout = 0 }, wantField: fieldDBQueryTimeout},
		{name: "db_query_timeout_negative", mutate: func(c *Config) { c.DBQueryTimeout = -1 }, wantField: fieldDBQueryTimeout},
		{name: "admin_max_request_bytes_zero", mutate: func(c *Config) { c.AdminMaxRequestBytes = 0 }, wantField: fieldAdminMaxRequestBytes},
		{name: "admin_max_request_bytes_negative", mutate: func(c *Config) { c.AdminMaxRequestBytes = -1 }, wantField: fieldAdminMaxRequestBytes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(cfg)
			err := cfg.Validate()
			requireConfigError(t, err, tc.wantField)
			if strings.Contains(err.Error(), "INVALID_SPEC") {
				t.Fatalf("configuration error must not use INVALID_SPEC: %v", err)
			}
		})
	}
}

func TestValidateNilConfig(t *testing.T) {
	var cfg *Config
	err := cfg.Validate()
	requireConfigError(t, err, fieldConfigFile)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

// TestLoadAndValidateTable is the T-0101-1 table drive over file input:
// every invalid group is loaded from a real YAML file and must fail with a
// field-specific INVALID_CONFIG error.
func TestLoadAndValidateTable(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		wantField string
	}{
		{
			name:      "listen_address_empty",
			overrides: map[string]string{fieldListenAddress: `""`},
			wantField: fieldListenAddress,
		},
		{
			name:      "listen_address_unparseable",
			overrides: map[string]string{fieldListenAddress: "not-an-address"},
			wantField: fieldListenAddress,
		},
		{
			name:      "log_level_invalid",
			overrides: map[string]string{fieldLogLevel: "verbose"},
			wantField: fieldLogLevel,
		},
		{
			name:      "mcp_endpoint_empty",
			overrides: map[string]string{fieldMCPEndpoint: `""`},
			wantField: fieldMCPEndpoint,
		},
		{
			name:      "mcp_endpoint_relative",
			overrides: map[string]string{fieldMCPEndpoint: "mcp"},
			wantField: fieldMCPEndpoint,
		},
		{
			name:      "health_endpoint_empty",
			overrides: map[string]string{fieldHealthEndpoint: `""`},
			wantField: fieldHealthEndpoint,
		},
		{
			name:      "health_endpoint_relative",
			overrides: map[string]string{fieldHealthEndpoint: "healthz"},
			wantField: fieldHealthEndpoint,
		},
		{
			name:      "baseurl_empty",
			overrides: map[string]string{fieldUpstreamBaseURL: `""`},
			wantField: fieldUpstreamBaseURL,
		},
		{
			name:      "baseurl_relative",
			overrides: map[string]string{fieldUpstreamBaseURL: "/api"},
			wantField: fieldUpstreamBaseURL,
		},
		{
			name:      "baseurl_non_http_scheme",
			overrides: map[string]string{fieldUpstreamBaseURL: "ftp://127.0.0.1:9090"},
			wantField: fieldUpstreamBaseURL,
		},
		{
			name:      "connect_timeout_zero",
			overrides: map[string]string{fieldConnectTimeout: "0s"},
			wantField: fieldConnectTimeout,
		},
		{
			name:      "connect_timeout_negative",
			overrides: map[string]string{fieldConnectTimeout: "-2s"},
			wantField: fieldConnectTimeout,
		},
		{
			name:      "connect_timeout_non_numeric",
			overrides: map[string]string{fieldConnectTimeout: "abc"},
			wantField: fieldConnectTimeout,
		},
		{
			name:      "request_timeout_zero",
			overrides: map[string]string{fieldRequestTimeout: "0s"},
			wantField: fieldRequestTimeout,
		},
		{
			name:      "request_timeout_negative",
			overrides: map[string]string{fieldRequestTimeout: "-1s"},
			wantField: fieldRequestTimeout,
		},
		{
			name:      "request_timeout_non_numeric",
			overrides: map[string]string{fieldRequestTimeout: "abc"},
			wantField: fieldRequestTimeout,
		},
		{
			name:      "spec_file_path_empty",
			overrides: map[string]string{fieldSpecFilePath: `""`},
			wantField: fieldSpecFilePath,
		},
		{
			name:      "spec_max_bytes_zero",
			overrides: map[string]string{fieldSpecMaxBytes: "0"},
			wantField: fieldSpecMaxBytes,
		},
		{
			name:      "schema_max_depth_zero",
			overrides: map[string]string{fieldSchemaMaxDepth: "0"},
			wantField: fieldSchemaMaxDepth,
		},
		{
			name:      "schema_max_nodes_zero",
			overrides: map[string]string{fieldSchemaMaxNodes: "0"},
			wantField: fieldSchemaMaxNodes,
		},
		{
			name:      "mcp_max_request_bytes_zero",
			overrides: map[string]string{fieldMCPMaxRequestBytes: "0"},
			wantField: fieldMCPMaxRequestBytes,
		},
		{
			name:      "upstream_max_response_bytes_zero",
			overrides: map[string]string{fieldUpstreamMaxResponseBytes: "0"},
			wantField: fieldUpstreamMaxResponseBytes,
		},
		{
			name:      "redirect_policy_invalid",
			overrides: map[string]string{fieldRedirectPolicy: "same-host"},
			wantField: fieldRedirectPolicy,
		},
		{
			name:      "api_base_path_relative",
			overrides: map[string]string{fieldAPIBasePath: "api/v1"},
			wantField: fieldAPIBasePath,
		},
		{
			name:      "ui_base_path_empty",
			overrides: map[string]string{fieldUIBasePath: `""`},
			wantField: fieldUIBasePath,
		},
		{
			name:      "mcp_path_prefix_relative",
			overrides: map[string]string{fieldMCPPathPrefix: "mcp"},
			wantField: fieldMCPPathPrefix,
		},
		{
			name:      "database_url_empty",
			overrides: map[string]string{fieldDatabaseURL: `""`},
			wantField: fieldDatabaseURL,
		},
		{
			name:      "database_url_invalid",
			overrides: map[string]string{fieldDatabaseURL: "mysql://u:p@127.0.0.1/db"},
			wantField: fieldDatabaseURL,
		},
		{
			name:      "database_url_keyword_invalid",
			overrides: map[string]string{fieldDatabaseURL: "host=127.0.0.1 port"},
			wantField: fieldDatabaseURL,
		},
		{
			name:      "db_max_conns_zero",
			overrides: map[string]string{fieldDBMaxConns: "0"},
			wantField: fieldDBMaxConns,
		},
		{
			name:      "db_connect_timeout_zero",
			overrides: map[string]string{fieldDBConnectTimeout: "0s"},
			wantField: fieldDBConnectTimeout,
		},
		{
			name:      "db_query_timeout_zero",
			overrides: map[string]string{fieldDBQueryTimeout: "0s"},
			wantField: fieldDBQueryTimeout,
		},
		{
			name:      "admin_max_request_bytes_zero",
			overrides: map[string]string{fieldAdminMaxRequestBytes: "0"},
			wantField: fieldAdminMaxRequestBytes,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t)
			path := writeTempConfig(t, yamlWith(tc.overrides))
			_, err := loadAndValidate(t, path)
			requireConfigError(t, err, tc.wantField)
		})
	}
}

func TestLoadTypeErrorsAreFieldSpecific(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		wantField string
	}{
		{
			name:      "timeout_is_sequence",
			overrides: map[string]string{fieldConnectTimeout: "[3s]"},
			wantField: fieldConnectTimeout,
		},
		{
			name:      "timeout_is_mapping",
			overrides: map[string]string{fieldRequestTimeout: "{value: 3s}"},
			wantField: fieldRequestTimeout,
		},
		{
			name:      "timeout_is_number_without_unit",
			overrides: map[string]string{fieldConnectTimeout: "3"},
			wantField: fieldConnectTimeout,
		},
		{
			name:      "word_field_is_boolean",
			overrides: map[string]string{fieldSpecFilePath: "true"},
			wantField: fieldSpecFilePath,
		},
		{
			name:      "log_level_is_number",
			overrides: map[string]string{fieldLogLevel: "123"},
			wantField: fieldLogLevel,
		},
		{
			name:      "int_is_word",
			overrides: map[string]string{fieldSpecMaxBytes: "many"},
			wantField: fieldSpecMaxBytes,
		},
		{
			name:      "int_is_float",
			overrides: map[string]string{fieldSchemaMaxDepth: "1.5"},
			wantField: fieldSchemaMaxDepth,
		},
		{
			name:      "int_is_boolean",
			overrides: map[string]string{fieldSchemaMaxNodes: "true"},
			wantField: fieldSchemaMaxNodes,
		},
		{
			name:      "bool_is_word",
			overrides: map[string]string{fieldMigrateOnStart: "yes"},
			wantField: fieldMigrateOnStart,
		},
		{
			name:      "bool_is_number",
			overrides: map[string]string{fieldMigrateOnStart: "123"},
			wantField: fieldMigrateOnStart,
		},
		{
			name:      "db_max_conns_is_word",
			overrides: map[string]string{fieldDBMaxConns: "many"},
			wantField: fieldDBMaxConns,
		},
		{
			name:      "db_connect_timeout_non_numeric",
			overrides: map[string]string{fieldDBConnectTimeout: "abc"},
			wantField: fieldDBConnectTimeout,
		},
		{
			name:      "database_url_is_sequence",
			overrides: map[string]string{fieldDatabaseURL: "[postgres://host/db]"},
			wantField: fieldDatabaseURL,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t)
			path := writeTempConfig(t, yamlWith(tc.overrides))
			_, err := loadAndValidate(t, path)
			requireConfigError(t, err, tc.wantField)
		})
	}
}
