# API2MCP Gateway

API2MCP Gateway 将企业已有的 REST API 转换为**可设计、可治理、可持续维护的 MCP Tools**。它面向的不是一次性脚本，而是一条可追踪的转换链路：OpenAPI 文档导入、Operation 提取、输入 Schema 转换、不可变 ToolCatalog、MCP 运行时、上游 REST 执行与统一脱敏日志。

本仓库当前交付的是 **v0.1 技术原型**，范围仅对应 PRD 第 2 章的 REQ-0101～REQ-0107。v0.1 用于验证核心链路与安全边界，不是生产可用的完整产品。

> **当前状态（2026-12-13）**：Agent 侧独立验收为 **PASS with conditions**；commit 级质量门禁本机 exit 0，merge/release 级因本机无 cgo/gcc、`go test -race` 不可用而为 FAIL；`govulncheck` 未安装、未执行。**人工质量门禁结论与最终验收尚未填写/确认，项目状态未置 DONE。** 任何「PASS」均不构成人工批准，详见 `docs/verification/final-report-v0.1.md` 与 `docs/verification/quality-gate-approval-v0.1.md`。

## 1. 项目定位

- **领域区分**：OpenAPI Operation 与 MCP Tool 不是同一个概念。Operation 描述上游 REST 能力；Tool 是经过筛选、转换、校验并暴露给 MCP Client 的调用契约。
- **产品目标**：让 Tool 的生成过程可设计、可审计、可治理；已发布的 Tool Version 应不可变，变更应可追踪。
- **v0.1 原型目标**：打通「本地 OpenAPI 导入 → Operation 提取 → JSON Schema 转换 → 内存 ToolCatalog → MCP Streamable HTTP → 上游 REST 调用 → 结构化脱敏日志 → 本地启动」的最小闭环，并用真实 MCP Client 与 Spring Boot 示例 API 做端到端验证。
- **v0.1 边界**：只验证单进程、单 Spec、内存状态、默认回环监听的本地原型；不包含生产治理能力。

## 2. v0.1 范围与非目标

### 2.1 已实现范围（REQ-0101～REQ-0107）

| 需求 | 能力 | v0.1 实现要点 |
|---|---|---|
| REQ-0101 | 项目启动与配置 | 14 项配置；YAML/JSON + `API2MCP_*` 环境变量；启动时一次性校验；默认回环监听；健康检查 `/healthz` |
| REQ-0102 | OpenAPI 文件导入 | 仅导入本地 OpenAPI 3.0/3.1 文件；格式/版本/结构校验；文件大小、递归深度与节点数上限；远程 `$ref` 不访问网络 |
| REQ-0103 | Operation 提取 | 提取 Path、Method、参数、请求体等十字段；缺失字段明确标记；重复/缺失 operationId 确定性派生 |
| REQ-0104 | Schema 转换与 ToolCatalog | OpenAPI Schema 转 JSON Schema；本地 `$ref` 展开；不支持结构明确标记并过滤；Catalog 构建后只读 |
| REQ-0105 | MCP 运行时 | Streamable HTTP；协议版本固定 `2025-06-18`；支持 `initialize`、`tools/list`、`tools/call` |
| REQ-0106 | REST 执行适配器 | GET/POST 映射；Path/Query/Header/Body 绑定；目的地与 Method 受约束；超时、响应体上限、3xx 不跟随、不自动重试 |
| REQ-0107 | 结构化日志 | 固定 10 字段；四阶段事件；同一调用共享 `correlation_id`；所有输出统一脱敏 |

### 2.2 明确不实现（v0.1 非目标）

以下能力**不在 v0.1 范围内**，仓库中也不存在对应实现，不得从本 README 推断其已可用：

- 管理后台、用户体系、RBAC、多租户、OIDC / SSO。
- Tool 版本治理、发布审批、产品化审批工作流。
- 多 API / 多 Spec 组合、任意 URL 导入、远程 Spec 拉取。
- 产品级认证与授权。v0.1 能访问 MCP Endpoint 的 Client 即可列出并调用全部 Tool，这是明确的风险接受（ADR-0010），不是认证功能。
- 完整 SSRF 防护。v0.1 已做目的地断言、3xx 不跟随、远程 `$ref` 零网络等局部约束；DNS Rebinding、私网/链路本地/云元数据地址的系统性防护**延后至 v0.8**。
- 持久化、数据库、Ent 迁移、Metrics/Trace、热加载、多实例部署。

## 3. 技术基线

| 组件 | v0.1 选型 | 说明 |
|---|---|---|
| Go | **1.27.3** | `go.mod` 固定 `go 1.27.3`；本机实测 `go1.27.3 windows/amd64` |
| HTTP | 标准库 `net/http` | 未引入 Echo 等 Web 框架 |
| MCP | 官方 Go SDK **v1.9.0** | `github.com/modelcontextprotocol/go-sdk v1.9.0` |
| MCP 协议 | **`2025-06-18`** | `initialize` 返回且仅返回该版本；Streamable HTTP |
| OpenAPI | **3.0.x / 3.1.x** | 仅支持本地文件导入；其他版本返回 `UNSUPPORTED_VERSION` |
| 配置 | YAML / JSON + 环境变量 | `gopkg.in/yaml.v3 v3.0.1`；环境变量覆盖文件同名项 |
| 数据库 / ORM | PostgreSQL / Ent（**后续里程碑**） | v0.1 未引入数据库或 Ent；全部状态在内存，进程退出即失效 |

## 4. 目录结构速览

```text
API2MCP_Gateway/
├─ cmd/gateway/                 # main.go：唯一组合根；加载配置、导入、装配、启动与优雅关闭
├─ internal/
│  ├─ domain/                   # 领域实体、错误与不变量；不依赖 HTTP/Ent/MCP 传输
│  ├─ application/              # 用例编排：importpipeline、extractor、schemaconv、toolcall
│  ├─ adapter/                  # openapi（本地导入）、mcp（Streamable HTTP）、rest（上游执行）、logging
│  └─ platform/                 # config、logging、redact、correlation
├─ ent/schema/                  # 规划中的 Ent Schema；v0.1 未引入（目录尚不存在）
├─ examples/
│  ├─ mcp-client/               # 基于官方 SDK 的真实 MCP Client 示例
│  └─ spring-boot-sample/       # 本地示例上游 REST API（默认端口 9090）
├─ scripts/
│  ├─ quality-gate.ps1          # Windows PowerShell 主入口
│  └─ quality-gate.sh           # CI / Unix 入口
├─ config/example.yaml          # 14 项示例配置
├─ testdata/                    # openapi、golden、e2e、config 测试夹具
├─ docs/                        # 需求、架构、设计、契约、测试、评审、验证、变更与阶段日志
├─ spec/                        # 项目说明、路线图、需求与追踪矩阵
└─ artifacts/                   # 质量门禁日志与 E2E 证据
```

## 5. 快速开始

### 5.1 前置条件

| 项 | 要求 |
|---|---|
| Go | 1.27.x；本仓库以 1.27.3 验证 |
| Java | JDK 17+，用于运行 Spring Boot 示例 API |
| Maven | 仅在 `examples/spring-boot-sample/target/` 不存在、需要重新打包时使用 |
| 数据库 | 不需要。v0.1 无数据库、无 Ent 迁移 |
| 网络 | 启动阶段不访问网络；只有执行 `tools/call` 时才访问配置的 `upstream_base_url` |

以下命令均在仓库根目录执行（`D:\work-space\go\API2MCP_Gateway`）。

### 5.2 构建网关

```powershell
go build -o gateway ./cmd/gateway
```

Windows 下生成 `gateway.exe`。也可以直接 `go run ./cmd/gateway -config config/example.yaml`。

### 5.3 启动 Spring Boot 示例 API（端口 9090）

若已存在打包产物：

```powershell
java -jar examples/spring-boot-sample/target/spring-boot-sample-0.1.0.jar
```

若 `target/` 不存在，先构建再运行：

```powershell
cd examples/spring-boot-sample
mvn -B -q -DskipTests package
java -jar target/spring-boot-sample-0.1.0.jar
cd ../..
```

示例 API 默认监听 `9090`，与 `config/example.yaml` 的 `upstream_base_url: http://127.0.0.1:9090` 一致。它**无认证、仅供本机测试**，不得暴露到不可信网络。端点与配置见 `examples/spring-boot-sample/README.md`。

### 5.4 启动网关（端口 8080）

```powershell
.\gateway.exe -config config/example.yaml
```

启动成功后：

- HTTP 服务监听 `127.0.0.1:8080`（默认回环）。
- 健康检查：`GET http://127.0.0.1:8080/healthz`。
- MCP Endpoint：`http://127.0.0.1:8080/mcp`。
- 启动日志为每行一条 JSON，包含生效配置、`operation_count`、`tool_count`、`warning_count` 等；不输出未知键、凭据或告警原文。

就绪检查：

```powershell
curl http://127.0.0.1:8080/healthz
# {"status":"ok"}
```

`/healthz` 仅接受 `GET`；其他方法返回 `405` 且带 `Allow: GET`。

### 5.5 用真实 MCP Client 连接并调用

`examples/mcp-client` 使用官方 Go SDK，通过 Streamable HTTP 完成 `initialize → tools/list → tools/call`。

只列出工具：

```powershell
go run ./examples/mcp-client
```

调用 `getPet`：

```powershell
# Windows PowerShell 5.1
go run ./examples/mcp-client -tool getPet -args '{\"id\":\"42\"}'
```

> **Windows PowerShell 5.1 注意**：把参数传给原生程序时，PowerShell 5.1 会剥离参数中的双引号。必须写成 `-args '{\"id\":\"42\"}'`；写成 `-args '{"id":"42"}'` 时程序实际收到 `{id:42}`，客户端会以 `-args is not valid JSON` 退出 1。PowerShell 7+ / bash / zsh 的写法为 `-args '{"id":"42"}'`，但**未在本机实测**。完整说明见 `examples/mcp-client/README.md` 的「Shell 引号注意事项」。

成功时输出类似：

```text
initialize: protocol=2025-06-18 server=api2mcp-gateway/v0.1
tools (3):
  - createPet: Create a pet
  - getPet: Get a pet by id
  - listPets: List pets

calling "getPet" with arguments {"id":"42"}
[0] text: {"status":200,"body":{"id":"42","name":"pet-42","status":"available"}}
```

`createPet` 的请求体 Schema 要求 `id` 与 `name` 同时必填：

```powershell
# Windows PowerShell 5.1
go run ./examples/mcp-client -tool createPet -args '{\"id\":\"9\",\"name\":\"Rex\"}'
```

更多参数（`-url`、`-timeout`、`-args`）与退出码说明见 `examples/mcp-client/README.md`。

## 6. 配置

v0.1 共 **14 项配置**，权威定义与校验规则见 `docs/design/contracts/config-v0.1.md` §2，示例值见 `config/example.yaml`。

- 来源：配置文件（YAML/JSON，`-config` 指定）和/或环境变量。
- 环境变量命名：`API2MCP_` + 字段名大写下划线，例如 `listen_address` → `API2MCP_LISTEN_ADDRESS`。
- 环境变量覆盖配置文件同名项；未知配置键被忽略，不进入日志或启动输出。
- **必填项只有两项**：`upstream_base_url`、`spec_file_path`；其余项有契约默认值。
- **不存在认证、租户或权限配置项**。v0.1 没有产品认证功能，不要按生产认证产品的思路填写配置。

| # | 配置项 | 契约默认值 | 必填 | 说明 |
|---|---|---|---|---|
| 1 | `listen_address` | `127.0.0.1:8080` | 否 | 默认仅监听回环；非回环启动时输出强制警示 |
| 2 | `log_level` | `info` | 否 | `debug` / `info` / `warn` / `error` |
| 3 | `mcp_endpoint` | `/mcp` | 否 | MCP Streamable HTTP 路径 |
| 4 | `health_endpoint` | `/healthz` | 否 | 健康检查路径 |
| 5 | `upstream_base_url` | 无 | **是** | 上游 REST API 根地址；HTTP/HTTPS 绝对地址 |
| 6 | `connect_timeout` | `3s` | 否 | 连接上游超时，必须大于 0 |
| 7 | `request_timeout` | `10s` | 否 | 单次上游请求整体超时，必须大于 0 |
| 8 | `spec_file_path` | 无 | **是** | 启动时导入的本地 OpenAPI 文件 |
| 9 | `spec_max_bytes` | `10485760`（10 MiB） | 否 | Spec 文件大小上限 |
| 10 | `schema_max_depth` | `32` | 否 | Schema 递归深度上限 |
| 11 | `schema_max_nodes` | `10000` | 否 | Schema 节点数上限（防引用炸弹） |
| 12 | `mcp_max_request_bytes` | `1048576`（1 MiB） | 否 | MCP 请求体上限 |
| 13 | `upstream_max_response_bytes` | `10485760`（10 MiB） | 否 | 上游响应体上限 |
| 14 | `redirect_policy` | `deny` | 否 | v0.1 仅接受 `deny`，不跟随重定向 |

默认回环与无认证边界：

- 默认 `listen_address = 127.0.0.1:8080`，只监听本机回环地址。
- 若改为 `0.0.0.0:8080`、`[::]:8080` 或空主机 `:8080`，启动时**无论日志级别如何都会输出**警示：`v0.1 无认证，不得暴露于不可信网络`。
- **不得**将 v0.1 暴露于公网、不可信网络或开放安全组的云主机。

更多配置示例、环境变量写法、退出码与错误排查见 `docs/plan/local-startup-v0.1.md`。

## 7. 行为要点

### 7.1 导入与转换

- **仅本地文件导入**：启动时读取 `spec_file_path` 指向的单个 OpenAPI 3.0/3.1 文件；不支持远程 URL、多文件组合或运行时重新导入。
- **远程 `$ref` 不访问网络**：带远程引用的 Operation 会被明确标记并过滤，不会在导入阶段发起 DNS 或 HTTP 请求。
- **先自校验、再映射**：导入阶段校验版本、结构与资源上限；转换阶段展开本地 `$ref`，对深度/节点数、非法结构和不支持的关键字做校验，通过后才进入 Tool 映射。
- **不静默生成误导性 Tool**：cookie 参数、非 JSON 请求体、`allOf`/`oneOf`/`anyOf`、远程 `$ref`、同名参数冲突、敏感名参数等会被明确标记并过滤；被过滤的 Operation 不出现在 `tools/list`。
- **确定性**：同一输入重复导入/提取/转换结果稳定，顺序确定。

### 7.2 调用与上游约束

- **调用前 Schema 校验**：Tool 输入先按已生成的 JSON Schema 校验类型、`required` 与 `additionalProperties: false`，再映射为上游请求。校验失败返回 `Validation/INVALID_ARGUMENTS`，**不触达上游**。
- **未知 Tool 不触达上游**：`tools/call` 携带未注册名称时返回 `Validation/UNKNOWN_TOOL`，上游请求计数为 0。
- **Method 与目的地受约束**：上游只能使用 GET/POST；目标地址由 `upstream_base_url` + Operation Path 组合，并做最终 URL 断言。绝对 URL、`@evil.example`、`..` 等越界形态返回 `INVALID_DESTINATION`，零上游请求。
- **入站请求头不复制**：不把 Client 的 `Authorization`、`Cookie`、`X-API-Key` 等转发给上游；敏感名参数在导入期即被过滤，客户端 Token 不默认透传（AGENTS.md §5）。
- **非幂等请求不重试**：v0.1 对 GET/POST 均不自动重试。POST 遇到 5xx 或超时只发出一次请求，计数增量为 1。
- **3xx 不跟随**：`redirect_policy` 固定 `deny`，上游 3xx 返回 `REDIRECT_NOT_ALLOWED`，不产生后续请求。
- **响应处理**：2xx 空体（含 204）视为成功空结果；2xx 非 JSON 返回 `RESPONSE_DECODE`；4xx/5xx 返回 `UPSTREAM_HTTP_STATUS`；超时返回 `UPSTREAM_TIMEOUT`。
- **资源上限**：Spec 文件大小、Schema 深度/节点数、MCP 请求体、上游响应体均有上限；超限返回明确错误码，不无界读取。
- **取消**：请求取消会中止上游调用，不重放、不产生额外请求。

### 7.3 日志与脱敏

- 每次 `tools/call` 产生四阶段事件（`mcp` / `validation` / `upstream` / `result`），同一调用共享非空 `correlation_id`。
- 固定 10 字段：`ts`、`level`、`correlation_id`、`phase`、`tool`、`started_at`、`duration_ms`、`result_status`、`error_category`、`upstream_status`。
- `ts` 是事件发出时间，由日志适配器生成；`started_at` 是调用开始时间，来自执行事件，两者职责不同。
- 所有输出统一经 `platform/redact` 脱敏；`Authorization`、`Cookie`、`API Key`、密码、Token 及凭证形态字符串替换为 `[REDACTED]`；`debug` 级别同样脱敏。
- 日志写入失败不改变业务结果；不记录完整请求/响应载荷、内部堆栈或 URL userinfo。

## 8. 质量与验证

### 8.1 本机命令

```powershell
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
go test ./cmd/gateway -cover -count=1
```

质量门禁主入口（Windows）：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\quality-gate.ps1 -Level commit
```

CI / Unix 使用 `.sh`（第一个位置参数为级别，默认 `commit`）：

```bash
bash scripts/quality-gate.sh commit
```

### 8.2 本机实测结果与限制（如实披露）

| 门禁级别 | 本机结果 | 说明 |
|---|---|---|
| commit | **exit 0** | `gofmt -l .` 无输出；`go build ./...`、`go test ./...` 均通过 |
| merge | **FAIL，exit 2** | 止步于 `go test -race ./...`：本机 `CGO_ENABLED=0` 且无 gcc，`go: -race requires cgo` |
| release | **FAIL，exit 2** | 同样止步于竞态检测；`INTEGRATION_TEST_CMD` / `E2E_TEST_CMD` 未配置，后续步骤未执行 |

- **`-race` 本机不可用**：没有 cgo/gcc，不能声称竞态检测通过；需在具备 cgo 的 CI 复跑。
- **`govulncheck` 未安装**：三级门禁均记录「未执行，不能视为通过」。
- **merge/release 目前为 FAIL**：不是代码缺陷结论，而是环境限制与未配置命令；不得包装为通过。
- **人工质量门禁未完成**：`docs/verification/quality-gate-approval-v0.1.md` 仍为待填写模板，质量门禁结论与最终验收须由用户本人确认。
- **状态未置 DONE**：Agent 侧验收为 PASS with conditions，不替代人工批准。

测试与门禁的完整命令、退出码、覆盖率与受保护文件哈希见 `docs/testing/test-report-v0.1.md`。

## 9. 证据入口

| 文档 | 内容 |
|---|---|
| `docs/testing/test-report-v0.1.md` | 40 个用例判定、三级质量门禁实测、覆盖率、哈希与完整性检查 |
| `docs/verification/e2e-report-v0.1.md` | 真实网关 + 真实 MCP Client + 真实 Spring Boot 示例 API 的 E2E 汇总（12 项取证） |
| `docs/reviews/code/code-review-v0.1.md` | 独立只读代码评审：PASS，附 F-01～F-06 非阻断建议 |
| `docs/verification/acceptance-v0.1.md` | 独立验收核对：Agent 侧 PASS with conditions，含人工裁决清单 |
| `spec/traceability/traceability-v0.1.md` | 需求、AC、设计、契约、ADR、用例的双向追踪矩阵（43/43 AC） |
| `docs/workflow/phase-log-v0.1.md` | 从 INTAKE 到 VERIFYING 的阶段记录、人工门禁与变更闭环 |

补充证据：`artifacts/evidence/**`（E2E 原始取证）、`artifacts/quality-gate/*.log`（三级门禁原始日志）、`docs/verification/final-report-v0.1.md`（最终报告）、`docs/verification/quality-gate-approval-v0.1.md`（待填写的人工门禁记录）。

## 10. 已知限制与后续

### 10.1 v0.1 的已知边界

- **无认证、无授权、无多租户**：默认回环监听；不得暴露于不可信网络。
- **无版本治理**：v0.1 只实现不可变的内存 ToolCatalog，不包含 Tool 版本状态机、发布审批或回滚。
- **无持久化**：进程退出后状态全部丢失；不支持多实例或热加载。
- **完整 SSRF 防护延后 v0.8**：v0.1 的目的地断言、3xx 不跟随、远程 `$ref` 零网络不等于完整 SSRF 防护。
- **E2E 子项边界**：`UPSTREAM_CONNECT_FAILED` / `CONNECT_TIMEOUT` 的独立进程级构造、内部故障注入（无钩子，BLOCKED）、307/内网 `Location` 变体、路径 `..` 进程级变体、严格 `NetworkGuard` 计数、诊断标记作为 `data.code` 的独立断言等未全部在 E2E 中执行；同包单测覆盖的部分不冒充 E2E。详见 `docs/testing/test-report-v0.1.md` §3 的 S-03～S-09。
- **默认 Client 取消通知边界**：SDK v1.9.0 在协议 `2025-06-18` 下将 `notifications/cancelled` 放入后台 goroutine；示例 Client 超时后立即退出可能来不及投递。使用官方开关 `MCPGODEBUG=blockingcancelnotify=1` 时取消同步送达、网关行为正确；未修改产品代码。
- **Shell 引号写法**：Windows PowerShell 5.1 已实测；PowerShell 7+ / bash / zsh 的写法仅按参数传递规则给出，未在本机实测。

### 10.2 代码评审建议（F-01～F-06，非阻断）

| 编号 | 建议摘要 |
|---|---|
| F-01 | `ReportUnknownTool` 将可观测职责放入传输适配器；当前两条 validation 路径互斥，未来需防双发 |
| F-02 | 关联 ID 的 context typed key 未在生产链路使用，存在重复 fallback 与死代码 |
| F-03 | `schemaconv` 错误消息未直接经统一 `redact`，依赖启动期二次脱敏兜底 |
| F-04 | `mcp_max_request_bytes+1` 缺少 int64 溢出防护，极端误配置下可能拒绝所有 POST |
| F-05 | `TestDependencyBoundaries` 未覆盖全部架构边界，回归保护不完整 |
| F-06 | 敏感名集合存在两套，长期存在漂移风险 |

这些建议均为**非阻断**，是否新开 CR 由人工裁决；当前未据此修改产品行为。

### 10.3 后续方向

- 在具备 cgo/gcc 的 CI 环境复跑 `go test -race ./...`，补齐 merge/release 门禁证据。
- 安装并执行 `govulncheck`，或由人工明确接受 v0.1 边界。
- 由用户完成 `docs/verification/quality-gate-approval-v0.1.md` 的人工确认后，再推进最终状态。
- 按路线图引入 PostgreSQL/Ent、认证授权、多租户、Tool 版本治理与完整 SSRF 防护；这些均不属于 v0.1。

> v0.1 是技术原型。除本机受控联调外，不建议用于生产环境或承载真实业务流量。
