package auth

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestRedisStore(t *testing.T) (*RedisSessionStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = client.Close()
	})
	return NewRedisSessionStore(client), mr
}

func TestRedisSessionStoreSaveAndGet(t *testing.T) {
	store, mr := newTestRedisStore(t)
	ctx := context.Background()

	user := User{
		ID:          7,
		Username:    "alice",
		DisplayName: "Alice",
		Role:        RoleUser,
		Enabled:     true,
		CreatedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	const token = "test-token-1"
	const ttl = 30 * time.Minute
	if err := store.Save(ctx, token, user, ttl); err != nil {
		t.Fatalf("Save() 返回错误: %v", err)
	}

	tokenKey := "spark:auth:token:" + token
	if !mr.Exists(tokenKey) {
		t.Fatalf("Redis 中缺少会话 key %q", tokenKey)
	}
	raw, err := mr.Get(tokenKey)
	if err != nil {
		t.Fatalf("读取会话 key 失败: %v", err)
	}
	// value 必须是用户信息 JSON，而不是 JWT 之类的密文；且不包含密码哈希。
	var stored User
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatalf("会话 value 不是用户信息 JSON: %v，原始值: %s", err, raw)
	}
	if stored.ID != user.ID || stored.Username != user.Username || stored.DisplayName != user.DisplayName || stored.Role != user.Role {
		t.Fatalf("会话 value 用户信息不符合预期: %+v", stored)
	}
	if got := mr.TTL(tokenKey); got != ttl {
		t.Fatalf("会话 TTL = %v，期望 %v", got, ttl)
	}

	indexKey := "spark:auth:user:tokens:7"
	if !mr.Exists(indexKey) {
		t.Fatalf("Redis 中缺少用户 Token 索引 %q", indexKey)
	}
	if got := mr.TTL(indexKey); got != ttl+time.Hour {
		t.Fatalf("用户 Token 索引 TTL = %v，期望 %v", got, ttl+time.Hour)
	}

	got, err := store.Get(ctx, token)
	if err != nil {
		t.Fatalf("Get() 返回错误: %v", err)
	}
	if got.ID != user.ID || got.Username != user.Username || got.Role != user.Role {
		t.Fatalf("Get() = %+v，期望 %+v", got, user)
	}

	if _, err := store.Get(ctx, "unknown-token"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("未知 Token 错误 = %v，期望 ErrSessionNotFound", err)
	}
	if _, err := store.Get(ctx, ""); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("空 Token 错误 = %v，期望 ErrSessionNotFound", err)
	}

	// TTL 到期后 Token 不再有效。
	mr.FastForward(ttl + time.Second)
	if _, err := store.Get(ctx, token); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("过期 Token 错误 = %v，期望 ErrSessionNotFound", err)
	}
}

func TestRedisSessionStoreDisabledUserOrCorruptValue(t *testing.T) {
	store, mr := newTestRedisStore(t)
	ctx := context.Background()

	disabled := User{ID: 8, Username: "disabled", Role: RoleUser, Enabled: false}
	if err := store.Save(ctx, "disabled-token", disabled, time.Hour); err != nil {
		t.Fatalf("Save() 返回错误: %v", err)
	}
	if _, err := store.Get(ctx, "disabled-token"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("禁用用户会话错误 = %v，期望 ErrSessionNotFound", err)
	}

	mr.Set("spark:auth:token:corrupt-token", "not-json")
	if _, err := store.Get(ctx, "corrupt-token"); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("损坏 value 错误 = %v，期望 ErrSessionStore", err)
	}

	mr.Set("spark:auth:token:no-id-token", `{"username":"no-id","enabled":true}`)
	if _, err := store.Get(ctx, "no-id-token"); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("缺少 id 的 value 错误 = %v，期望 ErrSessionStore", err)
	}
}

func TestRedisSessionStoreDelete(t *testing.T) {
	store, mr := newTestRedisStore(t)
	ctx := context.Background()
	user := User{ID: 9, Username: "alice", Role: RoleUser, Enabled: true}

	if err := store.Save(ctx, "token-1", user, time.Hour); err != nil {
		t.Fatalf("Save() 返回错误: %v", err)
	}
	if err := store.Save(ctx, "token-2", user, time.Hour); err != nil {
		t.Fatalf("Save() 返回错误: %v", err)
	}

	if err := store.Delete(ctx, "token-1", user.ID); err != nil {
		t.Fatalf("Delete() 返回错误: %v", err)
	}
	if mr.Exists("spark:auth:token:token-1") {
		t.Fatal("Delete() 后会话 key 仍存在")
	}
	if _, err := store.Get(ctx, "token-1"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("删除后 Get() 错误 = %v，期望 ErrSessionNotFound", err)
	}
	// 同一用户的其他 Token 不受影响。
	if _, err := store.Get(ctx, "token-2"); err != nil {
		t.Fatalf("删除单个 Token 不应影响其他 Token: %v", err)
	}
	members, err := store.client.SMembers(ctx, "spark:auth:user:tokens:9").Result()
	if err != nil {
		t.Fatalf("读取索引失败: %v", err)
	}
	if len(members) != 1 || members[0] != "token-2" {
		t.Fatalf("用户 Token 索引 = %v，期望只剩 token-2", members)
	}

	if err := store.Delete(ctx, "not-exist", user.ID); err != nil {
		t.Fatalf("删除不存在的 Token 不应报错: %v", err)
	}
}

func TestRedisSessionStoreDeleteAll(t *testing.T) {
	store, mr := newTestRedisStore(t)
	ctx := context.Background()

	userA := User{ID: 11, Username: "alice", Role: RoleUser, Enabled: true}
	userB := User{ID: 12, Username: "bob", Role: RoleUser, Enabled: true}
	for _, token := range []string{"a-1", "a-2"} {
		if err := store.Save(ctx, token, userA, time.Hour); err != nil {
			t.Fatalf("Save() 返回错误: %v", err)
		}
	}
	if err := store.Save(ctx, "b-1", userB, time.Hour); err != nil {
		t.Fatalf("Save() 返回错误: %v", err)
	}

	if err := store.DeleteAll(ctx, userA.ID); err != nil {
		t.Fatalf("DeleteAll() 返回错误: %v", err)
	}
	for _, token := range []string{"a-1", "a-2"} {
		if _, err := store.Get(ctx, token); !errors.Is(err, ErrSessionNotFound) {
			t.Fatalf("吊销后 Token %q 错误 = %v，期望 ErrSessionNotFound", token, err)
		}
	}
	if mr.Exists("spark:auth:user:tokens:11") {
		t.Fatal("吊销后用户 Token 索引仍存在")
	}
	// 其他用户的会话不受影响。
	if _, err := store.Get(ctx, "b-1"); err != nil {
		t.Fatalf("吊销用户 A 的会话不应影响用户 B: %v", err)
	}
	if err := store.DeleteAll(ctx, 0); err != nil {
		t.Fatalf("DeleteAll(0) 应直接返回 nil: %v", err)
	}
}

func TestRedisSessionStoreUnavailable(t *testing.T) {
	store, _ := newTestRedisStore(t)
	ctx := context.Background()
	if err := store.client.Close(); err != nil {
		t.Fatalf("关闭测试客户端失败: %v", err)
	}

	user := User{ID: 1, Username: "alice", Role: RoleUser, Enabled: true}
	if err := store.Save(ctx, "token", user, time.Hour); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("Save() 错误 = %v，期望 ErrSessionStore", err)
	}
	if _, err := store.Get(ctx, "token"); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("Get() 错误 = %v，期望 ErrSessionStore", err)
	}
	if err := store.Delete(ctx, "token", user.ID); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("Delete() 错误 = %v，期望 ErrSessionStore", err)
	}
	if err := store.DeleteAll(ctx, user.ID); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("DeleteAll() 错误 = %v，期望 ErrSessionStore", err)
	}
}

func TestRedisSessionStoreValidation(t *testing.T) {
	store, _ := newTestRedisStore(t)
	ctx := context.Background()
	user := User{ID: 1, Username: "alice", Role: RoleUser, Enabled: true}

	if err := store.Save(ctx, "", user, time.Hour); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("空 Token 保存错误 = %v，期望 ErrSessionStore", err)
	}
	if err := store.Save(ctx, "token", user, 0); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("零 TTL 保存错误 = %v，期望 ErrSessionStore", err)
	}
	var nilStore *RedisSessionStore
	if _, err := nilStore.Get(ctx, "token"); !errors.Is(err, ErrSessionStore) {
		t.Fatalf("nil store Get() 错误 = %v，期望 ErrSessionStore", err)
	}
}
