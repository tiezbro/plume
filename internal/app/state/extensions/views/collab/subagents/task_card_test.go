// task_card_test.go 验证 V13 BuildTask 对话流任务卡行为：
// 1:1 对齐 c9e681b7 纯粹单一 24px 无边框行（16px AgentAvatarAnimated + agent + 圆点 + description），
// 直接消费 TaskToolDetails（零 SummaryCard 依赖）、MCP 文本 sa-* 反查、
// card.updated 按 TaskID 严格隔离过滤、点击申请 open_panel 手势并调用 subagents.select_task、
// 零行旁停止按钮/零引擎胶囊/零错误子行，provider_native 与 childSessionID == "" 严格只读且明暗双语零重建。
package subagents

import (
	"encoding/json"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type taskCardTestHarness struct {
	calls        []panelTestRPC
	callErr      map[string]error
	gestures     [][2]string
	gestureToken string
	emit         func(topic string, payload json.RawMessage)
	unsubCnt     int
}

func newTaskCardTestHarness() *taskCardTestHarness {
	return &taskCardTestHarness{
		callErr:      map[string]error{},
		gestureToken: "gst-token-1",
	}
}

func (h *taskCardTestHarness) view(surfaceID, sessionID string, initPayload any) pluginsurface.View {
	return pluginsurface.View{
		PluginID:       "builtin.collab.subagents",
		SurfaceID:      surfaceID,
		PaneID:         "pane-chat",
		SessionID:      sessionID,
		InitialContext: marshalJSON(initPayload),
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			var parsed map[string]any
			_ = json.Unmarshal(args, &parsed)
			h.calls = append(h.calls, panelTestRPC{method: method, args: parsed})
			if err := h.callErr[method]; err != nil {
				done(nil, err)
				return
			}
			done(json.RawMessage(`{"ok":true}`), nil)
		},
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			h.emit = receive
			return func() { h.unsubCnt++ }
		},
		Gesture: func(action, target string) (string, error) {
			h.gestures = append(h.gestures, [2]string{action, target})
			return h.gestureToken, nil
		},
	}
}

func (h *taskCardTestHarness) deps() Deps {
	return Deps{
		EngineMeta: func(provider string) (string, string, bool) {
			if provider == "nova" {
				return "Nova Engine", "sparkles", true
			}
			return "", "", false
		},
	}
}

func mountTaskCardTester(
	t *testing.T, v pluginsurface.View, deps Deps, darkSig *ui.Signal[bool], outerBuilds *int,
) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		if outerBuilds != nil {
			*outerBuilds++
		}
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		ui.Box().Key("taskcard-test-host").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space8)).Children(func() {
			BuildTask(v, deps)
		})
	}, 460, 120)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	return tt
}

func TestTaskCardMCPParsingAndCardUpdatedTaskIDFilter(t *testing.T) {
	// 1. 无 Details 时从 MCP result 文本提取 sa-* ID，并且 summary 中的原始 sa-* 绝不泄露为标题。
	mcpRaw := marshalJSON(map[string]any{
		"sessionId": "sess-1",
		"callId":    "call-mcp-1",
		"toolName":  "mcp__plume__task",
		"summary":   "sa-abc12345",
		"result":    "Started subagent task sa-abc12345",
		"input":     map[string]any{"agent": "explore", "description": "梳理路由挂载"},
	})
	parsed := ParseTaskCardInitialContext(mcpRaw, "sess-1")
	if parsed.TaskID != "sa-abc12345" || parsed.Agent != "explore" || parsed.Description != "梳理路由挂载" {
		t.Fatalf("unexpected MCP parsed snapshot: %+v", parsed)
	}
	if parsed.CanStop() {
		t.Fatalf("task without local childSessionId must be strictly read-only (CanStop=false)")
	}

	// 2. 挂载裸 TaskToolDetails 卡并验证 card.updated 按 TaskID 严格过滤。
	darkSig := ui.NewSignal(false)
	h := newTaskCardTestHarness()
	initDetails := map[string]any{
		"taskId":          "sa-target",
		"parentSessionId": "sess-1",
		"childSessionId":  "child-target",
		"agent":           "explore",
		"description":     "排查状态订阅",
		"state":           pluginapi.CollabTaskStateRunning,
		"origin":          pluginapi.CollabTaskOriginLocal,
	}
	tt := mountTaskCardTester(t, h.view("card-1", "sess-1", initDetails), h.deps(), darkSig, nil)
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "sa-target") {
		t.Fatalf("raw internal sa-* task ID must never leak into visible card text:\n%s", joined)
	}
	if !tt.HasText("explore") || !tt.HasText("排查状态订阅") {
		t.Fatalf("expected initial local card text, got %q", tt.Texts())
	}
	// 1:1 忠实还原 c9e681b7 单一 24px 无边框极简单行：无停止按钮、无引擎胶囊、无状态挤压文本、无错误子行。
	if tt.HasText("正在运行") {
		t.Fatalf("V13 bare single-line card must not crowd row with redundant status badge text, got %q", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "停止"); ok {
		t.Fatalf("V13 pure single-line task card must not render adjacent stop button")
	}
	if rowBtn, ok := tt.AccessByRole(ui.RoleButton, "explore · 排查状态订阅"); !ok || rowBtn.Bounds.H < 23 || rowBtn.Bounds.H > 25 {
		t.Fatalf("expected 24px bare single-line task card row, ok=%v bounds=%+v", ok, rowBtn.Bounds)
	}

	// 发送不匹配 TaskID 的 card.updated：必须被完全忽略。
	h.emit(topicCardUpdated, marshalJSON(map[string]any{
		"taskId":      "sa-other",
		"description": "无关任务标题",
		"state":       pluginapi.CollabTaskStateFailed,
		"error":       "unrelated failure",
	}))
	tt.Frame()
	if tt.HasText("无关任务标题") || tt.HasText("unrelated failure") {
		t.Fatalf("card.updated with mismatched TaskID must be ignored, got %q", tt.Texts())
	}

	// 发送匹配 TaskID 的 card.updated：标题实时更新；失败态仅变色绝不额外渲染错误子行。
	h.emit(topicCardUpdated, marshalJSON(map[string]any{
		"taskId":      "sa-target",
		"description": "排查状态订阅（已定位）",
		"state":       pluginapi.CollabTaskStateFailed,
		"error":       "inner failure details",
	}))
	tt.Frame()
	if !tt.HasText("排查状态订阅（已定位）") {
		t.Fatalf("matching card.updated did not update card, got %q", tt.Texts())
	}
	if tt.HasText("inner failure details") {
		t.Fatalf("V13 pure single-line card must not render extra error sub-row, got %q", tt.Texts())
	}
	settingsAssertCleanReactive(t, tt)
}

func TestTaskCardLocalJumpAndPureSingleRow(t *testing.T) {
	darkSig := ui.NewSignal(false)
	h := newTaskCardTestHarness()
	initPayload := map[string]any{
		"sessionId": "sess-chat",
		"callId":    "tc-local-1",
		"toolName":  "task",
		"details": map[string]any{
			"taskId":          "sa-local-1",
			"parentSessionId": "sess-chat",
			"childSessionId":  "child-local-1",
			"agent":           "general",
			"description":     "实现本地子会话跳转",
			"state":           pluginapi.CollabTaskStateRunning,
			"origin":          pluginapi.CollabTaskOriginLocal,
		},
	}

	tt := mountTaskCardTester(t, h.view("card-local", "sess-chat", initPayload), h.deps(), darkSig, nil)
	if _, ok := tt.AccessByRole(ui.RoleButton, "停止"); ok {
		t.Fatalf("V13 pure single-line task card must not render stop button beside row")
	}

	// 点击卡片行申请 openPanel(subagents) 手势并调用 subagents.select_task(openPanel=true, gestureToken=...)。
	if err := tt.Click("general · 实现本地子会话跳转"); err != nil {
		t.Fatalf("click task card row failed: %v", err)
	}
	tt.Frame()
	if len(h.gestures) != 1 || h.gestures[0][0] != "openPanel" || h.gestures[0][1] != "subagents" {
		t.Fatalf("expected openPanel gesture for subagents, got %+v", h.gestures)
	}
	if len(h.calls) != 1 || h.calls[0].method != rpcSubagentsSelectTask ||
		h.calls[0].args["openPanel"] != true || h.calls[0].args["gestureToken"] != "gst-token-1" {
		t.Fatalf("unexpected select_task RPC payload: %+v", h.calls)
	}
	settingsAssertCleanReactive(t, tt)
}

func TestTaskCardProviderNativeAndEmptyChildStrictlyReadOnly(t *testing.T) {
	cases := []struct {
		name       string
		payload    map[string]any
		clickLabel string
	}{
		{
			name: "provider_native",
			payload: map[string]any{
				"sessionId": "sess-chat",
				"callId":    "tc-native-1",
				"toolName":  "Agent",
				"input": map[string]any{
					"subagent_type":  "reviewer",
					"description":    "远端代码审计",
					"provider":       "nova",
					"childSessionId": "remote-thread-99",
				},
				"details": map[string]any{
					"taskId":          "sa-native-1",
					"parentSessionId": "sess-chat",
					"agent":           "reviewer",
					"description":     "远端代码审计",
					"state":           pluginapi.CollabTaskStateRunning,
					"origin":          pluginapi.CollabTaskOriginProviderNative,
					"provider":        "nova",
				},
			},
			clickLabel: "reviewer · 远端代码审计",
		},
		{
			name: "empty_child_session_id",
			payload: map[string]any{
				"sessionId": "sess-chat",
				"callId":    "tc-empty-child",
				"toolName":  "task",
				"details": map[string]any{
					"taskId":          "sa-no-child",
					"parentSessionId": "sess-chat",
					"childSessionId":  "",
					"agent":           "explore",
					"description":     "尚未绑定本地子会话的只读任务",
					"state":           pluginapi.CollabTaskStateRunning,
					"origin":          pluginapi.CollabTaskOriginLocal,
				},
			},
			clickLabel: "explore · 尚未绑定本地子会话的只读任务",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := ParseTaskCardInitialContext(marshalJSON(tc.payload), "sess-chat")
			if !snap.IsProviderNativeOrReadOnly() || snap.CanStop() {
				t.Fatalf("read-only task (%s) must have IsProviderNativeOrReadOnly=true and CanStop=false, got %+v", tc.name, snap)
			}

			darkSig := ui.NewSignal(false)
			outerBuilds := 0
			h := newTaskCardTestHarness()
			tt := mountTaskCardTester(t, h.view("card-"+tc.name, "sess-chat", tc.payload), h.deps(), darkSig, &outerBuilds)

			// 严禁渲染停止按钮、多余引擎胶囊或错误子行，严格保持 24px 单一裸行。
			if _, ok := tt.AccessByRole(ui.RoleButton, "停止"); ok {
				t.Fatalf("read-only task (%s) must never show stop button", tc.name)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, "Stop"); ok {
				t.Fatalf("read-only task (%s) must never show English stop button", tc.name)
			}
			if tt.HasText("Nova Engine") {
				t.Fatalf("V13 pure single-line card must not render extra engine badge pill, texts=%q", tt.Texts())
			}

			// 仍可点击跳转打开只读右侧面板。
			if err := tt.Click(tc.clickLabel); err != nil {
				t.Fatalf("click read-only card row failed: %v", err)
			}
			tt.Frame()
			if len(h.calls) != 1 || h.calls[0].method != rpcSubagentsSelectTask || h.calls[0].args["openPanel"] != true {
				t.Fatalf("read-only card click should open panel via select_task, calls=%+v", h.calls)
			}

			// 明暗主题与中英文热切换零重建且零响应式违规。
			darkSig.Set(true)
			tt.SetLocale("en")
			tt.Frame()
			tt.Frame()
			if outerBuilds != 1 {
				t.Fatalf("expected zero outer rebuilds on theme/locale switch, got %d", outerBuilds)
			}
			settingsAssertCleanReactive(t, tt)
		})
	}
}
