// Package image 提供内置图片插件（plume.image）的两个原生 MyGo 视图实现：
// 图片画廊独立页（BuildGallery / V17）与对话流生图工具卡（BuildCard / V18）。
//
// 本包属于视图叶子包，仅依赖 MyGo UI/style、internal/ui 组件体系、internal/infra/locales 与 pkg/pluginapi 契约类型；
// 业务读写统一经 pluginsurface.View.Call 与受控回调完成，严禁持有宿主状态、直接访问核心领域包或引入互斥锁。
package image
