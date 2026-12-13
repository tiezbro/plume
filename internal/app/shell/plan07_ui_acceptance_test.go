// plan07_ui_acceptance_test.go 在无头 ui.NewTester + Advance 中端到端验证 Plan 07 全部核心验收路径：
// 注册真实进程内纯契约插件（RegisterBuiltinContractPlugins），在明暗双主题下验证
// (a) /review 命令 + review_brief 写盘与 NativeViewSummaryCard 预览路由、
// (b) plume.sessions send_message 跨项目拦截、回执卡 ui.publish 实时刷新与跳转路由、
// (c) StartPaneItem 在真实 startpane 中的渲染与文件预览 / 目标会话 / 插件槽位路由，
// 并逐项断言 tt.Untracked()、tt.OwnedWrites() 与 tt.StaticEffects() 为空且零 time.Sleep。
package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func setupPlan07AcceptanceHarness(t *testing.T) (*harness, *pluginruntime.Runtime) {
	t.Helper()
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.ReduceMotion = "on"

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.RT.Config().IsPluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	h.app.initPluginUIManager(pluginRT, h.app.DataDir)
	if err := RegisterBuiltinContractPlugins(&h.app.App, pluginRT); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins failed: %v", err)
	}
	if err := shellbuiltin.Init(&h.app.App, pluginRT, &h.app.builtinHost); err != nil {
		t.Fatalf("shellbuiltin.Init failed: %v", err)
	}
	unregV2 := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	t.Cleanup(unregV2)

	h.tester.SetLocale("zh-Hans")
	h.tester.Resize(1440, 900)
	h.applyUntil("Plan 07 纯契约插件 plume.review 与 plume.sessions 就绪", func() bool {
		ready := map[string]bool{}
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.Phase == "ready" {
				ready[e.ID] = true
			}
		}
		return ready[collabreview.PluginID] && ready[collabsessions.PluginID]
	})
	h.settle()
	return h, pluginRT
}

func runAgentToolWithHarness(
	t *testing.T,
	h *harness,
	pluginRT *pluginruntime.Runtime,
	toolName string,
	tc *agent.ToolContext,
	input json.RawMessage,
) agent.ToolOutput {
	t.Helper()
	reg := h.app.RT.Agent.Registry()
	filter := func(sid string, tool agent.Tool) bool {
		if h.app.RT.Ext.Plugins != nil && !h.app.RT.Ext.Plugins.SessionToolFilter()(sid, tool) {
			return false
		}
		return pluginRT.ToolFilter()(sid, tool)
	}
	tool, ok := reg.LookupFor(tc.SessionID, toolName, filter)
	if !ok {
		t.Fatalf("agent.Registry 未对会话 %q 暴露工具 %q", tc.SessionID, toolName)
	}
	outCh := make(chan agent.ToolOutput, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		outCh <- tool.Execute(ctx, tc, input)
	}()
	var out agent.ToolOutput
	h.applyUntil("执行插件工具 "+toolName, func() bool {
		select {
		case out = <-outCh:
			return true
		default:
			return false
		}
	})
	return out
}

func pumpHarnessAndTesterUntil(t *testing.T, h *harness, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		for {
			select {
			case fn := <-h.updates:
				fn()
			default:
				goto drained
			}
		}
	drained:
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		h.tester.Frame()
		if cond() {
			return
		}
		select {
		case fn := <-h.updates:
			fn()
		case <-tick.C:
		case <-deadline:
			t.Fatalf("等待 %s 超时（card texts=%q）", what, tt.Texts())
		}
	}
}

func TestPlan07ReviewCommandBriefCardPreviewAndStartPaneRouting(t *testing.T) {
	h, pluginRT := setupPlan07AcceptanceHarness(t)
	ctx := context.Background()
	wsDir := t.TempDir()

	// 1. 建立带用户原话与已批准计划的顶层会话。
	s1, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "JWT 鉴权改造",
		CWD:       wsDir,
		ProjectID: "proj-review",
	})
	if err != nil {
		t.Fatalf("create session s1: %v", err)
	}
	planDetails, _ := json.Marshal(workflow.PlanDetails{
		PlanID: "plan-jwt-1",
		Title:  "JWT 鉴权改造计划",
		File:   "docs/plan-jwt.md",
		Plan:   "# JWT 鉴权改造计划\n\n- 切换为无状态令牌校验",
		Status: "approved",
	})
	now := time.Now().UnixMilli()
	for _, msg := range []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请把鉴权中间件改成无状态 JWT，并保留刷新轮换"}}, Timestamp: now - 3000},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", Name: "submit_plan", ToolUseID: "plan-call-1", Details: planDetails}}, Timestamp: now - 2000},
	} {
		if err := h.store.Append(ctx, s1.ID, msg); err != nil {
			t.Fatalf("append session message: %v", err)
		}
	}
	s2, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "目标跳转会话",
		CWD:       wsDir,
		ProjectID: "proj-review",
	})
	if err != nil {
		t.Fatalf("create session s2: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, s1, s2)
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	// 2. 执行 /review 命令，断言生成含 delegate (task) 指导与 review_brief 约束的审阅提示词。
	type cmdRes struct {
		resp pluginapi.CommandExecResponse
		err  error
	}
	cmdCh := make(chan cmdRes, 1)
	go func() {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, _, err := pluginRT.CommandHub().Execute(cctx, "/review", "HEAD~1 --effort medium", s1.ID, wsDir)
		cmdCh <- cmdRes{resp: resp, err: err}
	}()
	var gotCmd cmdRes
	h.applyUntil("执行 /review 命令", func() bool {
		select {
		case gotCmd = <-cmdCh:
			return true
		default:
			return false
		}
	})
	if gotCmd.err != nil || !gotCmd.resp.Handled {
		t.Fatalf("/review 执行失败: err=%v resp=%+v", gotCmd.err, gotCmd.resp)
	}
	if !strings.Contains(gotCmd.resp.Prompt, "Delegated via `task`") || !strings.Contains(gotCmd.resp.Prompt, "`review_brief`") {
		t.Fatalf("/review 提示词缺少 delegate 或 review_brief 指导:\n%s", gotCmd.resp.Prompt)
	}

	// 3. 调用真实 review_brief 工具写实 review/intent.md（含用户原话与已批准计划）。
	briefArgs, _ := json.Marshal(map[string]any{
		"background":     "重构鉴权中间件以支持无状态 JWT",
		"implementation": "引入签名验证器并清理旧 Session Cookie 路径",
		"files":          []string{"internal/auth/middleware.go", "internal/auth/jwt.go"},
		"focus":          "核对时钟偏移与令牌吊销边界",
	})
	briefOut := runAgentToolWithHarness(t, h, pluginRT, "plume.review/review_brief", &agent.ToolContext{
		SessionID:  s1.ID,
		CallID:     "call-review-brief-1",
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: wsDir},
		Scratch:    h.app.RT.Data.ScratchMgr,
	}, briefArgs)
	if briefOut.IsError {
		t.Fatalf("review_brief 执行失败: %s", briefOut.Content)
	}

	scratchDir, err := h.app.RT.Data.ScratchMgr.EnsureSessionDir(s1.ID)
	if err != nil {
		t.Fatalf("ensure scratch dir: %v", err)
	}
	intentAbsPath := filepath.Join(scratchDir, "review", "intent.md")
	rawIntent, err := os.ReadFile(intentAbsPath)
	if err != nil {
		t.Fatalf("读取写入磁盘的 review/intent.md 失败: %v", err)
	}
	intentText := string(rawIntent)
	for _, want := range []string{"无状态 JWT", "JWT 鉴权改造计划", "docs/plan-jwt.md", "核对时钟偏移与令牌吊销边界"} {
		if !strings.Contains(intentText, want) {
			t.Fatalf("review/intent.md 缺少预期内容 %q:\n%s", want, intentText)
		}
	}

	// 4. 在明暗双主题下通过 ExternalUIAdapter.BuildToolCard 渲染 host_native NativeViewSummaryCard，
	//    点击预览按钮触发 HostActionOpenPanel("file_preview") 并确认打开 review/intent.md 预览。
	palSig := ui.NewSignal(theme.Compute(false, s.Color{}, 0))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
			h.app.extUI.BuildToolCard(locales.In("zh-Hans"), stateplugins.ToolCardReq{
				SessionID: s1.ID,
				CallID:    "call-review-brief-1",
				ToolName:  "plume.review/review_brief",
				Details:   briefOut.Details,
				Summary:   briefOut.Summary,
				Done:      true,
				Width:     640,
			})
		})
	}, 720, 420)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	for _, want := range []string{"审阅简报", "已就绪", "含已批准计划", "预览 intent.md", "review/intent.md"} {
		if !tt.HasText(want) {
			t.Fatalf("浅色主题下 NativeViewSummaryCard 缺少 %q，实际文本=%q", want, tt.Texts())
		}
	}

	// 切换暗色主题验证零重建与零响应式违例。
	palSig.Set(theme.Compute(true, s.Color{}, 0))
	tt.SetDark(true)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("审阅简报") || !tt.HasText("预览 intent.md") {
		t.Fatalf("暗色主题下 NativeViewSummaryCard 渲染异常，实际文本=%q", tt.Texts())
	}

	if err := tt.Click("预览 intent.md"); err != nil {
		t.Fatalf("点击审阅卡片「预览 intent.md」按钮失败: %v", err)
	}
	wantIntentPath := resolveExistingSymlinkPath(intentAbsPath)
	pumpHarnessAndTesterUntil(t, h, tt, "HostActionOpenPanel(file_preview) 打开 intent.md 预览", func() bool {
		tab := h.app.ActivePanelTab()
		return h.app.Panels.PanelOpen && tab != nil && tab.Kind == state.PanelPreview &&
			tab.Preview != nil && resolveExistingSymlinkPath(tab.Preview.Path) == wantIntentPath
	})
	assertTesterDiagnosticsClean(t, tt)

	// 5. 验证 plume.review 发布的 StartPaneItem（review/intent.md）在真实 startpane 视图中渲染并点击路由至预览，
	//    同时验证 TargetSessionID 与 TargetSlotID 的真实 startpane 点击路由及明暗主题切换。
	h.applyUntil("plume.review StartPaneItem 抵达 PluginSurfaces", func() bool {
		for _, item := range h.app.PluginSurfaces.StartPaneItems(s1.ID) {
			if item.Owner == collabreview.PluginID && item.TargetPath == collabreview.IntentRelPath {
				return true
			}
		}
		return false
	})

	// 关闭此前预览标签并打开开始页（PanelStart），在明暗双主题下验证 StartPaneItem 渲染与点击路由。
	h.app.Panels.PanelOpen = true
	h.app.Panels.PanelTabs = []*state.PanelTab{{Id: 100, Kind: state.PanelStart}}
	h.app.Panels.ActivePanelTabID = 100
	h.app.Panels.NextPanelTabID = 100
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	h.settle()

	if !h.tester.HasText("审阅简报") {
		t.Fatalf("真实 startpane 浅色主题下应渲染 plume.review 的 StartPaneItem，texts=%q", h.tester.Texts())
	}
	h.app.Prefs.Theme = "dark"
	h.tester.SetDark(true)
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainPanel)
	h.settle()
	if !h.tester.HasText("审阅简报") {
		t.Fatalf("真实 startpane 暗色主题下应持续渲染 plume.review 的 StartPaneItem，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("审阅简报"); err != nil {
		t.Fatalf("点击 startpane 中的「审阅简报」失败: %v", err)
	}
	h.settle()
	if tab := h.app.ActivePanelTab(); tab == nil || tab.Kind != state.PanelPreview || tab.Preview == nil ||
		resolveExistingSymlinkPath(tab.Preview.Path) != wantIntentPath {
		t.Fatalf("点击 startpane 审阅简报应路由打开 %q 预览，实际 tab=%+v", intentAbsPath, tab)
	}

	// 追加验证 TargetSessionID 与 TargetSlotID 两条 startpane 路由接线。
	var openedSlotPlugin, openedSlotID string
	h.app.panels.frame.OpenPluginSlot = func(pid, slotID string) {
		openedSlotPlugin = pid
		openedSlotID = slotID
	}
	h.app.PluginSurfaces.SetSurfaces([]pluginsurface.Surface{
		{
			Owner:     "com.example.route",
			SessionID: s1.ID,
			Revision:  1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotStartPaneItem,
				ID:            "route-session-item",
				StartPaneItem: &uischema.StartPaneItem{
					ID:        "route-session-item",
					Kind:      "artifact",
					Title:     "前往对照会话",
					SessionID: s2.ID,
					Order:     1,
				},
			},
		},
		{
			Owner:     "com.example.route",
			SessionID: s1.ID,
			Revision:  1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotStartPaneItem,
				ID:            "route-slot-item",
				StartPaneItem: &uischema.StartPaneItem{
					ID:           "route-slot-item",
					Kind:         "artifact",
					Title:        "打开插件槽位",
					TargetSlotID: "inspector-panel",
					Order:        2,
				},
			},
		},
	})
	h.app.Panels.PanelTabs = []*state.PanelTab{{Id: 101, Kind: state.PanelStart}}
	h.app.Panels.ActivePanelTabID = 101
	h.app.Panels.NextPanelTabID = 101
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainPlugins)
	h.settle()

	if err := h.tester.Click("打开插件槽位"); err != nil {
		t.Fatalf("点击 startpane 插件槽位条目失败: %v", err)
	}
	h.settle()
	if openedSlotPlugin != "com.example.route" || openedSlotID != "inspector-panel" {
		t.Fatalf("StartPaneItem TargetSlotID 路由异常: got (%q, %q)", openedSlotPlugin, openedSlotID)
	}

	if err := h.tester.Click("前往对照会话"); err != nil {
		t.Fatalf("点击 startpane 会话跳转条目失败: %v", err)
	}
	h.applyUntil("StartPaneItem TargetSessionID 路由打开目标会话", func() bool {
		return h.app.CurrentID == s2.ID
	})
	h.app.Prefs.Theme = "light"
	h.tester.SetDark(false)
	h.app.Signals.Notify(kit.DomainTheme)
	h.settle()
	assertTesterDiagnosticsClean(t, h.tester)
}

func TestPlan07SessionsSendMessageReceiptLiveUpdateJumpAndIsolation(t *testing.T) {
	h, pluginRT := setupPlan07AcceptanceHarness(t)
	ctx := context.Background()
	projADir := t.TempDir()
	projBDir := t.TempDir()

	peerA, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "发起方会话",
		CWD:       projADir,
		ProjectID: "proj-alpha",
	})
	if err != nil {
		t.Fatalf("create peerA: %v", err)
	}
	peerB, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "接收方会话",
		CWD:       projADir,
		ProjectID: "proj-alpha",
	})
	if err != nil {
		t.Fatalf("create peerB: %v", err)
	}
	outsider, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "跨项目隔离会话",
		CWD:       projBDir,
		ProjectID: "proj-beta",
	})
	if err != nil {
		t.Fatalf("create outsider: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, peerA, peerB, outsider)
	h.app.sessions.OpenSession(peerA.ID)
	waitSessionLoaded(t, h, peerA.ID)

	// 1. 验证跨项目会话 send_message 越权被严格拒绝。
	crossInput, _ := json.Marshal(map[string]any{
		"to":      outsider.ID,
		"message": "跨项目越权探测",
	})
	crossOut := runAgentToolWithHarness(t, h, pluginRT, "plume.sessions/send_message", &agent.ToolContext{
		SessionID:  peerA.ID,
		CallID:     "call-send-cross-1",
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: projADir},
	}, crossInput)
	if !crossOut.IsError {
		t.Fatalf("跨项目会话调用 send_message 必须被拒绝，实际成功: %s", crossOut.Content)
	}

	// 2. 同项目跨会话调用 send_message 成功并拿到结构化回执详情。
	sendInput, _ := json.Marshal(map[string]any{
		"to":      peerB.ID,
		"message": "请核对接口契约字段",
	})
	sendOut := runAgentToolWithHarness(t, h, pluginRT, "plume.sessions/send_message", &agent.ToolContext{
		SessionID:  peerA.ID,
		CallID:     "call-send-peer-1",
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: projADir},
	}, sendInput)
	if sendOut.IsError {
		t.Fatalf("同项目 send_message 失败: %s", sendOut.Content)
	}
	var det collabsessions.SendMessageDetails
	if err := json.Unmarshal(sendOut.Details, &det); err != nil || det.LetterID == "" || det.ToSession != peerB.ID {
		t.Fatalf("send_message 回执详情异常: err=%v det=%+v raw=%s", err, det, sendOut.Details)
	}

	// 3. 在明暗双主题下渲染 NativeViewSummaryCard 回执卡，经 ui.publish 实时刷新至「已回复」，再点击「跳转会话」触发 HostActionOpenSession。
	palSig := ui.NewSignal(theme.Compute(false, s.Color{}, 0))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
			h.app.extUI.BuildToolCard(locales.In("zh-Hans"), stateplugins.ToolCardReq{
				SessionID: peerA.ID,
				CallID:    "call-send-peer-1",
				ToolName:  "plume.sessions/send_message",
				Input:     sendInput,
				Details:   sendOut.Details,
				Summary:   sendOut.Summary,
				Done:      true,
				Width:     640,
			})
		})
	}, 720, 420)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	if !tt.HasText("跳转会话") {
		t.Fatalf("回执卡片应渲染「跳转会话」动作按钮，实际文本=%q", tt.Texts())
	}

	// 推进账本状态至 replied 并广播 turn.finished，验证 plume.sessions 经 ui.publish 实时推送回执更新。
	h.app.RT.Collab.Ledger().SetFate(det.LetterID, delivery.LetterRead, "")
	h.app.RT.Collab.Ledger().MarkReplied(det.LetterID, "turn-peer-b-1")
	shellbuiltin.PublishTurnFinished(&h.app.App, peerB.ID, "completed")

	pumpHarnessAndTesterUntil(t, h, tt, "ui.publish 推送回执卡片更新为已回复", func() bool {
		return tt.HasText("已回复")
	})

	// 切换暗色主题并推进虚拟时钟，核验明暗双主题无响应式违例。
	palSig.Set(theme.Compute(true, s.Color{}, 0))
	tt.SetDark(true)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("已回复") || !tt.HasText("跳转会话") {
		t.Fatalf("暗色主题下回执卡渲染异常，实际文本=%q", tt.Texts())
	}

	if err := tt.Click("跳转会话"); err != nil {
		t.Fatalf("点击回执卡「跳转会话」按钮失败: %v", err)
	}
	pumpHarnessAndTesterUntil(t, h, tt, "HostActionOpenSession 跳转至目标会话 peerB", func() bool {
		return h.app.CurrentID == peerB.ID
	})
	assertTesterDiagnosticsClean(t, tt)
	assertTesterDiagnosticsClean(t, h.tester)
}
