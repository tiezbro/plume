// Package browser 提供内置浏览器插件（plume.browser）的原生 MyGo 视图实现：
// 包含右侧多标签浏览器面板（BuildPanel / V23）与浏览器设置页（BuildSettings / V24）。
//
// 本包属于视图叶子包，仅依赖 MyGo UI/style、internal/ui 组件体系、internal/infra/locales
// 与 pkg/pluginapi 契约类型；所有业务控制与状态同步均经 pluginsurface.View.Call / Subscribe
// 与宿主受控回调 Deps 完成，严禁持有底层 WebView 工厂、宿主运行时或互斥锁。
package browser
