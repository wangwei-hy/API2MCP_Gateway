// Service 活动凭证绑定（REQ-0303 FR-0303-4、domain-model-v0.3.md §3、
// DD-v0.3.md §3.4、T-V03-11）。
//
// 冻结语义：
//   - 每个 ApiService 至多绑定一个活动 Credential（active_credential_id 可空）；
//   - 绑定时校验 Credential 存在且类型合法；不存在 → 404 语义（管理面
//     Authorization/NOT_FOUND），由 HTTP 层通过 CategoryForFace 分类；
//   - 解绑只清空 active_credential_id，不删除 Credential；
//   - Tool 无法覆盖 Service 的凭证选择；
//   - 删除 Credential 前，仓储的 References 会报告仍绑定它的 Service。

package service

import (
	"context"
	"strings"

	"github.com/api2mcp/gateway/internal/domain"
)

// BindCredentialInput describes one service → credential binding.
type BindCredentialInput struct {
	ServiceID    string
	CredentialID string
}

// BindCredential sets the service's single active credential.
func (u *UseCase) BindCredential(ctx context.Context, in BindCredentialInput) (*domain.ApiService, error) {
	ctx = normalize(ctx)
	if strings.TrimSpace(in.ServiceID) == "" || strings.TrimSpace(in.CredentialID) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "credential_id", "service_id and credential_id are required")
	}
	if u.repos.Credentials == nil {
		return nil, internalError("credential repository is unavailable")
	}
	svc, err := u.repos.Services.Get(ctx, in.ServiceID)
	if err != nil {
		return nil, err
	}
	cred, err := u.repos.Credentials.Get(ctx, in.CredentialID)
	if err != nil {
		return nil, err
	}
	if cred.Status != domain.CredentialStatusActive {
		return nil, fieldError(domain.CodeInvalidArguments, "credential_id", "credential must be active")
	}
	credID := in.CredentialID
	svc.ActiveCredentialID = &credID
	svc.UpdatedAt = u.now().UTC()
	if err := u.repos.Services.UpdateActiveCredential(ctx, svc); err != nil {
		return nil, err
	}
	return svc, nil
}

// UnbindCredential clears the service's active credential without deleting it.
func (u *UseCase) UnbindCredential(ctx context.Context, serviceID string) (*domain.ApiService, error) {
	ctx = normalize(ctx)
	svc, err := u.repos.Services.Get(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	svc.ActiveCredentialID = nil
	svc.UpdatedAt = u.now().UTC()
	if err := u.repos.Services.UpdateActiveCredential(ctx, svc); err != nil {
		return nil, err
	}
	return svc, nil
}
