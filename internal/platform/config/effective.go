// 生效配置与回环判定：非回环监听时生成强制警示文案，不受 log_level 过滤。

package config

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// EffectiveLog returns the 23 effective, non-sensitive configuration items
// followed by non_loopback_warning (empty for a loopback address). Unknown
// file keys, environment variables and credential-bearing values are never
// included; database_url is masked.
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
		{Name: fieldAPIBasePath, Value: c.APIBasePath},
		{Name: fieldUIBasePath, Value: c.UIBasePath},
		{Name: fieldMCPPathPrefix, Value: c.MCPPathPrefix},
		{Name: fieldDatabaseURL, Value: sanitizeDatabaseURL(c.DatabaseURL)},
		{Name: fieldDBMaxConns, Value: strconv.Itoa(c.DBMaxConns)},
		{Name: fieldDBConnectTimeout, Value: c.DBConnectTimeout.String()},
		{Name: fieldDBQueryTimeout, Value: c.DBQueryTimeout.String()},
		{Name: fieldAdminMaxRequestBytes, Value: strconv.FormatInt(c.AdminMaxRequestBytes, 10)},
		{Name: fieldMigrateOnStart, Value: strconv.FormatBool(c.MigrateOnStart)},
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

// NonLoopbackWarning returns the v0.3 fixed warning text for a non-loopback
// listen address, or "" for a loopback address. The text replaces the v0.2
// "no authentication" wording with "authentication but no TLS"
// (config-logging-v0.3.md §1, ADR-0028).
func (c *Config) NonLoopbackWarning() string {
	if c == nil || isLoopbackAddress(c.ListenAddress) {
		return ""
	}
	return NonLoopbackAuthNoTLSWarningText
}

// IsLoopbackListenAddress reports whether the configured listen address is a
// loopback address (127.0.0.0/8 or ::1).
func (c *Config) IsLoopbackListenAddress() bool {
	if c == nil {
		return false
	}
	return isLoopbackAddress(c.ListenAddress)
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

// sanitizeDatabaseURL masks credentials in a PostgreSQL DSN. URL-form DSNs
// drop the user-info and redact credential-like query values; keyword/value
// DSNs mask password/user/secret/token values. Malformed input yields a
// fixed marker so no secret can leak. No network access is performed.
func sanitizeDatabaseURL(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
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
	pairs, ok := parseKeywordDSN(raw)
	if !ok {
		return "[REDACTED]"
	}
	var builder strings.Builder
	for i, pair := range pairs {
		if i > 0 {
			builder.WriteByte(' ')
		}
		value := pair.value
		if isSensitiveDatabaseKey(pair.key) {
			value = "[REDACTED]"
		}
		builder.WriteString(pair.key)
		builder.WriteByte('=')
		builder.WriteString(quoteDSNValue(value))
	}
	return builder.String()
}

func isSensitiveDatabaseKey(key string) bool {
	normalized := strings.ToLower(key)
	for _, marker := range []string{
		"password", "passwd", "pwd", "user", "secret", "token", "credential",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func quoteDSNValue(value string) string {
	if value == "" {
		return "''"
	}
	if strings.ContainsAny(value, " \t\n\r'\"\\") {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value) + "'"
	}
	return value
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
