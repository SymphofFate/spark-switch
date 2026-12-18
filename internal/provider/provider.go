package provider

import (
	"context"
	"net/http"
)

// ChatProvider 抽象一个可以处理聊天补全请求的上游 AI 服务。
//
// body 是 OpenAI Chat Completions 兼容格式的完整 JSON 请求体（包含 model 字段），
// 返回值是上游的 HTTP 响应；调用方负责关闭响应的 Body。
//
// 当前由 DeepSeek 的 *Client 实现这个接口。以后接入其他模型时：
//   - 如果是 OpenAI 兼容协议，可以复用 *Client，只配置不同的 BaseURL 与 API Key；
//   - 如果是 Anthropic、Gemini 等非 OpenAI 协议，可以新建一个实现类型，
//     在实现内部完成请求/响应格式转换，只要仍然返回 OpenAI 兼容的响应即可；
//   - 网关的聊天 handler 只依赖 ChatProvider 接口，不需要跟着修改。
type ChatProvider interface {
	ChatCompletions(ctx context.Context, body []byte) (*http.Response, error)
}

// 在编译期确认 *Client 实现了 ChatProvider，接口变更时能尽早发现问题。
var _ ChatProvider = (*Client)(nil)
