// rail_meters_test.go 验证左侧活动栏环形配额指示器（rail_meter）的空隐藏、双环渲染配色、悬停详情浮层、刷新回调、点击跳转设置与 4 项上限。
package rail

import (
	"image/color"
	"plume/internal/ui/tokens/theme"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/sidebar/rail/meters"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
)

func TestRailMetersHiddenWhenEmpty(t *testing.T) {
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	countButtons := func(readMeters func() []stateplugins.RailMeterItem) int {
		a := &state.App{}
		h := &Host{
			PluginSlotsHost:         PluginSlotsHost{RailMeters: readMeters},
			ToggleCmdK:              func() {},
			UnreadNotificationCount: func() int { return 0 },
			HasUpdateIndicator:      func() bool { return false },
			OpenSkinStudio:          func() {},
		}
		tester := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			BuildRail(a, h, 0)
			BuildRailMeterPopover(a, h)
		}, 360, 560)
		tester.SetLocale("zh-Hans")
		t.Cleanup(func() { tester.SetLocale("") })
		tester.Frame()
		assertCleanRailSignals(t, tester)

		n := 0
		for _, info := range tester.AccessAll() {
			if info.Role == ui.RoleButton {
				n++
			}
		}
		return n
	}

	if got, want := countButtons(func() []stateplugins.RailMeterItem { return nil }), countButtons(nil); got != want {
		t.Fatalf("无可见 rail_meter 时左侧栏按钮数应保持零变化：got=%d want=%d", got, want)
	}
}

func TestRailMetersDualRingHoverRefreshAndClickSettings(t *testing.T) {
	refreshed := 0
	openedSettingsID := ""

	items := []stateplugins.RailMeterItem{
		{
			ID:       "ext:com.plumeai.codex:codex-quota",
			PluginID: "com.plumeai.codex",
			SlotID:   "codex-quota",
			Title:    "Codex CLI",
			Subtitle: "Pro",
			IconName: "openai",
			Rings: []stateplugins.RailMeterRing{
				{Label: "每周配额", RemainingPercent: 78, ResetText: "3 天后重置"},
				{Label: "5 小时配额", RemainingPercent: 8, ResetText: "45 分钟后重置"},
			},
			Details: []stateplugins.RailMeterKV{
				{Key: "积分余额", Value: "$18.40", Mono: true},
			},
			Order: 10,
			OnRefresh: func() {
				refreshed++
			},
		},
	}

	a := &state.App{}
	h := &Host{
		PluginSlotsHost:         PluginSlotsHost{RailMeters: func() []stateplugins.RailMeterItem { return items }},
		ToggleCmdK:              func() {},
		UnreadNotificationCount: func() int { return 0 },
		HasUpdateIndicator:      func() bool { return false },
		OpenSkinStudio:          func() {},
		OpenPluginSettings: func(pluginID string) {
			openedSettingsID = pluginID
		},
	}

	p := kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildRail(a, h, 0)
			ui.Box().Key("stage").Style(s.Grow(1), s.Height(s.Fill), s.Background(p.Shell))
		})
		BuildRailMeterPopover(a, h)
	}, 480, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	tester.Frame()

	// 1. 应渲染在搜索按钮上方，且双环同时呈现外环健康绿（p.Ok）与内环危急红（p.Danger）。
	meterRect, ok := tester.Find("Codex CLI")
	if !ok {
		t.Fatal("未找到左侧活动栏 Codex CLI 环形配额按钮")
	}
	searchRect, ok := tester.Find("搜索")
	if !ok {
		t.Fatal("未找到左侧活动栏搜索按钮")
	}
	if !(meterRect.Y < searchRect.Y) {
		t.Fatalf("配额环应位于搜索按钮上方：meter.Y=%v search.Y=%v", meterRect.Y, searchRect.Y)
	}
	if !rectHasColor(t, tester, meterRect, p.Ok, 36) {
		t.Fatalf("外环 78%% 余量应渲染绿色 p.Ok=%+v", p.Ok)
	}
	if !rectHasColor(t, tester, meterRect, p.Danger, 36) {
		t.Fatalf("内环 8%% 余量应渲染红色 p.Danger=%+v", p.Danger)
	}

	// 2. 悬停满 120ms 后弹出右侧详情卡，包含标题、余量与刷新按钮；点击刷新触发回调。
	bx, by := meterRect.X+meterRect.W/2, meterRect.Y+meterRect.H/2
	tester.MoveTo(ui.Point{X: bx, Y: by})
	tester.Frame()
	if a.SessionList.RailMeter.ShownID != "" {
		t.Fatal("悬停 0ms 时不应立即弹出详情卡")
	}
	tester.Advance(140 * time.Millisecond)
	tester.Frame()
	if a.SessionList.RailMeter.ShownID == "" {
		t.Fatal("悬停超过 120ms 后应弹出详情卡")
	}
	if _, ok := tester.Find("刷新"); !ok {
		t.Fatal("回退详情卡应渲染通用「刷新」按钮")
	}
	if err := tester.Click("刷新"); err != nil {
		t.Fatalf("点击详情卡「刷新」失败: %v", err)
	}
	tester.Frame()
	if refreshed != 1 {
		t.Fatalf("点击「刷新」应触发 OnRefresh，got=%d", refreshed)
	}

	// 3. 点击左侧环形按钮应关闭悬停卡并回调 OpenPluginSettings("com.plumeai.codex")。
	if err := tester.Click("Codex CLI"); err != nil {
		t.Fatalf("点击左侧栏 Codex CLI 配额按钮失败: %v", err)
	}
	tester.Frame()
	if openedSettingsID != "com.plumeai.codex" {
		t.Fatalf("点击配额环应打开对应插件设置页，got=%q", openedSettingsID)
	}
	if a.SessionList.RailMeter.ShownID != "" {
		t.Fatalf("点击打开设置后应关闭悬停详情卡，got=%q", a.SessionList.RailMeter.ShownID)
	}
	assertCleanRailSignals(t, tester)
}

func TestRailMetersCapAtFour(t *testing.T) {
	var items []stateplugins.RailMeterItem
	titles := []string{"Meter 1", "Meter 2", "Meter 3", "Meter 4", "Meter 5"}
	for i, title := range titles {
		items = append(items, stateplugins.RailMeterItem{
			ID:       title,
			PluginID: "com.acme." + title,
			Title:    title,
			Rings:    []stateplugins.RailMeterRing{{Label: "Quota", RemainingPercent: 60}},
			Order:    i,
		})
	}

	a := &state.App{}
	h := &Host{
		PluginSlotsHost:         PluginSlotsHost{RailMeters: func() []stateplugins.RailMeterItem { return items }},
		ToggleCmdK:              func() {},
		UnreadNotificationCount: func() int { return 0 },
		HasUpdateIndicator:      func() bool { return false },
		OpenSkinStudio:          func() {},
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildRail(a, h, 0)
	}, 120, 640)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	for _, want := range titles[:4] {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("前 4 项配额环应可见，缺失 %q", want)
		}
	}
	if _, ok := tester.Find("Meter 5"); ok {
		t.Fatal("第 5 项配额环应被 4 项上限截断")
	}
	assertCleanRailSignals(t, tester)
}

func TestTopRightMetersPlacementOverflowAndPopoverDownward(t *testing.T) {
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	// 场景 1：1000px 宽窗下 2 个插件应渲染在顶部右上角，且左侧栏底栏「设置」行保持纯净（不出现用量环）。
	items2 := []stateplugins.RailMeterItem{
		{
			ID: "ext:codex:q", PluginID: "com.plumeai.codex", Title: "Codex CLI", IconName: "openai", Order: 10,
			Rings: []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 80}, {Label: "5 小时配额", RemainingPercent: 60}},
		},
		{
			ID: "ext:agy:q", PluginID: "com.plumeai.acp", Title: "Antigravity", IconName: "gemini", Order: 20,
			Rings: []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 90}},
		},
	}
	a2 := &state.App{SidebarOpen: true}
	h2 := &Host{
		Sessions:                &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost:         PluginSlotsHost{RailMeters: func() []stateplugins.RailMeterItem { return items2 }},
		UnreadNotificationCount: func() int { return 0 },
		HasUpdateIndicator:      func() bool { return false },
		OpenSkinStudio:          func() {},
	}
	if w := TopRightMetersReservedWidth(a2, h2, 1000, true); w <= 0 {
		t.Fatalf("有可见用量环时 TopRightMetersReservedWidth 应大于 0，got=%v", w)
	}
	t2 := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildSidebar(a2, h2, 256, 1, 40)
			ui.Box().Key("stage").Style(s.Grow(1), s.Height(s.Fill), s.Background(p.Shell))
		})
		BuildTopRightMeters(a2, h2, 40, 46, 1000, true)
		BuildRailMeterPopover(a2, h2)
	}, 1000, 560)
	t2.SetLocale("zh-Hans")
	t.Cleanup(func() { t2.SetLocale("") })
	t2.Frame()

	codexRect, ok := t2.Find("Codex CLI")
	if !ok {
		t.Fatal("未找到顶栏右上角 Codex CLI 用量环")
	}
	agyRect, ok := t2.Find("Antigravity")
	if !ok {
		t.Fatal("未找到顶栏右上角 Antigravity 用量环")
	}
	setRect, ok := t2.Find("设置")
	if !ok {
		t.Fatal("未找到侧栏左下角「设置」按钮")
	}
	if !(codexRect.Y < 40 && agyRect.Y < 40 && codexRect.X > 800 && agyRect.X > codexRect.X) {
		t.Fatalf("用量环应位于窗口顶部右上角横向排布：codex=%+v agy=%+v", codexRect, agyRect)
	}
	if !(setRect.Y > 450 && setRect.W > 130) {
		t.Fatalf("左侧栏底栏「设置」按钮应恢复完整宽度：set=%+v", setRect)
	}
	assertCleanRailSignals(t, t2)

	// 场景 2：4 个插件在 640px 会话窗宽下自动省略为 1 环 + `···`（更多状态 (3)），悬停 120ms 向下弹出聚合浮层。
	var refreshed3 int
	var openedPlugin string
	items4 := []stateplugins.RailMeterItem{
		{ID: "m1", PluginID: "p1", Title: "Meter 1", IconName: "openai", Order: 10, Rings: []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 85}}},
		{ID: "m2", PluginID: "p2", Title: "Meter 2", IconName: "gemini", Order: 20, Rings: []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 70}}},
		{
			ID: "m3", PluginID: "p3", Title: "Meter 3", Subtitle: "Pro", IconName: "claude", Order: 30,
			Rings:     []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 12}, {Label: "5 小时配额", RemainingPercent: 50}},
			OnRefresh: func() { refreshed3++ },
		},
		{ID: "m4", PluginID: "p4", Title: "Meter 4", IconName: "openai", Order: 40, Rings: []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 95}}},
	}
	a4 := &state.App{SidebarOpen: true}
	h4 := &Host{
		Sessions:                &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost:         PluginSlotsHost{RailMeters: func() []stateplugins.RailMeterItem { return items4 }},
		UnreadNotificationCount: func() int { return 0 },
		HasUpdateIndicator:      func() bool { return false },
		OpenSkinStudio:          func() {},
		OpenPluginSettings:      func(id string) { openedPlugin = id },
	}
	t4 := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell))
		BuildTopRightMeters(a4, h4, 40, 46, 640, true)
		BuildRailMeterPopover(a4, h4)
	}, 640, 560)
	t4.SetLocale("zh-Hans")
	t.Cleanup(func() { t4.SetLocale("") })
	t4.SetPreferences(ui.Preferences{ReduceMotion: true})
	t4.Frame()

	moreRect, ok := t4.Find("更多状态 (3)")
	if !ok {
		t.Fatalf("640px 会话窗宽下 4 项应折叠为 1 环 + 更多状态 (3)，visibleCount=%d", a4.SessionList.RailMeter.VisibleCount)
	}
	if _, stillInline := t4.Find("Meter 3"); stillInline {
		t.Fatal("被折叠的 Meter 3 未展开前不应出现在顶栏")
	}

	// 悬停 `···` 超过 120ms 向下弹出「更多状态」浮层。
	t4.MoveTo(ui.Point{X: moreRect.X + moreRect.W/2, Y: moreRect.Y + moreRect.H/2})
	t4.Frame()
	t4.Advance(140 * time.Millisecond)
	t4.Frame()
	if a4.SessionList.RailMeter.ShownID != meters.OverflowID {
		t.Fatalf("悬停省略按钮 120ms 后应展开溢出浮层，got=%q", a4.SessionList.RailMeter.ShownID)
	}
	m3Rect, ok := t4.Find("Meter 3")
	if !ok {
		t.Fatal("溢出浮层中应展示被折叠的 Meter 3 行")
	}
	if !(m3Rect.Y >= moreRect.Y+moreRect.H-2) {
		t.Fatalf("顶栏溢出浮层应向下弹出在省略按钮下方：m3=%+v more=%+v", m3Rect, moreRect)
	}
	if err := t4.Click("刷新 Meter 3"); err != nil {
		t.Fatalf("点击溢出浮层内单行刷新按钮失败: %v", err)
	}
	t4.Frame()
	if refreshed3 != 1 || openedPlugin != "" {
		t.Fatalf("点击单行刷新应只触发 OnRefresh 不打开设置：refreshed3=%d opened=%q", refreshed3, openedPlugin)
	}
	if err := t4.Click("Meter 3"); err != nil {
		t.Fatalf("点击溢出浮层内 Meter 3 行失败: %v", err)
	}
	t4.Frame()
	if openedPlugin != "p3" {
		t.Fatalf("点击溢出浮层行应打开对应插件设置页 p3，got=%q", openedPlugin)
	}
	assertCleanRailSignals(t, t4)
}

func TestRailMeterPopoverDelegatesToRenderPopover(t *testing.T) {
	customClicked := 0
	items := []stateplugins.RailMeterItem{
		{
			ID:        "ext:com.acme.tunnel:status",
			PluginID:  "com.acme.tunnel",
			SlotID:    "status",
			Title:     "Tunnel",
			Subtitle:  "Online",
			Order:     10,
			OnRefresh: func() {},
			RenderPopover: func() {
				ui.Column().Key("custom-plugin-body").Style(s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.Gap(6)).Children(func() {
					ui.Text("延迟 12ms").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
					btn := ui.ButtonBase().Key("custom-restart-btn").Style(s.Height(26), s.Padding(0, 8)).Label("重启隧道")
					btn.Children(func() {
						ui.Text("重启隧道").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
					})
					btn.OnClick(func() { customClicked++ })
				})
			},
		},
	}

	a := &state.App{}
	h := &Host{
		PluginSlotsHost:         PluginSlotsHost{RailMeters: func() []stateplugins.RailMeterItem { return items }},
		UnreadNotificationCount: func() int { return 0 },
		HasUpdateIndicator:      func() bool { return false },
		OpenSkinStudio:          func() {},
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell))
		BuildTopRightMeters(a, h, 40, 16, 900, false)
		BuildRailMeterPopover(a, h)
	}, 900, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	tester.Frame()

	btnRect, ok := tester.Find("Tunnel")
	if !ok {
		t.Fatal("未找到顶栏 Tunnel 状态按钮")
	}
	tester.MoveTo(ui.Point{X: btnRect.X + btnRect.W/2, Y: btnRect.Y + btnRect.H/2})
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	tester.Frame()

	if !tester.HasText("延迟 12ms") || !tester.HasText("重启隧道") {
		t.Fatalf("浮层应直接渲染插件自定义内容，got=%v", tester.Texts())
	}
	if _, dupRefresh := tester.Find("刷新"); dupRefresh {
		t.Fatal("插件接管浮层主体时，标题栏不应再重复渲染宿主刷新按钮")
	}
	if err := tester.Click("重启隧道"); err != nil {
		t.Fatalf("点击插件自定义按钮失败: %v", err)
	}
	tester.Frame()
	if customClicked != 1 {
		t.Fatalf("点击插件自定义按钮应触发回调，got=%d", customClicked)
	}
	assertCleanRailSignals(t, tester)
}

func rectHasColor(t *testing.T, tester *ui.Tester, rect ui.Rect, want s.Color, tol int) bool {
	t.Helper()
	img := tester.Image()
	b := img.Bounds()
	x0 := max(b.Min.X, int(rect.X))
	y0 := max(b.Min.Y, int(rect.Y))
	x1 := min(b.Max.X, int(rect.X+rect.W))
	y1 := min(b.Max.Y, int(rect.Y+rect.H))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if colorDiffClose(c, want, tol) {
				return true
			}
		}
	}
	return false
}

func colorDiffClose(got color.RGBA, want s.Color, tol int) bool {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(got.R)-int(want.R)) <= tol &&
		abs(int(got.G)-int(want.G)) <= tol &&
		abs(int(got.B)-int(want.B)) <= tol
}
