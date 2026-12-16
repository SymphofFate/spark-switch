package server

import (
	"log/slog"
	"net/http"
	"time"
)

// statusRecorder 包装 http.ResponseWriter，用来记录 handler 实际写出的状态码。
//
// 为什么要包一层：http.ResponseWriter 只提供“写”的方法，
// 没有“读取已写状态码”的方法，所以日志中间件只能自己记录。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader 记录第一次写出的状态码。
// 按 net/http 约定，第一次 WriteHeader 生效，后续调用会被忽略，
// 所以这里用 status == 0 做判断，只记录第一次。
func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

// Write 处理“handler 没显式调用 WriteHeader 就直接写响应体”的情况。
// 按 net/http 约定，这时隐式状态码是 200。
func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}

// Unwrap 让 http.ResponseController 能穿透这层包装，拿到原始的 ResponseWriter。
//
// 这一点对后续的 SSE 流式响应很重要：流式输出需要不断调用 Flush，
// 但 Flush 方法不在 http.ResponseWriter 接口上（在 http.Flusher 上）。
// 通过 Unwrap，http.ResponseController 可以正确找到底层的 Flush 能力。
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// accessLog 是访问日志中间件：记录每个请求的方法、路径、状态码和耗时。
//
// 返回类型 func(http.Handler) http.Handler 是 Go 中间件的典型写法：
// 输入一个 handler，输出一个“先做点什么再调用原 handler”的新 handler。
func accessLog(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		// http.HandlerFunc 是一个适配器，把普通函数转换成实现了 http.Handler 的类型。
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}

			// 调用后面的 handler（这里是 mux），真正处理请求。
			next.ServeHTTP(rec, r)

			// 如果 handler 什么都没写就返回了，net/http 会隐式返回 200；
			// 这里同步补上，避免日志里出现 status=0。
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}

			// slog 是“消息 + key/value 对”的写法，value 可以是任意类型。
			// duration_ms 用毫秒，方便直接排查慢请求。
			logger.Info("请求完成",
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"remote_addr", r.RemoteAddr,
			)
		})
	}
}
