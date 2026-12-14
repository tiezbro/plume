// panel_skin_studio_leaf_test.go 验证换肤工坊的 LeafPanel 四方法生命周期（空/非空 RestoreBlob、
// 非法版本拒绝、SetVisible 收起快捷浮层、Dispose 幂等清理）与 HasPanelAddMenuOpen 窄回调阻断行为。
package skinstudio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
)

func TestSkinStudioLeafRestoreSnapshotVisibilityAndDispose(t *testing.T) {
	app := &state.App{DataDir: t.TempDir()}
	h := &Host{}
	leaf := NewLeaf(app, h)

	// 1. 非法引用、非法版本与损坏 JSON 均拒绝且不写入宿主表。
	if err := leaf.Restore(statewf.PanelTabRef{ID: 0, Kind: "skinstudio"}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("ID=0 的非法 PanelTabRef 应被拒绝")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: ""}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("空 Kind 的非法 PanelTabRef 应被拒绝")
	}
	emptyRef := statewf.PanelTabRef{
		ID:    3,
		Kind:  "skinstudio",
		Owner: statewf.PanelOwnerKey{WindowID: "main", PaneID: "p1", SessionID: "s1"},
	}
	if err := leaf.Restore(emptyRef, statewf.PanelRestoreVersionV1+1, nil); err == nil {
		t.Fatal("不支持的版本号应返回错误")
	}
	if err := leaf.Restore(emptyRef, -1, nil); err == nil {
		t.Fatal("负数版本号应返回错误")
	}
	if err := leaf.Restore(emptyRef, statewf.PanelRestoreVersionV1, json.RawMessage(`{"selectedSkinId":`)); err == nil {
		t.Fatal("非法 JSON blob 应返回错误")
	}
	if _, ok := leaf.Snapshot(emptyRef.ID); ok {
		t.Fatal("失败的 Restore 不应写入运行态表")
	}

	// 2. 空 blob 合法，Snapshot 返回 v1 且省略 RestoreBlob。
	if err := leaf.Restore(emptyRef, 0, nil); err != nil {
		t.Fatalf("空 blob Restore 应成功: %v", err)
	}
	emptySnap, ok := leaf.Snapshot(emptyRef.ID)
	if !ok {
		t.Fatal("空 blob Restore 后 Snapshot 应返回 true")
	}
	if emptySnap.RestoreVersion != statewf.PanelRestoreVersionV1 || len(emptySnap.RestoreBlob) != 0 {
		t.Fatalf("无 SelectedSkinID 时应导出 v1 且省略 blob，got=%+v", emptySnap)
	}

	// 3. 非空 v1 blob 解码 SelectedSkinID 并可由 Snapshot 往返导出。
	skinRef := statewf.PanelTabRef{
		ID:    4,
		Kind:  "skinstudio",
		Owner: statewf.PanelOwnerKey{WindowID: "main", SessionID: "s2"},
	}
	if err := leaf.Restore(skinRef, statewf.PanelRestoreVersionV1, json.RawMessage(`{"selectedSkinId":"light-tone-sky"}`)); err != nil {
		t.Fatalf("非空 blob Restore 应成功: %v", err)
	}
	skinSnap, ok := leaf.Snapshot(skinRef.ID)
	if !ok {
		t.Fatal("活跃标签 Snapshot 应返回 true")
	}
	if skinSnap.RestoreVersion != statewf.PanelRestoreVersionV1 || len(skinSnap.RestoreBlob) == 0 {
		t.Fatalf("非空 SelectedSkinID 应导出 v1 RestoreBlob，got=%+v", skinSnap)
	}
	var decoded skinStudioRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(skinSnap.RestoreBlob, &decoded); err != nil {
		t.Fatalf("解码 Snapshot RestoreBlob 失败: %v", err)
	}
	if decoded.SelectedSkinID != "light-tone-sky" {
		t.Fatalf("Snapshot 导出 SelectedSkinID 不符: %+v", decoded)
	}

	// 4. UpdateTabOwner 同步标准化归属键，对缺失标签/nil Host 安全无操作。
	UpdateTabOwner(h, skinRef.ID, statewf.PanelOwnerKey{WindowID: " pop-2 ", PaneID: " pane-2 ", SessionID: " sess-adopted "})
	updatedSt := h.tabState(skinRef.ID)
	if updatedSt == nil || updatedSt.Owner.WindowID != "pop-2" || updatedSt.Owner.PaneID != "pane-2" || updatedSt.Owner.SessionID != "sess-adopted" {
		t.Fatalf("UpdateTabOwner 未更新并标准化 Owner: %+v", updatedSt)
	}
	UpdateTabOwner(h, 999, statewf.PanelOwnerKey{WindowID: "x"})
	UpdateTabOwner(nil, skinRef.ID, statewf.PanelOwnerKey{WindowID: "x"})

	// 5. SetVisible(true/false)：隐藏时收起悬停快捷浮层与计时态。
	leaf.SetVisible(skinRef.ID, true)
	st := h.tabState(skinRef.ID)
	if st == nil || !st.Visible {
		t.Fatalf("SetVisible(true) 应置 Visible=true，got=%+v", st)
	}
	app.SkinStudio.QuickPopoverOpen = true
	app.SkinStudio.QuickHoverSince = time.Unix(100, 0)
	app.SkinStudio.QuickLeaveSince = time.Unix(101, 0)
	h.quickCardHovered = true

	leaf.SetVisible(skinRef.ID, false)
	if st.Visible {
		t.Fatal("SetVisible(false) 应置 Visible=false")
	}
	if app.SkinStudio.QuickPopoverOpen || !app.SkinStudio.QuickHoverSince.IsZero() || !app.SkinStudio.QuickLeaveSince.IsZero() || h.quickCardHovered {
		t.Fatalf("SetVisible(false) 应调用 DismissQuickPopover 收起浮层与计时态，got open=%v hover=%v leave=%v card=%v",
			app.SkinStudio.QuickPopoverOpen, app.SkinStudio.QuickHoverSince, app.SkinStudio.QuickLeaveSince, h.quickCardHovered)
	}

	// 5. Dispose 清理滚动、悬停与浮层状态并幂等删除。
	st.Scroll = ui.NewScrollState()
	app.SkinStudio.QuickPopoverOpen = true
	app.SkinStudio.QuickHoverSince = time.Unix(200, 0)
	h.quickCardHovered = true

	leaf.Dispose(skinRef.ID)
	if st.Scroll != nil || st.Visible || app.SkinStudio.QuickPopoverOpen || h.quickCardHovered {
		t.Fatalf("Dispose 应清零滚动与浮层/悬停态，got scroll=%v vis=%v open=%v card=%v",
			st.Scroll != nil, st.Visible, app.SkinStudio.QuickPopoverOpen, h.quickCardHovered)
	}
	if _, ok := leaf.Snapshot(skinRef.ID); ok {
		t.Fatal("Dispose 后 Snapshot 应返回 false")
	}
	leaf.Dispose(skinRef.ID)
	leaf.Dispose(999)
}

func TestSkinStudioHasPanelAddMenuOpenCallbackBlocksQuickPopover(t *testing.T) {
	app := &state.App{DataDir: t.TempDir()}
	menuOpen := false
	h := &Host{
		HasPanelAddMenuOpen: func() bool { return menuOpen },
	}
	v := newView(app, h)
	if v.hasQuickPopoverBlocker() {
		t.Fatal("添加菜单关闭且无其他阻断时 hasQuickPopoverBlocker 应返回 false")
	}
	menuOpen = true
	if !v.hasQuickPopoverBlocker() {
		t.Fatal("HasPanelAddMenuOpen 返回 true 时 hasQuickPopoverBlocker 应返回 true")
	}
}

func TestSkinStudioOpenUsesHostClosePanelAddMenuAndNilAppSafe(t *testing.T) {
	closed := 0
	h := &Host{
		ClosePanelAddMenu: func() { closed++ },
	}
	app := &state.App{DataDir: t.TempDir()}
	OpenSkinStudio(app, h)
	if !app.SkinStudio.DialogOpen || closed != 1 {
		t.Fatalf("OpenSkinStudio 应打开弹窗并经 Host.ClosePanelAddMenu 关闭添加菜单，dialog=%v closed=%d", app.SkinStudio.DialogOpen, closed)
	}

	// newView(nil, h) 与空回调均不得 panic。
	newView(nil, h).openSkinStudio()
	if closed != 2 {
		t.Fatalf("newView(nil, h).openSkinStudio 应安全调用 Host.ClosePanelAddMenu，got=%d", closed)
	}
	newView(nil, nil).openSkinStudio()
	OpenSkinStudio(app, &Host{})
}
