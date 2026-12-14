package config

import (
	"errors"
	"strings"
	"testing"
)

func TestErrorCodeAndExitCode(t *testing.T) {
	cfg := validConfig()
	cfg.RequestTimeout = 0
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error")
	}

	var configErr *Error
	if !errors.As(err, &configErr) {
		t.Fatalf("errors.As(*Error) = false for %T", err)
	}
	if got := configErr.Code(); got != "INVALID_CONFIG" {
		t.Fatalf("Code() = %q, want INVALID_CONFIG", got)
	}
	if got := CodeInvalidConfig; got != "INVALID_CONFIG" {
		t.Fatalf("CodeInvalidConfig = %q", got)
	}
	if got := ExitCode(err); got != 1 {
		t.Fatalf("ExitCode(err) = %d, want 1", got)
	}
	if got := ExitCode(nil); got != 0 {
		t.Fatalf("ExitCode(nil) = %d, want 0", got)
	}
	if !IsInvalidConfig(err) {
		t.Fatal("IsInvalidConfig(err) = false")
	}
	if IsInvalidConfig(nil) {
		t.Fatal("IsInvalidConfig(nil) = true")
	}
}

func TestErrorTextIdentifiesFieldWithoutValue(t *testing.T) {
	cfg := validConfig()
	cfg.RedirectPolicy = "SECRET_VALUE_0101"
	err := cfg.Validate()
	requireConfigError(t, err, fieldRedirectPolicy)
	if strings.Contains(err.Error(), "SECRET_VALUE_0101") {
		t.Fatalf("error text leaked the invalid value: %v", err)
	}
	if strings.Contains(err.Error(), "INVALID_SPEC") {
		t.Fatalf("error text must not mention INVALID_SPEC: %v", err)
	}
}

func TestErrorUnwrapKeepsSentinelAndCause(t *testing.T) {
	cfg := validConfig()
	cfg.ListenAddress = "not-an-address"
	err := cfg.Validate()
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("errors.Is(ErrInvalidConfig) = false: %v", err)
	}

	wrapped := errors.New("outer")
	configErr := &Error{Field: fieldConfigFile, Reason: "test", cause: wrapped}
	if !errors.Is(configErr, wrapped) {
		t.Fatal("errors.Is(err, cause) = false")
	}
	if configErr.Error() == "" {
		t.Fatal("Error() returned empty string")
	}
	var nilErr *Error
	if got := nilErr.Error(); got != "INVALID_CONFIG: invalid configuration" {
		t.Fatalf("nil Error() = %q", got)
	}
}
