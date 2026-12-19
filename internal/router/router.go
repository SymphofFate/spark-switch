// Package router 负责把客户端请求中的模型代号路由到上游实现，并记录实际发往上游的模型名。
//
// 路由表在启动时由数据库的 ai_models 表加载（model_code -> provider + upstream_model），
// 也可以通过 Replace 在运行时原子替换；HTTP handler 不需要关心配置来源或更新时机。
package router

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/SymphofFate/spark-switch/internal/provider"
)

// ErrModelNotFound 表示请求的模型没有配置路由。
// 上层可以用 errors.Is 判断后向调用方返回“模型不支持”的错误。
var ErrModelNotFound = errors.New("model not found")

// Target 是一条模型路由解析后的结果。
//
// Provider 负责实际请求上游；UpstreamModel 是转发前写回请求体 model 字段的
// 上游模型名。通过它可以把多个客户端模型代号映射到同一个上游模型。
type Target struct {
	Provider      provider.ChatProvider
	UpstreamModel string
}

// Router 保存“模型代号 -> 上游实现 + 上游模型名”的映射。
//
// routes 由 sync.RWMutex 保护：Resolve 可以被大量请求 goroutine 并发调用，
// 管理接口触发配置重载时通过 Replace 原子替换整张路由表。
type Router struct {
	mu     sync.RWMutex
	routes map[string]Target
}

// New 根据“模型代号 -> 路由目标”构造 Router。
//
// 例如：
//
//	routes = {
//	    "deepseek-flash": {Provider: deepseekClient, UpstreamModel: "deepseek-chat"},
//	    "promo-model":    {Provider: deepseekClient, UpstreamModel: "deepseek-chat"},
//	}
//
// 空路由也是合法的：服务可以先启动，再通过管理接口配置模型；此时聊天请求会返回模型不支持。
// 路由目标引用了 nil 上游实现，或上游模型名为空时，构造立即失败（启动期 fail fast）。
func New(routes map[string]Target) (*Router, error) {
	r := &Router{}
	if err := r.Replace(routes); err != nil {
		return nil, err
	}
	return r, nil
}

// Replace 原子替换整个路由表。
//
// 先把新配置完整校验并解析成新 map，校验失败时旧路由保持不变；
// 校验成功后再加写锁替换。正在处理中的请求已经持有旧 provider 的引用，不会受影响。
func (r *Router) Replace(routes map[string]Target) error {
	resolved, err := resolveRoutes(routes)
	if err != nil {
		return err
	}

	r.mu.Lock()
	r.routes = resolved
	r.mu.Unlock()
	return nil
}

func resolveRoutes(routes map[string]Target) (map[string]Target, error) {
	resolved := make(map[string]Target, len(routes))
	for model, target := range routes {
		if strings.TrimSpace(model) == "" {
			return nil, errors.New("模型名不能为空")
		}
		if target.Provider == nil {
			return nil, fmt.Errorf("模型 %q 的上游实现为 nil", model)
		}
		if strings.TrimSpace(target.UpstreamModel) == "" {
			return nil, fmt.Errorf("模型 %q 的上游模型名不能为空", model)
		}
		resolved[model] = target
	}
	return resolved, nil
}

// Resolve 返回模型代号对应的路由目标。
// 模型未配置时返回的错误包装了 ErrModelNotFound，调用方可以用 errors.Is 判断。
func (r *Router) Resolve(model string) (Target, error) {
	if r != nil {
		r.mu.RLock()
		target, ok := r.routes[model]
		r.mu.RUnlock()
		if ok {
			return target, nil
		}
	}
	return Target{}, fmt.Errorf("%w: %q", ErrModelNotFound, model)
}

// Models 返回当前已配置的模型代号（按字典序排序），用于启动日志和排查问题。
func (r *Router) Models() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	models := make([]string, 0, len(r.routes))
	for model := range r.routes {
		models = append(models, model)
	}
	r.mu.RUnlock()
	sort.Strings(models)
	return models
}
