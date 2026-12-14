package redact_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/api2mcp/gateway/internal/platform/redact"
)

const (
	sentinelBearer     = "Bearer SECRET_TOKEN_0101"
	sentinelKey        = "SECRET_KEY_0101"
	sentinelQuery      = "api_key=SECRET_QUERY_0107"
	sentinelAuthHeader = "Authorization: Bearer abc.def.ghi"
	sentinelCookie     = "Cookie: session=SECRET_COOKIE_0101"
)

func TestIsSensitiveField(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
	}{
		{"authorization", true},
		{"Authorization", true},
		{"AUTHORIZATION", true},
		{"cookie", true},
		{"Cookie", true},
		{"set-cookie", true},
		{"Set_Cookie", true},
		{"api-key", true},
		{"API_KEY", true},
		{"x-api-key", true},
		{"X-Api-Key", true},
		{"token", true},
		{"Token", true},
		{"password", true},
		{"secret", true},
		{"credential", true},
		{"access_token", true},
		{"client-secret", true},
		{"db_password", true},
		{"clientCredential", true},
		{"  authorization  ", true},
		{"", false},
		{"tool", false},
		{"correlation_id", false},
		{"upstream_status", false},
		{"error_category", false},
		{"X-Trace-Tag", false},
		{"id", false},
		{"monkey", false},
		{"secretary", false},
		{"tokenizer", false},
		{"api_version", false},
		{"non_loopback_warning", false},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := redact.IsSensitiveField(tt.name); got != tt.want {
				t.Fatalf("IsSensitiveField(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

func TestValueRedactsSensitiveNames(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"authorization", "Cookie", "set-cookie", "x-api-key", "api_key", "token", "password", "secret", "credential"} {
		got := redact.Value(name, "plain-value")
		if got != redact.Placeholder {
			t.Fatalf("Value(%q, ...) = %q, want %q", name, got, redact.Placeholder)
		}
	}
}

func TestValueKeepsNonSensitiveValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"tool", "getPetById", "getPetById"},
		{"path", "/pets/1", "/pets/1"},
		{"status", "502", "502"},
		{"note", "", ""},
	}
	for _, tt := range tests {
		got := redact.Value(tt.name, tt.value)
		if got != tt.want {
			t.Fatalf("Value(%q, %q) = %q, want %q", tt.name, tt.value, got, tt.want)
		}
	}
}

func TestValueRedactsCredentialShapedValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value string
		want  string
	}{
		{sentinelBearer, "Bearer " + redact.Placeholder},
		{sentinelKey, redact.Placeholder},
		{sentinelQuery, "api_key=" + redact.Placeholder},
		{sentinelAuthHeader, "Authorization: " + redact.Placeholder},
		{sentinelCookie, "Cookie: " + redact.Placeholder},
	}
	for _, tt := range tests {
		got := redact.Value("note", tt.value)
		if got != tt.want {
			t.Fatalf("Value(note, %q) = %q, want %q", tt.value, got, tt.want)
		}
		assertNoPlaintext(t, got, tt.value)
	}
}

func TestErrorRedactsSentinelsAndKeepsLocation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in       string
		contains []string
		absent   []string
	}{
		{
			in:       "upstream call failed: " + sentinelBearer,
			contains: []string{"upstream call failed", "Bearer " + redact.Placeholder},
			absent:   []string{"SECRET_TOKEN_0101"},
		},
		{
			in:       "decoding failed near " + sentinelKey,
			contains: []string{"decoding failed near", redact.Placeholder},
			absent:   []string{"SECRET_KEY_0101"},
		},
		{
			in:       "query rejected: " + sentinelQuery + "&page=2",
			contains: []string{"query rejected", "api_key=" + redact.Placeholder, "page=2"},
			absent:   []string{"SECRET_QUERY_0107"},
		},
		{
			in:       sentinelAuthHeader,
			contains: []string{"Authorization:", redact.Placeholder},
			absent:   []string{"abc.def.ghi", "Bearer abc"},
		},
		{
			in:       sentinelCookie,
			contains: []string{"Cookie:", redact.Placeholder},
			absent:   []string{"SECRET_COOKIE_0101", "session="},
		},
		{
			in:       "tool=getPetById path=/pets/1 status=502",
			contains: []string{"tool=getPetById", "path=/pets/1", "status=502"},
		},
		{
			in:       "validation failed for getPetById at /pets/1: field petId is required",
			contains: []string{"validation failed", "getPetById", "/pets/1", "petId"},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			got := redact.Error(tt.in)
			for _, want := range tt.contains {
				if !strings.Contains(got, want) {
					t.Fatalf("Error(%q) = %q, want it to contain %q", tt.in, got, want)
				}
			}
			for _, blocked := range tt.absent {
				if strings.Contains(got, blocked) {
					t.Fatalf("Error(%q) = %q, must not contain %q", tt.in, got, blocked)
				}
			}
		})
	}
}

func TestErrorIsIdempotent(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"",
		"plain error",
		sentinelBearer,
		sentinelKey,
		sentinelQuery,
		sentinelAuthHeader,
		sentinelCookie,
		sentinelAuthHeader + " | " + sentinelQuery,
		"status=502 tool=getPetById " + sentinelCookie,
		"already " + redact.Placeholder,
	}
	for _, input := range inputs {
		once := redact.Error(input)
		twice := redact.Error(once)
		if once != twice {
			t.Fatalf("Error not idempotent for %q: once=%q twice=%q", input, once, twice)
		}
	}
}

func TestErrorHandlesEmptyAndUnusualInputWithoutPanic(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"",
		" ",
		"\n",
		"Authorization:",
		"Authorization: ",
		"token=",
		"api_key=&page=2",
		"SECRET_",
		strings.Repeat("Bearer SECRET_TOKEN_0101 ", 100),
	}
	for _, input := range inputs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("Error(%q) panicked: %v", input, r)
				}
			}()
			_ = redact.Error(input)
		}()
	}
}

func TestRedactionIsConcurrencySafe(t *testing.T) {
	t.Parallel()

	const goroutines = 32
	const iterations = 50

	var wg sync.WaitGroup
	failures := make(chan string, goroutines*iterations*4)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				value := fmt.Sprintf("%s %s %s", sentinelBearer, sentinelQuery, sentinelCookie)
				got := redact.Value(fmt.Sprintf("note_%d", worker), value)
				for _, sentinel := range []string{"SECRET_TOKEN_0101", "SECRET_QUERY_0107", "SECRET_COOKIE_0101"} {
					if strings.Contains(got, sentinel) {
						failures <- fmt.Sprintf("worker %d iteration %d leaked %s: %q", worker, j, sentinel, got)
					}
				}
				gotError := redact.Error(sentinelAuthHeader)
				if strings.Contains(gotError, "abc.def.ghi") {
					failures <- fmt.Sprintf("worker %d iteration %d leaked bearer token: %q", worker, j, gotError)
				}
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

// assertNoPlaintext fails when any whitespace-delimited secret fragment of in
// survives redaction. It is intentionally aggressive: the sentinel values in
// this package are unique strings that must never appear in output.
func assertNoPlaintext(t *testing.T, got, in string) {
	t.Helper()
	for _, token := range strings.Fields(in) {
		if token == "Bearer" || token == "Authorization:" || token == "Cookie:" {
			continue
		}
		if strings.Contains(got, token) {
			t.Fatalf("redacted output %q still contains %q from input %q", got, token, in)
		}
	}
}
