package auth

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// 用户角色。当前系统区分普通用户和管理员：
//   - 普通用户只能访问 /v1/ 业务接口；
//   - 管理员既可以使用管理 API Key，也可以用自己的登录 Token 访问 /admin/ 管理接口。
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// 用户相关错误。HTTP 层用 errors.Is 判断后映射成合适的状态码。
var (
	// ErrUserNotFound 表示按用户名或用户 ID 查不到用户。
	ErrUserNotFound = errors.New("user not found")
	// ErrUsernameTaken 表示用户名已存在。
	ErrUsernameTaken = errors.New("username already exists")
	// ErrInvalidCredentials 表示用户名或密码不正确。
	ErrInvalidCredentials = errors.New("invalid username or password")
	// ErrUserDisabled 表示账号已被管理员禁用。
	ErrUserDisabled = errors.New("account is disabled")
	// ErrRegistrationDisabled 表示当前配置不允许公开注册。
	ErrRegistrationDisabled = errors.New("registration is disabled")
)

// ValidationError 表示请求参数不合法（例如用户名格式、密码长度）。
// HTTP 层可以把它映射为 400，并把 Message 直接返回给调用方。
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string {
	return e.Message
}

// User 是可公开的用户信息，也是写入 Redis 会话值时使用的结构。
//
// 注意：这里不包含密码哈希。密码哈希只存在于 MySQL 的 users 表和 UserRecord 中，
// 不会进入 Redis，也不会出现在任何 API 响应里。
type User struct {
	ID          uint64    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

// UserRecord 是存储层使用的完整用户记录，包含不能对外返回的密码哈希和更新时间。
type UserRecord struct {
	User
	PasswordHash string
	UpdatedAt    time.Time
}

// UserStore 抽象用户数据的持久化。
// 生产实现是 *store.MySQLStore，测试中使用内存实现。
type UserStore interface {
	CreateUser(ctx context.Context, record UserRecord) (uint64, error)
	GetUserByUsername(ctx context.Context, username string) (UserRecord, error)
	GetUserByID(ctx context.Context, id uint64) (UserRecord, error)
	ListUsers(ctx context.Context) ([]UserRecord, error)
	UpdateUser(ctx context.Context, record UserRecord) error
	DeleteUser(ctx context.Context, id uint64) error
}

// 用户名统一转成小写，限制为 3-32 位的字母、数字和 . _ -，
// 避免出现 Alice 和 alice 两个看起来一样的账号。
var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

const maxDisplayNameChars = 64

// normalizeUsername 去除首尾空白并转成小写后校验用户名格式。
func normalizeUsername(raw string) (string, error) {
	username := strings.ToLower(strings.TrimSpace(raw))
	if !usernamePattern.MatchString(username) {
		return "", &ValidationError{
			Message: "username must be 3-32 characters and contain only lowercase letters, digits, '.', '_' or '-'",
		}
	}
	return username, nil
}

// normalizeDisplayName 去除首尾空白并限制长度。
// 创建用户时若为空则回退为用户名，保证展示名称始终可用。
func normalizeDisplayName(raw, fallback string) (string, error) {
	displayName := strings.TrimSpace(raw)
	if displayName == "" {
		displayName = fallback
	}
	if utf8.RuneCountInString(displayName) > maxDisplayNameChars {
		return "", &ValidationError{
			Message: "display_name must be at most 64 characters",
		}
	}
	return displayName, nil
}

// normalizeRole 校验角色；空字符串表示默认普通用户。
func normalizeRole(raw string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if role == "" {
		role = RoleUser
	}
	if role != RoleUser && role != RoleAdmin {
		return "", &ValidationError{Message: `role must be "user" or "admin"`}
	}
	return role, nil
}
