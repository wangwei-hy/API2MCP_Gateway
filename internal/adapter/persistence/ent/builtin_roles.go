// 内置角色权限矩阵的兼容入口：单一权威来源已下沉到
// internal/domain/permissions.go（T-V03-09）。

package ent

import "github.com/api2mcp/gateway/internal/domain"

// builtinPermissionMatrix returns the frozen FR-0304-5 matrix.
func builtinPermissionMatrix() map[string][]string {
	out := make(map[string][]string, 5)
	for _, id := range domain.BuiltinRoleIDs() {
		perms, _ := domain.BuiltinRolePermissions(id)
		out[id] = perms
	}
	return out
}
