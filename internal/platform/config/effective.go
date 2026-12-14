// 生效配置与回环判定：非回环监听时生成强制警示文案，不受 log_level 过滤。

package config

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// EffectiveLog returns the 14 effective, non-sensitive configuration items
// followed by non_loopback_warning (empty for a loopback address). Unknown
// file keys, environment variables and credential-bearing values are never
// included.
func (c *Config) EffectiveLog() []Field {
	if c == nil {
		return nil
	}
	fields := []Field{
		{Name: fieldListenAddress, Value: c.ListenAddress},
		{Name: fieldLogLevel, Value: c.LogLevel},
		{Name: fieldMCPEndpoint, Value: c.MCPEndpoint},
		{Name: fieldHealthEndpoint, Value: c.HealthEndpoint},
		{Name: fieldUpstreamBaseURL, Value: sanitizeBaseURL(c.UpstreamBaseURL)},
		{Name: fieldConnectTimeout, Value: c.ConnectTimeout.String()},
		{Name: fieldRequestTimeout, Value: c.RequestTimeout.String()},
		{Name: fieldSpecFilePath, Value: c.SpecFilePath},
		{Name: fieldSpecMaxBytes, Value: strconv.FormatInt(c.SpecMaxBytes, 10)},
		{Name: fieldSchemaMaxDepth, Value: strconv.Itoa(c.SchemaMaxDepth)},
		{Name: fieldSchemaMaxNodes, Value: strconv.Itoa(c.SchemaMaxNodes)},
		{Name: fieldMCPMaxRequestBytes, Value: strconv.FormatInt(c.MCPMaxRequestBytes, 10)},
		{Name: fieldUpstreamMaxResponseBytes, Value: strconv.FormatInt(c.UpstreamMaxResponseBytes, 10)},
		{Name: fieldRedirectPolicy, Value: c.RedirectPolicy},
		{Name: "non_loopback_warning", Value: c.nonLoopbackWarning()},
	}
	return fields
}

func (c *Config) nonLoopbackWarning() string {
	if isLoopbackAddress(c.ListenAddress) {
		return ""
	}
	return NonLoopbackWarningText
}

// isLoopbackAddress mirrors config-v0.1.md §4: only 127.0.0.0/8 and ::1 are
// loopback. An empty host, 0.0.0.0, a hostname (resolved without DNS) or any
// unparseable host is treated as non-loopback.
func isLoopbackAddress(value string) bool {
	host, _, err := net.SplitHostPort(value)
	if err != nil {
		return false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if zone := strings.LastIndexByte(host, '%'); zone >= 0 {
		host = host[:zone]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

// sanitizeBaseURL removes URL user-info and redacts credential-like query
// values so EffectiveLog cannot leak a credential embedded in the base URL.
// No network access is performed.
func sanitizeBaseURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "[REDACTED]"
	}
	parsed.User = nil
	if parsed.RawQuery != "" {
		query := parsed.Query()
		for key := range query {
			if isSensitiveQueryKey(key) {
				query.Set(key, "[REDACTED]")
			}
		}
		parsed.RawQuery = query.Encode()
	}
	if parsed.Fragment != "" || parsed.RawFragment != "" {
		parsed.Fragment = "[REDACTED]"
		parsed.RawFragment = ""
	}
	return parsed.String()
}

func isSensitiveQueryKey(key string) bool {
	normalized := strings.ToLower(key)
	for _, marker := range []string{
		"token", "secret", "password", "credential", "authorization",
		"api_key", "apikey", "api-key", "cookie",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}
