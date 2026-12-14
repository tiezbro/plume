// Package ssh 提供内置 SSH/SFTP 运维台插件的原生 MyGo 1.0 视图实现，
// 涵盖主舞台终端、监控条、审批卡、SFTP 抽屉与批量导入弹窗（BuildPage）以及左侧单列主机树与表单（BuildSidebar）。
//
// 本包属于视图叶子包，仅依赖 MyGo UI、internal/ui 组件体系、internal/infra/locales
// 与 pkg/pluginapi 契约类型，所有控制与状态同步均经 pluginsurface.View 与受控回调完成。
package ssh
