package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/go-sql-driver/mysql"
)

// 管理接口需要区分的常见存储错误。
var (
	ErrNotFound      = errors.New("record not found")
	ErrDuplicate     = errors.New("record already exists")
	ErrUpstreamInUse = errors.New("upstream is still referenced by models")
)

func (s *MySQLStore) ensureReady() error {
	if s == nil || s.db == nil {
		return errors.New("MySQL store 未初始化")
	}
	return nil
}

// mapMySQLError 把 MySQL 的常见错误映射成可判断的哨兵错误。
// 1062 = 唯一键冲突，1451 = 删除父行时仍被外键引用。
func mapMySQLError(err error) error {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1062:
			return fmt.Errorf("%w: %v", ErrDuplicate, err)
		case 1451:
			return fmt.Errorf("%w: %v", ErrUpstreamInUse, err)
		}
	}
	return err
}

func boolToTinyInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ListUpstreams 返回所有上游（包括禁用状态），供管理接口展示。
func (s *MySQLStore) ListUpstreams(ctx context.Context) ([]AIUpstream, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, protocol, base_url, api_key, enabled
		FROM upstreams
		ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("查询 upstreams: %w", err)
	}
	defer rows.Close()

	upstreams := make([]AIUpstream, 0)
	for rows.Next() {
		var upstream AIUpstream
		var enabled int
		if err := rows.Scan(
			&upstream.ID,
			&upstream.Name,
			&upstream.Protocol,
			&upstream.BaseURL,
			&upstream.APIKey,
			&enabled,
		); err != nil {
			return nil, fmt.Errorf("读取 upstreams: %w", err)
		}
		upstream.Enabled = enabled != 0
		upstreams = append(upstreams, upstream)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 upstreams: %w", err)
	}
	return upstreams, nil
}

// GetUpstream 按主键查询上游配置；不存在时返回 ErrNotFound。
func (s *MySQLStore) GetUpstream(ctx context.Context, id uint64) (AIUpstream, error) {
	if err := s.ensureReady(); err != nil {
		return AIUpstream{}, err
	}

	var upstream AIUpstream
	var enabled int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, protocol, base_url, api_key, enabled
		FROM upstreams
		WHERE id = ?
	`, id).Scan(
		&upstream.ID,
		&upstream.Name,
		&upstream.Protocol,
		&upstream.BaseURL,
		&upstream.APIKey,
		&enabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AIUpstream{}, ErrNotFound
	}
	if err != nil {
		return AIUpstream{}, fmt.Errorf("查询 upstream id=%d: %w", id, err)
	}
	upstream.Enabled = enabled != 0
	return upstream, nil
}

// CreateUpstream 插入一个上游并返回主键。
func (s *MySQLStore) CreateUpstream(ctx context.Context, upstream AIUpstream) (uint64, error) {
	if err := s.ensureReady(); err != nil {
		return 0, err
	}

	result, err := s.db.ExecContext(ctx, `
		INSERT INTO upstreams (name, protocol, base_url, api_key, enabled)
		VALUES (?, ?, ?, ?, ?)
	`, upstream.Name, upstream.Protocol, upstream.BaseURL, upstream.APIKey, boolToTinyInt(upstream.Enabled))
	if err != nil {
		return 0, mapMySQLError(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("读取新上游 id: %w", err)
	}
	return uint64(id), nil
}

// UpdateUpstream 按主键更新上游的所有可编辑字段。
func (s *MySQLStore) UpdateUpstream(ctx context.Context, upstream AIUpstream) error {
	if err := s.ensureReady(); err != nil {
		return err
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE upstreams
		SET name = ?, protocol = ?, base_url = ?, api_key = ?, enabled = ?
		WHERE id = ?
	`, upstream.Name, upstream.Protocol, upstream.BaseURL, upstream.APIKey, boolToTinyInt(upstream.Enabled), upstream.ID)
	if err != nil {
		return mapMySQLError(err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取更新影响行数: %w", err)
	}
	if affected == 0 {
		// MySQL 在新旧值完全相同时 RowsAffected 也是 0，需要再确认记录是否存在。
		if _, err := s.GetUpstream(ctx, upstream.ID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUpstream 删除一个上游。仍被模型引用时返回 ErrUpstreamInUse。
func (s *MySQLStore) DeleteUpstream(ctx context.Context, id uint64) error {
	if err := s.ensureReady(); err != nil {
		return err
	}

	result, err := s.db.ExecContext(ctx, `DELETE FROM upstreams WHERE id = ?`, id)
	if err != nil {
		return mapMySQLError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取删除影响行数: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListModels 返回所有模型路由（包括禁用状态），供管理接口展示。
func (s *MySQLStore) ListModels(ctx context.Context) ([]AIModel, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, model_code, upstream_model, upstream_id, enabled
		FROM ai_models
		ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("查询 ai_models: %w", err)
	}
	defer rows.Close()

	models := make([]AIModel, 0)
	for rows.Next() {
		var model AIModel
		var enabled int
		if err := rows.Scan(
			&model.ID,
			&model.ModelCode,
			&model.UpstreamModel,
			&model.UpstreamID,
			&enabled,
		); err != nil {
			return nil, fmt.Errorf("读取 ai_models: %w", err)
		}
		model.Enabled = enabled != 0
		model = normalizeModelUpstreamName(model)
		models = append(models, model)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 ai_models: %w", err)
	}
	return models, nil
}

// GetModel 按主键查询模型路由；不存在时返回 ErrNotFound。
func (s *MySQLStore) GetModel(ctx context.Context, id uint64) (AIModel, error) {
	if err := s.ensureReady(); err != nil {
		return AIModel{}, err
	}

	var model AIModel
	var enabled int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, model_code, upstream_model, upstream_id, enabled
		FROM ai_models
		WHERE id = ?
	`, id).Scan(&model.ID, &model.ModelCode, &model.UpstreamModel, &model.UpstreamID, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return AIModel{}, ErrNotFound
	}
	if err != nil {
		return AIModel{}, fmt.Errorf("查询 ai_models id=%d: %w", id, err)
	}
	model.Enabled = enabled != 0
	model = normalizeModelUpstreamName(model)
	return model, nil
}

// CreateModel 插入一条模型路由并返回主键。
func (s *MySQLStore) CreateModel(ctx context.Context, model AIModel) (uint64, error) {
	if err := s.ensureReady(); err != nil {
		return 0, err
	}

	result, err := s.db.ExecContext(ctx, `
		INSERT INTO ai_models (model_code, upstream_model, upstream_id, enabled)
		VALUES (?, ?, ?, ?)
	`, model.ModelCode, model.UpstreamModel, model.UpstreamID, boolToTinyInt(model.Enabled))
	if err != nil {
		return 0, mapMySQLError(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("读取新模型 id: %w", err)
	}
	return uint64(id), nil
}

// UpdateModel 按主键更新模型路由的所有可编辑字段。
func (s *MySQLStore) UpdateModel(ctx context.Context, model AIModel) error {
	if err := s.ensureReady(); err != nil {
		return err
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE ai_models
		SET model_code = ?, upstream_model = ?, upstream_id = ?, enabled = ?
		WHERE id = ?
	`, model.ModelCode, model.UpstreamModel, model.UpstreamID, boolToTinyInt(model.Enabled), model.ID)
	if err != nil {
		return mapMySQLError(err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取更新影响行数: %w", err)
	}
	if affected == 0 {
		if _, err := s.GetModel(ctx, model.ID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteModel 删除一条模型路由；不存在时返回 ErrNotFound。
func (s *MySQLStore) DeleteModel(ctx context.Context, id uint64) error {
	if err := s.ensureReady(); err != nil {
		return err
	}

	result, err := s.db.ExecContext(ctx, `DELETE FROM ai_models WHERE id = ?`, id)
	if err != nil {
		return mapMySQLError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取删除影响行数: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}
