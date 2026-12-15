package shell

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"plume/internal/app/state/kit"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskbridge "plume/internal/app/desktop/bridge"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/infra/locales"
)

func TestI18nCatalogDefaultChineseAndEnglish(t *testing.T) {
	langs := locales.Catalog.Languages()
	if len(langs) < 2 || langs[0] != "zh-Hans" || !slices.Contains(langs, "en") {
		t.Fatalf("默认源语言应为 zh-Hans 且包含 en，实际：%v", langs)
	}

	// 空标签、地区中文与未知语言都应回退到默认中文。
	for _, tag := range []string{"", "zh-Hans", "zh-CN", "fr"} {
		m := locales.In(tag)
		if got := m.SettingsLanguageTitle(); got != "界面语言" {
			t.Fatalf("tag=%q SettingsLanguageTitle() = %q, want 界面语言", tag, got)
		}
		if got := m.SettingsRetryAttemptCount(3); got != "3 次" {
			t.Fatalf("tag=%q SettingsRetryAttemptCount(3) = %q, want 3 次", tag, got)
		}
	}

	// 英文及地区变体应匹配英文并遵守 ICU 单复数规则。
	for _, tag := range []string{"en", "en-US"} {
		m := locales.In(tag)
		if got := m.SettingsLanguageTitle(); got != "Interface language" {
			t.Fatalf("tag=%q SettingsLanguageTitle() = %q, want Interface language", tag, got)
		}
		if got := m.SettingsRetryAttemptCount(1); got != "1 time" {
			t.Fatalf("tag=%q SettingsRetryAttemptCount(1) = %q, want 1 time", tag, got)
		}
		if got := m.SettingsRetryAttemptCount(3); got != "3 times" {
			t.Fatalf("tag=%q SettingsRetryAttemptCount(3) = %q, want 3 times", tag, got)
		}
		if got := m.SettingsModelsConnected(1); got != "Connected · 1 model" {
			t.Fatalf("tag=%q SettingsModelsConnected(1) = %q", tag, got)
		}
		if got := m.SettingsModelsConnected(2); got != "Connected · 2 models" {
			t.Fatalf("tag=%q SettingsModelsConnected(2) = %q", tag, got)
		}
		if got := m.SettingsStoragePurgeDone(1); got != "Cleaned up 1 chat" {
			t.Fatalf("tag=%q SettingsStoragePurgeDone(1) = %q", tag, got)
		}
		if got := m.SettingsStoragePurgeDone(5); got != "Cleaned up 5 chats" {
			t.Fatalf("tag=%q SettingsStoragePurgeDone(5) = %q", tag, got)
		}
	}
}

func TestDesktopMenusLocalized(t *testing.T) {
	a := newApp(t.TempDir(), nil, state.DefaultPreferences(), nil)
	t.Cleanup(a.close)
	b := deskbridge.NewDesktopBridge(nil, &a.App, &a.desktop.bridge)
	noop := func() {}

	menuLabels := func(menu *mygo.Menu) []string {
		items := menu.Items()
		out := make([]string, 0, len(items))
		for _, it := range items {
			if it.Label != "" {
				out = append(out, it.Label)
			}
		}
		return out
	}

	zhApp := menuLabels(deskbridge.BuildApplicationMenuFor(locales.In("zh-Hans"), nil, &a.App, &a.desktop.bridge, noop))
	for _, want := range []string{"文件", "编辑", "视图", "窗口"} {
		if !slices.Contains(zhApp, want) {
			t.Fatalf("中文应用菜单缺少 %q，实际：%v", want, zhApp)
		}
	}

	enApp := menuLabels(deskbridge.BuildApplicationMenuFor(locales.In("en"), nil, &a.App, &a.desktop.bridge, noop))
	for _, want := range []string{"File", "Edit", "View", "Window"} {
		if !slices.Contains(enApp, want) {
			t.Fatalf("英文应用菜单缺少 %q，实际：%v", want, enApp)
		}
	}

	zhTray := menuLabels(b.BuildTrayMenuFor(locales.In("zh-Hans"), noop))
	for _, want := range []string{"新对话", "最近会话", "设置…", "检查更新…", "退出 Plume"} {
		if !slices.Contains(zhTray, want) {
			t.Fatalf("中文托盘菜单缺少 %q，实际：%v", want, zhTray)
		}
	}

	enTray := menuLabels(b.BuildTrayMenuFor(locales.In("en"), noop))
	for _, want := range []string{"New chat", "Recent chats", "Settings…", "Check for updates…", "Quit Plume"} {
		if !slices.Contains(enTray, want) {
			t.Fatalf("英文托盘菜单缺少 %q，实际：%v", want, enTray)
		}
	}
}

func TestSettingsLanguageSwitchAndDynamicRender(t *testing.T) {
	h := newHarness(t)
	chosen := ""
	var switched []string
	h.app.Host.ChosenLocale = func() string { return chosen }
	h.app.Host.SetLocale = func(tag string) {
		chosen = tag
		switched = append(switched, tag)
		h.tester.SetLocale(tag)
	}

	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Signals.Notify()
	h.settle()

	// 默认中文渲染，并显示语言母语选项。
	for _, want := range []string{"界面语言", "仅用于菜单、设置和操作提示", "跟随系统", i18n.Autonym("zh-Hans"), i18n.Autonym("en"), "对话与模型行为"} {
		if !h.tester.HasText(want) {
			t.Fatalf("默认常规设置页缺少 %q，当前文本：%q", want, h.tester.Texts())
		}
	}
	if allTexts := strings.Join(h.tester.Texts(), "\n"); strings.Contains(allTexts, "当前系统语言") || strings.Contains(allTexts, "System detected") {
		t.Fatalf("界面语言描述不应拼接当前系统语言，当前文本：%q", h.tester.Texts())
	}
	detailRectSys, ok := h.tester.Find("仅用于菜单、设置和操作提示")
	if !ok {
		t.Fatal("未找到界面语言中文描述节点")
	}
	enBtnRectSys, ok := h.tester.Find("English")
	if !ok {
		t.Fatal("未找到界面语言 English 分段按钮")
	}

	// 切换到 English，整个设置面板即时切为英文。
	if err := h.tester.Click("English"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(switched) != 1 || switched[0] != "en" {
		t.Fatalf("点击 English 应调用 setLocale(\"en\")，实际：%v", switched)
	}
	for _, want := range []string{"Settings", "Appearance", "General", "Interface language", "Used for menus, settings, and hints only", "System", "Conversation & model", "Default permission mode", "Home", "Marketplace"} {
		if !h.tester.HasText(want) {
			t.Fatalf("切到英文后常规设置页/侧栏缺少 %q，当前文本：%q", want, h.tester.Texts())
		}
	}
	if allTexts := strings.Join(h.tester.Texts(), "\n"); strings.Contains(allTexts, "System detected") {
		t.Fatalf("英文界面语言描述不应拼接系统检测文案，当前文本：%q", h.tester.Texts())
	}
	detailRectEn, ok := h.tester.Find("Used for menus, settings, and hints only")
	if !ok {
		t.Fatal("未找到界面语言英文描述节点")
	}
	enBtnRectEn, ok := h.tester.Find("English")
	if !ok {
		t.Fatal("切到英文后未找到 English 分段按钮")
	}
	if detailRectEn.H != detailRectSys.H {
		t.Fatalf("中英文界面语言描述高度应保持同为单行，中文=%.2f 英文=%.2f", detailRectSys.H, detailRectEn.H)
	}
	if enBtnRectEn.Y != enBtnRectSys.Y {
		t.Fatalf("切到英文后界面语言分段控件纵坐标发生抖动，切换前=%.2f 切换后=%.2f", enBtnRectSys.Y, enBtnRectEn.Y)
	}
	if h.tester.HasText("主页") || h.tester.HasText("插件市场") {
		t.Fatalf("切到英文后侧栏不应残留中文导航文案，当前文本：%q", h.tester.Texts())
	}

	// 切到外观页确认所有静态切片重构项也实时为英文。
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Signals.Notify()
	h.settle()
	for _, want := range []string{"Light theme", "Code appearance", "Typography & code", "Plume Default", "Reset"} {
		if !h.tester.HasText(want) {
			t.Fatalf("切到英文后外观设置页缺少 %q，当前文本：%q", want, h.tester.Texts())
		}
	}

	// 切回常规页点击 System，回到默认中文。
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("System"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(switched) != 2 || switched[1] != "" {
		t.Fatalf("点击 System 应调用 setLocale(\"\")，实际：%v", switched)
	}
	for _, want := range []string{"界面语言", "跟随系统", "对话与模型行为", "主页", "插件市场"} {
		if !h.tester.HasText(want) {
			t.Fatalf("切回跟随系统后应恢复默认中文 %q，当前文本：%q", want, h.tester.Texts())
		}
	}

	// 从跟随系统切到简体中文时，描述高度与分段控件纵坐标也应保持不变（零抖动）。
	if err := h.tester.Click(i18n.Autonym("zh-Hans")); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(switched) != 3 || switched[2] != "zh-Hans" {
		t.Fatalf("点击简体中文应调用 setLocale(\"zh-Hans\")，实际：%v", switched)
	}
	detailRectZh, ok := h.tester.Find("仅用于菜单、设置和操作提示")
	if !ok {
		t.Fatal("切到简体中文后未找到界面语言描述节点")
	}
	enBtnRectZh, ok := h.tester.Find("English")
	if !ok {
		t.Fatal("切到简体中文后未找到 English 分段按钮")
	}
	if detailRectZh.H != detailRectSys.H || enBtnRectZh.Y != enBtnRectSys.Y {
		t.Fatalf("跟随系统切到简体中文发生布局抖动：detailH %.2f->%.2f, btnY %.2f->%.2f",
			detailRectSys.H, detailRectZh.H, enBtnRectSys.Y, enBtnRectZh.Y)
	}
}

func TestMainUIEnglishRender(t *testing.T) {
	h := newHarness(t)
	h.tester.SetLocale("en")
	h.settle()

	// 1. 欢迎页与侧栏在英文模式下应完整渲染英文，且不再展示已移除的快捷建议按钮与 Plan 按钮。
	for _, want := range []string{"Home", "Marketplace", "New chat", "No chats yet.", "Connect Magpie", "Auto-approve"} {
		if !h.tester.HasText(want) {
			t.Fatalf("英文欢迎页/侧栏缺少 %q，当前文本：%q", want, h.tester.Texts())
		}
	}
	if h.tester.HasText("主页") || h.tester.HasText("插件市场") {
		t.Fatalf("英文模式下侧栏不应残留中文「主页」/「插件市场」，当前文本：%q", h.tester.Texts())
	}
	if h.tester.HasText("Plan") {
		t.Fatalf("极简输入框不应再展示已移除的 Plan 按钮，当前文本：%q", h.tester.Texts())
	}
	if !strings.Contains(strings.Join(h.tester.Texts(), "\n"), "what should we build today?") &&
		!strings.Contains(strings.Join(h.tester.Texts(), "\n"), "What should we build today?") {
		t.Fatalf("英文欢迎页应展示构建引导文案，当前文本：%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("Plume Logo"); !ok {
		t.Fatalf("英文欢迎页应展示居中 Plume Logo，当前文本：%q", h.tester.Texts())
	}
	for _, removed := range []string{"Understand code", "Build a feature", "Review changes", "Fix an error"} {
		if h.tester.HasText(removed) {
			t.Fatalf("英文欢迎页不应再展示已移除建议芯片 %q，当前文本：%q", removed, h.tester.Texts())
		}
	}

	// 2. 新对话无项目时 Cmd+K 仅列可用面板（终端），不列项目文件/Git；打开项目会话后展示完整英文面板项与分组。
	h.app.MainWindow().CmdK.Open = true
	h.app.Signals.Notify()
	h.settle()
	for _, want := range []string{"Actions", "Open terminal", "Add project…"} {
		if !h.tester.HasText(want) {
			t.Fatalf("英文命令面板缺少 %q，当前文本：%q", want, h.tester.Texts())
		}
	}
	if h.tester.HasText("Open project files") || h.tester.HasText("Open Git panel") {
		t.Fatalf("无项目新对话命令面板不应显示项目文件/Git，当前文本：%q", h.tester.Texts())
	}
	h.app.MainWindow().CmdK.Open = false

	projDir := t.TempDir()
	proj := project.Project{ID: "p-en", Name: "Demo", Path: projDir}
	h.app.Projects = append(h.app.Projects, proj)
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: "s-en", Title: "Demo session", ProjectID: proj.ID, CWD: projDir})
	h.app.CurrentID = "s-en"
	h.app.Composer.Panes.EnsureInit()
	h.app.Composer.Panes.Primary.SessionID = "s-en"
	h.app.Signals.Notify()
	h.settle()

	h.app.MainWindow().CmdK.Open = true
	h.app.Signals.Notify()
	h.settle()
	for _, want := range []string{"Actions", "Open project files", "Open Git panel", "Add project…"} {
		if !h.tester.HasText(want) {
			t.Fatalf("英文项目会话命令面板缺少 %q，当前文本：%q", want, h.tester.Texts())
		}
	}
	h.app.MainWindow().CmdK.Open = false
	h.app.Signals.Notify()

	// 3. 右侧面板（项目文件 / Git）在项目会话下应渲染英文界面与非仓库提示。
	panelframe.TogglePanelKindShortcut(&h.app.App, &h.app.panels.frame, state.PanelFiles)
	h.settle()
	if cur, ok := h.activePanelTab(); !ok || cur.Kind != string(state.PanelFiles) {
		t.Fatalf("项目会话应可打开项目文件面板，实际=%+v (ok=%v)", cur, ok)
	}
	panelframe.TogglePanelKindShortcut(&h.app.App, &h.app.panels.frame, state.PanelGit)
	h.applyUntil("wait git panel non-repo status", func() bool {
		cur, ok := h.activePanelTab()
		if !ok || cur.Kind != string(state.PanelGit) {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("No Git repository here") && h.tester.HasText("Set up a repository")
	})
	h.settle()
	if !h.tester.HasText("No Git repository here") || !h.tester.HasText("Set up a repository") {
		t.Fatalf("英文 Git 面板缺少非仓库英文文案，当前文本：%q", h.tester.Texts())
	}

	// 4. 工具组汇总、相对时间与对话时间格式化。
	en := locales.In("en")
	calls := []*state.ToolCallEntry{
		{Id: "1", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`), Done: true},
		{Id: "2", Name: "read", Input: json.RawMessage(`{"path":"b.go"}`), Done: true},
		{Id: "3", Name: "bash", Input: json.RawMessage(`{"command":"go test"}`), Done: true, IsError: true},
	}
	if got := chattools.ToolGroupHeadlineWithThoughtsFor(en, calls, 1, false); got != "Read 2 files, Ran 1 command (1 failed), Thought 1 time" {
		t.Fatalf("英文工具组汇总不符：%q", got)
	}
	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.Local)
	if got := kit.SessionAgeFor(en, now.Add(-5*time.Minute), now); got != "5m" {
		t.Fatalf("英文相对时间不符：%q", got)
	}
	if got := chattranscript.FormatConversationTimeFor(en, now.Add(-24*time.Hour), now); got != "Yesterday 14:30" {
		t.Fatalf("英文对话时间不符：%q", got)
	}
}

func TestInternalPackagesLocalized(t *testing.T) {
	// 因为同包前序 UI 测试可能通过 ui.Tester.SetLocale("zh-Hans") 覆盖了进程级 i18n.Locale()，
	// 这里先显式清除 Tester 语言覆写，确保本测试准确受 MYGO_LOCALE=en 驱动。
	resetTT := ui.NewTester(func() {}, 1, 1)
	resetTT.SetLocale("")
	resetTT.Close()
	t.Setenv("MYGO_LOCALE", "en")

	// 1. 命令风险与工作区边界理由。
	risk := agent.AssessCommand("sudo rm -rf /tmp/foo", workspace.Scope{})
	if !risk.Risky || risk.Reason != "Command requests elevated privileges (sudo/su)" {
		t.Fatalf("英文命令风险描述不符：%+v", risk)
	}
	dec := workspace.CheckRead(workspace.Scope{CWD: "/tmp/proj"}, "/tmp/home/.ssh/id_rsa")
	if dec.Reason != "Reading a local secret or credential file" {
		t.Fatalf("英文工作区边界原因不符：%+v", dec)
	}

	// 2. 沙箱错误既动态本地化又保持 errors.Is 兼容。
	if !errors.Is(sandbox.ErrUnavailable, sandbox.ErrUnavailable) {
		t.Fatal("sandbox.ErrUnavailable 必须支持 errors.Is")
	}
	if !strings.Contains(sandbox.ErrUnavailable.Error(), "sandbox") {
		t.Fatalf("英文沙箱错误文案不符：%q", sandbox.ErrUnavailable.Error())
	}

	// 3. 会话导出 Markdown 与分叉后缀在英文下均为英文。
	store, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	created, err := store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), created.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "hello"}},
	}); err != nil {
		t.Fatal(err)
	}
	md, err := store.ExportMarkdown(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- Created:", "- Chat ID:", "## User"} {
		if !strings.Contains(md, want) {
			t.Fatalf("英文导出 Markdown 缺少 %q：\n%s", want, md)
		}
	}
	forked, err := store.Fork(context.Background(), created.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(forked.Title, " (fork)") {
		t.Fatalf("英文分叉标题后缀不符：%q", forked.Title)
	}
}
