package service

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

func newServiceWithOpLog(t *testing.T, sink ports.OperationEventSink) (*UseCase, *svcRepo, *svcSpecs) {
	t.Helper()
	svcs := &svcRepo{items: map[string]*domain.ApiService{}}
	specs := &svcSpecs{items: map[string][]domain.SpecVersion{}}
	repos := ports.Repositories{
		Services: svcs, Specs: specs, Operations: svcOps{}, Tools: svcTools{},
	}
	opts := []Option{}
	if sink != nil {
		opts = append(opts, WithOperationLog(sink))
	}
	u, err := NewUseCase(repos, svcImporter{}, opts...)
	if err != nil {
		t.Fatalf("NewUseCase() error = %v", err)
	}
	return u, svcs, specs
}

func TestServiceOperationLogsBaseURLStatusAndDeleteRejected(t *testing.T) {
	sink := &recordingOpSink{}
	u, _, specs := newServiceWithOpLog(t, sink)
	ctx := context.Background()

	created, err := u.Create(ctx, ServiceCreateInput{
		Name:    "petstore",
		BaseURL: "http://old.example.com:8080/api",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("create emitted operation events: %+v", sink.events)
	}

	// Name-only update: Base URL unchanged, no base_url event.
	if err := u.Update(ctx, ServiceUpdateInput{
		ID:      created.ID,
		Name:    "petstore-renamed",
		BaseURL: "http://old.example.com:8080/api",
	}); err != nil {
		t.Fatalf("Update() name-only error = %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("name-only update emitted operation events: %+v", sink.events)
	}

	// Base URL change emits before/after values.
	if err := u.Update(ctx, ServiceUpdateInput{
		ID:      created.ID,
		Name:    "petstore-renamed",
		BaseURL: "https://new.example.com/v2",
	}); err != nil {
		t.Fatalf("Update() base url error = %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("base url update emitted %d events, want 1: %+v", len(sink.events), sink.events)
	}
	ev := sink.events[0]
	if ev.Operation != domain.OperationServiceBaseURLChanged ||
		ev.ResourceKind != "api_service" || ev.ResourceID != created.ID ||
		ev.FromBaseURL != "http://old.example.com:8080/api" || ev.ToBaseURL != "https://new.example.com/v2" {
		t.Fatalf("base url event = %+v", ev)
	}

	// Disable/Enable emit status transitions.
	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("Disable() error = %v", err)
	}
	if len(sink.events) != 2 {
		t.Fatalf("disable emitted %d events total, want 2", len(sink.events))
	}
	ev = sink.events[1]
	if ev.Operation != domain.OperationServiceStatusChanged ||
		ev.StatusFrom != string(domain.ServiceStatusActive) || ev.StatusTo != string(domain.ServiceStatusDisabled) {
		t.Fatalf("disable event = %+v", ev)
	}
	if err := u.Enable(ctx, created.ID); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	ev = sink.events[2]
	if ev.Operation != domain.OperationServiceStatusChanged ||
		ev.StatusFrom != string(domain.ServiceStatusDisabled) || ev.StatusTo != string(domain.ServiceStatusActive) {
		t.Fatalf("enable event = %+v", ev)
	}

	// Delete rejected while a SpecVersion references the service.
	specs.items[created.ID] = []domain.SpecVersion{{ID: "spec-1", Version: "v1", ServiceID: created.ID}}
	err = u.Delete(ctx, created.ID)
	var gwErr *domain.GatewayError
	if !errors.As(err, &gwErr) || gwErr.Code != domain.CodeReferenceInUse {
		t.Fatalf("Delete() error = %v, want REFERENCE_IN_USE", err)
	}
	last := sink.events[len(sink.events)-1]
	if last.Operation != domain.OperationDeleteRejected ||
		last.ResourceKind != "api_service" || last.ResourceID != created.ID ||
		len(last.References) != 1 || last.References[0] != (domain.OperationReference{Kind: "spec_version", ID: "spec-1"}) {
		t.Fatalf("delete rejected event = %+v", last)
	}

	// Delete succeeds once the reference is gone and emits no extra event.
	before := len(sink.events)
	specs.items[created.ID] = nil
	if err := u.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if len(sink.events) != before {
		t.Fatalf("successful delete emitted events: %+v", sink.events[before:])
	}
}

func TestServiceOperationLogFailureNeverFailsOperation(t *testing.T) {
	sink := &recordingOpSink{err: errors.New("sink down")}
	u, _, _ := newServiceWithOpLog(t, sink)
	ctx := context.Background()

	created, err := u.Create(ctx, ServiceCreateInput{Name: "svc", BaseURL: "http://a.example.com"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := u.Update(ctx, ServiceUpdateInput{ID: created.ID, Name: "svc2", BaseURL: "http://b.example.com"}); err != nil {
		t.Fatalf("Update() must succeed despite log failure, got %v", err)
	}
	if err := u.Disable(ctx, created.ID); err != nil {
		t.Fatalf("Disable() must succeed despite log failure, got %v", err)
	}
}

func TestServiceWithoutOpLogSinkStillWorks(t *testing.T) {
	u, _, _ := newServiceWithOpLog(t, nil)
	ctx := context.Background()
	if _, err := u.Create(ctx, ServiceCreateInput{Name: "svc", BaseURL: "http://a.example.com"}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
}
