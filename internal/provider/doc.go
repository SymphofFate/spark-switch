// Package provider 负责对接“上游模型服务”。
//
// 计划承载的内容（M1/M2 逐步实现）：
//   - Channel：一个上游渠道，包含 baseURL、API Key、可用模型、权重、优先级等；
//   - 请求/响应协议转换，例如把内部统一的 OpenAI 风格请求转换成 Anthropic 协议；
//   - 向上游发起 HTTP 请求，并把流式响应（SSE）交回给上层。
//
// M0 阶段这里只保留包声明，用来固定目录边界。
// 目录边界就是架构边界：宁愿现在先划清楚，也不要把所有代码都堆进 server 包。
package provider
