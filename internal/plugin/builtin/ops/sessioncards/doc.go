// Package sessioncards 提供 plume.session-status-cards 纯契约插件实现：
// 包含纯 Go 会话回合计时追踪器与偏好模型，以及仅依赖标准库与 pkg/{pluginapi,pluginsdk,uischema}
// 的 v2 契约插件服务端（监听跨会话状态事件并经 session_mark / native_settings 原生轻槽位发布）。
package sessioncards
