// Package sidechat 提供内置侧边聊天插件（plume.side-chat）的三个原生 MyGo 视图实现：
// 单子会话顶层面板正文（BuildPanel / V09，无内嵌次级标签栏与冗余页头，按 TabID/SurfaceID 一对一绑定子会话）、
// 任务交办确认卡（BuildDispatch / V10）与插件设置页（BuildSettings / V11）。
//
// 本包属于视图叶子包，仅依赖 MyGo UI/i18n、internal/ui 组件体系、internal/infra/locales 与 pkg/pluginapi 契约类型；
// 所有业务读写均经 pluginsurface.View.Call 与受控回调完成，严禁持有宿主状态、直接访问核心领域包或引入互斥锁。
package sidechat
