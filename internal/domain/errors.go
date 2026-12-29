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

	// v0.2 Validation: conflicts, invalid mappings/placeholders and
	// reference/immutability/state rejections (error-model-v0.2.md §4).
	CodeNameConflict            = "NAME_CONFLICT"
	CodeEndpointConflict        = "ENDPOINT_CONFLICT"
	CodeSpecVersionExists       = "SPEC_VERSION_EXISTS"
	CodeInvalidCredentialRef    = "INVALID_CREDENTIAL_REF"
	CodeUnsupportedMapping      = "UNSUPPORTED_MAPPING"
	CodePublishConflict         = "PUBLISH_CONFLICT"
	CodeReferenceInUse          = "REFERENCE_IN_USE"
	CodeResourceImmutable       = "RESOURCE_IMMUTABLE"
	CodeToolNotPublished        = "TOOL_NOT_PUBLISHED"
	CodeToolDisabled            = "TOOL_DISABLED"
	CodeServerDisabled          = "SERVER_DISABLED"
	CodeServiceDisabled         = "SERVICE_DISABLED"
	CodePublishValidationFailed = "PUBLISH_VALIDATION_FAILED"

	// v0.2 Transformation (internal localization code).
	CodeOutputMappingFailed = "OUTPUT_MAPPING_FAILED"

	// v0.2 Internal.
	CodeDatabaseUnavailable = "DATABASE_UNAVAILABLE"
	CodeNotFound            = "NOT_FOUND"

	// v0.3 Authentication (contracts-index-v0.3.md §2, REQ-0301/0302).
	CodeAuthRequired            = "AUTH_REQUIRED"
	CodeAuthInvalidCredential   = "AUTH_INVALID_CREDENTIAL"
	CodeAuthAmbiguousCredential = "AUTH_AMBIGUOUS_CREDENTIAL"
	CodePasswordChangeRequired  = "PASSWORD_CHANGE_REQUIRED"

	// v0.3 Authorization (contracts-index-v0.3.md §2, REQ-0304).
	// CodeNotFound is classified by call surface via CategoryForFace
	// (CR-V03-0004): management face Authorization, MCP face Internal.
	CodeForbidden            = "FORBIDDEN"
	CodeCSRFInvalid          = "CSRF_INVALID"
	CodeLastAdminProtected   = "LAST_ADMIN_PROTECTED"
	CodeSelfEscalationDenied = "SELF_ESCALATION_DENIED"

	// v0.3 Validation (contracts-index-v0.3.md §2, REQ-0306/0307).
	CodePolicyInvalid = "POLICY_INVALID"

	// v0.3 Policy (contracts-index-v0.3.md §2, REQ-0306/0307).
	CodeRateLimitExceeded = "RATE_LIMIT_EXCEEDED"

	// v0.3 Credential (contracts-index-v0.3.md §2, REQ-0303).
	CodeCredentialUnavailable = "CREDENTIAL_UNAVAILABLE"
)

// CallFace identifies the transport surface that emits a GatewayError.
// NOT_FOUND is deliberately the only code whose category depends on the
// surface (CR-V03-0004 / U3-ARCH-15).
type CallFace string

const (
	// FaceManagement is the management HTTP API surface.
	FaceManagement CallFace = "management"
	// FaceMCP is the MCP runtime surface.
	FaceMCP CallFace = "mcp"
)

// FieldDetail is one field-level error detail (error-model-v0.2.md §1).
// Field and Reason must already be redacted and must not contain sensitive
// values.
type FieldDetail struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// GatewayError is the unified error object (error-model-v0.2.md §1).
//
// Category, Code and Message are required. Message and Details must already
// be redacted by the caller via platform/redact.Error; the domain package
// does not implement redaction. Stack traces and sensitive payloads must
// never be attached.
type GatewayError struct {
	Category       ErrorCategory
	Code           string
	Message        string
	Details        []FieldDetail
	UpstreamStatus int
}

// NewError builds a GatewayError with the given category, code and message.
func NewError(category ErrorCategory, code, message string) *GatewayError {
	return &GatewayError{Category: category, Code: code, Message: message}
}

// CategoryOf returns the authoritative ErrorCategory for a GatewayError.Code
// (error-model-v0.2.md §2-§4, contracts-index-v0.3.md §2).
//
// NOT_FOUND keeps its v0.2 Internal classification here so the MCP surface
// stays byte-compatible (CR-V03-0004). The management surface must use
// CategoryForFace(FaceManagement, CodeNotFound) which yields Authorization.
func CategoryOf(code string) (ErrorCategory, bool) {
	return CategoryForFace(FaceMCP, code)
}

// CategoryForFace returns the authoritative ErrorCategory for a code on the
// given transport surface. The only surface-dependent code is NOT_FOUND:
// management face -> Authorization, MCP face -> Internal (CR-V03-0004).
func CategoryForFace(face CallFace, code string) (ErrorCategory, bool) {
	if code == CodeNotFound && face == FaceManagement {
		return CategoryAuthorization, true
	}
	switch code {
	case CodeUnknownTool, CodeInvalidArguments, CodeMalformedRequest,
		CodeInvalidSpec, CodeUnsupportedVersion, CodeInvalidConfig,
		CodeRequestTooLarge,
		CodeNameConflict, CodeEndpointConflict, CodeSpecVersionExists,
		CodeInvalidCredentialRef, CodeUnsupportedMapping, CodePublishConflict,
		CodeReferenceInUse, CodeResourceImmutable, CodeToolNotPublished,
		CodeToolDisabled, CodeServerDisabled, CodeServiceDisabled,
		CodePublishValidationFailed, CodePolicyInvalid:
		return CategoryValidation, true
	case CodeUpstreamConnectFailed, CodeConnectTimeout, CodeUpstreamTimeout,
		CodeUpstreamHTTPStatus, CodeResponseTooLarge, CodeInvalidDestination,
		CodeRedirectNotAllowed:
		return CategoryUpstream, true
	case CodeResponseDecode, CodeOutputMappingFailed:
		return CategoryTransformation, true
	case CodeInternal, CodeCorrelationFallback, CodeDatabaseUnavailable,
		CodeNotFound:
		return CategoryInternal, true
	case CodeAuthRequired, CodeAuthInvalidCredential,
		CodeAuthAmbiguousCredential, CodePasswordChangeRequired:
		return CategoryAuthentication, true
	case CodeForbidden, CodeCSRFInvalid, CodeLastAdminProtected,
		CodeSelfEscalationDenied:
		return CategoryAuthorization, true
	case CodeRateLimitExceeded:
		return CategoryPolicy, true
	case CodeCredentialUnavailable:
		return CategoryCredential, true
	default:
		return "", false
	}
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
