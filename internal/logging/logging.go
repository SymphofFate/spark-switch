// Package logging 封装结构化日志器的创建。
//
// 这里使用标准库 log/slog，而不是第三方日志库：
// 先把标准库的能力用熟，理解日志级别、Handler、结构化字段这些概念；
// 将来确实有需求（比如接入 OpenTelemetry）时再替换实现，业务代码不需要改。
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

// Options 描述日志器的输出行为。
type Options struct {
	// Level 是日志级别，低于该级别的日志会被 Handler 直接丢弃。
	Level slog.Level

	// FilePath 是可选的日志文件路径。
	// 为空表示只输出到控制台；非空时同时输出到控制台并追加写入该文件。
	// 相对路径相对于进程当前工作目录。
	FilePath string
}

// New 创建一个结构化的 *slog.Logger，同时返回一个在程序退出时调用的清理函数。
//
// 输出目标：
//   - 始终输出到 os.Stdout：本地开发可直接看到，也符合容器通过标准输出收集日志的约定；
//   - 当 opts.FilePath 非空时，用 io.MultiWriter 把每条日志同时写入文件：
//     每写一行日志，MultiWriter 会依次写 stdout 和文件，而不是维护两套 logger；
//   - 文件以追加方式打开，目录不存在会自动创建，重启服务不会清空历史日志；
//   - 清理函数负责关闭文件句柄（没有文件时是一个可安全调用的空函数）。
//
// 日志调用并发安全：slog.Logger 本身支持并发使用，os.File 的 Write 也是并发安全的。
//
// 注意：这里没有实现日志轮转，日志文件会持续增长。
// 本地开发可以接受；生产环境建议只输出到 stdout 交给日志收集系统，
// 或者后续引入支持轮转的第三方 Writer（例如 lumberjack）替换 os.File。
func New(opts Options) (*slog.Logger, func() error, error) {
	writers := []io.Writer{os.Stdout}
	cleanup := func() error { return nil }

	if opts.FilePath != "" {
		dir := filepath.Dir(opts.FilePath)
		// "app.log" 这类没有目录的路径，Dir 返回 "."，不需要创建目录。
		if dir != "." && dir != "" {
			// MkdirAll 会递归创建目录，目录已存在时不会报错。
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, nil, fmt.Errorf("创建日志目录 %s: %w", dir, err)
			}
		}

		// O_APPEND：追加写入，重启不清空历史日志；
		// O_CREATE：文件不存在时创建；
		// O_WRONLY：只需要写权限。
		f, err := os.OpenFile(opts.FilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, nil, fmt.Errorf("打开日志文件 %s: %w", opts.FilePath, err)
		}
		cleanup = f.Close
		writers = append(writers, f)
	}

	// io.MultiWriter：把一次 Write 依次转发给所有 Writer。
	// 只要其中一个目标写入失败，Write 就返回错误；
	// 由于 slog 的日志方法不返回 error，这类写入错误不会中断业务，但可能丢失该条日志。
	output := io.MultiWriter(writers...)

	// TextHandler 输出形如：
	//   time=2026-... level=INFO msg="请求完成" method=GET path=/healthz status=200
	// 生产环境如果需要被 ELK/Loki 采集，可以换成 slog.NewJSONHandler，
	// 日志调用处（logger.Info(..., "key", value)）完全不用改。
	handler := slog.NewTextHandler(output, &slog.HandlerOptions{
		Level: opts.Level,
	})

	return slog.New(handler), cleanup, nil
}
