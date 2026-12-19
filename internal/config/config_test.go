package config

import (
	"log/slog"
	"testing"
	"time"
)

// clearEnv 把本包读取的环境变量全部设为空字符串。
// config.Load 把空值视为“未设置”，因此测试结果不会受本机环境影响。
//
// t.Setenv 会自动在测试结束后恢复原值；但使用 t.Setenv 的测试不能 t.Parallel()。
func clearEnv(t *testing.T) {
	t.Helper() // 标记为测试辅助函数，出错时报告调用方行号
	t.Setenv(EnvHTTPAddr, "")
	t.Setenv(EnvLogLevel, "")
	t.Setenv(EnvLogFile, "")
	t.Setenv(EnvAdminAPIKey, "")
	t.Setenv(EnvMySQLDSN, "")
	t.Setenv(EnvRedisAddr, "")
	t.Setenv(EnvRedisPassword, "")
	t.Setenv(EnvRedisDB, "")
	t.Setenv(EnvAuthTokenTTL, "")
	t.Setenv(EnvAuthAllowRegister, "")
	t.Setenv(EnvShutdownTimeout, "")
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() 返回错误: %v", err)
	}

	// Config 的字段都是可比较类型（string / int / int64），可以直接用 == 比较。
	if cfg != Default() {
		t.Fatalf("Load() = %+v, 期望默认配置 %+v", cfg, Default())
	}
}

func TestLoadOverrides(t *testing.T) {
	clearEnv(t)

	t.Setenv(EnvHTTPAddr, "127.0.0.1:9090")
	t.Setenv(EnvLogLevel, "DEBUG") // 验证大小写不敏感
	t.Setenv(EnvLogFile, "logs/test.log")
	t.Setenv(EnvAdminAPIKey, "AdminKey12345678")
	t.Setenv(EnvMySQLDSN, "user:pass@tcp(127.0.0.1:3306)/switch")
	t.Setenv(EnvRedisAddr, "127.0.0.1:6379")
	t.Setenv(EnvRedisPassword, "redis-secret")
	t.Setenv(EnvRedisDB, "3")
	t.Setenv(EnvAuthTokenTTL, "24h")
	t.Setenv(EnvAuthAllowRegister, "false")
	t.Setenv(EnvShutdownTimeout, "3s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() 返回错误: %v", err)
	}

	want := Config{
		HTTPAddr:          "127.0.0.1:9090",
		LogLevel:          slog.LevelDebug,
		LogFile:           "logs/test.log",
		AdminAPIKey:       "AdminKey12345678",
		MySQLDSN:          "user:pass@tcp(127.0.0.1:3306)/switch",
		RedisAddr:         "127.0.0.1:6379",
		RedisPassword:     "redis-secret",
		RedisDB:           3,
		AuthTokenTTL:      24 * time.Hour,
		AuthAllowRegister: false,
		ShutdownTimeout:   3 * time.Second,
	}
	if cfg != want {
		t.Fatalf("Load() = %+v, 期望 %+v", cfg, want)
	}
}

// TestLoadInvalid 使用表驱动测试（table-driven tests）。
// 这是 Go 里最常见的测试写法：把用例放进切片，循环执行。
func TestLoadInvalid(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{name: "非法日志级别", key: EnvLogLevel, value: "verbose"},
		{name: "非法时间格式", key: EnvShutdownTimeout, value: "abc"},
		{name: "非正的关闭超时", key: EnvShutdownTimeout, value: "0s"},
		{name: "非法的 Redis DB", key: EnvRedisDB, value: "abc"},
		{name: "负数 Redis DB", key: EnvRedisDB, value: "-1"},
		{name: "非法 Token 有效期", key: EnvAuthTokenTTL, value: "abc"},
		{name: "非正的 Token 有效期", key: EnvAuthTokenTTL, value: "0s"},
		{name: "非法注册开关", key: EnvAuthAllowRegister, value: "maybe"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv(tc.key, tc.value)

			if _, err := Load(); err == nil {
				t.Fatalf("Load() 期望返回错误，实际成功（%s=%q）", tc.key, tc.value)
			}
		})
	}
}
