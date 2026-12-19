package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// defaultTokenTTL 是未显式配置 Token 有效期时的默认值（7 天）。
const defaultTokenTTL = 7 * 24 * time.Hour

// 用户不存在时也执行一次 bcrypt 比较，避免通过响应耗时判断用户名是否存在。
var dummyPasswordHash = func() string {
	hash, err := bcrypt.GenerateFromPassword([]byte("spark-switch-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		return ""
	}
	return string(hash)
}()

// ServiceOptions 是创建 Service 时的可选配置。
type ServiceOptions struct {
	// TokenTTL 是登录 Token 在 Redis 中的有效期；<=0 时使用默认值 7 天。
	TokenTTL time.Duration
	// AllowRegistration 表示是否允许公开注册；调用方通过配置显式传入（config.Default() 中默认 true）。
	AllowRegistration bool
}

// Service 是用户与鉴权的业务入口：
// 注册、登录、校验 Token、退出登录，以及管理员视角的用户增删改查。
//
// 它只依赖 UserStore 和 SessionStore 两个接口，不关心底层是 MySQL/Redis 还是测试替身。
type Service struct {
	users             UserStore
	sessions          SessionStore
	tokenTTL          time.Duration
	allowRegistration bool
	now               func() time.Time
}

// NewService 创建鉴权服务。
func NewService(users UserStore, sessions SessionStore, options ServiceOptions) *Service {
	ttl := options.TokenTTL
	if ttl <= 0 {
		ttl = defaultTokenTTL
	}
	return &Service{
		users:             users,
		sessions:          sessions,
		tokenTTL:          ttl,
		allowRegistration: options.AllowRegistration,
		now:               time.Now,
	}
}

// LoginResult 是登录成功后返回给调用方的信息。
// Token 只在这里返回一次，之后 Redis 中只把它当作 key 使用。
type LoginResult struct {
	Token     string
	ExpiresAt time.Time
	User      User
}

// Register 注册一个普通用户。
//
// 注册只创建用户，不自动签发 Token；前端注册成功后应再调用登录接口。
// 这样即使后续登录失败，也不会出现“用户已创建但注册请求返回失败”的不一致。
func (s *Service) Register(ctx context.Context, username, password, displayName string) (User, error) {
	if !s.allowRegistration {
		return User{}, ErrRegistrationDisabled
	}
	username, err := normalizeUsername(username)
	if err != nil {
		return User{}, err
	}
	if err := validatePassword(password); err != nil {
		return User{}, err
	}
	displayName, err = normalizeDisplayName(displayName, username)
	if err != nil {
		return User{}, err
	}

	passwordHash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}

	now := s.now().UTC()
	record := UserRecord{
		User: User{
			Username:    username,
			DisplayName: displayName,
			Role:        RoleUser,
			Enabled:     true,
			CreatedAt:   now,
		},
		PasswordHash: passwordHash,
		UpdatedAt:    now,
	}
	id, err := s.users.CreateUser(ctx, record)
	if err != nil {
		return User{}, err
	}
	record.ID = id
	return record.User, nil
}

// Login 校验用户名密码并签发一个新的 Token。
//
// 用户名不存在和密码错误都返回同一个 ErrInvalidCredentials，避免暴露账号是否存在；
// 被禁用的账号只有在密码正确时才会返回 ErrUserDisabled。
func (s *Service) Login(ctx context.Context, username, password string) (LoginResult, error) {
	normalized := strings.ToLower(strings.TrimSpace(username))
	if normalized == "" || password == "" {
		return LoginResult{}, ErrInvalidCredentials
	}

	record, err := s.users.GetUserByUsername(ctx, normalized)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// 执行一次无意义的 bcrypt 比较，使“用户不存在”的耗时接近“密码错误”。
			_ = VerifyPassword(dummyPasswordHash, password)
			return LoginResult{}, ErrInvalidCredentials
		}
		return LoginResult{}, err
	}
	if !VerifyPassword(record.PasswordHash, password) {
		return LoginResult{}, ErrInvalidCredentials
	}
	if !record.Enabled {
		return LoginResult{}, ErrUserDisabled
	}
	return s.issueSession(ctx, record.User)
}

// issueSession 生成随机 Token 并保存到会话存储。
func (s *Service) issueSession(ctx context.Context, user User) (LoginResult, error) {
	token, err := GenerateToken()
	if err != nil {
		return LoginResult{}, err
	}
	expiresAt := s.now().UTC().Add(s.tokenTTL)
	if err := s.sessions.Save(ctx, token, user, s.tokenTTL); err != nil {
		return LoginResult{}, wrapSessionError(err)
	}
	return LoginResult{Token: token, ExpiresAt: expiresAt, User: user}, nil
}

// Authenticate 根据 Bearer Token 校验会话并返回用户信息。
//
// 成功时返回 Redis 中保存的用户信息；Token 不存在或已过期返回 ErrSessionNotFound；
// Redis 不可用等其他问题返回包装了 ErrSessionStore 的错误。
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrSessionNotFound
	}
	user, err := s.sessions.Get(ctx, token)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return User{}, ErrSessionNotFound
		}
		return User{}, wrapSessionError(err)
	}
	if !user.Enabled {
		return User{}, ErrSessionNotFound
	}
	return user, nil
}

// Logout 删除当前 Token，使其立即失效。
func (s *Service) Logout(ctx context.Context, token string, userID uint64) error {
	if token == "" {
		return nil
	}
	if err := s.sessions.Delete(ctx, token, userID); err != nil {
		return wrapSessionError(err)
	}
	return nil
}

// wrapSessionError 统一把会话存储错误标记为 ErrSessionStore，
// 让 HTTP 层可以稳定地区分“凭证无效（401）”和“鉴权服务不可用（503）”。
func wrapSessionError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrSessionStore) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrSessionStore, err)
}

// ListUsers 返回全部用户（不含密码哈希），供管理接口使用。
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	records, err := s.users.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	users := make([]User, 0, len(records))
	for _, record := range records {
		users = append(users, record.User)
	}
	return users, nil
}

// GetUser 按 ID 查询用户。
func (s *Service) GetUser(ctx context.Context, id uint64) (User, error) {
	record, err := s.users.GetUserByID(ctx, id)
	if err != nil {
		return User{}, err
	}
	return record.User, nil
}

// CreateUserInput 是管理员创建用户时的参数。
type CreateUserInput struct {
	Username    string
	Password    string
	DisplayName string
	Role        string
	Enabled     bool
}

// CreateUser 由管理员创建用户，可以指定角色和启用状态。
func (s *Service) CreateUser(ctx context.Context, input CreateUserInput) (User, error) {
	username, err := normalizeUsername(input.Username)
	if err != nil {
		return User{}, err
	}
	if err := validatePassword(input.Password); err != nil {
		return User{}, err
	}
	displayName, err := normalizeDisplayName(input.DisplayName, username)
	if err != nil {
		return User{}, err
	}
	role, err := normalizeRole(input.Role)
	if err != nil {
		return User{}, err
	}
	passwordHash, err := HashPassword(input.Password)
	if err != nil {
		return User{}, err
	}

	now := s.now().UTC()
	record := UserRecord{
		User: User{
			Username:    username,
			DisplayName: displayName,
			Role:        role,
			Enabled:     input.Enabled,
			CreatedAt:   now,
		},
		PasswordHash: passwordHash,
		UpdatedAt:    now,
	}
	id, err := s.users.CreateUser(ctx, record)
	if err != nil {
		return User{}, err
	}
	record.ID = id
	return record.User, nil
}

// UpdateUserInput 是管理员更新用户时的参数；nil 表示不修改该字段。
type UpdateUserInput struct {
	DisplayName *string
	Password    *string
	Role        *string
	Enabled     *bool
}

// UpdateUser 更新用户信息。
//
// 禁用账号、修改密码、变更角色都会立即吊销该用户的全部 Token：
// 会话里保存的是用户信息快照，必须删除旧快照才能让权限变更马上生效。
// 吊销在写库之前执行，确保不会出现“权限已降级但旧 Token 仍有效”的窗口。
func (s *Service) UpdateUser(ctx context.Context, id uint64, input UpdateUserInput) (User, error) {
	if input.DisplayName == nil && input.Password == nil && input.Role == nil && input.Enabled == nil {
		return User{}, &ValidationError{Message: "no fields to update"}
	}

	record, err := s.users.GetUserByID(ctx, id)
	if err != nil {
		return User{}, err
	}

	changed := false
	revokeSessions := false

	if input.DisplayName != nil {
		displayName, err := normalizeDisplayName(*input.DisplayName, record.Username)
		if err != nil {
			return User{}, err
		}
		if displayName != record.DisplayName {
			record.DisplayName = displayName
			changed = true
		}
	}
	if input.Password != nil {
		if err := validatePassword(*input.Password); err != nil {
			return User{}, err
		}
		passwordHash, err := HashPassword(*input.Password)
		if err != nil {
			return User{}, err
		}
		record.PasswordHash = passwordHash
		changed = true
		revokeSessions = true
	}
	if input.Role != nil {
		role, err := normalizeRole(*input.Role)
		if err != nil {
			return User{}, err
		}
		if role != record.Role {
			record.Role = role
			changed = true
			revokeSessions = true
		}
	}
	if input.Enabled != nil && *input.Enabled != record.Enabled {
		record.Enabled = *input.Enabled
		changed = true
		if !*input.Enabled {
			revokeSessions = true
		}
	}

	if !changed {
		// PATCH 提交的值与当前一致：不写库，也不吊销会话。
		return record.User, nil
	}

	if revokeSessions {
		if err := s.sessions.DeleteAll(ctx, id); err != nil {
			return User{}, wrapSessionError(err)
		}
	}

	record.UpdatedAt = s.now().UTC()
	if err := s.users.UpdateUser(ctx, record); err != nil {
		return User{}, err
	}
	return record.User, nil
}

// DeleteUser 删除用户并吊销其全部会话。
// 先吊销会话再删除数据库记录，避免用户记录删除失败时 Token 还能继续访问。
func (s *Service) DeleteUser(ctx context.Context, id uint64) error {
	if _, err := s.users.GetUserByID(ctx, id); err != nil {
		return err
	}
	if err := s.sessions.DeleteAll(ctx, id); err != nil {
		return wrapSessionError(err)
	}
	return s.users.DeleteUser(ctx, id)
}
