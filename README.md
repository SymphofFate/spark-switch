# spark-switch

一个用 Go 从零实现的 AI 中转站（AI API 网关）。目标是把多个上游模型服务的请求统一成一套 API，并逐步支持渠道路由、计费、限流与可观测性。

当前进度：**M0 工程骨架**（配置、日志、健康检查、优雅退出）。M1 将实现单上游流式代理。

## 目录结构

```
.
├── cmd/
│   └── spark-switch/
│       └── main.go          # 程序入口：加载配置、创建日志、启动服务、等待退出信号
├── internal/
│   ├── config/              # 环境变量配置的读取与校验
│   ├── logging/             # 结构化日志（log/slog）的创建
│   ├── server/              # 路由、中间件、HTTP 超时、优雅关闭
│   ├── provider/            # （M1/M2）上游模型渠道的适配与请求转发
│   └── store/               # （M3）数据持久化
├── go.mod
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
# 启动服务，默认监听 :8080
go run ./cmd/spark-switch

# 另开一个终端检查健康状态
curl.exe http://localhost:8080/healthz
# 期望输出：{"status":"ok"}

# 按 Ctrl+C 退出，会触发优雅关闭
```

常用环境变量：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SPARK_HTTP_ADDR` | `:8080` | HTTP 监听地址 |
| `SPARK_LOG_LEVEL` | `info` | 日志级别：debug / info / warn / error |
| `SPARK_SHUTDOWN_TIMEOUT` | `10s` | 优雅关闭最长等待时间 |

示例（PowerShell）：

```powershell
$env:SPARK_HTTP_ADDR = "127.0.0.1:9090"
$env:SPARK_LOG_LEVEL = "debug"
go run ./cmd/spark-switch
```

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
- **context 控制生命周期**：`signal.NotifyContext` 把退出信号变成 `ctx.Done()`；优雅关闭使用新的 `context.WithTimeout`。
- **goroutine + channel**：`server.Run` 把阻塞的 `ListenAndServe` 放进 goroutine，用 channel 传回错误。
- **依赖从外部传入**：`New(cfg, logger)` 手工装配依赖，明确、可测试，暂时不需要 DI 框架。
- **中间件是函数**：`accessLog(logger)(mux)` 返回一个新的 `http.Handler`，不依赖第三方框架。
- **测试不占端口**：用 `httptest` 直接调用 handler。

## 下一步（M1）

1. 定义上游渠道模型与 OpenAI 兼容请求；
2. 实现 `POST /v1/chat/completions` 的非流式转发；
3. 实现 SSE 流式转发，并处理客户端断开时的取消传播；
4. 引入 mock 上游，补全 handler 测试。
