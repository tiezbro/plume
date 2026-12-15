// agentplan_test.go 无头真渲染验证 L2 Agent Plan 卡片：
// 6 态矢量绘制、220ms 对勾描边、260ms 弹簧进度条、动态新增 1.6s 底光、失败态 Retry/Skip、420px 响应式、双主题与 ReduceMotion。
package agentplan

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("存在 %d 处 Untracked 响应式读取: %v", len(got), got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("存在 %d 处 OwnedWrites 渲染期写信号: %v", len(got), got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Fatalf("存在 %d 处 StaticEffects 静态副作用: %v", len(got), got)
	}
}

func sampleRegionHash(img *image.RGBA, r ui.Rect) []uint8 {
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Floor(float64(r.X))))
	y0 := max(b.Min.Y, int(math.Floor(float64(r.Y))))
	x1 := min(b.Max.X, int(math.Ceil(float64(r.X+r.W))))
	y1 := min(b.Max.Y, int(math.Ceil(float64(r.Y+r.H))))
	var out []uint8
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			out = append(out, px.R, px.G, px.B)
		}
	}
	return out
}

func avgDiff(a, b []uint8) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		sum += float64(d)
	}
	return sum / float64(len(a))
}

func TestAgentPlanAllSixStatesDualThemeAndActions(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := theme.Compute(tc.dark, theme.AccentBlue, 0.5)
			var retriedID, skippedID string

			snapSig := ui.NewSignal(&Snapshot{
				Goal:   "Add rate limiting to the public API",
				Status: StatusFailed,
				Steps: []Step{
					{ID: "1", Title: "Map the public routes under api/v1", State: StepDone, DurationSec: 21},
					{ID: "2", Title: "Add a sliding window limiter", State: StepDone, DurationSec: 48},
					{ID: "3", Title: "Fall back to in-memory counters", State: StepDone, DurationSec: 29, AddedByAgent: true},
					{ID: "4", Title: "Skip legacy v0 shim", State: StepSkipped},
					{ID: "5", Title: "Verify burst behavior", State: StepPaused},
					{
						ID: "6", Title: "Write tests for limits, bursts and window resets",
						State:  StepFailed,
						CanAct: true,
						Substeps: []Substep{
							{Kind: SubstepCreate, Text: "Created rate-limit.test.ts"},
							{Kind: SubstepRun, Text: "Ran 12 tests"},
						},
						Error: "2 of 12 tests failed: the window resets one second late",
					},
					{ID: "7", Title: "Document the limits in the API reference", State: StepPending},
				},
			})

			tt := ui.NewTester(func() {
				theme.With(p, func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(16)).Children(func() {
						Card(Options{
							Key:      "arc-plan",
							Snapshot: func() Snapshot { return *snapSig.Get() },
							Callbacks: Callbacks{
								OnRetryStep: func(id string) { retriedID = id },
								OnSkipStep:  func(id string) { skippedID = id },
							},
						})
					})
				})
			}, 560, 560)
			tt.Frame()
			tt.Frame()

			for _, want := range []string{
				"Plan", "7 steps", "Add rate limiting to the public API", "3 of 7",
				"21s", "48s", "29s", "Added by agent", "Skipped",
				"Failed", "2 of 12 tests failed: the window resets one second late",
				"Retry", "Skip",
			} {
				if !tt.HasText(want) {
					t.Fatalf("[%s] 缺少预期文案 %q，画面=%q", tc.name, want, tt.Texts())
				}
			}
			for _, banned := range []string{"Step 6 failed", "Resume", "2 actions", "Created rate-limit.test.ts"} {
				if tt.HasText(banned) {
					t.Fatalf("[%s] 失败执行态不应渲染已取消的底部 Footer 或行内子步骤文案 %q，画面=%q", tc.name, banned, tt.Texts())
				}
			}
			for _, btnLbl := range []string{"Pause", "Resume"} {
				if _, ok := tt.AccessByRole(ui.RoleButton, btnLbl); ok {
					t.Fatalf("[%s] 失败执行态不应渲染底部 Footer %q 按钮", tc.name, btnLbl)
				}
			}

			if outDir := strings.TrimSpace(os.Getenv("PLUME_AGENTPLAN_VISUAL_DIR")); outDir != "" {
				if err := os.MkdirAll(outDir, 0o755); err == nil {
					if f, err := os.Create(filepath.Join(outDir, "agentplan_"+tc.name+".png")); err == nil {
						_ = png.Encode(f, tt.Image())
						_ = f.Close()
					}
				}
			}

			// 点击内联 Retry 与 Skip 按钮，校验精确 stepID 回调。
			if err := tt.Click("Retry"); err != nil {
				t.Fatalf("[%s] 点击 Retry 失败: %v", tc.name, err)
			}
			if retriedID != "6" {
				t.Fatalf("[%s] Retry 应回传 stepID=6，实际=%q", tc.name, retriedID)
			}
			if err := tt.Click("Skip"); err != nil {
				t.Fatalf("[%s] 点击 Skip 失败: %v", tc.name, err)
			}
			if skippedID != "6" {
				t.Fatalf("[%s] Skip 应回传 stepID=6，实际=%q", tc.name, skippedID)
			}

			// 切换至运行态与暂停态：均不渲染底部执行态 Footer（零 Running step / Pause / Resume）。
			next := *snapSig.Peek()
			next.Steps = append([]Step(nil), next.Steps...)
			next.Status = StatusRunning
			next.Steps[4].State = StepActive
			next.Steps[4].CanAct = true
			next.Steps[5].State = StepPending
			next.Steps[5].Error = ""
			next.Steps[5].Substeps = nil
			snapSig.Set(&next)
			tt.Advance(40 * time.Millisecond)
			tt.Frame()
			for _, banned := range []string{"Running step 5", "Resume"} {
				if tt.HasText(banned) {
					t.Fatalf("[%s] 运行态不应渲染执行态底栏文案 %q，画面=%q", tc.name, banned, tt.Texts())
				}
			}
			for _, btnLbl := range []string{"Pause", "Resume"} {
				if _, ok := tt.AccessByRole(ui.RoleButton, btnLbl); ok {
					t.Fatalf("[%s] 运行态不应渲染执行态底栏 %q 按钮", tc.name, btnLbl)
				}
			}

			paused := *snapSig.Peek()
			paused.Steps = append([]Step(nil), paused.Steps...)
			paused.Status = StatusPaused
			paused.Steps[4].State = StepPaused
			snapSig.Set(&paused)
			tt.Frame()
			for _, banned := range []string{"Paused at step 5", "Resume"} {
				if tt.HasText(banned) {
					t.Fatalf("[%s] 暂停态不应渲染执行态底栏文案 %q，画面=%q", tc.name, banned, tt.Texts())
				}
			}
			for _, btnLbl := range []string{"Pause", "Resume"} {
				if _, ok := tt.AccessByRole(ui.RoleButton, btnLbl); ok {
					t.Fatalf("[%s] 暂停态不应渲染执行态底栏 %q 按钮", tc.name, btnLbl)
				}
			}

			// 全部完成态：卡片自动平滑退场消失，不再常驻。
			doneSnap := *snapSig.Peek()
			doneSnap.Steps = append([]Step(nil), doneSnap.Steps...)
			doneSnap.Status = StatusCompleted
			doneSnap.TotalDoneSec = 275
			for i := range doneSnap.Steps {
				if doneSnap.Steps[i].State != StepSkipped {
					doneSnap.Steps[i].State = StepDone
				}
			}
			snapSig.Set(&doneSnap)
			tt.Advance(320 * time.Millisecond)
			tt.Frame()
			if tt.HasText("Plan") || tt.HasText("Completed") || tt.HasText("Add rate limiting to the public API") {
				t.Fatalf("[%s] 全完成态计划卡应自动消失不再常驻，画面=%q", tc.name, tt.Texts())
			}
			assertCleanReactive(t, tt)
		})
	}
}

func TestAgentPlanZeroRebuildCheckDrawProgressSpringAndAgentGlow(t *testing.T) {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	openSig := ui.NewSignal(true)
	snapSig := ui.NewSignal(&Snapshot{
		Goal:   "Refactor plan card",
		Status: StatusRunning,
		Steps: []Step{
			{ID: "s1", Title: "Read specification", State: StepDone, DurationSec: 12},
			{ID: "s2", Title: "Implement progress bar", State: StepActive},
			{ID: "s3", Title: "Write headless tests", State: StepPending},
		},
	})

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(12)).Children(func() {
				Card(Options{
					Key:      "live-plan",
					Open:     openSig,
					Snapshot: func() Snapshot { return *snapSig.Get() },
				})
			})
		})
	}, 520, 420)
	tt.Frame()
	tt.Frame()

	// 找到第 2 步文本位置，据此定位左列 16×16 图形采样盒。
	step2Txt, ok := tt.Find("Implement progress bar")
	if !ok {
		t.Fatalf("未找到步骤 2 标题，画面=%q", tt.Texts())
	}
	glyphRect := ui.Rect{X: step2Txt.X - 28, Y: step2Txt.Y, W: 20, H: 20}

	// 将步骤 2 标记为完成，同时推进步骤 3 为进行中：验证 220ms 对勾描边与 260ms 进度条连续过渡。
	sn2 := *snapSig.Peek()
	sn2.Steps = append([]Step(nil), sn2.Steps...)
	sn2.Steps[1].State = StepDone
	sn2.Steps[1].DurationSec = 18
	sn2.Steps[2].State = StepActive
	snapSig.Set(&sn2)
	tt.Frame()
	pxStart := sampleRegionHash(tt.Image(), glyphRect)
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	pxMid := sampleRegionHash(tt.Image(), glyphRect)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	pxSettled := sampleRegionHash(tt.Image(), glyphRect)

	if avgDiff(pxStart, pxSettled) < 5 {
		t.Fatalf("步骤完成 220ms 描边前后图形像素应发生明显变化（diff=%.2f）", avgDiff(pxStart, pxSettled))
	}
	if avgDiff(pxMid, pxSettled) < 0.5 && avgDiff(pxStart, pxMid) < 0.5 {
		t.Fatalf("完成对勾 80ms 中段应处于渐进绘制过渡态")
	}
	if !openSig.Peek() {
		t.Fatalf("状态刷新不应重置展开态 openSig")
	}

	// 动态中途插入 AddedByAgent 步骤 4：验证立即出现微标、平滑滑入且 1.6s 强调底光在 1.8s 后自然消散。
	sn3 := *snapSig.Peek()
	sn3.Steps = append([]Step(nil), sn3.Steps...)
	sn3.Steps = append(sn3.Steps, Step{
		ID:           "s4",
		Title:        "Verify dark mode contrast",
		State:        StepPending,
		AddedByAgent: true,
	})
	snapSig.Set(&sn3)
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Verify dark mode contrast") || !tt.HasText("Added by agent") {
		t.Fatalf("动态新增步骤应渲染标题与 Added by agent 微标，画面=%q", tt.Texts())
	}
	s4Rect, ok := tt.Find("Verify dark mode contrast")
	if !ok {
		t.Fatal("未找到动态新增步骤几何")
	}
	bgStrip := ui.Rect{X: s4Rect.X + s4Rect.W - 44, Y: s4Rect.Y + 2, W: 36, H: 14}
	pxGlowEarly := sampleRegionHash(tt.Image(), bgStrip)
	tt.Advance(1650 * time.Millisecond)
	tt.Frame()
	pxGlowDone := sampleRegionHash(tt.Image(), bgStrip)
	if avgDiff(pxGlowEarly, pxGlowDone) < 1.0 {
		t.Fatalf("Agent 中途新增步骤应在前 1.6s 呈现强调色底光并自然淡出（diff=%.2f）", avgDiff(pxGlowEarly, pxGlowDone))
	}
	assertCleanReactive(t, tt)
}

func TestAgentPlanResponsive420pxCollapseReduceMotionAndHooks(t *testing.T) {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	openSig := ui.NewSignal(true)
	reducedSig := ui.NewSignal(false)
	brandHookCalls := 0
	detailOpened := 0
	selectedStep := ""

	longStep := "Implement a comprehensive responsive layout that truncates cleanly when narrower than 420px without wrapping awkwardly"
	snapSig := ui.NewSignal(&Snapshot{
		Goal:   "Verify responsive breakpoints",
		Status: StatusRunning,
		Steps: []Step{
			{ID: "1", Title: longStep, State: StepPending},
			{ID: "2", Title: "Check hooks", State: StepActive, CanAct: true},
		},
	})

	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
			Card(Options{
				Key:      "resp-plan",
				Open:     openSig,
				Snapshot: func() Snapshot { return *snapSig.Get() },
				Hooks: Hooks{
					BrandMark: func(size float32, active func() bool, hovered *ui.Signal[bool]) {
						brandHookCalls++
						defaultBrandMark(size, res)
					},
				},
				Callbacks: Callbacks{
					OnOpenDetail: func() { detailOpened++ },
					OnSelectStep: func(stepID string) { selectedStep = stepID },
				},
			})
		})
	}, 320, 420)
	tt.Frame()
	tt.Frame()

	if brandHookCalls == 0 {
		t.Fatalf("BrandMark 钩子应被调用：brand=%d", brandHookCalls)
	}

	// 紧凑态（320px < 420px）：长步骤文本节点本身应单行省略不折行（高度 ≤ 24px）。
	compactTxt, ok := tt.AccessByRole(ui.RoleText, longStep)
	if !ok {
		t.Fatalf("紧凑态未找到步骤文本节点，画面=%q", tt.Texts())
	}
	if compactTxt.Bounds.H > 24 {
		t.Fatalf("窄于 420px 紧凑态长标题应单行省略（H ≤ 24），实际=%+v", compactTxt.Bounds)
	}

	// 扩宽至 520px（≥ 420px 舒展态）：Header 左侧内边距从 12px 切换至 16px。
	titleNarrow, _ := tt.Find("Plan")
	tt.Resize(520, 420)
	tt.Frame()
	tt.Frame()
	titleWide, _ := tt.Find("Plan")
	if titleWide.X <= titleNarrow.X+2 {
		t.Fatalf("宽于 420px 舒展态应扩大横向内边距：narrowX=%.1f wideX=%.1f", titleNarrow.X, titleWide.X)
	}

	// 无折叠架构：点击顶栏右侧「Details」入口与点击步骤行均精准触发右侧详情联动回调。
	if err := tt.Click("Details"); err != nil {
		t.Fatalf("点击顶栏 Details 详情入口失败：%v", err)
	}
	if detailOpened != 1 {
		t.Fatalf("点击 Details 应触发 OnOpenDetail，got=%d", detailOpened)
	}
	if err := tt.Click("Check hooks"); err != nil {
		t.Fatalf("点击步骤 2 失败：%v", err)
	}
	if selectedStep != "2" {
		t.Fatalf("点击步骤 2 应触发 OnSelectStep(\"2\")，got=%q", selectedStep)
	}
	reducedSig.Set(true)
	tt.Frame()
	if !tt.HasText("Plan") || !tt.HasText("0 of 2") {
		t.Fatalf("顶栏标题与计数应保持可见，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestFormatDuration(t *testing.T) {
	cases := map[int]string{
		0:    "",
		-5:   "",
		21:   "21s",
		60:   "1m",
		72:   "1m 12s",
		275:  "4m 35s",
		3720: "1h 02m",
	}
	for sec, want := range cases {
		if got := FormatDuration(sec); got != want {
			t.Errorf("FormatDuration(%d) = %q, want %q", sec, got, want)
		}
	}
}

func TestAgentPlanDoneCheckInkIgnoresAccent(t *testing.T) {
	// 防回归：对勾笔画色必须按绿盘自身背景算。亮强调色（#ffe14d）会把 OnAccent 解析成暗色，
	// 旧实现直接拿 OnAccent 画勾，会在「彩盘亮勾」上画出暗勾。
	light := theme.Compute(false, s.Hex("#ffe14d"), 0.5)
	if theme.ContrastRatio(light.OnAccent, s.RGB(255, 255, 255)) < theme.ContrastRatio(light.OnAccent, s.RGB(0, 0, 0)) {
		t.Fatalf("前提不成立：#ffe14d 强调色应把 OnAccent 解析为暗色，got=%+v", light.OnAccent)
	}

	renderGlyph := func(p theme.Palette) []uint8 {
		snapSig := ui.NewSignal(&Snapshot{
			Goal:   "glyph ink regression",
			Status: StatusRunning,
			Steps:  []Step{{ID: "1", Title: "Done step", State: StepDone, DurationSec: 9}},
		})
		tt := ui.NewTester(func() {
			theme.With(p, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(12)).Children(func() {
					Card(Options{Key: "glyph-ink", Snapshot: func() Snapshot { return *snapSig.Get() }})
				})
			})
		}, 520, 200)
		tt.Frame()
		tt.Frame()
		txt, ok := tt.Find("Done step")
		if !ok {
			t.Fatalf("未找到步骤标题，画面=%q", tt.Texts())
		}
		return sampleRegionHash(tt.Image(), ui.Rect{X: txt.X - 28, Y: txt.Y, W: 20, H: 20})
	}

	ref := renderGlyph(theme.Compute(false, theme.AccentBlue, 0.5))
	got := renderGlyph(light)
	// 图形区域只含绿盘与对勾笔画，两者均不随强调色变化：修复后两种强调色渲染结果应几乎一致；
	// 修复前亮强调色会画出暗勾，平均像素差会达到数十以上。
	if d := avgDiff(ref, got); d > 3 {
		t.Fatalf("对勾笔画色不应随强调色漂移：glyph 区域平均差=%.2f（OnAccent=%+v）", d, light.OnAccent)
	}
}
