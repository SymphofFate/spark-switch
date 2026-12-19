package server

import (
	"context"
	"log/slog"

	"github.com/SymphofFate/spark-switch/internal/usage"
)

// requestState 保存一次请求中由 handler 写入、由访问日志中间件在请求完成后读取的信息。
//
// 记录链路是：
//
//	accessLog 中间件创建 state 并放入 context
//	→ 聊天 handler 解析出 model、解析出 token usage 后写入 state
//	→ handler 返回后，accessLog 统一输出一条“请求完成”日志
//
// 只有处理当前请求的 goroutine 会写这些字段，accessLog 在 ServeHTTP 返回之后才读取，
// 因此不需要加锁。
type requestState struct {
	RequestID string
	Logger    *slog.Logger // 已经带有 request_id 字段的请求级 logger

	// UserID 是鉴权通过后的用户主键；0 表示未鉴权（例如 /healthz 或使用管理 Key 的请求）。
	UserID uint64

	ModelCode  string
	Usage      usage.Usage
	UsageFound bool
}

type requestStateKey struct{}

// requestStateFromContext 取出当前请求的状态。
// 如果某个测试直接调用 handler 而没有经过 accessLog 中间件，会返回 nil，调用方需要判空。
func requestStateFromContext(ctx context.Context) *requestState {
	state, _ := ctx.Value(requestStateKey{}).(*requestState)
	return state
}
