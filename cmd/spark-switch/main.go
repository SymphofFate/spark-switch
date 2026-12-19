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
	"syscall"
	"time"

	"github.com/SymphofFate/spark-switch/internal/aiconfig"
	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/config"
	"github.com/SymphofFate/spark-switch/internal/logging"
	"github.com/SymphofFate/spark-switch/internal/server"
	"github.com/SymphofFate/spark-switch/internal/store"
	"github.com/redis/go-redis/v9"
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

	// 3.1 MySQL 是 AI 配置、用户和请求日志的存储。启动时连接数据库并执行内嵌迁移；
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

	// 3.2 Redis 保存登录会话：key 是随机 Token，value 是用户信息 JSON，并带过期时间。
	// 不使用 JWT，因此 Token 本身不携带任何可被反向解码的用户信息。
	// Redis 不可用时服务无法鉴权，和 MySQL 一样在启动阶段 fail fast。
	redisClient := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	redisPingCtx, cancelRedisPing := context.WithTimeout(context.Background(), 5*time.Second)
	pingErr := redisClient.Ping(redisPingCtx).Err()
	cancelRedisPing()
	if pingErr != nil {
		_ = redisClient.Close()
		// 不打印密码；地址和 DB 编号足够定位连接问题。
		return fmt.Errorf("连接 Redis (%s db=%d): %w", cfg.RedisAddr, cfg.RedisDB, pingErr)
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "关闭 Redis 连接失败: %v\n", err)
		}
	}()

	sessionStore := auth.NewRedisSessionStore(redisClient)
	authService := auth.NewService(mysqlStore, sessionStore, auth.ServiceOptions{
		TokenTTL:          cfg.AuthTokenTTL,
		AllowRegistration: cfg.AuthAllowRegister,
	})

	// 3.3 从数据库加载 AI 配置，构建 provider 与模型路由。
	// aiconfig.Manager 支持运行时 Reload：管理接口修改数据库后会调用它，原子替换路由表。
	aiCtx, cancelAI := context.WithTimeout(context.Background(), 10*time.Second)
	aiManager, err := aiconfig.NewManager(aiCtx, mysqlStore)
	cancelAI()
	if err != nil {
		return fmt.Errorf("初始化 AI 配置: %w", err)
	}
	modelRouter := aiManager.Router()

	// 3.4 管理接口可以使用单独的管理 Key，也可以使用管理员用户的登录 Token。
	adminAuthenticator := auth.New(cfg.AdminAPIKey)
	if !adminAuthenticator.HasKeys() {
		logger.Warn("未配置 SPARK_ADMIN_API_KEY，管理接口只能由 admin 角色的用户 Token 访问")
	}

	logger.Info("配置加载完成",
		"addr", cfg.HTTPAddr,
		"log_level", cfg.LogLevel.String(),
		"log_file", cfg.LogFile,
		"env_file_loaded", envFileLoaded,
		"admin_api_enabled", adminAuthenticator.HasKeys(), // 只记录是否启用，绝不记录 Key 本身
		"mysql_enabled", true,
		"redis_addr", cfg.RedisAddr,
		"redis_db", cfg.RedisDB,
		"auth_token_ttl", cfg.AuthTokenTTL.String(),
		"allow_registration", cfg.AuthAllowRegister,
		"models", modelRouter.Models(),
	)
	if len(modelRouter.Models()) == 0 {
		logger.Warn("数据库中还没有启用的模型，可通过管理接口 POST /admin/models 配置")
	}

	// 4. 把系统信号转换成 context 的取消信号。
	//
	// signal.NotifyContext 是 Go 里处理优雅退出的推荐方式：
	//   - os.Interrupt      对应 Ctrl+C（Windows 与 Unix 都有）
	//   - syscall.SIGTERM   对应 kill/容器停止信号（Windows 上用于兼容）
	// 收到信号后 ctx.Done() 被关闭，server.Run 监听到取消就会开始优雅关闭。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop() // 程序退出时释放信号监听资源

	// 5. 组装并启动 HTTP 服务。New 只做组装，Run 才真正监听端口。
	srv := server.New(cfg, server.Dependencies{
		Logger:             logger,
		AuthService:        authService,
		AdminAuthenticator: adminAuthenticator,
		ModelRouter:        modelRouter,
		RequestLogs:        requestLogs,
		AdminStore:         mysqlStore,
		ConfigReloader:     aiManager,
	})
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
