package composer

import (
	"context"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type stubQueuePlugin struct {
	clicks []string
}

func (p *stubQueuePlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-queue",
		Version:        "0.1.0",
		Category:       stateplugins.CategoryWorkspace,
		DefaultEnabled: true,
		CanDisable:     true,
	}
}

func (p *stubQueuePlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubQueuePlugin) Deactivate(context.Context) error        { return nil }

func (p *stubQueuePlugin) QueueActions(req stateplugins.QueueActionReq, _ locales.Messages) []stateplugins.QueueActionItem {
	return []stateplugins.QueueActionItem{
		{
			Key:   "side-" + req.ItemID,
			Label: "转到侧边聊",
			OnClick: func() {
				p.clicks = append(p.clicks, req.ItemID)
			},
		},
	}
}

func TestComposerBusyPlaceholderAndBlankDraftProjectIsolation(t *testing.T) {
	a := &state.App{
		Prefs: state.Preferences{SelectedProjectID: "proj-a"},
		Views: map[string]*state.SessionView{
			"s1": {Id: "s1", Cancel: func() {}},
		},
		CurrentID: "s1",
	}
	a.SaveSessionDraft("", state.SessionDraft{Text: "A 草稿"})
	a.SelectDraftProject("proj-b")
	other := a.DraftTarget("")
	a.SaveDraft(other, state.SessionDraft{Text: "B 草稿"})
	a.SelectDraftProject("proj-a")
	v := newView(a, nil)
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		v.buildComposerFor(false, cp)
	}, 900, 320)
	tt.Frame()
	assertCleanReactive(t, tt)
	if got := composerPlaceholderFor(locales.In(""), true, cp); got != "Enter 插话，⌘/Ctrl+Enter 排队，Esc 停止" {
		t.Fatalf("忙碌占位文案未更新为插话/排队提示，got=%q", got)
	}

	// 空白页清空草稿仅清理当前项目，不影响其他项目草稿。
	cp.SessionID = ""
	a.CommitActiveSession("")
	a.Composer.Input = "A 草稿"
	v.clearComposerTextOnly(func(s string) { a.Composer.Input = s })
	if a.SavedSessionDraft("").HasContent() || a.SavedDraftCount() != 1 {
		t.Fatalf("当前项目空白页草稿应被清理")
	}
	if got := a.SavedDraft(other).Text; got != "B 草稿" {
		t.Fatalf("其他项目空白页草稿被误清空：got=%q", got)
	}
}

func TestQueueStripCollapsesEditAndPluginActionsIntoMoreMenu(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Views: map[string]*state.SessionView{
			"s1": {
				Id: "s1",
				Queue: []session.QueueItem{
					{ID: "q1", Text: "稍后处理"},
				},
			},
		},
	}
	v := newView(a, nil)
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"
	pc := v.composerBinding(cp)

	// 无插件动作时直接展示编辑按钮，不显示「更多操作」。
	tNoPlug := ui.NewTester(func() {
		theme.With(p, func() {
			v.buildQueueStripFor(a.Views["s1"], pc)
		})
	}, 800, 240)
	tNoPlug.Frame()
	if tNoPlug.HasText("更多操作") {
		t.Fatalf("无插件动作时不应渲染「更多操作」菜单，画面=%q", tNoPlug.Texts())
	}
	if !tNoPlug.HasText(locales.In("").ChatEditMessageLabel()) {
		t.Fatalf("无插件动作时应直接显示编辑按钮，画面=%q", tNoPlug.Texts())
	}
	assertCleanReactive(t, tNoPlug)

	// 注册插件动作后，编辑与插件动作收敛进「更多操作」弹层。
	reg := stateplugins.NewRegistry()
	plug := &stubQueuePlugin{}
	if err := reg.Register(plug); err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	a.RT = &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}}
	edited := false
	v.host.EditQueueItem = func(_ *state.SessionView, id string) {
		if id == "q1" {
			edited = true
		}
	}

	tPlug := ui.NewTester(func() {
		theme.With(p, func() {
			v.buildQueueStripFor(a.Views["s1"], pc)
		})
	}, 800, 280)
	tPlug.Frame()
	if !tPlug.HasText("更多操作") {
		t.Fatalf("存在插件动作时应显示「更多操作」入口，画面=%q", tPlug.Texts())
	}
	if tPlug.HasText("转到侧边聊") {
		t.Fatalf("插件动作未收拢进菜单前不应平铺，画面=%q", tPlug.Texts())
	}
	if err := tPlug.Click("更多操作"); err != nil {
		t.Fatalf("点击「更多操作」失败: %v", err)
	}
	tPlug.Frame()
	if !tPlug.HasText("转到侧边聊") || !tPlug.HasText(locales.In("").ChatEditMessageLabel()) {
		t.Fatalf("展开「更多操作」菜单后应同时包含编辑与插件动作，画面=%q", tPlug.Texts())
	}
	if err := tPlug.Click("转到侧边聊"); err != nil {
		t.Fatalf("点击插件动作失败: %v", err)
	}
	if len(plug.clicks) != 1 || plug.clicks[0] != "q1" {
		t.Fatalf("插件回调未触发：got=%v", plug.clicks)
	}
	// 再打开点编辑
	if err := tPlug.Click("更多操作"); err != nil {
		t.Fatalf("再次点击「更多操作」失败: %v", err)
	}
	tPlug.Frame()
	if err := tPlug.Click(locales.In("").ChatEditMessageLabel()); err != nil {
		t.Fatalf("点击编辑菜单项失败: %v", err)
	}
	if !edited {
		t.Fatalf("点击菜单内编辑后应触发 EditQueueItem")
	}
	assertCleanReactive(t, tPlug)
}

func TestComposerHistoryRestoresTextAndAttachments(t *testing.T) {
	a := &state.App{CurrentID: "s1"}
	a.Composer.InitDefaults()
	sv := &state.SessionView{
		Id: "s1",
		Messages: []*state.ChatMessage{
			{
				Id:   1,
				Mine: true,
				Text: "第一条带附件",
				FileRefs: []llm.FileAttachment{
					{Name: "doc.pdf", Path: "/tmp/doc.pdf"},
				},
			},
			{
				Id:   2,
				Mine: true,
				Text: "第二条带图片",
				Images: []llm.Content{
					{Type: "image", MediaType: "image/png", Data: "iVBORw0KGgo="},
				},
			},
		},
	}
	a.Views = map[string]*state.SessionView{"s1": sv}
	v := newView(a, nil)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"
	pc := v.composerBinding(cp)

	// 第一次按 ↑：恢复第二条（含图片附件）
	if !v.handleComposerHistoryKeyFor(pc, sv, ui.KeyUp, 0) {
		t.Fatalf("空框按 ↑ 应消费事件")
	}
	if pc.draft.Input != "第二条带图片" || len(pc.draft.Attachments) != 1 || pc.draft.Attachments[0].MediaType != "image/png" {
		t.Fatalf("第一次 ↑ 恢复异常：input=%q atts=%+v", pc.draft.Input, pc.draft.Attachments)
	}
	if pc.draft.Attachments[0].Id == "" {
		t.Fatalf("恢复的附件应分配非空 Id")
	}

	// 继续按 ↑（此时已有恢复附件，仍应允许继续向前翻）：恢复第一条（含文件附件）
	if !v.handleComposerHistoryKeyFor(pc, sv, ui.KeyUp, 0) {
		t.Fatalf("历史浏览态继续按 ↑ 应消费事件")
	}
	if pc.draft.Input != "第一条带附件" || len(pc.draft.Attachments) != 1 || pc.draft.Attachments[0].Name != "doc.pdf" {
		t.Fatalf("第二次 ↑ 恢复异常：input=%q atts=%+v", pc.draft.Input, pc.draft.Attachments)
	}

	// 按 Esc 退回空草稿并清空恢复的附件
	if !v.handleComposerHistoryKeyFor(pc, sv, ui.KeyEscape, 0) {
		t.Fatalf("历史浏览态按 Esc 应消费事件")
	}
	if pc.draft.Input != "" || len(pc.draft.Attachments) != 0 {
		t.Fatalf("按 Esc 应恢复空草稿并清空附件：input=%q atts=%+v", pc.draft.Input, pc.draft.Attachments)
	}
}

func TestAutocompleteAtCompactAndSubsessionFiltering(t *testing.T) {
	a := &state.App{
		Sessions: []session.Summary{
			{ID: "main-1"},
			{ID: "side-1", ParentSessionID: "main-1", Owner: "plume.side-chat"},
			{ID: "sub-1", ParentSessionID: "main-1", Owner: "plume.subagents"},
		},
	}
	v := newView(a, nil)
	m := locales.In("")
	now := time.Now()

	// 1. 主会话 @ 补全包含 @compact
	mainCP := pane.NewChatPane("primary", pane.ModeFull)
	mainCP.SessionID = "main-1"
	atItems := v.buildAutocompleteItemsFor(v.composerBinding(mainCP), m, state.ComposerTrigger{Kind: state.TriggerAt, Query: "comp"}, now)
	foundCompact := false
	for _, it := range atItems {
		if it.Insert == "@compact" {
			foundCompact = true
			break
		}
	}
	if !foundCompact {
		t.Fatalf("@ 补全应包含 @compact，got=%+v", atItems)
	}

	// 2. 侧边聊天保留 / 与 $，但屏蔽 /clear、/btw、/plan
	sideCP := pane.NewChatPane("side", pane.ModeChild)
	sideCP.SessionID = "side-1"
	sideSlash := v.buildAutocompleteItemsFor(v.composerBinding(sideCP), m, state.ComposerTrigger{Kind: state.TriggerSlash, Query: ""}, now)
	if len(sideSlash) == 0 {
		t.Fatalf("侧边聊天应保留非屏蔽的 / 命令")
	}
	for _, it := range sideSlash {
		ins := strings.ToLower(strings.TrimSpace(it.Insert))
		if ins == "/clear" || ins == "/btw" || ins == "/plan" {
			t.Fatalf("侧边聊天应屏蔽 %q，got=%+v", ins, sideSlash)
		}
	}

	// 3. 子 Agent 等非侧边聊天子会话禁止 / 与 $，仅保留 @
	subCP := pane.NewChatPane("sub", pane.ModeChild)
	subCP.SessionID = "sub-1"
	if got := v.buildAutocompleteItemsFor(v.composerBinding(subCP), m, state.ComposerTrigger{Kind: state.TriggerSlash, Query: ""}, now); len(got) != 0 {
		t.Fatalf("非侧边聊天子会话不应弹出 / 补全，got=%+v", got)
	}
	if got := v.buildAutocompleteItemsFor(v.composerBinding(subCP), m, state.ComposerTrigger{Kind: state.TriggerDollar, Query: ""}, now); len(got) != 0 {
		t.Fatalf("非侧边聊天子会话不应弹出 $ 补全，got=%+v", got)
	}
	subAt := v.buildAutocompleteItemsFor(v.composerBinding(subCP), m, state.ComposerTrigger{Kind: state.TriggerAt, Query: "comp"}, now)
	if len(subAt) == 0 || subAt[0].Insert != "@compact" {
		t.Fatalf("非侧边聊天子会话应保留 @ 补全（含 @compact），got=%+v", subAt)
	}
}

func TestComposerFitSettleAccountsForExternalLeftW(t *testing.T) {
	base := ComposerFitMetrics{
		InnerW:              420,
		PermFullW:           96,
		PermIconW:           ComposerBarButtonSize,
		HasMeter:            true,
		HasModel:            true,
		ModelNameW:          120,
		ModelChromeW:        ComposerModelChromeWidth,
		ModelCompactChromeW: ComposerModelCompactChromeWidth,
		ThinkingW:           84,
		ThinkingIconW:       ComposerBarButtonSize,
	}
	withoutExt := ComposerFitSettle(base)
	withExt := base
	withExt.ExternalLeftW = 90
	gotWithExt := ComposerFitSettle(withExt)
	if gotWithExt <= withoutExt {
		t.Fatalf("expected ExternalLeftW to trigger tighter composer fit level: without=%d with=%d", withoutExt, gotWithExt)
	}
}

func TestChildSteerModeComposerGuardsAndForcesSteer(t *testing.T) {
	var sentDeliver commands.Delivery
	var sentLater bool
	var sentCount int

	a := &state.App{
		Models: []state.ComposerModel{{Id: "m1", Name: "TestModel"}},
		Views: map[string]*state.SessionView{
			"child-1": {Id: "child-1"},
		},
	}
	v := newView(a, &Host{
		TurnQueueHost: TurnQueueHost{
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, _ string, _ []state.PendingAttachment, _ []state.DraftQuote, deliver commands.Delivery, later bool) {
				sentCount++
				sentDeliver = deliver
				sentLater = later
			},
		},
	})
	cp := pane.NewChatPane("sub-1", pane.ModeChild)
	cp.SessionID = "child-1"
	cp.Child.SteerMode = true
	cp.Child.ComposerDisabled = true
	cp.Composer.Input = "改一下方向"
	pc := v.composerBinding(cp)

	// 1. ComposerDisabled=true 时必须阻断提交。
	v.submitComposerForPane(pc, a.Views["child-1"], false)
	if sentCount != 0 {
		t.Fatalf("disabled child composer must not send, got %d", sentCount)
	}

	// 2. SteerMode 但目标子会话未运行（Cancel==nil）时绝不起新轮次。
	cp.Child.ComposerDisabled = false
	v.submitComposerForPane(pc, a.Views["child-1"], false)
	if sentCount != 0 {
		t.Fatalf("SteerMode with idle child session must not send, got %d", sentCount)
	}

	// 3. 运行中且用户按 ⌘+Enter（later=true）时，SteerMode 仍强制走 DeliverySteer 且 later=false。
	a.Views["child-1"].Cancel = func() {}
	v.submitComposerForPane(pc, a.Views["child-1"], true)
	if sentCount != 1 || sentDeliver != commands.DeliverySteer || sentLater {
		t.Fatalf("SteerMode must force DeliverySteer with later=false, got count=%d deliver=%q later=%v", sentCount, sentDeliver, sentLater)
	}
}

func TestComposerZeroRebuildAndFocusAcrossToolbarAndQueueMutations(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Prefs:     state.DefaultPreferences(),
		Models: []state.ComposerModel{
			{Id: "m1", Name: "Model One", SupportsThinking: true},
			{Id: "m2", Name: "Model Two", SupportsThinking: true},
		},
		Views: map[string]*state.SessionView{
			"s1": {Id: "s1", Cancel: func() {}},
		},
	}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	v := newView(a, nil)

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		v.buildComposerFor(false, cp)
	}, 920, 360)
	tt.Frame()

	inRect, ok := tt.Find("消息")
	if !ok {
		t.Fatalf("未找到输入框，texts=%q", tt.Texts())
	}
	tt.ClickAt(inRect.Center())
	tt.Type("持续输入中")
	tt.Frame()

	initialHandle := a.Composer.InputHandle
	if !initialHandle.Valid() {
		t.Fatalf("期望输入框句柄已绑定且有效")
	}
	if !initialHandle.Focused() {
		t.Fatalf("点击输入后输入框应保持聚焦")
	}

	// 变更模型列表、排队条、引用芯片与附件，验证 richinput 零重建、零失焦。
	a.Models = append(a.Models, state.ComposerModel{Id: "m3", Name: "Model Three", SupportsThinking: true})
	a.Views["s1"].Queue = []session.QueueItem{
		{ID: "q1", Text: "排队第一条"},
		{ID: "q2", Text: "排队第二条"},
	}
	a.Composer.Quotes = []state.DraftQuote{{Id: "qt1", Text: "引用片段", PendingInsert: true}}
	a.Composer.Attachments = []state.PendingAttachment{{Id: "att1", Name: "spec.md", SourcePath: "/tmp/spec.md", Kind: "file"}}
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainSettings)
	tt.Frame()
	tt.Frame()

	if a.Composer.InputHandle != initialHandle || !initialHandle.Valid() {
		t.Fatalf("变更工具栏/队列/引用/附件时 richinput 不应重建")
	}
	if !initialHandle.Focused() {
		t.Fatalf("变更工具栏/队列/引用/附件后输入框不应失焦")
	}
	if !strings.Contains(a.Composer.Input, "持续输入中") {
		t.Fatalf("已有输入文本不应丢失：got=%q", a.Composer.Input)
	}
	assertCleanReactive(t, tt)
}

func TestQueueStripPointerDragSortAndZeroPxClickCleanup(t *testing.T) {
	sv := &state.SessionView{
		Id: "s1",
		Queue: []session.QueueItem{
			{ID: "q1", Text: "第一条排队消息"},
			{ID: "q2", Text: "第二条排队消息"},
		},
	}
	a := &state.App{
		CurrentID: "s1",
		Views:     map[string]*state.SessionView{"s1": sv},
	}
	var movedID string
	var movedDelta int
	v := newView(a, &Host{
		TurnQueueHost: TurnQueueHost{
			MoveQueueItem: func(_ *state.SessionView, id string, delta int) {
				movedID, movedDelta = id, delta
			},
		},
	})
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"
	pc := v.composerBinding(cp)
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			v.buildQueueStripFor(sv, pc)
		})
	}, 760, 220)
	tt.Frame()

	r1, ok1 := tt.Find("第一条排队消息")
	r2, ok2 := tt.Find("第二条排队消息")
	if !ok1 || !ok2 {
		t.Fatalf("未找到排队条项：ok1=%v ok2=%v texts=%q", ok1, ok2, tt.Texts())
	}

	// 1. 0px 原地单击必须干净清态，不触发排序。
	tt.ClickAt(r1.Center())
	if sv.QueueDragID != "" || sv.QueueDragging || movedID != "" {
		t.Fatalf("0px 单击后应彻底清态且不排序：dragID=%q dragging=%v moved=%q", sv.QueueDragID, sv.QueueDragging, movedID)
	}

	// 2. 从第一行拖到第二行释放：触发 MoveQueueItem("q1", +1) 并清态。
	tt.Drag(r1.Center(), r2.Center())
	if movedID != "q1" || movedDelta != 1 {
		t.Fatalf("拖拽第一条到第二条应触发 MoveQueueItem(q1, +1)，got id=%q delta=%d", movedID, movedDelta)
	}
	if sv.QueueDragID != "" || sv.QueueDragging {
		t.Fatalf("拖拽释放后应彻底清态：dragID=%q dragging=%v", sv.QueueDragID, sv.QueueDragging)
	}
	assertCleanReactive(t, tt)
}

func TestUI08DisabledChildComposerHidesContextRingAndRendersMutedModelBadge(t *testing.T) {
	makeTester := func(disabled bool) (*pane.ChatPane, *ui.Tester) {
		a := &state.App{
			CurrentID: "child-done",
			Prefs:     state.DefaultPreferences(),
			Models:    []state.ComposerModel{{Id: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Provider: "Google", ContextTokens: 1000000}},
			Views: map[string]*state.SessionView{
				"child-done": {
					Id: "child-done",
					Messages: []*state.ChatMessage{
						{Id: 1, Mine: true, Done: true, Text: "请帮我分析这份超长业务报告并整理全部关键数据指标"},
						{Id: 2, Mine: false, Done: true, ModelID: "gemini-2.5-pro", Usage: &llm.Usage{Input: 45000, Output: 3200, Total: 48200}, Text: "已完成分析，核心指标汇总如下。"},
					},
				},
			},
		}
		cp := pane.NewChatPane("sub-done", pane.ModeChild)
		cp.SessionID = "child-done"
		cp.Child.SteerMode = true
		cp.Child.ComposerDisabled = disabled
		cp.Child.ReadOnlyModelBadge = true
		cp.Child.ModelBadgeTip = "子智能体已结束"
		p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
		p.Reduced = true
		v := newView(a, nil)

		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(p))
			ui.Column().Style(s.Width(340), s.Background(p.Shell)).Children(func() {
				v.buildComposerFor(false, cp)
			})
		}, 360, 220)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		tt.Frame()
		return cp, tt
	}

	// 对照：运行中可插话态仍正常渲染上下文进度圈
	activeCP, activeTT := makeTester(false)
	if !activeCP.ContextBtnHandle.Valid() {
		t.Fatalf("对照失败：运行中子 Agent 输入框应渲染上下文进度圈按钮")
	}
	assertCleanReactive(t, activeTT)

	// UI-08：已结束禁用态子 Agent 输入框严禁渲染右下角无意义的上下文进度圈
	cp, tt := makeTester(true)
	if cp.ContextBtnHandle.Valid() {
		t.Fatalf("UI-08 禁用态子 Agent 输入框不应渲染上下文进度圈按钮")
	}
	// 只读模型名仍应清晰呈现（以灰化低饱和形态）
	if !tt.HasText("Gemini 2.5 Pro") {
		t.Fatalf("UI-08 禁用态只读模型徽章应保留模型名，texts=%q", tt.Texts())
	}
	// 验证图标已被单色灰化（模型徽章左侧小图标区域不应出现高饱和亮蓝色像素 B - R > 45）
	if r, ok := tt.Find("Gemini 2.5 Pro"); ok {
		img := tt.Image()
		x0, x1 := max(0, int(r.X)-24), max(0, int(r.X)-2)
		y0, y1 := max(0, int(r.Y)), min(img.Bounds().Dy(), int(r.Y+r.H))
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				rr, gg, bb, aa := img.At(x, y).RGBA()
				if aa > 0x4000 && int(bb>>8)-int(rr>>8) > 45 && int(bb>>8) > 130 && int(gg>>8) < 220 {
					t.Fatalf("UI-08 禁用态模型图标应灰化去饱和，仍在 (%d,%d) 检测到高饱和蓝像素 rgba=(%d,%d,%d,%d)", x, y, rr>>8, gg>>8, bb>>8, aa>>8)
				}
			}
		}
	}
	assertCleanReactive(t, tt)
}

type bilingualQueuePlugin struct {
	stubQueuePlugin
}

func (p *bilingualQueuePlugin) QueueActions(req stateplugins.QueueActionReq, m locales.Messages) []stateplugins.QueueActionItem {
	label := "在侧边聊天中打开"
	if m.ChatEditMessageLabel() == locales.In("en").ChatEditMessageLabel() {
		label = "Open in side chat"
	}
	return []stateplugins.QueueActionItem{{
		Key:   "open-in-side-chat",
		Label: label,
		Icon:  icons.MessagesSquare,
	}}
}

func countQueueMenuInkPixels(img *image.RGBA, bounds ui.Rect, bg s.Color) int {
	x0 := max(img.Bounds().Min.X, int(bounds.X)+34)
	x1 := min(img.Bounds().Max.X, int(bounds.X+bounds.W)-6)
	y0 := max(img.Bounds().Min.Y, int(bounds.Y)+2)
	y1 := min(img.Bounds().Max.Y, int(bounds.Y+bounds.H)-2)
	ink := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			dr := max(int(px.R)-int(bg.R), int(bg.R)-int(px.R))
			dg := max(int(px.G)-int(bg.G), int(bg.G)-int(px.G))
			db := max(int(px.B)-int(bg.B), int(bg.B)-int(px.B))
			if dr+dg+db > 24 {
				ink++
			}
		}
	}
	return ink
}

func TestQueueStripMoreMenuRendersVisibleTitlesAndHotSwitchesLocale(t *testing.T) {
	reg := stateplugins.NewRegistry()
	if err := reg.Register(&bilingualQueuePlugin{}); err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	a := &state.App{
		CurrentID: "s1",
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		Views: map[string]*state.SessionView{
			"s1": {Id: "s1", Queue: []session.QueueItem{{ID: "q1", Text: "待发送任务"}}},
		},
	}
	v := newView(a, nil)
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	p.Reduced = true
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"
	pc := v.composerBinding(cp)

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(120, 20, 20, 20), s.Background(p.Shell)).Children(func() {
			v.buildQueueStripFor(a.Views["s1"], pc)
		})
	}, 760, 320)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if err := tt.Click(locales.In("zh-Hans").ChatEditMessageLabel()); err == nil {
		t.Fatalf("存在插件动作时编辑项应折叠进更多菜单")
	}
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("打开排队消息更多菜单失败: %v", err)
	}
	tt.Frame()
	tt.Frame()

	assertVisibleMenuItems := func(phase string, wantMore string, wantItems []string) {
		t.Helper()
		texts := tt.Texts()
		if slices.Contains(texts, "") {
			t.Fatalf("[%s] 菜单弹层存在空 ui.Text(\"\") 节点，texts=%q", phase, texts)
		}
		if !slices.Contains(texts, wantMore) {
			t.Fatalf("[%s] 更多操作入口文案应为 %q，texts=%q", phase, wantMore, texts)
		}
		img := tt.Image()
		for _, want := range wantItems {
			if !slices.Contains(texts, want) {
				t.Fatalf("[%s] 菜单可见文本树缺少 %q，texts=%q", phase, want, texts)
			}
			info, ok := tt.AccessByRole(ui.RoleMenuItem, want)
			if !ok {
				t.Fatalf("[%s] 未找到菜单项无障碍节点 %q", phase, want)
			}
			if ink := countQueueMenuInkPixels(img, info.Bounds, p.Float); ink < 15 {
				t.Fatalf("[%s] 菜单项 %q 右侧文字区域为空白（ink=%d bounds=%+v）", phase, want, ink, info.Bounds)
			}
		}
	}

	zhEdit := locales.In("zh-Hans").ChatEditMessageLabel()
	enEdit := locales.In("en").ChatEditMessageLabel()
	assertVisibleMenuItems("zh-initial", "更多操作", []string{zhEdit, "在侧边聊天中打开"})

	// 保持菜单打开状态下热切英文，验证菜单项与「更多操作」实时切换且像素可见。
	tt.SetLocale("en")
	tt.Frame()
	tt.Frame()
	if tt.HasText("更多操作") {
		t.Fatalf("切英文后不应残留硬编码中文「更多操作」，texts=%q", tt.Texts())
	}
	assertVisibleMenuItems("en-hot-switch", "More actions", []string{enEdit, "Open in side chat"})

	// 再热切回中文，确认反向同步更新。
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	assertVisibleMenuItems("zh-hot-switch-back", "更多操作", []string{zhEdit, "在侧边聊天中打开"})
	assertCleanReactive(t, tt)
}
