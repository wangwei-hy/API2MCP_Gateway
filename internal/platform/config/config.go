// 配置加载：解析 YAML/JSON 文件并应用 API2MCP_* 环境变量覆盖，覆盖 14 项契约配置。
// 未知键被忽略；错误信息包含字段名但不输出凭据。

// Package config loads and validates the API2MCP Gateway startup
// configuration described by docs/design/contracts/config-v0.1.md.
//
// Loading and validation are purely local operations: no DNS lookup and no
// network request is performed. YAML and JSON are both accepted because JSON
// is a subset of YAML 1.2 and a single yaml.v3 decoder handles both.
package config

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Default values from config-v0.1.md §2. They are exported so callers and
// tests can refer to the frozen defaults without duplicating literals.
const (
	DefaultListenAddress                  = "127.0.0.1:8080"
	DefaultLogLevel                       = "info"
	DefaultMCPEndpoint                    = "/mcp"
	DefaultHealthEndpoint                 = "/healthz"
	DefaultConnectTimeout                 = 3 * time.Second
	DefaultRequestTimeout                 = 10 * time.Second
	DefaultSpecMaxBytes             int64 = 10 * 1024 * 1024
	DefaultSchemaMaxDepth                 = 32
	DefaultSchemaMaxNodes                 = 10000
	DefaultMCPMaxRequestBytes       int64 = 1024 * 1024
	DefaultUpstreamMaxResponseBytes int64 = 10 * 1024 * 1024
	DefaultRedirectPolicy                 = "deny"
)

// NonLoopbackWarningText is emitted for a non-loopback listen address
// (config-v0.1.md §4, R-12). v0.1 has no authentication.
const NonLoopbackWarningText = "v0.1 无认证，不得暴露于不可信网络"

// EnvPrefix is prepended to the upper-case configuration field name to form
// the environment variable that overrides the file value.
const EnvPrefix = "API2MCP_"

// Configuration field names. Using constants keeps error messages and
// environment mappings consistent with the contract.
const (
	fieldConfigFile = "config_file"

	fieldListenAddress            = "listen_address"
	fieldLogLevel                 = "log_level"
	fieldMCPEndpoint              = "mcp_endpoint"
	fieldHealthEndpoint           = "health_endpoint"
	fieldUpstreamBaseURL          = "upstream_base_url"
	fieldConnectTimeout           = "connect_timeout"
	fieldRequestTimeout           = "request_timeout"
	fieldSpecFilePath             = "spec_file_path"
	fieldSpecMaxBytes             = "spec_max_bytes"
	fieldSchemaMaxDepth           = "schema_max_depth"
	fieldSchemaMaxNodes           = "schema_max_nodes"
	fieldMCPMaxRequestBytes       = "mcp_max_request_bytes"
	fieldUpstreamMaxResponseBytes = "upstream_max_response_bytes"
	fieldRedirectPolicy           = "redirect_policy"
)

// Config holds the 14 contractual configuration items.
type Config struct {
	ListenAddress  string
	LogLevel       string
	MCPEndpoint    string
	HealthEndpoint string

	UpstreamBaseURL string
	ConnectTimeout  time.Duration
	RequestTimeout  time.Duration

	SpecFilePath string
	SpecMaxBytes int64

	SchemaMaxDepth int
	SchemaMaxNodes int

	MCPMaxRequestBytes       int64
	UpstreamMaxResponseBytes int64

	RedirectPolicy string
}

// Field is one effective configuration entry returned by EffectiveLog.
type Field struct {
	Name  string
	Value string
}

// Default returns the contractual defaults. Required items
// (upstream_base_url, spec_file_path) are intentionally empty.
func Default() Config {
	return Config{
		ListenAddress:            DefaultListenAddress,
		LogLevel:                 DefaultLogLevel,
		MCPEndpoint:              DefaultMCPEndpoint,
		HealthEndpoint:           DefaultHealthEndpoint,
		UpstreamBaseURL:          "",
		ConnectTimeout:           DefaultConnectTimeout,
		RequestTimeout:           DefaultRequestTimeout,
		SpecFilePath:             "",
		SpecMaxBytes:             DefaultSpecMaxBytes,
		SchemaMaxDepth:           DefaultSchemaMaxDepth,
		SchemaMaxNodes:           DefaultSchemaMaxNodes,
		MCPMaxRequestBytes:       DefaultMCPMaxRequestBytes,
		UpstreamMaxResponseBytes: DefaultUpstreamMaxResponseBytes,
		RedirectPolicy:           DefaultRedirectPolicy,
	}
}

// Load reads a YAML or JSON configuration file (path may be empty for an
// environment-only configuration) and applies API2MCP_* environment
// overrides. Load does not validate; call Validate afterwards.
func Load(ctx context.Context, path string) (*Config, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, newFieldErrorWithCause(
				fieldConfigFile, "cannot read configuration file", err,
			)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := applyFile(&cfg, data); err != nil {
			return nil, err
		}
	}

	if err := applyEnv(&cfg); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// applyFile decodes a YAML/JSON document into cfg. Unknown keys are ignored
// and are never retained, logged, echoed or included in error messages.
func applyFile(cfg *Config, data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		// Never surface the decoder message: it may quote file content.
		return newFieldError(fieldConfigFile, "malformed YAML or JSON")
	}
	if doc.Kind == 0 {
		return nil
	}

	root := &doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return newFieldError(fieldConfigFile, "top-level value must be a mapping/object")
	}

	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode := root.Content[i]
		valueNode := root.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode {
			return newFieldError(fieldConfigFile, "mapping keys must be strings")
		}
		if err := applyFileValue(cfg, keyNode.Value, valueNode); err != nil {
			return err
		}
	}
	return nil
}

func applyFileValue(cfg *Config, field string, node *yaml.Node) error {
	switch field {
	case fieldListenAddress:
		return setString(&cfg.ListenAddress, field, node)
	case fieldLogLevel:
		return setString(&cfg.LogLevel, field, node)
	case fieldMCPEndpoint:
		return setString(&cfg.MCPEndpoint, field, node)
	case fieldHealthEndpoint:
		return setString(&cfg.HealthEndpoint, field, node)
	case fieldUpstreamBaseURL:
		return setString(&cfg.UpstreamBaseURL, field, node)
	case fieldConnectTimeout:
		return setDuration(&cfg.ConnectTimeout, field, node)
	case fieldRequestTimeout:
		return setDuration(&cfg.RequestTimeout, field, node)
	case fieldSpecFilePath:
		return setString(&cfg.SpecFilePath, field, node)
	case fieldSpecMaxBytes:
		return setInt64(&cfg.SpecMaxBytes, field, node)
	case fieldSchemaMaxDepth:
		return setInt(&cfg.SchemaMaxDepth, field, node)
	case fieldSchemaMaxNodes:
		return setInt(&cfg.SchemaMaxNodes, field, node)
	case fieldMCPMaxRequestBytes:
		return setInt64(&cfg.MCPMaxRequestBytes, field, node)
	case fieldUpstreamMaxResponseBytes:
		return setInt64(&cfg.UpstreamMaxResponseBytes, field, node)
	case fieldRedirectPolicy:
		return setString(&cfg.RedirectPolicy, field, node)
	default:
		// Unknown keys are ignored by contract; their values are never stored.
		return nil
	}
}

func setString(dst *string, field string, node *yaml.Node) error {
	if node.Tag != "!!str" {
		return newFieldError(field, "must be a string")
	}
	var value string
	if err := node.Decode(&value); err != nil {
		return newFieldError(field, "must be a string")
	}
	*dst = value
	return nil
}

func setDuration(dst *time.Duration, field string, node *yaml.Node) error {
	if node.Tag != "!!str" {
		return newFieldError(field, "must be a duration string such as 3s")
	}
	var raw string
	if err := node.Decode(&raw); err != nil {
		return newFieldError(field, "must be a duration string such as 3s")
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return newFieldError(field, "must be a duration string such as 3s")
	}
	*dst = value
	return nil
}

func setInt64(dst *int64, field string, node *yaml.Node) error {
	if node.Tag != "!!int" && node.Tag != "!!str" {
		return newFieldError(field, "must be an integer")
	}
	var value int64
	if err := node.Decode(&value); err != nil {
		return newFieldError(field, "must be an integer")
	}
	*dst = value
	return nil
}

func setInt(dst *int, field string, node *yaml.Node) error {
	if node.Tag != "!!int" && node.Tag != "!!str" {
		return newFieldError(field, "must be an integer")
	}
	var value int
	if err := node.Decode(&value); err != nil {
		return newFieldError(field, "must be an integer")
	}
	*dst = value
	return nil
}

type envBinding struct {
	name  string
	field string
}

// envBindings returns the complete API2MCP_* mapping for all 14 items.
// It returns a value (not a package-level slice) so callers cannot mutate
// shared configuration state.
func envBindings() [14]envBinding {
	return [14]envBinding{
		{EnvPrefix + "LISTEN_ADDRESS", fieldListenAddress},
		{EnvPrefix + "LOG_LEVEL", fieldLogLevel},
		{EnvPrefix + "MCP_ENDPOINT", fieldMCPEndpoint},
		{EnvPrefix + "HEALTH_ENDPOINT", fieldHealthEndpoint},
		{EnvPrefix + "UPSTREAM_BASE_URL", fieldUpstreamBaseURL},
		{EnvPrefix + "CONNECT_TIMEOUT", fieldConnectTimeout},
		{EnvPrefix + "REQUEST_TIMEOUT", fieldRequestTimeout},
		{EnvPrefix + "SPEC_FILE_PATH", fieldSpecFilePath},
		{EnvPrefix + "SPEC_MAX_BYTES", fieldSpecMaxBytes},
		{EnvPrefix + "SCHEMA_MAX_DEPTH", fieldSchemaMaxDepth},
		{EnvPrefix + "SCHEMA_MAX_NODES", fieldSchemaMaxNodes},
		{EnvPrefix + "MCP_MAX_REQUEST_BYTES", fieldMCPMaxRequestBytes},
		{EnvPrefix + "UPSTREAM_MAX_RESPONSE_BYTES", fieldUpstreamMaxResponseBytes},
		{EnvPrefix + "REDIRECT_POLICY", fieldRedirectPolicy},
	}
}

func applyEnv(cfg *Config) error {
	for _, binding := range envBindings() {
		raw, ok := os.LookupEnv(binding.name)
		if !ok {
			continue
		}
		// A present variable overrides the file value even when it is empty;
		// the subsequent Validate call then reports the field as invalid.
		switch binding.field {
		case fieldListenAddress:
			cfg.ListenAddress = raw
		case fieldLogLevel:
			cfg.LogLevel = raw
		case fieldMCPEndpoint:
			cfg.MCPEndpoint = raw
		case fieldHealthEndpoint:
			cfg.HealthEndpoint = raw
		case fieldUpstreamBaseURL:
			cfg.UpstreamBaseURL = raw
		case fieldConnectTimeout:
			value, err := parseDuration(fieldConnectTimeout, raw)
			if err != nil {
				return err
			}
			cfg.ConnectTimeout = value
		case fieldRequestTimeout:
			value, err := parseDuration(fieldRequestTimeout, raw)
			if err != nil {
				return err
			}
			cfg.RequestTimeout = value
		case fieldSpecFilePath:
			cfg.SpecFilePath = raw
		case fieldSpecMaxBytes:
			value, err := parseInt64(fieldSpecMaxBytes, raw)
			if err != nil {
				return err
			}
			cfg.SpecMaxBytes = value
		case fieldSchemaMaxDepth:
			value, err := parseInt(fieldSchemaMaxDepth, raw)
			if err != nil {
				return err
			}
			cfg.SchemaMaxDepth = value
		case fieldSchemaMaxNodes:
			value, err := parseInt(fieldSchemaMaxNodes, raw)
			if err != nil {
				return err
			}
			cfg.SchemaMaxNodes = value
		case fieldMCPMaxRequestBytes:
			value, err := parseInt64(fieldMCPMaxRequestBytes, raw)
			if err != nil {
				return err
			}
			cfg.MCPMaxRequestBytes = value
		case fieldUpstreamMaxResponseBytes:
			value, err := parseInt64(fieldUpstreamMaxResponseBytes, raw)
			if err != nil {
				return err
			}
			cfg.UpstreamMaxResponseBytes = value
		case fieldRedirectPolicy:
			cfg.RedirectPolicy = raw
		}
	}
	return nil
}

func parseDuration(field, raw string) (time.Duration, error) {
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, newFieldError(field, "must be a duration string such as 3s")
	}
	return value, nil
}

func parseInt64(field, raw string) (int64, error) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, newFieldError(field, "must be an integer")
	}
	return value, nil
}

func parseInt(field, raw string) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, newFieldError(field, "must be an integer")
	}
	return value, nil
}
