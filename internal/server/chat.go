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
	"github.com/SymphofFate/spark-switch/internal/usage"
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
//   - 接收 JSON 请求体，读取其中的 model 字段（客户端模型代号），交给 Router 选择上游；
//   - 如果配置了映射，把请求体中的 model 改写为上游实际模型名，其他字段原样透传；
//   - 请求体转发给上游的 /chat/completions，messages、stream、thinking 等由上游校验；
//   - 上游的流式响应（text/event-stream）逐块读取并 Flush 给调用方；
//   - 调用方的 context 会传递给上游，客户端断开时上游请求随之取消。
//
// handler 只依赖 Router 抽象的“按模型查找上游”，不关心上游具体是 DeepSeek 还是其他服务。
func handleChatCompletions(modelRouter *router.Router, baseLogger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 取出 accessLog 创建的请求状态；如果绕过中间件直接调用 handler，state 可能为 nil。
		// 使用带 request_id 的 logger，让 handler 的错误日志和最终访问日志可以关联。
		state := requestStateFromContext(r.Context())
		logger := baseLogger
		if state != nil && state.Logger != nil {
			logger = state.Logger
		}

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
		if state != nil {
			state.ModelCode = requestMeta.Model
		}

		target, err := modelRouter.Resolve(requestMeta.Model)
		if err != nil {
			if errors.Is(err, router.ErrModelNotFound) {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported model: %s", requestMeta.Model))
				return
			}
			// Resolve 目前只会返回 ErrModelNotFound，这里针对其他潜在错误做防御性处理。
			logger.Error("解析模型路由失败", "error", err, "model_code", requestMeta.Model)
			writeJSONError(w, http.StatusInternalServerError, "failed to resolve model")
			return
		}

		// 3. 如有映射，把请求体中的 model 从客户端代号改写为上游实际模型名。
		// 没有映射（两个名字相同）时直接使用原始 body，避免不必要的重新序列化。
		upstreamBody := body
		if target.UpstreamModel != requestMeta.Model {
			upstreamBody, err = rewriteRequestBodyModel(body, target.UpstreamModel)
			if err != nil {
				logger.Error("改写上游模型名失败", "error", err, "model_code", requestMeta.Model)
				writeJSONError(w, http.StatusInternalServerError, "failed to prepare upstream request")
				return
			}
		}

		// 4. 调用上游。r.Context() 表示调用方的请求生命周期：
		//    客户端断开连接时它会被取消，上游实现会把这个 context 传给上游请求。
		resp, err := target.Provider.ChatCompletions(r.Context(), upstreamBody)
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

		// 5. 上游返回 401/403 说明网关配置的上游 Key 无效/无权限。
		//    不能把 401 原样返回给调用方，否则对方会误以为自己的 API Key 被拒绝。
		//    具体细节只写进日志，不把上游响应体透传给调用方。
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			logger.Error("上游鉴权失败，请检查数据库 upstreams.api_key",
				"upstream_status", resp.StatusCode,
				"path", r.URL.Path,
			)
			writeJSONError(w, http.StatusBadGateway, "upstream authentication failed")
			return
		}

		// 6. 根据 Content-Type 选择流式或非流式转发，并提取上游返回的 token 用量。
		//    用量只写入请求日志（后续可以扩展为落库/计费），不修改返回给调用方的响应体。
		streaming := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
		if streaming {
			copyResponseHeaders(w.Header(), resp.Header)
			w.WriteHeader(resp.StatusCode)

			// 边转发边解析 SSE 中的 usage，不缓存整个流式响应。
			collector := usage.NewSSECollector()
			err := proxySSEBody(w, io.TeeReader(resp.Body, collector))
			if u, ok := collector.Usage(); ok && state != nil {
				state.Usage = u
				state.UsageFound = true
			}
			if err != nil {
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
			return
		}

		// 非流式响应：先完整读取，才能解析 JSON 中的 usage。
		// 在尚未向客户端写出响应头之前读取失败，仍可以返回 502。
		responseBody, err := io.ReadAll(resp.Body)
		if err != nil {
			if r.Context().Err() != nil {
				logger.Debug("客户端取消后终止读取上游响应", "path", r.URL.Path)
				return
			}
			logger.Error("读取上游响应失败", "error", err, "path", r.URL.Path)
			writeJSONError(w, http.StatusBadGateway, "failed to read upstream response")
			return
		}
		if u, ok := usage.FromJSON(responseBody); ok && state != nil {
			state.Usage = u
			state.UsageFound = true
		}

		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		if _, err := w.Write(responseBody); err != nil {
			if r.Context().Err() != nil {
				logger.Debug("客户端取消后写出响应失败", "path", r.URL.Path)
				return
			}
			logger.Error("写出上游响应失败", "error", err, "path", r.URL.Path)
		}
	}
}

// rewriteRequestBodyModel 把请求体中的 model 字段替换为实际发往上游的模型名。
//
// 只修改 model，messages、stream、thinking、tools 等其他字段（包括未知字段）原样保留。
// 使用 map[string]json.RawMessage 而不是泛型 map，避免数字精度或嵌套结构被改变。
func rewriteRequestBodyModel(body []byte, upstreamModel string) ([]byte, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("解析请求体: %w", err)
	}
	if payload == nil {
		return nil, errors.New("请求体必须是 JSON 对象")
	}

	encodedModel, err := json.Marshal(upstreamModel)
	if err != nil {
		return nil, fmt.Errorf("编码上游模型名: %w", err)
	}
	payload["model"] = encodedModel

	rewritten, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("重新编码请求体: %w", err)
	}
	return rewritten, nil
}

// proxySSEBody 把上游 SSE 响应体复制给调用方，每写一块就调用 Flush，
// 让 SSE 数据立即到达客户端。
func proxySSEBody(w http.ResponseWriter, body io.Reader) error {
	buf := make([]byte, 32*1024)

	// ResponseController 是 Go 1.20+ 访问 ResponseWriter 可选能力的统一入口。
	// 即使 ResponseWriter 被中间件包装（例如 accessLog 的 statusRecorder），
	// 只要包装实现了 Unwrap()，ResponseController 也能找到底层的 Flush 能力。
	controller := http.NewResponseController(w)

	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return fmt.Errorf("写出响应: %w", err)
			}
			if err := controller.Flush(); err != nil {
				return fmt.Errorf("刷新响应: %w", err)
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

// copyResponseHeaders 把上游响应头复制到网关响应，过滤逐跳头、Content-Length 和上游的 X-Request-ID。
// Content-Length 交给 net/http 根据实际写出的内容重新决定（可能是 chunked）；
// X-Request-ID 使用 accessLog 中间件为网关生成的 ID，避免响应头里出现两个不同来源的 request_id。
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
		if canonical == "Content-Length" || canonical == "X-Request-Id" {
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
