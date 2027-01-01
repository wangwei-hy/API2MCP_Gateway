// Package policy implements the single ToolPolicy object, its validation and
// the fixed evaluation order (REQ-0306/0307, policy-v0.3.md §2/§3, T-V03-12).
//
// Steps ①-④ are implemented here; step 0 (visibility) is performed by the
// caller (toolcall/testbench) and step ⑤ (fixed-window rate limit) by the
// ratelimit package. All failures are fail-closed: no partial policy applies
// and no upstream request is made.
package policy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ConfirmationPrompt is the fixed tool description suffix exposed when
// confirmation_required=true (policy-v0.3.md §4). It is advisory, not a
// security boundary.
const ConfirmationPrompt = "Warning: this tool may perform destructive operations. Client confirmation prompts are advisory only; gateway authorization, rate limits and audit always apply."

// Options configures a UseCase.
type Options struct {
	Policies ports.ToolPolicyRepository
	Roles    ports.RoleRepository
	Clients  ports.ClientRepository
	Audit    ports.AuditWriter
	Clock    ports.Clock
}

// UseCase owns ToolPolicy reads/writes and policy evaluation.
type UseCase struct {
	opts Options
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// New validates the required dependencies.
func New(opts Options) (*UseCase, error) {
	if opts.Policies == nil {
		return nil, errors.New("policy: ToolPolicyRepository is required")
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	return &UseCase{opts: opts}, nil
}

// PolicyInput is the administrator-supplied policy object (FR-0307-3).
type PolicyInput struct {
	RiskLevel             string
	AllowRoles            []string
	AllowClientIDs        []string
	DenyClientIDs         []string
	AllowAllAuthenticated bool
	RateLimitPerMinute    int
	ConfirmationRequired  bool
}

// GetPolicy returns the single ToolPolicy for toolID.
func (u *UseCase) GetPolicy(ctx context.Context, toolID string) (*domain.ToolPolicy, error) {
	return u.opts.Policies.GetByTool(ctx, toolID)
}

// UpsertPolicy creates or atomically replaces the single ToolPolicy object.
// policy_version starts at 1 and increases by 1 only when a field actually
// changes (or when a migration-sourced policy is explicitly confirmed by an
// administrator). An explicit administrator save sets source=admin.
func (u *UseCase) UpsertPolicy(ctx context.Context, actorID, toolID string, in PolicyInput) (*domain.ToolPolicy, error) {
	if strings.TrimSpace(toolID) == "" {
		return nil, invalidPolicyError("tool_id is required")
	}
	existing, err := u.opts.Policies.GetByTool(ctx, toolID)
	if err != nil && !domain.HasCode(err, domain.CodeNotFound) {
		return nil, err
	}
	now := u.opts.Clock.Now().UTC()
	candidate := domain.ToolPolicy{
		ToolID:                toolID,
		RiskLevel:             domain.RiskLevel(in.RiskLevel),
		AllowRoles:            dedupe(in.AllowRoles),
		AllowClientIDs:        dedupe(in.AllowClientIDs),
		DenyClientIDs:         dedupe(in.DenyClientIDs),
		AllowAllAuthenticated: in.AllowAllAuthenticated,
		RateLimitPerMinute:    in.RateLimitPerMinute,
		ConfirmationRequired:  in.ConfirmationRequired,
		PolicyVersion:         1,
		Source:                domain.ToolPolicySourceAdmin,
		UpdatedAt:             now,
	}
	if existing != nil {
		if existing.RiskLevel == candidate.RiskLevel &&
			equalStrings(existing.AllowRoles, candidate.AllowRoles) &&
			equalStrings(existing.AllowClientIDs, candidate.AllowClientIDs) &&
			equalStrings(existing.DenyClientIDs, candidate.DenyClientIDs) &&
			existing.AllowAllAuthenticated == candidate.AllowAllAuthenticated &&
			existing.RateLimitPerMinute == candidate.RateLimitPerMinute &&
			existing.ConfirmationRequired == candidate.ConfirmationRequired &&
			existing.Source == domain.ToolPolicySourceAdmin {
			return existing, nil
		}
		candidate.PolicyVersion = existing.PolicyVersion + 1
	}
	if err := candidate.Validate(domain.PolicyOptions{
		Publishing:   false,
		RoleExists:   u.roleExists,
		ClientExists: u.clientExists,
	}); err != nil {
		return nil, err
	}
	if existing == nil {
		if err := u.opts.Policies.Create(ctx, &candidate); err != nil {
			return nil, err
		}
	} else {
		if err := u.opts.Policies.Update(ctx, &candidate); err != nil {
			return nil, err
		}
	}
	if err := u.audit(ctx, &domain.AuditEvent{
		AuditID:       newAuditID(),
		OccurredAt:    now,
		ActorType:     domain.AuditActorAdminUser,
		ActorID:       actorID,
		Action:        "policy.updated",
		ResourceType:  domain.AuditResourceToolPolicy,
		ResourceID:    toolID,
		Outcome:       domain.AuditOutcomeSuccess,
		ReasonCode:    "",
		PolicyVersion: int64Ptr(candidate.PolicyVersion),
		Details: map[string]any{
			"tool_id":        toolID,
			"policy_version": candidate.PolicyVersion,
			"source":         string(candidate.Source),
			"status_from":    statusOf(existing),
			"status_to":      string(candidate.RiskLevel),
		},
	}, true); err != nil {
		return nil, err
	}
	return &candidate, nil
}

// EvalInput is one runtime/testbench policy evaluation.
type EvalInput struct {
	SubjectType domain.SubjectType
	SubjectID   string
	ClientID    string
	ClientRoles []string
	Action      string
	ToolID      string
	Test        bool
}

// Evaluate applies the fixed steps ①-④. Step 0 must already have passed.
// A policy denial is returned as a DecisionRecord with Decision=deny and a
// nil error; only infrastructure failures return an error (fail-closed).
func (u *UseCase) Evaluate(ctx context.Context, in EvalInput) (domain.DecisionRecord, *domain.ToolPolicy, error) {
	record := domain.DecisionRecord{
		SubjectType: in.SubjectType,
		SubjectID:   in.SubjectID,
		Action:      in.Action,
		Resource:    in.ToolID,
		Decision:    domain.DecisionDeny,
	}
	if record.Action == "" {
		record.Action = "tool.call"
	}
	pol, err := u.opts.Policies.GetByTool(ctx, in.ToolID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			record.ReasonCode = domain.ReasonPolicyMissing
			u.auditDecision(ctx, record, nil, in.Test)
			return record, nil, nil
		}
		return record, nil, err
	}
	if err := pol.Validate(domain.PolicyOptions{
		Publishing:   false,
		RoleExists:   u.roleExists,
		ClientExists: u.clientExists,
	}); err != nil {
		record.ReasonCode = domain.ReasonPolicyInvalid
		if strings.Contains(err.Error(), "references") {
			record.ReasonCode = domain.ReasonPolicyRefUnknown
		}
		record.PolicyVersion = pol.PolicyVersion
		u.auditDecision(ctx, record, pol, in.Test)
		return record, pol, nil
	}
	record.PolicyVersion = pol.PolicyVersion
	// Step ② deny has priority over every allow rule.
	for _, id := range pol.DenyClientIDs {
		if id == in.ClientID {
			record.ReasonCode = domain.ReasonPolicyDenyClient
			u.auditDecision(ctx, record, pol, in.Test)
			return record, pol, nil
		}
	}
	// Step ③ allow.
	allowed := pol.AllowAllAuthenticated
	if !allowed {
		for _, role := range pol.AllowRoles {
			if contains(in.ClientRoles, role) {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		for _, id := range pol.AllowClientIDs {
			if id == in.ClientID {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		record.ReasonCode = domain.ReasonPolicyNotAllowed
		u.auditDecision(ctx, record, pol, in.Test)
		return record, pol, nil
	}
	// Step ④ risk constraints (also enforced at publish time).
	if pol.RiskLevel.IsHighOrCritical() {
		if pol.AllowAllAuthenticated || (len(pol.AllowRoles) == 0 && len(pol.AllowClientIDs) == 0) || !pol.ConfirmationRequired {
			record.ReasonCode = domain.ReasonPolicyRiskViolation
			u.auditDecision(ctx, record, pol, in.Test)
			return record, pol, nil
		}
		if pol.RiskLevel == domain.RiskCritical && pol.RateLimitPerMinute <= 0 {
			record.ReasonCode = domain.ReasonPolicyRiskViolation
			u.auditDecision(ctx, record, pol, in.Test)
			return record, pol, nil
		}
	}
	record.Decision = domain.DecisionAllow
	record.ReasonCode = ""
	u.auditDecision(ctx, record, pol, in.Test)
	return record, pol, nil
}

// DraftPolicyView returns the draft testbench policy view, failing closed on
// unclassified, missing or invalid policies (FR-0306-8, V3R2-03).
func (u *UseCase) DraftPolicyView(ctx context.Context, toolID string) (*domain.ToolPolicy, error) {
	pol, err := u.opts.Policies.GetByTool(ctx, toolID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, invalidPolicyError("risk confirmation or valid policy required")
		}
		return nil, err
	}
	if pol.RiskLevel == domain.RiskUnclassified {
		return nil, invalidPolicyError("risk confirmation or valid policy required")
	}
	if err := pol.Validate(domain.PolicyOptions{
		Publishing:   true,
		RoleExists:   u.roleExists,
		ClientExists: u.clientExists,
	}); err != nil {
		return nil, invalidPolicyError("risk confirmation or valid policy required")
	}
	return pol, nil
}

// DestructiveHint reports whether tools/list must expose destructiveHint=true.
func DestructiveHint(pol *domain.ToolPolicy) bool {
	return pol != nil && pol.ConfirmationRequired
}

func (u *UseCase) roleExists(roleID string) bool {
	if domain.IsBuiltinRoleID(roleID) {
		return true
	}
	if u.opts.Roles == nil {
		return false
	}
	_, err := u.opts.Roles.Get(context.Background(), roleID)
	return err == nil
}

func (u *UseCase) clientExists(clientID string) bool {
	if u.opts.Clients == nil {
		return false
	}
	_, err := u.opts.Clients.Get(context.Background(), clientID)
	return err == nil
}

// AuditTestbenchAllow writes the testbench policy.decision.allow audit event
// (test=true, actor_type=admin_user).
func (u *UseCase) AuditTestbenchAllow(ctx context.Context, adminUserID, toolID, sourceIP, correlationID string, pol *domain.ToolPolicy) {
	if pol == nil {
		return
	}
	version := int64(pol.PolicyVersion)
	confirmation := pol.ConfirmationRequired
	event := &domain.AuditEvent{
		AuditID:              newAuditID(),
		OccurredAt:           u.opts.Clock.Now().UTC(),
		ActorType:            domain.AuditActorAdminUser,
		ActorID:              adminUserID,
		Action:               domain.AuditActionPolicyDecisionAllow,
		ResourceType:         domain.AuditResourceTool,
		ResourceID:           toolID,
		Outcome:              domain.AuditOutcomeSuccess,
		PolicyVersion:        &version,
		ConfirmationRequired: &confirmation,
		Test:                 true,
		SourceIP:             sourceIP,
		CorrelationID:        correlationID,
		Details:              map[string]any{"tool_id": toolID},
	}
	_ = u.audit(ctx, event, false)
}

// AuditTestbenchInvalidDenied writes the testbench policy.invalid_denied audit
// event (test=true, actor_type=admin_user) for the fail-closed draft view.
// Reason code and policy_version mirror the same checks Evaluate uses.
func (u *UseCase) AuditTestbenchInvalidDenied(ctx context.Context, adminUserID, toolID, sourceIP, correlationID string) {
	event := &domain.AuditEvent{
		AuditID:       newAuditID(),
		OccurredAt:    u.opts.Clock.Now().UTC(),
		ActorType:     domain.AuditActorAdminUser,
		ActorID:       adminUserID,
		Action:        domain.AuditActionPolicyInvalidDenied,
		ResourceType:  domain.AuditResourceTool,
		ResourceID:    toolID,
		Outcome:       domain.AuditOutcomeDenied,
		ReasonCode:    domain.ReasonPolicyInvalid,
		Test:          true,
		SourceIP:      sourceIP,
		CorrelationID: correlationID,
		Details:       map[string]any{"tool_id": toolID},
	}
	pol, err := u.opts.Policies.GetByTool(ctx, toolID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			event.ReasonCode = domain.ReasonPolicyMissing
		}
		_ = u.audit(ctx, event, false)
		return
	}
	if pol != nil {
		version := pol.PolicyVersion
		event.PolicyVersion = &version
		if verr := pol.Validate(domain.PolicyOptions{
			Publishing:   true,
			RoleExists:   u.roleExists,
			ClientExists: u.clientExists,
		}); verr != nil && strings.Contains(verr.Error(), "references") {
			event.ReasonCode = domain.ReasonPolicyRefUnknown
		}
	}
	_ = u.audit(ctx, event, false)
}

func (u *UseCase) auditDecision(ctx context.Context, record domain.DecisionRecord, pol *domain.ToolPolicy, test bool) {
	confirmation := false
	version := record.PolicyVersion
	if pol != nil {
		confirmation = pol.ConfirmationRequired
	}
	fields := record.ToAuditFields(domain.AuditResourceTool, confirmation, version, test)
	event := &domain.AuditEvent{
		AuditID:              newAuditID(),
		OccurredAt:           u.opts.Clock.Now().UTC(),
		ActorType:            fields.ActorType,
		ActorID:              fields.ActorID,
		Action:               fields.Action,
		ResourceType:         fields.ResourceType,
		ResourceID:           fields.ResourceID,
		Outcome:              fields.Outcome,
		ReasonCode:           fields.ReasonCode,
		PolicyVersion:        fields.PolicyVersion,
		ConfirmationRequired: fields.ConfirmationRequired,
		Test:                 test,
		Details:              map[string]any{"tool_id": record.Resource},
	}
	_ = u.audit(ctx, event, false)
}

func (u *UseCase) audit(ctx context.Context, event *domain.AuditEvent, critical bool) error {
	if u.opts.Audit == nil {
		if critical {
			return domain.NewError(domain.CategoryInternal, domain.CodeInternal, "audit writer unavailable")
		}
		return nil
	}
	if critical {
		return u.opts.Audit.WriteCritical(ctx, event)
	}
	return u.opts.Audit.WritePassive(ctx, event)
}

func invalidPolicyError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodePolicyInvalid, message)
}

func newAuditID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "audit-fallback"
	}
	return hex.EncodeToString(b[:])
}

func int64Ptr(v int64) *int64 { return &v }

func statusOf(p *domain.ToolPolicy) string {
	if p == nil {
		return ""
	}
	return string(p.RiskLevel)
}

func dedupe(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}
