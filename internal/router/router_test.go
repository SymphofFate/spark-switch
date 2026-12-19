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

	r, err := New(
		map[string]string{
			"deepseek-flash": "deepseek",
			"other-model":    "other",
		},
		map[string]provider.ChatProvider{
			"deepseek": deepseek,
			"other":    other,
		},
	)
	if err != nil {
		t.Fatalf("New() 返回错误: %v", err)
	}

	got, err := r.Resolve("deepseek-flash")
	if err != nil {
		t.Fatalf("Resolve() 返回错误: %v", err)
	}
	if got != provider.ChatProvider(deepseek) {
		t.Fatal("deepseek-flash 没有路由到 deepseek 实现")
	}

	got, err = r.Resolve("other-model")
	if err != nil {
		t.Fatalf("Resolve() 返回错误: %v", err)
	}
	if got != provider.ChatProvider(other) {
		t.Fatal("other-model 没有路由到 other 实现")
	}

	if _, err := r.Resolve("missing-model"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("未知模型错误 = %v，期望 ErrModelNotFound", err)
	}

	wantModels := []string{"deepseek-flash", "other-model"}
	if gotModels := r.Models(); !reflect.DeepEqual(gotModels, wantModels) {
		t.Fatalf("Models() = %#v，期望 %#v", gotModels, wantModels)
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	upstream := &stubProvider{name: "upstream"}

	t.Run("引用未注册的上游", func(t *testing.T) {
		_, err := New(
			map[string]string{"deepseek-flash": "missing"},
			map[string]provider.ChatProvider{"deepseek": upstream},
		)
		if err == nil {
			t.Fatal("引用未注册的上游时期望返回错误")
		}
	})

	t.Run("上游实现为 nil", func(t *testing.T) {
		_, err := New(
			map[string]string{"deepseek-flash": "deepseek"},
			map[string]provider.ChatProvider{"deepseek": nil},
		)
		if err == nil {
			t.Fatal("上游实现为 nil 时期望返回错误")
		}
	})

	t.Run("模型名为空白", func(t *testing.T) {
		_, err := New(
			map[string]string{"   ": "deepseek"},
			map[string]provider.ChatProvider{"deepseek": upstream},
		)
		if err == nil {
			t.Fatal("模型名称为空白时期望返回错误")
		}
	})
}

func TestRouterReplace(t *testing.T) {
	// 空路由是合法的：服务可以先启动，再通过管理接口配置模型。
	r, err := New(nil, nil)
	if err != nil {
		t.Fatalf("New() 空路由返回错误: %v", err)
	}
	if _, err := r.Resolve("model-a"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("空路由 Resolve 错误 = %v，期望 ErrModelNotFound", err)
	}

	first := &stubProvider{name: "first"}
	if err := r.Replace(
		map[string]string{"model-a": "first"},
		map[string]provider.ChatProvider{"first": first},
	); err != nil {
		t.Fatalf("Replace() 返回错误: %v", err)
	}
	got, err := r.Resolve("model-a")
	if err != nil || got != provider.ChatProvider(first) {
		t.Fatalf("Replace 后 Resolve = %v, %v，期望 first", got, err)
	}

	// 新配置校验失败时，旧路由必须保持不变。
	second := &stubProvider{name: "second"}
	if err := r.Replace(
		map[string]string{"model-b": "missing"},
		map[string]provider.ChatProvider{"second": second},
	); err == nil {
		t.Fatal("引用未注册上游的 Replace 期望返回错误")
	}
	if got, err := r.Resolve("model-a"); err != nil || got != provider.ChatProvider(first) {
		t.Fatalf("失败的 Replace 不应丢掉旧路由，实际 = %v, %v", got, err)
	}

	// 空路由的替换应允许，立即生效。
	if err := r.Replace(nil, nil); err != nil {
		t.Fatalf("Replace() 空路由返回错误: %v", err)
	}
	if _, err := r.Resolve("model-a"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("清空路由后 Resolve 错误 = %v，期望 ErrModelNotFound", err)
	}
}
