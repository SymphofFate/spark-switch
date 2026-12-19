package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

// maxAuthRequestBodyBytes 限制认证相关请求体的大小（64 KiB）。
// 注册/登录请求只需要用户名、密码等短字段，不需要和聊天请求一样大的上限。
const maxAuthRequestBodyBytes = 64 << 10

// userResponse 是所有接口返回的用户信息（不包含密码哈希）。
type userResponse struct {
	ID          uint64    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

func toUserResponse(user auth.User) userResponse {
	return userResponse{
		ID:          user.ID,
		Username:    user.Username,
		DisplayName: user.DisplayName,
		Role:        user.Role,
		Enabled:     user.Enabled,
		CreatedAt:   user.CreatedAt,
	}
}

// authHandler 处理注册、登录、退出登录和当前用户查询。
type authHandler struct {
	service *auth.Service
	logger  *slog.Logger
}

func newAuthHandler(service *auth.Service, logger *slog.Logger) *authHandler {
	return &authHandler{service: service, logger: logger}
}

// decodeAuthJSON 解析认证接口的单个 JSON 对象，并拒绝未知字段。
func decodeAuthJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "request body must contain a single JSON object")
		return false
	}
	return true
}

func (h *authHandler) requestLogger(r *http.Request) *slog.Logger {
	return loggerForRequest(r, h.logger)
}

// writeAuthError 把 auth 包的业务错误映射为 HTTP 状态码。
// 注意区分“凭证无效（401/403）”和“鉴权存储不可用（503）”。
func (h *authHandler) writeAuthError(w http.ResponseWriter, r *http.Request, action string, err error) {
	var validation *auth.ValidationError
	switch {
	case errors.As(err, &validation):
		writeJSONError(w, http.StatusBadRequest, validation.Message)
	case errors.Is(err, auth.ErrRegistrationDisabled):
		writeJSONError(w, http.StatusForbidden, "registration is disabled")
	case errors.Is(err, auth.ErrUsernameTaken):
		writeJSONError(w, http.StatusConflict, "username already exists")
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeUnauthorizedMessage(w, "invalid username or password")
	case errors.Is(err, auth.ErrUserDisabled):
		writeJSONError(w, http.StatusForbidden, "account is disabled")
	case errors.Is(err, auth.ErrSessionStore):
		h.requestLogger(r).Error(action, "error", err)
		writeJSONError(w, http.StatusServiceUnavailable, "authentication service unavailable")
	default:
		h.requestLogger(r).Error(action, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

type registerRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
}

// register 处理 POST /v1/auth/register（公开接口，不需要 Token）。
// 注册成功只创建用户；调用方随后应调用 /v1/auth/login 获取 Token。
func (h *authHandler) register(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if !decodeAuthJSON(w, r, &req) {
		return
	}

	user, err := h.service.Register(r.Context(), req.Username, req.Password, req.DisplayName)
	if err != nil {
		h.writeAuthError(w, r, "注册用户失败", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": toUserResponse(user)})
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Token     string       `json:"token"`
	TokenType string       `json:"token_type"`
	ExpiresAt time.Time    `json:"expires_at"`
	User      userResponse `json:"user"`
}

// login 处理 POST /v1/auth/login（公开接口，不需要 Token）。
// 成功后返回随机 Token、过期时间和用户信息；Token 只在这里返回一次。
func (h *authHandler) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeAuthJSON(w, r, &req) {
		return
	}

	result, err := h.service.Login(r.Context(), req.Username, req.Password)
	if err != nil {
		h.writeAuthError(w, r, "登录失败", err)
		return
	}
	writeJSON(w, http.StatusOK, loginResponse{
		Token:     result.Token,
		TokenType: "Bearer",
		ExpiresAt: result.ExpiresAt,
		User:      toUserResponse(result.User),
	})
}

// logout 处理 POST /v1/auth/logout（需要 Token）。
// 成功删除 Redis 中当前 Token 对应的会话，返回 204；其他 Token（其他设备）不受影响。
func (h *authHandler) logout(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.SessionFromContext(r.Context())
	if !ok {
		writeUnauthorizedMessage(w, "invalid or missing token")
		return
	}
	if err := h.service.Logout(r.Context(), session.Token, session.User.ID); err != nil {
		h.writeAuthError(w, r, "退出登录失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// me 处理 GET /v1/auth/me（需要 Token），返回当前 Token 对应的用户信息。
func (h *authHandler) me(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.SessionFromContext(r.Context())
	if !ok {
		writeUnauthorizedMessage(w, "invalid or missing token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserResponse(session.User)})
}
