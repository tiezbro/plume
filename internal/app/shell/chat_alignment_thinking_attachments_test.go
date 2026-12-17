// chat_alignment_thinking_attachments_test.go 验证思考过程工具组、审批交互、引用队列、附件灯箱及 Markdown 表格缩放保存。
package shell

import (
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatfilelink "plume/internal/app/chat/filelink"
	chattools "plume/internal/app/chat/tools"
	deskmedia "plume/internal/app/desktop/media"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
)

func TestChatThinkingToolGroupAndApprovalInteractions(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	// 推理默认不画（对齐旧 Plume prefs.ts），这里要看思考块的交互，打开「显示思考过程」。
	h.app.Prefs.ShowThinking = true
	now := time.Now().UnixMilli()

	readInA, _ := json.Marshal(map[string]any{"path": "chat.go", "offset": 1, "limit": 80})
	readInB, _ := json.Marshal(map[string]any{"path": "chat_tools.go"})
	editIn, _ := json.Marshal(map[string]any{
		"path":       "chat.go",
		"old_string": "oldLine()\n",
		"new_string": "newLineA()\nnewLineB()\n",
	})
	bashIn, _ := json.Marshal(map[string]any{"command": "go test ./..."})

	s := seedTestSession(t, h, "思考工具与审批", []llm.Message{
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: "重构会话窗工具组"}},
			Timestamp: now - 30_000,
		},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "thinking", Thinking: "先检查 `chat.go` 与 `chat_tools.go` 的现有工具分组实现。"},
				{Type: "tool_use", ID: "t1", Name: "read", Input: readInA},
				{Type: "tool_use", ID: "t2", Name: "read", Input: readInB},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 26_000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "t1", Result: "package main\n// chat.go"},
				{Type: "tool_result", ToolUseID: "t2", Result: "package main\n// chat_tools.go"},
			},
			Timestamp: now - 24_000,
		},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "tool_use", ID: "t3", Name: "edit", Input: editIn},
				{Type: "tool_use", ID: "t4", Name: "bash", Input: bashIn},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 20_000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{
					Type:      "tool_result",
					ToolUseID: "t3",
					Result:    "ok",
					DiffPath:  "chat.go",
					DiffOld:   "oldLine()\n",
					DiffNew:   "newLineA()\nnewLineB()\n",
				},
				{Type: "tool_result", ToolUseID: "t4", Result: "PASS\nok plume 0.8s"},
			},
			Timestamp: now - 18_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "已完成工具组样式与交互对齐。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 10_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载工具会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 4
	})
	h.settle()

	// 1. 对齐 Arc AI Chat：调用前的思考行独立显示在顶部（带 Plume 品牌微动效 Logo），
	// 连续工作流工具（read + edit + bash）紧随其下合为圆角工具胶囊 Pill 并带 DiffCount +2 −1。
	const mergedHeadline = "查看 2 个文件，修改 1 个文件，运行 1 个命令"
	if !h.tester.HasText(mergedHeadline) || !h.tester.HasText("+2") || !h.tester.HasText("−1") {
		t.Fatalf("连续工作流工具应聚合为统一工具胶囊并带 DiffCount，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("思考了一会儿") || h.tester.HasText("现有工具分组实现") {
		t.Fatalf("调用前的思考行应独立展示且默认收起正文，画面上是 %q", h.tester.Texts())
	}
	// 中途交给工具的回复没有页脚，仅在用户气泡与最终助手回复底栏各保留 1 个分叉入口（共 2 个）。
	if n := strings.Count(strings.Join(h.tester.Texts(), "\n"), "从这里分叉"); n != 2 {
		t.Fatalf("应仅在用户气泡与最终助手回复底栏保留 2 个分叉按钮，实际 %d 个：%q", n, h.tester.Texts())
	}

	// 2. 点击思考行独立展开推理正文；点击工具胶囊展开工具列表并展开 bash 行看到 $ 命令框与输出。
	if err := h.tester.Click("思考过程：思考了一会儿"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("现有工具分组实现") {
		t.Fatalf("点击思考行后应展开思考内容，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click(mergedHeadline); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("运行 go test ./..."); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("$") || !h.tester.HasText("PASS") {
		t.Fatalf("展开 bash 工具后应看到命令框与输出，画面上是 %q", h.tester.Texts())
	}

	// 关掉「显示思考过程」后推理行整个不画，工具胶囊保留。
	h.app.Prefs.ShowThinking = false
	h.notifyAll()
	h.settle()
	if !h.tester.HasText(mergedHeadline) || h.tester.HasText("思考了一会儿") || h.tester.HasText("现有工具分组实现") {
		t.Fatalf("不显示思考时推理行不应出现且工具胶囊应保留，画面上是 %q", h.tester.Texts())
	}
	h.app.Prefs.ShowThinking = true
	h.notifyAll()
	h.settle()

	// 3. 审批卡片支持收起/展开，且包含类型标签与拒绝/允许按钮。
	resp1 := make(chan agent.ApprovalDecision, 1)
	resp2 := make(chan agent.ApprovalDecision, 1)
	chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
		ID:          "ap-1",
		SessionID:   s.ID,
		ToolName:    "bash",
		Title:       "运行终端命令",
		Summary:     "rm -rf ./dist",
		Reason:      "命令将修改工作区文件",
		AllowAlways: true,
	}, resp1, time.Now().Add(5*time.Minute))
	chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
		ID:        "ap-2",
		SessionID: s.ID,
		ToolName:  "write",
		Title:     "写入文件",
		Summary:   "notes.md",
	}, resp2, time.Now().Add(5*time.Minute))
	h.settle()

	if !h.tester.HasText("执行命令") || !h.tester.HasText("+1") || !h.tester.HasText("拒绝") || !h.tester.HasText("允许一次") {
		t.Fatalf("审批卡片缺少类型标签、队列计数或按钮，画面上是 %q", h.tester.Texts())
	}
	// 验证「拒绝」在左侧、「允许一次」在右侧防误触。
	denyR, ok1 := h.tester.Find("拒绝")
	allowR, ok2 := h.tester.Find("允许一次")
	if !ok1 || !ok2 || allowR.X-denyR.X < 150 {
		t.Fatalf("拒绝应靠左、允许一次靠右分隔防误触：deny=%v allow=%v", denyR, allowR)
	}
	// 点击审批卡片顶栏收起，再点击展开。
	if err := h.tester.Click("收起确认卡片"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.tester.HasText("允许一次") {
		t.Fatal("收起审批卡片后主体与按钮应隐藏")
	}
	if err := h.tester.Click("展开确认卡片"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("允许一次") {
		t.Fatal("再次点击应重新展开审批卡片")
	}

	// 4. 权限菜单选择「完全访问」应弹出含三项风险清单的确认框。
	if err := h.tester.Click("权限模式：帮我批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("完全访问"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("开启完全访问？") || !h.tester.HasText("文件和文件夹") || !h.tester.HasText("终端与 Git") || !h.tester.HasText("网络与插件") {
		t.Fatalf("开启完全访问确认框应包含三项风险说明，画面上是 %q", h.tester.Texts())
	}
}

func TestChatQuotesQueueAttachmentsLightboxAndResume(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()

	s := seedTestSession(t, h, "引文附件看图与恢复", []llm.Message{
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: "帮我看一下这两张图"}},
			Timestamp: now - 20_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "只输出了一半就被中止了。"}},
			StopReason: llm.StopAborted,
			Timestamp:  now - 10_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载中止会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	// 1. 中止后的安静恢复行「已暂停」+ 重试弹出确认框「重新生成这次回答？」。
	if !h.tester.HasText("已暂停") {
		t.Fatalf("中止后底部应显示「已暂停」，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("重新生成"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("重新生成这次回答？") {
		t.Fatalf("点击重新生成应先弹出二次确认框，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("取消"); err != nil {
		t.Fatal(err)
	}
	h.settle()

	// 2. 多条行内引文芯片 + 点击打开预览弹窗。
	h.app.sessions.AddQuote("第一段被引用的长内容\n第二行补充细节", "assistant")
	h.app.sessions.AddQuote("第二条独立引用内容", "user")
	h.settle()
	if len(h.app.Composer.Quotes) != 2 {
		t.Fatalf("应保存 2 条引用，实际 %d", len(h.app.Composer.Quotes))
	}
	q1ID := h.app.Composer.Quotes[0].Id
	chipR := h.app.Composer.QuoteChipRect(q1ID)
	if chipR.W <= 0 || chipR.H <= 0 {
		t.Fatalf("第 1 条引用应落位为输入框行内引文芯片：rect=%+v input=%q", chipR, h.app.Composer.Input)
	}
	h.tester.ClickAt(ui.Point{X: chipR.X + chipR.W/2, Y: chipR.Y + chipR.H/2})
	h.settle()
	if !h.tester.HasText("第二行补充细节") || h.tester.HasText("助手消息") {
		t.Fatalf("点击行内引文芯片应弹出精简完整引文预览（无底部来源文字），画面上是 %q", h.tester.Texts())
	}
	popR, ok2 := h.tester.Find("对话引用")
	if !ok2 || popR.Y+popR.H > chipR.Y {
		t.Fatalf("引文预览弹窗应锚定在行内引文芯片上方：chip=%v pop=%v", chipR, popR)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 3. 图片附件 56×56 缩略图点击打开看图器，多图翻页、单击图片本体切换缩放，Esc 关闭。
	att1, err := deskmedia.SaveImageAttachment(&h.app.App, "shot-1.png", makeDemoPNG(t, 120, 80, color.RGBA{40, 120, 220, 255}, color.RGBA{20, 60, 140, 255}), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	att2, err := deskmedia.SaveImageAttachment(&h.app.App, "shot-2.png", makeDemoPNG(t, 120, 80, color.RGBA{220, 110, 60, 255}, color.RGBA{140, 40, 20, 255}), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	h.app.Composer.Attachments = append(h.app.Composer.Attachments, att1, att2)
	h.notifyAll()
	h.settle()

	tile1, ok := h.tester.Find("预览图片：shot-1.png")
	if !ok || tile1.W != 56 || tile1.H != 56 {
		t.Fatalf("输入框图片附件应为 56×56 正方形缩略图：ok=%v rect=%v", ok, tile1)
	}
	if err := h.tester.Click("预览图片：shot-1.png"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil || h.app.MainWindow().Lightbox.Active.Index != 0 || !h.tester.HasText("1 / 2") {
		t.Fatalf("点击缩略图应打开全屏看图器并显示页码，画面上是 %q", h.tester.Texts())
	}
	if slices.Contains(h.tester.Texts(), "shot-1.png") {
		t.Fatalf("全屏看图器放大时不应显示图片名称，画面上是 %q", h.tester.Texts())
	}
	// 新交互规范：1× 预览态单击图片本体放大到 2×（不关闭），放大态再单击回正 1×。
	h.tester.ClickAt(ui.Point{X: 620, Y: 380})
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil || h.app.MainWindow().Lightbox.Active.Scale <= 1.05 {
		t.Fatal("1× 预览态单击图片本体应放大且不关闭看图器")
	}
	h.tester.ClickAt(ui.Point{X: 620, Y: 380})
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil || h.app.MainWindow().Lightbox.Active.Scale > 1.05 {
		t.Fatal("放大态再单击图片本体应回正 1× 且不关闭看图器")
	}
	// 新交互下单击不再关闭，改按 Esc 关闭后重新打开验证多图翻页。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().Lightbox.Active != nil {
		t.Fatal("按 Esc 应关闭看图器")
	}
	// 重新打开并点下一张切到 2 / 2，随后 Esc 关闭看图器。
	if err := h.tester.Click("预览图片：shot-1.png"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("下一张"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil || h.app.MainWindow().Lightbox.Active.Index != 1 || !h.tester.HasText("2 / 2") {
		t.Fatalf("点击下一张应切到第 2 张，画面上是 %q", h.tester.Texts())
	}
	if slices.Contains(h.tester.Texts(), "shot-2.png") {
		t.Fatalf("切换图片后全屏看图器仍不应显示图片名称，画面上是 %q", h.tester.Texts())
	}
	// 放大态点击图片本体回正 1× 不误关，按 Esc 关闭看图器。
	h.tester.Key(0, ui.KeyEqual)
	h.settle()
	h.tester.ClickAt(ui.Point{X: 620, Y: 380})
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil {
		t.Fatal("放大态单击图片本体不应误关看图器")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().Lightbox.Active != nil {
		t.Fatal("按 Esc 应关闭看图器")
	}
}

func TestChatPhase1MarkdownHooksTableAndLightboxZoomSave(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	projDir := t.TempDir()
	goFile := filepath.Join(projDir, "demo.go")
	_ = os.WriteFile(goFile, []byte("package demo\n\nfunc hello() {\n\tprintln(\"hi\")\n}\n"), 0o644)
	imgFile := filepath.Join(projDir, "chart.png")
	_ = os.WriteFile(imgFile, makeDemoPNG(t, 80, 60, color.RGBA{60, 140, 220, 255}, color.RGBA{30, 80, 160, 255}), 0o644)
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "Markdown 钩子与表格", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查文件链接、图片与表格"}}, Timestamp: now - 5000},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{{
				Type: "text",
				Text: "请看 `demo.go:3` 和 [源码](demo.go#L4)。\n\n![示例图](chart.png)\n\n| 列名 | 说明 |\n| --- | --- |\n| alpha | 一段用于测试表格横滚与换行切换的较长文字内容 |\n",
			}},
			StopReason: llm.StopDone,
			Timestamp:  now - 2000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, s.ID, h.app.Projects[0].ID)
	h.applyUntil("加载 Markdown 钩子会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	ref := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, projDir, "demo.go:3")
	if !ref.Ok || ref.Line != 3 || ref.AbsPath != goFile {
		t.Fatalf("工作区文件引用解析异常：%+v", ref)
	}
	h.app.Composer.Md.OnLink(chatfilelink.EncodeFileLinkDest(goFile, 3))
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("点击 Markdown 文件芯片应打开右侧文件预览面板")
	}

	src, err := h.app.Composer.Md.LoadImage("chart.png")
	if err != nil || src == nil {
		t.Fatalf("Markdown LoadImage 应成功解码本地图片：src=%v err=%v", src, err)
	}

	if !h.tester.HasText("列名") || !h.tester.HasText("alpha") {
		t.Fatalf("自定义 Markdown 表格未正常渲染，画面上是 %q", h.tester.Texts())
	}

	att, err := deskmedia.SaveImageAttachment(&h.app.App, "export-me.png", makeDemoPNG(t, 64, 64, color.RGBA{90, 180, 120, 255}, color.RGBA{40, 110, 80, 255}), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	savedDst := filepath.Join(t.TempDir(), "saved.png")
	h.app.Host.SaveFileDialog = func(_ mygo.SaveDialogOptions) (string, error) { return savedDst, nil }
	h.app.OpenImageLightbox([]state.LightboxImage{{Title: "export-me.png", Path: att.MediaPath}}, 0)
	h.settle()
	if !h.tester.HasText("100%") {
		t.Fatalf("看图器应显示初始缩放百分比 100%%，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("放大"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("125%") {
		t.Fatalf("点击放大后应更新为 125%%，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("另存为"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("等待图片另存为落盘", func() bool {
		_, statErr := os.Stat(savedDst)
		return statErr == nil
	})
	h.app.CloseImageLightbox()
}
