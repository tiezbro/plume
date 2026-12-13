// overlays_fine_grained_signal_test.go 验证 DomainOverlays 全部六大热路径浮层的细粒度 Signal 化：
// 1. ModelMenu / CmdK 移动高亮与输入过滤时，无关浮层重建次数 == 0 且自身外壳 == 1；
// 2. SidebarHoverCard 悬停切会话、开关 ContextPopover / EnvCard 时，无关浮层重建次数 == 0；
// 3. 全程保持 UntrackedReads == 0、OwnedWrites == 0、StaticEffects == 0。
package shell

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chattools "plume/internal/app/chat/tools"
	deskoverlays "plume/internal/app/desktop/overlays"
	setstorage "plume/internal/app/settings/storage"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type overlayRebuildProbes struct {
	ctx                 *ui.Context
	modelMenuBuilds     int
	confirmFullAccess   int
	confirmStorage      int
	confirmModelSwitch  int
	confirmRevert       int
	confirmRetry        int
	sidebarHoverBuilds  int
	envCardShellBuilds  int
	contextShellBuilds  int
	cmdKOuterRebuilds   int
	modelMenuCardMounts int
}

func assertReactiveCleanForOverlays(t *testing.T, tt *ui.Tester, phase string) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("%s 检出 Untracked(%d): %v", phase, len(got), got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("%s 检出 OwnedWrites(%d): %v", phase, len(got), got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("%s 检出 StaticEffects(%d): %v", phase, len(got), got)
	}
}

func seedFineGrainedOverlayModels() []state.ComposerModel {
	return []state.ComposerModel{
		{Id: "anthropic/claude-opus-4", Provider: "Anthropic", ModelID: "claude-opus-4", Name: "Claude Opus 4", Window: "200k"},
		{Id: "anthropic/claude-sonnet-4", Provider: "Anthropic", ModelID: "claude-sonnet-4", Name: "Claude Sonnet 4", Window: "200k"},
		{Id: "anthropic/claude-haiku-4", Provider: "Anthropic", ModelID: "claude-haiku-4", Name: "Claude Haiku 4", Window: "200k"},
		{Id: "openai/gpt-5", Provider: "OpenAI", ModelID: "gpt-5", Name: "GPT-5", Window: "128k"},
		{Id: "openai/gpt-5-mini", Provider: "OpenAI", ModelID: "gpt-5-mini", Name: "GPT-5 Mini", Window: "128k"},
		{Id: "openai/o3", Provider: "OpenAI", ModelID: "o3", Name: "o3", Window: "200k"},
		{Id: "google/gemini-2.5-pro", Provider: "Google", ModelID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Window: "1M"},
		{Id: "google/gemini-2.5-flash", Provider: "Google", ModelID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", Window: "1M"},
		{Id: "deepseek/deepseek-r1", Provider: "DeepSeek", ModelID: "deepseek-r1", Name: "DeepSeek R1", Window: "128k"},
		{Id: "deepseek/deepseek-chat", Provider: "DeepSeek", ModelID: "deepseek-chat", Name: "DeepSeek Chat", Window: "128k"},
	}
}

func newFineGrainedOverlayProbeTester(t *testing.T) (*app, *ui.Tester, *overlayRebuildProbes) {
	t.Helper()
	pref := state.DefaultPreferences()
	pref.ReduceMotion = "on"
	a := newApp(t.TempDir(), nil, pref, nil)
	t.Cleanup(func() { a.close() })

	a.Models = seedFineGrainedOverlayModels()
	a.ModelIdx = 0
	mainWin := a.MainWindow()
	mainWin.LastWinW = 1280
	a.Sessions = []session.Summary{
		{ID: "s-1", Title: "重构架构设计", MessageCount: 6, UpdatedAt: time.Now().UnixMilli()},
		{ID: "s-2", Title: "性能火焰图排查", MessageCount: 4, UpdatedAt: time.Now().UnixMilli()},
	}
	a.CurrentID = "s-1"
	a.Views["s-1"] = &state.SessionView{Id: "s-1"}
	a.Host.IsWindowFocused = func() bool { return true }

	probes := &overlayRebuildProbes{}
	// 覆写全局 overlayBuilders：保留真实构建行为并挂入独立外壳探针计数。
	origBuilders := a.overlayBuilders
	probedBuilders := origBuilders
	probedBuilders.BuildModelMenu = func(win *state.WindowScope, ps *state.PaneScope) {
		probes.modelMenuBuilds++
		chatmodelmenu.BuildModelMenuFor(&a.App, &a.chat.modelmenu, win, ps)
	}
	probedBuilders.BuildFullAccessConfirmDialog = func(win *state.WindowScope) {
		probes.confirmFullAccess++
		chattools.BuildFullAccessConfirmDialogFor(&a.App, &a.chat.tools, win)
	}
	probedBuilders.BuildStorageAndArchiveConfirmDialogs = func(win *state.WindowScope) {
		probes.confirmStorage++
		setstorage.BuildStorageAndArchiveConfirmDialogsFor(&a.App, &a.settings.storage, win)
	}
	probedBuilders.BuildModelSwitchConfirmDialog = func(win *state.WindowScope) {
		probes.confirmModelSwitch++
		chatmodelmenu.BuildModelSwitchConfirmDialogFor(&a.App, &a.chat.modelmenu, win)
	}
	probedBuilders.BuildSidebarHoverCard = func(top float32) {
		probes.sidebarHoverBuilds++
		sidebarsess.BuildSidebarHoverCard(&a.App, &a.sidebar.sessions, top)
	}

	a.desktop.overlays.Builders = &probedBuilders
	a.desktop.overlays.CurrentContextUsage = func() (state.ContextUsageInfo, bool) {
		return state.ContextUsageInfo{
			UsedTokens:  32000,
			WindowTotal: 200000,
			Ratio:       0.16,
			Measured:    true,
			Input:       20000,
			CacheRead:   12000,
			Segments:    []state.ContextSegment{{Key: "messages", Tokens: 32000}},
		}, true
	}
	a.desktop.overlays.ContextUsageForSession = func(string) (state.ContextUsageInfo, bool) {
		return a.desktop.overlays.CurrentContextUsage()
	}

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	tt := ui.NewTester(func() {
		probes.ctx = ui.Current()
		theme.With(pal, func() {
			mainWin := a.MainWindow()
			primaryPS := mainWin.EnsurePane(a.PrimaryPane())
			ovSig := mainWin.OverlaySignals()
			paneSig := primaryPS.PaneSignals()
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				// 锚点占位盒，供模型菜单与上下文弹层就地定位。
				ui.Box().Key("anchor-model-btn").Ref(&primaryPS.Pane.ModelBtnHandle).Style(s.Position(s.Absolute), s.Left(240), s.Top(620), s.Width(120), s.Height(28))
				ui.Box().Key("anchor-ctx-btn").Ref(&primaryPS.Pane.ContextBtnHandle).Style(s.Position(s.Absolute), s.Left(420), s.Top(620), s.Width(28), s.Height(28))

				// 真实全局浮层树（含细粒度信号桥接、ModelMenu、CmdK、ConfirmDialogs、ContextPopover、EnvCard、SidebarHoverCard）。
				deskoverlays.BuildGlobalOverlaysLive(&a.App, &a.desktop.overlays, nil)

				// 独立细粒度槽位探针：验证各窗口级与窗格级细粒度信号互不串扰唤醒。
				ui.Show(ovSig.CmdKOpen.Get, func() {
					probes.cmdKOuterRebuilds++
				})
				ui.Show(paneSig.ContextMenuOpen.Get, func() {
					probes.contextShellBuilds++
				})
				ui.Show(func() bool { return ovSig.RevertConfirm.Get() != nil }, func() {
					probes.confirmRevert++
				})
				ui.Show(func() bool { return ovSig.RetryConfirm.Get() != nil }, func() {
					probes.confirmRetry++
				})
				ui.Show(func() bool {
					_ = mainWin.EnvCard.Version()
					_ = ovSig.EnvCardOverlayOpen.Get()
					return mainWin.EnvCard.HasOpenOverlay()
				}, func() {
					probes.envCardShellBuilds++
				})
				ui.Show(paneSig.ModelMenuOpen.Get, func() {
					probes.modelMenuCardMounts++
				})
			})
		})
	}, 1280, 760)
	t.Cleanup(tt.Close)
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "初始化首帧")
	return a, tt, probes
}

func TestBatchedDomainNotificationsShowRetryDialog(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		extra []kit.UIDomain
	}{
		{"单域通知", nil},
		{"同帧浮层两次和设置一次", []kit.UIDomain{kit.DomainOverlays, kit.DomainSettings}},
		{"同帧浮层四次和面板一次", []kit.UIDomain{kit.DomainOverlays, kit.DomainOverlays, kit.DomainOverlays, kit.DomainPanel}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			app, tester, probes := newFineGrainedOverlayProbeTester(t)
			tester.SetLocale("zh-Hans")
			t.Cleanup(func() { tester.SetLocale("") })
			title := locales.In("zh-Hans").RetryConfirmTitle()
			if probes.confirmRetry != 0 || tester.HasText(title) {
				t.Fatal("首帧不应挂载重试确认框")
			}

			probes.ctx.Post(func() {
				app.chat.cards.RetryTurnFromTodo(app.ActivePane().ID, app.ActiveSessionID())
				for _, domain := range scenario.extra {
					app.Signals.Notify(domain)
				}
			})
			tester.Frame()
			mainWin := app.MainWindow()
			if probes.confirmRetry != 1 || !tester.HasText(title) {
				t.Fatalf("重试确认框应显示一次，实际挂载 %d 次，信号为 %v", probes.confirmRetry, mainWin.OverlaySignals().RetryConfirm.Peek())
			}
			app.Signals.Notify(kit.DomainSidebar)
			tester.Frame()
			if probes.confirmRetry != 1 || !tester.HasText(title) {
				t.Fatal("刷新侧栏不应重建或关闭确认框")
			}
			tester.Key(0, ui.KeyEscape)
			tester.Advance(time.Second)
			if mainWin.Confirms.Retry != nil || mainWin.OverlaySignals().RetryConfirm.Peek() != nil || tester.HasText(title) {
				t.Fatal("Escape 后重试确认框应关闭")
			}
			assertReactiveCleanForOverlays(t, tester, "重试确认框关闭")
		})
	}
}

func TestBatchedDomainNotificationsOpenModelSettings(t *testing.T) {
	app, tester, probes := newFineGrainedOverlayProbeTester(t)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	settings := app.SettingsSignals()
	if settings.Open.Peek() {
		t.Fatal("首帧设置应关闭")
	}
	probes.ctx.Post(func() {
		app.Settings.SettingsSection = state.SecModels
		app.Signals.Notify(kit.DomainSettings)
		app.Settings.SettingsOpen = true
		app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	})
	tester.Frame()
	tester.Advance(time.Second)
	if !settings.Open.Peek() || settings.Section.Peek() != state.SecModels || !tester.Focused("模型设置") {
		t.Fatalf("设置应打开并聚焦模型页，实际 open=%v section=%q", settings.Open.Peek(), settings.Section.Peek())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Advance(time.Second)
	if app.Settings.SettingsOpen || settings.Open.Peek() {
		t.Fatal("Escape 后设置应关闭")
	}
	assertReactiveCleanForOverlays(t, tester, "模型设置关闭")
}

func TestOverlaysFineGrainedModelMenuAndCmdKZeroCrossRebuild(t *testing.T) {
	a, tt, probes := newFineGrainedOverlayProbeTester(t)
	mainWin := a.MainWindow()
	primaryPS := mainWin.EnsurePane(a.PrimaryPane())
	ovSig := mainWin.OverlaySignals()
	paneSig := primaryPS.PaneSignals()

	// === 场景 1：ModelMenu 移动高亮、输入过滤与切换厂商轨 ===
	primaryPS.ModelMenu.Open = true
	primaryPS.ModelMenu.Pick = state.RailPickAll
	primaryPS.ModelMenu.Query = ""
	primaryPS.ModelMenu.Active = 0
	primaryPS.SyncModelMenuSignals()
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "打开 ModelMenu")

	if probes.modelMenuBuilds != 1 || probes.modelMenuCardMounts != 1 {
		t.Fatalf("打开 ModelMenu 后外壳应恰构建 1 次：builds=%d mounts=%d", probes.modelMenuBuilds, probes.modelMenuCardMounts)
	}
	baseConfirm := probes.confirmFullAccess + probes.confirmStorage + probes.confirmModelSwitch + probes.confirmRevert + probes.confirmRetry
	baseEnv := probes.envCardShellBuilds
	baseHover := probes.sidebarHoverBuilds
	baseCtx := probes.contextShellBuilds
	baseCmdK := probes.cmdKOuterRebuilds

	// 连续键盘移动高亮（0 -> 1 -> 2 -> 3 -> 1），同时输入过滤词再清空。
	for _, idx := range []int{1, 2, 3, 1} {
		primaryPS.ModelMenu.Active = idx
		primaryPS.ModelMenu.Keyed = true
		paneSig.ModelMenuActive.Set(idx)
		paneSig.ModelMenuKeyed.Set(true)
		tt.Frame()
	}
	for _, q := range []string{"claude", "gpt", "deepseek", ""} {
		primaryPS.ModelMenu.Query = q
		primaryPS.ModelMenu.Active = 0
		paneSig.ModelMenuQuery.Set(q)
		paneSig.ModelMenuActive.Set(0)
		tt.Frame()
	}
	assertReactiveCleanForOverlays(t, tt, "ModelMenu 移动高亮与输入过滤")

	if probes.modelMenuBuilds != 1 || probes.modelMenuCardMounts != 1 {
		t.Fatalf("ModelMenu 移动高亮与输入过滤期间自身外壳不得重建：builds=%d mounts=%d", probes.modelMenuBuilds, probes.modelMenuCardMounts)
	}
	if curConfirm := probes.confirmFullAccess + probes.confirmStorage + probes.confirmModelSwitch + probes.confirmRevert + probes.confirmRetry; curConfirm != baseConfirm {
		t.Fatalf("ModelMenu 交互不得重建 ConfirmDialogs：before=%d after=%d", baseConfirm, curConfirm)
	}
	if probes.envCardShellBuilds != baseEnv || probes.sidebarHoverBuilds != baseHover || probes.contextShellBuilds != baseCtx || probes.cmdKOuterRebuilds != baseCmdK {
		t.Fatalf("ModelMenu 交互触发了无关浮层重建：env=%d/%d hover=%d/%d ctx=%d/%d cmdk=%d/%d",
			probes.envCardShellBuilds, baseEnv, probes.sidebarHoverBuilds, baseHover, probes.contextShellBuilds, baseCtx, probes.cmdKOuterRebuilds, baseCmdK)
	}

	// 关闭 ModelMenu，进入场景 2：CmdK 移动高亮与输入过滤。
	primaryPS.ModelMenu.Open = false
	primaryPS.SyncModelMenuSignals()
	tt.Frame()

	modelBuildsBeforeCmdK := probes.modelMenuBuilds
	deskoverlays.ToggleCmdK(&a.App)
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "打开 CmdK")

	if probes.cmdKOuterRebuilds != baseCmdK+1 {
		t.Fatalf("打开 CmdK 外壳应恰构建 1 次：got=%d want=%d", probes.cmdKOuterRebuilds, baseCmdK+1)
	}
	if !tt.HasText("Esc") {
		t.Fatalf("打开 CmdK 后应渲染 cmdk-card 内容，texts=%q", tt.Texts())
	}

	for _, idx := range []int{1, 2, 3, 0} {
		mainWin.CmdK.Active = idx
		ovSig.CmdKActive.Set(idx)
		tt.Frame()
	}
	for _, q := range []string{"终端", "设置", ""} {
		mainWin.CmdK.Query = q
		mainWin.CmdK.Active = 0
		ovSig.CmdKQuery.Set(q)
		ovSig.CmdKActive.Set(0)
		tt.Frame()
	}
	assertReactiveCleanForOverlays(t, tt, "CmdK 移动高亮与输入过滤")

	if probes.cmdKOuterRebuilds != baseCmdK+1 {
		t.Fatalf("CmdK 移动高亮与输入过滤期间自身外壳不得重建：got=%d want=%d", probes.cmdKOuterRebuilds, baseCmdK+1)
	}
	if probes.modelMenuBuilds != modelBuildsBeforeCmdK {
		t.Fatalf("CmdK 交互不得重建 ModelMenu：before=%d after=%d", modelBuildsBeforeCmdK, probes.modelMenuBuilds)
	}
	if curConfirm := probes.confirmFullAccess + probes.confirmStorage + probes.confirmModelSwitch + probes.confirmRevert + probes.confirmRetry; curConfirm != baseConfirm {
		t.Fatalf("CmdK 交互不得重建 ConfirmDialogs：before=%d after=%d", baseConfirm, curConfirm)
	}
	if probes.envCardShellBuilds != baseEnv || probes.sidebarHoverBuilds != baseHover || probes.contextShellBuilds != baseCtx {
		t.Fatalf("CmdK 交互触发了无关浮层重建：env=%d/%d hover=%d/%d ctx=%d/%d",
			probes.envCardShellBuilds, baseEnv, probes.sidebarHoverBuilds, baseHover, probes.contextShellBuilds, baseCtx)
	}
}

func TestOverlaysFineGrainedHoverCardContextAndEnvCardZeroCrossRebuild(t *testing.T) {
	a, tt, probes := newFineGrainedOverlayProbeTester(t)
	mainWin := a.MainWindow()
	primaryPS := mainWin.EnsurePane(a.PrimaryPane())

	// === 场景 1：SidebarHoverCard 悬停在会话 s-1 与 s-2 之间切换 + 异步统计刷新 ===
	baseModel := probes.modelMenuBuilds
	baseCmdK := probes.cmdKOuterRebuilds
	baseConfirm := probes.confirmFullAccess + probes.confirmStorage + probes.confirmModelSwitch + probes.confirmRevert + probes.confirmRetry
	baseCtx := probes.contextShellBuilds
	baseEnv := probes.envCardShellBuilds
	baseHoverOuter := probes.sidebarHoverBuilds

	hc := &a.SessionList.HoverCard
	hc.ShownKind = state.HoverCardSession
	hc.ShownID = "s-1"
	hc.ShownRect = ui.Rect{X: 16, Y: 120, W: 210, H: 30}
	mainWin.SyncHoverCardSignals()
	tt.Frame()
	if !tt.HasText("重构架构设计") {
		t.Fatalf("悬停 s-1 后应展示其标题，texts=%q", tt.Texts())
	}

	// 同类型切换会话 s-1 -> s-2 -> s-1 并刷新统计缓存。
	hc.ShownID = "s-2"
	hc.ShownRect = ui.Rect{X: 16, Y: 160, W: 210, H: 30}
	mainWin.SyncHoverCardSignals()
	tt.Frame()
	if !tt.HasText("性能火焰图排查") {
		t.Fatalf("悬停切换至 s-2 后应原地更新标题，texts=%q", tt.Texts())
	}
	hc.StatsCache = map[string]state.CachedSessionStats{
		"s-2": {Loaded: true, Stats: session.Stats{Turns: 3, Steps: 7}},
	}
	mainWin.NotifyHoverCardStats()
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "SidebarHoverCard 悬停切换与统计刷新")

	if probes.sidebarHoverBuilds != baseHoverOuter {
		t.Fatalf("SidebarHoverCard 悬停切换期间外层容器不应重建：before=%d after=%d", baseHoverOuter, probes.sidebarHoverBuilds)
	}
	if probes.modelMenuBuilds != baseModel || probes.cmdKOuterRebuilds != baseCmdK ||
		probes.contextShellBuilds != baseCtx || probes.envCardShellBuilds != baseEnv ||
		(probes.confirmFullAccess+probes.confirmStorage+probes.confirmModelSwitch+probes.confirmRevert+probes.confirmRetry) != baseConfirm {
		t.Fatalf("SidebarHoverCard 切换触发了无关浮层重建：model=%d cmdk=%d ctx=%d env=%d",
			probes.modelMenuBuilds-baseModel, probes.cmdKOuterRebuilds-baseCmdK,
			probes.contextShellBuilds-baseCtx, probes.envCardShellBuilds-baseEnv)
	}
	a.DismissSidebarHoverCard()
	tt.Frame()

	// === 场景 2：开关 ContextPopover ===
	primaryPS.ContextOpen = true
	primaryPS.SyncContextPopoverSignals()
	tt.Frame()
	if probes.contextShellBuilds != baseCtx+1 {
		t.Fatalf("打开 ContextPopover 应仅挂载自身 1 次：got=%d want=%d", probes.contextShellBuilds, baseCtx+1)
	}
	primaryPS.ContextOpen = false
	primaryPS.SyncContextPopoverSignals()
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "开关 ContextPopover")

	if probes.modelMenuBuilds != baseModel || probes.cmdKOuterRebuilds != baseCmdK ||
		probes.envCardShellBuilds != baseEnv || probes.sidebarHoverBuilds != baseHoverOuter ||
		(probes.confirmFullAccess+probes.confirmStorage+probes.confirmModelSwitch+probes.confirmRevert+probes.confirmRetry) != baseConfirm {
		t.Fatalf("开关 ContextPopover 触发了无关浮层重建：model=%d cmdk=%d env=%d hover=%d",
			probes.modelMenuBuilds-baseModel, probes.cmdKOuterRebuilds-baseCmdK,
			probes.envCardShellBuilds-baseEnv, probes.sidebarHoverBuilds-baseHoverOuter)
	}

	// === 场景 3：开关 EnvCard（偏好展开开关 + 子菜单浮层开关） ===
	ctxAfter := probes.contextShellBuilds
	p := a.Prefs.EnvironmentCardPrefs()
	p.Open = !p.Open
	a.Prefs.EnvironmentCard = &p
	mainWin.EnvCard.SectionsMenu = true
	mainWin.EnvCard.Touch()
	mainWin.NotifyEnvCardChanged()
	tt.Frame()
	if probes.envCardShellBuilds != baseEnv+1 {
		t.Fatalf("打开 EnvCard 浮层应仅挂载自身 1 次：got=%d want=%d", probes.envCardShellBuilds, baseEnv+1)
	}
	mainWin.EnvCard.SectionsMenu = false
	mainWin.EnvCard.Touch()
	mainWin.NotifyEnvCardChanged()
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "开关 EnvCard")

	if probes.modelMenuBuilds != baseModel || probes.cmdKOuterRebuilds != baseCmdK ||
		probes.contextShellBuilds != ctxAfter || probes.sidebarHoverBuilds != baseHoverOuter ||
		(probes.confirmFullAccess+probes.confirmStorage+probes.confirmModelSwitch+probes.confirmRevert+probes.confirmRetry) != baseConfirm {
		t.Fatalf("开关 EnvCard 触发了无关浮层重建：model=%d cmdk=%d ctx=%d hover=%d",
			probes.modelMenuBuilds-baseModel, probes.cmdKOuterRebuilds-baseCmdK,
			probes.contextShellBuilds-ctxAfter, probes.sidebarHoverBuilds-baseHoverOuter)
	}

	// === 场景 4：旧式直接写字段 + Notify(DomainOverlays) 桥接差量同步零串扰 ===
	envAfter := probes.envCardShellBuilds
	mainWin.Confirms.FullAccess = true
	a.Signals.Notify(kit.DomainOverlays)
	tt.Frame()
	assertReactiveCleanForOverlays(t, tt, "DomainOverlays 桥接差量打开 FullAccessConfirm")

	if probes.confirmFullAccess != 1 {
		t.Fatalf("桥接差量同步应精确挂载 FullAccessConfirm 1 次：got=%d", probes.confirmFullAccess)
	}
	if probes.modelMenuBuilds != baseModel || probes.cmdKOuterRebuilds != baseCmdK ||
		probes.contextShellBuilds != ctxAfter || probes.envCardShellBuilds != envAfter ||
		probes.sidebarHoverBuilds != baseHoverOuter || probes.confirmStorage != 0 || probes.confirmModelSwitch != 0 {
		t.Fatalf("DomainOverlays 桥接打开单个确认框时不得串扰重建其他浮层：model=%d cmdk=%d ctx=%d env=%d hover=%d storage=%d mswitch=%d",
			probes.modelMenuBuilds-baseModel, probes.cmdKOuterRebuilds-baseCmdK,
			probes.contextShellBuilds-ctxAfter, probes.envCardShellBuilds-envAfter,
			probes.sidebarHoverBuilds-baseHoverOuter, probes.confirmStorage, probes.confirmModelSwitch)
	}
	_ = fmt.Sprintf("verified envview=%T", envview.Prefs{})
}
