// v0.1 重定向策略：所有 3xx 一律通过 http.ErrUseLastResponse 拒绝，不跟随到元数据地址或内网目标。

package rest

import "net/http"

// checkRedirect is installed on every Executor's http.Client. It always
// returns http.ErrUseLastResponse, so net/http returns the 3xx response to the
// caller instead of following it. The executor then maps every 3xx to
// Upstream/REDIRECT_NOT_ALLOWED with zero follow-up requests (ADR-0006,
// timeout-cancellation-v0.1.md §4).
//
// It is a separate function so the redirect policy can be unit tested without
// opening a socket.
func checkRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}
