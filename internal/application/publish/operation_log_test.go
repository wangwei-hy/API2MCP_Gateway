package publish

import (
	"context"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

type recordingOpSink struct {
	events []domain.OperationEvent
}

func (r *recordingOpSink) EmitOperation(_ context.Context, e domain.OperationEvent) error {
	r.events = append(r.events, e)
	return nil
}

func TestDisableEmitsToolStatusOperationLog(t *testing.T) {
	h := newHarness()
	sink := &recordingOpSink{}
	h.uc = NewUseCase(h.uow, WithOperationLog(sink))
	h.seedFixture()
	draft := baseDraft("d1")
	draft.Status = domain.ToolStatusPublished
	h.seedDraft(draft)
	h.seedPublished("d1", []domain.PublishedToolVersion{
		{ID: "pub-1", ToolID: "d1", Version: 1, Snapshot: domain.ToolSnapshot{Name: "getPet"}},
	})

	if err := h.uc.Disable(context.Background(), "d1"); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("Disable emitted %d events, want 1: %+v", len(sink.events), sink.events)
	}
	ev := sink.events[0]
	if ev.Operation != domain.OperationToolStatusChanged ||
		ev.ResourceKind != "tool" || ev.ResourceID != "d1" ||
		ev.StatusFrom != string(domain.ToolStatusPublished) ||
		ev.StatusTo != string(domain.ToolStatusDisabled) {
		t.Fatalf("tool disable event = %+v", ev)
	}

	// A failed transition must not emit an event.
	h2 := newHarness()
	sink2 := &recordingOpSink{}
	h2.uc = NewUseCase(h2.uow, WithOperationLog(sink2))
	h2.seedFixture()
	disabled := baseDraft("d2")
	disabled.Status = domain.ToolStatusDisabled
	h2.seedDraft(disabled)
	if err := h2.uc.Disable(context.Background(), "d2"); err == nil {
		t.Fatalf("Disable() on Disabled draft error = nil, want PUBLISH_CONFLICT")
	}
	if len(sink2.events) != 0 {
		t.Fatalf("failed Disable emitted events: %+v", sink2.events)
	}
}
