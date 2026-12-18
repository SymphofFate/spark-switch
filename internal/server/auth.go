package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

// requireAPIKey 返回一个鉴权中间件：要求请求携带合法的 Bearer API Key。
//
// 只把它挂在需要保护的业务 API 路由组（/v1/）上，/healthz 这类运维探针不经过鉴权。
// 后续新增的 /v1 接口只要注册到该路由组内，就会在进入 handler 前统一先校验 Key。
func requireAPIKey(authenticator *auth.Authenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok || !authenticator.Validate(key) {
				// 不在响应中回显客户端传入的 Key，也不把 Key 写入日志；
				// 访问日志中间件只会记录请求方法、路径和 401 状态码。
				writeUnauthorized(w)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// bearerToken 从 "Bearer <key>" 形式的 Authorization 头中提取 Key。
//
// 按 RFC 6750，认证方案名（Bearer）大小写不敏感；
// strings.Fields 兼容多个空格或 Tab，同时要求整段只有 scheme 和 token 两部分，
// 避免把 "Bearer key extra" 这类格式误判为合法。
func bearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

// writeUnauthorized 写出 401 响应。
// 响应头遵循 RFC 6750：401 时应带上 WWW-Authenticate。
func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": "invalid or missing API key",
	})
}
