package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

func TestPingRequiresAPIKey(t *testing.T) {
	const key = "AbCdEf1234567890"

	handler := newTestHandler(discardLogger(), auth.New(key), newTestRouter(t))

	cases := []struct {
		name       string
		authHeader string
		wantStatus int
	}{
		{name: "未携带 Key", authHeader: "", wantStatus: http.StatusUnauthorized},
		{name: "错误的 Key", authHeader: "Bearer wrong-key", wantStatus: http.StatusUnauthorized},
		{name: "没有 Bearer 前缀", authHeader: key, wantStatus: http.StatusUnauthorized},
		{name: "其他认证方案", authHeader: "Basic " + key, wantStatus: http.StatusUnauthorized},
		{name: "Bearer 后有多余内容", authHeader: "Bearer " + key + " extra", wantStatus: http.StatusUnauthorized},
		{name: "正确的 Key", authHeader: "Bearer " + key, wantStatus: http.StatusOK},
		{name: "Bearer 大小写不敏感", authHeader: "bearer " + key, wantStatus: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}

			if tc.wantStatus == http.StatusUnauthorized {
				if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
					t.Fatalf("WWW-Authenticate = %q，期望 Bearer", got)
				}
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("401 响应体不是合法 JSON: %v", err)
				}
				if body["error"] == "" {
					t.Fatalf("401 响应体缺少 error 字段: %s", rec.Body.String())
				}
				return
			}

			var body healthResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("响应体不是合法 JSON: %v", err)
			}
			if body.Status != "ok" {
				t.Fatalf("status = %q，期望 ok", body.Status)
			}
		})
	}
}

func TestAPIProtectedWhenNoKeyConfigured(t *testing.T) {
	// 没有配置任何 Key 时，即使客户端带了 Authorization 也要拒绝（fail closed）。
	handler := newTestHandler(discardLogger(), auth.New(""), newTestRouter(t))

	req := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer anything")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d，期望 %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestUnknownV1PathStillRequiresAPIKey(t *testing.T) {
	// 鉴权中间件挂在 /v1/ 整个路由组上，而不是只挂在 /v1/ping 单个接口上：
	// 后续新增的业务接口会自动受保护。
	handler := newTestHandler(discardLogger(), auth.New("test-key"), newTestRouter(t))

	req := httptest.NewRequest(http.MethodPost, "/v1/not-exist", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未携带 Key 访问 /v1/not-exist 状态码 = %d，期望 %d", rec.Code, http.StatusUnauthorized)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/not-exist", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("携带合法 Key 访问未知路径状态码 = %d，期望 %d", rec.Code, http.StatusNotFound)
	}
}
