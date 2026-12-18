package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
)

// maxChatRequestBodyBytes 限制单次聊天请求体的大小（10 MiB）。
//
// 当前把请求体完整读入内存，既方便校验 JSON，也为以后实现重试留出空间；
// 代价是占用内存，因此必须有上限。如果以后要支持较大的多模态请求，
// 再评估调高上限或改为流式转发。
const maxChatRequestBodyBytes = 10 << 20

// hopByHopHeaders 是代理时不能转发的“逐跳”响应头。
// 它们只对某一跳 TCP 连接有意义，转发出去会破坏连接语义。
var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Proxy-Connection":    {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

// handleChatCompletions 返回处理聊天请求的 handler。
//
// 当前行为：
//   - 接收 JSON 请求体，读取其中的 model 字段，并交给 Router 选择对应的上游实现；
//   - 请求体原样转发给上游的 /chat/completions，模型名、messages、stream、thinking
//     等字段都透传，由上游校验；
//   - 上游的流式响应（text/event-stream）逐块读取并 Flush 给调用方；
//   - 调用方的 context 会传递给上游，客户端断开时上游请求随之取消。
//
// handler 只依赖 Router 抽象的“按模型查找上游”，不关心上游具体是 DeepSeek 还是其他服务。
func handleChatCompletions(modelRouter *router.Router, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 1. 读取请求体并限制大小。
		// MaxBytesReader 在读取超过上限时返回 *http.MaxBytesError，需要单独映射成 413。
		r.Body = http.MaxBytesReader(w, r.Body, maxChatRequestBodyBytes)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
				return
			}
			writeJSONError(w, http.StatusBadRequest, "failed to read request body")
			return
		}

		// 2. 解析请求体里的 model 字段。
		//    调用方必须明确传递模型名，网关据此选择上游；不支持的模型直接返回 400，
		//    不会向任何上游发出请求。当前不做模型别名/上游模型名改写。
		var requestMeta struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(body, &requestMeta); err != nil {
			writeJSONError(w, http.StatusBadRequest, "request body must be a JSON object")
			return
		}
		if strings.TrimSpace(requestMeta.Model) == "" {
			writeJSONError(w, http.StatusBadRequest, "model is required")
			return
		}

		upstream, err := modelRouter.Resolve(requestMeta.Model)
		if err != nil {
			if errors.Is(err, router.ErrModelNotFound) {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported model: %s", requestMeta.Model))
				return
			}
			// Resolve 目前只会返回 ErrModelNotFound，这里针对其他潜在错误做防御性处理。
			logger.Error("解析模型路由失败", "error", err, "model", requestMeta.Model)
			writeJSONError(w, http.StatusInternalServerError, "failed to resolve model")
			return
		}

		// 3. 调用上游。r.Context() 表示调用方的请求生命周期：
		//    客户端断开连接时它会被取消，上游实现会把这个 context 传给上游请求。
		resp, err := upstream.ChatCompletions(r.Context(), body)
		if err != nil {
			// 客户端已经取消/断开，响应无人接收，直接返回即可。
			if r.Context().Err() != nil {
				logger.Debug("客户端取消了聊天请求", "path", r.URL.Path)
				return
			}
			if errors.Is(err, provider.ErrNotConfigured) {
				writeJSONError(w, http.StatusServiceUnavailable, "upstream is not configured")
				return
			}

			// 只记录错误原因，不记录请求体（可能包含用户提示词）或 API Key。
			logger.Error("请求上游失败", "error", err, "path", r.URL.Path)
			if isTimeoutError(err) {
				writeJSONError(w, http.StatusGatewayTimeout, "upstream request timed out")
				return
			}
			writeJSONError(w, http.StatusBadGateway, "upstream request failed")
			return
		}
		defer resp.Body.Close()

		// 4. 上游返回 401/403 说明网关配置的上游 Key 无效/无权限。
		//    不能把 401 原样返回给调用方，否则对方会误以为自己的 API Key 被拒绝。
		//    具体细节只写进日志，不把上游响应体透传给调用方。
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			logger.Error("上游鉴权失败，请检查 SPARK_UPSTREAM_API_KEY",
				"upstream_status", resp.StatusCode,
				"path", r.URL.Path,
			)
			writeJSONError(w, http.StatusBadGateway, "upstream authentication failed")
			return
		}

		// 5. 透传上游状态码和响应头（过滤逐跳头与 Content-Length）。
		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)

		// 6. 透传响应体。SSE 每读到一块就 Flush；普通 JSON 则按普通方式写出。
		streaming := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
		if err := proxyResponseBody(w, resp.Body, streaming); err != nil {
			// 状态码和部分响应体可能已经写出，此时不能再改状态码，只能记录日志。
			if r.Context().Err() != nil {
				logger.Debug("客户端取消后终止响应转发", "path", r.URL.Path)
				return
			}
			logger.Error("转发上游响应失败",
				"error", err,
				"status", resp.StatusCode,
				"path", r.URL.Path,
			)
		}
	}
}

// proxyResponseBody 把上游响应体复制给调用方。
// streaming 为 true 时，每写一块就调用 Flush，让 SSE 数据立即到达客户端。
func proxyResponseBody(w http.ResponseWriter, body io.Reader, streaming bool) error {
	buf := make([]byte, 32*1024)

	// ResponseController 是 Go 1.20+ 访问 ResponseWriter 可选能力的统一入口。
	// 即使 ResponseWriter 被中间件包装（例如 accessLog 的 statusRecorder），
	// 只要包装实现了 Unwrap()，ResponseController 也能找到底层的 Flush 能力。
	var controller *http.ResponseController
	if streaming {
		controller = http.NewResponseController(w)
	}

	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return fmt.Errorf("写出响应: %w", err)
			}
			if streaming {
				if err := controller.Flush(); err != nil {
					return fmt.Errorf("刷新响应: %w", err)
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return fmt.Errorf("读取上游响应: %w", readErr)
		}
	}
}

// copyResponseHeaders 把上游响应头复制到网关响应，过滤逐跳头和 Content-Length。
// Content-Length 交给 net/http 根据实际写出的内容重新决定（可能是 chunked）。
func copyResponseHeaders(dst, src http.Header) {
	// Connection 头里可能列出其他逐跳头（如 "Connection: keep-alive, X-Custom"），
	// 这些被点名的头同样不能转发。
	connectionHeaders := make(map[string]struct{})
	for _, value := range src.Values("Connection") {
		for _, field := range strings.Split(value, ",") {
			name := http.CanonicalHeaderKey(strings.TrimSpace(field))
			if name != "" {
				connectionHeaders[name] = struct{}{}
			}
		}
	}

	for key, values := range src {
		canonical := http.CanonicalHeaderKey(key)
		if _, ok := hopByHopHeaders[canonical]; ok {
			continue
		}
		if _, ok := connectionHeaders[canonical]; ok {
			continue
		}
		if canonical == "Content-Length" {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

// isTimeoutError 判断错误是否由超时导致（用于区分 504 与 502）。
func isTimeoutError(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}
