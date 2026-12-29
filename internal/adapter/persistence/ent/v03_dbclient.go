// v0.3 dbClient 扩展：为管理员/会话/角色/Client/APIKey/映射/策略/凭证引入
// Ent 实体客户端字段与可用性检查（T-V03-08/T-V03-10/T-V03-11）。
//
// 本文件只扩展 dbClient 的 v0.3 字段与拼装函数；uow.go 中的 v0.2 逻辑
// （error 检查、页边界、事务句柄）保持只读。

package ent

// adminErr / clientErr / credentialErr / policyErr / roleErr report whether the
// entity clients a repository needs were configured. A nil client is reported
// as DATABASE_UNAVAILABLE; the adapter never falls back to memory state.

func (db dbClient) adminErr() error {
	if db.adminUser == nil || db.adminSession == nil || db.role == nil ||
		db.permission == nil || db.roleBinding == nil {
		return newDatabaseUnavailableError()
	}
	return nil
}

func (db dbClient) clientErr() error {
	if db.clientIdentity == nil || db.clientRoleBinding == nil || db.clientAPIKey == nil ||
		db.clientJWTMapping == nil || db.role == nil {
		return newDatabaseUnavailableError()
	}
	return nil
}

func (db dbClient) credentialErr() error {
	if db.credential == nil || db.credentialVersion == nil {
		return newDatabaseUnavailableError()
	}
	return nil
}

func (db dbClient) policyErr() error {
	if db.toolPolicy == nil {
		return newDatabaseUnavailableError()
	}
	return nil
}
