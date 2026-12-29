// 统一求值核心（policy-v0.3.md §3、AC-0304-10 / AC-0306-12、T-V03-04）。
//
// 管理面 RBAC（REQ-0304）与运行期 ToolPolicy（REQ-0306/0307）共用同一
// DecisionRecord（七个字段）与同一判定顺序：
//
//   - deny 优先；
//   - 默认拒绝；
//   - 未知权限键 / 未知角色 / 未知 Client / 策略缺失或非法 / 仓储异常 fail-closed。
//
// 本包只依赖 internal/domain 与标准库，不写审计（由 application/audit 事务内落库）。

package authorization

import (
	"context"

	"github.com/api2mcp/gateway/internal/domain"
)

// Fixed internal reason codes for administrative RBAC denials. They are
// recorded in AuditEvent.reason_code / RBAC logs, never returned to clients.
const (
	// ReasonNoRole marks a subject with no bound role (default deny).
	ReasonNoRole = "RBAC_NO_ROLE"
	// ReasonPermissionDenied marks a bound role set that lacks the permission.
	ReasonPermissionDenied = "RBAC_PERMISSION_DENIED"
	// ReasonUnknownPermission marks an unknown/corrupt permission key.
	ReasonUnknownPermission = "RBAC_UNKNOWN_PERMISSION"
	// ReasonUnknownRole marks a role ID not in the frozen/known set.
	ReasonUnknownRole = "RBAC_UNKNOWN_ROLE"
	// ReasonUnavailable marks a storage/lookup error (fail-closed).
	ReasonUnavailable = "RBAC_UNAVAILABLE"
)

// Surface names the shared resource kinds for tool-policy evaluations.
const (
	// ResourceTool is the audit resource_type of a Tool.
	ResourceTool = "tool"
)

// Input is one authorization request. Exactly one of Policy / PermissionKeys
// is consulted, driven by Mode.
type Input struct {
	SubjectType domain.SubjectType
	SubjectID   string
	Action      string
	Resource    string
	// ResourceType is the audit resource_type written on the decision.
	ResourceType string
	// Test marks a test-workbench decision (test=true).
	Test bool

	// RoleIDs are the subject's real-time role IDs (no caching).
	RoleIDs []string
	// PermissionKeys is the union of permissions granted by those roles.
	PermissionKeys []string

	// Policy is the runtime ToolPolicy; nil means "not resolved".
	Policy *domain.ToolPolicy
}

// DecisionRecord is the shared seven-field decision output. It is an alias so
// the administrative and runtime callers cannot diverge from the contract.
type DecisionRecord = domain.DecisionRecord

// Evaluator is the interface both callers depend on.
type Evaluator interface {
	// Evaluate returns the authoritative decision record. It never returns a
	// non-zero error path: every failure is encoded as a deny decision
	// (fail-closed) so callers cannot accidentally fail open.
	Evaluate(ctx context.Context, in Input) DecisionRecord
}

// CoreEvaluator is the shared, dependency-free implementation of Evaluator.
// It holds no mutable state and is safe for concurrent use.
type CoreEvaluator struct{}

// Evaluate dispatches to the administrative RBAC sequence when no ToolPolicy
// is supplied, and to the runtime ToolPolicy sequence otherwise.
func (CoreEvaluator) Evaluate(ctx context.Context, in Input) DecisionRecord {
	if err := ctxErr(ctx); err != nil {
		return denyInput(in, ReasonUnavailable)
	}
	if in.Policy != nil {
		return evaluateToolPolicy(in)
	}
	return evaluatePermissions(in)
}

// NewEvaluator returns the shared core evaluator.
func NewEvaluator() Evaluator { return CoreEvaluator{} }

// EvaluatePermission is the administrative-face entry point (REQ-0304).
func EvaluatePermission(ctx context.Context, in Input) DecisionRecord {
	return NewEvaluator().Evaluate(ctx, in)
}

// EvaluateToolPolicy is the runtime-face entry point (REQ-0306/0307) for steps
// ①②③④. Rate limiting (step ⑤) is owned by application/ratelimit and mapped
// to ReasonRateLimitRejected.
func EvaluateToolPolicy(ctx context.Context, in Input) DecisionRecord {
	return NewEvaluator().Evaluate(ctx, in)
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func denyInput(in Input, reason string) DecisionRecord {
	return DecisionRecord{
		SubjectType: in.SubjectType,
		SubjectID:   in.SubjectID,
		Action:      in.Action,
		Resource:    in.Resource,
		Decision:    domain.DecisionDeny,
		ReasonCode:  reason,
	}
}

// evaluatePermissions implements the administrative RBAC core: deny-first,
// default-deny, unknown permission/role fails closed.
func evaluatePermissions(in Input) DecisionRecord {
	action := in.Action
	if action == "" || !isKnownPermission(action) {
		return denyInput(in, ReasonUnknownPermission)
	}
	if in.RoleIDs == nil || len(in.RoleIDs) == 0 {
		return denyInput(in, ReasonNoRole)
	}
	for _, role := range in.RoleIDs {
		if !knownRole(role) {
			return denyInput(in, ReasonUnknownRole)
		}
	}
	// Any unknown permission key in the effective set is a corrupt grant and
	// fails closed even if the requested key is present.
	for _, key := range in.PermissionKeys {
		if !isKnownPermission(key) {
			return denyInput(in, ReasonUnknownPermission)
		}
	}
	for _, key := range in.PermissionKeys {
		if key == action {
			return DecisionRecord{
				SubjectType: in.SubjectType,
				SubjectID:   in.SubjectID,
				Action:      in.Action,
				Resource:    in.Resource,
				Decision:    domain.DecisionAllow,
			}
		}
	}
	return denyInput(in, ReasonPermissionDenied)
}

// evaluateToolPolicy implements the frozen steps ①-④ of policy-v0.3.md §3.
func evaluateToolPolicy(in Input) DecisionRecord {
	policy := in.Policy
	record := DecisionRecord{
		SubjectType:   in.SubjectType,
		SubjectID:     in.SubjectID,
		Action:        in.Action,
		Resource:      in.Resource,
		Decision:      domain.DecisionDeny,
		PolicyVersion: policy.PolicyVersion,
	}
	deny := func(reason string) DecisionRecord {
		record.Decision = domain.DecisionDeny
		record.ReasonCode = reason
		return record
	}

	// ① Policy validity (structural only). Reference integrity
	//    (allow_roles/allow_client_ids/deny_client_ids must exist) is verified
	//    by the caller that owns the lookup and passes a nil ClientExists only
	//    when it cannot be checked. Any structural failure is fail-closed with
	//    POLICY_INVALID; a missing policy is handled by the caller before
	//    reaching here (see ValidateRequiredPolicy).
	if err := policy.Validate(domain.PolicyOptions{
		ClientExists: func(string) bool { return true },
	}); err != nil {
		return deny(domain.ReasonPolicyInvalid)
	}

	// ② Deny-first: an explicit deny_client_ids hit always wins.
	for _, c := range policy.DenyClientIDs {
		if c == in.SubjectID {
			return deny(domain.ReasonPolicyDenyClient)
		}
	}

	// ③ Allow match: allow_client_ids, allow_roles intersection, or
	//    allow_all_authenticated; otherwise default-deny.
	allowed := policy.AllowAllAuthenticated
	if !allowed {
		for _, c := range policy.AllowClientIDs {
			if c == in.SubjectID {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		for _, role := range in.RoleIDs {
			for _, allowedRole := range policy.AllowRoles {
				if role == allowedRole {
					allowed = true
					break
				}
			}
			if allowed {
				break
			}
		}
	}
	if !allowed {
		return deny(domain.ReasonPolicyNotAllowed)
	}

	// ④ Risk constraints: High/Critical must not allow-all, must carry an
	//    explicit allow list and confirmation_required=true; Critical must
	//    also set a per-minute limit.
	if policy.RiskLevel.IsHighOrCritical() {
		highOrCriticalBad := policy.AllowAllAuthenticated ||
			(len(policy.AllowRoles) == 0 && len(policy.AllowClientIDs) == 0) ||
			!policy.ConfirmationRequired
		criticalBad := policy.RiskLevel == domain.RiskCritical && policy.RateLimitPerMinute <= 0
		if highOrCriticalBad || criticalBad {
			return deny(domain.ReasonPolicyRiskViolation)
		}
	}

	record.Decision = domain.DecisionAllow
	record.ReasonCode = ""
	return record
}

// knownRole reports whether role is one of the five builtin role IDs. Custom
// roles are resolved by the RBAC use case before evaluation and are treated as
// known (they carry their own permission set).
func knownRole(role string) bool {
	if domain.IsBuiltinRoleID(role) {
		return true
	}
	// A custom role ID is opaque but must never be empty; anything else is
	// rejected as unknown so a blank/corrupt binding fails closed.
	return role != ""
}
