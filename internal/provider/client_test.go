package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewClientRejectsInvalidBaseURL(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
	}{
		{name: "空字符串", baseURL: ""},
		{name: "缺少协议", baseURL: "api.deepseek.com"},
		{name: "不支持的协议", baseURL: "ftp://api.deepseek.com"},
		{name: "缺少主机名", baseURL: "https://"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewClient(Config{BaseURL: tc.baseURL, APIKey: "test-key"}); err == nil {
				t.Fatalf("NewClient(%q) 期望返回错误，实际成功", tc.baseURL)
			}
		})
	}
}

func TestChatCompletionsForwardsRequestToOpenAICompatibleEndpoint(t *testing.T) {
	var got struct {
		method        string
		path          string
		authorization string
		contentType   string
		body          string
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("读取上游收到的请求体失败: %v", err)
		}
		got.method = r.Method
		got.path = r.URL.Path
		got.authorization = r.Header.Get("Authorization")
		got.contentType = r.Header.Get("Content-Type")
		got.body = string(body)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	// BaseURL 末尾带 / 和带 /v1 两种写法都要能正确拼接 "/chat/completions"。
	client, err := NewClient(Config{
		BaseURL: upstream.URL + "/v1/",
		APIKey:  "upstream-secret",
	})
	if err != nil {
		t.Fatalf("NewClient() 返回错误: %v", err)
	}

	requestBody := `{"model":"deepseek-flash","messages":[{"role":"user","content":"hi"}]}`
	resp, err := client.ChatCompletions(context.Background(), []byte(requestBody))
	if err != nil {
		t.Fatalf("ChatCompletions() 返回错误: %v", err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取上游响应失败: %v", err)
	}

	if got.method != http.MethodPost {
		t.Errorf("上游收到的方法 = %q，期望 POST", got.method)
	}
	if got.path != "/v1/chat/completions" {
		t.Errorf("上游收到的路径 = %q，期望 /v1/chat/completions", got.path)
	}
	if got.authorization != "Bearer upstream-secret" {
		t.Errorf("上游收到的 Authorization = %q，期望 Bearer upstream-secret", got.authorization)
	}
	if got.contentType != "application/json" {
		t.Errorf("上游收到的 Content-Type = %q，期望 application/json", got.contentType)
	}
	if got.body != requestBody {
		t.Errorf("上游收到的请求体 = %q，期望 %q", got.body, requestBody)
	}
	if resp.StatusCode != http.StatusOK || string(responseBody) != `{"ok":true}` {
		t.Errorf("返回值 = %d %s，期望 200 {\"ok\":true}", resp.StatusCode, responseBody)
	}
}

func TestChatCompletionsNotConfigured(t *testing.T) {
	client, err := NewClient(Config{BaseURL: "https://api.deepseek.com", APIKey: ""})
	if err != nil {
		t.Fatalf("NewClient() 返回错误: %v", err)
	}

	resp, err := client.ChatCompletions(context.Background(), []byte(`{}`))
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("错误 = %v，期望 ErrNotConfigured", err)
	}
	if resp != nil {
		t.Fatalf("未配置 Key 时不应返回响应，实际: %v", resp)
	}

	// nil 客户端同样应返回 ErrNotConfigured，而不是 panic。
	var nilClient *Client
	if _, err := nilClient.ChatCompletions(context.Background(), []byte(`{}`)); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil 客户端错误 = %v，期望 ErrNotConfigured", err)
	}
}

func TestChatCompletionsDoesNotFollowRedirects(t *testing.T) {
	// 如果上游返回重定向，网关不能跟随，否则会把带上游 Key 的请求发到另一台主机。
	var redirectedRequests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer upstream.Close()

	client, err := NewClient(Config{BaseURL: upstream.URL, APIKey: "upstream-secret"})
	if err != nil {
		t.Fatalf("NewClient() 返回错误: %v", err)
	}

	resp, err := client.ChatCompletions(context.Background(), []byte(`{}`))
	if err != nil {
		t.Fatalf("ChatCompletions() 返回错误: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("状态码 = %d，期望保留上游的 302 响应", resp.StatusCode)
	}
	if got := redirectedRequests.Load(); got != 0 {
		t.Fatalf("重定向目标被访问了 %d 次，期望 0 次", got)
	}
}

// roundTripFunc 让测试可以用函数实现 http.RoundTripper，而不必启动真实上游服务器。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestChatCompletionsCanceledContext(t *testing.T) {
	requestArrived := make(chan struct{})
	// 用一个阻塞到 context 取消的 RoundTripper，验证 ChatCompletions
	// 确实把调用方的 context 传递给了底层 HTTP 请求。
	client := &Client{
		baseURL: "http://upstream.invalid",
		apiKey:  "upstream-secret",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				close(requestArrived)
				<-r.Context().Done()
				return nil, r.Context().Err()
			}),
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		resp, err := client.ChatCompletions(ctx, []byte(`{}`))
		if resp != nil {
			_ = resp.Body.Close()
		}
		errCh <- err
	}()

	select {
	case <-requestArrived:
	case <-time.After(3 * time.Second):
		t.Fatal("请求未在预期时间内到达 RoundTripper")
	}

	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消后错误 = %v，期望包含 context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消 context 后请求没有在预期时间内返回")
	}
}
