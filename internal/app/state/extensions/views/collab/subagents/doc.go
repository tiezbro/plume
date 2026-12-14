// Package subagents 提供内置子智能体插件的原生 MyGo 视图实现，涵盖协作面板、
// 对话流任务卡与角色设置页。
//
// 本包属于视图叶子包，仅依赖 MyGo UI、internal/ui 组件体系、internal/infra/locales
// 与 pkg/pluginapi 契约类型，所有业务读写均经 pluginsurface.View.Call 与受控回调完成。
package subagents
