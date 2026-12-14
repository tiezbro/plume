// panel_maximize_identity_test.go 验证放大、还原的面板与顶栏句柄稳定、正文实时居中跟随以及大软换行代码局部防重排。
package frame

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// TestPanelMaximizeKeepsShellAndHeader 通过原面板构建入口核查放大与还原边界的句柄稳定性。
func TestPanelMaximizeKeepsShellAndHeader(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "audit-maximize",
		Prefs:     state.Preferences{PanelWidth: 460},
		Sessions:  []session.Summary{{ID: "audit-maximize", Title: "合成放大核验"}},
	}
	h := &Host{PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})

	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	sig := ui.NewSignal(pal)
	maxP := ui.NewSignal(float32(0))
	width := ui.NewSignal(float32(460))
	tester := ui.NewTester(func() {
		theme.Bind(sig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(36)).Children(func() {
				ui.Box().Style(s.Grow(1))
				BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{PanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get, LeftPad: func() float32 { return 10 }, RightPad: func() float32 { return 42 }})
			})
			ui.Row().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
				BuildPanelLive(a, h, PanelLiveLayout{InnerPanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get, InCardHeader: false, ToggleRightPad: func() float32 { return 42 }})
			})
		})
	}, 1280, 760)
	defer tester.Close()
	defer assertP6ReactiveClean(t, tester)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	shell0, add0 := ctrl.PanelHandle(), ctrl.AddBtnHandle()
	if !shell0.Valid() || !add0.Valid() {
		t.Fatal("初始句柄无效")
	}
	SetPanelMaximized(a, h, true)
	for i := 1; i <= 20; i++ {
		maxP.Set(float32(i) / 20)
		width.Set(460 + (1280-460)*float32(i)/20)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != shell0 || ctrl.AddBtnHandle() != add0 {
			t.Errorf("放大进度 %.2f 重建 panel-shell=%v 顶栏加号=%v，旧句柄 valid=%v/%v", float32(i)/20, ctrl.PanelHandle() != shell0, ctrl.AddBtnHandle() != add0, shell0.Valid(), add0.Valid())
		}
	}
	shell1, add1 := ctrl.PanelHandle(), ctrl.AddBtnHandle()
	SetPanelMaximized(a, h, false)
	tester.Frame()
	if ctrl.PanelHandle() != shell1 || ctrl.AddBtnHandle() != add1 {
		t.Errorf("还原首帧重建 panel-shell=%v 顶栏加号=%v，旧句柄 valid=%v/%v", ctrl.PanelHandle() != shell1, ctrl.AddBtnHandle() != add1, shell1.Valid(), add1.Valid())
	}
}

// TestPanelMaximizeSmoothlyReflowsMarkdownWithoutRebuild 验证 Markdown 预览在全屏展开与折叠还原期间
// 实时跟随面板宽度平滑排布，不发生右侧裁切也不重建面板外壳。
func TestPanelMaximizeSmoothlyReflowsMarkdownWithoutRebuild(t *testing.T) {
	paragraph := strings.Repeat("面板过渡期间的长段落用于观察折行高度。", 20)
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "audit-reflow.md")
	if err := os.WriteFile(mdPath, []byte(paragraph), 0o600); err != nil {
		t.Fatal(err)
	}

	uiQueue := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Dispatch: func(fn func()) { uiQueue <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		RT:        rt,
		DataDir:   dir,
		CurrentID: "audit-reflow",
		Prefs:     state.Preferences{PanelWidth: 460},
		Sessions:  []session.Summary{{ID: "audit-reflow", Title: "合成折行"}},
	}
	h := &Host{
		Preview: &preview.Host{
			ReplyMarkdownTheme: func(theme.Palette) *markdown.Theme { return markdown.DefaultTheme(ui.Current().Theme()) },
		},
		PopoutPanelTab: func(int) {},
	}
	ctrl := NewController(a, h)
	preview.OpenFilePreview(a, h.Preview, mdPath)

	sig := ui.NewSignal(kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5))
	maxP := ui.NewSignal(float32(0))
	width := ui.NewMemo(func() float32 { return 460 + 800*maxP.Get() })
	tester := ui.NewTester(func() {
		theme.Bind(sig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			BuildPanelLive(a, h, PanelLiveLayout{InnerPanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get})
		})
	}, 1280, 760)
	defer tester.Close()
	defer assertP6ReactiveClean(t, tester)
	tester.SetLocale("zh-Hans")

	var initial ui.Rect
	drainPerfUIQueueUntil(t, uiQueue, tester, "等待 Markdown 段落渲染", func() bool {
		r, ok := tester.Find(paragraph)
		if ok {
			initial = r
		}
		return ok
	})
	initialShell := ctrl.PanelHandle()

	prevW := initial.W
	SetPanelMaximized(a, h, true)
	for i := 1; i <= 10; i++ {
		maxP.Set(float32(i) / 10)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell {
			t.Fatalf("展开 p=%.1f 重建了 panel-shell", float32(i)/10)
		}
		shellRect := ctrl.PanelHandle().Bounds()
		r, ok := tester.Find(paragraph)
		if !ok {
			t.Fatalf("展开 p=%.1f 缺少 Markdown 段落", float32(i)/10)
		}
		if r.W <= prevW {
			t.Errorf("展开 p=%.1f 段落宽度应随面板单调增大：prev=%.1f cur=%.1f", float32(i)/10, prevW, r.W)
		}
		if r.X+r.W > shellRect.X+shellRect.W+1 {
			t.Errorf("展开 p=%.1f 段落越出面板右缘：para=%+v shell=%+v", float32(i)/10, r, shellRect)
		}
		prevW = r.W
	}

	tester.Frame()
	SetPanelMaximized(a, h, false)
	for i := 9; i >= 0; i-- {
		maxP.Set(float32(i) / 10)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell {
			t.Fatalf("折叠 p=%.1f 重建了 panel-shell", float32(i)/10)
		}
		shellRect := ctrl.PanelHandle().Bounds()
		r, ok := tester.Find(paragraph)
		if !ok {
			t.Fatalf("折叠 p=%.1f 缺少 Markdown 段落", float32(i)/10)
		}
		if r.W >= prevW {
			t.Errorf("折叠 p=%.1f 段落宽度应随面板单调收缩：prev=%.1f cur=%.1f", float32(i)/10, prevW, r.W)
		}
		if r.X+r.W > shellRect.X+shellRect.W+1 {
			t.Errorf("折叠 p=%.1f 段落越出面板右缘：para=%+v shell=%+v", float32(i)/10, r, shellRect)
		}
		prevW = r.W
	}
}

// TestPanelMaximizeFreezesLargeSoftWrapCodeEditorOnly 验证两万行软换行代码预览在全屏展开与折叠过渡中
// 仅局部冻结内层编辑器宽度以维持高帧率，同时预览顶栏实时跟随面板边界不被裁切，落停后一次性重排到位。
func TestPanelMaximizeFreezesLargeSoftWrapCodeEditorOnly(t *testing.T) {
	code := buildLargeGoSource(20000)
	dir := t.TempDir()
	codePath := filepath.Join(dir, "huge_20k_max.go")
	if err := os.WriteFile(codePath, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}

	uiQueue := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Dispatch: func(fn func()) { uiQueue <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		RT:        rt,
		DataDir:   dir,
		CurrentID: "audit-20k-max",
		Prefs:     state.Preferences{PanelWidth: 500},
		Sessions:  []session.Summary{{ID: "audit-20k-max", Title: "大代码全屏平滑"}},
	}
	h := &Host{Preview: &preview.Host{}, PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	preview.OpenFilePreview(a, h.Preview, codePath)

	sig := ui.NewSignal(kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5))
	maxP := ui.NewSignal(float32(0))
	width := ui.NewMemo(func() float32 { return 500 + 760*maxP.Get() })
	tester := ui.NewTester(func() {
		theme.Bind(sig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			BuildPanelLive(a, h, PanelLiveLayout{InnerPanelW: width.Get, PanelProgress: func() float32 { return 1 }, MaxProgress: maxP.Get})
		})
	}, 1280, 760)
	defer tester.Close()
	defer assertP6ReactiveClean(t, tester)
	tester.SetLocale("zh-Hans")

	drainPerfUIQueueUntil(t, uiQueue, tester, "等待两万行代码预览加载", func() bool {
		r, ok := findCodeEditorRectMaybe(tester)
		return ok && r.W >= 450
	})
	tester.Frame()
	initialShell := ctrl.PanelHandle()
	beforeW := findCodeEditorRect(t, tester).W
	assertHeaderPinned := func(stage string, p float32) {
		t.Helper()
		shellRect := ctrl.PanelHandle().Bounds()
		reloadRect, ok := tester.Find("刷新文件预览")
		if !ok {
			t.Fatalf("%s p=%.1f 找不到预览顶栏刷新按钮", stage, p)
		}
		rightEdge := reloadRect.X + reloadRect.W
		if rightEdge > shellRect.X+shellRect.W+1 || shellRect.X+shellRect.W-rightEdge > 40 {
			t.Fatalf("%s p=%.1f 预览顶栏右侧按钮未贴紧面板右缘：btn=%+v shell=%+v", stage, p, reloadRect, shellRect)
		}
	}

	SetPanelMaximized(a, h, true)
	startExpand := time.Now()
	for i := 1; i < 10; i++ {
		maxP.Set(float32(i) / 10)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell {
			t.Fatalf("展开中段 p=%.1f 重建了 panel-shell", float32(i)/10)
		}
		assertHeaderPinned("展开中段", float32(i)/10)
		curW := findCodeEditorRect(t, tester).W
		if curW < beforeW-2 || curW > beforeW+2 {
			t.Fatalf("展开中段 p=%.1f 两万行软换行编辑器应保持局部冻结 %.1f，实际=%.1f", float32(i)/10, beforeW, curW)
		}
	}
	expandDur := time.Since(startExpand)

	maxP.Set(1)
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Frame()
	fullW := findCodeEditorRect(t, tester).W
	if fullW < beforeW+600 {
		t.Fatalf("全屏落停后编辑器应解除冻结并重排至全宽，before=%.1f full=%.1f", beforeW, fullW)
	}

	SetPanelMaximized(a, h, false)
	startRestore := time.Now()
	for i := 9; i >= 1; i-- {
		maxP.Set(float32(i) / 10)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell {
			t.Fatalf("折叠中段 p=%.1f 重建了 panel-shell", float32(i)/10)
		}
		assertHeaderPinned("折叠中段", float32(i)/10)
		// 缩窄途中外层 clip (Overflow(Clip)) 会裁切无障碍可见宽，此处确认可见宽不超过面板宽且不重建。
		shellW := ctrl.PanelHandle().Bounds().W
		if curW := findCodeEditorRect(t, tester).W; curW > shellW+1 {
			t.Fatalf("折叠中段 p=%.1f 编辑器可见宽越出面板：cur=%.1f shell=%.1f", float32(i)/10, curW, shellW)
		}
	}
	restoreDur := time.Since(startRestore)

	maxP.Set(0)
	tester.Advance(16 * time.Millisecond)
	tester.Frame()
	tester.Frame()
	restoredW := findCodeEditorRect(t, tester).W
	if restoredW < beforeW-2 || restoredW > beforeW+2 {
		t.Fatalf("折叠落停后编辑器应恢复初始宽 %.1f，实际=%.1f", beforeW, restoredW)
	}
	t.Logf("20k SoftWrap maximize expand(9f)=%v (%.2fms/f), restore(9f)=%v (%.2fms/f)",
		expandDur, float64(expandDur.Microseconds())/9000.0,
		restoreDur, float64(restoreDur.Microseconds())/9000.0)
}

// TestPanelMaximizeAndRestoreKeepsStartPaneCentered 验证开始页在全屏展开与折叠还原的每个中间帧始终实时居中、
// 不偏左也不被裁出右边缘，且落停瞬间不发生大幅水平跳变。
func TestPanelMaximizeAndRestoreKeepsStartPaneCentered(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "audit-start-center",
		Prefs:     state.Preferences{PanelWidth: 594},
		Sessions:  []session.Summary{{ID: "audit-start-center", Title: "开始页展开居中回归"}},
	}
	h := &Host{PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})

	sig := ui.NewSignal(kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5))
	maxP := ui.NewSignal(float32(0))
	const (
		winW    float32 = 1200
		normalW float32 = 594
	)
	width := ui.NewMemo(func() float32 {
		return normalW + (winW-normalW)*maxP.Get()
	})
	tester := ui.NewTester(func() {
		theme.Bind(sig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			BuildPanelLive(a, h, PanelLiveLayout{
				InnerPanelW:   width.Get,
				PanelProgress: func() float32 { return 1 },
				MaxProgress:   maxP.Get,
			})
		})
	}, winW, 760)
	defer tester.Close()
	defer assertP6ReactiveClean(t, tester)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	assertCentered := func(stage string) float32 {
		t.Helper()
		shellRect := ctrl.PanelHandle().Bounds()
		if shellRect.W <= 0 {
			t.Fatalf("%s: panel-shell 宽度异常 %+v", stage, shellRect)
		}
		searchRect, ok := tester.Find("搜索或输入网址")
		if !ok {
			t.Fatalf("%s: 找不到开始页搜索框", stage)
		}
		custRect := ctrl.startPane.CustomizeBtnHandle.Bounds()
		if custRect.W <= 0 {
			t.Fatalf("%s: 找不到开始页自定义按钮 %+v", stage, custRect)
		}
		// 搜索框与右侧自定义按钮整体应落在 panel-shell 可视范围内，不能被右缘裁切。
		if searchRect.X < shellRect.X || custRect.X+custRect.W > shellRect.X+shellRect.W+1 {
			t.Fatalf("%s: 开始页内容越出面板边界 shell=%+v search=%+v cust=%+v", stage, shellRect, searchRect, custRect)
		}
		// 开始页内列最大宽 480、左右内边距各 16（净宽 448），右端自定义按钮右缘应始终对齐面板中线 + 224。
		custRight := custRect.X + custRect.W
		shellCenter := shellRect.X + shellRect.W/2
		wantCustRight := shellCenter + 224
		if diff := custRight - wantCustRight; diff < -2 || diff > 2 {
			t.Fatalf("%s: 开始页未在面板中居中 custRight=%.1f want=%.1f diff=%.1f shell=%+v search=%+v cust=%+v",
				stage, custRight, wantCustRight, diff, shellRect, searchRect, custRect)
		}
		return custRight
	}

	initialShell := ctrl.PanelHandle()
	initialQuery := ctrl.startPane.QueryHandle
	assertCentered("初始分栏态")

	// 全屏展开全过程（0.1 -> 1.0）。
	SetPanelMaximized(a, h, true)
	for i := 1; i <= 10; i++ {
		p := float32(i) / 10
		maxP.Set(p)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell || ctrl.startPane.QueryHandle != initialQuery {
			t.Fatalf("展开过程 p=%.1f 重建了 panel-shell 或开始页搜索框", p)
		}
		assertCentered("展开过程")
	}
	// 全屏稳态更新 panelLastBodyW 后再折叠还原（0.9 -> 0.0）。
	tester.Frame()
	SetPanelMaximized(a, h, false)
	for i := 9; i >= 0; i-- {
		p := float32(i) / 10
		maxP.Set(p)
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell || ctrl.startPane.QueryHandle != initialQuery {
			t.Fatalf("折叠过程 p=%.1f 重建了 panel-shell 或开始页搜索框", p)
		}
		assertCentered("折叠过程")
	}
}
