// Package usage 实现 plume.usage 使用统计内置插件的 L3 原生设置页视图（V25，BuildSettings）。
// 本包作为受控视图叶子包，仅依赖 MyGo、internal/ui 与 internal/infra/locales，
// 通过 pluginsurface.View.Call 消费后端 usage.query / usage.exportCsv 契约及 Deps.PickExportDir，
// 零后端服务引用、零互斥锁、零文件/网络直接 IO。
package usage
