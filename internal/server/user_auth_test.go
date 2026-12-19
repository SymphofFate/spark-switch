package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

func doAuthRequest(t *testing.T, handler http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestRegisterLoginMeLogoutFlow(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	// 注册公开可访问，不需要 Token；成功只返回用户信息，不自动签发 Token。
	rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/register", "",
		`{"email":"Alice@Example.com","password":"password123","display_name":"Alice Chen"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("注册状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	var registerBody struct {
		User userResponse `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &registerBody); err != nil {
		t.Fatalf("注册响应不是合法 JSON: %v", err)
	}
	if registerBody.User.ID == 0 {
		t.Fatal("注册响应缺少用户 id")
	}
	if registerBody.User.Email != "alice@example.com" {
		t.Fatalf("注册后邮箱 = %q，期望规范化为小写 alice@example.com", registerBody.User.Email)
	}
	if registerBody.User.Role != auth.RoleUser {
		t.Fatalf("公开注册的角色 = %q，期望 user", registerBody.User.Role)
	}
	if registerBody.User.DisplayName != "Alice Chen" {
		t.Fatalf("display_name = %q，期望 Alice Chen", registerBody.User.DisplayName)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("注册响应不应包含密码相关字段: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("注册响应不应自动签发 Token: %s", rec.Body.String())
	}

	// 邮箱大小写不敏感，重复注册应映射为 409。
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/register", "",
		`{"email":"ALICE@example.com","password":"password123"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("重复注册状态码 = %d，期望 409，响应体: %s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, rec, "email already exists")

	// 同一邮箱使用不同大小写登录。
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"ALICE@Example.com","password":"password123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("登录状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	var login loginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &login); err != nil {
		t.Fatalf("登录响应不是合法 JSON: %v", err)
	}
	if login.Token == "" {
		t.Fatal("登录响应缺少 token")
	}
	if len(login.Token) < 40 {
		t.Fatalf("Token 长度 = %d，期望至少 40（32 字节随机数的 base64url 编码）", len(login.Token))
	}
	if login.TokenType != "Bearer" {
		t.Fatalf("token_type = %q，期望 Bearer", login.TokenType)
	}
	if login.ExpiresAt.IsZero() {
		t.Fatal("登录响应缺少 expires_at")
	}
	if login.User.ID != registerBody.User.ID {
		t.Fatalf("登录用户 id = %d，期望 %d", login.User.ID, registerBody.User.ID)
	}
	if login.User.Email != "alice@example.com" {
		t.Fatalf("登录用户 email = %q，期望 alice@example.com", login.User.Email)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("登录响应不应包含密码相关字段: %s", rec.Body.String())
	}

	// 登录返回的 Token 可以访问受保护接口。
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", login.Token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("访问 /v1/auth/me 状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	var me struct {
		User userResponse `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("me 响应不是合法 JSON: %v", err)
	}
	if me.User.ID != login.User.ID || me.User.Email != "alice@example.com" {
		t.Fatalf("me 用户信息不符合预期: %+v", me.User)
	}

	// 退出登录后同一个 Token 立即失效。
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/logout", login.Token, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("退出登录状态码 = %d，期望 204，响应体: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", login.Token, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("退出后访问 /v1/auth/me 状态码 = %d，期望 401", rec.Code)
	}
}

func TestRegisterDefaultsDisplayNameToEmailLocalPart(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/register", "",
		`{"email":"bob@example.com","password":"password123"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("注册状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		User userResponse `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("注册响应不是合法 JSON: %v", err)
	}
	if body.User.DisplayName != "bob" {
		t.Fatalf("display_name = %q，期望回退为邮箱 @ 前面的部分 bob", body.User.DisplayName)
	}
}

func TestRegistrationDisabled(t *testing.T) {
	env := newTestAuthEnv(t)
	service := auth.NewService(env.users, env.sessions, auth.ServiceOptions{
		TokenTTL:          time.Hour,
		AllowRegistration: false,
	})
	handler := newTestHandler(discardLogger(), service, newTestRouter(t))

	rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/register", "",
		`{"email":"new-user@example.com","password":"password123"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("关闭注册后状态码 = %d，期望 403，响应体: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "registration is disabled") {
		t.Fatalf("响应缺少 registration is disabled: %s", rec.Body.String())
	}
}

func TestLoginFailures(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantError  string
	}{
		{
			name:       "密码错误",
			body:       `{"email":"test@example.com","password":"wrong-password"}`,
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid email or password",
		},
		{
			name:       "用户不存在",
			body:       `{"email":"ghost@example.com","password":"password123"}`,
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid email or password",
		},
		{
			name:       "缺少邮箱",
			body:       `{"password":"password123"}`,
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid email or password",
		},
		{
			name:       "非法邮箱",
			body:       `{"email":"not-an-email","password":"password123"}`,
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid email or password",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "", tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertErrorResponse(t, rec, tc.wantError)
		})
	}
}

func TestLoginDisabledUser(t *testing.T) {
	env := newTestAuthEnv(t)
	env.createUser(t, "disabled-user@example.com", "password123", auth.RoleUser, false)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"disabled-user@example.com","password":"password123"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("被禁用用户登录状态码 = %d，期望 403，响应体: %s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, rec, "account is disabled")
}

func TestLoginReturns503WhenSessionStoreFails(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))
	env.sessions.setFailure(errors.New("redis is down"))

	rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"`+testUserEmail+`","password":"`+testUserPassword+`"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("会话存储故障时状态码 = %d，期望 503，响应体: %s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, rec, "authentication service unavailable")
	if strings.Contains(rec.Body.String(), "redis is down") {
		t.Fatalf("503 响应不应暴露内部错误详情: %s", rec.Body.String())
	}
}

func TestRegisterValidation(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newTestHandler(discardLogger(), env.service, newTestRouter(t))

	cases := []struct {
		name string
		body string
	}{
		{name: "邮箱格式非法", body: `{"email":"not-an-email","password":"password123"}`},
		{name: "邮箱带显示名", body: `{"email":"Alice <alice@example.com>","password":"password123"}`},
		{name: "密码太短", body: `{"email":"valid@example.com","password":"short"}`},
		{name: "未知字段", body: `{"email":"valid@example.com","password":"password123","extra":1}`},
		{name: "仍使用旧字段 username", body: `{"username":"valid","password":"password123"}`},
		{name: "非法 JSON", body: `{`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/register", "", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("状态码 = %d，期望 400，响应体: %s", rec.Code, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("响应体不是合法 JSON: %v", err)
			}
			if body["error"] == "" {
				t.Fatalf("响应体缺少 error 字段: %s", rec.Body.String())
			}
		})
	}
}

func assertErrorResponse(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v，响应体: %s", err, rec.Body.String())
	}
	if body["error"] != want {
		t.Fatalf("error = %q，期望 %q", body["error"], want)
	}
}
