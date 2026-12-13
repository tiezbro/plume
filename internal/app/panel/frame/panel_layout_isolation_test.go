package frame

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestGitPanelCatalogShortcutAlignedToR(t *testing.T) {
	m := locales.In("zh-Hans")
	entries := listedPanelCatalog(m)
	var found *panelCatalogEntry
	for i := range entries {
		if entries[i].kind == state.PanelGit {
			found = &entries[i]
			break
		}
	}
	if found == nil {
		t.Fatal("面板目录应包含 Git 入口")
	}
	if found.tailKey != ui.KeyR {
		t.Fatalf("Git 面板 tailKey 应为 ui.KeyR，实际=%v", found.tailKey)
	}
	if !strings.HasSuffix(found.shortcutHint, "R") || strings.HasSuffix(found.shortcutHint, "G") {
		t.Fatalf("Git 面板快捷键文案应以 R 结尾而非 G，实际=%q", found.shortcutHint)
	}
}

func TestPanelWidthStrictlyIsolatedPerSessionWithDynamic40PercentDefault(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-a",
		Prefs: state.Preferences{
			PanelWidth: 600, // 历史全局值不应干扰独立会话
			PanelSessions: map[string]state.SavedPanelState{
				"sess-a": {Open: true, Width: 520},
			},
		},
	}

	const winW, sideW float32 = 1400, 248
	avail := winW - kit.RailWidth - kit.CardInset - sideW

	// 1. 会话 A 使用自身记忆宽度 520。
	wA, _, _ := PanelWidthFor(a, winW, sideW)
	if wA != 520 {
		t.Fatalf("会话 A 应恢复自身记忆宽度 520，实际=%v", wA)
	}

	// 2. 切到未拖过宽度的会话 B：动态默认占工作区可用宽度 40%，绝不被会话 A 或全局 PanelWidth 污染。
	a.CurrentID = "sess-b"
	wB, minB, maxB := PanelWidthFor(a, winW, sideW)
	wantDefault := min(maxB, max(minB, float32(math.Round(float64(avail*0.4)))))
	if wB != wantDefault {
		t.Fatalf("未拖过宽度的会话 B 应动态默认占可用宽 40%% (%v)，实际=%v", wantDefault, wB)
	}

	// 3. 修改会话 B 的内存态宽度为 360 后，切回会话 A 仍保持 520，且全局 Prefs.PanelWidth 未被改写。
	a.Panels.SessionPanels = map[string]*state.SessionPanelState{
		"sess-b": {Open: true, Width: 360},
	}
	if wB2, _, _ := PanelWidthFor(a, winW, sideW); wB2 != 360 {
		t.Fatalf("会话 B 独立宽度应为 360，实际=%v", wB2)
	}
	a.CurrentID = "sess-a"
	if wA2, _, _ := PanelWidthFor(a, winW, sideW); wA2 != 520 {
		t.Fatalf("切回会话 A 应严格保持 520，实际=%v", wA2)
	}
	if a.Prefs.PanelWidth != 600 {
		t.Fatalf("单屏面板宽度读写不应改写全局 Prefs.PanelWidth，实际=%v", a.Prefs.PanelWidth)
	}
}

func TestPanelDefaultWidthInvariantAcrossSidebarToggle(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-undragged",
	}

	const winW float32 = 1508
	wOpenDefault, _, _ := PanelWidthFor(a, winW, kit.SidebarDefaultWidth)
	wOpenWide, _, _ := PanelWidthFor(a, winW, 297)
	wCollapsed, _, _ := PanelWidthFor(a, winW, 0)
	if wOpenDefault != wCollapsed || wOpenWide != wCollapsed {
		t.Fatalf("未拖过宽度的会话收起或拖动侧栏不应改变右侧面板宽度：openDefault=%v openWide=%v collapsed=%v", wOpenDefault, wOpenWide, wCollapsed)
	}

	// 双分屏模式下收起侧栏同样保持默认宽度稳定。
	a.EnsureSplitStage().OpenSplit("sess-undragged", "sess-other", winW)
	wSplitOpen, _, _ := PanelWidthFor(a, winW, kit.SidebarDefaultWidth)
	wSplitCollapsed, _, _ := PanelWidthFor(a, winW, 0)
	if wSplitOpen != wSplitCollapsed {
		t.Fatalf("双分屏未拖过宽度的会话收起侧栏不应改变右侧面板宽度：open=%v collapsed=%v", wSplitOpen, wSplitCollapsed)
	}

	// 窄窗触发 ContentMinWidth 空间保护时，仍按当前可用宽度的 maxWidth 钳制。
	a.EnsureSplitStage().Reset()
	wTight, _, maxTight := PanelWidthFor(a, 1050, 320)
	wantTightMax := float32(1050) - 320 - kit.CardInset - kit.ContentMinWidth
	if maxTight != wantTightMax || wTight != wantTightMax {
		t.Fatalf("窄窗带侧栏时仍应受可用空间 maxWidth 钳制：got=%v max=%v wantMax=%v", wTight, maxTight, wantTightMax)
	}
}

func TestSingleScreenNarrowWindowStacksPanelBelowChat(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-narrow",
		Panels: state.PanelHostState{
			PanelOpen:        true,
			ActivePanelTabID: 1,
			PanelTabs:        []*state.PanelTab{{Id: 1, Kind: state.PanelStart}},
		},
	}
	h := &Host{SyncCurrentSessionPanelPersistence: func() {}}

	// 1. 可用宽 < ContentMinWidth(420) + PanelMinWidth(300) = 720 且高度足够时切为上下排；拉宽后自动恢复横排。
	if !ShouldStackSinglePanel(a, 640, 680, false) {
		t.Fatal("640px 窄工作区打开面板时应切换为上下排布局")
	}
	if ShouldStackSinglePanel(a, 760, 680, false) {
		t.Fatal("拉宽至 760px (>=720) 后应自动恢复左右横排布局")
	}
	if ShouldStackSinglePanel(a, 640, 680, true) {
		t.Fatal("面板全屏最大化时不应触发上下排布局")
	}

	// 2. 真渲染上下排：对话在上、面板在下、带 4px 间距、面板带标签行与纵向拖拽分隔热区。
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	var chatBox ui.Element
	localeReady := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		ui.Show(localeReady, func() {
			ui.Row().Style(s.Width(640), s.Height(680)).Children(func() {
				BuildSingleStackedLayout(a, h, 680, 1, false, func() {
					chatBox = ui.Box().Key("test-chat-body").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						ui.Text("CHAT-TOP-BODY").Style(s.FontSize(14), s.TextColor(p.Ink))
					})
				})
			})
		})
	}, 660, 700)
	tester.SetLocale("zh-Hans")
	localeReady.Set(true)
	tester.Frame()
	tester.Frame()

	chatRect := chatBox.Bounds()
	panelRect := a.Panels.PanelHandle.Bounds()
	if !tester.HasText("CHAT-TOP-BODY") {
		t.Fatal("上下排上半部应渲染对话区内容")
	}
	m := locales.In("zh-Hans")
	if _, ok := tester.Find(m.PanelTabListLabel()); !ok {
		t.Fatalf("上下排面板顶部应渲染标签行，all=%+v", tester.AccessAll())
	}
	if _, ok := tester.Find(m.PanelResizeLabel()); !ok {
		t.Fatalf("上下排应渲染纵向拖拽调高分隔热区，all=%+v", tester.AccessAll())
	}
	if panelRect.Y <= chatRect.Y+chatRect.H {
		t.Fatalf("面板应位于对话下方并保留 4px 间距：chat=%+v panel=%+v", chatRect, panelRect)
	}
	gap := panelRect.Y - (chatRect.Y + chatRect.H)
	if gap < 3 || gap > 5 {
		t.Fatalf("对话与面板之间纵向间距应为 4px，实际=%v", gap)
	}
	assertNoReactiveIssues(t, tester)
}

func TestSingleScreenStackedPanelStaysStackedWhileClosing(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-closing",
		Panels: state.PanelHostState{
			PanelOpen:        false, // 刚点击收起面板，动画仍在 1->0 途中
			ActivePanelTabID: 1,
			PanelTabs:        []*state.PanelTab{{Id: 1, Kind: state.PanelStart}},
		},
	}
	h := &Host{SyncCurrentSessionPanelPersistence: func() {}}

	if !ShouldStackSinglePanel(a, 640, 680, false) {
		t.Fatal("窄窗关闭面板动画途中（PanelOpen=false）仍应维持上下排布局，防止面板瞬间跳回右侧并排")
	}
	if ShouldStackSinglePanel(a, 760, 680, false) {
		t.Fatal("宽窗关闭面板时不应触发上下排布局")
	}
	if ShouldStackSinglePanel(a, 640, 680, true) {
		t.Fatal("全屏最大化态不应触发上下排布局")
	}

	// 验证 BuildMainStageLayout 在横排/上下排切换与面板开合期间：
	// 1. 对话子树不被重挂载（AnimateFrom 不重播、聚焦输入框不丢焦）；
	// 2. 面板在底部以中间高度平滑收起，落位后清空 PanelRect 与 PanelLastBodyW。
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	stackedSig := ui.NewSignal(false)
	progressSig := ui.NewSignal[float32](0)
	a.Panels.PanelOpen = false
	a.Panels.PanelLastBodyW = 360
	var inputH ui.Element
	var chipEl ui.Element
	draftSig := ui.NewSignal("")
	localeReady := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		ui.Show(localeReady, func() {
			ui.Row().Style(s.Width(640), s.Height(680)).Children(func() {
				BuildMainStageLayout(a, h, MainStageLayout{
					StageH:        func() float32 { return 680 },
					PanelProgress: progressSig.Get,
					MaxProgress:   func() float32 { return 0 },
					Stacked:       stackedSig.Get,
					Compact:       func() bool { return false },
				}, func() {
					ui.Column().Key("chat-col").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
						chipEl = ui.Box().Key("welcome-chip").Style(s.Width(80), s.Height(28), s.Background(p.Accent))
						anim.AnimateFrom(chipEl, s.Transform{Y: -12}, s.Transform{}, 0, 1, ui.Animation{
							Duration: 300 * time.Millisecond,
							Ease:     anim.EasePlumeOut,
						})
						ui.TextInputBase(draftSig).Key("chat-input").Ref(&inputH).Style(s.Height(32))
					})
				})
			})
		})
	}, 660, 700)
	tester.SetLocale("zh-Hans")
	localeReady.Set(true)
	tester.Frame()
	tester.ClickAt(ui.Point{X: 40, Y: 44})
	for range 25 {
		tester.Advance(20 * time.Millisecond)
		tester.Frame()
	}
	if !isElementFocused(inputH) {
		t.Fatal("前置条件失败：点击后输入框应已获得焦点")
	}
	chipPixelDiff := func() int {
		img := tester.Image()
		chipRect := chipEl.Bounds()
		cx, cy := int(chipRect.X+chipRect.W/2), int(chipRect.Y+chipRect.H/2)
		cr, cg, cb, _ := img.At(cx, cy).RGBA()
		dr := int(cr>>8) - int(p.Shell.R)
		if dr < 0 {
			dr = -dr
		}
		dg := int(cg>>8) - int(p.Shell.G)
		if dg < 0 {
			dg = -dg
		}
		db := int(cb>>8) - int(p.Shell.B)
		if db < 0 {
			db = -db
		}
		return max(dr, max(dg, db))
	}
	if d := chipPixelDiff(); d < 40 {
		t.Fatalf("前置条件失败：入场完成后 welcome-chip 应完全显色，色差=%d rect=%+v", d, chipEl.Bounds())
	}

	// 切到窄窗堆叠并打开面板：首帧 welcome-chip 不得闪回透明、输入框不丢焦、PanelLastBodyW 归零。
	stackedSig.Set(true)
	a.Panels.PanelOpen = true
	progressSig.Set(1)
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	tester.Frame()
	if !isElementFocused(inputH) {
		t.Fatal("切换至上下排并打开面板后输入框不应丢失焦点")
	}
	if d := chipPixelDiff(); d < 40 {
		t.Fatalf("切换至上下排首帧 welcome-chip 不应因重挂载重播淡入动画，色差=%d", d)
	}
	tester.Frame()
	if a.Panels.PanelLastBodyW != 0 {
		t.Fatalf("进入上下排模式后应清零历史横排 PanelLastBodyW，实际=%v", a.Panels.PanelLastBodyW)
	}
	openRect := a.Panels.PanelHandle.Bounds()
	openH := openRect.H
	if openH < 200 {
		t.Fatalf("展开后底部面板应具正常高度：panel=%+v", openRect)
	}

	// 关闭动画中段（PanelOpen=false, progress=0.5）：仍在底部渲染且高度约减半，输入框焦点保持。
	a.Panels.PanelOpen = false
	progressSig.Set(0.5)
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	tester.Frame()
	tester.Frame()
	if !isElementFocused(inputH) {
		t.Fatal("关闭底部面板途中输入框不应丢失焦点")
	}
	midRect := a.Panels.PanelHandle.Bounds()
	if midRect.H <= 10 || midRect.H >= openH-20 {
		t.Fatalf("关闭中段面板高度应在 0 与展开高度之间平滑缩小：mid=%v open=%v", midRect.H, openH)
	}

	// 关闭落位（progress=0）：底部面板卸载（句柄失效或高度归零），首帧不重挂载。
	progressSig.Set(0)
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	tester.Frame()
	if a.Panels.PanelHandle.Valid() && a.Panels.PanelHandle.Bounds().H > 0 {
		t.Fatalf("关闭落位后底部面板应已卸载或高度归零，实际=%+v", a.Panels.PanelHandle.Bounds())
	}
	if !isElementFocused(inputH) || chipPixelDiff() < 40 {
		t.Fatalf("关闭落位后对话区不应重挂载：focused=%v chipDiff=%d", isElementFocused(inputH), chipPixelDiff())
	}
	assertNoReactiveIssues(t, tester)
}

func TestPanelStartPaneMinimalFlatListAndUnifiedShortcuts(t *testing.T) {
	// 1. 快捷键文案规整：macOS 符号快捷键统一去空格，非 macOS 保持原样。
	cases := [][2]string{
		{"⌘ ⇧ B", "⌘⇧B"},
		{"⌘ J", "⌘J"},
		{"⌃ `", "⌃`"},
		{"⌥⌘S", "⌥⌘S"},
		{"Ctrl+Shift+R", "Ctrl+Shift+R"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := formatPanelShortcutHint(tc[0]); got != tc[1] {
			t.Fatalf("formatPanelShortcutHint(%q)=%q, want %q", tc[0], got, tc[1])
		}
	}

	reg := stateplugins.NewRegistry()
	plug := &stubAvailabilityPlugin{
		id: "plume.test-start-minimal",
		specs: []stateplugins.PluginPanelSpec{
			{
				Kind:         "browser",
				Title:        "浏览器",
				Description:  "在工作区旁打开网页与本地 HTML 文档",
				Icon:         icons.Compass,
				ShortcutHint: "⌘ ⇧ B",
				Multiple:     true,
				Order:        20,
			},
			{
				Kind:         "side-chat",
				Title:        "侧边聊天",
				Description:  "围绕当前对话聊一聊，不进这个对话",
				Icon:         icons.MessagesSquare,
				ShortcutHint: "⌥⌘S",
				Multiple:     true,
				Order:        30,
				Available:    func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
			},
			{
				Kind:         "subagents",
				Title:        "子 Agent",
				Description:  "查看后台智能体运行进度、结构化结论与细节",
				Icon:         icons.Layers,
				ShortcutHint: "⌥⌘U",
				Multiple:     false,
				Order:        31,
				Available:    func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
			},
		},
		metaByTab: map[int]stateplugins.PanelTabMeta{},
	}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}

	for _, dark := range []bool{false, true} {
		a := &state.App{
			CurrentID: "sess-start-minimal",
			Prefs:     state.Preferences{PanelWidth: 360},
			Sessions:  []session.Summary{{ID: "sess-start-minimal", Title: "开始页测试"}},
			Panels: state.PanelHostState{
				PanelOpen:        true,
				PanelTabs:        []*state.PanelTab{{Id: 1, Kind: state.PanelStart}},
				ActivePanelTabID: 1,
				NextPanelTabID:   1,
			},
			RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		}
		h := &Host{
			SyncCurrentSessionPanelPersistence: func() {},
			PopoutPanelTab:                     func(int) {},
		}
		p := kit.PlumePalette(dark, state.AccentPresets[0].Color, 0.5)
		p.Reduced = true

		localeReady := ui.NewSignal(false)
		tester := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(p))
			ui.Show(localeReady, func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
					BuildPanel(a, h, 360, 1, 0, true, false, 10)
				})
			})
		}, 360, 620)
		tester.SetLocale("zh-Hans")
		localeReady.Set(true)
		tester.Frame()
		tester.Frame()

		m := locales.In("zh-Hans")
		// 去掉居中「打开面板」装饰标题与冗长行内副标题。
		for _, forbidden := range []string{m.PanelToggleOpen(), m.PanelTasksDesc(), "在工作区旁打开网页与本地 HTML 文档"} {
			if tester.HasText(forbidden) {
				t.Fatalf("dark=%v 开始页不应展示冗余标题或行内副标题 %q，texts=%q", dark, forbidden, tester.Texts())
			}
		}
		// 统一规整后的插件快捷键应原样无空格显示。
		for _, wantHint := range []string{"⌘⇧B", "⌥⌘S", "⌥⌘U"} {
			if !tester.HasText(wantHint) {
				t.Fatalf("dark=%v 开始页应显示统一格式的快捷键 %q，texts=%q", dark, wantHint, tester.Texts())
			}
		}

		// 首行应贴顶排布（而非大段空白后的居中大卡片），且单行高度紧凑。
		termRect, ok := tester.Find(m.PanelTerminalTitle())
		if !ok {
			t.Fatalf("dark=%v 开始页未找到终端入口", dark)
		}
		if termRect.Y > 120 {
			t.Fatalf("dark=%v 开始页列表应贴顶排布（Y<=120），实际=%v", dark, termRect.Y)
		}
		if termRect.H > 38 {
			t.Fatalf("dark=%v 开始页行高应为紧凑单行（<=38），实际=%v", dark, termRect.H)
		}

		// 开始页正文区不应残留浅蓝图标方块底托。
		img := tester.Image()
		bluePixels := 0
		for y := int(termRect.Y); y < 400; y++ {
			for x := 8; x < 352; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
				if b8-r8 > 32 && b8-g8 > 14 {
					bluePixels++
				}
			}
		}
		if bluePixels > 0 {
			t.Fatalf("dark=%v 开始页不应残留浅蓝图标底托，检测到蓝色像素=%d", dark, bluePixels)
		}

		// 悬停高亮色变与截图导出。
		browserRect, ok := tester.Find("浏览器")
		if !ok {
			t.Fatalf("dark=%v 未找到浏览器入口", dark)
		}
		sx, sy := int(browserRect.X+browserRect.W/2), int(browserRect.Y+browserRect.H/2)
		br, bg, bb, _ := img.At(sx, sy).RGBA()
		tester.MoveTo(ui.Point{X: browserRect.X + browserRect.W/2, Y: browserRect.Y + browserRect.H/2})
		tester.Frame()
		tester.Advance(220 * time.Millisecond)
		tester.Frame()
		hoverImg := tester.Image()
		ar, ag, ab, _ := hoverImg.At(sx, sy).RGBA()
		if br == ar && bg == ag && bb == ab {
			t.Fatalf("dark=%v 悬停开始页条目应触发背景高亮色变", dark)
		}
		if dir := os.Getenv("PLUME_DUMP_VISUAL_DIR"); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("创建截图目录失败: %v", err)
			}
			name := "panel_start_light_hover.png"
			if dark {
				name = "panel_start_dark_hover.png"
			}
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("创建截图文件失败: %v", err)
			}
			_ = png.Encode(f, hoverImg)
			_ = f.Close()
		}

		// 点击条目应直接在当前标签启动对应面板。
		if err := tester.Click("浏览器"); err != nil {
			t.Fatalf("dark=%v 点击浏览器入口失败: %v", dark, err)
		}
		tester.Frame()
		if cur := a.ActivePanelTab(); cur == nil || cur.Kind != state.PanelTabKind("browser") {
			t.Fatalf("dark=%v 点击开始页「浏览器」后应打开 browser 面板，实际=%+v", dark, cur)
		}
		assertNoReactiveIssues(t, tester)
	}
}
