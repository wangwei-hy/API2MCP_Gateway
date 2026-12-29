# API2MCP Gateway

API2MCP Gateway 将企业已有的 REST API 转换为**可设计、可治理、可持续维护的 MCP Tools**。它面向的不是一次性脚本，而是一条可追踪的转换链路：OpenAPI 文档导入、Operation 提取、输入 Schema 转换、不可变 ToolCatalog、MCP 运行时、上游 REST 执行与统一脱敏日志。

本仓库当前交付 **v0.3 安全治理版**（`v0.3-approved-1`）：在 v0.2 管理后台、持久化与多 Server 路由之上，增加了**管理员认证与 RBAC（24 权限键 / 5 预置角色）、MCP Client 认证（API Key / 静态 Client JWT）、服务级凭证加密（AES-256-GCM + 主密钥）、唯一 ToolPolicy（风险等级 / allow-deny / 确认 / 限流）、固定窗口限流、插入式审计（只插不改、23 键白名单）与管理 API/MCP 统一错误契约**。默认只监听本机回环；**v0.3 已启用认证但未配置 TLS，仍不适用于生产环境或暴露到不可信网络**（固定警示不受日志级别过滤，ADR-0028）。**本部署为单租户：租户隔离延后至 v0.8，v0.3 不实现**（AC-0305-1）。

## 1. 项目定位

- **领域区分**：OpenAPI Operation 与 MCP Tool 不是同一个概念。Operation 描述上游 REST 能力；Tool 是经过设计、校验并发布给 MCP Client 的调用契约，**已发布 Tool Version 内容不可变**。
- **产品目标**：让 Tool 的生成过程可设计、可审计、可治理；变更可追踪；管理状态经 PostgreSQL 持久化并在重启后保留。
- **v0.2 范围**（REQ-0201～0211，历史）：管理后台、API Service 与 Spec Version 管理、Tool 草稿设计、参数/输出映射、测试台（`test=true`）、发布/停用（不可变快照）、多 Server Endpoint 路由、Compose 部署。
- **v0.3 范围**（REQ-0301～0310）：管理员登录/首登改密/CSRF/双机制限速、用户与角色管理（内置角色只读）、Client 与 API Key 生命周期（明文仅一次性返回）、`(iss,sub)→client_id` JWT 身份映射、服务级 Credential（加密存储/轮换/启停/删除引用检查/绑定）、唯一 ToolPolicy 与 5 步求值（可见性 → 存在性 → deny → allow → 风险约束 → 限流）、高风险确认注解（`annotations.destructiveHint`，**仅告知提醒，不是访问控制**）、固定窗口限流（`(client_id, tool_id)` 与测试台键 `test:{admin_user_id}`）、审计查询（只读、过滤键白名单、查询自身写 `audit.read`）、只读审计 UI 页面、9 项合并发布校验清单、MCP 面 Client 认证与唯一错误契约（未授权与不存在字节级一致）。
- **v0.3 非目标**：OIDC/JWKS URL/用户身份（v0.5）、完整限流与版本治理（v0.5）、多租户/完整 SSRF 矩阵/KMS 与主密钥轮换（v0.8）。
- **v0.1 历史边界**（保留为兼容链路）：单进程、单启动 Spec、默认回环监听的本地原型；该链路的导入/转换/调用/脱敏行为在 v0.2 中继续作为回归基线。

## 2. Docker Compose 部署（REQ-0211；v0.3 必填增量见 §9）

### 2.1 一键启动

前置条件：Docker Compose v2.x；无需本地 Go/数据库。

```powershell
# 1. 准备环境变量（必填项无默认值，不生成默认密码）
Copy-Item .env.example .env
# 编辑 .env：至少修改 POSTGRES_PASSWORD（占位 CHANGE_ME）；
# API2MCP_UPSTREAM_BASE_URL 默认指向宿主机回环的示例 API（9090 端口）。

# 2. 启动（Gateway 等待 PostgreSQL healthy 后才启动）
docker compose up -d

# 3. 就绪检查
curl http://127.0.0.1:8080/healthz   # {"status":"ok"}
```

启动后可访问：

- **管理后台**：`http://127.0.0.1:8080/`（Dashboard / API Registry / Tool Designer / MCP Server）。
- **管理 JSON API**：`http://127.0.0.1:8080/api/v1/*`。
- **健康探针**：`http://127.0.0.1:8080/healthz`。
- **MCP Endpoint**：`http://127.0.0.1:8080/mcp/{server-path}`（在 MCP Server 页创建后按 Endpoint 访问）。
- 启动期自动执行幂等迁移（`migrate_on_start=true`）；迁移失败即启动失败，不会退化到内存状态。

### 2.2 停止、重启与数据保留（务必阅读）

| 操作 | 命令 | 数据结果 |
|---|---|---|
| 停止并移除容器 | `docker compose down` | **命名卷 `pgdata` 保留，全部管理数据不丢** |
| 仅重启容器 | `docker compose restart` | 数据保留 |
| 停机后重新启动 | `docker compose up -d` | 数据保留（卷仍在） |
| **删除卷（丢数据）** | `docker compose down -v` | **⚠️ 删除 `pgdata` 卷：服务/Spec/Tool 草稿/已发布版本/Server 及关联全部丢失，且不可恢复** |

> **警告**：只有显式执行 `docker compose down -v`（或手动删除卷）才会丢数据。日常 `down`/`restart`/`up -d` 均保留数据。删卷前请自行备份数据库。

### 2.3 凭据注入与安全边界

- **Compose 文件不含明文密码**：数据库凭据经 `${POSTGRES_*}` 从 `.env` 注入；`.env` 已被 `.gitignore` 忽略，绝不提交仓库。
- **缺必需变量启动失败并明确提示**（如 `POSTGRES_PASSWORD` 未设置），不会生成默认密码。
- **v0.2 历史行为**：v0.2 不读取「主密钥」变量。**v0.3 起 `API2MCP_CREDENTIAL_MASTER_KEY` 为必填**，缺失/非法启动失败（ADR-0028）。
- **端口边界**：宿主机端口映射默认仅绑定本机回环 `127.0.0.1:8080`。容器内网关监听 `0.0.0.0:8080`（由宿主机回环映射限制外部可达），启动日志输出固定警示「v0.3 已启用认证；未配置 TLS，不得暴露不可信网络」（不受日志级别过滤）——这是容器部署的预期提示。v0.2 的旧警示文案（标识 `NON_LOOPBACK_NO_AUTH`）已被取代（ADR-0028）。若把宿主端口映射改绑 `0.0.0.0`，将把管理后台与 MCP 暴露到不可信网络（v0.3 无 TLS），必须显式评估风险。
- **镜像**：多阶段构建（`golang:1.27-alpine` → `alpine:3.21`），CGO 关闭、非 root 用户运行；`.dockerignore` 确保凭据、环境文件与本地证据不进入构建上下文与镜像。
- **自有 Spec**：镜像内置示例 petstore（`/spec/petstore.json`）。使用自有文档时挂载卷（如 `./specs:/spec:ro`）并设置 `API2MCP_SPEC_FILE_PATH`。

### 2.4 日志脱敏

启动与运行日志均为每行一条 JSON，经统一脱敏：数据库密码、`Authorization`/`Cookie`/API Key/Token 及凭证形态字符串替换为 `[REDACTED]`；`debug` 级别同样脱敏；启动日志中 `database_url` 仅输出掩码后的 DSN。

## 3. v0.1 范围与非目标（历史）

### 3.1 已实现范围（REQ-0101～REQ-0107）

| 需求 | 能力 | v0.1 实现要点 |
|---|---|---|
| REQ-0101 | 项目启动与配置 | 14 项配置；YAML/JSON + `API2MCP_*` 环境变量；启动时一次性校验；默认回环监听；健康检查 `/healthz` |
| REQ-0102 | OpenAPI 文件导入 | 仅导入本地 OpenAPI 3.0/3.1 文件；格式/版本/结构校验；文件大小、递归深度与节点数上限；远程 `$ref` 不访问网络 |
| REQ-0103 | Operation 提取 | 提取 Path、Method、参数、请求体等十字段；缺失字段明确标记；重复/缺失 operationId 确定性派生 |
| REQ-0104 | Schema 转换与 ToolCatalog | OpenAPI Schema 转 JSON Schema；本地 `$ref` 展开；不支持结构明确标记并过滤；Catalog 构建后只读 |
| REQ-0105 | MCP 运行时 | Streamable HTTP；协议版本固定 `2025-06-18`；支持 `initialize`、`tools/list`、`tools/call` |
| REQ-0106 | REST 执行适配器 | GET/POST 映射；Path/Query/Header/Body 绑定；目的地与 Method 受约束；超时、响应体上限、3xx 不跟随、不自动重试 |
| REQ-0107 | 结构化日志 | 固定 10 字段；四阶段事件；同一调用共享 `correlation_id`；所有输出统一脱敏 |

### 3.2 明确不实现（v0.1 非目标）

以下能力**不在 v0.1 范围内**，仓库中也不存在对应实现，不得从本 README 推断其已可用：

- 管理后台、用户体系、RBAC、多租户、OIDC / SSO。
- Tool 版本治理、发布审批、产品化审批工作流。
- 多 API / 多 Spec 组合、任意 URL 导入、远程 Spec 拉取。
- 产品级认证与授权。v0.1 能访问 MCP Endpoint 的 Client 即可列出并调用全部 Tool，这是明确的风险接受（ADR-0010），不是认证功能。
- 完整 SSRF 防护。v0.1 已做目的地断言、3xx 不跟随、远程 `$ref` 零网络等局部约束；DNS Rebinding、私网/链路本地/云元数据地址的系统性防护**延后至 v0.8**。
- 持久化、数据库、Ent 迁移、Metrics/Trace、热加载、多实例部署。

## 3. 技术基线（历史，v0.1）

| 组件 | v0.1 选型 | 说明 |
|---|---|---|
| Go | **1.27.3** | `go.mod` 固定 `go 1.27.3`；本机实测 `go1.27.3 windows/amd64` |
| HTTP | 标准库 `net/http` | 未引入 Echo 等 Web 框架 |
| MCP | 官方 Go SDK **v1.9.0** | `github.com/modelcontextprotocol/go-sdk v1.9.0` |
| MCP 协议 | **`2025-06-18`** | `initialize` 返回且仅返回该版本；Streamable HTTP |
| OpenAPI | **3.0.x / 3.1.x** | 仅支持本地文件导入；其他版本返回 `UNSUPPORTED_VERSION` |
| 配置 | YAML / JSON + 环境变量 | `gopkg.in/yaml.v3 v3.0.1`；环境变量覆盖文件同名项 |
| 数据库 / ORM | PostgreSQL / Ent（**后续里程碑**） | v0.1 未引入数据库或 Ent；全部状态在内存，进程退出即失效 |

> 上表为 v0.1 历史基线。v0.2 已引入 PostgreSQL 18 + Ent v0.14.6（九个 Schema、幂等迁移）与管理后台；组件选型其余不变。

## 4. 目录结构速览

```text
API2MCP_Gateway/
├─ cmd/gateway/                 # main.go：唯一组合根；配置→PostgreSQL 连接/迁移→Ent 仓储→用例→同端口多 handler
├─ internal/
│  ├─ domain/                   # 领域实体、错误与不变量；不依赖 HTTP/Ent/MCP 传输
│  ├─ application/              # 用例编排：service/browsing/design/mapping/publish/servermgmt/
│  │                            #   adminquery/testworkbench/toolcall/importpipeline/schemaconv/extractor
│  ├─ adapter/
│  │  ├─ httpapi/               # 管理 JSON API（/api/v1/*）
│  │  ├─ web/                   # 管理后台（embed 静态 SPA，/ui + /assets）
│  │  ├─ mcp/                   # Streamable HTTP + 多 Server 路径路由 + /healthz
│  │  ├─ persistence/ent/       # Ent 仓储/UnitOfWork/幂等迁移
│  │  ├─ openapi/               # 本地导入；rest/ 上游执行；logging/ 脱敏日志
│  └─ platform/                 # config、logging、redact、correlation
├─ ent/schema/                  # 九个 Ent Schema（数据模型定义源）
├─ Dockerfile / docker-compose.yml / .env.example   # Compose 一键部署（REQ-0211）
├─ examples/
│  ├─ mcp-client/               # 基于官方 SDK 的真实 MCP Client 示例
│  └─ spring-boot-sample/       # 本地示例上游 REST API（默认端口 9090）
├─ config/example.yaml          # v0.2 全量示例配置
└─ testdata/                    # openapi、golden、e2e、config 测试夹具
```

## 5. 快速开始（本机二进制方式；Compose 方式见第 2 节）

### 5.1 前置条件

| 项 | 要求 |
|---|---|
| Go | 1.27.x；本仓库以 1.27.3 验证 |
| Java | JDK 17+，用于运行 Spring Boot 示例 API |
| Maven | 仅在 `examples/spring-boot-sample/target/` 不存在、需要重新打包时使用 |
| 数据库 | 不需要。v0.1 无数据库、无 Ent 迁移 |
| 网络 | 启动阶段不访问网络；只有执行 `tools/call` 时才访问配置的 `upstream_base_url` |

以下命令均在仓库根目录执行。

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

v0.2 启动前需要一个可用的 PostgreSQL：把 `config/example.yaml` 的 `database_url` 改为本机实例（或用 `API2MCP_DATABASE_URL` 环境变量覆盖，推荐，避免凭据落盘）。首次启动会自动执行幂等迁移（`migrate_on_start: true`）。**更简单的方式是第 2 节的 Docker Compose**，无需本机安装 PostgreSQL。

```powershell
$env:API2MCP_DATABASE_URL = 'postgres://user:pass@127.0.0.1:5432/api2mcp?sslmode=disable'
.\gateway.exe -config config/example.yaml
```

启动成功后：

- HTTP 服务监听 `127.0.0.1:8080`（默认回环）：管理后台 `/`、管理 API `/api/v1/*`、MCP `/mcp/{server-path}`、健康探针 `/healthz` 共用同一端口。
- 启动日志为每行一条 JSON，包含全部生效配置（`database_url` 脱敏掩码）、`operation_count`、`tool_count`、`warning_count` 等；不输出未知键、凭据或告警原文。

就绪检查：

```powershell
curl http://127.0.0.1:8080/healthz
# {"status":"ok"}
```

`/healthz` 仅接受 `GET`；其他方法返回 `405` 且带 `Allow: GET`。

数据库不可用时管理操作返回 `503 DATABASE_UNAVAILABLE`，网关**不会退化为内存状态**；启动时数据库不可达则直接启动失败。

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

> **Windows PowerShell 5.1 注意**：把参数传给原生程序时，PowerShell 5.1 会剥离参数中的双引号。必须写成 `-args '{\"id\":\"42\"}'`；写成 `-args '{"id":"42"}'` 时程序实际收到 `{id:42}`，客户端会以 `-args is not valid JSON` 退出 1。PowerShell 7+ 的写法为 `-args '{"id":"42"}'`（已在 PowerShell 7.7.1 实测通过）；bash / zsh 的写法依据参数传递规则给出，**未在本机实测**。完整说明见 `examples/mcp-client/README.md`。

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

v0.2 共 **23 项配置**（v0.1 的 14 项 + v0.2 新增 9 项），完整示例见 `config/example.yaml`；权威定义见 `docs/design/contracts/config-v0.2.md`（本地文档，不入 Git）。

- 来源：配置文件（YAML/JSON，`-config` 指定）和/或环境变量。
- 环境变量命名：`API2MCP_` + 字段名大写下划线，例如 `listen_address` → `API2MCP_LISTEN_ADDRESS`。
- 环境变量覆盖配置文件同名项；未知配置键被忽略，不进入日志或启动输出。
- **必填项三项**：`upstream_base_url`、`spec_file_path`、`database_url`（v0.2 新增，无默认值）；其余项有契约默认值。
- **不存在认证、租户或权限配置项**。v0.2 没有产品认证功能（显式风险接受），也不要按生产认证产品的思路填写配置。

### 6.1 v0.1 继承项（14 项）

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
| 14 | `redirect_policy` | `deny` | 否 | 仅接受 `deny`，不跟随重定向 |

### 6.2 v0.2 新增项（9 项）

| # | 配置项 | 契约默认值 | 必填 | 说明 |
|---|---|---|---|---|
| 15 | `api_base_path` | `/api/v1` | 否 | 管理 JSON API 前缀（保留路径） |
| 16 | `ui_base_path` | `/ui` | 否 | 管理后台 UI 前缀（保留路径） |
| 17 | `mcp_path_prefix` | `/mcp` | 否 | 各 MCP Server Endpoint 挂此前缀下 |
| 18 | `database_url` | 无 | **是** | PostgreSQL DSN；**敏感项**，日志仅输出脱敏掩码 |
| 19 | `db_max_conns` | `10` | 否 | 连接池上限 |
| 20 | `db_connect_timeout` | `5s` | 否 | 数据库连接超时 |
| 21 | `db_query_timeout` | `10s` | 否 | 数据库查询/事务超时 |
| 22 | `admin_max_request_bytes` | `1048576`（1 MiB） | 否 | 管理 API 请求体上限（上传 Spec 走 `spec_max_bytes`） |
| 23 | `migrate_on_start` | `true` | 否 | 启动时执行幂等迁移；失败即启动失败 |

默认回环与认证边界（v0.3）：

- 默认 `listen_address = 127.0.0.1:8080`，只监听本机回环地址。
- 若改为 `0.0.0.0:8080`、`[::]:8080` 或空主机 `:8080`，启动时**无论日志级别如何都会输出**警示：`v0.3 已启用认证；未配置 TLS，不得暴露不可信网络`（`warning=NON_LOOPBACK_AUTH_NO_TLS`）。
- v0.3 已启用认证但**未配置 TLS**；**不得**将网关暴露于公网、不可信网络或开放安全组的云主机。

启动失败时，网关会以 `INVALID_CONFIG` 输出配置字段名与原因，按提示修正即可。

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
- **入站请求头不复制**：不把 Client 的 `Authorization`、`Cookie`、`X-API-Key` 等转发给上游；敏感名参数在导入期即被过滤，客户端 Token 不默认透传。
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

## 8. 本地验证

```powershell
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
```


## 9. v0.3 快速开始（认证与治理）

完整步骤、密钥生成与回滚边界见 `docs/plan/local-startup-v0.3.md`。要点：

1. **必填注入**（缺失即启动失败，fail-closed）：`API2MCP_CREDENTIAL_MASTER_KEY`（base64 32 字节）、`API2MCP_BOOTSTRAP_ADMIN_USERNAME/_PASSWORD`（仅 DB 无管理员时读取）、`API2MCP_ADMIN_JWT_SIGNING_KID` + `API2MCP_ADMIN_JWT_KEYS_JSON`（HMAC 自签发+验签）、`API2MCP_CLIENT_JWT_KEYS_JSON`（RSA/ECDSA 公钥仅验签）。
2. **管理面登录**：浏览器打开 `http://127.0.0.1:8080/login` → 引导管理员登录 → 首登强制改密（改密后全部会话与 JWT 立即失效，须重新登录）。API 方式：`POST /api/v1/auth/login` 返回会话 Cookie + `api2mcp_csrf` Cookie + 响应体 `admin_jwt`；状态变更请求必须携带 `X-CSRF-Token`。
3. **MCP 面调用**：Client 必须携带 `X-API-Key: v03key_…` 或 `Authorization: Bearer <client JWT>`；未认证 401 + `WWW-Authenticate`，零 Tool 元数据；双凭证 400。未授权与不存在的 Tool 返回**完全一致**的 `404 UNKNOWN_TOOL`（不泄露存在性）。
4. **风险策略**：每个 Tool 一条唯一策略（`GET/PUT /api/v1/tools/{id}/policy`）；v0.2 迁移 Tool 的默认策略为 `source=migration` 且允许全部已认证 Client（风险接受 `U3-ARCH-01`），启动日志输出固定警示直到管理员复核为 `source=admin`。
5. **审计**：`GET /api/v1/audit`（`audit.read` 权限）或 UI 的 Audit 页面；只插不改，查询自身写 `audit.read` 事件；测试台调用带 `test=true` 可独立过滤。
6. **限流**：固定窗口（默认 120 次/分钟、60 秒窗口），键 `(client_id, tool_id)`；测试台键 `test:{admin_user_id}` 独立。超限 `429` + `Retry-After`；**单实例进程内计数，多实例部署计数不共享**。

### 9.1 部署边界声明（AC-0305-1 / FR-0308-6）

- **单租户**：本版本为单租户部署，租户隔离延后至 v0.8；文档与 UI 均明确租户隔离尚未实现。
- **确认提示不是访问控制**：高风险 Tool 在 `tools/list` 中带 `annotations.destructiveHint=true` 与固定提示文案；该提示仅告知客户端谨慎确认，网关不读取、不信任任何客户端确认状态——授权、限流与审计始终生效。
- **UI 不是安全边界**：管理后台仅为操作入口，所有认证、授权、校验与审计由服务端强制；API 直调不可绕过。
- **非 TLS 边界**：v0.3 已启用认证但未配置 TLS；仅限受控回环/受信网络部署。
