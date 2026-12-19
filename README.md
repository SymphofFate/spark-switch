# spark-switch

一个用 Go 从零实现的 AI 中转站（AI API 网关）。目标是把多个上游模型服务的请求统一成一套 API，并逐步支持渠道路由、计费、限流与可观测性。

当前进度：**MySQL 配置驱动的聊天代理 + 模型别名映射 + 可用模型目录 + 模型测试 + 管理接口 + 请求级观测**。已完成 M0 工程骨架（配置、日志、健康检查、优雅退出、API Key 鉴权），接入 DeepSeek 的 OpenAI 兼容接口，实现 `POST /v1/chat/completions` 的非流式转发与 SSE 流式转发；上游 AI 服务（`base_url`、`api_key`、`protocol`）和模型路由统一保存在本地 MySQL 的 `switch` 数据库，模型支持 `model_code` → `upstream_model` 的别名映射（多个展示模型名可指向同一个上游模型）；前端可通过 `GET /v1/models` 获取按上游分组的可用模型，管理接口支持模型启用/禁用/删除，并可用提示词“返回OK”测试指定上游模型是否可用；可通过独立的 `/admin/...` 管理接口增删改查并在运行时热加载，无需重启；请求日志与 token 用量写入数据库，日志表已预留 `user_id` 和 `model_code` 字段。

> 前端接口文档（Swagger 风格 Markdown，不依赖 Swagger UI/swag）：[docs/swagger.md](docs/swagger.md)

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
│   ├── server/              # HTTP 路由、鉴权中间件、聊天代理与管理接口 handler
│   ├── aiconfig/            # 从数据库构建 provider 与 Router，并支持运行时热重载
│   ├── router/              # 可热替换的“模型代号 -> 上游实现 + 上游模型名”路由表
│   ├── provider/            # ChatProvider 接口与 DeepSeek/OpenAI 兼容实现
│   ├── usage/               # 从上游 JSON/SSE 响应中提取 token 用量
│   └── store/               # MySQL 存储（AI 配置、请求日志/用量、内嵌迁移）
├── .env.example             # 本地配置模板（可提交）
├── go.mod
├── go.sum                   # 第三方依赖的校验和
└── README.md
```

为什么这样分目录：

- `cmd/` 下每个子目录是一个可执行程序，只做“组装和启动”；以后如果加管理命令，可以再建 `cmd/spark-admin`。
- `internal/` 是 Go 的特殊目录：它下面的包只能被本项目导入，避免外部代码依赖内部实现。
- 依赖方向是：`cmd` 负责装配；`aiconfig` 依赖 `store`、`provider`、`router`；`server` 依赖 `auth`、`router`、`provider`、`store`；业务包不反过来依赖 HTTP 层。

## 环境要求

- Go 1.27.5 或更高（与 `go.mod` 一致）
- 本机若提示 `go` 不是可识别的命令，需要把 Go 的 `bin` 目录加入 `PATH`（当前机器位于 `D:\dev\go\bin`）。

## 快速开始

```powershell
# 1. 基于模板创建本地配置
Copy-Item .env.example .env
# 编辑 .env，填入 SPARK_MYSQL_DSN（本地数据库为 switch），并设置独立的 SPARK_ADMIN_API_KEY

# 2. 在项目根目录启动服务
# 首次启动会自动创建数据表；数据库里还没有模型也可以启动，启动日志会告警。
# 之后用下方“管理接口”添加上游与模型即可（无需重启），也可以直接执行 SQL。
go run ./cmd/spark-switch

# 3. 另开一个终端检查健康状态（不需要 API Key）
curl.exe http://localhost:8080/healthz
# 期望输出：{"status":"ok"}

# 4. 调用受保护的调试接口，需要携带 API Key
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
| `SPARK_ADMIN_API_KEY` | 空（管理接口全部 401） | `/admin/...` 管理接口的访问 Key，必须与 `SPARK_API_KEY` 不同；建议使用随机长字符串 |
| `SPARK_MYSQL_DSN` | 必填 | MySQL 连接串；启动时加载 `upstreams`/`ai_models`，并把请求日志写入 `request_logs` |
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

MySQL 同时保存上游 AI 配置（`upstreams`、`ai_models`）和请求日志（`request_logs`）。`SPARK_MYSQL_DSN` 是必填项：服务启动时会连接数据库、执行迁移并加载启用的 AI 配置。生产环境请由部署平台注入 DSN，不要把真实账号密码写进 `.env.example` 或仓库。详见下方“MySQL 存储”。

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
- 对聊天请求额外记录 `model_code`、`usage_found`；上游返回 usage 时再记录 `prompt_tokens`、`completion_tokens`、`total_tokens`、`cached_tokens`、`reasoning_tokens`。

示例（单行结构日志，字段顺序可能略有不同）：

```text
time=... level=INFO msg=请求完成 request_id=... method=POST path=/v1/chat/completions status=200 duration_ms=123 remote_addr=... model_code=deepseek-flash usage_found=true prompt_tokens=31 completion_tokens=97 total_tokens=128 cached_tokens=0 reasoning_tokens=46
```

用量来源：

- 非流式响应：解析上游 JSON 顶层的 `usage` 字段；
- 流式响应：边转发 SSE 边用 `io.TeeReader` 收集 `data:` 块，解析最后一个包含 `usage` 的对象；
- 如果上游没有返回 usage（例如流式请求未要求返回用量），日志会记录 `usage_found=false`，当前不做本地 token 估算。

重要限制：

- 只记录元信息和用量，不记录请求体、响应体、提示词内容、Authorization 或任何 API Key；
- 结构化日志始终输出；聊天请求的日志和用量还会同步写入 MySQL 的 `request_logs` 表；
- 请求日志写入数据库发生在模型响应写出之后；数据库写入失败只记录错误日志，不会把已经成功的模型响应改成失败；
- 非流式响应会先完整读取并解析 usage 后再写回客户端；流式响应不缓存整段内容；
- 上游自己的 `X-Request-ID` 会被忽略，网关始终使用自己生成的 ID，避免同一次请求出现两个不同的关联 ID。

## MySQL 存储

本地使用 MySQL 8.0，当前数据库为 `switch`。连接信息通过 `SPARK_MYSQL_DSN` 配置，只放在本地 `.env` 或部署环境的 Secret 中，不要提交到仓库：

```dotenv
SPARK_MYSQL_DSN=user:password@tcp(127.0.0.1:3306)/switch?charset=utf8mb4&parseTime=true&loc=UTC
```

服务启动时会：

1. 打开 MySQL 连接池并调用 `Ping` 验证连接，连接失败则启动失败；
2. 执行 `internal/store/migrations` 下的内嵌 SQL 迁移，并把已执行版本记录到 `schema_migrations`；
3. 从数据库加载启用的上游（`upstreams`）和模型路由（`ai_models`），构建 provider 与 Router；管理接口修改配置后也会触发同样的加载并热替换路由；
4. 每次带 `model_code` 的聊天请求处理完成后，把一条记录写入 `request_logs`。

### 表结构

内嵌迁移会创建/更新以下表（迁移记录在 `schema_migrations`）：

- `upstreams`：上游 AI 服务，包含 `id`、`name`（唯一）、`protocol`、`base_url`、`api_key`、`enabled`、`created_at`、`updated_at`；
- `ai_models`：模型路由，包含 `id`、`model_code`（唯一，客户端展示/请求模型代号）、`upstream_model`（实际发给上游的模型名）、`upstream_id`（外键到 `upstreams.id`）、`enabled`、`created_at`、`updated_at`；
- `request_logs`：请求日志与 token 用量，包含 `id`、`user_id`（预留，当前为 NULL）、`request_id`（唯一）、`model_code`、`status_code`、`duration_ms`、`usage_found`、`prompt_tokens`、`completion_tokens`、`total_tokens`、`cached_tokens`、`reasoning_tokens`、`created_at`。

### 配置上游和模型

启动时只加载 `enabled=1` 的上游和模型；`protocol` 目前支持 `openai`（OpenAI Chat Completions 兼容协议）。服务允许在没有任何模型的情况下启动（启动日志会告警），此时聊天请求返回 400 `unsupported model`；推荐通过下方“管理接口”配置，增加后立即生效。也可以直接执行 SQL：

```sql
-- 新增上游：DeepSeek 使用 OpenAI 兼容协议
INSERT INTO upstreams (name, protocol, base_url, api_key, enabled)
VALUES ('deepseek', 'openai', 'https://api.deepseek.com', 'sk-你的DeepSeekAPIKey', 1);

-- 把模型代号路由到该上游；upstream_model 是实际发给上游的模型名
INSERT INTO ai_models (model_code, upstream_model, upstream_id, enabled)
SELECT 'deepseek-flash', 'deepseek-flash', id, 1 FROM upstreams WHERE name = 'deepseek';

INSERT INTO ai_models (model_code, upstream_model, upstream_id, enabled)
SELECT 'deepseek-v4-pro', 'deepseek-v4-pro', id, 1 FROM upstreams WHERE name = 'deepseek';

-- 同一个上游模型可以配置多个展示/路由模型代号（例如优惠模型名）
INSERT INTO ai_models (model_code, upstream_model, upstream_id, enabled)
SELECT 'deepseek-flash-promo', 'deepseek-flash', id, 1 FROM upstreams WHERE name = 'deepseek';
```

说明：

- `model_code` 是客户端请求体里的 `model` 代号；`upstream_model` 是实际发给上游的模型名；转发前网关只改写请求体的 `model` 字段，`messages`、`stream` 等字段不变；
- 多个 `model_code` 可以指向同一个 `upstream_model`，适合做优惠模型别名；旧版本或手工 SQL 写入的历史数据如果 `upstream_model` 为空，迁移或读取时会回退为 `model_code`；
- 如果某个启用的模型引用了未启用的上游，路由构建会失败；
- 推荐通过管理接口修改上游 Key，写库后立即热加载；直接修改数据库不会自动通知服务，需要重启后生效；
- 上游 API Key 当前以明文保存在数据库中，仅用于本地开发；生产环境应加密存储或者由密钥管理系统注入。

### 请求日志落库

`request_logs` 只保存元信息和用量，不保存提示词、响应体或任何 API Key：

- `user_id` 是预留给后续用户体系的主键，当前没有用户表时写入 NULL；
- 只有带 `model_code` 的聊天请求会入库；`/healthz`、`/v1/ping` 以及未解析出模型就失败的请求不会入库；
- 落库使用独立的 context 和 2 秒超时，写库失败只记录 `写入请求日志失败` 错误日志，不影响已经返回给客户端的模型响应。

查询示例：

```sql
SELECT user_id, request_id, model_code, status_code, duration_ms,
       prompt_tokens, completion_tokens, total_tokens, created_at
FROM request_logs
ORDER BY id DESC
LIMIT 20;
```

实现说明：

- 当前使用 `database/sql` + `github.com/go-sql-driver/mysql`，没有引入 ORM；
- 迁移文件位于 `internal/store/migrations/`（`0001_create_request_logs.sql`、`0002_create_upstreams.sql`、`0003_create_ai_models.sql`、`0004_alter_request_logs_user_and_model_code.sql`、`0005_add_ai_models_upstream_model.sql`、`0006_backfill_ai_models_upstream_model.sql`）；
- 本地开发使用 root 账号只是为了方便，生产环境应使用最小权限的专用账号，并把 DSN 放进 Secret 管理。



## 管理接口（配置上游与模型）

除了直接写 SQL，也可以通过受保护的 HTTP 接口手动配置上游 API 和模型路由。管理接口使用**独立的管理 Key**，与客户端 `SPARK_API_KEY` 隔离。

在本地 `.env` 中设置：

```dotenv
SPARK_ADMIN_API_KEY=请替换成足够长的随机字符串
```

请求头携带 `Authorization: Bearer <SPARK_ADMIN_API_KEY>`。未配置该变量时，所有管理接口返回 401；客户端 Key 也不能访问管理接口。

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| `GET` | `/admin/upstreams` | 查看全部上游（含禁用），不返回 `api_key` |
| `POST` | `/admin/upstreams` | 新增上游（接口地址、Key、protocol） |
| `PATCH` | `/admin/upstreams/{id}` | 修改上游，只传要改的字段；不传 `api_key` 表示保留原 Key |
| `DELETE` | `/admin/upstreams/{id}` | 删除上游；仍被模型引用时返回 409 |
| `GET` | `/admin/models` | 查看全部模型路由（含禁用） |
| `POST` | `/admin/models` | 新增模型 |
| `PATCH` | `/admin/models/{id}` | 修改模型、启用/禁用模型 |
| `DELETE` | `/admin/models/{id}` | 删除模型 |
| `POST` | `/admin/models/test` | 按上游和模型名测试模型能否返回 OK |

所有写操作成功后会立即从数据库重新加载配置并原子替换 Router，**不需要重启服务**。若重载失败（例如数据库中已有其他无效配置，或重载期间数据库不可用），接口返回 500，旧路由保持不变。

模型状态：模型对象的 `enabled`（true 启用 / false 禁用）是可写状态；接口响应中同时提供只读的 `status`（`enabled` / `disabled`）方便前端展示。使用 `PATCH /admin/models/{id}` 传 `{"enabled":false}` 禁用、传 `{"enabled":true}` 启用，`DELETE /admin/models/{id}` 删除。

### 新增上游

```powershell
$adminKey = '<SPARK_ADMIN_API_KEY>'
$body = '{"name":"deepseek","protocol":"openai","base_url":"https://api.deepseek.com","api_key":"sk-你的Key","enabled":true}'
$body | curl.exe -sS -X POST http://localhost:8080/admin/upstreams `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

响应示例（`api_key` 只入不返，只返回 `has_api_key`）：

```json
{"id":1,"name":"deepseek","protocol":"openai","base_url":"https://api.deepseek.com","enabled":true,"has_api_key":true}
```

- `protocol` 当前只支持 `openai`；
- `base_url` 必须是 http 或 https，写入时会去掉末尾的 `/`；
- 创建时 `api_key` 必填；`enabled` 默认 `true`；
- 新增的上游会被立即加载，但还需要至少一个启用的模型才能被客户端使用。

### 新增模型

用 `GET /admin/upstreams` 拿到上游 `id` 后：

```powershell
$body = '{"model_code":"deepseek-flash","upstream_model":"deepseek-flash","upstream_id":1,"enabled":true}'
$body | curl.exe -sS -X POST http://localhost:8080/admin/models `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

响应示例：

```json
{"id":1,"model_code":"deepseek-flash","upstream_model":"deepseek-flash","upstream_id":1,"enabled":true,"status":"enabled"}
```

- `model_code` 必须唯一，它是客户端请求体里的 `model` 代号，也是日志里记录的模型代号；
- `upstream_model` 是实际发给上游的模型名；不传时默认等于 `model_code`；
- 多个 `model_code` 可以指向同一个 `upstream_model`，例如 `gpt-4o-mini-promo` 和 `gpt-4o-mini` 都映射到上游模型 `gpt-4o-mini`；
- `upstream_id` 必须指向存在的上游；启用的模型必须挂在启用的上游上；
- 创建成功后可以立即调用 `POST /v1/chat/completions` 使用该模型；网关会把请求体的 `model` 改写为 `upstream_model` 后再发给上游。

### 修改、启用/禁用与删除

```powershell
# 修改上游 API Key（不传 api_key 时保留原值）
$body = '{"api_key":"sk-新的Key"}'
$body | curl.exe -sS -X PATCH http://localhost:8080/admin/upstreams/1 -H "Authorization: Bearer $adminKey" -H "Content-Type: application/json" --data-binary "@-"

# 禁用模型
$body = '{"enabled":false}'
$body | curl.exe -sS -X PATCH http://localhost:8080/admin/models/1 -H "Authorization: Bearer $adminKey" -H "Content-Type: application/json" --data-binary "@-"

# 修改上游模型名映射（不传 upstream_model 时保留原值）
$body = '{"upstream_model":"gpt-4o"}'
$body | curl.exe -sS -X PATCH http://localhost:8080/admin/models/1 -H "Authorization: Bearer $adminKey" -H "Content-Type: application/json" --data-binary "@-"

# 删除（先删模型，再删上游）
curl.exe -sS -X DELETE http://localhost:8080/admin/models/1 -H "Authorization: Bearer $adminKey"
curl.exe -sS -X DELETE http://localhost:8080/admin/upstreams/1 -H "Authorization: Bearer $adminKey"
```

- `PATCH` 至少传一个字段；`api_key` 和 `upstream_model` 都不允许改成空字符串；
- 修改 `model_code` 会让旧展示代号立即失效，修改 `upstream_model` 会改变实际发往上游的模型名；
- 上游下仍有启用的模型时不能禁用上游；仍有任何模型（包括禁用）引用时不能删除上游；两种情况都返回 409，需要先处理这些模型；
- 禁用模型后立即从路由表移除，对应请求返回 400 `unsupported model`；重新启用后立即恢复；
- 管理接口不返回上游 `api_key`；要看是否已配置只能看 `has_api_key`；
- 直接修改 MySQL 不会自动触发重载，需要重启服务；通过管理接口写入才会主动 Reload。

### 测试模型可用性

使用 `POST /admin/models/test` 测试指定上游上的模型能否返回 OK，需要管理 Key。该接口直接接收上游和模型名，不要求 `ai_models` 中已经存在对应记录，因此适合在保存前验证；测试已保存模型时传它的 `upstream_id` 和 `upstream_model` 即可。

请求体：

```json
{"upstream_id":1,"model":"deepseek-chat"}
```

- `upstream_id`：上游 id，必须存在；启用的和禁用的上游都可以测试；
- `model`：实际发给上游的模型名（对应 `ai_models.upstream_model`，不是客户端展示的 `model_code`）。

网关会向该上游发送一次非流式 Chat Completions 请求，提示词固定为 `返回OK`。

成功响应示例（HTTP 200）：

```json
{"ok":true,"upstream_id":1,"model":"deepseek-chat","reply":"OK","status_code":200,"latency_ms":812}
```

失败时同样返回 HTTP 200，通过 `ok=false` 和 `error` 表示测试结论：

```json
{"ok":false,"upstream_id":1,"model":"bad-model","reply":"","error":"upstream returned status 404","status_code":404,"latency_ms":120}
```

- `ok=true` 的条件：上游返回 2xx、能解析出 assistant 文本，且回复去除首尾空白、常见引号和结尾标点（`. ! ！。`）后忽略大小写等于 `OK`；
- 上游不可达、鉴权失败、非 2xx、超时（最长等待 60 秒）或回复不是 OK 时，返回 HTTP 200 + `ok=false`，具体原因在 `error`；
- 请求本身不合法（缺少字段、未知字段、上游不存在）仍返回 400/404；
- 每次测试都会真实调用上游，可能消耗 token；测试结果不会写入 `request_logs`。

> 管理 Key 是本地开发/自用的管理凭证，必须与客户端 Key 区分，不要提交到 Git；后续接入用户体系后应增加角色、审计与更细粒度权限。管理接口不会把请求体（其中可能含 `api_key`）写入日志。

## API 鉴权（开发阶段）

当前还没有用户表和用户 Key 表（MySQL 目前保存上游 AI 配置与请求日志），先用一把固定的开发用 API Key 保护所有 `/v1/` 业务接口。

**当前固定 Key：**

```text
h0B1AXN34yUmK4xr
```

- 长度 16 位，由大小写字母和数字组成，使用 `crypto/rand` 生成；
- 请求时放在请求头：`Authorization: Bearer h0B1AXN34yUmK4xr`；
- 生效范围是 `/v1/` 及其下所有路由（当前为 `GET /v1/ping` 调试接口、`GET /v1/models` 可用模型列表和 `POST /v1/chat/completions` 聊天代理），以后新增的 `/v1/...` 接口也会自动经过鉴权；
- `/healthz` 是运维探针，不需要 API Key；
- 如果没有配置 `SPARK_API_KEY`，启动日志会打印告警，所有 `/v1/` 请求一律返回 401（fail closed）。

> 这把 Key 只是开发联调用固定值，已经公开在 README 和 `.env.example` 中，**不能用于生产**。接入用户体系后，应改为每个用户独立的 Key，并支持吊销、额度与限流；生产环境通过部署平台的 Secret 注入真实 Key。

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

## 可用模型列表（客户端）

前端展示模型选择器时使用 `GET /v1/models`，该接口位于客户端 API 组，需要客户端 Key：

```powershell
$clientKey = '<SPARK_API_KEY>'
curl.exe -H "Authorization: Bearer $clientKey" http://localhost:8080/v1/models
```

行为：

- 只返回启用上游下的启用模型，按上游分组；没有可用模型的上游不会返回空分组；
- 每个分组包含上游 `id`、`name`、`protocol` 和 `models` 列表，不暴露上游 `base_url`、`api_key`；
- 每个模型项包含 `model_code`（客户端请求使用的代号）和 `upstream_model`（实际发给上游的模型名）；
- 模型不存在或全部禁用时返回 `{"upstreams":[]}`；
- 模型的启用、禁用、删除和映射修改通过 [管理接口](#管理接口配置上游与模型) 完成。

响应示例：

```json
{
  "upstreams": [
    {
      "id": 1,
      "name": "deepseek",
      "protocol": "openai",
      "models": [
        {
          "model_code": "deepseek-flash",
          "upstream_model": "deepseek-flash"
        }
      ]
    }
  ]
}
```

## 聊天代理

聊天代理使用 OpenAI Chat Completions 兼容协议。上游配置来自 MySQL（`upstreams` / `ai_models`），启动时由 `aiconfig.Manager` 加载并构建 provider 与 Router；管理接口修改配置后会触发热重载，无需重启。环境变量不再配置上游 URL、Key 或模型路由。DeepSeek 的接口说明见 [DeepSeek API 文档](https://api-docs.deepseek.com/zh-cn/)。

客户端请求体必须包含 `model`（展示模型代号），例如 `deepseek-flash` 或你自定义的优惠模型代号。网关在 `ai_models` 中查找启用且匹配的 `model_code`，并在转发前把请求体的 `model` 改写为该记录的 `upstream_model`（两者相同时不改写），再转发到对应上游的：

```text
{upstream.base_url}/chat/completions
```

### 模型路由与扩展其他上游

- 请求体必须包含非空的 `model`；缺少时返回 400 `model is required`；
- `model` 必须匹配某个启用的 `ai_models.model_code`；没有配置路由时返回 400 `unsupported model: <model>`，不会向任何上游发请求；
- 一个模型通过 `upstream_id` 关联一个上游，同一个上游可以挂多个模型；上游由 `upstreams` 表中的 `protocol`、`base_url`、`api_key` 描述；
- `model_code` 是客户端请求和日志使用的模型代号，`upstream_model` 是实际发往上游的模型名；转发前只改写请求体的 `model` 字段，`messages`、`stream`、`thinking` 等其他字段保持不变；
- 多个不同的 `model_code` 可以映射到同一个 `upstream_model`，因此可以为同一个上游模型配置多个优惠/展示模型代号；
- 启动时和管理接口触发重载时都会校验配置：上游必须提供 `name`、`protocol`、`base_url`、`api_key`，模型必须提供 `upstream_model` 且引用的上游必须已启用；启动时校验失败会直接退出，运行时重载失败则保留旧路由。

例如：

```text
客户端请求 model:           gpt-4o-mini-promo
ai_models.model_code:       gpt-4o-mini-promo
ai_models.upstream_model:   gpt-4o-mini
实际发往上游的 model:        gpt-4o-mini
request_logs.model_code:    gpt-4o-mini-promo
```

上游服务的统一接口定义在 [internal/provider/provider.go](internal/provider/provider.go)：

```go
type ChatProvider interface {
    ChatCompletions(ctx context.Context, body []byte) (*http.Response, error)
}
```

`provider.Client` 实现了这个接口（OpenAI 兼容协议），聊天 handler 只依赖 `router.Target` 中的 `Provider`。后续接入其他模型时：

1. 如果仍是 OpenAI 兼容协议：通过管理接口或 SQL 在 `upstreams` 表新增一条 `protocol='openai'` 的记录，再在 `ai_models` 中配置 `model_code` 和 `upstream_model`，无需改代码；
2. 如果是 Anthropic/Gemini 等非 OpenAI 协议：实现一个新的 `provider.ChatProvider` 类型，并在 `internal/aiconfig/manager.go` 构建 provider 的 `switch upstream.Protocol` 中增加对应分支；之后同样通过数据库配置启用；
3. `router.Router` 与聊天 handler 的接口保持不变。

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

- **请求**：读取完整 JSON 请求体（上限 10 MiB），空请求、非法 JSON 或缺少 `model` 返回 400；按 `model` 匹配 `model_code` 后，把请求体的 `model` 改写为 `upstream_model`（相同时不改写），messages、stream、thinking 等其他字段原样透传给上游，由上游校验。
- **模型路由**：请求体中的 `model` 必须匹配数据库中启用状态的 `ai_models.model_code`；网关按 `upstream_id` 把模型路由到 `upstreams` 中的上游实现，并把请求体的 `model` 替换为 `upstream_model`，未配置的模型返回 400，不会请求任何上游。
- **鉴权**：调用方必须携带自己的 `Authorization: Bearer <SPARK_API_KEY>`；转发到上游时会替换为对应 `upstreams.api_key` 的 `Authorization: Bearer <上游 Key>`，客户端的 Authorization 不会被转发。
- **响应头**：过滤 `Connection`、`Transfer-Encoding` 等逐跳头和 `Content-Length`，其余上游响应头（如 `Content-Type`、`Retry-After`）透传。
- **错误映射**：
  - 上游配置缺少 api_key：启动阶段与管理接口都会拒绝；运行期若上游实现返回未配置错误，映射为 503 `upstream is not configured`；
  - 上游返回 401/403（说明数据库中该上游的 api_key 无效或无权）：统一转换为 502 `upstream authentication failed`，不把 401 原样返回，也不透传上游响应体；
  - 上游网络错误：502；上游超时：504；
  - 上游其他状态（如 400、429、5xx）：状态码和响应体原样透传。
- **超时与取消**：上游 HTTP Client 不设置会掐断 SSE 的总超时，只设置拨号、TLS、响应头超时；调用方的 `context` 会传递到上游请求，客户端断开时上游请求随之取消。
- **日志**：不记录请求体（可能包含用户提示词）、响应体和上游 API Key；访问日志记录 request_id、方法、路径、状态码、耗时、model_code 与 token 用量，详见“日志”章节。
- **尚未实现**：多上游权重与优先级调度、重试/故障转移、用户体系、基于模型代号的优惠定价/费用计算、用量统计；这些在后续 M2/M3 中实现。

实现位置：上游接口在 `internal/provider/provider.go`，OpenAI 兼容客户端在 `internal/provider/client.go`，模型路由在 `internal/router/router.go`，AI 配置构建与热重载在 `internal/aiconfig/manager.go`，token 用量解析在 `internal/usage/usage.go`，MySQL 存储与管理 CRUD 在 `internal/store/`（`store.go`、`ai_config.go`、`admin.go`、`migrate.go`），聊天代理 handler 在 `internal/server/chat.go`，可用模型列表在 `internal/server/models.go`，管理接口在 `internal/server/admin.go`，模型可用性测试在 `internal/server/model_check.go`，鉴权在 `internal/server/auth.go`，HTTP 路由注册在 `internal/server/server.go`。

## 构建与测试

```powershell
go build -o bin/spark-switch.exe ./cmd/spark-switch
go vet ./...
go test ./...
go test -race ./...   # 需要 C 编译器（mingw-w64），没有时可先跳过
```

## 这个骨架里值得理解的几个 Go 习惯

- **错误显式返回**：每个可能失败的调用都返回 `error`，用 `fmt.Errorf` 加 `%w` 包装并保留调用链。
- **启动失败就退出**：配置、数据库或路由构建错误立即返回，不带着问题运行；空模型是合法状态，启动时告警，之后可通过管理接口补齐。
- **配置分层**：`.env` 负责进程级配置（端口、日志、MySQL DSN、客户端与管理 Key）；上游 AI 配置（`upstreams`）与模型路由（`ai_models`）从 MySQL 加载。
- **context 控制生命周期**：`signal.NotifyContext` 把退出信号变成 `ctx.Done()`；优雅关闭使用新的 `context.WithTimeout`。
- **请求级观测**：`accessLog` 生成 `request_id` 并通过 context 传递请求状态；handler 只把模型和 usage 写入状态，最后由中间件统一输出一条“请求完成”日志。
- **goroutine + channel**：`server.Run` 把阻塞的 `ListenAndServe` 放进 goroutine，用 channel 传回错误。
- **依赖从外部传入**：`New(cfg, server.Dependencies{...})` 手工装配依赖，依赖集合放在结构体中，新增依赖时不用不断修改参数列表；明确、可测试，暂时不需要 DI 框架。
- **存储接口隔离**：访问日志中间件只依赖 `store.RequestLogWriter` 接口，管理 handler 依赖 `AdminStore`、`ConfigReloader` 接口；测试用内存实现，生产使用 `MySQLStore` 和 `aiconfig.Manager`。
- **原子热更新**：`Router` 用 `sync.RWMutex` 保护路由表，`Replace` 先完整校验新路由再一次性替换；`aiconfig.Manager` 串行化重载并在失败时保留旧路由，避免一次错误配置影响正在服务的请求。
- **面向接口**：`provider.ChatProvider` 定义上游能力，DeepSeek 客户端实现它；新增协议只需实现接口并在 `main.go` 的 protocol 分支中接入，新增 OpenAI 兼容上游则只需在数据库配置，聊天 handler 不用改。
- **多目标日志**：用 `io.MultiWriter` 同时写控制台和文件；用 `slog.Handler` 切换输出格式，日志调用处不用改。
- **中间件是函数**：`accessLog(logger)(mux)`、`requireAPIKey(authenticator)(apiMux)` 都返回一个新的 `http.Handler`，不依赖第三方框架。
- **流式转发**：用 `http.NewResponseController` 找到底层 Flush 能力，SSE 每读一块就写出并 Flush；包装 `ResponseWriter` 的中间件通过 `Unwrap` 保留该能力。
- **测试不占端口**：用 `httptest` 直接调用 handler；流式与取消场景用真实 `httptest.Server` 验证“边收边发”和取消传播。

## 下一步（M2）

1. 为多个上游增加权重、优先级与健康检查；
2. 管理接口接入用户权限与审计日志，并将上游 API Key 加密存储；
3. 在尚未向客户端写出任何字节之前做有限重试与失败转移；
4. 基于 `model_code` 实现优惠定价/费用计算，并基于 `request_logs` 增加用量查询与按用户/模型的统计（不记录提示词正文）；
5. 增加更完整的可观测性指标（如 Prometheus）。
