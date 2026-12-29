// v0.3 MCP transport surface: HTTP-layer Client authentication, the single
// HTTP/JSON-RPC error contract (mcp-error-v0.3.md §2) and tools/list
// destructiveHint annotations (policy-v0.3.md §4, T-V03-16).
//
// Authentication runs before JSON-RPC parsing, routing and ToolCatalog reads
// so an unauthenticated caller never observes Tool metadata or triggers an
// upstream call. tools/list and tools/call are answered directly at the HTTP
// layer so the per-request Client identity, visibility, policy, rate limit and
// error HTTP status stay exact; initialize and notifications continue through
// the pinned SDK server.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/api2mcp/gateway/internal/application/clientauth"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

const (
	mcpWWWAuthenticate = `Bearer realm="api2mcp", X-API-Key realm="api2mcp"`

	// destructiveWarning is the frozen English prompt required on
	// confirmation_required=true tools (policy-v0.3.md §4).
	destructiveWarning = "Warning: this tool may perform destructive operations. Client confirmation prompts are advisory only; gateway authorization, rate limits and audit always apply."

	codeAuthError       int64 = -32001
	codeRateLimitError  int64 = -32004
	codeCredentialError int64 = -32005
)

// ClientAuthenticator authenticates one MCP request at the HTTP layer.
type ClientAuthenticator interface {
	Authenticate(ctx context.Context, cred clientauth.RequestCredentials) (*clientauth.Identity, error)
}

// V03ServerToolUseCase is the v0.3 runtime contract consumed by the HTTP
// adapter. The concrete implementation in application/toolcall resolves Client
// identity, visibility, policy, rate limiting and credentials.
type V03ServerToolUseCase interface {
	// ListToolsForClient returns the tools visible to the authenticated Client.
	// serviceDisabled reports the single tools/list degeneration where the
	// visible set is empty and every associated Tool belongs to a disabled
	// Service (SERVICE_DISABLED). retryAfterSeconds is non-zero only for a
	// rate-limit rejection.
	ListToolsForClient(ctx context.Context, serverID, method, clientID string, roles []string) (tools []domain.ToolView, destructiveHints map[string]bool, serviceDisabled bool, retryAfterSeconds int, err error)
	// CallForClient executes one tools/call for the authenticated Client.
	CallForClient(ctx context.Context, in toolcall.ServerCallInput, clientID string, roles []string) (toolcall.CallResult, int, error)
}

// NewV03MultiServerServer builds the authenticated, path-routed v0.3 MCP
// handler. A nil dependency is a composition-root error reported as
// Internal/INTERNAL.
func NewV03MultiServerServer(router ServerRouter, uc V03ServerToolUseCase, auth ClientAuthenticator, maxBytes int64) (*Server, error) {
	if router == nil || uc == nil || auth == nil {
		return nil, newInternalError("router, tool use case and client authenticator are required")
	}
	if maxBytes <= 0 {
		return nil, newInternalError("mcp max request bytes must be greater than zero")
	}
	server := &Server{}
	server.handler = server.v03Handler(router, uc, auth, maxBytes)
	return server, nil
}

type v03IdentityKey struct{}
type v03StateKey struct{}

type v03RequestState struct {
	retryAfterSeconds int
}

func v03IdentityFromContext(ctx context.Context) *clientauth.Identity {
	if ctx == nil {
		return nil
	}
	id, _ := ctx.Value(v03IdentityKey{}).(*clientauth.Identity)
	return id
}

func v03StateFromContext(ctx context.Context) *v03RequestState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(v03StateKey{}).(*v03RequestState)
	return state
}

func (s *Server) v03Handler(router ServerRouter, uc V03ServerToolUseCase, auth ClientAuthenticator, maxBytes int64) http.Handler {
	inner := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		return newV03SDKServer()
	}, &sdk.StreamableHTTPOptions{JSONResponse: true, MaxRequestBodyBytes: maxBytes})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := &v03RequestState{}
		identity, err := auth.Authenticate(r.Context(), v03RequestCredentials(r))
		if err != nil {
			writeV03WireError(w, nil, v03WireErrorFrom(err, 0))
			return
		}
		ctx := context.WithValue(r.Context(), v03IdentityKey{}, identity)
		ctx = context.WithValue(ctx, v03StateKey{}, state)
		r = r.WithContext(ctx)
		s.serveV03(w, r, router, uc, identity, state, maxBytes, inner)
	})
}

// newV03SDKServer serves initialize/ping/notifications. tools/list and
// tools/call never reach it; they are answered by serveV03 directly.
func newV03SDKServer() *sdk.Server {
	return sdk.NewServer(
		&sdk.Implementation{Name: toolcall.ServerName, Version: toolcall.ServerVersion},
		&sdk.ServerOptions{
			Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{ListChanged: false}},
			SupportedProtocolVersions: []string{toolcall.ProtocolVersion},
		},
	)
}

func (s *Server) serveV03(w http.ResponseWriter, r *http.Request, router ServerRouter, uc V03ServerToolUseCase, identity *clientauth.Identity, state *v03RequestState, maxBytes int64, inner http.Handler) {
	var body []byte
	if r.Body != nil {
		read, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
		_ = r.Body.Close()
		if err != nil {
			writeV03WireError(w, nil, v03WireErrorFrom(domain.NewError(domain.CategoryValidation, domain.CodeMalformedRequest, malformedRequestMessage), 0))
			return
		}
		if int64(len(read)) > maxBytes {
			writeV03WireError(w, nil, v03WireErrorFrom(domain.NewError(domain.CategoryValidation, domain.CodeRequestTooLarge, "request body too large"), 0))
			return
		}
		body = read
	}
	if len(body) == 0 {
		if r.Method == http.MethodPost {
			writeV03WireError(w, nil, v03WireErrorFrom(domain.NewError(domain.CategoryValidation, domain.CodeMalformedRequest, malformedRequestMessage), 0))
			return
		}
	} else {
		if !json.Valid(body) {
			writeV03WireError(w, nil, v03WireErrorFrom(domain.NewError(domain.CategoryValidation, domain.CodeMalformedRequest, malformedRequestMessage), 0))
			return
		}
		if envelopeErr, intercepted := validateEnvelope(body); intercepted {
			if envelopeErr.silent {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			writeV03WireError(w, rawID(envelopeErr.id), v03WireErrorFrom(domain.NewError(domain.CategoryValidation, domain.CodeMalformedRequest, envelopeErr.message), 0))
			return
		}
		method, id := v03EnvelopeMethodAndID(body)
		switch method {
		case methodToolsList:
			s.handleV03ToolsList(w, r, router, uc, identity, id)
			return
		case methodToolsCall:
			s.handleV03ToolsCall(w, r, router, uc, identity, id, body)
			return
		}
		// initialize/ping: resolve the Server before the SDK so a disabled
		// Server yields the exact 409/-32601/SERVER_DISABLED envelope.
		if len(id) > 0 && !bytes.Equal(bytes.TrimSpace(id), []byte("null")) {
			if _, err := router.Resolve(r.URL.Path); err != nil {
				writeV03WireError(w, id, v03WireErrorFrom(err, 0))
				return
			}
		}
	}
	if body != nil {
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	rw := &v03MCPResponseWriter{ResponseWriter: w, state: state}
	inner.ServeHTTP(rw, r)
	rw.finish()
}

func v03EnvelopeMethodAndID(body []byte) (string, json.RawMessage) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return "", nil
	}
	var method string
	_ = json.Unmarshal(obj["method"], &method)
	return method, obj["id"]
}

func rawID(id any) json.RawMessage {
	if id == nil {
		return nil
	}
	encoded, err := json.Marshal(id)
	if err != nil {
		return nil
	}
	return encoded
}

type v03ToolAnnotations struct {
	DestructiveHint bool `json:"destructiveHint"`
}

type v03ToolDescriptor struct {
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	InputSchema json.RawMessage     `json:"inputSchema"`
	Annotations *v03ToolAnnotations `json:"annotations,omitempty"`
}

type v03Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (s *Server) handleV03ToolsList(w http.ResponseWriter, r *http.Request, router ServerRouter, uc V03ServerToolUseCase, identity *clientauth.Identity, id json.RawMessage) {
	server, err := router.Resolve(r.URL.Path)
	if err != nil {
		writeV03WireError(w, id, v03WireErrorFrom(err, 0))
		return
	}
	tools, hints, serviceDisabled, retryAfter, err := uc.ListToolsForClient(
		r.Context(), server.ID, methodToolsList, identity.ClientID, identity.Roles)
	if err != nil {
		writeV03WireError(w, id, v03WireErrorFrom(err, retryAfter))
		return
	}
	if serviceDisabled && len(tools) == 0 {
		writeV03WireError(w, id, v03WireErrorFrom(domain.NewError(domain.CategoryValidation, domain.CodeServiceDisabled, "api service is disabled"), 0))
		return
	}
	descriptors := make([]v03ToolDescriptor, 0, len(tools))
	for _, toolView := range tools {
		schema, marshalErr := json.Marshal(toolView.InputSchema)
		if marshalErr != nil {
			writeV03WireError(w, id, v03WireErrorFrom(newInternalError("cannot encode tool input schema"), 0))
			return
		}
		hint := hints[toolView.Name]
		description := toolView.Description
		if hint {
			if description != "" {
				description += "\n\n"
			}
			description += destructiveWarning
		}
		descriptors = append(descriptors, v03ToolDescriptor{
			Name:        toolView.Name,
			Description: description,
			InputSchema: schema,
			Annotations: &v03ToolAnnotations{DestructiveHint: hint},
		})
	}
	writeV03Result(w, id, map[string]any{"tools": descriptors})
}

func (s *Server) handleV03ToolsCall(w http.ResponseWriter, r *http.Request, router ServerRouter, uc V03ServerToolUseCase, identity *clientauth.Identity, id json.RawMessage, body []byte) {
	var envelope struct {
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		writeV03WireError(w, id, v03WireErrorFrom(invalidArgumentsError(), 0))
		return
	}
	args, err := decodeV03Arguments(envelope.Params.Arguments)
	if err != nil {
		writeV03WireError(w, id, v03WireErrorFrom(err, 0))
		return
	}
	server, err := router.Resolve(r.URL.Path)
	if err != nil {
		writeV03WireError(w, id, v03WireErrorFrom(err, 0))
		return
	}
	result, retryAfter, err := uc.CallForClient(r.Context(), toolcall.ServerCallInput{
		ServerID: server.ID,
		Name:     envelope.Params.Name,
		Args:     args,
	}, identity.ClientID, identity.Roles)
	if err != nil {
		writeV03WireError(w, id, v03WireErrorFrom(err, retryAfter))
		return
	}
	content := make([]v03Content, 0, len(result.Content))
	for _, item := range result.Content {
		content = append(content, v03Content{Type: item.Type, Text: item.Text})
	}
	writeV03Result(w, id, map[string]any{"content": content})
}

func decodeV03Arguments(raw json.RawMessage) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, invalidArgumentsError()
	}
	if value == nil {
		return nil, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, invalidArgumentsError()
	}
	return object, nil
}

func writeV03Result(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: id, Result: result})
}

func v03RequestCredentials(r *http.Request) clientauth.RequestCredentials {
	cred := clientauth.RequestCredentials{
		SourceIP:      v03SourceIP(r),
		UserAgent:     r.UserAgent(),
		CorrelationID: r.Header.Get("X-Correlation-ID"),
	}
	if key := strings.TrimSpace(r.Header.Get("X-API-Key")); key != "" {
		cred.APIKey = key
	}
	if raw := strings.TrimSpace(r.Header.Get("Authorization")); raw != "" {
		if len(raw) >= 7 && strings.EqualFold(raw[:7], "bearer ") {
			cred.BearerToken = strings.TrimSpace(raw[7:])
		} else if strings.EqualFold(raw, "bearer") {
			cred.BearerToken = ""
		} else {
			cred.BearerToken = raw
		}
	}
	return cred
}

func v03SourceIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// ---- v0.3 error contract ----

type v03WireError struct {
	httpStatus int
	rpcCode    int64
	category   string
	code       string
	message    string
	retryAfter int
}

func v03WireErrorFrom(err error, retryAfter int) v03WireError {
	if err == nil {
		err = domain.NewError(domain.CategoryInternal, domain.CodeInternal, "internal error")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return v03WireError{
			httpStatus: http.StatusInternalServerError,
			rpcCode:    jsonrpc.CodeInternalError,
			category:   string(domain.CategoryInternal),
			code:       domain.CodeInternal,
			message:    "request cancelled",
			retryAfter: retryAfter,
		}
	}
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil {
		category := string(gatewayErr.Category)
		if category == "" {
			if derived, ok := domain.CategoryForFace(domain.FaceMCP, gatewayErr.Code); ok {
				category = string(derived)
			} else {
				category = string(domain.CategoryInternal)
			}
		}
		message := v03FixedMessage(gatewayErr.Code, gatewayErr.Message)
		return v03WireError{
			httpStatus: v03HTTPStatus(gatewayErr.Code, category),
			rpcCode:    v03RPCErrorCode(gatewayErr.Code, category),
			category:   category,
			code:       gatewayErr.Code,
			message:    message,
			retryAfter: retryAfter,
		}
	}
	return v03WireError{
		httpStatus: http.StatusInternalServerError,
		rpcCode:    jsonrpc.CodeInternalError,
		category:   string(domain.CategoryInternal),
		code:       domain.CodeInternal,
		message:    "internal error",
		retryAfter: retryAfter,
	}
}

func v03FixedMessage(code, fallback string) string {
	switch code {
	case domain.CodeAuthRequired:
		return "authentication required"
	case domain.CodeAuthInvalidCredential:
		return "invalid credential"
	case domain.CodeAuthAmbiguousCredential:
		return "multiple credentials supplied"
	case domain.CodeUnknownTool:
		return "tool not found"
	case domain.CodeRateLimitExceeded:
		return "rate limit exceeded; retry later"
	case domain.CodeCredentialUnavailable:
		return "upstream credential is unavailable"
	case domain.CodeServerDisabled:
		return "mcp server is disabled"
	case domain.CodeServiceDisabled:
		return "api service is disabled"
	case domain.CodeMalformedRequest:
		return malformedRequestMessage
	case domain.CodeRequestTooLarge:
		return "request body too large"
	}
	if strings.TrimSpace(fallback) == "" {
		return "internal error"
	}
	return fallback
}

func v03RPCErrorCode(code, category string) int64 {
	switch code {
	case domain.CodeAuthRequired, domain.CodeAuthInvalidCredential, domain.CodeAuthAmbiguousCredential:
		return codeAuthError
	case domain.CodeRateLimitExceeded:
		return codeRateLimitError
	case domain.CodeCredentialUnavailable:
		return codeCredentialError
	case domain.CodeServerDisabled, domain.CodeServiceDisabled:
		return jsonrpc.CodeMethodNotFound
	case domain.CodeMalformedRequest, domain.CodeRequestTooLarge:
		return jsonrpc.CodeInvalidRequest
	case domain.CodeUnknownTool, domain.CodeInvalidArguments:
		return jsonrpc.CodeInvalidParams
	}
	switch domain.ErrorCategory(category) {
	case domain.CategoryValidation:
		return jsonrpc.CodeInvalidParams
	default:
		return jsonrpc.CodeInternalError
	}
}

func v03HTTPStatus(code, category string) int {
	switch code {
	case domain.CodeAuthRequired, domain.CodeAuthInvalidCredential:
		return http.StatusUnauthorized
	case domain.CodeAuthAmbiguousCredential, domain.CodeInvalidArguments, domain.CodeMalformedRequest:
		return http.StatusBadRequest
	case domain.CodeRequestTooLarge:
		return http.StatusRequestEntityTooLarge
	case domain.CodeServerDisabled, domain.CodeServiceDisabled:
		return http.StatusConflict
	case domain.CodeUnknownTool:
		return http.StatusNotFound
	case domain.CodeRateLimitExceeded:
		return http.StatusTooManyRequests
	case domain.CodeCredentialUnavailable:
		return http.StatusBadGateway
	case domain.CodeDatabaseUnavailable:
		return http.StatusServiceUnavailable
	}
	switch domain.ErrorCategory(category) {
	case domain.CategoryAuthentication:
		return http.StatusUnauthorized
	case domain.CategoryAuthorization, domain.CategoryPolicy:
		return http.StatusForbidden
	case domain.CategoryCredential:
		return http.StatusBadGateway
	case domain.CategoryValidation:
		return http.StatusBadRequest
	case domain.CategoryTransformation, domain.CategoryInternal:
		return http.StatusInternalServerError
	default:
		// Upstream errors keep the v0.2 JSON-RPC over HTTP 200 shape.
		return http.StatusOK
	}
}

func writeV03WireError(w http.ResponseWriter, id json.RawMessage, we v03WireError) {
	if we.httpStatus == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", mcpWWWAuthenticate)
	}
	if we.httpStatus == http.StatusTooManyRequests && we.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(we.retryAfter))
	}
	writeJSONRPCError(w, we.httpStatus, id, int(we.rpcCode), we.category, we.code, we.message)
}

// v03MCPResponseWriter maps SDK-produced JSON-RPC errors to the contract HTTP
// status for the initialize/notification path. tools/list and tools/call are
// written directly by serveV03.
type v03MCPResponseWriter struct {
	http.ResponseWriter
	state       *v03RequestState
	status      int
	wroteHeader bool
	committed   bool
}

func (v *v03MCPResponseWriter) WriteHeader(code int) {
	if v.wroteHeader {
		return
	}
	v.wroteHeader = true
	v.status = code
}

func (v *v03MCPResponseWriter) Write(p []byte) (int, error) {
	if !v.committed {
		v.commit(p)
	}
	return v.ResponseWriter.Write(p)
}

func (v *v03MCPResponseWriter) Flush() {
	if !v.committed {
		v.commit(nil)
	}
	if flusher, ok := v.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (v *v03MCPResponseWriter) finish() {
	if !v.committed {
		v.commit(nil)
	}
}

func (v *v03MCPResponseWriter) commit(first []byte) {
	if v.committed {
		return
	}
	status := v.status
	if status == 0 {
		status = http.StatusOK
	}
	if strings.HasPrefix(v.Header().Get("Content-Type"), "text/event-stream") {
		v.ResponseWriter.WriteHeader(status)
		v.committed = true
		return
	}
	if mapped, code := v03StatusFromBody(first); mapped != 0 {
		status = mapped
		if status == http.StatusUnauthorized {
			v.Header().Set("WWW-Authenticate", mcpWWWAuthenticate)
		}
		if code == domain.CodeRateLimitExceeded && v.state != nil && v.state.retryAfterSeconds > 0 {
			v.Header().Set("Retry-After", strconv.Itoa(v.state.retryAfterSeconds))
		}
	}
	v.ResponseWriter.WriteHeader(status)
	v.committed = true
}

func v03StatusFromBody(body []byte) (int, string) {
	if len(body) == 0 {
		return 0, ""
	}
	var payload struct {
		Error *struct {
			Code int64 `json:"code"`
			Data struct {
				Code string `json:"code"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Error == nil {
		return 0, ""
	}
	code := payload.Error.Data.Code
	if code == "" {
		return 0, ""
	}
	category := ""
	if derived, ok := domain.CategoryForFace(domain.FaceMCP, code); ok {
		category = string(derived)
	}
	return v03HTTPStatus(code, category), code
}

var _ V03ServerToolUseCase = (*toolcall.ServerUseCase)(nil)
var _ ClientAuthenticator = (*clientauth.UseCase)(nil)
