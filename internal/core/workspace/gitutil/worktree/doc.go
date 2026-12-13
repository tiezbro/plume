// Package worktree 实现 Plume 会话级 Git Worktree 的纯领域生命周期引擎、
// 宿主工作树协调服务（Coordinator）、并发只读风险快照与安全清理原语。
//
// 本包位于 L1 核心领域层，仅依赖 Go 标准库、L0 原子落盘设施与同域 gitutil，
// 严禁引入任何 GUI、应用层或插件 SDK 依赖。
package worktree
