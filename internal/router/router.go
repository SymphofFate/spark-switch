// Package router 负责把客户端请求中的模型名称路由到对应的上游实现。
//
// 当前阶段没有数据库，路由表来自环境变量 SPARK_MODEL_ROUTES；
// 以后引入渠道表后，可以把数据库加载结果交给同一个 Router，HTTP handler 不用改。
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

// ParseModelRoutes 解析环境变量里的模型路由配置。
//
// 格式为逗号分隔的 model=provider，例如：
//
//	deepseek-flash=deepseek,deepseek-v4-pro=deepseek
//
// 规则：
//   - 模型名和上游名都不能为空，首尾空白会被去掉；
//   - 同一个模型不能重复配置；
//   - 至少需要一条有效路由。
func ParseModelRoutes(spec string) (map[string]string, error) {
	routes := make(map[string]string)

	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		parts := strings.SplitN(item, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("无效的模型路由 %q，格式应为 model=provider", item)
		}

		model := strings.TrimSpace(parts[0])
		providerName := strings.TrimSpace(parts[1])
		if model == "" || providerName == "" {
			return nil, fmt.Errorf("无效的模型路由 %q，模型名和上游名都不能为空", item)
		}
		if _, exists := routes[model]; exists {
			return nil, fmt.Errorf("模型 %q 被重复配置", model)
		}
		routes[model] = providerName
	}

	if len(routes) == 0 {
		return nil, errors.New("模型路由不能为空")
	}
	return routes, nil
}
