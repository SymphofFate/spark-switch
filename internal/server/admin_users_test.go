package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

func TestAdminUserLifecycle(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newAdminTestHandlerWithAuth(t, newFakeAdminStore(), &fakeReloader{}, env.service)

	// 管理员账号通过管理 Key 创建；创建接口不返回密码哈希。
	rec := doAdminRequest(t, handler, http.MethodPost, "/admin/users", testAdminAPIKey,
		`{"email":"admin@example.com","password":"admin-password-123","display_name":"Administrator","role":"admin","enabled":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建管理员状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("创建用户响应不应包含密码相关字段: %s", rec.Body.String())
	}
	var admin userResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &admin); err != nil {
		t.Fatalf("创建管理员响应不是合法 JSON: %v", err)
	}
	if admin.Role != auth.RoleAdmin || !admin.Enabled {
		t.Fatalf("管理员信息不符合预期: %+v", admin)
	}

	// 管理员用户登录后拿到的 Token 也可以访问管理接口。
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"admin@example.com","password":"admin-password-123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("管理员登录状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	var adminLogin loginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &adminLogin); err != nil {
		t.Fatalf("管理员登录响应不是合法 JSON: %v", err)
	}
	rec = doAdminRequest(t, handler, http.MethodGet, "/admin/upstreams", adminLogin.Token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("管理员 Token 访问管理接口状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}

	// 管理员创建普通用户，未传 role/enabled 时默认 user + 启用。
	rec = doAdminRequest(t, handler, http.MethodPost, "/admin/users", testAdminAPIKey,
		`{"email":"bob@example.com","password":"bob-password-123"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建普通用户状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	var bob userResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bob); err != nil {
		t.Fatalf("创建普通用户响应不是合法 JSON: %v", err)
	}
	if bob.Role != auth.RoleUser || !bob.Enabled {
		t.Fatalf("普通用户默认状态不符合预期: %+v", bob)
	}

	// 普通用户登录。
	loginBob := func(t *testing.T, password string) loginResponse {
		t.Helper()
		rec := doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
			`{"email":"bob@example.com","password":"`+password+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("bob 登录状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
		}
		var result loginResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("bob 登录响应不是合法 JSON: %v", err)
		}
		return result
	}
	bobToken := loginBob(t, "bob-password-123").Token

	// 禁用用户会立即吊销其全部 Token，且不能再登录。
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/users/"+uintToString(bob.ID), testAdminAPIKey,
		`{"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("禁用用户状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", bobToken, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("禁用后旧 Token 访问状态码 = %d，期望 401", rec.Code)
	}
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"bob@example.com","password":"bob-password-123"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("禁用用户登录状态码 = %d，期望 403", rec.Code)
	}

	// 重新启用后登录恢复。
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/users/"+uintToString(bob.ID), testAdminAPIKey,
		`{"enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("启用用户状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	bobToken = loginBob(t, "bob-password-123").Token

	// 管理员重置密码后，旧 Token 立即失效，旧密码失效、新密码可登录。
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/users/"+uintToString(bob.ID), testAdminAPIKey,
		`{"password":"bob-new-password-456"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("重置密码状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", bobToken, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("重置密码后旧 Token 访问状态码 = %d，期望 401", rec.Code)
	}
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"bob@example.com","password":"bob-password-123"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("旧密码登录状态码 = %d，期望 401", rec.Code)
	}
	bobToken = loginBob(t, "bob-new-password-456").Token

	// 角色提升为管理员后旧 Token 被吊销；重新登录后 Token 可以访问管理接口。
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/users/"+uintToString(bob.ID), testAdminAPIKey,
		`{"role":"admin"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("修改角色状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", bobToken, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("角色变更后旧 Token 访问状态码 = %d，期望 401", rec.Code)
	}
	bobToken = loginBob(t, "bob-new-password-456").Token
	rec = doAdminRequest(t, handler, http.MethodGet, "/admin/upstreams", bobToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("提升为管理员后 Token 访问管理接口状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}

	// 删除用户：会话失效、无法登录，并且不再出现在列表中。
	rec = doAdminRequest(t, handler, http.MethodDelete, "/admin/users/"+uintToString(bob.ID), testAdminAPIKey, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("删除用户状态码 = %d，期望 204，响应体: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", bobToken, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("删除后旧 Token 访问状态码 = %d，期望 401", rec.Code)
	}
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"bob@example.com","password":"bob-new-password-456"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("删除后登录状态码 = %d，期望 401", rec.Code)
	}
	rec = doAdminRequest(t, handler, http.MethodGet, "/admin/users", testAdminAPIKey, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("用户列表状态码 = %d，期望 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"bob"`) {
		t.Fatalf("已删除用户仍出现在列表中: %s", rec.Body.String())
	}
}

func TestAdminUpdateUserEmail(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newAdminTestHandlerWithAuth(t, newFakeAdminStore(), &fakeReloader{}, env.service)

	rec := doAdminRequest(t, handler, http.MethodPost, "/admin/users", testAdminAPIKey,
		`{"email":"old@example.com","password":"password123"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建用户状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	var created userResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("创建用户响应不是合法 JSON: %v", err)
	}

	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"old@example.com","password":"password123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("旧邮箱登录状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	var oldLogin loginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &oldLogin); err != nil {
		t.Fatalf("旧邮箱登录响应不是合法 JSON: %v", err)
	}

	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/users/"+uintToString(created.ID), testAdminAPIKey,
		`{"email":"New@Example.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("修改邮箱状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	var updated userResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("修改邮箱响应不是合法 JSON: %v", err)
	}
	if updated.Email != "new@example.com" {
		t.Fatalf("更新后 email = %q，期望 new@example.com", updated.Email)
	}

	// 修改邮箱会吊销旧会话，旧邮箱也不能再登录。
	rec = doAuthRequest(t, handler, http.MethodGet, "/v1/auth/me", oldLogin.Token, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("修改邮箱后旧 Token 访问状态码 = %d，期望 401", rec.Code)
	}
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"old@example.com","password":"password123"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("旧邮箱登录状态码 = %d，期望 401", rec.Code)
	}
	rec = doAuthRequest(t, handler, http.MethodPost, "/v1/auth/login", "",
		`{"email":"new@example.com","password":"password123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("新邮箱登录状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
}

func TestAdminUserErrors(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newAdminTestHandlerWithAuth(t, newFakeAdminStore(), &fakeReloader{}, env.service)

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantError  string
	}{
		{
			name:       "重复用户名",
			method:     http.MethodPost,
			path:       "/admin/users",
			body:       `{"email":"test@example.com","password":"password123"}`,
			wantStatus: http.StatusConflict,
			wantError:  "email already exists",
		},
		{
			name:       "缺少密码",
			method:     http.MethodPost,
			path:       "/admin/users",
			body:       `{"email":"dave@example.com"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "password must be 8-72 bytes",
		},
		{
			name:       "非法角色",
			method:     http.MethodPost,
			path:       "/admin/users",
			body:       `{"email":"dave@example.com","password":"password123","role":"root"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  `role must be "user" or "admin"`,
		},
		{
			name:       "非法邮箱",
			method:     http.MethodPost,
			path:       "/admin/users",
			body:       `{"email":"not-an-email","password":"password123"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "email must be a valid email address",
		},
		{
			name:       "未知字段",
			method:     http.MethodPost,
			path:       "/admin/users",
			body:       `{"email":"dave@example.com","password":"password123","extra":1}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid JSON body",
		},
		{
			name:       "用户不存在",
			method:     http.MethodPatch,
			path:       "/admin/users/999",
			body:       `{"display_name":"x"}`,
			wantStatus: http.StatusNotFound,
			wantError:  "record not found",
		},
		{
			name:       "没有可更新字段",
			method:     http.MethodPatch,
			path:       "/admin/users/1",
			body:       `{}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "no fields to update",
		},
		{
			name:       "非法 id",
			method:     http.MethodPatch,
			path:       "/admin/users/abc",
			body:       `{"display_name":"x"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid id",
		},
		{
			name:       "删除不存在用户",
			method:     http.MethodDelete,
			path:       "/admin/users/999",
			wantStatus: http.StatusNotFound,
			wantError:  "record not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAdminRequest(t, handler, tc.method, tc.path, testAdminAPIKey, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertErrorResponse(t, rec, tc.wantError)
		})
	}
}

func TestAdminUserUpdateFailsClosedWhenSessionStoreDown(t *testing.T) {
	env := newTestAuthEnv(t)
	handler := newAdminTestHandlerWithAuth(t, newFakeAdminStore(), &fakeReloader{}, env.service)
	env.sessions.setFailure(errors.New("redis is down"))

	// 禁用用户前必须先吊销会话；Redis 故障时不能先把数据库里的 enabled 改成 false，
	// 否则旧 Token 仍能继续访问。返回 503，数据库保持启用状态。
	rec := doAdminRequest(t, handler, http.MethodPatch, "/admin/users/"+uintToString(env.user.ID), testAdminAPIKey,
		`{"enabled":false}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("会话存储故障时状态码 = %d，期望 503，响应体: %s", rec.Code, rec.Body.String())
	}
	user, err := env.service.GetUser(t.Context(), env.user.ID)
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if !user.Enabled {
		t.Fatal("吊销会话失败时不应修改用户启用状态")
	}
}

// uintToString 把 id 转成十进制字符串，避免每个测试都写 strconv。
func uintToString(id uint64) string {
	const digits = "0123456789"
	if id == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for id > 0 {
		i--
		buf[i] = digits[id%10]
		id /= 10
	}
	return string(buf[i:])
}
