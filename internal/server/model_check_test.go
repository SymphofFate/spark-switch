package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/store"
)

func newModelTestUpstream(t *testing.T, status int, responseBody string) http.Handler {
	t.Helper()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(upstream.Close)

	adminStore := newFakeAdminStore()
	adminStore.addUpstream(store.AIUpstream{
		Name:     "test-upstream",
		Protocol: "openai",
		BaseURL:  upstream.URL,
		APIKey:   "mock-upstream-key",
		Enabled:  true,
	})
	return newAdminTestHandler(t, adminStore, &fakeReloader{})
}

func TestModelTestReturnsOK(t *testing.T) {
	type capturedRequest struct {
		auth   string
		model  string
		prompt string
		stream bool
	}
	capturedCh := make(chan capturedRequest, 1)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		prompt := ""
		if len(body.Messages) > 0 {
			prompt = body.Messages[0].Content
		}
		capturedCh <- capturedRequest{
			auth:   r.Header.Get("Authorization"),
			model:  body.Model,
			prompt: prompt,
			stream: body.Stream,
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"test","choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	t.Cleanup(upstream.Close)

	adminStore := newFakeAdminStore()
	adminStore.addUpstream(store.AIUpstream{
		Name:     "test-upstream",
		Protocol: "openai",
		BaseURL:  upstream.URL,
		APIKey:   "mock-upstream-key",
		Enabled:  true,
	})
	handler := newAdminTestHandler(t, adminStore, &fakeReloader{})

	rec := doAdminRequest(t, handler, http.MethodPost, "/admin/models/test", testAdminAPIKey,
		`{"upstream_id":1,"model":"gpt-test"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}

	var result testModelResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if !result.OK || result.Reply != "OK" || result.Error != "" {
		t.Fatalf("测试结果不符合预期: %+v", result)
	}
	if result.UpstreamID != 1 || result.Model != "gpt-test" || result.StatusCode != http.StatusOK {
		t.Fatalf("测试结果字段不符合预期: %+v", result)
	}

	got := <-capturedCh
	if got.auth != "Bearer mock-upstream-key" {
		t.Fatalf("上游 Authorization = %q，期望 Bearer mock-upstream-key", got.auth)
	}
	if got.model != "gpt-test" {
		t.Fatalf("发往上游的 model = %q，期望 gpt-test", got.model)
	}
	if got.prompt != "返回OK" {
		t.Fatalf("测试提示词 = %q，期望 返回OK", got.prompt)
	}
	if got.stream {
		t.Fatal("测试请求应设置 stream=false")
	}
}

func TestModelTestReplyAndUpstreamFailures(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		responseBody string
		wantOK       bool
		wantReply    string
		wantError    string
	}{
		{
			name:         "回复不是 OK",
			status:       http.StatusOK,
			responseBody: `{"choices":[{"message":{"content":"Hello"}}]}`,
			wantOK:       false,
			wantReply:    "Hello",
			wantError:    "upstream reply did not match OK",
		},
		{
			name:         "上游鉴权失败",
			status:       http.StatusUnauthorized,
			responseBody: `{"error":"invalid key"}`,
			wantOK:       false,
			wantError:    "upstream authentication failed",
		},
		{
			name:         "上游返回 404",
			status:       http.StatusNotFound,
			responseBody: `{"error":"model not found"}`,
			wantOK:       false,
			wantError:    "upstream returned status 404",
		},
		{
			name:         "上游响应不是 JSON",
			status:       http.StatusOK,
			responseBody: `not-json`,
			wantOK:       false,
			wantError:    "invalid upstream response JSON",
		},
		{
			name:         "上游没有 choices",
			status:       http.StatusOK,
			responseBody: `{"choices":[]}`,
			wantOK:       false,
			wantError:    "upstream response has no choices",
		},
		{
			name:         "上游没有 assistant content",
			status:       http.StatusOK,
			responseBody: `{"choices":[{"message":{"content":" "}}]}`,
			wantOK:       false,
			wantError:    "upstream response has no assistant content",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := newModelTestUpstream(t, tc.status, tc.responseBody)
			rec := doAdminRequest(t, handler, http.MethodPost, "/admin/models/test", testAdminAPIKey,
				`{"upstream_id":1,"model":"gpt-test"}`)

			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
			}
			var result testModelResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatalf("响应体不是合法 JSON: %v", err)
			}
			if result.OK != tc.wantOK || result.Reply != tc.wantReply || result.Error != tc.wantError {
				t.Fatalf("测试结果 = %+v，期望 ok=%v reply=%q error=%q", result, tc.wantOK, tc.wantReply, tc.wantError)
			}
			if result.StatusCode != tc.status {
				t.Fatalf("status_code = %d，期望 %d", result.StatusCode, tc.status)
			}
		})
	}
}

func TestModelTestValidationAndAuth(t *testing.T) {
	handler := newModelTestUpstream(t, http.StatusOK, `{"choices":[{"message":{"content":"OK"}}]}`)

	cases := []struct {
		name       string
		key        string
		body       string
		wantStatus int
	}{
		{name: "缺少 Key", key: "", body: `{"upstream_id":1,"model":"x"}`, wantStatus: http.StatusUnauthorized},
		{name: "缺少 upstream_id", key: testAdminAPIKey, body: `{"model":"x"}`, wantStatus: http.StatusBadRequest},
		{name: "缺少 model", key: testAdminAPIKey, body: `{"upstream_id":1}`, wantStatus: http.StatusBadRequest},
		{name: "上游不存在", key: testAdminAPIKey, body: `{"upstream_id":999,"model":"x"}`, wantStatus: http.StatusNotFound},
		{name: "未知字段", key: testAdminAPIKey, body: `{"upstream_id":1,"model":"x","extra":1}`, wantStatus: http.StatusBadRequest},
		{name: "非法 JSON", key: testAdminAPIKey, body: `{`, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAdminRequest(t, handler, http.MethodPost, "/admin/models/test", tc.key, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestIsOKReply(t *testing.T) {
	cases := []struct {
		reply string
		want  bool
	}{
		{reply: "OK", want: true},
		{reply: " ok ", want: true},
		{reply: "OK!", want: true},
		{reply: "OK.", want: true},
		{reply: `"OK"`, want: true},
		{reply: "OK。", want: true},
		{reply: "Not OK", want: false},
		{reply: "OK, sure", want: false},
		{reply: "", want: false},
		{reply: "好的OK", want: false},
	}
	for _, tc := range cases {
		if got := isOKReply(tc.reply); got != tc.want {
			t.Fatalf("isOKReply(%q) = %v，期望 %v", tc.reply, got, tc.want)
		}
	}
}
