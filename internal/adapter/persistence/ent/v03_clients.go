// v0.3 仓储客户端的 Ent 接线与 bundle 组装（T-V03-08/T-V03-10/T-V03-11）。
//
// dbClient 在 uow.go 中定义并只包含 v0.2 实体客户端；v0.3 新增实体客户端与
// 仓储实现集中在本文件，避免改动 uow.go 的既有逻辑。所有仓储共享同一个
// dbClient，因此在 UnitOfWork.Within 内与事务外行为一致。

package ent

import (
	generated "github.com/api2mcp/gateway/ent"
)

// v03Clients groups the v0.3 generated entity clients.
type v03Clients struct {
	adminUser         *generated.AdminUserClient
	adminSession      *generated.AdminSessionClient
	role              *generated.RoleClient
	permission        *generated.PermissionClient
	roleBinding       *generated.RoleBindingClient
	clientIdentity    *generated.ClientIdentityClient
	clientRoleBinding *generated.ClientRoleBindingClient
	clientAPIKey      *generated.ClientApiKeyClient
	clientJWTMapping  *generated.ClientJwtIdentityMappingClient
	toolPolicy        *generated.ToolPolicyClient
	credential        *generated.CredentialClient
	credentialVersion *generated.CredentialVersionClient
}

func v03ClientsFromGenerated(client *generated.Client) v03Clients {
	if client == nil {
		return v03Clients{}
	}
	return v03Clients{
		adminUser:         client.AdminUser,
		adminSession:      client.AdminSession,
		role:              client.Role,
		permission:        client.Permission,
		roleBinding:       client.RoleBinding,
		clientIdentity:    client.ClientIdentity,
		clientRoleBinding: client.ClientRoleBinding,
		clientAPIKey:      client.ClientApiKey,
		clientJWTMapping:  client.ClientJwtIdentityMapping,
		toolPolicy:        client.ToolPolicy,
		credential:        client.Credential,
		credentialVersion: client.CredentialVersion,
	}
}

// v03Repositories bundles the v0.3 repositories over one dbClient.
type v03Repositories struct {
	adminUser        *adminUserRepository
	adminSession     *adminSessionRepository
	role             *roleRepository
	client           *clientRepository
	clientAPIKey     *clientApiKeyRepository
	clientJWTMapping *clientJwtIdentityMappingRepository
	toolPolicy       *toolPolicyRepository
	credential       *credentialRepository
	auditEvent       *auditEventRepository
}

func newV03Repositories(db dbClient) v03Repositories {
	return v03Repositories{
		adminUser:        &adminUserRepository{db: db},
		adminSession:     &adminSessionRepository{db: db},
		role:             &roleRepository{db: db},
		client:           &clientRepository{db: db},
		clientAPIKey:     &clientApiKeyRepository{db: db},
		clientJWTMapping: &clientJwtIdentityMappingRepository{db: db},
		toolPolicy:       &toolPolicyRepository{db: db},
		credential:       &credentialRepository{db: db},
		auditEvent:       &auditEventRepository{db: db},
	}
}
