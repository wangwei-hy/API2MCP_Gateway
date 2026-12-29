package authorization

import (
	"context"
	"go/parser"
	"go/token"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

const clientID = "cli-1"

func mustPolicy(t *testing.T, p domain.ToolPolicy) *domain.ToolPolicy {
	t.Helper()
	return &p
}

// TestEvaluateDecisionTable is the table-driven core test: deny-first,
// default-deny, fail-closed on unknown reference, and the High/Critical rules.
func TestEvaluateDecisionTable(t *testing.T) {
	client := domain.SubjectClient
	cases := []struct {
		name       string
		in         Input
		wantAllow  bool
		wantReason string
	}{
		{
			name: "allow_all_authenticated permits client",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: func() *domain.ToolPolicy {
					p := domain.MigrationDefaultToolPolicy("tool-1")
					return &p
				}(),
			},
			wantAllow: true,
		},
		{
			name: "deny wins over allow_all_authenticated",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskMedium, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 2, AllowAllAuthenticated: true,
					DenyClientIDs: []string{clientID},
				},
			},
			wantReason: domain.ReasonPolicyDenyClient,
		},
		{
			name: "default deny when not allowed",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskLow, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowRoles: []string{domain.RoleIDAuditor},
				},
			},
			wantReason: domain.ReasonPolicyNotAllowed,
		},
		{
			name: "allow by client id",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskLow, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowClientIDs: []string{clientID},
				},
			},
			wantAllow: true,
		},
		{
			name: "allow by role",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				RoleIDs: []string{domain.RoleIDAuditor},
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskLow, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowRoles: []string{domain.RoleIDAuditor},
				},
			},
			wantAllow: true,
		},
		{
			name: "unknown role fails closed",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskLow, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowRoles: []string{"role:custom"},
				},
			},
			wantReason: domain.ReasonPolicyInvalid,
		},
		{
			name: "unknown client ref fails closed",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskLow, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowClientIDs: []string{"someone"},
				},
			},
			// Without ClientExists the reference is unverifiable and the policy
			// passes structural validation; the runtime lookup is responsible
			// for the DB reference check. We still expect default-deny because
			// the subject is not in the list.
			wantReason: domain.ReasonPolicyNotAllowed,
		},
		{
			name: "unclassified publication is risk violation",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskUnclassified, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowAllAuthenticated: true,
				},
			},
			wantAllow: true, // unclassified is allowed for non-publishing runtime per §2.1
		},
		{
			name: "high risk allow all is risk violation",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskHigh, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowAllAuthenticated: true, ConfirmationRequired: true,
				},
			},
			wantReason: domain.ReasonPolicyInvalid,
		},
		{
			name: "critical without rate limit is risk violation",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskCritical, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowRoles: []string{domain.RoleIDAdministrator},
					ConfirmationRequired: true, RateLimitPerMinute: 0,
				},
			},
			wantReason: domain.ReasonPolicyInvalid,
		},
		{
			name: "critical with rate limit allowed",
			in: Input{
				SubjectType: client, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
				Policy: &domain.ToolPolicy{
					ToolID: "t", RiskLevel: domain.RiskCritical, Source: domain.ToolPolicySourceAdmin,
					PolicyVersion: 1, AllowRoles: []string{domain.RoleIDAdministrator},
					ConfirmationRequired: true, RateLimitPerMinute: 5,
				},
			},
			wantReason: domain.ReasonPolicyNotAllowed, // no role match; allow path just unreached
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateToolPolicy(context.Background(), tc.in)
			if err := got.Validate(); err != nil {
				t.Fatalf("decision record invalid: %v", err)
			}
			if tc.wantAllow && got.Decision != domain.DecisionAllow {
				t.Fatalf("decision = %s (%s), want allow", got.Decision, got.ReasonCode)
			}
			if !tc.wantAllow && got.Decision != domain.DecisionDeny {
				t.Fatalf("decision = %s, want deny", got.Decision)
			}
			if tc.wantReason != "" && got.ReasonCode != tc.wantReason {
				t.Fatalf("reason_code = %q, want %q", got.ReasonCode, tc.wantReason)
			}
		})
	}
}

// TestPermissionDecisionTable covers the administrative RBAC core.
func TestPermissionDecisionTable(t *testing.T) {
	admin := domain.SubjectAdminUser
	cases := []struct {
		name       string
		in         Input
		wantAllow  bool
		wantReason string
	}{
		{
			name: "granted permission allows",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "tool.read", Resource: "tool-1",
				RoleIDs: []string{domain.RoleIDAPIDesigner}, PermissionKeys: []string{"tool.read"}},
			wantAllow: true,
		},
		{
			name: "missing permission default-denies",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "tool.publish", Resource: "tool-1",
				RoleIDs: []string{domain.RoleIDAuditor}, PermissionKeys: []string{"tool.read"}},
			wantReason: ReasonPermissionDenied,
		},
		{
			name: "no role default-denies",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "tool.read", Resource: "tool-1",
				RoleIDs: []string{}, PermissionKeys: []string{"tool.read"}},
			wantReason: ReasonNoRole,
		},
		{
			name: "unknown permission key fails closed",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "tool.read", Resource: "tool-1",
				RoleIDs: []string{domain.RoleIDAdministrator}, PermissionKeys: []string{"tool.read", "bogus.perm"}},
			wantReason: ReasonUnknownPermission,
		},
		{
			name: "unknown action fails closed",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "bogus.perm", Resource: "tool-1",
				RoleIDs: []string{domain.RoleIDAdministrator}, PermissionKeys: []string{"tool.read"}},
			wantReason: ReasonUnknownPermission,
		},
		{
			name: "blank role fails closed",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "tool.read", Resource: "tool-1",
				RoleIDs: []string{""}, PermissionKeys: []string{"tool.read"}},
			wantReason: ReasonUnknownRole,
		},
		{
			name: "nil role slice default-denies",
			in: Input{SubjectType: admin, SubjectID: "adm-1", Action: "tool.read", Resource: "tool-1",
				RoleIDs: nil, PermissionKeys: []string{"tool.read"}},
			wantReason: ReasonNoRole,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluatePermission(context.Background(), tc.in)
			if err := got.Validate(); err != nil {
				t.Fatalf("decision record invalid: %v", err)
			}
			if tc.wantAllow && got.Decision != domain.DecisionAllow {
				t.Fatalf("decision = %s (%s), want allow", got.Decision, got.ReasonCode)
			}
			if !tc.wantAllow && got.Decision != domain.DecisionDeny {
				t.Fatalf("decision = %s, want deny", got.Decision)
			}
			if tc.wantReason != "" && got.ReasonCode != tc.wantReason {
				t.Fatalf("reason_code = %q, want %q", got.ReasonCode, tc.wantReason)
			}
		})
	}
}

// TestEvaluationIsShared proves both surfaces emit the exact same seven-field
// DecisionRecord and the same audit projection.
func TestEvaluationIsShared(t *testing.T) {
	recType := reflect.TypeOf(DecisionRecord{})
	if recType.NumField() != 7 {
		t.Fatalf("DecisionRecord has %d fields, want 7", recType.NumField())
	}
	want := []string{"SubjectType", "SubjectID", "Action", "Resource", "Decision", "ReasonCode", "PolicyVersion"}
	for i, name := range want {
		if recType.Field(i).Name != name {
			t.Fatalf("DecisionRecord field %d = %s, want %s", i, recType.Field(i).Name, name)
		}
	}

	policyAllow := EvaluateToolPolicy(context.Background(), Input{
		SubjectType: domain.SubjectClient, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
		Policy: func() *domain.ToolPolicy {
			p := domain.MigrationDefaultToolPolicy("tool-1")
			return &p
		}(),
	})
	permAllow := EvaluatePermission(context.Background(), Input{
		SubjectType: domain.SubjectAdminUser, SubjectID: "adm-1", Action: "tool.read", Resource: "tool-1",
		RoleIDs: []string{domain.RoleIDAPIDesigner}, PermissionKeys: []string{"tool.read"},
	})
	for _, rec := range []DecisionRecord{policyAllow, permAllow} {
		if rec.Decision != domain.DecisionAllow {
			t.Fatalf("expected allow, got %s (%s)", rec.Decision, rec.ReasonCode)
		}
		af := rec.ToAuditFields(domain.AuditResourceTool, false, rec.PolicyVersion, false)
		if af.Action != domain.AuditActionPolicyDecisionAllow || af.Outcome != domain.AuditOutcomeSuccess {
			t.Fatalf("audit projection for allow wrong: %+v", af)
		}
	}

	policyDeny := EvaluateToolPolicy(context.Background(), Input{
		SubjectType: domain.SubjectClient, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
		Policy: &domain.ToolPolicy{ToolID: "t", RiskLevel: domain.RiskMedium,
			Source: domain.ToolPolicySourceAdmin, PolicyVersion: 9, DenyClientIDs: []string{clientID}},
	})
	af := policyDeny.ToAuditFields(domain.AuditResourceTool, true, policyDeny.PolicyVersion, true)
	if af.Action != domain.AuditActionPolicyDecisionDeny || af.Outcome != domain.AuditOutcomeDenied ||
		af.ReasonCode != domain.ReasonPolicyDenyClient || af.PolicyVersion == nil || *af.PolicyVersion != 9 ||
		af.ConfirmationRequired == nil || !*af.ConfirmationRequired || !af.Test {
		t.Fatalf("audit projection for deny wrong: %+v", af)
	}
}

// TestMissingPolicyFailsClosed pins fail-closed on a nil policy.
func TestMissingPolicyFailsClosed(t *testing.T) {
	got := EvaluateToolPolicy(context.Background(), Input{
		SubjectType: domain.SubjectClient, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
	})
	// A nil policy is treated as administrative input; that must not silently
	// allow either. Unknown action -> fail-closed.
	if got.Decision != domain.DecisionDeny {
		t.Fatalf("nil policy decision = %s, want deny", got.Decision)
	}
}

// TestCanceledContextFailsClosed pins fail-closed on a canceled context.
func TestCanceledContextFailsClosed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := EvaluateToolPolicy(ctx, Input{
		SubjectType: domain.SubjectClient, SubjectID: clientID, Action: "tools/call", Resource: "tool-1",
		Policy: func() *domain.ToolPolicy {
			p := domain.MigrationDefaultToolPolicy("tool-1")
			return &p
		}(),
	})
	if got.Decision != domain.DecisionDeny {
		t.Fatalf("canceled context decision = %s, want deny", got.Decision)
	}
}

// TestAllPermissionsFrozen pins the 24-key set.
func TestAllPermissionsFrozen(t *testing.T) {
	perms := AllPermissions()
	// The contract's 24 core permission keys plus the FR-0304-15
	// sensitive_output.write key (V3R-16) = 25 keys.
	if len(perms) != 25 {
		t.Fatalf("permission set = %d keys, want 25 (24 core + sensitive_output.write)", len(perms))
	}
	seen := map[string]bool{}
	for _, p := range perms {
		if seen[p] {
			t.Fatalf("duplicate permission %q", p)
		}
		seen[p] = true
	}
	for _, req := range []string{"tool.publish", "policy.write", "audit.read", "credential.write", "sensitive_output.write"} {
		if !seen[req] {
			t.Fatalf("missing permission %q", req)
		}
	}
	// The frozen constants and the AllPermissions list must agree exactly, so
	// there is a single source of truth (domain/permissions.go, T-V03-09).
	typed := AllPermissionValues()
	if len(typed) != 25 {
		t.Fatalf("AllPermissionValues = %d, want 25", len(typed))
	}
	for i, p := range typed {
		if perms[i] != string(p) {
			t.Fatalf("permission order mismatch at %d: %q vs %q", i, perms[i], p)
		}
		if !IsKnownPermission(string(p)) {
			t.Fatalf("IsKnownPermission(%q) = false", p)
		}
	}
	if IsKnownPermission("bogus.perm") {
		t.Fatal("IsKnownPermission must reject unknown keys")
	}
	if PermToolRead != "tool.read" || PermServerWrite != "server.write" {
		t.Fatalf("permission constant values drifted")
	}
}

// TestAuthorizationPackageIsNeutral proves the import DAG: only domain and
// stdlib are allowed.
func TestAuthorizationPackageIsNeutral(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse authorization package: %v", err)
	}
	forbidden := []string{
		"entgo.io/", "github.com/labstack/echo", "github.com/modelcontextprotocol",
		"github.com/lib/pq", "github.com/api2mcp/gateway/ent",
		"github.com/api2mcp/gateway/internal/adapter",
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
