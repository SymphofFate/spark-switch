package auth

import (
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// 密码长度限制：
//   - 至少 8 个字节，避免过于简单的密码；
//   - 最多 72 个字节，因为 bcrypt 只使用前 72 字节，超过部分会被忽略，
//     明确拒绝可以让用户知道自己的密码没有被完整使用。
const (
	MinPasswordBytes = 8
	MaxPasswordBytes = 72
)

// validatePassword 校验密码策略。这里的长度按字节计算，与 bcrypt 的限制一致。
func validatePassword(password string) error {
	if len(password) < MinPasswordBytes || len(password) > MaxPasswordBytes {
		return &ValidationError{
			Message: fmt.Sprintf("password must be %d-%d bytes", MinPasswordBytes, MaxPasswordBytes),
		}
	}
	return nil
}

// HashPassword 使用 bcrypt 生成密码哈希。
// bcrypt 会为每次调用生成随机盐，因此相同密码得到的哈希也不同。
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("生成密码哈希: %w", err)
	}
	return string(hash), nil
}

// VerifyPassword 判断明文密码是否与 bcrypt 哈希匹配。
func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
