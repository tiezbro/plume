// chat_alignment_snapshots_streaming_test.go 验证聊天视觉快照、只读命令流式参数与思考进度以及全列宽对话流与输入框对齐。
package shell

import (
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chattools "plume/internal/app/chat/tools"
	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

// TestChatVisualSnapshots 在设置 PLUME_DUMP_SCREENSHOTS=<dir> 时导出亮色/暗色关键交互状态的高清截图，用于视觉核验。
func TestChatVisualSnapshots(t *testing.T) {
	outDir := os.Getenv("PLUME_DUMP_SCREENSHOTS")

	renderScene := func(themeMode, prefix string) {
		h := newHarness(t)
		h.app.Prefs.Theme = themeMode
		h.app.Prefs.ShowThinking = true
		if themeMode == "dark" {
			h.replaceTester(func() *ui.Tester { return ui.NewTesterWith(h.app.view, 1240, 760, ui.TesterOptions{Dark: true}) })
		}
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 0)
		flushSettle := func() {
			h.tester.Frame()
			h.settle()
		}
		now := time.Now().UnixMilli()

		// 准备真实 demo 图片附件落盘到会话媒体目录
		imgAtt1, err := deskmedia.SaveImageAttachment(&h.app.App, "design-mock.png", makeDemoPNG(t, 240, 160, color.RGBA{72, 132, 232, 255}, color.RGBA{28, 66, 152, 255}), "image/png")
		if err != nil {
			t.Fatal(err)
		}
		imgAtt2, err := deskmedia.SaveImageAttachment(&h.app.App, "compare-after.png", makeDemoPNG(t, 240, 160, color.RGBA{56, 178, 128, 255}, color.RGBA{22, 92, 74, 255}), "image/png")
		if err != nil {
			t.Fatal(err)
		}
		tmpFile := filepath.Join(t.TempDir(), "architecture-review-notes-2026.md")
		_ = os.WriteFile(tmpFile, []byte("# Notes\n"), 0o644)
		fileAtt, err := deskmedia.LoadFileAttachment(&h.app.App, tmpFile)
		if err != nil {
			t.Fatal(err)
		}

		readIn1, _ := json.Marshal(map[string]any{"path": "chat.go", "offset": 1, "limit": 120})
		readIn2, _ := json.Marshal(map[string]any{"path": "chat_tools.go"})
		editIn, _ := json.Marshal(map[string]any{
			"path":       "chat_tools.go",
			"old_string": "func oldRow() {\n\treturn\n}\n",
			"new_string": "func buildFlowRow() {\n\t// frameless flow header\n\trenderToolLabel()\n}\n",
		})
		bashIn, _ := json.Marshal(map[string]any{"command": "CGO_ENABLED=0 go test ./..."})

		var longLines []string
		for i := 1; i <= 16; i++ {
			longLines = append(longLines, fmt.Sprintf("%d. 检查对话列表第 %d 项视觉规范与间距对齐要求", i, i))
		}

		s := seedTestSession(t, h, "会话窗视觉对齐核验", []llm.Message{
			{
				Role: llm.RoleUser,
				Content: []llm.Content{
					{Type: "image", Path: imgAtt1.MediaPath, MediaType: "image/png", Name: "design-mock.png"},
					{Type: "text", Text: "帮我把会话窗样式完整对齐旧版 Plume，重点看思考块、工具组和左侧问题导航。"},
				},
				Timestamp: now - 900_000,
			},
			{
				Role: llm.RoleAssistant,
				Content: []llm.Content{
					{Type: "thinking", Thinking: "先对比 `main` 分支中 `ThinkingBlock.tsx`、`ToolGroup.tsx` 与 `QuestionNav.tsx` 的布局层级：\n- 思考块与工具组均采用无框 24px 流水行\n- 左侧放大镜导航在 >= 520px 时贴左 12px 垂直居中"},
					{Type: "tool_use", ID: "r1", Name: "read", Input: readIn1},
					{Type: "tool_use", ID: "r2", Name: "read", Input: readIn2},
				},
				StopReason: llm.StopToolUse,
				Timestamp:  now - 880_000,
			},
			{
				Role: llm.RoleUser,
				Content: []llm.Content{
					{Type: "tool_result", ToolUseID: "r1", Result: "package main\n// chat.go"},
					{Type: "tool_result", ToolUseID: "r2", Result: "package main\n// chat_tools.go"},
				},
				Timestamp: now - 870_000,
			},
			{
				Role: llm.RoleAssistant,
				Content: []llm.Content{
					{Type: "tool_use", ID: "e1", Name: "edit", Input: editIn},
					{Type: "tool_use", ID: "b1", Name: "bash", Input: bashIn},
				},
				StopReason: llm.StopToolUse,
				Timestamp:  now - 860_000,
			},
			{
				Role: llm.RoleUser,
				Content: []llm.Content{
					{
						Type:      "tool_result",
						ToolUseID: "e1",
						Result:    "updated chat_tools.go",
						DiffPath:  "chat_tools.go",
						DiffOld:   "func oldRow() {\n\treturn\n}\n",
						DiffNew:   "func buildFlowRow() {\n\t// frameless flow header\n\trenderToolLabel()\n}\n",
					},
					{Type: "tool_result", ToolUseID: "b1", Result: "ok  \tplume\t1.42s"},
				},
				Timestamp: now - 850_000,
			},
			{
				Role: llm.RoleAssistant,
				Content: []llm.Content{{
					Type: "text",
					Text: "已完成核心组件对齐：\n\n| 模块 | 对齐方式 | 状态 |\n| --- | --- | --- |\n| 思考块 | 无框 24px 流水行 + 16k 尾巴裁剪 | 已完成 |\n| 工具组 | 连续 Step 聚合 + DiffBars 色条 + 词法着色 | 已完成 |\n| 表格与文件芯片 | 极简仅表头线 + 横滚切换 + 文件跳行 | 已完成 |\n\n- **思考块与工具组**：改为无框 24px 流水行，展开后才出现外框与内部分隔线。\n- **左侧问题导航**：移到会话列左侧垂直居中，支持 15 道放大镜刻痕与右侧单问预览。\n\n```go\nfunc buildFlowRow() {\n\t// 紧跟文字的折叠箭头，克制留白\n}\n```",
				}},
				StopReason: llm.StopDone,
				Timestamp:  now - 840_000,
				Usage:      &llm.Usage{Input: 18500, Output: 420, CacheRead: 12000, Total: 30920},
			},
			{
				Role:      llm.RoleUser,
				Content:   []llm.Content{{Type: "text", Text: "你好"}},
				Timestamp: now - 400_000,
			},
			{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: "你好！短用户气泡应该紧贴文字宽度，不会撑满 75%。"}},
				StopReason: llm.StopDone,
				Timestamp:  now - 390_000,
			},
			{
				Role:      llm.RoleUser,
				Content:   []llm.Content{{Type: "text", Text: strings.Join(longLines, "\n")}},
				Timestamp: now - 100_000,
			},
			{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: "长消息气泡会自动折叠为 10 行并带有底部 3 行柔化渐隐，同时下方操作按钮保持常驻对齐。"}},
				StopReason: llm.StopDone,
				Timestamp:  now - 90_000,
				Usage:      &llm.Usage{Input: 24000, Output: 280, CacheRead: 14000, Total: 38280},
			},
		})
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载视觉核验会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 8
		})
		v := h.app.CurrentView()
		v.Messages[1].ThinkingDurationMs = 4200
		h.settle()

		// 截图 1：主会话视图（底部，含短气泡 + 折叠长气泡 + 左侧 QuestionNav 悬停预览）
		if mark1, ok := h.tester.Find("跳转到第 1 个问题：帮我把会话窗样式完整对齐旧版 Plume，重点看思考块、工具组和左侧问题导航。"); ok {
			h.tester.MoveTo(ui.Point{X: mark1.X + mark1.W/2, Y: mark1.Y + mark1.H/2})
			h.tester.Frame()
			h.tester.Advance(250 * time.Millisecond)
			h.tester.Frame()
		}
		saveTesterPNG(t, outDir, prefix+"-01-main-qnav.png", h.tester)

		// 截图 2：滚到顶部，展开思考块与聚合工具组（含 DiffBars + CommandBox + Markdown 表格）+ 离底回底按钮（带未读点）
		h.tester.MoveTo(ui.Point{X: 600, Y: 300})
		v.ListEl.ScrollTo(0, style.Start)
		flushSettle()
		v.UnreadWhileAway = 2
		h.notifyAll()
		flushSettle()
		_ = h.tester.Click("思考过程：思考了 4 秒")
		flushSettle()
		_ = h.tester.Click("查看 2 个文件，修改 1 个文件，运行 1 个命令")
		flushSettle()
		_ = h.tester.Click("修改 chat_tools.go")
		flushSettle()
		_ = h.tester.Click("运行 CGO_ENABLED=0 go test ./...")
		flushSettle()
		saveTesterPNG(t, outDir, prefix+"-02-thinking-tools-diff.png", h.tester)

		// 截图 3：审批卡片（展开态）+ 队列 + 多条引文 + 图片/文件附件条
		v.ListEl.ScrollToEnd()
		v.UnreadWhileAway = 0
		chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
			ID:          "snap-ap-1",
			SessionID:   s.ID,
			ToolName:    "bash",
			Title:       "运行终端命令",
			Summary:     "git status && go test -race ./...",
			Reason:      "命令包含可能写入缓存或访问外部环境的步骤",
			Detail:      "git status && go test -race ./...",
			AllowAlways: true,
		}, make(chan agent.ApprovalDecision, 1), time.Now().Add(5*time.Minute))
		chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
			ID:        "snap-ap-2",
			SessionID: s.ID,
			ToolName:  "write",
			Title:     "写入文件",
			Summary:   "docs/chat.md",
		}, make(chan agent.ApprovalDecision, 1), time.Now().Add(5*time.Minute))
		v.Queue = []session.QueueItem{
			{ID: "q1", Text: "顺便检查暗色主题下的对比度"},
			{ID: "q2", Text: "确认移动端窄屏下的左右边距"},
		}
		h.app.sessions.AddQuote("思考块与工具组均采用无框 24px 流水行，展开后才出现外框。\n这是第二行引文内容用于检查 6 行预览弹窗效果。", "assistant")
		h.app.sessions.AddQuote("短用户气泡应该紧贴文字宽度", "user")
		h.app.Composer.Attachments = []state.PendingAttachment{imgAtt1, imgAtt2, fileAtt}
		h.notifyAll()
		flushSettle()
		saveTesterPNG(t, outDir, prefix+"-03-approval-queue-composer.png", h.tester)

		// 截图 4：点击行内引文芯片打开预览弹窗 + 收起审批卡片
		_ = h.tester.Click("收起确认卡片")
		flushSettle()
		if len(h.app.Composer.Quotes) > 0 {
			if qr := h.app.Composer.QuoteChipRect(h.app.Composer.Quotes[0].Id); qr.W > 0 {
				h.tester.ClickAt(ui.Point{X: qr.X + qr.W/2, Y: qr.Y + qr.H/2})
				flushSettle()
			}
		}
		saveTesterPNG(t, outDir, prefix+"-04-quote-popover-collapsed-approval.png", h.tester)

		// 截图 5：清空覆盖层，展示原地编辑 + 全屏看图器（仅亮色跑一次）
		if themeMode == "light" {
			h.app.Composer.QuotePreviewID = ""
			h.app.AgentRuntime.Approvals = nil
			v.Queue = nil
			h.app.Composer.Quotes = nil
			h.app.Composer.Attachments = nil
			sessionops.BeginInlineEditFor(&h.app.App, "", v.Messages[len(v.Messages)-2])
			h.notifyAll()
			flushSettle()
			saveTesterPNG(t, outDir, prefix+"-05-inline-editor.png", h.tester)

			sessionops.CancelInlineEdit(v.Messages[len(v.Messages)-2])
			h.app.OpenImageLightbox([]state.LightboxImage{
				{Title: "design-mock.png", Path: imgAtt1.MediaPath},
				{Title: "compare-after.png", Path: imgAtt2.MediaPath},
			}, 0)
			flushSettle()
			saveTesterPNG(t, outDir, prefix+"-06-lightbox.png", h.tester)
		}
	}

	renderScene("light", "light")
	renderScene("dark", "dark")
}

func TestChatPhase1ReadOnlyShellStreamArgsAndRunningThinkingProgress(t *testing.T) {
	readOnlyCases := []string{
		"git log --oneline | head -n 5",
		"cd src && rg -n 'hello' .",
		"sed -n '1,20p' chat.go",
		"FOO=bar ls -la 2>/dev/null",
		"find . -name '*.go' | sort | uniq",
	}
	for _, cmd := range readOnlyCases {
		if !agent.IsReadOnlyShellCommand(cmd) {
			t.Errorf("应判定为只读命令：%q", cmd)
		}
	}
	writeCases := []string{
		"sed -i '' 's/a/b/g' chat.go",
		"find . -name '*.tmp' -delete",
		"echo hi > out.txt",
		"git status && rm -rf build",
		"sort -o sorted.txt raw.txt",
	}
	for _, cmd := range writeCases {
		if agent.IsReadOnlyShellCommand(cmd) {
			t.Errorf("不应判定为只读命令：%q", cmd)
		}
	}

	partial := `{"path":"src/new_file.go","content":"package main\nfunc a() {}\nfunc b() {}\n`
	if got := state.ExtractStreamedJSONString(partial, "path"); got != "src/new_file.go" {
		t.Fatalf("流式路径提取失败：got=%q", got)
	}
	if got := chattools.CountStreamedContentLines(partial); got != 4 {
		t.Fatalf("流式行数统计应为 4，got=%d", got)
	}

	code, startLine, note, ok := chattools.ParseReadToolOutput("10: package main\n11: func main() {}\n… 还有 42 行\n")
	if !ok || startLine != 10 || code != "package main\nfunc main() {}" || !strings.Contains(note, "42") {
		t.Fatalf("read 输出解析异常：ok=%v start=%d code=%q note=%q", ok, startLine, code, note)
	}

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "思考与失败去重", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查思考态和失败去重"}}, Timestamp: now - 10_000},
		{
			Role:         llm.RoleAssistant,
			Content:      []llm.Content{{Type: "text", Text: ""}},
			StopReason:   llm.StopError,
			ErrorMessage: "401 Unauthorized: API Key 无效",
			Timestamp:    now - 5_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载失败会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()
	if !h.tester.HasText("401 Unauthorized") || !h.tester.HasText("前往设置") {
		t.Fatalf("401 失败卡应含错误原因与前往设置按钮，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("上次请求失败，进度已保留") {
		t.Fatal("有失败卡时不应再在下方重复渲染 ResumeRow")
	}

	v := h.app.CurrentView()
	m := v.Messages[1]
	m.Done = false
	m.Failed = ""
	m.Thinking = "正在逐步推导"
	m.ThinkingStartedAt = h.now()
	m.RunStartedAt = h.now()
	m.EnsureStream().Sync(m.Text, m.Thinking, m.Done, true)
	h.notifyAll()
	h.tester.Frame()
	for i := 0; i < 8; i++ {
		h.tester.Advance(2 * time.Second)
		m.Thinking += "，继续分析更多上下文细节与模块关系"
		m.EnsureStream().Sync(m.Text, m.Thinking, m.Done, true)
		h.notifyAll()
		h.tester.Frame()
	}
	if h.tester.HasText("静候回音") {
		t.Fatalf("模型持续思考期间不应误报「静候回音」，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("tokens") {
		t.Fatalf("模型持续思考期间应实时估算并展示输出 token，画面上是 %q", h.tester.Texts())
	}
}

// 拖窗口或面板改变对话列宽时，回复正文和输入框在每个栏宽下都左右对齐：
// 栏宽小于正文上限加两侧 48 时（旧做法里输入框固定左右 24 会和正文错开 12～24px）也一样。
func TestChatTranscriptAndComposerAlignAtEveryColumnWidth(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	// 回复要长到折行，文字框才铺满正文列，左右边就是正文列的左右边。
	reply := strings.Repeat("这一段回复要足够长才能把正文列铺满，", 12)
	s := seedTestSession(t, h, "正文与输入框对齐", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "问一句"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: reply}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	// 覆盖正文列宽 < 912、912～936、936～960、≥ 960 四段，先一路变窄再变宽，和拖分隔条一样。
	for _, width := range []int{1500, 1300, 1240, 1220, 1100, 1240} {
		h.tester.Resize(float32(width), 760)
		// 留白按上一帧量到的列宽算：改完尺寸不等别的帧，量到的就得是最终位置，不能停在差一步的宽度上。
		settledReply, _ := h.tester.Find(reply)
		h.settle()
		replyRect, ok := h.tester.Find(reply)
		if settledReply != replyRect {
			t.Fatalf("窗口宽 %d：改完尺寸时正文在 %.1f～%.1f，之后又挪到 %.1f～%.1f", width,
				settledReply.X, settledReply.X+settledReply.W, replyRect.X, replyRect.X+replyRect.W)
		}
		if !ok {
			t.Fatalf("窗口宽 %d：找不到回复正文", width)
		}
		inputRect, ok := h.tester.Find("消息")
		if !ok {
			t.Fatalf("窗口宽 %d：找不到输入框", width)
		}
		// 单层极简输入框外缘与正文列左右严格对齐；内嵌文本域位于卡片 1px 描边内，左右各对称内缩 1px。
		leftGap := inputRect.X - replyRect.X
		rightGap := (replyRect.X + replyRect.W) - (inputRect.X + inputRect.W)
		if leftGap < 0 || leftGap > 2 || rightGap < 0 || rightGap > 2 || math.Abs(float64(leftGap-rightGap)) > 1 {
			t.Fatalf("窗口宽 %d：正文 %.1f～%.1f，输入框 %.1f～%.1f，左右未对称对齐（leftGap=%.1f rightGap=%.1f）", width,
				replyRect.X, replyRect.X+replyRect.W, inputRect.X, inputRect.X+inputRect.W, leftGap, rightGap)
		}
	}
}
