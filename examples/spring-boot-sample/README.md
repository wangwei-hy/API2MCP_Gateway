# Spring Boot 示例 API（T-IMPL-14）

API2MCP Gateway v0.1 的本地示例上游 REST API，用于验证 REST Adapter 的 GET/POST
映射、2xx 空体、4xx/5xx、非 JSON、超大响应、危险 3xx 和请求计数（对应
`docs/testing/test-cases-v0.1.md` 的 T-0106-1/2/4/6/7 与 T-0105-4）。

- 默认端口：`9090`（与 `config/example.yaml` 的 `upstream_base_url` 一致）
- Java release：17（可用 JDK 17+ 构建/运行；本机实测 JDK 25）
- 依赖：仅 Spring Boot Web + Spring Boot Test
- 无认证、无持久化；**仅供本机测试，不得暴露到不可信网络**

## 1. 构建与启动

在 `examples/spring-boot-sample` 目录执行。

方式一（开发模式）：

```powershell
mvn spring-boot:run
```

方式二（打包后运行）：

```powershell
mvn -B -DskipTests package
java -jar target/spring-boot-sample-0.1.0.jar
```

端口被占用时覆盖端口（两种方式分别如下）：

```powershell
mvn spring-boot:run "-Dspring-boot.run.arguments=--server.port=19090"
java -jar target/spring-boot-sample-0.1.0.jar --server.port=19090
```

## 2. 端点表

| 方法 | 路径 | 响应 | 用途 |
|---|---|---|---|
| GET | `/api/pets/{id}` | 200 `application/json`，`{"id","name","status"}` | T-0106-1 GET 映射；T-0105-4 端到端 |
| GET | `/pets/{id}` | 同上（petstore 别名） | 直接复用 `testdata/openapi/petstore.json` |
| GET | `/api/pets` | 200 `application/json`，`{"method","path","query","pets"}`；回显全部 query 参数（键排序，单值字符串、多值列表），`limit=5` 可从 `query.limit` 读取，`pets` 非空 | T-0106-1 query 映射（`listPets`，CR-0006） |
| GET | `/pets` | 同上（petstore 别名） | 直接复用 `testdata/openapi/petstore.json` 的 `GET /pets` |
| POST | `/api/pets` | 200 `application/json`，回显请求 JSON body + 全部 query + 全部 header | T-0106-1 POST 映射 |
| POST | `/pets` | 同上（petstore 别名） | 直接复用 `testdata/openapi/petstore.json` |
| GET | `/api/empty` | 204，无 body | T-0106-7 204 空结果 |
| GET | `/api/empty200` | 200，空 body | T-0106-7 2xx 空体 |
| GET | `/api/status/{code}` | 指定状态码：`400`/`404`/`500`/`502`/`503`，body `{"status":<code>}`；其他值返回 400 | T-0106-2 上游 4xx/5xx |
| GET | `/api/non-json` | 200 `text/plain` | T-0106-2 `RESPONSE_DECODE` |
| GET | `/api/large` | 200 `application/json`，body > 1 MiB（默认 1,200,038 字节） | T-0106-2 响应体上限 |
| GET | `/api/redirect` | 可配置 3xx（默认 302），`Location` 默认 `http://169.254.169.254/latest/meta-data/` | T-0106-6 危险 3xx 不跟随 |
| GET | `/api/counters` | 200 `application/json` 计数快照 | T-0106-4 POST 计数=1 |
| POST | `/api/counters/reset` | 200，清零计数 | T-0106-4 计数基线 |

说明：

- POST 回显结构：`{"method","path","query","headers","body"}`；`headers` 的键统一
  小写（HTTP header 名大小写不敏感），单值直接输出字符串、多值输出数组。
- 计数按 `METHOD` 与 `METHOD path` 聚合，**不统计** `/api/counters` 自身，
  因此读取/清零计数不会改变计数。
- 回显端点会把收到的 header/query 原样返回（含 `Authorization` 等），这是为了让
  T-0106-3 能断言"未转发 Client 凭证"；仅限本地使用。

## 3. 配置项

| 属性 | 默认值 | 说明 |
|---|---|---|
| `server.port` | `9090` | 监听端口 |
| `sample.counters.enabled` | `true` | 关闭后计数接口仍可调用，但返回 `enabled=false`，不记录请求 |
| `sample.redirect.location` | `http://169.254.169.254/latest/meta-data/` | `/api/redirect` 的 `Location`（可填同主机相对路径） |
| `sample.redirect.status` | `302` | `/api/redirect` 的状态码，必须为 3xx |
| `sample.large.payload-bytes` | `1200000` | `/api/large` 的 padding 字节数，允许 1～67,108,864 |

命令行/环境变量覆盖示例：

```powershell
java -jar target/spring-boot-sample-0.1.0.jar --sample.counters.enabled=false
$env:SAMPLE_REDIRECT_LOCATION = "http://127.0.0.1:9090/api/pets/1"
java -jar target/spring-boot-sample-0.1.0.jar
```

要触发 `RESPONSE_TOO_LARGE`，把 payload 调到大于网关
`upstream_max_response_bytes`（默认 10,485,760）：

```powershell
java -jar target/spring-boot-sample-0.1.0.jar --sample.large.payload-bytes=12582912
```

## 4. 与网关联调

1. 启动本示例 API（默认 9090）。
2. 在仓库根目录确认 `config/example.yaml`（或环境变量 `API2MCP_UPSTREAM_BASE_URL`）
   指向本服务：

   ```yaml
   upstream_base_url: http://127.0.0.1:9090
   ```

   仓库自带示例即为该值；`spec_file_path` 默认 `testdata/openapi/petstore.json`，
   其 `/pets`、`/pets/{id}` 由本服务的别名端点直接满足，无需改 Spec。
3. 启动网关（步骤见 `docs/plan/local-startup-v0.1.md`），然后用
   `examples/mcp-client` 调用 Tool。Windows PowerShell 5.1 会剥离 `-args` 中的
   双引号，写法与引号注意事项见 `examples/mcp-client/README.md` 的
   「Shell 引号注意事项」。例如：

   ```powershell
   # Windows PowerShell 5.1
   go run ./examples/mcp-client -tool getPet -args '{\"id\":\"42\"}'

   # PowerShell 7+（已在 7.7.1 实测）；bash / zsh（未实测）
   go run ./examples/mcp-client -tool getPet -args '{"id":"42"}'
   ```

本服务被 T-IMPL-15 复用的方式：真实 MCP Client → 网关 → 本示例 API 的 GET 与 POST
调用；计数端点用于证明失败场景 POST 计数恰为 1，`/api/redirect` 用于证明 3xx
不跟随且无后续请求。

## 5. 运行测试

```powershell
mvn -B test
```

测试使用 MockMvc，覆盖 200 JSON、204/200 空体、4xx/5xx、302 重定向、`text/plain`、
> 1 MiB 响应、POST 回显与计数（含 `sample.counters.enabled=false` 场景）。

## 6. 不提交的内容

`target/`、`.mvn/wrapper/` 与本地日志通过本目录 `.gitignore` 忽略；仓库不包含
Maven wrapper 二进制或本地缓存。
