// Package aiconfig 负责从数据库加载上游 AI 配置、构建 provider 与模型路由，并支持运行时重载。
//
// 管理接口修改数据库后调用 Manager.Reload，新配置会原子替换 Router 中的路由表；
// 校验或构建失败时保留旧路由，避免一次错误配置影响正在服务的请求。
package aiconfig

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/router"
	"github.com/SymphofFate/spark-switch/internal/store"
)

// Store 抽象 AI 配置的读取；*store.MySQLStore 实现了该接口。
type Store interface {
	LoadAIConfig(ctx context.Context) (store.AIConfig, error)
}

// Manager 持有当前 Router，并负责在配置变化时重新加载。
type Manager struct {
	store  Store
	mu     sync.Mutex // 串行化多次 Reload，避免旧配置覆盖新配置
	router *router.Router
}

// NewManager 先加载一次数据库配置并创建 Router。
//
// 数据库里没有启用模型时也会成功：Router 为空，聊天请求会返回“模型不支持”，
// 之后可以通过管理接口添加模型并触发 Reload。
func NewManager(ctx context.Context, loader Store) (*Manager, error) {
	m := &Manager{store: loader}
	if err := m.Reload(ctx); err != nil {
		return nil, err
	}
	return m, nil
}

// Reload 重新读取数据库并原子替换路由表。
//
// 构建失败（例如协议不支持、上游 Key 为空、模型引用了未启用的上游）时返回错误，
// 此时旧路由保持有效。空的下游/模型集合是允许的。
func (m *Manager) Reload(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg, err := m.store.LoadAIConfig(ctx)
	if err != nil {
		return fmt.Errorf("加载 AI 配置: %w", err)
	}

	routes, err := build(cfg)
	if err != nil {
		return err
	}

	if m.router == nil {
		r, err := router.New(routes)
		if err != nil {
			return err
		}
		m.router = r
		return nil
	}
	return m.router.Replace(routes)
}

// Router 返回当前 Router。
// 首次 Load 成功后该指针在 Manager 生命周期内保持不变，重载通过 Router.Replace 更新内部表。
func (m *Manager) Router() *router.Router {
	return m.router
}

// build 把数据库配置转换为“模型代号 -> provider + 上游模型名”的路由表。
func build(cfg store.AIConfig) (map[string]router.Target, error) {
	providers := make(map[string]provider.ChatProvider, len(cfg.Upstreams))
	upstreamsByID := make(map[uint64]store.AIUpstream, len(cfg.Upstreams))

	for _, upstream := range cfg.Upstreams {
		if strings.TrimSpace(upstream.Name) == "" {
			return nil, fmt.Errorf("上游配置缺少 name（id=%d）", upstream.ID)
		}
		if strings.TrimSpace(upstream.APIKey) == "" {
			return nil, fmt.Errorf("上游 %q 未配置 api_key", upstream.Name)
		}
		if _, exists := providers[upstream.Name]; exists {
			return nil, fmt.Errorf("上游名称 %q 重复", upstream.Name)
		}

		var chatProvider provider.ChatProvider
		switch upstream.Protocol {
		case "openai":
			client, err := provider.NewClient(provider.Config{
				BaseURL: upstream.BaseURL,
				APIKey:  upstream.APIKey,
			})
			if err != nil {
				return nil, fmt.Errorf("初始化上游 %q: %w", upstream.Name, err)
			}
			chatProvider = client
		default:
			return nil, fmt.Errorf("上游 %q 使用了不支持的协议 %q", upstream.Name, upstream.Protocol)
		}

		providers[upstream.Name] = chatProvider
		upstreamsByID[upstream.ID] = upstream
	}

	routes := make(map[string]router.Target, len(cfg.Models))
	for _, model := range cfg.Models {
		upstream, ok := upstreamsByID[model.UpstreamID]
		if !ok {
			return nil, fmt.Errorf("模型 %q 引用了未启用的上游 id=%d", model.ModelCode, model.UpstreamID)
		}
		if strings.TrimSpace(model.UpstreamModel) == "" {
			return nil, fmt.Errorf("模型 %q 未配置 upstream_model", model.ModelCode)
		}
		routes[model.ModelCode] = router.Target{
			Provider:      providers[upstream.Name],
			UpstreamModel: model.UpstreamModel,
		}
	}

	return routes, nil
}
