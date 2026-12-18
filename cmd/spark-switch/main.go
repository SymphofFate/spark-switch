// Command spark-switch 是 AI 中转站的入口程序。
//
// M0 阶段只做三件事：读取配置、启动 HTTP 服务、响应 /healthz。
// 后续的代理、路由、计费能力会以 internal 包的形式挂到这个进程里，
// 现在先把“一个服务如何可靠地启动和退出”这套骨架搭好。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/config"
	"github.com/SymphofFate/spark-switch/internal/logging"
	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/server"
	"github.com/SymphofFate/spark-switch/internal/store"
)

// main 只保留“最后一道错误出口”。
//
// 真正的启动逻辑放在 run() 里并返回 error，好处是：
//  1. 错误可以一路用 %w 包装，保留调用链；
//  2. 未来可以写集成测试直接调用 run()，而不是在测试里调用 os.Exit；
//  3. os.Exit 会跳过 defer，所以只在 main 里调用一次。
func main() {
	if err := run(); err != nil {
		// 走到这里时 logger 可能还没创建（例如配置本身解析失败），
		// 因此使用 slog 的默认 logger 把错误写到 stderr。
		slog.Error("spark-switch 启动失败", "error", err)
		os.Exit(1)
	}
}

func run() error {
	// 1. 先加载项目根目录下的 .env（如果存在）。
	//
	// 顺序很重要：.env 只是把文件里的键值对补充进进程环境变量，
	// 后面的 config.Load 仍然统一从环境变量读取。这样业务代码只认识一套
	// “环境变量配置”，不需要知道值来自 .env、Shell 还是 Docker。
	//
	// godotenv.Load 不会覆盖已经存在的环境变量，所以优先级是：
	//   进程环境变量（Shell/Docker 注入）> .env 文件 > config.Default() 默认值
	//
	// .env 路径相对于进程当前工作目录，因此开发时应在项目根目录启动服务。
	envFileLoaded, err := config.LoadDotEnv(config.DefaultEnvFile)
	if err != nil {
		return fmt.Errorf("加载 .env 配置: %w", err)
	}

	// 2. 加载配置。配置错误属于启动期错误，应当立即失败，
	//    不要带着不完整/错误的配置把服务启动起来。
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("加载配置: %w", err)
	}

	// 3. 创建结构化日志器。之后所有日志都通过 logger 输出，
	//    这样日志字段是结构化的，后续接入日志系统时不需要改业务代码。
	//
	// logging.New 默认写 stdout；如果配置了 SPARK_LOG_FILE，会同时追加写入文件。
	// 它还会返回一个清理函数，用于在程序退出时关闭日志文件句柄。
	logger, closeLogger, err := logging.New(logging.Options{
		Level:    cfg.LogLevel,
		FilePath: cfg.LogFile,
	})
	if err != nil {
		return fmt.Errorf("初始化日志: %w", err)
	}
	defer func() {
		// defer 在 run 返回前执行，保证无论正常退出还是启动失败都会关闭文件。
		// 这里不再通过 logger 记录，避免关闭后仍尝试写文件；改用 stderr 输出关闭错误。
		if err := closeLogger(); err != nil {
			fmt.Fprintf(os.Stderr, "关闭日志文件失败: %v\n", err)
		}
	}()

	// 3.1 用配置里的固定 Key 构建鉴权器。
	// 当前没有用户表和数据库，因此只校验这一把 Key；
	// 后续接入用户体系时，只需替换 Authenticator 的 Key 来源，HTTP 层的鉴权中间件不用改。
	authenticator := auth.New(cfg.APIKey)
	if !authenticator.HasKeys() {
		logger.Warn("未配置 SPARK_API_KEY，所有 /v1 业务接口都会返回 401")
	}

	// 3.2 MySQL 是 AI 配置和请求日志的存储。启动时连接数据库并执行内嵌迁移；
	// 未配置 SPARK_MYSQL_DSN、连接失败或迁移失败都会导致启动失败。
	mysqlStore, err := store.OpenMySQL(context.Background(), cfg.MySQLDSN)
	if err != nil {
		return fmt.Errorf("初始化 MySQL 存储: %w", err)
	}
	defer func() {
		// defer 在 run 返回前执行；它比日志文件清理 defer 更晚注册，因此会先关闭。
		if err := mysqlStore.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "关闭 MySQL 连接失败: %v\n", err)
		}
	}()
	requestLogs := store.RequestLogWriter(mysqlStore)

	// 3.3 从数据库加载启用的上游 AI 服务（base_url、api_key、protocol）和模型路由。
	aiCtx, cancelAI := context.WithTimeout(context.Background(), 5*time.Second)
	aiConfig, err := mysqlStore.LoadAIConfig(aiCtx)
	cancelAI()
	if err != nil {
		return fmt.Errorf("加载数据库 AI 配置: %w", err)
	}

	// 根据上游配置构建 provider 实现。
	// 当前支持 protocol=openai（OpenAI Chat Completions 兼容协议），
	// 以后接入其他协议时在这里增加对应的 provider.ChatProvider 实现。
	providers := make(map[string]provider.ChatProvider, len(aiConfig.Upstreams))
	upstreamsByID := make(map[uint64]store.AIUpstream, len(aiConfig.Upstreams))
	for _, upstream := range aiConfig.Upstreams {
		if strings.TrimSpace(upstream.Name) == "" {
			return fmt.Errorf("上游配置缺少 name（id=%d）", upstream.ID)
		}
		if strings.TrimSpace(upstream.APIKey) == "" {
			return fmt.Errorf("上游 %q 未配置 api_key", upstream.Name)
		}

		var chatProvider provider.ChatProvider
		switch upstream.Protocol {
		case "openai":
			client, err := provider.NewClient(provider.Config{
				BaseURL: upstream.BaseURL,
				APIKey:  upstream.APIKey,
			})
			if err != nil {
				return fmt.Errorf("初始化上游 %q: %w", upstream.Name, err)
			}
			chatProvider = client
		default:
			return fmt.Errorf("上游 %q 使用了不支持的协议 %q", upstream.Name, upstream.Protocol)
		}

		providers[upstream.Name] = chatProvider
		upstreamsByID[upstream.ID] = upstream
	}

	// 把数据库中的 ai_models 路由转换成 router 需要的 map：
	// model_code -> 上游名称。
	routes := make(map[string]string, len(aiConfig.Models))
	for _, model := range aiConfig.Models {
		upstream, ok := upstreamsByID[model.UpstreamID]
		if !ok {
			return fmt.Errorf("模型 %q 引用了未启用的上游 id=%d", model.ModelCode, model.UpstreamID)
		}
		routes[model.ModelCode] = upstream.Name
	}
	if len(routes) == 0 {
		return fmt.Errorf("数据库中未配置启用的模型（ai_models）")
	}

	modelRouter, err := router.New(routes, providers)
	if err != nil {
		return fmt.Errorf("初始化模型路由: %w", err)
	}

	logger.Info("配置加载完成",
		"addr", cfg.HTTPAddr,
		"log_level", cfg.LogLevel.String(),
		"log_file", cfg.LogFile,
		"env_file_loaded", envFileLoaded,
		"api_auth_enabled", authenticator.HasKeys(), // 只记录是否启用，绝不记录 Key 本身
		"mysql_enabled", true,
		"upstreams", len(aiConfig.Upstreams),
		"models", modelRouter.Models(),
	)

	// 4. 把系统信号转换成 context 的取消信号。
	//
	// signal.NotifyContext 是 Go 里处理优雅退出的推荐方式：
	//   - os.Interrupt      对应 Ctrl+C（Windows 与 Unix 都有）
	//   - syscall.SIGTERM   对应 kill/容器停止信号（Windows 上用于兼容）
	// 收到信号后 ctx.Done() 被关闭，server.Run 监听到取消就会开始优雅关闭。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop() // 程序退出时释放信号监听资源

	// 5. 组装并启动 HTTP 服务。New 只做组装，Run 才真正监听端口。
	srv := server.New(cfg, logger, authenticator, modelRouter, requestLogs)
	logger.Info("HTTP 服务启动", "addr", cfg.HTTPAddr)
	if err := srv.Run(ctx); err != nil {
		// 先通过配置好的 logger 记录一次，保证错误也会进入日志文件；
		// 返回 main 后还会用默认 logger 在 stderr 打印一条启动失败信息。
		logger.Error("HTTP 服务异常退出", "error", err)
		return fmt.Errorf("运行 HTTP 服务: %w", err)
	}

	logger.Info("服务已退出")
	return nil
}
