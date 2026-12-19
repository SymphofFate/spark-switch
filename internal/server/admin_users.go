package server

import (
	"errors"
	"net/http"

	"github.com/SymphofFate/spark-switch/internal/auth"
)

// registerUsers 注册管理员维护用户的接口。
// 只有同时提供了 auth.Service 时才会调用（见 adminHandler.register）。
func (h *adminHandler) registerUsers(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/users", h.listUsers)
	mux.HandleFunc("POST /admin/users", h.createUser)
	mux.HandleFunc("PATCH /admin/users/{id}", h.updateUser)
	mux.HandleFunc("DELETE /admin/users/{id}", h.deleteUser)
}

// writeUserError 把 auth 包的用户相关错误映射成 HTTP 状态码。
func (h *adminHandler) writeUserError(w http.ResponseWriter, r *http.Request, action string, err error) {
	var validation *auth.ValidationError
	switch {
	case errors.As(err, &validation):
		writeJSONError(w, http.StatusBadRequest, validation.Message)
	case errors.Is(err, auth.ErrUserNotFound):
		writeJSONError(w, http.StatusNotFound, "record not found")
	case errors.Is(err, auth.ErrEmailTaken):
		writeJSONError(w, http.StatusConflict, "email already exists")
	case errors.Is(err, auth.ErrSessionStore):
		h.requestLogger(r).Error(action, "error", err)
		writeJSONError(w, http.StatusServiceUnavailable, "authentication service unavailable")
	default:
		h.requestLogger(r).Error(action, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

func (h *adminHandler) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.users.ListUsers(r.Context())
	if err != nil {
		h.writeUserError(w, r, "查询用户列表失败", err)
		return
	}

	items := make([]userResponse, 0, len(users))
	for _, user := range users {
		items = append(items, toUserResponse(user))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": items})
}

type createUserRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Enabled     *bool  `json:"enabled"`
}

func (h *adminHandler) createUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	user, err := h.users.CreateUser(r.Context(), auth.CreateUserInput{
		Email:       req.Email,
		Password:    req.Password,
		DisplayName: req.DisplayName,
		Role:        req.Role,
		Enabled:     enabled,
	})
	if err != nil {
		h.writeUserError(w, r, "创建用户失败", err)
		return
	}
	writeJSON(w, http.StatusCreated, toUserResponse(user))
}

type updateUserRequest struct {
	Email       *string `json:"email"`
	DisplayName *string `json:"display_name"`
	Password    *string `json:"password"`
	Role        *string `json:"role"`
	Enabled     *bool   `json:"enabled"`
}

func (h *adminHandler) updateUser(w http.ResponseWriter, r *http.Request) {
	id, err := parseAdminID(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}

	var req updateUserRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}

	user, err := h.users.UpdateUser(r.Context(), id, auth.UpdateUserInput{
		Email:       req.Email,
		DisplayName: req.DisplayName,
		Password:    req.Password,
		Role:        req.Role,
		Enabled:     req.Enabled,
	})
	if err != nil {
		h.writeUserError(w, r, "更新用户失败", err)
		return
	}
	writeJSON(w, http.StatusOK, toUserResponse(user))
}

func (h *adminHandler) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := parseAdminID(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}

	if err := h.users.DeleteUser(r.Context(), id); err != nil {
		h.writeUserError(w, r, "删除用户失败", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
