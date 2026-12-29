// V03Runtime wires the v0.3 runtime evaluation chain (T-V03-17): visibility,
// policy steps ①-④, rate limit step ⑤ and audit, shared by the MCP transport
// surface and the test workbench.

package toolcall

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/ratelimit"
	"github.com/api2mcp/gateway/internal/domain"
)

// RuntimePolicy evaluates policy steps ①-④ for one subject/tool pair.
type RuntimePolicy interface {
	Evaluate(ctx context.Context, in policy.EvalInput) (domain.DecisionRecord, *domain.ToolPolicy, error)
	// DraftPolicyView returns the testbench policy view, failing closed on
	// unclassified, missing or invalid policies.
	DraftPolicyView(ctx context.Context, toolID string) (*domain.ToolPolicy, error)
}

// RuntimeRateLimiter performs the step ⑤ fixed-window decision.
type RuntimeRateLimiter interface {
	Allow(ctx context.Context, in ratelimit.Input) (ratelimit.Decision, error)
}

// V03Runtime composes the shared evaluation chain. A nil member is a
// composition-root error surfaced as fail-closed denial.
type V03Runtime struct {
	Policy    RuntimePolicy
	RateLimit RuntimeRateLimiter
}

// visibleEntry is one candidate tool for step 0 with its service state.
type visibleEntry struct {
	draft       *domain.ToolDraft
	view        domain.ToolView
	service     *domain.ApiService
	destructive bool
	associated  bool
}

// v03Step0Result reports the outcome of visibility evaluation.
type v03Step0Result struct {
	// visible is the ordered visible tool set (sorted by name).
	visible []visibleEntry
	// associatedAll counts entries in AssociatedSet.
	associatedAll int
	// allAssociatedServiceDisabled is true when every tool in AssociatedSet
	// belongs to a disabled Service.
	allAssociatedServiceDisabled bool
}

// v03VisibleSet evaluates the frozen step 0 rule (mcp-error-v0.3.md §3.2):
// ① SERVER_DISABLED is resolved by the caller before entering; ② the visible
// set is { t in AssociatedSet | t.Status==Published && Service(t).Status==Active }.
// Callers get per-tool entries including disabled/unpublished ones so
// tools/call can emit byte-identical UNKNOWN_TOOL without policy audits.
func (u *ServerUseCase) v03VisibleSet(ctx context.Context, server *domain.McpServer) (v03Step0Result, error) {
	assocs, err := u.repos.Servers.Associations(ctx, server.ID)
	if err != nil {
		return v03Step0Result{}, err
	}
	out := v03Step0Result{}
	allDisabled := len(assocs) > 0
	for _, assoc := range assocs {
		draft, err := u.repos.Tools.GetDraft(ctx, assoc.ToolID)
		if err != nil {
			return v03Step0Result{}, err
		}
		service, err := u.sourceService(ctx, draft)
		if err != nil {
			return v03Step0Result{}, err
		}
		out.associatedAll++
		if service.Status != domain.ServiceStatusActive {
			continue
		}
		allDisabled = false
		if draft.Status != domain.ToolStatusPublished {
			continue
		}
		published, err := u.repos.Tools.LatestPublished(ctx, draft.ID)
		if err != nil {
			return v03Step0Result{}, err
		}
		if published == nil {
			continue
		}
		schema, err := cloneSchema(published.Snapshot.InputSchema)
		if err != nil {
			return v03Step0Result{}, err
		}
		out.visible = append(out.visible, visibleEntry{
			draft: draft,
			view: domain.ToolView{
				Name:         published.Snapshot.Name,
				Description:  published.Snapshot.Description,
				InputSchema:  schema,
				Bindings:     append([]domain.PropertyBinding(nil), published.Snapshot.Bindings...),
				OperationKey: published.Snapshot.SourceOperationID,
			},
			service:    service,
			associated: true,
		})
	}
	out.allAssociatedServiceDisabled = allDisabled
	sort.Slice(out.visible, func(i, j int) bool { return out.visible[i].view.Name < out.visible[j].view.Name })
	return out, nil
}

// v03EvaluateTool runs the shared chain for one tool call decision. The
// returned error is the authoritative GatewayError for the transport.
func (u *ServerUseCase) v03EvaluateTool(ctx context.Context, rt *V03Runtime, toolID, clientID string, roles []string, test bool) (*domain.ToolPolicy, domain.DecisionRecord, error) {
	record, pol, err := rt.Policy.Evaluate(ctx, policy.EvalInput{
		SubjectType: domain.SubjectClient,
		SubjectID:   clientID,
		ClientID:    clientID,
		ClientRoles: roles,
		Action:      "tool.call",
		ToolID:      toolID,
		Test:        test,
	})
	if err != nil {
		// Infrastructure failure: fail closed with a generic error.
		return nil, record, domain.NewError(domain.CategoryInternal, domain.CodeInternal, "policy evaluation failed")
	}
	if record.Decision == domain.DecisionDeny {
		return pol, record, domain.NewError(domain.CategoryValidation, domain.CodeUnknownTool, "tool not found")
	}
	return pol, record, nil
}

// v03RateLimit performs step ⑤. A rejection maps to RATE_LIMIT_EXCEEDED with
// the Retry-After seconds carried separately for the transport header.
func (u *ServerUseCase) v03RateLimit(ctx context.Context, rt *V03Runtime, pol *domain.ToolPolicy, subjectKey, toolID string, actorType domain.AuditActorType, actorID string, test bool, sourceIP, correlationID string, confirmationRequired bool) error {
	decision, err := rt.RateLimit.Allow(ctx, ratelimit.Input{
		SubjectKey:           subjectKey,
		ToolID:               toolID,
		Policy:               pol,
		ActorType:            actorType,
		ActorID:              actorID,
		Test:                 test,
		SourceIP:             sourceIP,
		CorrelationID:        correlationID,
		ConfirmationRequired: confirmationRequired,
	})
	if err != nil {
		return domain.NewError(domain.CategoryInternal, domain.CodeInternal, "rate limit evaluation failed")
	}
	if !decision.Allowed {
		return domain.NewError(domain.CategoryPolicy, domain.CodeRateLimitExceeded, "rate limit exceeded; retry later")
	}
	return nil
}

// ListToolsForClient implements the v0.3 MCP transport contract. The returned
// flags carry the tools/list degeneration (SERVICE_DISABLED) and the
// per-tool destructiveHint annotation set.
func (u *ServerUseCase) ListToolsForClient(ctx context.Context, serverID, method, clientID string, roles []string) ([]domain.ToolView, map[string]bool, bool, int, error) {
	if u == nil || u.base == nil {
		return nil, nil, false, 0, internalError("multi-server use case is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, false, 0, err
	}
	rt := u.v03Runtime
	if rt == nil {
		return nil, nil, false, 0, internalError("v0.3 runtime is not wired")
	}
	server, err := u.resolveServer(ctx, serverID)
	if err != nil {
		return nil, nil, false, 0, err
	}
	step0, err := u.v03VisibleSet(ctx, server)
	if err != nil {
		return nil, nil, false, 0, err
	}
	if step0.allAssociatedServiceDisabled && len(step0.visible) == 0 {
		return nil, nil, true, 0, nil
	}
	hints := make(map[string]bool, len(step0.visible))
	views := make([]domain.ToolView, 0, len(step0.visible))
	for _, entry := range step0.visible {
		pol, _, evalErr := u.v03EvaluateTool(ctx, rt, entry.draft.ID, clientID, roles, false)
		if evalErr != nil {
			if domain.HasCode(evalErr, domain.CodeRateLimitExceeded) {
				// Rate limit on tools/list: consistent 429, no tool named.
				return nil, nil, false, retryAfterOf(rt, entry.draft.ID, clientID, roles), evalErr
			}
			// Policy denial: the tool disappears from the list (UNKNOWN_TOOL
			// equivalence); continue without it.
			continue
		}
		if err := u.v03RateLimit(ctx, rt, pol, clientID, entry.draft.ID,
			domain.AuditActorClient, clientID, false, "", "", pol.ConfirmationRequired); err != nil {
			if domain.HasCode(err, domain.CodeRateLimitExceeded) {
				return nil, nil, false, retryAfterOf(rt, entry.draft.ID, clientID, roles), err
			}
			continue
		}
		views = append(views, entry.view)
		hints[entry.view.Name] = policy.DestructiveHint(pol)
	}
	return views, hints, false, 0, nil
}

// retryAfterOf queries the limiter decision for a rejected subject/tool. The
// counter has already recorded the rejection; the returned seconds come from
// the last Allow decision via the runtime limiter, so we call Allow again on
// the same key to read the Retry-After without advancing past the limit.
//
// shortcut: reads Retry-After through a second Allow call which keeps the
// count unchanged (decide-then-advance rejects without advancing); upgrade to
// a dedicated Peek API if the counter grows one.
func retryAfterOf(rt *V03Runtime, toolID, clientID string, roles []string) int {
	if rt == nil || rt.RateLimit == nil {
		return 60
	}
	decision, err := rt.RateLimit.Allow(context.Background(), ratelimit.Input{
		SubjectKey: clientID,
		ToolID:     toolID,
	})
	if err != nil {
		return 60
	}
	secs := int(decision.RetryAfter / time.Second)
	if secs < 1 {
		secs = 1
	}
	return secs
}

// CallForClient executes one tools/call with the full v0.3 chain: step 0
// visibility (UNKNOWN_TOOL on any failure, zero policy audit), policy ①-④
// (deny -> UNKNOWN_TOOL), rate limit ⑤ (429), then the shared execution path.
func (u *ServerUseCase) CallForClient(ctx context.Context, in ServerCallInput, clientID string, roles []string) (CallResult, int, error) {
	if u == nil || u.base == nil {
		return CallResult{}, 0, internalError("multi-server use case is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CallResult{}, 0, err
	}
	rt := u.v03Runtime
	if rt == nil {
		return CallResult{}, 0, internalError("v0.3 runtime is not wired")
	}
	server, err := u.resolveServer(ctx, in.ServerID)
	if err != nil {
		return CallResult{}, 0, err
	}
	step0, err := u.v03VisibleSet(ctx, server)
	if err != nil {
		return CallResult{}, 0, err
	}
	var entry *visibleEntry
	for i := range step0.visible {
		if step0.visible[i].view.Name == in.Name {
			entry = &step0.visible[i]
			break
		}
	}
	if entry == nil {
		// Not visible: byte-identical UNKNOWN_TOOL, zero policy audit, zero
		// upstream. The validation failure event keeps the v0.2 contract.
		correlationID := correlationIDFromContext(ctx)
		if correlationID == "" {
			correlationID = u.base.newCorrelationID()
		}
		u.base.emit(ctx, domain.ExecutionEvent{
			CorrelationID: correlationID,
			Phase:         domain.PhaseValidation,
			Tool:          in.Name,
			StartedAt:     time.Now(),
			DurationMS:    0,
			ResultStatus:  domain.ResultFailure,
			ErrorCategory: domain.CategoryValidation,
			ServerID:      server.ID,
			ServerName:    server.Name,
			Test:          in.Test,
		})
		return CallResult{}, 0, domain.NewError(domain.CategoryValidation, domain.CodeUnknownTool, "tool not found")
	}
	pol, _, evalErr := u.v03EvaluateTool(ctx, rt, entry.draft.ID, clientID, roles, in.Test)
	if evalErr != nil {
		if domain.HasCode(evalErr, domain.CodeRateLimitExceeded) {
			return CallResult{}, retryAfterOf(rt, entry.draft.ID, clientID, roles), evalErr
		}
		return CallResult{}, 0, evalErr
	}
	if err := u.v03RateLimit(ctx, rt, pol, clientID, entry.draft.ID,
		domain.AuditActorClient, clientID, in.Test, "", correlationIDFromContext(ctx), pol.ConfirmationRequired); err != nil {
		if domain.HasCode(err, domain.CodeRateLimitExceeded) {
			return CallResult{}, retryAfterOf(rt, entry.draft.ID, clientID, roles), err
		}
		return CallResult{}, 0, err
	}
	// Delegate to the existing call path with the resolved published view.
	return u.callPublished(ctx, in, entry, pol)
}

// callPublished reuses the shared v0.2 execution path with the step-0 view.
func (u *ServerUseCase) callPublished(ctx context.Context, in ServerCallInput, entry *visibleEntry, pol *domain.ToolPolicy) (CallResult, int, error) {
	_ = pol
	result, err := u.callVisibleTool(ctx, in, entry.view, entry.service)
	if err != nil {
		return CallResult{}, 0, err
	}
	return result, 0, nil
}

// callVisibleTool executes the shared chain for an already-visible tool view.
func (u *ServerUseCase) callVisibleTool(ctx context.Context, in ServerCallInput, tool domain.ToolView, service *domain.ApiService) (CallResult, error) {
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
	server, err := u.repos.Servers.Get(ctx, in.ServerID)
	if err != nil {
		return CallResult{}, err
	}
	if server == nil {
		return CallResult{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "mcp server not found")
	}
	meta := serverEventMeta{ServerID: server.ID, ServerName: server.Name, Test: in.Test}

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
	if validation := validateArguments(tool.InputSchema, in.Args); validation != nil {
		u.emitValidationFailure(ctx, correlationID, in.Name, time.Now(), meta)
		return CallResult{}, validation
	}
	cred, err := u.injectedCredential(ctx, service, correlationID)
	if err != nil {
		return CallResult{}, err
	}
	request, err := buildExecutionRequest(tool, *op, in.Args, service.BaseURL)
	if err != nil {
		u.emitValidationFailure(ctx, correlationID, in.Name, time.Now(), meta)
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

// SetV03Runtime installs the shared evaluation runtime. A nil runtime keeps
// the v0.2 behavior for legacy assembly.
func (u *ServerUseCase) SetV03Runtime(rt *V03Runtime) {
	if u == nil {
		return
	}
	u.v03Runtime = rt
}

var _ = ports.RateLimitCounter(nil)
