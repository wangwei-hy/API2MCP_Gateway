// 24 个 v0.3 权限键与 FR-0304-5 预置角色权限矩阵的单一权威来源
// （REQ-0304 FR-0304-4/5、domain-model-v0.3.md §2、T-V03-09）。
//
// authorization、rbac、migration、ent 仓储与 HTTP 路由表都必须通过本文件读取
// 权限键与内置角色矩阵，禁止再定义第二份列表。

package domain

// Permission is one frozen v0.3 permission key (string-backed).
type Permission = string

// PermToolRead and the other permission keys are the frozen 24-key set.
const (
	PermToolRead             = "tool.read"
	PermToolWrite            = "tool.write"
	PermToolPublish          = "tool.publish"
	PermToolDisable          = "tool.disable"
	PermToolTest             = "tool.test"
	PermSensitiveOutputWrite = "sensitive_output.write"
	PermPolicyRead           = "policy.read"
	PermPolicyWrite          = "policy.write"
	PermCredentialRead       = "credential.read"
	PermCredentialWrite      = "credential.write"
	PermClientRead           = "client.read"
	PermClientWrite          = "client.write"
	PermAPIKeyRead           = "apikey.read"
	PermAPIKeyWrite          = "apikey.write"
	PermJWTMappingRead       = "jwt_mapping.read"
	PermJWTMappingWrite      = "jwt_mapping.write"
	PermUserRead             = "user.read"
	PermUserWrite            = "user.write"
	PermRoleRead             = "role.read"
	PermRoleWrite            = "role.write"
	PermAuditRead            = "audit.read"
	PermServiceRead          = "service.read"
	PermServiceWrite         = "service.write"
	PermServerRead           = "server.read"
	PermServerWrite          = "server.write"
)

// permissionKeys is the immutable ordered 24-key list.
var permissionKeys = []string{
	PermToolRead, PermToolWrite, PermToolPublish, PermToolDisable, PermToolTest,
	PermSensitiveOutputWrite,
	PermPolicyRead, PermPolicyWrite,
	PermCredentialRead, PermCredentialWrite,
	PermClientRead, PermClientWrite,
	PermAPIKeyRead, PermAPIKeyWrite,
	PermJWTMappingRead, PermJWTMappingWrite,
	PermUserRead, PermUserWrite,
	PermRoleRead, PermRoleWrite,
	PermAuditRead,
	PermServiceRead, PermServiceWrite,
	PermServerRead, PermServerWrite,
}

// AllPermissionKeys returns a copy of the frozen 24 permission keys.
func AllPermissionKeys() []string {
	return append([]string(nil), permissionKeys...)
}

// IsKnownPermissionKey reports whether key is one of the frozen 24 keys.
func IsKnownPermissionKey(key string) bool {
	for _, k := range permissionKeys {
		if k == key {
			return true
		}
	}
	return false
}

// builtinRoleMatrix is the FR-0304-5 matrix for the five builtin roles.
//
// Footnote 1: tool.publish/tool.disable for High/Critical Tools is narrowed to
// Security Administrator / Administrator by REQ-0307; the base grants below are
// the Low/Medium capability.
//
// Footnote 2: un-hiding a sensitive output field requires tool.write AND
// sensitive_output.write plus explicit confirmation (FR-0304-15).
var builtinRoleMatrix = map[string][]string{
	RoleIDAdministrator: {
		PermServiceRead, PermServiceWrite, PermToolRead, PermToolWrite, PermToolTest,
		PermToolPublish, PermToolDisable, PermSensitiveOutputWrite,
		PermServerRead, PermServerWrite, PermCredentialRead, PermCredentialWrite,
		PermPolicyRead, PermPolicyWrite, PermUserRead, PermUserWrite,
		PermRoleRead, PermRoleWrite, PermAPIKeyRead, PermAPIKeyWrite,
		PermJWTMappingRead, PermJWTMappingWrite,
		PermAuditRead, PermClientRead, PermClientWrite,
	},
	RoleIDAPIDesigner: {
		PermServiceRead, PermToolRead, PermToolWrite, PermToolTest,
		PermServerRead, PermCredentialRead, PermPolicyRead,
	},
	RoleIDToolPublisher: {
		PermServiceRead, PermToolRead, PermToolTest, PermToolPublish, PermToolDisable,
		PermServerRead, PermPolicyRead,
	},
	RoleIDSecurityAdministrator: {
		PermServiceRead, PermToolRead, PermToolTest, PermToolPublish, PermToolDisable,
		PermSensitiveOutputWrite, PermServerRead, PermCredentialRead, PermCredentialWrite,
		PermPolicyRead, PermPolicyWrite, PermUserRead, PermUserWrite, PermRoleRead, PermRoleWrite,
		PermAPIKeyRead, PermAPIKeyWrite, PermJWTMappingRead, PermJWTMappingWrite,
		PermAuditRead, PermClientRead, PermClientWrite,
	},
	RoleIDAuditor: {
		PermServiceRead, PermToolRead, PermToolTest, PermServerRead, PermPolicyRead, PermAuditRead,
	},
}

// BuiltinRolePermissions returns the frozen permission set of a builtin role.
// The second result is false for an unknown or custom role ID.
func BuiltinRolePermissions(roleID string) ([]string, bool) {
	perms, ok := builtinRoleMatrix[roleID]
	if !ok {
		return nil, false
	}
	return append([]string(nil), perms...), true
}

// BuiltinRoleName returns the display name of a builtin role.
func BuiltinRoleName(roleID string) (string, bool) {
	switch roleID {
	case RoleIDAdministrator:
		return "Administrator", true
	case RoleIDAPIDesigner:
		return "API Designer", true
	case RoleIDToolPublisher:
		return "Tool Publisher", true
	case RoleIDSecurityAdministrator:
		return "Security Administrator", true
	case RoleIDAuditor:
		return "Auditor", true
	default:
		return "", false
	}
}
