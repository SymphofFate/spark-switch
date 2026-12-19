package auth

import (
	"context"
	"errors"
	"time"
)

// ErrSessionNotFound 表示 Token 不存在或已过期。
// 这可能是因为用户从未登录、已登出、会话已过期，或者管理员吊销了该用户的全部会话。
var ErrSessionNotFound = errors.New("session not found")

// ErrSessionStore 表示会话存储（Redis）本身不可用或返回了非预期错误。
// 它与 ErrSessionNotFound 不同：前者是服务异常（HTTP 层应返回 503），
// 后者是凭证无效（HTTP 层应返回 401）。不能把 Redis 故障当成“Token 无效”，
// 否则一次缓存故障会让所有用户误以为登录失效，也不利于排查问题。
var ErrSessionStore = errors.New("session store error")

// SessionStore 抽象 Token 会话的存储。
//
// 约定：key 是 Token，value 是用户信息。生产实现是 *RedisSessionStore，
// 测试中可以使用内存实现或 miniredis。
type SessionStore interface {
	// Save 保存 Token 对应的用户信息，并设置过期时间。
	Save(ctx context.Context, token string, user User, ttl time.Duration) error
	// Get 按 Token 读取用户信息；不存在或已过期时返回 ErrSessionNotFound。
	Get(ctx context.Context, token string) (User, error)
	// Delete 删除单个 Token；userID 用于清理该用户的 Token 索引。
	Delete(ctx context.Context, token string, userID uint64) error
	// DeleteAll 删除某个用户的全部 Token，用于禁用账号、改密、删除用户等场景。
	DeleteAll(ctx context.Context, userID uint64) error
}

// Session 是一次已通过鉴权的请求所对应的会话。
// 它会被放入请求 context，handler 可以通过它拿到当前用户和 Token（例如退出登录）。
type Session struct {
	User  User
	Token string
}

type sessionContextKey struct{}

// WithSession 把会话放入 context。
func WithSession(ctx context.Context, session Session) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, session)
}

// SessionFromContext 取出当前请求的会话。
func SessionFromContext(ctx context.Context) (Session, bool) {
	session, ok := ctx.Value(sessionContextKey{}).(Session)
	return session, ok
}

// UserFromContext 取出当前请求的已鉴权用户。
func UserFromContext(ctx context.Context) (User, bool) {
	session, ok := SessionFromContext(ctx)
	if !ok {
		return User{}, false
	}
	return session.User, true
}
