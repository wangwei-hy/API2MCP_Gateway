// JSON-RPC 信封预校验与网关错误到 wire error 的映射。
// 保证所有错误都携带契约要求的 data.code/data.category，且不回显客户端载荷或 Go 内部类型。
// listChanged 省略即 false，与 SDK 的 omitempty 线形一致（CR-0003）。

// JSON-RPC error mapping for the MCP transport (error-model-v0.1.md §5).
//
// Every outward error keeps the same shape: the JSON-RPC code classifies the
// transport failure, while the stable gateway contract lives in Data as
// {"category","code","message"} (plus "upstream_status" when known). Messages
// are fixed/redacted and never include err.Error().

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/api2mcp/gateway/internal/domain"
)

// errorData is the Data payload carried by every gateway JSON-RPC error. The
// field names are part of the frozen contract and are asserted by T-0105-2.
type errorData struct {
	Category       string `json:"category"`
	Code           string `json:"code"`
	Message        string `json:"message"`
	UpstreamStatus int    `json:"upstream_status,omitempty"`
}

func marshalErrorData(category, code, message string, upstreamStatus int) json.RawMessage {
	payload, err := json.Marshal(errorData{
		Category:       category,
		Code:           code,
		Message:        message,
		UpstreamStatus: upstreamStatus,
	})
	if err != nil {
		// Only plain strings/ints are marshaled, so this is unreachable in
		// practice; an empty RawMessage keeps Data absent.
		return nil
	}
	return payload
}

func newWireError(code int64, category, codeString, message string) *jsonrpc.Error {
	return &jsonrpc.Error{
		Code:    code,
		Message: message,
		Data:    marshalErrorData(category, codeString, message, 0),
	}
}

// toJSONRPCError maps a use-case/executor error to a JSON-RPC wire error.
//
//   - *domain.GatewayError: -32602 for Validation, -32603 otherwise; Message is
//     the already redacted GatewayError.Message and Data carries its Category,
//     Code and optional UpstreamStatus.
//   - context cancellation/deadline: -32603 Internal/INTERNAL.
//   - anything else: -32603 Internal/INTERNAL with a fixed message. The
//     original error text is never concatenated (it may leak internals).
func toJSONRPCError(err error) *jsonrpc.Error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return newWireError(jsonrpc.CodeInternalError, string(domain.CategoryInternal), domain.CodeInternal, "request cancelled")
	}

	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) && gatewayErr != nil {
		code := int64(jsonrpc.CodeInternalError)
		if gatewayErr.Category == domain.CategoryValidation {
			code = jsonrpc.CodeInvalidParams
		}
		return &jsonrpc.Error{
			Code:    code,
			Message: gatewayErr.Message,
			Data: marshalErrorData(
				string(gatewayErr.Category),
				gatewayErr.Code,
				gatewayErr.Message,
				gatewayErr.UpstreamStatus,
			),
		}
	}

	return newWireError(jsonrpc.CodeInternalError, string(domain.CategoryInternal), domain.CodeInternal, "internal error")
}

// rpcErrorObject is the wire form of a JSON-RPC error object. Data is kept as
// json.RawMessage because that is the SDK wire type.
type rpcErrorObject struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type rpcErrorResponse struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id"`
	Error   rpcErrorObject `json:"error"`
}

// writeJSONRPCError writes one JSON-RPC error response with the given HTTP
// status. id is written verbatim (nil becomes JSON null).
func writeJSONRPCError(w http.ResponseWriter, status int, id any, code int, category, codeString, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(rpcErrorResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: rpcErrorObject{
			Code:    int64(code),
			Message: message,
			Data:    marshalErrorData(category, codeString, message, 0),
		},
	})
}
