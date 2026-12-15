// panel_context_test.go 回归验证 DefaultHarness 的 <workspace_panel_state> 每轮动态注入：
//  1. 绝不改动静态 SystemPrompt（跨轮切换网页/面板状态时 System 逐字节完全一致，守住前缀缓存）；
//  2. 精准附加在最新一条非 tool_result 用户消息副本上，不污染原 history 切片，多步工具调用期间位置稳定。
package harness

import (
	"context"
	"strings"
	"testing"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
)

func TestPanelContextInjectedIntoUserMessageCopyWithoutMutatingStaticSystemPrompt(t *testing.T) {
	ctx := context.Background()
	store, sum := openStore(t)
	k := agent.NewKernel(store, agent.NewRegistry())
	h := NewDefaultHarness(k)
	now := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)

	history := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "这个浏览器中有啥内容"}}},
	}
	reqEmpty := agent.TurnRequest{SessionID: sum.ID}
	reqGitHub := agent.TurnRequest{
		SessionID:    sum.ID,
		PanelContext: "<workspace_panel_state>\nRight workspace side panel status: open\nTabs:\n1. [active] browser (1 web tab(s)):\n   - tabId=t1 [active] \"GitHub\" https://github.com/\n</workspace_panel_state>",
	}
	reqDocs := agent.TurnRequest{
		SessionID:    sum.ID,
		PanelContext: "<workspace_panel_state>\nRight workspace side panel status: collapsed\nTabs:\n1. preview: path=\"README.md\" mode=markdown\n</workspace_panel_state>",
	}

	prepEmpty := h.prepareStepContext(ctx, reqEmpty, agent.PermissionAuto, true, history, nil, nil, nil, "", now)
	prepGH := h.prepareStepContext(ctx, reqGitHub, agent.PermissionAuto, true, history, nil, nil, nil, "", now)
	prepDocs := h.prepareStepContext(ctx, reqDocs, agent.PermissionAuto, true, history, nil, nil, nil, "", now)

	// 1. 静态 SystemPrompt 严禁因面板内容变化而改动（前缀缓存 100% 安全）。
	if prepEmpty.System != prepGH.System || prepGH.System != prepDocs.System {
		t.Fatalf("PanelContext 严禁污染静态 SystemPrompt 破坏前缀缓存：\nempty=%d gh=%d docs=%d",
			len(prepEmpty.System), len(prepGH.System), len(prepDocs.System))
	}
	if strings.Contains(prepGH.System, "<workspace_panel_state>") {
		t.Fatal("静态 SystemPrompt 不得包含 <workspace_panel_state>")
	}

	// 2. 原始 history 不得被原地修改，发往模型的消息副本应携带 <workspace_panel_state>。
	if len(history[0].Content) != 1 {
		t.Fatalf("原始 history 切片不得被污染，got=%+v", history[0].Content)
	}
	foundGH := false
	for _, msg := range prepGH.Messages {
		if msg.Role == llm.RoleUser && strings.Contains(msg.Text(), "tabId=t1") && strings.Contains(msg.Text(), "https://github.com/") {
			foundGH = true
		}
	}
	if !foundGH {
		t.Fatalf("模型请求用户消息副本缺少 <workspace_panel_state>：msgs=%+v", prepGH.Messages)
	}

	// 3. 多步工具调用期间（history 末尾追加 assistant(tool_use) + user(tool_result)），
	// <workspace_panel_state> 必须稳稳留在原真实用户消息（索引 0）上，而不是漂移到 tool_result 后面破坏前缀缓存。
	step2History := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "这个浏览器中有啥内容"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "c1", Name: "browser_act"}}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "c1", Result: "ok"}}},
	}
	outStep2 := appendPanelContextToLastUserMsg(step2History, reqGitHub.PanelContext)
	if len(outStep2) != 3 {
		t.Fatalf("多步工具调用不应额外插入孤立用户消息，len=%d", len(outStep2))
	}
	if !strings.Contains(outStep2[0].Text(), "<workspace_panel_state>") {
		t.Fatalf("多步工具调用中 <workspace_panel_state> 应稳定锚定在真实用户消息上：msg0=%+v", outStep2[0])
	}
	if strings.Contains(outStep2[2].Text(), "<workspace_panel_state>") {
		t.Fatalf("多步工具调用中 <workspace_panel_state> 不应漂移到 tool_result 消息上：msg2=%+v", outStep2[2])
	}
}
