// Package router 负责把客户端请求中的模型名称路由到对应的上游实现。
//
// 路由表在启动时由数据库的 ai_models 表加载（model_code -> upstream），
// 再构建成 Router；Router 本身不关心配置来源，HTTP handler 也不需要改。
package router

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/SymphofFate/spark-switch/internal/provider"
)

// ErrModelNotFound 表示请求的模型没有配置路由。
// 上层可以用 errors.Is 判断后向调用方返回“模型不支持”的错误。
var ErrModelNotFound = errors.New("model not found")

// Router 保存“模型名 -> 上游实现”的映射。
//
// 构造完成后 map 不再修改，因此可以被多个 HTTP 请求 goroutine 并发读取，
// 不需要加锁。以后要支持运行时热更新路由，应替换整个 Router 或引入锁/原子指针。
type Router struct {
	routes map[string]provider.ChatProvider
}

// New 根据“模型 -> 上游名称”的路由表和“上游名称 -> 上游实现”的注册表构造 Router。
//
// 例如：
//
//	routes    = {"deepseek-flash": "deepseek"}
//	providers = {"deepseek": deepseekClient}
//
// 路由引用了未注册的上游，或者实现为 nil 时，构造立即失败（启动期 fail fast），
// 避免服务启动后直到收到请求才发现路由配置错误。
func New(routes map[string]string, providers map[string]provider.ChatProvider) (*Router, error) {
	if len(routes) == 0 {
		return nil, errors.New("模型路由不能为空")
	}

	resolved := make(map[string]provider.ChatProvider, len(routes))
	for model, providerName := range routes {
		if strings.TrimSpace(model) == "" {
			return nil, errors.New("模型名不能为空")
		}

		upstream, ok := providers[providerName]
		if !ok {
			return nil, fmt.Errorf("模型 %q 指定的上游 %q 未注册", model, providerName)
		}
		if upstream == nil {
			return nil, fmt.Errorf("模型 %q 指定的上游 %q 实现为 nil", model, providerName)
		}
		resolved[model] = upstream
	}

	return &Router{routes: resolved}, nil
}

// Resolve 返回模型对应的上游实现。
// 模型未配置时返回的错误包装了 ErrModelNotFound，调用方可以用 errors.Is 判断。
func (r *Router) Resolve(model string) (provider.ChatProvider, error) {
	if r != nil {
		if upstream, ok := r.routes[model]; ok {
			return upstream, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrModelNotFound, model)
}

// Models 返回当前已配置的模型名（按字典序排序），用于启动日志和排查问题。
func (r *Router) Models() []string {
	if r == nil {
		return nil
	}
	models := make([]string, 0, len(r.routes))
	for model := range r.routes {
		models = append(models, model)
	}
	sort.Strings(models)
	return models
}
