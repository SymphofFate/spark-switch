package logging

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewWritesToFileAndCreatesDirectory(t *testing.T) {
	// 日志目录还不存在，验证 New 会自动创建多级目录。
	path := filepath.Join(t.TempDir(), "nested", "logs", "app.log")

	logger, cleanup, err := New(Options{Level: slog.LevelInfo, FilePath: path})
	if err != nil {
		t.Fatalf("New() 返回错误: %v", err)
	}
	t.Cleanup(func() {
		_ = cleanup()
	})

	logger.Info("测试日志", "key", "value", "count", 3)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	content := string(data)
	for _, want := range []string{"测试日志", "key=value", "count=3"} {
		if !strings.Contains(content, want) {
			t.Fatalf("日志文件缺少 %q，实际内容:\n%s", want, content)
		}
	}
}

func TestNewAppendsToExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	// 模拟服务重启两次：每次重新创建 logger，都写入同一个日志文件。
	for _, msg := range []string{"第一条日志", "第二条日志"} {
		logger, cleanup, err := New(Options{Level: slog.LevelInfo, FilePath: path})
		if err != nil {
			t.Fatalf("New() 返回错误: %v", err)
		}
		logger.Info(msg)
		if err := cleanup(); err != nil {
			t.Fatalf("cleanup() 返回错误: %v", err)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	content := string(data)
	for _, want := range []string{"第一条日志", "第二条日志"} {
		if !strings.Contains(content, want) {
			t.Fatalf("日志文件缺少 %q（可能没有以追加模式打开），实际内容:\n%s", want, content)
		}
	}
}

func TestLevelFiltering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	logger, cleanup, err := New(Options{Level: slog.LevelWarn, FilePath: path})
	if err != nil {
		t.Fatalf("New() 返回错误: %v", err)
	}
	logger.Info("低于级别的日志不应出现")
	logger.Warn("达到级别的日志应该出现")
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() 返回错误: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	content := string(data)
	if strings.Contains(content, "低于级别的日志不应出现") {
		t.Fatalf("Info 日志不应被写入 warn 级别日志文件:\n%s", content)
	}
	if !strings.Contains(content, "达到级别的日志应该出现") {
		t.Fatalf("Warn 日志未被写入日志文件:\n%s", content)
	}
}

func TestNewWithoutFile(t *testing.T) {
	logger, cleanup, err := New(Options{Level: slog.LevelInfo})
	if err != nil {
		t.Fatalf("New() 返回错误: %v", err)
	}
	if logger == nil {
		t.Fatal("New() 返回了 nil logger")
	}
	// 没有配置文件时，清理函数必须存在且可以安全调用，调用方不需要判空。
	if cleanup == nil {
		t.Fatal("New() 返回了 nil cleanup")
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup() 返回错误: %v", err)
	}
}

func TestNewFailsWhenLogFileIsDirectory(t *testing.T) {
	logger, cleanup, err := New(Options{Level: slog.LevelInfo, FilePath: t.TempDir()})
	if err == nil {
		t.Fatal("把目录当作日志文件时，期望 New() 返回错误")
	}
	if logger != nil || cleanup != nil {
		t.Fatal("New() 失败时 logger 和 cleanup 都应为 nil")
	}
}
