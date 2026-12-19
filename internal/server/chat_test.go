package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
)

const (
	testClientAPIKey   = "client-test-key"
	testUpstreamAPIKey = "upstream-secret-key"
)

// newGatewayRouter 把指定的模型名全部路由到同一个真实 HTTP 上游客户端。
func newGatewayRouter(t *testing.T, baseURL, apiKey string, models ...string) *router.Router {
	t.Helper()

	client, err := provider.NewClient(provider.Config{BaseURL: baseURL, APIKey: apiKey})
	if err != nil {
		t.Fatalf("创建测试上游客户端失败: %v", err)
	}

	routes := make(map[string]router.Target, len(models))
	for _, model := range models {
		routes[model] = router.Target{Provider: client, UpstreamModel: model}
	}
	r, err := router.New(routes)
	if err != nil {
		t.Fatalf("创建测试模型路由器失败: %v", err)
	}
	return r
}

func newChatRequest(t *testing.T, body string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testClientAPIKey)
	req.Header.Set("Content-Type", "application/json")
	return req
}

// stubChatProvider 实现 provider.ChatProvider，用来在 handler 测试中观察
// 某个模型最终被路由到了哪个上游，而不需要真的启动上游 HTTP 服务。
type stubChatProvider struct {
	responseBody string
	calls        atomic.Int32

	mu       sync.Mutex
	lastBody []byte
}

func (p *stubChatProvider) ChatCompletions(_ context.Context, body []byte) (*http.Response, error) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastBody = append([]byte(nil), body...)
	p.mu.Unlock()

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(p.responseBody)),
	}, nil
}

func (p *stubChatProvider) lastRequestBody() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return string(p.lastBody)
}

func TestChatCompletionsRoutesByModel(t *testing.T) {
	providerA := &stubChatProvider{responseBody: `{"provider":"a"}`}
	providerB := &stubChatProvider{responseBody: `{"provider":"b"}`}

	modelRouter, err := router.New(map[string]router.Target{
		"model-a": {Provider: providerA, UpstreamModel: "model-a"},
		"model-b": {Provider: providerB, UpstreamModel: "model-b"},
	})
	if err != nil {
		t.Fatalf("创建测试模型路由器失败: %v", err)
	}

	handler := newTestHandler(discardLogger(), auth.New(testClientAPIKey), modelRouter)

	steps := []struct {
		model      string
		wantBody   string
		wantCallsA int32
		wantCallsB int32
		checkB     bool
	}{
		{model: "model-b", wantBody: `{"provider":"b"}`, wantCallsA: 0, wantCallsB: 1, checkB: true},
		{model: "model-a", wantBody: `{"provider":"a"}`, wantCallsA: 1, wantCallsB: 1},
	}

	for _, step := range steps {
		requestBody := `{"model":"` + step.model + `","messages":[]}`
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newChatRequest(t, requestBody))

		if rec.Code != http.StatusOK {
			t.Fatalf("模型 %s 请求状态码 = %d，期望 200，响应体: %s", step.model, rec.Code, rec.Body.String())
		}
		if rec.Body.String() != step.wantBody {
			t.Fatalf("模型 %s 响应体 = %q，期望 %q", step.model, rec.Body.String(), step.wantBody)
		}
		if got := providerA.calls.Load(); got != step.wantCallsA {
			t.Fatalf("模型 %s 后 providerA 调用次数 = %d，期望 %d", step.model, got, step.wantCallsA)
		}
		if got := providerB.calls.Load(); got != step.wantCallsB {
			t.Fatalf("模型 %s 后 providerB 调用次数 = %d，期望 %d", step.model, got, step.wantCallsB)
		}
		if step.checkB && providerB.lastRequestBody() != requestBody {
			t.Fatalf("上游收到的请求体 = %q，期望原样转发 %q", providerB.lastRequestBody(), requestBody)
		}
	}
}

func TestChatCompletionsRejectsUnsupportedModel(t *testing.T) {
	providerA := &stubChatProvider{responseBody: `{}`}

	modelRouter, err := router.New(map[string]router.Target{
		"model-a": {Provider: providerA, UpstreamModel: "model-a"},
	})
	if err != nil {
		t.Fatalf("创建测试模型路由器失败: %v", err)
	}

	handler := newTestHandler(discardLogger(), auth.New(testClientAPIKey), modelRouter)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t, `{"model":"model-x","messages":[]}`))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("状态码 = %d，期望 400，响应体: %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if body["error"] != "unsupported model: model-x" {
		t.Fatalf("error = %q，期望 unsupported model: model-x", body["error"])
	}
	if got := providerA.calls.Load(); got != 0 {
		t.Fatalf("模型不支持时不应调用任何上游，实际调用 %d 次", got)
	}
}

func TestChatCompletionsForwardsRequest(t *testing.T) {
	const responseBody = `{"id":"chatcmpl-1","choices":[]}`

	type capturedRequest struct {
		method                string
		path                  string
		authorization         string
		contentType           string
		body                  string
		forwardedClientHeader string
	}
	captured := make(chan capturedRequest, 1)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured <- capturedRequest{
			method:                r.Method,
			path:                  r.URL.Path,
			authorization:         r.Header.Get("Authorization"),
			contentType:           r.Header.Get("Content-Type"),
			body:                  string(body),
			forwardedClientHeader: r.Header.Get("X-Test-Client-Header"),
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Upstream-Header", "yes")
		// 上游自己的 X-Request-ID 不应覆盖网关为本次请求生成的 ID。
		w.Header().Set("X-Request-ID", "upstream-request-id")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, responseBody)
	}))
	defer upstream.Close()

	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstream.URL, testUpstreamAPIKey, "deepseek-flash"),
	)

	requestBody := `{"model":"deepseek-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(requestBody))
	req.Header.Set("Authorization", "Bearer "+testClientAPIKey)
	req.Header.Set("Content-Type", "application/json")
	// 客户端自定义头不应被原样转发到上游，避免无意泄露内部信息。
	req.Header.Set("X-Test-Client-Header", "must-not-be-forwarded")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != responseBody {
		t.Fatalf("响应体 = %q，期望 %q", rec.Body.String(), responseBody)
	}
	if got := rec.Header().Get("X-Upstream-Header"); got != "yes" {
		t.Fatalf("上游响应头未透传，X-Upstream-Header = %q", got)
	}
	if got := rec.Header().Get("X-Request-ID"); got == "" || got == "upstream-request-id" {
		t.Fatalf("响应应保留网关生成的 X-Request-ID，实际为 %q", got)
	}

	got := <-captured
	if got.method != http.MethodPost {
		t.Errorf("上游收到的方法 = %q，期望 POST", got.method)
	}
	if got.path != "/chat/completions" {
		t.Errorf("上游收到的路径 = %q，期望 /chat/completions", got.path)
	}
	if got.authorization != "Bearer "+testUpstreamAPIKey {
		t.Errorf("上游收到的 Authorization = %q，期望使用上游 Key", got.authorization)
	}
	if got.contentType != "application/json" {
		t.Errorf("上游收到的 Content-Type = %q，期望 application/json", got.contentType)
	}
	if got.body != requestBody {
		t.Errorf("上游收到的请求体 = %q，期望 %q", got.body, requestBody)
	}
	if got.forwardedClientHeader != "" {
		t.Errorf("客户端自定义头不应被转发，实际收到 %q", got.forwardedClientHeader)
	}
}

func TestChatCompletionsRejectsInvalidRequestBodies(t *testing.T) {
	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, "http://127.0.0.1:1", testUpstreamAPIKey, "deepseek-flash"),
	)

	cases := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "空请求体", body: "", wantStatus: http.StatusBadRequest},
		{name: "非法 JSON", body: `{"model":`, wantStatus: http.StatusBadRequest},
		{name: "JSON 数组", body: `[]`, wantStatus: http.StatusBadRequest},
		{name: "缺少 model", body: `{"messages":[]}`, wantStatus: http.StatusBadRequest},
		{name: "model 类型错误", body: `{"model":123}`, wantStatus: http.StatusBadRequest},
		{
			name:       "超过请求体大小限制",
			body:       strings.Repeat("a", maxChatRequestBodyBytes+1),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, newChatRequest(t, tc.body))

			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestChatCompletionsRequiresAPIKey(t *testing.T) {
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstream.URL, testUpstreamAPIKey, "deepseek-flash"),
	)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-flash"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d，期望 401", rec.Code)
	}
	if got := upstreamCalls.Load(); got != 0 {
		t.Fatalf("鉴权失败时不应请求上游，实际上游收到 %d 次调用", got)
	}
}

func TestChatCompletionsUpstreamNotConfigured(t *testing.T) {
	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, "https://api.deepseek.com", "", "deepseek-flash"),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t, `{"model":"deepseek-flash","messages":[]}`))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d，期望 503，响应体: %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if body["error"] != "upstream is not configured" {
		t.Fatalf("error = %q，期望 upstream is not configured", body["error"])
	}
}

func TestChatCompletionsUpstreamUnavailable(t *testing.T) {
	// 先启动再关闭一个本地 server，得到一个确定不可连接的上游地址。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	upstreamURL := upstream.URL
	upstream.Close()

	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstreamURL, testUpstreamAPIKey, "deepseek-flash"),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t, `{"model":"deepseek-flash","messages":[]}`))

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("状态码 = %d，期望 502，响应体: %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if body["error"] != "upstream request failed" {
		t.Fatalf("error = %q，期望 upstream request failed", body["error"])
	}
}

func TestChatCompletionsMapsUpstreamAuthFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid upstream key"}`)
	}))
	defer upstream.Close()

	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstream.URL, testUpstreamAPIKey, "deepseek-flash"),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t, `{"model":"deepseek-flash","messages":[]}`))

	// 上游 Key 无效是网关配置问题，对调用方返回 502，而不是让它误以为自己的 Key 无效。
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("状态码 = %d，期望 502，响应体: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), testUpstreamAPIKey) {
		t.Fatal("响应中绝不能包含上游 API Key")
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if body["error"] != "upstream authentication failed" {
		t.Fatalf("error = %q，期望 upstream authentication failed", body["error"])
	}
}

func TestChatCompletionsPassesThroughUpstreamError(t *testing.T) {
	const responseBody = `{"error":"rate limit reached"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, responseBody)
	}))
	defer upstream.Close()

	handler := newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstream.URL, testUpstreamAPIKey, "deepseek-flash"),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t, `{"model":"deepseek-flash","messages":[]}`))

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d，期望 429", rec.Code)
	}
	if rec.Body.String() != responseBody {
		t.Fatalf("响应体 = %q，期望 %q", rec.Body.String(), responseBody)
	}
	if got := rec.Header().Get("Retry-After"); got != "3" {
		t.Fatalf("Retry-After 未透传，实际 = %q", got)
	}
}

// TestChatCompletionsStreamsIncrementally 验证网关是“边收边发”：
// 上游发送第一块后故意阻塞，客户端仍然能立刻读到第一块；释放后才收到第二块。
func TestChatCompletionsStreamsIncrementally(t *testing.T) {
	firstChunkSent := make(chan struct{}, 1)
	upstreamCanceled := make(chan struct{}, 1)
	allowSecondChunk := make(chan struct{})
	var releaseOnce sync.Once
	releaseSecond := func() {
		releaseOnce.Do(func() { close(allowSecondChunk) })
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		controller := http.NewResponseController(w)
		_, _ = io.WriteString(w, "data: first\n\n")
		_ = controller.Flush()
		firstChunkSent <- struct{}{}

		// 模拟模型还在生成：等待测试放行第二块。
		select {
		case <-allowSecondChunk:
			_, _ = io.WriteString(w, "data: second\n\n")
			_ = controller.Flush()
		case <-r.Context().Done():
			upstreamCanceled <- struct{}{}
		}
	}))

	gateway := httptest.NewServer(newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstream.URL, testUpstreamAPIKey, "deepseek-flash"),
	))

	defer func() {
		releaseSecond()
		gateway.Close()
		upstream.Close()
	}()

	// 客户端设置总超时，防止断言失败时测试永久阻塞。
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(
		http.MethodPost,
		gateway.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"deepseek-flash","messages":[],"stream":true}`),
	)
	if err != nil {
		t.Fatalf("创建请求失败: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+testClientAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求网关失败: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q，期望 text/event-stream", ct)
	}

	select {
	case <-firstChunkSent:
	case <-time.After(3 * time.Second):
		t.Fatal("上游未在预期时间内发送第一块数据")
	}

	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("在收到第一块前读取失败（网关可能在缓冲响应）: %v", err)
	}
	if line != "data: first\n" {
		t.Fatalf("第一行 = %q，期望 data: first", line)
	}
	blankLine, err := reader.ReadString('\n')
	if err != nil || blankLine != "\n" {
		t.Fatalf("第一个 SSE 事件格式异常: %q, err=%v", blankLine, err)
	}

	// 此时上游还在等待 allowSecondChunk：能读到第一块就证明网关没有等整个响应结束才发送。
	releaseSecond()

	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("读取剩余流失败: %v", err)
	}
	if !strings.Contains(string(rest), "data: second\n") {
		t.Fatalf("未收到第二块数据，实际: %q", string(rest))
	}
	select {
	case <-upstreamCanceled:
		t.Fatal("正常完成请求时不应报告上游被取消")
	default:
	}
}

// TestChatCompletionsCancelsUpstreamOnClientDisconnect 验证取消传播：
// 客户端取消请求后，网关发往上游的请求也应被取消（上游持续写 SSE 时会观察到写失败/context 结束）。
func TestChatCompletionsCancelsUpstreamOnClientDisconnect(t *testing.T) {
	upstreamStarted := make(chan struct{}, 1)
	upstreamStopped := make(chan struct{}, 1)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		controller := http.NewResponseController(w)

		if _, err := io.WriteString(w, "data: first\n\n"); err != nil {
			upstreamStopped <- struct{}{}
			return
		}
		if err := controller.Flush(); err != nil {
			upstreamStopped <- struct{}{}
			return
		}
		upstreamStarted <- struct{}{}

		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				upstreamStopped <- struct{}{}
				return
			case <-ticker.C:
				if _, err := io.WriteString(w, "data: tick\n\n"); err != nil {
					upstreamStopped <- struct{}{}
					return
				}
				if err := controller.Flush(); err != nil {
					upstreamStopped <- struct{}{}
					return
				}
			}
		}
	}))

	ctx, cancel := context.WithCancel(context.Background())
	gateway := httptest.NewServer(newTestHandler(
		discardLogger(),
		auth.New(testClientAPIKey),
		newGatewayRouter(t, upstream.URL, testUpstreamAPIKey, "deepseek-flash"),
	))

	defer func() {
		cancel()
		gateway.Close()
		upstream.Close()
	}()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		gateway.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"deepseek-flash","messages":[],"stream":true}`),
	)
	if err != nil {
		t.Fatalf("创建请求失败: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+testClientAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求网关失败: %v", err)
	}
	defer resp.Body.Close()

	select {
	case <-upstreamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("上游未在预期时间内开始输出")
	}

	// 模拟客户端断开连接。
	cancel()
	_ = resp.Body.Close()

	select {
	case <-upstreamStopped:
	case <-time.After(3 * time.Second):
		t.Fatal("客户端取消后，网关没有在预期时间内取消上游请求")
	}
}

func TestChatCompletionsRewritesModelToUpstreamModel(t *testing.T) {
	stub := &stubChatProvider{responseBody: `{"model":"real-model","choices":[]}`}
	modelRouter, err := router.New(map[string]router.Target{
		"promo-model": {Provider: stub, UpstreamModel: "real-model"},
	})
	if err != nil {
		t.Fatalf("创建测试模型路由器失败: %v", err)
	}

	handler := newTestHandler(discardLogger(), auth.New(testClientAPIKey), modelRouter)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t,
		`{"model":"promo-model","messages":[{"role":"user","content":"hi"}],"stream":false,"temperature":0.2}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("上游调用次数 = %d，期望 1", got)
	}

	var forwarded struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Stream      bool    `json:"stream"`
		Temperature float64 `json:"temperature"`
	}
	if err := json.Unmarshal([]byte(stub.lastRequestBody()), &forwarded); err != nil {
		t.Fatalf("转发给上游的请求体不是合法 JSON: %v", err)
	}
	if forwarded.Model != "real-model" {
		t.Fatalf("转发给上游的 model = %q，期望 real-model", forwarded.Model)
	}
	if len(forwarded.Messages) != 1 || forwarded.Messages[0].Content != "hi" {
		t.Fatalf("messages 未被正确保留: %+v", forwarded.Messages)
	}
	if forwarded.Stream || forwarded.Temperature != 0.2 {
		t.Fatalf("其他请求字段未被正确保留: stream=%v temperature=%v", forwarded.Stream, forwarded.Temperature)
	}
	if strings.Contains(stub.lastRequestBody(), `"model":"promo-model"`) {
		t.Fatalf("转发请求中不应保留客户端别名: %s", stub.lastRequestBody())
	}
}
