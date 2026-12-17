# spark-switch

一个用 Go 从零实现的 AI 中转站（AI API 网关）。目标是把多个上游模型服务的请求统一成一套 API，并逐步支持渠道路由、计费、限流与可观测性。

当前进度：**M0 工程骨架**（配置、日志、健康检查、优雅退出），支持本地 `.env` 配置与可选的日志文件输出。M1 将实现单上游流式代理。

## 目录结构

```
.
├── cmd/
│   └── spark-switch/
│       └── main.go          # 程序入口：加载 .env/配置、创建日志、启动服务、等待退出信号
├── internal/
│   ├── config/              # 环境变量与 .env 配置的读取与校验
│   ├── logging/             # 结构化日志（log/slog）的创建
│   ├── server/              # 路由、中间件、HTTP 超时、优雅关闭
│   ├── provider/            # （M1/M2）上游模型渠道的适配与请求转发
│   └── store/               # （M3）数据持久化
├── .env.example             # 本地配置模板（可提交）
├── go.mod
├── go.sum                   # 第三方依赖的校验和
└── README.md
```

为什么这样分目录：

- `cmd/` 下每个子目录是一个可执行程序，只做“组装和启动”；以后如果加管理命令，可以再建 `cmd/spark-admin`。
- `internal/` 是 Go 的特殊目录：它下面的包只能被本项目导入，避免外部代码依赖内部实现。
- 依赖方向是：`cmd` → `server` → `provider` / `store`，业务包不反过来依赖 HTTP 层。

## 环境要求

- Go 1.27.5 或更高（与 `go.mod` 一致）
- 本机若提示 `go` 不是可识别的命令，需要把 Go 的 `bin` 目录加入 `PATH`（当前机器位于 `D:\dev\go\bin`）。

## 快速开始

```powershell
# 可选：基于模板创建本地配置；不创建 .env 也能运行，会使用默认值
Copy-Item .env.example .env

# 在项目根目录启动服务
go run ./cmd/spark-switch

# 另开一个终端检查健康状态
curl.exe http://localhost:8080/healthz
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

### 后续：数据库配置

生产环境应直接由部署平台注入环境变量，不要把 `.env` 当作生产配置或密钥仓库。后续引入数据库时，在 `config.Config` 中增加字段并读取相应环境变量即可，例如 `SPARK_DB_DSN`；`.env.example` 里增加对应模板，本地开发同样能通过 `.env` 生效。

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
- **goroutine + channel**：`server.Run` 把阻塞的 `ListenAndServe` 放进 goroutine，用 channel 传回错误。
- **依赖从外部传入**：`New(cfg, logger)` 手工装配依赖，明确、可测试，暂时不需要 DI 框架。
- **多目标日志**：用 `io.MultiWriter` 同时写控制台和文件；用 `slog.Handler` 切换输出格式，日志调用处不用改。
- **中间件是函数**：`accessLog(logger)(mux)` 返回一个新的 `http.Handler`，不依赖第三方框架。
- **测试不占端口**：用 `httptest` 直接调用 handler。

## 下一步（M1）

1. 定义上游渠道模型与 OpenAI 兼容请求；
2. 实现 `POST /v1/chat/completions` 的非流式转发；
3. 实现 SSE 流式转发，并处理客户端断开时的取消传播；
4. 引入 mock 上游，补全 handler 测试。
