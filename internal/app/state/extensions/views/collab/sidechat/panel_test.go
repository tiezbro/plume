// panel_test.go 验证 V09（BuildPanel）对齐 c9e681b7 单行顶层多标签形态：
// 零内嵌次级标签栏、零冗余大页头、居中空态、按 v.TabID/v.SurfaceID 一对一单子会话绑定、
// 跨顶层面板实例事件与草稿/滚动锚点隔离、以及任务状态与子会话存在性严格分离。
package sidechat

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

type recordedRPC struct {
	Method string
	Args   map[string]any
}

type mockViewHarness struct {
	calls       []recordedRPC
	gestures    []string
	emit        func(topic string, payload any)
	callHandler func(method string, args json.RawMessage, done func(json.RawMessage, error))
	gestureErr  error
}

func newMockViewHarness() *mockViewHarness {
	return &mockViewHarness{}
}

func (m *mockViewHarness) makeView(base pluginsurface.View) pluginsurface.View {
	var sub func(topic string, payload json.RawMessage)
	m.emit = func(topic string, payload any) {
		if sub == nil {
			return
		}
		var raw json.RawMessage
		switch v := payload.(type) {
		case json.RawMessage:
			raw = v
		case []byte:
			raw = v
		case string:
			raw = json.RawMessage(v)
		default:
			raw = marshalJSON(v)
		}
		sub(topic, raw)
	}
	base.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		var decoded map[string]any
		_ = decodeJSON(args, &decoded)
		m.calls = append(m.calls, recordedRPC{Method: method, Args: decoded})
		if m.callHandler != nil {
			m.callHandler(method, args, done)
			return
		}
		if done != nil {
			done(json.RawMessage(`{"ok":true}`), nil)
		}
	}
	base.Subscribe = func(receive func(topic string, payload json.RawMessage)) func() {
		sub = receive
		return func() { sub = nil }
	}
	base.Gesture = func(actionID, targetID string) (string, error) {
		m.gestures = append(m.gestures, actionID+":"+targetID)
		if m.gestureErr != nil {
			return "", m.gestureErr
		}
		return "gtok-" + actionID, nil
	}
	return base
}

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在构建期写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖副作用 StaticEffects=%v", se)
	}
}

func testLightPalette() theme.Palette {
	p := theme.Compute(false, theme.AccentBlue, 0.6)
	p.Reduced = true
	return p
}

func TestPanelSingleTabZeroSecondaryHeaderAndSurfaceTabBinding(t *testing.T) {
	h1 := newMockViewHarness()
	var pendingInitDone func(json.RawMessage, error)
	h1.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcChildSessionState {
			pendingInitDone = done
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}

	palSig := ui.NewSignal(testLightPalette())
	builtChildren := make([]string, 0)

	view1 := h1.makeView(pluginsurface.View{
		PluginID:       "plume.side-chat",
		SlotID:         "side-chat",
		SurfaceID:      "ext:plume.side-chat:side-chat:1",
		TabID:          1,
		OwnerSessionID: "parent-1",
		PaneID:         "pane-a",
		WindowID:       "win-1",
		Shown:          ui.NewSignal(true),
	})

	modelPickerCalls := 0
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(view1, Deps{
			ModelPicker: func(key, selected string, _ func(string)) {
				modelPickerCalls++
				ui.Text("UNEXPECTED_PICKER:" + key + ":" + selected)
			},
			BuildChild: func(childSessionID string, aboveComposer func()) {
				builtChildren = append(builtChildren, childSessionID)
				ui.Text("CHILD:" + childSessionID)
				if aboveComposer != nil {
					aboveComposer()
				}
			},
		})
	}, 420, 560)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. 初始空态：仅居中 PanelEmpty（「侧边聊天」+「围绕当前对话聊一聊」），零 BuildChild("")，零次级标签与底栏模型选择器。
	if len(builtChildren) != 0 {
		t.Fatalf("空态不应调用 BuildChild，got=%v", builtChildren)
	}
	if modelPickerCalls != 0 {
		t.Fatalf("BuildPanel 空态严禁渲染底栏模型选择器，got=%d", modelPickerCalls)
	}
	if !tt.HasText("侧边聊天") || !tt.HasText("围绕当前对话聊一聊") {
		t.Fatalf("空态应渲染居中 PanelEmpty，texts=%q", tt.Texts())
	}
	if tt.HasText("新建侧聊标签") || tt.HasText("关闭确认") {
		t.Fatalf("空态严禁出现内嵌次级新建按钮或冗余设置页头，texts=%q", tt.Texts())
	}

	// 验证初始 child_session.state RPC 透传了顶层面板 surfaceId 与 tabId。
	sawInitRPC := false
	for _, call := range h1.calls {
		if call.Method == rpcChildSessionState &&
			call.Args["surfaceId"] == "ext:plume.side-chat:side-chat:1" &&
			call.Args["tabId"] == float64(1) {
			sawInitRPC = true
		}
	}
	if !sawInitRPC {
		t.Fatalf("初始 child_session.state RPC 必须携带 surfaceId 与 tabId，calls=%+v", h1.calls)
	}

	// 2. 即使后端过渡期推送了含 Tabs/AllowAddTab/HeaderActions/Title/Subtitle 的快照，
	//    面板也绝不渲染次级标签栏或第三行大页头，且按 TabID=1 一对一绑定对应子会话。
	h1.emit(topicChildSessionUpdated, map[string]any{
		"surfaceId": "ext:plume.side-chat:side-chat:1",
		"childSession": pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			Title:           "侧边聊天",
			Subtitle:        "围绕当前对话聊一聊",
			AllowAddTab:     true,
			ActiveTabID:     "2",
			SessionID:       "child-2",
			HeaderActions: []pluginapi.ChildSessionAction{
				{ID: "toggle_confirm_close", Label: "关闭确认", Icon: "settings", Active: true},
			},
			Tabs: []pluginapi.ChildSessionTabItem{
				{ID: "1", SessionID: "child-1", Title: "侧聊 1", Closable: true},
				{ID: "2", SessionID: "child-2", Title: "侧聊 2", Unread: true, Closable: true},
			},
		},
	})
	tt.Frame()

	// 迟到的旧初始 RPC 返回空态必须被事件序号守卫忽略。
	if pendingInitDone != nil {
		pendingInitDone(marshalJSON(pluginapi.ChildSessionViewState{ParentSessionID: "parent-1"}), nil)
		tt.Frame()
	}

	if !tt.HasText("CHILD:child-1") || tt.HasText("CHILD:child-2") {
		t.Fatalf("TabID=1 面板应一对一绑定 child-1，texts=%q", tt.Texts())
	}
	if modelPickerCalls != 0 {
		t.Fatalf("BuildPanel 活跃态严禁在 BuildChild 下方渲染底栏模型选择器，got=%d", modelPickerCalls)
	}
	for _, call := range h1.calls {
		if call.Method == rpcSetDefaultModel {
			t.Fatalf("BuildPanel 严禁调用 sidechat.set_default_model 篡改全局默认设置，calls=%+v", h1.calls)
		}
	}
	for _, forbidden := range []string{"侧聊 1", "侧聊 2", "关闭确认", "围绕当前对话聊一聊", "新建侧聊标签"} {
		if tt.HasText(forbidden) {
			t.Fatalf("已绑定子会话的单面板严禁绘制次级标签栏或冗余大页头(%q)，texts=%q", forbidden, tt.Texts())
		}
	}
	if _, hasAdd := tt.Find("添加"); hasAdd {
		t.Fatal("已绑定子会话的单面板严禁绘制内嵌 [+] 标签按钮")
	}

	// 3. 属于其他顶层面板实例（surfaceId=...:2）的事件必须被本面板忽略，绝不串改 child-1。
	h1.emit(topicChildSessionUpdated, map[string]any{
		"surfaceId": "ext:plume.side-chat:side-chat:2",
		"childSession": pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			SessionID:       "child-other",
		},
	})
	tt.Frame()
	if !tt.HasText("CHILD:child-1") || tt.HasText("CHILD:child-other") {
		t.Fatalf("其他 surfaceId 推送不得串改当前面板绑定，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestPanelSeparatesTaskStateFromChildExistenceAndPreservesPerChildDraftScroll(t *testing.T) {
	// 场景 A：空 SessionID 时不调 BuildChild("")，任务条仍独立渲染；
	// 绑定 child-1 后，连续任务条更新不得触发 BuildChild 重建。
	hA := newMockViewHarness()
	palSig := ui.NewSignal(testLightPalette())
	childBuilds := 0
	viewA := hA.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:10",
		TabID:          10,
		OwnerSessionID: "parent-1",
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			SessionID:       "",
			AboveComposerBanners: []pluginapi.ChildSessionBanner{
				{ID: "dispatch-tk1", Title: "独立任务一", Text: "排队中", Tone: "info"},
			},
		}),
	})
	aboveComposerSlots := 0
	ttA := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(viewA, Deps{
			BuildChild: func(sid string, aboveComposer func()) {
				if sid == "" {
					t.Errorf("严禁以空 childSessionID 调用 BuildChild")
				}
				childBuilds++
				ui.Column().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
					ui.Text("BODY:" + sid)
					if aboveComposer != nil {
						aboveComposerSlots++
						aboveComposer()
					}
					ui.Text("COMPOSER:" + sid)
				})
			},
		})
	}, 400, 500)
	ttA.SetLocale("zh-Hans")
	ttA.Frame()

	if childBuilds != 0 {
		t.Fatalf("空 SessionID 不得调用 BuildChild，got=%d", childBuilds)
	}
	if !ttA.HasText("独立任务一") {
		t.Fatalf("无子会话时任务条仍须独立呈现，texts=%q", ttA.Texts())
	}

	hA.emit(topicChildSessionUpdated, pluginapi.ChildSessionViewState{
		ParentSessionID: "parent-1",
		SessionID:       "child-1",
		AboveComposerBanners: []pluginapi.ChildSessionBanner{
			{ID: "dispatch-tk1", Title: "独立任务一", Text: "排队中", Tone: "info"},
		},
	})
	ttA.Frame()
	if childBuilds != 1 {
		t.Fatalf("首次绑定 child-1 应调用 BuildChild 1 次，got=%d", childBuilds)
	}
	hA.emit(topicChildSessionUpdated, pluginapi.ChildSessionViewState{
		ParentSessionID: "parent-1",
		SessionID:       "child-1",
		AboveComposerBanners: []pluginapi.ChildSessionBanner{
			{ID: "dispatch-tk1", Title: "独立任务一", Text: "已完成", Tone: "success"},
			{ID: "dispatch-tk2", Title: "独立任务二", Text: "主会话执行中", Tone: "info"},
		},
	})
	ttA.Frame()
	if childBuilds != 1 || aboveComposerSlots != 1 {
		t.Fatalf("任务条变更不得重建 BuildChild，且 TaskStrip 须通过 aboveComposer 挂载，builds=%d slots=%d", childBuilds, aboveComposerSlots)
	}
	if !ttA.HasText("独立任务二") {
		t.Fatalf("任务条应增量展示新任务，texts=%q", ttA.Texts())
	}
	// 验证 TaskStrip 经 aboveComposer 严格位于消息区与输入框之间（1:1 对齐 c9e681b7 AboveComposerSlot）。
	bodyRect, okBody := ttA.Find("BODY:child-1")
	taskRect, okTask := ttA.Find("独立任务二")
	compRect, okComp := ttA.Find("COMPOSER:child-1")
	if !okBody || !okTask || !okComp || !(bodyRect.Y < taskRect.Y && taskRect.Y < compRect.Y) {
		t.Fatalf("TaskStrip 须位于消息流与输入框之间，body=%v(%v) task=%v(%v) comp=%v(%v)",
			bodyRect, okBody, taskRect, okTask, compRect, okComp)
	}
	assertCleanReactive(t, ttA)

	// 场景 B：两个顶层面板实例（TabID=1 / TabID=2）各自一对一绑定 child-1 / child-2，
	// 并在并发挂载与同面板切回子会话时均保持独立草稿与真实滚动锚点不串台。
	longLog1 := make([]string, 40)
	longLog2 := make([]string, 40)
	for i := range longLog1 {
		longLog1[i] = "子一消息-" + strings.Repeat("甲", 4)
		longLog2[i] = "子二消息-" + strings.Repeat("乙", 4)
	}
	longLog1[0] = "子一首行"
	longLog2[0] = "子二首行"

	h1 := newMockViewHarness()
	h2 := newMockViewHarness()

	view1 := h1.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:1",
		TabID:          1,
		OwnerSessionID: "parent-1",
		Shown:          ui.NewSignal(true),
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			SessionID:       "child-1",
			Placeholder:     "输入子一草稿",
			ActivityLog:     longLog1,
		}),
	})
	view2 := h2.makeView(pluginsurface.View{
		SurfaceID:      "ext:plume.side-chat:side-chat:2",
		TabID:          2,
		OwnerSessionID: "parent-1",
		Shown:          ui.NewSignal(true),
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			SessionID:       "child-2",
			Placeholder:     "输入子二草稿",
			ActivityLog:     longLog2,
		}),
	})

	ttB := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Width(420), s.Height(s.Fill)).Children(func() {
				BuildPanel(view1, Deps{})
			})
			ui.Box().Style(s.Width(420), s.Height(s.Fill)).Children(func() {
				BuildPanel(view2, Deps{})
			})
		})
	}, 840, 320)
	ttB.SetLocale("zh-Hans")
	ttB.Frame()

	readDraft := func(tt *ui.Tester, placeholder string) string {
		info, ok := tt.AccessNamed(placeholder)
		if !ok {
			return ""
		}
		return info.Value
	}

	// 顶层标签 1：向下滚轮并输入草稿一，顶层标签 2 保持顶部锚点与空草稿。
	top1Before, _ := ttB.Find("子一首行")
	top2Before, _ := ttB.Find("子二首行")
	ttB.Wheel(ui.Point{X: 200, Y: 140}, 0, 180, true, 0)
	ttB.Frame()
	top1Scrolled, _ := ttB.Find("子一首行")
	top2After1, _ := ttB.Find("子二首行")
	if top1Scrolled.Y >= top1Before.Y {
		t.Fatalf("顶层标签一滚轮下滑应改变滚动位置，before=%v after=%v", top1Before, top1Scrolled)
	}
	if top2After1.Y != top2Before.Y {
		t.Fatalf("滚动顶层标签一不得影响顶层标签二锚点，before=%v after=%v", top2Before, top2After1)
	}

	if err := ttB.Click("输入子一草稿"); err != nil {
		t.Fatalf("聚焦标签一输入框失败: %v", err)
	}
	ttB.Type("草稿属于顶层标签一")
	ttB.Frame()
	if got := readDraft(ttB, "输入子一草稿"); got != "草稿属于顶层标签一" {
		t.Fatalf("标签一草稿未生效，got=%q", got)
	}
	if got := readDraft(ttB, "输入子二草稿"); got != "" {
		t.Fatalf("顶层标签二不应串用标签一草稿，got=%q", got)
	}

	if err := ttB.Click("输入子二草稿"); err != nil {
		t.Fatalf("聚焦标签二输入框失败: %v", err)
	}
	ttB.Type("草稿属于顶层标签二")
	ttB.Frame()
	if got := readDraft(ttB, "输入子二草稿"); got != "草稿属于顶层标签二" {
		t.Fatalf("标签二草稿未生效，got=%q", got)
	}
	if got := readDraft(ttB, "输入子一草稿"); got != "草稿属于顶层标签一" {
		t.Fatalf("输入标签二草稿不得覆盖标签一草稿，got=%q", got)
	}

	// 同面板内切换子会话再切回 child-1：原草稿与滚动锚点均完整恢复。
	h1.emit(topicChildSessionUpdated, map[string]any{
		"surfaceId": "ext:plume.side-chat:side-chat:1",
		"childSession": pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-2",
			SessionID:       "child-1b",
			Placeholder:     "输入子一草稿",
			ActivityLog:     longLog1,
			Tabs: []pluginapi.ChildSessionTabItem{
				{ID: "keep-1", SessionID: "child-1"},
				{ID: "keep-1b", SessionID: "child-1b"},
			},
		},
	})
	ttB.Frame()
	if got := readDraft(ttB, "输入子一草稿"); got != "" {
		t.Fatalf("切换到新子会话 child-1b 时草稿应独立为空，got=%q", got)
	}
	h1.emit(topicChildSessionUpdated, map[string]any{
		"surfaceId": "ext:plume.side-chat:side-chat:1",
		"childSession": pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-1",
			SessionID:       "child-1",
			Placeholder:     "输入子一草稿",
			ActivityLog:     longLog1,
			Tabs: []pluginapi.ChildSessionTabItem{
				{ID: "keep-1", SessionID: "child-1"},
				{ID: "keep-1b", SessionID: "child-1b"},
			},
		},
	})
	ttB.Frame()
	if got := readDraft(ttB, "输入子一草稿"); got != "草稿属于顶层标签一" {
		t.Fatalf("切回 child-1 后草稿丢失，got=%q", got)
	}
	top1Restored, _ := ttB.Find("子一首行")
	if top1Restored.Y != top1Scrolled.Y {
		t.Fatalf("切回 child-1 后滚动锚点丢失，wantY=%v gotY=%v", top1Scrolled.Y, top1Restored.Y)
	}
	assertCleanReactive(t, ttB)
}
