package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestBrandRecognitionAndThinkingOptions(t *testing.T) {
	if got := BrandOfModel("claude-sonnet-4-5", ""); got != BrandClaude {
		t.Fatalf("BrandOfModel(claude) = %q, want %q", got, BrandClaude)
	}
	if got := BrandOfModel("gpt-5.4", ""); got != BrandOpenAI {
		t.Fatalf("BrandOfModel(gpt) = %q, want %q", got, BrandOpenAI)
	}
	if got := BrandOfModel("opencode/default", "OpenCode"); got != BrandOpenCode {
		t.Fatalf("BrandOfModel(opencode) = %q, want %q", got, BrandOpenCode)
	}
	if got := BrandOfModel("kiro-auto", "Kiro"); got != BrandKiro {
		t.Fatalf("BrandOfModel(kiro) = %q, want %q", got, BrandKiro)
	}
	if spec, ok := BrandMarks[BrandOpenCode]; !ok || spec.SVG == nil {
		t.Fatalf("BrandMarks 缺少有效 OpenCode SVG：%+v", spec)
	}
	if spec, ok := BrandMarks[BrandKiro]; !ok || spec.SVG == nil {
		t.Fatalf("BrandMarks 缺少有效 Kiro SVG：%+v", spec)
	}
	if got := BrandOfModel("plume.antigravity-acp", "Antigravity (ACP)"); got != BrandAntigravity {
		t.Fatalf("BrandOfModel(antigravity) = %q, want %q", got, BrandAntigravity)
	}
	if got := BrandOfModel("plume.pi-coding-agent", "Pi Coding Agent"); got != BrandPi {
		t.Fatalf("BrandOfModel(pi) = %q, want %q", got, BrandPi)
	}
	if got := BrandOfModel("chatgpt-subscription", "ChatGPT 订阅"); got != BrandOpenAI {
		t.Fatalf("BrandOfModel(chatgpt) = %q, want %q", got, BrandOpenAI)
	}
	if got := BrandOfModel("copilot-api", "Copilot API"); got == BrandPi {
		t.Fatalf("BrandOfModel 不应将 copilot/api 误识别为 BrandPi")
	}
	opts := ThinkingOptionsForModel(false, nil)
	if len(opts) != 1 || opts[0].Value != llm.ThinkingOff {
		t.Fatalf("不支持思考的模型应仅返回 Off 档：%+v", opts)
	}
	if idx := ThinkingEffortIndex(llm.ThinkingHigh); idx != 3 {
		t.Fatalf("ThinkingEffortIndex(high) = %d, want 3", idx)
	}
}

func TestSettingsModelsLayoutWidths(t *testing.T) {
	cases := []struct {
		winW    float32
		modelsW float32
		detailW float32
		narrow  bool
	}{
		{0, 800, 580, false},
		{480, 376, 376, true},
		{640, 528, 528, true},
		{760, 536, 536, true},
		{959, 735, 515, false},
		{960, 592, 592, true},
		{1047, 679, 679, true},
		{1048, 680, 460, false},
		{1240, 872, 652, false},
	}
	for _, tc := range cases {
		mw, dw, narrow := SettingsModelsLayoutWidths(tc.winW)
		if mw != tc.modelsW || dw != tc.detailW || narrow != tc.narrow {
			t.Fatalf("SettingsModelsLayoutWidths(%.0f) = (%.0f, %.0f, %v), want (%.0f, %.0f, %v)",
				tc.winW, mw, dw, narrow, tc.modelsW, tc.detailW, tc.narrow)
		}
	}
}

func TestMergeEngineSlashCommands(t *testing.T) {
	m := locales.In("")
	base := SlashCommandEntries(m, []commands.DiskCommand{
		{Name: "custom-deploy", Description: "本地部署脚本"},
	})
	origLen := len(base)

	// 无外部命令时原样返回（对应切换到普通 API 模型）。
	if unchanged := MergeEngineSlashCommands(base, "Coder CLI", nil); len(unchanged) != origLen {
		t.Fatalf("空外部命令不应追加任何条目，got=%d want=%d", len(unchanged), origLen)
	}

	merged := MergeEngineSlashCommands(base, "Coder CLI", []EngineSlashCommandSpec{
		{Name: "", Description: "empty"},
		{Name: "   /", Description: "slash only"},
		{Name: "compact", Description: "engine compact"},
		{Name: "/PLAN", Description: "engine plan"},
		{Name: "Clear", Description: "engine clear"},
		{Name: "commands", Description: "engine commands"},
		{Name: "CUSTOM-DEPLOY", Description: "conflicts with disk"},
		{Name: "/review", Description: "  审查当前变更  ", ArgumentHint: " [files] "},
		{Name: "Review", Description: "duplicate case"},
		{Name: "explain", Description: "解释选中代码"},
	})
	if len(base) != origLen {
		t.Fatalf("MergeEngineSlashCommands 不得原地修改入参切片")
	}
	if len(merged) != origLen+2 {
		t.Fatalf("期望仅追加 review/explain 两条，got len=%d want=%d entries=%+v", len(merged), origLen+2, merged)
	}
	e1, e2 := merged[origLen], merged[origLen+1]
	if e1.Name != "review" || e1.Description != "审查当前变更" || e1.ArgumentHint != "[files]" || e1.Source != "Coder CLI" || e1.Action != commands.ActionNone {
		t.Fatalf("首条合并外部命令异常：%+v", e1)
	}
	if e2.Name != "explain" || e2.Source != "Coder CLI" || e2.Action != commands.ActionNone {
		t.Fatalf("次条合并外部命令异常：%+v", e2)
	}

	// 即使 base 为空也始终跳过内置保留命令，且空 engineLabel 回退为 "engine"。
	fallback := MergeEngineSlashCommands(nil, "   ", []EngineSlashCommandSpec{
		{Name: "compact"},
		{Name: "plan"},
		{Name: "clear"},
		{Name: "commands"},
		{Name: "audit", Description: "安全检查"},
	})
	if len(fallback) != 1 || fallback[0].Name != "audit" || fallback[0].Source != "engine" || fallback[0].Action != commands.ActionNone {
		t.Fatalf("空 base 与空标签回退行为异常：%+v", fallback)
	}
}

func TestKitRetainedWidgetsAndOverlaysCleanSignals(t *testing.T) {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	activeSig := ui.NewSignal(true)
	hoverSig := ui.NewSignal(false)
	openDlgSig := ui.NewSignal(false)
	checkedSig := ui.NewSignal(false)
	querySig := ui.NewSignal("")
	widthSig := ui.NewSignal(float32(280))
	var resizerState EdgeResizerState
	var dlgMounted, dlgAnimating ui.Reader[bool]
	var copiedSig *ui.Signal[bool]

	tt := ui.NewTester(func() {
		var track *theme.DialogMotionTrack
		dialog := overlay.BindDialogHost(nil, openDlgSig.Get, theme.Reduced())
		track, dlgMounted, dlgAnimating = dialog.Track, dialog.Mounted, dialog.Animating
		ui.Column().Style(s.Width(420), s.Height(320), s.Gap(6)).Children(func() {
			ui.Show(dlgMounted.Get, func() {
				card := ui.Box().Key("dlg-card").Style(s.Width(120), s.Height(60), s.Background(p.Float))
				ui.Effect(func() {
					if dlgAnimating.Get() {
						card.Effect(theme.DialogScaleFadeEffect(track, theme.DialogEffectMargin))
					} else {
						card.Effect(nil)
					}
				})
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				BuildModelBrandIcon(BrandClaude, 16)
				BuildModelBrandIcon(BrandOpenCode, 16)
				BuildModelBrandIcon(BrandKiro, 16)
				DrawPlumeBrandMark("plume-mark", 20, activeSig, hoverSig, false)
				DrawModelBrandMark("openai-mark", "gpt-5.4", "GPT-5.4", 20, activeSig, hoverSig, false)
				_, copiedSig = CopyIconButton(CopyButtonSpec{Key: "kit-copy", Text: func() string { return "hello" }})
				PlumeSwitch("kit-sw", "Toggle", checkedSig, nil)
				SplitPaneToggleButton("kit-split", "Sidebar", "Sidebar", activeSig, false, nil)
				StatusDot(6, p.Ok, false)
				MarkNumber(1)
				DiffStat(5, 2, 12, 4, true, false)
			})
			BuildCommandArgHintRow("cmd-hint", 8, "plan", "[goal]")
			BuildPopoverSearchBar("pop-search", querySig, nil, func() string { return "Search..." }, nil)
			BuildProviderFieldRow("Model", "Hint", func() {
				ui.Text("gpt-5.4")
			})
			sc := ui.ScrollView().Style(s.Width(200), s.Height(60))
			GuardNestedScroll(sc)
			sc.Children(func() {
				ui.Box().Style(s.Width(200), s.Height(240))
			})
			BuildEdgeResizer(&resizerState, EdgeResizerSpec{
				Key:          "kit-resizer",
				Label:        "Resize",
				Enabled:      true,
				Width:        widthSig,
				MinWidth:     200,
				MaxWidth:     400,
				DefaultWidth: 280,
				LeftX:        func(w float32) float32 { return w },
			})
			MiniActionButton("kit-mini", icons.Plus, func() string { return "Add" }, nil)
		})
	}, 460, 360)

	if dlgMounted.Peek() || dlgAnimating.Peek() {
		t.Fatalf("初始关闭弹窗不应挂载或处于动画态")
	}
	openDlgSig.Set(true)
	tt.Advance(40 * time.Millisecond)
	if !dlgMounted.Peek() || !dlgAnimating.Peek() {
		t.Fatalf("打开弹窗 40ms 应挂载并处于入场动画期")
	}
	tt.Advance(260 * time.Millisecond)
	if !dlgMounted.Peek() || dlgAnimating.Peek() {
		t.Fatalf("打开 300ms 后应进入稳态（挂载且停止动画）")
	}
	openDlgSig.Set(false)
	tt.Advance(200 * time.Millisecond)
	if dlgMounted.Peek() {
		t.Fatalf("关闭弹窗 200ms 后应完成退场并卸载")
	}
	activeSig.Set(false)
	hoverSig.Set(true)
	tt.Advance(32 * time.Millisecond)

	if copiedSig == nil {
		t.Fatalf("CopyIconButton 应返回非空反馈信号")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Fatalf("static effects: %v", st)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestUISignalsAndScrollHelpers(t *testing.T) {
	var sc *ui.ScrollState
	if ScrollY(sc) != 0 || ScrollMaxY(sc) != 0 {
		t.Fatalf("nil ScrollState 应安全返回 0")
	}
	ensured := EnsureScroll(&sc)
	if ensured == nil || EnsureScroll(&sc) != ensured {
		t.Fatalf("EnsureScroll 应惰性初始化并稳定复用")
	}

	var bus UISignals
	chatSig := bus.Signal(DomainChat)
	sideSig := bus.Signal(DomainSidebar)
	bus.Notify(DomainChat)
	if chatSig.Peek() != 1 || sideSig.Peek() != 0 {
		t.Fatalf("分域通知不应误触无关域：chat=%d side=%d", chatSig.Peek(), sideSig.Peek())
	}
	bus.Notify()
	if chatSig.Peek() != 2 || sideSig.Peek() != 1 {
		t.Fatalf("空参全量通知应唤醒所有已订阅域：chat=%d side=%d", chatSig.Peek(), sideSig.Peek())
	}

}

// TestDialogBindingSlowFirstPaintPreservesStart 固定旧 kit 绑定在首绘前消费轨迹的问题。
func TestDialogBindingSlowFirstPaintPreservesStart(t *testing.T) {
	open := ui.NewSignal(false)
	var track *theme.DialogMotionTrack
	var card ui.Element
	allowPaint := false
	var samples []float32
	tt := ui.NewTester(func() {
		var mounted ui.Reader[bool]
		dialog := overlay.BindDialogHost(nil, open.Get, theme.Reduced())
		track, mounted = dialog.Track, dialog.Mounted
		ui.Show(mounted.Get, func() {
			card = ui.Box().Style(s.Width(64), s.Height(64)).Draw(func(p *ui.Painter, _ ui.Rect) {
				if allowPaint {
					progress, _, _ := track.Sample(p.Now())
					samples = append(samples, progress)
				}
			})
		})
	}, 64, 64)
	defer tt.Close()
	open.Set(true)
	tt.Advance(220 * time.Millisecond)
	allowPaint = true
	card.Repaint()
	tt.Frame()
	if len(samples) == 0 || samples[0] <= 0.04 || samples[0] >= 0.18 {
		t.Fatalf("慢首绘仍应从柔和起点开始，got=%v", samples)
	}
}
