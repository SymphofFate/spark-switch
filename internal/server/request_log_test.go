package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/store"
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
	handler := newTestHandler(discardLogger(), auth.New("test-key"), newTestRouter(t))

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

			handler := newTestHandler(logger, auth.New(testClientAPIKey), modelRouter)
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
				"model_code=deepseek-flash",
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

// recordingRequestLogWriter 是存储层的替身，记录 handler 写入的请求日志。
type recordingRequestLogWriter struct {
	mu      sync.Mutex
	entries []store.RequestLog
	err     error
}

func (w *recordingRequestLogWriter) InsertRequestLog(_ context.Context, entry store.RequestLog) error {
	if w.err != nil {
		return w.err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, entry)
	return nil
}

func (w *recordingRequestLogWriter) snapshot() []store.RequestLog {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := make([]store.RequestLog, len(w.entries))
	copy(result, w.entries)
	return result
}

func TestRequestLogPersistence(t *testing.T) {
	const usageJSON = `"usage":{"prompt_tokens":31,"completion_tokens":97,"total_tokens":128,"prompt_tokens_details":{"cached_tokens":5},"completion_tokens_details":{"reasoning_tokens":46}}`

	cases := []struct {
		name         string
		contentType  string
		responseBody string
	}{
		{
			name:         "非流式 JSON",
			contentType:  "application/json",
			responseBody: `{"id":"resp-1",` + usageJSON + `}`,
		},
		{
			name:        "流式 SSE",
			contentType: "text/event-stream",
			responseBody: "data: {\"id\":\"chunk-1\",\"choices\":[]}\n\n" +
				"data: {" + usageJSON + "}\n\n" +
				"data: [DONE]\n\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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

			writer := &recordingRequestLogWriter{}
			handler := newTestHandlerWithLogs(discardLogger(), auth.New(testClientAPIKey), modelRouter, writer)

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, newChatRequest(t, `{"model":"deepseek-flash","messages":[{"role":"user","content":"secret-prompt"}]}`))

			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d，期望 200", rec.Code)
			}

			entries := writer.snapshot()
			if len(entries) != 1 {
				t.Fatalf("写入的请求日志条数 = %d，期望 1", len(entries))
			}
			entry := entries[0]

			if entry.RequestID != rec.Header().Get("X-Request-ID") {
				t.Fatalf("请求日志 request_id = %q，期望与响应头一致 %q", entry.RequestID, rec.Header().Get("X-Request-ID"))
			}
			if entry.ModelCode != "deepseek-flash" {
				t.Fatalf("请求日志 model_code = %q，期望 deepseek-flash", entry.ModelCode)
			}
			if entry.UserID != nil {
				t.Fatalf("当前没有用户体系，user_id 应为 nil，实际为 %v", *entry.UserID)
			}
			if entry.StatusCode != http.StatusOK {
				t.Fatalf("请求日志 status_code = %d，期望 200", entry.StatusCode)
			}
			if entry.DurationMS < 0 {
				t.Fatalf("请求日志 duration_ms = %d，不应为负数", entry.DurationMS)
			}
			if !entry.UsageFound {
				t.Fatal("请求日志 usage_found = false，期望 true")
			}
			if entry.PromptTokens != 31 || entry.CompletionTokens != 97 || entry.TotalTokens != 128 ||
				entry.CachedTokens != 5 || entry.ReasoningTokens != 46 {
				t.Fatalf("请求日志 token 用量不符合预期: %+v", entry)
			}
			if entry.CreatedAt.IsZero() || entry.CreatedAt.Location() != time.UTC {
				t.Fatalf("请求日志 created_at 应为非零的 UTC 时间，实际: %v", entry.CreatedAt)
			}
		})
	}
}

func TestNonChatRequestsAreNotPersisted(t *testing.T) {
	writer := &recordingRequestLogWriter{}
	handler := newTestHandlerWithLogs(discardLogger(), auth.New("test-key"), newTestRouter(t), writer)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if entries := writer.snapshot(); len(entries) != 0 {
		t.Fatalf("非聊天请求不应写入 request_logs，实际写入 %d 条", len(entries))
	}
}

func TestRequestLogPersistenceFailureDoesNotAffectResponse(t *testing.T) {
	const responseBody = `{"id":"resp-1","usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`

	modelRouter, err := router.New(
		map[string]string{"deepseek-flash": "test"},
		map[string]provider.ChatProvider{
			"test": &logTestProvider{
				statusCode:  http.StatusOK,
				contentType: "application/json",
				body:        responseBody,
			},
		},
	)
	if err != nil {
		t.Fatalf("创建测试模型路由器失败: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	writer := &recordingRequestLogWriter{err: errors.New("mock database is down")}
	handler := newTestHandlerWithLogs(logger, auth.New(testClientAPIKey), modelRouter, writer)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newChatRequest(t, `{"model":"deepseek-flash","messages":[]}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("数据库写入失败不应改变模型响应状态码，实际 = %d", rec.Code)
	}
	if rec.Body.String() != responseBody {
		t.Fatalf("数据库写入失败不应改变模型响应体，实际 = %q", rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "写入请求日志失败") {
		t.Fatalf("应在日志中记录写入失败，实际日志:\n%s", logBuf.String())
	}
}
