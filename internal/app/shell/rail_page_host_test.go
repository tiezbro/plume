package shell

import (
	"context"
	"plume/internal/ui/tokens/theme"
	"runtime"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type railPageHostTestPlugin struct {
	id           string
	pageID       string
	title        string
	tooltip      string
	badgeCount   int
	shortcutHits int
	lastPageID   string
	lastW        float32
	lastH        float32
}

func (p *railPageHostTestPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             p.id,
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *railPageHostTestPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *railPageHostTestPlugin) Deactivate(context.Context) error        { return nil }

func (p *railPageHostTestPlugin) RailPages(locales.Messages) []stateplugins.RailPageSpec {
	return []stateplugins.RailPageSpec{
		{
			ID:         p.pageID,
			Title:      p.title,
			Tooltip:    p.tooltip,
			Icon:       icons.Clock,
			BadgeCount: p.badgeCount,
			Order:      10,
		},
	}
}

func (p *railPageHostTestPlugin) BuildRailPage(_ locales.Messages, pageID string, width, height float32) {
	p.lastPageID = pageID
	p.lastW = width
	p.lastH = height
	ui.Column().Key("test-rail-page-"+pageID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(8)).Children(func() {
		ui.Text("RAIL-PAGE-BODY:"+pageID).Style(s.FontSize(16), s.TextColor(theme.Peek().Ink))
		ui.Text("插件独立页正文内容").Style(s.FontSize(13), s.TextColor(theme.Peek().InkMuted))
	})
}

func (p *railPageHostTestPlugin) CmdKEntries(string, locales.Messages) []stateplugins.PluginCmdKEntry {
	return nil
}
func (p *railPageHostTestPlugin) SlashCommands(locales.Messages) []commands.Entry { return nil }
func (p *railPageHostTestPlugin) HandleGlobalShortcut(_ string) bool {
	if ui.Current() == nil {
		return false
	}
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
		p.shortcutHits++
	})
	return false
}

func TestRailPageHostOpenEscapeAndShortcutGating(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	plug := &railPageHostTestPlugin{
		id:         "plume.test-railpage-host",
		pageID:     "scheduled",
		title:      "定时任务",
		tooltip:    "定时任务管理",
		badgeCount: 1,
	}
	registerHostSlotTestPlugin(t, &h.app.App, plug)

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "主对话标题", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "主会话正文唯一标"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载主会话", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	// 先打开真实终端面板，用于验证切到插件独立页后快捷键门控不会偷偷唤醒隐藏终端搜索栏。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	termTab := h.app.ActivePanelTab()
	if !h.app.Panels.PanelOpen || termTab == nil || termTab.Kind != state.PanelTerminal || termTab.Term == nil {
		t.Fatalf("前置应打开终端面板: open=%v tab=%+v", h.app.Panels.PanelOpen, termTab)
	}

	// 1. 通过顶栏「搜索」打开 Cmd+K 点击插件页入口，渲染独立主舞台并隐藏聊天顶栏与右侧面板。
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("点击顶栏「搜索」失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click("定时任务"); err != nil {
		t.Fatalf("点击命令面板「定时任务」失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "scheduled" {
		t.Fatalf("点击入口后 ActivePluginRailPage 应为 scheduled，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	if !h.tester.HasText("RAIL-PAGE-BODY:scheduled") {
		t.Fatalf("主工作区应渲染插件独立页内容，实际 texts=%q", h.tester.Texts())
	}
	if h.tester.HasText("主会话正文唯一标") {
		t.Fatalf("插件独立页开启时不应继续渲染聊天正文")
	}
	if _, found := h.tester.Find("会话操作"); found {
		t.Fatal("插件独立页开启时应隐藏聊天顶栏会话操作菜单按钮")
	}
	if plug.lastPageID != "scheduled" || plug.lastW < 950 || plug.lastH < 500 {
		t.Fatalf("BuildRailPage 在侧栏展开时应收到完整右侧主工作区尺寸（不扣除已开面板宽度）：id=%q w=%v h=%v", plug.lastPageID, plug.lastW, plug.lastH)
	}
	// 1b. 独立页支持按 Cmd+B 随时收起侧栏获得全宽视野，再按 Cmd+B 恢复常驻侧栏。
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	if h.app.SidebarOpen || plug.lastW < 1150 {
		t.Fatalf("插件独立页按 Cmd+B 应可收起侧栏获得全宽工作区：open=%v w=%v", h.app.SidebarOpen, plug.lastW)
	}
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	if !h.app.SidebarOpen {
		t.Fatal("插件独立页再次按 Cmd+B 应重新展开常驻侧栏")
	}

	// 2. 窄窗下展开侧栏不应弹出侧栏抽屉遮挡插件独立页。
	m := locales.In("zh-Hans")
	h.app.SidebarOpen = true
	h.app.Signals.Notify()
	h.tester.Resize(float32(int(kit.CompactWindowWidth)-60), 760)
	h.settle()
	if _, found := h.tester.Find(m.SidebarNavLabel()); found {
		t.Fatal("窄窗处于插件独立页时严禁渲染侧栏抽屉遮挡正文")
	}
	h.tester.Resize(1240, 760)
	h.settle()

	// 3. inPluginPage 门控：聊天插件全局快捷键与隐藏终端搜索栏均不得误触发。
	h.tester.Key(ui.Cmd, ui.KeyBackslash)
	h.settle()
	if plug.shortcutHits != 0 {
		t.Fatalf("插件独立页开启时应门控聊天插件全局快捷键，got=%d", plug.shortcutHits)
	}
	if runtime.GOOS == "darwin" {
		h.tester.Key(ui.Cmd, ui.KeyF)
	} else {
		h.tester.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	}
	h.settle()
	if termTab.SearchOpen || h.app.MainWindow().ActivePluginRailPage != "scheduled" {
		t.Fatalf("插件独立页下按终端搜索键不得打开隐藏终端搜索或离开插件页：search=%v page=%q", termTab.SearchOpen, h.app.MainWindow().ActivePluginRailPage)
	}

	// 4. 有模态弹窗或浮层打开时，按 Esc 不得误关闭底层插件独立页。
	h.tester.MoveTo(ui.Point{X: 600, Y: 400})
	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "scheduled" {
		t.Fatalf("设置模态弹窗打开时按 Esc 不应关闭底层插件独立页，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()

	// 5. 无模态弹窗时按 Esc 退出插件独立页回到聊天，且不会误触发后台会话 stopCurrent。
	stopped := false
	h.app.Views[s1.ID].Cancel = func() { stopped = true }
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	h.app.Views[s1.ID].Cancel = nil
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("无模态弹窗时按 Esc 应退出插件独立页，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	if stopped {
		t.Fatal("按 Esc 退出插件独立页时不应误停止后台运行中的聊天轮次")
	}
	if h.tester.HasText("RAIL-PAGE-BODY:scheduled") || !h.tester.HasText("主会话正文唯一标") {
		t.Fatalf("按 Esc 返回后应恢复原聊天内容，texts=%q", h.tester.Texts())
	}
}

func TestRailPageHostOpenSessionAndHotDisableFallback(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	plug := &railPageHostTestPlugin{
		id:         "plume.test-railpage-lifecycle",
		pageID:     "scheduled",
		title:      "定时任务",
		tooltip:    "定时任务管理",
		badgeCount: 1,
	}
	reg := registerHostSlotTestPlugin(t, &h.app.App, plug)

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "会话一", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话一正文标"}}, Timestamp: now - 2000},
	})
	s2 := seedTestSession(t, h, "会话二", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话二正文标"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载会话一", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading
	})
	h.settle()

	// 1. openSession 切到另一会话 s2 时自动清零 ActivePluginRailPage 并回到聊天。
	h.app.OpenPluginRailPage("scheduled")
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("RAIL-PAGE-BODY:scheduled") {
		t.Fatalf("前置应处于插件独立页，texts=%q", h.tester.Texts())
	}
	h.app.sessions.OpenSession(s2.ID)
	h.applyUntil("加载会话二", func() bool {
		v := h.app.Views[s2.ID]
		return v != nil && !v.Loading
	})
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || h.app.CurrentID != s2.ID {
		t.Fatalf("openSession(s2) 应退出插件独立页并打开 s2：page=%q cur=%q", h.app.MainWindow().ActivePluginRailPage, h.app.CurrentID)
	}
	if !h.tester.HasText("会话二正文标") || h.tester.HasText("RAIL-PAGE-BODY:scheduled") {
		t.Fatalf("openSession(s2) 后应展示会话二聊天内容，texts=%q", h.tester.Texts())
	}

	// 2. openSession 重新打开当前同会话 s2 时也必须自动清零 ActivePluginRailPage 回到聊天。
	h.app.OpenPluginRailPage("scheduled")
	h.app.Signals.Notify()
	h.settle()
	h.app.sessions.OpenSession(s2.ID)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText("会话二正文标") {
		t.Fatalf("openSession 打开同会话时同样应退出插件独立页：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 3. 插件热停用时自动清零 ActivePluginRailPage、移除活动栏入口并平滑回退聊天。
	h.app.OpenPluginRailPage("scheduled")
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("RAIL-PAGE-BODY:scheduled") {
		t.Fatal("前置应已渲染插件独立页")
	}
	if err := reg.SetEnabled(plug.id, false, func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatalf("热停用插件失败: %v", err)
	}
	h.app.Signals.Notify()
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("插件热停用后应自动清零 ActivePluginRailPage，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	if h.tester.HasText("RAIL-PAGE-BODY:scheduled") {
		t.Fatalf("插件热停用后不应残留旧插件页内容，texts=%q", h.tester.Texts())
	}
	if _, found := h.tester.Find("定时任务"); found {
		t.Fatal("插件热停用后活动栏入口应立即消失")
	}
	if !h.tester.HasText("会话二正文标") {
		t.Fatalf("插件热停用回退后应恢复聊天正文，texts=%q", h.tester.Texts())
	}

	// 4. 热重启插件后经命令面板重新进入，并切暗黑主题渲染独立页无崩溃。
	if err := reg.SetEnabled(plug.id, true, func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatalf("热启用插件失败: %v", err)
	}
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("点击顶栏「搜索」失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click("定时任务"); err != nil {
		t.Fatalf("重新启用后经命令面板点击「定时任务」失败: %v", err)
	}
	h.tester.SetDark(true)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "scheduled" || !h.tester.HasText("RAIL-PAGE-BODY:scheduled") {
		t.Fatalf("热重启并切暗黑主题后插件独立页应正常渲染：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}
}
