// v0.3 统一决策记录与求值结果（policy-v0.3.md §3、AC-0304-10 / AC-0306-12）。
// DecisionRecord 由 RBAC 管理面与运行期 ToolPolicy 两侧共用，字段集与契约逐字对齐；
// 关闭确认映射到 AuditEvent 的 confirmation_required。
//
// 本类型不负责写审计：审计写入由 application/audit（T-V03-06）在事务内完成。

package domain

// Decision is the outcome of one authorization evaluation.
type Decision string

const (
	// DecisionAllow permits the action.
	DecisionAllow Decision = "allow"
	// DecisionDeny refuses the action; deny always wins.
	DecisionDeny Decision = "deny"
)

// Valid reports whether d is a defined Decision value.
func (d Decision) Valid() bool {
	return d == DecisionAllow || d == DecisionDeny
}

// SubjectType is the evaluated principal kind (mirrors AuditActorType).
type SubjectType string

const (
	SubjectAdminUser SubjectType = "admin_user"
	SubjectClient    SubjectType = "client"
	SubjectSystem    SubjectType = "system"
	SubjectAnonymous SubjectType = "anonymous"
)

// Fixed audit action names emitted for policy decisions
// (audit-event-v0.3.md §2, policy-v0.3.md §3).
const (
	AuditActionPolicyDecisionAllow = "policy.decision.allow"
	AuditActionPolicyDecisionDeny  = "policy.decision.deny"
	AuditActionPolicyInvalidDenied = "policy.invalid_denied"
)

// Internal reason codes recorded for ToolPolicy denials
// (policy-v0.3.md §3, V3A2-03).
const (
	ReasonPolicyMissing       = "POLICY_MISSING"
	ReasonPolicyInvalid       = "POLICY_INVALID"
	ReasonPolicyRefUnknown    = "POLICY_REF_UNKNOWN"
	ReasonPolicyDenyClient    = "POLICY_DENY_CLIENT"
	ReasonPolicyNotAllowed    = "POLICY_NOT_ALLOWED"
	ReasonPolicyRiskViolation = "POLICY_RISK_VIOLATION"
	ReasonRateLimitRejected   = "RATE_LIMIT_REJECTED"
)

// DecisionRecord is the single unified authorization decision structure
// (policy-v0.3.md §3). It has exactly seven fields; subject_type/subject_id
// map to AuditEvent.actor_type/actor_id on write.
type DecisionRecord struct {
	SubjectType   SubjectType
	SubjectID     string
	Action        string
	Resource      string
	Decision      Decision
	ReasonCode    string
	PolicyVersion int64
}

// Validate enforces the local invariants of a DecisionRecord.
func (r DecisionRecord) Validate() error {
	switch r.SubjectType {
	case SubjectAdminUser, SubjectClient, SubjectSystem, SubjectAnonymous:
	default:
		return NewError(CategoryInternal, CodeInternal, "decision subject_type is invalid")
	}
	if !r.Decision.Valid() {
		return NewError(CategoryInternal, CodeInternal, "decision value must be allow or deny")
	}
	if r.Action == "" {
		return NewError(CategoryInternal, CodeInternal, "decision action is required")
	}
	if r.Decision == DecisionAllow && r.ReasonCode != "" {
		return NewError(CategoryInternal, CodeInternal, "an allow decision must not carry a reason_code")
	}
	if r.Decision == DecisionDeny && r.ReasonCode == "" {
		return NewError(CategoryInternal, CodeInternal, "a deny decision requires a reason_code")
	}
	return nil
}

// AuditAction returns the fixed audit action for the decision
// (policy-v0.3.md §3). Invalid-policy denials use policy.invalid_denied.
func (r DecisionRecord) AuditAction() string {
	if r.Decision == DecisionAllow {
		return AuditActionPolicyDecisionAllow
	}
	switch r.ReasonCode {
	case ReasonPolicyMissing, ReasonPolicyInvalid, ReasonPolicyRefUnknown:
		return AuditActionPolicyInvalidDenied
	case ReasonRateLimitRejected:
		return AuditActionRateLimitRejected
	default:
		return AuditActionPolicyDecisionDeny
	}
}

// AuditOutcome maps the decision to an AuditEvent outcome.
func (r DecisionRecord) AuditOutcome() AuditOutcome {
	if r.Decision == DecisionAllow {
		return AuditOutcomeSuccess
	}
	return AuditOutcomeDenied
}

// AuditFields is the AuditEvent projection of a decision. The caller fills
// occurred_at, correlation_id and the remaining operational fields.
type AuditFields struct {
	ActorType            AuditActorType
	ActorID              string
	Action               string
	ResourceType         string
	ResourceID           string
	Outcome              AuditOutcome
	ReasonCode           string
	PolicyVersion        *int64
	ConfirmationRequired *bool
	Test                 bool
}

// ToAuditFields maps a DecisionRecord into AuditEvent fields. toolResourceType
// is the audit resource_type (for example AuditResourceTool). When
// policyVersion is >0 it is recorded; confirmationRequired is recorded as the
// policy's confirmation flag without implying user confirmation.
func (r DecisionRecord) ToAuditFields(toolResourceType string, confirmationRequired bool, policyVersion int64, test bool) AuditFields {
	fields := AuditFields{
		ActorType:    AuditActorType(r.SubjectType),
		ActorID:      r.SubjectID,
		Action:       r.AuditAction(),
		ResourceType: toolResourceType,
		ResourceID:   r.Resource,
		Outcome:      r.AuditOutcome(),
		ReasonCode:   r.ReasonCode,
		Test:         test,
	}
	if policyVersion > 0 {
		v := policyVersion
		fields.PolicyVersion = &v
	}
	if r.Decision == DecisionAllow || r.Decision == DecisionDeny {
		b := confirmationRequired
		fields.ConfirmationRequired = &b
	}
	return fields
}
