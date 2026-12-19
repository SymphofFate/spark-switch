package server

import (
	"log/slog"
	"net/http"

	"github.com/SymphofFate/spark-switch/internal/store"
)

// availableModelsResponse 是客户端可用模型列表的响应。
// 只包含启用上游下的启用模型，按上游分组；不暴露上游 base_url 与 api_key。
type availableModelsResponse struct {
	Upstreams []availableUpstreamGroup `json:"upstreams"`
}

type availableUpstreamGroup struct {
	ID       uint64               `json:"id"`
	Name     string               `json:"name"`
	Protocol string               `json:"protocol"`
	Models   []availableModelItem `json:"models"`
}

type availableModelItem struct {
	ModelCode     string `json:"model_code"`
	UpstreamModel string `json:"upstream_model"`
}

// handleAvailableModels 返回当前客户端可用的模型，按上游分组。
//
// 数据来源是管理存储的 ListUpstreams/ListModels：先筛出启用上游和启用模型，
// 再按 upstream_id 分组；没有可用模型的上游不会出现在结果中。
func handleAvailableModels(adminStore AdminStore, baseLogger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		logger := baseLogger
		if state := requestStateFromContext(r.Context()); state != nil && state.Logger != nil {
			logger = state.Logger
		}

		upstreams, err := adminStore.ListUpstreams(r.Context())
		if err != nil {
			logger.Error("查询可用模型上游失败", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		models, err := adminStore.ListModels(r.Context())
		if err != nil {
			logger.Error("查询可用模型列表失败", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "internal server error")
			return
		}

		groups := make([]availableUpstreamGroup, 0)
		groupIndex := make(map[uint64]int, len(upstreams))
		for _, upstream := range upstreams {
			if !upstream.Enabled {
				continue
			}
			groupIndex[upstream.ID] = len(groups)
			groups = append(groups, availableUpstreamGroup{
				ID:       upstream.ID,
				Name:     upstream.Name,
				Protocol: upstream.Protocol,
				Models:   make([]availableModelItem, 0),
			})
		}

		for _, model := range models {
			if !model.Enabled {
				continue
			}
			index, ok := groupIndex[model.UpstreamID]
			if !ok {
				// 上游被禁用或数据不一致时，该模型不可用，直接跳过。
				continue
			}
			groups[index].Models = append(groups[index].Models, availableModelItem{
				ModelCode:     model.ModelCode,
				UpstreamModel: model.UpstreamModel,
			})
		}

		// 没有可用模型的启用上游不需要展示空分组。
		result := make([]availableUpstreamGroup, 0, len(groups))
		for _, group := range groups {
			if len(group.Models) > 0 {
				result = append(result, group)
			}
		}

		writeJSON(w, http.StatusOK, availableModelsResponse{Upstreams: result})
	}
}

// 编译期检查：AdminStore 满足查询模型列表所需的方法。
var _ AdminStore = (*store.MySQLStore)(nil)
