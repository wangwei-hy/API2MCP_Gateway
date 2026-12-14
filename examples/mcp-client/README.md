# MCP Client 示例（T-IMPL-14）

基于官方 Go MCP SDK（`github.com/modelcontextprotocol/go-sdk v1.9.0`）的最小真实
MCP Client。通过 **Streamable HTTP** 连接 API2MCP Gateway，完成
`initialize` → `tools/list` → 可选 `tools/call`，并显式固定协议版本
`2025-06-18`（`docs/plan/spike-report-v0.1.md` §4.1）。

本示例**不引入认证**：不发送 `Authorization`，也不把任何 Client Token 透传给上游；
上游凭证由网关按配置管理（AGENTS.md §5/§6）。它用于 T-0105-3（真实 Client 连接
发现调用）与 T-0105-4（MCP+REST+日志端到端），T-IMPL-15 直接复用。

## 1. 前置条件

1. 启动示例上游 API（端口 9090，见 `examples/spring-boot-sample/README.md`）。
2. 启动网关。完整步骤见 `docs/plan/local-startup-v0.1.md`；最小示例（仓库根目录）：

   ```powershell
   go run ./cmd/gateway --config config/example.yaml
   ```

   默认 MCP Endpoint：`http://127.0.0.1:8080/mcp`；示例配置已把
   `upstream_base_url` 指向 `http://127.0.0.1:9090` 并导入
   `testdata/openapi/petstore.json`。

> 网关未启动时本示例会以非零退出码打印可操作的连接错误，不会重试风暴
>（`MaxRetries=-1`）。

## 2. 运行

只列出工具：

```powershell
go run ./examples/mcp-client
```

调用一个 Tool（参数为 JSON object）。注意 Windows PowerShell 5.1 与
PowerShell 7+/bash 的引号写法不同，见下方「Shell 引号注意事项」：

```powershell
# Windows PowerShell 5.1
go run ./examples/mcp-client -tool getPet -args '{\"id\":\"1\"}'

# PowerShell 7+ / bash / zsh（PowerShell 7 已实测；bash/zsh 未实测）
go run ./examples/mcp-client -tool getPet -args '{"id":"1"}'
```

### Shell 引号注意事项

Windows PowerShell 5.1 在把参数传给原生程序（`go run`、`mcp-client.exe`）时会剥离
参数中的双引号：写成 `-args '{"id":"1"}'` 时，程序实际收到 `{id:1}`，客户端会以
`-args is not valid JSON: ...` 退出 1。请按所用 Shell 选择写法：

| Shell | 写法 | 实测状态 |
|---|---|---|
| Windows PowerShell 5.1 | `'{\"id\":\"1\"}'`（反斜杠转义双引号） | 已实测 |
| PowerShell 7+ | `'{"id":"1"}'` | 已在 PowerShell 7.7.1 实测 |
| bash / zsh | `'{"id":"1"}'` | 未实测（本机无 bash） |

> PowerShell 7+ 的写法已在 **PowerShell 7.7.1 实测通过**：`-args '{"id":"1"}'` 直接进入连接阶段；反斜杠写法在该 Shell 下会得到 `invalid character '\'` 并退出 1。bash / zsh 的写法按各自参数传递规则给出，**未在本机实测**（本机未安装 bash）。本机在 Windows PowerShell 5.1 上实测的是：反斜杠转义写法进入连接阶段，原写法得到 `invalid character 'i' looking for beginning of object key string`。

`testdata/openapi/petstore.json` 中 `createPet` 的请求体 Schema `Pet` 要求 `id` 与
`name` **同时必填**；只传 `name` 会被网关以 `INVALID_ARGUMENTS` 拒绝。完整成功示例：

```powershell
# Windows PowerShell 5.1
go run ./examples/mcp-client -tool createPet -args '{\"id\":\"9\",\"name\":\"Rex\"}'

# PowerShell 7+（已在 7.7.1 实测）；bash / zsh（未实测）
go run ./examples/mcp-client -tool createPet -args '{"id":"9","name":"Rex"}'
```

成功时返回 `status:200`，`body` 为示例 API 的回显（含 `body.id`、`body.name`）。

指定 Endpoint 与超时：

```powershell
go run ./examples/mcp-client -url http://127.0.0.1:8080/mcp -timeout 15s
```

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-url` | `http://127.0.0.1:8080/mcp` | 网关 Streamable HTTP Endpoint（必须为 http/https 绝对地址，不得内嵌凭据） |
| `-tool` | 空 | 为空只执行 `tools/list`；非空则再执行一次 `tools/call` |
| `-args` | `{}` | Tool 参数，必须是单个 JSON object；数字按字面量保留（`json.Number`）；引号写法见上 |
| `-timeout` | `10s` | 连接、列表与调用的整体超时 |

输出示例：

```text
initialize: protocol=2025-06-18 server=api2mcp-gateway/v0.1
tools (2):
  - getPet: Get a pet by id
  - listPets: List pets

calling "getPet" with arguments {"id":"1"}
[0] text: {"status":200,"body":{"id":"1","name":"pet-1","status":"available"}}
```

`tools/call` 返回的结果按 content 逐项打印；`text` content 打印原文，其他类型
输出其 JSON 编码。工具列表分页会一直读到 `nextCursor` 为空（最多 100 页）。

## 3. 真实 Client 配置示例

任意支持 Streamable HTTP 的 MCP Client 可使用 `config.example.json`：

```json
{
  "mcpServers": {
    "api2mcp-gateway": {
      "type": "streamable-http",
      "url": "http://127.0.0.1:8080/mcp"
    }
  }
}
```

官方 Go SDK 客户端（即本示例）已作为至少一个真实 Client 的选型；MCP Inspector
等其它客户端为可选人工交叉验证，未在本任务中执行。

## 4. 错误与退出码

- 连接失败、`tools/list`/`tools/call` 返回 JSON-RPC 错误、参数不是 JSON object、
  Endpoint 非法 → 退出码 **1**。
- 错误信息写入 stderr；JSON-RPC 错误附带 `jsonrpc code`，以及网关契约字段
  `data.code` / `data.category` / `data.upstream_status`（存在时），便于区分
  `UNKNOWN_TOOL`、`INVALID_ARGUMENTS`、`UPSTREAM_HTTP_STATUS` 等。
- 示例不打印任何凭据；网关错误消息本身已脱敏。

## 5. 与 T-IMPL-15 的复用

- 以 `-tool` 指定 Tool，作为真实 MCP Client 完成握手、发现与调用的证据来源。
- 调用失败（如未知 Tool）时退出码非 0，可直接作为 E2E 断言。
- 与 `examples/spring-boot-sample` 的计数端点配合，验证上游请求逐项正确且
  POST 失败场景计数为 1。
