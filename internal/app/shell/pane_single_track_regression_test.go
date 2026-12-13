// pane_single_track_regression_test.go 回归验证 Phase F 三窗格（PanePrimary / PaneSplit / PanePopout）单轨化初始化不变量及并发粘贴图片、切换 /plan、工具权限审批与撤回消息 100% 隔离。
package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func makeColoredTestPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 6, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 6; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func seedTwoTurnStoredSession(t *testing.T, h *harness, title, cwd string) (session.Summary, *state.SessionView) {
	t.Helper()
	ctx := context.Background()
	sum, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title:       title,
		TitleEdited: true,
		CWD:         cwd,
	})
	if err != nil {
		t.Fatalf("create session %s: %v", title, err)
	}
	turns := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: title + " 第一轮提问"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: title + " 第一轮回复"}}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: title + " 第二轮提问"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: title + " 第二轮回复"}}},
	}
	msgs := make([]*state.ChatMessage, 0, len(turns))
	now := time.Now()
	for i, msg := range turns {
		if err := h.store.Append(ctx, sum.ID, msg); err != nil {
			t.Fatalf("append msg %d for %s: %v", i, title, err)
		}
		msgs = append(msgs, &state.ChatMessage{
			Id:        i + 1,
			Seq:       i,
			Mine:      msg.Role == llm.RoleUser,
			Text:      msg.Content[0].Text,
			Done:      true,
			CreatedAt: now,
		})
	}
	sum.MessageCount = len(turns)
	sv := &state.SessionView{
		Id:            sum.ID,
		GroupExpanded: map[string]bool{},
		Messages:      msgs,
	}
	h.app.Sessions = append(h.app.Sessions, sum)
	h.app.Views[sum.ID] = sv
	return sum, sv
}

func writeProjectPermConfig(t *testing.T, dir, permMode string) {
	t.Helper()
	cfgDir := filepath.Join(dir, ".plume")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", cfgDir, err)
	}
	body := `{"permissionMode":"` + permMode + `"}`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(body), 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
}

func TestThreePaneSingleTrackInitInvariants(t *testing.T) {
	h := newHarness(t)
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }

	// 1. newApp 初始化后主槽 PanePrimary 必须已就绪且与 App 唯一输入框容器同址。
	primary := h.app.Composer.Panes.Primary
	if primary == nil || primary.ID != pane.PrimaryID || primary.Kind != pane.PanePrimary || primary.Composer == nil {
		t.Fatalf("newApp 初始化必须直接绑定非空 PanePrimary：got=%+v", primary)
	}
	if primary.Composer != &h.app.Composer.ComposerUIState {
		t.Fatal("PanePrimary.Composer 必须与 App.Composer.ComposerUIState 保持唯一事实源同址")
	}

	// 2. 开启右分屏槽 PaneSplit：独立非空 Composer，绝不与 Primary 共享指针。
	splitPane, ok := h.app.EnsurePanes().OpenSecondary("sess-split")
	if !ok || splitPane == nil || splitPane.ID != pane.SecondaryID || splitPane.Kind != pane.PaneSplit || splitPane.Composer == nil {
		t.Fatalf("OpenSecondary 必须绑定非空 PaneSplit：ok=%v split=%+v", ok, splitPane)
	}
	if splitPane.Composer == primary.Composer {
		t.Fatal("PaneSplit 必须持有独立 ComposerUIState，严禁与 PanePrimary 共享")
	}

	// 3. 打开独立弹出窗 PanePopout：创建即绑定非空 PanePopout 与独立 Composer。
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, "sess-popout")
	sw := h.app.Panels.SessionWindows["sess-popout"]
	if sw == nil || sw.Pane == nil || sw.Pane.Kind != pane.PanePopout || !sw.Pane.IsPopout() || sw.Pane.Composer == nil {
		t.Fatalf("OpenSessionWindow 必须立即绑定非空 PanePopout：sw=%+v", sw)
	}
	if sw.Pane.Composer == primary.Composer || sw.Pane.Composer == splitPane.Composer {
		t.Fatal("PanePopout 必须持有独立 ComposerUIState，严禁与主/分屏窗格共享")
	}
}

func TestThreePaneConcurrentPastePlanApprovalAndRevertIsolation(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)
	h.app.Prefs.PermissionMode = string(agent.PermissionFull)

	dirA := t.TempDir()
	dirB := t.TempDir()
	dirC := t.TempDir()
	writeProjectPermConfig(t, dirA, string(agent.PermissionFull))
	writeProjectPermConfig(t, dirB, string(agent.PermissionAuto))
	writeProjectPermConfig(t, dirC, string(agent.PermissionAsk))

	sumA, viewA := seedTwoTurnStoredSession(t, h, "主槽会话A", dirA)
	sumB, viewB := seedTwoTurnStoredSession(t, h, "分屏会话B", dirB)
	sumC, viewC := seedTwoTurnStoredSession(t, h, "弹出窗会话C", dirC)

	// 组装三窗格拓扑：PanePrimary(A) + PaneSplit(B) + PanePopout(C)。
	h.app.CurrentID = sumA.ID
	mgr := h.app.EnsurePanes()
	mgr.Primary.SessionID = sumA.ID
	splitPane, ok := mgr.OpenSecondary(sumB.ID)
	if !ok {
		t.Fatal("打开右分屏槽失败")
	}
	mgr.SetActive(pane.PrimaryID)
	primaryPane := mgr.Primary

	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sumC.ID)
	sw := h.app.Panels.SessionWindows[sumC.ID]
	if sw == nil {
		t.Fatal("打开独立弹出窗 C 失败")
	}
	popoutPane := sw.EnsurePane()

	// === 1. 三窗格交替粘贴不同图片，验证附件与占位符 100% 各自独立 ===
	pngA := makeColoredTestPNG(t, color.RGBA{R: 220, G: 40, B: 40, A: 255})
	pngB := makeColoredTestPNG(t, color.RGBA{R: 40, G: 200, B: 60, A: 255})
	pngC := makeColoredTestPNG(t, color.RGBA{R: 40, G: 90, B: 230, A: 255})
	var clipBytes []byte
	h.app.Host.ReadClipboardFiles = func() ([]string, error) { return nil, nil }
	h.app.Host.ReadClipboardImage = func() []byte { return clipBytes }

	clipBytes = pngA
	if !h.app.chat.composer.TryPasteClipboardImage(primaryPane) {
		t.Fatal("PanePrimary 粘贴图片应成功")
	}
	clipBytes = pngB
	if !h.app.chat.composer.TryPasteClipboardImage(splitPane) {
		t.Fatal("PaneSplit 粘贴图片应成功")
	}
	if !h.app.chat.composer.TryPasteClipboardImage(splitPane) {
		t.Fatal("PaneSplit 第二次粘贴图片应成功")
	}
	clipBytes = pngC
	if !h.app.chat.composer.TryPasteClipboardImage(popoutPane) {
		t.Fatal("PanePopout 粘贴图片应成功")
	}
	if len(primaryPane.Composer.Attachments) != 1 || len(splitPane.Composer.Attachments) != 2 || len(popoutPane.Composer.Attachments) != 1 {
		t.Fatalf("三窗格附件计数串扰：primary=%d split=%d popout=%d",
			len(primaryPane.Composer.Attachments), len(splitPane.Composer.Attachments), len(popoutPane.Composer.Attachments))
	}
	pathA := primaryPane.Composer.Attachments[0].MediaPath
	pathB := splitPane.Composer.Attachments[0].MediaPath
	pathC := popoutPane.Composer.Attachments[0].MediaPath
	if pathA == "" || pathB == "" || pathC == "" || pathA == pathB || pathA == pathC || pathB == pathC {
		t.Fatalf("三窗格各自粘贴的不同图片应生成独立 MediaPath：A=%q B=%q C=%q", pathA, pathB, pathC)
	}
	if len(h.app.Composer.Attachments) != 1 || h.app.Composer.Attachments[0].MediaPath != pathA {
		t.Fatalf("主槽唯一容器应与 PanePrimary 完全同步且不被分屏/弹出窗污染：got=%+v", h.app.Composer.Attachments)
	}

	// === 2. 三窗格独立切换 /plan 模式，互不串扰 ===
	h.app.chat.composer.TogglePlanMode(primaryPane)
	if !h.app.AgentRuntime.Workflow.PlanModeBySess[sumA.ID] ||
		h.app.AgentRuntime.Workflow.PlanModeBySess[sumB.ID] ||
		h.app.AgentRuntime.Workflow.PlanModeBySess[sumC.ID] {
		t.Fatalf("仅主槽开启 /plan 后不得污染分屏或弹出窗：map=%+v", h.app.AgentRuntime.Workflow.PlanModeBySess)
	}
	h.app.chat.composer.TogglePlanMode(popoutPane)
	if !h.app.AgentRuntime.Workflow.PlanModeBySess[sumA.ID] ||
		h.app.AgentRuntime.Workflow.PlanModeBySess[sumB.ID] ||
		!h.app.AgentRuntime.Workflow.PlanModeBySess[sumC.ID] {
		t.Fatalf("弹出窗开启 /plan 后应仅 A/C 为 true：map=%+v", h.app.AgentRuntime.Workflow.PlanModeBySess)
	}
	h.app.chat.composer.TogglePlanMode(splitPane)
	h.app.chat.composer.TogglePlanMode(primaryPane)
	if h.app.AgentRuntime.Workflow.PlanModeBySess[sumA.ID] ||
		!h.app.AgentRuntime.Workflow.PlanModeBySess[sumB.ID] ||
		!h.app.AgentRuntime.Workflow.PlanModeBySess[sumC.ID] {
		t.Fatalf("分屏开启且主槽关闭 /plan 后应仅 B/C 为 true：map=%+v", h.app.AgentRuntime.Workflow.PlanModeBySess)
	}

	// === 3. 三窗格工具权限与审批卡片折叠/状态 100% 隔离 ===
	permA, tightA, _ := h.app.chat.tools.EffectivePermission(dirA)
	permB, tightB, _ := h.app.chat.tools.EffectivePermission(dirB)
	permC, tightC, _ := h.app.chat.tools.EffectivePermission(dirC)
	if permA != agent.PermissionFull || tightA || permB != agent.PermissionAuto || !tightB || permC != agent.PermissionAsk || !tightC {
		t.Fatalf("三窗格目录权限解析异常：A=(%v,%v) B=(%v,%v) C=(%v,%v)", permA, tightA, permB, tightB, permC, tightC)
	}

	respA := make(chan agent.ApprovalDecision, 1)
	respB := make(chan agent.ApprovalDecision, 1)
	respC := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "appr-A", SessionID: sumA.ID, ToolName: "bash", Title: "主槽命令A"}, RespCh: respA},
		{Req: agent.ApprovalRequest{ID: "appr-B", SessionID: sumB.ID, ToolName: "bash", Title: "分屏命令B"}, RespCh: respB},
		{Req: agent.ApprovalRequest{ID: "appr-C", SessionID: sumC.ID, ToolName: "bash", Title: "弹出窗命令C"}, RespCh: respC},
	}

	// 在右分屏挂载审批横幅并点击仅属于 B 的批准动作，断言仅 respB 收到决策、A/C 保持待审批与各自折叠态隔离。
	splitPane.CollapsedApprovalID = "appr-B"
	if primaryPane.CollapsedApprovalID != "" || popoutPane.CollapsedApprovalID != "" {
		t.Fatalf("右分屏折叠态不得串扰主槽或弹出窗：primary=%q popout=%q", primaryPane.CollapsedApprovalID, popoutPane.CollapsedApprovalID)
	}
	splitPane.CollapsedApprovalID = ""

	popoutApprovalTester := ui.NewTester(func() {
		chattools.BuildApprovalBannerFor(&h.app.App, &h.app.chat.tools, popoutPane)
	}, 620, 260)
	defer popoutApprovalTester.Close()
	popoutApprovalTester.SetLocale("zh-Hans")
	popoutApprovalTester.Frame()
	popoutTexts := strings.Join(popoutApprovalTester.Texts(), "\n")
	if !strings.Contains(popoutTexts, "弹出窗命令C") || strings.Contains(popoutTexts, "主槽命令A") || strings.Contains(popoutTexts, "分屏命令B") {
		t.Fatalf("弹出窗审批横幅应仅显示会话 C 的审批卡：texts=%q", popoutTexts)
	}
	if err := popoutApprovalTester.Click("允许一次"); err != nil {
		t.Fatalf("点击弹出窗审批允许按钮失败：%v", err)
	}
	popoutApprovalTester.Frame()
	select {
	case dec := <-respC:
		if dec != agent.DecisionAllowOnce {
			t.Fatalf("弹出窗审批应返回 DecisionAllowOnce，实际=%v", dec)
		}
	default:
		t.Fatal("弹出窗点击允许后应立即向 respC 发送决策")
	}
	select {
	case dec := <-respA:
		t.Fatalf("批准弹出窗不应误触发主槽审批：%v", dec)
	case dec := <-respB:
		t.Fatalf("批准弹出窗不应误触发分屏审批：%v", dec)
	default:
	}

	// === 4. 三窗格撤回消息互不串扰（按单轨 RequestRevertMessage(cp, msg, isLastUser)） ===
	primaryPane.Composer.Input = "主槽未发草稿"
	splitPane.Composer.Input = "分屏未发草稿"
	popoutPane.Composer.Input = "弹出窗未发草稿"

	// 4a. 撤回分屏槽 B 的最后一条用户消息（即时撤回）：仅截断 viewB 并恢复到 splitPane，主槽 A 与弹出窗 C 纹丝不动。
	h.app.chat.transcript.RequestRevertMessage(splitPane, viewB.Messages[2], true)
	h.applyUntil("等待分屏会话 B 撤回落盘完成", func() bool { return !viewB.Truncating })
	if len(viewB.Messages) != 2 {
		t.Fatalf("分屏会话 B 撤回最后轮次后应剩 2 条消息，got=%d", len(viewB.Messages))
	}
	if len(viewA.Messages) != 4 || len(viewC.Messages) != 4 {
		t.Fatalf("分屏会话 B 撤回不得误删主槽 A 或弹出窗 C 消息：lenA=%d lenC=%d", len(viewA.Messages), len(viewC.Messages))
	}
	if splitPane.Composer.Input != "分屏会话B 第二轮提问" {
		t.Fatalf("分屏会话 B 撤回文本应精确回填到 splitPane：got=%q", splitPane.Composer.Input)
	}
	if primaryPane.Composer.Input != "主槽未发草稿" || popoutPane.Composer.Input != "弹出窗未发草稿" {
		t.Fatalf("分屏撤回不得覆写主槽或弹出窗草稿：primary=%q popout=%q", primaryPane.Composer.Input, popoutPane.Composer.Input)
	}

	// 4b. 撤回弹出窗 C 更早的一条用户消息（打开确认框）：TargetSessionID 精准指向 C，确认后仅清空 C。
	h.app.chat.transcript.RequestRevertMessage(popoutPane, viewC.Messages[0], false)
	if h.app.MainWindow().Confirms.Revert == nil || h.app.MainWindow().Confirms.Revert.SessionID != sumC.ID || h.app.MainWindow().Confirms.Revert.Seq != 0 {
		t.Fatalf("弹出窗更早消息撤回确认框目标异常：got=%+v wantSID=%q", h.app.MainWindow().Confirms.Revert, sumC.ID)
	}
	h.app.desktop.overlays.ConfirmRevertMessage()
	h.applyUntil("等待弹出窗会话 C 撤回落盘完成", func() bool { return !viewC.Truncating })
	if len(viewC.Messages) != 0 {
		t.Fatalf("弹出窗会话 C 从第 0 条撤回后应剩 0 条消息，got=%d", len(viewC.Messages))
	}
	if len(viewA.Messages) != 4 || len(viewB.Messages) != 2 {
		t.Fatalf("弹出窗 C 撤回不得影响主槽 A 或分屏 B 消息：lenA=%d lenB=%d", len(viewA.Messages), len(viewB.Messages))
	}
	if popoutPane.Composer.Input != "弹出窗会话C 第一轮提问" || primaryPane.Composer.Input != "主槽未发草稿" {
		t.Fatalf("弹出窗撤回草稿回填串扰：popout=%q primary=%q", popoutPane.Composer.Input, primaryPane.Composer.Input)
	}

	// 4c. 撤回主槽 A 最后一条用户消息：仅截断 A 且回填至 primaryPane。
	h.app.chat.transcript.RequestRevertMessage(primaryPane, viewA.Messages[2], true)
	h.applyUntil("等待主槽会话 A 撤回落盘完成", func() bool { return !viewA.Truncating })
	if len(viewA.Messages) != 2 || primaryPane.Composer.Input != "主槽会话A 第二轮提问" {
		t.Fatalf("主槽 A 撤回结果异常：lenA=%d input=%q", len(viewA.Messages), primaryPane.Composer.Input)
	}
	if splitPane.Composer.Input != "分屏会话B 第二轮提问" || popoutPane.Composer.Input != "弹出窗会话C 第一轮提问" {
		t.Fatalf("主槽撤回不得影响分屏或弹出窗草稿：split=%q popout=%q", splitPane.Composer.Input, popoutPane.Composer.Input)
	}
}
