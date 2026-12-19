package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// AIUpstream 是从数据库加载的一个上游 AI 服务配置。
//
// APIKey 是上游服务的访问密钥，只用于构造 provider 客户端，
// 不要写入日志，也不要返回给调用方。
type AIUpstream struct {
	ID       uint64
	Name     string
	Protocol string
	BaseURL  string
	APIKey   string
	Enabled  bool
}

// AIModel 是从数据库加载的一条模型路由。
// ModelCode 是客户端请求和日志使用的模型代号；UpstreamModel 是实际发给上游的模型名。
type AIModel struct {
	ID            uint64
	ModelCode     string
	UpstreamModel string
	UpstreamID    uint64
	Enabled       bool
}

// normalizeModelUpstreamName 兼容旧版本服务或手工 SQL 写入的记录：
// 如果 upstream_model 为空，则沿用 model_code，避免路由构建因历史数据失败。
func normalizeModelUpstreamName(model AIModel) AIModel {
	if strings.TrimSpace(model.UpstreamModel) == "" {
		model.UpstreamModel = model.ModelCode
	}
	return model
}

// AIConfig 是启动时从 MySQL 加载的 AI 配置快照。
type AIConfig struct {
	Upstreams []AIUpstream
	Models    []AIModel
}

// LoadAIConfig 加载所有启用状态的上游和模型路由。
//
// 只返回 enabled=1 的记录；如果某个启用的模型引用了未启用的上游，
// 由调用方在构建路由时检测并报错，避免把错误配置带到线上。
func (s *MySQLStore) LoadAIConfig(ctx context.Context) (AIConfig, error) {
	if s == nil || s.db == nil {
		return AIConfig{}, errors.New("MySQL store 未初始化")
	}

	var config AIConfig

	upstreamRows, err := s.db.QueryContext(ctx, `
		SELECT id, name, protocol, base_url, api_key, enabled
		FROM upstreams
		WHERE enabled = 1
		ORDER BY id
	`)
	if err != nil {
		return AIConfig{}, fmt.Errorf("查询 upstreams: %w", err)
	}
	defer upstreamRows.Close()

	for upstreamRows.Next() {
		var upstream AIUpstream
		var enabled int
		if err := upstreamRows.Scan(
			&upstream.ID,
			&upstream.Name,
			&upstream.Protocol,
			&upstream.BaseURL,
			&upstream.APIKey,
			&enabled,
		); err != nil {
			return AIConfig{}, fmt.Errorf("读取 upstreams: %w", err)
		}
		upstream.Enabled = enabled != 0
		config.Upstreams = append(config.Upstreams, upstream)
	}
	if err := upstreamRows.Err(); err != nil {
		return AIConfig{}, fmt.Errorf("遍历 upstreams: %w", err)
	}

	modelRows, err := s.db.QueryContext(ctx, `
		SELECT id, model_code, upstream_model, upstream_id, enabled
		FROM ai_models
		WHERE enabled = 1
		ORDER BY id
	`)
	if err != nil {
		return AIConfig{}, fmt.Errorf("查询 ai_models: %w", err)
	}
	defer modelRows.Close()

	for modelRows.Next() {
		var model AIModel
		var enabled int
		if err := modelRows.Scan(
			&model.ID,
			&model.ModelCode,
			&model.UpstreamModel,
			&model.UpstreamID,
			&enabled,
		); err != nil {
			return AIConfig{}, fmt.Errorf("读取 ai_models: %w", err)
		}
		model.Enabled = enabled != 0
		model = normalizeModelUpstreamName(model)
		config.Models = append(config.Models, model)
	}
	if err := modelRows.Err(); err != nil {
		return AIConfig{}, fmt.Errorf("遍历 ai_models: %w", err)
	}

	return config, nil
}
