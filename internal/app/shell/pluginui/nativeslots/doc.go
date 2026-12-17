// Package nativeslots 在主 UI 线程零锁编排 v2.5 声明式原生轻槽位（sidebar_footer_item 悬停浮层与 modal 两层原生模态窗）。
// 本包绝不导入 pluginui 或 *state.App，仅通过窄回调契约 Host 接收静态清单目录快照并触发按需挂载/卸载与宿主模态协同。
package nativeslots
