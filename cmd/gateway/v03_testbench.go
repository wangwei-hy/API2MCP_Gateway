// v0.3 testbench gate (T-V03-17 composition root): step 0 draft visibility
// (target Server enabled + source Service active, no Published requirement),
// the fail-closed draft policy view and step ⑤ with the isolated
// test:{admin_user_id} subject key. Visibility failures write no policy audit.

package main

import (
	"context"

	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/ratelimit"
	"github.com/api2mcp/gateway/internal/domain"
)

// testbenchGateDeps bundles the repositories and evaluation use cases needed
// by v03TestbenchGate.
type testbenchGateDeps struct {
	Tools     ports.ToolRepository
	Servers   ports.McpServerRepository
	Specs     ports.SpecVersionRepository
	Services  ports.ApiServiceRepository
	Policy    *policy.UseCase
	RateLimit *ratelimit.UseCase
}

// v03TestbenchGate returns nil when the call may proceed; the error is the
// authoritative contract error (409 SERVER_DISABLED/SERVICE_DISABLED,
// 422 POLICY_INVALID, 429 RATE_LIMIT_EXCEEDED).
func v03TestbenchGate(ctx context.Context, deps testbenchGateDeps, draftID, adminUserID, sourceIP, correlationID string) error {
	draft, err := deps.Tools.GetDraft(ctx, draftID)
	if err != nil {
		return err
	}
	if draft == nil {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	server, err := deps.Servers.Get(ctx, draft.TargetServerID)
	if err != nil {
		return err
	}
	if server == nil {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
	}
	if !server.Enabled {
		return domain.NewError(domain.CategoryValidation, domain.CodeServerDisabled, "mcp server is disabled")
	}
	spec, err := deps.Specs.Get(ctx, draft.SourceSpecVersionID)
	if err != nil {
		return err
	}
	service, err := deps.Services.Get(ctx, spec.ServiceID)
	if err != nil {
		return err
	}
	if service.Status != domain.ServiceStatusActive {
		return domain.NewError(domain.CategoryValidation, domain.CodeServiceDisabled, "api service is disabled")
	}
	if deps.Policy == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodePolicyInvalid, "risk confirmation or valid policy required")
	}
	pol, err := deps.Policy.DraftPolicyView(ctx, draftID)
	if err != nil {
		if domain.HasCode(err, domain.CodePolicyInvalid) {
			deps.Policy.AuditTestbenchInvalidDenied(ctx, adminUserID, draftID, sourceIP, correlationID)
		}
		return err
	}
	deps.Policy.AuditTestbenchAllow(ctx, adminUserID, draftID, sourceIP, correlationID, pol)
	decision, err := deps.RateLimit.Allow(ctx, ratelimit.Input{
		SubjectKey:           ratelimit.TestSubjectKey(adminUserID),
		ToolID:               draftID,
		Policy:               pol,
		ActorType:            domain.AuditActorAdminUser,
		ActorID:              adminUserID,
		Test:                 true,
		SourceIP:             sourceIP,
		CorrelationID:        correlationID,
		ConfirmationRequired: pol.ConfirmationRequired,
	})
	if err != nil {
		return domain.NewError(domain.CategoryInternal, domain.CodeInternal, "rate limit evaluation failed")
	}
	if !decision.Allowed {
		return domain.NewError(domain.CategoryPolicy, domain.CodeRateLimitExceeded, "rate limit exceeded; retry later")
	}
	return nil
}
