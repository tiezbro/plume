// regression_p8_test.go 回归测试 Phase P8 Cmd+K 退场期立即卸除 .Modal() 与 AutoFocus、以及上下文使用率弹层悬停不重建分段条/箭头。
package overlays

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestP8CmdKLeavingUnblocksUnderlyingAndAutoFocus(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "off"
	win := a.MainWindow()
	win.CmdK.Open = true
	win.CmdK.Active = 0

	h := &Host{
		SessionActionsHost: SessionActionsHost{
			ProjectNameForSession: func(session.Summary) string { return "" },
		},
	}
	palSig := ui.NewSignal(kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5))

	bgClicks := 0
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
			bgBtn := ui.ButtonBase().Key("bg-under-cmdk").Style(
				s.Position(s.Absolute), s.Left(8), s.Top(8), s.Width(100), s.Height(32),
			).Label("底层测试钮")
			bgBtn.OnClick(func() { bgClicks++ })
			newView(a, h).buildCmdKOverlay(win)
		})
	}, 900, 640)
	tester.SetLocale("zh-Hans")
	tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	tester.Advance(240 * time.Millisecond)
	tester.Frame()

	// 1. 打开态 AutoFocus 应已聚焦搜索框，方向键与键盘输入立即可用，且底层按钮被 .Modal() 屏蔽。
	for _, info := range tester.AccessAll() {
		if info.Name == "底层测试钮" {
			t.Fatalf("Cmd+K 开启期间 .Modal() 应屏蔽底层按钮无障碍节点：%#v", info)
		}
	}
	if !win.CmdK.InputHandle.Valid() || !ui.Untrack(win.CmdK.InputHandle.Focused) {
		t.Fatalf("Cmd+K 打开后搜索框应自动获焦：valid=%v", win.CmdK.InputHandle.Valid())
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if win.CmdK.Active != 1 {
		t.Fatalf("Cmd+K 按 ↓ 应移动选中项至 1，got=%d", win.CmdK.Active)
	}

	// 2. 按 Esc 触发关闭进入 120ms 退场淡出期：仅推进 32ms，.Modal() 须已立即卸除，底层按钮立刻可点。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if win.CmdK.Open {
		t.Fatal("按 Esc 应立即关闭 CmdKOpen")
	}
	tester.Advance(32 * time.Millisecond)
	tester.Frame()
	tester.ClickAt(ui.Point{X: 40, Y: 20})
	tester.Frame()
	if bgClicks != 1 {
		t.Fatalf("Cmd+K 退场淡出期内应立即卸除 .Modal()，预期底层点击生效 bgClicks=1，实际=%d", bgClicks)
	}

	tester.Advance(200 * time.Millisecond)
	tester.Frame()
	assertReactiveClean(t, tester)
}

func TestP8ContextPopoverHoverDoesNotRebuildBarsOrChevron(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Prefs.ReduceMotion = "on"
	win := a.MainWindow()
	ps := win.EnsurePane(a.ActivePane())
	ps.ContextOpen = true

	usage := state.ContextUsageInfo{
		UsedTokens:  42000,
		WindowTotal: 100000,
		Ratio:       0.42,
		Measured:    true,
		CacheRead:   12000,
		Input:       8000,
		Segments: []state.ContextSegment{
			{Key: "systemPrompt", Tokens: 10000},
			{Key: "memoryFiles", Tokens: 12000},
			{Key: "messages", Tokens: 20000},
		},
		MemoryFiles: []session.MemoryFileToken{
			{Path: "/tmp/CLAUDE.md", Tokens: 12000},
		},
	}
	h := &Host{
		SessionActionsHost: SessionActionsHost{
			CurrentContextUsage: func() (state.ContextUsageInfo, bool) { return usage, true },
		},
	}
	palSig := ui.NewSignal(kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5))

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.ButtonBase().Key("ctx-anchor").Ref(&ps.Pane.ContextBtnHandle).Style(
				s.Position(s.Absolute), s.Left(300), s.Top(520), s.Width(80), s.Height(28),
			).Label("ctx")
			newView(a, h).buildContextPopoverFor(win, ps)
		})
	}, 900, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 验证打开后能正常渲染图例与展开记忆文件列表，切换语言/主题后实时更新且零违规。
	mZH := locales.In("zh-Hans")
	memRect, ok := tester.Find(mZH.ContextSegMemoryFiles())
	if !ok {
		t.Fatalf("应渲染记忆文件图例行，texts=%q", tester.Texts())
	}
	tester.MoveTo(memRect.Center())
	tester.Frame()
	tester.ClickAt(memRect.Center())
	tester.Frame()
	if !tester.HasText("CLAUDE.md") {
		t.Fatalf("点击记忆文件行后应展开文件明细，texts=%q", tester.Texts())
	}

	palSig.Set(kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5))
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText(locales.In("en").ContextWindowTitle()) {
		t.Fatalf("切换英文后上下文弹层标题应实时更新，texts=%q", tester.Texts())
	}
	assertReactiveClean(t, tester)
}
