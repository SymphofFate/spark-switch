package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

// rowScanner 让 *sql.Row 和 *sql.Rows 共用同一个扫描函数。
type rowScanner interface {
	Scan(dest ...any) error
}

// 编译期确认 MySQLStore 实现了 auth 包定义的用户存储接口。
var _ auth.UserStore = (*MySQLStore)(nil)

// mapUserWriteError 把 MySQL 唯一键冲突映射成 auth.ErrUsernameTaken。
func mapUserWriteError(err error) error {
	mapped := mapMySQLError(err)
	if errors.Is(mapped, ErrDuplicate) {
		return auth.ErrUsernameTaken
	}
	return mapped
}

func scanUserRecord(scanner rowScanner) (auth.UserRecord, error) {
	var record auth.UserRecord
	var enabled int
	if err := scanner.Scan(
		&record.ID,
		&record.Username,
		&record.PasswordHash,
		&record.DisplayName,
		&record.Role,
		&enabled,
		&record.CreatedAt,
		&record.UpdatedAt,
	); err != nil {
		return auth.UserRecord{}, err
	}
	record.Enabled = enabled != 0
	record.CreatedAt = record.CreatedAt.UTC()
	record.UpdatedAt = record.UpdatedAt.UTC()
	return record, nil
}

// CreateUser 插入一个用户并返回主键。用户名重复时返回 auth.ErrUsernameTaken。
func (s *MySQLStore) CreateUser(ctx context.Context, record auth.UserRecord) (uint64, error) {
	if err := s.ensureReady(); err != nil {
		return 0, err
	}

	now := time.Now().UTC()
	createdAt := record.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := record.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = createdAt
	} else {
		updatedAt = updatedAt.UTC()
	}

	result, err := s.db.ExecContext(ctx, `
		INSERT INTO users (username, password_hash, display_name, role, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`,
		record.Username,
		record.PasswordHash,
		record.DisplayName,
		record.Role,
		boolToTinyInt(record.Enabled),
		createdAt,
		updatedAt,
	)
	if err != nil {
		return 0, mapUserWriteError(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("读取新用户 id: %w", err)
	}
	return uint64(id), nil
}

// GetUserByUsername 按用户名查询用户；不存在时返回 auth.ErrUserNotFound。
func (s *MySQLStore) GetUserByUsername(ctx context.Context, username string) (auth.UserRecord, error) {
	if err := s.ensureReady(); err != nil {
		return auth.UserRecord{}, err
	}

	record, err := scanUserRecord(s.db.QueryRowContext(ctx, `
		SELECT id, username, password_hash, display_name, role, enabled, created_at, updated_at
		FROM users
		WHERE username = ?
	`, username))
	if errors.Is(err, sql.ErrNoRows) {
		return auth.UserRecord{}, auth.ErrUserNotFound
	}
	if err != nil {
		return auth.UserRecord{}, fmt.Errorf("查询用户 username=%q: %w", username, err)
	}
	return record, nil
}

// GetUserByID 按主键查询用户；不存在时返回 auth.ErrUserNotFound。
func (s *MySQLStore) GetUserByID(ctx context.Context, id uint64) (auth.UserRecord, error) {
	if err := s.ensureReady(); err != nil {
		return auth.UserRecord{}, err
	}

	record, err := scanUserRecord(s.db.QueryRowContext(ctx, `
		SELECT id, username, password_hash, display_name, role, enabled, created_at, updated_at
		FROM users
		WHERE id = ?
	`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return auth.UserRecord{}, auth.ErrUserNotFound
	}
	if err != nil {
		return auth.UserRecord{}, fmt.Errorf("查询用户 id=%d: %w", id, err)
	}
	return record, nil
}

// ListUsers 返回全部用户（含密码哈希，仅供内部使用），按 id 升序。
func (s *MySQLStore) ListUsers(ctx context.Context) ([]auth.UserRecord, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, username, password_hash, display_name, role, enabled, created_at, updated_at
		FROM users
		ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("查询 users: %w", err)
	}
	defer rows.Close()

	records := make([]auth.UserRecord, 0)
	for rows.Next() {
		record, err := scanUserRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("读取 users: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 users: %w", err)
	}
	return records, nil
}

// UpdateUser 按主键更新用户的所有可编辑字段。
func (s *MySQLStore) UpdateUser(ctx context.Context, record auth.UserRecord) error {
	if err := s.ensureReady(); err != nil {
		return err
	}

	updatedAt := record.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	} else {
		updatedAt = updatedAt.UTC()
	}

	result, err := s.db.ExecContext(ctx, `
		UPDATE users
		SET username = ?, password_hash = ?, display_name = ?, role = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`,
		record.Username,
		record.PasswordHash,
		record.DisplayName,
		record.Role,
		boolToTinyInt(record.Enabled),
		updatedAt,
		record.ID,
	)
	if err != nil {
		return mapUserWriteError(err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取更新影响行数: %w", err)
	}
	if affected == 0 {
		// 新旧值完全相同时 RowsAffected 也可能为 0，需要再确认记录是否存在。
		if _, err := s.GetUserByID(ctx, record.ID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUser 删除用户；不存在时返回 auth.ErrUserNotFound。
func (s *MySQLStore) DeleteUser(ctx context.Context, id uint64) error {
	if err := s.ensureReady(); err != nil {
		return err
	}

	result, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取删除影响行数: %w", err)
	}
	if affected == 0 {
		return auth.ErrUserNotFound
	}
	return nil
}
