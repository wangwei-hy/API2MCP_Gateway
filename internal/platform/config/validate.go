// 配置校验规则：必填项、枚举、地址、路径与时长/整数边界，全部在启动时一次性校验。

package config

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Validate applies the fail-fast rules from config-v0.1.md §2 and §6.
// It is deterministic, side-effect free and performs no network access.
func (c *Config) Validate() error {
	if c == nil {
		return newFieldError(fieldConfigFile, "configuration is nil")
	}
	if err := validateListenAddress(c.ListenAddress); err != nil {
		return err
	}
	if err := validateLogLevel(c.LogLevel); err != nil {
		return err
	}
	if err := validateEndpoint(fieldMCPEndpoint, c.MCPEndpoint); err != nil {
		return err
	}
	if err := validateEndpoint(fieldHealthEndpoint, c.HealthEndpoint); err != nil {
		return err
	}
	if err := validateUpstreamBaseURL(c.UpstreamBaseURL); err != nil {
		return err
	}
	if err := validatePositiveDuration(fieldConnectTimeout, c.ConnectTimeout); err != nil {
		return err
	}
	if err := validatePositiveDuration(fieldRequestTimeout, c.RequestTimeout); err != nil {
		return err
	}
	if strings.TrimSpace(c.SpecFilePath) == "" {
		return newFieldError(fieldSpecFilePath, "must not be empty")
	}
	if c.SpecMaxBytes <= 0 {
		return newFieldError(fieldSpecMaxBytes, "must be greater than zero")
	}
	if c.SchemaMaxDepth <= 0 {
		return newFieldError(fieldSchemaMaxDepth, "must be greater than zero")
	}
	if c.SchemaMaxNodes <= 0 {
		return newFieldError(fieldSchemaMaxNodes, "must be greater than zero")
	}
	if c.MCPMaxRequestBytes <= 0 {
		return newFieldError(fieldMCPMaxRequestBytes, "must be greater than zero")
	}
	if c.UpstreamMaxResponseBytes <= 0 {
		return newFieldError(fieldUpstreamMaxResponseBytes, "must be greater than zero")
	}
	if c.RedirectPolicy != DefaultRedirectPolicy {
		return newFieldError(fieldRedirectPolicy, `must be "deny" in v0.1`)
	}
	return nil
}

func validateListenAddress(value string) error {
	if value == "" {
		return newFieldError(fieldListenAddress, "must not be empty")
	}
	_, port, err := net.SplitHostPort(value)
	if err != nil {
		return newFieldError(
			fieldListenAddress, "must be a valid host:port address",
		)
	}
	if port == "" {
		return newFieldError(fieldListenAddress, "must include a port")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 0 || portNumber > 65535 {
		return newFieldError(fieldListenAddress, "port must be an integer between 0 and 65535")
	}
	// An empty host (":8080") is accepted by net.SplitHostPort. It is not a
	// loopback address and therefore triggers the non-loopback warning.
	return nil
}

func validateLogLevel(value string) error {
	switch value {
	case "debug", "info", "warn", "error":
		return nil
	default:
		return newFieldError(fieldLogLevel, "must be one of debug, info, warn, error")
	}
}

func validateEndpoint(field, value string) error {
	if value == "" {
		return newFieldError(field, "must not be empty")
	}
	if !strings.HasPrefix(value, "/") {
		return newFieldError(field, "must be an absolute path starting with /")
	}
	return nil
}

func validateUpstreamBaseURL(value string) error {
	if strings.TrimSpace(value) == "" {
		return newFieldError(fieldUpstreamBaseURL, "must not be empty")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return newFieldError(
			fieldUpstreamBaseURL, "must be an absolute http or https URL",
		)
	}
	if !parsed.IsAbs() || parsed.Host == "" || parsed.Opaque != "" {
		return newFieldError(fieldUpstreamBaseURL, "must be an absolute http or https URL")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return newFieldError(fieldUpstreamBaseURL, "scheme must be http or https")
	}
	return nil
}

func validatePositiveDuration(field string, value time.Duration) error {
	if value <= 0 {
		return newFieldError(field, "must be greater than zero")
	}
	return nil
}
