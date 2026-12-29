// 实现 ports.ToolExecutor：从不可变 Tool Version 的绑定构造上游 GET/POST 请求。
// PathValues 填充占位符，最终 URL 做目的地断言，拒绝绝对 URL、userinfo、越界路径段；
// 请求/响应体有上限，支持超时与取消，错误映射为权威错误码，GET/POST 均不自动重试。

// Package rest implements the REQ-0106 REST adapter, the concrete
// ports.ToolExecutor that turns one ExecutionRequest into one upstream HTTP
// call.
//
// The adapter owns only the transport-facing part of a tools/call: it builds
// the final URL from a trusted BaseURL plus an immutable PathTemplate, fills
// path placeholders with url.PathEscape'd values, maps query/header/body
// bindings, asserts the final destination, performs exactly one request and
// decodes the response. It never retries (ADR-0008), never follows redirects
// (ADR-0006), and never copies inbound client headers (ADR-0005/ADR-0010).
//
// Dependency boundary (module-interfaces-v0.1.md §1.1): this package imports
// only the standard library, internal/domain and internal/application/ports.
// In particular it must never import adapter/mcp, application/toolcall,
// adapter/openapi or platform/config; the composition root maps the startup
// configuration onto Config.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Config is the transport configuration owned by the REST adapter. The
// composition root (T-IMPL-13) maps the validated startup configuration onto
// it; this package deliberately does not import platform/config.
type Config struct {
	// BaseURL is the trusted upstream base URL (must be an absolute http or
	// https URL with a non-empty host).
	BaseURL string
	// ConnectTimeout bounds establishing the TCP/TLS connection.
	ConnectTimeout time.Duration
	// RequestTimeout bounds the whole request, including reading the body.
	RequestTimeout time.Duration
	// MaxResponseBytes bounds the number of response body bytes read.
	MaxResponseBytes int64
}

// Executor is the REQ-0106 ports.ToolExecutor implementation.
//
// It is safe for concurrent use: all fields are read-only after NewExecutor,
// with the single exception of the unexported dialContext hook that tests in
// this package may replace to prove that rejected requests perform no dial.
type Executor struct {
	cfg      Config
	baseHost string
	client   *http.Client

	// dialContext is the transport dial hook. Production always uses a
	// net.Dialer; same-package tests replace it with a recording/blocking
	// dialer to assert zero outbound traffic. It is not an exported API.
	dialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	// v03 carries the injected SSRF dependencies (resolver/dialer/guard). It is
	// nil for v0.2 executors, which keeps the v0.2 behavior byte-identical.
	v03 *v03Options
}

var _ ports.ToolExecutor = (*Executor)(nil)

// NewExecutor validates cfg and assembles the HTTP client.
//
// Invalid assembly input is reported as an Internal/INTERNAL GatewayError
// instead of panicking. The message is fixed and never echoes the configured
// URL or timeout values.
func NewExecutor(cfg Config) (*Executor, error) {
	parsed, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return nil, internalConfigError("invalid base URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return nil, internalConfigError("base URL scheme must be http or https")
	}

	if cfg.ConnectTimeout <= 0 {
		return nil, internalConfigError("connect timeout must be greater than zero")
	}
	if cfg.RequestTimeout <= 0 {
		return nil, internalConfigError("request timeout must be greater than zero")
	}
	if cfg.MaxResponseBytes <= 0 {
		return nil, internalConfigError("maximum response size must be greater than zero")
	}

	executor := &Executor{
		cfg:      cfg,
		baseHost: parsed.Host,
	}
	executor.dialContext = (&net.Dialer{Timeout: cfg.ConnectTimeout}).DialContext

	transport := &http.Transport{
		// Call through the executor field so a same-package test can replace
		// the hook after construction without changing the transport.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return executor.dialContext(ctx, network, addr)
		},
		TLSHandshakeTimeout: cfg.ConnectTimeout,
	}
	executor.client = &http.Client{
		Transport:     transport,
		Timeout:       cfg.RequestTimeout,
		CheckRedirect: checkRedirect,
	}
	return executor, nil
}

// Execute implements ports.ToolExecutor.
//
// Parent-context cancellation is returned as ctx.Err() so callers can use
// errors.Is(err, context.Canceled/DeadlineExceeded). Every other failure is a
// *domain.GatewayError with a fixed, non-sensitive message. At most one
// upstream request is sent, for both GET and POST (ADR-0008).
func (e *Executor) Execute(ctx context.Context, req ports.ExecutionRequest) (ports.ExecutionResult, error) {
	started := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.ExecutionResult{}, err
	}

	if req.Method != http.MethodGet && req.Method != http.MethodPost {
		return ports.ExecutionResult{}, invalidArgumentsError(messageInvalidMethod)
	}

	httpReq, err := e.buildRequest(ctx, req)
	if err != nil {
		return ports.ExecutionResult{}, err
	}

	// v0.3: pre-dial DNS/IP validation and IP pinning (G-09 minimal boundary).
	// The validated IP is the only address actually dialed; Host/SNI stay the
	// original Service host.
	client := e.client
	if e.v03 != nil && e.v03.resolver != nil {
		pinned, err := e.resolveAndValidate(ctx, httpReq.URL.Host)
		if err != nil {
			return ports.ExecutionResult{}, err
		}
		_, port, _ := net.SplitHostPort(httpReq.URL.Host)
		pinnedTransport := &http.Transport{
			DialContext:           e.pinnedDialer(pinned, port),
			TLSHandshakeTimeout:   e.cfg.ConnectTimeout,
			ResponseHeaderTimeout: 0,
		}
		client = &http.Client{Transport: pinnedTransport, Timeout: e.cfg.RequestTimeout, CheckRedirect: checkRedirect}
	}

	resp, err := client.Do(httpReq)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		return ports.ExecutionResult{}, classifyTransportError(ctx, err)
	}

	switch {
	case resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest:
		// Any 3xx is rejected. CheckRedirect returned ErrUseLastResponse, so
		// the client never sent a follow-up request.
		return ports.ExecutionResult{}, redirectNotAllowedError()
	case resp.StatusCode >= http.StatusBadRequest:
		return ports.ExecutionResult{}, upstreamStatusError(resp.StatusCode)
	case resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices:
		return e.readSuccessResponse(ctx, resp, started)
	default:
		return ports.ExecutionResult{}, internalError(messageUnexpectedStatus)
	}
}

// buildRequest constructs the exact upstream http.Request. It is deliberately
// side-effect free: every validation failure happens before client.Do.
func (e *Executor) buildRequest(ctx context.Context, req ports.ExecutionRequest) (*http.Request, error) {
	target, err := expandTarget(req, e.effectiveBaseURL(req.BaseURL))
	if err != nil {
		return nil, err
	}

	parsed, err := url.Parse(target)
	if err != nil {
		return nil, invalidDestinationError()
	}
	if err := e.assertDestination(parsed, req.PathTemplate, req.BaseURL); err != nil {
		return nil, err
	}

	query, err := buildQuery(req.Query)
	if err != nil {
		return nil, err
	}
	if len(query) > 0 {
		parsed.RawQuery = query.Encode()
	}

	headers, err := buildHeaders(req.Headers)
	if err != nil {
		return nil, err
	}

	// v0.3: assert the final URL matches the Service Base URL, then inject the
	// resolved credential. A credential can only reach the Service host. For
	// v0.3 executors the trusted startup configuration is the Service Base
	// URL; a request-supplied BaseURL that diverges from it is rejected
	// before any dial.
	if req.Credential != nil || e.v03 != nil {
		serviceBaseURL := e.effectiveBaseURL(req.BaseURL)
		if e.v03 != nil {
			serviceBaseURL = strings.TrimSpace(e.cfg.BaseURL)
		}
		if err := assertRequestHost(parsed, serviceBaseURL); err != nil {
			return nil, err
		}
	}
	if req.Credential != nil {
		if err := applyCredential(headers, req.Credential); err != nil {
			return nil, err
		}
	}

	var body io.Reader
	if len(req.Body) > 0 {
		payload, marshalErr := json.Marshal(req.Body)
		if marshalErr != nil {
			return nil, invalidArgumentsError(messageInvalidBody)
		}
		body = bytes.NewReader(payload)
		if headers.Get("Content-Type") == "" {
			headers.Set("Content-Type", "application/json")
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.Method, parsed.String(), body)
	if err != nil {
		// The destination was already parsed; construction can still fail on
		// control characters or an invalid method. Method is validated above,
		// so this is a destination problem from the adapter's point of view.
		return nil, invalidDestinationError()
	}
	httpReq.Header = headers
	return httpReq, nil
}

// effectiveBaseURL returns this request's BaseURL, falling back to the
// executor configuration when a v0.1 caller leaves it empty. The fallback
// preserves the v0.1 single-upstream behavior; v0.2 application callers always
// supply the persisted Service BaseURL.
func (e *Executor) effectiveBaseURL(requestBaseURL string) string {
	if requestBaseURL != "" {
		return requestBaseURL
	}
	return strings.TrimSpace(e.cfg.BaseURL)
}

// expandTarget builds BaseURL + PathTemplate after validating that every
// In=path binding has exactly one non-empty value and that no path value can
// smuggle a dot segment through percent-decoding.
func expandTarget(req ports.ExecutionRequest, baseURL string) (string, error) {
	pathBindings := make(map[string]struct{}, len(req.PathBindings))
	for _, binding := range req.PathBindings {
		if binding.In != domain.InPath {
			continue
		}
		if binding.Name == "" {
			return "", invalidArgumentsError(messageInvalidPathValues)
		}
		if _, duplicate := pathBindings[binding.Name]; duplicate {
			return "", invalidArgumentsError(messageInvalidPathValues)
		}
		pathBindings[binding.Name] = struct{}{}
	}

	for name, value := range req.PathValues {
		if _, known := pathBindings[name]; !known {
			return "", invalidArgumentsError(messageInvalidPathValues)
		}
		if value == "" {
			return "", invalidArgumentsError(messageInvalidPathValues)
		}
		if pathValueHasDotSegment(value) {
			return "", invalidDestinationError()
		}
	}
	for name := range pathBindings {
		value, ok := req.PathValues[name]
		if !ok || value == "" {
			return "", invalidArgumentsError(messageInvalidPathValues)
		}
	}

	if pathHasDotSegment(req.PathTemplate) || decodedPathHasDotSegment(req.PathTemplate) {
		return "", invalidDestinationError()
	}

	expanded, ok := replacePathPlaceholders(req.PathTemplate, req.PathValues, pathBindings)
	if !ok {
		return "", invalidArgumentsError(messageInvalidPathValues)
	}
	return baseURL + expanded, nil
}

// replacePathPlaceholders expands "{name}" placeholders with url.PathEscape'd
// values. It fails when a placeholder has no binding, when a binding has no
// placeholder, or when the template contains malformed braces.
func replacePathPlaceholders(template string, values map[string]string, names map[string]struct{}) (string, bool) {
	var builder strings.Builder
	used := make(map[string]struct{}, len(names))

	for i := 0; i < len(template); {
		switch template[i] {
		case '{':
			end := strings.IndexByte(template[i+1:], '}')
			if end < 0 {
				return "", false
			}
			end += i + 1
			name := template[i+1 : end]
			if name == "" || strings.ContainsAny(name, "{}") {
				return "", false
			}
			if _, ok := names[name]; !ok {
				return "", false
			}
			builder.WriteString(url.PathEscape(values[name]))
			used[name] = struct{}{}
			i = end + 1
		case '}':
			return "", false
		default:
			builder.WriteByte(template[i])
			i++
		}
	}

	if len(used) != len(names) {
		return "", false
	}
	return builder.String(), true
}

// assertDestination enforces the AR-02 final-destination contract:
// Scheme ∈ {http,https}, Host exactly equal to the host of this request's
// BaseURL, no userinfo, and no "."/".." path segment in either the template or
// the final URL (escaped and decoded forms).
func (e *Executor) assertDestination(parsed *url.URL, template, requestBaseURL string) error {
	allowedHost, err := e.allowedDestinationHost(requestBaseURL)
	if err != nil {
		return err
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return invalidDestinationError()
	}
	if parsed.Host != allowedHost {
		return invalidDestinationError()
	}
	if parsed.User != nil {
		return invalidDestinationError()
	}
	if parsed.Opaque != "" {
		return invalidDestinationError()
	}
	if pathHasDotSegment(template) || decodedPathHasDotSegment(template) {
		return invalidDestinationError()
	}
	if pathHasDotSegment(parsed.EscapedPath()) || pathHasDotSegment(parsed.Path) {
		return invalidDestinationError()
	}
	return nil
}

// allowedDestinationHost derives the host this request may reach from its
// BaseURL. req.BaseURL is not client input: application/toolcall builds it
// from the persisted Service BaseURL selected through the Tool's immutable
// source Operation/SpecVersion (v0.2), or from the startup base URL (v0.1).
// The path template and path values are appended after that base and cannot
// replace its host. An empty request BaseURL falls back to the executor's
// trusted configuration for v0.1 callers.
func (e *Executor) allowedDestinationHost(requestBaseURL string) (string, error) {
	if requestBaseURL == "" {
		return e.baseHost, nil
	}
	base, err := url.Parse(requestBaseURL)
	if err != nil || !base.IsAbs() || base.Host == "" || base.User != nil {
		return "", invalidDestinationError()
	}
	switch strings.ToLower(base.Scheme) {
	case "http", "https":
	default:
		return "", invalidDestinationError()
	}
	return base.Host, nil
}

// buildQuery converts the In=query bindings into url.Values. Only scalar
// values (string, json.Number, bool, float64) and []any of scalars are
// accepted.
func buildQuery(values map[string]any) (url.Values, error) {
	query := make(url.Values, len(values))
	for name, raw := range values {
		rendered, err := stringifyQueryValue(raw)
		if err != nil {
			return nil, err
		}
		if len(rendered) > 0 {
			query[name] = append(query[name], rendered...)
		}
	}
	return query, nil
}

// stringifyQueryValue renders one query binding. json.Number keeps its exact
// literal; float64 uses the shortest round-trippable decimal form.
func stringifyQueryValue(value any) ([]string, error) {
	if items, ok := value.([]any); ok {
		rendered := make([]string, 0, len(items))
		for _, item := range items {
			scalar, err := stringifyQueryScalar(item)
			if err != nil {
				return nil, err
			}
			rendered = append(rendered, scalar)
		}
		return rendered, nil
	}
	scalar, err := stringifyQueryScalar(value)
	if err != nil {
		return nil, err
	}
	return []string{scalar}, nil
}

// stringifyQueryScalar 把 query 标量按契约字符串化：json.Number 保留
// 原始字面量，其他标量使用标准格式化，不支持的复合类型返回校验错误。
func stringifyQueryScalar(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case json.Number:
		return typed.String(), nil
	case bool:
		return strconv.FormatBool(typed), nil
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), nil
	default:
		return "", invalidArgumentsError(messageInvalidQuery)
	}
}

// buildHeaders copies only the configured In=header bindings. Inbound client
// headers are never available to this function, so they cannot be forwarded.
func buildHeaders(values map[string]string) (http.Header, error) {
	headers := make(http.Header, len(values))
	for name, value := range values {
		if !validHeaderName(name) || !validHeaderValue(value) {
			return nil, invalidArgumentsError(messageInvalidHeader)
		}
		headers.Set(name, value)
	}
	return headers, nil
}

// validHeaderName implements the RFC 7230 token grammar without pulling in a
// third-party dependency.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isTokenChar(name[i]) {
			return false
		}
	}
	return true
}

// isTokenChar 判断字节是否属于 HTTP token 允许字符集，用于 Header 名合法性校验。
func isTokenChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z':
		return true
	case c >= 'A' && c <= 'Z':
		return true
	case c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

// validHeaderValue rejects CR/LF (header injection) and other control bytes.
func validHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == '\r' || c == '\n' || c == 0 || c == 0x7f {
			return false
		}
		if c < 0x20 && c != '\t' {
			return false
		}
	}
	return true
}

// readSuccessResponse enforces the response size limit, treats an empty 2xx
// body as a successful empty result, and decodes a non-empty body only when
// its root is a JSON object.
func (e *Executor) readSuccessResponse(ctx context.Context, resp *http.Response, started time.Time) (ports.ExecutionResult, error) {
	limit := e.cfg.MaxResponseBytes
	if limit < 1<<63-1 {
		limit++
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return ports.ExecutionResult{}, classifyReadError(ctx, err)
	}
	if int64(len(data)) > e.cfg.MaxResponseBytes {
		return ports.ExecutionResult{}, responseTooLargeError()
	}

	duration := elapsedMilliseconds(started)
	if len(data) == 0 {
		return ports.ExecutionResult{
			StatusCode: resp.StatusCode,
			Body:       nil,
			Empty:      true,
			DurationMS: duration,
		}, nil
	}

	var body map[string]any
	if unmarshalErr := json.Unmarshal(data, &body); unmarshalErr != nil || body == nil {
		return ports.ExecutionResult{}, responseDecodeError()
	}
	return ports.ExecutionResult{
		StatusCode: resp.StatusCode,
		Body:       body,
		Empty:      false,
		DurationMS: duration,
	}, nil
}

// classifyTransportError maps a client.Do error to the authoritative upstream
// error codes. Parent-context cancellation wins over every other condition.
func classifyTransportError(parent context.Context, err error) error {
	if ctxErr := parent.Err(); ctxErr != nil {
		return ctxErr
	}

	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" && opErr.Timeout() {
		return connectTimeoutError()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return upstreamTimeoutError()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return upstreamTimeoutError()
	}
	return upstreamConnectFailedError()
}

// classifyReadError maps a body-read failure. Timeouts are UPSTREAM_TIMEOUT;
// parent cancellation is returned unwrapped. The authoritative code set
// (error-model-v0.1.md §3.2) has no dedicated read-failure code and
// UPSTREAM_CONNECT_FAILED means "connection failed", which no longer applies
// once the response headers arrived. Such a non-timeout failure is therefore
// an unexpected internal condition reported as Internal/INTERNAL.
func classifyReadError(parent context.Context, err error) error {
	if ctxErr := parent.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return upstreamTimeoutError()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return upstreamTimeoutError()
	}
	return internalError(messageReadFailed)
}

// elapsedMilliseconds 返回自 start 起的非负耗时毫秒数，供执行结果与日志共用。
func elapsedMilliseconds(start time.Time) int64 {
	elapsed := time.Since(start).Milliseconds()
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

// pathHasDotSegment reports whether p contains a segment that is exactly "."
// or ".." when split on "/" or "\". Empty segments are ignored.
func pathHasDotSegment(p string) bool {
	for _, segment := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// decodedPathHasDotSegment repeatedly percent-decodes p (bounded to avoid
// unbounded work) and checks for a dot segment after each pass. This refuses
// values such as "%2e%2e" and double-encoded "%252e%252e" before they can be
// reinterpreted upstream.
func decodedPathHasDotSegment(p string) bool {
	current := p
	for i := 0; i < 4; i++ {
		if pathHasDotSegment(current) {
			return true
		}
		next, err := url.PathUnescape(current)
		if err != nil || next == current {
			break
		}
		current = next
	}
	return pathHasDotSegment(current)
}

// pathValueHasDotSegment checks both the raw and repeatedly decoded forms of
// one path value. Raw "." and ".." are rejected, as are encoded variants.
func pathValueHasDotSegment(value string) bool {
	return pathHasDotSegment(value) || decodedPathHasDotSegment(value)
}

// Fixed, non-sensitive messages. None of them echo the URL, path values,
// header values, body content or internal error chains.
const (
	messageInvalidMethod      = "unsupported HTTP method: only GET and POST are allowed"
	messageInvalidPathValues  = "path values are missing, empty, or inconsistent with path bindings"
	messageInvalidQuery       = "query values must be scalars or arrays of scalars"
	messageInvalidHeader      = "headers contain an invalid name or value"
	messageInvalidBody        = "request body cannot be encoded as JSON"
	messageInvalidDestination = "the final upstream destination is not allowed"
	messageRedirect           = "upstream redirects are not allowed"
	messageConnectFailed      = "failed to connect to the upstream service"
	messageConnectTimeout     = "upstream connection timed out"
	messageUpstreamTimeout    = "upstream request timed out"
	messageHTTPStatus         = "upstream returned an error status"
	messageResponseTooLarge   = "upstream response exceeds the configured size limit"
	messageDecode             = "upstream response is not a JSON object"
	messageReadFailed         = "failed to read the upstream response"
	messageUnexpectedStatus   = "unexpected upstream response status"
)

func internalConfigError(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  message,
	}
}

func internalError(message string) *domain.GatewayError {
	return internalConfigError(message)
}

func invalidArgumentsError(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  message,
	}
}

func invalidDestinationError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryUpstream,
		Code:     domain.CodeInvalidDestination,
		Message:  messageInvalidDestination,
	}
}

func redirectNotAllowedError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryUpstream,
		Code:     domain.CodeRedirectNotAllowed,
		Message:  messageRedirect,
	}
}

func upstreamConnectFailedError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryUpstream,
		Code:     domain.CodeUpstreamConnectFailed,
		Message:  messageConnectFailed,
	}
}

func connectTimeoutError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryUpstream,
		Code:     domain.CodeConnectTimeout,
		Message:  messageConnectTimeout,
	}
}

func upstreamTimeoutError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryUpstream,
		Code:     domain.CodeUpstreamTimeout,
		Message:  messageUpstreamTimeout,
	}
}

func upstreamStatusError(status int) *domain.GatewayError {
	return &domain.GatewayError{
		Category:       domain.CategoryUpstream,
		Code:           domain.CodeUpstreamHTTPStatus,
		Message:        messageHTTPStatus,
		UpstreamStatus: status,
	}
}

func responseTooLargeError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryUpstream,
		Code:     domain.CodeResponseTooLarge,
		Message:  messageResponseTooLarge,
	}
}

func responseDecodeError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryTransformation,
		Code:     domain.CodeResponseDecode,
		Message:  messageDecode,
	}
}
