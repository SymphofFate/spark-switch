package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/store"
)

const (
	modelTestPrompt               = "返回OK"
	modelTestTimeout              = 60 * time.Second
	maxModelTestResponseBodyBytes = 1 << 20
)

type testModelRequest struct {
	UpstreamID uint64 `json:"upstream_id"`
	Model      string `json:"model"`
}

// testModelResponse 描述一次模型可用性测试的结果。
// 只要请求本身合法，即使上游不可用也返回 200，由 ok/error 表示测试结论。
type testModelResponse struct {
	OK         bool   `json:"ok"`
	UpstreamID uint64 `json:"upstream_id"`
	Model      string `json:"model"`
	Reply      string `json:"reply"`
	Error      string `json:"error,omitempty"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
}

// testModel 测试指定上游能否用给定模型名返回 OK。
//
// 请求显式传入 upstream_id 和 model，不要求 ai_models 中存在对应模型记录，
// 因此既可以对已配置模型（传它的 upstream_id 与 upstream_model）测试，也可以在保存前测试新模型。
func (h *adminHandler) testModel(w http.ResponseWriter, r *http.Request) {
	var req testModelRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}
	if req.UpstreamID == 0 {
		writeJSONError(w, http.StatusBadRequest, "upstream_id is required")
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		writeJSONError(w, http.StatusBadRequest, "model is required")
		return
	}

	upstream, err := h.store.GetUpstream(r.Context(), req.UpstreamID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "upstream not found")
			return
		}
		h.writeStoreError(w, r, "查询上游失败", err)
		return
	}

	start := time.Now()
	result := testModelResponse{UpstreamID: upstream.ID, Model: model}
	respond := func() {
		result.LatencyMS = time.Since(start).Milliseconds()
		writeJSON(w, http.StatusOK, result)
	}

	if upstream.Protocol != "openai" {
		result.Error = fmt.Sprintf("unsupported protocol %q", upstream.Protocol)
		respond()
		return
	}

	client, err := provider.NewClient(provider.Config{
		BaseURL: upstream.BaseURL,
		APIKey:  upstream.APIKey,
	})
	if err != nil {
		result.Error = "invalid upstream config: " + err.Error()
		respond()
		return
	}
	defer client.CloseIdleConnections()

	requestBody, err := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "user", "content": modelTestPrompt},
		},
		"stream": false,
	})
	if err != nil {
		result.Error = "failed to build test request"
		respond()
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), modelTestTimeout)
	defer cancel()
	resp, err := client.ChatCompletions(ctx, requestBody)
	if err != nil {
		if r.Context().Err() != nil {
			h.requestLogger(r).Debug("客户端取消了模型测试请求", "path", r.URL.Path)
			return
		}
		switch {
		case errors.Is(err, provider.ErrNotConfigured):
			result.Error = "upstream is not configured"
		case isTimeoutError(err):
			result.Error = "upstream request timed out"
		default:
			result.Error = "upstream request failed"
		}
		h.requestLogger(r).Error("测试上游模型请求失败",
			"error", err,
			"upstream_id", upstream.ID,
			"model", model,
		)
		respond()
		return
	}
	defer resp.Body.Close()

	result.StatusCode = resp.StatusCode
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		result.Error = "upstream authentication failed"
		respond()
		return
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		result.Error = fmt.Sprintf("upstream returned status %d", resp.StatusCode)
		respond()
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelTestResponseBodyBytes+1))
	if err != nil {
		result.Error = "failed to read upstream response"
		respond()
		return
	}
	if len(body) > maxModelTestResponseBodyBytes {
		result.Error = "upstream response too large"
		respond()
		return
	}

	reply, err := parseAssistantReply(body)
	if err != nil {
		result.Error = err.Error()
		respond()
		return
	}
	result.Reply = reply
	result.OK = isOKReply(reply)
	if !result.OK {
		result.Error = "upstream reply did not match OK"
	}
	respond()
}

// parseAssistantReply 从 Chat Completions 的非流式响应中提取第一条回复的文本。
func parseAssistantReply(body []byte) (string, error) {
	var payload struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", errors.New("invalid upstream response JSON")
	}
	if len(payload.Choices) == 0 {
		return "", errors.New("upstream response has no choices")
	}
	content := strings.TrimSpace(payload.Choices[0].Message.Content)
	if content == "" {
		return "", errors.New("upstream response has no assistant content")
	}
	return content, nil
}

// isOKReply 判断模型回复是否符合测试要求的 OK。
// 允许首尾空白、常见引号和结尾标点（. ! ！。），并忽略大小写；
// 例如 "OK"、" ok "、"OK!" 视为通过，"Not OK" 不通过。
func isOKReply(reply string) bool {
	normalized := strings.TrimSpace(reply)
	normalized = strings.Trim(normalized, "\"'“”‘’`")
	normalized = strings.TrimRight(normalized, ".!！。")
	normalized = strings.TrimSpace(normalized)
	normalized = strings.Trim(normalized, "\"'“”‘’`")
	return strings.EqualFold(strings.TrimSpace(normalized), "OK")
}
