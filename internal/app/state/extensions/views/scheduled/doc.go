// Package scheduled 提供 Plume 内置定时任务插件（plume.scheduled）的原生 MyGo 独立管理页视图（V03）。
//
// 本包属于纯 UI 视图叶子包，仅依赖 MyGo、internal/ui 与 pkg/pluginapi 契约类型，
// 严禁直接导入核心业务域、存储/网络基础设施或插件后端服务；所有业务读写与状态同步
// 均经 pluginsurface.View 的 Call、Subscribe 与 Gesture 回调完成。
package scheduled
