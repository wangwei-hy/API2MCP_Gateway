// v0.3 领域实体、值对象与不变量（domain-model-v0.3.md §2、policy-v0.3.md §2/§3、
// audit-event-v0.3.md §1-§5）。纯 Go + 标准库实现，不依赖 Ent/Echo/MCP/PostgreSQL。
//
// 唯一权威契约：
//   - docs/design/contracts/domain-model-v0.3.md
//   - docs/design/contracts/policy-v0.3.md
//   - docs/design/contracts/audit-event-v0.3.md
//
// 本文件不定义 AdminJwtConfig：V3A-01 将 JWT 静态配置移出持久化模型，改为
// internal/platform/config.JWTStaticConfig 外部注入。

package domain

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// AdminUserStatus is the administrator account state (domain-model-v0.3.md §2).
type AdminUserStatus string

const (
	// AdminUserStatusActive is an enabled administrator account.
	AdminUserStatusActive AdminUserStatus = "active"
	// AdminUserStatusDisabled is a disabled administrator account.
	AdminUserStatusDisabled AdminUserStatus = "disabled"
)

// Valid reports whether s is a defined AdminUserStatus value.
func (s AdminUserStatus) Valid() bool {
	return s == AdminUserStatusActive || s == AdminUserStatusDisabled
}

// AdminUser is one administrator account (REQ-0301). PasswordHash stores only
// the Argon2id encoded hash, never a plaintext password.
type AdminUser struct {
	ID                 string
	Username           string
	PasswordHash       string
	Status             AdminUserStatus
	MustChangePassword bool
	AuthVersion        int64
	FailedLoginCount   int
	LockedUntil        time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// AdminSession is one server-side administrator session (REQ-0301). Only
// hashes of the session token and CSRF token are stored.
type AdminSession struct {
	ID                string
	AdminUserID       string
	TokenHash         string
	CSRFTokenHash     string
	AbsoluteExpiresAt time.Time
	LastSeenAt        time.Time
	IdleExpiresAt     time.Time
	Revoked           bool
}

// Role is one RBAC role (REQ-0304). Builtin roles are read-only and cannot be
// deleted or have their permission set changed.
type Role struct {
	ID          string
	Name        string
	Builtin     bool
	Permissions []string
}

// Builtin role IDs are frozen by policy-v0.3.md §2.1 and are the only
// allow_roles element values accepted by a published ToolPolicy.
const (
	RoleIDAdministrator         = "role:administrator"
	RoleIDAPIDesigner           = "role:api-designer"
	RoleIDToolPublisher         = "role:tool-publisher"
	RoleIDSecurityAdministrator = "role:security-administrator"
	RoleIDAuditor               = "role:auditor"
)

// BuiltinRoleIDs returns the five frozen builtin role IDs in contract order.
func BuiltinRoleIDs() []string {
	return []string{
		RoleIDAdministrator,
		RoleIDAPIDesigner,
		RoleIDToolPublisher,
		RoleIDSecurityAdministrator,
		RoleIDAuditor,
	}
}

// IsBuiltinRoleID reports whether id is one of the five frozen builtin roles.
func IsBuiltinRoleID(id string) bool {
	switch id {
	case RoleIDAdministrator, RoleIDAPIDesigner, RoleIDToolPublisher,
		RoleIDSecurityAdministrator, RoleIDAuditor:
		return true
	default:
		return false
	}
}

// RoleBinding links one AdminUser to one Role (REQ-0304).
type RoleBinding struct {
	ID     string
	UserID string
	RoleID string
}

// Client is one stable runtime subject (REQ-0302). ID is the opaque client_id
// used by policies, roles, rate limits and audits.
type Client struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ClientRoleBinding links one Client to one Role (REQ-0302/0304).
type ClientRoleBinding struct {
	ID       string
	ClientID string
	RoleID   string
}

// ClientApiKeyStatus is the lifecycle state of an API Key (REQ-0302).
type ClientApiKeyStatus string

const (
	// ClientApiKeyStatusActive is an enabled API Key.
	ClientApiKeyStatusActive ClientApiKeyStatus = "active"
	// ClientApiKeyStatusDisabled is a disabled API Key.
	ClientApiKeyStatusDisabled ClientApiKeyStatus = "disabled"
)

// Valid reports whether s is a defined ClientApiKeyStatus value.
func (s ClientApiKeyStatus) Valid() bool {
	return s == ClientApiKeyStatusActive || s == ClientApiKeyStatusDisabled
}

// ClientApiKey stores only the SHA-256 hash plus display prefix/last4 of one
// API Key (REQ-0302). The plaintext value is returned once and never
// persisted, logged, audited or returned again.
type ClientApiKey struct {
	ID           string
	ClientID     string
	Name         string
	Prefix       string
	Last4        string
	KeyHash      string
	Status       ClientApiKeyStatus
	ExpiresAt    *time.Time
	Rotation     int
	FailedCount  int
	BackoffUntil time.Time
}

// DefaultClientJWTConfigName is written when a mapping omits config_name
// (V3A2-04).
const DefaultClientJWTConfigName = "default"

// ValidClientJWTConfigName reports whether name matches
// ^[a-z][a-z0-9:_-]{0,63}$ and does not use the reserved "admin" prefix. The
// default value is exempt from the admin-prefix check.
func ValidClientJWTConfigName(name string) bool {
	if name == DefaultClientJWTConfigName {
		return true
	}
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	first := name[0]
	if first < 'a' || first > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == ':', c == '_', c == '-':
			continue
		default:
			return false
		}
	}
	return !strings.HasPrefix(name, "admin")
}

// ClientJwtIdentityMapping maps one stable (issuer, subject) pair to one
// Client (REQ-0302, V3A-04/V3A-08). ConfigName is an audit/operations
// grouping label only and never selects a verification key.
type ClientJwtIdentityMapping struct {
	ID         string
	Issuer     string
	Subject    string
	ClientID   string
	ConfigName string
}

// RiskLevel is the single authoritative Tool risk level (REQ-0307).
type RiskLevel string

const (
	// RiskUnclassified marks a draft policy that cannot be published.
	RiskUnclassified RiskLevel = "unclassified"
	// RiskLow is the Low risk level.
	RiskLow RiskLevel = "Low"
	// RiskMedium is the Medium risk level.
	RiskMedium RiskLevel = "Medium"
	// RiskHigh is the High risk level.
	RiskHigh RiskLevel = "High"
	// RiskCritical is the Critical risk level.
	RiskCritical RiskLevel = "Critical"
)

// Valid reports whether r is a defined RiskLevel value.
func (r RiskLevel) Valid() bool {
	switch r {
	case RiskUnclassified, RiskLow, RiskMedium, RiskHigh, RiskCritical:
		return true
	default:
		return false
	}
}

// IsHighOrCritical reports whether r requires confirmation and explicit
// allow lists (policy-v0.3.md §2.1).
func (r RiskLevel) IsHighOrCritical() bool {
	return r == RiskHigh || r == RiskCritical
}

// ToolPolicySource is the origin of a ToolPolicy (policy-v0.3.md §1).
type ToolPolicySource string

const (
	// ToolPolicySourceAdmin marks an explicit administrator update.
	ToolPolicySourceAdmin ToolPolicySource = "admin"
	// ToolPolicySourceMigration marks a generated v0.2 migration default policy.
	ToolPolicySourceMigration ToolPolicySource = "migration"
)

// Valid reports whether s is a defined ToolPolicySource value.
func (s ToolPolicySource) Valid() bool {
	return s == ToolPolicySourceAdmin || s == ToolPolicySourceMigration
}

// ToolPolicy is the single authorization, risk, confirmation and rate-limit
// object owned by one Tool (REQ-0306/0307, policy-v0.3.md §2). There is no
// second set of authorization or risk fields anywhere else.
type ToolPolicy struct {
	ToolID                string
	RiskLevel             RiskLevel
	AllowRoles            []string
	AllowClientIDs        []string
	DenyClientIDs         []string
	AllowAllAuthenticated bool
	RateLimitPerMinute    int
	ConfirmationRequired  bool
	PolicyVersion         int64
	Source                ToolPolicySource
	UpdatedAt             time.Time
}

// ToolPolicyLimits are the frozen bounds from policy-v0.3.md §2.1.
const (
	MaxPolicyListItems        = 64
	MaxPolicyItemLength       = 64
	MaxRateLimitPerMinute     = 10000
	MinPolicyVersion          = 1
	DefaultRateLimitPerMinute = 120
)

// ValidPolicyItem reports whether item matches ^[A-Za-z0-9:_-]{1,64}$.
func ValidPolicyItem(item string) bool {
	if len(item) == 0 || len(item) > MaxPolicyItemLength {
		return false
	}
	for i := 0; i < len(item); i++ {
		c := item[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == ':' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func validatePolicyList(name string, items []string) error {
	if len(items) > MaxPolicyListItems {
		return NewError(CategoryValidation, CodePolicyInvalid, name+" exceeds the maximum of 64 items")
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if !ValidPolicyItem(item) {
			return NewError(CategoryValidation, CodePolicyInvalid, name+" contains an invalid item")
		}
		if seen[item] {
			return NewError(CategoryValidation, CodePolicyInvalid, name+" contains duplicate items")
		}
		seen[item] = true
	}
	return nil
}

// MigrationDefaultToolPolicy returns the frozen v0.2 → v0.3 migration default
// policy (policy-v0.3.md §2.1 / FR-0307-10).
func MigrationDefaultToolPolicy(toolID string) ToolPolicy {
	return ToolPolicy{
		ToolID:                toolID,
		RiskLevel:             RiskMedium,
		AllowRoles:            []string{},
		AllowClientIDs:        []string{},
		DenyClientIDs:         []string{},
		AllowAllAuthenticated: true,
		RateLimitPerMinute:    0,
		ConfirmationRequired:  false,
		PolicyVersion:         1,
		Source:                ToolPolicySourceMigration,
	}
}

// PolicyOptions carries the context used by Validate: whether the policy may
// be published and a guard asking whether a referenced role/Client ID exists.
// A nil Exists reference is treated as "unknown" and fails closed.
type PolicyOptions struct {
	// Publishing marks the policy as being used by a published Tool.
	Publishing bool
	// RoleExists reports whether a role ID exists; nil means unavailable.
	RoleExists func(roleID string) bool
	// ClientExists reports whether a client ID exists; nil means unavailable.
	ClientExists func(clientID string) bool
}

func validatePolicyRefs(name string, items []string, exists func(string) bool, builtinOnly bool) error {
	for _, item := range items {
		if builtinOnly {
			if !IsBuiltinRoleID(item) {
				return NewError(CategoryValidation, CodePolicyInvalid, name+" references an unknown role; authorization fails closed")
			}
			continue
		}
		if exists == nil || !exists(item) {
			return NewError(CategoryValidation, CodePolicyInvalid, name+" references an unknown client_id; authorization fails closed")
		}
	}
	return nil
}

// Validate enforces the ToolPolicy invariants of policy-v0.3.md §2/§2.1.
// Any invalid or unavailable field fails closed with POLICY_INVALID.
func (p ToolPolicy) Validate(opts PolicyOptions) error {
	if !p.RiskLevel.Valid() {
		return NewError(CategoryValidation, CodePolicyInvalid, "risk_level must be unclassified, Low, Medium, High or Critical")
	}
	if !p.Source.Valid() {
		return NewError(CategoryValidation, CodePolicyInvalid, "source must be admin or migration")
	}
	if p.PolicyVersion < MinPolicyVersion {
		return NewError(CategoryValidation, CodePolicyInvalid, "policy_version must be at least 1")
	}
	if p.RateLimitPerMinute < 0 || p.RateLimitPerMinute > MaxRateLimitPerMinute {
		return NewError(CategoryValidation, CodePolicyInvalid, "rate_limit_per_minute must be between 0 and 10000")
	}
	for name, items := range map[string][]string{
		"allow_roles":      p.AllowRoles,
		"allow_client_ids": p.AllowClientIDs,
		"deny_client_ids":  p.DenyClientIDs,
	} {
		if err := validatePolicyList(name, items); err != nil {
			return err
		}
	}
	if err := validatePolicyRefs("allow_roles", p.AllowRoles, nil, true); err != nil {
		return err
	}
	if err := validatePolicyRefs("allow_client_ids", p.AllowClientIDs, opts.ClientExists, false); err != nil {
		return err
	}
	if err := validatePolicyRefs("deny_client_ids", p.DenyClientIDs, opts.ClientExists, false); err != nil {
		return err
	}
	if p.RiskLevel.IsHighOrCritical() {
		if p.AllowAllAuthenticated {
			return NewError(CategoryValidation, CodePolicyInvalid, "High or Critical risk policy must not allow all authenticated clients")
		}
		if len(p.AllowRoles) == 0 && len(p.AllowClientIDs) == 0 {
			return NewError(CategoryValidation, CodePolicyInvalid, "High or Critical risk policy requires an explicit allow list")
		}
		if !p.ConfirmationRequired {
			return NewError(CategoryValidation, CodePolicyInvalid, "High or Critical risk policy requires confirmation_required=true")
		}
		if p.RiskLevel == RiskCritical && p.RateLimitPerMinute <= 0 {
			return NewError(CategoryValidation, CodePolicyInvalid, "Critical risk policy requires rate_limit_per_minute > 0")
		}
	}
	if opts.Publishing && p.RiskLevel == RiskUnclassified {
		return NewError(CategoryValidation, CodePolicyInvalid, "an unclassified policy cannot be published")
	}
	return nil
}

// CredentialType is the immutable type of an upstream credential
// (REQ-0303). It can never change after creation.
type CredentialType string

const (
	// CredTypeAPIKey injects a key into a configurable header.
	CredTypeAPIKey CredentialType = "api_key"
	// CredTypeBasic injects HTTP Basic credentials as Authorization.
	CredTypeBasic CredentialType = "basic"
	// CredTypeBearer injects a Bearer token as Authorization.
	CredTypeBearer CredentialType = "bearer"
)

// Valid reports whether t is a defined CredentialType value.
func (t CredentialType) Valid() bool {
	return t == CredTypeAPIKey || t == CredTypeBasic || t == CredTypeBearer
}

// CredentialStatus is the lifecycle state of a credential (REQ-0303).
type CredentialStatus string

const (
	// CredentialStatusActive is an enabled credential.
	CredentialStatusActive CredentialStatus = "active"
	// CredentialStatusDisabled is a disabled credential.
	CredentialStatusDisabled CredentialStatus = "disabled"
)

// Valid reports whether s is a defined CredentialStatus value.
func (s CredentialStatus) Valid() bool {
	return s == CredentialStatusActive || s == CredentialStatusDisabled
}

// Credential is the metadata of one upstream credential. The secret value is
// stored encrypted in CredentialVersion.
type Credential struct {
	ID            string
	Name          string
	Type          CredentialType
	HeaderName    string
	Status        CredentialStatus
	ActiveVersion int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
	LastUsedAt    time.Time
}

// Validate enforces the local credential invariants. api_key requires a header
// name; basic and bearer always use the fixed Authorization header.
func (c Credential) Validate() error {
	if !c.Type.Valid() {
		return NewError(CategoryValidation, CodeInvalidArguments, "credential type must be api_key, basic or bearer")
	}
	if !c.Status.Valid() {
		return NewError(CategoryValidation, CodeInvalidArguments, "credential status must be active or disabled")
	}
	if c.ActiveVersion < 1 {
		return NewError(CategoryValidation, CodeInvalidArguments, "credential active version must be at least 1")
	}
	if c.Type == CredTypeAPIKey && c.HeaderName == "" {
		return NewError(CategoryValidation, CodeInvalidArguments, "api_key credential requires a header name")
	}
	return nil
}

// ImmutableCredentialTypeChange reports RESOURCE_IMMUTABLE when prev and next
// differ. Credential.Type may never change after creation.
func ImmutableCredentialTypeChange(prev, next CredentialType) error {
	if prev != next {
		return NewError(CategoryValidation, CodeResourceImmutable, "credential type cannot be changed")
	}
	return nil
}

// CredentialVersion is one immutable encrypted credential version. AAD is
// "id:version:type"; it is never persisted.
type CredentialVersion struct {
	CredentialID string
	Version      int64
	Ciphertext   []byte
	Nonce        []byte
	CreatedAt    time.Time
}

// CredentialAAD returns the deterministic AAD bound to a version.
func CredentialAAD(credentialID string, version int64, typ CredentialType) []byte {
	return []byte(credentialID + ":" + itoa(version) + ":" + string(typ))
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// AuditActorType is the audit subject kind (audit-event-v0.3.md §1).
type AuditActorType string

const (
	AuditActorAdminUser AuditActorType = "admin_user"
	AuditActorClient    AuditActorType = "client"
	AuditActorSystem    AuditActorType = "system"
	AuditActorAnonymous AuditActorType = "anonymous"
)

// Valid reports whether a is a defined AuditActorType value.
func (a AuditActorType) Valid() bool {
	switch a {
	case AuditActorAdminUser, AuditActorClient, AuditActorSystem, AuditActorAnonymous:
		return true
	default:
		return false
	}
}

// AuditOutcome is the result recorded on an audit event.
type AuditOutcome string

const (
	AuditOutcomeSuccess AuditOutcome = "success"
	AuditOutcomeDenied  AuditOutcome = "denied"
	AuditOutcomeFailure AuditOutcome = "failure"
)

// Valid reports whether o is a defined AuditOutcome value.
func (o AuditOutcome) Valid() bool {
	return o == AuditOutcomeSuccess || o == AuditOutcomeDenied || o == AuditOutcomeFailure
}

// Frozen audit resource types (audit-event-v0.3.md §1).
const (
	AuditResourceAdminUser   = "admin_user"
	AuditResourceRole        = "role"
	AuditResourcePermission  = "permission"
	AuditResourceRoleBinding = "role_binding"
	AuditResourceClient      = "client"
	AuditResourceAPIKey      = "api_key"
	AuditResourceJWTMapping  = "jwt_mapping"
	AuditResourceCredential  = "credential"
	AuditResourceAPIService  = "api_service"
	AuditResourceTool        = "tool"
	AuditResourceToolPolicy  = "tool_policy"
	AuditResourceServer      = "server"
	AuditResourceExecution   = "execution"
	AuditResourceAudit       = "audit"
)

// AuditEvent is one immutable security audit event (REQ-0309). It is
// insert-only: no Update or Delete path exists.
type AuditEvent struct {
	AuditID              string
	OccurredAt           time.Time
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
	UserIdentity         *string
	SourceIP             string
	UserAgent            string
	CorrelationID        string
	Details              map[string]any
}

// AuditDetailsLimits are the frozen limit values (audit-event-v0.3.md §3).
const (
	MaxAuditDetailsKeys   = 16
	MaxAuditDetailsJSON   = 4096
	MaxAuditTextValue     = 512
	MaxAuditUserAgent     = 256
	RateLimitDetailsKeys  = 4
	maxAuditPolicyVersion = int64(1) << 60
)

// AuditActionRateLimitRejected is the only action with exactly four details
// keys (rate-limit-v0.3.md §4).
const AuditActionRateLimitRejected = "ratelimit.rejected"

// auditDetailsAllowlist is the immutable 23-key whitelist.
var auditDetailsAllowlist = map[string]bool{
	"policy_version":        true,
	"confirmation_required": true,
	"tool_id":               true,
	"server_id":             true,
	"execution_id":          true,
	"credential_id":         true,
	"credential_version":    true,
	"credential_type":       true,
	"client_id":             true,
	"mapping_issuer":        true,
	"field_name":            true,
	"confirm_result":        true,
	"reason_detail":         true,
	"subject_key_summary":   true,
	"rate_limit":            true,
	"window_start":          true,
	"retry_after":           true,
	"query_filter_keys":     true,
	"status_from":           true,
	"status_to":             true,
	"tool_version":          true,
	"source":                true,
	"actor_label":           true,
}

// AuditDetailsAllowlist returns a copy of the 23-key allowlist for tests and
// documentation purposes.
func AuditDetailsAllowlist() []string {
	out := make([]string, 0, len(auditDetailsAllowlist))
	for k := range auditDetailsAllowlist {
		out = append(out, k)
	}
	return out
}

// IsAllowedAuditDetailKey reports whether key is in the 23-key allowlist.
func IsAllowedAuditDetailKey(key string) bool {
	_, ok := auditDetailsAllowlist[key]
	return ok
}

// AuditRedactor is the redaction scan hook (platform/redact). It reports
// whether a value contains a value that must never be written. A nil
// redactor is treated as "scan unavailable" and fails closed.
type AuditRedactor interface {
	ContainsSensitive(value string) bool
}

// ValidateAuditDetails applies the frozen validation order of
// audit-event-v0.3.md §3 (V3A2-07):
//
//  1. platform/redact pattern scan,
//  2. unknown allowlist-key rejection,
//  3. per-event <= 16 keys,
//  4. ratelimit.rejected must carry exactly 4 non-empty keys,
//  5. total JSON <= 4096 B and each text value <= 512 B.
//
// No partial event is ever written on failure.
func ValidateAuditDetails(action string, details map[string]any, redactor AuditRedactor) error {
	if redactor == nil {
		return NewError(CategoryInternal, CodeInternal, "audit details redaction scan unavailable")
	}
	// Step 1: redaction scan over every key and string value.
	for key, value := range details {
		if redactor.ContainsSensitive(key) {
			return NewError(CategoryInternal, CodeInternal, "audit details contain a sensitive value")
		}
		if text, ok := value.(string); ok && redactor.ContainsSensitive(text) {
			return NewError(CategoryInternal, CodeInternal, "audit details contain a sensitive value")
		}
	}
	// Step 2: allowlist.
	for key := range details {
		if !IsAllowedAuditDetailKey(key) {
			return NewError(CategoryValidation, CodeInvalidArguments, "audit details contain an unknown key")
		}
	}
	// Step 3: key count.
	if len(details) > MaxAuditDetailsKeys {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit details exceed 16 keys")
	}
	// Step 4: rate-limit exactly four non-empty keys.
	if action == AuditActionRateLimitRejected {
		if len(details) != RateLimitDetailsKeys {
			return NewError(CategoryValidation, CodeInvalidArguments, "ratelimit.rejected requires exactly 4 details keys")
		}
		for key, value := range details {
			if audisEmptyValue(value) {
				return NewError(CategoryValidation, CodeInvalidArguments, "ratelimit.rejected details key "+key+" is empty")
			}
		}
	}
	// Step 5: size limits.
	for key, value := range details {
		if text, ok := value.(string); ok && utf8.RuneCountInString(text) > MaxAuditTextValue {
			return NewError(CategoryValidation, CodeInvalidArguments, "audit details text "+key+" exceeds 512 characters")
		}
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit details are not JSON serializable")
	}
	if len(encoded) > MaxAuditDetailsJSON {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit details exceed 4096 bytes")
	}
	return nil
}

func audisEmptyValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case map[string]any:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	default:
		return false
	}
}

// TruncateAuditUserAgent bounds user_agent to <= 256 characters (V3A-02).
func TruncateAuditUserAgent(ua string) string {
	if utf8.RuneCountInString(ua) <= MaxAuditUserAgent {
		return ua
	}
	runes := []rune(ua)
	return string(runes[:MaxAuditUserAgent])
}

// Validate enforces the insert-only audit invariants: user_identity is always
// nil/N/A in v0.3 and the enumerations are frozen.
func (e AuditEvent) Validate() error {
	if e.AuditID == "" || e.Action == "" || e.ResourceType == "" {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit event requires audit_id, action and resource_type")
	}
	if !e.ActorType.Valid() {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit actor_type must be admin_user, client, system or anonymous")
	}
	if !e.Outcome.Valid() {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit outcome must be success, denied or failure")
	}
	if e.UserIdentity != nil {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit user_identity must be null in v0.3")
	}
	if utf8.RuneCountInString(e.UserAgent) > MaxAuditUserAgent {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit user_agent must be at most 256 characters")
	}
	if e.PolicyVersion != nil && *e.PolicyVersion < MinPolicyVersion {
		return NewError(CategoryValidation, CodeInvalidArguments, "audit policy_version must be at least 1")
	}
	return nil
}

// ProtectLastAdministrator enforces the last-administrator protection: the
// operation is rejected with LAST_ADMIN_PROTECTED when it would remove
// administrator capability from the only remaining Administrator
// (REQ-0304).
func ProtectLastAdministrator(remainingAdministrators int) error {
	if remainingAdministrators <= 1 {
		return NewError(CategoryAuthorization, CodeLastAdminProtected, "operation rejected by administrator protection")
	}
	return nil
}
