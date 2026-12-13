// nativeui_host.go 提供内建原生界面块（```ui）与 :followup 能力的宿主开关、诊断单一 Owner 写入及顶层会话判定方法。
package state

import (
	"context"
	"strings"

	"plume/internal/core/session"
)

// NativeUIEnabled 返回后台运行时配置快照中的原生界面块开关状态（零值默认启用）。
func (c RuntimeConfig) NativeUIEnabled() bool {
	return !c.nativeUIDisabled
}

// NativeUIEnabled 判断主线程偏好中的原生界面块与 :followup 能力当前是否启用（nil 接收者默认启用）。
func (a *App) NativeUIEnabled() bool {
	if a == nil {
		return true
	}
	return a.Prefs.IsNativeUIEnabled()
}

// RecordNativeUIDiagnostic 在原生界面块启用期间向唯一诊断存储 Owner 记录单条坏块诊断。
func (a *App) RecordNativeUIDiagnostic(sessionID, blockKey, message string) {
	if a == nil || !a.NativeUIEnabled() || a.RT == nil || a.RT.Data == nil || a.RT.Data.NativeUIDiags == nil {
		return
	}
	a.RT.Data.NativeUIDiags.Record(sessionID, blockKey, message)
}

// ClearNativeUIDiagnostics 清空指定会话的原生界面块待注入诊断与去重记录。
func (a *App) ClearNativeUIDiagnostics(sessionID string) {
	if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.NativeUIDiags == nil {
		return
	}
	a.RT.Data.NativeUIDiags.Clear(sessionID)
}

// ClearAllNativeUIDiagnostics 清空全部会话的原生界面块诊断状态（关闭偏好开关时调用）。
func (a *App) ClearAllNativeUIDiagnostics() {
	if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.NativeUIDiags == nil {
		return
	}
	a.RT.Data.NativeUIDiags.ClearAll()
}

// IsTopLevelSession 判断指定会话是否为顶层主会话（供后台与主线程过滤 ui_help 等顶层专属能力）。
// 存在持久化 Store 时优先读并发安全的 Store；无 Store 且在同步测试上下文时回退读内存 Sessions。
func (a *App) IsTopLevelSession(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil {
		return true
	}
	var (
		sum session.Summary
		ok  bool
	)
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		if got, err := a.RT.Data.Store.Get(context.Background(), sid); err == nil {
			sum, ok = got, true
		}
	} else if a.RT == nil || !a.RT.HasDispatch() {
		sum, ok = a.FindSession(sid)
	}
	if !ok {
		return true
	}
	if sum.IsChild() || sum.IsSubsession() {
		return false
	}
	return sum.SessionKind() == session.SessionKindTop
}
