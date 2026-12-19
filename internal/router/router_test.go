package router

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/SymphofFate/spark-switch/internal/provider"
)

// stubProvider 是测试用的上游实现，只需要区分不同实例即可。
type stubProvider struct {
	name string
}

func (s *stubProvider) ChatCompletions(_ context.Context, _ []byte) (*http.Response, error) {
	return nil, nil
}

func TestRouterResolve(t *testing.T) {
	deepseek := &stubProvider{name: "deepseek"}
	other := &stubProvider{name: "other"}

	r, err := New(map[string]Target{
		"deepseek-flash": {Provider: deepseek, UpstreamModel: "deepseek-chat"},
		"promo-model":    {Provider: deepseek, UpstreamModel: "deepseek-chat"},
		"other-model":    {Provider: other, UpstreamModel: "other-real-model"},
	})
	if err != nil {
		t.Fatalf("New() 返回错误: %v", err)
	}

	got, err := r.Resolve("deepseek-flash")
	if err != nil {
		t.Fatalf("Resolve() 返回错误: %v", err)
	}
	if got.Provider != provider.ChatProvider(deepseek) {
		t.Fatal("deepseek-flash 没有路由到 deepseek 实现")
	}
	if got.UpstreamModel != "deepseek-chat" {
		t.Fatalf("deepseek-flash 的上游模型名 = %q，期望 deepseek-chat", got.UpstreamModel)
	}

	// 多个客户端模型代号可以映射到同一个上游模型。
	got, err = r.Resolve("promo-model")
	if err != nil {
		t.Fatalf("Resolve(promo-model) 返回错误: %v", err)
	}
	if got.Provider != provider.ChatProvider(deepseek) || got.UpstreamModel != "deepseek-chat" {
		t.Fatalf("promo-model 路由结果 = %+v，期望共享 deepseek 上游与 deepseek-chat 模型", got)
	}

	got, err = r.Resolve("other-model")
	if err != nil {
		t.Fatalf("Resolve() 返回错误: %v", err)
	}
	if got.Provider != provider.ChatProvider(other) || got.UpstreamModel != "other-real-model" {
		t.Fatalf("other-model 路由结果 = %+v", got)
	}

	if _, err := r.Resolve("missing-model"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("未知模型错误 = %v，期望 ErrModelNotFound", err)
	}

	wantModels := []string{"deepseek-flash", "other-model", "promo-model"}
	if gotModels := r.Models(); !reflect.DeepEqual(gotModels, wantModels) {
		t.Fatalf("Models() = %#v，期望 %#v", gotModels, wantModels)
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	upstream := &stubProvider{name: "upstream"}

	t.Run("上游实现为 nil", func(t *testing.T) {
		_, err := New(map[string]Target{
			"deepseek-flash": {Provider: nil, UpstreamModel: "deepseek-chat"},
		})
		if err == nil {
			t.Fatal("上游实现为 nil 时期望返回错误")
		}
	})

	t.Run("上游模型名为空", func(t *testing.T) {
		_, err := New(map[string]Target{
			"deepseek-flash": {Provider: upstream, UpstreamModel: "   "},
		})
		if err == nil {
			t.Fatal("上游模型名为空时期望返回错误")
		}
	})

	t.Run("模型代号为空", func(t *testing.T) {
		_, err := New(map[string]Target{
			"   ": {Provider: upstream, UpstreamModel: "deepseek-chat"},
		})
		if err == nil {
			t.Fatal("模型代号为空白时期望返回错误")
		}
	})
}

func TestRouterReplace(t *testing.T) {
	// 空路由是合法的：服务可以先启动，再通过管理接口配置模型。
	r, err := New(nil)
	if err != nil {
		t.Fatalf("New() 空路由返回错误: %v", err)
	}
	if _, err := r.Resolve("model-a"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("空路由 Resolve 错误 = %v，期望 ErrModelNotFound", err)
	}

	first := &stubProvider{name: "first"}
	if err := r.Replace(map[string]Target{
		"model-a": {Provider: first, UpstreamModel: "real-a"},
	}); err != nil {
		t.Fatalf("Replace() 返回错误: %v", err)
	}
	got, err := r.Resolve("model-a")
	if err != nil || got.Provider != provider.ChatProvider(first) || got.UpstreamModel != "real-a" {
		t.Fatalf("Replace 后 Resolve = %+v, %v，期望 first/real-a", got, err)
	}

	// 新配置校验失败时，旧路由必须保持不变。
	if err := r.Replace(map[string]Target{
		"model-b": {Provider: nil, UpstreamModel: "real-b"},
	}); err == nil {
		t.Fatal("Provider 为 nil 的 Replace 期望返回错误")
	}
	if got, err := r.Resolve("model-a"); err != nil || got.Provider != provider.ChatProvider(first) {
		t.Fatalf("失败的 Replace 不应丢掉旧路由，实际 = %+v, %v", got, err)
	}

	// 空路由的替换应允许，立即生效。
	if err := r.Replace(nil); err != nil {
		t.Fatalf("Replace() 空路由返回错误: %v", err)
	}
	if _, err := r.Resolve("model-a"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("清空路由后 Resolve 错误 = %v，期望 ErrModelNotFound", err)
	}
}
