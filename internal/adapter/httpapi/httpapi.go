// 管理后端 JSON API（REQ-0201/0202/0203/0204/0207/0208/0209/0210，
// module-interfaces-v0.2.md §3.1，admin-ui-v0.2.md）。net/http 标准库实现。
// 只做 DTO 解析/校验与错误映射；所有业务判定在 application 层。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/api2mcp/gateway/internal/domain"
)

// ErrBody is the unified error body (dto-v0.2 §7, admin-ui-v0.2 §4.3).
type ErrBody struct {
	Error ErrDetail `json:"error"`
}

// ErrDetail is the structured error payload; it never contains stacks or secrets.
type ErrDetail struct {
	Category string               `json:"category"`
	Code     string               `json:"code"`
	Message  string               `json:"message"`
	Details  []domain.FieldDetail `json:"details,omitempty"`
}

// WriteJSON writes a JSON response with the given status.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// WriteError maps a domain error (or any error) to the unified error body and
// an HTTP status. Unknown errors become 500 Internal/INTERNAL with a fixed
// message so no stack trace or sensitive value leaks.
func WriteError(w http.ResponseWriter, err error) {
	if v, ok := w.(*v03ResponseWriter); ok {
		writeV03Error(v.ResponseWriter, err)
		return
	}
	status, body := MapError(err)
	WriteJSON(w, status, body)
}

// MapError returns the HTTP status and error body for err.
func MapError(err error) (int, ErrBody) {
	var ge *domain.GatewayError
	if !errors.As(err, &ge) {
		return http.StatusInternalServerError, ErrBody{Error: ErrDetail{
			Category: string(domain.CategoryInternal),
			Code:     domain.CodeInternal,
			Message:  "internal error",
		}}
	}
	detail := ErrDetail{
		Category: string(ge.Category),
		Code:     ge.Code,
		Message:  ge.Message,
		Details:  ge.Details,
	}
	switch ge.Code {
	case domain.CodeNotFound:
		return http.StatusNotFound, ErrBody{Error: detail}
	case domain.CodeAuthRequired, domain.CodeAuthInvalidCredential:
		return http.StatusUnauthorized, ErrBody{Error: detail}
	case domain.CodeAuthAmbiguousCredential:
		return http.StatusBadRequest, ErrBody{Error: detail}
	case domain.CodePasswordChangeRequired, domain.CodeForbidden, domain.CodeCSRFInvalid,
		domain.CodeLastAdminProtected, domain.CodeSelfEscalationDenied:
		return http.StatusForbidden, ErrBody{Error: detail}
	case domain.CodeRateLimitExceeded:
		return http.StatusTooManyRequests, ErrBody{Error: detail}
	case domain.CodeCredentialUnavailable:
		return http.StatusBadGateway, ErrBody{Error: detail}
	case domain.CodeRequestTooLarge:
		return http.StatusRequestEntityTooLarge, ErrBody{Error: detail}
	case domain.CodeNameConflict, domain.CodeEndpointConflict, domain.CodeSpecVersionExists,
		domain.CodePublishConflict, domain.CodeReferenceInUse, domain.CodeResourceImmutable,
		domain.CodeToolDisabled, domain.CodeServerDisabled, domain.CodeServiceDisabled,
		domain.CodeToolNotPublished:
		return http.StatusConflict, ErrBody{Error: detail}
	case domain.CodeDatabaseUnavailable:
		return http.StatusServiceUnavailable, ErrBody{Error: detail}
	case domain.CodeInvalidArguments, domain.CodeMalformedRequest, domain.CodeInvalidCredentialRef,
		domain.CodeUnsupportedMapping, domain.CodePublishValidationFailed, domain.CodeInvalidSpec,
		domain.CodeUnsupportedVersion, domain.CodePolicyInvalid:
		return http.StatusUnprocessableEntity, ErrBody{Error: detail}
	case domain.CodeInternal:
		return http.StatusInternalServerError, ErrBody{Error: detail}
	default:
		if ge.Category == domain.CategoryValidation {
			return http.StatusBadRequest, ErrBody{Error: detail}
		}
		return http.StatusInternalServerError, ErrBody{Error: detail}
	}
}

// DecodeJSON reads a size-limited JSON body into dst. Unknown fields are
// rejected so typos never silently pass; errors are mapped to INVALID_ARGUMENTS.
func DecodeJSON(r *http.Request, maxBytes int64, dst any) error {
	if r == nil || r.Body == nil {
		return fieldError("request body is required")
	}
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	limited := io.LimitReader(r.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	_ = r.Body.Close()
	if err != nil {
		return fieldError("request body could not be read")
	}
	if int64(len(data)) > maxBytes {
		return domain.NewError(domain.CategoryValidation, domain.CodeRequestTooLarge, "request body too large")
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return fieldError("request body is required")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return fieldError("request body is not valid JSON for this endpoint")
	}
	return nil
}

// ParsePage parses page/size query parameters into a Page (1-based page).
func ParsePage(r *http.Request) (page, size, offset int) {
	page = 1
	size = 20
	if r == nil {
		return page, size, 0
	}
	q := r.URL.Query()
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			page = v
		}
	}
	if raw := strings.TrimSpace(q.Get("size")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 200 {
			size = v
		}
	}
	return page, size, (page - 1) * size
}

// RequestContext returns r.Context() or a background context for nil receivers.
func RequestContext(r *http.Request) context.Context {
	if r == nil {
		return context.Background()
	}
	return r.Context()
}

func fieldError(reason string) *domain.GatewayError {
	err := domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, reason)
	return err
}
