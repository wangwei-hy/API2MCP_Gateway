// 基于官方 Go MCP SDK 的真实 Client 示例：依次执行 initialize、tools/list 与可选 tools/call。
// 负责 -url/-tool/-args/-timeout 参数解析、分页读取工具列表与结果打印；
// MaxRetries=-1 关闭 SDK 重试；注释中保留 Windows PowerShell 5.1 的引号写法说明。

// Command mcp-client is a minimal real MCP client for the API2MCP Gateway.
//
// It connects to the gateway's Streamable HTTP endpoint, completes initialize,
// lists the advertised tools and optionally calls one tool (T-IMPL-14,
// PRD 2.6; T-0105-3/T-0105-4 reuse). The client pins the frozen protocol
// version 2025-06-18 instead of relying on the SDK's newest-version fallback
// (docs/plan/spike-report-v0.1.md §4.1).
//
// The example never sends an Authorization header and never forwards client
// credentials to the upstream: the gateway owns upstream credentials by design.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultEndpoint = "http://127.0.0.1:8080/mcp"

	// protocolVersion is the frozen v0.1 contract value (T-0105-1). It must
	// match the gateway's supported protocol version.
	protocolVersion = "2025-06-18"

	clientName    = "api2mcp-example-client"
	clientVersion = "v0.1"

	// codeConnectionClosed is the SDK transport error code returned when the
	// endpoint cannot be reached. It has no exported constant in SDK v1.9.0.
	codeConnectionClosed = -32005

	// maxListPages bounds tools/list pagination so a broken server cannot
	// keep the client looping.
	maxListPages = 100
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-client: %s\n", describe(err))
		os.Exit(1)
	}
}

// run 解析命令行参数、完成 MCP 握手、列出工具并按需调用一次；
// 返回的错误由 main 打印并映射为退出码 1。
func run() error {
	endpoint := flag.String("url", defaultEndpoint, "gateway MCP Streamable HTTP endpoint")
	tool := flag.String("tool", "", "tool name to call; empty lists tools only")
	rawArgs := flag.String("args", "{}", "tool arguments as a JSON object")
	timeout := flag.Duration("timeout", 10*time.Second, "overall timeout for connect, list and call")
	flag.Parse()

	if err := validateEndpoint(*endpoint); err != nil {
		return err
	}
	if *timeout <= 0 {
		return fmt.Errorf("-timeout must be greater than zero, got %s", *timeout)
	}
	args, err := parseArguments(*rawArgs)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	httpClient := &http.Client{Timeout: *timeout}
	client := mcp.NewClient(&mcp.Implementation{
		Name:    clientName,
		Version: clientVersion,
	}, nil)

	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             *endpoint,
		HTTPClient:           httpClient,
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, &mcp.ClientSessionOptions{ProtocolVersion: protocolVersion})
	if err != nil {
		return fmt.Errorf("connect to %s: %w", *endpoint, err)
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "mcp-client: closing session: %v\n", closeErr)
		}
	}()

	printHandshake(session)

	tools, err := listAllTools(ctx, session)
	if err != nil {
		return err
	}
	printTools(tools)

	if *tool == "" {
		return nil
	}

	encodedArgs, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("encode -args: %w", err)
	}
	fmt.Printf("\ncalling %q with arguments %s\n", *tool, encodedArgs)

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: *tool, Arguments: args})
	if err != nil {
		return fmt.Errorf("tools/call %q: %w", *tool, err)
	}
	if result.IsError {
		fmt.Fprintln(os.Stderr, "mcp-client: tools/call returned a tool error result")
	}
	printContent(result)
	return nil
}

// validateEndpoint rejects endpoints that are not absolute http(s) URLs or
// that embed credentials (credentials must never be passed through this
// example).
func validateEndpoint(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("-url is not a valid URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("-url must use http or https, got %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return errors.New("-url must include a host")
	}
	if parsed.User != nil {
		return errors.New("-url must not embed credentials")
	}
	return nil
}

// parseArguments decodes -args as exactly one JSON object. Numbers keep their
// literal form (json.Number) so integer arguments do not lose precision.
func parseArguments(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}, nil
	}

	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("-args is not valid JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("-args must contain exactly one JSON object")
	}
	if value == nil {
		return map[string]any{}, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("-args must be a JSON object")
	}
	return object, nil
}

// printHandshake 打印服务端声明的协议版本与 serverInfo，用于确认互通基线。
func printHandshake(session *mcp.ClientSession) {
	info := session.InitializeResult()
	if info == nil {
		fmt.Println("initialize: no result returned")
		return
	}
	server := "unknown"
	if info.ServerInfo != nil {
		server = fmt.Sprintf("%s/%s", info.ServerInfo.Name, info.ServerInfo.Version)
	}
	fmt.Printf("initialize: protocol=%s server=%s\n", info.ProtocolVersion, server)
}

// listAllTools 按 nextCursor 分页读取全部 Tool，最多 100 页以防无限循环。
func listAllTools(ctx context.Context, session *mcp.ClientSession) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	cursor := ""
	for page := 0; page < maxListPages; page++ {
		result, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		if result == nil {
			return tools, nil
		}
		tools = append(tools, result.Tools...)
		if result.NextCursor == "" || result.NextCursor == cursor {
			return tools, nil
		}
		cursor = result.NextCursor
	}
	return nil, fmt.Errorf("tools/list: exceeded %d pages", maxListPages)
}

// printTools 以稳定顺序打印工具名称与描述。
func printTools(tools []*mcp.Tool) {
	fmt.Printf("tools (%d):\n", len(tools))
	for _, tool := range tools {
		description := strings.TrimSpace(tool.Description)
		if description == "" {
			description = "(no description)"
		}
		fmt.Printf("  - %s: %s\n", tool.Name, description)
	}
}

// printContent 逐项打印 tools/call 返回的 content；text 原样输出，其他类型输出 JSON 编码。
func printContent(result *mcp.CallToolResult) {
	if result == nil || len(result.Content) == 0 {
		fmt.Println("(empty content)")
		return
	}
	for index, item := range result.Content {
		text, ok := item.(*mcp.TextContent)
		if ok {
			fmt.Printf("[%d] text: %s\n", index, text.Text)
			continue
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			fmt.Printf("[%d] %T (cannot encode: %v)\n", index, item, err)
			continue
		}
		fmt.Printf("[%d] %T: %s\n", index, item, encoded)
	}
}

// describe renders an error with the gateway contract details when the error
// is a JSON-RPC error: data.code/data.category/data.upstream_status help
// distinguish UNKNOWN_TOOL, INVALID_ARGUMENTS, UPSTREAM_HTTP_STATUS and so on.
// Unreachable endpoints get an actionable hint instead of a bare transport
// code.
func describe(err error) string {
	var wireErr *jsonrpc.Error
	if !errors.As(err, &wireErr) {
		return err.Error()
	}

	details := fmt.Sprintf("jsonrpc code=%d", wireErr.Code)
	if len(wireErr.Data) > 0 {
		var data struct {
			Category       string `json:"category"`
			Code           string `json:"code"`
			Message        string `json:"message"`
			UpstreamStatus int    `json:"upstream_status"`
		}
		if json.Unmarshal(wireErr.Data, &data) == nil {
			if data.Code != "" {
				details += " data.code=" + data.Code
			}
			if data.Category != "" {
				details += " data.category=" + data.Category
			}
			if data.UpstreamStatus != 0 {
				details += fmt.Sprintf(" upstream_status=%d", data.UpstreamStatus)
			}
		}
	}

	hint := ""
	if wireErr.Code == codeConnectionClosed {
		hint = " (gateway unreachable: start it first, see docs/plan/local-startup-v0.1.md, and check -url)"
	}
	return fmt.Sprintf("%s [%s]%s", err.Error(), details, hint)
}
