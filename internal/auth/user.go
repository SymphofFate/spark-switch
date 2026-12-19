package auth

import (
	"context"
	"errors"
	"net/mail"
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
	// ErrUserNotFound 表示按邮箱或用户 ID 查不到用户。
	ErrUserNotFound = errors.New("user not found")
	// ErrEmailTaken 表示邮箱已存在。
	ErrEmailTaken = errors.New("email already exists")
	// ErrInvalidCredentials 表示邮箱或密码不正确。
	ErrInvalidCredentials = errors.New("invalid email or password")
	// ErrUserDisabled 表示账号已被管理员禁用。
	ErrUserDisabled = errors.New("account is disabled")
	// ErrRegistrationDisabled 表示当前配置不允许公开注册。
	ErrRegistrationDisabled = errors.New("registration is disabled")
)

// ValidationError 表示请求参数不合法（例如邮箱格式、密码长度）。
// HTTP 层可以把它映射为 400，并把 Message 直接返回给调用方。
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string {
	return e.Message
}

// User 是可公开的用户信息，也是写入 Redis 会话值时使用的结构。
//
// 主账号使用邮箱登录；email 是唯一的登录标识，保存前会去除首尾空白并转成小写。
// 注意：这里不包含密码哈希。密码哈希只存在于 MySQL 的 users 表和 UserRecord 中，
// 不会进入 Redis，也不会出现在任何 API 响应里。
type User struct {
	ID          uint64    `json:"id"`
	Email       string    `json:"email"`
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
	GetUserByEmail(ctx context.Context, email string) (UserRecord, error)
	GetUserByID(ctx context.Context, id uint64) (UserRecord, error)
	ListUsers(ctx context.Context) ([]UserRecord, error)
	UpdateUser(ctx context.Context, record UserRecord) error
	DeleteUser(ctx context.Context, id uint64) error
}

const (
	maxEmailBytes       = 254
	maxDisplayNameChars = 64
)

// normalizeEmail 去除首尾空白、转成小写并校验邮箱格式。
// 邮箱作为登录账号保存，因此统一使用小写，避免 Alice@Example.com 和 alice@example.com 变成两个账号。
func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > maxEmailBytes || strings.ContainsAny(email, " \t\r\n") {
		return "", &ValidationError{Message: "email must be a valid email address"}
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || addr.Address != email {
		return "", &ValidationError{Message: "email must be a valid email address"}
	}
	return email, nil
}

// emailLocalPart 返回邮箱 @ 前面的部分，用作 display_name 的默认值。
func emailLocalPart(email string) string {
	if at := strings.IndexByte(email, '@'); at > 0 {
		return email[:at]
	}
	return email
}

// normalizeDisplayName 去除首尾空白并限制长度。
// 为空时回退到 fallback（创建用户时使用邮箱 @ 前面的部分，保证展示名称始终可用）。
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
