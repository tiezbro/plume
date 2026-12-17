// panel_browser_context_send_e2e_test.go 从正式 newApp 装配与真实发送入口端到端验证：
// 主窗、分屏、独立弹窗与草稿转正场景下，内置/外部引擎实际收到的右侧面板与浏览器标签快照、
// 活动页切换、空态清空、敏感参数与本地私有地址脱敏，以及 SQLite/重开历史消息保持原文。
package shell

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	browserdomain "plume/internal/plugin/builtin/web/browser"
	turnengine "plume/internal/plugin/engine"
	"plume/internal/plugin/runtime/extproviders"
)

type capturedBuiltinCall struct {
	system   string
	messages []llm.Message
}

type capturePanelContextModel struct {
	mu    sync.Mutex
	calls []capturedBuiltinCall
}

func (m *capturePanelContextModel) Stream(
	_ context.Context,
	history []llm.Message,
	onText func(string),
) (llm.Message, error) {
	return m.recordCall("", history, onText)
}

func (m *capturePanelContextModel) StreamWithOptions(
	_ context.Context,
	history []llm.Message,
	opts llm.StreamOptions,
	cb llm.StreamCallbacks,
) (llm.Message, error) {
	return m.recordCall(opts.System, history, cb.OnText)
}

func (m *capturePanelContextModel) recordCall(
	system string,
	history []llm.Message,
	onText func(string),
) (llm.Message, error) {
	cloned := make([]llm.Message, len(history))
	for i, msg := range history {
		cloned[i] = msg
		cloned[i].Content = append([]llm.Content(nil), msg.Content...)
	}
	m.mu.Lock()
	m.calls = append(m.calls, capturedBuiltinCall{system: system, messages: cloned})
	m.mu.Unlock()
	if onText != nil {
		onText("ok")
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "ok"}},
		StopReason: llm.StopDone,
	}, nil
}

func (m *capturePanelContextModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *capturePanelContextModel) last() capturedBuiltinCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[len(m.calls)-1]
}

type recordingEngineBackend struct {
	*fakePluginEngineBackend
	mu    sync.Mutex
	calls []pluginapi.EngineTurnRequest
	reg   *extproviders.AgentRegistry
}

func newRecordingEngineBackend() *recordingEngineBackend {
	reg := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{})
	_, _ = reg.SyncPlugin("plug.ext-panel", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "eng-panel",
		DisplayName: "Panel Test Engine",
		ModelMode:   pluginapi.EngineModelModeOwnModels,
		Capabilities: pluginapi.EngineCapabilities{
			MCPBridge: true,
		},
	}})
	return &recordingEngineBackend{
		fakePluginEngineBackend: &fakePluginEngineBackend{},
		reg:                     reg,
	}
}

func (b *recordingEngineBackend) ResolveEngineProvider(agentID string) (string, string, bool) {
	if agentID == "ext-panel" {
		return "plug.ext-panel", "eng-panel", true
	}
	return "", "", false
}

func (b *recordingEngineBackend) RunEngineTurn(
	_ context.Context,
	_ string,
	in pluginapi.EngineTurnRequest,
	onEv func(pluginapi.EngineTurnEvent),
) (pluginapi.EngineTurnResult, error) {
	if in.Action == "title" {
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	b.mu.Lock()
	b.calls = append(b.calls, in)
	b.mu.Unlock()
	if onEv != nil {
		onEv(pluginapi.EngineTurnEvent{Kind: "text_delta", Text: "ext-ok"})
	}
	return pluginapi.EngineTurnResult{StopReason: "done", Text: "ext-ok"}, nil
}

func (b *recordingEngineBackend) AgentRegistry() *extproviders.AgentRegistry { return b.reg }

func (b *recordingEngineBackend) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

func (b *recordingEngineBackend) last() pluginapi.EngineTurnRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[len(b.calls)-1]
}

func lastUserMessageText(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != llm.RoleUser {
			continue
		}
		var parts []string
		for _, blk := range msgs[i].Content {
			if blk.Type == "text" {
				parts = append(parts, blk.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func assertUserHistoryVerbatim(t *testing.T, h *harness, sessionID string, wantPrompts []string) {
	t.Helper()
	msgs, err := h.store.Messages(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("读取会话 %s SQLite 历史失败: %v", sessionID, err)
	}
	var got []string
	for _, msg := range msgs {
		if msg.Role != llm.RoleUser {
			continue
		}
		text := msg.Text()
		if strings.Contains(text, "<workspace_panel_state>") {
			t.Fatalf("SQLite 历史用户消息严禁落盘面板状态快照: %q", text)
		}
		got = append(got, text)
	}
	if len(got) != len(wantPrompts) {
		t.Fatalf("会话 %s 历史用户消息数不符: got=%q want=%q", sessionID, got, wantPrompts)
	}
	for i, want := range wantPrompts {
		if got[i] != want {
			t.Fatalf("会话 %s 第 %d 条历史消息未保持原文: got=%q want=%q", sessionID, i, got[i], want)
		}
	}
}

func sendAndWaitBuiltinTurn(
	t *testing.T,
	h *harness,
	capModel *capturePanelContextModel,
	view *state.SessionView,
	allowCreateDraft bool,
	prompt string,
) capturedBuiltinCall {
	t.Helper()
	before := capModel.count()
	h.app.turns.SendMessageToViewWithDelivery(view, allowCreateDraft, prompt, nil, nil, commands.DeliveryDefault, false)
	h.applyUntil("等待内置引擎完成发送: "+prompt, func() bool {
		cur := view
		if cur == nil {
			cur = h.app.CurrentView()
		}
		return capModel.count() > before && cur != nil && cur.Cancel == nil
	})
	h.settle()
	return capModel.last()
}

func TestPanelBrowserContextSendBuiltinMultiSessionSplitPopoutAndHistory(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		return &fakePopoutWindow{opts: opts}
	}
	capModel := &capturePanelContextModel{}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return capModel }

	drv := newE2EFakeWebDriver(t)
	urlA1 := "https://alpha.example.com/overview"
	urlA2 := "https://alice:topsecret@alpha.example.com/detail?token=tok123&page=2#access_token=frag999&tab=info"
	urlB1 := "https://beta.example.com/dashboard"
	urlBLocal := "plume-local://tok-secret-xyz/index.html"
	drv.setPage(urlA1, "Alpha Overview", "Alpha Overview")
	drv.setPage(urlA2, "Alpha Secret Page", "Alpha Secret Page")
	drv.setPage(urlB1, "Beta Dashboard", "Beta Dashboard")
	drv.setPage(urlBLocal, "Local Spec", "Local Spec")

	_, svc := attachWebSurfacesRuntime(t, h, drv)
	mgr := svc.BrowserManager()

	sessA := seedNamedSession(t, h, "会话甲")
	sessB := seedNamedSession(t, h, "会话乙")
	refreshHarnessSessions(t, h)

	h.app.sessions.OpenSession(sessA.ID)
	waitSessionLoaded(t, h, sessA.ID)
	h.app.sessions.OpenSession(sessB.ID)
	waitSessionLoaded(t, h, sessB.ID)

	browserKind := state.PanelTabKind(h.app.web.PanelSurfaceID(browserdomain.PluginID, browserdomain.PanelSlotID))

	// 1. 会话甲打开文件面板 + 浏览器面板和两张网页（选中第二张，含凭据与敏感 query/fragment）。
	scopeA := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sessA.ID}
	h.app.sessions.OpenSession(sessA.ID)
	waitSessionLoaded(t, h, sessA.ID)
	h.app.panelCtrl.ActivateScope(scopeA)
	filesRefA, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: state.PanelFiles, Scope: scopeA, OpenPanel: true})
	if !ok {
		t.Fatal("会话甲打开文件面板失败")
	}
	browserRefA, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: browserKind, Scope: scopeA, OpenPanel: true})
	if !ok {
		t.Fatal("会话甲打开浏览器面板失败")
	}
	tabA1, err := mgr.PrepareOpenTab(sessA.ID, deskweb.ResolvedTarget{URL: urlA1, DisplayLabel: "Alpha Overview"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab A1: %v", err)
	}
	tabA2, err := mgr.PrepareOpenTab(sessA.ID, deskweb.ResolvedTarget{URL: urlA2, DisplayLabel: "Alpha Secret Page"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab A2: %v", err)
	}

	// 2. 会话乙打开不同网页（选中 Beta Dashboard，并附带一张本地 HTML 标签）。
	scopeB := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sessB.ID}
	if _, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: browserKind, Scope: scopeB, OpenPanel: true}); !ok {
		t.Fatal("会话乙打开浏览器面板失败")
	}
	localSpecPath := filepath.Join(t.TempDir(), "spec.html")
	if _, err := mgr.PrepareOpenTab(sessB.ID, deskweb.ResolvedTarget{
		URL: urlBLocal, LocalPath: localSpecPath, DisplayLabel: "Local Spec",
	}, true, false); err != nil {
		t.Fatalf("PrepareOpenTab B local: %v", err)
	}
	tabB1, err := mgr.PrepareOpenTab(sessB.ID, deskweb.ResolvedTarget{URL: urlB1, DisplayLabel: "Beta Dashboard"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab B1: %v", err)
	}
	// 切回主窗聚焦会话甲，检验主窗真实发送。
	h.app.CommitActiveSession(sessA.ID)
	h.app.panelCtrl.ActivateScope(scopeA)

	promptA1 := "主窗当前网页在讲什么"
	callA1 := sendAndWaitBuiltinTurn(t, h, capModel, h.app.Views[sessA.ID], false, promptA1)
	for _, dynamicLeak := range []string{"Right workspace side panel status:", "Alpha Overview", "Alpha Secret Page", tabA1.Info.ID, tabA2.Info.ID} {
		if strings.Contains(callA1.system, dynamicLeak) {
			t.Fatalf("内置引擎动态面板上下文严禁写入静态 SystemPrompt（命中 %q）：\n%s", dynamicLeak, callA1.system)
		}
	}
	userA1 := lastUserMessageText(callA1.messages)
	for _, want := range []string{
		"<workspace_panel_state>",
		"files",
		"[active] browser (2 web tab(s)):",
		"tabId=" + tabA1.Info.ID + ` "Alpha Overview" ` + urlA1,
		"tabId=" + tabA2.Info.ID + ` [active] "Alpha Secret Page"`,
		"page=2",
		"token=[REDACTED]",
		"access_token=[REDACTED]",
		"tab=info",
	} {
		if !strings.Contains(userA1, want) {
			t.Fatalf("主窗会话甲本轮内容缺少 %q：\n%s", want, userA1)
		}
	}
	for _, forbidden := range []string{"topsecret", "tok123", "frag999", "Beta Dashboard", "beta.example.com", "spec.html"} {
		if strings.Contains(userA1, forbidden) {
			t.Fatalf("主窗会话甲本轮内容泄漏敏感信息或串读会话乙（命中 %q）：\n%s", forbidden, userA1)
		}
	}

	// 3. 分屏右栏打开会话乙并直接发送，主窗仍停留在会话甲，验证跨会话严格隔离与本地协议遮盖。
	h.app.EnsureSplitStage().OpenSplit(sessA.ID, sessB.ID, 1600)
	promptB1 := "分屏当前网页在讲什么"
	callB1 := sendAndWaitBuiltinTurn(t, h, capModel, h.app.Views[sessB.ID], false, promptB1)
	userB1 := lastUserMessageText(callB1.messages)
	for _, want := range []string{
		"<workspace_panel_state>",
		"tabId=" + tabB1.Info.ID + ` [active] "Beta Dashboard" ` + urlB1,
		`local:spec.html`,
	} {
		if !strings.Contains(userB1, want) {
			t.Fatalf("分屏会话乙本轮内容缺少 %q：\n%s", want, userB1)
		}
	}
	for _, forbidden := range []string{"tok-secret-xyz", "plume-local://", "Alpha Overview", "Alpha Secret Page", tabA2.Info.ID} {
		if strings.Contains(userB1, forbidden) {
			t.Fatalf("分屏会话乙本轮内容泄漏本地令牌或串读会话甲（命中 %q）：\n%s", forbidden, userB1)
		}
	}

	// 4. 独立会话弹出窗口（会话乙）发送，验证独立窗口同样只读会话乙状态。
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sessB.ID)
	h.applyUntil("加载会话乙独立窗口", func() bool {
		return h.app.SessionWindows[sessB.ID] != nil && h.app.Views[sessB.ID] != nil && !h.app.Views[sessB.ID].Loading
	})
	promptB2 := "独立会话窗当前网页是什么"
	beforePopout := capModel.count()
	deskwin.SendToSession(&h.app.App, &h.app.desktop.windows, sessB.ID, promptB2)
	h.applyUntil("等待独立会话窗发送完成", func() bool {
		return capModel.count() > beforePopout && h.app.Views[sessB.ID].Cancel == nil
	})
	h.settle()
	userB2 := lastUserMessageText(capModel.last().messages)
	if !strings.Contains(userB2, "tabId="+tabB1.Info.ID+` [active] "Beta Dashboard"`) || strings.Contains(userB2, "Alpha Overview") {
		t.Fatalf("独立会话窗应只收到会话乙网页标签：\n%s", userB2)
	}

	// 5. 会话甲将浏览器面板弹出为独立面板窗口并切换活动页至第一张，验证 [popout] 与活动页切换。
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, browserRefA.ID)
	if _, err := mgr.SwitchTab(sessA.ID, tabA1.Info.ID, false); err != nil {
		t.Fatalf("SwitchTab A1: %v", err)
	}
	promptA2 := "切回第一张标签后在看哪页"
	callA2 := sendAndWaitBuiltinTurn(t, h, capModel, h.app.Views[sessA.ID], false, promptA2)
	if callA2.system != callA1.system {
		t.Fatal("同一会话切换面板与标签页后，静态 SystemPrompt 须保持完全一致以守住前缀缓存")
	}
	userA2 := lastUserMessageText(callA2.messages)
	for _, want := range []string{
		"[popout] browser (2 web tab(s)):",
		"tabId=" + tabA1.Info.ID + ` [active] "Alpha Overview"`,
	} {
		if !strings.Contains(userA2, want) {
			t.Fatalf("独立面板窗与切换活动页后缺少 %q：\n%s", want, userA2)
		}
	}
	if strings.Contains(userA2, "tabId="+tabA2.Info.ID+" [active]") {
		t.Fatalf("切到第一张标签后第二张不得再标 [active]：\n%s", userA2)
	}

	// 6. 关闭会话甲全部网页标签后发送，空态绝不沿用旧页；再关闭面板并折叠后不再注入快照块。
	if err := mgr.CloseTab(sessA.ID, tabA1.Info.ID); err != nil {
		t.Fatalf("CloseTab A1: %v", err)
	}
	if err := mgr.CloseTab(sessA.ID, tabA2.Info.ID); err != nil {
		t.Fatalf("CloseTab A2: %v", err)
	}
	promptA3 := "关闭所有网页后还有标签吗"
	callA3 := sendAndWaitBuiltinTurn(t, h, capModel, h.app.Views[sessA.ID], false, promptA3)
	userA3 := lastUserMessageText(callA3.messages)
	if !strings.Contains(userA3, "[popout] browser (no web tabs open)") {
		t.Fatalf("关闭全部网页后应显式报告空态：\n%s", userA3)
	}
	for _, stale := range []string{tabA1.Info.ID, tabA2.Info.ID, "Alpha Overview", "Alpha Secret Page"} {
		if strings.Contains(userA3, stale) {
			t.Fatalf("空态不得沿用已关闭旧页（残留 %q）：\n%s", stale, userA3)
		}
	}

	deskwin.ClosePanelWindowByTabID(&h.app.App, &h.app.desktop.windows, browserRefA.ID, true)
	panelframe.ForceClosePanelTab(&h.app.App, &h.app.panels.frame, filesRefA.ID)
	if h.app.panelCtrl.IsPanelOpen() {
		panelframe.TogglePanel(&h.app.App, &h.app.panels.frame)
	}
	promptA4 := "面板全关后再问一次"
	callA4 := sendAndWaitBuiltinTurn(t, h, capModel, h.app.Views[sessA.ID], false, promptA4)
	if strings.Contains(lastUserMessageText(callA4.messages), "<workspace_panel_state>") {
		t.Fatalf("无任何打开面板与网页标签时不应注入 <workspace_panel_state>：\n%s", lastUserMessageText(callA4.messages))
	}

	// 7. 核对 SQLite 历史与重开会话后的界面消息，全部保持用户原文（含 seedNamedSession 预置首条消息）。
	wantA := []string{"会话甲", promptA1, promptA2, promptA3, promptA4}
	wantB := []string{"会话乙", promptB1, promptB2}
	assertUserHistoryVerbatim(t, h, sessA.ID, wantA)
	assertUserHistoryVerbatim(t, h, sessB.ID, wantB)

	delete(h.app.Views, sessA.ID)
	h.app.sessions.ShowSession(sessA.ID)
	waitSessionLoaded(t, h, sessA.ID)
	var reopenedUser []string
	for _, msg := range h.app.Views[sessA.ID].Messages {
		if msg.Mine {
			reopenedUser = append(reopenedUser, msg.Text)
		}
	}
	if strings.Join(reopenedUser, "|") != strings.Join(wantA, "|") {
		t.Fatalf("重开会话后历史消息未保持原文: got=%q want=%q", reopenedUser, wantA)
	}
}

func TestPanelBrowserContextSendDraftAdoptAndSwitchedAway(t *testing.T) {
	h := newSplitE2EHarness(t)
	capModel := &capturePanelContextModel{}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return capModel }

	drv := newE2EFakeWebDriver(t)
	draftURL := "https://draft.example.com/spec?api_key=draftsecret&v=1"
	nextURL := "https://promoted.example.com/next"
	drv.setPage(draftURL, "Draft Spec", "Draft Spec")
	drv.setPage(nextURL, "Promoted Next", "Promoted Next")

	_, svc := attachWebSurfacesRuntime(t, h, drv)
	mgr := svc.BrowserManager()
	browserKind := state.PanelTabKind(h.app.web.PanelSurfaceID(browserdomain.PluginID, browserdomain.PanelSlotID))

	// 1. 草稿态（sid == ""）预开浏览器面板与网页标签，首轮发送时直接带入草稿网页并自动转正。
	draftScope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: ""}
	h.app.panelCtrl.ActivateScope(draftScope)
	if _, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: browserKind, Scope: draftScope, OpenPanel: true}); !ok {
		t.Fatal("草稿态打开浏览器面板失败")
	}
	draftTab, err := mgr.PrepareOpenTab("", deskweb.ResolvedTarget{URL: draftURL, DisplayLabel: "Draft Spec"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab draft: %v", err)
	}

	draftView := h.app.CurrentView()
	prompt1 := "草稿页当前打开了什么"
	call1 := sendAndWaitBuiltinTurn(t, h, capModel, draftView, true, prompt1)
	user1 := lastUserMessageText(call1.messages)
	for _, want := range []string{
		"<workspace_panel_state>",
		"tabId=" + draftTab.Info.ID + ` [active] "Draft Spec"`,
		"api_key=[REDACTED]",
		"v=1",
	} {
		if !strings.Contains(user1, want) {
			t.Fatalf("草稿首轮本轮内容缺少 %q：\n%s", want, user1)
		}
	}
	if strings.Contains(user1, "draftsecret") {
		t.Fatalf("草稿首轮严禁泄漏明文 api_key：\n%s", user1)
	}

	newSID := h.app.CurrentID
	if newSID == "" || h.app.Views[newSID] == nil || h.app.Views[newSID].Id != newSID {
		t.Fatalf("草稿首轮完成后应已转为正式会话: cur=%q view=%v", newSID, h.app.Views[newSID])
	}
	if rem := mgr.ListTabs(""); len(rem) != 0 {
		t.Fatalf("草稿转正后空会话池应清空，实际残留 %+v", rem)
	}

	// 2. 转正后的正式会话再开一张活动网页并发送第二轮，确认两张网页完整保留且焦点同步。
	tab2, err := mgr.PrepareOpenTab(newSID, deskweb.ResolvedTarget{URL: nextURL, DisplayLabel: "Promoted Next"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab promoted next: %v", err)
	}
	prompt2 := "转正后现在激活的是哪张网页"
	call2 := sendAndWaitBuiltinTurn(t, h, capModel, h.app.Views[newSID], false, prompt2)
	user2 := lastUserMessageText(call2.messages)
	for _, want := range []string{
		"tabId=" + draftTab.Info.ID + ` "Draft Spec"`,
		"tabId=" + tab2.Info.ID + ` [active] "Promoted Next" ` + nextURL,
	} {
		if !strings.Contains(user2, want) {
			t.Fatalf("转正后第二轮内容缺少 %q：\n%s", want, user2)
		}
	}
	assertUserHistoryVerbatim(t, h, newSID, []string{prompt1, prompt2})

	// 3. 建库期间主窗已切走其他会话时，草稿转正仍须过继草稿浏览器标签且不抢主窗焦点。
	otherSess := seedNamedSession(t, h, "已切走目标会话")
	refreshHarnessSessions(t, h)
	h.app.sessions.OpenSession(otherSess.ID)
	waitSessionLoaded(t, h, otherSess.ID)
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: otherSess.ID})

	switchedDraftTab, err := mgr.PrepareOpenTab("", deskweb.ResolvedTarget{URL: draftURL, DisplayLabel: "Draft Spec"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab switched draft: %v", err)
	}
	bgDraftView := &state.SessionView{Id: ""}
	h.app.Draft = bgDraftView
	promotedSess := seedNamedSession(t, h, "后台转正会话")
	refreshHarnessSessions(t, h)
	if !h.app.turns.AdoptDraft(bgDraftView, promotedSess) {
		t.Fatal("后台转正 AdoptDraft 应返回 true")
	}
	if h.app.CurrentID != otherSess.ID {
		t.Fatalf("后台草稿转正不得抢夺主窗焦点: cur=%q want=%q", h.app.CurrentID, otherSess.ID)
	}
	if got := h.app.web.SnapshotBrowserPanelContext(promotedSess.ID); len(got) != 1 || got[0].TabID != switchedDraftTab.Info.ID {
		t.Fatalf("主窗切走后草稿浏览器标签仍须过继到正式会话: got=%+v", got)
	}
	if gotDraft := h.app.web.SnapshotBrowserPanelContext(""); len(gotDraft) != 0 {
		t.Fatalf("后台转正后草稿池应清空，实际残留 %+v", gotDraft)
	}
}

func TestPanelBrowserContextSendExternalEngine(t *testing.T) {
	h := newSplitE2EHarness(t)
	backend := newRecordingEngineBackend()
	h.app.turns.EngineRunner = turnengine.NewRuntimeRunnerFromBackend(backend)

	drv := newE2EFakeWebDriver(t)
	urlX1 := "https://ext.example.com/home"
	urlX2 := "https://bob:pw123@ext.example.com/admin?session_id=sid999&view=logs"
	drv.setPage(urlX1, "Ext Home", "Ext Home")
	drv.setPage(urlX2, "Ext Admin", "Ext Admin")

	_, svc := attachWebSurfacesRuntime(t, h, drv)
	mgr := svc.BrowserManager()

	extModel := state.ComposerModel{
		Id:              "ext-panel/m1",
		ProviderID:      "ext-panel",
		ModelID:         "m1",
		Name:            "Panel Ext",
		Provider:        "External",
		ContextTokens:   128000,
		AgentID:         "ext-panel",
		PluginID:        "plug.ext-panel",
		ManagedBy:       "plug.ext-panel",
		EngineModelMode: pluginapi.EngineModelModeOwnModels,
		EngineCaps:      pluginapi.EngineCapabilities{MCPBridge: true},
	}
	h.app.Models = append([]state.ComposerModel{extModel}, h.app.Models...)
	h.app.ModelIdx = 0

	sessX, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{
		Model:     extModel.Id,
		HarnessID: extModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatalf("创建外部引擎会话失败: %v", err)
	}
	refreshHarnessSessions(t, h)
	h.app.sessions.OpenSession(sessX.ID)
	waitSessionLoaded(t, h, sessX.ID)

	scopeX := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sessX.ID}
	h.app.panelCtrl.ActivateScope(scopeX)
	browserKind := state.PanelTabKind(h.app.web.PanelSurfaceID(browserdomain.PluginID, browserdomain.PanelSlotID))
	if _, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: browserKind, Scope: scopeX, OpenPanel: true}); !ok {
		t.Fatal("外部引擎会话打开浏览器面板失败")
	}
	tabX1, err := mgr.PrepareOpenTab(sessX.ID, deskweb.ResolvedTarget{URL: urlX1, DisplayLabel: "Ext Home"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab X1: %v", err)
	}
	tabX2, err := mgr.PrepareOpenTab(sessX.ID, deskweb.ResolvedTarget{URL: urlX2, DisplayLabel: "Ext Admin"}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab X2: %v", err)
	}

	sendExt := func(prompt string) pluginapi.EngineTurnRequest {
		t.Helper()
		before := backend.count()
		h.app.turns.SendMessageToViewWithDelivery(h.app.Views[sessX.ID], false, prompt, nil, nil, commands.DeliveryDefault, false)
		h.applyUntil("等待外部引擎完成发送: "+prompt, func() bool {
			return backend.count() > before && h.app.Views[sessX.ID].Cancel == nil
		})
		h.settle()
		return backend.last()
	}

	// 1. 外部引擎通过 AppendSystemPromptBlock 收到面板与活动网页快照，Text 保持用户原文。
	p1 := "外部引擎看看当前页面"
	req1 := sendExt(p1)
	if req1.Text != p1 {
		t.Fatalf("外部引擎 req.Text 应保持用户原文: got=%q want=%q", req1.Text, p1)
	}
	for _, want := range []string{
		"<workspace_panel_state>",
		"[active] browser (2 web tab(s)):",
		"tabId=" + tabX1.Info.ID + ` "Ext Home" ` + urlX1,
		"tabId=" + tabX2.Info.ID + ` [active] "Ext Admin"`,
		"session_id=[REDACTED]",
		"view=logs",
	} {
		if !strings.Contains(req1.SystemPromptAppend, want) {
			t.Fatalf("外部引擎 SystemPromptAppend 缺少 %q：\n%s", want, req1.SystemPromptAppend)
		}
	}
	for _, leak := range []string{"pw123", "sid999"} {
		if strings.Contains(req1.SystemPromptAppend, leak) {
			t.Fatalf("外部引擎 SystemPromptAppend 严禁泄漏敏感信息 %q：\n%s", leak, req1.SystemPromptAppend)
		}
	}

	// 2. 切回第一张并关闭第二张后再次发送，仅保留最新活动页。
	if _, err := mgr.SwitchTab(sessX.ID, tabX1.Info.ID, false); err != nil {
		t.Fatalf("SwitchTab X1: %v", err)
	}
	if err := mgr.CloseTab(sessX.ID, tabX2.Info.ID); err != nil {
		t.Fatalf("CloseTab X2: %v", err)
	}
	p2 := "关闭第二页后现在在看什么"
	req2 := sendExt(p2)
	if !strings.Contains(req2.SystemPromptAppend, "tabId="+tabX1.Info.ID+` [active] "Ext Home"`) ||
		strings.Contains(req2.SystemPromptAppend, tabX2.Info.ID) {
		t.Fatalf("外部引擎第二轮未反映最新活动页或残留旧页：\n%s", req2.SystemPromptAppend)
	}

	// 3. 关闭全部网页标签后，外部引擎收到空态提示，绝不沿用旧页。
	if err := mgr.CloseTab(sessX.ID, tabX1.Info.ID); err != nil {
		t.Fatalf("CloseTab X1: %v", err)
	}
	p3 := "所有网页都关了"
	req3 := sendExt(p3)
	if !strings.Contains(req3.SystemPromptAppend, "[active] browser (no web tabs open)") ||
		strings.Contains(req3.SystemPromptAppend, tabX1.Info.ID) {
		t.Fatalf("外部引擎空态应显示 no web tabs open 且不得残留旧页：\n%s", req3.SystemPromptAppend)
	}

	assertUserHistoryVerbatim(t, h, sessX.ID, []string{p1, p2, p3})
}
