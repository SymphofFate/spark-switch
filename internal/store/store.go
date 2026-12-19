package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/go-sql-driver/mysql" // 注册 mysql 驱动，供 sql.Open("mysql", dsn) 使用
)

// RequestLog 是一条聊天请求的持久化记录。
//
// 只保存请求元信息和 token 用量，不保存请求体、响应体、提示词或任何密钥。
type RequestLog struct {
	RequestID string
	// UserID 是鉴权通过后的当前登录用户主键；未鉴权或用户已被删除时为 nil（写入 NULL）。
	UserID           *uint64
	ModelCode        string
	StatusCode       int
	DurationMS       int64
	UsageFound       bool
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CachedTokens     int
	ReasoningTokens  int
	CreatedAt        time.Time
}

// RequestLogWriter 抽象请求日志的写入。
// server 的访问日志中间件依赖这个接口，测试中可以替换为内存实现。
type RequestLogWriter interface {
	InsertRequestLog(ctx context.Context, entry RequestLog) error
}

// MySQLStore 使用 MySQL 持久化服务数据。
type MySQLStore struct {
	db *sql.DB
}

// 编译期确认 MySQLStore 实现了 RequestLogWriter。
var _ RequestLogWriter = (*MySQLStore)(nil)

// OpenMySQL 打开连接池、验证连接并执行内嵌的数据库迁移。
//
// dsn 示例：
//
//	user:password@tcp(127.0.0.1:3306)/switch?charset=utf8mb4&parseTime=true&loc=UTC
//
// 注意：DSN 中包含密码，不要把它写进日志或提交到仓库。
func OpenMySQL(ctx context.Context, dsn string) (*MySQLStore, error) {
	if dsn == "" {
		return nil, errors.New("MySQL DSN 不能为空")
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 MySQL 连接: %w", err)
	}

	// 连接池参数先用保守值，后续按实际并发量调整或做成配置。
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(2 * time.Minute)

	// sql.Open 只是创建连接池，不会真正连接数据库；Ping 用于验证 DSN 和网络可达。
	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接 MySQL: %w", err)
	}

	store := &MySQLStore{db: db}

	migrateCtx, cancelMigrate := context.WithTimeout(ctx, 30*time.Second)
	defer cancelMigrate()
	if err := store.migrate(migrateCtx); err != nil {
		_ = db.Close()
		return nil, err
	}

	return store, nil
}

// Close 关闭底层数据库连接池。
func (s *MySQLStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// InsertRequestLog 插入一条请求日志。
//
// 调用方应当使用带超时的 context，避免数据库变慢时长时间占用 handler。
// 如果同一 request_id 被重复插入，唯一索引会返回错误，由调用方记录日志。
func (s *MySQLStore) InsertRequestLog(ctx context.Context, entry RequestLog) error {
	if s == nil || s.db == nil {
		return errors.New("MySQL store 未初始化")
	}
	if entry.RequestID == "" || entry.ModelCode == "" {
		return errors.New("请求日志缺少 request_id 或 model_code")
	}

	createdAt := entry.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}

	// go-sql-driver/mysql 对 bool 参数的支持因版本而异，显式转换为 0/1 更稳妥。
	usageFound := 0
	if entry.UsageFound {
		usageFound = 1
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO request_logs
			(request_id, user_id, model_code, status_code, duration_ms, usage_found,
			 prompt_tokens, completion_tokens, total_tokens, cached_tokens, reasoning_tokens, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		entry.RequestID,
		entry.UserID,
		entry.ModelCode,
		entry.StatusCode,
		entry.DurationMS,
		usageFound,
		entry.PromptTokens,
		entry.CompletionTokens,
		entry.TotalTokens,
		entry.CachedTokens,
		entry.ReasoningTokens,
		createdAt,
	)
	if err != nil {
		return fmt.Errorf("插入 request_logs: %w", err)
	}
	return nil
}
