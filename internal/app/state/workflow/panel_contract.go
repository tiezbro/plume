// panel_contract.go 定义右侧面板的轻量身份归属契约与叶子面板四方法生命周期接口，核心入口为 PanelOwnerKey、PanelTabRef、PanelLeafSnapshot 与 LeafPanel。
package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
)

// PanelRestoreVersionV1 表示 SavedPanelTab.RestoreBlob 的现行恢复快照版本号。
const PanelRestoreVersionV1 = 1

// PanelOwnerKey 标识右侧面板标签的逻辑归属边界（窗口、窗格与会话）。
// 该类型为纯值且可比较，可直接作为 Go map 键使用。
type PanelOwnerKey struct {
	WindowID  string
	PaneID    string
	SessionID string
}

// Normalized 返回对 WindowID、PaneID 与 SessionID 执行 strings.TrimSpace 后的标准化副本。
func (k PanelOwnerKey) Normalized() PanelOwnerKey {
	return PanelOwnerKey{
		WindowID:  strings.TrimSpace(k.WindowID),
		PaneID:    strings.TrimSpace(k.PaneID),
		SessionID: strings.TrimSpace(k.SessionID),
	}
}

// IsDraft 报告该归属键是否处于未绑定正式会话的草稿态。
func (k PanelOwnerKey) IsDraft() bool {
	return strings.TrimSpace(k.SessionID) == ""
}

// WithSession 返回替换 SessionID 后的副本，供草稿通过 AdoptDraft 原地平滑过户。
func (k PanelOwnerKey) WithSession(sessionID string) PanelOwnerKey {
	k.SessionID = sessionID
	return k
}

// WithWindow 返回替换 WindowID 后的副本，供 Detach/Dock 跨窗移交。
func (k PanelOwnerKey) WithWindow(windowID string) PanelOwnerKey {
	k.WindowID = windowID
	return k
}

// WithPane 返回替换 PaneID 后的副本。
func (k PanelOwnerKey) WithPane(paneID string) PanelOwnerKey {
	k.PaneID = paneID
	return k
}

// String 返回归属键的确定性可读字符串表示（WindowID|PaneID|SessionID）。
func (k PanelOwnerKey) String() string {
	return fmt.Sprintf("%s|%s|%s", k.WindowID, k.PaneID, k.SessionID)
}

// PanelTabRef 描述单个右侧面板标签的纯身份引用，供宿主路由、跨窗移交与叶子面板定位使用。
// 严禁在其中携带任何 PTY、文件树、位图、音视频或 WebView 等活资源句柄。
type PanelTabRef struct {
	ID    int
	Kind  string
	Owner PanelOwnerKey
	Key   string
}

// Valid 报告该标签身份引用是否具备正整数 ID 与非空面板类型。
func (r PanelTabRef) Valid() bool {
	return r.ID > 0 && strings.TrimSpace(r.Kind) != ""
}

// WithOwner 返回替换 Owner 后的标签身份副本，不修改原值。
func (r PanelTabRef) WithOwner(owner PanelOwnerKey) PanelTabRef {
	r.Owner = owner
	return r
}

// WithWindow 返回仅替换归属窗口 ID 后的标签身份副本，供跨窗移交使用。
func (r PanelTabRef) WithWindow(windowID string) PanelTabRef {
	r.Owner = r.Owner.WithWindow(windowID)
	return r
}

// WithSession 返回仅替换归属会话 ID 后的标签身份副本，供草稿平滑过户使用。
func (r PanelTabRef) WithSession(sessionID string) PanelTabRef {
	r.Owner = r.Owner.WithSession(sessionID)
	return r
}

// PanelLeafSnapshot 是叶子面板在持久化边界返回的纯值恢复描述，不含任何活资源句柄。
type PanelLeafSnapshot struct {
	Title          string
	RestoreVersion int
	RestoreBlob    json.RawMessage
}

// LeafPanel 定义右侧叶子面板的四方法生命周期契约，所有方法仅允许在主线程调用。
// Restore 按身份引用与版本化恢复载荷重建状态；Snapshot 在持久化边界导出纯值恢复描述；
// SetVisible 在显隐切换、切会话或跨窗停靠时通知叶子挂起或恢复；Dispose 彻底释放该标签持有的活资源。
type LeafPanel interface {
	Restore(ref PanelTabRef, version int, blob json.RawMessage) error
	Snapshot(tabID int) (PanelLeafSnapshot, bool)
	SetVisible(tabID int, visible bool)
	Dispose(tabID int)
}
