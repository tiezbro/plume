// regression_p7_test.go 验证 P7 设置主弹窗、重试数字框连按、个性化/记忆二次打开清脏草稿、左侧导航图标色与命令诊断切换项目。
package dialog_test

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	toolsext "plume/internal/core/agent/tools/ext"
	corememory "plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
	"plume/internal/ui/tokens/theme"
)

func hasTextFieldValue(tt *ui.Tester, want string) bool {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Value == want {
			return true
		}
	}
	return false
}

func hasTextContaining(tt *ui.Tester, sub string) bool {
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, sub) {
			return true
		}
	}
	return false
}

func TestP7RetryNumberFieldContinuousStepKeepsFocus(t *testing.T) {
	h := newSettingsHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Settings.RetryOpenKind = llm.FailureNetwork
	pol := h.app.Prefs.ResolvedRetryPolicy()
	pol.Network.Retries = llm.RetryInt(3)
	h.app.Prefs.RetryPolicy = &pol
	h.settle()

	kit.EnsureScroll(&h.app.Settings.SettingsScroll).ScrollTo(0, 620)
	h.settle()

	// 找到「重试次数」数字框（RoleTextField / Label = "重试次数"）并点击聚焦。
	var timesBox ui.Rect
	found := false
	for _, info := range h.tester.AccessAll() {
		if info.Role == ui.RoleTextField && strings.Contains(info.Name, "重试次数") {
			timesBox = info.Bounds
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("找不到「重试次数」数值输入框，access=%+v", h.tester.AccessAll())
	}
	h.tester.ClickAt(ui.Point{X: timesBox.X + timesBox.W/2, Y: timesBox.Y + timesBox.H/2})
	h.tester.Frame()

	// 连续按 3 次 ↑ 与 1 次 ↓：不重建 NumberField、不失焦，数值从 3 → 4 → 5 → 6 → 5。
	for step, expected := range []int{4, 5, 6} {
		h.tester.Key(0, ui.KeyUp)
		h.tester.Frame()
		got := h.app.Prefs.ResolvedRetryPolicy().Network.Retries
		if got == nil || *got != expected {
			t.Fatalf("第 %d 次按 ↑ 后重试次数应为 %d，实际=%v", step+1, expected, got)
		}
	}
	h.tester.Key(0, ui.KeyDown)
	h.tester.Frame()
	got := h.app.Prefs.ResolvedRetryPolicy().Network.Retries
	if got == nil || *got != 5 {
		t.Fatalf("连续按 ↓ 后重试次数应回落至 5，实际=%v", got)
	}
	assertCleanDialogTestSignals(t, h.tester)
}

func TestP7PersonalizationAndMemoryReopenDiscardsDirtyDraft(t *testing.T) {
	h := newSettingsHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	h.app.RT.Ext.ExtBundle = &toolsext.Bundle{
		Memory: corememory.NewStore(h.app.DataDir, nil),
	}
	// 写入已持久化的自定义指令，验证二次打开后丢弃脏草稿并还原持久化内容。
	h.app.Prefs.Personalization = &state.PersonalizationPrefs{CustomInstructions: "persisted-instruction"}
	h.app.SavePreferences()
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPersonalization
	h.settle()

	pst := setdialog.PersonalizationStateForTest(&h.app.dialogHost)
	if pst.InstructionsDraft != "persisted-instruction" || !hasTextFieldValue(h.tester, "persisted-instruction") {
		t.Fatalf("首次打开个性化页应载入持久化指令，draft=%q access=%+v", pst.InstructionsDraft, h.tester.AccessAll())
	}
	// 模拟用户编辑出未保存的脏草稿。
	pst.InstructionsDraft = "unsaved-dirty-personalization"
	pst.Notify()
	h.settle()
	if !hasTextFieldValue(h.tester, "unsaved-dirty-personalization") {
		t.Fatalf("修改草稿后应反映在输入框中，draft=%q", pst.InstructionsDraft)
	}

	// 通过 Esc 关闭设置弹窗并再次打开个性化页：未保存脏草稿必须被丢弃并还原为持久化内容。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.Settings.SettingsOpen {
		t.Fatal("按 Esc 应关闭设置弹窗")
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPersonalization
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	h.settle()

	if pst.InstructionsDraft != "persisted-instruction" {
		t.Fatalf("二次打开个性化页应丢弃未保存脏草稿，got=%q want=%q", pst.InstructionsDraft, "persisted-instruction")
	}
	if hasTextFieldValue(h.tester, "unsaved-dirty-personalization") || !hasTextFieldValue(h.tester, "persisted-instruction") {
		t.Fatalf("二次打开个性化页输入框应回显持久化内容，draft=%q", pst.InstructionsDraft)
	}

	// 切到记忆页，制造未保存的新增记忆草稿后关闭再重开，验证草稿被清空。
	h.app.Settings.SettingsSection = state.SecMemory
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()

	mst := setdialog.MemoryStateForTest(&h.app.dialogHost)
	mst.NewUserDraft = "unsaved-dirty-memory"
	mst.Notify()
	h.settle()
	if !hasTextFieldValue(h.tester, "unsaved-dirty-memory") {
		t.Fatalf("记忆页新增输入框应回显草稿，draft=%q", mst.NewUserDraft)
	}

	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.Settings.SettingsOpen {
		t.Fatal("记忆页按 Esc 应关闭设置弹窗")
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecMemory
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	h.settle()

	if mst.NewUserDraft != "" {
		t.Fatalf("二次打开记忆页应清空未保存草稿，got=%q", mst.NewUserDraft)
	}
	if hasTextFieldValue(h.tester, "unsaved-dirty-memory") {
		t.Fatalf("二次打开记忆页输入框不应残留脏草稿")
	}
	assertCleanDialogTestSignals(t, h.tester)
}

func TestP7SettingsMainDialogNavIconExitModalAndShortcuts(t *testing.T) {
	updates := make(chan func(), 64)
	pref := state.DefaultPreferences()
	pref.ReduceMotion = "off"
	app := newSettingsApp(t, t.TempDir(), pref, func(fn func()) { updates <- fn })
	app.Settings.SettingsOpen = true
	app.Settings.SettingsSection = state.SecGeneral

	cmdKCount := 0
	newSessionCount := 0
	bgClicks := 0
	app.dialogHost.ToggleCmdK = func() { cmdKCount++ }
	app.dialogHost.OpenSession = func(id string) {
		if id == "" {
			newSessionCount++
		}
	}

	tester := ui.NewTester(func() {
		c := ui.Current()
		app.winCtx = c
		palRes := theme.NewResolver(func() theme.Target {
			_ = app.Signals.Watch(kit.DomainTheme)
			_ = app.Signals.Watch(kit.DomainSettings)
			return theme.Target{
				Dark:     c.Theme().Dark,
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  app.ReduceMotion(),
			}
		})
		theme.Bind(palRes)
		c.Root().Style(s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Shell })))
		bgBtn := ui.ButtonBase().Key("p7-underlying-btn").Style(
			s.Position(s.Absolute), s.Left(4), s.Top(4), s.Width(100), s.Height(32),
		).Label("底层测试按钮")
		bgBtn.Children(func() { ui.Text("底层测试按钮").Style(s.FontSize(12)) })
		bgBtn.OnClick(func() { bgClicks++ })
		setdialog.BuildSettingsOverlay(&app.App, &app.dialogHost)
	}, 1180, 820)
	tester.SetLocale("zh-Hans")
	tester.SetDark(false)
	tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	tester.Advance(240 * time.Millisecond)

	// 1. 弹窗开启期间，底层按钮被 .Modal() 置为 inert（不可点，且不暴露在可交互无障碍树中）。
	for _, info := range tester.AccessAll() {
		if info.Name == "底层测试按钮" {
			t.Fatalf("设置弹窗开启期间 .Modal() 应屏蔽底层按钮无障碍节点，实际仍存在：%#v", info)
		}
	}

	// 2. 切换章节后左侧导航图标色应实时变化（不再被挂载期 Untrack 冻死）。
	navIconRect := func(name string) image.Rectangle {
		t.Helper()
		for _, info := range tester.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name && info.Bounds.X < 360 {
				x0 := int(info.Bounds.X) + 6
				y0 := int(info.Bounds.Y) + 4
				return image.Rect(x0, y0, x0+22, y0+24)
			}
		}
		t.Fatalf("找不到左侧导航按钮 %q", name)
		return image.Rectangle{}
	}
	genRect := navIconRect("常规")
	appRect := navIconRect("外观")
	genBefore := regionPix(tester.Image(), genRect)
	appBefore := regionPix(tester.Image(), appRect)

	app.Settings.SettingsSection = state.SecAppearance
	app.Signals.Notify(kit.DomainSettings)
	tester.Advance(160 * time.Millisecond)
	genAfter := regionPix(tester.Image(), genRect)
	appAfter := regionPix(tester.Image(), appRect)
	if bytes.Equal(genBefore, genAfter) || bytes.Equal(appBefore, appAfter) {
		t.Fatal("切换设置章节后左侧导航图标色应实时更新，不得冻结在初始态")
	}

	// 3. 打开状态下 Cmd+K 应关闭设置并触发 ToggleCmdK；Cmd+N 应关闭设置并触发新建会话。
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if app.Settings.SettingsOpen || cmdKCount != 1 {
		t.Fatalf("设置弹窗内按 Cmd+K 应关闭设置并呼出命令面板：open=%v cmdKCount=%d", app.Settings.SettingsOpen, cmdKCount)
	}

	tester.Advance(200 * time.Millisecond)
	app.Settings.SettingsOpen = true
	app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	tester.Advance(200 * time.Millisecond)

	tester.Key(ui.Cmd, ui.KeyN)
	tester.Frame()
	if app.Settings.SettingsOpen || newSessionCount != 1 {
		t.Fatalf("设置弹窗内按 Cmd+N 应关闭设置并新建会话：open=%v newSessionCount=%d", app.Settings.SettingsOpen, newSessionCount)
	}

	// 4. 开启态点击暗幕不会穿透到底层按钮；进入退场淡出期（仅推进 32ms，远小于 120ms 动画）后立即卸掉 .Modal()，底层窗口按钮立刻可点。
	tester.Advance(200 * time.Millisecond)
	app.Settings.SettingsOpen = true
	app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	tester.Advance(200 * time.Millisecond)

	tester.ClickAt(ui.Point{X: 30, Y: 16})
	tester.Frame()
	if bgClicks != 0 || app.Settings.SettingsOpen {
		t.Fatalf("打开态点暗幕应拦截底层点击并关闭设置：bgClicks=%d open=%v", bgClicks, app.Settings.SettingsOpen)
	}

	// 此时正处于 120ms 退场淡出期（仅推进 32ms），.Modal() 与暗幕拦截已立即卸除，底层按钮应立刻响应。
	tester.Advance(32 * time.Millisecond)
	tester.ClickAt(ui.Point{X: 30, Y: 16})
	tester.Frame()
	if bgClicks != 1 {
		t.Fatalf("关闭设置弹窗后的退场淡出期内应立即卸掉 .Modal()，预期底层点击生效 bgClicks=1，实际=%d", bgClicks)
	}

	assertCleanDialogTestSignals(t, tester)
}

func TestP7CommandsDiagnosticsReactsToWorkspaceSwitch(t *testing.T) {
	h := newSettingsHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	h.app.RT.Ext.ExtBundle = &toolsext.Bundle{
		Commands: &skills.CommandManager{
			AppDataDir: h.app.DataDir,
			ClaudeHome: t.TempDir(),
		},
	}
	dirA := filepath.Join(t.TempDir(), "alpha-repo")
	dirB := filepath.Join(t.TempDir(), "beta-repo")
	if err := os.MkdirAll(filepath.Join(dirA, ".plume", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirB, ".plume", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, ".plume", "commands", "only-alpha.md"), []byte("# alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, ".plume", "commands", "only-beta.md"), []byte("# beta"), 0o600); err != nil {
		t.Fatal(err)
	}
	projA, err := project.New(dirA, "AlphaProj")
	if err != nil {
		t.Fatal(err)
	}
	projB, err := project.New(dirB, "BetaProj")
	if err != nil {
		t.Fatal(err)
	}
	h.app.Projects = []project.Project{projA, projB}
	cmdSt := setdialog.CommandsState(&h.app.App, &h.app.dialogHost)
	cmdSt.ShownProject = projA.Path
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecCommands
	h.settle()

	if !hasTextContaining(h.tester, projA.Path) {
		t.Fatalf("初始命令诊断区应显示项目 A 路径 %q，texts=%q", projA.Path, h.tester.Texts())
	}

	// 切换顶部项目下拉到 BetaProj：下方 4 目录命令诊断区应立即切换到 projB.Path。
	cmdSt.ShownProject = projB.Path
	cmdSt.Notify()
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()

	if !hasTextContaining(h.tester, projB.Path) {
		t.Fatalf("切换命令页顶部项目后，下方命令诊断区应立即切换至 %q，texts=%q", projB.Path, h.tester.Texts())
	}
	assertCleanDialogTestSignals(t, h.tester)
}
