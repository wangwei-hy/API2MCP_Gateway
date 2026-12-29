// MCP Streamable HTTP 适配层：注册固定协议版本与仅 tools 能力，使用 raw AddTool 保留自校验。
// installMiddleware 在未知 Tool/非法方法到达 SDK 前短路，并按 CR-0005 调用 ReportUnknownTool
// 发射唯一一条 validation 事件；成功与失败路径的三阶段事件由 toolcall.UseCase 负责（CR-0004）。

// Streamable HTTP server for the MCP endpoint (REQ-0105).
//
// The handler is path-independent: the composition root mounts it on
// cfg.MCPEndpoint (module-interfaces-v0.1.md §4.2). All MCP traffic is
// delegated to the official Go SDK, pinned to toolcall.ProtocolVersion with
// only the tools capability advertised. The adapter adds the gateway error
// contract on top of the SDK: raw dynamic-schema tools, an unknown-tool guard,
// an unsupported-method guard, a JSON-RPC envelope validation that runs before
// the SDK decodes the message, a JSON-RPC overflow/malformed-body mapping and
// the fixed capability set (spike-report-v0.1.md §4.4/§4.5/§4.6).
//
// The envelope pre-check exists because the SDK decodes JSON-RPC and
// unmarshals method params before receiving middleware runs: its failures are
// plain-text HTTP 400 responses or JSON-RPC errors with code 0, which would
// bypass the toJSONRPCError mapping and could echo client payloads or Go type
// names. validateEnvelope rejects those messages first, always in the gateway
// error shape.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

// Supported MCP methods (plus the notifications/ prefix) are the only ones the
// gateway accepts. Everything else becomes Validation/MALFORMED_REQUEST.
const (
	methodInitialize = "initialize"
	methodPing       = "ping"
	methodToolsList  = "tools/list"
	methodToolsCall  = "tools/call"

	notificationPrefix = "notifications/"

	// Fixed, payload-free messages for every envelope rejection. They must not
	// include method names, client-supplied values or Go type names.
	malformedRequestMessage  = "malformed JSON-RPC request"
	unsupportedMethodMessage = "unsupported method"

	jsonRPCVersion = "2.0"
)

// Server is the MCP transport adapter. It is immutable after construction and
// safe for concurrent requests; the SDK server is shared read-only.
type Server struct {
	endpoint string
	handler  http.Handler
}

// NewServer builds the MCP handler for endpoint. maxBytes is the request body
// limit (mcp_max_request_bytes).
//
// Invalid wiring (nil use case, empty/relative endpoint, non-positive limit)
// and a failing startup ListTools are reported as Internal/INTERNAL. The
// original error text is never included.
func NewServer(endpoint string, svc toolcall.MCPUseCase, maxBytes int64) (*Server, error) {
	if svc == nil {
		return nil, newInternalError("tool use case is required")
	}
	if endpoint == "" || !strings.HasPrefix(endpoint, "/") {
		return nil, newInternalError("MCP endpoint must be an absolute path")
	}
	if maxBytes <= 0 {
		return nil, newInternalError("MCP max request bytes must be greater than zero")
	}

	tools, err := svc.ListTools(context.Background())
	if err != nil {
		return nil, newInternalError("cannot list tools")
	}

	sdkServer := sdk.NewServer(
		&sdk.Implementation{Name: toolcall.ServerName, Version: toolcall.ServerVersion},
		&sdk.ServerOptions{
			Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{ListChanged: false}},
			SupportedProtocolVersions: []string{toolcall.ProtocolVersion},
		},
	)

	registered := make(map[string]struct{}, len(tools))
	for _, toolView := range tools {
		schema, err := json.Marshal(toolView.InputSchema)
		if err != nil {
			return nil, newInternalError("cannot encode tool input schema")
		}
		registered[toolView.Name] = struct{}{}

		name := toolView.Name
		// Raw AddTool is mandatory: the SDK does not validate dynamic schemas
		// and its typed AddTool reports validation failures as an IsError tool
		// result without data.code (spike-report-v0.1.md §4.5).
		sdkServer.AddTool(
			&sdk.Tool{Name: name, Description: toolView.Description, InputSchema: json.RawMessage(schema)},
			func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				args, err := decodeArguments(req)
				if err != nil {
					return nil, toJSONRPCError(err)
				}
				result, err := svc.Call(ctx, name, args)
				if err != nil {
					return nil, toJSONRPCError(err)
				}
				content := make([]sdk.Content, 0, len(result.Content))
				for _, item := range result.Content {
					content = append(content, &sdk.TextContent{Text: item.Text})
				}
				return &sdk.CallToolResult{Content: content}, nil
			},
		)
	}

	installMiddleware(sdkServer, registered, svc)

	inner := sdk.NewStreamableHTTPHandler(
		func(*http.Request) *sdk.Server { return sdkServer },
		&sdk.StreamableHTTPOptions{JSONResponse: true, MaxRequestBodyBytes: maxBytes},
	)

	server := &Server{endpoint: endpoint}
	server.handler = server.wrap(inner, maxBytes)
	return server, nil
}

// Path reports the configured MCP endpoint path.
func (s *Server) Path() string {
	if s == nil {
		return ""
	}
	return s.endpoint
}

// Handler returns the path-independent MCP HTTP handler.
func (s *Server) Handler() http.Handler {
	if s == nil {
		return http.NotFoundHandler()
	}
	return s.handler
}

// installMiddleware enforces the gateway error contract before the SDK
// dispatcher runs.
//
// Note: the SDK validates the method against its receiving method table before
// calling receiving middleware, so unknown methods are additionally guarded in
// the outer HTTP wrapper; this branch remains as a defensive contract point.
//
// svc is used only to record the validation event for an unknown tool: the
// short-circuit keeps the SDK's native unknown-tool error (which carries no
// data.code) away from clients, so Call never runs and cannot emit it itself
// (CR-0005).
func installMiddleware(server *sdk.Server, registered map[string]struct{}, svc toolcall.MCPUseCase) {
	server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == methodToolsCall {
				call, ok := req.(*sdk.CallToolRequest)
				if !ok || call.Params == nil {
					return next(ctx, method, req)
				}
				if _, known := registered[call.Params.Name]; !known {
					// Exactly one validation event, zero upstream calls
					// (CR-0004 §2.1). Reporting cannot change the envelope
					// below: the method returns nothing and its sink failures
					// are swallowed by the use case.
					svc.ReportUnknownTool(ctx, call.Params.Name)
					// The client-supplied name is not echoed.
					return nil, newWireError(
						jsonrpc.CodeInvalidParams,
						string(domain.CategoryValidation),
						domain.CodeUnknownTool,
						"tool not found",
					)
				}
				return next(ctx, method, req)
			}
			if method == methodToolsList {
				result, err := next(ctx, method, req)
				if err != nil {
					// The SDK rejects an unknown pagination cursor with a bare
					// ErrInvalidParams that carries no data. Map it to the
					// gateway contract so no protocol error lacks data.code.
					var wireErr *jsonrpc.Error
					if errors.As(err, &wireErr) && wireErr.Code == jsonrpc.CodeInvalidParams {
						return nil, newWireError(
							jsonrpc.CodeInvalidParams,
							string(domain.CategoryValidation),
							domain.CodeInvalidArguments,
							"invalid cursor",
						)
					}
				}
				return result, err
			}
			if isSupportedMethod(method) {
				return next(ctx, method, req)
			}
			return nil, newWireError(
				jsonrpc.CodeInvalidRequest,
				string(domain.CategoryValidation),
				domain.CodeMalformedRequest,
				"unsupported method",
			)
		}
	})
}

// isSupportedMethod 列出适配器放行的 JSON-RPC 方法与 notifications 前缀；
// 其余方法在 receiving middleware 中按 MALFORMED_REQUEST 拒绝。
func isSupportedMethod(method string) bool {
	switch method {
	case methodInitialize, methodPing, methodToolsList, methodToolsCall:
		return true
	default:
		return strings.HasPrefix(method, notificationPrefix)
	}
}

// wrap reads the request body once so overflow and malformed JSON can be
// mapped to contract JSON-RPC errors. GET/DELETE session management requests
// normally have an empty body and are never rejected for that.
func (s *Server) wrap(inner http.Handler, maxBytes int64) http.Handler {
	return s.wrapMode(inner, maxBytes, false)
}

func (s *Server) wrapMode(inner http.Handler, maxBytes int64, v03 bool) http.Handler {
	malformedStatus := http.StatusOK
	malformedCode := int64(jsonrpc.CodeParseError)
	envelopeStatus := http.StatusOK
	if v03 {
		malformedStatus = http.StatusBadRequest
		malformedCode = jsonrpc.CodeInvalidRequest
		envelopeStatus = http.StatusBadRequest
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
			_ = r.Body.Close()
			if err != nil {
				writeJSONRPCError(w, malformedStatus, nil, int(malformedCode),
					string(domain.CategoryValidation), domain.CodeMalformedRequest,
					malformedRequestMessage)
				return
			}
			if int64(len(body)) > maxBytes {
				// Do not hand oversized bodies to the SDK: its own limit
				// returns plain-text HTTP 413 without data.code.
				writeJSONRPCError(w, http.StatusRequestEntityTooLarge, nil, jsonrpc.CodeInvalidRequest,
					string(domain.CategoryValidation), domain.CodeRequestTooLarge,
					"request body too large")
				return
			}
			if len(body) == 0 {
				// A POST with an empty body is a malformed JSON-RPC message.
				// The SDK answers it with plain-text HTTP 400, so map it here
				// exactly like a whitespace-only body. GET/DELETE session
				// management requests legitimately have no body and still go
				// to the SDK unchanged.
				if r.Method == http.MethodPost {
					writeJSONRPCError(w, malformedStatus, nil, int(malformedCode),
						string(domain.CategoryValidation), domain.CodeMalformedRequest,
						malformedRequestMessage)
					return
				}
			}
			if len(body) > 0 {
				if !json.Valid(body) {
					writeJSONRPCError(w, malformedStatus, nil, int(malformedCode),
						string(domain.CategoryValidation), domain.CodeMalformedRequest,
						malformedRequestMessage)
					return
				}
				// Envelope validation runs before the SDK: the SDK's decoder
				// reports malformed messages as plain-text HTTP 400 or with
				// code 0, bypassing the gateway error contract.
				if envelopeErr, intercepted := validateEnvelope(body); intercepted {
					if envelopeErr.silent {
						// Unknown notification: acknowledge with an empty 202
						// without echoing the method or reaching the SDK.
						w.WriteHeader(http.StatusAccepted)
						return
					}
					writeJSONRPCError(w, envelopeStatus, envelopeErr.id, jsonrpc.CodeInvalidRequest,
						string(domain.CategoryValidation), domain.CodeMalformedRequest,
						envelopeErr.message)
					return
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		inner.ServeHTTP(w, r)
	})
}

// envelopeError is the outcome of validateEnvelope when a body must not reach
// the SDK. silent acknowledges the message with an empty HTTP 202 (unknown
// notifications); otherwise the wrapper writes a MALFORMED_REQUEST JSON-RPC
// error on HTTP 200 with the echoed id.
type envelopeError struct {
	id      any
	silent  bool
	message string
}

// validateEnvelope inspects one JSON-RPC message before the SDK decodes it.
// The second return value reports whether the message was intercepted; when it
// is false the body is forwarded to the SDK unchanged.
//
// Rejections cover the MCP 2025-06-18 surface: no batch arrays, a "2.0"
// version, a non-empty method, an id limited to string/number/null, request
// params shapes for the supported methods, and unknown notifications. Error
// messages are fixed and never echo the method, client values or Go types.
func validateEnvelope(body []byte) (*envelopeError, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return &envelopeError{message: malformedRequestMessage}, true
	}

	object, ok := value.(map[string]any)
	if !ok {
		// Batches were removed in 2025-06-18 and are rejected explicitly
		// rather than half-supported; any other non-object root is malformed.
		return &envelopeError{message: malformedRequestMessage}, true
	}

	id, hasID, ok := envelopeID(object)
	if !ok {
		return &envelopeError{message: malformedRequestMessage}, true
	}

	version, ok := object["jsonrpc"].(string)
	if !ok || version != jsonRPCVersion {
		return &envelopeError{id: id, message: malformedRequestMessage}, true
	}

	method, ok := object["method"].(string)
	if !ok || method == "" {
		return &envelopeError{id: id, message: malformedRequestMessage}, true
	}

	if !hasID {
		if isKnownClientNotification(method) {
			if !validNotificationParams(object, method) {
				// The SDK reports malformed notification params as plain-text
				// HTTP 400; acknowledge with an empty 202 instead.
				return &envelopeError{silent: true}, true
			}
			return nil, false
		}
		if strings.HasPrefix(method, notificationPrefix) {
			return &envelopeError{silent: true}, true
		}
		// A request method sent as a notification is malformed.
		return &envelopeError{message: malformedRequestMessage}, true
	}

	if strings.HasPrefix(method, notificationPrefix) {
		// Notifications must not carry an id.
		return &envelopeError{id: id, message: malformedRequestMessage}, true
	}
	if !isSupportedMethod(method) {
		return &envelopeError{id: id, message: unsupportedMethodMessage}, true
	}
	if !validParams(object, method) {
		return &envelopeError{id: id, message: malformedRequestMessage}, true
	}
	return nil, false
}

// envelopeID extracts a JSON-RPC id. Absent and null are notifications; string
// ids are echoed on rejection. Numeric ids must be integral and fit in int64,
// otherwise the SDK fails the whole message with a plain-text HTTP 400 (for
// example "1e999"). Boolean, object and array ids are malformed too (ok is
// false).
func envelopeID(object map[string]any) (id any, hasID, ok bool) {
	raw, present := object["id"]
	if !present {
		return nil, false, true
	}
	switch value := raw.(type) {
	case nil:
		return nil, false, true
	case string:
		return value, true, true
	case json.Number:
		if _, err := value.Int64(); err != nil {
			return nil, false, false
		}
		return value, true, true
	default:
		return nil, false, false
	}
}

// validParams checks the params shape for the methods with a defined request
// contract. Unknown methods never reach this function.
//
// Shapes are validated by round-tripping the decoded params into the SDK's own
// exported request types. The SDK still performs the authoritative decode;
// this pre-check only ensures field-type errors (including nested _meta,
// capabilities and clientInfo) become contract errors instead of the SDK's
// code 0 responses that echo Go type names.
func validParams(object map[string]any, method string) bool {
	switch method {
	case methodInitialize:
		params, ok := object["params"].(map[string]any)
		if !ok {
			return false
		}
		return unmarshalParams[sdk.InitializeParams](params)
	case methodToolsCall:
		params, ok := object["params"].(map[string]any)
		if !ok {
			return false
		}
		if !unmarshalParams[sdk.CallToolParamsRaw](params) {
			return false
		}
		name, ok := params["name"].(string)
		if !ok || name == "" {
			return false
		}
		if arguments, present := params["arguments"]; present {
			switch arguments.(type) {
			case nil, map[string]any:
			default:
				return false
			}
		}
		return true
	case methodToolsList:
		return validOptionalParams[sdk.ListToolsParams](object["params"])
	case methodPing:
		return validOptionalParams[sdk.PingParams](object["params"])
	default:
		return true
	}
}

// validNotificationParams checks the params shape of the client notifications
// the SDK understands. A false result is acknowledged with an empty 202 rather
// than forwarded, because the SDK answers malformed params with a plain-text
// HTTP 400.
func validNotificationParams(object map[string]any, method string) bool {
	params := object["params"]
	switch method {
	case notificationPrefix + "initialized":
		return validOptionalParams[sdk.InitializedParams](params)
	case notificationPrefix + "roots/list_changed":
		return validOptionalParams[sdk.RootsListChangedParams](params)
	case notificationPrefix + "cancelled":
		paramsObject, ok := params.(map[string]any)
		if !ok {
			return false
		}
		if !unmarshalParams[sdk.CancelledParams](paramsObject) {
			return false
		}
		requestID, present := paramsObject["requestId"]
		if !present {
			return false
		}
		return isStringOrNumber(requestID)
	case notificationPrefix + "progress":
		paramsObject, ok := params.(map[string]any)
		if !ok {
			return false
		}
		// The SDK decodes progress into float64; the round-trip rejects any
		// non-numeric values (and malformed _meta) without echoing them.
		if !unmarshalParams[sdk.ProgressNotificationParams](paramsObject) {
			return false
		}
		token, present := paramsObject["progressToken"]
		if !present || !isStringOrNumber(token) {
			return false
		}
		_, ok = paramsObject["progress"].(json.Number)
		return ok
	default:
		return false
	}
}

// isStringOrNumber reports whether value is a JSON string or number, the only
// shapes the protocol allows for ids and progress tokens.
func isStringOrNumber(value any) bool {
	switch value.(type) {
	case string, json.Number:
		return true
	default:
		return false
	}
}

// validOptionalParams allows absent/null params and otherwise requires an
// object that unmarshals into T.
func validOptionalParams[T any](params any) bool {
	if params == nil {
		return true
	}
	if _, ok := params.(map[string]any); !ok {
		return false
	}
	return unmarshalParams[T](params)
}

// unmarshalParams reports whether params decodes into T without error.
func unmarshalParams[T any](params any) bool {
	encoded, err := json.Marshal(params)
	if err != nil {
		return false
	}
	var target T
	return json.Unmarshal(encoded, &target) == nil
}

// isKnownClientNotification reports whether method is a client-to-server
// notification the SDK knows how to consume.
func isKnownClientNotification(method string) bool {
	switch method {
	case notificationPrefix + "initialized",
		notificationPrefix + "cancelled",
		notificationPrefix + "progress",
		notificationPrefix + "roots/list_changed":
		return true
	default:
		return false
	}
}

// decodeArguments decodes raw tool arguments with UseNumber so large integer
// literals survive (CR-0002). Empty/null means an empty argument object; a
// non-object root is Validation/INVALID_ARGUMENTS.
func decodeArguments(req *sdk.CallToolRequest) (map[string]any, error) {
	if req == nil || req.Params == nil {
		return nil, invalidArgumentsError()
	}
	raw := bytes.TrimSpace(req.Params.Arguments)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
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

func invalidArgumentsError() *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  "invalid arguments",
	}
}

func newInternalError(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  message,
	}
}
