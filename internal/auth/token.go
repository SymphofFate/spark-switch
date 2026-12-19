package auth

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

// tokenRandomBytes 是登录 Token 的随机字节数。
// 32 字节（256 位）足以防止猜解；base64url 编码后是 43 个字符。
const tokenRandomBytes = 32

// GenerateToken 生成一个不可预测的随机 Token。
//
// 这里不使用 JWT：Token 本身不携带任何用户信息，也不存在可被反向解码的内容。
// 用户信息只保存在 Redis 的 value 中，Token 只是查找 Redis 的 key。
func GenerateToken() (string, error) {
	var b [tokenRandomBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成随机 Token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
