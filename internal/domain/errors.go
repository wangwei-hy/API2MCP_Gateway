// 领域错误模型：ErrorCategory、权威错误码与 GatewayError。
// Error() 只输出类别、代码、已脱敏消息与可选上游状态码，不附加堆栈或敏感数据。

package domain

import (
	"errors"
	"fmt"
)

// ErrorCategory classifies a GatewayError for logs and statistics
// (error-model-v0.1.md §2). The underlying type is string; the value set is
// frozen for v0.1.
type ErrorCategory string

const (
	// Categories enabled in v0.1.
	CategoryValidation     ErrorCategory = "Validation"
	CategoryUpstream       ErrorCategory = "Upstream"
	CategoryTransformation ErrorCategory = "Transformation"
	CategoryInternal       ErrorCategory = "Internal"

	// Categories reserved by the model but not applicable in v0.1. v0.1 has
	// no user system, RBAC, policy engine or credential delegation; these
	// values must never be emitted to fake authentication or authorization
	// behavior (error-model-v0.1.md §2).
	CategoryAuthentication ErrorCategory = "Authentication"
	CategoryAuthorization  ErrorCategory = "Authorization"
	CategoryPolicy         ErrorCategory = "Policy"
	CategoryCredential     ErrorCategory = "Credential"
)

// Authoritative outward error codes (GatewayError.Code). They are the only
// codes that may enter MCP data.code; historical aliases from
// error-model-v0.1.md §3.6 are intentionally not defined.
const (
	// Validation.
	CodeUnknownTool        = "UNKNOWN_TOOL"
	CodeInvalidArguments   = "INVALID_ARGUMENTS"
	CodeMalformedRequest   = "MALFORMED_REQUEST"
	CodeInvalidSpec        = "INVALID_SPEC"
	CodeUnsupportedVersion = "UNSUPPORTED_VERSION"
	CodeInvalidConfig      = "INVALID_CONFIG"
	CodeRequestTooLarge    = "REQUEST_TOO_LARGE"

	// Upstream.
	CodeUpstreamConnectFailed = "UPSTREAM_CONNECT_FAILED"
	CodeConnectTimeout        = "CONNECT_TIMEOUT"
	CodeUpstreamTimeout       = "UPSTREAM_TIMEOUT"
	CodeUpstreamHTTPStatus    = "UPSTREAM_HTTP_STATUS"
	CodeResponseTooLarge      = "RESPONSE_TOO_LARGE"
	CodeInvalidDestination    = "INVALID_DESTINATION"
	CodeRedirectNotAllowed    = "REDIRECT_NOT_ALLOWED"

	// Transformation.
	CodeResponseDecode = "RESPONSE_DECODE"

	// Internal.
	CodeInternal            = "INTERNAL"
	CodeCorrelationFallback = "CORRELATION_FALLBACK"
)

// GatewayError is the unified error object (error-model-v0.1.md §1).
//
// Category, Code and Message are required. Message must already be redacted
// by the caller via platform/redact.Error; the domain package does not
// implement redaction. Stack traces and sensitive payloads must never be
// attached.
type GatewayError struct {
	Category       ErrorCategory
	Code           string
	Message        string
	UpstreamStatus int
}

// Error implements the error interface. It renders only the category, code
// and already-redacted message, plus the upstream status when present. It
// never appends a stack trace.
func (e *GatewayError) Error() string {
	if e == nil {
		return "<nil GatewayError>"
	}
	if e.UpstreamStatus != 0 {
		return fmt.Sprintf("%s: %s: %s (upstream_status=%d)", e.Category, e.Code, e.Message, e.UpstreamStatus)
	}
	return fmt.Sprintf("%s: %s: %s", e.Category, e.Code, e.Message)
}

// HasCode reports whether err is or wraps a *GatewayError with the given
// outward error code. It supports errors.Is/errors.As based classification.
func HasCode(err error, code string) bool {
	var gatewayErr *GatewayError
	if !errors.As(err, &gatewayErr) || gatewayErr == nil {
		return false
	}
	return gatewayErr.Code == code
}
