// 实现 ports.OperationEventSink：把 v0.2 管理操作事件（log-fields-v0.2.md §5、
// DD-v0.2.md §9、CR-V02-0011）写成一行结构化 JSON 日志。
// ts/level 由本适配器生成；所有字符串值经统一脱敏，Base URL 先剥离 userinfo、
// query 与 fragment 再脱敏；写失败只降级返回，不影响管理操作结果。
package logging

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

var _ ports.OperationEventSink = (*Sink)(nil)

// EmitOperation writes one management operation log line.
//
// Records are internal logs (v0.2), not the v0.3 audit table: there is no
// subject/user field. Required fields are operation, resource_kind and
// resource_id; a sensitive-field exposure event additionally requires the field
// name and always writes the confirmed mark. A malformed event is rejected
// before any bytes are written so a partial record never reaches the log.
// Base URLs are reduced to scheme://host/path without userinfo, query or
// fragment and then passed through redact.Value like every other string.
func (s *Sink) EmitOperation(ctx context.Context, e domain.OperationEvent) error {
	_ = ctx

	if s == nil || s.writer == nil || s.clock == nil {
		return internalError("logging sink: not initialized")
	}
	if e.Operation == "" || e.ResourceKind == "" || e.ResourceID == "" {
		return internalError("logging sink: operation event missing required fields")
	}
	if e.Operation == domain.OperationSensitiveFieldExposed && strings.TrimSpace(e.Field) == "" {
		return internalError("logging sink: sensitive exposure event missing field")
	}

	level := "info"
	if e.Operation == domain.OperationSensitiveFieldExposed || e.Operation == domain.OperationDeleteRejected {
		level = "warn"
	}
	fields := map[string]any{
		"ts":            redact.Value("ts", s.clock.Now().UTC().Format(time.RFC3339Nano)),
		"level":         level,
		"operation":     redact.Value("operation", string(e.Operation)),
		"resource_kind": redact.Value("resource_kind", e.ResourceKind),
		"resource_id":   redact.Value("resource_id", e.ResourceID),
	}
	if e.ResourceName != "" {
		fields["resource_name"] = redact.Value("resource_name", e.ResourceName)
	}
	if e.Field != "" {
		fields["field"] = redact.Value("field", e.Field)
	}
	if e.FromBaseURL != "" {
		fields["from_base_url"] = redactedBaseURL(e.FromBaseURL)
	}
	if e.ToBaseURL != "" {
		fields["to_base_url"] = redactedBaseURL(e.ToBaseURL)
	}
	if e.StatusFrom != "" {
		fields["status_from"] = redact.Value("status_from", e.StatusFrom)
	}
	if e.StatusTo != "" {
		fields["status_to"] = redact.Value("status_to", e.StatusTo)
	}
	if e.Operation == domain.OperationSensitiveFieldExposed {
		fields["confirmed"] = e.Confirmed
	} else if e.Confirmed {
		fields["confirmed"] = true
	}
	if len(e.References) > 0 {
		refs := make([]string, 0, len(e.References))
		for _, ref := range e.References {
			refs = append(refs, redact.Value("reference", ref.Kind+":"+ref.ID))
		}
		fields["references"] = refs
	}

	if err := s.writer.Write(fields); err != nil {
		return internalError("logging sink: write operation event: " + redact.Error(err.Error()))
	}
	return nil
}

// redactedBaseURL strips userinfo, query and fragment from a Base URL before
// redaction so a credential-shaped value can never be written in clear text.
// Values that do not parse as an absolute URL still pass through redact.Value.
func redactedBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return redact.Value("base_url", raw)
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return redact.Value("base_url", parsed.String())
}
