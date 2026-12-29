package redact_test

import (
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/platform/redact"
)

func TestContainmentDetectsCredentialShapes(t *testing.T) {
	c := redact.Containment{}
	sensitive := []string{
		"SENTINEL_V03_APIKEY_PLAIN_001",
		"SENTINEL_V03_CRED_DISABLED_VALUE",
		"Bearer abc.def.ghi",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJhIn0.c2lnbmF0dXJl",
		"X-CSRF-Token: abc123",
		"authorization: Bearer x",
		"api_key=supersecret",
		"SECRET_TOKEN_0101",
	}
	for _, v := range sensitive {
		if !c.ContainsSensitive(v) {
			t.Errorf("ContainsSensitive(%q) = false, want true", v)
		}
	}
	benign := []string{
		"",
		"tool-1",
		"BAD_CREDENTIAL",
		"policy.decision.deny",
		"line 3 column 7",
	}
	for _, v := range benign {
		if c.ContainsSensitive(v) {
			t.Errorf("ContainsSensitive(%q) = true, want false", v)
		}
	}
}

func TestScrubV03IsIdempotent(t *testing.T) {
	in := "token SENTINEL_V03_X and Bearer abc.def"
	once := redact.ScrubV03(in)
	twice := redact.ScrubV03(once)
	if once != twice {
		t.Fatalf("ScrubV03 not idempotent: %q -> %q", once, twice)
	}
	if strings.Contains(once, "SENTINEL_V03_X") {
		t.Fatalf("generic sentinel not redacted: %q", once)
	}
	if !strings.Contains(once, "[REDACTED]") {
		t.Fatalf("expected placeholder: %q", once)
	}
}
