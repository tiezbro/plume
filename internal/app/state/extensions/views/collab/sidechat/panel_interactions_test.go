// panel_interactions_test.go 验证 V09（BuildPanel）的任务条动作、引用注入与跨实例隔离、
// 队列移交、关闭确认弹窗与不再询问、以及仅跟随当前活跃窗格/窗口的快捷键与模型选择器隔离。
package sidechat

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestPanelTaskStripActionsQuoteInjectionAndQueueHandoff(t *testing.T) {
	h := newMockViewHarness()
	h.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if strings.HasPrefix(method, "dispatch_withdraw:") {
			done(marshalJSON(map[string]any{"ok": true, "draft": "被撤回的指令文案"}), nil)
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}
	palSig := ui.NewSignal(testLightPalette())
	view := h.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:1",
		TabID:          1,
		OwnerSessionID: "parent-1",
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			SessionID:       "child-1",
			AboveComposerBanners: []pluginapi.ChildSessionBanner{
				{
					ID: "dispatch-tk-q", Title: "排队任务", Text: "已排队", Tone: "info",
					Actions: []pluginapi.ChildSessionAction{
						{ID: "dispatch_run_now:tk-q", Label: "立即执行"},
						{ID: "dispatch_withdraw:tk-q", Label: "撤回"},
						{ID: "dispatch_cancel:tk-q", Label: "取消"},
					},
				},
				{
					ID: "dispatch-tk-f", Title: "失败任务", Text: "失败: exit 1", Tone: "danger",
					Actions: []pluginapi.ChildSessionAction{
						{ID: "dispatch_retry:tk-f", Label: "重试"},
						{ID: "dispatch_dismiss:tk-f", Label: "移除"},
					},
				},
			},
		}),
	})

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(view, Deps{})
	}, 420, 540)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 对齐旧版极简 TaskStrip：无「交办给主会话」折叠卡片头。
	if tt.HasText("交办给主会话") {
		t.Fatalf("TaskStrip 不应渲染卡片头，texts=%q", tt.Texts())
	}

	// 1. 立即执行、重试、撤回（撤回同时回填当前子会话输入框）。
	if err := tt.Click("立即执行"); err != nil {
		t.Fatalf("点击立即执行失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("重试或继续"); err != nil {
		t.Fatalf("点击重试失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("撤回这个任务"); err != nil {
		t.Fatalf("点击撤回失败: %v", err)
	}
	tt.Frame()

	if info, ok := tt.AccessNamed("问点关于这个会话的事"); !ok || info.Value != "被撤回的指令文案" {
		t.Fatalf("撤回排队任务应将指令回填到当前子会话草稿，ok=%v val=%q", ok, info.Value)
	}

	// 2. 其他子会话/其他 surfaceId 的引用注入应被隔离；命中本子会话的引用正常注入并经 slot.invoke 移交。
	h.emit(topicSideChatQuote, map[string]any{
		"surfaceId": "ext:plume.side-chat:side-chat:2",
		"sessionId": "child-2",
		"quote":     "无关面板的引用",
	})
	tt.Frame()
	if tt.HasText("无关面板的引用") {
		t.Fatalf("其他面板实例的引用不应串入本面板，texts=%q", tt.Texts())
	}

	h.emit(topicSideChatQuote, map[string]any{
		"surfaceId": "ext:plume.side-chat:side-chat:1",
		"sessionId": "child-1",
		"quote":     "关键日志片段",
	})
	tt.Frame()
	if !tt.HasText("关键日志片段") {
		t.Fatalf("应渲染注入的引用片段，texts=%q", tt.Texts())
	}
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("带引用发送失败: %v", err)
	}
	tt.Frame()

	// 再输入无引用纯文本发送，走 queue 移交。
	if err := tt.Click("问点关于这个会话的事"); err != nil {
		t.Fatalf("聚焦输入框失败: %v", err)
	}
	tt.Type("转入侧聊的排队问题")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("排队移交发送失败: %v", err)
	}
	tt.Frame()

	var sawRunNow, sawRetry, sawWithdraw, sawQuoteInvoke, sawQueueInvoke bool
	for _, call := range h.calls {
		switch call.Method {
		case "dispatch_run_now:tk-q":
			sawRunNow = true
		case "dispatch_retry:tk-f":
			sawRetry = true
		case "dispatch_withdraw:tk-q":
			sawWithdraw = true
		case rpcSlotInvoke:
			if call.Args["actionId"] == defaultActionQuote && call.Args["gestureToken"] == "gtok-openPanel" {
				sawQuoteInvoke = true
			}
			if call.Args["actionId"] == defaultActionQueue && call.Args["gestureToken"] == "gtok-openPanel" {
				sawQueueInvoke = true
			}
		}
	}
	if !sawRunNow || !sawRetry || !sawWithdraw || !sawQuoteInvoke || !sawQueueInvoke {
		t.Fatalf("动作 RPC 覆盖不足: runNow=%v retry=%v withdraw=%v quote=%v queue=%v calls=%+v",
			sawRunNow, sawRetry, sawWithdraw, sawQuoteInvoke, sawQueueInvoke, h.calls)
	}
	assertCleanReactive(t, tt)
}

func TestPanelCloseConfirmDialogEmptyDirectCloseAndDontAskPersistence(t *testing.T) {
	// 场景 A：空会话通过 ⌥⌘W 关闭直接放行，不弹确认框。
	hEmpty := newMockViewHarness()
	hEmpty.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == defaultActionTabClose {
			done(marshalJSON(map[string]any{"ok": true, "closed": true, "tabId": "sc-empty"}), nil)
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}
	palSig := ui.NewSignal(testLightPalette())
	viewEmpty := hEmpty.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:11",
		TabID:          11,
		OwnerSessionID: "parent-1",
		Shown:          ui.NewSignal(true),
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			ActiveTabID:     "sc-empty",
			SessionID:       "child-empty",
		}),
	})
	ttEmpty := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(viewEmpty, Deps{BuildChild: func(sid string, aboveComposer func()) {
			ui.Text("BODY:" + sid)
			if aboveComposer != nil {
				aboveComposer()
			}
		}})
	}, 440, 500)
	ttEmpty.SetLocale("zh-Hans")
	ttEmpty.Frame()

	ttEmpty.Key(ui.Cmd|ui.Alt, ui.KeyW)
	ttEmpty.Frame()
	if ttEmpty.HasText("关闭侧边聊天？") || ttEmpty.HasText("BODY:child-empty") {
		t.Fatalf("空会话关闭应直接清理且不弹确认框，texts=%q", ttEmpty.Texts())
	}
	assertCleanReactive(t, ttEmpty)

	// 场景 B：有消息会话关闭返回 needsConfirm -> 弹确认框 -> 取消保留 -> 再关勾选「不再询问」发 tab_close_dont_ask，
	// 全程绝不私自拦截或调用宿主 panel.beforeClose。
	hFull := newMockViewHarness()
	hFull.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case defaultActionTabClose:
			done(marshalJSON(map[string]any{
				"ok": true, "closed": false, "needsConfirm": true, "tabId": "sc-full", "sessionId": "child-full",
			}), nil)
		case defaultActionTabCloseCancel:
			done(marshalJSON(map[string]any{"ok": true, "closed": false}), nil)
		case defaultActionTabCloseDontAsk:
			done(marshalJSON(map[string]any{"ok": true, "closed": true, "tabId": "sc-full"}), nil)
		default:
			done(json.RawMessage(`{"ok":true}`), nil)
		}
	}
	viewFull := hFull.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:12",
		TabID:          12,
		OwnerSessionID: "parent-1",
		Shown:          ui.NewSignal(true),
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			ActiveTabID:     "sc-full",
			SessionID:       "child-full",
		}),
	})
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(viewFull, Deps{BuildChild: func(sid string, aboveComposer func()) {
			ui.Text("BODY:" + sid)
			if aboveComposer != nil {
				aboveComposer()
			}
		}})
	}, 460, 560)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	tt.Key(ui.Cmd|ui.Alt, ui.KeyW)
	tt.Frame()
	if !tt.HasText("关闭侧边聊天？") {
		t.Fatalf("有消息会话关闭应弹出确认框，texts=%q", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("点击取消失败: %v", err)
	}
	tt.Frame()
	if tt.HasText("关闭侧边聊天？") || !tt.HasText("BODY:child-full") {
		t.Fatalf("取消后应关闭弹窗并保留子会话，texts=%q", tt.Texts())
	}

	tt.Key(ui.Cmd|ui.Alt, ui.KeyW)
	tt.Frame()
	if err := tt.Click("不再询问"); err != nil {
		t.Fatalf("勾选不再询问失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("关闭侧边聊天"); err != nil {
		t.Fatalf("点击确认关闭失败: %v", err)
	}
	tt.Frame()
	if tt.HasText("BODY:child-full") {
		t.Fatalf("确认关闭后应卸载子会话正文，texts=%q", tt.Texts())
	}

	sawCancel := false
	sawDontAsk := false
	for _, call := range hFull.calls {
		if call.Method == "panel.beforeClose" {
			t.Fatal("BuildPanel 严禁私自拦截或覆盖宿主 panel.beforeClose 守卫")
		}
		if call.Method == defaultActionTabCloseCancel {
			sawCancel = true
		}
		if call.Method == defaultActionTabCloseDontAsk {
			sawDontAsk = true
		}
	}
	if !sawCancel || !sawDontAsk {
		t.Fatalf("缺少关闭确认 RPC 记录: cancel=%v dontAsk=%v calls=%+v", sawCancel, sawDontAsk, hFull.calls)
	}
	assertCleanReactive(t, tt)
}

func TestPanelShortcutsFollowActivePaneAndNoExtraModelFooter(t *testing.T) {
	hA := newMockViewHarness()
	hB := newMockViewHarness()
	shownA := ui.NewSignal(true)
	shownB := ui.NewSignal(false)
	palSig := ui.NewSignal(testLightPalette())

	modelPickerCalls := 0
	unexpectedPicker := func(opts ModelPickerOptions) {
		modelPickerCalls++
		ui.Text("UNEXPECTED:" + opts.Key + ":" + opts.Selected)
	}

	viewA := hA.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:1",
		TabID:          1,
		WindowID:       "win-a",
		PaneID:         "pane-a",
		OwnerSessionID: "parent-a",
		Shown:          shownA,
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-a",
			SessionID:       "ca-1",
		}),
	})
	viewB := hB.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:2",
		TabID:          2,
		WindowID:       "win-b",
		PaneID:         "pane-b",
		OwnerSessionID: "parent-b",
		Shown:          shownB,
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-b",
			SessionID:       "cb-1",
		}),
	})

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPanel(viewA, Deps{
				ModelPicker: unexpectedPicker,
				BuildChild: func(sid string, above func()) {
					ui.Text(sid)
					if above != nil {
						above()
					}
				},
			})
			BuildPanel(viewB, Deps{
				ModelPicker: unexpectedPicker,
				BuildChild: func(sid string, above func()) {
					ui.Text(sid)
					if above != nil {
						above()
					}
				},
			})
		})
	}, 800, 500)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. 即使宿主传入 ModelPicker，BuildPanel 也绝不在面板底栏额外渲染模型选择器或改写全局默认模型。
	if modelPickerCalls != 0 {
		t.Fatalf("BuildPanel 不得在底栏额外渲染 ModelPicker，got=%d", modelPickerCalls)
	}

	// 2. 推送 A 切换到新父会话 parent-a2，再按 ⌥⌘N：仅可见的窗格 A 触发且命中实时 parent-a2，隐藏窗格 B 零触发。
	hA.emit(topicChildSessionUpdated, pluginapi.ChildSessionViewState{
		ParentSessionID: "parent-a2",
		SessionID:       "ca-1",
	})
	tt.Frame()
	tt.Key(ui.Cmd|ui.Alt, ui.KeyN)
	tt.Frame()

	aNewParent := ""
	for _, c := range hA.calls {
		if c.Method == defaultActionTabNew {
			aNewParent, _ = c.Args["parentSessionId"].(string)
		}
	}
	if aNewParent != "parent-a2" {
		t.Fatalf("可见窗格 A 快捷键应命中实时父会话 parent-a2，got=%q calls=%+v", aNewParent, hA.calls)
	}
	for _, c := range hB.calls {
		if c.Method == defaultActionTabNew {
			t.Fatalf("隐藏窗格 B 不得响应快捷键，calls=%+v", hB.calls)
		}
	}

	// 3. 切换可见性至 B，再次按下 ⌥⌘N 仅命中 B。
	shownA.Set(false)
	shownB.Set(true)
	tt.Frame()
	tt.Key(ui.Cmd|ui.Alt, ui.KeyN)
	tt.Frame()

	bNewCount := 0
	for _, c := range hB.calls {
		if c.Method == defaultActionTabNew && c.Args["parentSessionId"] == "parent-b" {
			bNewCount++
		}
	}
	if bNewCount != 1 {
		t.Fatalf("切到窗格 B 后快捷键应命中 parent-b，got=%d calls=%+v", bNewCount, hB.calls)
	}

	// 4. 错误恢复验证：动作失败展示错误横幅。
	hB.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == defaultActionTabNew {
			done(nil, errors.New("engine missing"))
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}
	tt.Key(ui.Cmd|ui.Alt, ui.KeyN)
	tt.Frame()
	if !tt.HasText("engine missing") {
		t.Fatalf("动作失败应呈现错误提示，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestPanelStructuredQuoteHostDeliveryDedupTaskStripCenterAndGestures(t *testing.T) {
	palSig := ui.NewSignal(testLightPalette())
	h := newMockViewHarness()
	h.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcChildSessionState {
			done(marshalJSON(map[string]any{
				"surfaceId": "ext:plume.side-chat:side-chat:31",
				"childSession": pluginapi.ChildSessionViewState{
					ParentSessionID: "parent-1",
					ActiveTabID:     "sc-31",
					SessionID:       "child-31",
					AboveComposerBanners: []pluginapi.ChildSessionBanner{
						{ID: "dispatch-tk-w", Title: "居中最大宽任务条", Text: "执行中", Tone: "info"},
					},
				},
				"pendingQuotes": []map[string]any{
					{"quoteId": "scq-1", "sessionId": "child-31", "quote": "首条待消费引用", "fromLabel": "user"},
				},
			}), nil)
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}

	type deliveredQuote struct {
		sid, text, from string
	}
	var gotQuotes []deliveredQuote

	view := h.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:31",
		TabID:          31,
		OwnerSessionID: "parent-1",
		Shown:          ui.NewSignal(true),
	})
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(view, Deps{
			BuildChild: func(sid string, aboveComposer func()) {
				ui.Column().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
					ui.Text("BODY:" + sid)
					if aboveComposer != nil {
						aboveComposer()
					}
					ui.Text("COMPOSER:" + sid)
				})
			},
			AddChildQuote: func(childSessionID, quoteText, fromLabel string) bool {
				gotQuotes = append(gotQuotes, deliveredQuote{sid: childSessionID, text: quoteText, from: fromLabel})
				return true
			},
		})
	}, 1000, 520)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if len(gotQuotes) != 1 || gotQuotes[0] != (deliveredQuote{sid: "child-31", text: "首条待消费引用", from: "user"}) {
		t.Fatalf("pendingQuotes 应经 AddChildQuote 投递给宿主芯片，got=%+v", gotQuotes)
	}
	// 同 quoteId 重复经 sidechat.quote 推送必须去重，且本地回退引用栏不得重复渲染。
	h.emit(topicSideChatQuote, map[string]any{
		"quoteId":   "scq-1",
		"surfaceId": "ext:plume.side-chat:side-chat:31",
		"sessionId": "child-31",
		"quote":     "首条待消费引用",
		"fromLabel": "user",
	})
	h.emit(topicSideChatQuote, map[string]any{
		"quoteId":   "scq-2",
		"surfaceId": "ext:plume.side-chat:side-chat:31",
		"sessionId": "child-31",
		"quote":     "第二条结构化引用",
		"fromLabel": "model",
	})
	tt.Frame()
	if len(gotQuotes) != 2 || gotQuotes[1] != (deliveredQuote{sid: "child-31", text: "第二条结构化引用", from: "assistant"}) {
		t.Fatalf("应按 quoteId 去重并归一化非 user 来源为 assistant，got=%+v", gotQuotes)
	}
	if tt.HasText("首条待消费引用") || tt.HasText("第二条结构化引用") {
		t.Fatalf("AddChildQuote 返回 true 后不得在本地回退引用条重复渲染，texts=%q", tt.Texts())
	}

	// 验证宽容器下 TaskStrip 居中且最大宽不超 chatMaxWidth（760）。
	taskRect, okTask := tt.Find("居中最大宽任务条")
	if !okTask {
		t.Fatalf("未找到 TaskStrip 文本，texts=%q", tt.Texts())
	}
	if taskRect.W > chatMaxWidth || taskRect.X < 100 {
		t.Fatalf("宽容器下 TaskStrip 应居中且受 760px 上限约束，rect=%+v", taskRect)
	}

	// 验证 ⌥⌘N 申请 openPanel:side-chat 手势，⌥⌘W 申请 closePanel:side-chat 手势。
	tt.Key(ui.Cmd|ui.Alt, ui.KeyN)
	tt.Frame()
	tt.Key(ui.Cmd|ui.Alt, ui.KeyW)
	tt.Frame()
	sawOpenPanel, sawClosePanel := false, false
	for _, g := range h.gestures {
		if g == "openPanel:side-chat" {
			sawOpenPanel = true
		}
		if g == "closePanel:side-chat" {
			sawClosePanel = true
		}
	}
	if !sawOpenPanel || !sawClosePanel {
		t.Fatalf("新建/关闭标签快捷键应分别申请 openPanel/closePanel 手势，got=%v", h.gestures)
	}
	assertCleanReactive(t, tt)
}
