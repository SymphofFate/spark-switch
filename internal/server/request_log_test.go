package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
)

// logTestProvider 返回预先构造好的 HTTP 响应，用于验证请求日志里的模型和用量字段。
type logTestProvider struct {
	statusCode  int
	contentType string
	body        string
}

func (p *logTestProvider) ChatCompletions(_ context.Context, _ []byte) (*http.Response, error) {
	header := http.Header{}
	if p.contentType != "" {
		header.Set("Content-Type", p.contentType)
	}
	return &http.Response{
		StatusCode: p.statusCode,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(p.body)),
	}, nil
}

func TestRequestIDHeader(t *testing.T) {
	handler := NewHandler(discardLogger(), auth.New("test-key"), newTestRouter(t))

	seen := make(map[string]struct{})
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

		id := rec.Header().Get("X-Request-ID")
		if len(id) != 32 {
			t.Fatalf("X-Request-ID = %q（长度 %d），期望 32 位十六进制字符串", id, len(id))
		}
		if _, err := hex.DecodeString(id); err != nil {
			t.Fatalf("X-Request-ID 不是合法的十六进制: %v", err)
		}
		if _, exists := seen[id]; exists {
			t.Fatalf("两次请求生成了重复的 request_id: %s", id)
		}
		seen[id] = struct{}{}
	}
}

func TestRequestLogContainsModelAndUsage(t *testing.T) {
	const (
		secretPrompt = "secret-prompt-content"
		usageJSON    = `"usage":{"prompt_tokens":31,"completion_tokens":97,"total_tokens":128,"prompt_tokens_details":{"cached_tokens":5},"completion_tokens_details":{"reasoning_tokens":46}}`
	)

	cases := []struct {
		name           string
		contentType    string
		responseBody   string
		wantUsageFound bool
	}{
		{
			name:           "非流式 JSON",
			contentType:    "application/json",
			responseBody:   `{"id":"resp-1",` + usageJSON + `}`,
			wantUsageFound: true,
		},
		{
			name:        "流式 SSE",
			contentType: "text/event-stream",
			responseBody: "data: {\"id\":\"chunk-1\",\"choices\":[]}\n\n" +
				"data: {" + usageJSON + "}\n\n" +
				"data: [DONE]\n\n",
			wantUsageFound: true,
		},
		{
			name:           "流式 SSE 没有 usage",
			contentType:    "text/event-stream",
			responseBody:   "data: {\"id\":\"chunk-1\",\"choices\":[]}\n\ndata: [DONE]\n\n",
			wantUsageFound: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, nil))

			modelRouter, err := router.New(
				map[string]string{"deepseek-flash": "test"},
				map[string]provider.ChatProvider{
					"test": &logTestProvider{
						statusCode:  http.StatusOK,
						contentType: tc.contentType,
						body:        tc.responseBody,
					},
				},
			)
			if err != nil {
				t.Fatalf("创建测试模型路由器失败: %v", err)
			}

			handler := NewHandler(logger, auth.New(testClientAPIKey), modelRouter)
			requestBody := `{"model":"deepseek-flash","messages":[{"role":"user","content":"` + secretPrompt + `"}]}`

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, newChatRequest(t, requestBody))

			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
			}

			requestID := rec.Header().Get("X-Request-ID")
			if requestID == "" {
				t.Fatal("响应缺少 X-Request-ID")
			}

			logs := logBuf.String()
			for _, want := range []string{
				"request_id=" + requestID,
				"model=deepseek-flash",
				"status=200",
			} {
				if !strings.Contains(logs, want) {
					t.Fatalf("请求日志缺少 %q，实际日志:\n%s", want, logs)
				}
			}

			// 提示词正文绝对不能进入日志。
			if strings.Contains(logs, secretPrompt) {
				t.Fatalf("请求日志泄露了提示词正文:\n%s", logs)
			}

			if !tc.wantUsageFound {
				if !strings.Contains(logs, "usage_found=false") {
					t.Fatalf("应记录 usage_found=false，实际日志:\n%s", logs)
				}
				if strings.Contains(logs, "prompt_tokens=") {
					t.Fatalf("没有 usage 时不应输出 token 字段:\n%s", logs)
				}
				return
			}

			for _, want := range []string{
				"usage_found=true",
				"prompt_tokens=31",
				"completion_tokens=97",
				"total_tokens=128",
				"cached_tokens=5",
				"reasoning_tokens=46",
			} {
				if !strings.Contains(logs, want) {
					t.Fatalf("请求日志缺少 %q，实际日志:\n%s", want, logs)
				}
			}
		})
	}
}
