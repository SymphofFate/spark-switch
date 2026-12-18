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
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvUpstreamBaseURL, "")
	t.Setenv(EnvUpstreamAPIKey, "")
	t.Setenv(EnvModelRoutes, "")
	t.Setenv(EnvMySQLDSN, "")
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
	t.Setenv(EnvAPIKey, "AbCdEf1234567890")
	t.Setenv(EnvUpstreamBaseURL, "http://127.0.0.1:9000/v1")
	t.Setenv(EnvUpstreamAPIKey, "upstream-test-key")
	t.Setenv(EnvModelRoutes, "model-a=deepseek,model-b=other")
	t.Setenv(EnvMySQLDSN, "user:pass@tcp(127.0.0.1:3306)/switch")
	t.Setenv(EnvShutdownTimeout, "3s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() 返回错误: %v", err)
	}

	want := Config{
		HTTPAddr:        "127.0.0.1:9090",
		LogLevel:        slog.LevelDebug,
		LogFile:         "logs/test.log",
		APIKey:          "AbCdEf1234567890",
		UpstreamBaseURL: "http://127.0.0.1:9000/v1",
		UpstreamAPIKey:  "upstream-test-key",
		ModelRoutes:     "model-a=deepseek,model-b=other",
		MySQLDSN:        "user:pass@tcp(127.0.0.1:3306)/switch",
		ShutdownTimeout: 3 * time.Second,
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
