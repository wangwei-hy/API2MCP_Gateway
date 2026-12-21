// Test workbench use case (REQ-0207, module-interfaces-v0.2.md §4,
// DD-v0.2.md §6.4).
//
// Package testworkbench renders the parameter form from a Tool draft's Input
// Schema, validates test arguments before any upstream request, executes the
// test through the shared production toolcall.ServerUseCase path with
// Test=true, and cancels long-running test calls through context without
// retries (T-ARCH-V2-SEQ).
//
// The package depends only on the standard library, internal/domain,
// internal/application/ports and internal/application/toolcall (ADR-0011,
// T-ARCH-V2-DAG).
package testworkbench

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

// ActionTestCall is the reserved authorization action identifier carried to
// AuthorizationPolicy.Check for a test call. v0.2 injects the no-op placeholder
// which never denies; v0.3 policies must cover this action so test calls can
// never become an authorization bypass (FR-0207-7, V2R-15).
const ActionTestCall ports.Action = "tool.test"

// Caller is the shared execution entry point used by the workbench.
// toolcall.ServerUseCase implements it; tests may inject a fake. The extra
// NewCorrelationID method reuses the same supplier and fallback policy as Call
// so the reported correlation ID matches every execution event emitted for the
// test call (FR-0207-5, T-ARCH-V2-SEQ).
type Caller interface {
	Call(ctx context.Context, in toolcall.ServerCallInput) (toolcall.CallResult, error)
	CallDraft(ctx context.Context, in toolcall.DraftCallInput) (toolcall.CallResult, error)
	NewCorrelationID() string
}

type activeRun struct {
	cancel context.CancelFunc
}

// UseCase implements the Tool testing workbench. It shares the production
// execution/mapping chain through Caller; the only difference is Test=true on
// the call input, which propagates to every execution event.
type UseCase struct {
	repos  ports.Repositories
	caller Caller
	authz  ports.AuthorizationPolicy

	mu   sync.Mutex
	runs map[string]*activeRun
}

// NewUseCase wires the test workbench with the repository bundle used to load
// Tool drafts, the shared tool call entry point and the authorization policy
// placeholder. A nil dependency is a composition-root bug reported as
// Internal/INTERNAL.
func NewUseCase(repos ports.Repositories, caller Caller, authz ports.AuthorizationPolicy) (*UseCase, error) {
	if repos.Tools == nil {
		return nil, internalError("test workbench requires a tool repository")
	}
	if caller == nil {
		return nil, internalError("test workbench requires a tool call entry point")
	}
	if authz == nil {
		return nil, internalError("test workbench requires an authorization policy")
	}
	return &UseCase{
		repos:  repos,
		caller: caller,
		authz:  authz,
		runs:   make(map[string]*activeRun),
	}, nil
}

// Form builds the parameter input form description from the Tool draft's
// InputSchema (FR-0207-1, T-0207-1). Fields are sorted by name for
// deterministic rendering and carry required, type, default value, enum
// options and description hints. Only drafts in Draft status are accepted and
// no upstream request is ever made.
func (u *UseCase) Form(ctx context.Context, draftID string) (InputFormSchema, error) {
	if u == nil || u.repos.Tools == nil {
		return InputFormSchema{}, internalError("test workbench is not initialized")
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return InputFormSchema{}, err
	}
	draftID = strings.TrimSpace(draftID)
	if draftID == "" {
		return InputFormSchema{}, fieldError(domain.CodeInvalidArguments, "draft_id", "draft id is required")
	}

	draft, err := u.repos.Tools.GetDraft(ctx, draftID)
	if err != nil {
		return InputFormSchema{}, err
	}
	if draft == nil {
		return InputFormSchema{}, notFoundError()
	}
	if draft.Status != domain.ToolStatusDraft {
		return InputFormSchema{}, fieldError(domain.CodeInvalidArguments, "status",
			"test workbench form is only available while the tool draft is in Draft status")
	}

	fields, err := buildFormFields(draft.InputSchema)
	if err != nil {
		return InputFormSchema{}, err
	}
	return InputFormSchema{
		DraftID:     draft.ID,
		ToolName:    draft.Name,
		Description: draft.Description,
		Fields:      fields,
	}, nil
}

// Test validates the test arguments against the draft Input Schema and runs
// the shared production call path with Test=true (REQ-0207, DD §6.4).
//
// Precondition validation failures return a field-level Validation/
// INVALID_ARGUMENTS error with zero upstream calls. Visibility is not
// bypassed: the shared Call path still applies the production visibility
// predicate, so an unpublished or disabled Tool is rejected with zero
// upstream requests. The authorization placeholder is always consulted before
// any repository read or upstream call.
//
// When RunID is non-empty the call is registered with Cancel: its context is a
// child of ctx so Cancel(ctx, runID) propagates cancellation to the executor
// without retries or extra upstream requests (FR-0207-6, AC-0207-4).
func (u *UseCase) Test(ctx context.Context, in TestRunInput) (TestRunResult, error) {
	if u == nil || u.repos.Tools == nil || u.caller == nil || u.authz == nil {
		return TestRunResult{ValidationStatus: ValidationFailed, ErrorCategory: domain.CategoryInternal, Test: true},
			internalError("test workbench is not initialized")
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return TestRunResult{
			ValidationStatus: ValidationFailed,
			ErrorCategory:    categoryOfError(err),
			Test:             true,
		}, err
	}
	if strings.TrimSpace(in.DraftID) == "" {
		return TestRunResult{
				ValidationStatus: ValidationFailed,
				ErrorCategory:    domain.CategoryValidation,
				Test:             true,
			},
			fieldError(domain.CodeInvalidArguments, "draft_id", "draft id is required")
	}

	allowed, authErr := u.authz.Check(ctx, ports.SubjectPlaceholder{}, ActionTestCall)
	if authErr != nil {
		return TestRunResult{
			ValidationStatus: ValidationPassed,
			ErrorCategory:    domain.CategoryInternal,
			Test:             true,
		}, internalError("authorization check failed")
	}
	if !allowed {
		return TestRunResult{
			ValidationStatus: ValidationPassed,
			ErrorCategory:    domain.CategoryInternal,
			Test:             true,
		}, internalError("authorization denied test call")
	}

	draft, err := u.repos.Tools.GetDraft(ctx, in.DraftID)
	if err != nil {
		return TestRunResult{
			ValidationStatus: ValidationFailed,
			ErrorCategory:    categoryOfError(err),
			Test:             true,
		}, err
	}
	if draft == nil {
		return TestRunResult{
			ValidationStatus: ValidationFailed,
			ErrorCategory:    domain.CategoryInternal,
			Test:             true,
		}, notFoundError()
	}

	validationStarted := time.Now()
	if validation := validateTestArguments(draft.InputSchema, in.Args); validation != nil {
		return TestRunResult{
			ValidationStatus: ValidationFailed,
			DurationMS:       elapsedMS(validationStarted),
			ErrorCategory:    domain.CategoryValidation,
			Test:             true,
		}, validation
	}

	correlationID := u.caller.NewCorrelationID()
	if correlationID == "" {
		return TestRunResult{
			ValidationStatus: ValidationFailed,
			ErrorCategory:    domain.CategoryInternal,
			Test:             true,
		}, internalError("correlation id is unavailable")
	}

	callCtx := toolcall.WithCorrelationID(ctx, correlationID)
	if strings.TrimSpace(in.RunID) != "" {
		runCtx, cancel := context.WithCancel(callCtx)
		entry := u.registerRun(strings.TrimSpace(in.RunID), cancel)
		defer func() {
			cancel()
			u.unregisterRun(strings.TrimSpace(in.RunID), entry)
		}()
		callCtx = runCtx
	}

	started := time.Now()
	result, callErr := u.caller.CallDraft(callCtx, toolcall.DraftCallInput{
		DraftID: draft.ID,
		Args:    in.Args,
	})
	durationMS := elapsedMS(started)
	if callErr != nil {
		return TestRunResult{
			ValidationStatus: ValidationPassed,
			UpstreamStatus:   upstreamStatusOf(callErr),
			DurationMS:       durationMS,
			ErrorCategory:    categoryOfError(callErr),
			Test:             true,
			CorrelationID:    correlationID,
		}, callErr
	}

	envelope, decodeErr := decodeCallResult(result)
	if decodeErr != nil {
		return TestRunResult{
			ValidationStatus: ValidationPassed,
			DurationMS:       durationMS,
			ErrorCategory:    domain.CategoryInternal,
			Test:             true,
			CorrelationID:    correlationID,
		}, decodeErr
	}
	return TestRunResult{
		ValidationStatus: ValidationPassed,
		UpstreamStatus:   envelope.Status,
		DurationMS:       durationMS,
		MappedOutput:     envelope.Body,
		ErrorCategory:    "",
		Test:             true,
		CorrelationID:    correlationID,
	}, nil
}

// Cancel cancels the in-flight test call registered under runID through its
// context.CancelFunc. Cancellation propagates to the executor and never
// triggers a retry or an extra upstream request (FR-0207-6, AC-0207-4).
//
// Cancelling an unknown or already-finished run is an idempotent no-op. An
// empty runID is rejected as Validation/INVALID_ARGUMENTS.
func (u *UseCase) Cancel(ctx context.Context, runID string) error {
	if u == nil {
		return internalError("test workbench is not initialized")
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fieldError(domain.CodeInvalidArguments, "run_id", "run id is required")
	}
	u.mu.Lock()
	entry := u.runs[runID]
	u.mu.Unlock()
	if entry == nil {
		return nil
	}
	entry.cancel()
	return nil
}

func (u *UseCase) registerRun(runID string, cancel context.CancelFunc) *activeRun {
	entry := &activeRun{cancel: cancel}
	u.mu.Lock()
	u.runs[runID] = entry
	u.mu.Unlock()
	return entry
}

func (u *UseCase) unregisterRun(runID string, entry *activeRun) {
	u.mu.Lock()
	if current, ok := u.runs[runID]; ok && current == entry {
		delete(u.runs, runID)
	}
	u.mu.Unlock()
}

type callResultEnvelope struct {
	Status int  `json:"status"`
	Body   any  `json:"body"`
	Empty  bool `json:"empty"`
}

// decodeCallResult reads the shared call result envelope produced by
// toolcall.encodeCallResult. The body is the Tool output exposed to the test
// result; the underlying decode error is never surfaced because it may echo
// the payload.
func decodeCallResult(result toolcall.CallResult) (callResultEnvelope, error) {
	for _, content := range result.Content {
		if content.Type != "text" {
			continue
		}
		var envelope callResultEnvelope
		if err := json.Unmarshal([]byte(content.Text), &envelope); err != nil {
			return callResultEnvelope{}, internalError("cannot decode test call result")
		}
		return envelope, nil
	}
	return callResultEnvelope{}, internalError("test call result has no text content")
}

func categoryOfError(err error) domain.ErrorCategory {
	if err == nil {
		return ""
	}
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil && gatewayErr.Category != "" {
		return gatewayErr.Category
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return domain.CategoryUpstream
	}
	return domain.CategoryInternal
}

func upstreamStatusOf(err error) int {
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil {
		return gatewayErr.UpstreamStatus
	}
	return 0
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

func notFoundError() *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "tool draft not found")
}

func fieldError(code, field, reason string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     code,
		Message:  reason,
		Details:  []domain.FieldDetail{{Field: field, Reason: reason}},
	}
}

func elapsedMS(started time.Time) int64 {
	ms := time.Since(started).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}
