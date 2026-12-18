// Package store 负责数据持久化。
//
// 当前使用 MySQL 保存上游 AI 配置（upstreams）、模型路由（ai_models）、
// 请求日志与 token 用量；后续会加入用户、访问令牌与计费记录。
//
// 约定：数据库访问不要散落到 handler 里，统一通过本包暴露的接口完成，
// 上层不需要关心具体 SQL、驱动或连接管理。
package store
