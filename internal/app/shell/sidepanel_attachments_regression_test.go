// sidepanel_attachments_regression_test.go 端到端真渲染回归测试：覆盖侧边聊天与子智能体（活跃/只读）的
// 拖拽文件、Cmd+V 粘贴图片与访达文件（含文件优先于图标 TIFF）、+ 按钮选文件与主聊天零污染隔离。
package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	"plume/internal/app/state"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	subagentsdomain "plume/internal/plugin/builtin/collab/subagents"
)

func findAccessInfoWithin(t *ui.Tester, label string, container ui.Rect) (ui.AccessInfo, bool) {
	for _, info := range t.AccessAll() {
		if info.Name != label || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		cx := info.Bounds.X + info.Bounds.W/2
		cy := info.Bounds.Y + info.Bounds.H/2
		if cx >= container.X && cx <= container.X+container.W && cy >= container.Y && cy <= container.Y+container.H {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func findAccessBoundsWithin(t *ui.Tester, label string, container ui.Rect) (ui.Rect, bool) {
	info, ok := findAccessInfoWithin(t, label, container)
	return info.Bounds, ok
}

func TestSidePanelAttachmentsSideChatDragPasteDialogAndSend(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	h.tester.SetLocale("zh-Hans")

	workDir := t.TempDir()
	codePath := filepath.Join(workDir, "side_note.go")
	if err := os.WriteFile(codePath, []byte("package side\nfunc Hi() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dialogPath := filepath.Join(workDir, "picked.md")
	if err := os.WriteFile(dialogPath, []byte("# picked doc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clipFilePath := filepath.Join(workDir, "finder_copy.txt")
	if err := os.WriteFile(clipFilePath, []byte("copied from finder\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UnixMilli()
	mainSess := seedTestSession(t, h, "主开发会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "主会话上下文"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(mainSess.ID)
	waitSessionLoaded(t, h, mainSess.ID)
	h.settle()

	// 打开右侧「侧边聊天」面板（⌥⌘S）并激活新侧聊标签页，验证 ModeChild 可写子窗格挂载。
	h.tester.Key(ui.Cmd|ui.Alt, ui.KeyS)
	h.settle()
	h.app.openSideChatSession(mainSess.ID, "")
	h.applyUntil("纯契约 side-chat 面板就绪并挂载可写子窗格", func() bool {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		return h.app.Panels.PanelOpen && h.app.ActivePanelTab() != nil &&
			h.app.ActivePanelTab().Kind == state.PanelTabKind(prefs.CanonicalPanelKindSideChat) &&
			len(h.app.Composer.VisibleChildPanes) == 1 &&
			h.app.Composer.VisibleChildPanes[0].PaneRect.W > 0
	})
	sidePane := h.app.Composer.VisibleChildPanes[0]

	// 1. 元素级拖拽文件到侧边聊天区：落入 sidePane，主聊天零污染，焦点落在侧边聊天输入框。
	dropX := sidePane.PaneRect.X + sidePane.PaneRect.W/2
	dropY := sidePane.PaneRect.Y + sidePane.PaneRect.H/2
	if !h.tester.DropFiles(ui.Point{X: dropX, Y: dropY}, codePath) {
		t.Fatalf("拖拽文件到侧边聊天 (%.1f, %.1f) 应被子窗格消费", dropX, dropY)
	}
	h.settle()
	if len(h.app.Composer.Attachments) != 0 || h.app.Composer.Input != "" {
		t.Fatalf("拖拽到侧边聊天绝不能污染主聊天输入框，mainAtts=%d mainInput=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}
	if len(sidePane.Composer.Attachments) != 1 || sidePane.Composer.Attachments[0].Name != "side_note.go" {
		t.Fatalf("侧边聊天应挂载 side_note.go，got=%+v", sidePane.Composer.Attachments)
	}
	if !strings.Contains(sidePane.Composer.Input, "【side_note.go】") {
		t.Fatalf("侧边聊天输入框应插入内联芯片占位符，got=%q", sidePane.Composer.Input)
	}

	// 2. 聚焦侧边聊天输入框并 Cmd+V 粘贴图片：落入 sidePane，不污染主聊天。
	pngBytes := makeTinyPNG(t)
	h.app.Host.ReadClipboardFiles = nil
	h.app.Host.ReadClipboardImage = func() []byte { return pngBytes }
	h.tester.Key(ui.Cmd, ui.KeyV)
	h.settle()
	if len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("在侧边聊天按 Cmd+V 粘贴图片不应写入主聊天，mainAtts=%d", len(h.app.Composer.Attachments))
	}
	if len(sidePane.Composer.Attachments) != 2 || !sidePane.Composer.Attachments[1].IsImage {
		t.Fatalf("侧边聊天应新增 1 张剪贴板图片附件，got=%+v", sidePane.Composer.Attachments)
	}

	// 3. 访达文件优先于 TIFF 图标：同时有 ReadClipboardFiles 与 ReadClipboardImage 时按文件挂载，不误贴图标图片。
	h.app.Host.ReadClipboardFiles = func() ([]string, error) { return []string{clipFilePath}, nil }
	h.app.Host.ReadClipboardImage = func() []byte { return pngBytes }
	h.tester.Key(ui.Cmd, ui.KeyV)
	h.settle()
	if len(sidePane.Composer.Attachments) != 3 {
		t.Fatalf("侧边聊天应追加剪贴板文件附件，got=%d", len(sidePane.Composer.Attachments))
	}
	gotFinderAtt := sidePane.Composer.Attachments[2]
	if gotFinderAtt.IsImage || gotFinderAtt.Name != "finder_copy.txt" {
		t.Fatalf("访达复制非图片文件应按真实文件挂载而非图标图片，got=%+v", gotFinderAtt)
	}
	if len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("访达粘贴文件到侧边聊天不应污染主聊天，mainAtts=%d", len(h.app.Composer.Attachments))
	}

	// 4. 点击侧边聊天输入框内的「+」附件按钮：文件对话框选中文件落入 sidePane。
	h.app.Host.OpenFileDialog = func(_ mygo.OpenDialogOptions) ([]string, error) {
		return []string{dialogPath}, nil
	}
	m := locales.In("zh-Hans")
	attRect, ok := findAccessBoundsWithin(h.tester, m.AppAttachDialogTitle(), sidePane.PaneRect)
	if !ok {
		t.Fatalf("未在侧边聊天区域 %+v 内找到附件按钮 %q", sidePane.PaneRect, m.AppAttachDialogTitle())
	}
	h.tester.ClickAt(ui.Point{X: attRect.X + attRect.W/2, Y: attRect.Y + attRect.H/2})
	h.applyUntil("侧边聊天文件对话框回调落位", func() bool {
		return len(sidePane.Composer.Attachments) == 4
	})
	if sidePane.Composer.Attachments[3].Name != "picked.md" {
		t.Fatalf("侧边聊天第 4 份附件应为 picked.md，got=%+v", sidePane.Composer.Attachments[3])
	}
	if len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("侧边聊天 + 选文件不应污染主聊天，mainAtts=%d", len(h.app.Composer.Attachments))
	}

	// 5. 在侧边聊天按 Enter 发送：附件随消息发入侧边会话，而非主会话。
	var sentViewID string
	var sentAttCount int
	sendCapture := func(v *state.SessionView, _ bool, _ string, atts []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) {
		if v != nil {
			sentViewID = v.Id
		}
		sentAttCount = len(atts)
	}
	h.app.chat.composer.SendMessageToViewWithDelivery = sendCapture
	h.app.builtinHost.SendMessageToViewWithDelivery = sendCapture
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if sentViewID != sidePane.SessionID || sentAttCount != 4 {
		t.Fatalf("侧边聊天发送应携带 4 份附件进入侧边会话 %q，实际 view=%q atts=%d", sidePane.SessionID, sentViewID, sentAttCount)
	}
	if len(sidePane.Composer.Attachments) != 0 {
		t.Fatalf("发送后应清空侧边聊天草稿附件，got=%d", len(sidePane.Composer.Attachments))
	}
}

func TestSidePanelAttachmentsSubagentsActiveAndReadOnly(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	h.tester.SetLocale("zh-Hans")

	workDir := t.TempDir()
	specPath := filepath.Join(workDir, "task_spec.txt")
	if err := os.WriteFile(specPath, []byte("subagent attachment spec\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UnixMilli()
	mainSess := seedTestSession(t, h, "子智能体宿主会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "派发子任务"}}, Timestamp: now - 1000},
	})
	childSess, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{
		ParentID: mainSess.ID,
		Owner:    subagentsdomain.PluginID,
		CWD:      workDir,
		Title:    "@explore · 检查路由",
	})
	if err != nil {
		t.Fatalf("创建子智能体会话失败: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, childSess)
	h.app.Views[childSess.ID] = &state.SessionView{
		Id: childSess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请分析附件", Done: true},
		},
	}

	task := delivery.TaskRecord{
		ID:              "sa-attach-1",
		ParentSessionID: mainSess.ID,
		ChildSessionID:  childSess.ID,
		ToolCallID:      "call-attach-1",
		Owner:           subagentsdomain.PluginID,
		Origin:          delivery.TaskOriginLocal,
		Agent:           "explore",
		Description:     "检查附件路由",
		Prompt:          "检查附件路由",
		CWD:             workDir,
		Model:           "company/b",
		State:           delivery.TaskRunning,
	}
	if err := h.app.RT.Collab.Tasks().Upsert(task); err != nil {
		t.Fatalf("写入活跃子任务失败: %v", err)
	}

	h.app.sessions.OpenSession(mainSess.ID)
	waitSessionLoaded(t, h, mainSess.ID)
	h.settle()

	// 活跃子任务 0→1 自动展板后，先收起再验证全局快捷键 ⌥⌘U 打开右侧纯契约「子智能体」面板。
	if h.app.Panels.PanelOpen {
		h.app.Panels.PanelOpen = false
		h.app.Signals.Notify()
		h.settle()
	}
	h.tester.Key(ui.Cmd|ui.Alt, ui.KeyU)
	h.applyUntil("纯契约 subagents 面板就绪并挂载可写子窗格", func() bool {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		return h.app.Panels.PanelOpen && h.app.ActivePanelTab() != nil &&
			h.app.ActivePanelTab().Kind == state.PanelTabKind(prefs.CanonicalPanelKindSubagents) &&
			len(h.app.Composer.VisibleChildPanes) == 1 &&
			h.app.Composer.VisibleChildPanes[0].PaneRect.W > 0
	})
	saPane := h.app.Composer.VisibleChildPanes[0]

	// 1. 拖拽文件到活跃子智能体：落入 saPane，主聊天零污染。
	dropX := saPane.PaneRect.X + saPane.PaneRect.W/2
	dropY := saPane.PaneRect.Y + saPane.PaneRect.H/2
	if !h.tester.DropFiles(ui.Point{X: dropX, Y: dropY}, specPath) {
		t.Fatalf("拖拽文件到活跃子智能体 (%.1f, %.1f) 应被消费", dropX, dropY)
	}
	h.settle()
	if len(h.app.Composer.Attachments) != 0 || h.app.Composer.Input != "" {
		t.Fatalf("拖拽到活跃子智能体不应污染主聊天，mainAtts=%d mainInput=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}
	if len(saPane.Composer.Attachments) != 1 || saPane.Composer.Attachments[0].Name != "task_spec.txt" {
		t.Fatalf("活跃子智能体应挂载 task_spec.txt，got=%+v", saPane.Composer.Attachments)
	}

	// 2. 在活跃子智能体输入框按 Cmd+V 粘贴图片：落入 saPane，主聊天零污染。
	pngBytes := makeTinyPNG(t)
	h.app.Host.ReadClipboardFiles = nil
	h.app.Host.ReadClipboardImage = func() []byte { return pngBytes }
	h.tester.Key(ui.Cmd, ui.KeyV)
	h.settle()
	if len(saPane.Composer.Attachments) != 2 || !saPane.Composer.Attachments[1].IsImage {
		t.Fatalf("活跃子智能体应挂载粘贴图片，got=%+v", saPane.Composer.Attachments)
	}
	if len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("粘贴图片到活跃子智能体不应污染主聊天，mainAtts=%d", len(h.app.Composer.Attachments))
	}

	// 3. 子任务结束后切为完成禁用态：VisibleChildPanes 清空，禁用态输入框附件按钮不可点击，窗口级 dispatchFileDrop 被拦截且不误挂主聊天。
	task.State = delivery.TaskDone
	if err := h.app.RT.Collab.Tasks().Upsert(task); err != nil {
		t.Fatalf("更新子任务完成态失败: %v", err)
	}
	h.app.openSubagentTask(mainSess.ID, task.ID)
	h.applyUntil("只读子智能体清空可写子窗格登记", func() bool {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		return len(h.app.Composer.VisibleChildPanes) == 0
	})
	m := locales.In("zh-Hans")
	attInfo, ok := findAccessInfoWithin(h.tester, m.AppAttachDialogTitle(), h.panelRect())
	if !ok {
		t.Fatalf("完成态子智能体应保留禁用态 SteerMode 附件按钮（%s）", m.AppAttachDialogTitle())
	}
	if !attInfo.Disabled {
		t.Fatalf("完成态子智能体附件按钮必须处于禁用态，got=%+v", attInfo)
	}
	pickCalls := 0
	h.app.Host.OpenFileDialog = func(_ mygo.OpenDialogOptions) ([]string, error) {
		pickCalls++
		return []string{specPath}, nil
	}
	h.tester.ClickAt(ui.Point{X: attInfo.Bounds.X + attInfo.Bounds.W/2, Y: attInfo.Bounds.Y + attInfo.Bounds.H/2})
	h.settle()
	if pickCalls != 0 {
		t.Fatalf("点击完成态禁用附件按钮不应打开选文件弹窗，pickCalls=%d", pickCalls)
	}
	if len(saPane.Composer.Attachments) != 2 {
		t.Fatalf("点击完成态禁用附件按钮不应追加子窗格附件，got=%d", len(saPane.Composer.Attachments))
	}
	panelCenterX := h.panelRect().X + h.panelRect().W/2
	panelCenterY := h.panelRect().Y + h.panelRect().H/2
	deskbridge.DispatchFileDrop(&h.app.App, &h.app.desktop.bridge, []string{specPath}, panelCenterX, panelCenterY)
	h.settle()
	if len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("拖放到只读子智能体面板应拦截，不应误挂到主聊天，mainAtts=%d", len(h.app.Composer.Attachments))
	}
}
