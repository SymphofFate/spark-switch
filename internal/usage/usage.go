// Package usage 负责从上游响应中提取 token 用量。
//
// 当前支持 OpenAI Chat Completions 兼容格式：
//   - 非流式响应：顶层 JSON 中的 usage 字段；
//   - 流式响应：SSE 的 data 块中最后一个包含 usage 的 JSON 对象。
//
// 这里只解析用量，不计算费用，也不负责持久化；后续计费模块可以基于 Usage 计算费用，
// 后续存储模块可以把 Usage 写入请求日志表。
package usage

import (
	"bytes"
	"encoding/json"
)

// Usage 是通用的 token 用量，不包含价格信息。
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	// CachedTokens 是提示词中命中缓存的 token 数。
	CachedTokens int
	// ReasoningTokens 是推理模型在 completion 中产生的思考 token 数。
	ReasoningTokens int
}

// apiUsage 是上游 usage 对象的反序列化中间结构。
//
// OpenAI 风格使用 prompt_tokens_details.cached_tokens 与
// completion_tokens_details.reasoning_tokens；DeepSeek 还会直接返回
// prompt_cache_hit_tokens。这里同时解析两种字段，互相兜底。
type apiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`

	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`

	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`

	CompletionTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u apiUsage) normalize() Usage {
	cached := u.PromptTokensDetails.CachedTokens
	if cached == 0 {
		cached = u.PromptCacheHitTokens
	}
	return Usage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
		CachedTokens:     cached,
		ReasoningTokens:  u.CompletionTokensDetails.ReasoningTokens,
	}
}

// FromJSON 从非流式响应体中提取 usage。
// 响应不是合法 JSON 或不包含 usage 时，返回 (Usage{}, false)。
func FromJSON(body []byte) (Usage, bool) {
	var payload struct {
		Usage *apiUsage `json:"usage"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Usage == nil {
		return Usage{}, false
	}
	return payload.Usage.normalize(), true
}

// SSECollector 是一个实现 io.Writer 的收集器。
// 可以配合 io.TeeReader 在转发 SSE 流的同时解析 data 块里的 usage，
// 不需要额外保存整份响应体。
//
// 它按行解析 SSE；OpenAI/DeepSeek 的每个 data 块都是一行 JSON。
// 如果上游没有返回 usage（例如客户端未请求 include_usage），Usage 返回 false。
type SSECollector struct {
	buffer []byte
	usage  Usage
	found  bool
}

// NewSSECollector 创建 SSE 用量收集器。
func NewSSECollector() *SSECollector {
	return &SSECollector{}
}

// Write 实现 io.Writer：只缓存不完整的行，凑齐一行就立即解析。
func (c *SSECollector) Write(p []byte) (int, error) {
	c.buffer = append(c.buffer, p...)
	for {
		idx := bytes.IndexByte(c.buffer, '\n')
		if idx < 0 {
			break
		}
		line := c.buffer[:idx]
		c.buffer = c.buffer[idx+1:]
		c.handleLine(line)
	}
	return len(p), nil
}

// Usage 返回目前提取到的用量。
// 调用时会先处理缓冲区中尚未换行的最后一行；正常情况下 SSE 事件以换行结尾。
func (c *SSECollector) Usage() (Usage, bool) {
	if len(c.buffer) > 0 {
		c.handleLine(c.buffer)
		c.buffer = nil
	}
	return c.usage, c.found
}

func (c *SSECollector) handleLine(line []byte) {
	// SSE 使用 \n 换行，同时兼容 CRLF。
	line = bytes.TrimSuffix(line, []byte("\r"))
	payload, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return
	}
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}

	var chunk struct {
		Usage *apiUsage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &chunk); err != nil || chunk.Usage == nil {
		return
	}
	c.usage = chunk.Usage.normalize()
	c.found = true
}
