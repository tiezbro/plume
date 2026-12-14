// Package pullrequests 实现内置插件 plume.pull-requests 的原生 MyGo 视图，
// 包含右侧主舞台页面 V15（BuildPage）、左侧主侧栏 V15b（BuildSidebar）与账户设置页 V16（BuildAccounts）。
// 本包属于 internal/app/state/extensions/views 叶子视图层，仅依赖 MyGo、internal/ui、
// internal/infra/locales 与 pkg/pluginapi 公共 DTO，严禁直接导入核心域、插件后端、宿主壳层或互斥锁，
// 所有数据读写与受控副作用均经 pluginsurface.View.Call/Subscribe 与显式 Deps 回调完成。
package pullrequests
