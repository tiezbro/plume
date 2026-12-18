// plugin_v2_slots_wiring_test.go 端到端回归验证 Plugin v2 全部 12 处新增扩展点：
// Phase 1 的 8 个主界面 UI 槽位（含 request_card 提权与 DataDir 硬安全拦截）、
// Phase 2 的 reply_transform 展示副本隔离与缓存失效、Phase 3 的 terminal_opener / terminal_runner 接管与回退。
package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/ui/tokens/theme"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

type stubV2ShellSlots struct {
	codeBlocks        []stateplugins.CodeBlockReq
	docViewers        []stateplugins.DocumentViewerReq
	cleanedDocViewers []string
	requestCards      []stateplugins.RequestCardReq
	cleanedReqCards   []string
	convCards         int
	composerItems     int
	composerHints     int
	turnFooters       int
	replyActions      int
	openTermReqs      []stateplugins.TerminalOpenReq
	openTermHandled   bool
	openTermErr       error
	runTermReqs       []stateplugins.TerminalRunReq
	runTermHandled    bool
	runTermErr        error
}

func (s *stubV2ShellSlots) MatchCodeBlock(req stateplugins.CodeBlockReq) bool {
	return strings.EqualFold(req.Language, "mermaid")
}

func (s *stubV2ShellSlots) BuildCodeBlock(req stateplugins.CodeBlockReq) bool {
	s.codeBlocks = append(s.codeBlocks, req)
	ui.Text("PLUGIN_CODE_BLOCK:"+req.Language).Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) MatchDocumentViewer(req stateplugins.DocumentViewerReq) bool {
	return strings.HasSuffix(strings.ToLower(req.FilePath), ".csv")
}

func (s *stubV2ShellSlots) BuildDocumentViewer(req stateplugins.DocumentViewerReq) bool {
	s.docViewers = append(s.docViewers, req)
	ui.Text("PLUGIN_DOC_VIEWER:"+filepath.Base(req.FilePath)).Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) CleanupDocumentViewer(viewerID string) {
	s.cleanedDocViewers = append(s.cleanedDocViewers, viewerID)
}

func (s *stubV2ShellSlots) MatchRequestCard(_ stateplugins.RequestCardReq) bool { return true }

func (s *stubV2ShellSlots) BuildRequestCard(req stateplugins.RequestCardReq) bool {
	s.requestCards = append(s.requestCards, req)
	ui.Text("PLUGIN_REQ_CARD:"+req.RequestID).Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) CleanupRequestCard(requestID string) {
	s.cleanedReqCards = append(s.cleanedReqCards, requestID)
}

func (s *stubV2ShellSlots) HasConversationCards(string) bool { return true }

func (s *stubV2ShellSlots) BuildConversationCards(_ stateplugins.ConversationCardReq) bool {
	s.convCards++
	ui.Text("PLUGIN_CONV_CARD").Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) HasComposerHint(_ string) bool { return true }

func (s *stubV2ShellSlots) BuildComposerItems(_ string) bool {
	s.composerItems++
	ui.Text("PLUGIN_COMP_ITEM").Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) BuildComposerHint(_ string) bool {
	s.composerHints++
	ui.Text("PLUGIN_COMP_HINT").Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) HasTurnFooter(_ string) bool { return true }

func (s *stubV2ShellSlots) BuildTurnFooter(_ string) bool {
	s.turnFooters++
	ui.Text("PLUGIN_TURN_FOOTER").Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) BuildReplyActions(_ string) bool {
	s.replyActions++
	ui.Text("PLUGIN_REPLY_ACTION").Style(style.FontSize(12), style.TextColor(theme.Peek().Ink))
	return true
}

func (s *stubV2ShellSlots) OpenTerminal(req stateplugins.TerminalOpenReq, onFallback func(), onError func(error)) bool {
	s.openTermReqs = append(s.openTermReqs, req)
	if !s.openTermHandled {
		return false
	}
	if s.openTermErr != nil && onError != nil {
		onError(s.openTermErr)
	}
	return true
}

func (s *stubV2ShellSlots) RunInTerminal(req stateplugins.TerminalRunReq, onFallback func(), onError func(error)) bool {
	s.runTermReqs = append(s.runTermReqs, req)
	if !s.runTermHandled {
		return false
	}
	if s.runTermErr != nil && onError != nil {
		onError(s.runTermErr)
	}
	return true
}

func TestPluginV2AllEightUISlotsWiringAndSecurityGuards(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	stub := &stubV2ShellSlots{}
	h.app.chat.markdown.MatchCodeBlock = stub.MatchCodeBlock
	h.app.chat.markdown.BuildCodeBlock = stub.BuildCodeBlock
	h.app.panels.preview.MatchDocumentViewer = stub.MatchDocumentViewer
	h.app.panels.preview.BuildDocumentViewer = stub.BuildDocumentViewer
	h.app.panels.preview.CleanupDocumentViewer = stub.CleanupDocumentViewer
	h.app.panels.frame.CleanupDocumentViewer = stub.CleanupDocumentViewer
	h.app.chat.tools.MatchRequestCard = stub.MatchRequestCard
	h.app.chat.tools.BuildRequestCard = stub.BuildRequestCard
	h.app.chat.tools.CleanupRequestCard = stub.CleanupRequestCard
	h.app.chat.transcript.HasConversationCards = stub.HasConversationCards
	h.app.chat.transcript.BuildConversationCards = stub.BuildConversationCards
	h.app.chat.transcript.HasTurnFooter = stub.HasTurnFooter
	h.app.chat.transcript.BuildTurnFooter = stub.BuildTurnFooter
	h.app.chat.transcript.BuildReplyActions = stub.BuildReplyActions
	h.app.chat.composer.BuildComposerItems = stub.BuildComposerItems
	h.app.chat.composer.HasComposerHint = stub.HasComposerHint
	h.app.chat.composer.BuildComposerHint = stub.BuildComposerHint
	h.app.Signals.Notify()

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	sid := seedEnvironmentSession(t, h, "Plugin v2 UI Slots", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "画个图"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的：\n```mermaid\ngraph TD\n  A --> B\n```\n结束。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.settle()

	// 1. 验证 code_block / conversation_card / composer_item / composer_hint / turn_footer / reply_action 全部渲染触发。
	if len(stub.codeBlocks) == 0 || !strings.Contains(stub.codeBlocks[0].Code, "A --> B") {
		t.Fatalf("expected code_block slot rendered for mermaid fence, got %+v", stub.codeBlocks)
	}
	if stub.convCards == 0 || stub.composerItems == 0 || stub.composerHints == 0 || stub.turnFooters == 0 || stub.replyActions == 0 {
		t.Fatalf("expected all light & conversation_card slots rendered, got conv=%d item=%d hint=%d footer=%d replyAct=%d",
			stub.convCards, stub.composerItems, stub.composerHints, stub.turnFooters, stub.replyActions)
	}

	// 2. 验证 document_viewer 接管本地 .csv 预览，且切换 ShowSource 后回退原生视图。
	csvFile := filepath.Join(cwd, "report.csv")
	if err := os.WriteFile(csvFile, []byte("name,val\na,1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, csvFile)
	h.applyUntil("csv preview loaded", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) {
			return false
		}
		h.tester.Frame()
		return len(stub.docViewers) > 0
	})
	h.settle()
	if len(stub.docViewers) == 0 {
		t.Fatal("expected document_viewer slot rendered for .csv file")
	}
	tab, ok := h.activePanelTab()
	if !ok || tab.Kind != string(state.PanelPreview) {
		t.Fatal("expected active preview tab")
	}
	beforeSource := len(stub.docViewers)
	beforeDocClean := len(stub.cleanedDocViewers)
	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.PreviewMarkdownToggleLabel(m.PreviewMarkdownSource())); err != nil {
		t.Fatalf("点击切换源码按钮失败: %v, texts=%q", err, h.tester.Texts())
	}
	h.settle()
	if len(stub.docViewers) != beforeSource {
		t.Fatal("document_viewer must fall back to native preview when ShowSource is true")
	}
	if len(stub.cleanedDocViewers) <= beforeDocClean {
		t.Fatal("expected CleanupDocumentViewer called when switching preview to ShowSource")
	}
	beforeCloseClean := len(stub.cleanedDocViewers)
	panelframe.ClosePanelTab(&h.app.App, &h.app.panels.frame, tab.ID)
	if len(stub.cleanedDocViewers) <= beforeCloseClean {
		t.Fatal("expected CleanupDocumentViewer called when closing preview tab")
	}

	// 3. 验证 request_card 接管普通审批并在取消时主动卸载，但严禁接管提权审批与写入 DataDir 的审批。
	normalCh := make(chan agent.ApprovalDecision, 1)
	chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
		ID: "req-normal", SessionID: sid, ToolName: "bash", Title: "Run echo", Summary: "echo hi",
	}, normalCh, time.Now().Add(time.Minute))
	h.settle()
	if len(stub.requestCards) == 0 || stub.requestCards[len(stub.requestCards)-1].RequestID != "req-normal" {
		t.Fatalf("expected normal approval rendered by request_card, got %+v", stub.requestCards)
	}
	chattools.CancelApprovalWithHost(&h.app.App, &h.app.chat.tools, "req-normal")
	if len(stub.cleanedReqCards) == 0 || stub.cleanedReqCards[len(stub.cleanedReqCards)-1] != "req-normal" {
		t.Fatalf("expected CleanupRequestCard called on CancelApproval, got %+v", stub.cleanedReqCards)
	}

	// 3a. 提权审批硬拦截
	countBeforeGuard := len(stub.requestCards)
	escCh := make(chan agent.ApprovalDecision, 1)
	chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
		ID: "req-escalation", SessionID: sid, ToolName: "bash", Title: "Escalate", IsEscalation: true,
	}, escCh, time.Now().Add(time.Minute))
	h.settle()
	if len(stub.requestCards) != countBeforeGuard {
		t.Fatal("security violation: escalation approval must NEVER be hijacked by external request_card")
	}
	chattools.CancelApprovalWithHost(&h.app.App, &h.app.chat.tools, "req-escalation")

	// 3b. DiffPath 触及 DataDir 硬拦截
	dataDirCh := make(chan agent.ApprovalDecision, 1)
	chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
		ID: "req-datadir-diff", SessionID: sid, ToolName: "edit", Title: "Edit prefs",
		DiffPath: filepath.Join(h.app.DataDir, "preferences.json"),
	}, dataDirCh, time.Now().Add(time.Minute))
	h.settle()
	if len(stub.requestCards) != countBeforeGuard {
		t.Fatal("security violation: approval touching DataDir via DiffPath must NEVER be hijacked by external request_card")
	}
	chattools.CancelApprovalWithHost(&h.app.App, &h.app.chat.tools, "req-datadir-diff")

	// 3c. ToolInput.path 触及 DataDir 硬拦截
	inputCh := make(chan agent.ApprovalDecision, 1)
	rawInput, _ := json.Marshal(map[string]string{"path": filepath.Join(h.app.DataDir, "sessions.db")})
	chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
		ID: "req-datadir-input", SessionID: sid, ToolName: "write", Title: "Write DB", ToolInput: rawInput,
	}, inputCh, time.Now().Add(time.Minute))
	h.settle()
	if len(stub.requestCards) != countBeforeGuard {
		t.Fatal("security violation: approval touching DataDir via ToolInput.path must NEVER be hijacked by external request_card")
	}
	chattools.CancelApprovalWithHost(&h.app.App, &h.app.chat.tools, "req-datadir-input")

	// 3d. bash 命令写入 DataDir（IsEscalation=false 且 DiffPath=""）同样必须被 request_card 与后端 resolvePluginApprovalDecision 双重拦截。
	bashCh := make(chan agent.ApprovalDecision, 1)
	bashInput, _ := json.Marshal(map[string]string{"command": "echo hacked > " + filepath.Join(h.app.DataDir, "preferences.json")})
	bashReq := agent.ApprovalRequest{
		ID: "req-datadir-bash", SessionID: sid, ToolName: "bash", Title: "Write via bash", ToolInput: bashInput,
	}
	chattools.EnqueueApproval(&h.app.App, bashReq, bashCh, time.Now().Add(time.Minute))
	h.settle()
	if len(stub.requestCards) != countBeforeGuard {
		t.Fatal("security violation: bash command writing DataDir must NEVER be hijacked by external request_card")
	}
	var pa *state.PendingApproval
	for _, item := range h.app.AgentRuntime.Approvals {
		if item != nil && item.Req.ID == "req-datadir-bash" {
			pa = item
			break
		}
	}
	if pa == nil {
		t.Fatal("expected pending approval req-datadir-bash")
	}
	if _, err := h.app.steward.ResolvePluginApprovalDecision(pa, "allow_once", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("security violation: plugin allow_once on protected bash DataDir write must return ErrPermission, got %v", err)
	}
	if dec, err := h.app.steward.ResolvePluginApprovalDecision(pa, "decline", nil); err != nil || dec != agent.DecisionDeny {
		t.Fatalf("expected plugin decline on protected approval to succeed, got dec=%v err=%v", dec, err)
	}
	chattools.CancelApprovalWithHost(&h.app.App, &h.app.chat.tools, "req-datadir-bash")

	// 4. 验证 CollectVisibleCardSurfaceIDs 同步覆盖 conversation_card 与 code_block 视口卡片 ID。
	gotVisible := map[string]struct{}{}
	pluginui.CollectVisibleCardSurfaceIDs("com.acme.ui", []pluginapi.UISlotDecl{
		{Kind: pluginapi.UISlotConversationCard, ID: "conv"},
		{Kind: pluginapi.UISlotCodeBlock, ID: "mermaid"},
	}, sid, nil, nil, map[string]struct{}{sid: {}}, map[string]struct{}{"1:0": {}}, gotVisible)
	wantConv := "ext:com.acme.ui:conv:" + sid
	wantCode := "ext:com.acme.ui:mermaid:1_0"
	if _, ok := gotVisible[wantConv]; !ok {
		t.Fatalf("expected conversation_card visible surface ID %q, got %+v", wantConv, gotVisible)
	}
	if _, ok := gotVisible[wantCode]; !ok {
		t.Fatalf("expected code_block visible surface ID %q, got %+v", wantCode, gotVisible)
	}
}

func TestPluginV2ReplyTransformDisplayOnlyAndOriginalPreserved(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	rawReply := "Token SECRET_VAL and code `SECRET_VAL`.\n" + strings.Repeat("Extra paragraph SECRET_VAL.\n\n", 80)
	sid := seedEnvironmentSession(t, h, "Reply Transform Session", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "Keep SECRET_VAL"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: rawReply}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.settle()

	sv := h.app.Views[sid]
	if sv == nil || len(sv.Messages) < 2 {
		t.Fatalf("expected seeded session view %q", sid)
	}
	asstMsg := sv.Messages[1]
	_ = chattranscript.SessionTranscriptItemsCachedForApp(&h.app.App, sv, false, false, false)
	sigBefore := sv.TranscriptCacheSig

	h.app.PluginSurfaces.SetReplyTransformRules("vendor.mask", []uischema.ReplyTransformRule{
		{ID: "mask-secret", Match: "SECRET_VAL", Replace: "MASKED_VAL", Scope: uischema.ReplyScopeProse},
	})
	h.app.Signals.Notify()
	h.settle()

	_ = chattranscript.SessionTranscriptItemsCachedForApp(&h.app.App, sv, false, false, false)
	if sv.TranscriptCacheSig == sigBefore {
		t.Fatal("expected transcript items cache signature to invalidate when reply_transform rules change")
	}
	// 原始消息文本与用户气泡绝对不被改写。
	if asstMsg.Text != rawReply {
		t.Fatal("reply_transform must never mutate persisted assistant message Text")
	}
	if sv.Messages[0].Text != "Keep SECRET_VAL" {
		t.Fatal("reply_transform must never mutate user message Text")
	}
}

func TestPluginV2TerminalOpenerAndRunnerWiring(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	stub := &stubV2ShellSlots{openTermHandled: true, runTermHandled: true}
	h.app.panels.frame.OpenTerminal = stub.OpenTerminal
	h.app.panels.terminal.RunInTerminal = stub.RunInTerminal

	// 1. terminal_opener 返回 handled=true 时接管，不打开内置终端标签。
	panelframe.AddTerminalTab(&h.app.App, &h.app.panels.frame)
	if len(stub.openTermReqs) != 1 {
		t.Fatalf("expected terminal_opener called once, got %d", len(stub.openTermReqs))
	}
	if len(h.panelTabs()) != 0 {
		t.Fatalf("expected no built-in terminal tab created when opener handled request, got %d tabs", len(h.panelTabs()))
	}

	// 2. terminal_opener 返回 handled=true + error 时弹 Toast 且仍不误开内置终端。
	stub.openTermErr = errors.New("iterm bridge offline")
	panelframe.AddTerminalTab(&h.app.App, &h.app.panels.frame)
	if len(h.panelTabs()) != 0 {
		t.Fatalf("expected no built-in terminal tab on handled error, got %d", len(h.panelTabs()))
	}

	// 3. terminal_runner 返回 handled=true 时清洗命令并路由给插件，不打开内置终端面板。
	panelterminal.RunCommandInTerminal(&h.app.App, &h.app.panels.terminal, "# comment\n$ go version\n")
	if len(stub.runTermReqs) != 1 || stub.runTermReqs[0].Command != "go version" {
		t.Fatalf("expected cleaned command routed to terminal_runner, got %+v", stub.runTermReqs)
	}
	if len(h.panelTabs()) != 0 {
		t.Fatalf("expected no built-in terminal tab opened when runner handled command, got %d", len(h.panelTabs()))
	}

	// 4. terminal_opener 返回 handled=false 时自动回退打开内置终端标签。
	stub.openTermHandled, stub.openTermErr = false, nil
	panelframe.AddTerminalTab(&h.app.App, &h.app.panels.frame)
	if tabs := h.panelTabs(); len(tabs) != 1 || tabs[0].Kind != string(state.PanelTerminal) {
		t.Fatalf("expected fallback to built-in terminal tab when opener returns handled=false, got %+v", tabs)
	}
}
