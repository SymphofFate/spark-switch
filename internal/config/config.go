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
	"strconv"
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
	// EnvAdminAPIKey 是管理接口（/admin/...）的管理 Key，作为管理员登录之外的运维凭证。
	// 为空时只能用管理员用户的登录 Token 访问管理接口；两者都没有时管理接口统一返回 401。
	EnvAdminAPIKey = "SPARK_ADMIN_API_KEY"
	// EnvMySQLDSN 是 MySQL 连接 DSN（例如 root:password@tcp(127.0.0.1:3306)/switch?...）。
	// 上游 AI 配置（upstreams、ai_models）、用户（users）与请求日志都保存在该数据库。
	EnvMySQLDSN = "SPARK_MYSQL_DSN"
	// EnvRedisAddr 是保存登录会话的 Redis 地址，格式 host:port。
	// 会话 key 是随机 Token，value 是用户信息 JSON，不保存可解密出用户信息的 JWT。
	EnvRedisAddr = "SPARK_REDIS_ADDR"
	// EnvRedisPassword 是 Redis 密码；本地开发 Redis 未设置密码时留空。
	EnvRedisPassword = "SPARK_REDIS_PASSWORD"
	// EnvRedisDB 是 Redis 逻辑数据库编号，默认 0。
	EnvRedisDB = "SPARK_REDIS_DB"
	// EnvAuthTokenTTL 是登录 Token 在 Redis 中的有效期，使用 Go 时长格式，默认 168h（7 天）。
	EnvAuthTokenTTL = "SPARK_AUTH_TOKEN_TTL"
	// EnvAuthAllowRegister 控制是否开放公开注册（POST /v1/auth/register），默认 true。
	// 关闭后只能由管理员通过管理接口创建用户。
	EnvAuthAllowRegister = "SPARK_AUTH_ALLOW_REGISTER"
	// EnvShutdownTimeout 是优雅关闭的最长等待时间，使用 Go 的时长格式，如 "10s"、"500ms"。
	EnvShutdownTimeout = "SPARK_SHUTDOWN_TIMEOUT"
)

// Config 是服务运行期间使用的配置。
//
// 这里全部用值类型字段，并且读取后不再修改，所以可以放心地在多个 goroutine
// 之间共享一份 Config（只读数据天然并发安全）。
type Config struct {
	HTTPAddr          string
	LogLevel          slog.Level
	LogFile           string
	AdminAPIKey       string
	MySQLDSN          string
	RedisAddr         string
	RedisPassword     string
	RedisDB           int
	AuthTokenTTL      time.Duration
	AuthAllowRegister bool
	ShutdownTimeout   time.Duration
}

// Default 返回默认配置。
func Default() Config {
	return Config{
		HTTPAddr:          ":8080",
		LogLevel:          slog.LevelInfo,
		LogFile:           "", // 默认只输出到控制台；需要落盘时配置 SPARK_LOG_FILE
		AdminAPIKey:       "", // 不内置管理 Key；未配置时只能用管理员用户的登录 Token
		MySQLDSN:          "", // 不内置 DSN；启动时必须通过环境变量提供
		RedisAddr:         "192.168.5.10:6379",
		RedisPassword:     "",
		RedisDB:           0,
		AuthTokenTTL:      7 * 24 * time.Hour,
		AuthAllowRegister: true,
		ShutdownTimeout:   10 * time.Second,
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

	if v, ok := os.LookupEnv(EnvAdminAPIKey); ok && v != "" {
		cfg.AdminAPIKey = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvMySQLDSN); ok && v != "" {
		cfg.MySQLDSN = strings.TrimSpace(v)
	}

	if v, ok := os.LookupEnv(EnvRedisAddr); ok && v != "" {
		cfg.RedisAddr = strings.TrimSpace(v)
	}

	// 密码可能包含空格，不做 TrimSpace，只按原值保留。
	if v, ok := os.LookupEnv(EnvRedisPassword); ok && v != "" {
		cfg.RedisPassword = v
	}

	if v, ok := os.LookupEnv(EnvRedisDB); ok && v != "" {
		db, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || db < 0 {
			return Config{}, fmt.Errorf("%s=%q 必须是非负整数", EnvRedisDB, v)
		}
		cfg.RedisDB = db
	}

	if v, ok := os.LookupEnv(EnvAuthTokenTTL); ok && v != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return Config{}, fmt.Errorf("%s=%q 不是合法的时间长度（示例：24h、168h）: %w", EnvAuthTokenTTL, v, err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("%s 必须大于 0，当前为 %s", EnvAuthTokenTTL, d)
		}
		cfg.AuthTokenTTL = d
	}

	if v, ok := os.LookupEnv(EnvAuthAllowRegister); ok && v != "" {
		allow, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return Config{}, fmt.Errorf("%s=%q 不是合法的布尔值（示例：true、false）: %w", EnvAuthAllowRegister, v, err)
		}
		cfg.AuthAllowRegister = allow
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
