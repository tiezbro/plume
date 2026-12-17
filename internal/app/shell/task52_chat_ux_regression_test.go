// task52_chat_ux_regression_test.go 端到端回归验证云舟子任务 #52 的七处对话流与输入框交互细节。
package shell

import (
	"context"
	"encoding/json"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	subagentsdomain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/engines/richinput"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

func TestTask52DraftModelResetsOnClearAndProjectSwitch(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	if len(h.app.Models) < 2 {
		t.Fatalf("测试需要至少 2 个模型，got=%d", len(h.app.Models))
	}
	defaultModelID := h.app.Models[0].Id
	tempModelID := h.app.Models[1].Id
	h.app.Prefs.Model = defaultModelID
	h.app.Projects = []project.Project{
		{ID: "proj-a", Name: "Proj A", Path: t.TempDir()},
		{ID: "proj-b", Name: "Proj B", Path: t.TempDir()},
	}
	h.app.Prefs.SelectedProjectID = "proj-a"
	h.app.SyncSessionModelAndEffortOnSwitch()

	// 1. 空白页临时切换模型与思考档位后，切换项目应重置临时选择。
	h.app.Composer.DraftModelID = tempModelID
	h.app.Composer.DraftThinkingEffort = string(llm.ThinkingHigh)
	h.app.SyncSessionModelAndEffortOnSwitch()
	if h.app.ExplicitSessionModelIDFor("") != tempModelID {
		t.Fatalf("前置应命中临时模型 %q，got=%q", tempModelID, h.app.ExplicitSessionModelIDFor(""))
	}

	h.app.SelectDraftProject("proj-b")
	if h.app.Composer.DraftModelID != "" || h.app.Composer.DraftThinkingEffort != "" {
		t.Fatalf("切换项目后应重置临时模型与思考档位：model=%q effort=%q", h.app.Composer.DraftModelID, h.app.Composer.DraftThinkingEffort)
	}
	if h.app.Models[h.app.ModelIdx].Id != defaultModelID {
		t.Fatalf("重置后空白页应回到默认模型 %q，got=%q", defaultModelID, h.app.Models[h.app.ModelIdx].Id)
	}

	// 2. 空白页临时选模型后执行 /clear 应重置临时选择。
	h.app.Composer.DraftModelID = tempModelID
	h.app.Composer.DraftThinkingEffort = string(llm.ThinkingHigh)
	h.app.turns.SubmitComposer("/clear", false, nil)
	if h.app.Composer.DraftModelID != "" || h.app.Composer.DraftThinkingEffort != "" {
		t.Fatalf("执行 /clear 后应重置临时模型与思考档位：model=%q effort=%q", h.app.Composer.DraftModelID, h.app.Composer.DraftThinkingEffort)
	}

	// 3. OpenLooseNewChat（及原生菜单桥接）进入无项目新对话同样重置临时模型。
	h.app.Composer.DraftModelID = tempModelID
	h.app.Composer.DraftThinkingEffort = string(llm.ThinkingHigh)
	h.app.desktop.bridge.OpenLooseNewChat()
	if h.app.Composer.DraftModelID != "" || h.app.Composer.DraftThinkingEffort != "" {
		t.Fatalf("无项目新对话应重置临时模型与思考档位：model=%q effort=%q", h.app.Composer.DraftModelID, h.app.Composer.DraftThinkingEffort)
	}
}

func TestTask52CompactingSendPreservesDraftAttachmentsAndQuotes(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s := seedTestSession(t, h, "压缩期防丢稿", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: time.Now().UnixMilli() - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool { return h.app.Views[s.ID] != nil && !h.app.Views[s.ID].Loading })
	view := h.app.Views[s.ID]
	view.Compacting = true

	// 1. 主窗同步提交：保留未展开文本、附件与引用签，并提示正在压缩。
	att := state.PendingAttachment{Id: "att-1", Name: "spec.md", SourcePath: "/tmp/spec.md"}
	qt := state.DraftQuote{Id: "q-1", Text: "重要引文", From: "assistant"}
	h.app.Composer.Input = "压缩期草稿正文"
	h.app.Composer.Attachments = []state.PendingAttachment{att}
	h.app.Composer.Quotes = []state.DraftQuote{qt}
	h.app.turns.SubmitComposer(h.app.Composer.Input, false, nil)
	if h.app.Composer.Input != "压缩期草稿正文" || len(h.app.Composer.Attachments) != 1 || len(h.app.Composer.Quotes) != 1 {
		t.Fatalf("压缩期主窗提交不得丢草稿/附件/引文：input=%q atts=%d quotes=%d",
			h.app.Composer.Input, len(h.app.Composer.Attachments), len(h.app.Composer.Quotes))
	}

	// 2. 直接调用 SendMessageToViewWithDelivery 时若草稿已被清空，应自动退回原草稿不丢稿。
	h.app.Composer.Input = ""
	h.app.Composer.Attachments = nil
	h.app.Composer.Quotes = nil
	h.app.turns.SendMessageToViewWithDelivery(view, false, "兜底退稿文本", []state.PendingAttachment{att}, []state.DraftQuote{qt}, commands.DeliveryDefault, false)
	if h.app.Composer.Input != "兜底退稿文本" || len(h.app.Composer.Attachments) != 1 || len(h.app.Composer.Quotes) != 1 {
		t.Fatalf("压缩期直调发送失败应退回完整草稿：input=%q atts=%d quotes=%d",
			h.app.Composer.Input, len(h.app.Composer.Attachments), len(h.app.Composer.Quotes))
	}

	// 3. 独立会话窗提交：压缩期间不得清空输入草稿。
	sw := &state.SessionPopoutWindow{SessionID: s.ID}
	swDraft := sw.EnsurePane().EnsureComposer()
	swDraft.Input = "独立窗压缩期草稿"
	swDraft.Attachments = []state.PendingAttachment{att}
	swDraft.Quotes = []state.DraftQuote{qt}
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	if swDraft.Input != "独立窗压缩期草稿" || len(swDraft.Attachments) != 1 || len(swDraft.Quotes) != 1 {
		t.Fatalf("压缩期独立窗提交不得丢稿：input=%q atts=%d quotes=%d",
			swDraft.Input, len(swDraft.Attachments), len(swDraft.Quotes))
	}
}

func TestTask52ReplyForkButtonAndMultiVersionGuard(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.tester.Resize(1080, 760)
	s := seedTestSession(t, h, "回复分叉与多版本", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "介绍一下 Plume"}}, Timestamp: time.Now().UnixMilli() - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "最新版本回答内容"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	// 最新单版本回复底栏应展示「从这里分叉」按钮（连同用户气泡共 2 处）。
	countFork := func() int {
		n := 0
		for _, acc := range h.tester.AccessAll() {
			if acc.Name == locales.ChatForkHere() {
				n++
			}
		}
		return n
	}
	if got := countFork(); got < 2 {
		t.Fatalf("助手回复底栏应补回分叉入口（用户+助手至少 2 处），实际 %d，texts=%q", got, h.tester.Texts())
	}

	// 构造双版本回复：切回旧版本 1/2 时隐藏助手分叉按钮，切回最新 2/2 恢复。
	view := h.app.Views[s.ID]
	userSeq := view.Messages[0].Seq
	view.SaveTurnVersionBeforeRetry(userSeq)
	// 替换出第 2 版回答。
	view.Messages = []*state.ChatMessage{
		view.Messages[0],
		{Id: 888, Seq: 1, Mine: false, Done: true, Text: "第二版回答内容", FinishedAt: time.Now()},
	}
	h.app.Signals.Notify(kit.DomainChat)
	h.settle()
	if got := countFork(); got < 2 {
		t.Fatalf("停留在最新第 2 版时应显示助手分叉按钮，实际 %d", got)
	}
	if !view.SwitchTurnVersion(userSeq, -1) {
		t.Fatal("切换到第 1 版失败")
	}
	h.app.Signals.Notify(kit.DomainChat)
	h.settle()
	if got := countFork(); got != 1 {
		t.Fatalf("切回旧内存版本 1/2 时应隐藏助手分叉按钮（仅剩用户气泡 1 处），实际 %d", got)
	}

	// 切回最新第 2 版并真正点击助手回复底栏的分叉按钮，验证生成并切入新分叉会话。
	if !view.SwitchTurnVersion(userSeq, +1) {
		t.Fatal("切回第 2 版失败")
	}
	h.app.Signals.Notify(kit.DomainChat)
	h.settle()
	var forkRects []ui.Rect
	for _, acc := range h.tester.AccessAll() {
		if acc.Name == locales.ChatForkHere() {
			forkRects = append(forkRects, acc.Bounds)
		}
	}
	if len(forkRects) < 2 {
		t.Fatalf("切回最新第 2 版后应恢复助手分叉按钮，实际数量=%d", len(forkRects))
	}
	// 助手回复在用户消息下方，取 Y 坐标最大的分叉按钮点击。
	replyFork := forkRects[0]
	for _, r := range forkRects[1:] {
		if r.Y > replyFork.Y {
			replyFork = r
		}
	}
	pt := ui.Point{X: replyFork.X + replyFork.W/2, Y: replyFork.Y + replyFork.H/2}
	h.tester.Press(pt, 0)
	h.tester.Release(pt)
	h.applyUntil("等待点击助手分叉按钮切入新会话", func() bool {
		return h.app.CurrentID != "" && h.app.CurrentID != s.ID
	})
}

func TestTask52AutocompleteAndCmdKFilterHiddenSubsessionsAndShowAgentAvatars(t *testing.T) {
	h := newSplitE2EHarness(t)
	pluginRT := attachContractPluginsForCollabE2E(t, h)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	h.app.Sessions = []session.Summary{
		{ID: "top-1", Title: "普通顶层会话", UpdatedAt: now},
		{ID: "child-1", Title: "隐藏侧聊子会话", ParentSessionID: "top-1", Owner: "plume.side-chat", UpdatedAt: now + 10},
		{ID: "standalone-1", Title: "隐藏独立插件会话", Owner: "plume.subagents", UpdatedAt: now + 20},
	}

	// 1. @ 历史会话补全必须排除 child 与 standalone，同时通过纯契约插件 MentionHub 返回子智能体角色补全项。
	nowTime := time.Now()
	var (
		sawTop, sawHidden bool
		agentItem         state.AcItem
	)
	h.applyUntil("@ 补全拉取纯契约 plume.subagents 角色候选", func() bool {
		sawTop, sawHidden, agentItem = false, false, state.AcItem{}
		items := chatcomposer.BuildAutocompleteItems(&h.app.App, &h.app.chat.composer, locales.In("zh-Hans"), state.ComposerTrigger{Kind: state.TriggerAt}, nowTime)
		for _, it := range items {
			if it.SessionID == "top-1" {
				sawTop = true
			}
			if it.SessionID == "child-1" || it.SessionID == "standalone-1" {
				sawHidden = true
			}
			if strings.HasPrefix(it.Id, "mention-ext:"+subagentsdomain.PluginID+":") && agentItem.Id == "" {
				agentItem = it
			}
		}
		return agentItem.Id != ""
	})
	if !sawTop || sawHidden {
		t.Fatalf("@ 补全应保留顶层会话并过滤隐藏子会话：sawTop=%v sawHidden=%v", sawTop, sawHidden)
	}

	// 1b. 通过 overlay.CommandMenu 真正挂载渲染 RenderAvatar，验证零信号泄漏与正常绘制。
	renderedAvatar := false
	sampleAvatar := display.Avatar{Shape: "ghost", Color: "violet"}
	menuTT := ui.NewTester(func() {
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(120, 20, 20, 20)).Children(func() {
				anchor := ui.Box().Key("t52-ac-anchor").Style(s.Width(120), s.Height(28))
				overlay.CommandMenu(overlay.CommandMenuSpec{
					Key:    "t52-ac-menu",
					Anchor: anchor,
					Active: func() int { return 0 },
					Items: func() []overlay.CommandMenuItem {
						return []overlay.CommandMenuItem{{
							Key:         agentItem.Id,
							Name:        agentItem.Title,
							Description: agentItem.Subtitle,
							AvatarKey:   display.FormatAvatar(sampleAvatar),
							RenderAvatar: func(size float32) {
								renderedAvatar = true
								display.AgentAvatar(sampleAvatar, size, display.AvatarMoodIdle)
							},
						}}
					},
				})
			})
		})
	}, 520, 320)
	defer menuTT.Close()
	menuTT.Frame()
	if !renderedAvatar {
		t.Fatal("overlay.CommandMenu 应实际调用子智能体 RenderAvatar 槽位")
	}
	if u := menuTT.Untracked(); len(u) > 0 {
		t.Fatalf("RenderAvatar 挂载存在 Untracked 读取：%v", u)
	}
	if sf := menuTT.StaticEffects(); len(sf) > 0 {
		t.Fatalf("RenderAvatar 挂载存在 StaticEffects：%v", sf)
	}

	// 1c. 经纯契约插件 UI RPC 保存自定义子智能体角色，验证 mention.query 立即返回新角色。
	saveArgs, _ := json.Marshal(map[string]any{
		"name":        "custom-avatar-agent",
		"description": "校验自定义角色保存与提及发现",
		"prompt":      "be helpful",
		"readOnly":    true,
	})
	saveDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, instGen, mountErr := pluginRT.MountUI(ctx, subagentsdomain.PluginID, pluginapi.UIMountRequest{
			SurfaceID: subagentsdomain.SettingsSlotID,
			SlotID:    subagentsdomain.SettingsSlotID,
			Kind:      pluginapi.UISlotNativeSettings,
			MountSeq:  1,
		})
		if mountErr != nil {
			saveDone <- mountErr
			return
		}
		_, err := pluginRT.InvokeUIRPC(ctx, subagentsdomain.PluginID, instGen, 1, pluginapi.UIRPCRequest{
			SurfaceID: subagentsdomain.SettingsSlotID,
			Method:    subagentsdomain.RPCSaveRole,
			Args:      saveArgs,
		})
		saveDone <- err
	}()
	var saveErr error
	h.applyUntil("等待 subagents.save_role RPC 完成", func() bool {
		select {
		case saveErr = <-saveDone:
			return true
		default:
			return false
		}
	})
	if saveErr != nil {
		t.Fatalf("保存自定义子智能体失败：%v", saveErr)
	}
	mentionDone := make(chan bool, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		list := pluginRT.MentionHub().Query(ctx, "custom-avatar", "", "", 25)
		found := false
		for _, it := range list {
			if it.PluginID == subagentsdomain.PluginID && it.ID == "custom-avatar-agent" {
				found = true
				break
			}
		}
		mentionDone <- found
	}()
	var foundCustom bool
	h.applyUntil("查询新建自定义子智能体角色提及", func() bool {
		select {
		case foundCustom = <-mentionDone:
			return true
		default:
			return false
		}
	})
	if !foundCustom {
		t.Fatal("保存新自定义角色后 MentionHub.Query 应返回 custom-avatar-agent")
	}

	// 2. Cmd+K 全局搜索同样过滤隐藏子会话。
	entries := deskoverlays.CmdKEntries(&h.app.App, &h.app.desktop.overlays, locales.In("zh-Hans"), "")
	for _, e := range entries {
		if e.ID == "sess-child-1" || e.ID == "sess-standalone-1" {
			t.Fatalf("Cmd+K 不得包含隐藏子会话：%s", e.ID)
		}
	}
}

func TestTask52SideChatOriginPersistsAndRendersDedicatedBadge(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return compactStubModel{} }
	h.app.SidebarOpen = false
	h.tester.Resize(1080, 760)
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool { return h.app.Views[s.ID] != nil && !h.app.Views[s.ID].Loading })
	view := h.app.Views[s.ID]

	// 模拟侧边聊天交办入队并经空闲队列泵出队执行。
	item := session.QueueItem{
		ID:         "sidechat-q-1",
		Text:       "请帮我修这个接口",
		Origin:     "child",
		ChildID:    "child-side-1",
		FromPlugin: "plume.side-chat",
		CreatedAt:  time.Now().UnixMilli(),
	}
	view.Queue = append(view.Queue, item)
	_, started := h.app.turns.PumpIdleQueueHead(view)
	if !started {
		t.Fatal("侧边聊天交办项应能正常出队启动轮次")
	}
	h.applyUntil("等待侧聊交办轮完成", func() bool { return view.Cancel == nil && len(view.Messages) >= 2 })

	// 实时用户气泡与 SQLite 持久化记录均保留来源且非 Synthetic。
	if view.Messages[0].FromPlugin != "plume.side-chat" || view.Messages[0].Origin != "child" {
		t.Fatalf("实时气泡应保留侧聊来源：origin=%q fromPlugin=%q", view.Messages[0].Origin, view.Messages[0].FromPlugin)
	}
	recs, err := h.store.Records(ctx, s.ID)
	if err != nil || len(recs) == 0 {
		t.Fatalf("读取持久化记录失败：len=%d err=%v", len(recs), err)
	}
	if recs[0].FromPlugin != "plume.side-chat" || recs[0].Origin != "child" || recs[0].Message.Synthetic {
		t.Fatalf("持久化记录应保留侧聊来源且不误标 Synthetic：%+v", recs[0])
	}

	// 渲染校验：展示「来自侧边聊天」而非管家转话警告。
	h.settle()
	joined := strings.Join(h.tester.Texts(), "\n")
	if !strings.Contains(joined, locales.ChatFromSideChat()) {
		t.Fatalf("主会话用户气泡应标注「来自侧边聊天」，实际 texts=%q", h.tester.Texts())
	}
	if strings.Contains(joined, "来源未经本机用户核实") {
		t.Fatalf("侧边聊天气泡不应误显管家转话警告，实际 texts=%q", h.tester.Texts())
	}

	// 2. Steer 提升路径：运行中轮次把侧边聊天排队项插进本轮，实时气泡与 SQLite 同样保留来源。
	var steerModelMu sync.Mutex
	steerCall := 0
	enteredFirstStep := make(chan struct{}, 1)
	releaseFirstStep := make(chan struct{})
	h.app.NewModel = func(magpie.Gateway, string) agent.Model {
		return &sideChatSteerTestModel{
			mu:        &steerModelMu,
			callCount: &steerCall,
			entered:   enteredFirstStep,
			release:   releaseFirstStep,
		}
	}
	h.app.turns.SendMessageToView(view, false, "先做第一件事", nil, nil)
	select {
	case <-enteredFirstStep:
	case <-time.After(3 * time.Second):
		t.Fatal("等待运行中轮次进入首步超时")
	}
	steerItem := session.QueueItem{
		ID:         "sidechat-steer-1",
		Text:       "侧边聊天中途补充要求",
		Origin:     "child",
		ChildID:    "child-side-1",
		FromPlugin: "plume.side-chat",
		Steered:    true,
		CreatedAt:  time.Now().UnixMilli(),
	}
	h.app.RT.Agent.DeliveryBus().PushSteered(s.ID, steerItem)
	close(releaseFirstStep)
	h.applyUntil("等待含侧聊 Steer 的轮次完成", func() bool {
		return view.Cancel == nil && len(view.Messages) >= 5
	})
	foundLiveSteered := false
	for _, m := range view.Messages {
		if m.Mine && m.Steered && strings.Contains(m.Text, "侧边聊天中途补充要求") {
			if m.FromPlugin != "plume.side-chat" || m.Origin != "child" {
				t.Fatalf("Steer 实时气泡应保留侧聊来源：origin=%q fromPlugin=%q", m.Origin, m.FromPlugin)
			}
			foundLiveSteered = true
		}
	}
	if !foundLiveSteered {
		t.Fatalf("未在实时转录中找到侧边聊天 Steer 气泡：%d 条消息", len(view.Messages))
	}
	recs2, err := h.store.Records(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundStoredSteered := false
	for _, r := range recs2 {
		if r.Message.Steered && strings.Contains(r.Message.Text(), "侧边聊天中途补充要求") {
			if r.FromPlugin != "plume.side-chat" || r.Origin != "child" {
				t.Fatalf("Steer 持久化记录应保留侧聊来源：%+v", r)
			}
			foundStoredSteered = true
		}
	}
	if !foundStoredSteered {
		t.Fatal("未在 SQLite 中找到保留侧聊来源的 Steer 记录")
	}
}

type sideChatSteerTestModel struct {
	mu        *sync.Mutex
	callCount *int
	entered   chan struct{}
	release   chan struct{}
}

func (m *sideChatSteerTestModel) Stream(ctx context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	m.mu.Lock()
	*m.callCount++
	n := *m.callCount
	m.mu.Unlock()
	if n == 1 {
		select {
		case m.entered <- struct{}{}:
		default:
		}
		select {
		case <-m.release:
		case <-ctx.Done():
			return llm.Message{}, ctx.Err()
		}
		if onText != nil {
			onText("first-step")
		}
		return llm.Message{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "first-step"}},
			StopReason: llm.StopDone,
		}, nil
	}
	if onText != nil {
		onText("steered-reply")
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "steered-reply"}},
		StopReason: llm.StopDone,
	}, nil
}

func TestTask52RichInputDoesNotIndentOnBracketAndPopoutDoesNotStepMainHistory(t *testing.T) {
	// 1. 验证 richinput 拦截 Cmd+] 不增加段落缩进，且保留列表内 Tab/Shift+Tab 缩进与反缩进。
	var st richinput.State
	var sig *ui.Signal[string]
	tt := ui.NewTester(func() {
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			sig = ui.NewSignal("- item one")
			richinput.View(&st, sig, theme.Reader(), richinput.Options{AutoFocus: true})
		})
	}, 480, 120)
	defer tt.Close()
	tt.Frame()
	if got := st.EnsureDoc().Text().ParagraphStyleAt(0).Indent; got != 0 {
		t.Fatalf("初始列表缩进应为 0，got=%d", got)
	}
	// 单按 Cmd+] 不得触发段落缩进。
	tt.Key(ui.Cmd, ui.KeyBracketRight)
	tt.Frame()
	if got := st.EnsureDoc().Text().ParagraphStyleAt(0).Indent; got != 0 {
		t.Fatalf("Cmd+] 不得触发 richinput 段落缩进，got=%d", got)
	}
	// 列表内 Tab 正常缩进，Shift+Tab 正常反缩进。
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := st.EnsureDoc().Text().ParagraphStyleAt(0).Indent; got != 1 {
		t.Fatalf("Markdown 列表内按 Tab 应正常缩进为 1，got=%d", got)
	}
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	if got := st.EnsureDoc().Text().ParagraphStyleAt(0).Indent; got != 0 {
		t.Fatalf("Markdown 列表内按 Shift+Tab 应正常反缩进为 0，got=%d", got)
	}

	// 2. 验证独立会话窗输入框聚焦时按 Cmd+[/] 既不切换主窗历史栈，也不缩进独立窗段落。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s1 := seedTestSession(t, h, "主历史一", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "one"}}, Timestamp: time.Now().UnixMilli() - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok1"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 1500},
	})
	s2 := seedTestSession(t, h, "主历史二", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "two"}}, Timestamp: time.Now().UnixMilli() - 1000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok2"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 500},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.app.sessions.OpenSession(s2.ID)
	h.applyUntil("加载 s2", func() bool {
		return h.app.CurrentID == s2.ID && h.app.Views[s2.ID] != nil && !h.app.Views[s2.ID].Loading
	})

	sw := &state.SessionPopoutWindow{SessionID: s2.ID}
	popPane := sw.EnsurePane()
	popDraft := popPane.EnsureComposer()
	popDraft.Input = "- popout item"
	popDraft.PendingFocus = true
	popTT := ui.NewTester(func() {
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			chatcomposer.BuildComposerCenteredFor(&h.app.App, &h.app.chat.composer, false, popPane)
		})
	}, 640, 220)
	defer popTT.Close()
	popTT.Frame()
	popTT.Key(ui.Cmd, ui.KeyBracketLeft)
	popTT.Key(ui.Cmd, ui.KeyBracketRight)
	popTT.Frame()
	if h.app.CurrentID != s2.ID {
		t.Fatalf("独立窗输入框按 Cmd+[/] 不得切换主窗会话历史：got=%q want=%q", h.app.CurrentID, s2.ID)
	}
	if got := popDraft.ComposerField.EnsureDoc().Text().ParagraphStyleAt(0).Indent; got != 0 {
		t.Fatalf("独立窗输入框按 Cmd+[/] 不得触发段落缩进，got=%d", got)
	}
}
