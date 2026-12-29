// v0.3 运行期凭证注入接线（REQ-0303 FR-0303-5/6、DD-v0.3.md §3.4、T-V03-11）。
//
// 调用链：Tool → 来源 SpecVersion → 来源 ApiService → ActiveCredentialID →
// 解密活动版本 → 生成 HeaderName/HeaderValue → 放入 ExecutionRequest.Credential。
//
// 冻结语义：
//   - Service 未配置活动 Credential → 不注入、正常执行（V3A2-09）；
//   - 已配置但不可用（禁用/解密失败/AAD 不匹配/版本不存在）→
//     CREDENTIAL_UNAVAILABLE，零上游请求；
//   - Tool 无法覆盖 Service 的凭证选择；历史 credential_ref_id 不参与注入。

package toolcall

import (
	"context"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// CredentialResolver resolves the active credential of one service for runtime
// injection. application/credential.UseCase.Resolve satisfies it.
type CredentialResolver interface {
	Resolve(ctx context.Context, credentialID string, sourceIP, correlationID string) (*ports.CredentialInjection, error)
}

// SetCredentialResolver installs the optional credential resolver. It is a
// method (not a functional option) so the v0.2 constructor signature stays
// unchanged; a nil resolver keeps v0.2 behavior.
func (u *ServerUseCase) SetCredentialResolver(r CredentialResolver) {
	if u == nil {
		return
	}
	u.credentials = r
}

// injectedCredential resolves the credential for a service, if any.
//
// A nil resolver, a nil active credential, or an unavailable credential
// repository all collapse to "no injection" EXCEPT when an active credential is
// configured and resolution fails: that is CREDENTIAL_UNAVAILABLE (fail-closed).
func (u *ServerUseCase) injectedCredential(ctx context.Context, svc *domain.ApiService, correlationID string) (*ports.CredentialInjection, error) {
	if svc == nil || svc.ActiveCredentialID == nil || *svc.ActiveCredentialID == "" {
		return nil, nil
	}
	if u.credentials == nil {
		// An active credential is configured but no resolver is wired: the
		// request cannot be satisfied without a credential, so fail closed.
		return nil, domain.NewError(domain.CategoryCredential, domain.CodeCredentialUnavailable,
			"upstream credential is unavailable")
	}
	return u.credentials.Resolve(ctx, *svc.ActiveCredentialID, "", correlationID)
}
