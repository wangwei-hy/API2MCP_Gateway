// v0.2 multi-Server tools/call entry point. It keeps the v0.1 single-catalog
// UseCase untouched and adds a repository-backed path where tools are
// discovered from published snapshots and filtered by domain.Visible.
package toolcall

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/api2mcp/gateway/internal/application/mapping"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ServerCallInput is the v0.2 tools/call input scoped to one MCP Server.
type ServerCallInput struct {
	ServerID string
	Name     string
	Args     map[string]any
	Test     bool
}

// DraftCallInput is the test-workbench-only entry for a Draft that has not
// been published yet (REQ-0207, CR-V02-0005). It never reaches tools/list.
type DraftCallInput struct {
	DraftID string
	Args    map[string]any
}

// correlationIDContextKey is the private typed key used by WithCorrelationID
// so a pre-bound correlation ID never collides with other context values.
type correlationIDContextKey struct{}

// WithCorrelationID binds correlationID to ctx for the next
// ServerUseCase.Call invocation. The test workbench uses it so the
// TestRunResult correlation_id and every execution event of that invocation
// share one ID (T-ARCH-V2-SEQ). An empty ID leaves ctx unchanged and a nil
// context becomes context.Background.
func WithCorrelationID(ctx context.Context, correlationID string) context.Context {
	if correlationID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, correlationIDContextKey{}, correlationID)
}

func correlationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(correlationIDContextKey{}).(string)
	return id
}

// NewCorrelationID returns a fresh non-empty correlation ID using the same
// supplier and fallback policy as Call. The test workbench calls it before
// Call and binds the result with WithCorrelationID so its reported
// correlation_id matches every event emitted for that test call.
func (u *ServerUseCase) NewCorrelationID() string {
	if u == nil || u.base == nil {
		return ""
	}
	return u.base.newCorrelationID()
}

// ServerUseCase implements tools/list and tools/call for path-routed MCP
// Servers. It reads current drafts for visibility and immutable published
// snapshots for content; the two are never mixed (A2-ARCH-01).
type ServerUseCase struct {
	repos    ports.Repositories
	executor ports.ToolExecutor
	base     *UseCase
	// credentials optionally resolves the active Service credential for
	// runtime injection (T-V03-11). Nil keeps v0.2 behavior.
	credentials CredentialResolver
	// v03Runtime carries the shared v0.3 evaluation chain (T-V03-17). Nil
	// keeps the v0.2 behavior for legacy assembly.
	v03Runtime *V03Runtime
}

// NewServerUseCase builds the v0.2 runtime use case. The sink and correlation
// supplier are shared with the v0.1 event helpers so CR-0004/CR-0005 event
// semantics stay identical on both paths.
func NewServerUseCase(
	repos ports.Repositories,
	executor ports.ToolExecutor,
	sink ports.ExecutionEventSink,
	correlation ports.CorrelationSupplier,
) (*ServerUseCase, error) {
	if executor == nil || correlation == nil || repos.Servers == nil ||
		repos.Tools == nil || repos.Operations == nil ||
		repos.Specs == nil || repos.Services == nil {
		return nil, internalError("multi-server runtime dependencies are incomplete")
	}
	return &ServerUseCase{
		repos:    repos,
		executor: executor,
		base: &UseCase{
			executor:    executor,
			sink:        sink,
			correlation: correlation,
		},
	}, nil
}

// ReportUnknownTool emits the single validation event required by CR-0005
// when the transport rejects a name before Call runs.
func (u *ServerUseCase) ReportUnknownTool(ctx context.Context, name string) {
	if u == nil || u.base == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID: u.base.newCorrelationID(),
		Phase:         domain.PhaseValidation,
		Tool:          name,
		StartedAt:     time.Now(),
		DurationMS:    0,
		ResultStatus:  domain.ResultFailure,
		ErrorCategory: domain.CategoryValidation,
	})
}

// ListTools returns the tools visible on serverID, sorted by name. A disabled
// Server exposes no tools. Association rows are retained when a Tool is
// disabled; visibility is decided only by the current ToolDraft.Status.
func (u *ServerUseCase) ListTools(ctx context.Context, serverID string) ([]domain.ToolView, error) {
	if u == nil || u.base == nil {
		return nil, internalError("multi-server use case is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	server, err := u.resolveServer(ctx, serverID)
	if err != nil {
		return nil, err
	}
	return u.listToolsForServer(ctx, server)
}

func (u *ServerUseCase) resolveServer(ctx context.Context, serverID string) (*domain.McpServer, error) {
	server, err := u.repos.Servers.Get(ctx, serverID)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "mcp server not found")
	}
	if !server.Enabled {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeServerDisabled, "mcp server is disabled")
	}
	return server, nil
}

func (u *ServerUseCase) listToolsForServer(ctx context.Context, server *domain.McpServer) ([]domain.ToolView, error) {
	assocs, err := u.repos.Servers.Associations(ctx, server.ID)
	if err != nil {
		return nil, err
	}
	views := make([]domain.ToolView, 0, len(assocs))
	for _, assoc := range assocs {
		draft, err := u.repos.Tools.GetDraft(ctx, assoc.ToolID)
		if err != nil {
			return nil, err
		}
		service, err := u.sourceService(ctx, draft)
		if err != nil {
			return nil, err
		}
		if !domain.Visible(*draft, *server, true, *service) {
			continue
		}
		published, err := u.repos.Tools.LatestPublished(ctx, draft.ID)
		if err != nil {
			return nil, err
		}
		if published == nil {
			continue
		}
		snapshot := published.Snapshot
		schema, err := cloneSchema(snapshot.InputSchema)
		if err != nil {
			return nil, err
		}
		views = append(views, domain.ToolView{
			Name:         snapshot.Name,
			Description:  snapshot.Description,
			InputSchema:  schema,
			Bindings:     append([]domain.PropertyBinding(nil), snapshot.Bindings...),
			OperationKey: snapshot.SourceOperationID,
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	return views, nil
}

// Call resolves the named tool on serverID, validates arguments against the
// published snapshot, executes the upstream request through the same
// ports.ToolExecutor, applies the published output mappings and emits
// mcp/upstream/output/result phase events (CR-V02-0009). An invisible or
// unknown tool produces a validation failure with zero upstream calls.
//
// Every event emitted for this invocation carries ServerID/ServerName from the
// routed Server and the entrance Test flag (CR-V02-0004, V2R-15); event count
// and correlation-ID semantics remain the CR-0004 contract.
func (u *ServerUseCase) Call(ctx context.Context, in ServerCallInput) (CallResult, error) {
	if u == nil || u.base == nil {
		return CallResult{}, internalError("multi-server use case is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CallResult{}, err
	}

	// The correlation ID is generated once per invocation unless a caller
	// (the test workbench) already bound one with WithCorrelationID. Every
	// branch below reuses this single ID (T-ARCH-V2-SEQ, CR-0004).
	correlationID := correlationIDFromContext(ctx)
	if correlationID == "" {
		correlationID = u.base.newCorrelationID()
	}

	server, err := u.resolveServer(ctx, in.ServerID)
	if err != nil {
		return CallResult{}, err
	}
	meta := serverEventMeta{ServerID: server.ID, ServerName: server.Name, Test: in.Test}
	views, err := u.listToolsForServer(ctx, server)
	if err != nil {
		return CallResult{}, err
	}
	var tool *domain.ToolView
	for i := range views {
		if views[i].Name == in.Name {
			tool = &views[i]
			break
		}
	}
	if tool == nil {
		u.base.emit(ctx, domain.ExecutionEvent{
			CorrelationID: correlationID,
			Phase:         domain.PhaseValidation,
			Tool:          in.Name,
			StartedAt:     time.Now(),
			DurationMS:    0,
			ResultStatus:  domain.ResultFailure,
			ErrorCategory: domain.CategoryValidation,
			ServerID:      meta.ServerID,
			ServerName:    meta.ServerName,
			Test:          meta.Test,
		})
		return CallResult{}, domain.NewError(domain.CategoryValidation, domain.CodeUnknownTool, "tool not found")
	}

	draft, err := u.draftByName(ctx, in.ServerID, in.Name)
	if err != nil {
		return CallResult{}, err
	}
	published, err := u.repos.Tools.LatestPublished(ctx, draft.ID)
	if err != nil {
		return CallResult{}, err
	}
	op, err := u.repos.Operations.Get(ctx, published.Snapshot.SourceOperationID)
	if err != nil {
		return CallResult{}, err
	}
	spec, err := u.repos.Specs.Get(ctx, published.Snapshot.SourceSpecVersionID)
	if err != nil {
		return CallResult{}, err
	}
	service, err := u.repos.Services.Get(ctx, spec.ServiceID)
	if err != nil {
		return CallResult{}, err
	}

	if validation := validateArguments(tool.InputSchema, in.Args); validation != nil {
		u.emitValidationFailure(ctx, correlationID, in.Name, time.Now(), meta)
		return CallResult{}, validation
	}
	cred, err := u.injectedCredential(ctx, service, correlationID)
	if err != nil {
		return CallResult{}, err
	}
	request, err := buildExecutionRequest(*tool, *op, in.Args, service.BaseURL)
	if err != nil {
		return CallResult{}, err
	}
	request.Credential = cred

	started := time.Now()
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID: correlationID,
		Phase:         domain.PhaseMCP,
		Tool:          in.Name,
		StartedAt:     started,
		DurationMS:    elapsedMS(started),
		ResultStatus:  domain.ResultSuccess,
		ServerID:      meta.ServerID,
		ServerName:    meta.ServerName,
		Test:          meta.Test,
	})
	execStarted := time.Now()
	result, err := u.executor.Execute(ctx, request)
	upstreamDuration := elapsedMS(execStarted)
	if err != nil {
		u.emitExecutionFailure(ctx, correlationID, in.Name, started, err, meta)
		var gatewayErr *domain.GatewayError
		if errors.As(err, &gatewayErr) {
			return CallResult{}, err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return CallResult{}, err
		}
		// Fixed message: err.Error() may contain internal details or
		// sensitive data and is never surfaced to clients (v0.1 parity).
		return CallResult{}, internalError("upstream execution failed")
	}
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseUpstream,
		Tool:           in.Name,
		StartedAt:      started,
		DurationMS:     upstreamDuration,
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: result.StatusCode,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
	mappedBody, mapErr := u.applyOutputPhase(ctx, correlationID, in.Name, started, result.StatusCode, result.Body, published.Snapshot.OutputMappings, meta)
	if mapErr != nil {
		u.emitResultFailure(ctx, correlationID, in.Name, started, domain.CategoryInternal, result.StatusCode, meta)
		return CallResult{}, sanitizedOutputError(mapErr)
	}
	content, err := encodeCallResultBody(result, mappedBody)
	if err != nil {
		u.emitResultFailure(ctx, correlationID, in.Name, started, domain.CategoryInternal, result.StatusCode, meta)
		return CallResult{}, err
	}
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseResult,
		Tool:           in.Name,
		StartedAt:      started,
		DurationMS:     elapsedMS(started),
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: result.StatusCode,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
	return CallResult{Content: content}, nil
}

// CallDraft executes a Draft through the same mapping/execution/event chain
// for the test workbench. It intentionally bypasses tools/list visibility so
// a Tool can be tested before publication (REQ-0207). Upstream Method and
// BaseURL still come from the draft's source Operation and Service; no
// client-supplied destination, Schema validation, cancellation or retry
// semantics are relaxed.
func (u *ServerUseCase) CallDraft(ctx context.Context, in DraftCallInput) (CallResult, error) {
	if u == nil || u.base == nil {
		return CallResult{}, internalError("multi-server use case is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CallResult{}, err
	}
	correlationID := correlationIDFromContext(ctx)
	if correlationID == "" {
		correlationID = u.base.newCorrelationID()
	}

	draft, err := u.repos.Tools.GetDraft(ctx, in.DraftID)
	if err != nil {
		return CallResult{}, err
	}
	if draft == nil {
		return CallResult{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "tool draft not found")
	}
	server, err := u.repos.Servers.Get(ctx, draft.TargetServerID)
	if err != nil {
		return CallResult{}, err
	}
	if server == nil {
		return CallResult{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "mcp server not found")
	}
	meta := serverEventMeta{ServerID: server.ID, ServerName: server.Name, Test: true}

	schema, err := cloneSchema(draft.InputSchema)
	if err != nil {
		return CallResult{}, err
	}
	mappings, err := u.repos.ParameterMappings.List(ctx, draft.ID)
	if err != nil {
		return CallResult{}, err
	}
	var outputMappings []domain.OutputMapping
	if u.repos.OutputMappings != nil {
		outputMappings, err = u.repos.OutputMappings.List(ctx, draft.ID)
		if err != nil {
			return CallResult{}, err
		}
	}
	bindings := make([]domain.PropertyBinding, 0, len(mappings))
	for _, m := range mappings {
		name := m.Name
		if m.RenamedTo != "" {
			name = m.RenamedTo
		}
		binding := domain.PropertyBinding{Name: name, In: domain.ParameterIn(m.Location), Required: m.Required}
		if m.Location == domain.LocationBody {
			binding.BodyPointer = m.TargetField
		}
		bindings = append(bindings, binding)
	}
	tool := domain.ToolView{
		Name:         draft.Name,
		Description:  draft.Description,
		InputSchema:  schema,
		Bindings:     bindings,
		OperationKey: draft.SourceOperationID,
	}
	if validation := validateArguments(tool.InputSchema, in.Args); validation != nil {
		u.emitValidationFailure(ctx, correlationID, draft.Name, time.Now(), meta)
		return CallResult{}, validation
	}
	op, err := u.repos.Operations.Get(ctx, draft.SourceOperationID)
	if err != nil {
		return CallResult{}, err
	}
	spec, err := u.repos.Specs.Get(ctx, draft.SourceSpecVersionID)
	if err != nil {
		return CallResult{}, err
	}
	service, err := u.repos.Services.Get(ctx, spec.ServiceID)
	if err != nil {
		return CallResult{}, err
	}
	// The test workbench uses the same Service credential and injection path as
	// production (DD-v0.3.md §3.5), so a missing credential fails identically.
	cred, err := u.injectedCredential(ctx, service, correlationID)
	if err != nil {
		return CallResult{}, err
	}
	request, err := buildExecutionRequest(tool, *op, in.Args, service.BaseURL)
	if err != nil {
		return CallResult{}, err
	}
	request.Credential = cred

	started := time.Now()
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID: correlationID,
		Phase:         domain.PhaseMCP,
		Tool:          draft.Name,
		StartedAt:     started,
		DurationMS:    elapsedMS(started),
		ResultStatus:  domain.ResultSuccess,
		ServerID:      meta.ServerID,
		ServerName:    meta.ServerName,
		Test:          meta.Test,
	})
	execStarted := time.Now()
	result, err := u.executor.Execute(ctx, request)
	upstreamDuration := elapsedMS(execStarted)
	if err != nil {
		u.emitExecutionFailure(ctx, correlationID, draft.Name, started, err, meta)
		var gatewayErr *domain.GatewayError
		if errors.As(err, &gatewayErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return CallResult{}, err
		}
		return CallResult{}, internalError("upstream execution failed")
	}
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseUpstream,
		Tool:           draft.Name,
		StartedAt:      started,
		DurationMS:     upstreamDuration,
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: result.StatusCode,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
	mappedBody, mapErr := u.applyOutputPhase(ctx, correlationID, draft.Name, started, result.StatusCode, result.Body, outputMappings, meta)
	if mapErr != nil {
		u.emitResultFailure(ctx, correlationID, draft.Name, started, domain.CategoryInternal, result.StatusCode, meta)
		return CallResult{}, sanitizedOutputError(mapErr)
	}
	content, err := encodeCallResultBody(result, mappedBody)
	if err != nil {
		u.emitResultFailure(ctx, correlationID, draft.Name, started, domain.CategoryInternal, result.StatusCode, meta)
		return CallResult{}, err
	}
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseResult,
		Tool:           draft.Name,
		StartedAt:      started,
		DurationMS:     elapsedMS(started),
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: result.StatusCode,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
	return CallResult{Content: content}, nil
}

type serverEventMeta struct {
	ServerID   string
	ServerName string
	Test       bool
}

func (u *ServerUseCase) emitValidationFailure(ctx context.Context, correlationID, tool string, started time.Time, meta serverEventMeta) {
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID: correlationID,
		Phase:         domain.PhaseValidation,
		Tool:          tool,
		StartedAt:     started,
		DurationMS:    elapsedMS(started),
		ResultStatus:  domain.ResultFailure,
		ErrorCategory: domain.CategoryValidation,
		ServerID:      meta.ServerID,
		ServerName:    meta.ServerName,
		Test:          meta.Test,
	})
}

// applyOutputPhase runs the runtime output mapping stage between the upstream
// and result events (CR-V02-0009, log-fields-v0.2 §2) and emits the output
// phase event. A successful mapping reports its own phase duration; failures
// are reported through the same failure event shape with Internal category.
func (u *ServerUseCase) applyOutputPhase(ctx context.Context, correlationID, tool string, started time.Time, upstreamStatus int, body any, mappings []domain.OutputMapping, meta serverEventMeta) (any, error) {
	phaseStarted := time.Now()
	mapped, err := mapping.ApplyOutput(body, mappings)
	durationMS := elapsedMS(phaseStarted)
	if err != nil {
		u.emitOutputFailure(ctx, correlationID, tool, started, upstreamStatus, durationMS, meta)
		return nil, err
	}
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseOutput,
		Tool:           tool,
		StartedAt:      started,
		DurationMS:     durationMS,
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: upstreamStatus,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
	return mapped, nil
}

// sanitizedOutputError guarantees mapping failures never surface payload or
// internal details: only the fixed Internal/INTERNAL error is returned.
func sanitizedOutputError(err error) error {
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil &&
		gatewayErr.Category == domain.CategoryInternal && gatewayErr.Code == domain.CodeInternal {
		return gatewayErr
	}
	return internalError("output mapping failed")
}

func (u *ServerUseCase) emitOutputFailure(ctx context.Context, correlationID, tool string, started time.Time, upstreamStatus int, durationMS int64, meta serverEventMeta) {
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseOutput,
		Tool:           tool,
		StartedAt:      started,
		DurationMS:     nonNegativeMS(durationMS),
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  domain.CategoryInternal,
		UpstreamStatus: upstreamStatus,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
}

func (u *ServerUseCase) emitUpstreamFailure(ctx context.Context, correlationID, tool string, started time.Time, category domain.ErrorCategory, upstreamStatus int, durationMS int64, meta serverEventMeta) {
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseUpstream,
		Tool:           tool,
		StartedAt:      started,
		DurationMS:     nonNegativeMS(durationMS),
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  category,
		UpstreamStatus: upstreamStatus,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
}

func (u *ServerUseCase) emitResultFailure(ctx context.Context, correlationID, tool string, started time.Time, category domain.ErrorCategory, upstreamStatus int, meta serverEventMeta) {
	u.base.emit(ctx, domain.ExecutionEvent{
		CorrelationID:  correlationID,
		Phase:          domain.PhaseResult,
		Tool:           tool,
		StartedAt:      started,
		DurationMS:     elapsedMS(started),
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  category,
		UpstreamStatus: upstreamStatus,
		ServerID:       meta.ServerID,
		ServerName:     meta.ServerName,
		Test:           meta.Test,
	})
}

func (u *ServerUseCase) emitExecutionFailure(ctx context.Context, correlationID, tool string, started time.Time, err error, meta serverEventMeta) {
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) {
		u.emitUpstreamFailure(ctx, correlationID, tool, started, gatewayErr.Category, gatewayErr.UpstreamStatus, elapsedMS(started), meta)
		u.emitResultFailure(ctx, correlationID, tool, started, gatewayErr.Category, gatewayErr.UpstreamStatus, meta)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		u.emitUpstreamFailure(ctx, correlationID, tool, started, domain.CategoryUpstream, 0, elapsedMS(started), meta)
		u.emitResultFailure(ctx, correlationID, tool, started, domain.CategoryUpstream, 0, meta)
		return
	}
	u.emitUpstreamFailure(ctx, correlationID, tool, started, domain.CategoryInternal, 0, elapsedMS(started), meta)
	u.emitResultFailure(ctx, correlationID, tool, started, domain.CategoryInternal, 0, meta)
}

func (u *ServerUseCase) draftByName(ctx context.Context, serverID, name string) (*domain.ToolDraft, error) {
	assocs, err := u.repos.Servers.Associations(ctx, serverID)
	if err != nil {
		return nil, err
	}
	for _, assoc := range assocs {
		draft, err := u.repos.Tools.GetDraft(ctx, assoc.ToolID)
		if err != nil {
			return nil, err
		}
		if draft.Name == name {
			return draft, nil
		}
	}
	return nil, domain.NewError(domain.CategoryValidation, domain.CodeUnknownTool, "tool not found")
}

func (u *ServerUseCase) sourceService(ctx context.Context, draft *domain.ToolDraft) (*domain.ApiService, error) {
	spec, err := u.repos.Specs.Get(ctx, draft.SourceSpecVersionID)
	if err != nil {
		return nil, err
	}
	return u.repos.Services.Get(ctx, spec.ServiceID)
}

// cloneSchema returns an independently owned copy of an immutable published
// input schema so callers cannot mutate the snapshot through a ToolView.
func cloneSchema(schema domain.JSONSchemaObject) (domain.JSONSchemaObject, error) {
	if schema == nil {
		return nil, nil
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return nil, internalError("cannot encode tool input schema")
	}
	var out domain.JSONSchemaObject
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, internalError("cannot decode tool input schema")
	}
	return out, nil
}
