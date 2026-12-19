package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/config"
	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/store"
)

// discardLogger 创建一个把日志丢掉的 logger，避免测试输出被日志刷屏。
// io.Discard 是一个“写什么都会成功但什么都不做”的 Writer。
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestRouter 创建一个构造合法但不会被真正请求的模型路由器。
// 健康检查、鉴权、优雅退出测试不需要访问上游，用它来满足 handler 的依赖。
func newTestRouter(t *testing.T) *router.Router {
	t.Helper()

	client, err := provider.NewClient(provider.Config{
		BaseURL: "http://127.0.0.1:1",
		APIKey:  "test-upstream-key",
	})
	if err != nil {
		t.Fatalf("创建测试上游客户端失败: %v", err)
	}

	r, err := router.New(
		map[string]string{"test-model": "test-upstream"},
		map[string]provider.ChatProvider{"test-upstream": client},
	)
	if err != nil {
		t.Fatalf("创建测试模型路由器失败: %v", err)
	}
	return r
}

// newTestHandler 创建不向数据库写请求日志的测试 handler。
func newTestHandler(logger *slog.Logger, authenticator *auth.Authenticator, modelRouter *router.Router) http.Handler {
	return newTestHandlerWithLogs(logger, authenticator, modelRouter, nil)
}

func newTestHandlerWithLogs(logger *slog.Logger, authenticator *auth.Authenticator, modelRouter *router.Router, requestLogs store.RequestLogWriter) http.Handler {
	return NewHandler(Dependencies{
		Logger:        logger,
		Authenticator: authenticator,
		ModelRouter:   modelRouter,
		RequestLogs:   requestLogs,
	})
}

func TestHealthz(t *testing.T) {
	// 健康检查不需要 API Key；这里仍然注入一个可用鉴权器，验证 /healthz 不受鉴权中间件影响。
	handler := newTestHandler(discardLogger(), auth.New("test-key"), newTestRouter(t))

	// httptest.NewRequest + httptest.NewRecorder 是测试 handler 的标准组合：
	// 构造请求、记录响应，全程不占用真实端口。
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, 期望 application/json; charset=utf-8", got)
	}

	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if body.Status != "ok" {
		t.Fatalf("status = %q, 期望 ok", body.Status)
	}
}

func TestHealthzMethodNotAllowed(t *testing.T) {
	handler := newTestHandler(discardLogger(), auth.New("test-key"), newTestRouter(t))

	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	// 因为路由注册的是 "GET /healthz"，POST 会被 ServeMux 自动拒绝。
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("状态码 = %d, 期望 %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

// TestRunStopsOnContextCancel 验证优雅退出的完整链路：
// 服务真实监听端口 → 收到 ctx 取消 → Run 返回 nil。
//
// 这个测试会占用一个临时端口，所以不并行执行（没有调用 t.Parallel()）。
func TestRunStopsOnContextCancel(t *testing.T) {
	// 先让操作系统分配一个空闲端口，拿到地址后立刻释放，再交给服务监听。
	// 这是测试里获取随机端口的常用做法；两次监听之间存在极小的时间窗口。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("分配测试端口失败: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := New(config.Config{
		HTTPAddr:        addr,
		ShutdownTimeout: 2 * time.Second,
	}, Dependencies{
		Logger:        discardLogger(),
		Authenticator: auth.New("test-key"),
		ModelRouter:   newTestRouter(t),
	})

	// Run 是阻塞调用，放到 goroutine 里运行，用 channel 接收它的返回值。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx)
	}()

	// 轮询等待服务真正可用，而不是用固定 sleep（固定 sleep 既慢又不稳定）。
	client := &http.Client{Timeout: 200 * time.Millisecond}
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := client.Get("http://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("服务未在预期时间内启动: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 模拟收到退出信号：取消 ctx，Run 应当走优雅关闭流程并返回 nil。
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run() 返回错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消 ctx 后 Run 没有在预期时间内退出")
	}
}
