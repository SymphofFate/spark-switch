package auth

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// memoryUserStore 是 UserStore 的测试实现。
type memoryUserStore struct {
	mu     sync.Mutex
	nextID uint64
	users  map[uint64]UserRecord
}

func newMemoryUserStore() *memoryUserStore {
	return &memoryUserStore{users: make(map[uint64]UserRecord)}
}

func (s *memoryUserStore) CreateUser(_ context.Context, record UserRecord) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.users {
		if existing.Username == record.Username {
			return 0, ErrUsernameTaken
		}
	}
	s.nextID++
	record.ID = s.nextID
	s.users[record.ID] = record
	return record.ID, nil
}

func (s *memoryUserStore) GetUserByUsername(_ context.Context, username string) (UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.users {
		if record.Username == username {
			return record, nil
		}
	}
	return UserRecord{}, ErrUserNotFound
}

func (s *memoryUserStore) GetUserByID(_ context.Context, id uint64) (UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.users[id]
	if !ok {
		return UserRecord{}, ErrUserNotFound
	}
	return record, nil
}

func (s *memoryUserStore) ListUsers(_ context.Context) ([]UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]uint64, 0, len(s.users))
	for id := range s.users {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	records := make([]UserRecord, 0, len(ids))
	for _, id := range ids {
		records = append(records, s.users[id])
	}
	return records, nil
}

func (s *memoryUserStore) UpdateUser(_ context.Context, record UserRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[record.ID]; !ok {
		return ErrUserNotFound
	}
	for id, existing := range s.users {
		if id != record.ID && existing.Username == record.Username {
			return ErrUsernameTaken
		}
	}
	s.users[record.ID] = record
	return nil
}

func (s *memoryUserStore) DeleteUser(_ context.Context, id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[id]; !ok {
		return ErrUserNotFound
	}
	delete(s.users, id)
	return nil
}

// memorySessionStore 是 SessionStore 的测试实现，按 token 保存用户信息。
type memorySessionStore struct {
	mu       sync.Mutex
	sessions map[string]User
	saveErr  error
	getErr   error
}

func newMemorySessionStore() *memorySessionStore {
	return &memorySessionStore{sessions: make(map[string]User)}
}

func (s *memorySessionStore) Save(_ context.Context, token string, user User, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.sessions[token] = user
	return nil
}

func (s *memorySessionStore) Get(_ context.Context, token string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return User{}, s.getErr
	}
	user, ok := s.sessions[token]
	if !ok {
		return User{}, ErrSessionNotFound
	}
	return user, nil
}

func (s *memorySessionStore) Delete(_ context.Context, token string, _ uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
	return nil
}

func (s *memorySessionStore) DeleteAll(_ context.Context, userID uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, user := range s.sessions {
		if user.ID == userID {
			delete(s.sessions, token)
		}
	}
	return nil
}

func (s *memorySessionStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func newTestService(t *testing.T, allowRegistration bool) (*Service, *memoryUserStore, *memorySessionStore) {
	t.Helper()
	users := newMemoryUserStore()
	sessions := newMemorySessionStore()
	service := NewService(users, sessions, ServiceOptions{
		TokenTTL:          2 * time.Hour,
		AllowRegistration: allowRegistration,
	})
	return service, users, sessions
}

func TestRegister(t *testing.T) {
	service, users, _ := newTestService(t, true)

	user, err := service.Register(context.Background(), "  Alice  ", "password123", "")
	if err != nil {
		t.Fatalf("Register() 返回错误: %v", err)
	}
	if user.ID == 0 {
		t.Fatal("Register() 应返回用户 id")
	}
	if user.Username != "alice" {
		t.Fatalf("username = %q，期望 alice", user.Username)
	}
	if user.DisplayName != "alice" {
		t.Fatalf("display_name 为空时应回退为用户名，实际 %q", user.DisplayName)
	}
	if user.Role != RoleUser || !user.Enabled {
		t.Fatalf("注册用户默认状态不符合预期: %+v", user)
	}

	record, err := users.GetUserByID(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if record.PasswordHash == "password123" {
		t.Fatal("数据库不应保存明文密码")
	}
	if !VerifyPassword(record.PasswordHash, "password123") {
		t.Fatal("保存的密码哈希无法校验原密码")
	}

	if _, err := service.Register(context.Background(), "alice", "password123", ""); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("重复注册错误 = %v，期望 ErrUsernameTaken", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	service, _, _ := newTestService(t, true)

	cases := []struct {
		name      string
		username  string
		password  string
		wantError bool
	}{
		{name: "用户名太短", username: "ab", password: "password123", wantError: true},
		{name: "用户名太长", username: strings.Repeat("a", 33), password: "password123", wantError: true},
		{name: "用户名含非法字符", username: "bad name", password: "password123", wantError: true},
		{name: "用户名以符号开头", username: ".alice", password: "password123", wantError: true},
		{name: "密码太短", username: "alice", password: "short", wantError: true},
		{name: "密码超过 bcrypt 上限", username: "alice", password: strings.Repeat("x", 73), wantError: true},
		{name: "合法用户名和密码", username: "valid.user_1-2", password: "password123", wantError: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.Register(context.Background(), tc.username, tc.password, "")
			if tc.wantError {
				var validation *ValidationError
				if !errors.As(err, &validation) {
					t.Fatalf("错误 = %v，期望 ValidationError", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Register() 返回错误: %v", err)
			}
		})
	}
}

func TestRegisterDisabled(t *testing.T) {
	service, _, _ := newTestService(t, false)
	if _, err := service.Register(context.Background(), "alice", "password123", ""); !errors.Is(err, ErrRegistrationDisabled) {
		t.Fatalf("错误 = %v，期望 ErrRegistrationDisabled", err)
	}
}

func TestLoginAndAuthenticate(t *testing.T) {
	service, _, sessions := newTestService(t, true)
	ctx := context.Background()

	registered, err := service.Register(ctx, "alice", "password123", "Alice")
	if err != nil {
		t.Fatalf("Register() 返回错误: %v", err)
	}

	result, err := service.Login(ctx, " ALICE ", "password123")
	if err != nil {
		t.Fatalf("Login() 返回错误: %v", err)
	}
	if result.Token == "" {
		t.Fatal("Login() 应返回 Token")
	}
	if result.User.ID != registered.ID {
		t.Fatalf("登录用户 id = %d，期望 %d", result.User.ID, registered.ID)
	}
	if time.Until(result.ExpiresAt) <= time.Hour {
		t.Fatalf("expires_at 过近: %v", result.ExpiresAt)
	}
	if sessions.count() != 1 {
		t.Fatalf("会话数量 = %d，期望 1", sessions.count())
	}

	authenticated, err := service.Authenticate(ctx, result.Token)
	if err != nil {
		t.Fatalf("Authenticate() 返回错误: %v", err)
	}
	if authenticated.ID != registered.ID || authenticated.Username != "alice" {
		t.Fatalf("Authenticate() 用户 = %+v", authenticated)
	}

	if _, err := service.Login(ctx, "alice", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("密码错误错误 = %v，期望 ErrInvalidCredentials", err)
	}
	if _, err := service.Login(ctx, "ghost", "password123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("用户不存在错误 = %v，期望 ErrInvalidCredentials", err)
	}
	if _, err := service.Authenticate(ctx, "unknown-token"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("未知 Token 错误 = %v，期望 ErrSessionNotFound", err)
	}
	if _, err := service.Authenticate(ctx, ""); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("空 Token 错误 = %v，期望 ErrSessionNotFound", err)
	}

	// 两个用户各自登录，Token 互不影响。
	second, err := service.Login(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("第二次 Login() 返回错误: %v", err)
	}
	if second.Token == result.Token {
		t.Fatal("两次登录不应得到相同 Token")
	}
}

func TestLoginDisabledUser(t *testing.T) {
	service, users, _ := newTestService(t, false)
	ctx := context.Background()

	hash, err := HashPassword("password123")
	if err != nil {
		t.Fatalf("HashPassword() 返回错误: %v", err)
	}
	id, err := users.CreateUser(ctx, UserRecord{
		User: User{
			Username:    "disabled",
			DisplayName: "Disabled",
			Role:        RoleUser,
			Enabled:     false,
			CreatedAt:   time.Now().UTC(),
		},
		PasswordHash: hash,
	})
	if err != nil {
		t.Fatalf("CreateUser() 返回错误: %v", err)
	}
	_ = id

	if _, err := service.Login(ctx, "disabled", "password123"); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("禁用用户登录错误 = %v，期望 ErrUserDisabled", err)
	}
}

func TestSessionStoreErrorsAreClassified(t *testing.T) {
	service, _, sessions := newTestService(t, true)
	ctx := context.Background()
	if _, err := service.Register(ctx, "alice", "password123", ""); err != nil {
		t.Fatalf("Register() 返回错误: %v", err)
	}

	sessions.saveErr = errors.New("redis is down")
	if _, err := service.Login(ctx, "alice", "password123"); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("保存会话失败错误 = %v，期望 ErrSessionStore", err)
	}
	sessions.saveErr = nil

	result, err := service.Login(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("Login() 返回错误: %v", err)
	}

	sessions.getErr = errors.New("redis is down")
	if _, err := service.Authenticate(ctx, result.Token); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("读取会话失败错误 = %v，期望 ErrSessionStore", err)
	}
	sessions.getErr = nil

	// Redis 中保存的值若显示用户已被禁用，也按无效会话处理。
	sessions.sessions[result.Token] = User{ID: result.User.ID, Username: "alice", Enabled: false}
	if _, err := service.Authenticate(ctx, result.Token); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("禁用用户快照错误 = %v，期望 ErrSessionNotFound", err)
	}
}

func TestLogout(t *testing.T) {
	service, _, sessions := newTestService(t, true)
	ctx := context.Background()
	if _, err := service.Register(ctx, "alice", "password123", ""); err != nil {
		t.Fatalf("Register() 返回错误: %v", err)
	}
	result, err := service.Login(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("Login() 返回错误: %v", err)
	}

	if err := service.Logout(ctx, result.Token, result.User.ID); err != nil {
		t.Fatalf("Logout() 返回错误: %v", err)
	}
	if _, err := service.Authenticate(ctx, result.Token); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("退出后 Authenticate() 错误 = %v，期望 ErrSessionNotFound", err)
	}
	if sessions.count() != 0 {
		t.Fatalf("退出后会话数量 = %d，期望 0", sessions.count())
	}
}

func TestAdminCreateUser(t *testing.T) {
	service, users, _ := newTestService(t, false)
	ctx := context.Background()

	user, err := service.CreateUser(ctx, CreateUserInput{
		Username:    "Admin",
		Password:    "password123",
		DisplayName: "",
		Role:        " ADMIN ",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateUser() 返回错误: %v", err)
	}
	if user.Username != "admin" || user.Role != RoleAdmin || !user.Enabled {
		t.Fatalf("管理员用户不符合预期: %+v", user)
	}
	if user.DisplayName != "admin" {
		t.Fatalf("display_name = %q，期望回退为 username", user.DisplayName)
	}
	record, err := users.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if record.PasswordHash == "password123" || !VerifyPassword(record.PasswordHash, "password123") {
		t.Fatal("管理员创建的密码应被 bcrypt 哈希保存")
	}

	if _, err := service.CreateUser(ctx, CreateUserInput{
		Username: "bob", Password: "password123", Role: "root", Enabled: true,
	}); err == nil {
		t.Fatal("非法角色应返回 ValidationError")
	}
}

func TestUpdateUserRevokesSessions(t *testing.T) {
	service, _, sessions := newTestService(t, true)
	ctx := context.Background()

	newUserWithTokens := func(t *testing.T, username string) (User, []LoginResult) {
		t.Helper()
		if _, err := service.Register(ctx, username, "password123", ""); err != nil {
			t.Fatalf("Register() 返回错误: %v", err)
		}
		first, err := service.Login(ctx, username, "password123")
		if err != nil {
			t.Fatalf("Login() 返回错误: %v", err)
		}
		second, err := service.Login(ctx, username, "password123")
		if err != nil {
			t.Fatalf("Login() 返回错误: %v", err)
		}
		return first.User, []LoginResult{first, second}
	}

	t.Run("修改展示名不吊销会话", func(t *testing.T) {
		user, logins := newUserWithTokens(t, "rename-user")
		newName := "New Name"
		updated, err := service.UpdateUser(ctx, user.ID, UpdateUserInput{DisplayName: &newName})
		if err != nil {
			t.Fatalf("UpdateUser() 返回错误: %v", err)
		}
		if updated.DisplayName != newName {
			t.Fatalf("display_name = %q，期望 %q", updated.DisplayName, newName)
		}
		if _, err := service.Authenticate(ctx, logins[0].Token); err != nil {
			t.Fatalf("修改展示名不应吊销会话: %v", err)
		}
	})

	t.Run("禁用用户吊销全部会话", func(t *testing.T) {
		user, logins := newUserWithTokens(t, "disable-user")
		disabled := false
		updated, err := service.UpdateUser(ctx, user.ID, UpdateUserInput{Enabled: &disabled})
		if err != nil {
			t.Fatalf("UpdateUser() 返回错误: %v", err)
		}
		if updated.Enabled {
			t.Fatal("用户应被禁用")
		}
		for _, login := range logins {
			if _, err := service.Authenticate(ctx, login.Token); !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("禁用后 Token 应失效，错误 = %v", err)
			}
		}
		if _, err := service.Login(ctx, "disable-user", "password123"); !errors.Is(err, ErrUserDisabled) {
			t.Fatalf("禁用用户登录错误 = %v，期望 ErrUserDisabled", err)
		}
	})

	t.Run("修改密码吊销全部会话", func(t *testing.T) {
		user, logins := newUserWithTokens(t, "password-user")
		newPassword := "new-password-456"
		if _, err := service.UpdateUser(ctx, user.ID, UpdateUserInput{Password: &newPassword}); err != nil {
			t.Fatalf("UpdateUser() 返回错误: %v", err)
		}
		for _, login := range logins {
			if _, err := service.Authenticate(ctx, login.Token); !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("改密后 Token 应失效，错误 = %v", err)
			}
		}
		if _, err := service.Login(ctx, "password-user", "password123"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("旧密码登录错误 = %v，期望 ErrInvalidCredentials", err)
		}
		if _, err := service.Login(ctx, "password-user", newPassword); err != nil {
			t.Fatalf("新密码登录失败: %v", err)
		}
	})

	t.Run("变更角色吊销全部会话", func(t *testing.T) {
		user, logins := newUserWithTokens(t, "role-user")
		admin := RoleAdmin
		updated, err := service.UpdateUser(ctx, user.ID, UpdateUserInput{Role: &admin})
		if err != nil {
			t.Fatalf("UpdateUser() 返回错误: %v", err)
		}
		if updated.Role != RoleAdmin {
			t.Fatalf("role = %q，期望 admin", updated.Role)
		}
		for _, login := range logins {
			if _, err := service.Authenticate(ctx, login.Token); !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("角色变更后 Token 应失效，错误 = %v", err)
			}
		}
	})

	t.Run("值未变化时不吊销会话", func(t *testing.T) {
		user, logins := newUserWithTokens(t, "noop-user")
		name := user.DisplayName
		if _, err := service.UpdateUser(ctx, user.ID, UpdateUserInput{DisplayName: &name}); err != nil {
			t.Fatalf("UpdateUser() 返回错误: %v", err)
		}
		if _, err := service.Authenticate(ctx, logins[0].Token); err != nil {
			t.Fatalf("无实际变化时不应吊销会话: %v", err)
		}
	})

	t.Run("没有可更新字段", func(t *testing.T) {
		_, err := service.UpdateUser(ctx, 1, UpdateUserInput{})
		var validation *ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("错误 = %v，期望 ValidationError", err)
		}
	})

	t.Run("吊销失败时不修改用户", func(t *testing.T) {
		user, _ := newUserWithTokens(t, "fail-user")
		// 用一个会在 DeleteAll 时失败的会话存储包装一下。
		failing := &deleteAllFailingStore{SessionStore: sessions}
		failingService := NewService(service.users, failing, ServiceOptions{TokenTTL: time.Hour})
		disabled := false
		if _, err := failingService.UpdateUser(ctx, user.ID, UpdateUserInput{Enabled: &disabled}); !errors.Is(err, ErrSessionStore) {
			t.Fatalf("错误 = %v，期望 ErrSessionStore", err)
		}
		current, err := service.GetUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("GetUser() 返回错误: %v", err)
		}
		if !current.Enabled {
			t.Fatal("吊销会话失败时不应修改数据库中的启用状态")
		}
	})

	t.Run("删除用户吊销会话并删除记录", func(t *testing.T) {
		user, logins := newUserWithTokens(t, "delete-user")
		if err := service.DeleteUser(ctx, user.ID); err != nil {
			t.Fatalf("DeleteUser() 返回错误: %v", err)
		}
		for _, login := range logins {
			if _, err := service.Authenticate(ctx, login.Token); !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("删除用户后 Token 应失效，错误 = %v", err)
			}
		}
		if _, err := service.GetUser(ctx, user.ID); !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("删除后 GetUser() 错误 = %v，期望 ErrUserNotFound", err)
		}
		if err := service.DeleteUser(ctx, user.ID); !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("重复删除错误 = %v，期望 ErrUserNotFound", err)
		}
	})
}

// deleteAllFailingStore 在 DeleteAll 时返回错误，其余操作转发给内层存储。
type deleteAllFailingStore struct {
	SessionStore
}

func (s *deleteAllFailingStore) DeleteAll(context.Context, uint64) error {
	return errors.New("redis is down")
}

func TestListUsers(t *testing.T) {
	service, _, _ := newTestService(t, true)
	ctx := context.Background()
	if _, err := service.Register(ctx, "alice", "password123", ""); err != nil {
		t.Fatalf("Register() 返回错误: %v", err)
	}
	if _, err := service.Register(ctx, "bob", "password123", ""); err != nil {
		t.Fatalf("Register() 返回错误: %v", err)
	}

	users, err := service.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers() 返回错误: %v", err)
	}
	if len(users) != 2 || users[0].Username != "alice" || users[1].Username != "bob" {
		t.Fatalf("ListUsers() = %+v，期望按 id 排序的 alice、bob", users)
	}
}
