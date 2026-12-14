// 统一脱敏：按字段名大小写不敏感匹配授权头、Cookie、API Key、Token、密码等敏感字段。
// Log 对字段值脱敏，Error 对错误文本脱敏，debug 级别同样生效。

// Package redact is the single, shared redaction implementation required by
// ADR-0009 and log-fields-v0.1.md §3. Every module that writes a log field or
// an error message must call this package instead of implementing its own
// filtering. Debug output is redacted exactly like every other level.
//
// The functions are pure and safe for concurrent use; they never panic and
// are idempotent, so re-redacting already redacted text leaves it unchanged.
package redact

import (
	"regexp"
	"strings"
)

// Placeholder is the marker written in place of a sensitive value.
const Placeholder = "[REDACTED]"

// Compiled patterns are immutable after initialization and are safe for
// concurrent use. Patterns intentionally cover only credential-shaped values,
// so ordinary locating information (field names, paths, status codes, tool
// names) survives redaction.
var (
	// bearerPattern matches an HTTP Bearer credential. The token character
	// class stops before "[", which keeps the already redacted form
	// "Bearer [REDACTED]" stable and idempotent.
	bearerPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=\-]+`)

	// secretSentinelPattern matches the SECRET_* test/marker sentinel family
	// (for example SECRET_TOKEN_0101, SECRET_KEY_0101).
	secretSentinelPattern = regexp.MustCompile(`\bSECRET_[A-Za-z0-9_]+`)

	// sensitiveKeyPattern lists the normalized sensitive field names, longest
	// first so alternatives such as "set-cookie" win over "cookie". It is a
	// capturing group so the replacement can keep the key and separator and
	// replace only the value.
	sensitiveKeyPattern = `(set-cookie|x-api-key|api-key|api_key|authorization|cookie|token|password|secret|credential)`

	// sensitiveColonPattern redacts the whole value of a sensitive
	// "name: value" pair, including header-style values that contain spaces.
	sensitiveColonPattern = regexp.MustCompile(
		`(?i)\b` + sensitiveKeyPattern + `(\s*:\s*)([^\r\n]+)`,
	)

	// sensitiveEqualsPattern redacts the value of a sensitive "name=value"
	// pair, stopping at common query/JSON delimiters so trailing non-sensitive
	// context (for example "&page=2") is preserved.
	sensitiveEqualsPattern = regexp.MustCompile(
		`(?i)\b` + sensitiveKeyPattern + `(\s*=\s*)([^\s&,;'"\}\)]+)`,
	)
)

// Error redacts credential-shaped content from an error message. The result
// is safe to log or return to a client: it keeps field names, paths, status
// codes and tool names, but replaces Bearer tokens, SECRET_* sentinels and
// the values of sensitive "name: value" / "name=value" pairs.
//
// It is idempotent, treats the empty string as empty, and never panics.
func Error(msg string) string {
	if msg == "" {
		return ""
	}
	// Order matters: sentinel first so it disappears even inside a Bearer or
	// key=value value; bearer second so a header value is reduced before the
	// colon rule consumes the rest of the line.
	msg = secretSentinelPattern.ReplaceAllString(msg, Placeholder)
	msg = bearerPattern.ReplaceAllString(msg, "Bearer "+Placeholder)
	msg = sensitiveColonPattern.ReplaceAllString(msg, "${1}${2}"+Placeholder)
	msg = sensitiveEqualsPattern.ReplaceAllString(msg, "${1}${2}"+Placeholder)
	return msg
}

// Value redacts one log/error field value. When the field name itself is
// sensitive (authorization, cookie, api_key, token, password, secret,
// credential and common variants), the entire value is replaced; otherwise
// only credential-shaped substrings inside the value are replaced.
//
// It is idempotent, treats empty input as empty, and never panics.
func Value(name, value string) string {
	if IsSensitiveField(name) {
		return Placeholder
	}
	return Error(value)
}

// IsSensitiveField reports whether name is a sensitive field name. Matching is
// case-insensitive and normalized across common spellings: "API_KEY",
// "api-key", "X-Api-Key", "set_cookie" and compound names such as
// "access_token" or "client_secret" all match. It is exported so other
// packages (for example the logging adapter) share one sensitive-name set
// instead of defining their own.
func IsSensitiveField(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "" {
		return false
	}
	if isSensitiveCompact(compactFieldName(normalized)) {
		return true
	}
	for _, segment := range strings.FieldsFunc(normalized, isFieldNameSeparator) {
		if isSensitiveSegment(segment) {
			return true
		}
	}
	return false
}

// compactFieldName removes the separators commonly used in HTTP headers,
// query parameters and JSON field names so "set-cookie", "set_cookie" and
// "SetCookie" share one compact form.
func compactFieldName(name string) string {
	return strings.Map(func(r rune) rune {
		if isFieldNameSeparator(r) {
			return -1
		}
		return r
	}, name)
}

func isFieldNameSeparator(r rune) bool {
	switch r {
	case '-', '_', '.', ' ', '\t':
		return true
	default:
		return false
	}
}

// isSensitiveCompact matches the exact sensitive names after separator
// removal, plus common compound variants that end with a credential word (for
// example "access_token", "client_secret", "X-Api-Key").
func isSensitiveCompact(compact string) bool {
	switch compact {
	case "authorization", "cookie", "setcookie", "apikey", "xapikey",
		"token", "password", "secret", "credential":
		return true
	}
	for _, suffix := range []string{"token", "password", "secret", "credential", "apikey"} {
		if strings.HasSuffix(compact, suffix) {
			return true
		}
	}
	return strings.HasPrefix(compact, "authorization")
}

// isSensitiveSegment matches whole separator-delimited parts. This is what
// makes "access_token" and "db-password" sensitive without treating
// "tokenizer" or "monkey" as credentials.
func isSensitiveSegment(segment string) bool {
	switch segment {
	case "authorization", "cookie", "token", "password", "secret", "credential":
		return true
	default:
		return false
	}
}
