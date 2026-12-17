package shell

import (
	setproviders "plume/internal/app/settings/providers"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type hostSlotTestHarness struct {
	openInHits   int
	cmdKHits     int
	shortcutHits int
	intercepted  []string
	lastMenuReq  stateplugins.SidebarSessionReq

	mu          sync.Mutex
	focusEvents []struct{ kind, sid, paneID string }
}

func attachHostSlotTestHooks(a *app, h *hostSlotTestHarness) {
	a.sidebar.sessions.SidebarMenuItems = func(req stateplugins.SidebarSessionReq, _ locales.Messages) []stateplugins.SidebarMenuItem {
		h.lastMenuReq = req
		if req.InTitleBar {
			return nil
		}
		return []stateplugins.SidebarMenuItem{{
			Key:       "split-open",
			Placement: stateplugins.SidebarMenuOpenIn,
			Icon:      icons.Box,
			Title:     "在分屏中打开",
			OnClick:   func() { h.openInHits++ },
		}}
	}
	a.sidebar.rail.InterceptSidebarClick = func(sessionID string, mods ui.Modifiers) bool {
		if mods&(ui.Cmd|ui.Alt) != 0 {
			h.intercepted = append(h.intercepted, sessionID)
			return true
		}
		return false
	}
	a.desktop.overlays.CmdKEntries = func(_ string, _ locales.Messages) []stateplugins.PluginCmdKEntry {
		return []stateplugins.PluginCmdKEntry{{
			ID:       "split-toggle",
			Group:    "分屏",
			Title:    "切换双屏布局",
			Keywords: []string{"host-slot-split"},
			Icon:     icons.Box,
			Run:      func() { h.cmdKHits++ },
		}}
	}
	a.desktop.windows.HandlePluginGlobalShortcut = func(_ string) bool {
		if ui.Current() == nil {
			return false
		}
		ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
			h.shortcutHits++
		})
		return false
	}
	origPublishObs := a.sessions.PublishObservation
	a.sessions.PublishObservation = func(topic, sessionID string, payload any) {
		paneID := ""
		if m, ok := payload.(map[string]any); ok {
			paneID, _ = m["paneId"].(string)
		}
		h.mu.Lock()
		h.focusEvents = append(h.focusEvents, struct{ kind, sid, paneID string }{kind: topic, sid: sessionID, paneID: paneID})
		h.mu.Unlock()
		if origPublishObs != nil {
			origPublishObs(topic, sessionID, payload)
		}
	}
	a.Signals.Notify()
}

func TestHostSlotsSidebarMenuClickCmdKAndShortcuts(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	slots := &hostSlotTestHarness{}
	attachHostSlotTestHooks(h.app, slots)

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "会话甲", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "你好甲"}}, Timestamp: now - 2000}})
	s2 := seedTestSession(t, h, "会话乙", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "你好乙"}}, Timestamp: now - 1000}})
	h.app.sessions.OpenSession(s1.ID)
	h.settle()

	// 1. InterceptSidebarClick：Cmd+Click 拦截短路，不切换 CurrentID。
	h.tester.HoldModifiers(ui.Cmd)
	clickErr := h.tester.Click("会话乙")
	h.tester.HoldModifiers(0)
	if clickErr != nil {
		t.Fatalf("Cmd+Click 会话乙失败: %v", clickErr)
	}
	h.settle()
	if len(slots.intercepted) != 1 || slots.intercepted[0] != s2.ID || h.app.CurrentID != s1.ID {
		t.Fatalf("Cmd+Click 应由插件拦截且不切主会话：intercepted=%v cur=%q", slots.intercepted, h.app.CurrentID)
	}

	// 2. SidebarMenuOpenIn 注入与点击执行。
	sidebarsess.OpenSessionMenuAtAnchor(&h.app.App, s2.ID, "sess-"+s2.ID)
	h.app.SessionList.Menu.OpenInSubmenu = true
	h.app.Signals.Notify()
	h.settle()
	if slots.lastMenuReq.InTitleBar {
		t.Fatal("侧栏菜单应传 InTitleBar=false")
	}
	if err := h.tester.Click("在分屏中打开"); err != nil {
		t.Fatalf("点击插件打开方式子菜单项失败: %v", err)
	}
	h.settle()
	if slots.openInHits != 1 {
		t.Fatalf("点击插件子菜单项应执行回调，got=%d", slots.openInHits)
	}

	// 3. CmdKEntries 合并、关键字检索与点击执行。
	h.tester.Key(ui.Cmd, ui.KeyK)
	h.settle()
	h.app.MainWindow().CmdK.Query = "host-slot-split"
	h.app.Signals.Notify()
	h.tester.Frame()
	if err := h.tester.Click("切换双屏布局"); err != nil {
		t.Fatalf("Cmd+K 未命中插件命令条目：%v", err)
	}
	h.settle()
	if slots.cmdKHits != 1 || h.app.MainWindow().CmdK.Open {
		t.Fatalf("点击插件 Cmd+K 条目应执行并关闭面板：hits=%d open=%v", slots.cmdKHits, h.app.MainWindow().CmdK.Open)
	}

	// 4. HandlePluginGlobalShortcut 派发及模态弹窗门控。
	h.tester.Key(ui.Cmd, ui.KeyBackslash)
	h.settle()
	if slots.shortcutHits != 1 {
		t.Fatalf("Cmd+\\ 应派发到插件 HandlePluginGlobalShortcut，got=%d", slots.shortcutHits)
	}
	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(ui.Cmd, ui.KeyBackslash)
	h.settle()
	if slots.shortcutHits != 1 {
		t.Fatalf("设置弹窗打开时应门控插件全局快捷键，got=%d", slots.shortcutHits)
	}
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()
}

func TestHostSlotsStageLayoutTakeoverAndFallback(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.SetLocale("zh-Hans")
	h.tester.Resize(1280, 760)
	h.settle()
	m := locales.In("zh-Hans")

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "左屏标题", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "左边内容唯一标"}}, Timestamp: now - 2000}})
	s2 := seedTestSession(t, h, "右屏标题", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "右边内容唯一标"}}, Timestamp: now - 1000}})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载左屏会话", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	singleSig := h.app.ChatSplit.ColumnSig

	// 激活内建 desktop/stage 双分屏，验证左右两屏同时渲染（含副屏冷加载）与 columnSig 更新。
	if !h.app.stage.OpenSplit(s2.ID) {
		t.Fatal("内建双分屏 OpenSplit 失败")
	}
	h.app.stage.FocusPane(pane.PrimaryID)
	h.applyUntil("加载右屏会话", func() bool {
		v := h.app.Views[s2.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	for _, want := range []string{"左屏标题", "右屏标题", "左边内容唯一标", "右边内容唯一标"} {
		if !h.tester.HasText(want) {
			t.Fatalf("双分屏舞台应同时渲染两屏标题与正文，缺少 %q，实际：%q", want, h.tester.Texts())
		}
	}
	if _, found := h.tester.Find(m.SplitDividerLabel()); !found {
		t.Fatalf("双分屏激活时应渲染分割线热区 %q", m.SplitDividerLabel())
	}
	if h.app.ChatSplit.ColumnSig == singleSig {
		t.Fatal("切入双分屏后 columnSig 应变化避免误命中单屏缓存")
	}
	splitSigHalf := h.app.ChatSplit.ColumnSig
	h.app.SetSplitShare(0.62)
	h.app.Signals.Notify()
	h.settle()
	if h.app.ChatSplit.ColumnSig == splitSigHalf {
		t.Fatal("修改内存分屏比例 ChatSplit.Share 后 columnSig 应随比例变化")
	}

	// 关闭分屏总开关后平滑回退单屏并恢复单会话渲染。
	h.app.stage.SetEnabled(false)
	h.settle()
	if _, found := h.tester.Find(m.SplitDividerLabel()); found {
		t.Fatal("关闭内建分屏后应回退单屏，不应残留分屏分割线")
	}
	if !h.tester.HasText("左边内容唯一标") {
		t.Fatalf("回退单屏后应保留当前会话内容，实际：%q", h.tester.Texts())
	}
}

func TestOpenSessionSplitFocusSwapAndBlankAutoCollapse(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	slots := &hostSlotTestHarness{}
	attachHostSlotTestHooks(h.app, slots)

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "会话一", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "1"}}, Timestamp: now - 3000}})
	s2 := seedTestSession(t, h, "会话二", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "2"}}, Timestamp: now - 2000}})
	s3 := seedTestSession(t, h, "会话三", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "3"}}, Timestamp: now - 1000}})

	h.app.sessions.OpenSession(s1.ID)
	h.settle()

	// 为 s1 打开右侧面板状态，为 s2 预设关闭且无标签状态，验证分屏内切焦保存 s1 状态并按 PreserveSplitPanelOpenState 保持单面板展开且为 s2 补齐独立开始页。
	h.setPanelOpen(true)
	s1Tab, ok := h.activePanelTab()
	if !ok || s1Tab.Kind != string(state.PanelStart) {
		t.Fatalf("s1 应已打开开始页标签，实际=%+v (ok=%v)", s1Tab, ok)
	}
	if h.app.Prefs.PanelSessions == nil {
		h.app.Prefs.PanelSessions = map[string]state.SavedPanelState{}
	}
	h.app.Prefs.PanelSessions[s2.ID] = state.SavedPanelState{Open: false}

	h.app.EnsurePanes()
	h.app.Composer.Panes.OpenSecondary(s2.ID)
	h.app.Composer.Panes.SetActive(pane.PrimaryID)

	// 1. openSession(s2) 命中另一分屏：原地切焦而不破坏分屏、不重复打开 s2、同步面板并广播 pane.focus_changed。
	h.app.sessions.OpenSession(s2.ID)
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("命中另一分屏时不应破坏双分屏状态")
	}
	if h.app.Composer.Panes.Primary.SessionID != s1.ID || h.app.Composer.Panes.Secondary.SessionID != s2.ID {
		t.Fatalf("两屏会话应保持各自原地不重复：primary=%q secondary=%q", h.app.Composer.Panes.Primary.SessionID, h.app.Composer.Panes.Secondary.SessionID)
	}
	if h.app.Composer.Panes.ActiveID != pane.SecondaryID || h.app.CurrentID != s2.ID {
		t.Fatalf("激活窗格与 CurrentID 应切到副屏 s2：active=%q current=%q", h.app.Composer.Panes.ActiveID, h.app.CurrentID)
	}
	if saved := h.app.panelCtrl.LayoutSnapshot(s1.ID); !saved.Open {
		t.Fatalf("切焦前应保存 s1 的面板开启态，实际 %+v", saved)
	}
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("双分屏内原地切焦应按 PreserveSplitPanelOpenState 保持右侧单面板展开不跳动")
	}
	if activeTab, ok := h.activePanelTab(); !ok || activeTab.Kind != string(state.PanelStart) || activeTab.ID == s1Tab.ID {
		t.Fatalf("切焦到无标签的 s2 后应补齐 s2 独立开始页标签，实际 %+v", activeTab)
	}
	slots.mu.Lock()
	var focusEv *struct{ kind, sid, paneID string }
	for i := range slots.focusEvents {
		if slots.focusEvents[i].kind == "pane.focus_changed" {
			ev := slots.focusEvents[i]
			focusEv = &ev
		}
	}
	slots.mu.Unlock()
	if focusEv == nil || focusEv.sid != s2.ID || focusEv.paneID != pane.SecondaryID {
		t.Fatalf("原地切焦应发布 pane.focus_changed 事件，实际 %+v", focusEv)
	}

	// 2. 在非空白激活窗格（当前 Secondary = s2）切往两屏之外的 s3：仅替换当前激活窗格，Primary(s1) 保持不动。
	h.app.sessions.OpenSession(s3.ID)
	if !h.app.Composer.Panes.IsSplit() || h.app.Composer.Panes.Primary.SessionID != s1.ID || h.app.Composer.Panes.Secondary.SessionID != s3.ID {
		t.Fatalf("切往第三会话应仅替换当前激活窗格：split=%v primary=%q secondary=%q", h.app.Composer.Panes.IsSplit(), h.app.Composer.Panes.Primary.SessionID, h.app.Composer.Panes.Secondary.SessionID)
	}

	// 3. 当前激活窗格为空白页（""）时切往两屏之外的 s2：自动收起分屏并在单屏打开 s2。
	h.app.sessions.OpenSession("")
	if !h.app.Composer.Panes.IsSplit() || h.app.CurrentID != "" || h.app.Composer.Panes.Primary.SessionID != s1.ID {
		t.Fatalf("在激活窗格新建空白对话应保持另一屏不变：split=%v cur=%q primary=%q", h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.Primary.SessionID)
	}
	h.app.sessions.OpenSession(s2.ID)
	if h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID || h.app.Composer.Panes.Primary.SessionID != s2.ID {
		t.Fatalf("空白激活窗格切往外部会话应自动收起分屏：split=%v cur=%q primary=%q", h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.Primary.SessionID)
	}
}
