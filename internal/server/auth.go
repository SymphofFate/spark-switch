package server

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

// requireUser 返回客户端鉴权中间件：要求请求携带合法的登录 Token。
//
// Token 是不透明的随机字符串，只作为 Redis 的 key 使用；对应的 value 是用户信息。
// 校验成功后会：
//   - 把会话（用户信息 + Token）放入请求 context，handler 可以用 auth.UserFromContext 读取；
//   - 把用户 ID 写入请求状态，供访问日志和 request_logs 记录 user_id。
//
// 只把该中间件挂在 /v1/ 业务路由组上；/v1/auth/register 和 /v1/auth/login 是公开接口，
// 不经过它。/healthz 也不经过鉴权。
func requireUser(service *auth.Service, baseLogger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if service == nil {
				loggerForRequest(r, baseLogger).Error("鉴权服务未初始化")
				writeJSONError(w, http.StatusServiceUnavailable, "authentication service unavailable")
				return
			}

			token, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok {
				writeUnauthorizedMessage(w, "invalid or missing token")
				return
			}

			user, err := service.Authenticate(r.Context(), token)
			if err != nil {
				if errors.Is(err, auth.ErrSessionNotFound) {
					writeUnauthorizedMessage(w, "invalid or missing token")
					return
				}
				// Redis 故障等内部错误不能当作 Token 无效，否则会让用户误以为需要重新登录。
				loggerForRequest(r, baseLogger).Error("鉴权服务异常", "error", err)
				writeJSONError(w, http.StatusServiceUnavailable, "authentication service unavailable")
				return
			}

			r = attachSession(r, token, user)
			next.ServeHTTP(w, r)
		})
	}
}

// requireAdmin 返回管理接口鉴权中间件。
//
// 管理接口接受两种凭证：
//  1. SPARK_ADMIN_API_KEY（运维/引导用管理 Key），使用常量时间比较；
//  2. 角色为 admin 的用户登录 Token（保存在 Redis，用户被禁用/降级时会立即吊销）。
//
// 普通用户的登录 Token 不能访问管理接口，返回 403。
func requireAdmin(adminAuthenticator *auth.Authenticator, service *auth.Service, baseLogger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok {
				writeUnauthorized(w)
				return
			}

			if adminAuthenticator != nil && adminAuthenticator.Validate(token) {
				next.ServeHTTP(w, r)
				return
			}

			if service != nil {
				user, err := service.Authenticate(r.Context(), token)
				if err == nil {
					if user.Role != auth.RoleAdmin {
						writeJSONError(w, http.StatusForbidden, "admin privileges required")
						return
					}
					r = attachSession(r, token, user)
					next.ServeHTTP(w, r)
					return
				}
				if !errors.Is(err, auth.ErrSessionNotFound) {
					loggerForRequest(r, baseLogger).Error("管理接口鉴权服务异常", "error", err)
					writeJSONError(w, http.StatusServiceUnavailable, "authentication service unavailable")
					return
				}
			}

			writeUnauthorized(w)
		})
	}
}

// attachSession 把已鉴权的会话放入请求 context，并把用户 ID 写入请求状态。
// 同一次请求的访问日志中间件持有同一个 requestState 指针，因此这里写入后，
// 外层中间件在请求结束后就能拿到 user_id 并写入日志和 request_logs。
func attachSession(r *http.Request, token string, user auth.User) *http.Request {
	if state := requestStateFromContext(r.Context()); state != nil {
		state.UserID = user.ID
	}
	return r.WithContext(auth.WithSession(r.Context(), auth.Session{User: user, Token: token}))
}

// loggerForRequest 优先使用 accessLog 放入 context 的请求级 logger
// （带 request_id），直接调用 handler 时退回基础 logger。
func loggerForRequest(r *http.Request, fallback *slog.Logger) *slog.Logger {
	if state := requestStateFromContext(r.Context()); state != nil && state.Logger != nil {
		return state.Logger
	}
	return fallback
}

// bearerToken 从 "Bearer <token>" 形式的 Authorization 头中提取凭证。
//
// 按 RFC 6750，认证方案名（Bearer）大小写不敏感；
// strings.Fields 兼容多个空格或 Tab，同时要求整段只有 scheme 和 token 两部分，
// 避免把 "Bearer token extra" 这类格式误判为合法。
func bearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

// writeUnauthorized 写出管理接口的 401 响应。
func writeUnauthorized(w http.ResponseWriter) {
	writeUnauthorizedMessage(w, "invalid or missing credentials")
}

// writeUnauthorizedMessage 写出 401 响应。
// 响应头遵循 RFC 6750：401 时应带上 WWW-Authenticate。
// 不回显客户端传入的 Token，也不把 Token 写入日志。
func writeUnauthorizedMessage(w http.ResponseWriter, message string) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeJSONError(w, http.StatusUnauthorized, message)
}
