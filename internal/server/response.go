package server

import (
	"encoding/json"
	"net/http"
)

// writeJSON 写出 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// writeJSONError 统一写出 JSON 错误响应。
//
// 当前错误体格式为 {"error":"message"}，和鉴权中间件的 401 响应保持一致。
// 以后如果要兼容 OpenAI 的 {"error":{"message":...,"type":...,"code":...}} 格式，
// 只需要集中调整这个函数和调用方。
func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
