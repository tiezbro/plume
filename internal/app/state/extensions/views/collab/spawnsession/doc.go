// Package spawnsession 提供内置开新会话与任务移交插件（plume.spawn-session）的原生 MyGo 视图，
// 涵盖另开会话询问卡（BuildOffer / V06）、提案与交接工具卡（BuildToolCard / V07）及输入框上方联动条（BuildComposer / V08）。
//
// 本包属于视图叶子包，仅依赖 MyGo UI、internal/ui 组件体系、internal/infra/locales 与 pkg/pluginapi 契约类型，
// 严禁直接导入后端实现、应用状态根包或 IO/锁原语；所有业务操作经 pluginsurface.View.Call 与受控回调完成。
package spawnsession
