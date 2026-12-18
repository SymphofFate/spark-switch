package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
// 这一点对 SSE 流式响应很重要：流式输出需要不断调用 Flush，
// 但 Flush 方法不在 http.ResponseWriter 接口上（在 http.Flusher 上）。
// 通过 Unwrap，http.ResponseController 可以正确找到底层的 Flush 能力。
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// accessLog 是访问日志中间件，负责三件事：
//  1. 为每个请求生成随机的 request_id，写入响应头 X-Request-ID；
//  2. 把带 request_id 的 logger 和可写的 requestState 放入请求 context；
//  3. handler 返回后输出一条结构化“请求完成”日志，包含状态码、耗时、模型与 token 用量。
//
// 返回类型 func(http.Handler) http.Handler 是 Go 中间件的典型写法：
// 输入一个 handler，输出一个“先做点什么再调用原 handler”的新 handler。
func accessLog(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		// http.HandlerFunc 是一个适配器，把普通函数转换成实现了 http.Handler 的类型。
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			requestID, err := newRequestID()
			if err != nil {
				// crypto/rand 几乎不会失败，但失败时不能生成一个可预测的 ID。
				logger.Error("生成请求 ID 失败", "error", err)
				writeJSONError(w, http.StatusInternalServerError, "failed to generate request id")
				return
			}

			// logger.With 返回一个带固定字段的子 logger；后续同一请求内的日志都带 request_id，
			// 这样可以把 handler 的错误日志和最终的访问日志关联起来。
			reqLogger := logger.With("request_id", requestID)
			state := &requestState{
				Logger: reqLogger,
			}
			r = r.WithContext(context.WithValue(r.Context(), requestStateKey{}, state))

			// 把网关生成的 request_id 返回给调用方，便于报障时定位日志。
			// 聊天代理复制上游响应头时会跳过上游的同名头，保留网关这里的值。
			w.Header().Set("X-Request-ID", requestID)

			rec := &statusRecorder{ResponseWriter: w}

			// 调用后面的 handler（这里是 mux），真正处理请求。
			next.ServeHTTP(rec, r)

			// 如果 handler 什么都没写就返回了，net/http 会隐式返回 200；
			// 这里同步补上，避免日志里出现 status=0。
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}

			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"remote_addr", r.RemoteAddr,
			}

			// 只有聊天 handler 会写入 Model；非聊天接口（如 /healthz）不输出模型和用量字段。
			if state.Model != "" {
				attrs = append(attrs, "model", state.Model, "usage_found", state.UsageFound)
				if state.UsageFound {
					attrs = append(attrs,
						"prompt_tokens", state.Usage.PromptTokens,
						"completion_tokens", state.Usage.CompletionTokens,
						"total_tokens", state.Usage.TotalTokens,
						"cached_tokens", state.Usage.CachedTokens,
						"reasoning_tokens", state.Usage.ReasoningTokens,
					)
				}
			}

			// 注意：这里不记录请求体、响应体和任何 Authorization，避免把提示词或 Key 写入日志。
			reqLogger.Info("请求完成", attrs...)
		})
	}
}

// newRequestID 生成 16 字节随机数的十六进制字符串（32 个字符）。
func newRequestID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
