// Package config 负责集中管理服务的运行配置。
//
// 设计原则：
//  1. 配置只在进程启动时读取一次，解析失败立即返回错误（fail fast），
//     不要带着半截配置把服务启动起来；
//  2. 不在业务代码里散落 os.Getenv，所有环境变量名都集中在这里，
//     这样排查问题和写测试时只需要看这一个文件；
//  3. 每个配置项都有合理默认值，刚克隆项目就能直接运行。
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

// 环境变量名统一加 SPARK_ 前缀，避免和操作系统或本机其他工具的环境变量冲突。
const (
	// EnvHTTPAddr 是 HTTP 服务监听地址，例如 ":8080" 或 "127.0.0.1:8080"。
	EnvHTTPAddr = "SPARK_HTTP_ADDR"
	// EnvLogLevel 是日志级别，支持 debug/info/warn/error，大小写不敏感。
	EnvLogLevel = "SPARK_LOG_LEVEL"
	// EnvLogFile 是可选的日志文件路径；为空表示只输出到控制台，非空时控制台和文件同时输出。
	EnvLogFile = "SPARK_LOG_FILE"
	// EnvAPIKey 是调用业务 API（/v1/...）时使用的访问 Key。
	// 当前阶段使用配置中的固定值；后续接入用户体系后由数据库中的用户 Key 取代。
	EnvAPIKey = "SPARK_API_KEY"
	// EnvUpstreamBaseURL 是上游模型服务的 Base URL。
	// 默认使用 DeepSeek 的 OpenAI 兼容接口：https://api.deepseek.com
	EnvUpstreamBaseURL = "SPARK_UPSTREAM_BASE_URL"
	// EnvUpstreamAPIKey 是访问上游模型服务的 API Key（当前即 DeepSeek API Key）。
	// 它和 SPARK_API_KEY 是两把不同的 Key：前者用于访问上游，后者用于校验调用方。
	EnvUpstreamAPIKey = "SPARK_UPSTREAM_API_KEY"
	// EnvModelRoutes 是“请求模型名 -> 上游名称”的路由表，格式：
	// model=provider,model2=provider。
	// 当前只有 deepseek 这一个上游实现，默认暴露 DeepSeek 的模型。
	EnvModelRoutes = "SPARK_MODEL_ROUTES"
	// EnvMySQLDSN 是 MySQL 连接 DSN（例如 root:password@tcp(127.0.0.1:3306)/switch?...）。
	// 为空时不启用请求日志落库，只保留结构化日志。
	EnvMySQLDSN = "SPARK_MYSQL_DSN"
	// EnvShutdownTimeout 是优雅关闭的最长等待时间，使用 Go 的时长格式，如 "10s"、"500ms"。
	EnvShutdownTimeout = "SPARK_SHUTDOWN_TIMEOUT"
)

// Config 是服务运行期间使用的配置。
//
// 这里全部用值类型字段，并且读取后不再修改，所以可以放心地在多个 goroutine
// 之间共享一份 Config（只读数据天然并发安全）。
type Config struct {
	HTTPAddr        string
	LogLevel        slog.Level
	LogFile         string
	APIKey          string
	UpstreamBaseURL string
	UpstreamAPIKey  string
	ModelRoutes     string
	MySQLDSN        string
	ShutdownTimeout time.Duration
}

// Default 返回默认配置。
func Default() Config {
	return Config{
		HTTPAddr:        ":8080",
		LogLevel:        slog.LevelInfo,
		LogFile:         "", // 默认只输出到控制台；需要落盘时配置 SPARK_LOG_FILE
		APIKey:          "", // 默认不内置 Key；不配置时业务 API 会拒绝所有请求（fail closed）
		UpstreamBaseURL: "https://api.deepseek.com",
		UpstreamAPIKey:  "", // 上游 Key 不内置默认值；未配置时聊天代理返回 503
		// 默认把 DeepSeek 当前文档中的模型路由到名为 deepseek 的上游实现；
		// 可通过环境变量覆盖，格式：model=provider,model2=provider。
		ModelRoutes: "deepseek-flash=deepseek,deepseek-v4-pro=deepseek",
		// MySQL DSN 不内置默认值；为空时请求日志只写结构化日志，不落库。
		MySQLDSN:        "",
		ShutdownTimeout: 10 * time.Second,
	}
}

// Load 从环境变量加载配置；没有设置（或值为空字符串）的项使用默认值。
//
// 返回 error 时调用方必须终止启动。注意这里用了 %w 包装错误，
// 调用方可以用 errors.Is / errors.As 判断原始错误类型，类似 Java 的异常 cause。
func Load() (Config, error) {
	cfg := Default()

	// os.LookupEnv 与 os.Getenv 的区别：它返回 (值, 是否存在)。
	// 这里额外判断 v != ""，把空环境变量也当作“未设置”，
	// 避免启动脚本里 export SPARK_HTTP_ADDR= 导致服务监听失败。
	if v, ok := os.LookupEnv(EnvHTTPAddr); ok && v != "" {
		cfg.HTTPAddr = v
	}

	if v, ok := os.LookupEnv(EnvAPIKey); ok && v != "" {
		cfg.APIKey = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvUpstreamBaseURL); ok && v != "" {
		cfg.UpstreamBaseURL = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvUpstreamAPIKey); ok && v != "" {
		cfg.UpstreamAPIKey = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvModelRoutes); ok && v != "" {
		cfg.ModelRoutes = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvMySQLDSN); ok && v != "" {
		cfg.MySQLDSN = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvLogLevel); ok && v != "" {
		level, err := parseLogLevel(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s=%q: %w", EnvLogLevel, v, err)
		}
		cfg.LogLevel = level
	}

	if v, ok := os.LookupEnv(EnvLogFile); ok && v != "" {
		cfg.LogFile = v
	}

	if v, ok := os.LookupEnv(EnvShutdownTimeout); ok && v != "" {
		// time.ParseDuration 支持 "300ms"、"10s"、"1m30s" 等写法，
		// 相比自己拼整数，它和业务代码里写 time.Second 的写法风格一致。
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s=%q 不是合法的时间长度（示例：10s、500ms）: %w", EnvShutdownTimeout, v, err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("%s 必须大于 0，当前为 %s", EnvShutdownTimeout, d)
		}
		cfg.ShutdownTimeout = d
	}

	return cfg, nil
}

// parseLogLevel 把字符串解析成 slog.Level。
// 单独抽成小函数，便于以后增加 trace 级别或调整别名时不影响 Load 的主流程。
func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("不支持的日志级别，可选值：debug、info、warn、error")
	}
}
