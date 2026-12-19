package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"time"

	"github.com/SymphofFate/spark-switch/internal/store"
)

// requestLogWriteTimeout 是请求结束后同步写 MySQL 的最长等待时间。
// 数据库变慢时不能无限占用请求 goroutine；超时后只记录错误，不影响已经返回给客户端的响应。
const requestLogWriteTimeout = 2 * time.Second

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

// accessLog 是访问日志中间件，负责四件事：
//  1. 为每个请求生成随机的 request_id，写入响应头 X-Request-ID；
//  2. 把带 request_id 的 logger 和可写的 requestState 放入请求 context；
//  3. handler 返回后输出一条结构化“请求完成”日志，包含状态码、耗时、模型与 token 用量；
//  4. 如果配置了 requestLogs 且这是带有 model 的聊天请求，则把请求日志写入数据库。
//
// 返回类型 func(http.Handler) http.Handler 是 Go 中间件的典型写法：
// 输入一个 handler，输出一个“先做点什么再调用原 handler”的新 handler。
func accessLog(logger *slog.Logger, requestLogs store.RequestLogWriter) func(http.Handler) http.Handler {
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
				RequestID: requestID,
				Logger:    reqLogger,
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
			// duration 在写数据库之前取，确保记录的是 HTTP 处理耗时，不包含落库时间。
			durationMS := time.Since(start).Milliseconds()

			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"duration_ms", durationMS,
				"remote_addr", r.RemoteAddr,
			}
			// 鉴权通过后中间件会写入 UserID；未鉴权请求（如 /healthz）不输出该字段。
			// 只记录用户主键，不记录 Token、用户名或密码。
			if state.UserID != 0 {
				attrs = append(attrs, "user_id", state.UserID)
			}

			// 只有聊天 handler 会写入 ModelCode；非聊天接口（如 /healthz）不输出模型和用量字段。
			if state.ModelCode != "" {
				attrs = append(attrs, "model_code", state.ModelCode, "usage_found", state.UsageFound)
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

			// 持久化只针对聊天请求，并且在响应写出之后执行：
			// 数据库写入失败或变慢不会修改已经返回给客户端的模型响应，只会额外记录一条错误日志。
			if requestLogs != nil && state.ModelCode != "" {
				// 没有用户上下文时（理论上不会发生，因为聊天接口需要登录）保持 nil，
				// 与 request_logs.user_id 的可空定义一致。
				var userID *uint64
				if state.UserID != 0 {
					id := state.UserID
					userID = &id
				}
				entry := store.RequestLog{
					RequestID:        state.RequestID,
					UserID:           userID,
					ModelCode:        state.ModelCode,
					StatusCode:       status,
					DurationMS:       durationMS,
					UsageFound:       state.UsageFound,
					PromptTokens:     state.Usage.PromptTokens,
					CompletionTokens: state.Usage.CompletionTokens,
					TotalTokens:      state.Usage.TotalTokens,
					CachedTokens:     state.Usage.CachedTokens,
					ReasoningTokens:  state.Usage.ReasoningTokens,
					CreatedAt:        start.UTC(),
				}

				// 请求 context 在客户端断开后会被取消；落库使用独立的 context 和短超时，
				// 避免“客户端已经断开，但这次请求的用量仍需要记录”时写入被取消。
				writeCtx, cancel := context.WithTimeout(context.Background(), requestLogWriteTimeout)
				err := requestLogs.InsertRequestLog(writeCtx, entry)
				cancel()
				if err != nil {
					reqLogger.Error("写入请求日志失败", "error", err)
				}
			}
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
