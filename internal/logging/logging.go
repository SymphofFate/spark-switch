// Package logging 封装结构化日志器的创建。
//
// 这里使用标准库 log/slog，而不是第三方日志库：
// 先把标准库的能力用熟，理解日志级别、Handler、结构化字段这些概念；
// 将来确实有需求（比如接入 OpenTelemetry）时再替换实现，业务代码不需要改。
package logging

import (
	"log/slog"
	"os"
)

// New 根据日志级别创建一个 *slog.Logger。
//
// 输出格式选择 TextHandler：开发时形如
//
//	time=2026-... level=INFO msg="请求完成" method=GET path=/healthz status=200
//
// 直接可读。生产环境如果需要被 ELK/Loki 采集，可以换成 slog.NewJSONHandler，
// 日志调用处（logger.Info(..., "key", value)）完全不用改。
//
// 输出到 os.Stdout 而不是 os.Stderr：容器环境下标准输出是收集日志的默认约定。
func New(level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: level, // 低于该级别的日志会被 Handler 直接丢弃，不产生字符串拼接开销
	}))
}
