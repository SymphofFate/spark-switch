package auth

import (
	"encoding/base64"
	"testing"
)

func TestGenerateToken(t *testing.T) {
	seen := make(map[string]struct{})
	for i := 0; i < 100; i++ {
		token, err := GenerateToken()
		if err != nil {
			t.Fatalf("GenerateToken() 返回错误: %v", err)
		}
		if len(token) != 43 {
			t.Fatalf("Token 长度 = %d，期望 43（32 字节随机数的 base64url 编码）", len(token))
		}
		if _, err := base64.RawURLEncoding.DecodeString(token); err != nil {
			t.Fatalf("Token 不是合法的 base64url: %v", err)
		}
		if _, exists := seen[token]; exists {
			t.Fatalf("连续生成了重复 Token: %s", token)
		}
		seen[token] = struct{}{}
	}
}

func TestHashAndVerifyPassword(t *testing.T) {
	const password = "password123"
	first, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword() 返回错误: %v", err)
	}
	second, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword() 返回错误: %v", err)
	}
	if first == second {
		t.Fatal("bcrypt 每次应使用随机盐，两次哈希不应相同")
	}
	if !VerifyPassword(first, password) {
		t.Fatal("VerifyPassword() 应校验成功")
	}
	if VerifyPassword(first, "wrong-password") {
		t.Fatal("VerifyPassword() 对错误密码应返回 false")
	}
	if VerifyPassword("not-a-bcrypt-hash", password) {
		t.Fatal("VerifyPassword() 对非法哈希应返回 false")
	}
}

func TestHashPasswordRejectsTooLongPassword(t *testing.T) {
	// bcrypt 只使用前 72 字节；超过上限应明确报错，避免用户误以为完整密码被使用。
	long := make([]byte, MaxPasswordBytes+1)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := HashPassword(string(long)); err == nil {
		t.Fatal("超过 72 字节的密码应返回错误")
	}
}
