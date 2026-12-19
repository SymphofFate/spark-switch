package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// unsetEnv 临时删除一个环境变量，并在测试结束后恢复原值。
//
// 为什么不用 t.Setenv(key, "")：godotenv 判断“是否已被环境变量覆盖”时只看变量是否存在，
// 即使值为空也不会用 .env 里的值覆盖。因此要验证加载行为，必须真正 Unset。
func unsetEnv(t *testing.T, key string) {
	t.Helper()

	old, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("删除环境变量 %s 失败: %v", key, err)
	}

	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, old)
			return
		}
		_ = os.Unsetenv(key)
	})
}

// writeEnvFile 在临时目录中写一个 .env 文件，返回文件路径。
func writeEnvFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入 .env 失败: %v", err)
	}
	return path
}

func TestLoadDotEnvMissingFileIsNotError(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")

	loaded, err := LoadDotEnv(path)
	if err != nil {
		t.Fatalf("LoadDotEnv() 返回错误: %v", err)
	}
	if loaded {
		t.Fatal("LoadDotEnv() loaded = true，期望 false")
	}
}

func TestLoadDotEnvAndPrecedence(t *testing.T) {
	const (
		newKey      = "SPARK_TEST_DOTENV_NEW"
		existingKey = "SPARK_TEST_DOTENV_EXISTING"
		quotedKey   = "SPARK_TEST_DOTENV_QUOTED"
	)

	// 确保这两个变量测试前不存在，这样 .env 中的值才能写入。
	unsetEnv(t, newKey)
	unsetEnv(t, quotedKey)
	// 这个变量已由外部环境设置，验证 .env 不会覆盖它。
	t.Setenv(existingKey, "from-process-env")

	path := writeEnvFile(t, `
# 注释行
SPARK_TEST_DOTENV_NEW=from-dotenv
SPARK_TEST_DOTENV_EXISTING=from-dotenv
SPARK_TEST_DOTENV_QUOTED="hello world"
`)

	loaded, err := LoadDotEnv(path)
	if err != nil {
		t.Fatalf("LoadDotEnv() 返回错误: %v", err)
	}
	if !loaded {
		t.Fatal("LoadDotEnv() loaded = false，期望 true")
	}

	if got := os.Getenv(newKey); got != "from-dotenv" {
		t.Fatalf("%s = %q，期望 from-dotenv", newKey, got)
	}
	if got := os.Getenv(existingKey); got != "from-process-env" {
		t.Fatalf("%s = %q，期望保持进程环境变量的值 from-process-env", existingKey, got)
	}
	if got := os.Getenv(quotedKey); got != "hello world" {
		t.Fatalf("%s = %q，期望去掉引号后的 hello world", quotedKey, got)
	}
}

// TestLoadDotEnvFeedsConfig 验证完整链路：
// .env 文件 -> 写入环境变量 -> config.Load 解析成 Config。
func TestLoadDotEnvFeedsConfig(t *testing.T) {
	unsetEnv(t, EnvHTTPAddr)
	unsetEnv(t, EnvLogLevel)
	unsetEnv(t, EnvLogFile)
	unsetEnv(t, EnvAdminAPIKey)
	unsetEnv(t, EnvMySQLDSN)
	unsetEnv(t, EnvRedisAddr)
	unsetEnv(t, EnvRedisPassword)
	unsetEnv(t, EnvRedisDB)
	unsetEnv(t, EnvAuthTokenTTL)
	unsetEnv(t, EnvAuthAllowRegister)
	unsetEnv(t, EnvShutdownTimeout)

	path := writeEnvFile(t,
		"SPARK_HTTP_ADDR=127.0.0.1:19090\n"+
			"SPARK_LOG_LEVEL=debug\n"+
			"SPARK_LOG_FILE=logs/test.log\n"+
			"SPARK_ADMIN_API_KEY=AdminKey12345678\n"+
			"SPARK_MYSQL_DSN=user:pass@tcp(127.0.0.1:3306)/switch\n"+
			"SPARK_REDIS_ADDR=127.0.0.1:16379\n"+
			"SPARK_REDIS_PASSWORD=redis-secret\n"+
			"SPARK_REDIS_DB=2\n"+
			"SPARK_AUTH_TOKEN_TTL=12h\n"+
			"SPARK_AUTH_ALLOW_REGISTER=false\n"+
			"SPARK_SHUTDOWN_TIMEOUT=2s\n",
	)

	loaded, err := LoadDotEnv(path)
	if err != nil {
		t.Fatalf("LoadDotEnv() 返回错误: %v", err)
	}
	if !loaded {
		t.Fatal("LoadDotEnv() loaded = false，期望 true")
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() 返回错误: %v", err)
	}

	want := Config{
		HTTPAddr:          "127.0.0.1:19090",
		LogLevel:          slog.LevelDebug,
		LogFile:           "logs/test.log",
		AdminAPIKey:       "AdminKey12345678",
		MySQLDSN:          "user:pass@tcp(127.0.0.1:3306)/switch",
		RedisAddr:         "127.0.0.1:16379",
		RedisPassword:     "redis-secret",
		RedisDB:           2,
		AuthTokenTTL:      12 * time.Hour,
		AuthAllowRegister: false,
		ShutdownTimeout:   2 * time.Second,
	}
	if cfg != want {
		t.Fatalf("Load() = %+v，期望 %+v", cfg, want)
	}
}

func TestLoadDotEnvReadError(t *testing.T) {
	// 传入一个目录路径：文件“存在”，但不是可读取的 .env 文件，应返回错误。
	loaded, err := LoadDotEnv(t.TempDir())
	if err == nil {
		t.Fatal("LoadDotEnv(目录) 期望返回错误，实际为 nil")
	}
	if loaded {
		t.Fatal("LoadDotEnv() loaded = true，期望 false")
	}
}
