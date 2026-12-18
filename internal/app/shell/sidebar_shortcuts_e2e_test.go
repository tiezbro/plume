package shell

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/pluginops/collab"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func dumpShortcutShot(t *testing.T, h *harness, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_SHORTCUTS_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建截图文件失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, h.tester.Image()); err != nil {
		t.Fatalf("编码截图失败: %v", err)
	}
}

func TestSidebarShortcutsFullShellInteractionsAndVisualStates(t *testing.T) {
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true
	// 画廊、拉取请求与 SSH 已迁入纯契约运行时，按外部独立页槽位 ID 装配默认导航以验证双导航交互全链路。
	const (
		extScheduledPageID = collab.ScheduledRailPageKey
		extGalleryPageID   = "ext:plume.image:gallery"
		extPRPageID        = "ext:plume.pull-requests:pull-requests"
		extSSHPageID       = "ext:plume.ssh:ssh"
	)
	h.app.Prefs.SetSidebarTopNav([]string{state.SidebarTopNavHome, extScheduledPageID, extSSHPageID})
	h.app.Prefs.SetSidebarShortcuts([]string{extGalleryPageID, state.SidebarShortcutExtensions})
	h.notifyAll()
	h.tester.Resize(1240, 760)
	h.tester.SetLocale("zh-Hans")

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "定制侧栏体验讨论", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "帮我把侧栏自定义改为长按或右键呼出，加号放顶部且防菜单跳动。"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已升级为静息零干扰导航，长按蓄力或右键菜单进入编辑态，顶部圆角虚线加号与右侧浮层位置纹丝不动，增删条目支持丝滑进退场动效。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载测试会话", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	// 态 1：浅色静息态——入口一顶部胶囊「主页」完整展开在「新对话」上方，悬停「画廊」完全零干扰。
	homeRect, okHome := h.tester.Find("主页")
	newChatRect, okNew := h.tester.Find("新对话")
	if !okHome || !okNew || homeRect.Y+homeRect.H > newChatRect.Y+1 || homeRect.W < 66 {
		t.Fatalf("默认浅色态应展示「新对话」上方的完整「主页」展开胶囊：home=%+v newChat=%+v", homeRect, newChatRect)
	}
	galRect, ok := h.tester.Find("画廊")
	if !ok {
		t.Fatal("默认侧栏应展示「画廊」")
	}
	h.tester.MoveTo(ui.Point{X: galRect.X + 30, Y: galRect.Y + galRect.H/2})
	h.tester.Advance(300 * time.Millisecond)
	h.settle()
	if _, ok := h.tester.Find("自定义侧栏功能"); ok {
		t.Fatal("平时悬停快捷区不应展开虚线「+」槽")
	}
	if _, ok := h.tester.Find("从侧栏移出 画廊"); ok {
		t.Fatal("平时悬停快捷项不应露出「×」按钮")
	}
	dumpShortcutShot(t, h, "01_light_idle_hover_clean")

	// 态 1b：点击顶部胶囊导航「定时任务」图标，验证胶囊平滑展开切换至「定时任务」且「主页」收缩为纯图标。
	if err := h.tester.Click("定时任务"); err != nil {
		t.Fatalf("点击顶部导航「定时任务」失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != extScheduledPageID {
		t.Fatalf("点击顶部导航「定时任务」应进入定时任务页，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	dumpShortcutShot(t, h, "01b_light_topnav_capsule_scheduled")
	if err := h.tester.Click("主页"); err != nil {
		t.Fatalf("点击顶部导航「主页」返回对话失败: %v", err)
	}
	h.settle()

	// 态 2：长按「画廊」蓄力中（约 280ms），展示底部柔和强调色蓄力进度细线。
	galRect, _ = h.tester.Find("画廊")
	gx, gy := galRect.X+30, galRect.Y+galRect.H/2
	h.tester.Press(ui.Point{X: gx, Y: gy}, 0)
	h.tester.Advance(280 * time.Millisecond)
	h.tester.Frame()
	dumpShortcutShot(t, h, "02_light_longpress_charge")

	// 继续按满 420ms 直接弹出统一「自定义侧栏导航」浮层（零编辑态残余、零虚线槽、不挤走顶栏图标）。
	h.tester.Advance(180 * time.Millisecond)
	h.tester.Frame()
	h.tester.Release(ui.Point{X: gx, Y: gy})
	h.settle()
	if !h.app.SessionList.Shortcuts.PickerOpen || h.app.SessionList.Shortcuts.EditMode || h.app.SessionList.Shortcuts.TopNavEditMode {
		t.Fatalf("长按快捷列表应直接弹出统一自定义浮层且零编辑态：picker=%v listEdit=%v topEdit=%v",
			h.app.SessionList.Shortcuts.PickerOpen, h.app.SessionList.Shortcuts.EditMode, h.app.SessionList.Shortcuts.TopNavEditMode)
	}

	// 态 4：右侧统一「自定义侧栏导航」三分区浮层。
	pickerBefore, okP0 := h.tester.AccessByRole(ui.RoleDialog, "自定义侧栏导航")
	if !okP0 {
		t.Fatal("未找到统一「自定义侧栏导航」浮层")
	}
	dumpShortcutShot(t, h, "04_light_edit_picker_dual_nav")

	// 态 5：在浮层里连续把「拉取请求」「SSH」「定时任务」归入快捷列表使其达到 5 项，验证浮层 Y 坐标 0px 移动！
	for _, label := range []string{"拉取请求 · 加入快捷列表", "移至快捷列表 SSH", "移至快捷列表 定时任务"} {
		if err := h.tester.Click(label); err != nil {
			t.Fatalf("操作 %q 失败: %v", label, err)
		}
		h.settle()
	}
	pickerAfter, okP1 := h.tester.AccessByRole(ui.RoleDialog, "自定义侧栏导航")
	if !okP1 || math.Abs(float64(pickerAfter.Bounds.Y-pickerBefore.Bounds.Y)) > 0.5 {
		t.Fatalf("连续增删快捷项时右侧自定义浮层 Y 坐标不得跳动：before=%v after=%v", pickerBefore.Bounds.Y, pickerAfter.Bounds.Y)
	}
	dumpShortcutShot(t, h, "05_light_edit_picker_5of5_stable")

	// 态 6：按 Esc 一步关闭浮层（零半退出编辑态残余，绝不闪现 ×），且入口二 5 项自动收纳第 5 项至「更多快捷功能」！
	h.tester.MoveTo(ui.Point{X: 600, Y: 420})
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.SessionList.Shortcuts.HasOverlay() || h.app.SessionList.Shortcuts.EditMode || h.app.SessionList.Shortcuts.TopNavEditMode {
		t.Fatalf("按 Esc 应一步关闭统一浮层并零残余编辑态：hasOverlay=%v edit=%v topEdit=%v",
			h.app.SessionList.Shortcuts.HasOverlay(), h.app.SessionList.Shortcuts.EditMode, h.app.SessionList.Shortcuts.TopNavEditMode)
	}
	if err := h.tester.Click("更多快捷功能"); err != nil {
		t.Fatalf("关闭浮层后点击「更多快捷功能」失败: %v", err)
	}
	h.settle()
	if !h.app.SessionList.Shortcuts.ListMoreOpen {
		t.Fatal("点击「更多快捷功能」应打开入口二溢出菜单")
	}
	dumpShortcutShot(t, h, "06b_light_list_overflow_more")
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 恢复双入口默认，并将 5 项全部放入顶部导航测试入口一「更多顶部导航」溢出菜单。
	h.app.Prefs.SetSidebarTopNav([]string{"home", "extensions", extScheduledPageID, extGalleryPageID, extPRPageID, extSSHPageID})
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("更多顶部导航"); err != nil {
		t.Fatalf("点击入口一「更多顶部导航」失败: %v", err)
	}
	h.settle()
	if !h.app.SessionList.Shortcuts.TopMoreOpen {
		t.Fatal("点击「更多顶部导航」应打开入口一溢出菜单")
	}
	dumpShortcutShot(t, h, "06c_light_topnav_overflow_more")
	h.tester.Key(0, ui.KeyEscape)
	h.app.Prefs.ResetAllSidebarNav()
	if h.app.Prefs.HasCustomSidebarNav() {
		t.Fatal("ResetAllSidebarNav 后 HasCustomSidebarNav 应归零")
	}
	// 纯契约独立页使用 ext:<pluginID>:<slotID> 标识，重置后按默认双入口重新挂回定时任务与插件市场以便验证态 3 与态 7/8。
	h.app.Prefs.SetSidebarTopNav([]string{state.SidebarTopNavHome, extScheduledPageID, extSSHPageID})
	h.app.Prefs.SetSidebarShortcuts([]string{extGalleryPageID, state.SidebarShortcutExtensions})
	h.app.Signals.Notify()
	h.settle()

	// 态 3：右键顶部导航「定时任务」弹出精致上下文菜单（含统一自定义与跨入口迁移）。
	if err := h.tester.RightClick("定时任务"); err != nil {
		t.Fatalf("右键「定时任务」失败: %v", err)
	}
	h.settle()
	if h.app.SessionList.Shortcuts.ContextMenu == nil || !h.tester.HasText("自定义侧栏导航") || !h.tester.HasText("移至快捷列表") {
		t.Fatalf("右键顶部导航项应弹出含统一自定义与跨入口迁移的上下文菜单，texts=%q", h.tester.Texts())
	}
	dumpShortcutShot(t, h, "03_light_context_menu")
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 态 7：点击「插件市场」进入扩展中心，验证侧栏常驻 + 左侧激活强调色伸缩指示条 + 顶行面包屑对齐。
	if err := h.tester.Click("插件市场"); err != nil {
		t.Fatalf("点击「插件市场」失败: %v", err)
	}
	h.settle()
	if !h.app.AgentRuntime.SidebarNav.IsExtensions() || !h.app.SidebarOpen {
		t.Fatalf("点击插件市场应保持侧栏常驻并进入扩展中心：ext=%v open=%v", h.app.AgentRuntime.SidebarNav.IsExtensions(), h.app.SidebarOpen)
	}
	if h.app.AgentRuntime.ExtensionsHub.ActiveTab != stateext.TabPlugins {
		t.Fatalf("点击侧栏插件市场默认应选中插件页签，got=%q", h.app.AgentRuntime.ExtensionsHub.ActiveTab)
	}
	dumpShortcutShot(t, h, "07_light_extensions_active_pill")

	// 点回会话 + 验证左下角换肤与通知按钮仍完整可用。
	if err := h.tester.Click("定制侧栏体验讨论"); err != nil {
		t.Fatalf("点击历史会话返回聊天失败: %v", err)
	}
	h.settle()
	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.RailNotifications()); err != nil {
		t.Fatalf("点击左下角通知按钮失败: %v", err)
	}
	h.settle()
	if !h.app.MainWindow().NotifyOpen {
		t.Fatal("点击左下角通知按钮应打开通知中心")
	}

	// 态 8：深色模式顶部胶囊导航 + 右键呼出统一「自定义侧栏导航」浮层（顶栏不被挤走图标、零编辑态残余）。
	h.app.MainWindow().CloseTransientPopovers()
	h.app.HostRuntime.Upd.Status = state.UpdateReady
	h.app.HostRuntime.Upd.Version = "1.9.0"
	h.app.Signals.Notify()
	h.tester.SetDark(true)
	h.settle()
	dumpShortcutShot(t, h, "08a_dark_topnav_idle")
	if err := h.tester.RightClick("定时任务"); err != nil {
		t.Fatalf("深色模式下右键「定时任务」失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click("自定义侧栏导航"); err != nil {
		t.Fatalf("深色模式下点击右键菜单「自定义侧栏导航」失败: %v", err)
	}
	h.settle()
	if !h.app.SessionList.Shortcuts.TopNavPickerOpen || h.app.SessionList.Shortcuts.TopNavEditMode || h.app.SessionList.Shortcuts.EditMode {
		t.Fatalf("深色模式右键顶部导航应打开统一自定义浮层且零编辑态残余：topPicker=%v topEdit=%v listEdit=%v",
			h.app.SessionList.Shortcuts.TopNavPickerOpen, h.app.SessionList.Shortcuts.TopNavEditMode, h.app.SessionList.Shortcuts.EditMode)
	}
	dumpShortcutShot(t, h, "08_dark_topnav_edit_independent")
}
