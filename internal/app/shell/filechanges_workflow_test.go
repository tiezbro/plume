// filechanges_workflow_test.go 端到端验证 P4-05 文件交付卡渲染、右侧审核面板、交付卡单文件撤销与连文件撤回全有或全无语义。
package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func seedSessionWithFileChange(t *testing.T, h *harness, cwd, relPath, beforeContent, afterContent string) (string, *state.SessionView, string, int) {
	t.Helper()
	absPath := filepath.Join(cwd, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(absPath, []byte(beforeContent), 0o644); err != nil {
		t.Fatalf("write before: %v", err)
	}
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.CWD = cwd
	sess.Title = "交付测试"
	h.app.Sessions = []session.Summary{sess}

	mgr := h.app.AgentRuntime.Workflow.FileChanges
	rel, beforePtr, beforeStat, warn, err := mgr.CaptureBeforeToolWrite(absPath, "")
	if err != nil {
		t.Fatalf("capture before: %v", err)
	}
	if err := os.WriteFile(absPath, []byte(afterContent), 0o644); err != nil {
		rel()
		t.Fatalf("write after: %v", err)
	}
	ref := mgr.RecordAfterToolWrite(sess.ID, cwd, absPath, beforePtr, beforeStat, afterContent, warn)
	rel()
	if ref == nil || len(ref.IDs) == 0 {
		t.Fatalf("expected recorded FileChangeRef, got %+v", ref)
	}

	if err := h.app.RT.Data.Store.Append(context.Background(), sess.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "请修改配置文件"}},
	}); err != nil {
		t.Fatalf("append user: %v", err)
	}
	if err := h.app.RT.Data.Store.Append(context.Background(), sess.ID, llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.Content{
			{Type: "tool_use", ID: "call-1", Name: "write", Input: []byte(`{"path":"` + relPath + `"}`)},
		},
	}); err != nil {
		t.Fatalf("append asst: %v", err)
	}
	if err := h.app.RT.Data.Store.Append(context.Background(), sess.ID, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "call-1", Text: "ok", Changes: ref},
		},
	}); err != nil {
		t.Fatalf("append tool_result: %v", err)
	}
	if err := h.app.RT.Data.Store.Append(context.Background(), sess.ID, llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "text", Text: "已经修改完成。"}},
	}); err != nil {
		t.Fatalf("append final: %v", err)
	}

	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请修改配置文件", Done: true},
			{
				Id:   2,
				Seq:  1,
				Text: "已经修改完成。",
				Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "call-1", Name: "write", Done: true, Changes: ref},
				},
			},
			{Id: 3, Seq: 3, Text: "全部就绪。", Done: true},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	return sess.ID, view, absPath, 0
}

func TestDeliveryCardRenderAndReviewPanelOpen(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	cwd := t.TempDir()

	_, view, absPath, _ := seedSessionWithFileChange(t, h, cwd, "cfg/app.toml", "mode = 'dev'\n", "mode = 'prod'\n")
	h.settle()
	h.applyUntil("等待异步交付卡摘要加载", func() bool {
		if h.app.AgentRuntime.Workflow.Delivery == nil {
			return false
		}
		for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
			if e != nil && len(e.Summary.Files) > 0 && e.PendingSig == "" {
				return true
			}
		}
		return false
	})
	h.settle()

	if !h.tester.HasText("已修改 1 个文件") {
		t.Fatalf("轮末应渲染文件交付卡标题，当前画面文本：%q", h.tester.Texts())
	}
	if h.tester.HasText("app.toml") {
		t.Fatalf("文件交付卡默认应收起为单行摘要栏，当前画面文本：%q", h.tester.Texts())
	}
	if err := h.tester.Click("已修改 1 个文件"); err != nil {
		t.Fatalf("点击交付卡顶栏展开失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText("app.toml") {
		t.Fatalf("点击顶栏展开后应展示修改后的文件名 app.toml，当前画面文本：%q", h.tester.Texts())
	}

	// 点击交付卡「审核」打开隐藏的 PanelReview 面板。
	if err := h.tester.Click("审核"); err != nil {
		t.Fatalf("应能点击交付卡「审核」按钮: %v，当前画面文本：%q", err, h.tester.Texts())
	}
	h.settle()

	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("点击审核后应展开右侧面板")
	}
	revTab, ok := h.findPanelTab(state.PanelReview)
	if !ok {
		t.Fatalf("应打开隐藏 PanelReview 审核标签，实际=%+v", h.panelTabs())
	}
	var entry *statewf.DeliveryEntry
	for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
		if e != nil && len(e.Summary.Files) == 1 {
			entry = e
			break
		}
	}
	if entry == nil {
		t.Fatalf("应存在含 1 个变更文件的交付卡摘要，tab=%+v", revTab)
	}

	// 验证单文件撤销流程：请求确认 -> 确认执行 -> 磁盘回滚。
	f := entry.Summary.Files[0]
	turnhost.RequestDeliveryUndo(&h.app.App, view.Id, cwd, entry.TurnKey, f.DisplayPath, f.ChangeIDs)
	h.settle()
	if h.app.AgentRuntime.Workflow.UndoConfirm == nil {
		t.Fatalf("应弹出交付卡撤销确认框")
	}
	turnhost.ExecuteDeliveryUndo(&h.app.App, &h.app.turnHost)
	h.applyUntil("交付卡单文件撤销完成", func() bool {
		got, err := os.ReadFile(absPath)
		return err == nil && string(got) == "mode = 'dev'\n"
	})
}

func TestDeliveryCardHiddenWhenNoNetFilesDespiteWarnings(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	cwd := t.TempDir()

	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.CWD = cwd
	sess.Title = "零文件告警回归"
	h.app.Sessions = []session.Summary{sess}

	// 快照 ID 缺失会产生 Warnings 非空但 Files 为空的 Summary，绝不能渲染「已修改 0 个文件」卡片。
	missingRef := &llm.FileChangeRef{
		IDs:     []string{"00000000-0000-4000-8000-000000000001"},
		Warning: "命令执行前已有超过 200 个未提交改动文件，本次命令变更未完整记录",
	}
	h.app.Views[sess.ID] = &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "跑测试", Done: true},
			{
				Id: 2, Seq: 1, Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "call-1", Name: "bash", Done: true, Changes: missingRef},
				},
			},
			{Id: 3, Seq: 2, Text: "测试已完成，无源码改动。", Done: true},
		},
	}
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	h.settle()
	h.applyUntil("等待异步交付摘要收敛", func() bool {
		if h.app.AgentRuntime.Workflow.Delivery == nil {
			return false
		}
		for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
			if e != nil && e.Signature != "" && e.PendingSig == "" {
				return true
			}
		}
		return false
	})
	h.settle()

	if h.tester.HasText("已修改 0 个文件") {
		t.Fatalf("净变更文件数为 0 时绝不应渲染「已修改 0 个文件」交付卡，画面=%q", h.tester.Texts())
	}
	if h.tester.HasText("命令执行前已有超过 200 个未提交改动文件") {
		t.Fatalf("净变更文件数为 0 时不应仅因警告渲染交付卡横幅，画面=%q", h.tester.Texts())
	}
}

func TestDeliveryCardVisualParityWithElectron(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_DELIVERY_VISUAL_DIR"))
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.tester.SetDark(false)
	cwd := t.TempDir()

	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.CWD = cwd
	sess.Title = "交付卡视觉对齐"
	h.app.Sessions = []session.Summary{sess}

	mgr := h.app.AgentRuntime.Workflow.FileChanges
	files := []struct {
		rel    string
		before string
		after  string
	}{
		{"cfg/app.toml", "mode = 'dev'\n", "mode = 'prod'\nport = 8080\n"},
		{"internal/app/chat/delivery.go", "package chat\n\nfunc old() {}\n", "package chat\n\nfunc next() {}\nfunc extra() {}\n"},
		{"internal/ui/tokens/icons.go", "package icons\n", "package icons\nvar FileDiff = 1\n"},
		{"README.md", "# Plume\nold line\n", "# Plume\nnew line\n"},
	}
	var toolCalls []*state.ToolCallEntry
	var firstAbsPath string
	for i, spec := range files {
		absPath := filepath.Join(cwd, spec.rel)
		if i == 0 {
			firstAbsPath = absPath
		}
		if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(absPath, []byte(spec.before), 0o644); err != nil {
			t.Fatalf("write before: %v", err)
		}
		rel, beforePtr, beforeStat, warn, err := mgr.CaptureBeforeToolWrite(absPath, "")
		if err != nil {
			t.Fatalf("capture before: %v", err)
		}
		if err := os.WriteFile(absPath, []byte(spec.after), 0o644); err != nil {
			rel()
			t.Fatalf("write after: %v", err)
		}
		ref := mgr.RecordAfterToolWrite(sess.ID, cwd, absPath, beforePtr, beforeStat, spec.after, warn)
		rel()
		toolCalls = append(toolCalls, &state.ToolCallEntry{
			Id: fmt.Sprintf("call-%d", i), Name: "write", Done: true, Changes: ref,
		})
	}
	h.app.Views[sess.ID] = &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请更新这四个文件", Done: true},
			{Id: 2, Seq: 1, Done: true, ToolCalls: toolCalls},
			{Id: 3, Seq: 2, Text: "已完成全部 4 处修改，并对齐了旧版样式。", Done: true},
		},
	}
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	h.settle()
	h.applyUntil("等待 4 文件交付卡异步摘要加载", func() bool {
		if h.app.AgentRuntime.Workflow.Delivery == nil {
			return false
		}
		for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
			if e != nil && len(e.Summary.Files) == 4 && e.PendingSig == "" {
				return true
			}
		}
		return false
	})
	h.settle()
	saveTopbarCropPNG(t, outDir, "01_light_collapsed", h.tester.Image())

	// 1. 默认收起态：顶栏按钮顺序（先「撤销」再「审核」），且不渲染文件行与旧展开底栏。
	m := locales.In("zh")
	undoRect, okUndo := h.tester.Find("撤销")
	reviewRect, okReview := h.tester.Find("审核")
	if !okUndo || !okReview {
		t.Fatalf("全部文件可撤时顶栏应同时渲染「撤销」与「审核」，undo=%v review=%v 画面=%q", okUndo, okReview, h.tester.Texts())
	}
	if !(undoRect.X < reviewRect.X) {
		t.Fatalf("「撤销」应在「审核」左侧，undo=%+v review=%+v", undoRect, reviewRect)
	}
	if h.tester.HasText("app.toml") || h.tester.HasText(m.DeliveryShowMoreFiles(1)) {
		t.Fatalf("交付卡默认应收起为单行摘要栏且不露出二级展开栏，画面=%q", h.tester.Texts())
	}

	// 2. 点击顶栏标题展开全部 4 个文件，并移开指针避免停留触发悬停 Diff 弹层。
	if err := h.tester.Click(m.DeliveryCardTitle(4)); err != nil {
		t.Fatalf("点击交付卡顶栏展开失败：%v", err)
	}
	h.tester.MoveTo(ui.Point{X: 2, Y: 2})
	h.settle()
	if !h.tester.HasText("icons.go") {
		t.Fatalf("点击顶栏展开后应一次性露出全部 4 个文件含 icons.go，画面=%q", h.tester.Texts())
	}

	// 3. 文件行排版：目录前缀 cfg/ 在文件名 app.toml 左侧且同一行，无 M/A/D 字母徽标。
	dirRect, okDir := h.tester.Find("cfg/")
	nameRect, okName := h.tester.Find("app.toml")
	if !okDir || !okName {
		t.Fatalf("文件行应分别渲染目录前缀 cfg/ 与文件名 app.toml，dir=%v name=%v 画面=%q", okDir, okName, h.tester.Texts())
	}
	if !(dirRect.X < nameRect.X) || dirRect.Y-nameRect.Y > 4 || nameRect.Y-dirRect.Y > 4 {
		t.Fatalf("目录前缀应在文件名左侧且同基线，dir=%+v name=%+v", dirRect, nameRect)
	}
	for _, badge := range []string{"M", "A", "D"} {
		if slices.Contains(h.tester.Texts(), badge) {
			t.Fatalf("文件行不应渲染多余的 %s 状态字母徽标，画面=%q", badge, h.tester.Texts())
		}
	}
	saveTopbarCropPNG(t, outDir, "02_light_expanded", h.tester.Image())

	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.app.Signals.Notify()
	h.tester.SetDark(true)
	h.settle()
	saveTopbarCropPNG(t, outDir, "03_dark_expanded", h.tester.Image())

	// 4. 文件在外部被改写后变为不可撤：顶栏「撤销」按钮自动隐藏（对齐 Electron files.every(canUndo)），保留「审核」。
	if err := os.WriteFile(firstAbsPath, []byte("mode = 'external'\n"), 0o644); err != nil {
		t.Fatalf("external edit: %v", err)
	}
	h.app.AgentRuntime.Workflow.Delivery.Bump()
	h.app.Signals.Notify()
	h.settle()
	h.applyUntil("等待外部修改后刷新 CanUndo=false", func() bool {
		for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
			if e == nil || len(e.Summary.Files) != 4 || e.PendingSig != "" {
				continue
			}
			for _, f := range e.Summary.Files {
				if f.DisplayPath == "cfg/app.toml" && !f.CanUndo {
					return true
				}
			}
		}
		return false
	})
	h.settle()
	saveTopbarCropPNG(t, outDir, "04_dark_no_undo", h.tester.Image())
	if h.tester.HasText("撤销") {
		t.Fatalf("存在不可撤销文件时顶栏应隐藏整轮「撤销」按钮，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText("审核") {
		t.Fatalf("存在不可撤销文件时顶栏仍应保留「审核」按钮，画面=%q", h.tester.Texts())
	}
}

func TestRevertWithFilesAllOrNothingAndRestore(t *testing.T) {
	t.Run("blocked_external_edit_keeps_messages", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		cwd := t.TempDir()

		_, view, absPath, _ := seedSessionWithFileChange(t, h, cwd, "main.go", "package main\n// v1\n", "package main\n// v2\n")
		if err := os.WriteFile(absPath, []byte("package main\n// edited externally\n"), 0o644); err != nil {
			t.Fatalf("external edit: %v", err)
		}
		turnhost.RequestRevertWithFiles(&h.app.App, view.Messages[0], true, nil)
		h.applyUntil("外部修改预演完成", func() bool {
			return h.app.AgentRuntime.Workflow.RevertModal != nil && !h.app.AgentRuntime.Workflow.RevertModal.Checking
		})
		st := h.app.AgentRuntime.Workflow.RevertModal
		if st == nil || st.Plan.AllSafe() {
			t.Fatalf("外部修改后预演不应判定为 AllSafe，实际=%+v", st)
		}
		turnhost.ExecuteRevertWithFiles(&h.app.App, &h.app.turnHost, true, nil)
		h.applyUntil("拒绝连文件撤回回写完成", func() bool {
			return !view.Truncating && h.app.AgentRuntime.Workflow.RevertModal != nil && !h.app.AgentRuntime.Workflow.RevertModal.Submitting
		})
		if len(view.Messages) != 3 {
			t.Fatalf("连文件撤回失败时严禁截断对话消息，剩余=%d", len(view.Messages))
		}
		if h.app.AgentRuntime.Workflow.RevertModal == nil {
			t.Fatalf("连文件撤回失败时应保留弹窗以便用户改选「仅撤回消息」")
		}
	})

	t.Run("safe_revert_restores_disk_and_draft", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		cwd := t.TempDir()

		sid, view, absPath, userSeq := seedSessionWithFileChange(t, h, cwd, "main.go", "package main\n// v1\n", "package main\n// v2\n")
		turnhost.RequestRevertWithFiles(&h.app.App, view.Messages[0], true, nil)
		h.applyUntil("全安全预演完成", func() bool {
			return h.app.AgentRuntime.Workflow.RevertModal != nil && !h.app.AgentRuntime.Workflow.RevertModal.Checking
		})
		st := h.app.AgentRuntime.Workflow.RevertModal
		if st == nil || !st.Plan.AllSafe() {
			t.Fatalf("干净文件预演应判定 AllSafe=true，实际=%+v", st)
		}
		h.settle()
		if !h.tester.HasText("连文件一起撤回") || !h.tester.HasText("仅撤回消息") {
			t.Fatalf("双按钮确认框应同时渲染「连文件一起撤回」与「仅撤回消息」，当前画面=%q", h.tester.Texts())
		}

		turnhost.ExecuteRevertWithFiles(&h.app.App, &h.app.turnHost, true, nil)
		h.applyUntil("连文件撤回执行完成", func() bool {
			return h.app.AgentRuntime.Workflow.RevertModal == nil && len(view.Messages) == 0
		})
		got, err := os.ReadFile(absPath)
		if err != nil {
			t.Fatalf("read reverted file: %v", err)
		}
		if string(got) != "package main\n// v1\n" {
			t.Fatalf("连文件撤回后磁盘应回到 v1，实际=%q", string(got))
		}
		if len(view.Messages) != 0 {
			t.Fatalf("截断 userSeq=%d 后应移除该消息及后续回复，实际剩余=%d", userSeq, len(view.Messages))
		}
		if !strings.Contains(h.app.Composer.Input, "请修改配置文件") && !strings.Contains(h.app.Composer.PendingDraft, "请修改配置文件") {
			t.Fatalf("撤回后应恢复原用户草稿，input=%q pending=%q", h.app.Composer.Input, h.app.Composer.PendingDraft)
		}
		msgs, err := h.app.RT.Data.Store.Messages(context.Background(), sid)
		if err != nil || len(msgs) != 0 {
			t.Fatalf("数据库记录应同步截断，err=%v len=%d", err, len(msgs))
		}
	})
}
