// 冻结的 24 个 v0.3 管理面权限键（REQ-0304 权限矩阵）。
//
// 单一权威来源是 internal/domain/permissions.go（T-V03-09）。本文件只把它
// 暴露为 authorization 的类型化视图，禁止再定义第二份列表。

package authorization

import "github.com/api2mcp/gateway/internal/domain"

// Permission is one frozen v0.3 permission key.
type Permission = domain.Permission

// Permission is defined in domain; re-export the 24 constants.
const (
	PermToolRead             Permission = domain.PermToolRead
	PermToolWrite            Permission = domain.PermToolWrite
	PermToolPublish          Permission = domain.PermToolPublish
	PermToolDisable          Permission = domain.PermToolDisable
	PermToolTest             Permission = domain.PermToolTest
	PermSensitiveOutputWrite Permission = domain.PermSensitiveOutputWrite
	PermPolicyRead           Permission = domain.PermPolicyRead
	PermPolicyWrite          Permission = domain.PermPolicyWrite
	PermCredentialRead       Permission = domain.PermCredentialRead
	PermCredentialWrite      Permission = domain.PermCredentialWrite
	PermClientRead           Permission = domain.PermClientRead
	PermClientWrite          Permission = domain.PermClientWrite
	PermAPIKeyRead           Permission = domain.PermAPIKeyRead
	PermAPIKeyWrite          Permission = domain.PermAPIKeyWrite
	PermJWTMappingRead       Permission = domain.PermJWTMappingRead
	PermJWTMappingWrite      Permission = domain.PermJWTMappingWrite
	PermUserRead             Permission = domain.PermUserRead
	PermUserWrite            Permission = domain.PermUserWrite
	PermRoleRead             Permission = domain.PermRoleRead
	PermRoleWrite            Permission = domain.PermRoleWrite
	PermAuditRead            Permission = domain.PermAuditRead
	PermServiceRead          Permission = domain.PermServiceRead
	PermServiceWrite         Permission = domain.PermServiceWrite
	PermServerRead           Permission = domain.PermServerRead
	PermServerWrite          Permission = domain.PermServerWrite
)

// AllPermissions returns a copy of the 24 frozen permission keys.
func AllPermissions() []string {
	return domain.AllPermissionKeys()
}

// AllPermissionValues returns the typed 24 keys.
func AllPermissionValues() []Permission {
	keys := domain.AllPermissionKeys()
	out := make([]Permission, len(keys))
	for i, k := range keys {
		out[i] = Permission(k)
	}
	return out
}

// IsKnownPermission reports whether key is one of the frozen 24 keys.
func IsKnownPermission(key string) bool {
	return domain.IsKnownPermissionKey(key)
}

// isKnownPermission is the internal alias used by the evaluation core.
func isKnownPermission(key string) bool { return IsKnownPermission(key) }
