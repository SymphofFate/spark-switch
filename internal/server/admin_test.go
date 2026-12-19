package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/store"
)

const testAdminAPIKey = "admin-test-key"

type fakeAdminStore struct {
	upstreams      map[uint64]store.AIUpstream
	models         map[uint64]store.AIModel
	nextUpstreamID uint64
	nextModelID    uint64
}

func newFakeAdminStore() *fakeAdminStore {
	return &fakeAdminStore{
		upstreams: make(map[uint64]store.AIUpstream),
		models:    make(map[uint64]store.AIModel),
	}
}

func (f *fakeAdminStore) addUpstream(upstream store.AIUpstream) store.AIUpstream {
	f.nextUpstreamID++
	upstream.ID = f.nextUpstreamID
	f.upstreams[upstream.ID] = upstream
	return upstream
}

func (f *fakeAdminStore) ListUpstreams(context.Context) ([]store.AIUpstream, error) {
	ids := make([]uint64, 0, len(f.upstreams))
	for id := range f.upstreams {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	result := make([]store.AIUpstream, 0, len(ids))
	for _, id := range ids {
		result = append(result, f.upstreams[id])
	}
	return result, nil
}

func (f *fakeAdminStore) GetUpstream(_ context.Context, id uint64) (store.AIUpstream, error) {
	upstream, ok := f.upstreams[id]
	if !ok {
		return store.AIUpstream{}, store.ErrNotFound
	}
	return upstream, nil
}

func (f *fakeAdminStore) CreateUpstream(_ context.Context, upstream store.AIUpstream) (uint64, error) {
	for _, existing := range f.upstreams {
		if existing.Name == upstream.Name {
			return 0, store.ErrDuplicate
		}
	}
	f.nextUpstreamID++
	upstream.ID = f.nextUpstreamID
	f.upstreams[upstream.ID] = upstream
	return upstream.ID, nil
}

func (f *fakeAdminStore) UpdateUpstream(_ context.Context, upstream store.AIUpstream) error {
	if _, ok := f.upstreams[upstream.ID]; !ok {
		return store.ErrNotFound
	}
	for id, existing := range f.upstreams {
		if id != upstream.ID && existing.Name == upstream.Name {
			return store.ErrDuplicate
		}
	}
	f.upstreams[upstream.ID] = upstream
	return nil
}

func (f *fakeAdminStore) DeleteUpstream(_ context.Context, id uint64) error {
	if _, ok := f.upstreams[id]; !ok {
		return store.ErrNotFound
	}
	for _, model := range f.models {
		if model.UpstreamID == id {
			return store.ErrUpstreamInUse
		}
	}
	delete(f.upstreams, id)
	return nil
}

func (f *fakeAdminStore) ListModels(context.Context) ([]store.AIModel, error) {
	ids := make([]uint64, 0, len(f.models))
	for id := range f.models {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	result := make([]store.AIModel, 0, len(ids))
	for _, id := range ids {
		result = append(result, f.models[id])
	}
	return result, nil
}

func (f *fakeAdminStore) GetModel(_ context.Context, id uint64) (store.AIModel, error) {
	model, ok := f.models[id]
	if !ok {
		return store.AIModel{}, store.ErrNotFound
	}
	return model, nil
}

func (f *fakeAdminStore) CreateModel(_ context.Context, model store.AIModel) (uint64, error) {
	for _, existing := range f.models {
		if existing.ModelCode == model.ModelCode {
			return 0, store.ErrDuplicate
		}
	}
	f.nextModelID++
	model.ID = f.nextModelID
	f.models[model.ID] = model
	return model.ID, nil
}

func (f *fakeAdminStore) UpdateModel(_ context.Context, model store.AIModel) error {
	if _, ok := f.models[model.ID]; !ok {
		return store.ErrNotFound
	}
	for id, existing := range f.models {
		if id != model.ID && existing.ModelCode == model.ModelCode {
			return store.ErrDuplicate
		}
	}
	f.models[model.ID] = model
	return nil
}

func (f *fakeAdminStore) DeleteModel(_ context.Context, id uint64) error {
	if _, ok := f.models[id]; !ok {
		return store.ErrNotFound
	}
	delete(f.models, id)
	return nil
}

type fakeReloader struct {
	calls int
	err   error
}

func (f *fakeReloader) Reload(context.Context) error {
	f.calls++
	return f.err
}

func newAdminTestHandler(t *testing.T, adminStore AdminStore, reloader ConfigReloader) http.Handler {
	t.Helper()
	return newAdminTestHandlerWithAuth(t, adminStore, reloader, newTestAuthService(t))
}

func newAdminTestHandlerWithAuth(t *testing.T, adminStore AdminStore, reloader ConfigReloader, service *auth.Service) http.Handler {
	t.Helper()

	modelRouter, err := router.New(nil)
	if err != nil {
		t.Fatalf("创建空 Router 失败: %v", err)
	}
	return NewHandler(Dependencies{
		Logger:             discardLogger(),
		AuthService:        service,
		AdminAuthenticator: auth.New(testAdminAPIKey),
		ModelRouter:        modelRouter,
		AdminStore:         adminStore,
		ConfigReloader:     reloader,
	})
}

func doAdminRequest(t *testing.T, handler http.Handler, method, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAdminRequiresSeparateKey(t *testing.T) {
	adminStore := newFakeAdminStore()
	handler := newAdminTestHandler(t, adminStore, &fakeReloader{})

	cases := []struct {
		name       string
		key        string
		wantStatus int
	}{
		{name: "没有凭证", key: "", wantStatus: http.StatusUnauthorized},
		{name: "无效凭证", key: "client-key", wantStatus: http.StatusUnauthorized},
		{name: "普通用户 Token 不能访问管理接口", key: testClientToken, wantStatus: http.StatusForbidden},
		{name: "管理 Key", key: testAdminAPIKey, wantStatus: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAdminRequest(t, handler, http.MethodGet, "/admin/upstreams", tc.key, "")
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestAdminUpstreamAndModelLifecycle(t *testing.T) {
	const secretKey = "upstream-secret-key"
	adminStore := newFakeAdminStore()
	reloader := &fakeReloader{}
	handler := newAdminTestHandler(t, adminStore, reloader)

	// 创建上游
	rec := doAdminRequest(t, handler, http.MethodPost, "/admin/upstreams", testAdminAPIKey, `{
		"name": "deepseek",
		"protocol": "openai",
		"base_url": "https://api.deepseek.com/",
		"api_key": "upstream-secret-key",
		"enabled": true
	}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建上游状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretKey) {
		t.Fatal("创建上游响应中绝不能包含 api_key")
	}
	if !strings.Contains(rec.Body.String(), `"has_api_key":true`) {
		t.Fatalf("创建上游响应应返回 has_api_key=true: %s", rec.Body.String())
	}
	if got := adminStore.upstreams[1].APIKey; got != secretKey {
		t.Fatalf("数据库中的 api_key = %q，期望保存原值", got)
	}
	if got := adminStore.upstreams[1].BaseURL; got != "https://api.deepseek.com" {
		t.Fatalf("base_url 应被规范化去掉末尾斜杠，实际 = %q", got)
	}
	if reloader.calls != 1 {
		t.Fatalf("创建上游后 Reload 调用次数 = %d，期望 1", reloader.calls)
	}

	// 创建模型
	rec = doAdminRequest(t, handler, http.MethodPost, "/admin/models", testAdminAPIKey, `{
		"model_code": "deepseek-flash",
		"upstream_id": 1
	}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建模型状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"model_code":"deepseek-flash"`) {
		t.Fatalf("创建模型响应缺少 model_code: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"upstream_model":"deepseek-flash"`) {
		t.Fatalf("创建模型响应缺少 upstream_model 默认值: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"enabled"`) {
		t.Fatalf("创建模型响应缺少 status=enabled: %s", rec.Body.String())
	}
	if got := adminStore.models[1].UpstreamModel; got != "deepseek-flash" {
		t.Fatalf("未传 upstream_model 时应默认等于 model_code，实际 = %q", got)
	}
	if reloader.calls != 2 {
		t.Fatalf("创建模型后 Reload 调用次数 = %d，期望 2", reloader.calls)
	}

	// 列表接口
	rec = doAdminRequest(t, handler, http.MethodGet, "/admin/models", testAdminAPIKey, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"model_code":"deepseek-flash"`) {
		t.Fatalf("模型列表响应异常: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// PATCH 上游只改名称：未传 api_key 时必须保留旧 Key
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/upstreams/1", testAdminAPIKey, `{"name":"deepseek-main"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("更新上游状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretKey) {
		t.Fatal("更新上游响应中绝不能包含 api_key")
	}
	if got := adminStore.upstreams[1]; got.Name != "deepseek-main" || got.APIKey != secretKey {
		t.Fatalf("更新上游后名称或 Key 不符合预期: %+v", got)
	}
	if reloader.calls != 3 {
		t.Fatalf("更新上游后 Reload 调用次数 = %d，期望 3", reloader.calls)
	}

	// 禁用模型
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/models/1", testAdminAPIKey, `{"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("更新模型状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"disabled"`) {
		t.Fatalf("禁用模型响应缺少 status=disabled: %s", rec.Body.String())
	}
	if adminStore.models[1].Enabled {
		t.Fatal("模型应已被禁用")
	}

	// 删除模型和上游
	rec = doAdminRequest(t, handler, http.MethodDelete, "/admin/models/1", testAdminAPIKey, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("删除模型状态码 = %d，期望 204，响应体: %s", rec.Code, rec.Body.String())
	}
	rec = doAdminRequest(t, handler, http.MethodDelete, "/admin/upstreams/1", testAdminAPIKey, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("删除上游状态码 = %d，期望 204，响应体: %s", rec.Code, rec.Body.String())
	}
	if len(adminStore.upstreams) != 0 || len(adminStore.models) != 0 {
		t.Fatal("删除后 fake store 应为空")
	}
}

func TestAdminValidationAndConflicts(t *testing.T) {
	adminStore := newFakeAdminStore()
	upstream := adminStore.addUpstream(store.AIUpstream{
		Name:     "deepseek",
		Protocol: "openai",
		BaseURL:  "https://api.deepseek.com",
		APIKey:   "secret",
		Enabled:  true,
	})
	adminStore.nextModelID++
	adminStore.models[1] = store.AIModel{
		ModelCode:  "deepseek-flash",
		UpstreamID: upstream.ID,
		Enabled:    true,
	}

	reloader := &fakeReloader{}
	handler := newAdminTestHandler(t, adminStore, reloader)

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{
			name:       "创建上游缺少 api_key",
			method:     http.MethodPost,
			path:       "/admin/upstreams",
			body:       `{"name":"x","protocol":"openai","base_url":"https://example.com"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "不支持的 protocol",
			method:     http.MethodPost,
			path:       "/admin/upstreams",
			body:       `{"name":"x","protocol":"anthropic","base_url":"https://example.com","api_key":"k"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "非法 base_url",
			method:     http.MethodPost,
			path:       "/admin/upstreams",
			body:       `{"name":"x","base_url":"not-a-url","api_key":"k"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "重复的上游名称",
			method:     http.MethodPost,
			path:       "/admin/upstreams",
			body:       `{"name":"deepseek","base_url":"https://example.com","api_key":"k"}`,
			wantStatus: http.StatusConflict,
		},
		{
			name:       "模型引用不存在的上游",
			method:     http.MethodPost,
			path:       "/admin/models",
			body:       `{"model_code":"x","upstream_id":999}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "模型缺少 model_code",
			method:     http.MethodPost,
			path:       "/admin/models",
			body:       `{"upstream_id":1}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "重复的模型代号",
			method:     http.MethodPost,
			path:       "/admin/models",
			body:       `{"model_code":"deepseek-flash","upstream_id":1}`,
			wantStatus: http.StatusConflict,
		},
		{
			name:       "仍有启用模型时不能禁用上游",
			method:     http.MethodPatch,
			path:       "/admin/upstreams/1",
			body:       `{"enabled":false}`,
			wantStatus: http.StatusConflict,
		},
		{
			name:       "仍有模型引用时不能删除上游",
			method:     http.MethodDelete,
			path:       "/admin/upstreams/1",
			body:       "",
			wantStatus: http.StatusConflict,
		},
		{
			name:       "PATCH 没有字段",
			method:     http.MethodPatch,
			path:       "/admin/models/1",
			body:       `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "不存在的模型",
			method:     http.MethodDelete,
			path:       "/admin/models/999",
			body:       "",
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doAdminRequest(t, handler, tc.method, tc.path, testAdminAPIKey, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d，响应体: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}

	if reloader.calls != 0 {
		t.Fatalf("校验失败的请求不应触发 Reload，实际调用 %d 次", reloader.calls)
	}
	if len(adminStore.upstreams) != 1 || len(adminStore.models) != 1 {
		t.Fatal("校验失败的请求不应修改存储中的数据")
	}
}

func TestAdminReloadFailureReturnsServerError(t *testing.T) {
	adminStore := newFakeAdminStore()
	reloader := &fakeReloader{err: errors.New("mock reload failure")}
	handler := newAdminTestHandler(t, adminStore, reloader)

	rec := doAdminRequest(t, handler, http.MethodPost, "/admin/upstreams", testAdminAPIKey,
		`{"name":"x","base_url":"https://example.com","api_key":"k"}`)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 500，响应体: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "reload failed") {
		t.Fatalf("500 响应应说明 Reload 失败: %s", rec.Body.String())
	}
	if len(adminStore.upstreams) != 1 {
		t.Fatal("数据库记录应已写入，即使 Reload 失败")
	}
}

func TestAdminModelUpstreamModelMapping(t *testing.T) {
	adminStore := newFakeAdminStore()
	adminStore.addUpstream(store.AIUpstream{
		Name:     "openai",
		Protocol: "openai",
		BaseURL:  "https://api.openai.com/v1",
		APIKey:   "secret",
		Enabled:  true,
	})
	reloader := &fakeReloader{}
	handler := newAdminTestHandler(t, adminStore, reloader)

	// 显式配置客户端模型代号到上游模型名的映射。
	rec := doAdminRequest(t, handler, http.MethodPost, "/admin/models", testAdminAPIKey,
		`{"model_code":"promo-gpt","upstream_model":"gpt-4o-mini","upstream_id":1}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建映射模型状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"upstream_model":"gpt-4o-mini"`) {
		t.Fatalf("创建响应缺少 upstream_model: %s", rec.Body.String())
	}
	if got := adminStore.models[1].UpstreamModel; got != "gpt-4o-mini" {
		t.Fatalf("保存的 upstream_model = %q，期望 gpt-4o-mini", got)
	}

	// 同一个上游模型可以被多个客户端模型代号复用。
	rec = doAdminRequest(t, handler, http.MethodPost, "/admin/models", testAdminAPIKey,
		`{"model_code":"promo-gpt-2","upstream_model":"gpt-4o-mini","upstream_id":1}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("复用上游模型创建状态码 = %d，期望 201，响应体: %s", rec.Code, rec.Body.String())
	}

	// PATCH 可以单独修改 upstream_model。
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/models/1", testAdminAPIKey,
		`{"upstream_model":"gpt-4o"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("更新 upstream_model 状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	if got := adminStore.models[1].UpstreamModel; got != "gpt-4o" {
		t.Fatalf("更新后的 upstream_model = %q，期望 gpt-4o", got)
	}

	// 更新时不允许把 upstream_model 改成空白；不传才表示保留原值。
	rec = doAdminRequest(t, handler, http.MethodPatch, "/admin/models/1", testAdminAPIKey,
		`{"upstream_model":"   "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 upstream_model 状态码 = %d，期望 400，响应体: %s", rec.Code, rec.Body.String())
	}
	if got := adminStore.models[1].UpstreamModel; got != "gpt-4o" {
		t.Fatalf("校验失败不应修改 upstream_model，实际 = %q", got)
	}

	// 列表响应包含映射字段。
	rec = doAdminRequest(t, handler, http.MethodGet, "/admin/models", testAdminAPIKey, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"upstream_model":"gpt-4o-mini"`) {
		t.Fatalf("模型列表响应缺少 upstream_model: code=%d body=%s", rec.Code, rec.Body.String())
	}
}
