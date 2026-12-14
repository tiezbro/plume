// Package worktree 实现内置插件 plume.worktree 的原生 MyGo 视图（V01 BuildChip 与 V02 BuildSettings）。
// 本包属于 internal/app/state/extensions/views 叶子视图层，仅依赖 MyGo、internal/ui、
// internal/infra/locales 与 pkg/pluginapi 公共 DTO，零互斥锁、零核心域及宿主内部依赖，
// 所有业务数据读写与状态变更均经 pluginsurface.View.Call/Subscribe 与显式 Deps 回调完成。
package worktree
