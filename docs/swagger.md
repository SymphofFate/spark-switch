# spark-switch API 文档

> Swagger / OpenAPI 风格的 Markdown 接口文档
>
> 本文是手写的静态文档，**不是可执行的 OpenAPI YAML/JSON**；不依赖 Swagger UI、swag 或任何第三方库，也不会被服务加载或影响运行时。

| 项目 | 值 |
| --- | --- |
| 文档标题 | spark-switch API |
| API 版本 | v1 |
| Base URL | `http://localhost:8080`（由 `SPARK_HTTP_ADDR` 决定） |
| 请求格式 | JSON（流式聊天响应为 SSE） |
| 鉴权方式 | Bearer Token（用户登录 Token；管理 Key 或管理员登录 Token） |
| 文档同步日期 | 2026-12-19 |

前端开发时可以直接按照本文的接口、字段和示例对接。所有示例中的 `<登录接口返回的 Token>` 请替换为调用 `POST /v1/auth/login` 得到的 `token`；管理接口使用 `<SPARK_ADMIN_API_KEY>` 或 admin 角色用户的登录 Token，管理凭证不要写入公开前端或提交到仓库。`.env` 中已不再有 `SPARK_API_KEY`。

---

## 目录

- [1. 接口总览](#1-接口总览)
- [2. 鉴权](#2-鉴权)
- [3. 通用约定](#3-通用约定)
- [4. 运维探针](#4-运维探针)
- [5. 客户端 API](#5-客户端-api)
- [6. 管理 API](#6-管理-api)
- [7. 数据模型（Schemas）](#7-数据模型schemas)
- [8. 前端联调指南](#8-前端联调指南)
- [9. 当前未提供的接口](#9-当前未提供的接口)

---

## 1. 接口总览

### 1.1 Tags

| Tag | 前缀 | 用途 | 鉴权 |
| --- | --- | --- | --- |
| Health | `/healthz` | 运维存活探针 | 无 |
| Auth API | `/v1/auth` | 注册、登录、退出登录、查询当前用户 | 注册/登录公开；退出/me 需要 `UserToken` |
| Client API | `/v1` | 客户端调用模型、查询可用模型 | `UserToken`（登录 Token） |
| Admin API | `/admin` | 配置上游 API、模型路由、用户并测试模型 | `AdminCredential`（管理 Key 或 admin 用户 Token） |

### 1.2 端点列表

| 方法 | 路径 | Tag | 操作 ID | 鉴权 | 说明 |
| --- | --- | --- | --- | --- | --- |
| `GET` | `/healthz` | Health | `healthz` | 无 | 存活检查 |
| `POST` | `/v1/auth/register` | Auth API | `register` | 无 | 公开注册普通用户（受 `SPARK_AUTH_ALLOW_REGISTER` 控制） |
| `POST` | `/v1/auth/login` | Auth API | `login` | 无 | 邮箱密码登录，返回登录 Token |
| `POST` | `/v1/auth/logout` | Auth API | `logout` | UserToken | 删除当前 Token |
| `GET` | `/v1/auth/me` | Auth API | `me` | UserToken | 当前登录用户信息 |
| `GET` | `/v1/ping` | Client API | `ping` | UserToken | 鉴权调试 |
| `GET` | `/v1/models` | Client API | `listAvailableModels` | UserToken | 可用的启用模型，按上游分组 |
| `POST` | `/v1/chat/completions` | Client API | `chatCompletions` | UserToken | 聊天代理，支持 JSON 与 SSE |
| `GET` | `/admin/upstreams` | Admin API | `listUpstreams` | AdminCredential | 上游列表（含禁用） |
| `POST` | `/admin/upstreams` | Admin API | `createUpstream` | AdminCredential | 新增上游 |
| `PATCH` | `/admin/upstreams/{id}` | Admin API | `updateUpstream` | AdminCredential | 部分更新上游 |
| `DELETE` | `/admin/upstreams/{id}` | Admin API | `deleteUpstream` | AdminCredential | 删除上游 |
| `GET` | `/admin/models` | Admin API | `listModels` | AdminCredential | 模型路由列表（含禁用） |
| `POST` | `/admin/models` | Admin API | `createModel` | AdminCredential | 新增模型路由 |
| `PATCH` | `/admin/models/{id}` | Admin API | `updateModel` | AdminCredential | 部分更新模型路由（含启用/禁用） |
| `DELETE` | `/admin/models/{id}` | Admin API | `deleteModel` | AdminCredential | 删除模型路由 |
| `POST` | `/admin/models/test` | Admin API | `testModel` | AdminCredential | 测试指定上游模型能否返回 OK |
| `GET` | `/admin/users` | Admin API | `listUsers` | AdminCredential | 用户列表（不含密码哈希） |
| `POST` | `/admin/users` | Admin API | `createUser` | AdminCredential | 创建用户（可指定角色与启用状态） |
| `PATCH` | `/admin/users/{id}` | Admin API | `updateUser` | AdminCredential | 修改用户（展示名、密码、角色、启用状态） |
| `DELETE` | `/admin/users/{id}` | Admin API | `deleteUser` | AdminCredential | 删除用户并吊销其全部会话 |

### 1.3 路径与状态码约定

- 路径和 HTTP 方法由 Go `http.ServeMux` 精确匹配。
- 已注册路径但方法不支持时返回 `405 Method Not Allowed`。
- 未注册路径返回 `404 Not Found`。
- 网关自己生成的 JSON 响应（健康检查、ping、管理接口、错误响应）使用 `application/json; charset=utf-8`；聊天成功响应的 Content-Type 和响应体由上游透传。
- 所有请求都会经过访问日志中间件；响应头会带 `X-Request-ID`，排查问题时请提供该值。

---

## 2. 鉴权

### 2.1 Security Schemes

| Scheme | Header | 凭证来源 | 适用接口 |
| --- | --- | --- | --- |
| `UserToken` | `Authorization: Bearer <登录 Token>` | `POST /v1/auth/login` 返回的随机 Token，保存在 Redis | `/v1/...` 中除注册/登录外的接口 |
| `AdminCredential` | `Authorization: Bearer <SPARK_ADMIN_API_KEY 或 admin 用户 Token>` | 环境变量管理 Key，或 admin 角色用户的登录 Token | `/admin/...` |
| 无 | 不需要 | - | `/healthz`、`POST /v1/auth/register`、`POST /v1/auth/login` |

说明：

- 登录 Token 是 32 字节随机数的 base64url 编码（43 个字符），**不是 JWT**，本身不包含用户信息，也不可被反向解码；Redis 中 `spark:auth:token:<token>` 的 value 是用户信息 JSON，并带 TTL（`SPARK_AUTH_TOKEN_TTL`，默认 `168h`）。
- `Authorization` 必须使用 `Bearer <凭证>`；Bearer 大小写不敏感，但只能有方案名和凭证两部分，多余内容会被视为无效。
- 退出登录只删除当前 Token；管理员禁用用户、重置密码、变更角色、删除用户会吊销该用户全部 Token。
- 普通用户 Token 不能访问 `/admin/...`，返回 `403 admin privileges required`。
- 未配置 `SPARK_ADMIN_API_KEY` 时，只有 admin 角色用户 Token 能访问管理接口；没有管理员用户时管理接口全部返回 `401`。
- 凭证缺失、格式错误、Token 不存在/已过期/已吊销返回 `401`；Redis 故障返回 `503 authentication service unavailable`，不会误报为 `401`。
- 不要将 Token/管理 Key 放在 URL 查询参数中；管理 Key 不应打包进面向公众的浏览器前端。
- `.env` 中已不再有 `SPARK_API_KEY`，配置了也不会被使用。

### 2.2 401 响应

```http
HTTP/1.1 401 Unauthorized
Content-Type: application/json; charset=utf-8
WWW-Authenticate: Bearer
X-Request-ID: 6f1f0f1a8e874f03bfef0f8b1f0f1a8e
```

```json
{
  "error": "invalid or missing token"
}
```

管理接口凭证无效时 `error` 为 `invalid or missing credentials`；登录接口密码错误时 `error` 为 `invalid email or password`，响应格式相同。鉴权存储（Redis）故障时返回 `503`，`error` 为 `authentication service unavailable`。

---

## 3. 通用约定

### 3.1 请求头

| Header | 必需 | 说明 |
| --- | --- | --- |
| `Authorization` | 受保护接口必需 | `Bearer <用户登录 Token 或管理凭证>` |
| `Content-Type` | 建议（`POST` / `PATCH` JSON 请求） | `application/json`；网关解析请求体时不会强制检查此头 |
| `Accept` | 否 | 普通 JSON 请求可省略；SSE 请求可带 `text/event-stream`，实际由 `stream` 字段和上游响应决定 |

### 3.2 响应头

| Header | 说明 |
| --- | --- |
| `X-Request-ID` | 网关为每次请求生成的 32 位十六进制 ID；所有响应都会返回。上游自己的同名响应头会被忽略 |
| `Content-Type` | JSON 响应为 `application/json; charset=utf-8`；聊天成功响应由上游透传（JSON 或 `text/event-stream`） |
| `WWW-Authenticate` | `401` 时为 `Bearer` |

### 3.3 错误响应

除聊天接口成功透传的上游错误外，网关自己生成的错误使用统一格式：

```json
{
  "error": "错误描述"
}
```

`ErrorResponse` 模型：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `error` | string | 是 | 可读的错误信息；前端应优先按 HTTP 状态码处理 |

### 3.4 常见状态码

| 状态码 | 含义 | 出现场景 |
| --- | --- | --- |
| `200` | 成功 | 查询、更新、健康检查、登录、普通聊天 |
| `201` | 已创建 | 注册成功、管理接口新增成功 |
| `204` | 无响应体 | 退出登录、管理接口删除成功 |
| `400` | 请求不合法 | JSON 非法、缺少字段、字段校验失败、模型未配置、协议/URL 不合法等 |
| `401` | 鉴权失败 | 登录 Token 或管理凭证缺失/错误/过期/已吊销；登录密码错误 |
| `403` | 无权限 | 普通用户 Token 访问管理接口、账号被禁用、公开注册已关闭 |
| `404` | 资源不存在 | 管理接口按 id 更新/删除时未找到记录 |
| `405` | 方法不支持 | 路径存在但方法不匹配 |
| `409` | 冲突 | 邮箱、上游名称或模型代号重复、上游仍被引用/仍有启用模型 |
| `413` | 请求体过大 | 聊天请求超过 10 MiB，管理/认证请求超过各自上限 |
| `500` | 服务错误 | 数据库操作失败、管理配置写库后热加载失败等 |
| `502` | 上游错误 | 网络错误、上游鉴权失败、读取上游响应失败 |
| `503` | 服务不可用 | 鉴权存储（Redis）故障；或上游没有配置 API Key |
| `504` | 上游超时 | 请求上游超时 |

### 3.5 请求体大小限制

| 接口组 | 上限 |
| --- | --- |
| `/v1/chat/completions` | 10 MiB |
| `/v1/auth/register`、`/v1/auth/login` | 64 KiB |
| `/admin/upstreams`、`/admin/models`、`/admin/users` | 1 MiB |

管理接口和认证接口会拒绝未知 JSON 字段（按“invalid JSON body”返回 `400`）；聊天接口会读取 `model`，在存在映射时把请求体的 `model` 改写为 `upstream_model`，其余字段原样透传给上游。

---

## 4. 运维探针

### GET /healthz

**Tag**: Health · **操作 ID**: `healthz` · **鉴权**: 无

存活检查。只要进程能够处理请求就返回成功；当前**不检查**数据库或上游连通性。

**响应**

| 状态码 | Content-Type | 响应模型 |
| --- | --- | --- |
| `200` | `application/json; charset=utf-8` | [StatusResponse](#statusresponse) |

**响应示例**

```json
{
  "status": "ok"
}
```

---

## 5. 客户端 API

客户端接口统一挂在 `/v1/` 下，需要登录 Token；其中 `POST /v1/auth/register` 和 `POST /v1/auth/login` 是公开接口，不需要 Token。目前包括：认证接口（注册/登录/退出/me）、鉴权调试、可用模型列表和聊天代理。

### 5.1 GET /v1/ping

**Tag**: Client API · **操作 ID**: `ping` · **鉴权**: UserToken

用于确认服务、鉴权中间件和登录 Token 是否正常。

**请求**

不需要请求体。

```powershell
$token = '<登录接口返回的 Token>'
curl.exe -H "Authorization: Bearer $token" http://localhost:8080/v1/ping
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [StatusResponse](#statusresponse) | 鉴权成功 |
| `401` | [ErrorResponse](#errorresponse) | 登录 Token 缺失、无效或已过期 |

```json
{
  "status": "ok"
}
```

---

### 5.2 GET /v1/models

**Tag**: Client API · **操作 ID**: `listAvailableModels` · **鉴权**: UserToken

返回当前客户端可用的模型，按上游分组。只包含 `enabled=true` 的上游，以及这些上游下 `enabled=true` 的模型；没有可用模型的上游不返回空分组。上游的 `base_url` 和 `api_key` 不会返回。

**请求**

```powershell
$token = '<登录接口返回的 Token>'
curl.exe -H "Authorization: Bearer $token" http://localhost:8080/v1/models
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [AvailableModelListResponse](#availablemodellistresponse) | 可用的启用模型，按上游分组 |
| `401` | [ErrorResponse](#errorresponse) | 登录 Token 缺失、无效或已过期 |
| `500` | [ErrorResponse](#errorresponse) | 查询失败 |

**响应示例**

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
        },
        {
          "model_code": "deepseek-v4-pro",
          "upstream_model": "deepseek-v4-pro"
        }
      ]
    }
  ]
}
```

没有可用模型时返回：

```json
{
  "upstreams": []
}
```

> 多个 `model_code` 可以指向同一个 `upstream_model`；列表中会全部展示。前端把 `model_code` 作为聊天请求的 `model` 字段。

---

### 5.3 POST /v1/chat/completions

**Tag**: Client API · **操作 ID**: `chatCompletions` · **鉴权**: UserToken

聊天代理，兼容 OpenAI Chat Completions 协议。网关流程：

1. 读取 JSON 请求体并限制为 10 MiB；
2. 校验 `model` 字段，要求它匹配数据库中启用状态的 `ai_models.model_code`（客户端展示模型代号）；
3. 如果该记录的 `upstream_model` 与 `model_code` 不同，只把请求体中的 `model` 改写为 `upstream_model`；`messages`、`stream`、`thinking` 等其他字段保持不变；
4. 根据模型所属上游，把改写后的请求转发到 `{upstream.base_url}/chat/completions`，并用该上游的 `api_key` 替换 `Authorization` 头；
5. 上游返回 JSON 时原样返回，返回 `text/event-stream` 时逐块转发并 Flush。

> 现在支持“客户端模型代号 → 上游真实模型名”的映射：`ai_models.model_code` 是客户端请求里的 `model`，`ai_models.upstream_model` 是实际发给上游的模型名。多个 `model_code` 可以指向同一个 `upstream_model`，因此同一个上游模型可以配置多个展示/优惠模型代号。客户端模型代号仍会记录在 `request_logs.model_code` 和访问日志中。

**请求体字段**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model` | string | 是 | 客户端模型代号；必须匹配启用的 `ai_models.model_code`；转发前会被替换为该记录的 `upstream_model` |
| `messages` | array&lt;object&gt; | 通常由上游要求 | 消息数组；网关不校验，由上游校验。常见角色：`system`、`user`、`assistant`、`tool` |
| `stream` | boolean | 否 | 建议显式传 `true` / `false`；`true` 时上游通常返回 SSE |
| `temperature` | number | 否 | 透传给上游，范围由上游决定 |
| `top_p` | number | 否 | 透传给上游 |
| `max_tokens` | integer | 否 | 透传给上游 |
| `stream_options` | object | 否 | 透传给上游；例如上游支持时可传 `{"include_usage":true}` |
| `thinking` | object | 否 | DeepSeek 等上游的扩展字段，透传 |
| `tools`、`tool_choice`、`response_format` | - | 否 | OpenAI 兼容扩展字段，透传 |
| 其他字段 | any | 否 | 网关不解析，原样透传给上游 |

`messages` 中每个元素的常见结构：

```json
{
  "role": "user",
  "content": "你好"
}
```

`content` 可以是字符串，也可以是上游支持的内容数组；多模态字段同样透传，由上游校验。

**请求示例（非流式）**

```powershell
$token = '<登录接口返回的 Token>'
$body = '{"model":"deepseek-flash","messages":[{"role":"user","content":"你好"}],"stream":false}'
$body | curl.exe -sS -X POST http://localhost:8080/v1/chat/completions `
  -H "Authorization: Bearer $token" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

**请求示例（流式）**

```powershell
$token = '<登录接口返回的 Token>'
$body = '{"model":"deepseek-flash","messages":[{"role":"user","content":"你好"}],"stream":true}'
$body | curl.exe -N -sS -X POST http://localhost:8080/v1/chat/completions `
  -H "Authorization: Bearer $token" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

> Windows PowerShell 5.1 直接把 JSON 写在 `-d '...'` 中容易丢失双引号；示例用管道经 stdin 传入请求体。`-N` 关闭 curl 输出缓冲。

**响应：非流式（`stream: false`）**

| 项 | 值 |
| --- | --- |
| 状态码 | 上游返回的状态码（通常 `200`）；上游 `401/403` 会被网关改写为 `502` |
| Content-Type | 上游的 Content-Type（通常 `application/json`） |
| 响应体 | 上游响应体原样返回，网关不改写内容；只解析其中的 `usage` 用于日志 |

示例（实际内容由上游决定）：

```json
{
  "id": "chatcmpl-xxx",
  "object": "chat.completion",
  "created": 1730000000,
  "model": "deepseek-flash",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "你好！"
      },
      "finish_reason": "stop"
    }
  ],
  "usage": {
    "prompt_tokens": 31,
    "completion_tokens": 97,
    "total_tokens": 128
  }
}
```

**响应：流式（`stream: true`）**

| 项 | 值 |
| --- | --- |
| 状态码 | 上游返回的状态码（通常 `200`） |
| Content-Type | `text/event-stream`（由上游决定） |
| 响应体 | 上游 SSE 数据逐块原样转发；每块写出后立即 Flush |

典型 SSE 内容：

```text
data: {"id":"chatcmpl-xxx","choices":[{"index":0,"delta":{"content":"你"}}]}

data: {"id":"chatcmpl-xxx","choices":[{"index":0,"delta":{"content":"好"}}]}

data: {"id":"chatcmpl-xxx","choices":[],"usage":{"prompt_tokens":31,"completion_tokens":97,"total_tokens":128}}

data: [DONE]
```

前端注意：

- 以 `data: ` 开头的行才是事件数据；空行分隔事件；遇到 `data: [DONE]` 表示流结束。
- 流式响应由 `fetch` 的 `ReadableStream` 读取；`EventSource` 只支持 GET，不能直接用于这里的 POST 请求。
- 网关不缓存整段流；如果在上游开始返回之后连接中断，响应状态码已经写出，不能再改成 500/502。
- `usage` 不是网关强制返回的字段。上游是否在流中返回 `usage` 由上游和请求参数（例如 `stream_options`）决定；如果上游没有返回，请求日志中 `usage_found=false`，网关不做本地 token 估算。

**网关错误响应**

以下错误由网关生成，格式为 `ErrorResponse`：

| 状态码 | 示例 `error` | 触发条件 |
| --- | --- | --- |
| `400` | `request body must be a JSON object` | 请求体不是合法 JSON 对象 |
| `400` | `model is required` | `model` 缺失或为空 |
| `400` | `unsupported model: foo` | 模型未配置或已禁用 |
| `400` | `failed to read request body` | 读取请求体失败（非超限） |
| `401` | `invalid or missing token` | 登录 Token 缺失、无效或已过期 |
| `413` | `request body too large` | 请求体超过 10 MiB |
| `502` | `upstream authentication failed` | 上游返回 401/403（数据库中的上游 Key 无效或无权限） |
| `502` | `upstream request failed` | 连接上游失败等网络错误 |
| `502` | `failed to read upstream response` | 读取上游响应失败 |
| `503` | `upstream is not configured` | 上游没有配置 API Key（正常配置流程会在启动/重载时拦截） |
| `504` | `upstream request timed out` | 请求上游超时 |
| `500` | `failed to resolve model` | 路由解析出现非预期内部错误 |
| `500` | `failed to prepare upstream request` | 改写请求体中的 `model` 失败（极少见，会记录日志） |

**上游错误透传规则**

- 上游返回 `401` 或 `403`：网关转换为 `502` 和 `{"error":"upstream authentication failed"}`，**不会**把上游 401 原样返回，避免前端误以为自己的登录 Token 有问题。
- 上游返回其他错误状态码（例如 `400`、`429`、`500`、`503`）：状态码和响应体原样返回/透传；这些响应体不保证是网关的 `ErrorResponse` 格式。
- 上游响应头会透传，但会过滤逐跳头（`Connection`、`Transfer-Encoding` 等）、`Content-Length` 和上游自己的 `X-Request-ID`；网关保留自己生成的 `X-Request-ID`。

**请求生命周期**

- 不设置会截断 SSE 的总请求超时；客户端断开时，请求 context 取消并传递给上游。
- 非流式响应会完整读取上游响应后再返回给调用方，以便解析 usage。

---

### 5.4 认证接口

认证接口用于注册用户、登录获取 Token、退出登录和查询当前用户。主账号使用**邮箱 + 密码**登录：`email` 唯一、不区分大小写，密码使用 bcrypt 哈希保存；当前不发送邮箱验证码，暂不支持邮箱找回密码。注册/登录公开，不需要 Token；退出登录和 `me` 需要 `Authorization: Bearer <登录 Token>`。

#### POST /v1/auth/register

**Tag**: Auth API · **操作 ID**: `register` · **鉴权**: 无

注册一个普通用户（`role=user`），受 `SPARK_AUTH_ALLOW_REGISTER` 控制；关闭时返回 `403 registration is disabled`。注册只创建用户，**不自动签发 Token**，调用方注册成功后需要再调用登录接口。

**请求体：RegisterRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 是 | 合法邮箱地址（最长 254 字节）；会去除首尾空白并转成小写 |
| `password` | string | 是 | 8-72 字节；服务端只保存 bcrypt 哈希 |
| `display_name` | string | 否 | 最长 64 个字符；为空或缺省时回退为邮箱 @ 前面的部分 |

```powershell
$body = '{"email":"alice@example.com","password":"password123","display_name":"Alice"}'
$body | curl.exe -sS -X POST http://localhost:8080/v1/auth/register `
  -H "Content-Type: application/json" --data-binary "@-"
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `201` | [RegisterResponse](#registerresponse) | 注册成功 |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、未知字段或字段校验失败 |
| `403` | [ErrorResponse](#errorresponse) | 公开注册已关闭 |
| `409` | [ErrorResponse](#errorresponse) | 邮箱已存在（`email already exists`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 64 KiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败 |

```json
{
  "user": {
    "id": 1,
    "email": "alice@example.com",
    "display_name": "Alice",
    "role": "user",
    "enabled": true,
    "created_at": "2026-12-19T09:00:00Z"
  }
}
```

---

#### POST /v1/auth/login

**Tag**: Auth API · **操作 ID**: `login` · **鉴权**: 无

校验邮箱密码，成功后签发随机登录 Token。Token 是 32 字节随机数的 base64url 编码（43 个字符），不是 JWT；Redis 中 `spark:auth:token:<token>` 的 value 是用户信息 JSON，并带 `SPARK_AUTH_TOKEN_TTL`（默认 168h）的过期时间。

**请求体：LoginRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 是 | 邮箱，大小写不敏感 |
| `password` | string | 是 | 明文密码 |

```powershell
$body = '{"email":"alice@example.com","password":"password123"}'
$login = $body | curl.exe -sS -X POST http://localhost:8080/v1/auth/login `
  -H "Content-Type: application/json" --data-binary "@-" | ConvertFrom-Json
$token = $login.token
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [LoginResponse](#loginresponse) | 登录成功 |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、未知字段 |
| `401` | [ErrorResponse](#errorresponse) | 邮箱或密码错误（`invalid email or password`） |
| `403` | [ErrorResponse](#errorresponse) | 账号被禁用（`account is disabled`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 64 KiB |
| `503` | [ErrorResponse](#errorresponse) | Redis 不可用（`authentication service unavailable`） |

```json
{
  "token": "q2...（43 个字符的随机 Token）",
  "token_type": "Bearer",
  "expires_at": "2026-12-26T09:00:00Z",
  "user": {
    "id": 1,
    "email": "alice@example.com",
    "display_name": "Alice",
    "role": "user",
    "enabled": true,
    "created_at": "2026-12-19T09:00:00Z"
  }
}
```

说明：

- Token 只在登录响应中返回一次，服务端不保存明文 Token，只把它作为 Redis key；
- 同一用户可以在多个设备登录，产生多个 Token；退出登录只删除当前 Token；
- 修改展示名不会立即更新 Redis 中的用户信息快照，用户下次登录后生效；禁用、改密、变更角色、删除用户会吊销该用户的全部 Token；
- 前端应把 Token 保存在受控存储中，不要写入 URL；Token 过期后重新调用登录接口。

---

#### POST /v1/auth/logout

**Tag**: Auth API · **操作 ID**: `logout` · **鉴权**: UserToken

删除当前请求所使用的 Token，使其立即失效；其他设备的 Token 不受影响。

```powershell
curl.exe -X POST -H "Authorization: Bearer $token" http://localhost:8080/v1/auth/logout
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `204` | 无响应体 | 退出成功 |
| `401` | [ErrorResponse](#errorresponse) | Token 缺失或无效 |
| `503` | [ErrorResponse](#errorresponse) | Redis 不可用 |

---

#### GET /v1/auth/me

**Tag**: Auth API · **操作 ID**: `me` · **鉴权**: UserToken

返回当前 Token 对应的用户信息（来自 Redis 会话中的用户信息快照）。

```powershell
curl.exe -H "Authorization: Bearer $token" http://localhost:8080/v1/auth/me
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [MeResponse](#meresponse) | 当前用户信息 |
| `401` | [ErrorResponse](#errorresponse) | Token 缺失、无效或已过期 |
| `503` | [ErrorResponse](#errorresponse) | Redis 不可用 |

```json
{
  "user": {
    "id": 1,
    "email": "alice@example.com",
    "display_name": "Alice",
    "role": "user",
    "enabled": true,
    "created_at": "2026-12-19T09:00:00Z"
  }
}
```

---

## 6. 管理 API

管理接口用于手动配置上游 API（地址、Key、协议）、模型路由和用户。**所有 `/admin` 接口都必须携带管理凭证**：`Authorization: Bearer <SPARK_ADMIN_API_KEY>` 或 admin 角色用户的登录 Token。普通用户的登录 Token 访问管理接口返回 `403 admin privileges required`；两种凭证都没有时返回 `401 invalid or missing credentials`。

### 6.1 管理接口通用行为

| 行为 | 说明 |
| --- | --- |
| 列表范围 | `GET` 返回所有上游/模型/用户，包括 `enabled=false` 的记录 |
| 排序 | 按 `id` 升序 |
| 分页 | 当前没有分页，一次返回全部记录 |
| 创建默认值 | `enabled` 默认 `true`；上游 `protocol` 默认 `openai`；模型 `upstream_model` 缺省等于 `model_code`；用户 `role` 默认 `user`、`display_name` 缺省回退为邮箱 @ 前面的部分 |
| 用户会话 | 用户响应不返回密码哈希；修改邮箱、禁用用户、修改密码、变更角色、删除用户会先吊销该用户的全部 Redis 会话再写库；修改展示名不吊销会话；修改展示名不会立即刷新 Redis 中的用户信息快照 |
| 模型映射 | `model_code` 是客户端展示/请求模型代号；`upstream_model` 是实际发给上游的模型名；多个 `model_code` 可以映射到同一个 `upstream_model`；数据库中历史空值在读取时按 `model_code` 回退 |
| 模型状态 | 模型响应中的 `enabled` 可写，`status` 是派生只读字段（`enabled` / `disabled`）；用 `PATCH /admin/models/{id}` 传 `{"enabled":false}` 禁用、`{"enabled":true}` 启用；`DELETE /admin/models/{id}` 删除模型 |
| 部分更新 | `PATCH` 只更新请求中出现的字段，至少要传一个字段，否则返回 `400 no fields to update` |
| 上游 `api_key` | 只写不读：创建/更新时可传，任何响应都不会返回；只能通过 `has_api_key` 判断是否已配置 |
| 热加载 | 上游/模型的成功写操作（`POST`、`PATCH`、`DELETE`）写库后立即从数据库重新加载 Router；用户写操作不需要重载 Router |
| 热加载失败 | 接口返回 `500`，格式为 `configuration saved but reload failed: ...`；数据库修改已经写入，旧路由仍然有效。此时应先修正配置，再刷新界面 |
| 直接改库 | 直接修改 MySQL 不会自动触发重载，需要重启服务 |
| 未知字段 | 请求体中出现未知字段时返回 `400 invalid JSON body` |
| 长度限制 | 受数据库字段长度限制：上游 `name` 64、`protocol` 32、`base_url` 255、`api_key` 512；模型 `model_code` 64、`upstream_model` 128；用户 `email` 254、`display_name` 64、`password` 8-72 字节 |

### 6.2 上游接口

#### GET /admin/upstreams

**Tag**: Admin API · **操作 ID**: `listUpstreams` · **鉴权**: AdminCredential

返回全部上游配置（含禁用）。

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [UpstreamListResponse](#upstreamlistresponse) | 上游列表 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `500` | [ErrorResponse](#errorresponse) | 查询失败 |

**响应示例**

```json
{
  "upstreams": [
    {
      "id": 1,
      "name": "deepseek",
      "protocol": "openai",
      "base_url": "https://api.deepseek.com",
      "enabled": true,
      "has_api_key": true
    }
  ]
}
```

---

#### POST /admin/upstreams

**Tag**: Admin API · **操作 ID**: `createUpstream` · **鉴权**: AdminCredential

新增一个上游。成功后立即热加载。

**请求体：UpstreamCreateRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 上游名称，唯一；首尾空白会被去掉；最长 64 |
| `protocol` | string | 否 | 默认 `openai`；当前只支持 `openai`，大小写不敏感，写入时转小写 |
| `base_url` | string | 是 | 上游 OpenAI 兼容接口地址，必须以 `http://` 或 `https://` 开头；末尾 `/` 会被去掉；最长 255 |
| `api_key` | string | 是 | 上游 API Key，只写不读；首尾空白会被去掉；最长 512 |
| `enabled` | boolean | 否 | 默认 `true` |

**请求示例**

```json
{
  "name": "my-relay",
  "protocol": "openai",
  "base_url": "https://relay.example.com/v1",
  "api_key": "sk-你的中转站Key",
  "enabled": true
}
```

```powershell
$adminKey = '<SPARK_ADMIN_API_KEY>'
$body = '{"name":"my-relay","protocol":"openai","base_url":"https://relay.example.com/v1","api_key":"sk-你的中转站Key","enabled":true}'
$body | curl.exe -sS -X POST http://localhost:8080/admin/upstreams `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `201` | [Upstream](#upstream) | 创建成功；返回对象不包含 `api_key` |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、字段缺失、协议不支持、base_url 非法等 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `409` | [ErrorResponse](#errorresponse) | 上游名称已存在（`record already exists`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 1 MiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败，或写库成功但热加载失败 |

**响应示例**

```json
{
  "id": 2,
  "name": "my-relay",
  "protocol": "openai",
  "base_url": "https://relay.example.com/v1",
  "enabled": true,
  "has_api_key": true
}
```

上游的 `base_url` 决定请求目标：网关会发送到 `{base_url}/chat/completions`。如果你的中转站需要 `.../v1/chat/completions`，`base_url` 应填写到 `/v1` 为止。

---

#### PATCH /admin/upstreams/{id}

**Tag**: Admin API · **操作 ID**: `updateUpstream` · **鉴权**: AdminCredential

部分更新上游。成功写入后立即热加载。

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 上游主键；必须大于 0 |

**请求体：UpstreamUpdateRequest**

所有字段都可选，但至少提供一个字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 否 | 非空字符串；唯一；最长 64 |
| `protocol` | string | 否 | 只支持 `openai`；空字符串会被拒绝 |
| `base_url` | string | 否 | 合法的 http/https URL；末尾 `/` 会被去掉；最长 255 |
| `api_key` | string | 否 | 只写不读；**不传表示保留原 Key**；传入时不能为空字符串；最长 512 |
| `enabled` | boolean | 否 | `false` 表示禁用；如果该上游下还有启用的模型，返回 `409` |

**请求示例**

```json
{
  "base_url": "https://new-relay.example.com/v1",
  "api_key": "sk-new-relay-key",
  "enabled": true
}
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [Upstream](#upstream) | 更新成功 |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、无字段或字段校验失败 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `404` | [ErrorResponse](#errorresponse) | 上游不存在（`record not found`） |
| `409` | [ErrorResponse](#errorresponse) | 名称重复；或禁用上游时仍有启用模型（`upstream still has enabled models`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 1 MiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败或热加载失败 |

**响应示例**

```json
{
  "id": 2,
  "name": "my-relay",
  "protocol": "openai",
  "base_url": "https://new-relay.example.com/v1",
  "enabled": true,
  "has_api_key": true
}
```

---

#### DELETE /admin/upstreams/{id}

**Tag**: Admin API · **操作 ID**: `deleteUpstream` · **鉴权**: AdminCredential

删除上游。只要还有模型（包括禁用的模型）通过外键引用该上游，就不能删除；需要先删除相关模型。删除成功后立即热加载。

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 上游主键 |

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `204` | 无响应体 | 删除成功 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `404` | [ErrorResponse](#errorresponse) | 上游不存在 |
| `409` | [ErrorResponse](#errorresponse) | 仍被模型引用（`upstream is still referenced by models`） |
| `500` | [ErrorResponse](#errorresponse) | 写库失败或热加载失败 |

---

### 6.3 模型接口

#### GET /admin/models

**Tag**: Admin API · **操作 ID**: `listModels` · **鉴权**: AdminCredential

返回全部模型路由（含禁用）。

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [ModelListResponse](#modellistresponse) | 模型路由列表 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `500` | [ErrorResponse](#errorresponse) | 查询失败 |

**响应示例**

```json
{
  "models": [
    {
      "id": 1,
      "model_code": "deepseek-flash",
      "upstream_model": "deepseek-flash",
      "upstream_id": 1,
      "enabled": true,
      "status": "enabled"
    }
  ]
}
```

---

#### POST /admin/models

**Tag**: Admin API · **操作 ID**: `createModel` · **鉴权**: AdminCredential

新增模型路由。成功后立即热加载，客户端马上可以使用这个 `model_code` 调用聊天接口；实际发给上游的模型名由 `upstream_model` 决定。

**请求体：ModelCreateRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model_code` | string | 是 | 客户端展示/路由模型代号，唯一；首尾空白会被去掉；最长 64 |
| `upstream_model` | string | 否 | 实际发给上游的模型名；首尾空白会被去掉；最长 128；不传或为空时默认等于 `model_code`；多个 `model_code` 可以共享同一个 `upstream_model` |
| `upstream_id` | integer (uint64) | 是 | 关联的上游 id，必须存在且大于 0 |
| `enabled` | boolean | 否 | 默认 `true`；启用时要求关联上游也是启用状态 |

**请求示例**

```json
{
  "model_code": "gpt-4o-mini-promo",
  "upstream_model": "gpt-4o-mini",
  "upstream_id": 2,
  "enabled": true
}
```

```powershell
$adminKey = '<SPARK_ADMIN_API_KEY>'
$body = '{"model_code":"gpt-4o-mini-promo","upstream_model":"gpt-4o-mini","upstream_id":2,"enabled":true}'
$body | curl.exe -sS -X POST http://localhost:8080/admin/models `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" `
  --data-binary "@-"
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `201` | [Model](#model) | 创建成功 |
| `400` | [ErrorResponse](#errorresponse) | 字段缺失、上游不存在、启用模型但上游已禁用等 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `409` | [ErrorResponse](#errorresponse) | `model_code` 已存在（`record already exists`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 1 MiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败或热加载失败 |

**响应示例**

```json
{
  "id": 3,
  "model_code": "gpt-4o-mini-promo",
  "upstream_model": "gpt-4o-mini",
  "upstream_id": 2,
  "enabled": true,
  "status": "enabled"
}
```

---

#### PATCH /admin/models/{id}

**Tag**: Admin API · **操作 ID**: `updateModel` · **鉴权**: AdminCredential

部分更新模型路由。修改 `model_code` 会让旧模型代号立即从路由表消失，新代号立即生效；修改 `upstream_model` 会改变实际发往上游的模型名；删除或禁用模型后，客户端使用该模型会得到 `400 unsupported model`。

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 模型路由主键 |

**请求体：ModelUpdateRequest**

所有字段都可选，但至少提供一个字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model_code` | string | 否 | 非空字符串；唯一；最长 64 |
| `upstream_model` | string | 否 | 实际发给上游的模型名；不传表示保留原值；传入时不能为空白；最长 128 |
| `upstream_id` | integer (uint64) | 否 | 必须大于 0 且指向已存在的上游 |
| `enabled` | boolean | 否 | 启用时最终关联的上游必须是启用状态 |

**请求示例**

```json
{
  "upstream_model": "gpt-4o"
}
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [Model](#model) | 更新成功 |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、无字段、字段校验失败、`upstream_model` 为空、上游不存在或上游已禁用 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `404` | [ErrorResponse](#errorresponse) | 模型不存在（`record not found`） |
| `409` | [ErrorResponse](#errorresponse) | `model_code` 重复（`record already exists`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 1 MiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败或热加载失败 |

**响应示例**

```json
{
  "id": 3,
  "model_code": "gpt-4o-mini-promo",
  "upstream_model": "gpt-4o",
  "upstream_id": 2,
  "enabled": true,
  "status": "enabled"
}
```

---

#### DELETE /admin/models/{id}

**Tag**: Admin API · **操作 ID**: `deleteModel` · **鉴权**: AdminCredential

删除模型路由。成功后立即热加载；对应模型代号会从路由表移除。

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 模型路由主键 |

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `204` | 无响应体 | 删除成功 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `404` | [ErrorResponse](#errorresponse) | 模型不存在 |
| `500` | [ErrorResponse](#errorresponse) | 写库失败或热加载失败 |

---

#### POST /admin/models/test

**Tag**: Admin API · **操作 ID**: `testModel` · **鉴权**: AdminCredential

测试指定上游和模型名能否返回 OK。网关会向该上游发送一次非流式的 OpenAI 兼容 Chat Completions 请求，提示词固定为 `返回OK`。

该接口直接接收上游 id 和实际上游模型名，**不要求 `ai_models` 中已经存在对应记录**；适合在保存模型前验证，也可以测试已保存模型（传它的 `upstream_id` 与 `upstream_model`）。启用或禁用状态的上游都可以测试。

**请求体：TestModelRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `upstream_id` | integer (uint64) | 是 | 已存在的上游 id |
| `model` | string | 是 | 实际发给上游的模型名（对应 `ai_models.upstream_model`，不是客户端展示的 `model_code`） |

**请求示例**

```json
{
  "upstream_id": 1,
  "model": "deepseek-chat"
}
```

**响应：HTTP 200（测试完成）**

只要请求字段合法且上游存在，无论测试通过还是失败都返回 `200`，通过 `ok` 表示结论：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `ok` | boolean | 是 | 测试是否通过：上游返回 2xx、解析出 assistant 文本且回复符合 OK 判定 |
| `upstream_id` | integer (uint64) | 是 | 请求的上游 id |
| `model` | string | 是 | 请求的上游模型名 |
| `reply` | string | 是 | 上游返回的 assistant 文本；失败时可能为空字符串 |
| `error` | string | 否 | 失败原因；成功时省略 |
| `status_code` | integer | 否 | 上游 HTTP 状态码；未收到上游响应时省略 |
| `latency_ms` | integer | 是 | 本次测试总耗时（毫秒） |

**成功响应示例**

```json
{
  "ok": true,
  "upstream_id": 1,
  "model": "deepseek-chat",
  "reply": "OK",
  "status_code": 200,
  "latency_ms": 812
}
```

**失败响应示例**

```json
{
  "ok": false,
  "upstream_id": 1,
  "model": "bad-model",
  "reply": "",
  "error": "upstream returned status 404",
  "status_code": 404,
  "latency_ms": 120
}
```

可能的 `error` 值包括：

- `upstream authentication failed`：上游返回 401/403；
- `upstream returned status N`：上游返回其他非 2xx 状态；
- `upstream request failed` / `upstream request timed out`：网络错误或超时；
- `upstream is not configured`：上游未配置 API Key；
- `invalid upstream response JSON` / `upstream response has no choices` / `upstream response has no assistant content`：上游响应无法提取文本；
- `upstream reply did not match OK`：上游可访问，但回复不是 OK。

**OK 判定规则**

`ok=true` 需要同时满足：

1. 上游 HTTP 状态为 2xx；
2. 响应中包含 `choices[0].message.content` 文本且非空；
3. 文本去除首尾空白、包裹的常见引号及结尾标点（`.`、`!`、`！`、`。`）后，忽略大小写等于 `OK`。

例如 `OK`、` ok `、`OK!`、`"OK"` 通过；`Hello`、`Not OK` 不通过。

**非 200 错误**

以下错误表示测试请求本身没有执行：

| 状态码 | 示例 `error` | 触发条件 |
| --- | --- | --- |
| `400` | `upstream_id is required` / `model is required` | 缺少必需字段 |
| `400` | `invalid JSON body` | JSON 非法、未知字段等 |
| `401` | `invalid or missing credentials` | 管理凭证缺失、无效或 Token 已过期/已吊销 |
| `403` | `admin privileges required` | 使用普通用户 Token 访问管理接口 |
| `404` | `upstream not found` | upstream_id 不存在 |
| `413` | `request body too large` | 请求体超过 1 MiB |
| `500` | `internal server error` | 查询上游失败等内部错误 |

说明：

- 每次调用都会真实请求上游，可能产生 token 消耗；
- 最长等待上游响应 60 秒；
- 测试结果不会写入 `request_logs`。

---

### 6.4 用户接口

管理员可以通过这些接口维护用户。所有用户响应都不包含 `password_hash`，也不返回明文密码。用户对象与请求字段见 [数据模型](#7-数据模型schemas)。

#### GET /admin/users

返回全部用户（含禁用），按 `id` 升序。

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [UserListResponse](#userlistresponse) | 用户列表 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `403` | [ErrorResponse](#errorresponse) | 使用普通用户 Token 访问管理接口 |

```json
{
  "users": [
    {
      "id": 1,
      "email": "admin@example.com",
      "display_name": "Administrator",
      "role": "admin",
      "enabled": true,
      "created_at": "2026-12-19T09:00:00Z"
    }
  ]
}
```

---

#### POST /admin/users

创建用户。邮箱会规范化为小写；邮箱不可重复。

**请求体：UserCreateRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 是 | 合法邮箱地址（最长 254 字节）；保存前转成小写 |
| `password` | string | 是 | 8-72 字节，只保存 bcrypt 哈希 |
| `display_name` | string | 否 | 最长 64 个字符；为空或省略时回退为邮箱 @ 前面的部分 |
| `role` | string | 否 | `user`（默认）或 `admin` |
| `enabled` | boolean | 否 | 默认 `true` |

```powershell
$adminKey = '<SPARK_ADMIN_API_KEY>'
$body = '{"email":"admin@example.com","password":"admin-password-123","display_name":"Administrator","role":"admin"}'
$body | curl.exe -sS -X POST http://localhost:8080/admin/users `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" --data-binary "@-"
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `201` | [User](#user) | 创建成功 |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、未知字段、邮箱/密码/角色校验失败 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `403` | [ErrorResponse](#errorresponse) | 使用普通用户 Token 访问管理接口 |
| `409` | [ErrorResponse](#errorresponse) | 邮箱已存在（`email already exists`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 1 MiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败 |

---

#### PATCH /admin/users/{id}

部分更新用户。至少传一个字段。邮箱可以通过 `email` 字段修改；修改邮箱会吊销该用户的全部会话。

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 用户主键；必须大于 0 |

**请求体：UserUpdateRequest**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 否 | 新登录邮箱，合法邮箱地址（最长 254 字节）；会转成小写，修改后吊销全部会话 |
| `display_name` | string | 否 | 最长 64 个字符；空字符串会回退为邮箱 @ 前面的部分 |
| `password` | string | 否 | 新密码，8-72 字节 |
| `role` | string | 否 | `user` 或 `admin` |
| `enabled` | boolean | 否 | `false` 禁用 / `true` 启用 |

```powershell
# 禁用用户：立即吊销该用户的所有登录 Token
$body = '{"enabled":false}'
$body | curl.exe -sS -X PATCH http://localhost:8080/admin/users/2 `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" --data-binary "@-"

# 重置密码：立即吊销该用户的所有登录 Token
$body = '{"password":"new-password-456"}'
$body | curl.exe -sS -X PATCH http://localhost:8080/admin/users/2 `
  -H "Authorization: Bearer $adminKey" `
  -H "Content-Type: application/json" --data-binary "@-"
```

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `200` | [User](#user) | 更新成功（提交的值与当前一致时也返回 200，不写库） |
| `400` | [ErrorResponse](#errorresponse) | JSON 非法、无字段、字段校验失败、非法 id |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `403` | [ErrorResponse](#errorresponse) | 使用普通用户 Token 访问管理接口 |
| `404` | [ErrorResponse](#errorresponse) | 用户不存在（`record not found`） |
| `409` | [ErrorResponse](#errorresponse) | 新邮箱已被其他用户使用（`email already exists`） |
| `413` | [ErrorResponse](#errorresponse) | 请求体超过 1 MiB |
| `500` | [ErrorResponse](#errorresponse) | 写库失败 |
| `503` | [ErrorResponse](#errorresponse) | 需要吊销会话但 Redis 不可用（`authentication service unavailable`）；此时数据库不会先被修改 |

说明：

- 修改邮箱、禁用账号（`enabled` 由 true 变 false）、修改密码、变更角色会先吊销该用户的全部 Token，再写库；
- 修改邮箱后旧邮箱不能再登录，新邮箱成为登录标识；
- 修改展示名不会吊销会话；Redis 中保存的是登录时的用户信息快照，展示名在用户下次登录后更新；
- 更新密码后，旧密码立即失效，旧 Token 立即失效，用户需要用新密码重新登录；
- 直接修改 MySQL 的 `users` 表不会自动吊销 Redis 会话，也不会更新会话中的用户信息快照；请通过管理接口完成禁用、改密、改角色、修改邮箱等操作。

---

#### DELETE /admin/users/{id}

删除用户。服务先吊销该用户的全部 Token，再删除 MySQL 记录。历史 `request_logs.user_id` 会由外键置为 NULL（保留日志），不会连带删除请求日志。

**路径参数**

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 用户主键 |

**响应**

| 状态码 | 响应模型 | 说明 |
| --- | --- | --- |
| `204` | 无响应体 | 删除成功 |
| `401` | [ErrorResponse](#errorresponse) | 管理凭证缺失或无效 |
| `403` | [ErrorResponse](#errorresponse) | 使用普通用户 Token 访问管理接口 |
| `404` | [ErrorResponse](#errorresponse) | 用户不存在（`record not found`） |
| `503` | [ErrorResponse](#errorresponse) | 吊销会话时 Redis 不可用；此时不会删除数据库记录 |
| `500` | [ErrorResponse](#errorresponse) | 写库失败 |

---

### 6.5 管理接口错误消息参考

| 状态码 | 典型 `error` 消息 | 触发场景 |
| --- | --- | --- |
| `400` | `invalid JSON body` | JSON 语法错误、未知字段、请求体不是单个对象 |
| `400` | `name is required` / `name must not be empty` | 上游名称缺失或为空 |
| `400` | `unsupported protocol "xxx"` | protocol 不是 `openai` |
| `400` | `invalid base_url: ...` | base_url 为空、缺少主机名或不是 http/https |
| `400` | `api_key is required` / `api_key must not be empty` | 创建时未给 Key；更新时传了空 Key |
| `400` | `model_code is required` / `model_code must not be empty` | 模型代号缺失或为空 |
| `400` | `upstream_model must not be empty` | 更新模型时把 `upstream_model` 传成空字符串 |
| `400` | `upstream_id is required` / `upstream_id must be greater than 0` | 模型缺少上游 id 或 id 非法 |
| `400` | `model is required` | 模型测试接口缺少 model 字段 |
| `400` | `upstream not found` | 模型引用的上游不存在 |
| `404` | `upstream not found` | 模型测试接口的 upstream_id 不存在 |
| `400` | `cannot enable a model for a disabled upstream` | 模型启用但关联上游已禁用 |
| `400` | `no fields to update` | PATCH 请求体为空对象（模型或用户） |
| `400` | `email must be a valid email address` | 邮箱格式不合法 |
| `400` | `password must be 8-72 bytes` | 用户密码长度不合法 |
| `400` | `display_name must be at most 64 characters` | 展示名过长 |
| `400` | `role must be "user" or "admin"` | 用户角色不合法 |
| `400` | `invalid id` | 路径中的 id 不是正整数 |
| `401` | `invalid or missing credentials` | 管理 Key/管理员 Token 缺失、无效或已过期 |
| `403` | `admin privileges required` | 使用普通用户 Token 访问管理接口 |
| `404` | `record not found` | 上游/模型/用户 id 不存在 |
| `409` | `record already exists` | 上游名称或模型代号重复 |
| `409` | `email already exists` | 邮箱重复 |
| `409` | `upstream still has enabled models` | 禁用仍有启用模型的上游 |
| `409` | `upstream is still referenced by models` | 删除仍被模型引用的上游 |
| `413` | `request body too large` | 管理请求体超过 1 MiB |
| `500` | `internal server error` | 数据库操作等内部错误（内部细节只写日志） |
| `500` | `configuration saved but reload failed: ...` | 数据库写入成功，但重建 Router 失败；旧路由仍在服务 |
| `503` | `authentication service unavailable` | 需要吊销会话但 Redis 不可用（用户更新/删除） |

> 前端处理错误时，建议按 HTTP 状态码分类，并把 `error` 原样作为提示展示或映射成中文提示；不要依赖完整错误消息做逻辑判断。

---

## 7. 数据模型（Schemas）

### ErrorResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `error` | string | 是 | 错误描述 |

### StatusResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `status` | string | 是 | 固定为 `"ok"` |

### User

所有接口返回的用户对象。**不包含 `password_hash` 或明文密码。**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 用户主键 |
| `email` | string | 是 | 登录邮箱，唯一，保存前转成小写 |
| `display_name` | string | 是 | 展示名称；创建时为空会回退为邮箱 @ 前面的部分 |
| `role` | string | 是 | `user` 或 `admin` |
| `enabled` | boolean | 是 | 是否启用 |
| `created_at` | string (date-time) | 是 | 创建时间（RFC3339） |

### RegisterRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 是 | 合法邮箱地址（最长 254 字节）；保存前转成小写 |
| `password` | string | 是 | 8-72 字节 |
| `display_name` | string | 否 | ≤64 个字符；为空时回退为邮箱 @ 前面的部分 |

### RegisterResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user` | [User](#user) | 是 | 新创建的用户（不自动登录，不返回 Token） |

### LoginRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 是 | 邮箱，大小写不敏感 |
| `password` | string | 是 | 明文密码 |

### LoginResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `token` | string | 是 | 43 个字符的随机登录 Token（base64url，非 JWT）；只在登录响应返回 |
| `token_type` | string | 是 | 固定为 `Bearer` |
| `expires_at` | string (date-time) | 是 | Token 过期时间（RFC3339） |
| `user` | [User](#user) | 是 | 当前用户信息 |

### MeResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user` | [User](#user) | 是 | 当前 Token 对应的用户信息（来自 Redis 会话快照） |

### UserCreateRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 是 | 合法邮箱地址（最长 254 字节） |
| `password` | string | 是 | 8-72 字节；只保存 bcrypt 哈希 |
| `display_name` | string | 否 | ≤64 个字符；为空或省略时回退为邮箱 @ 前面的部分 |
| `role` | string | 否 | `user`（默认）或 `admin` |
| `enabled` | boolean | 否 | 默认 `true` |

### UserUpdateRequest

所有字段可选，但至少提供一个：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `email` | string | 否 | 新登录邮箱；修改后旧 Token 全部失效 |
| `display_name` | string | 否 | ≤64 个字符；空字符串回退为邮箱 @ 前面的部分 |
| `password` | string | 否 | 新密码，8-72 字节；修改后旧 Token 全部失效 |
| `role` | string | 否 | `user` 或 `admin`；变更后旧 Token 全部失效 |
| `enabled` | boolean | 否 | `false` 禁用；禁用后旧 Token 全部失效 |

### UserListResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `users` | array&lt;[User](#user)&gt; | 是 | 全部用户，按 id 升序 |

### Upstream

管理接口返回的上游对象。**注意：响应中不包含 `api_key` 字段。**

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 上游主键 |
| `name` | string | 是 | 上游名称，唯一 |
| `protocol` | string | 是 | 当前为 `openai` |
| `base_url` | string | 是 | 规范化后的上游地址，末尾没有 `/` |
| `enabled` | boolean | 是 | 是否启用 |
| `has_api_key` | boolean | 是 | 是否已配置 api_key（只读） |

### UpstreamCreateRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 唯一名称，≤64 个字符 |
| `protocol` | string | 否 | 默认 `openai`；当前仅支持 `openai` |
| `base_url` | string | 是 | http/https URL，≤255 个字符 |
| `api_key` | string | 是 | 上游 Key，≤512 个字符；只写不读 |
| `enabled` | boolean | 否 | 默认 `true` |

### UpstreamUpdateRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 否 | 非空，≤64 个字符 |
| `protocol` | string | 否 | 仅支持 `openai` |
| `base_url` | string | 否 | http/https URL，≤255 个字符 |
| `api_key` | string | 否 | 不传则保留原值；传入时非空，≤512 个字符；只写不读 |
| `enabled` | boolean | 否 | 禁用前需先禁用/删除该上游下的启用模型 |

### UpstreamListResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `upstreams` | array&lt;Upstream&gt; | 是 | 全部上游，按 id 升序 |

### Model

管理接口返回的模型路由对象。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 模型路由主键 |
| `model_code` | string | 是 | 客户端展示/请求使用的模型代号，唯一 |
| `upstream_model` | string | 是 | 实际发给上游的模型名 |
| `upstream_id` | integer (uint64) | 是 | 关联的上游 id |
| `enabled` | boolean | 是 | 是否启用（可写状态） |
| `status` | string | 是 | 只读派生字段：`enabled` 或 `disabled`，对应 `enabled` 的值 |

### ModelCreateRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model_code` | string | 是 | 唯一客户端模型代号，≤64 个字符 |
| `upstream_model` | string | 否 | 实际发给上游的模型名，≤128 个字符；不传或为空时默认等于 `model_code` |
| `upstream_id` | integer (uint64) | 是 | 关联的上游 id，必须存在 |
| `enabled` | boolean | 否 | 默认 `true`；启用时上游必须启用 |

### ModelUpdateRequest

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model_code` | string | 否 | 非空，≤64 个字符，唯一 |
| `upstream_model` | string | 否 | 实际发给上游的模型名；不传则保留原值；传入时不能为空白；≤128 个字符 |
| `upstream_id` | integer (uint64) | 否 | 必须大于 0 且存在 |
| `enabled` | boolean | 否 | 启用时关联上游必须启用 |

### ModelListResponse

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `models` | array&lt;Model&gt; | 是 | 全部模型路由，按 id 升序 |

### AvailableModelListResponse

`GET /v1/models` 的响应。只包含启用上游下的启用模型，按上游分组。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `upstreams` | array&lt;AvailableUpstreamGroup&gt; | 是 | 上游分组；没有可用模型的上游不会出现 |

### AvailableUpstreamGroup

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | integer (uint64) | 是 | 上游 id |
| `name` | string | 是 | 上游名称 |
| `protocol` | string | 是 | 上游协议，当前为 `openai` |
| `models` | array&lt;AvailableModelItem&gt; | 是 | 该上游下启用的模型，按模型 id 升序 |

### AvailableModelItem

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model_code` | string | 是 | 客户端请求使用的模型代号 |
| `upstream_model` | string | 是 | 实际发给上游的模型名 |

### TokenUsage

聊天接口的 `usage` 字段由上游返回，网关不改写；网关只解析它用于日志。常见结构如下（字段是否出现取决于上游）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `prompt_tokens` | integer | 否 | 输入 token 数 |
| `completion_tokens` | integer | 否 | 输出 token 数 |
| `total_tokens` | integer | 否 | 总 token 数 |
| `prompt_tokens_details.cached_tokens` | integer | 否 | 缓存命中的输入 token 数（上游支持时） |
| `completion_tokens_details.reasoning_tokens` | integer | 否 | 推理 token 数（上游支持时） |

---

## 8. 前端联调指南

### 8.1 开发环境地址

服务默认监听 `:8080`，本地地址为 `http://localhost:8080`。前端开发服务器（Vite、Next 等）与后端不同源时，需要配置代理。

**当前服务没有实现 CORS 响应头**，浏览器从其他源的页面直接 `fetch` 会被跨域策略拦截。推荐在前端开发服务器配置代理：

```js
// vite.config.js 示例
export default {
  server: {
    proxy: {
      '/v1': 'http://localhost:8080',
      '/admin': 'http://localhost:8080',
      '/healthz': 'http://localhost:8080',
    },
  },
};
```

这样前端请求 `/v1/chat/completions`、`/admin/upstreams` 时会由开发服务器转发到后端，浏览器侧保持同源，不需要后端修改 CORS。

### 8.2 Token 与凭证管理

- 客户端页面通过 `POST /v1/auth/login` 获取登录 Token，请求受保护接口时携带 `Authorization: Bearer <token>`；`.env` 中不再有 `SPARK_API_KEY`。
- Token 只在登录响应中返回一次。前端保存 Token 时应放在受控存储中并防范 XSS；页面刷新后可用 `GET /v1/auth/me` 验证 Token 是否仍有效。
- Token 有有效期（`SPARK_AUTH_TOKEN_TTL`，默认 7 天）；收到 `401 invalid or missing token` 应清除本地 Token 并引导重新登录；收到 `503 authentication service unavailable` 说明鉴权存储暂时不可用，不要误判为登录失效。
- 退出登录调用 `POST /v1/auth/logout` 删除当前 Token；管理员禁用用户、重置密码、变更角色或删除用户会让该用户的全部 Token 立即失效。
- 管理页面使用 `SPARK_ADMIN_API_KEY` 或 admin 角色用户登录 Token。两者都不应打包进面向公众的浏览器前端；生产环境建议由你自己的服务端做登录鉴权后再代理调用管理接口。

### 8.3 推荐的前端调用流程

登录/注册：

1. 新用户调用 `POST /v1/auth/register`（公开接口），注册成功后不会自动登录；
2. 调用 `POST /v1/auth/login` 获取 `token`、`expires_at` 和 `user`，后续受保护接口都带 `Authorization: Bearer <token>`；
3. 需要时调用 `GET /v1/auth/me` 获取当前用户信息，调用 `POST /v1/auth/logout` 退出登录。

管理页面初始化（需要管理凭证）：

1. 准备管理凭证：服务端代理的 `SPARK_ADMIN_API_KEY`，或管理员用户登录后得到的 Token；
2. `GET /admin/upstreams`、`GET /admin/models` 和 `GET /admin/users` 并行加载当前配置；模型对象的 `enabled` 是可写状态，`status` 是便于展示的只读状态字符串；
3. 新增上游：`POST /admin/upstreams`，从响应拿到上游 `id`；
4. 新增模型：`POST /admin/models`，填 `model_code`、`upstream_model`（可省略，默认等于 `model_code`）和上一步的 `upstream_id`；
5. 测试模型：`POST /admin/models/test`，传 `upstream_id` 和上游模型名（请求字段 `model`，即模型记录里的 `upstream_model`），结果看 `ok`；
6. 启用/禁用/删除模型：`PATCH /admin/models/{id}` 传 `{"enabled":true}` 或 `{"enabled":false}`，`DELETE /admin/models/{id}` 删除；
7. 用户管理：`POST /admin/users` 创建用户（可指定 `role=admin`）、`PATCH /admin/users/{id}` 禁用/启用用户或重置密码、`DELETE /admin/users/{id}` 删除用户；禁用、改密、变更角色、删除都会立即吊销该用户会话；
8. 每次写操作成功后可以直接刷新列表；上游/模型写操作服务端已经热加载，无需重启；
9. 如果写操作返回 `500` 且消息包含 `reload failed`，提示用户配置已保存但尚未生效，重新加载查询后修正配置；
10. 如果用户写操作返回 `503 authentication service unavailable`，说明 Redis 不可用导致会话吊销失败，数据库尚未修改，应提示稍后重试。

聊天页面：

1. 先登录获取 Token（未登录时引导注册/登录）；
2. 用 `GET /v1/models`（`Authorization: Bearer <token>`）加载当前可用模型，按上游分组渲染模型选择器；选项值用 `model_code`；
3. 请求 `POST /v1/chat/completions`，`model` 填选择的 `model_code`；
4. 非流式读取 JSON 的 `choices[0].message.content` 和可选 `usage`；
5. 流式请求用 `stream: true`，通过 `fetch` 的 `ReadableStream` 读取 SSE，处理 `data: ` 行与 `[DONE]`；
6. 错误处理先看 HTTP 状态码，再解析 `error` 字段；`401 invalid or missing token` 说明登录 Token 失效，`403` 表示账号被禁用/无权限，`400 unsupported model` 说明模型未配置或已禁用。

### 8.4 SSE 处理要点

- 用 `fetch` 发起 POST，设置 JSON 请求体，不能用 `EventSource`（它只能 GET）。
- 读取 `response.body.getReader()`，按文本分块拼接、按换行拆分；空行分隔事件。
- 以 `data:` 开头的行去掉前缀后尝试 JSON.parse；`data: [DONE]` 结束。
- 注意最后一个 chunk 可能被截断在任意位置，需要保留未完成的行到下一次拼接。
- 非流式响应直接 `response.json()`；流式请求如果 `response.ok` 为 false，错误体通常是 JSON。

### 8.5 前端需要知道的当前限制

- 模型映射已支持：客户端请求填 `model_code`，网关转发前把请求体的 `model` 改写为 `upstream_model`；多个 `model_code` 可以映射到同一个上游模型。优惠定价/计费本身尚未实现，映射目前只影响路由和实际发往上游的模型名。
- 聊天请求只强制校验 `model`；`messages` 等字段由上游校验，错误消息也可能来自上游。
- 上游返回的 `401/403` 会被网关转成 `502`，不要把它当作登录 Token 失效。
- 上游其他错误状态码会被原样透传，响应体不保证符合网关的 `ErrorResponse`。
- `GET /v1/models` 只返回启用的上游和启用的模型，不能用来查询禁用状态的模型；模型管理请使用 `/admin/models`。
- `POST /admin/models/test` 每次都会真实请求上游，可能产生 token 消耗；测试结果不缓存、不写入数据库。
- 管理接口没有分页、没有按 id 查询单条记录的接口、没有批量操作。
- 当前没有请求日志查询接口，后台页面暂时无法从网关 API 拉取历史用量；`request_logs` 只写库。

---

## 9. 当前未提供的接口

以下接口尚未实现，前端不要按这些路径开发（除非后续单独新增）：

| 期望能力 | 当前状态 |
| --- | --- |
| 模型可用性自动巡检 / 健康状态持久化 | 未实现；当前只有手动调用 `POST /admin/models/test`，测试结果不写入数据库 |
| 请求日志 / 用量查询 | 未实现；`request_logs` 只写入数据库 |
| 用户额度、限流、按用户计费与自助修改密码 | 未实现；已支持公开注册、登录/退出、管理员用户管理与会话吊销；请求日志已记录 `user_id` |
| 基于模型代号的优惠定价 / 费用计算 | 未实现；目前只支持把多个 `model_code` 映射到同一个 `upstream_model` |
| 管理接口分页、按 id 查询、批量操作 | 未实现 |
| CORS 预检与跨域响应头 | 未实现；本地开发请用代理 |
| Prometheus / 其他监控指标 | 未实现 |
| 流式响应的额度预扣或中途取消计费 | 未实现 |
