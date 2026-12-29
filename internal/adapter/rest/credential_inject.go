// v0.3 上游凭证注入、Host 断言与 DNS 解析 IP 引脚
// （REQ-0303 FR-0303-5/6、REQ-0310 §3、DD-v0.3.md §3.4、G-09/U3-ARCH-05、
// T-V03-11 + M3 补强）。
//
// 冻结语义：
//   - 注入凭证前显式断言请求最终 URL 的 Scheme/Host 与所属 Service Base URL
//     一致（userinfo 与 opaque 一律拒绝），不一致则零注入；
//   - 未提供 Credential 时零注入，正常执行；
//   - 执行前解析目标 Host 并拒绝私网/回环/链路本地/云元数据地址，然后用
//     **已校验的解析 IP 直接建连**（IP 引脚），Host/SNI 仍为 Service host；
//   - 3xx 一律不跟随、零凭证泄漏；零重试；不转发入站 Client 凭证。

package rest

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// v03Options carries the injected SSRF dependencies.
type v03Options struct {
	resolver ports.Resolver
	dialer   ports.DialContext
	guard    ports.NetworkGuard
}

// ConfigureV03 installs the v0.3 resolver/dialer/guard on an existing executor.
// A nil resolver keeps the v0.2 behavior (no pre-dial DNS check). A nil dialer
// keeps the platform dialer, in which case the pre-dial IP check still applies
// but the connect address is not pinned.
func (e *Executor) ConfigureV03(cfg ports.NetworkConfig) {
	if e == nil {
		return
	}
	e.v03 = &v03Options{resolver: cfg.Resolver, dialer: cfg.Dialer, guard: cfg.Guard}
}

// assertRequestHost enforces that the final request URL matches the Service Base
// URL's scheme and host and carries no userinfo (M3 hardening).
func assertRequestHost(final *url.URL, serviceBaseURL string) error {
	if final == nil {
		return invalidDestinationError()
	}
	if final.User != nil || final.Opaque != "" {
		return invalidDestinationError()
	}
	base, err := url.Parse(strings.TrimSpace(serviceBaseURL))
	if err != nil || !base.IsAbs() || base.Host == "" || base.User != nil || base.Opaque != "" {
		return invalidDestinationError()
	}
	if !strings.EqualFold(final.Scheme, base.Scheme) {
		return invalidDestinationError()
	}
	if !strings.EqualFold(final.Host, base.Host) {
		return invalidDestinationError()
	}
	return nil
}

// applyCredential injects one resolved credential. Host assertion happens
// before this call, so the credential can only reach the Service host.
func applyCredential(headers http.Header, cred *ports.CredentialInjection) error {
	if cred == nil {
		return nil
	}
	if cred.HeaderName == "" || cred.HeaderValue == "" {
		return credentialUnavailableError()
	}
	if strings.EqualFold(cred.HeaderName, "Host") ||
		strings.EqualFold(cred.HeaderName, "Authorization-Host") {
		return invalidDestinationError()
	}
	headers.Set(cred.HeaderName, cred.HeaderValue)
	return nil
}

// resolveAndValidate performs the pre-dial DNS resolution and rejects private,
// loopback, link-local and cloud-metadata addresses. It returns the pinned IPs.
func (e *Executor) resolveAndValidate(ctx context.Context, hostport string) ([]string, error) {
	if e.v03 == nil || e.v03.resolver == nil {
		return nil, nil
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	if e.v03.guard != nil {
		if err := e.v03.guard.Resolve(ctx, host); err != nil {
			return nil, err
		}
	}
	ips, err := e.v03.resolver.LookupHost(ctx, host)
	if err != nil {
		return nil, domain.NewError(domain.CategoryUpstream, domain.CodeUpstreamConnectFailed,
			"upstream host resolution failed")
	}
	if len(ips) == 0 {
		return nil, domain.NewError(domain.CategoryUpstream, domain.CodeUpstreamConnectFailed,
			"upstream host resolved to no address")
	}
	for _, ip := range ips {
		parsed := net.ParseIP(ip)
		if parsed == nil || isBlockedIP(parsed) {
			return nil, domain.NewError(domain.CategoryUpstream, domain.CodeInvalidDestination,
				"upstream destination resolves to a disallowed address")
		}
	}
	return ips, nil
}

// isBlockedIP rejects loopback, private, link-local, unspecified and cloud
// metadata addresses (v0.3 minimal boundary).
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsPrivate() {
		return true
	}
	if ip.Equal(net.ParseIP("169.254.169.254")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return true
	}
	return false
}

// pinnedDialer rewrites every dial target to one of the pre-validated IPs while
// preserving the original host for Host/SNI. It is installed on the transport
// before client.Do so a DNS rebinding between check and connect cannot redirect
// the request to a blocked address.
func (e *Executor) pinnedDialer(pinned []string, originalPort string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	base := e.dialContext
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if len(pinned) == 0 {
			return base(ctx, network, addr)
		}
		port := originalPort
		if _, p, err := net.SplitHostPort(addr); err == nil && p != "" {
			port = p
		}
		target := net.JoinHostPort(pinned[0], port)
		if e.v03 != nil && e.v03.guard != nil {
			if err := e.v03.guard.Dial(ctx, network, target); err != nil {
				return nil, err
			}
		}
		if e.v03 != nil && e.v03.dialer != nil {
			conn, err := e.v03.dialer.DialContext(ctx, network, target)
			if err != nil {
				return nil, err
			}
			if actual, ok := conn.(net.Conn); ok {
				return actual, nil
			}
			return nil, domain.NewError(domain.CategoryUpstream, domain.CodeUpstreamConnectFailed,
				"upstream dialer did not return a usable connection")
		}
		return base(ctx, network, target)
	}
}

func credentialUnavailableError() *domain.GatewayError {
	return domain.NewError(domain.CategoryCredential, domain.CodeCredentialUnavailable, "upstream credential is unavailable")
}
