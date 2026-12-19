package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis 中会话相关的 key 前缀与结构：
//
//	spark:auth:token:<token>      -> value 是用户信息 JSON（User），并带 TTL
//	spark:auth:user:tokens:<uid>  -> set，记录该用户当前所有有效 Token 的索引
//
// 第一个 key 就是“key 是 Token、value 是用户信息”的会话本体。
// 第二个 key 只用于在禁用用户、修改密码、删除用户时批量吊销该用户的全部 Token，
// 避免使用 KEYS/SCAN 遍历整个 Redis。两个 key 都会设置过期时间。
const (
	defaultRedisKeyPrefix = "spark:auth:"
	tokenKeyPrefix        = "token:"
	userTokensKeyPrefix   = "user:tokens:"
)

// RedisSessionStore 使用 Redis 保存登录会话。
//
// 它实现了 SessionStore，并可以被多个请求 goroutine 并发使用；
// go-redis 的 Client 本身是并发安全的，连接池由 client 管理。
type RedisSessionStore struct {
	client *redis.Client
	prefix string
}

// 编译期确认 RedisSessionStore 实现了 SessionStore。
var _ SessionStore = (*RedisSessionStore)(nil)

// NewRedisSessionStore 基于已配置好的 go-redis 客户端创建会话存储。
func NewRedisSessionStore(client *redis.Client) *RedisSessionStore {
	return &RedisSessionStore{client: client, prefix: defaultRedisKeyPrefix}
}

func (s *RedisSessionStore) tokenKey(token string) string {
	return s.prefix + tokenKeyPrefix + token
}

func (s *RedisSessionStore) tokenKeyPrefix() string {
	return s.prefix + tokenKeyPrefix
}

func (s *RedisSessionStore) userTokensKey(userID uint64) string {
	return s.prefix + userTokensKeyPrefix + strconv.FormatUint(userID, 10)
}

func (s *RedisSessionStore) ready() error {
	if s == nil || s.client == nil {
		return fmt.Errorf("%w: Redis 客户端未初始化", ErrSessionStore)
	}
	return nil
}

// Save 保存会话：SET token -> 用户信息 JSON（带 TTL），同时把 Token 加入该用户的索引集合。
//
// 使用 TxPipeline（MULTI/EXEC）让两个写操作原子执行，避免出现
// “Token 已写入但索引里没有”的情况，否则后续吊销会话时会漏掉这个 Token。
func (s *RedisSessionStore) Save(ctx context.Context, token string, user User, ttl time.Duration) error {
	if err := s.ready(); err != nil {
		return err
	}
	if token == "" {
		return fmt.Errorf("%w: Token 不能为空", ErrSessionStore)
	}
	if ttl <= 0 {
		return fmt.Errorf("%w: 会话 TTL 必须大于 0", ErrSessionStore)
	}
	if user.ID == 0 {
		return fmt.Errorf("%w: 用户信息缺少 id", ErrSessionStore)
	}
	payload, err := json.Marshal(user)
	if err != nil {
		return fmt.Errorf("序列化会话用户信息: %w", err)
	}

	// 索引的过期时间比单条会话略长，保证在会话有效期内索引一定存在；
	// 每次登录都会刷新索引 TTL，最晚过期的会话也不会比它更晚。
	indexTTL := ttl + time.Hour
	pipe := s.client.TxPipeline()
	pipe.Set(ctx, s.tokenKey(token), payload, ttl)
	pipe.SAdd(ctx, s.userTokensKey(user.ID), token)
	pipe.Expire(ctx, s.userTokensKey(user.ID), indexTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("%w: 保存会话: %w", ErrSessionStore, err)
	}
	return nil
}

// Get 按 Token 读取会话用户信息。
//
// Redis 中不存在该 key（从未登录、已登出、已过期、已被吊销）返回 ErrSessionNotFound；
// 其他错误（连接失败、超时、数据损坏）返回 ErrSessionStore，调用方应返回 503 而不是 401。
func (s *RedisSessionStore) Get(ctx context.Context, token string) (User, error) {
	if err := s.ready(); err != nil {
		return User{}, err
	}
	if token == "" {
		return User{}, ErrSessionNotFound
	}

	raw, err := s.client.Get(ctx, s.tokenKey(token)).Bytes()
	if errors.Is(err, redis.Nil) {
		return User{}, ErrSessionNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("%w: 读取会话: %w", ErrSessionStore, err)
	}

	var user User
	if err := json.Unmarshal(raw, &user); err != nil {
		return User{}, fmt.Errorf("%w: 解析会话用户信息: %w", ErrSessionStore, err)
	}
	if user.ID == 0 {
		return User{}, fmt.Errorf("%w: 会话用户信息缺少 id", ErrSessionStore)
	}
	if !user.Enabled {
		// 正常情况下禁用用户时已经吊销了会话；这里再防御一次，
		// 避免管理员刚禁用账号但 Redis 中还残留旧值时可继续访问。
		return User{}, ErrSessionNotFound
	}
	return user, nil
}

// Delete 删除单个 Token（退出登录），并从用户 Token 索引中移除它。
func (s *RedisSessionStore) Delete(ctx context.Context, token string, userID uint64) error {
	if err := s.ready(); err != nil {
		return err
	}
	if token == "" {
		return nil
	}

	pipe := s.client.TxPipeline()
	pipe.Del(ctx, s.tokenKey(token))
	if userID != 0 {
		pipe.SRem(ctx, s.userTokensKey(userID), token)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("%w: 删除会话: %w", ErrSessionStore, err)
	}
	return nil
}

// deleteUserSessionsScript 原子地读取用户 Token 索引、删除每条 Token 对应的会话 key，
// 再删除索引本身。使用 Lua 脚本避免“读取索引后、删除前又有新登录写入 Token”的竞态。
var deleteUserSessionsScript = redis.NewScript(`
local tokens = redis.call('SMEMBERS', KEYS[1])
for i = 1, #tokens do
	redis.call('DEL', ARGV[1] .. tokens[i])
end
redis.call('DEL', KEYS[1])
return #tokens
`)

// DeleteAll 删除某个用户的全部会话。
// 用于禁用账号、修改密码、变更角色和删除用户：这些操作必须立即让旧 Token 失效。
func (s *RedisSessionStore) DeleteAll(ctx context.Context, userID uint64) error {
	if err := s.ready(); err != nil {
		return err
	}
	if userID == 0 {
		return nil
	}

	if _, err := deleteUserSessionsScript.Run(
		ctx,
		s.client,
		[]string{s.userTokensKey(userID)},
		s.tokenKeyPrefix(),
	).Result(); err != nil {
		return fmt.Errorf("%w: 吊销用户会话: %w", ErrSessionStore, err)
	}
	return nil
}
