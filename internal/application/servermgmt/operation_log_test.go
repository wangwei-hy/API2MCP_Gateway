package servermgmt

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

func newServerWithOpLog(t *testing.T, sink ports.OperationEventSink) (*UseCase, *smServers) {
	t.Helper()
	servers := &smServers{items: map[string]*domain.McpServer{}, assocs: map[string][]domain.ServerToolAssociation{}}
	tools := &smTools{drafts: map[string]*domain.ToolDraft{
		"t-pub": {ID: "t-pub", Name: "getPet", Status: domain.ToolStatusPublished},
	}}
	opts := []Option{}
	if sink != nil {
		opts = append(opts, WithOperationLog(sink))
	}
	u, err := NewUseCase(ports.Repositories{Servers: servers, Tools: tools}, opts...)
	if err != nil {
		t.Fatalf("NewUseCase() error = %v", err)
	}
	return u, servers
}

func TestServerOperationLogsStatusChangeAndDeleteRejected(t *testing.T) {
	sink := &recordingOpSink{}
	u, servers := newServerWithOpLog(t, sink)
	ctx := context.Background()

	created, err := u.Create(ctx, ServerCreateInput{Name: "sales", Endpoint: "/mcp/sales"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("create emitted operation events: %+v", sink.events)
	}

	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("disable emitted %d events, want 1", len(sink.events))
	}
	ev := sink.events[0]
	if ev.Operation != domain.OperationServerStatusChanged ||
		ev.ResourceKind != "mcp_server" || ev.ResourceID != created.ID ||
		ev.StatusFrom != "enabled" || ev.StatusTo != "disabled" {
		t.Fatalf("disable event = %+v", ev)
	}
	// Disabling an already disabled server is a no-op and emits nothing.
	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("second Disable() error = %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("no-op disable emitted events: %+v", sink.events)
	}
	if err := u.Enable(ctx, created.ID); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	ev = sink.events[1]
	if ev.StatusFrom != "disabled" || ev.StatusTo != "enabled" {
		t.Fatalf("enable event = %+v", ev)
	}

	// Delete rejected while Tool associations exist.
	servers.assocs[created.ID] = []domain.ServerToolAssociation{{ID: "a1", ServerID: created.ID, ToolID: "t-pub"}}
	err = u.Delete(ctx, created.ID)
	var gwErr *domain.GatewayError
	if !errors.As(err, &gwErr) || gwErr.Code != domain.CodeReferenceInUse {
		t.Fatalf("Delete() error = %v, want REFERENCE_IN_USE", err)
	}
	last := sink.events[len(sink.events)-1]
	if last.Operation != domain.OperationDeleteRejected ||
		last.ResourceKind != "mcp_server" || last.ResourceID != created.ID ||
		len(last.References) != 1 || last.References[0] != (domain.OperationReference{Kind: "tool_association", ID: "t-pub"}) {
		t.Fatalf("delete rejected event = %+v", last)
	}
}

func TestServerOperationLogFailureNeverFailsOperation(t *testing.T) {
	sink := &recordingOpSink{err: errors.New("sink down")}
	u, _ := newServerWithOpLog(t, sink)
	ctx := context.Background()
	created, err := u.Create(ctx, ServerCreateInput{Name: "sales", Endpoint: "/mcp/sales"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("Disable() must succeed despite log failure, got %v", err)
	}
}
