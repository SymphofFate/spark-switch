package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPingRequiresToken(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	cases := []struct {
		name       string
		authHeader string
		wantStatus int
	}{
		{name: "未携带 Token", authHeader: "", wantStatus: http.StatusUnauthorized},
		{name: "错误的 Token", authHeader: "Bearer wrong-token", wantStatus: http.StatusUnauthorized},
		{name: "没有 Bearer 前缀", authHeader: testClientToken, wantStatus: http.StatusUnauthorized},
		{name: "其他认证方案", authHeader: "Basic " + testClientToken, wantStatus: http.StatusUnauthorized},
		{name: "Bearer 后有多余内容", authHeader: "Bearer " + testClientToken + " extra", wantStatus: http.StatusUnauthorized},
		{name: "正确的 Token", authHeader: "Bearer " + testClientToken, wantStatus: http.StatusOK},
		{name: "Bearer 大小写不敏感", authHeader: "bearer " + testClientToken, wantStatus: http.StatusOK},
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

func TestAuthServiceMissingFailsClosed(t *testing.T) {
	// 没有注入鉴权服务时不能放行请求。
	handler := newTestHandler(discardLogger(), nil, newTestRouter(t))

	req := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer anything")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d，期望 %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestAuthServiceUnavailableReturns503(t *testing.T) {
	env := newTestAuthEnv(t)
	env.sessions.setFailure(errors.New("redis is down"))
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	req := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer "+testClientToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}
	// 内部错误细节只写日志，不返回给客户端。
	if strings.Contains(rec.Body.String(), "redis is down") {
		t.Fatalf("503 响应不应暴露内部错误详情: %s", rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("503 响应体不是合法 JSON: %v", err)
	}
	if body["error"] != "authentication service unavailable" {
		t.Fatalf("error = %q，期望 authentication service unavailable", body["error"])
	}
}

func TestUnknownV1PathStillRequiresToken(t *testing.T) {
	// 鉴权中间件挂在 /v1/ 整个路由组上，而不是只挂在 /v1/ping 单个接口上：
	// 后续新增的业务接口会自动受保护。
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	req := httptest.NewRequest(http.MethodPost, "/v1/not-exist", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未携带 Token 访问 /v1/not-exist 状态码 = %d，期望 %d", rec.Code, http.StatusUnauthorized)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/not-exist", nil)
	req.Header.Set("Authorization", "Bearer "+testClientToken)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("携带合法 Token 访问未知路径状态码 = %d，期望 %d", rec.Code, http.StatusNotFound)
	}
}

func TestLoginTokenWorksAndLogoutInvalidatesIt(t *testing.T) {
	env := newTestAuthEnv(t)
	result := env.login(t, testUserEmail, testUserPassword)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	// 登录接口签发的动态 Token 可以直接访问受保护接口。
	req := httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+result.Token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("登录 Token 访问 /v1/auth/me 状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}

	// 退出登录后同一个 Token 立即失效。
	logoutReq := httptest.NewRequest(http.MethodPost, "/v1/auth/logout", nil)
	logoutReq.Header.Set("Authorization", "Bearer "+result.Token)
	logoutRec := httptest.NewRecorder()
	handler.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusNoContent {
		t.Fatalf("退出登录状态码 = %d，期望 204，响应体: %s", logoutRec.Code, logoutRec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+result.Token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("退出后访问 /v1/auth/me 状态码 = %d，期望 401", rec.Code)
	}
}
