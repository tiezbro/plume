// windows_panel_lifecycle_test.go 覆盖纯身份 PanelPopoutWindow 的弹出、回停靠、确认拦截、关窗释放、焦点热刷新、Toast 路由与会话清理全生命周期。
package windows

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type webViewPopoutWin struct {
	hookablePanelPopoutWin
	webViewCalls int
}

func (w *webViewPopoutWin) NewWebView(mygo.WebViewOptions) (*mygo.WebView, error) {
	w.webViewCalls++
	return nil, nil
}

func newCleanBridgeHost() *bridge.Host {
	return &bridge.Host{
		HasPluginModalOpen:      func() bool { return false },
		HasMainGitDialog:        func() bool { return false },
		HasSettingsChildOverlay: func() bool { return false },
	}
}

func TestPopoutPanelTabDetachesKeepsIdentityAndBindsWebViewFactory(t *testing.T) {
	var created []*webViewPopoutWin
	a := &state.App{
		CurrentID: "sess-1",
		RT:        &state.Runtime{},
		Host: state.HostBridgeState{
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow {
				w := &webViewPopoutWin{}
				created = append(created, w)
				return w
			},
		},
	}

	var detachedTabID int
	var detachedTargetWin string
	var addMenuClosed int
	var boundTabID int
	var boundFactory func(mygo.WebViewOptions) (*mygo.WebView, error)

	h := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				if tabID == 999 {
					return statewf.PanelTabRef{}, false
				}
				detachedTabID = tabID
				detachedTargetWin = targetWindowID
				return statewf.PanelTabRef{
					ID:   tabID,
					Kind: string(state.PanelPreview),
					Owner: statewf.PanelOwnerKey{
						WindowID:  targetWindowID,
						SessionID: "sess-1",
					},
					Key: "/repo/spec.pdf",
				}, true
			},
			ClosePanelAddMenu: func() { addMenuClosed++ },
			BindPopoutWebViewFactory: func(tabID int, newWV func(mygo.WebViewOptions) (*mygo.WebView, error)) {
				boundTabID = tabID
				boundFactory = newWV
			},
			PanelTabLabel: func(ref statewf.PanelTabRef, _ locales.Messages) string {
				return ref.Key
			},
		},
	}

	// 未命中或不可弹出的标签不应分配窗口句柄或创建 OS 窗口。
	PopoutPanelTab(a, h, 999)
	if len(created) != 0 || len(PopoutPanelWindows(h)) != 0 {
		t.Fatalf("不可弹出的标签不应创建独立窗：created=%d windows=%d", len(created), len(PopoutPanelWindows(h)))
	}

	// 正常弹出保留同一 TabRef{ID, Key, Owner}，关闭添加菜单并绑定独立窗 WebView 工厂。
	PopoutPanelTab(a, h, 42)
	if detachedTabID != 42 || detachedTargetWin != state.PanelWindowID(1) {
		t.Fatalf("DetachPanelTab 参量不符：tabID=%d targetWin=%q", detachedTabID, detachedTargetWin)
	}
	if addMenuClosed != 1 {
		t.Fatalf("弹出面板标签应关闭添加菜单 1 次，got=%d", addMenuClosed)
	}
	pw := FindPanelWindowByTabID(h, 42)
	if pw == nil {
		t.Fatal("弹出后应可通过 FindPanelWindowByTabID 找到 PanelPopoutWindow")
	}
	if pw.ID != 1 || pw.WindowID != state.PanelWindowID(1) {
		t.Fatalf("PanelPopoutWindow 窗口标识不符：id=%d winID=%q", pw.ID, pw.WindowID)
	}
	if pw.TabRef.ID != 42 || pw.TabRef.Key != "/repo/spec.pdf" || pw.TabRef.Owner.SessionID != "sess-1" {
		t.Fatalf("PanelPopoutWindow 应完整保留纯身份 TabRef：got=%+v", pw.TabRef)
	}
	if pw.Scope == nil || a.Window(pw.WindowID) != pw.Scope {
		t.Fatalf("弹出后应登记对应 WindowScope：scope=%v reg=%v", pw.Scope, a.Window(pw.WindowID))
	}
	if boundTabID != 42 || boundFactory == nil {
		t.Fatalf("支持 NewWebView 的独立窗应绑定 WebView 工厂：tabID=%d factoryNil=%v", boundTabID, boundFactory == nil)
	}
	_, _ = boundFactory(mygo.WebViewOptions{})
	if created[0].webViewCalls != 1 {
		t.Fatalf("绑定的 WebView 工厂应指向新独立窗实例：calls=%d", created[0].webViewCalls)
	}
}

func TestDockPanelWindowKeepsLiveTabAndPreservesDraftOwner(t *testing.T) {
	var openedSessions []string
	var dockedIDs []int
	var dockedScopes []statewf.PanelOwnerKey
	var closedTabs []int
	var unbindCalls []int
	var focusMainCalls int
	hasBlockingModal := false

	a := &state.App{
		CurrentID: "sess-a",
		RT:        &state.Runtime{},
		Sessions: []session.Summary{
			{ID: "sess-a"},
			{ID: "sess-b"},
		},
		Host: state.HostBridgeState{
			FocusMainWindow: func() { focusMainCalls++ },
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow {
				return &webViewPopoutWin{}
			},
		},
	}

	h := &Host{
		WindowChromeHost: WindowChromeHost{
			Bridge: &bridge.Host{
				HasPluginModalOpen:      func() bool { return hasBlockingModal },
				HasMainGitDialog:        func() bool { return false },
				HasSettingsChildOverlay: func() bool { return false },
			},
		},
		SessionPopoutHost: SessionPopoutHost{
			OpenSession: func(sid string) {
				openedSessions = append(openedSessions, sid)
				a.CurrentID = sid
			},
		},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				ownerSID := "sess-b"
				if tabID == 20 {
					ownerSID = ""
				}
				return statewf.PanelTabRef{
					ID:    tabID,
					Kind:  string(state.PanelGit),
					Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: ownerSID},
					Key:   "git",
				}, true
			},
			DockPanelTab: func(tabID int, targetScope statewf.PanelOwnerKey) (statewf.PanelTabRef, bool) {
				dockedIDs = append(dockedIDs, tabID)
				dockedScopes = append(dockedScopes, targetScope)
				return statewf.PanelTabRef{ID: tabID, Kind: string(state.PanelGit), Owner: targetScope}, true
			},
			ClosePanelTab: func(tabID int, _ bool) {
				closedTabs = append(closedTabs, tabID)
			},
			BindPopoutWebViewFactory: func(tabID int, newWV func(mygo.WebViewOptions) (*mygo.WebView, error)) {
				if newWV == nil {
					unbindCalls = append(unbindCalls, tabID)
				}
			},
		},
	}

	// 1. 存在阻塞导航模态框时拦截回停靠并仅聚焦主窗。
	PopoutPanelTab(a, h, 10)
	pwFormal := FindPanelWindowByTabID(h, 10)
	hasBlockingModal = true
	DockPanelWindow(a, h, pwFormal)
	if len(dockedIDs) != 0 || FindPanelWindowByTabID(h, 10) == nil || focusMainCalls != 1 {
		t.Fatalf("阻塞模态打开时应拦截回停靠并聚焦主窗：docked=%v focus=%d", dockedIDs, focusMainCalls)
	}

	// 2. 跨会话面板回停靠：先切回原归属会话 sess-b，再以同一 TabRef.ID 调 DockPanelTab，且零 ClosePanelTab 销毁。
	hasBlockingModal = false
	DockPanelWindow(a, h, pwFormal)
	if len(openedSessions) != 1 || openedSessions[0] != "sess-b" {
		t.Fatalf("跨会话面板回停靠应先切换至原归属会话 sess-b，got=%v", openedSessions)
	}
	if len(dockedIDs) != 1 || dockedIDs[0] != 10 {
		t.Fatalf("DockPanelTab 应收到原 TabRef.ID=10，got=%v", dockedIDs)
	}
	wantFormalScope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-b"}
	if dockedScopes[0] != wantFormalScope {
		t.Fatalf("DockPanelTab 目标归属不符：got=%+v want=%+v", dockedScopes[0], wantFormalScope)
	}
	if len(closedTabs) != 0 {
		t.Fatalf("回停靠不得销毁活标签资源，closedTabs=%v", closedTabs)
	}
	if len(unbindCalls) != 1 || unbindCalls[0] != 10 {
		t.Fatalf("回停靠应精确解绑一次独立窗 WebView 工厂，unbindCalls=%v", unbindCalls)
	}
	if len(PopoutPanelWindows(h)) != 0 {
		t.Fatalf("回停靠后独立窗表应清空，got=%d", len(PopoutPanelWindows(h)))
	}

	// 3. 草稿面板在主窗已切正式会话 sess-b 时回停靠：不强切会话，仍传回草稿 Owner（SessionID==""）。
	PopoutPanelTab(a, h, 20)
	pwDraft := FindPanelWindowByTabID(h, 20)
	openedSessions = nil
	DockPanelWindow(a, h, pwDraft)
	if len(openedSessions) != 0 {
		t.Fatalf("草稿面板回停靠不应强切主窗正式会话，opened=%v", openedSessions)
	}
	wantDraftScope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: ""}
	if len(dockedIDs) != 2 || dockedIDs[1] != 20 || dockedScopes[1] != wantDraftScope {
		t.Fatalf("草稿面板回停靠应保留草稿 Owner：ids=%v scopes=%+v", dockedIDs, dockedScopes)
	}
	if len(closedTabs) != 0 {
		t.Fatalf("草稿面板回停靠不得销毁活标签资源，closedTabs=%v", closedTabs)
	}
}

func TestPanelPopoutOnCloseConfirmSetsTabIDWithoutPopoutPointer(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(fn func()) {
			if fn != nil {
				fn()
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	var win *hookablePanelPopoutWin
	focusMainCalls := 0
	a := &state.App{
		CurrentID: "sess-term",
		RT:        rt,
		Host: state.HostBridgeState{
			FocusMainWindow: func() { focusMainCalls++ },
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow {
				win = &hookablePanelPopoutWin{}
				return win
			},
		},
	}

	h := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				return statewf.PanelTabRef{
					ID:    tabID,
					Kind:  string(state.PanelTerminal),
					Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: "sess-term"},
				}, true
			},
			PanelTabNeedsCloseConfirm: func(tabID int) bool { return tabID == 77 },
			PanelTabLabel: func(ref statewf.PanelTabRef, _ locales.Messages) string {
				return "构建终端"
			},
		},
	}

	PopoutPanelTab(a, h, 77)
	ev := win.triggerOnClose()
	if !ev.DefaultPrevented() {
		t.Fatal("运行中终端关闭需要确认时 OnClose 必须调用 PreventDefault 拦截关闭")
	}
	confirm := a.MainWindow().Confirms.TerminalClose
	if confirm == nil {
		t.Fatal("拦截关闭后应在主窗写入 TerminalCloseConfirmState")
	}
	if confirm.TabID != 77 || confirm.Title != "构建终端" {
		t.Fatalf("TerminalCloseConfirmState 须精准携带 TabID/Title：got=%+v", confirm)
	}
	if focusMainCalls != 1 {
		t.Fatalf("弹出终端关闭确认框后应聚焦主窗，got=%d", focusMainCalls)
	}
}

func TestPanelPopoutOnClosedAndClosePanelWindowSingleDispose(t *testing.T) {
	var wins []*webViewPopoutWin
	a := &state.App{
		CurrentID: "sess-1",
		RT:        &state.Runtime{},
		Host: state.HostBridgeState{
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow {
				w := &webViewPopoutWin{}
				wins = append(wins, w)
				return w
			},
		},
	}

	var closedCalls []int
	var unbindCalls []int
	h := &Host{
		WindowChromeHost: WindowChromeHost{Bridge: newCleanBridgeHost()},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				return statewf.PanelTabRef{
					ID:    tabID,
					Kind:  string(state.PanelFiles),
					Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: "sess-1"},
				}, true
			},
			ClosePanelTab: func(tabID int, force bool) {
				if !force {
					t.Errorf("关闭独立面板窗释放标签应传 force=true")
				}
				closedCalls = append(closedCalls, tabID)
			},
			BindPopoutWebViewFactory: func(tabID int, newWV func(mygo.WebViewOptions) (*mygo.WebView, error)) {
				if newWV == nil {
					unbindCalls = append(unbindCalls, tabID)
				}
			},
		},
	}

	// 1. 原生关窗触发 OnClosed：排空未消费 Toast 回主窗（保留同 ID 计数不翻倍）、销毁 WindowScope、移除运行表、解绑 WebView 工厂并调用一次 ClosePanelTab。
	PopoutPanelTab(a, h, 31)
	pw1 := FindPanelWindowByTabID(h, 31)
	wins[0].focused = true
	if !PushToastToFocusedPanelWindow(a, h, ui.Toast{ID: "native-close-toast", Title: "回主窗提示 V1"}) {
		t.Fatal("获焦面板窗应入队 Toast V1")
	}
	if !PushToastToFocusedPanelWindow(a, h, ui.Toast{ID: "native-close-toast", Title: "回主窗提示 V2"}) {
		t.Fatal("获焦面板窗应合并入队同 ID Toast V2")
	}
	wins[0].Close()
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Title != "回主窗提示 V2" || a.ToastCounts["native-close-toast"] != 2 {
		t.Fatalf("原生关窗 OnClosed 应将合并后的未消费 Toast 排空回主窗且计数维持为 2：toasts=%+v count=%d",
			a.PendingToasts, a.ToastCounts["native-close-toast"])
	}
	if a.Window(pw1.WindowID) != nil || FindPanelWindowByTabID(h, 31) != nil {
		t.Fatal("原生关窗 OnClosed 应销毁 WindowScope 并移出 panelWindows")
	}
	if len(closedCalls) != 1 || closedCalls[0] != 31 {
		t.Fatalf("原生关窗应精确调用一次 ClosePanelTab(31, true)，got=%v", closedCalls)
	}
	if len(unbindCalls) != 1 || unbindCalls[0] != 31 {
		t.Fatalf("原生关窗应精确解绑一次 WebView 工厂，got=%v", unbindCalls)
	}

	// 2. 程序调用 ClosePanelWindow(disposeTab=true) 连带触发 OnClosed 也绝不重复释放。
	closedCalls, unbindCalls = nil, nil
	PopoutPanelTab(a, h, 32)
	ClosePanelWindowByTabID(a, h, 32, true)
	if len(closedCalls) != 1 || closedCalls[0] != 32 {
		t.Fatalf("ClosePanelWindowByTabID(disposeTab=true) 应只释放一次标签 32，got=%v", closedCalls)
	}
	if len(unbindCalls) != 1 || unbindCalls[0] != 32 {
		t.Fatalf("ClosePanelWindowByTabID(disposeTab=true) 应只解绑一次 WebView 工厂，got=%v", unbindCalls)
	}
	if len(PopoutPanelWindows(h)) != 0 {
		t.Fatal("ClosePanelWindowByTabID 后运行表应为空")
	}
}

func TestPanelPopoutQueriesFocusOwnerUpdatePreviewRefreshAndCleanup(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(fn func()) {
			if fn != nil {
				fn()
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	var wins []*hookablePanelPopoutWin
	a := &state.App{
		CurrentID:      "sess-1",
		RT:             rt,
		SessionWindows: map[string]*state.SessionPopoutWindow{},
		Host: state.HostBridgeState{
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow {
				w := &hookablePanelPopoutWin{}
				wins = append(wins, w)
				return w
			},
		},
	}

	var refreshedPreviewIDs []int
	var deletedSessionIDs []string
	var closeAllCalls int

	h := &Host{
		SessionPopoutHost: SessionPopoutHost{
			ShowSession:      func(string) {},
			SessionTitleByID: func(id string) string { return id },
		},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				switch tabID {
				case 1:
					return statewf.PanelTabRef{
						ID:    1,
						Kind:  string(state.PanelPreview),
						Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: ""},
						Key:   "/repo/a.md",
					}, true
				case 2:
					return statewf.PanelTabRef{
						ID:    2,
						Kind:  string(state.PanelGit),
						Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: "sess-keep"},
					}, true
				default:
					return statewf.PanelTabRef{}, false
				}
			},
			RefreshPreviewTab: func(tabID int) {
				refreshedPreviewIDs = append(refreshedPreviewIDs, tabID)
			},
			DeleteSessionPanels: func(sessionID string) {
				deletedSessionIDs = append(deletedSessionIDs, sessionID)
			},
			CloseAllPanels: func() {
				closeAllCalls++
			},
		},
	}

	PopoutPanelTab(a, h, 1)
	PopoutPanelTab(a, h, 2)

	// 1. PopoutPanelWindows 返回切片副本，修改副本不得污染 Host 内部运行表；PopoutTabRefs 返回有效纯身份副本。
	snap := PopoutPanelWindows(h)
	if len(snap) != 2 {
		t.Fatalf("期望 2 个面板弹出窗，got=%d", len(snap))
	}
	snap[0] = nil
	if FindPanelWindowByTabID(h, 1) == nil {
		t.Fatal("修改 PopoutPanelWindows 返回的副本不得影响 Host 内部状态")
	}
	refs := PopoutTabRefs(h)
	if len(refs) != 2 || refs[0].ID != 1 || refs[1].ID != 2 {
		t.Fatalf("PopoutTabRefs 结果不符：got=%+v", refs)
	}

	// 2. UpdatePopoutSessionOwner 在草稿转正时仅更新归属 oldSessionID 的弹出窗。
	UpdatePopoutSessionOwner(h, "", "sess-promoted")
	pw1 := FindPanelWindowByTabID(h, 1)
	pw2 := FindPanelWindowByTabID(h, 2)
	if pw1.TabRef.Owner.SessionID != "sess-promoted" || pw2.TabRef.Owner.SessionID != "sess-keep" {
		t.Fatalf("UpdatePopoutSessionOwner 归属更新不符：pw1=%+v pw2=%+v", pw1.TabRef, pw2.TabRef)
	}

	// 3. FocusPanelWindowByTabID 命中时聚焦窗口，未命中返回 false。
	if !FocusPanelWindowByTabID(h, 1) || wins[0].focusCalls != 1 {
		t.Fatalf("FocusPanelWindowByTabID(1) 应聚焦窗口 1：calls=%d", wins[0].focusCalls)
	}
	if FocusPanelWindowByTabID(h, 999) {
		t.Fatal("不存在的标签 ID 不应返回 true")
	}

	// 4. OnFocus 仅对预览面板触发 RefreshPreviewTab；OnBlur 清理对应窗口 ShiftHeld。
	pw1.Scope.ShiftHeld = true
	wins[0].triggerFocus()
	wins[1].triggerFocus()
	wins[0].triggerBlur()
	if len(refreshedPreviewIDs) != 1 || refreshedPreviewIDs[0] != 1 {
		t.Fatalf("仅预览弹出窗获焦应触发 RefreshPreviewTab(1)，got=%v", refreshedPreviewIDs)
	}
	if pw1.Scope.ShiftHeld {
		t.Fatal("独立面板窗失焦后应清零 WindowScope.ShiftHeld")
	}

	// 5. NotifyPopoutWindowsWithHost 同时刷新会话窗与 Host 面板窗；无获焦面板窗时 PushToastToFocusedPanelWindow 返回 false。
	OpenSessionWindow(a, h, "sess-promoted")
	swWin := a.SessionWindows["sess-promoted"].Win.(*hookablePanelPopoutWin)
	wins[0].focused = false
	wins[1].focused = false
	if PushToastToFocusedPanelWindow(a, h, ui.Toast{Title: "无人获焦"}) {
		t.Fatal("无获焦面板窗时 PushToastToFocusedPanelWindow 必须返回 false")
	}
	NotifyPopoutWindowsWithHost(a, h)
	if swWin.updates == 0 || wins[0].updates == 0 || wins[1].updates == 0 {
		t.Fatalf("NotifyPopoutWindowsWithHost 应同时刷新会话窗与所有面板窗：sw=%d p1=%d p2=%d",
			swWin.updates, wins[0].updates, wins[1].updates)
	}

	// 6. 归档不删除会话面板；删除会话关闭归属面板窗并调用 DeleteSessionPanels，保留其他会话面板窗。
	OnSessionArchivedOrDeleted(a, h, "sess-promoted", false, false)
	if len(deletedSessionIDs) != 0 || FindPanelWindowByTabID(h, 1) == nil {
		t.Fatalf("归档会话不应调用 DeleteSessionPanels 或关闭面板窗：deleted=%v", deletedSessionIDs)
	}
	OnSessionArchivedOrDeleted(a, h, "sess-promoted", true, false)
	if len(deletedSessionIDs) != 1 || deletedSessionIDs[0] != "sess-promoted" {
		t.Fatalf("删除会话应调用 DeleteSessionPanels(sess-promoted)，got=%v", deletedSessionIDs)
	}
	if FindPanelWindowByTabID(h, 1) != nil || FindPanelWindowByTabID(h, 2) == nil {
		t.Fatal("删除 sess-promoted 应关闭其所属面板窗 1 并保留 sess-keep 的面板窗 2")
	}

	// 7. CloseAllSessionTerminals 关闭全部会话窗与剩余面板窗并调用 CloseAllPanels。
	OpenSessionWindow(a, h, "sess-keep")
	CloseAllSessionTerminals(a, h)
	if closeAllCalls != 1 {
		t.Fatalf("CloseAllSessionTerminals 应调用 CloseAllPanels 1 次，got=%d", closeAllCalls)
	}
	if len(PopoutPanelWindows(h)) != 0 || len(a.SessionWindows) != 0 {
		t.Fatalf("CloseAllSessionTerminals 后所有弹出窗应清空：panels=%d sessions=%d",
			len(PopoutPanelWindows(h)), len(a.SessionWindows))
	}
}

func TestPanelPopoutNilFactoryRecoversOrDisposesAndOnClosePostUIGuardsStaleState(t *testing.T) {
	// 1. 窗口工厂返回 nil：优先回停靠且清理 WindowScope；无法回停靠时回退 ClosePanelTab 释放，绝不 panic 或孤立标签。
	var docked []statewf.PanelOwnerKey
	var closed []int
	dockOK := true
	a := &state.App{
		CurrentID: "sess-nil",
		RT:        &state.Runtime{},
		Host: state.HostBridgeState{
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow { return nil },
		},
	}
	h := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				return statewf.PanelTabRef{
					ID:    tabID,
					Kind:  string(state.PanelFiles),
					Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: "sess-nil"},
				}, true
			},
			DockPanelTab: func(tabID int, targetScope statewf.PanelOwnerKey) (statewf.PanelTabRef, bool) {
				docked = append(docked, targetScope)
				return statewf.PanelTabRef{ID: tabID, Kind: string(state.PanelFiles), Owner: targetScope}, dockOK
			},
			ClosePanelTab: func(tabID int, force bool) {
				if force {
					closed = append(closed, tabID)
				}
			},
		},
	}

	PopoutPanelTab(a, h, 51)
	if len(PopoutPanelWindows(h)) != 0 || a.Window(state.PanelWindowID(1)) != nil {
		t.Fatal("窗口工厂返回 nil 后不得保留弹出窗或临时 WindowScope")
	}
	if len(docked) != 1 || docked[0] != (statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-nil"}) || len(closed) != 0 {
		t.Fatalf("窗口工厂返回 nil 时应优先回停靠而非销毁：docked=%+v closed=%v", docked, closed)
	}

	dockOK = false
	PopoutPanelTab(a, h, 52)
	if a.Window(state.PanelWindowID(2)) != nil || len(closed) != 1 || closed[0] != 52 {
		t.Fatalf("窗口工厂返回 nil 且回停靠失败时应释放标签 52：win=%v closed=%v", a.Window(state.PanelWindowID(2)), closed)
	}

	// 2. win.OnClose 异步投递期间窗口已关闭或已回停靠时，延迟执行的 PostUI 不得写入过期 TerminalClose 确认框。
	var queued []func()
	rt := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(fn func()) {
			if fn != nil {
				queued = append(queued, fn)
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	var win *hookablePanelPopoutWin
	a2 := &state.App{
		CurrentID: "sess-stale",
		RT:        rt,
		Host: state.HostBridgeState{
			NewPopoutWindow: func(mygo.WindowOptions) state.PopoutWindow {
				win = &hookablePanelPopoutWin{}
				return win
			},
		},
	}
	h2 := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				return statewf.PanelTabRef{
					ID:    tabID,
					Kind:  string(state.PanelTerminal),
					Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: " sess-old "},
				}, true
			},
			PanelTabNeedsCloseConfirm: func(int) bool { return true },
			PanelTabLabel:             func(statewf.PanelTabRef, locales.Messages) string { return "终端" },
		},
	}

	PopoutPanelTab(a2, h2, 61)
	// 3. 验证 UpdatePopoutSessionOwner 对前后空白执行 TrimSpace 归一化。
	UpdatePopoutSessionOwner(h2, "  sess-old ", " sess-new  ")
	if got := FindPanelWindowByTabID(h2, 61).TabRef.Owner.SessionID; got != "sess-new" {
		t.Fatalf("UpdatePopoutSessionOwner 应归一化前后空白，got=%q want=%q", got, "sess-new")
	}

	ev := win.triggerOnClose()
	if !ev.DefaultPrevented() || len(queued) != 1 {
		t.Fatalf("OnClose 应拦截关闭并投递 PostUI，prevented=%v queued=%d", ev.DefaultPrevented(), len(queued))
	}
	ClosePanelWindowByTabID(a2, h2, 61, true)
	for _, fn := range queued {
		fn()
	}
	if a2.MainWindow().Confirms.TerminalClose != nil {
		t.Fatalf("窗口关闭后迟到的 OnClose PostUI 不得写入过期确认框：got=%+v", a2.MainWindow().Confirms.TerminalClose)
	}
}
