// Package review 提供 plume.review 代码审阅纯契约插件实现：
// 包含零内部包依赖的 /review 命令参数解析、三档审阅编排提示词、审阅简报 Markdown 渲染与偏好模型，
// 以及仅依赖 Go 标准库与 pkg/{pluginapi,pluginsdk,uischema} 的 v2 契约插件服务端（NewServer / ContractSpec）。
package review
