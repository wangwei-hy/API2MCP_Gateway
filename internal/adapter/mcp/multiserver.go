// v0.2 Streamable HTTP binding for path-routed MCP Servers. The SDK server is
// rebuilt from current published snapshots on every request so new Servers,
// renamed Endpoints, publishes and disables take effect without a restart.
package mcp

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
)

// ServerToolUseCase is the v0.2 runtime contract consumed by the HTTP adapter.
type ServerToolUseCase interface {
	ListTools(ctx context.Context, serverID string) ([]domain.ToolView, error)
	Call(ctx context.Context, in toolcall.ServerCallInput) (toolcall.CallResult, error)
	ReportUnknownTool(ctx context.Context, name string)
}

// NewMultiServerServer builds a path-independent HTTP handler. Requests are
// resolved by ServerRouter; missing/disabled Servers and unavailable tools are
// mapped to the gateway JSON-RPC error contract before the SDK sees them.
func NewMultiServerServer(router ServerRouter, uc ServerToolUseCase, maxBytes int64) (*Server, error) {
	if router == nil || uc == nil {
		return nil, newInternalError("router and tool use case are required")
	}
	if maxBytes <= 0 {
		return nil, newInternalError("mcp max request bytes must be greater than zero")
	}

	inner := sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		server, err := router.Resolve(r.URL.Path)
		if err != nil {
			return errorServer(err)
		}
		tools, err := uc.ListTools(r.Context(), server.ID)
		if err != nil {
			return errorServer(err)
		}
		return buildServer(tools, server.ID, uc)
	}, &sdk.StreamableHTTPOptions{JSONResponse: true, MaxRequestBodyBytes: maxBytes})

	return &Server{endpoint: "", handler: (&Server{}).wrap(inner, maxBytes)}, nil
}

func buildServer(tools []domain.ToolView, serverID string, uc ServerToolUseCase) *sdk.Server {
	sdkServer := sdk.NewServer(
		&sdk.Implementation{Name: toolcall.ServerName, Version: toolcall.ServerVersion},
		&sdk.ServerOptions{
			Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{ListChanged: false}},
			SupportedProtocolVersions: []string{toolcall.ProtocolVersion},
		},
	)
	registered := make(map[string]struct{}, len(tools))
	for _, toolView := range tools {
		encoded, err := json.Marshal(toolView.InputSchema)
		if err != nil {
			return errorServer(newInternalError("cannot encode tool input schema"))
		}
		name := toolView.Name
		registered[name] = struct{}{}
		sdkServer.AddTool(
			&sdk.Tool{Name: name, Description: toolView.Description, InputSchema: json.RawMessage(encoded)},
			func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				args, err := decodeArguments(req)
				if err != nil {
					return nil, toJSONRPCError(err)
				}
				result, err := uc.Call(ctx, toolcall.ServerCallInput{
					ServerID: serverID,
					Name:     name,
					Args:     args,
				})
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
	installServerMiddleware(sdkServer, registered, uc)
	return sdkServer
}

// installServerMiddleware short-circuits unknown Tool names before SDK
// dispatch. v0.1 uses installMiddleware for the same guarantee; the v0.2
// variant calls ReportUnknownTool so the single validation event is preserved
// (CR-0005) while the dynamic tool set is resolved per request.
func installServerMiddleware(server *sdk.Server, registered map[string]struct{}, uc ServerToolUseCase) {
	server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == methodToolsCall {
				call, ok := req.(*sdk.CallToolRequest)
				if !ok || call.Params == nil {
					return next(ctx, method, req)
				}
				if _, known := registered[call.Params.Name]; !known {
					uc.ReportUnknownTool(ctx, call.Params.Name)
					return nil, newWireError(
						jsonrpc.CodeInvalidParams,
						string(domain.CategoryValidation),
						domain.CodeUnknownTool,
						"tool not found",
					)
				}
				return next(ctx, method, req)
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

// errorServer maps a routing or tool-listing failure into a JSON-RPC error
// with a data.code instead of letting the SDK emit a bare transport error.
func errorServer(err error) *sdk.Server {
	sdkServer := sdk.NewServer(
		&sdk.Implementation{Name: toolcall.ServerName, Version: toolcall.ServerVersion},
		&sdk.ServerOptions{
			Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{ListChanged: false}},
			SupportedProtocolVersions: []string{toolcall.ProtocolVersion},
		},
	)
	sdkServer.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			return nil, toJSONRPCError(err)
		}
	})
	return sdkServer
}
