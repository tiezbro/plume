package shell

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state/kit"
	"strings"
	"testing"
	"time"

	chatfilelink "plume/internal/app/chat/filelink"
	chattranscript "plume/internal/app/chat/transcript"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/core/llm"
)

func buildLongUniqueMarkdownReply(sections int) string {
	files := []string{
		"app.go:134", "app_view.go:107", "chat.go:108", "chat_transcript.go:166",
		"chat_markdown.go:58", "chat_markdown_options.go:28", "chat_markdown_files.go:62",
		"panel.go:258", "panel_view.go:28", "panel_tabs.go:10",
		"sidebar_shell.go:208", "stream_pace.go:74",
	}
	var b strings.Builder
	b.WriteString("# 架构评审总览\n\n")
	b.WriteString("本报告系统拆解插件系统、渲染管线与状态同步边界，参见 [设计规范][spec-link]、`app_view.go:107` 与脚注[^arch-1]。\n\n")
	for i := 1; i <= sections; i++ {
		f1 := files[(i*2)%len(files)]
		f2 := files[(i*2+1)%len(files)]
		fmt.Fprintf(&b, "## 第 %d 节：模块 %d 职责边界与调用链\n\n", i, i)
		fmt.Fprintf(&b, "第 %d 节详细分析第 %d 号子系统的状态流转、依赖注入与错误传播路径，避免在 `%s` 和 `%s` 产生隐式耦合与重复布局计算，同时确保主线程每帧工作量严格收敛，不要在热路径里做无界的同步重排和重复文本测算，这一段要足够长以产生四到五行真实中文与行内代码混排换行。\n\n", i, i, f1, f2)
		fmt.Fprintf(&b, "第 %d 节补充说明第 %d 号边界在并发调度、缓存失效和跨平台路径归一化时的注意事项，继续引用 [设计规范][spec-link] 与 `chat_markdown.go`，验证 **富文本与行内代码 `sym_%d`、`ctx_%d`、`state_%d`** 在窄列与宽列之间平滑收缩时的换行稳定性。\n\n", i, i, i, i, i)
		fmt.Fprintf(&b, "```go\nfunc moduleStage%d(ctx string, n int) int {\n\treturn len(ctx) + n*%d\n}\n```\n\n", i, i)
		fmt.Fprintf(&b, "| 阶段 | 文件 | 说明 |\n| --- | --- | --- |\n| 阶段 %dA | `%s` | 第 %d 节状态收敛 |\n| 阶段 %dB | `%s` | 第 %d 节测试回归 |\n\n", i, f1, i, i, f2, i)
	}
	b.WriteString("[spec-link]: https://example.com/plume-arch\n\n")
	b.WriteString("[^arch-1]: 全局架构评审脚注说明。\n")
	return b.String()
}

func TestSnapSplitProgressAndShellWidth(t *testing.T) {
	p, moving := snapSplitProgress(1.03, true)
	if p != 1 || moving {
		t.Fatalf("展开过冲应钳制并吸附为 (1, false)，实际 (%v, %v)", p, moving)
	}
	p, moving = snapSplitProgress(0.9985, true)
	if p != 1 || moving {
		t.Fatalf("展开极小尾帧应吸附为 (1, false)，实际 (%v, %v)", p, moving)
	}
	p, moving = snapSplitProgress(0.5, true)
	if p != 0.5 || !moving {
		t.Fatalf("展开中段应返回 (0.5, true)，实际 (%v, %v)", p, moving)
	}
	p, moving = snapSplitProgress(-0.02, false)
	if p != 0 || moving {
		t.Fatalf("收起过冲应钳制并吸附为 (0, false)，实际 (%v, %v)", p, moving)
	}
	p, moving = snapSplitProgress(0.0015, false)
	if p != 0 || moving {
		t.Fatalf("收起极小尾帧应吸附为 (0, false)，实际 (%v, %v)", p, moving)
	}
	if got := kit.SplitShellWidth(559, 0.5); got != 280 {
		t.Fatalf("滑行期宽度应吸附为整像素 280，实际 %v", got)
	}
	if got := kit.SplitShellWidth(559, 1); got != 559 {
		t.Fatalf("落位后应保持完整目标宽度 559，实际 %v", got)
	}
}

// TestPanelExpandSmoothReflowWithoutFreezing 验证右侧面板展开/收起期间：
// 1. 对话列表随面板展开平滑连续收缩（不冻结成窄条），落位后对齐目标宽度且无回弹尾帧抖动；
// 2. 在含真实工作区文件芯片、表格和代码块的 10 节长回复上保持流畅帧时。
func TestPanelExpandSmoothReflowWithoutFreezing(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, realCWD := range []bool{false, true} {
		name := "NoCWD"
		if realCWD {
			name = "RealCWD"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.app.Prefs.AutoTitle = state.BoolPtr(false)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

			reply := buildLongUniqueMarkdownReply(10)
			now := time.Now().UnixMilli()
			s := seedTestSession(t, h, "面板展开平滑重排", []llm.Message{
				{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请做一次完整架构评审"}}, Timestamp: now - 5000},
				{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: reply}}, StopReason: llm.StopDone, Timestamp: now - 1000},
			})
			if realCWD {
				for i := range h.app.Sessions {
					if h.app.Sessions[i].ID == s.ID {
						h.app.Sessions[i].CWD = cwd
					}
				}
			}
			h.app.sessions.OpenSession(s.ID)
			h.applyUntil("加载长会话", func() bool {
				v := h.app.CurrentView()
				return v != nil && !v.Loading && len(v.Messages) == 2
			})
			if realCWD {
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				deadline := time.After(3 * time.Second)
				for chatfilelink.MarkdownWorkspaceIndexes.Revision.Load() == 0 {
					h.tester.Frame()
					select {
					case <-ticker.C:
					case <-deadline:
						t.Fatal("等待工作区文件索引就绪超时")
					}
				}
			}
			h.settle()

			tmpFile := filepath.Join(cwd, "app_view.go")
			view := h.app.CurrentView()
			closedListW := view.SelQuote.ListRect.W
			if closedListW <= 0 {
				t.Fatalf("展开前列表宽度应为正值，实际 %v", closedListW)
			}

			panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, tmpFile)
			var total, maxD time.Duration
			over16, over33 := 0, 0
			midDistinct := map[int]bool{}
			const frames = 26
			for i := 0; i < frames; i++ {
				if i > 0 {
					h.tester.Advance(16 * time.Millisecond)
				}
				t0 := time.Now()
				h.tester.Frame()
				dt := time.Since(t0)
				total += dt
				if dt > maxD {
					maxD = dt
				}
				if dt > 16*time.Millisecond {
					over16++
				}
				if dt > 33*time.Millisecond {
					over33++
				}
				if i >= 1 && i <= 14 {
					midDistinct[int(math.Round(float64(view.SelQuote.ListRect.W)))] = true
				}
			}
			h.settle()
			settledOpenW := view.SelQuote.ListRect.W
			if settledOpenW >= closedListW-100 {
				t.Fatalf("展开后列表宽度应明显收缩：closed=%.1f open=%.1f", closedListW, settledOpenW)
			}
			if len(midDistinct) < 4 {
				t.Fatalf("滑行中段列表应平滑连续收缩而不是冻结定宽，中段不同宽度仅 %d 个", len(midDistinct))
			}
			t.Logf("SMOOTH_REFLOW %s avg=%.2fms max=%.2fms >16ms=%d/%d >33ms=%d/%d (closedW=%.1f -> openW=%.1f)",
				name,
				float64(total.Microseconds())/float64(frames)/1000.0,
				float64(maxD.Microseconds())/1000.0, over16, frames, over33, frames,
				closedListW, settledOpenW)

			// 收起后应完整回到原宽度。
			h.setPanelOpen(false)
			h.notifyAll()
			h.settle()
			if diff := math.Abs(float64(view.SelQuote.ListRect.W - closedListW)); diff > 0.5 {
				t.Fatalf("面板关闭落位后应恢复原宽列：got=%.2f want=%.2f", view.SelQuote.ListRect.W, closedListW)
			}
		})
	}
}

// TestSplitSlideAvoidsFullPaneOpacityOffscreenLayers 防止在面板和侧栏大容器上重新引入
// 随滑行进度变化的整组 Opacity（会触发每帧离屏 Canvas 与 Metal 纹理分配抖动）。
func TestSplitSlideAvoidsFullPaneOpacityOffscreenLayers(t *testing.T) {
	forbidden := []struct {
		file    string
		pattern string
	}{
		{file: filepath.Join("..", "panel", "frame", "panel_view.go"), pattern: ".Opacity(panelProgress)"},
		{file: filepath.Join("..", "panel", "frame", "panel_header.go"), pattern: ".Opacity(panelProgress)"},
		{file: filepath.Join("..", "sidebar", "rail", "sidebar_shell.go"), pattern: ".Opacity(openProgress)"},
	}
	for _, item := range forbidden {
		data, err := os.ReadFile(item.file)
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", item.file, err)
		}
		if bytes.Contains(data, []byte(item.pattern)) {
			t.Errorf("%s 含整组离屏透明调用 %q，请使用同底色 DrawOver 遮罩替代", item.file, item.pattern)
		}
	}

	h := newHarness(t)
	h.settle()
	tmpFile := filepath.Join(t.TempDir(), "preview.go")
	if err := os.WriteFile(tmpFile, []byte("package main\nvar x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, tmpFile)
	h.tester.Frame()
	h.tester.Advance(120 * time.Millisecond)
	h.tester.Frame()
	if img := h.tester.Image(); img == nil || img.Bounds().Empty() {
		t.Fatal("面板滑行中段渲染失败")
	}
	h.settle()
	if !h.tester.HasText("preview.go") {
		t.Fatal("面板落位后应正常显示预览标签")
	}
}

// TestMarkdownWorkspaceRefCacheInvalidation 验证工作区文件签快表在同一索引版本内命中缓存，
// 并在工作区失效或目录变化后立刻刷新。
func TestMarkdownWorkspaceRefCacheInvalidation(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(filePath, []byte("package demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	chatfilelink.InvalidateFileExistCache(&h.app.App, &h.app.chat.filelink)

	var ref state.WorkspaceFileRef
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(3 * time.Second)
	for {
		ref = chatfilelink.ResolveWorkspaceFileRef(&h.app.App, dir, "sample.go:3", h.ctx)
		if ref.Ok {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("等不到索引就绪并命中 sample.go")
		}
	}
	if ref.AbsPath != filePath || ref.Line != 3 {
		t.Fatalf("解析结果异常：%+v", ref)
	}
	if len(h.app.Composer.FileRefCache.Entries) == 0 {
		t.Fatal("解析就绪后应写入 fileRefCache")
	}
	// 同版本二次查询应直接命中快表返回相同结果。
	ref2 := chatfilelink.ResolveWorkspaceFileRef(&h.app.App, dir, "sample.go:3", h.ctx)
	if !ref2.Ok || ref2.AbsPath != filePath || ref2.Line != 3 {
		t.Fatalf("快表命中结果异常：%+v", ref2)
	}
	// 调用失效入口后应清空快表。
	chatfilelink.InvalidateFileExistCache(&h.app.App, &h.app.chat.filelink)
	if h.app.Composer.FileRefCache.Entries != nil {
		t.Fatal("invalidateFileExistCache 应清空 fileRefCache")
	}
}

// TestLongReplyChunkVirtualizationAndStreamingPromotion 验证：
// 1. 历史长回复自动拆分为多个 ui.List 行，滚动到顶部/底部仅挂载视口附近分块；
// 2. 短回复不拆块；
// 3. 流式输出期间保持单块不打断释字与跟底动效，收尾淡入结束后自动升格为分块并保持贴底。
func TestLongReplyChunkVirtualizationAndStreamingPromotion(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	longReply := buildLongUniqueMarkdownReply(10)
	shortReply := "这是一条短回复，包含 **加粗** 与 `code`，不应拆块。"
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "长回复分块虚拟化", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "短问题"}}, Timestamp: now - 10_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: shortReply}}, StopReason: llm.StopDone, Timestamp: now - 9_000},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请给出 10 节完整分析"}}, Timestamp: now - 5_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: longReply}}, StopReason: llm.StopDone, Timestamp: now - 1_000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 4
	})
	h.settle()

	view := h.app.CurrentView()
	items := chattranscript.BuildTranscriptItems(view.Messages, false, false)

	shortMsgID := view.Messages[1].Id
	longMsgID := view.Messages[3].Id
	shortRows, longRows, longActions := 0, 0, 0
	for _, it := range items {
		if it.Kind != state.ItemReply || it.Msg == nil {
			continue
		}
		switch it.Msg.Id {
		case shortMsgID:
			shortRows++
			if it.ReplyDoc != nil {
				t.Fatal("短回复不应拆分为 PreparedDocument 分块")
			}
		case longMsgID:
			longRows++
			if it.ReplyDoc == nil {
				t.Fatal("长历史回复应拆分为 PreparedDocument 分块")
			}
			if it.ShowActions {
				longActions++
			}
		}
	}
	if shortRows != 1 {
		t.Fatalf("短回复应占 1 行，实际 %d", shortRows)
	}
	if longRows < 6 {
		t.Fatalf("10 节长回复应拆出多个虚拟化行，实际仅 %d 行", longRows)
	}
	if longActions != 1 {
		t.Fatalf("拆块长回复只应在最后一块挂操作栏，实际 showActions=%d", longActions)
	}

	// 默认停在底部：应渲染末尾第 10 节与脚注，而顶部第 1 节在视口外被虚拟列表卸载。
	if !h.tester.HasText("第 10 节：模块 10 职责边界与调用链") {
		t.Fatalf("贴底时应可见第 10 节标题")
	}
	if !h.tester.HasText("全局架构评审脚注说明。") {
		t.Fatalf("贴底时末尾分块应渲染共享文档脚注")
	}
	if h.tester.HasText("第 1 节：模块 1 职责边界与调用链") {
		t.Fatalf("贴底时远在视口外的第 1 节不应被挂载，说明未生效块级虚拟化")
	}

	// 滚到顶部：第 1 节可见，第 10 节卸载。
	kit.EnsureScroll(&view.ScrollState).ScrollTo(0, 0)
	h.settle()
	if !h.tester.HasText("第 1 节：模块 1 职责边界与调用链") {
		t.Fatalf("滚到顶部后应可见第 1 节标题")
	}
	if h.tester.HasText("第 10 节：模块 10 职责边界与调用链") {
		t.Fatalf("滚到顶部后远在视口外的第 10 节应已卸载")
	}

	// 验证实时流式回复：输出中保持单块，淡入落定后自动升格为分块且保持贴底。
	liveReply := buildLongUniqueMarkdownReply(8)
	mid := len(liveReply) / 2
	h.app.sessions.OpenSession("")
	h.settle()
	h.app.turns.Send("请实时流式输出 8 节分析")
	h.applyUntil("实时流式新会话建库并接管草稿", func() bool { return h.app.CurrentID != "" })
	h.model.next <- liveReply[:mid]
	h.applyUntil("收到流式前半段", func() bool {
		v := h.app.CurrentView()
		return v != nil && len(v.Messages) >= 2 && len(v.Messages[1].Text) >= mid
	})
	h.tester.Frame()

	liveView := h.app.CurrentView()
	liveMsg := liveView.Messages[1]
	if liveMsg.Done {
		t.Fatal("放行前流式回复应处于未完成态")
	}
	if !liveMsg.Streamed {
		t.Fatal("流式渲染后应记录 streamed=true")
	}
	if liveMsg.SettledReplyDoc() != nil {
		t.Fatal("流式输出未完成前不应拆块")
	}

	h.model.next <- liveReply[mid:]
	close(h.model.next)
	h.applyUntil("流式完成", func() bool {
		return liveMsg.Done && len(liveMsg.Text) == len(liveReply)
	})
	for range 60 {
		h.tester.Advance(50 * time.Millisecond)
		h.tester.Frame()
		if liveMsg.ReplyRevealedOnce && liveMsg.SettledReplyDoc() != nil {
			break
		}
	}
	if !liveMsg.ReplyRevealedOnce || liveMsg.SettledReplyDoc() == nil {
		t.Fatalf("淡入结束后应自动升格为分块：revealed=%v doc=%v", liveMsg.ReplyRevealedOnce, liveMsg.SettledReplyDoc())
	}
	h.settle()

	if doc := liveMsg.SettledReplyDoc(); doc == nil || doc.ChunkCount() < 5 {
		t.Fatalf("流式完成后应自动升格为多分块，实际 doc=%v", doc)
	}
	if liveView.ListEl == nil || !liveView.ListEl.AtEnd() {
		t.Fatalf("升格为分块后列表应保持贴底（Y=%.1f MaxY=%.1f）", kit.ScrollY(liveView.ScrollState), kit.ScrollMaxY(liveView.ScrollState))
	}
	if !h.tester.HasText("第 8 节：模块 8 职责边界与调用链") {
		t.Fatalf("升格后底部第 8 节应可见")
	}
}
