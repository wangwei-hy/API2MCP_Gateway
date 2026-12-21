package mapping

import (
	"context"
	"errors"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type recordingOpSink struct {
	events []domain.OperationEvent
	err    error
}

func (r *recordingOpSink) EmitOperation(_ context.Context, e domain.OperationEvent) error {
	r.events = append(r.events, e)
	return r.err
}

func newMappingHarnessWithOpLog(sink ports.OperationEventSink) *harness {
	backend := &fakeBackend{committed: newFakeStore()}
	uow := &fakeUoW{backend: backend}
	opts := []Option{}
	if sink != nil {
		opts = append(opts, WithOperationLog(sink))
	}
	return &harness{backend: backend, uow: uow, uc: NewUseCase(uow, opts...)}
}

func TestSaveOutputSensitiveExposureRequiresConfirmationAndLogs(t *testing.T) {
	ctx := context.Background()

	t.Run("without_confirmation_sensitive_stays_hidden_and_is_not_logged", func(t *testing.T) {
		sink := &recordingOpSink{}
		h := newMappingHarnessWithOpLog(sink)
		h.seedDraft(baseDraft("d1"))
		ms := []domain.OutputMapping{
			{FieldPath: "id", NewName: "id"},
			{FieldPath: "password", NewName: "password", Hidden: false},
		}
		if err := h.uc.SaveOutput(ctx, "d1", ms); err != nil {
			t.Fatalf("SaveOutput() error = %v", err)
		}
		stored := h.backend.committed.outputs["d1"]
		if len(stored) != 2 || !stored[1].Hidden || !stored[1].Sensitive {
			t.Fatalf("sensitive mapping not forced hidden: %+v", stored)
		}
		if len(sink.events) != 0 {
			t.Fatalf("unexpected operation events: %+v", sink.events)
		}
	})

	t.Run("explicit_confirmation_exposes_and_logs_each_field", func(t *testing.T) {
		sink := &recordingOpSink{}
		h := newMappingHarnessWithOpLog(sink)
		h.seedDraft(baseDraft("d1"))
		ms := []domain.OutputMapping{
			{FieldPath: "id", NewName: "id"},
			{FieldPath: "data.password", NewName: "password", Hidden: false},
			{FieldPath: "headers.Authorization", NewName: "auth", Hidden: false},
		}
		if err := h.uc.SaveOutputConfirmed(ctx, "d1", ms, true); err != nil {
			t.Fatalf("SaveOutputConfirmed() error = %v", err)
		}
		stored := h.backend.committed.outputs["d1"]
		if len(stored) != 3 || stored[1].Hidden || !stored[1].Sensitive || stored[2].Hidden || !stored[2].Sensitive {
			t.Fatalf("confirmed sensitive mappings not exposed: %+v", stored)
		}
		if len(sink.events) != 2 {
			t.Fatalf("exposure emitted %d events, want 2: %+v", len(sink.events), sink.events)
		}
		wantFields := map[string]bool{"data.password": false, "headers.Authorization": false}
		for _, ev := range sink.events {
			if ev.Operation != domain.OperationSensitiveFieldExposed ||
				ev.ResourceKind != "tool_draft" || ev.ResourceID != "d1" || !ev.Confirmed {
				t.Fatalf("exposure event = %+v", ev)
			}
			if _, ok := wantFields[ev.Field]; !ok {
				t.Fatalf("unexpected exposed field %q", ev.Field)
			}
			wantFields[ev.Field] = true
		}
		for field, seen := range wantFields {
			if !seen {
				t.Fatalf("missing exposure event for field %q", field)
			}
		}
	})

	t.Run("confirmed_sensitive_still_hidden_emits_nothing", func(t *testing.T) {
		sink := &recordingOpSink{}
		h := newMappingHarnessWithOpLog(sink)
		h.seedDraft(baseDraft("d1"))
		ms := []domain.OutputMapping{
			{FieldPath: "password", NewName: "password", Hidden: true},
		}
		if err := h.uc.SaveOutputConfirmed(ctx, "d1", ms, true); err != nil {
			t.Fatalf("SaveOutputConfirmed() error = %v", err)
		}
		stored := h.backend.committed.outputs["d1"]
		if len(stored) != 1 || !stored[0].Hidden || !stored[0].Sensitive {
			t.Fatalf("confirmed-hidden mapping = %+v", stored)
		}
		if len(sink.events) != 0 {
			t.Fatalf("hidden sensitive field emitted events: %+v", sink.events)
		}
	})

	t.Run("SaveOutputConfirmed_false_behaves_like_default_hidden", func(t *testing.T) {
		sink := &recordingOpSink{}
		h := newMappingHarnessWithOpLog(sink)
		h.seedDraft(baseDraft("d1"))
		ms := []domain.OutputMapping{
			{FieldPath: "password", NewName: "password", Hidden: false},
		}
		if err := h.uc.SaveOutputConfirmed(ctx, "d1", ms, false); err != nil {
			t.Fatalf("SaveOutputConfirmed(false) error = %v", err)
		}
		stored := h.backend.committed.outputs["d1"]
		if len(stored) != 1 || !stored[0].Hidden {
			t.Fatalf("unconfirmed sensitive mapping not hidden: %+v", stored)
		}
		if len(sink.events) != 0 {
			t.Fatalf("unconfirmed sensitive field emitted events: %+v", sink.events)
		}
	})

	t.Run("log_failure_never_fails_save", func(t *testing.T) {
		sink := &recordingOpSink{err: errors.New("sink down")}
		h := newMappingHarnessWithOpLog(sink)
		h.seedDraft(baseDraft("d1"))
		ms := []domain.OutputMapping{{FieldPath: "password", NewName: "password", Hidden: false}}
		if err := h.uc.SaveOutputConfirmed(ctx, "d1", ms, true); err != nil {
			t.Fatalf("SaveOutputConfirmed() must succeed despite log failure, got %v", err)
		}
		if len(sink.events) != 1 {
			t.Fatalf("exposure event not attempted: %+v", sink.events)
		}
	})
}

func TestSaveOutputConfirmedRollbackDoesNotLog(t *testing.T) {
	sink := &recordingOpSink{}
	h := newMappingHarnessWithOpLog(sink)
	h.seedDraft(baseDraft("d1"))
	h.backend.outputReplaceErr = errors.New("write failed")
	ms := []domain.OutputMapping{{FieldPath: "password", NewName: "password", Hidden: false}}
	if err := h.uc.SaveOutputConfirmed(context.Background(), "d1", ms, true); err == nil {
		t.Fatalf("SaveOutputConfirmed() error = nil, want repository failure")
	}
	if len(sink.events) != 0 {
		t.Fatalf("failed transaction emitted exposure events: %+v", sink.events)
	}
}
