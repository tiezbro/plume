package shell

import (
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	chatfilelink "plume/internal/app/chat/filelink"
	chatmd "plume/internal/app/chat/markdown"
	chattranscript "plume/internal/app/chat/transcript"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func TestMarkdownStreamAlignRevealPhraseRushAndFollowSpring(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "流式句感与跟底弹簧", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "你好"}}, Timestamp: now - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已收到。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	if h.app.Composer.Md.Reveal == nil {
		t.Fatal("buildTranscript 应配置 a.md.Reveal")
	}
	if h.app.Composer.Md.Reveal.Phrase != 32*time.Millisecond {
		t.Fatalf("a.md.Reveal.Phrase = %v, want 32ms", h.app.Composer.Md.Reveal.Phrase)
	}
	if h.app.Composer.Md.Reveal.Rush != 120*time.Millisecond {
		t.Fatalf("a.md.Reveal.Rush = %v, want 120ms", h.app.Composer.Md.Reveal.Rush)
	}
	if !h.app.Composer.Md.Reveal.Direct || !h.app.Composer.Md.Reveal.CompleteTail {
		t.Fatalf("a.md.Reveal 应启用 Direct 与 CompleteTail：%+v", *h.app.Composer.Md.Reveal)
	}

	v := h.app.CurrentView()
	fa := v.FollowFlow.Anim
	if fa.Duration == 0 && fa.Spring == (ui.SpringOptions{}) {
		t.Fatal("view.FollowFlow.Anim 不应为零值")
	}
	if fa.Duration != 0 {
		t.Fatalf("FollowAnimation 应使用临界阻尼弹簧而非定长曲线：Duration=%v", fa.Duration)
	}
	if fa.Spring.Bounce != 0 {
		t.Fatalf("FollowAnimation 应无过冲（Bounce=0），实际 Bounce=%v", fa.Spring.Bounce)
	}
	if fa.Spring.Duration < chattranscript.FollowDurMin || fa.Spring.Duration > chattranscript.FollowDurMax {
		t.Fatalf("FollowAnimation 自适应弹簧周期应在 [%v, %v]，实际 %v", chattranscript.FollowDurMin, chattranscript.FollowDurMax, fa.Spring.Duration)
	}

	// 流式正文和标题都使用字体的自然字距，避免中文标题挤压。
	thFn := h.app.Composer.Md.Theme
	if thFn == nil {
		t.Fatal("buildTranscript 应配置 a.md.Theme")
	}
	th := ui.Untrack(thFn)
	if th == nil {
		t.Fatal("a.md.Theme() 应返回非 nil 主题")
	}
	if th.LetterSpacing != 0 {
		t.Fatalf("replyMarkdownTheme.LetterSpacing = %v, want 0", th.LetterSpacing)
	}
	for i, heading := range th.Headings {
		if heading.LetterSpacing != 0 || heading.Top <= heading.Bottom {
			t.Fatalf("回复标题 H%d 字距或上下留白不符：%+v", i+1, heading)
		}
	}
	bubbleTh := chatmd.BubbleMarkdownTheme(&h.app.App, h.app.Composer.MdThemeKey.Palette)
	if bubbleTh.LetterSpacing != 0 {
		t.Fatalf("bubbleMarkdownTheme.LetterSpacing = %v, want 0", bubbleTh.LetterSpacing)
	}
}

func TestMarkdownStreamAlignTableLinksFileChipsAndClick(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	projDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(projDir); err == nil {
		projDir = resolved
	}
	goFile := filepath.Join(projDir, "demo.go")
	if err := os.WriteFile(goFile, []byte("package demo\n\nfunc line3() {}\nfunc line4() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)

	md := strings.Join([]string{
		"| 类型 | 目标 | 说明 |",
		"| --- | --- | --- |",
		"| 反引号文件 | `demo.go:3` | 应渲染文件芯片且可点击预览 |",
		"| 链接文件 | [源码文件](demo.go#L4) | 应带文件图标并跳至第 4 行 |",
		"| 外部链接 | [官方文档](https://example.com/plume) | 应通过 Services.OpenURL 打开 |",
	}, "\n")

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "表格文件芯片与外链", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查表格链接"}}, Timestamp: now - 4000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: md}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, s.ID, h.app.Projects[0].ID)
	h.applyUntil("加载表格链接会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	// 校验三个单元格内的链接都被 RenderCell 渲染成了真实的 RoleLink。
	findLink := func(substr string) ui.AccessInfo {
		t.Helper()
		for _, acc := range h.tester.AccessAll() {
			if acc.Role == ui.RoleLink && strings.Contains(acc.Name, substr) {
				return acc
			}
		}
		t.Fatalf("表格内未找到包含 %q 的 RoleLink，当前文本 %q", substr, h.tester.Texts())
		return ui.AccessInfo{}
	}
	// 会话加载完时后台索引可能尚未发布；用实际画出的图标判断就绪，保留下面的点击与外链断言。
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !h.tester.HasText("\uFFFC\u2060源码文件") {
		select {
		case <-tick.C:
			h.tester.Frame()
		case <-deadline.C:
			t.Fatalf("索引发布后表格文件芯片仍无图标：%q", h.tester.Texts())
		}
	}
	if !h.tester.HasText("demo.go:3") {
		t.Fatalf("表格内应完整渲染反引号文件签文本 demo.go:3，当前文本 %q", h.tester.Texts())
	}
	// 文件签按 Electron 样式拆分为文件名与淡化 tnum 行号两个相邻 RoleLink span，两者均须存在且可点击。
	codeFileLink := findLink("demo.go")
	_ = findLink(":3")
	mdFileLink := findLink("源码文件")
	extLink := findLink("官方文档")

	// Markdown 文件链接应带内嵌文件芯片图标（\uFFFC），外链不应带文件芯片图标。
	if !h.tester.HasText("\uFFFC\u2060源码文件") {
		t.Fatalf("表格内工作区文件链接应渲染文件芯片图标（\\uFFFC），实际文本=%q", h.tester.Texts())
	}
	if h.tester.HasText("\uFFFC\u2060官方文档") || strings.ContainsRune(extLink.Name, '\uFFFC') {
		t.Fatalf("外部链接不应渲染工作区文件图标，实际名称=%q", extLink.Name)
	}
	if obj, ok := h.app.Composer.Md.LinkIcon(chatfilelink.EncodeFileLinkDest(goFile, 3), 14); !ok || obj.Width <= 0 || obj.Draw == nil {
		t.Fatalf("工作区文件链接应生成有效文件芯片图标：ok=%v obj=%+v", ok, obj)
	}

	clickRect := func(r ui.Rect) {
		h.tester.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		h.settle()
	}

	// 1. 点击表格单元格中的反引号文件链接 `demo.go:3`，应打开右侧文件面板预览 demo.go。
	clickRect(codeFileLink.Bounds)
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("点击表格内反引号文件链接应打开右侧文件预览面板")
	}
	tab, ok := h.activePanelTab()
	if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(goFile) {
		t.Fatalf("点击 demo.go:3 后文件面板状态异常：%#v (ok=%v)", tab, ok)
	}

	// 2. 关闭面板后点击 Markdown 文件链接 [源码文件](demo.go#L4)，应重新打开 demo.go 预览。
	h.setPanelOpen(false)
	h.notifyAll()
	h.settle()
	mdFileLink = findLink("源码文件")
	clickRect(mdFileLink.Bounds)
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("点击表格内 Markdown 文件链接应打开右侧文件预览面板")
	}
	tab, ok = h.activePanelTab()
	if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(goFile) {
		t.Fatalf("点击 源码文件 后文件面板状态异常：%#v (ok=%v)", tab, ok)
	}

	// 3. 点击表格内外部链接，应通过 Services.OpenURL 记录到 OpenedURLs。
	extLink = findLink("官方文档")
	clickRect(extLink.Bounds)
	opened := h.tester.OpenedURLs()
	if len(opened) != 1 || opened[0] != "https://example.com/plume" {
		t.Fatalf("点击表格外链应调用 OpenURL(\"https://example.com/plume\")，实际 %v", opened)
	}
}

func TestMarkdownStreamAlignTableCustomHScrollAndStreamingGrowth(t *testing.T) {
	t.Run("overflow_custom_hscroll_drag_and_wrap_toggle", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		md := strings.Join([]string{
			"| 维度 | 旧实现路径 | 当前 MyGo 实现 | 补充说明 |",
			"| --- | --- | --- | --- |",
			"| 框内横滚 | `apps/desktop/src/renderer/markdown/MarkdownTable.tsx` | `chat_markdown.go` 底边自绘 4px/6px 细横滚滑块 | 溢出时悬停显露、支持直接拖拽横滚且与换行切换兼容 |",
			"| 行内渲染 | `parseInline` + `MarkdownLink` | `markdown.MeasureCell` + `markdown.RenderCell` | 表格单元格内保留加粗、代码、链接、文件芯片与流式淡入 |",
		}, "\n")

		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "宽表自绘横滚条", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "展示宽表"}}, Timestamp: now - 3000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: md}}, StopReason: llm.StopDone, Timestamp: now - 1000},
		})
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载宽表会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 2
		})
		h.settle()

		findTable := func() ui.AccessInfo {
			t.Helper()
			for _, acc := range h.tester.AccessAll() {
				if acc.Role == ui.RoleTable {
					return acc
				}
			}
			t.Fatal("未找到 RoleTable")
			return ui.AccessInfo{}
		}

		// 未悬停时先拍底部边缘像素快照，随后悬停表格推进动画，核实底边自绘横滚滑块确实显现。
		tblBefore := findTable()
		wrapLeft := tblBefore.Bounds.X
		bottomStripY := int(tblBefore.Bounds.Y + tblBefore.Bounds.H - 4)
		h.tester.MoveTo(ui.Point{X: 8, Y: 8})
		h.tester.Advance(250 * time.Millisecond)
		imgIdle := cloneRGBA(h.tester.Image())

		h.tester.MoveTo(ui.Point{X: wrapLeft + 48, Y: tblBefore.Bounds.Y + 18})
		h.tester.Advance(250 * time.Millisecond)
		imgHovered := cloneRGBA(h.tester.Image())

		diffPixels := 0
		for x := int(wrapLeft) + 4; x < int(wrapLeft)+180 && x < imgIdle.Bounds().Max.X; x++ {
			for y := bottomStripY - 2; y <= bottomStripY+3 && y < imgIdle.Bounds().Max.Y; y++ {
				if y < 0 || x < 0 {
					continue
				}
				if imgIdle.RGBAAt(x, y) != imgHovered.RGBAAt(x, y) {
					diffPixels++
				}
			}
		}
		if diffPixels == 0 {
			t.Fatalf("悬停横向溢出的表格后底边自绘横滚滑块未显露（y≈%d, x∈[%d,%d] 无像素变化）", bottomStripY, int(wrapLeft)+4, int(wrapLeft)+180)
		}

		// 直接拖拽底边横滚滑块向右移动，表格内容应向左滚动（首列表头未裁剪坐标 X 减小）。
		firstColBefore, ok := h.tester.Find("维度")
		if !ok {
			t.Fatal("未找到表头首列「维度」")
		}
		dragY := tblBefore.Bounds.Y + tblBefore.Bounds.H - 4
		dragStartX := wrapLeft + 24
		h.tester.MoveTo(ui.Point{X: dragStartX, Y: dragY})
		h.tester.Frame()
		h.tester.Press(ui.Point{X: dragStartX, Y: dragY}, 0)
		h.tester.MoveTo(ui.Point{X: dragStartX + 120, Y: dragY})
		h.tester.MoveTo(ui.Point{X: dragStartX + 180, Y: dragY})
		h.tester.Release(ui.Point{X: dragStartX + 180, Y: dragY})
		h.tester.Frame()

		firstColAfter, ok := h.tester.Find("维度")
		if !ok {
			t.Fatal("拖拽后未找到表头首列「维度」")
		}
		if firstColAfter.X >= firstColBefore.X-10 {
			t.Fatalf("拖拽底边自绘横滚滑块应水平滚动表格：beforeX=%.1f afterX=%.1f", firstColBefore.X, firstColAfter.X)
		}

		// idle 时按钮仍在无障碍树中且可聚焦，但视觉上隐藏；键盘聚焦后应重新显现。
		h.tester.MoveTo(ui.Point{X: 8, Y: 8})
		h.tester.Advance(250 * time.Millisecond)
		idleWrap, ok := h.tester.AccessNamed("自动换行")
		if !ok || !idleWrap.Focusable || idleWrap.Disabled {
			t.Fatalf("idle 表格的自动换行按钮应保持可达且可聚焦：ok=%v acc=%+v", ok, idleWrap)
		}
		idleImage := cloneRGBA(h.tester.Image())
		focusedWrap := false
		for range 40 {
			h.tester.Key(0, ui.KeyTab)
			h.tester.Frame()
			if acc, found := h.tester.AccessNamed("自动换行"); found && acc.Focused {
				focusedWrap = true
				break
			}
		}
		if !focusedWrap {
			t.Fatal("Tab 应能聚焦 idle 状态下隐藏的自动换行按钮")
		}
		focusedImage := h.tester.Image()
		focusPixels := 0
		for y := int(idleWrap.Bounds.Y) - 2; y < int(idleWrap.Bounds.Y+idleWrap.Bounds.H)+2 && y < focusedImage.Bounds().Max.Y; y++ {
			for x := int(idleWrap.Bounds.X) - 2; x < int(idleWrap.Bounds.X+idleWrap.Bounds.W)+2 && x < focusedImage.Bounds().Max.X; x++ {
				if x >= 0 && y >= 0 && idleImage.RGBAAt(x, y) != focusedImage.RGBAAt(x, y) {
					focusPixels++
				}
			}
		}
		if focusPixels == 0 {
			t.Fatal("键盘聚焦自动换行按钮后应恢复视觉显现")
		}

		// 悬停并切换自动换行 / 横向滚动应正常工作。
		h.tester.MoveTo(ui.Point{X: wrapLeft + 48, Y: tblBefore.Bounds.Y + 18})
		h.tester.Frame()
		if err := h.tester.Click("自动换行"); err != nil {
			t.Fatalf("点击自动换行按钮失败：%v", err)
		}
		h.settle()
		tblWrapped := findTable()
		if tblWrapped.Bounds.H <= tblBefore.Bounds.H+10 {
			t.Fatalf("切换自动换行后表格高度应增加：beforeH=%.1f wrappedH=%.1f", tblBefore.Bounds.H, tblWrapped.Bounds.H)
		}
		if err := h.tester.Click("横向滚动"); err != nil {
			t.Fatalf("点击横向滚动切回失败：%v", err)
		}
		h.settle()
		firstRestored, ok1 := h.tester.Find("维度")
		lastRestored, ok2 := h.tester.Find("补充说明")
		if !ok1 || !ok2 {
			t.Fatalf("切回横向滚动后未找到表头首末列：ok1=%v ok2=%v", ok1, ok2)
		}
		if restoredW := (lastRestored.X + lastRestored.W) - firstRestored.X; restoredW <= tblWrapped.Bounds.W+20 {
			t.Fatalf("切回横向滚动后表格应恢复溢出宽度：wrappedW=%.1f restoredW=%.1f", tblWrapped.Bounds.W, restoredW)
		}
	})

	t.Run("streaming_column_width_grows_smoothly", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "流式表格列宽缓动", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "给一张表"}}, Timestamp: now - 3000},
		})
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 1
		})
		h.settle()

		v := h.app.CurrentView()
		reply := h.app.turns.NewMessage(false, "", h.now())
		reply.Done = false
		reply.StartedAt = h.now()
		reply.FirstWordAt = h.now()
		reply.Text = "| 名称 | 数值 | 状态 |\n| --- | --- | --- |\n| A | 1 | ok |\n"
		v.Messages = append(v.Messages, reply)
		v.Cancel = func() {}
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.notifyAll()
		h.tester.Frame()
		// 推进让初始短表完全通过 streamPace 放出来并提交首帧布局。
		for range 20 {
			h.tester.Advance(33 * time.Millisecond)
		}

		firstColWidth := func() float32 {
			for _, acc := range h.tester.AccessAll() {
				if acc.Role == ui.RoleColumnHeader {
					return acc.Bounds.W
				}
			}
			return 0
		}
		initialW := firstColWidth()
		if initialW <= 0 {
			t.Fatalf("流式初始表格未渲染表头列，画面上是 %q", h.tester.Texts())
		}

		// 外栏 resize 直接落到新列宽，不能复用内容增长的 AnimateTo 中间帧。
		h.tester.Resize(760, 760)
		h.tester.Frame()
		resizedW := firstColWidth()
		if resizedW <= 0 || math.Abs(float64(resizedW-initialW)) < 1 {
			t.Fatalf("resize 后首列应按新的可用宽度重排：initialW=%.1f resizedW=%.1f", initialW, resizedW)
		}
		h.tester.Advance(16 * time.Millisecond)
		if nextW := firstColWidth(); math.Abs(float64(nextW-resizedW)) > 0.5 {
			t.Fatalf("resize 后列宽不应继续播放内容增长动画：first=%.1f next=%.1f", resizedW, nextW)
		}

		// 追加极宽的新行触发溢出与首列宽度增长，推进穿过 streamPace 放出该行，观察首列宽度平滑递增。
		reply.Text += "| 这是一段超过阅读栏一半宽度的非常长的第一列配置路径与流式表格列宽增长测试文案 | 这是一段非常长的第二列说明用来把整张表撑到超过阅读栏宽度 | 已完成并进入横滚态 |\n"
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		var samples []float32
		for range 30 {
			h.tester.Advance(16 * time.Millisecond)
			if w := firstColWidth(); w > 0 {
				samples = append(samples, w)
			}
		}

		reply.Done = true
		reply.FinishedAt = h.now()
		v.Cancel = nil
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.notifyAll()
		for range 30 {
			h.tester.Advance(33 * time.Millisecond)
		}
		finalW := firstColWidth()
		if finalW <= initialW+20 {
			t.Fatalf("流式追加宽行后首列宽度应明显增长：initialW=%.1f finalW=%.1f", initialW, finalW)
		}
		// 校验过渡过程中存在中间宽度帧（说明列宽通过 AnimateTo 平滑递增，而非单帧瞬跳）。
		hasIntermediate := false
		for _, w := range samples {
			if w > initialW+2 && w < finalW-2 {
				hasIntermediate = true
				break
			}
		}
		if !hasIntermediate {
			t.Fatalf("流式表格列宽增长应经过平滑过渡中间帧：initialW=%.1f finalW=%.1f samples=%v", initialW, finalW, samples)
		}
	})
}

func TestMarkdownStreamAlignStreamingCodeBlockGrowthCopyAndRun(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	// 拦截终端输出管道，验证点击「在终端运行」后确实向终端发送了完整命令。
	var sentMu sync.Mutex
	var sentBuf strings.Builder
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		r, w := io.Pipe()
		opts.Conn = &captureTermConn{
			r: r,
			w: w,
			onWrite: func(p []byte) {
				sentMu.Lock()
				sentBuf.Write(p)
				sentMu.Unlock()
			},
		}
		opts.ShellIntegration = false
		return terminal.New(opts)
	}

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "流式代码块缓动与交互", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "给一段 shell 命令"}}, Timestamp: now - 3000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 1
	})
	h.settle()

	v := h.app.CurrentView()
	reply := h.app.turns.NewMessage(false, "", h.now())
	reply.Done = false
	reply.StartedAt = h.now()
	reply.FirstWordAt = h.now()
	reply.Text = "```bash\necho hi  \n\n\n"
	v.Messages = append(v.Messages, reply)
	v.Cancel = func() {}
	reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
	h.notifyAll()
	for range 20 {
		h.tester.Advance(33 * time.Millisecond)
	}

	copyRect1, ok := h.tester.Find("复制代码")
	if !ok {
		t.Fatalf("流式未闭合代码块应立即提供复制按钮，画面上是 %q", h.tester.Texts())
	}
	runAccOpen, ok := h.tester.AccessNamed("在终端运行")
	if !ok {
		t.Fatalf("可执行的 shell 流式代码块应显示在终端运行按钮")
	}
	if runAccOpen.Disabled {
		t.Fatal("流式未闭合代码块期间「在终端运行」按钮仍应可点击")
	}
	// 流式阶段真实点击运行，终端只能收到点击瞬间的代码快照。
	if err := h.tester.Click("在终端运行"); err != nil {
		t.Fatalf("流式未闭合代码块点击运行失败：%v", err)
	}
	h.settle()
	sentMu.Lock()
	sentOpen := sentBuf.String()
	sentMu.Unlock()
	if strings.Contains(sentOpen, "streaming-code-block-width-growth-check-1234567890") || !strings.Contains(sentOpen, "echo hi") {
		t.Fatalf("流式阶段运行应使用点击瞬间快照，实际收到 %q", sentOpen)
	}
	// 未闭合阶段允许点击复制按钮并精确写入当前代码，去掉解析器的结构性终止换行。
	if err := h.tester.Click("复制代码"); err != nil {
		t.Fatalf("流式未闭合代码块点击复制失败：%v", err)
	}
	h.tester.Frame()
	if got := h.tester.Clipboard(); got != "echo hi  \n\n" {
		t.Fatalf("流式未闭合阶段复制代码异常，实际 %q", got)
	}
	findCopyBtn := func() (ui.Rect, bool) {
		acc, ok := h.tester.AccessByRole(ui.RoleButton, "复制代码")
		return acc.Bounds, ok
	}
	// 点击「在终端运行」打开右侧终端面板后，全宽代码块应随对话栏收窄并确立新的右缘基线。
	copyRectAfterPanel, ok := findCopyBtn()
	if !ok {
		t.Fatal("打开终端面板后找不到复制代码按钮")
	}
	if copyRectAfterPanel.X >= copyRect1.X-40 {
		t.Fatalf("打开右侧终端面板后全宽代码块应随对话栏收窄：unpaneledX=%.1f paneledX=%.1f", copyRect1.X, copyRectAfterPanel.X)
	}

	// 继续流式写入更长的一行，验证全宽代码块右缘保持稳定零跳动且不越过右侧面板左界。
	reply.Text += "echo 'streaming-code-block-width-growth-check-1234567890'"
	reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
	for range 12 {
		h.tester.Advance(16 * time.Millisecond)
	}
	copyRectLong, ok := findCopyBtn()
	if !ok {
		t.Fatal("流式追加长行后找不到复制代码按钮")
	}
	if math.Abs(float64(copyRectLong.X-copyRectAfterPanel.X)) > 1.0 {
		t.Fatalf("全宽代码块在流式追加长行时右缘应保持稳定零跳动：baseX=%.1f longX=%.1f", copyRectAfterPanel.X, copyRectLong.X)
	}
	if panelRect := h.panelRect(); panelRect.W > 0 && copyRectLong.X+copyRectLong.W > panelRect.X+1 {
		t.Fatalf("全宽代码块复制按钮不应越过右侧面板左边界：btnRight=%.1f panelLeft=%.1f", copyRectLong.X+copyRectLong.W, panelRect.X)
	}

	// 收口围栏并结束流式，等待淡入落定，校验围栏闭合前后代码块右缘零跳动。
	reply.Text += "\n```\n"
	reply.Done = true
	reply.FinishedAt = h.now()
	v.Cancel = nil
	reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
	h.notifyAll()
	for range 35 {
		h.tester.Advance(33 * time.Millisecond)
	}

	copyRectFinal, ok := findCopyBtn()
	if !ok {
		t.Fatal("流式结束后找不到复制代码按钮")
	}
	if math.Abs(float64(copyRectFinal.X-copyRectLong.X)) > 1.0 {
		t.Fatalf("围栏闭合收口前后代码块右缘应保持稳定零跳动：longX=%.1f finalX=%.1f (shortX=%.1f unpaneledStartX=%.1f)", copyRectLong.X, copyRectFinal.X, copyRectAfterPanel.X, copyRect1.X)
	}

	// 流式结束后「在终端运行」恢复可用，点击应打开终端面板并发送命令。
	runAccDone, ok := h.tester.AccessNamed("在终端运行")
	if !ok || runAccDone.Disabled {
		t.Fatalf("围栏闭合后「在终端运行」按钮应启用：ok=%v acc=%+v", ok, runAccDone)
	}
	if err := h.tester.Click("在终端运行"); err != nil {
		t.Fatalf("点击「在终端运行」失败：%v", err)
	}
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("点击「在终端运行」后应打开右侧终端面板")
	}
	readSent := func() string {
		sentMu.Lock()
		defer sentMu.Unlock()
		return sentBuf.String()
	}
	h.applyUntil("终端收到完整 shell 命令", func() bool {
		s := readSent()
		return strings.Contains(s, "echo hi") && strings.Contains(s, "streaming-code-block-width-growth-check-1234567890")
	})

	// 结束后复制按钮依然可用，且写入完整代码。
	if err := h.tester.Click("复制代码"); err != nil {
		t.Fatalf("流式结束后点击复制代码失败：%v", err)
	}
	h.tester.Frame()
	wantCopied := "echo hi  \n\n\necho 'streaming-code-block-width-growth-check-1234567890'"
	if got := h.tester.Clipboard(); got != wantCopied {
		t.Fatalf("流式结束后复制代码内容异常：got=%q want=%q", got, wantCopied)
	}
}

func TestMarkdownStreamAlignDetailsParsingAndCollapse(t *testing.T) {
	// 1. 核实 mygo markdown parser 对无空行单块与含空行拆分块的解析形态。
	singleDoc := parser.New(parser.Default)
	singleDoc.Set("<details>\n<summary>单块标题</summary>\n这里是 **折叠正文**\n</details>\n")
	htmlBlocks := 0
	for j := 1; j < singleDoc.Block(0).Next; j = singleDoc.Block(j).Next {
		if singleDoc.Block(j).Kind == parser.HTMLBlock {
			htmlBlocks++
		}
	}
	if htmlBlocks != 1 {
		t.Fatalf("无空行的 <details>...</details> 应解析为单个 HTMLBlock，实际 %d 个", htmlBlocks)
	}

	splitDoc := parser.New(parser.Default)
	splitDoc.Set("<details>\n<summary>拆分标题</summary>\n\n分段正文\n\n</details>\n")
	splitKinds := []parser.Kind{}
	for j := 1; j < splitDoc.Block(0).Next; j = splitDoc.Block(j).Next {
		splitKinds = append(splitKinds, splitDoc.Block(j).Kind)
	}
	if len(splitKinds) != 3 || splitKinds[0] != parser.HTMLBlock || splitKinds[1] != parser.Paragraph || splitKinds[2] != parser.HTMLBlock {
		t.Fatalf("含空行的 <details> 按 CommonMark Type 6 应拆为 [HTMLBlock, Paragraph, HTMLBlock]，实际 %v", splitKinds)
	}

	// 2. parseDetailsHTML 单元测试。
	sum, body, open, ok := chatmd.ParseDetailsHTML("<details open>\n<summary>查看 &amp; 展开</summary>\n第一行\n</details>")
	if !ok || !open || sum != "查看 & 展开" || body != "第一行" {
		t.Fatalf("parseDetailsHTML 解析异常：sum=%q body=%q open=%v ok=%v", sum, body, open, ok)
	}
	if _, _, _, ok := chatmd.ParseDetailsHTML("<details>\n<summary>半截</summary>"); ok {
		t.Fatal("未闭合的 <details> 片段不应被误判为完整块")
	}
	if _, _, _, ok := chatmd.ParseDetailsHTML("<details><summary>一</summary>a</details><details><summary>二</summary>b</details>"); ok {
		t.Fatal("并列两个 <details> 不应吞并解析")
	}

	// 3. UI 交互测试：默认收起与默认展开，点击展开再点击收起。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	md := strings.Join([]string{
		"<details>",
		"<summary>查看实现细节</summary>",
		"里面有 **折叠区核心说明** 与 `code`。",
		"</details>",
		"",
		"<details open>",
		"<summary>默认已展开</summary>",
		"默认可见的细节文本。",
		"</details>",
	}, "\n")

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "Details 折叠块", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "展示折叠块"}}, Timestamp: now - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: md}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载折叠块会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	if !h.tester.HasText("查看实现细节") {
		t.Fatalf("未渲染收起态 <details> 标题，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("折叠区核心说明") {
		t.Fatalf("默认收起的 <details> 不应提前显示正文，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("默认可见的细节文本") {
		t.Fatalf("带 open 属性的 <details> 应默认展开显示正文，画面上是 %q", h.tester.Texts())
	}

	// 点击展开。
	if err := h.tester.Click("查看实现细节"); err != nil {
		t.Fatalf("点击 <details> 标题展开失败：%v", err)
	}
	h.tester.Advance(350 * time.Millisecond)
	if !h.tester.HasText("折叠区核心说明") {
		t.Fatalf("展开 <details> 后应通过嵌套 markdown.View 渲染正文，画面上是 %q", h.tester.Texts())
	}

	// 再次点击收起。
	if err := h.tester.Click("查看实现细节"); err != nil {
		t.Fatalf("再次点击 <details> 标题收起失败：%v", err)
	}
	h.tester.Advance(350 * time.Millisecond)
	if h.tester.HasText("折叠区核心说明") {
		t.Fatalf("收起 <details> 后应隐藏正文，画面上是 %q", h.tester.Texts())
	}
}

// TestMarkdownStreamAlignSmoothFollowNoSingleFrameSnap 验证流式多段回复 + 表格渲染时：
// 1. 末尾运行行嵌入当前活跃块后，ui.List.FollowAnimation 在每次折行/换段/出表时真正生效（多帧平滑滑行，无单帧硬顶）；
// 2. CompleteTail 防止流式过程泄露中文旁原始 **、未闭合行内代码/链接或未闭合表格头。
func TestMarkdownStreamAlignSmoothFollowNoSingleFrameSnap(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	now := time.Now().UnixMilli()
	var msgs []llm.Message
	for i := 0; i < 10; i++ {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "历史问题：用于撑满滚动视口。"}}, Timestamp: now - int64((20-2*i)*1000)},
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "历史回答：撑满转录视口以验证贴底流式跟滚平滑度。"}}, StopReason: llm.StopDone, Timestamp: now - int64((19-2*i)*1000)},
		)
	}
	msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "锚点问题：验证流式平滑跟底"}}, Timestamp: now - 1000})
	s := seedTestSession(t, h, "流式跟底平滑度验证", msgs)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == len(msgs)
	})
	h.settle()

	v := h.app.CurrentView()
	reply := h.app.turns.NewMessage(false, "", h.now())
	reply.Done = false
	reply.StartedAt = h.now()
	reply.FirstWordAt = h.now()
	v.Messages = append(v.Messages, reply)
	v.Cancel = func() {}
	reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
	h.notifyAll()
	h.tester.Frame()

	chunks := []string{
		"我们来看一下流式渲染时底部滚动和文字淡入的真实表现：",
		"\n\n第一点，当**中文加粗语法**在流式过程中出现时，",
		"解析器通过流式尾巴整形立刻闭合加粗而不泄露原始星号。",
		"\n\n第二点，这里有一段足够长的连续中文内容，目的是触发多次自动折行，观察每一行新增时上方锚点消息的 Y 坐标变化：",
		"把末尾状态槽嵌入当前活跃回复行后，每次折行都会直接增大列表末行高度并激活临界阻尼弹簧平滑滑行，彻底消除单帧硬顶。",
		"\n\n第三点，测试行内代码 `chat.go:1590` 与链接 [流式文档](https://example.com/stream) 收口后整体淡入。",
		"\n\n| 列一 | 列二 |\n| --- | --- |\n| 值1 | 值2 |\n",
	}

	var prevAnchorY float32
	hasPrev := false
	maxSingleFrameJump := float32(0)
	glidingFrames := 0
	moveFrames := 0
	sawRawStars := 0
	sawRawTableHeader := 0

	chunkIdx := 0
	for frame := 0; frame < 180; frame++ {
		if frame%9 == 0 && chunkIdx < len(chunks) {
			reply.Text += chunks[chunkIdx]
			reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
			chunkIdx++
		}
		// MyGo 1.0 的 Tester.Frame() 恰好推进一帧（16ms）；此前 Frame()+Advance(17ms) 会把 3 帧（49ms）合并计入单步跳变。
		h.tester.Frame()

		joined := strings.Join(h.tester.Texts(), " ")
		if strings.Contains(joined, "**") {
			sawRawStars++
		}
		if strings.Contains(joined, "| 列一") {
			sawRawTableHeader++
		}
		if kit.ScrollMaxY(v.ScrollState)-kit.ScrollY(v.ScrollState) > 0.5 {
			glidingFrames++
		}

		if anchor, ok := h.tester.Find("锚点问题：验证流式平滑跟底"); ok {
			if hasPrev {
				dy := anchor.Y - prevAnchorY
				if dy < 0 {
					dy = -dy
				}
				if dy > 0.1 {
					moveFrames++
					if dy > maxSingleFrameJump {
						maxSingleFrameJump = dy
					}
				}
			}
			prevAnchorY = anchor.Y
			hasPrev = true
		}
	}

	t.Logf("SMOOTH_METRICS: moveFrames=%d glidingFrames=%d maxSingleFrameJump=%.2fpx sawRawStars=%d sawRawTableHeader=%d",
		moveFrames, glidingFrames, maxSingleFrameJump, sawRawStars, sawRawTableHeader)

	if sawRawStars != 0 {
		t.Errorf("流式中文加粗过程中不应泄露原始 **：sawRawStars=%d", sawRawStars)
	}
	if sawRawTableHeader != 0 {
		t.Errorf("表格分隔行写完前不应泄露原始表头：sawRawTableHeader=%d", sawRawTableHeader)
	}
	if glidingFrames < 15 {
		t.Errorf("FollowAnimation 未持续平滑滑行：glidingFrames=%d（期望 >= 15）", glidingFrames)
	}
	if maxSingleFrameJump > 12 {
		t.Errorf("流式折行/出表出现明显单帧硬顶：maxSingleFrameJump=%.2fpx（期望 <= 12px）", maxSingleFrameJump)
	}
}

// TestMarkdownStreamAlignMonotonicStreamPace 验证 streamPace.shownBytes 在上游停顿后恢复英文词时绝不倒退。
func TestMarkdownStreamAlignMonotonicStreamPace(t *testing.T) {
	sp := &anim.StreamPace{}
	t0 := time.Now()
	text := "hello config"
	sp.Plan(text, t0)

	// 停顿超过 250ms 后，holdsWord=false，末尾半个词 "config" 正常放出。
	t1 := t0.Add(350 * time.Millisecond)
	s1 := sp.ShownBytes(text, t1, sp.HoldsWord(t1, true))
	if s1 != len(text) {
		t.Fatalf("停顿 350ms 后应放出全文 %d，实际 %d", len(text), s1)
	}

	// 新字符到达使 holdsWord 重新变为 true：shownBytes 绝不可回退到 "hello "。
	t2 := t1.Add(10 * time.Millisecond)
	text += "uration"
	sp.Plan(text, t2)
	if !sp.HoldsWord(t2, true) {
		t.Fatal("新字符刚到达时 holdsWord 应为 true")
	}
	s2 := sp.ShownBytes(text, t2, true)
	if s2 < s1 {
		t.Fatalf("shownBytes 发生倒退：before=%d after=%d（会导致 markdown 误判为编辑并闪实）", s1, s2)
	}
}

type captureTermConn struct {
	r       *io.PipeReader
	w       *io.PipeWriter
	onWrite func([]byte)
}

func (c *captureTermConn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *captureTermConn) Write(p []byte) (int, error) {
	if c.onWrite != nil {
		c.onWrite(p)
	}
	return len(p), nil
}
func (c *captureTermConn) Resize(cols, rows int) error { return nil }
func (c *captureTermConn) Close() error {
	_ = c.w.Close()
	return c.r.Close()
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	if src == nil {
		return nil
	}
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}
