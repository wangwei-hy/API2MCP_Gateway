// 配置错误类型与字段级错误构造，供启动时 fail-fast 输出 INVALID_CONFIG。

package config

import (
	"errors"
	"fmt"
)

// CodeInvalidConfig is the authoritative error code for startup
// configuration failures (error-model-v0.1.md §3.1, AR-10). It is
// deliberately distinct from INVALID_SPEC.
const CodeInvalidConfig = "INVALID_CONFIG"

// ErrInvalidConfig is the sentinel wrapped by every configuration error.
// Callers can use errors.Is to classify a failure without depending on the
// concrete error type.
var ErrInvalidConfig = errors.New("invalid configuration")

// Error is a configuration error that identifies the offending field without
// echoing its value. Configuration values are never included in the message
// because a file (or environment variable) may contain credentials in unknown
// or malformed fields; only a safe filesystem cause may be appended.
type Error struct {
	// Field is the configuration field name, for example "request_timeout".
	Field string
	// Reason describes the violated rule without echoing the input value.
	Reason string

	cause error
}

// Error implements the error interface. The authoritative code is included
// so a composition root that simply prints err also emits INVALID_CONFIG.
// A safe underlying cause (currently only a filesystem read error) is
// appended for diagnosability; configuration values and decoder messages are
// never attached as causes.
func (e *Error) Error() string {
	if e == nil {
		return CodeInvalidConfig + ": invalid configuration"
	}
	var message string
	if e.Field == "" {
		message = fmt.Sprintf("%s: invalid configuration: %s", CodeInvalidConfig, e.Reason)
	} else {
		message = fmt.Sprintf("%s: invalid configuration: field %q: %s", CodeInvalidConfig, e.Field, e.Reason)
	}
	if e.cause != nil {
		message = fmt.Sprintf("%s: %v", message, e.cause)
	}
	return message
}

// Unwrap exposes both the INVALID_CONFIG sentinel and the underlying cause,
// so errors.Is(err, ErrInvalidConfig), errors.Is(err, fs.ErrNotExist) and
// errors.As(err, **Error) all work.
func (e *Error) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.cause != nil {
		return []error{ErrInvalidConfig, e.cause}
	}
	return []error{ErrInvalidConfig}
}

// Code returns the authoritative error code for configuration failures.
func (e *Error) Code() string {
	return CodeInvalidConfig
}

// IsInvalidConfig reports whether err is a configuration error.
func IsInvalidConfig(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrInvalidConfig) {
		return true
	}
	var configErr *Error
	return errors.As(err, &configErr)
}

// ExitCode maps an error to the process exit code used by the future
// composition root (T-IMPL-13). nil means success; any non-nil error is a
// startup failure and therefore exits with 1.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	return 1
}

func newFieldError(field, reason string) *Error {
	return &Error{Field: field, Reason: reason}
}

func newFieldErrorWithCause(field, reason string, cause error) *Error {
	return &Error{Field: field, Reason: reason, cause: cause}
}
