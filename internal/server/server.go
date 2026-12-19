// Package server 负责 HTTP 层的组装：路由、中间件、超时配置与优雅关闭。
//
// 约定：业务逻辑不写在这个包里。handler 只做参数解析、调用业务、写回响应，
// 这样以后实现代理/计费时，HTTP 细节和核心逻辑不会缠在一起。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/config"
	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/store"
)

// Server 封装 http.Server，以及优雅关闭需要用到的配置。
type Server struct {
	httpServer      *http.Server
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

// Dependencies 是 HTTP 层需要的依赖集合。
// 用结构体传参可以让构造函数保持稳定，新增依赖时不必不断修改参数列表。
type Dependencies struct {
	Logger             *slog.Logger
	AuthService        *auth.Service       // 客户端登录 Token 与用户管理
	AdminAuthenticator *auth.Authenticator // 管理接口静态管理 Key 校验
	ModelRouter        *router.Router
	RequestLogs        store.RequestLogWriter
	AdminStore         AdminStore
	ConfigReloader     ConfigReloader
}

// New 创建服务并完成路由注册。
//
// 注意：New 只“组装”，不“启动”。真正监听端口的是 Run。
// 这样测试可以只测 handler，而不会占用真实端口。
func New(cfg config.Config, deps Dependencies) *Server {
	return &Server{
		httpServer: &http.Server{
			Addr:    cfg.HTTPAddr,
			Handler: NewHandler(deps),

			// ReadHeaderTimeout：限制客户端把“请求头”发完的时间，
			// 用来防御慢速请求攻击（Slowloris）。这是 net/http 官方建议必须设置的。
			ReadHeaderTimeout: 5 * time.Second,

			// IdleTimeout：HTTP keep-alive 连接空闲多久后关闭，避免长期占用连接资源。
			IdleTimeout: 60 * time.Second,

			// 这里特意没有设置 ReadTimeout / WriteTimeout：
			//   - M1 要实现 SSE 流式响应，固定且较短的 WriteTimeout 会把还在生成中的响应掐断；
			//   - 请求体的读取限制与超时，应该在知道接口形态后再按接口精细设置。
			// 超时不是越短越“安全”，而是要和链路上每一步的实际耗时匹配。
		},
		logger:          deps.Logger,
		shutdownTimeout: cfg.ShutdownTimeout,
	}
}

// NewHandler 返回 HTTP 路由。
//
// 单独暴露出来，测试可以直接用 httptest 调用它，不需要真的监听端口。
//
// 路由分组：
//   - /healthz                 运维探针，不需要凭证；
//   - /v1/auth/register、/v1/auth/login  公开的注册/登录接口，不需要 Token；
//   - /v1/                     其他客户端接口，需要动态登录 Token（Redis 会话）；
//   - /admin/                  管理与配置接口，需要管理 Key 或管理员用户的登录 Token；
//     只有同时提供 AdminStore 和 ConfigReloader 时才注册。
func NewHandler(deps Dependencies) http.Handler {
	mux := http.NewServeMux()

	// Go 1.22 起，ServeMux 支持“方法 + 路径”模式：
	// 这个写法只匹配 GET /healthz；其他方法由标准库自动返回 405 Method Not Allowed。
	// 健康检查属于运维探针，不要求凭证，方便容器/Docker/k8s 探活。
	mux.HandleFunc("GET /healthz", handleHealthz)

	// 认证相关 handler 同时提供公开的注册/登录和需要 Token 的退出登录/当前用户。
	var authHandlers *authHandler
	if deps.AuthService != nil {
		authHandlers = newAuthHandler(deps.AuthService, deps.Logger)
		mux.HandleFunc("POST /v1/auth/register", authHandlers.register)
		mux.HandleFunc("POST /v1/auth/login", authHandlers.login)
	}

	// 业务 API 路由组：除上面注册的公开认证接口外，所有 /v1/ 请求先经过 requireUser 中间件，
	// 再进入 apiMux。新增的接口只要注册到 apiMux 上，就自动要求登录 Token。
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /v1/ping", handlePing)
	if deps.AdminStore != nil {
		apiMux.HandleFunc("GET /v1/models", handleAvailableModels(deps.AdminStore, deps.Logger))
	}
	if authHandlers != nil {
		apiMux.HandleFunc("POST /v1/auth/logout", authHandlers.logout)
		apiMux.HandleFunc("GET /v1/auth/me", authHandlers.me)
	}
	apiMux.HandleFunc("POST /v1/chat/completions", handleChatCompletions(deps.ModelRouter, deps.Logger))
	mux.Handle("/v1/", requireUser(deps.AuthService, deps.Logger)(apiMux))

	// 管理接口单独使用一条鉴权链：管理 Key 或管理员用户的登录 Token，
	// 普通用户的 Token 不能修改上游配置和用户。
	if deps.AdminStore != nil && deps.ConfigReloader != nil {
		admin := newAdminHandler(deps.Logger, deps.AdminStore, deps.ConfigReloader, deps.AuthService)
		adminMux := http.NewServeMux()
		admin.register(adminMux)
		mux.Handle("/admin/", requireAdmin(deps.AdminAuthenticator, deps.AuthService, deps.Logger)(adminMux))
	}

	// 中间件从外到内包裹 mux：
	// 请求先进入 accessLog，再由它调用 mux 里匹配到的 handler；
	// 受保护的 /v1/ 和 /admin/ 请求还会再经过各自的鉴权中间件。
	return accessLog(deps.Logger, deps.RequestLogs)(mux)
}

// healthResponse 是健康检查的响应体。
// 单独定义成结构体，比手写字符串更不容易出错，也方便序列化测试。
type healthResponse struct {
	Status string `json:"status"`
}

// handleHealthz 是存活探针（liveness）：只要进程能响应，就说明 HTTP 服务在正常工作。
//
// 后续如果引入数据库、Redis 等依赖，要区分：
//   - liveness：进程是否还活着，活不下去才应该被重启；
//   - readiness：依赖是否可用，暂时不可用时应该从流量里摘除，而不是被杀死。
//
// 第二个参数用 _ 表示“这个 handler 暂时不需要请求对象”。
func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	// 先设置响应头再写状态码，因为 WriteHeader 之后响应头就不能再修改了。
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	// json.NewEncoder 把结构体直接写到 ResponseWriter。
	// 编码失败在这里几乎不可能发生（结构体只有固定字段），所以按惯例忽略错误；
	// 真实业务里如果响应内容可能编码失败，必须记录日志并返回 500。
	_ = json.NewEncoder(w).Encode(healthResponse{Status: "ok"})
}

// handlePing 是 /v1/ 业务路由组下的调试接口，用来验证登录 Token 鉴权是否生效。
// 它和后续的业务接口一样会先经过 requireUser 中间件，只有携带合法 Token 才能访问。
func handlePing(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(healthResponse{Status: "ok"})
}

// Run 启动服务并阻塞，直到 ctx 被取消（收到退出信号）或服务异常退出。
//
// 这里展示了 Go 里非常常见的“后台阻塞操作 + select 等待”模式：
// 把阻塞的 ListenAndServe 放进 goroutine，用 channel 把结果传回主流程。
// 对比 Java：这里不需要线程池或 Future，一个 goroutine 加一个 channel 就够了。
func (s *Server) Run(ctx context.Context) error {
	// 缓冲大小为 1：即使主流程不再读取，发送方也不会永久阻塞。
	errCh := make(chan error, 1)

	go func() {
		err := s.httpServer.ListenAndServe()
		// http.ErrServerClosed 是调用 Shutdown 后 ListenAndServe 的正常返回值，
		// 不是错误，要把它归零，否则正常退出会被当成失败。
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	select {
	case err := <-errCh:
		// 还没收到退出信号，服务就自己退出了：通常是端口被占用、地址非法等启动错误。
		return err
	case <-ctx.Done():
		s.logger.Info("收到退出信号，开始优雅关闭", "timeout", s.shutdownTimeout.String())
	}

	// 优雅关闭要使用一个全新的、独立的 context。
	// 不能复用上面已经被取消的 ctx，否则 Shutdown 一开始就会因为 ctx 已取消而立刻失败。
	// 新 context 的作用是设置“最多等多久”的 deadline。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()

	// Shutdown 会：停止接受新连接，并等待正在处理的请求完成。
	if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
		// 等待超时后强制关闭剩余连接，避免进程永远卡在关闭阶段。
		_ = s.httpServer.Close()
		return fmt.Errorf("优雅关闭超时（>%s）: %w", s.shutdownTimeout, err)
	}

	// 正常关闭后，监听 goroutine 会向 errCh 写入 nil。
	// 这里读一次，确保 goroutine 已经退出再返回。
	<-errCh
	s.logger.Info("已优雅关闭")
	return nil
}
