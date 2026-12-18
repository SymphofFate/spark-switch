# spark-switch

一个用 Go 从零实现的 AI 中转站（AI API 网关）。目标是把多个上游模型服务的请求统一成一套 API，并逐步支持渠道路由、计费、限流与可观测性。

当前进度：**M1 单上游聊天代理 + 模型路由抽象 + 请求级观测**。已完成 M0 工程骨架（配置、日志、健康检查、优雅退出、API Key 鉴权），接入 DeepSeek 的 OpenAI 兼容接口，实现 `POST /v1/chat/completions` 的非流式转发与 SSE 流式转发；上游服务已抽象为 `provider.ChatProvider` 接口，客户端通过请求体中的 `model` 字段选择已注册的上游实现；请求日志已加入 `request_id`、模型与 token 用量记录，并写入本地 MySQL 的 `switch` 数据库。

## 目录结构

```
.
├── cmd/
│   └── spark-switch/
│       └── main.go          # 程序入口：加载 .env/配置、创建日志、启动服务、等待退出信号
├── internal/
│   ├── auth/                # API Key 校验（当前为配置中的固定 Key）
│   ├── config/              # 环境变量与 .env 配置的读取与校验
│   ├── logging/             # 结构化日志（log/slog）的创建
│   ├── server/              # HTTP 路由、鉴权中间件、聊天代理 handler、超时、优雅关闭
│   ├── router/              # 模型名 -> 上游实现的路由表
│   ├── provider/            # ChatProvider 接口与 DeepSeek/OpenAI 兼容实现
│   ├── usage/               # 从上游 JSON/SSE 响应中提取 token 用量
│   └── store/               # MySQL 存储（请求日志/用量、内嵌迁移）
├── .env.example             # 本地配置模板（可提交）
├── go.mod
├── go.sum                   # 第三方依赖的校验和
└── README.md
```

为什么这样分目录：

- `cmd/` 下每个子目录是一个可执行程序，只做“组装和启动”；以后如果加管理命令，可以再建 `cmd/spark-admin`。
- `internal/` 是 Go 的特殊目录：它下面的包只能被本项目导入，避免外部代码依赖内部实现。
- 依赖方向是：`cmd` → `server` → `router` → `provider`，`server` 同时使用 `auth`；业务包不反过来依赖 HTTP 层。

## 环境要求

- Go 1.27.5 或更高（与 `go.mod` 一致）
- 本机若提示 `go` 不是可识别的命令，需要把 Go 的 `bin` 目录加入 `PATH`（当前机器位于 `D:\dev\go\bin`）。

## 快速开始

```powershell
# 基于模板创建本地配置（模板中包含本地联调用的固定 API Key；上游 DeepSeek Key 需自行填写）
Copy-Item .env.example .env
# 编辑 .env，填入 SPARK_UPSTREAM_API_KEY=你的 DeepSeek API Key

# 在项目根目录启动服务
go run ./cmd/spark-switch

# 另开一个终端检查健康状态（不需要 API Key）
curl.exe http://localhost:8080/healthz
# 期望输出：{"status":"ok"}

# 调用受保护的调试接口，需要携带 API Key
curl.exe -H "Authorization: Bearer h0B1AXN34yUmK4xr" http://localhost:8080/v1/ping
# 期望输出：{"status":"ok"}
```

## 配置

配置来源的优先级从高到低：

1. **进程环境变量**（Shell、Docker、Kubernetes 注入）
2. **项目根目录的 `.env` 文件**（由 `github.com/joho/godotenv` 加载）
3. **代码默认值**（`internal/config/config.go` 中的 `config.Default()`）

当前支持的环境变量：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SPARK_HTTP_ADDR` | `:8080` | HTTP 监听地址 |
| `SPARK_LOG_LEVEL` | `info` | 日志级别：debug / info / warn / error |
| `SPARK_LOG_FILE` | 空（只输出控制台） | 可选，日志文件路径；非空时控制台和文件同时输出 |
| `SPARK_API_KEY` | 空（`/v1` 请求全部 401） | 调用业务 API 的访问 Key；当前开发阶段固定值见下方“API 鉴权” |
| `SPARK_UPSTREAM_BASE_URL` | `https://api.deepseek.com` | 上游 OpenAI 兼容接口 BaseURL |
| `SPARK_UPSTREAM_API_KEY` | 空（聊天代理返回 503） | 上游 DeepSeek API Key，不要提交到仓库 |
| `SPARK_MODEL_ROUTES` | `deepseek-flash=deepseek,deepseek-v4-pro=deepseek` | 客户端 `model` 到上游实现名称的路由表，多个用逗号分隔 |
| `SPARK_MYSQL_DSN` | 空（不落库，仅结构化日志） | MySQL 连接串；配置后聊天请求日志与用量写入 `switch.request_logs` |
| `SPARK_SHUTDOWN_TIMEOUT` | `10s` | 优雅关闭最长等待时间 |

### 本地开发：使用 `.env`

1. 复制模板：`Copy-Item .env.example .env`
2. 按需修改 `.env`
3. 在项目根目录启动：`go run ./cmd/spark-switch`

说明：

- `.env` 已被 `.gitignore` 忽略，不会被提交；可以提交的是不含真实密钥的 `.env.example`。
- `.env` 路径相对于进程当前工作目录，所以请在项目根目录启动，否则找不到文件（会退回环境变量/默认值）。
- `.env` 文件不存在不算错误；存在但格式非法时启动失败，避免带着错误配置运行。
- 已经在 Shell/Docker 中设置的**同名**环境变量不会被 `.env` 覆盖。

### 临时覆盖配置（PowerShell）

```powershell
$env:SPARK_HTTP_ADDR = "127.0.0.1:9090"
$env:SPARK_LOG_LEVEL = "debug"
go run ./cmd/spark-switch

# 清理当前会话中的临时变量
Remove-Item Env:SPARK_HTTP_ADDR, Env:SPARK_LOG_LEVEL
```

### 数据库配置

请求日志与 token 用量使用 MySQL 存储，通过 `SPARK_MYSQL_DSN` 配置；未配置时不落库，只保留结构化日志，详见下方“MySQL 存储”。生产环境请由部署平台注入 DSN，不要把真实账号密码写进 `.env.example` 或仓库。

## 日志

日志使用标准库 `log/slog`。`main` 通过 `internal/logging` 创建一次 `*slog.Logger`，再以参数形式传给 `server` 等组件；没有散落的 `fmt.Println`，也不直接依赖全局 logger。启动/退出日志和访问日志中间件都使用同一个 logger。

输出目标：

- **始终输出到控制台（stdout）**；
- 配置了 `SPARK_LOG_FILE` 时，通过 `io.MultiWriter` 把同一份日志**同时追加写入文件**；
- 文件所在目录会自动创建；文件以追加模式打开，服务重启不会清空历史日志；
- 服务退出前会调用清理函数关闭日志文件句柄。

本地 `.env` 模板默认设置了：

```dotenv
SPARK_LOG_FILE=logs/spark-switch.log
```

因此从项目根目录启动后，日志同时出现在终端和 `logs/spark-switch.log` 中；`logs/` 已被 `.gitignore` 忽略。只想输出到控制台时，把 `SPARK_LOG_FILE` 留空或删除即可。

注意事项：

- 当前没有内置日志轮转，日志文件会持续增长；生产环境建议只输出到 stdout，交给 Docker/Kubernetes 或日志平台收集和轮转，后续需要时再引入支持轮转的 Writer；
- `.env` 加载、配置解析等发生在日志器创建之前的错误，由 `slog` 默认 logger 输出到 stderr，不会写入日志文件；
- 日志文件无法打开（例如目录无权限）时启动会直接失败，避免“以为在落盘，其实没有”；
- 日志按行追加写入没有加锁，同一台机器上多个进程同时写同一个文件可能导致行交错，生产环境应由单一进程/日志系统负责。

### 请求日志与 token 用量

访问日志中间件为每个请求做以下事情：

- 生成 32 位十六进制随机 `request_id`（16 字节 `crypto/rand`），并在响应头 `X-Request-ID` 中返回；客户端报障时可以用它定位日志；
- 为请求创建带 `request_id` 的子 logger，handler 的错误日志和最终访问日志都会带上这个字段；
- 请求完成后输出一条结构化“请求完成”日志，包含 `method`、`path`、`status`、`duration_ms`、`remote_addr`；
- 对聊天请求额外记录 `model`、`usage_found`；上游返回 usage 时再记录 `prompt_tokens`、`completion_tokens`、`total_tokens`、`cached_tokens`、`reasoning_tokens`。

示例（单行结构日志，字段顺序可能略有不同）：

```text
time=... level=INFO msg=请求完成 request_id=... method=POST path=/v1/chat/completions status=200 duration_ms=123 remote_addr=... model=deepseek-flash usage_found=true prompt_tokens=31 completion_tokens=97 total_tokens=128 cached_tokens=0 reasoning_tokens=46
```

用量来源：

- 非流式响应：解析上游 JSON 顶层的 `usage` 字段；
- 流式响应：边转发 SSE 边用 `io.TeeReader` 收集 `data:` 块，解析最后一个包含 `usage` 的对象；
- 如果上游没有返回 usage（例如流式请求未要求返回用量），日志会记录 `usage_found=false`，当前不做本地 token 估算。

重要限制：

- 只记录元信息和用量，不记录请求体、响应体、提示词内容、Authorization 或任何 API Key；
- 结构化日志始终输出；如果配置了 `SPARK_MYSQL_DSN`，聊天请求的日志和用量还会写入 MySQL 的 `request_logs` 表；
- 请求日志写入数据库发生在模型响应写出之后；数据库写入失败只记录错误日志，不会把已经成功的模型响应改成失败；
- 非流式响应会先完整读取并解析 usage 后再写回客户端；流式响应不缓存整段内容；
- 上游自己的 `X-Request-ID` 会被忽略，网关始终使用自己生成的 ID，避免同一次请求出现两个不同的关联 ID。

## MySQL 存储

本地使用 MySQL 8.0 的 `switch` 数据库保存请求日志与 token 用量。连接信息通过 `SPARK_MYSQL_DSN` 配置，只放在本地 `.env` 或部署环境的 Secret 中，不要提交到仓库：

```dotenv
SPARK_MYSQL_DSN=user:password@tcp(127.0.0.1:3306)/switch?charset=utf8mb4&parseTime=true&loc=UTC
```

服务启动时会：

1. 打开 MySQL 连接池并调用 `Ping` 验证连接，连接失败则启动失败；
2. 执行 `internal/store/migrations` 下的内嵌 SQL 迁移，并把已执行版本记录到 `schema_migrations`；
3. 每次聊天请求处理完成后，把一条记录写入 `request_logs`。

`request_logs` 只保存元信息和用量：`request_id`、`model`、`status_code`、`duration_ms`、`usage_found`、`prompt_tokens`、`completion_tokens`、`total_tokens`、`cached_tokens`、`reasoning_tokens`、`created_at`，不保存提示词、响应体或密钥。

未配置 `SPARK_MYSQL_DSN` 时服务仍可启动，但启动日志会打印告警，请求日志与用量不会写入数据库。查看已记录的数据可以在 MySQL 中执行：

```sql
SELECT request_id, model, status_code, duration_ms,
       prompt_tokens, completion_tokens, total_tokens, created_at
FROM request_logs
ORDER BY id DESC
LIMIT 20;
```

说明：

- 只有带 `model` 的聊天请求会写入 `request_logs`；`/healthz`、`/v1/ping` 以及未解析出模型就失败的请求不会入库；
- 落库使用独立的 context 和 2 秒超时，写库失败只记录 `写入请求日志失败` 错误日志，不影响已经返回给客户端的模型响应；
- 当前使用 `database/sql` + `github.com/go-sql-driver/mysql`，没有引入 ORM；迁移文件为 `internal/store/migrations/0001_create_request_logs.sql`；
- 本地开发使用 root 账号只是为了方便，生产环境应使用最小权限的专用账号，并把 DSN 放进 Secret 管理。

## API 鉴权（开发阶段）

当前还没有用户表（MySQL 目前只用于持久化请求日志与用量），先用一把固定的开发用 API Key 保护所有 `/v1/` 业务接口。

**当前固定 Key：**

```text
h0B1AXN34yUmK4xr
```

- 长度 16 位，由大小写字母和数字组成，使用 `crypto/rand` 生成；
- 请求时放在请求头：`Authorization: Bearer h0B1AXN34yUmK4xr`；
- 生效范围是 `/v1/` 及其下所有路由（当前为 `GET /v1/ping` 调试接口和 `POST /v1/chat/completions` 聊天代理），以后新增的 `/v1/...` 接口也会自动经过鉴权；
- `/healthz` 是运维探针，不需要 API Key；
- 如果没有配置 `SPARK_API_KEY`，启动日志会打印告警，所有 `/v1/` 请求一律返回 401（fail closed）。

> 这把 Key 只是开发联调用固定值，已经公开在 README 和 `.env.example` 中，**不能用于生产**。接入用户与数据库后，应改为每个用户独立的 Key，并支持吊销、额度与限流；生产环境通过部署平台的 Secret 注入真实 Key。

调用示例：

```powershell
# 健康检查：不需要 Key，返回 200
curl.exe http://localhost:8080/healthz

# 不带 Key 调用业务接口：返回 401
curl.exe -i http://localhost:8080/v1/ping

# 错误的 Key：返回 401
curl.exe -i -H "Authorization: Bearer wrong-key" http://localhost:8080/v1/ping

# 正确的 Key：返回 200 和 {"status":"ok"}
curl.exe -i -H "Authorization: Bearer h0B1AXN34yUmK4xr" http://localhost:8080/v1/ping
```

401 响应示例：

```json
{"error":"invalid or missing API key"}
```

实现说明：

- `internal/auth`：`Authenticator` 负责 Key 校验，使用 `crypto/subtle.ConstantTimeCompare` 做常量时间比较，避免通过响应耗时推断 Key；
- `internal/server/auth.go`：从 `Authorization` 头解析 `Bearer <key>`（Bearer 大小写不敏感），缺失、格式错误或 Key 不匹配时返回 401 JSON，并带 `WWW-Authenticate: Bearer` 响应头；
- `internal/server/server.go`：鉴权中间件挂在 `/v1/` 路由组外层，后续 `POST /v1/chat/completions` 等接口只要注册在 `apiMux` 上，就会自动先校验 Key；
- Key 不会写入日志，也不建议放在 URL 查询参数里（会被日志和代理记录），请始终使用请求头；
- 当前只校验单把固定 Key，后续将在 `internal/auth` 中替换为数据库查询，HTTP 鉴权流程保持不变。

## 聊天代理（DeepSeek）

当前只接入一个上游：DeepSeek。DeepSeek 提供与 OpenAI Chat Completions 兼容的接口，见 [DeepSeek API 文档](https://api-docs.deepseek.com/zh-cn/)。本项目把调用方的请求转发到：

```text
{SPARK_UPSTREAM_BASE_URL}/chat/completions
```

### 本地配置

编辑本地 `.env`（已被 Git 忽略）：

```dotenv
SPARK_UPSTREAM_BASE_URL=https://api.deepseek.com
SPARK_UPSTREAM_API_KEY=sk-你的DeepSeekAPIKey
SPARK_MODEL_ROUTES=deepseek-flash=deepseek,deepseek-v4-pro=deepseek
```

- DeepSeek API Key 在 [DeepSeek 开放平台](https://platform.deepseek.com/api_keys) 申请；
- `.env.example` 中的 `SPARK_UPSTREAM_API_KEY` 故意留空，避免把真实 Key 提交到仓库；
- 不配置该 Key 时服务仍可启动，但 `POST /v1/chat/completions` 会返回 503；
- 调用方必须在请求体中传递 `model`，例如当前官方文档中的 `deepseek-flash`、`deepseek-v4-pro`（以官方文档为准）。网关根据该字段选择上游；模型名必须出现在 `SPARK_MODEL_ROUTES` 中。

### 模型路由与扩展其他上游

`SPARK_MODEL_ROUTES` 用逗号分隔的多条 `model=provider` 组成，表示“客户端请求的模型名 → 已注册的上游实现名称”。当前只注册了一个名为 `deepseek` 的上游实现；客户端请求 `deepseek-flash` 或 `deepseek-v4-pro` 时，网关都会把它路由到这个 DeepSeek 客户端，并把请求体原样发给上游。

```dotenv
# 格式：客户端模型名=上游实现名称,客户端模型名=上游实现名称
SPARK_MODEL_ROUTES=deepseek-flash=deepseek,deepseek-v4-pro=deepseek
```

路由行为：

- 请求体必须包含非空的 `model`；缺少时返回 400 `model is required`；
- `model` 没有配置路由时返回 400 `unsupported model: <model>`，不会向任何上游发请求；
- 启动时会校验路由表：如果引用了未注册的上游名称，服务直接启动失败（fail fast）；
- 当前路由不会改写请求里的模型名，也不会做“对外别名 → 上游模型名”的映射；模型名原样传给上游。

上游服务的统一接口定义在 [internal/provider/provider.go](internal/provider/provider.go)：

```go
type ChatProvider interface {
    ChatCompletions(ctx context.Context, body []byte) (*http.Response, error)
}
```

DeepSeek 的 `provider.Client` 实现了这个接口，聊天 handler 只依赖 `router.Router` 返回的 `provider.ChatProvider`，不依赖具体的 DeepSeek 类型。后续接入其他模型时：

1. 实现 `provider.ChatProvider`；如果是 OpenAI 兼容服务，可以复用 `provider.Client` 的协议实现，只换 BaseURL 与 API Key；如果是 Anthropic/Gemini 等非 OpenAI 协议，在实现内部完成请求/响应的转换；
2. 在 `cmd/spark-switch/main.go` 的 `providers` 注册表里为它注册一个新名称，例如 `"openai": openaiClient`；
3. 在 `SPARK_MODEL_ROUTES` 中把对应模型指向这个名称，例如 `gpt-4o=openai`。

后续接入数据库后，可以把上游列表和模型路由从数据库加载；`router.Router` 与聊天 handler 的接口保持不变。当前只有一个 DeepSeek 上游实例，模型列表由路由表决定。

### 非流式调用示例

```powershell
$body = '{"model":"deepseek-flash","messages":[{"role":"user","content":"你好"}],"stream":false}'
$body | curl.exe -sS -X POST http://localhost:8080/v1/chat/completions `
  -H "Authorization: Bearer h0B1AXN34yUmK4xr" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

### 流式（SSE）调用示例

```powershell
$body = '{"model":"deepseek-flash","messages":[{"role":"user","content":"你好"}],"stream":true}'
$body | curl.exe -N -sS -X POST http://localhost:8080/v1/chat/completions `
  -H "Authorization: Bearer h0B1AXN34yUmK4xr" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

> Windows PowerShell 5.1 直接用 `-d '{"..."}'` 传递 JSON 时容易丢失双引号，上面示例改用管道把请求体通过 stdin 交给 curl，`-N` 用于关闭 curl 的输出缓冲。

流式请求会把上游的 `text/event-stream` 响应逐块写回调用方，并在每次写入后立即 Flush，不会等模型全部生成完才返回。

### 当前实现的行为与边界

- **请求**：读取完整 JSON 请求体（上限 10 MiB），空请求、非法 JSON 或缺少 `model` 返回 400；按 `model` 选择上游后，messages、stream、thinking 等字段原样透传给上游，由上游校验。
- **模型路由**：请求体中的 `model` 必须出现在 `SPARK_MODEL_ROUTES` 中；网关按该表把模型路由到已注册的上游实现，未配置的模型返回 400，不会请求任何上游。
- **鉴权**：调用方必须携带自己的 `Authorization: Bearer <SPARK_API_KEY>`；转发到上游时会替换为 `Authorization: Bearer <SPARK_UPSTREAM_API_KEY>`，客户端的 Authorization 不会被转发。
- **响应头**：过滤 `Connection`、`Transfer-Encoding` 等逐跳头和 `Content-Length`，其余上游响应头（如 `Content-Type`、`Retry-After`）透传。
- **错误映射**：
  - 未配置上游 Key：503 `upstream is not configured`；
  - 上游返回 401/403（通常说明网关的上游 Key 无效）：统一转换为 502 `upstream authentication failed`，不把 401 原样返回，也不透传上游响应体；
  - 上游网络错误：502；上游超时：504；
  - 上游其他状态（如 400、429、5xx）：状态码和响应体原样透传。
- **超时与取消**：上游 HTTP Client 不设置会掐断 SSE 的总超时，只设置拨号、TLS、响应头超时；调用方的 `context` 会传递到上游请求，客户端断开时上游请求随之取消。
- **日志**：不记录请求体（可能包含用户提示词）、响应体和上游 API Key；访问日志记录 request_id、方法、路径、状态码、耗时、模型与 token 用量，详见“日志”章节。
- **尚未实现**：模型别名/上游模型名改写、多上游渠道与权重优先级、重试/故障转移、用户体系、用量统计与费用计算；这些在后续 M2/M3 中实现。

实现位置：上游接口在 `internal/provider/provider.go`，DeepSeek 客户端在 `internal/provider/client.go`，模型路由在 `internal/router/router.go`，token 用量解析在 `internal/usage/usage.go`，MySQL 存储在 `internal/store/`，聊天代理 handler 在 `internal/server/chat.go`，鉴权在 `internal/server/auth.go`，HTTP 路由注册在 `internal/server/server.go`。

## 构建与测试

```powershell
go build -o bin/spark-switch.exe ./cmd/spark-switch
go vet ./...
go test ./...
go test -race ./...   # 需要 C 编译器（mingw-w64），没有时可先跳过
```

## 这个骨架里值得理解的几个 Go 习惯

- **错误显式返回**：每个可能失败的调用都返回 `error`，用 `fmt.Errorf` 加 `%w` 包装并保留调用链。
- **启动失败就退出**：配置或端口错误立即返回，不带着问题运行。
- **配置分层**：`.env` 只负责补充环境变量，类型解析和校验集中在 `config.Load()`。
- **context 控制生命周期**：`signal.NotifyContext` 把退出信号变成 `ctx.Done()`；优雅关闭使用新的 `context.WithTimeout`。
- **请求级观测**：`accessLog` 生成 `request_id` 并通过 context 传递请求状态；handler 只把模型和 usage 写入状态，最后由中间件统一输出一条“请求完成”日志。
- **goroutine + channel**：`server.Run` 把阻塞的 `ListenAndServe` 放进 goroutine，用 channel 传回错误。
- **依赖从外部传入**：`New(cfg, logger, authenticator, modelRouter, requestLogs)` 手工装配依赖，明确、可测试，暂时不需要 DI 框架。
- **存储接口隔离**：访问日志中间件只依赖 `store.RequestLogWriter` 接口，测试用内存实现，生产使用 MySQLStore；数据库访问不散落在 handler 里。
- **面向接口**：`provider.ChatProvider` 定义上游能力，DeepSeek 客户端实现它；新增上游只需实现接口并注册到路由器，聊天 handler 不用改。
- **多目标日志**：用 `io.MultiWriter` 同时写控制台和文件；用 `slog.Handler` 切换输出格式，日志调用处不用改。
- **中间件是函数**：`accessLog(logger)(mux)`、`requireAPIKey(authenticator)(apiMux)` 都返回一个新的 `http.Handler`，不依赖第三方框架。
- **流式转发**：用 `http.NewResponseController` 找到底层 Flush 能力，SSE 每读一块就写出并 Flush；包装 `ResponseWriter` 的中间件通过 `Unwrap` 保留该能力。
- **测试不占端口**：用 `httptest` 直接调用 handler；流式与取消场景用真实 `httptest.Server` 验证“边收边发”和取消传播。

## 下一步（M2）

1. 支持多个上游渠道（如 DeepSeek 多 Key / 多个 OpenAI 兼容服务），增加权重与优先级；
2. 模型别名映射（对外模型名 → 上游真实模型名）；
3. 在尚未向客户端写出任何字节之前做有限重试与失败转移；
4. 基于 `request_logs` 增加用量查询、费用计算与按用户/模型的统计（不记录提示词正文）；
5. 增加更完整的可观测性指标（如 Prometheus）。
