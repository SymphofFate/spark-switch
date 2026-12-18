package store

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 把 internal/store/migrations 目录下的 SQL 文件打包进二进制，
// 服务启动时不再依赖运行时文件系统路径。
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// migrate 按文件名顺序执行尚未执行的 SQL 迁移，并把版本记录到 schema_migrations。
//
// 迁移文件命名：<数字版本>_<描述>.sql，例如 0001_create_request_logs.sql。
//
// 注意：MySQL 的 DDL 会隐式提交，无法把所有迁移包进一个事务。
// 因此迁移 SQL 应尽量写成幂等语句（如 CREATE TABLE IF NOT EXISTS），
// 这样即使“执行了 DDL 但还没记录版本”时中途崩溃，下次启动也可以安全重试。
func (s *MySQLStore) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version BIGINT UNSIGNED NOT NULL,
			name VARCHAR(255) NOT NULL,
			applied_at DATETIME(3) NOT NULL,
			PRIMARY KEY (version)
		) ENGINE=InnoDB
	`); err != nil {
		return fmt.Errorf("创建 schema_migrations 表: %w", err)
	}

	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return fmt.Errorf("读取内嵌迁移目录: %w", err)
	}
	// embed.FS 的 ReadDir 已按文件名排序，这里显式排序以保证顺序语义清晰。
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		return err
	}

	seenVersions := make(map[uint64]string)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}

		version, err := parseMigrationVersion(name)
		if err != nil {
			return err
		}
		if previous, exists := seenVersions[version]; exists {
			return fmt.Errorf("迁移版本 %d 重复：%s 和 %s", version, previous, name)
		}
		seenVersions[version] = name

		if applied[version] {
			continue
		}

		content, err := fs.ReadFile(migrationFS, "migrations/"+name)
		if err != nil {
			return fmt.Errorf("读取迁移 %s: %w", name, err)
		}
		if _, err := s.db.ExecContext(ctx, string(content)); err != nil {
			return fmt.Errorf("执行迁移 %s: %w", name, err)
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			version, name, time.Now().UTC(),
		); err != nil {
			return fmt.Errorf("记录迁移 %s: %w", name, err)
		}
	}

	return nil
}

// appliedMigrations 读取已执行的迁移版本。
func (s *MySQLStore) appliedMigrations(ctx context.Context) (map[uint64]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("查询已执行迁移: %w", err)
	}
	defer rows.Close()

	applied := make(map[uint64]bool)
	for rows.Next() {
		var version uint64
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("读取迁移版本: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历迁移版本: %w", err)
	}
	return applied, nil
}

// parseMigrationVersion 从文件名中解析数字版本，例如 0001_create_request_logs.sql -> 1。
func parseMigrationVersion(name string) (uint64, error) {
	base := filepath.Base(name)
	idx := strings.IndexByte(base, '_')
	if idx <= 0 {
		return 0, fmt.Errorf("迁移文件名 %q 应以 <版本>_ 开头", name)
	}
	version, err := strconv.ParseUint(base[:idx], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("解析迁移版本 %q: %w", name, err)
	}
	return version, nil
}
