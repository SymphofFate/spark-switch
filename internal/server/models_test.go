package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/store"
)

func TestAvailableModelsGroupedByUpstream(t *testing.T) {
	adminStore := newFakeAdminStore()
	deepseek := adminStore.addUpstream(store.AIUpstream{
		Name: "deepseek", Protocol: "openai", BaseURL: "https://api.deepseek.com", APIKey: "secret-deepseek", Enabled: true,
	})
	disabledUpstream := adminStore.addUpstream(store.AIUpstream{
		Name: "disabled", Protocol: "openai", BaseURL: "https://disabled.example.com", APIKey: "secret-disabled", Enabled: false,
	})
	openai := adminStore.addUpstream(store.AIUpstream{
		Name: "openai", Protocol: "openai", BaseURL: "https://api.openai.com/v1", APIKey: "secret-openai", Enabled: true,
	})
	emptyUpstream := adminStore.addUpstream(store.AIUpstream{
		Name: "empty", Protocol: "openai", BaseURL: "https://empty.example.com", APIKey: "secret-empty", Enabled: true,
	})

	adminStore.models[1] = store.AIModel{
		ID: 1, ModelCode: "deepseek-flash", UpstreamModel: "deepseek-chat", UpstreamID: deepseek.ID, Enabled: true,
	}
	adminStore.models[2] = store.AIModel{
		ID: 2, ModelCode: "deepseek-disabled", UpstreamModel: "deepseek-chat", UpstreamID: deepseek.ID, Enabled: false,
	}
	adminStore.models[3] = store.AIModel{
		ID: 3, ModelCode: "gpt-4o-mini", UpstreamModel: "gpt-4o-mini", UpstreamID: openai.ID, Enabled: true,
	}
	adminStore.models[4] = store.AIModel{
		ID: 4, ModelCode: "model-of-disabled-upstream", UpstreamModel: "gpt-4o-mini", UpstreamID: disabledUpstream.ID, Enabled: true,
	}
	adminStore.models[5] = store.AIModel{
		ID: 5, ModelCode: "disabled-model-of-empty-upstream", UpstreamModel: "x", UpstreamID: emptyUpstream.ID, Enabled: false,
	}
	adminStore.nextModelID = 5

	handler := NewHandler(Dependencies{
		Logger:        discardLogger(),
		Authenticator: auth.New(testClientAPIKey),
		ModelRouter:   newTestRouter(t),
		AdminStore:    adminStore,
	})

	// 没有客户端 Key 不能访问。
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 Key 状态码 = %d，期望 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+testClientAPIKey)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，响应体: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}

	var body availableModelsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v", err)
	}
	if len(body.Upstreams) != 2 {
		t.Fatalf("分组数 = %d，期望 2，响应体: %s", len(body.Upstreams), rec.Body.String())
	}
	if body.Upstreams[0].Name != "deepseek" || body.Upstreams[1].Name != "openai" {
		t.Fatalf("分组顺序/名称不符合预期: %+v", body.Upstreams)
	}
	if len(body.Upstreams[0].Models) != 1 || body.Upstreams[0].Models[0].ModelCode != "deepseek-flash" {
		t.Fatalf("deepseek 分组模型不符合预期: %+v", body.Upstreams[0].Models)
	}
	if body.Upstreams[0].Models[0].UpstreamModel != "deepseek-chat" {
		t.Fatalf("deepseek-flash 的 upstream_model = %q", body.Upstreams[0].Models[0].UpstreamModel)
	}
	if body.Upstreams[1].Models[0].ModelCode != "gpt-4o-mini" {
		t.Fatalf("openai 分组模型不符合预期: %+v", body.Upstreams[1].Models)
	}

	// 管理字段不能出现在客户端可用模型列表中。
	for _, secret := range []string{"secret-deepseek", "secret-openai", "https://api.deepseek.com", "https://api.openai.com/v1"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("响应不应暴露 %q: %s", secret, rec.Body.String())
		}
	}
}

func TestAvailableModelsEmpty(t *testing.T) {
	adminStore := newFakeAdminStore()
	adminStore.addUpstream(store.AIUpstream{
		Name: "empty", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true,
	})

	handler := NewHandler(Dependencies{
		Logger:        discardLogger(),
		Authenticator: auth.New(testClientAPIKey),
		ModelRouter:   newTestRouter(t),
		AdminStore:    adminStore,
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+testClientAPIKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) != `{"upstreams":[]}` {
		t.Fatalf("空列表响应 = %s，期望 {\"upstreams\":[]}", rec.Body.String())
	}
}
