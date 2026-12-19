package server

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

// 测试统一使用的已登录 Token 和密码。
// 真实登录时 Token 由 crypto/rand 生成；测试里直接预置一个固定 Token，方便请求头使用。
const (
	testClientToken  = "client-test-token"
	testUserPassword = "test-password-123"
)

// memUserStore 是 auth.UserStore 的内存实现，用于 HTTP 层测试。
type memUserStore struct {
	mu     sync.Mutex
	nextID uint64
	users  map[uint64]auth.UserRecord
}

func newMemUserStore() *memUserStore {
	return &memUserStore{users: make(map[uint64]auth.UserRecord)}
}

func (s *memUserStore) CreateUser(_ context.Context, record auth.UserRecord) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.users {
		if existing.Username == record.Username {
			return 0, auth.ErrUsernameTaken
		}
	}
	s.nextID++
	record.ID = s.nextID
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now().UTC()
	}
	if record.UpdatedAt.IsZero() {
		record.UpdatedAt = record.CreatedAt
	}
	s.users[record.ID] = record
	return record.ID, nil
}

func (s *memUserStore) GetUserByUsername(_ context.Context, username string) (auth.UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.users {
		if record.Username == username {
			return record, nil
		}
	}
	return auth.UserRecord{}, auth.ErrUserNotFound
}

func (s *memUserStore) GetUserByID(_ context.Context, id uint64) (auth.UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.users[id]
	if !ok {
		return auth.UserRecord{}, auth.ErrUserNotFound
	}
	return record, nil
}

func (s *memUserStore) ListUsers(_ context.Context) ([]auth.UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]uint64, 0, len(s.users))
	for id := range s.users {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	records := make([]auth.UserRecord, 0, len(ids))
	for _, id := range ids {
		records = append(records, s.users[id])
	}
	return records, nil
}

func (s *memUserStore) UpdateUser(_ context.Context, record auth.UserRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[record.ID]; !ok {
		return auth.ErrUserNotFound
	}
	for id, existing := range s.users {
		if id != record.ID && existing.Username == record.Username {
			return auth.ErrUsernameTaken
		}
	}
	s.users[record.ID] = record
	return nil
}

func (s *memUserStore) DeleteUser(_ context.Context, id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[id]; !ok {
		return auth.ErrUserNotFound
	}
	delete(s.users, id)
	return nil
}

// memSession 是内存会话的一条记录。
type memSession struct {
	user      auth.User
	expiresAt time.Time
}

// memSessionStore 是 auth.SessionStore 的内存实现。
// failErr 非空时所有操作都返回该错误，用来模拟 Redis 故障。
type memSessionStore struct {
	mu       sync.Mutex
	sessions map[string]memSession
	byUser   map[uint64]map[string]struct{}
	failErr  error
}

func newMemSessionStore() *memSessionStore {
	return &memSessionStore{
		sessions: make(map[string]memSession),
		byUser:   make(map[uint64]map[string]struct{}),
	}
}

func (s *memSessionStore) Save(_ context.Context, token string, user auth.User, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return s.failErr
	}
	if ttl <= 0 {
		ttl = time.Hour
	}
	s.sessions[token] = memSession{user: user, expiresAt: time.Now().Add(ttl)}
	if s.byUser[user.ID] == nil {
		s.byUser[user.ID] = make(map[string]struct{})
	}
	s.byUser[user.ID][token] = struct{}{}
	return nil
}

func (s *memSessionStore) Get(_ context.Context, token string) (auth.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return auth.User{}, s.failErr
	}
	session, ok := s.sessions[token]
	if !ok {
		return auth.User{}, auth.ErrSessionNotFound
	}
	if time.Now().After(session.expiresAt) {
		delete(s.sessions, token)
		delete(s.byUser[session.user.ID], token)
		return auth.User{}, auth.ErrSessionNotFound
	}
	return session.user, nil
}

func (s *memSessionStore) Delete(_ context.Context, token string, userID uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return s.failErr
	}
	session, ok := s.sessions[token]
	if ok {
		delete(s.byUser[session.user.ID], token)
	}
	delete(s.sessions, token)
	if userID != 0 {
		delete(s.byUser[userID], token)
	}
	return nil
}

func (s *memSessionStore) DeleteAll(_ context.Context, userID uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failErr != nil {
		return s.failErr
	}
	for token := range s.byUser[userID] {
		delete(s.sessions, token)
	}
	delete(s.byUser, userID)
	return nil
}

func (s *memSessionStore) setFailure(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failErr = err
}

// testAuthEnv 汇总测试用的鉴权服务与内存存储。
type testAuthEnv struct {
	service  *auth.Service
	users    *memUserStore
	sessions *memSessionStore
	user     auth.User
}

// newTestAuthEnv 创建已启用注册的鉴权服务，并预置一个普通用户和固定 Token。
func newTestAuthEnv(t *testing.T) *testAuthEnv {
	t.Helper()

	users := newMemUserStore()
	sessions := newMemSessionStore()
	service := auth.NewService(users, sessions, auth.ServiceOptions{
		TokenTTL:          time.Hour,
		AllowRegistration: true,
	})

	user, err := service.CreateUser(context.Background(), auth.CreateUserInput{
		Username:    "test-user",
		Password:    testUserPassword,
		DisplayName: "Test User",
		Role:        auth.RoleUser,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("预置测试用户失败: %v", err)
	}
	if err := sessions.Save(context.Background(), testClientToken, user, time.Hour); err != nil {
		t.Fatalf("预置测试会话失败: %v", err)
	}

	return &testAuthEnv{
		service:  service,
		users:    users,
		sessions: sessions,
		user:     user,
	}
}

// newTestAuthService 只返回鉴权服务，供不关心用户细节的测试使用。
func newTestAuthService(t *testing.T) *auth.Service {
	t.Helper()
	return newTestAuthEnv(t).service
}

// createUser 通过服务创建一个用户。
func (e *testAuthEnv) createUser(t *testing.T, username, password, role string, enabled bool) auth.User {
	t.Helper()
	user, err := e.service.CreateUser(context.Background(), auth.CreateUserInput{
		Username: username,
		Password: password,
		Role:     role,
		Enabled:  enabled,
	})
	if err != nil {
		t.Fatalf("创建测试用户 %q 失败: %v", username, err)
	}
	return user
}

// login 调用登录服务并返回登录结果。
func (e *testAuthEnv) login(t *testing.T, username, password string) auth.LoginResult {
	t.Helper()
	result, err := e.service.Login(context.Background(), username, password)
	if err != nil {
		t.Fatalf("测试用户 %q 登录失败: %v", username, err)
	}
	return result
}
