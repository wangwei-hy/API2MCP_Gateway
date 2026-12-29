package domain

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fixedRedactor struct {
	sensitive []string
}

func (r fixedRedactor) ContainsSensitive(value string) bool {
	for _, s := range r.sensitive {
		if s != "" && strings.Contains(value, s) {
			return true
		}
	}
	return false
}

// TestV03StructContracts pins every v0.3 entity/value object to the approved
// field set of domain-model-v0.3.md §2.
func TestV03StructContracts(t *testing.T) {
	stringType := reflect.TypeOf("")
	intType := reflect.TypeOf(int(0))
	int64Type := reflect.TypeOf(int64(0))
	boolType := reflect.TypeOf(false)
	timeType := reflect.TypeOf(time.Time{})
	ptrString := reflect.TypeOf((*string)(nil))
	ptrTime := reflect.TypeOf((*time.Time)(nil))
	ptrInt64 := reflect.TypeOf((*int64)(nil))
	ptrBool := reflect.TypeOf((*bool)(nil))
	mapAny := reflect.TypeOf(map[string]any{})
	stringsType := reflect.TypeOf([]string{})
	bytesType := reflect.TypeOf([]byte{})
	adminStatusType := reflect.TypeOf(AdminUserStatus(""))
	apiKeyStatusType := reflect.TypeOf(ClientApiKeyStatus(""))
	riskType := reflect.TypeOf(RiskLevel(""))
	sourceType := reflect.TypeOf(ToolPolicySource(""))
	credTypeType := reflect.TypeOf(CredentialType(""))
	credStatusType := reflect.TypeOf(CredentialStatus(""))
	actorType := reflect.TypeOf(AuditActorType(""))
	outcomeType := reflect.TypeOf(AuditOutcome(""))
	subjectType := reflect.TypeOf(SubjectType(""))
	decisionType := reflect.TypeOf(Decision(""))

	cases := []struct {
		name   string
		typ    reflect.Type
		fields map[string]reflect.Type
	}{
		{
			name: "AdminUser",
			typ:  reflect.TypeOf(AdminUser{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "Username": stringType, "PasswordHash": stringType,
				"Status": adminStatusType, "MustChangePassword": boolType,
				"AuthVersion": int64Type, "FailedLoginCount": intType,
				"LockedUntil": timeType, "CreatedAt": timeType, "UpdatedAt": timeType,
			},
		},
		{
			name: "AdminSession",
			typ:  reflect.TypeOf(AdminSession{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "AdminUserID": stringType, "TokenHash": stringType,
				"CSRFTokenHash": stringType, "AbsoluteExpiresAt": timeType,
				"LastSeenAt": timeType, "IdleExpiresAt": timeType, "Revoked": boolType,
			},
		},
		{
			name: "Role",
			typ:  reflect.TypeOf(Role{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "Name": stringType, "Builtin": boolType,
				"Permissions": stringsType,
			},
		},
		{
			name: "RoleBinding",
			typ:  reflect.TypeOf(RoleBinding{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "UserID": stringType, "RoleID": stringType,
			},
		},
		{
			name: "Client",
			typ:  reflect.TypeOf(Client{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "Name": stringType, "Status": stringType,
				"CreatedAt": timeType, "UpdatedAt": timeType,
			},
		},
		{
			name: "ClientRoleBinding",
			typ:  reflect.TypeOf(ClientRoleBinding{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "ClientID": stringType, "RoleID": stringType,
			},
		},
		{
			name: "ClientApiKey",
			typ:  reflect.TypeOf(ClientApiKey{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "ClientID": stringType, "Name": stringType,
				"Prefix": stringType, "Last4": stringType, "KeyHash": stringType,
				"Status": apiKeyStatusType, "ExpiresAt": ptrTime, "Rotation": intType,
				"FailedCount": intType, "BackoffUntil": timeType,
			},
		},
		{
			name: "ClientJwtIdentityMapping",
			typ:  reflect.TypeOf(ClientJwtIdentityMapping{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "Issuer": stringType, "Subject": stringType,
				"ClientID": stringType, "ConfigName": stringType,
			},
		},
		{
			name: "ToolPolicy",
			typ:  reflect.TypeOf(ToolPolicy{}),
			fields: map[string]reflect.Type{
				"ToolID": stringType, "RiskLevel": riskType,
				"AllowRoles": stringsType, "AllowClientIDs": stringsType,
				"DenyClientIDs": stringsType, "AllowAllAuthenticated": boolType,
				"RateLimitPerMinute": intType, "ConfirmationRequired": boolType,
				"PolicyVersion": int64Type, "Source": sourceType, "UpdatedAt": timeType,
			},
		},
		{
			name: "Credential",
			typ:  reflect.TypeOf(Credential{}),
			fields: map[string]reflect.Type{
				"ID": stringType, "Name": stringType, "Type": credTypeType,
				"HeaderName": stringType, "Status": credStatusType,
				"ActiveVersion": int64Type, "CreatedAt": timeType, "UpdatedAt": timeType,
				"LastUsedAt": timeType,
			},
		},
		{
			name: "CredentialVersion",
			typ:  reflect.TypeOf(CredentialVersion{}),
			fields: map[string]reflect.Type{
				"CredentialID": stringType, "Version": int64Type,
				"Ciphertext": bytesType, "Nonce": bytesType, "CreatedAt": timeType,
			},
		},
		{
			name: "AuditEvent",
			typ:  reflect.TypeOf(AuditEvent{}),
			fields: map[string]reflect.Type{
				"AuditID": stringType, "OccurredAt": timeType,
				"ActorType": actorType, "ActorID": stringType, "Action": stringType,
				"ResourceType": stringType, "ResourceID": stringType,
				"Outcome": outcomeType, "ReasonCode": stringType,
				"PolicyVersion": ptrInt64, "ConfirmationRequired": ptrBool,
				"Test": boolType, "UserIdentity": ptrString,
				"SourceIP": stringType, "UserAgent": stringType,
				"CorrelationID": stringType, "Details": mapAny,
			},
		},
		{
			name: "DecisionRecord",
			typ:  reflect.TypeOf(DecisionRecord{}),
			fields: map[string]reflect.Type{
				"SubjectType": subjectType, "SubjectID": stringType,
				"Action": stringType, "Resource": stringType, "Decision": decisionType,
				"ReasonCode": stringType, "PolicyVersion": int64Type,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := exportedFieldTypes(tc.typ)
			if len(got) != len(tc.fields) {
				t.Fatalf("%s has %d exported fields, want %d: %v", tc.name, len(got), len(tc.fields), fieldNames(got))
			}
			for name, wantType := range tc.fields {
				if got[name] != wantType {
					t.Errorf("%s.%s has type %v, want %v", tc.name, name, got[name], wantType)
				}
			}
		})
	}
}

// TestDecisionRecordHasExactlySevenFields pins the unified decision structure
// (policy-v0.3.md §3, PR-V03-13).
func TestDecisionRecordHasExactlySevenFields(t *testing.T) {
	got := exportedFieldTypes(reflect.TypeOf(DecisionRecord{}))
	want := []string{"SubjectType", "SubjectID", "Action", "Resource", "Decision", "ReasonCode", "PolicyVersion"}
	if len(got) != len(want) {
		t.Fatalf("DecisionRecord has %d fields, want 7: %v", len(got), fieldNames(got))
	}
	for _, name := range want {
		if _, ok := got[name]; !ok {
			t.Fatalf("DecisionRecord missing field %s", name)
		}
	}
}

// TestNoAdminJwtConfigEntity ensures V3A-01 removed the persisted entity.
func TestNoAdminJwtConfigEntity(t *testing.T) {
	for _, file := range []string{"model.go", "model_v03.go", "decision.go", "errors.go"} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == "AdminJwtConfig" {
					t.Fatalf("%s declares the removed AdminJwtConfig entity", file)
				}
			}
		}
	}
}

func TestV03ErrorCategories(t *testing.T) {
	cases := []struct {
		code string
		face CallFace
		want ErrorCategory
	}{
		{CodeAuthRequired, FaceManagement, CategoryAuthentication},
		{CodeAuthRequired, FaceMCP, CategoryAuthentication},
		{CodeAuthInvalidCredential, FaceManagement, CategoryAuthentication},
		{CodeAuthAmbiguousCredential, FaceManagement, CategoryAuthentication},
		{CodePasswordChangeRequired, FaceManagement, CategoryAuthentication},
		{CodeForbidden, FaceManagement, CategoryAuthorization},
		{CodeCSRFInvalid, FaceManagement, CategoryAuthorization},
		{CodeLastAdminProtected, FaceManagement, CategoryAuthorization},
		{CodeSelfEscalationDenied, FaceManagement, CategoryAuthorization},
		{CodePolicyInvalid, FaceManagement, CategoryValidation},
		{CodeRateLimitExceeded, FaceMCP, CategoryPolicy},
		{CodeRateLimitExceeded, FaceManagement, CategoryPolicy},
		{CodeCredentialUnavailable, FaceMCP, CategoryCredential},
		// NOT_FOUND is surface-dependent (CR-V03-0004).
		{CodeNotFound, FaceManagement, CategoryAuthorization},
		{CodeNotFound, FaceMCP, CategoryInternal},
	}
	for _, tc := range cases {
		got, ok := CategoryForFace(tc.face, tc.code)
		if !ok {
			t.Errorf("CategoryForFace(%q,%q) not classified", tc.face, tc.code)
			continue
		}
		if got != tc.want {
			t.Errorf("CategoryForFace(%q,%q) = %q, want %q", tc.face, tc.code, got, tc.want)
		}
	}

	// CategoryOf keeps the MCP-surface default so the v0.2 MCP contract and
	// existing callers stay byte-compatible.
	if got, ok := CategoryOf(CodeNotFound); !ok || got != CategoryInternal {
		t.Fatalf("CategoryOf(%q) = (%q,%v), want (Internal,true)", CodeNotFound, got, ok)
	}
	if _, ok := CategoryForFace(FaceManagement, "NOT_A_CODE"); ok {
		t.Fatal("CategoryForFace must reject unknown codes on any face")
	}
}

func TestV03ErrorCodesWrapAndClassify(t *testing.T) {
	gatewayErr := NewError(CategoryAuthorization, CodeForbidden, "permission denied")
	wrapped := errors.Join(errors.New("outer"), gatewayErr)
	var target *GatewayError
	if !errors.As(wrapped, &target) || target.Code != CodeForbidden {
		t.Fatalf("errors.As failed for wrapped v0.3 error: %v", wrapped)
	}
	if !HasCode(wrapped, CodeForbidden) {
		t.Fatal("HasCode returned false for wrapped FORBIDDEN")
	}
	if !errors.Is(gatewayErr, gatewayErr) {
		t.Fatal("errors.Is failed for identical GatewayError")
	}
	var nilErr *GatewayError
	if errors.Is(nilErr, gatewayErr) {
		t.Fatal("nil GatewayError must not match")
	}
}

func TestToolPolicyValidate(t *testing.T) {
	okClient := func(string) bool { return true }
	unknownClient := func(string) bool { return false }

	valid := []struct {
		name   string
		policy ToolPolicy
		opts   PolicyOptions
	}{
		{
			name: "migration default",
			policy: func() ToolPolicy {
				p := MigrationDefaultToolPolicy("tool-1")
				return p
			}(),
			opts: PolicyOptions{Publishing: true, ClientExists: okClient},
		},
		{
			name: "low risk allow all",
			policy: ToolPolicy{
				ToolID: "t", RiskLevel: RiskLow, Source: ToolPolicySourceAdmin,
				PolicyVersion: 2, AllowAllAuthenticated: true,
			},
			opts: PolicyOptions{Publishing: true, ClientExists: okClient},
		},
		{
			name: "high risk restricted",
			policy: ToolPolicy{
				ToolID: "t", RiskLevel: RiskHigh, Source: ToolPolicySourceAdmin,
				PolicyVersion: 3, AllowRoles: []string{RoleIDAdministrator},
				ConfirmationRequired: true, RateLimitPerMinute: 0,
			},
			opts: PolicyOptions{Publishing: true, ClientExists: okClient},
		},
		{
			name: "critical with rate limit",
			policy: ToolPolicy{
				ToolID: "t", RiskLevel: RiskCritical, Source: ToolPolicySourceAdmin,
				PolicyVersion: 4, AllowClientIDs: []string{"client-1"},
				ConfirmationRequired: true, RateLimitPerMinute: 10,
			},
			opts: PolicyOptions{Publishing: true, ClientExists: okClient},
		},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			if err := tc.policy.Validate(tc.opts); err != nil {
				t.Fatalf("valid policy rejected: %v", err)
			}
		})
	}

	invalid := []struct {
		name   string
		policy ToolPolicy
		opts   PolicyOptions
	}{
		{
			name: "unpublished unclassified allowed for draft",
			policy: ToolPolicy{
				ToolID: "t", RiskLevel: RiskUnclassified, Source: ToolPolicySourceAdmin,
				PolicyVersion: 1,
			},
			opts: PolicyOptions{}, // draft only: passes
		},
	}
	for _, tc := range invalid {
		if err := tc.policy.Validate(tc.opts); err != nil {
			t.Fatalf("draft unclassified policy must be valid: %v", err)
		}
	}

	failures := []struct {
		name   string
		policy ToolPolicy
		opts   PolicyOptions
	}{
		{
			name:   "unknown risk level",
			policy: ToolPolicy{RiskLevel: RiskLevel("low"), Source: ToolPolicySourceAdmin, PolicyVersion: 1},
		},
		{
			name:   "invalid source",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySource("system"), PolicyVersion: 1},
		},
		{
			name:   "policy version zero",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 0},
		},
		{
			name:   "rate limit too high",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1, RateLimitPerMinute: 10001},
		},
		{
			name:   "rate limit negative",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1, RateLimitPerMinute: -1},
		},
		{
			name: "duplicate allow role",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowRoles: []string{RoleIDAdministrator, RoleIDAdministrator}},
		},
		{
			name: "invalid item characters",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowClientIDs: []string{"bad client"}},
		},
		{
			name: "too many items",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				DenyClientIDs: repeatItems(65)},
		},
		{
			name: "unknown role",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowRoles: []string{"role:custom"}},
		},
		{
			name: "unknown client fails closed",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowClientIDs: []string{"client-x"}},
			opts: PolicyOptions{ClientExists: unknownClient},
		},
		{
			name: "client refs unavailable fails closed",
			policy: ToolPolicy{RiskLevel: RiskLow, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				DenyClientIDs: []string{"client-x"}},
			opts: PolicyOptions{ClientExists: nil},
		},
		{
			name: "high risk allow all",
			policy: ToolPolicy{RiskLevel: RiskHigh, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowAllAuthenticated: true, ConfirmationRequired: true},
		},
		{
			name: "high risk without explicit allow",
			policy: ToolPolicy{RiskLevel: RiskHigh, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				ConfirmationRequired: true},
		},
		{
			name: "high risk without confirmation",
			policy: ToolPolicy{RiskLevel: RiskHigh, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowRoles: []string{RoleIDAuditor}},
		},
		{
			name: "critical without rate limit",
			policy: ToolPolicy{RiskLevel: RiskCritical, Source: ToolPolicySourceAdmin, PolicyVersion: 1,
				AllowRoles: []string{RoleIDAdministrator}, ConfirmationRequired: true},
		},
		{
			name:   "publishing unclassified",
			policy: ToolPolicy{RiskLevel: RiskUnclassified, Source: ToolPolicySourceAdmin, PolicyVersion: 1},
			opts:   PolicyOptions{Publishing: true},
		},
	}
	for _, tc := range failures {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			err := tc.policy.Validate(tc.opts)
			if err == nil {
				t.Fatalf("invalid policy accepted: %+v", tc.policy)
			}
			if !HasCode(err, CodePolicyInvalid) {
				t.Fatalf("expected POLICY_INVALID, got %v", err)
			}
		})
	}
}

func repeatItems(n int) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = "c" + strconv.Itoa(i)
	}
	return out
}

func TestMigrationDefaultToolPolicy(t *testing.T) {
	p := MigrationDefaultToolPolicy("tool-1")
	if p.RiskLevel != RiskMedium || !p.AllowAllAuthenticated || p.ConfirmationRequired ||
		p.RateLimitPerMinute != 0 || p.PolicyVersion != 1 || p.Source != ToolPolicySourceMigration {
		t.Fatalf("migration default policy drifted: %+v", p)
	}
	if len(p.AllowRoles) != 0 || len(p.AllowClientIDs) != 0 || len(p.DenyClientIDs) != 0 {
		t.Fatalf("migration default policy must start with empty lists: %+v", p)
	}
}

func TestValidClientJWTConfigName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"default", true},
		{"corp", true},
		{"corp:a-b_1", true},
		{"admin", false},
		{"admintest", false},
		{"Corp", false},
		{"", false},
		{"-bad", false},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("a", 65), false},
		{"bad name", false},
	}
	for _, tc := range cases {
		if got := ValidClientJWTConfigName(tc.name); got != tc.want {
			t.Errorf("ValidClientJWTConfigName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCredentialInvariants(t *testing.T) {
	if err := (Credential{ID: "c", Type: CredTypeAPIKey, Status: CredentialStatusActive,
		HeaderName: "X-Api-Key", ActiveVersion: 1}).Validate(); err != nil {
		t.Fatalf("valid api_key credential rejected: %v", err)
	}
	if err := (Credential{ID: "c", Type: CredTypeBearer, Status: CredentialStatusActive,
		ActiveVersion: 2}).Validate(); err != nil {
		t.Fatalf("valid bearer credential rejected: %v", err)
	}
	if err := (Credential{ID: "c", Type: CredTypeAPIKey, Status: CredentialStatusActive,
		ActiveVersion: 1}).Validate(); err == nil {
		t.Fatal("api_key credential without header must be rejected")
	}
	if err := (Credential{ID: "c", Type: CredentialType("oauth"), Status: CredentialStatusActive,
		ActiveVersion: 1}).Validate(); err == nil {
		t.Fatal("unknown credential type must be rejected")
	}
	if err := ImmutableCredentialTypeChange(CredTypeAPIKey, CredTypeBearer); err == nil ||
		!HasCode(err, CodeResourceImmutable) {
		t.Fatalf("credential type change must be RESOURCE_IMMUTABLE, got %v", err)
	}
	if err := ImmutableCredentialTypeChange(CredTypeBasic, CredTypeBasic); err != nil {
		t.Fatalf("same credential type rejected: %v", err)
	}
	got := string(CredentialAAD("cred-1", 3, CredTypeBearer))
	if got != "cred-1:3:bearer" {
		t.Fatalf("CredentialAAD = %q, want cred-1:3:bearer", got)
	}
}

func TestAuditDetailsValidation(t *testing.T) {
	redactor := fixedRedactor{sensitive: []string{"SENTINEL"}}

	if got := len(AuditDetailsAllowlist()); got != 23 {
		t.Fatalf("audit details allowlist = %d keys, want 23", got)
	}
	for _, key := range []string{"rate_limit", "reason_detail", "actor_label", "query_filter_keys"} {
		if !IsAllowedAuditDetailKey(key) {
			t.Fatalf("allowlist missing %q", key)
		}
	}
	if IsAllowedAuditDetailKey("password") {
		t.Fatal("password must not be an allowed details key")
	}

	t.Run("valid", func(t *testing.T) {
		if err := ValidateAuditDetails("client.authn.success",
			map[string]any{"client_id": "cli-1", "reason_detail": "BAD_CREDENTIAL"}, redactor); err != nil {
			t.Fatalf("valid details rejected: %v", err)
		}
	})
	t.Run("unknown key", func(t *testing.T) {
		if err := ValidateAuditDetails("x", map[string]any{"password": "p"}, redactor); err == nil {
			t.Fatal("unknown details key must be rejected")
		}
	})
	t.Run("sensitive value", func(t *testing.T) {
		err := ValidateAuditDetails("x", map[string]any{"client_id": "SENTINEL_V03"}, redactor)
		if err == nil {
			t.Fatal("sensitive value must be rejected")
		}
	})
	t.Run("redactor unavailable fails closed", func(t *testing.T) {
		if err := ValidateAuditDetails("x", map[string]any{"client_id": "c"}, nil); err == nil {
			t.Fatal("nil redactor must fail closed")
		}
	})
	t.Run("too many keys", func(t *testing.T) {
		details := map[string]any{}
		for i := 0; i < 17; i++ {
			details["tool_id"] = "t"
			details["field_name"] = "f"
			details["status_from"] = "a"
			details["status_to"] = "b"
			details["source"] = "s"
			details["actor_label"] = "l"
			details["tool_version"] = i
			details["server_id"] = "s"
			details["execution_id"] = "e"
			details["credential_id"] = "c"
			details["credential_version"] = i
			details["credential_type"] = "bearer"
			details["client_id"] = "c"
			details["mapping_issuer"] = "m"
			details["confirm_result"] = "ok"
			details["subject_key_summary"] = "s"
			details["policy_version"] = i
		}
		if len(details) != 17 {
			t.Fatalf("test setup produced %d keys", len(details))
		}
		if err := ValidateAuditDetails("x", details, redactor); err == nil {
			t.Fatal("more than 16 keys must be rejected")
		}
	})
	t.Run("text value too long", func(t *testing.T) {
		if err := ValidateAuditDetails("x", map[string]any{"field_name": strings.Repeat("a", 513)}, redactor); err == nil {
			t.Fatal("text value over 512 characters must be rejected")
		}
	})
	t.Run("rate limit exactly four keys", func(t *testing.T) {
		good := map[string]any{
			"rate_limit":   map[string]any{"limit": 10},
			"window_start": "2026-12-24T00:00:00Z",
			"retry_after":  30,
			"client_id":    "cli-1",
		}
		if err := ValidateAuditDetails(AuditActionRateLimitRejected, good, redactor); err != nil {
			t.Fatalf("valid ratelimit details rejected: %v", err)
		}
		missing := map[string]any{"rate_limit": map[string]any{"limit": 10}, "window_start": "t", "retry_after": 30}
		if err := ValidateAuditDetails(AuditActionRateLimitRejected, missing, redactor); err == nil {
			t.Fatal("ratelimit.rejected with 3 keys must be rejected")
		}
		empty := map[string]any{
			"rate_limit":   map[string]any{"limit": 10},
			"window_start": "t",
			"retry_after":  30,
			"client_id":    "",
		}
		if err := ValidateAuditDetails(AuditActionRateLimitRejected, empty, redactor); err == nil {
			t.Fatal("ratelimit.rejected with an empty value must be rejected")
		}
	})
	t.Run("payload too large", func(t *testing.T) {
		if err := ValidateAuditDetails("x", map[string]any{"subject_key_summary": map[string]any{
			"blob": strings.Repeat("b", 5000),
		}}, redactor); err == nil {
			t.Fatal("details JSON over 4096 B must be rejected")
		}
	})
}

func TestAuditEventValidate(t *testing.T) {
	ok := AuditEvent{
		AuditID: "aud-1", Action: "tool.published", ResourceType: AuditResourceTool,
		ActorType: AuditActorAdminUser, ActorID: "adm-1", Outcome: AuditOutcomeSuccess,
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid audit event rejected: %v", err)
	}
	withIdentity := "sub-1"
	bad := []struct {
		name  string
		event AuditEvent
	}{
		{"missing ids", AuditEvent{ActorType: AuditActorClient, Outcome: AuditOutcomeSuccess}},
		{"bad actor type", AuditEvent{AuditID: "a", Action: "x", ResourceType: "tool", ActorType: "user", Outcome: AuditOutcomeSuccess}},
		{"bad outcome", AuditEvent{AuditID: "a", Action: "x", ResourceType: "tool", ActorType: AuditActorClient, Outcome: "ok"}},
		{"user identity set", AuditEvent{AuditID: "a", Action: "x", ResourceType: "tool", ActorType: AuditActorClient, Outcome: AuditOutcomeSuccess, UserIdentity: &withIdentity}},
		{"user agent too long", AuditEvent{AuditID: "a", Action: "x", ResourceType: "tool", ActorType: AuditActorClient, Outcome: AuditOutcomeSuccess, UserAgent: strings.Repeat("a", 257)}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.event.Validate(); err == nil {
				t.Fatalf("invalid audit event accepted: %+v", tc.event)
			}
		})
	}
	if got := TruncateAuditUserAgent(strings.Repeat("a", 300)); len([]rune(got)) != MaxAuditUserAgent {
		t.Fatalf("TruncateAuditUserAgent length = %d, want %d", len([]rune(got)), MaxAuditUserAgent)
	}
}

func TestProtectLastAdministrator(t *testing.T) {
	if err := ProtectLastAdministrator(2); err != nil {
		t.Fatalf("2 administrators must be allowed: %v", err)
	}
	for _, n := range []int{1, 0} {
		err := ProtectLastAdministrator(n)
		if err == nil || !HasCode(err, CodeLastAdminProtected) {
			t.Fatalf("ProtectLastAdministrator(%d) = %v, want LAST_ADMIN_PROTECTED", n, err)
		}
	}
}

func TestDecisionRecordAuditMapping(t *testing.T) {
	allow := DecisionRecord{
		SubjectType: SubjectClient, SubjectID: "cli-1",
		Action: "tools/call", Resource: "tool-1", Decision: DecisionAllow, PolicyVersion: 7,
	}
	if err := allow.Validate(); err != nil {
		t.Fatalf("valid allow decision rejected: %v", err)
	}
	fields := allow.ToAuditFields(AuditResourceTool, false, 7, false)
	if fields.Action != AuditActionPolicyDecisionAllow || fields.Outcome != AuditOutcomeSuccess ||
		fields.ActorType != AuditActorClient || fields.ActorID != "cli-1" ||
		fields.PolicyVersion == nil || *fields.PolicyVersion != 7 ||
		fields.ConfirmationRequired == nil || *fields.ConfirmationRequired {
		t.Fatalf("allow decision audit mapping wrong: %+v", fields)
	}
	if err := (DecisionRecord{SubjectType: SubjectClient, SubjectID: "c", Action: "a",
		Resource: "r", Decision: DecisionAllow, ReasonCode: "X"}).Validate(); err == nil {
		t.Fatal("allow with reason_code must be rejected")
	}
	if err := (DecisionRecord{SubjectType: SubjectClient, SubjectID: "c", Action: "a",
		Resource: "r", Decision: DecisionDeny}).Validate(); err == nil {
		t.Fatal("deny without reason_code must be rejected")
	}

	cases := []struct {
		reason string
		want   string
	}{
		{ReasonPolicyMissing, AuditActionPolicyInvalidDenied},
		{ReasonPolicyInvalid, AuditActionPolicyInvalidDenied},
		{ReasonPolicyRefUnknown, AuditActionPolicyInvalidDenied},
		{ReasonPolicyDenyClient, AuditActionPolicyDecisionDeny},
		{ReasonPolicyNotAllowed, AuditActionPolicyDecisionDeny},
		{ReasonPolicyRiskViolation, AuditActionPolicyDecisionDeny},
		{ReasonRateLimitRejected, AuditActionRateLimitRejected},
	}
	for _, tc := range cases {
		rec := DecisionRecord{
			SubjectType: SubjectClient, SubjectID: "cli-1", Action: "tools/call",
			Resource: "tool-1", Decision: DecisionDeny, ReasonCode: tc.reason, PolicyVersion: 3,
		}
		if err := rec.Validate(); err != nil {
			t.Fatalf("valid deny decision rejected: %v", err)
		}
		if got := rec.AuditAction(); got != tc.want {
			t.Errorf("ReasonCode %s -> action %q, want %q", tc.reason, got, tc.want)
		}
		af := rec.ToAuditFields(AuditResourceTool, true, 3, true)
		if af.Outcome != AuditOutcomeDenied || af.ReasonCode != tc.reason ||
			af.ConfirmationRequired == nil || !*af.ConfirmationRequired || !af.Test {
			t.Errorf("deny audit mapping wrong for %s: %+v", tc.reason, af)
		}
	}
}

// TestDomainPackageImportsAreNeutral proves the dependency DAG: internal/domain
// imports only the standard library (no Ent, Echo, MCP SDK or PostgreSQL).
func TestDomainPackageImportsAreNeutral(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse domain package: %v", err)
	}
	forbidden := []string{
		"entgo.io/", "github.com/labstack/echo", "github.com/modelcontextprotocol",
		"github.com/lib/pq", "github.com/api2mcp/gateway/ent",
		"github.com/api2mcp/gateway/internal/adapter",
		"github.com/api2mcp/gateway/internal/application",
		"github.com/api2mcp/gateway/internal/platform",
	}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, imp := range file.Imports {
				path := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbidden {
					if strings.HasPrefix(path, bad) {
						t.Errorf("%s imports forbidden package %q", fset.Position(imp.Pos()), path)
					}
				}
			}
		}
	}
}
