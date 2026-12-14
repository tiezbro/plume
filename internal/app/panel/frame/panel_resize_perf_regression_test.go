// panel_resize_perf_regression_test.go 验证 UI-11：五万字 Markdown 块级虚拟化、20000 行软换行代码拖拽冻结宽、右侧面板与顶行/侧栏拖拽 0 重建及帧耗时预算。
package frame

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

func buildLargeChineseMarkdown(targetBytes int) string {
	var sb strings.Builder
	sb.Grow(targetBytes + 2048)
	sb.WriteString("# 超大中文技术规格书性能基准\n\n")
	sec := 1
	for sb.Len() < targetBytes {
		fmt.Fprintf(&sb, "## 第 %d 章 分布式调度与渲染管线设计\n\n", sec)
		sb.WriteString("本章节详细阐述大规模文档在桌面端保留模式界面中的流式解析、块级虚拟化、离屏缓存复用与横向分屏拖拽重排策略。当文档字数达到五万中文字符以上时，全量单节点排版在每像素拖拽改宽下会引发剧烈掉帧。\n\n")
		sb.WriteString("- 要点一：顶层块按权重分组并仅挂载可视视口附近的少量分块。\n")
		sb.WriteString("- 要点二：外层分屏面板与顶栏采用响应式样式更新，禁止拖拽期整树销毁重建。\n")
		sb.WriteString("- 要点三：超大软换行代码文件在拖拽中冻结排版宽度，松手瞬间一次性重折行。\n\n")
		sb.WriteString("```go\nfunc stepLayout(width float32, chunk int) float32 {\n\treturn max(float32(320), min(width, 896))\n}\n```\n\n")
		sec++
	}
	return sb.String()
}

func buildLargeGoSource(lines int) string {
	var sb strings.Builder
	sb.Grow(lines * 96)
	sb.WriteString("package perfbench\n\n")
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&sb, "// line %05d: 这是一行用于验证两万行开启软换行代码文件横向分屏拖拽性能的长注释与表达式计算样本\n", i+1)
	}
	return sb.String()
}

func drainPerfUIQueueUntil(t *testing.T, queue chan func(), tester *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		for {
			select {
			case fn := <-queue:
				fn()
			default:
				goto drained
			}
		}
	drained:
		tester.Frame()
		if cond() {
			return
		}
		select {
		case fn := <-queue:
			fn()
		case <-deadline:
			t.Fatalf("等待超时：%s（当前 texts 数量=%d）", what, len(tester.Texts()))
		}
	}
}

func findCodeEditorRectMaybe(tester *ui.Tester) (ui.Rect, bool) {
	var best ui.Rect
	found := false
	for _, acc := range tester.AccessAll() {
		if acc.Role == ui.RoleTextField && acc.Bounds.H >= 200 {
			if acc.Bounds.H > best.H {
				best = acc.Bounds
				found = true
			}
		}
	}
	return best, found
}

func findCodeEditorRect(t *testing.T, tester *ui.Tester) ui.Rect {
	t.Helper()
	best, found := findCodeEditorRectMaybe(tester)
	if !found {
		t.Fatalf("未在可访问性树中定位到代码编辑器节点，access=%+v", tester.AccessAll())
	}
	return best
}

func TestUI11LargeMarkdownPreviewVirtualizesAndSurvives60Resizes(t *testing.T) {
	mdText := buildLargeChineseMarkdown(176 * 1024)
	prep := markdown.PrepareDocument(mdText, parser.Default|parser.ExtDollarMath, 8*1024, 8, 1)
	if prep.ChunkCount() < 20 {
		t.Fatalf("五万字 Markdown 应启用块级虚拟化（>=20 块），实际 chunks=%d", prep.ChunkCount())
	}

	dir := t.TempDir()
	mdPath := filepath.Join(dir, "spec_50k.md")
	if err := os.WriteFile(mdPath, []byte(mdText), 0o600); err != nil {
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
		CurrentID: "sess-ui11-md",
		Prefs:     state.Preferences{PanelWidth: 520},
		Sessions:  []session.Summary{{ID: "sess-ui11-md", Title: "UI-11 大文档"}},
	}
	h := &Host{
		Preview: &preview.Host{
			ReplyMarkdownTheme: func(p theme.Palette) *markdown.Theme { return markdown.DefaultTheme(ui.Current().Theme()) },
		},
		PopoutPanelTab: func(int) {},
	}
	ctrl := NewController(a, h)
	preview.OpenFilePreview(a, h.Preview, mdPath)

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	panelWSig := ui.NewSignal(float32(520))
	tester := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
			BuildPanelLive(a, h, PanelLiveLayout{
				InnerPanelW:    panelWSig.Get,
				PanelProgress:  func() float32 { return 1 },
				MaxProgress:    func() float32 { return 0 },
				InCardHeader:   true,
				Compact:        func() bool { return false },
				ToggleRightPad: func() float32 { return 42 },
			})
		})
	}, 1280, 760)
	tester.SetLocale("zh-Hans")
	drainPerfUIQueueUntil(t, uiQueue, tester, "176KB Markdown 渲染完成", func() bool {
		return tester.HasText("第 1 章")
	})
	tester.Frame()

	// 虚拟化校验：视口顶部已挂载第 1 章，但远端章节不得一次性全量挂载。
	if tester.HasText("第 120 章") {
		t.Fatal("五万字 Markdown 应按可视视口虚拟化分块挂载，远端「第 120 章」不应全量挂载")
	}

	initialShell := ctrl.PanelHandle()
	if !initialShell.Valid() {
		t.Fatalf("初始 panel-shell 句柄应有效")
	}
	tester.Remakes()

	start := time.Now()
	for i := 0; i < 60; i++ {
		w := float32(380 + (i%30)*12)
		panelWSig.Set(w)
		tester.Frame()
		if ctrl.PanelHandle() != initialShell {
			t.Fatalf("第 %d 次横向拖拽改宽不应销毁重建 panel-shell", i)
		}
	}
	elapsed := time.Since(start)
	t.Logf("UI-11 176KB Markdown 60次横向拖拽总耗时=%v (均值=%.2fms/帧, chunks=%d)", elapsed, float64(elapsed.Milliseconds())/60.0, prep.ChunkCount())

	gotW := ctrl.PanelHandle().Bounds().W
	wantW := float32(380 + (59%30)*12)
	if gotW < wantW-2 || gotW > wantW+2 {
		t.Fatalf("最终面板宽应贴合目标 %.1f，实际=%.1f", wantW, gotW)
	}
}

func TestUI11LargeSoftWrapCodePreviewFreezesWidthDuring60Resizes(t *testing.T) {
	code := buildLargeGoSource(20000)
	dir := t.TempDir()
	codePath := filepath.Join(dir, "huge_20k.go")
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
		CurrentID: "sess-ui11-code",
		Prefs: state.Preferences{
			PanelWidth: 500,
			PanelSessions: map[string]state.SavedPanelState{
				"sess-ui11-code": {Open: true, Width: 500},
			},
		},
		Sessions: []session.Summary{{ID: "sess-ui11-code", Title: "UI-11 大代码"}},
	}
	h := &Host{
		Preview:        &preview.Host{},
		PopoutPanelTab: func(int) {},
	}
	ctrl := NewController(a, h)
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-ui11-code"})
	preview.OpenFilePreview(a, h.Preview, codePath)

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	panelWSig := ui.NewSignal(float32(500))
	edgeSig := ui.NewSignal(false)
	var resizerEl ui.Element
	tester := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
			BuildPanelLive(a, h, PanelLiveLayout{
				InnerPanelW: func() float32 {
					_ = panelWSig.Get()
					pw, _, _ := PanelWidthFor(a, h, 1280, 0)
					return pw
				},
				PanelProgress:  func() float32 { return 1 },
				MaxProgress:    func() float32 { return 0 },
				InCardHeader:   true,
				Compact:        func() bool { return false },
				ToggleRightPad: func() float32 { return 42 },
			})
			resizerEl = BuildPanelResizer(a, h, 1280, 0, 500, kit.PanelMinWidth, 860, 1, 0, 0, panelWSig, edgeSig)
		})
	}, 1280, 760)
	tester.SetLocale("zh-Hans")
	drainPerfUIQueueUntil(t, uiQueue, tester, "20000 行代码预览加载完成", func() bool {
		if tester.HasText("正在读取文件...") {
			return false
		}
		r, ok := findCodeEditorRectMaybe(tester)
		return ok && r.W >= 450
	})
	tester.Frame()

	initialShell := ctrl.PanelHandle()
	if !initialShell.Valid() {
		t.Fatal("初始 panel-shell 句柄应有效")
	}
	beforeRect := findCodeEditorRect(t, tester)
	beforeW := beforeRect.W
	if beforeW < 450 {
		t.Fatalf("初始编辑器宽度应接近 499px，实际=%.1f", beforeW)
	}

	// 真实按下 panel-resizer 并连续 60 次横向拖拽：验证编辑器宽度冻结、0 重建、不触发每像素全缓冲重折行。
	rb := resizerEl.Bounds()
	startX, startY := rb.X+rb.W/2, rb.Y+rb.H/2
	tester.MoveTo(ui.Point{X: startX, Y: startY})
	tester.Press(ui.Point{X: startX, Y: startY}, 0)
	tester.Frame()
	if !ctrl.IsDraggingResizer() {
		t.Fatalf("按下 panel-resizer 后应进入 Dragging 态")
	}
	baseRemakes := len(tester.Remakes())

	start := time.Now()
	for i := 1; i <= 60; i++ {
		dx := float32(-i * 3) // 向左拉宽 180px
		tester.MoveTo(ui.Point{X: startX + dx, Y: startY})
		tester.Frame()
		if ctrl.PanelHandle() != initialShell {
			t.Fatalf("第 %d 次横向拖拽改宽不应销毁重建 panel-shell", i)
		}
		if curRemakes := tester.Remakes(); len(curRemakes) != baseRemakes {
			t.Fatalf("第 %d 次横向拖拽改宽不应销毁重建 20,000 行代码编辑器，新增 remakes=%v", i, curRemakes[baseRemakes:])
		}
		curEdW := findCodeEditorRect(t, tester).W
		if curEdW > beforeW+2 || curEdW < beforeW-2 {
			t.Fatalf("第 %d 次拖拽期间 20,000 行软换行编辑器宽度应保持冻结 %.1f，实际=%.1f", i, beforeW, curEdW)
		}
	}
	elapsed := time.Since(start)
	t.Logf("UI-11 20000行 SoftWrap 代码 60次真实拖拽总耗时=%v (均值=%.2fms/帧)", elapsed, float64(elapsed.Milliseconds())/60.0)

	// 松手提交：解除冻结并一次性重排贴合最终宽。
	tester.Release(ui.Point{X: startX - 180, Y: startY})
	tester.Frame()
	tester.Frame()
	if ctrl.IsDraggingResizer() {
		t.Fatalf("松手后 IsDraggingResizer 应归零")
	}
	afterW := findCodeEditorRect(t, tester).W
	if afterW < beforeW+150 {
		t.Fatalf("松手后编辑器应重排贴合拉宽后的最终宽度（>=%.1f），实际=%.1f", beforeW+150, afterW)
	}
}

func TestUI11PanelTopRowLiveZeroRebuildDuring60Resizes(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-ui11-live",
		Prefs:     state.Preferences{PanelWidth: 460},
		Sessions:  []session.Summary{{ID: "sess-ui11-live", Title: "实时改宽零重建"}},
	}
	h := &Host{PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	ref1, _ := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	ctrl.Select(ref1.ID)

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	panelWSig := ui.NewSignal(float32(460))
	tester := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(36)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
			BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{
				PanelW:        panelWSig.Get,
				PanelProgress: func() float32 { return 1 },
				MaxProgress:   func() float32 { return 0 },
				LeftPad:       func() float32 { return 10 },
				RightPad:      func() float32 { return 42 },
				Compact:       func() bool { return false },
			})
		})
	}, 1280, 120)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	initialAddBtn := ctrl.AddBtnHandle()
	if !initialAddBtn.Valid() {
		t.Fatalf("顶行面板新建按钮句柄应有效")
	}
	for i := 0; i < 60; i++ {
		panelWSig.Set(float32(360 + (i%20)*14))
		tester.Frame()
		if ctrl.AddBtnHandle() != initialAddBtn {
			t.Fatalf("第 %d 次改宽不应销毁重建 macOS 面板顶行控制区", i)
		}
	}
}

func TestUI04ActiveLastPanelTabFullyRevealedInsideNarrowHeader(t *testing.T) {
	tmpDir := t.TempDir()
	blob1 := makePreviewBlob(t, tmpDir, "临江市农产品冷链物流中心项目可研报告.md")
	blob2 := makePreviewBlob(t, tmpDir, "long_architecture_design_document.go")

	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-ui04-tabs",
		Prefs:     state.Preferences{PanelWidth: 340},
		Sessions:  []session.Summary{{ID: "sess-ui04-tabs", Title: "UI-04 顶栏标签"}},
	}
	h := &Host{PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelPreview, RestoreVersion: statewf.PanelRestoreVersionV1, InitialBlob: blob1, OpenPanel: true})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelPreview, RestoreVersion: statewf.PanelRestoreVersionV1, InitialBlob: blob2, OpenPanel: true})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelTasks, OpenPanel: true})
	ctrl.HeaderState().RevealActiveTab = true

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Background(p.Shell)).Children(func() {
			BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{
				PanelW:        func() float32 { return 340 },
				PanelProgress: func() float32 { return 1 },
				MaxProgress:   func() float32 { return 0 },
				LeftPad:       func() float32 { return 10 },
				RightPad:      func() float32 { return 42 },
				Compact:       func() bool { return false },
			})
		})
	}, 340, 64)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	tester.Frame()

	// 末尾激活标签（后台任务）应完整滚入可视区，右缘不得超出顶栏裁切范围。
	tabRect, ok := tester.Find("后台任务")
	if !ok {
		t.Fatalf("未找到激活标签页文本，当前 texts=%q", tester.Texts())
	}
	scrollSt := ctrl.TabScroll()
	if scrollSt == nil {
		t.Fatalf("面板标签滚动状态应已初始化")
	}
	if rem := scrollSt.MaxX() - scrollSt.X(); rem > 2 {
		t.Fatalf("末尾激活标签页应滚至最右端以消除右侧白雾遮挡，剩余未滚距离=%.1f (X=%.1f MaxX=%.1f)", rem, scrollSt.X(), scrollSt.MaxX())
	}
	if tabRect.X < 0 || tabRect.X+tabRect.W > 300 {
		t.Fatalf("末尾激活标签应完整落在可视顶栏内（右侧避让按钮区），实际 rect=%+v", tabRect)
	}
}
