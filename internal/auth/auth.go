// Package auth 负责校验调用业务 API 的客户端身份。
//
// 当前阶段还没有用户系统和持久化存储，因此这里只支持一组从配置加载的静态 API Key。
// 后续接入用户体系后，可以保持 HTTP 层校验流程不变，把 Key 的查找替换为
// 数据库查询，并在这里扩展出用户、额度等身份信息。
package auth

import (
	"crypto/subtle"
	"strings"
)

// Authenticator 持有允许访问 API 的 Key 集合。
//
// 构造完成后 keys 只读，因此 Authenticator 可以被多个 HTTP 请求 goroutine 并发使用，
// 不需要额外加锁。
type Authenticator struct {
	keys [][]byte
}

// New 根据给定的 Key 创建 Authenticator。
//
// 当前只从配置传入一个固定 Key；支持多个 Key 是为了以后做密钥轮换不必改这里的结构。
// 空字符串（包括只有空白的字符串）会被忽略，避免配置成空值时“空 Key 也能通过”。
func New(keys ...string) *Authenticator {
	normalized := make([][]byte, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		normalized = append(normalized, []byte(key))
	}
	return &Authenticator{keys: normalized}
}

// HasKeys 返回是否至少配置了一个可用的 Key。
// 启动时可以用它判断是否需要提示“未配置 API Key”。
func (a *Authenticator) HasKeys() bool {
	return a != nil && len(a.keys) > 0
}

// Validate 判断客户端提供的 Key 是否匹配任意一个已配置的 Key。
//
// 使用 crypto/subtle.ConstantTimeCompare 做常量时间比较，避免攻击者通过响应耗时
// 逐字节推断 Key；同时遍历全部 Key 而不提前返回，减少通过时间差判断命中的可能。
// Key 为空、未配置任何 Key 或接收者为 nil 时一律返回 false（fail closed）。
func (a *Authenticator) Validate(provided string) bool {
	if a == nil || provided == "" || len(a.keys) == 0 {
		return false
	}

	candidate := []byte(provided)
	matched := 0
	for _, key := range a.keys {
		matched |= subtle.ConstantTimeCompare(candidate, key)
	}
	return matched == 1
}
