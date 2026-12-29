package logging_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/platform/config"
	"github.com/api2mcp/gateway/internal/platform/logging"
)

// TestFixedWarningsIgnoreLogLevel pins FR-0301-13 / FR-0307-10: the fixed
// non-loopback and migration-default warnings are written even when
// log_level=error, because the warning sink is not level-filtered.
func TestFixedWarningsIgnoreLogLevel(t *testing.T) {
	var buf bytes.Buffer
	writer := logging.NewJSONWriter(&buf)
	sink := logging.NewWarningSink(writer)

	cfg := config.Default()
	cfg.ListenAddress = "0.0.0.0:8080"
	cfg.LogLevel = "error"

	wrote, err := sink.EmitNonLoopback(&cfg, time.Unix(1797811200, 0).UTC())
	if err != nil || !wrote {
		t.Fatalf("EmitNonLoopback = (%v,%v)", wrote, err)
	}
	wrote, err = sink.EmitMigrationDefault(2, time.Unix(1797811200, 0).UTC())
	if err != nil || !wrote {
		t.Fatalf("EmitMigrationDefault = (%v,%v)", wrote, err)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrote %d lines, want 2: %q", len(lines), buf.String())
	}
	first := map[string]any{}
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("decode warning line: %v", err)
	}
	if first["warning"] != config.WarningNonLoopbackAuthNoTLS ||
		first["message"] != config.NonLoopbackAuthNoTLSWarningText ||
		first["filterable"] != false {
		t.Fatalf("non-loopback warning record = %v", first)
	}
	second := map[string]any{}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("decode warning line: %v", err)
	}
	if second["warning"] != config.WarningMigrationDefault ||
		second["message"] != config.MigrationDefaultPolicyWarningText {
		t.Fatalf("migration warning record = %v", second)
	}
}

func TestWarningsAreSuppressedForLoopbackAndCleanPolicies(t *testing.T) {
	var buf bytes.Buffer
	sink := logging.NewWarningSink(logging.NewJSONWriter(&buf))
	cfg := config.Default() // loopback default
	if wrote, err := sink.EmitNonLoopback(&cfg, time.Now()); wrote || err != nil {
		t.Fatalf("loopback warning = (%v,%v), want (false,nil)", wrote, err)
	}
	if wrote, err := sink.EmitMigrationDefault(0, time.Now()); wrote || err != nil {
		t.Fatalf("zero migration warning = (%v,%v), want (false,nil)", wrote, err)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected no output, got %q", buf.String())
	}
}

func TestWarningSinkRejectsNilWriter(t *testing.T) {
	var sink *logging.WarningSink
	if err := sink.Emit(logging.EmittedWarning{Identifier: "x", Message: "y"}); err == nil {
		t.Fatal("nil sink must return an error, not panic")
	}
}
