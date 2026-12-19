package aiconfig

import (
	"context"
	"errors"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/store"
)

type fakeStore struct {
	cfg store.AIConfig
	err error
}

func (f *fakeStore) LoadAIConfig(context.Context) (store.AIConfig, error) {
	return f.cfg, f.err
}

func testConfig(modelCodes ...string) store.AIConfig {
	cfg := store.AIConfig{
		Upstreams: []store.AIUpstream{
			{
				ID:       1,
				Name:     "deepseek",
				Protocol: "openai",
				BaseURL:  "https://api.deepseek.com",
				APIKey:   "test-upstream-key",
			},
		},
	}
	for _, code := range modelCodes {
		cfg.Models = append(cfg.Models, store.AIModel{
			ModelCode:     code,
			UpstreamModel: code,
			UpstreamID:    1,
		})
	}
	return cfg
}

func TestManagerInitialEmptyConfig(t *testing.T) {
	loader := &fakeStore{}
	manager, err := NewManager(context.Background(), loader)
	if err != nil {
		t.Fatalf("NewManager() 返回错误: %v", err)
	}
	if models := manager.Router().Models(); len(models) != 0 {
		t.Fatalf("空配置的模型列表 = %v，期望为空", models)
	}
	if _, err := manager.Router().Resolve("deepseek-flash"); !errors.Is(err, router.ErrModelNotFound) {
		t.Fatalf("空配置 Resolve 错误 = %v，期望 ErrModelNotFound", err)
	}
}

func TestManagerReloadSwapsRoutes(t *testing.T) {
	loader := &fakeStore{cfg: testConfig("model-a")}
	manager, err := NewManager(context.Background(), loader)
	if err != nil {
		t.Fatalf("NewManager() 返回错误: %v", err)
	}

	initialRouter := manager.Router()
	if initialRouter == nil {
		t.Fatal("Router() 不应返回 nil")
	}
	if _, err := initialRouter.Resolve("model-a"); err != nil {
		t.Fatalf("初始模型 model-a 未加载: %v", err)
	}

	// 增加 model-b 后 Reload，路由应立即生效。
	loader.cfg = testConfig("model-a", "model-b")
	if err := manager.Reload(context.Background()); err != nil {
		t.Fatalf("Reload() 返回错误: %v", err)
	}
	if got := manager.Router().Models(); len(got) != 2 {
		t.Fatalf("Reload 后模型列表 = %v，期望包含两个模型", got)
	}
	if manager.Router() != initialRouter {
		t.Fatal("Router 指针应保持不变，由 Replace 更新内部路由表")
	}
	if _, err := initialRouter.Resolve("model-b"); err != nil {
		t.Fatalf("Reload 后 model-b 未生效: %v", err)
	}

	// 无效配置不能让旧路由失效。
	loader.cfg = store.AIConfig{
		Upstreams: []store.AIUpstream{{ID: 1, Name: "bad", Protocol: "unsupported", BaseURL: "http://127.0.0.1:1", APIKey: "k"}},
		Models:    []store.AIModel{{ModelCode: "bad-model", UpstreamModel: "bad-real-model", UpstreamID: 1}},
	}
	if err := manager.Reload(context.Background()); err == nil {
		t.Fatal("不支持的 protocol 时 Reload 期望返回错误")
	}
	if _, err := initialRouter.Resolve("model-a"); err != nil {
		t.Fatalf("失败的 Reload 不应丢掉旧路由: %v", err)
	}
	if _, err := initialRouter.Resolve("bad-model"); !errors.Is(err, router.ErrModelNotFound) {
		t.Fatalf("失败的 Reload 不应加载新路由，错误 = %v", err)
	}

	// 删除所有模型后仍应允许成功（路由表变为空）。
	loader.cfg = testConfig()
	if err := manager.Reload(context.Background()); err != nil {
		t.Fatalf("清空模型时 Reload() 返回错误: %v", err)
	}
	if _, err := initialRouter.Resolve("model-a"); !errors.Is(err, router.ErrModelNotFound) {
		t.Fatalf("清空模型后 Resolve 错误 = %v，期望 ErrModelNotFound", err)
	}
}

func TestManagerNewFailsWhenLoadFails(t *testing.T) {
	loader := &fakeStore{err: errors.New("database down")}
	if _, err := NewManager(context.Background(), loader); err == nil {
		t.Fatal("数据库加载失败时 NewManager 期望返回错误")
	}
}

func TestManagerMapsModelAliases(t *testing.T) {
	cfg := testConfig()
	cfg.Models = []store.AIModel{
		{ModelCode: "promo-a", UpstreamModel: "real-model", UpstreamID: 1},
		{ModelCode: "promo-b", UpstreamModel: "real-model", UpstreamID: 1},
	}
	loader := &fakeStore{cfg: cfg}
	manager, err := NewManager(context.Background(), loader)
	if err != nil {
		t.Fatalf("NewManager() 返回错误: %v", err)
	}

	// 两个客户端模型代号映射到同一个上游模型名。
	for _, code := range []string{"promo-a", "promo-b"} {
		target, err := manager.Router().Resolve(code)
		if err != nil {
			t.Fatalf("Resolve(%s) 返回错误: %v", code, err)
		}
		if target.UpstreamModel != "real-model" {
			t.Fatalf("%s 的上游模型名 = %q，期望 real-model", code, target.UpstreamModel)
		}
		if target.Provider == nil {
			t.Fatalf("%s 没有关联 provider", code)
		}
	}

	// 缺失 upstream_model 的配置不能重载成功，旧路由应继续有效。
	loader.cfg.Models = []store.AIModel{{ModelCode: "broken", UpstreamModel: "", UpstreamID: 1}}
	if err := manager.Reload(context.Background()); err == nil {
		t.Fatal("缺失 upstream_model 时 Reload 期望返回错误")
	}
	if _, err := manager.Router().Resolve("promo-a"); err != nil {
		t.Fatalf("失败的 Reload 不应丢掉旧路由: %v", err)
	}
}
