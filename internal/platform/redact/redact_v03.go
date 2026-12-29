// v0.3 脱敏扩展：审计 details 二次扫描器与 v0.3 固定警示/敏感标识。
//
// redact.Containment 实现 domain.AuditRedactor：它报告一个值是否包含任何
// 凭证形态内容（Authorization/Bearer、Cookie、API Key、SECRET_* 哨兵、token
// 值、密码/密钥字面量），供 AuditEvent.details 在校验顺序第 1 步 fail-closed
// （audit-event-v0.3.md §3）。

package redact

import (
	"regexp"
	"strings"
)

// v0.3 credential-shaped patterns not covered by the v0.1/v0.2 set. They are
// immutable after initialization and safe for concurrent use.
var (
	// v03SentinelPattern matches the frozen v0.3 test sentinels
	// (SENTINEL_V03_*). They must never be written to a database, log, audit,
	// API response or UI.
	v03SentinelPattern = regexp.MustCompile(`SENTINEL_V03_[A-Za-z0-9_]+`)

	// jwtPattern matches a compact JWS: three base64url segments. It is used
	// only to detect credential-shaped input; it never validates a token.
	jwtPattern = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)

	// csrfPattern matches an explicit "csrf_token"/"X-CSRF-Token" value.
	csrfPattern = regexp.MustCompile(`(?i)\b(x-csrf-token|csrf_token|csrf-token)\s*[:=]\s*[^\s,;]+`)
)

// Containment reports credential-shaped content. It is the concrete
// domain.AuditRedactor used before writing audit details.
type Containment struct{}

// ContainsSensitive reports whether value includes any credential-shaped
// substring. Empty values are never sensitive.
func (Containment) ContainsSensitive(value string) bool {
	return ContainsSensitiveValue(value)
}

// ContainsSensitiveValue is the package-level implementation shared by
// Containment. It is pure, idempotent and never panics.
func ContainsSensitiveValue(value string) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	if v03SentinelPattern.MatchString(value) ||
		secretSentinelPattern.MatchString(value) ||
		bearerPattern.MatchString(value) ||
		jwtPattern.MatchString(value) ||
		csrfPattern.MatchString(value) {
		return true
	}
	// A name: value / name=value pair for a sensitive field name.
	if sensitiveColonPattern.MatchString(value) || sensitiveEqualsPattern.MatchString(value) {
		return true
	}
	// Re-redaction changing the value means credential-shaped content was
	// present (for example a bare "authorization" field name plus value).
	return Error(value) != value
}

// ScrubV03 applies the v0.3 patterns on top of Error and is idempotent.
func ScrubV03(msg string) string {
	if msg == "" {
		return ""
	}
	// Apply the v0.3 sentinel rule first, then the shared v0.2/v0.1 rules.
	msg = v03SentinelPattern.ReplaceAllString(msg, Placeholder)
	msg = Error(msg)
	msg = jwtPattern.ReplaceAllString(msg, Placeholder)
	msg = csrfPattern.ReplaceAllString(msg, "${1}: "+Placeholder)
	return msg
}
