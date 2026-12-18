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

func TestParseModelRoutes(t *testing.T) {
	t.Run("合法配置（带空白）", func(t *testing.T) {
		routes, err := ParseModelRoutes(" deepseek-flash = deepseek , deepseek-v4-pro=deepseek ")
		if err != nil {
			t.Fatalf("ParseModelRoutes() 返回错误: %v", err)
		}
		want := map[string]string{
			"deepseek-flash":  "deepseek",
			"deepseek-v4-pro": "deepseek",
		}
		if !reflect.DeepEqual(routes, want) {
			t.Fatalf("routes = %#v，期望 %#v", routes, want)
		}
	})

	invalidCases := []struct {
		name string
		spec string
	}{
		{name: "空字符串", spec: ""},
		{name: "只有逗号", spec: " , "},
		{name: "缺少等号", spec: "deepseek-flash"},
		{name: "模型名称为空", spec: "=deepseek"},
		{name: "上游名称为空", spec: "deepseek-flash="},
		{name: "重复配置模型", spec: "deepseek-flash=deepseek,deepseek-flash=other"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseModelRoutes(tc.spec); err == nil {
				t.Fatalf("ParseModelRoutes(%q) 期望返回错误，实际成功", tc.spec)
			}
		})
	}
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

	t.Run("空路由", func(t *testing.T) {
		if _, err := New(nil, map[string]provider.ChatProvider{"deepseek": upstream}); err == nil {
			t.Fatal("空路由期望返回错误")
		}
	})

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
			t.Fatal("模型名为空白时期望返回错误")
		}
	})
}
