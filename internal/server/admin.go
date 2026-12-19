package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SymphofFate/spark-switch/internal/auth"
	"github.com/SymphofFate/spark-switch/internal/provider"
	"github.com/SymphofFate/spark-switch/internal/store"
)

// AdminStore 是管理接口需要的存储操作。
// 生产实现是 *store.MySQLStore；测试中使用内存实现。
type AdminStore interface {
	ListUpstreams(ctx context.Context) ([]store.AIUpstream, error)
	GetUpstream(ctx context.Context, id uint64) (store.AIUpstream, error)
	CreateUpstream(ctx context.Context, upstream store.AIUpstream) (uint64, error)
	UpdateUpstream(ctx context.Context, upstream store.AIUpstream) error
	DeleteUpstream(ctx context.Context, id uint64) error

	ListModels(ctx context.Context) ([]store.AIModel, error)
	GetModel(ctx context.Context, id uint64) (store.AIModel, error)
	CreateModel(ctx context.Context, model store.AIModel) (uint64, error)
	UpdateModel(ctx context.Context, model store.AIModel) error
	DeleteModel(ctx context.Context, id uint64) error
}

// ConfigReloader 在配置变更后重新加载数据库中的 AI 配置。
// 生产实现是 *aiconfig.Manager。
type ConfigReloader interface {
	Reload(ctx context.Context) error
}

const (
	maxAdminRequestBodyBytes = 1 << 20
	adminReloadTimeout       = 5 * time.Second
)

type adminHandler struct {
	logger   *slog.Logger
	store    AdminStore
	reloader ConfigReloader
	users    *auth.Service // 管理用户接口；为 nil 时不注册 /admin/users 路由
}

func newAdminHandler(logger *slog.Logger, adminStore AdminStore, reloader ConfigReloader, users *auth.Service) *adminHandler {
	return &adminHandler{logger: logger, store: adminStore, reloader: reloader, users: users}
}

func (h *adminHandler) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/upstreams", h.listUpstreams)
	mux.HandleFunc("POST /admin/upstreams", h.createUpstream)
	mux.HandleFunc("PATCH /admin/upstreams/{id}", h.updateUpstream)
	mux.HandleFunc("DELETE /admin/upstreams/{id}", h.deleteUpstream)

	mux.HandleFunc("GET /admin/models", h.listModels)
	mux.HandleFunc("POST /admin/models", h.createModel)
	mux.HandleFunc("POST /admin/models/test", h.testModel)
	mux.HandleFunc("PATCH /admin/models/{id}", h.updateModel)
	mux.HandleFunc("DELETE /admin/models/{id}", h.deleteModel)

	if h.users != nil {
		h.registerUsers(mux)
	}
}

type upstreamResponse struct {
	ID        uint64 `json:"id"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"base_url"`
	Enabled   bool   `json:"enabled"`
	HasAPIKey bool   `json:"has_api_key"`
}

type modelResponse struct {
	ID            uint64 `json:"id"`
	ModelCode     string `json:"model_code"`
	UpstreamModel string `json:"upstream_model"`
	UpstreamID    uint64 `json:"upstream_id"`
	Enabled       bool   `json:"enabled"`
	Status        string `json:"status"`
}

func toUpstreamResponse(upstream store.AIUpstream) upstreamResponse {
	return upstreamResponse{
		ID:        upstream.ID,
		Name:      upstream.Name,
		Protocol:  upstream.Protocol,
		BaseURL:   upstream.BaseURL,
		Enabled:   upstream.Enabled,
		HasAPIKey: upstream.APIKey != "",
	}
}

func toModelResponse(model store.AIModel) modelResponse {
	status := "disabled"
	if model.Enabled {
		status = "enabled"
	}
	return modelResponse{
		ID:            model.ID,
		ModelCode:     model.ModelCode,
		UpstreamModel: model.UpstreamModel,
		UpstreamID:    model.UpstreamID,
		Enabled:       model.Enabled,
		Status:        status,
	}
}

// requestLogger 优先使用 accessLog 中间件放入 context 的请求级 logger，
// 这样管理接口的错误日志也能带上 request_id；直接调用 handler 时退回基础 logger。
func (h *adminHandler) requestLogger(r *http.Request) *slog.Logger {
	if state := requestStateFromContext(r.Context()); state != nil && state.Logger != nil {
		return state.Logger
	}
	return h.logger
}

func (h *adminHandler) writeStoreError(w http.ResponseWriter, r *http.Request, action string, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "record not found")
	case errors.Is(err, store.ErrDuplicate):
		writeJSONError(w, http.StatusConflict, "record already exists")
	case errors.Is(err, store.ErrUpstreamInUse):
		writeJSONError(w, http.StatusConflict, "upstream is still referenced by models")
	default:
		h.requestLogger(r).Error(action, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

// reload 在数据库写入成功后重新加载 Router。失败时旧路由仍然有效。
func (h *adminHandler) reload(r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), adminReloadTimeout)
	defer cancel()
	if err := h.reloader.Reload(ctx); err != nil {
		h.requestLogger(r).Error("重新加载 AI 配置失败", "error", err)
		return err
	}
	return nil
}

func (h *adminHandler) writeReloadError(w http.ResponseWriter, err error) {
	writeJSONError(w, http.StatusInternalServerError, "configuration saved but reload failed: "+err.Error())
}

func decodeAdminJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxAdminRequestBodyBytes)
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

func parseAdminID(r *http.Request) (uint64, error) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

func normalizeProtocol(raw string, defaultProtocol string) (string, error) {
	protocol := strings.ToLower(strings.TrimSpace(raw))
	if protocol == "" {
		protocol = defaultProtocol
	}
	if protocol != "openai" {
		return "", fmt.Errorf("unsupported protocol %q", protocol)
	}
	return protocol, nil
}

func (h *adminHandler) listUpstreams(w http.ResponseWriter, r *http.Request) {
	upstreams, err := h.store.ListUpstreams(r.Context())
	if err != nil {
		h.writeStoreError(w, r, "查询上游列表失败", err)
		return
	}

	items := make([]upstreamResponse, 0, len(upstreams))
	for _, upstream := range upstreams {
		items = append(items, toUpstreamResponse(upstream))
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": items})
}

type createUpstreamRequest struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"api_key"`
	Enabled  *bool  `json:"enabled"`
}

func (h *adminHandler) createUpstream(w http.ResponseWriter, r *http.Request) {
	var req createUpstreamRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	protocol, err := normalizeProtocol(req.Protocol, "openai")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	baseURL, err := provider.NormalizeBaseURL(req.BaseURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid base_url: "+err.Error())
		return
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		writeJSONError(w, http.StatusBadRequest, "api_key is required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	entry := store.AIUpstream{
		Name:     name,
		Protocol: protocol,
		BaseURL:  baseURL,
		APIKey:   apiKey,
		Enabled:  enabled,
	}
	id, err := h.store.CreateUpstream(r.Context(), entry)
	if err != nil {
		h.writeStoreError(w, r, "创建上游失败", err)
		return
	}
	entry.ID = id

	if err := h.reload(r); err != nil {
		h.writeReloadError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toUpstreamResponse(entry))
}

type updateUpstreamRequest struct {
	Name     *string `json:"name"`
	Protocol *string `json:"protocol"`
	BaseURL  *string `json:"base_url"`
	APIKey   *string `json:"api_key"`
	Enabled  *bool   `json:"enabled"`
}

func (h *adminHandler) updateUpstream(w http.ResponseWriter, r *http.Request) {
	id, err := parseAdminID(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}

	var req updateUpstreamRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}

	current, err := h.store.GetUpstream(r.Context(), id)
	if err != nil {
		h.writeStoreError(w, r, "查询上游失败", err)
		return
	}

	changed := false
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeJSONError(w, http.StatusBadRequest, "name must not be empty")
			return
		}
		current.Name = name
		changed = true
	}
	if req.Protocol != nil {
		protocol, err := normalizeProtocol(*req.Protocol, "")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		current.Protocol = protocol
		changed = true
	}
	if req.BaseURL != nil {
		baseURL, err := provider.NormalizeBaseURL(*req.BaseURL)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid base_url: "+err.Error())
			return
		}
		current.BaseURL = baseURL
		changed = true
	}
	if req.APIKey != nil {
		apiKey := strings.TrimSpace(*req.APIKey)
		if apiKey == "" {
			writeJSONError(w, http.StatusBadRequest, "api_key must not be empty")
			return
		}
		current.APIKey = apiKey
		changed = true
	}
	if req.Enabled != nil {
		// 禁用上游前，要求它下面没有启用的模型，避免重载路由时出现悬空模型。
		if !*req.Enabled && current.Enabled {
			models, err := h.store.ListModels(r.Context())
			if err != nil {
				h.writeStoreError(w, r, "查询模型列表失败", err)
				return
			}
			for _, model := range models {
				if model.Enabled && model.UpstreamID == id {
					writeJSONError(w, http.StatusConflict, "upstream still has enabled models")
					return
				}
			}
		}
		current.Enabled = *req.Enabled
		changed = true
	}
	if !changed {
		writeJSONError(w, http.StatusBadRequest, "no fields to update")
		return
	}

	if err := h.store.UpdateUpstream(r.Context(), current); err != nil {
		h.writeStoreError(w, r, "更新上游失败", err)
		return
	}
	if err := h.reload(r); err != nil {
		h.writeReloadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toUpstreamResponse(current))
}

func (h *adminHandler) deleteUpstream(w http.ResponseWriter, r *http.Request) {
	id, err := parseAdminID(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	if err := h.store.DeleteUpstream(r.Context(), id); err != nil {
		h.writeStoreError(w, r, "删除上游失败", err)
		return
	}
	if err := h.reload(r); err != nil {
		h.writeReloadError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandler) listModels(w http.ResponseWriter, r *http.Request) {
	models, err := h.store.ListModels(r.Context())
	if err != nil {
		h.writeStoreError(w, r, "查询模型列表失败", err)
		return
	}

	items := make([]modelResponse, 0, len(models))
	for _, model := range models {
		items = append(items, toModelResponse(model))
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": items})
}

type createModelRequest struct {
	ModelCode     string `json:"model_code"`
	UpstreamModel string `json:"upstream_model"`
	UpstreamID    uint64 `json:"upstream_id"`
	Enabled       *bool  `json:"enabled"`
}

func (h *adminHandler) createModel(w http.ResponseWriter, r *http.Request) {
	var req createModelRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}

	modelCode := strings.TrimSpace(req.ModelCode)
	if modelCode == "" {
		writeJSONError(w, http.StatusBadRequest, "model_code is required")
		return
	}
	// 未指定 upstream_model 时默认与 model_code 相同，保持旧客户端的行为。
	upstreamModel := strings.TrimSpace(req.UpstreamModel)
	if upstreamModel == "" {
		upstreamModel = modelCode
	}
	if req.UpstreamID == 0 {
		writeJSONError(w, http.StatusBadRequest, "upstream_id is required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	upstream, err := h.store.GetUpstream(r.Context(), req.UpstreamID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusBadRequest, "upstream not found")
			return
		}
		h.writeStoreError(w, r, "查询上游失败", err)
		return
	}
	if enabled && !upstream.Enabled {
		writeJSONError(w, http.StatusBadRequest, "cannot enable a model for a disabled upstream")
		return
	}

	entry := store.AIModel{
		ModelCode:     modelCode,
		UpstreamModel: upstreamModel,
		UpstreamID:    req.UpstreamID,
		Enabled:       enabled,
	}
	id, err := h.store.CreateModel(r.Context(), entry)
	if err != nil {
		h.writeStoreError(w, r, "创建模型失败", err)
		return
	}
	entry.ID = id

	if err := h.reload(r); err != nil {
		h.writeReloadError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toModelResponse(entry))
}

type updateModelRequest struct {
	ModelCode     *string `json:"model_code"`
	UpstreamModel *string `json:"upstream_model"`
	UpstreamID    *uint64 `json:"upstream_id"`
	Enabled       *bool   `json:"enabled"`
}

func (h *adminHandler) updateModel(w http.ResponseWriter, r *http.Request) {
	id, err := parseAdminID(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}

	var req updateModelRequest
	if !decodeAdminJSON(w, r, &req) {
		return
	}

	current, err := h.store.GetModel(r.Context(), id)
	if err != nil {
		h.writeStoreError(w, r, "查询模型失败", err)
		return
	}

	changed := false
	if req.ModelCode != nil {
		modelCode := strings.TrimSpace(*req.ModelCode)
		if modelCode == "" {
			writeJSONError(w, http.StatusBadRequest, "model_code must not be empty")
			return
		}
		current.ModelCode = modelCode
		changed = true
	}
	if req.UpstreamModel != nil {
		upstreamModel := strings.TrimSpace(*req.UpstreamModel)
		if upstreamModel == "" {
			writeJSONError(w, http.StatusBadRequest, "upstream_model must not be empty")
			return
		}
		current.UpstreamModel = upstreamModel
		changed = true
	}
	if req.UpstreamID != nil {
		if *req.UpstreamID == 0 {
			writeJSONError(w, http.StatusBadRequest, "upstream_id must be greater than 0")
			return
		}
		current.UpstreamID = *req.UpstreamID
		changed = true
	}
	if req.Enabled != nil {
		current.Enabled = *req.Enabled
		changed = true
	}
	if !changed {
		writeJSONError(w, http.StatusBadRequest, "no fields to update")
		return
	}

	upstream, err := h.store.GetUpstream(r.Context(), current.UpstreamID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusBadRequest, "upstream not found")
			return
		}
		h.writeStoreError(w, r, "查询上游失败", err)
		return
	}
	if current.Enabled && !upstream.Enabled {
		writeJSONError(w, http.StatusBadRequest, "cannot enable a model for a disabled upstream")
		return
	}

	if err := h.store.UpdateModel(r.Context(), current); err != nil {
		h.writeStoreError(w, r, "更新模型失败", err)
		return
	}
	if err := h.reload(r); err != nil {
		h.writeReloadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toModelResponse(current))
}

func (h *adminHandler) deleteModel(w http.ResponseWriter, r *http.Request) {
	id, err := parseAdminID(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	if err := h.store.DeleteModel(r.Context(), id); err != nil {
		h.writeStoreError(w, r, "删除模型失败", err)
		return
	}
	if err := h.reload(r); err != nil {
		h.writeReloadError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
