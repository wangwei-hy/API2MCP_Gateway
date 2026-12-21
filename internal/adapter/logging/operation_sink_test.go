package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
	platformlog "github.com/api2mcp/gateway/internal/platform/logging"
)

func TestEmitOperationBaseURLChangeRedactsBeforeAfter(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.OperationEvent{
		Operation:    domain.OperationServiceBaseURLChanged,
		ResourceKind: "api_service",
		ResourceID:   "svc-1",
		ResourceName: "petstore",
		FromBaseURL:  "http://user:SECRET_PASS_0111@old.example.com:8080/api?api_key=SECRET_QUERY_0111#frag",
		ToBaseURL:    "https://new.example.com/v2",
	}
	if err := sink.EmitOperation(context.Background(), event); err != nil {
		t.Fatalf("EmitOperation returned unexpected error: %v", err)
	}

	line := singleLine(t, buffer.String())
	record := decodeRecord(t, line)
	assertExactKeys(t, record,
		"ts", "level", "operation", "resource_kind", "resource_id",
		"resource_name", "from_base_url", "to_base_url",
	)
	if got := record["ts"]; got != "2026-12-03T10:02:03.123456789Z" {
		t.Fatalf("ts = %v, want clock timestamp", got)
	}
	if got := record["level"]; got != "info" {
		t.Fatalf("level = %v, want info", got)
	}
	if got := record["operation"]; got != string(domain.OperationServiceBaseURLChanged) {
		t.Fatalf("operation = %v, want %q", got, domain.OperationServiceBaseURLChanged)
	}
	if got := record["resource_kind"]; got != "api_service" {
		t.Fatalf("resource_kind = %v, want api_service", got)
	}
	if got := record["resource_id"]; got != "svc-1" {
		t.Fatalf("resource_id = %v, want svc-1", got)
	}
	if got := record["to_base_url"]; got != "https://new.example.com/v2" {
		t.Fatalf("to_base_url = %v, want https://new.example.com/v2", got)
	}
	from, _ := record["from_base_url"].(string)
	if strings.Contains(from, "SECRET_PASS_0111") || strings.Contains(from, "SECRET_QUERY_0111") ||
		strings.Contains(from, "user:") || strings.Contains(from, "#frag") {
		t.Fatalf("from_base_url leaked userinfo/query/fragment: %q", from)
	}
	parsed, err := url.Parse(from)
	if err != nil || parsed.Host != "old.example.com:8080" || parsed.Path != "/api" {
		t.Fatalf("from_base_url = %q, want scheme://host:port/api", from)
	}
	if strings.Contains(line, "SECRET_PASS_0111") || strings.Contains(line, "SECRET_QUERY_0111") {
		t.Fatalf("line leaked sensitive base url content: %q", line)
	}
}

func TestEmitOperationStatusChange(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		ev   domain.OperationEvent
		want string
	}{
		{
			name: "service_disable",
			ev: domain.OperationEvent{
				Operation:    domain.OperationServiceStatusChanged,
				ResourceKind: "api_service",
				ResourceID:   "svc-1",
				StatusFrom:   "Active",
				StatusTo:     "Disabled",
			},
			want: "info",
		},
		{
			name: "server_disable",
			ev: domain.OperationEvent{
				Operation:    domain.OperationServerStatusChanged,
				ResourceKind: "mcp_server",
				ResourceID:   "srv-1",
				StatusFrom:   "enabled",
				StatusTo:     "disabled",
			},
			want: "info",
		},
		{
			name: "tool_disable",
			ev: domain.OperationEvent{
				Operation:    domain.OperationToolStatusChanged,
				ResourceKind: "tool",
				ResourceID:   "tool-1",
				StatusFrom:   "Published",
				StatusTo:     "Disabled",
			},
			want: "info",
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
			if err := sink.EmitOperation(context.Background(), tc.ev); err != nil {
				t.Fatalf("EmitOperation error: %v", err)
			}
			record := decodeRecord(t, singleLine(t, buffer.String()))
			assertExactKeys(t, record, "ts", "level", "operation", "resource_kind", "resource_id", "status_from", "status_to")
			if record["level"] != tc.want {
				t.Fatalf("level = %v, want %s", record["level"], tc.want)
			}
			if record["status_from"] != tc.ev.StatusFrom || record["status_to"] != tc.ev.StatusTo {
				t.Fatalf("status = %v -> %v, want %s -> %s", record["status_from"], record["status_to"], tc.ev.StatusFrom, tc.ev.StatusTo)
			}
			if _, hasSubject := record["subject"]; hasSubject {
				t.Fatalf("v0.2 operation log must not carry a subject field: %v", record)
			}
		})
	}
}

func TestEmitOperationSensitiveFieldExposed(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.OperationEvent{
		Operation:    domain.OperationSensitiveFieldExposed,
		ResourceKind: "tool_draft",
		ResourceID:   "tool-1",
		Field:        "data.password",
		Confirmed:    true,
	}
	if err := sink.EmitOperation(context.Background(), event); err != nil {
		t.Fatalf("EmitOperation error: %v", err)
	}
	record := decodeRecord(t, singleLine(t, buffer.String()))
	assertExactKeys(t, record,
		"ts", "level", "operation", "resource_kind", "resource_id", "field", "confirmed",
	)
	if record["level"] != "warn" {
		t.Fatalf("level = %v, want warn", record["level"])
	}
	if record["field"] != "data.password" {
		t.Fatalf("field = %v, want data.password", record["field"])
	}
	if record["confirmed"] != true {
		t.Fatalf("confirmed = %v, want true", record["confirmed"])
	}
}

func TestEmitOperationDeleteRejected(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.OperationEvent{
		Operation:    domain.OperationDeleteRejected,
		ResourceKind: "api_service",
		ResourceID:   "svc-1",
		References: []domain.OperationReference{
			{Kind: "spec_version", ID: "spec-1"},
		},
	}
	if err := sink.EmitOperation(context.Background(), event); err != nil {
		t.Fatalf("EmitOperation error: %v", err)
	}
	record := decodeRecord(t, singleLine(t, buffer.String()))
	assertExactKeys(t, record,
		"ts", "level", "operation", "resource_kind", "resource_id", "references",
	)
	if record["level"] != "warn" {
		t.Fatalf("level = %v, want warn", record["level"])
	}
	refs, ok := record["references"].([]any)
	if !ok || len(refs) != 1 || refs[0] != "spec_version:spec-1" {
		t.Fatalf("references = %v, want [spec_version:spec-1]", record["references"])
	}
}

func TestEmitOperationRedactsCredentialShapedValues(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.OperationEvent{
		Operation:    domain.OperationServerStatusChanged,
		ResourceKind: "mcp_server",
		ResourceID:   "srv-1",
		ResourceName: "Bearer SECRET_NAME_0111",
		StatusFrom:   "enabled",
		StatusTo:     "disabled",
	}
	if err := sink.EmitOperation(context.Background(), event); err != nil {
		t.Fatalf("EmitOperation error: %v", err)
	}
	line := singleLine(t, buffer.String())
	if strings.Contains(line, "SECRET_NAME_0111") {
		t.Fatalf("operation log leaked credential-shaped value: %s", line)
	}
}

func TestEmitOperationRejectsMalformedEventsWithoutWriting(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		ev   domain.OperationEvent
	}{
		{"missing_operation", domain.OperationEvent{ResourceKind: "api_service", ResourceID: "svc-1"}},
		{"missing_resource_kind", domain.OperationEvent{Operation: domain.OperationServiceStatusChanged, ResourceID: "svc-1"}},
		{"missing_resource_id", domain.OperationEvent{Operation: domain.OperationServiceStatusChanged, ResourceKind: "api_service"}},
		{"missing_sensitive_field", domain.OperationEvent{Operation: domain.OperationSensitiveFieldExposed, ResourceKind: "tool_draft", ResourceID: "tool-1"}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
			err := sink.EmitOperation(context.Background(), tc.ev)
			if err == nil {
				t.Fatalf("EmitOperation() error = nil, want Internal error")
			}
			var gwErr *domain.GatewayError
			if !errors.As(err, &gwErr) || gwErr.Category != domain.CategoryInternal {
				t.Fatalf("error = %v, want Internal gateway error", err)
			}
			if buffer.Len() != 0 {
				t.Fatalf("rejected event wrote bytes: %q", buffer.String())
			}
		})
	}
}

func TestEmitOperationDegradesOnWriterFailure(t *testing.T) {
	t.Parallel()

	var failing failingWriter
	sink, err := NewSink(platformlog.NewJSONWriter(&failing), fixedClock(testClockTS), platformlog.LevelInfo)
	if err != nil {
		t.Fatalf("NewSink error: %v", err)
	}
	err = sink.EmitOperation(context.Background(), domain.OperationEvent{
		Operation:    domain.OperationServiceStatusChanged,
		ResourceKind: "api_service",
		ResourceID:   "svc-1",
	})
	if err == nil {
		t.Fatalf("EmitOperation() error = nil, want degraded write error")
	}
	var gwErr *domain.GatewayError
	if !errors.As(err, &gwErr) || gwErr.Category != domain.CategoryInternal {
		t.Fatalf("error = %v, want Internal gateway error", err)
	}
}

func TestEmitOperationNilSinkIsInternalError(t *testing.T) {
	t.Parallel()

	var sink *Sink
	if err := sink.EmitOperation(context.Background(), domain.OperationEvent{
		Operation:    domain.OperationServiceStatusChanged,
		ResourceKind: "api_service",
		ResourceID:   "svc-1",
	}); err == nil {
		t.Fatalf("nil sink EmitOperation() error = nil, want Internal error")
	}
}

func TestEmitOperationNonURLBaseURLFallsBackToRedaction(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	err := sink.EmitOperation(context.Background(), domain.OperationEvent{
		Operation:    domain.OperationServiceBaseURLChanged,
		ResourceKind: "api_service",
		ResourceID:   "svc-1",
		FromBaseURL:  "not-a-url SECRET_KEY_0111",
		ToBaseURL:    "http://ok.example.com",
	})
	if err != nil {
		t.Fatalf("EmitOperation error: %v", err)
	}
	line := singleLine(t, buffer.String())
	if strings.Contains(line, "SECRET_KEY_0111") {
		t.Fatalf("non-URL base url leaked credential-shaped value: %s", line)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed SECRET_WRITE_0111")
}

// Ensure the operation record stays valid JSON with expected field types.
func TestEmitOperationJSONShape(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	sink, err := NewSink(platformlog.NewJSONWriter(&buffer), fixedClock(testClockTS), platformlog.LevelDebug)
	if err != nil {
		t.Fatalf("NewSink error: %v", err)
	}
	if err := sink.EmitOperation(context.Background(), domain.OperationEvent{
		Operation:    domain.OperationDeleteRejected,
		ResourceKind: "mcp_server",
		ResourceID:   "srv-1",
		References:   []domain.OperationReference{{Kind: "tool_association", ID: "tool-1"}},
	}); err != nil {
		t.Fatalf("EmitOperation error: %v", err)
	}
	if !json.Valid(buffer.Bytes()) {
		t.Fatalf("operation log line is not valid JSON: %q", buffer.String())
	}
}
