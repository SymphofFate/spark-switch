// Package provider 封装对上游模型服务的访问。
//
// 当前接入 DeepSeek。DeepSeek 提供与 OpenAI Chat Completions 兼容的接口
// （官方文档：https://api-docs.deepseek.com/zh-cn/），因此这里按 OpenAI 兼容协议实现：
// 向 {BaseURL}/chat/completions 发送 POST 请求。后续接入其他 OpenAI 兼容服务时，
// 只需要替换 BaseURL 和 API Key，协议代码可以复用。
package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrNotConfigured 表示未配置上游 API Key，无法向上游发起请求。
// 上层可以用 errors.Is 判断后返回 503，让调用方明确知道是网关配置问题。
var ErrNotConfigured = errors.New("upstream API key is not configured")

// Config 是创建上游客户端所需的配置。
type Config struct {
	// BaseURL 是上游 OpenAI 兼容接口的地址，例如：
	//   https://api.deepseek.com
	//   https://api.deepseek.com/v1
	// 两种写法都可以，客户端会统一拼接 /chat/completions。
	BaseURL string
	// APIKey 是访问上游的 API Key（当前即 DeepSeek API Key），不是调用方的 API Key。
	APIKey string
}

// Client 是 OpenAI Chat Completions 兼容协议的上游客户端。
//
// 构造完成后字段只读；内部的 *http.Client 可被多个 goroutine 并发复用，
// 因此不要在每次请求时重新创建 Client（否则会丢失连接复用并可能泄漏连接）。
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// NormalizeBaseURL 校验并规范化上游 BaseURL：去掉首尾空白和末尾的 /。
// 规则：不能为空，必须是 http 或 https，并且必须包含主机名。
// 管理接口在写数据库前也会调用它，保证存入数据库的 BaseURL 合法且格式一致。
func NormalizeBaseURL(raw string) (string, error) {
	baseURL := strings.TrimSpace(raw)
	if baseURL == "" {
		return "", errors.New("上游 BaseURL 不能为空")
	}

	u, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("解析上游 BaseURL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("上游 BaseURL 必须使用 http 或 https，当前为 %q", baseURL)
	}
	if u.Host == "" {
		return "", fmt.Errorf("上游 BaseURL 缺少主机名: %q", baseURL)
	}

	return strings.TrimRight(baseURL, "/"), nil
}

// NewClient 创建上游客户端并校验 BaseURL。
// APIKey 允许为空：此时客户端仍可创建，但 ChatCompletions 会返回 ErrNotConfigured，
// 便于服务在没有配置上游时依然能启动健康检查，同时对代理请求明确返回 503。
func NewClient(cfg Config) (*Client, error) {
	baseURL, err := NormalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	return &Client{
		baseURL:    baseURL,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		httpClient: newHTTPClient(),
	}, nil
}

// CloseIdleConnections 关闭该客户端当前的空闲 HTTP 连接。
// 用于一次性临时客户端（例如模型可用性测试），避免每次测试都留下连接池。
func (c *Client) CloseIdleConnections() {
	if c != nil && c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
}

// newHTTPClient 创建复用的 HTTP 客户端。
//
// 超时策略是这个项目很重要的一部分：
//   - 不设置 http.Client.Timeout：它限制的是整个请求的时长，会把还在持续输出的 SSE 流掐断；
//   - 设置 Transport 级别的 Dial/TLS/ResponseHeaderTimeout，防止上游无响应时永久挂起；
//   - 请求的总生命周期由调用方传入的 context 控制（例如客户端断开时取消）。
func newHTTPClient() *http.Client {
	// 从默认 Transport 克隆，保留 HTTP/2、代理环境变量、连接池等默认行为，再覆盖需要的字段。
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	transport.TLSHandshakeTimeout = 10 * time.Second
	// 非流式响应要等模型全部生成完才返回响应头，推理模型可能很慢，
	// 所以这里给一个较宽松的 5 分钟；SSE 响应头通常很快就能返回。
	transport.ResponseHeaderTimeout = 5 * time.Minute
	transport.IdleConnTimeout = 90 * time.Second
	// 不做自动 gzip 解压：网关需要原样转发上游响应字节，
	// 避免 Content-Encoding / Content-Length 与响应体不一致。
	transport.DisableCompression = true

	return &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// 不跟随上游重定向，避免把带有上游 API Key 的请求发送到另一个主机。
			// 返回 ErrUseLastResponse 表示直接返回 3xx 响应，不报错。
			return http.ErrUseLastResponse
		},
	}
}

// ChatCompletions 调用上游的 /chat/completions 接口。
//
// body 必须是完整的 JSON 请求体（包含 model、messages、stream 等字段），
// 这里不解析模型参数，只负责构造并发送 HTTP 请求。
// 调用方负责关闭返回的 resp.Body。
func (c *Client) ChatCompletions(ctx context.Context, body []byte) (*http.Response, error) {
	if c == nil || c.apiKey == "" {
		return nil, ErrNotConfigured
	}

	endpoint := c.baseURL + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("创建上游请求: %w", err)
	}

	// 使用上游自己的 Key，绝不转发调用方的 Authorization。
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求上游: %w", err)
	}
	return resp, nil
}
