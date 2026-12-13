// chat_pane_wiring_test.go 用 ui.NewTester 无头真渲染验证双分屏窗格隔离、子会话裁剪与内置插件扩展槽接入。
package transcript

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects detected: %v", got)
	}
}

func newWiringTestApp() *state.App {
	a := &state.App{
		Prefs: state.DefaultPreferences(),
		Views: map[string]*state.SessionView{},
		Models: []state.ComposerModel{
			{Id: "claude-sonnet", Name: "Claude Sonnet", ContextTokens: 200000},
		},
	}
	a.Composer.Panes.EnsureInit()
	return a
}

type fakeChatSlotsPlugin struct {
	composerCalls  []stateplugins.ComposerAboveReq
	composerClicks []string
	selCalls       []stateplugins.SelectionActionReq
	selClicks      []string
	queueCalls     []stateplugins.QueueActionReq
	queueClicks    []string
	mentionCalls   []stateplugins.MentionQuery
}

func (f *fakeChatSlotsPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-chat-slots",
		Version:        "0.1.0",
		Category:       stateplugins.CategoryWorkspace,
		DefaultEnabled: true,
		CanDisable:     true,
	}
}

func (f *fakeChatSlotsPlugin) Activate(stateplugins.HostContext) error { return nil }
func (f *fakeChatSlotsPlugin) Deactivate(context.Context) error        { return nil }

func (f *fakeChatSlotsPlugin) BuildComposerAbove(_ locales.Messages, req stateplugins.ComposerAboveReq) {
	f.composerCalls = append(f.composerCalls, req)
	label := "插件条-" + req.PaneID + "-" + req.SessionID
	ui.ButtonBase().Key("plug-above-"+req.PaneID).Style(
		s.Height(24), s.Padding(0, 8), s.Radius(theme.Peek().RSM), s.Background(theme.Peek().Card),
	).Label(label).OnClick(func() {
		f.composerClicks = append(f.composerClicks, req.PaneID+":"+req.SessionID)
	}).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
	})
}

func (f *fakeChatSlotsPlugin) SelectionActions(req stateplugins.SelectionActionReq, _ locales.Messages) []stateplugins.SelectionActionItem {
	f.selCalls = append(f.selCalls, req)
	return []stateplugins.SelectionActionItem{{
		Key:   "side-ask",
		Label: "侧边追问-" + req.PaneID,
		Icon:  icons.MessageSquare,
		OnClick: func() {
			f.selClicks = append(f.selClicks, req.PaneID+":"+req.SessionID+":"+req.SelectedText)
		},
	}}
}

func (f *fakeChatSlotsPlugin) QueueActions(req stateplugins.QueueActionReq, _ locales.Messages) []stateplugins.QueueActionItem {
	f.queueCalls = append(f.queueCalls, req)
	return []stateplugins.QueueActionItem{{
		Key:   "fork-side",
		Label: "侧边打开-" + req.PaneID,
		OnClick: func() {
			f.queueClicks = append(f.queueClicks, req.PaneID+":"+req.SessionID+":"+req.ItemID)
		},
	}}
}

func (f *fakeChatSlotsPlugin) MentionItems(req stateplugins.MentionQuery, _ locales.Messages) []stateplugins.MentionItem {
	f.mentionCalls = append(f.mentionCalls, req)
	return []stateplugins.MentionItem{{
		ID:         "agent-reviewer",
		InsertText: "@reviewer",
		Title:      "reviewer",
		Subtitle:   "代码评审专家",
		Category:   "agent",
		Priority:   -10,
	}}
}

// TestDualPaneSameFrameIsolationAndShortcutGating 验证同帧渲染两个独立 ChatPane 无 Key 冲突、审批隔离、快捷键门控与 Markdown 零污染。
func TestDualPaneSameFrameIsolationAndShortcutGating(t *testing.T) {
	a := newWiringTestApp()
	a.Sessions = []session.Summary{
		{ID: "sess-left", Title: "左侧会话", CWD: "/tmp/proj-left"},
		{ID: "sess-right", Title: "右侧会话", CWD: "/tmp/proj-right"},
	}
	a.Views["sess-left"] = &state.SessionView{
		Id: "sess-left",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "左屏用户提问", Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "左屏助手回复", Done: true},
		},
	}
	a.Views["sess-right"] = &state.SessionView{
		Id: "sess-right",
		Messages: []*state.ChatMessage{
			{Id: 11, Seq: 0, Mine: true, Text: "右屏用户提问", Done: true},
			{Id: 12, Seq: 1, Mine: false, Text: "右屏助手回复", Done: true},
		},
	}

	left := pane.NewChatPane("left", pane.ModeFull)
	left.SessionID = "sess-left"
	left.StageW = 680
	right := pane.NewChatPane("right", pane.ModeFull)
	right.SessionID = "sess-right"
	right.StageW = 680
	a.Composer.Panes.Primary = left
	a.Composer.Panes.Secondary = right
	a.Composer.Panes.ActiveID = left.ID
	a.CurrentID = "sess-left"

	leftAskCh := make(chan workflow.HumanResponse, 1)
	rightAskCh := make(chan workflow.HumanResponse, 1)
	var resolved []string
	host := &Host{
		Composer: &composer.Host{
			Tools: &chattools.Host{
				ResolveAskUser: func(id string, reply statewf.AskUserReply) {
					resolved = append(resolved, id+":"+fmt.Sprint(reply.Answer))
					for i, ap := range a.AgentRuntime.Approvals {
						if ap.Req.ID == id {
							a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals[:i], a.AgentRuntime.Approvals[i+1:]...)
							break
						}
					}
				},
			},
		},
	}
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Kind:        statewf.RequestKindQuestion,
			Req:         agent.ApprovalRequest{ID: "ask-left", SessionID: "sess-left", Title: "左屏确认方案", ToolName: "ask_user"},
			HumanRespCh: leftAskCh,
			AskPayload: &statewf.AskUserPayload{
				Question:      "左屏选哪项？",
				SelectionMode: "single",
				Options:       []statewf.AskUserOption{{Label: "左方案A"}, {Label: "左方案B"}},
			},
			ExpiresAt: time.Now().Add(10 * time.Minute),
		},
		{
			Kind:        statewf.RequestKindQuestion,
			Req:         agent.ApprovalRequest{ID: "ask-right", SessionID: "sess-right", Title: "右屏确认方案", ToolName: "ask_user"},
			HumanRespCh: rightAskCh,
			AskPayload: &statewf.AskUserPayload{
				Question:      "右屏选哪项？",
				SelectionMode: "single",
				Options:       []statewf.AskUserOption{{Label: "右方案A"}, {Label: "右方案B"}},
			},
			ExpiresAt: time.Now().Add(10 * time.Minute),
		},
	}

	p := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildChatPaneFor(a, host, left)
			BuildChatPaneFor(a, host, right)
		})
	}, 1400, 820)
	tester.Frame()
	tester.Frame()

	for _, want := range []string{"左屏用户提问", "左屏助手回复", "右屏用户提问", "右屏助手回复", "左屏选哪项？", "右屏选哪项？"} {
		if !tester.HasText(want) {
			t.Fatalf("双分屏同帧应渲染 %q，实际画面=%q", want, tester.Texts())
		}
	}
	// 两屏都在屏上可见，任何一屏都不应误报「其他会话有待审批」。
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "其他会话") || strings.Contains(txt, "other session") {
			t.Fatalf("双屏均可见时不应渲染跨会话审批横幅，实际文本=%q", txt)
		}
	}
	if left.PaneRect.W <= 0 || right.PaneRect.W <= 0 || right.PaneRect.X <= left.PaneRect.X {
		t.Fatalf("双屏应记录各自非重叠的 PaneRect，left=%+v right=%+v", left.PaneRect, right.PaneRect)
	}
	if left.ScopedKey("chat-pane") == right.ScopedKey("chat-pane") {
		t.Fatalf("左右窗格 ScopedKey 不得冲突")
	}
	// Markdown 渲染不得原地覆写全局 a.Md / a.BubbleMD / a.ThinkingMD。
	if a.Composer.Md.Theme != nil || a.Composer.BubbleMD.Theme != nil || a.Composer.ThinkingMD.Theme != nil {
		t.Fatalf("双屏渲染不应写入全局 a.Md/a.BubbleMD/a.ThinkingMD")
	}
	if left.Composer.Md.ResolveScope == nil || right.Composer.Md.ResolveScope == nil ||
		!strings.Contains(left.Composer.Md.ResolveScope(), "/tmp/proj-left") || !strings.Contains(right.Composer.Md.ResolveScope(), "/tmp/proj-right") {
		t.Fatalf("左右窗格 Markdown 槽位应绑定各自 CWD")
	}

	// 激活左屏时按数字键 1 再按 Enter：只允许消费 ask-left，绝不串台吞掉 ask-right。
	tester.Key(0, ui.Key1)
	tester.Key(0, ui.KeyEnter)
	if len(resolved) != 1 || resolved[0] != "ask-left:左方案A" {
		t.Fatalf("激活左屏按 1+Enter 应仅提交 ask-left，got=%v", resolved)
	}
	// 切换激活到右屏后再按 1+Enter：此时消费 ask-right。
	a.Composer.Panes.SetActive(right.ID)
	a.Signals.Notify(kit.DomainOverlays, kit.DomainLayout)
	tester.Frame()
	tester.Key(0, ui.Key1)
	tester.Key(0, ui.KeyEnter)
	if len(resolved) != 2 || resolved[1] != "ask-right:右方案A" {
		t.Fatalf("激活右屏按 1+Enter 应提交 ask-right，got=%v", resolved)
	}
	assertCleanReactive(t, tester)
}

// TestChildPaneModeStripsChromeAndMargins 验证 ModeChild 跳过欢迎大卡、工作区条与 Plan 按钮，
// 同时对齐旧版 Electron ChildConversation：保留问题导航、消息流遵循 ChatColumnInsets/MaxWidth，输入框走 16px 左右 / 19px 底距且铺满宽屏。
func TestChildPaneModeStripsChromeAndMargins(t *testing.T) {
	a := newWiringTestApp()
	workspaceBarCalls := 0
	childHost := &Host{
		Composer: &composer.Host{
			BuildComposerWorkspaceBar: func() {
				workspaceBarCalls++
			},
		},
	}
	a.Sessions = []session.Summary{{ID: "sess-child", Title: "子会话", CWD: "/tmp/proj-child"}}
	child := pane.NewChatPane("side-child", pane.ModeChild)
	child.SessionID = "sess-child"
	child.StageW = 1280

	p := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	// 1. 空会话态：不渲染欢迎大卡片，且不调用工作区条。
	a.Views["sess-child"] = &state.SessionView{Id: "sess-child"}
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		BuildChatPaneFor(a, childHost, child)
	}, 1280, 760)
	tester.Frame()
	if workspaceBarCalls != 0 {
		t.Fatalf("ModeChild 不应渲染工作区项目条，calls=%d", workspaceBarCalls)
	}
	if tester.HasText("计划") {
		t.Fatalf("ModeChild 不应显示 Plan 按钮，画面=%q", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleGroup, locales.In("").ChatQuestionNavLabel()); ok {
		t.Fatalf("空子会话不应出现 QuestionNav")
	}

	// 2. 多轮对话态：1280px 宽屏下保留 QuestionNav、消息流与输入框统一按 864px 居中（底边距 19px）。
	a.Views["sess-child"].Messages = []*state.ChatMessage{
		{Id: 1, Seq: 0, Mine: true, Text: "第一问", Done: true},
		{Id: 2, Seq: 1, Mine: false, Text: "第一答", Done: true},
		{Id: 3, Seq: 2, Mine: true, Text: "第二问", Done: true},
		{Id: 4, Seq: 3, Mine: false, Text: "第二答", Done: true},
		{Id: 5, Seq: 4, Mine: true, Text: "第三问", Done: true},
		{Id: 6, Seq: 5, Mine: false, Text: "第三答", Done: true},
	}
	a.Signals.Notify(kit.DomainChat)
	tester.Frame()
	tester.Frame()
	composerCardRect := child.Composer.ComposerHandle.Bounds()

	if workspaceBarCalls != 0 {
		t.Fatalf("ModeChild 对话态同样不应调用工作区条，calls=%d", workspaceBarCalls)
	}
	navInfo, ok := tester.AccessByRole(ui.RoleGroup, locales.In("").ChatQuestionNavLabel())
	if !ok {
		t.Fatalf("ModeChild >=2 提问时应对齐 Electron 展示 QuestionNav 左侧导航条")
	}
	if math.Abs(float64(navInfo.Bounds.X-12)) > 1 {
		t.Fatalf("1280px 宽子会话下 QuestionNav 应距左 12px，实际 X=%.1f", navInfo.Bounds.X)
	}
	// 消息流应按 ContentMaxWidth 居中（1280 宽下起于 (1280-ContentMaxWidth)/2）。
	replyRect, ok := tester.Find("第三答")
	if !ok {
		t.Fatalf("未找到子会话回复文本，画面=%q", tester.Texts())
	}
	wantCenteredX := (float32(1280) - kit.ContentMaxWidth) / 2
	if replyRect.X < wantCenteredX-10 || replyRect.X > wantCenteredX+12 {
		t.Fatalf("1280px 宽子会话消息流应按 ContentMaxWidth(%.0f) 居中于 X≈%.1f，实际回复 X=%.1f", kit.ContentMaxWidth, wantCenteredX, replyRect.X)
	}
	// 1280px 宽屏展开态下输入框同样按 ContentMaxWidth 居中，底边距 19px 与主对话齐平。
	if math.Abs(float64(composerCardRect.W-kit.ContentMaxWidth)) > 1 {
		t.Fatalf("1280px 宽子会话输入框应按 ChatMaxWidth(%.0f) 收束居中，实际 rect=%+v", kit.ContentMaxWidth, composerCardRect)
	}
	if math.Abs(float64(composerCardRect.X-wantCenteredX)) > 1 {
		t.Fatalf("1280px 宽子会话输入框应水平居中于 X=%.1f，实际 rect=%+v", wantCenteredX, composerCardRect)
	}
	if math.Abs(float64(760-(composerCardRect.Y+composerCardRect.H)-19)) > 1 {
		t.Fatalf("ModeChild 输入框底边距应为 19px（与主对话底边齐平），实际 rect=%+v", composerCardRect)
	}
	assertCleanReactive(t, tester)
}

// TestChildPaneElectronMarginsNarrowAndWide 验证侧边聊天等 ModeChild 窗格在窄面板（<520px）与中宽面板（>=520px）下的消息流和输入框边距均对齐 Electron。
func TestChildPaneElectronMarginsNarrowAndWide(t *testing.T) {
	cases := []struct {
		name           string
		width          float32
		height         float32
		wantReplyLeft  float32
		wantBubbleEdge float32 // 面板右边线到用户气泡右沿的间距
		wantNavLeft    float32
	}{
		{
			name:           "narrow-420",
			width:          420,
			height:         640,
			wantReplyLeft:  28,
			wantBubbleEdge: 28,
			wantNavLeft:    0,
		},
		{
			name:           "wide-600",
			width:          600,
			height:         640,
			wantReplyLeft:  48,
			wantBubbleEdge: 24,
			wantNavLeft:    12,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newWiringTestApp()
			a.Sessions = []session.Summary{{ID: "sess-side", Title: "侧边聊天", CWD: "/tmp/proj"}}
			a.Views["sess-side"] = &state.SessionView{
				Id: "sess-side",
				Messages: []*state.ChatMessage{
					{Id: 1, Seq: 0, Mine: true, Text: "第一句", Done: true},
					{Id: 2, Seq: 1, Mine: false, Text: "侧边回复第一段", Done: true},
					{Id: 3, Seq: 2, Mine: true, Text: "第二句", Done: true},
					{Id: 4, Seq: 3, Mine: false, Text: "侧边回复第二段", Done: true},
				},
			}
			child := pane.NewChatPane("sidechat-panel-1", pane.ModeChild)
			child.SessionID = "sess-side"
			child.StageW = tc.width
			p := theme.Compute(true, s.RGB(59, 130, 246), 1.0)

			tester := ui.NewTester(func() {
				theme.Bind(ui.NewSignal(p))
				BuildChatPaneFor(a, nil, child)
			}, tc.width, tc.height)
			tester.Frame()
			tester.Frame()
			compRect := child.Composer.ComposerHandle.Bounds()

			replyRect, ok := tester.Find("侧边回复第二段")
			if !ok {
				t.Fatalf("未找到回复文本，画面=%q", tester.Texts())
			}
			if math.Abs(float64(replyRect.X-tc.wantReplyLeft)) > 2 {
				t.Fatalf("消息流左内边距不符：got=%.1f want=%.1f", replyRect.X, tc.wantReplyLeft)
			}
			// 用户气泡文本自带右内边距 14px，右沿距面板右边应近似 wantBubbleEdge + 14。
			userRect, ok := tester.Find("第二句")
			if !ok {
				t.Fatalf("未找到用户气泡文本，画面=%q", tester.Texts())
			}
			bubbleRightInset := tc.width - (userRect.X + userRect.W)
			if bubbleRightInset < tc.wantBubbleEdge+10 || bubbleRightInset > tc.wantBubbleEdge+20 {
				t.Fatalf("用户气泡右留白偏离预期：got=%.1f（期望约 %.1f+气泡内边距14）", bubbleRightInset, tc.wantBubbleEdge)
			}

			navInfo, ok := tester.AccessByRole(ui.RoleGroup, locales.In("").ChatQuestionNavLabel())
			if !ok {
				t.Fatalf("多轮子会话应展示 QuestionNav")
			}
			if math.Abs(float64(navInfo.Bounds.X-tc.wantNavLeft)) > 1 {
				t.Fatalf("QuestionNav 左边距不符：got=%.1f want=%.1f", navInfo.Bounds.X, tc.wantNavLeft)
			}

			if math.Abs(float64(compRect.X-16)) > 1 || math.Abs(float64(tc.width-(compRect.X+compRect.W)-16)) > 1 {
				t.Fatalf("输入框左右外边距应为 16px，实际 rect=%+v", compRect)
			}
			if math.Abs(float64(tc.height-(compRect.Y+compRect.H)-19)) > 1 {
				t.Fatalf("输入框底边距应为 19px，实际 rect=%+v", compRect)
			}
			assertCleanReactive(t, tester)
		})
	}
}

// TestPluginSlotsComposerSelectionQueueAndMention 验证 Plugins==nil 零开销及 ComposerAbove/SelectionActions/QueueActions/MentionItems 扩展槽回调。
func TestPluginSlotsComposerSelectionQueueAndMention(t *testing.T) {
	a := newWiringTestApp()
	a.Sessions = []session.Summary{
		{ID: "sess-a", Title: "会话A", CWD: "/tmp/a"},
		{ID: "sess-b", Title: "会话B", CWD: "/tmp/b"},
	}
	a.Views["sess-a"] = &state.SessionView{
		Id: "sess-a",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "你好", Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "收到，这是一段可供划选的回复。", Done: true},
		},
		Queue: []session.QueueItem{{ID: "q-1", Text: "排队任务A"}},
	}
	a.Views["sess-b"] = &state.SessionView{
		Id: "sess-b",
		Messages: []*state.ChatMessage{
			{Id: 3, Seq: 0, Mine: true, Text: "第二屏你好", Done: true},
			{Id: 4, Seq: 1, Mine: false, Text: "第二屏回复", Done: true},
		},
		Queue: []session.QueueItem{{ID: "q-2", Text: "排队任务B"}},
	}

	left := pane.NewChatPane("left", pane.ModeFull)
	left.SessionID = "sess-a"
	left.StageW = 680
	right := pane.NewChatPane("right", pane.ModeFull)
	right.SessionID = "sess-b"
	right.StageW = 680
	a.Composer.Panes.Primary = left
	a.Composer.Panes.Secondary = right
	a.Composer.Panes.ActiveID = left.ID
	a.CurrentID = "sess-a"

	p := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	// 1. Plugins == nil 时零报错、无插件文案。
	nilTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		BuildChatPaneFor(a, nil, left)
	}, 800, 680)
	nilTester.Frame()
	if nilTester.HasText("插件条-") || nilTester.HasText("侧边打开-") {
		t.Fatalf("Plugins==nil 不应渲染任何插件 UI，画面=%q", nilTester.Texts())
	}
	assertCleanReactive(t, nilTester)

	// 2. 注册插件后，双屏同时渲染 ComposerAbove 与 QueueActions 并各自触发精准回调。
	reg := stateplugins.NewRegistry()
	plug := &fakeChatSlotsPlugin{}
	if err := reg.Register(plug); err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	a.RT = &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}}

	dualTester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildChatPaneFor(a, nil, left)
			BuildChatPaneFor(a, nil, right)
		})
	}, 1400, 820)
	dualTester.Frame()
	dualTester.Frame()

	for _, want := range []string{"插件条-left-sess-a", "插件条-right-sess-b", "更多操作"} {
		if !dualTester.HasText(want) {
			t.Fatalf("双屏插件扩展槽应渲染 %q，画面=%q", want, dualTester.Texts())
		}
	}
	if dualTester.HasText("侧边打开-left") {
		t.Fatalf("存在插件排队动作时应收敛进「更多操作」菜单而非平铺，画面=%q", dualTester.Texts())
	}
	if err := dualTester.Click("插件条-right-sess-b"); err != nil {
		t.Fatalf("点击右屏 ComposerAbove 插件条失败: %v", err)
	}
	if err := dualTester.Click("更多操作"); err != nil {
		t.Fatalf("点击左屏排队行「更多操作」按钮失败: %v", err)
	}
	dualTester.Frame()
	if !dualTester.HasText("侧边打开-left") {
		t.Fatalf("打开「更多操作」菜单后应渲染左屏插件排队动作，画面=%q", dualTester.Texts())
	}
	if err := dualTester.Click("侧边打开-left"); err != nil {
		t.Fatalf("点击左屏 QueueActions 插件菜单项失败: %v", err)
	}
	if len(plug.composerClicks) != 1 || plug.composerClicks[0] != "right:sess-b" {
		t.Fatalf("ComposerAbove 回调应携带右屏身份，got=%v", plug.composerClicks)
	}
	if len(plug.queueClicks) != 1 || plug.queueClicks[0] != "left:sess-a:q-1" {
		t.Fatalf("QueueActions 回调应携带左屏队列项身份，got=%v", plug.queueClicks)
	}
	assertCleanReactive(t, dualTester)

	// 3. 验证 SelectionActions 扩展槽渲染与点击回调。
	sv := a.Views["sess-a"]
	sv.SelQuote.HasAnchor = true
	sv.SelQuote.Dismissed = false
	sv.SelQuote.AnchorLocalX = 120
	sv.SelQuote.AnchorTopDocY = 80
	sv.SelQuote.AnchorSpanH = 24
	left.PaneRect = ui.Rect{X: 0, Y: 0, W: 640, H: 480}
	selTester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().ObserveInput(func(ev ui.InputEvent) {
			ObserveSelectionQuoteRootInput(a, ev)
		})
		host := ui.Box().Key("sel-host").Style(s.Width(s.Fill), s.Height(s.Fill)).Focusable().AutoFocus()
		listRect := ui.Rect{X: 0, Y: 0, W: 640, H: 480}
		ui.Dynamic(func() {
			_ = a.Signals.Watch(kit.DomainOverlays)
			newView(a, nil).buildSelectionQuotePopoverFor(sv, left, host, listRect, ui.Rect{X: 20, Y: 80, W: 300, H: 24}, "划选正文", "assistant", c.Now())
		})
	}, 640, 480)
	selTester.Frame()
	selTester.Frame()
	if !selTester.HasText("侧边追问-left") {
		t.Fatalf("划选浮条应渲染插件扩展按钮，画面=%q", selTester.Texts())
	}
	if err := selTester.Click("侧边追问-left"); err != nil {
		t.Fatalf("点击划选插件按钮失败: %v", err)
	}
	if len(plug.selClicks) != 1 || plug.selClicks[0] != "left:sess-a:划选正文" {
		t.Fatalf("SelectionActions 回调内容不匹配，got=%v", plug.selClicks)
	}
	assertCleanReactive(t, selTester)

	// 4. 验证 MentionItems 扩展槽在 @ 补全列表中的接入。
	items := composer.BuildAutocompleteItems(a, nil, locales.In(""), state.ComposerTrigger{
		Kind:  state.TriggerAt,
		Query: "rev",
	}, time.Now())
	foundMention := false
	for _, it := range items {
		if it.Insert == "@reviewer" && it.Title == "reviewer" {
			foundMention = true
			break
		}
	}
	if !foundMention {
		t.Fatalf("MentionItems 插件候选项未出现在 @ 补全结果中: %+v", items)
	}
}
