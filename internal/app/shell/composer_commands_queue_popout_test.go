// composer_commands_queue_popout_test.go 验证 /clear 继承项目状态、队列重排/停止插话与弹出独立会话窗口的斜杠命令支持。
package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	setdialog "plume/internal/app/settings/dialog"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestComposerClearInheritsProjectManagePreservesAttachmentsAndAsyncAbort(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	dirA := t.TempDir()
	dirB := t.TempDir()
	projA := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirA)
	projB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirB)
	writeTestCommandFile(t, filepath.Join(dirB, ".plume", "commands"), "review.md", "Review $ARGUMENTS\n")

	ctx := context.Background()
	sB, err := h.store.CreateInProject(ctx, projB.ID, projB.Path)
	if err != nil {
		t.Fatal(err)
	}
	sLoose, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	list, err := h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list

	// 1. Finding #10：/commands 仅清空文本，保留附件与引文，并清理残留设置子弹窗。
	h.app.sessions.OpenSession(sB.ID)
	h.applyUntil("加载 sB", func() bool { return !h.app.CurrentView().Loading })
	h.app.Composer.Input = "/commands"
	h.app.Composer.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "note.txt", TextBody: "hello"}}
	h.app.Composer.Quotes = []state.DraftQuote{{Id: "q-1", Text: "引文片段"}}
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).Creating = true
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateBusy = true
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateName = "dirty"
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateError = "dirty err"
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).ScopeMenuOpen = true
	setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).DeleteTarget = &commands.DiskCommand{Name: "x"}

	h.app.turns.SubmitComposer("/commands", false, nil)
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecCommands || h.app.Composer.Input != "" {
		t.Fatalf("/commands 应清空文本并打开命令设置：open=%v sec=%q input=%q", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection, h.app.Composer.Input)
	}
	if len(h.app.Composer.Attachments) != 1 || len(h.app.Composer.Quotes) != 1 {
		t.Fatalf("/commands 不应丢弃附件或引文：atts=%d quotes=%d", len(h.app.Composer.Attachments), len(h.app.Composer.Quotes))
	}
	if d := h.app.SavedSessionDraft(sB.ID); d.Text != "" || len(d.Attachments) != 1 || len(d.Quotes) != 1 {
		t.Fatalf("/commands 后草稿应置空文本并保留附件引文：draft=%+v", d)
	}
	if setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).HasChildOverlay() || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateBusy || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateName != "" || setdialog.CommandsState(&h.app.App, &h.app.settings.dialog).CreateError != "" {
		t.Fatalf("openCommandsSettings 应清零命令设置页子弹窗状态：%+v", setdialog.CommandsState(&h.app.App, &h.app.settings.dialog))
	}
	h.app.Settings.SettingsOpen = false
	h.app.Composer.Attachments = nil
	h.app.Composer.Quotes = nil

	// 2. Finding #9：在非默认项目会话 sB 执行 /clear，新对话继承 projB；在无项目会话 sLoose 执行 /clear，新对话无项目归属。
	h.app.Prefs.SelectedProjectID = projB.ID
	h.app.SaveSessionDraft("", state.SessionDraft{Text: "项目 B 未发送"})
	h.app.Prefs.SelectedProjectID = projA.ID
	h.app.turns.SubmitComposer("/clear", false, nil)
	if h.app.Composer.Input != "项目 B 未发送" || h.app.HasSessionDraft(sB.ID) {
		t.Fatal("/clear 应只清空来源会话，恢复项目空白页草稿")
	}
	if h.app.CurrentID != "" || h.app.Prefs.SelectedProjectID != projB.ID || h.app.CurrentSessionCWD() != projB.Path {
		t.Fatalf("sB 执行 /clear 应继承 projB：cur=%q selected=%q cwd=%q", h.app.CurrentID, h.app.Prefs.SelectedProjectID, h.app.CurrentSessionCWD())
	}

	h.app.sessions.OpenSession(sLoose.ID)
	h.applyUntil("加载 sLoose", func() bool { return !h.app.CurrentView().Loading })
	h.app.Prefs.SelectedProjectID = projB.ID
	h.app.turns.SubmitComposer("/clear", false, nil)
	if h.app.CurrentID != "" || h.app.Prefs.SelectedProjectID != "" || h.app.CurrentSessionCWD() != "" {
		t.Fatalf("无项目会话执行 /clear 应回到无项目态：cur=%q selected=%q cwd=%q", h.app.CurrentID, h.app.Prefs.SelectedProjectID, h.app.CurrentSessionCWD())
	}

	// 3. Finding #11：异步展开期间不提前清空草稿；若期间切会话或修改草稿则作废不误发。
	h.app.sessions.OpenSession(sB.ID)
	h.applyUntil("重开 sB", func() bool { return !h.app.CurrentView().Loading })
	h.app.Composer.Input = "/review orig"
	h.app.Composer.Attachments = []state.PendingAttachment{{Id: "att-2", Name: "keep.txt", TextBody: "keep"}}
	h.app.turns.SendFromComposer("/review orig")
	if !h.app.Composer.Ac.Expanding || h.app.Composer.Input != "/review orig" || len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("异步展开启动时不得提前清空草稿：expanding=%v input=%q atts=%d", h.app.Composer.Ac.Expanding, h.app.Composer.Input, len(h.app.Composer.Attachments))
	}
	// 异步完成前用户修改了草稿 -> 作废本次发送，保留新草稿。
	h.app.Composer.Input = "/review edited"
	h.applyUntil("等待异步展开收敛（改草稿作废）", func() bool { return !h.app.Composer.Ac.Expanding })
	if h.app.Composer.Input != "/review edited" || len(h.app.Views[sB.ID].Messages) != 0 {
		t.Fatalf("异步期间修改草稿应作废发送并保留新草稿：input=%q msgs=%d", h.app.Composer.Input, len(h.app.Views[sB.ID].Messages))
	}

	// 异步完成前用户切换了会话 -> 作废本次发送，不向旧会话发消息也不污染新会话草稿。
	h.app.Composer.Input = "/review orig2"
	h.app.turns.SendFromComposer("/review orig2")
	h.app.sessions.OpenSession(sLoose.ID)
	h.applyUntil("加载 sLoose 并等待异步展开作废", func() bool {
		return !h.app.Composer.Ac.Expanding && !h.app.Views[sLoose.ID].Loading
	})
	if len(h.app.Views[sB.ID].Messages) != 0 || len(h.app.Views[sLoose.ID].Messages) != 0 || h.app.Composer.Input != "" {
		t.Fatalf("切会话后异步展开应作废：sBMsgs=%d sLMsgs=%d input=%q",
			len(h.app.Views[sB.ID].Messages), len(h.app.Views[sLoose.ID].Messages), h.app.Composer.Input)
	}
}

type orderedTurnModel struct {
	mu      sync.Mutex
	prompts []string
	release chan struct{}
	notify  func()
}

func (m *orderedTurnModel) promptsCopy() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.prompts))
	copy(out, m.prompts)
	return out
}

func (m *orderedTurnModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	prompt := ""
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == llm.RoleUser {
			prompt = history[i].Text()
			break
		}
	}
	m.mu.Lock()
	m.prompts = append(m.prompts, prompt)
	m.mu.Unlock()
	if m.notify != nil {
		m.notify()
	}
	select {
	case <-ctx.Done():
		return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopAborted, Timestamp: time.Now().UnixMilli()}, nil
	case <-m.release:
		onText("ok")
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli()}, nil
	}
}

func TestComposerQueueOrderStoppedConsecutiveSteerAndResend(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	om := &orderedTurnModel{
		release: make(chan struct{}),
		notify:  func() { h.app.RT.Dispatch(func() {}) },
	}
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(om.release) }) }
	t.Cleanup(releaseAll)
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model { return om }
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	s1 := seedTestSession(t, h, "队列顺序会话", nil)
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 s1", func() bool { return !h.app.CurrentView().Loading })
	view := h.app.CurrentView()
	ctx := context.Background()

	// 1. Finding #18：停机状态队列非空时，新消息必须排到队尾并从队首启动，保持内存与 SQLite 顺序一致。
	q1, err := h.store.Enqueue(ctx, s1.ID, session.QueueItem{ID: "q-1", Text: "停机队列一", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	q2, err := h.store.Enqueue(ctx, s1.ID, session.QueueItem{ID: "q-2", Text: "停机队列二", CreatedAt: 2})
	if err != nil {
		t.Fatal(err)
	}
	view.Queue = []session.QueueItem{q1, q2}

	h.app.turns.SendFromComposerWithMode("后来普通消息", false)
	h.applyUntil("停机队列首项启动", func() bool { return len(om.promptsCopy()) >= 1 })
	if got := om.promptsCopy()[0]; got != "停机队列一" {
		t.Fatalf("停机队列非空时应先推起队首 \"停机队列一\"，实际=%q", got)
	}
	if len(view.Queue) != 2 || view.Queue[0].Text != "停机队列二" || view.Queue[1].Text != "后来普通消息" {
		t.Fatalf("停机队列出队后顺序错误：%+v", view.Queue)
	}
	h.applyUntil("等待停机队列 SQLite 同步", func() bool {
		rows, lerr := h.store.ListQueue(ctx, s1.ID)
		return lerr == nil && len(rows) == 2 && rows[0].Text == "停机队列二" && rows[1].Text == "后来普通消息"
	})

	// 2. Finding #18：运行中连续两条 steer 走步骤边界插话队列（Steered=true），按序插在所有 followUp 之前且不强停当前步。
	h.app.turns.SendMessageToViewWithDelivery(view, false, "插队纠偏一", nil, nil, commands.DeliverySteer, false)
	h.app.turns.SendMessageToViewWithDelivery(view, false, "插队纠偏二", nil, nil, commands.DeliverySteer, false)
	if view.PendingSendNow != nil {
		t.Fatalf("步骤边界 steer 不应占据强停槽 pendingSendNow：%+v", view.PendingSendNow)
	}
	if len(view.Queue) != 4 || view.Queue[0].Text != "插队纠偏一" || !view.Queue[0].Steered ||
		view.Queue[1].Text != "插队纠偏二" || !view.Queue[1].Steered ||
		view.Queue[2].Text != "停机队列二" || view.Queue[3].Text != "后来普通消息" {
		t.Fatalf("连续两条 steer 应按序插到所有 followUp 之前：%+v", view.Queue)
	}
	h.applyUntil("等待 steer 写库排至队首", func() bool {
		rows, lerr := h.store.ListQueue(ctx, s1.ID)
		return lerr == nil && len(rows) == 4 && rows[0].Text == "插队纠偏一" && rows[1].Text == "插队纠偏二"
	})

	// 放行执行全部队列并确认执行先后顺序。
	releaseAll()
	h.applyUntil("等待全部队列跑完", func() bool { return view.Cancel == nil && len(view.Queue) == 0 && len(om.promptsCopy()) == 5 })
	gotPrompts := make([]string, 0, len(om.promptsCopy()))
	for _, p := range om.promptsCopy() {
		trimmed := strings.TrimPrefix(p, delivery.SteerNoteText)
		trimmed = strings.TrimSuffix(trimmed, delivery.SteerAfterNoteText)
		gotPrompts = append(gotPrompts, trimmed)
	}
	gotJoined := strings.Join(gotPrompts, " -> ")
	wantPrompts := "停机队列一 -> 插队纠偏一 -> 插队纠偏二 -> 停机队列二 -> 后来普通消息"
	if gotJoined != wantPrompts {
		t.Fatalf("队列执行顺序错误：\ngot:  %s\nwant: %s", gotJoined, wantPrompts)
	}

	// 3. Finding #18：pendingResend 活跃期间挂着 pendingSendNow，finishReply 必须清空 pendingSendNow 并移至队首防锁死。
	om2 := &orderedTurnModel{
		release: make(chan struct{}),
		notify:  func() { h.app.RT.Dispatch(func() {}) },
	}
	var release2Once sync.Once
	release2 := func() { release2Once.Do(func() { close(om2.release) }) }
	t.Cleanup(release2)
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model { return om2 }

	h.app.turns.SendFromComposer("待重发原始消息")
	h.applyUntil("原始轮次启动", func() bool { return len(om2.promptsCopy()) == 1 })
	view.PendingResend = &state.PendingModelResend{ModelID: h.app.Models[0].Id, Text: "重发替换消息"}
	view.PendingSendNow = &session.QueueItem{ID: "steer-during-resend", Text: "重发期纠偏"}
	view.Cancel()

	h.applyUntil("等待模型重发启动", func() bool { return len(om2.promptsCopy()) == 2 })
	if got := om2.promptsCopy()[1]; got != "重发替换消息" {
		t.Fatalf("应先执行模型重发，实际=%q", got)
	}
	if view.PendingSendNow != nil || len(view.Queue) != 1 || view.Queue[0].Text != "重发期纠偏" {
		t.Fatalf("pendingResend 期间应清零 pendingSendNow 并把待发 steer 挪至队首：pending=%+v queue=%+v", view.PendingSendNow, view.Queue)
	}
	release2()
	h.applyUntil("等待重发及纠偏收敛", func() bool { return view.Cancel == nil && len(view.Queue) == 0 && len(om2.promptsCopy()) == 3 })
	if got := om2.promptsCopy()[2]; got != "重发期纠偏" {
		t.Fatalf("重发完成后应接着执行队首 steer：got=%q", got)
	}
}

func TestComposerSubmitGuardsAcrossWindows(t *testing.T) {
	for _, window := range []string{"主窗", "独立窗"} {
		for _, raw := range []string{"图片说明", "/commands", "/clear"} {
			t.Run(window+"/"+strings.TrimPrefix(raw, "/"), func(t *testing.T) {
				h := newHarness(t)
				seedPopoutParityModels(h.app)
				s, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Model: h.app.Models[0].Id})
				if err != nil {
					t.Fatal(err)
				}
				h.app.Sessions = []session.Summary{s}
				h.app.sessions.OpenSession(s.ID)
				h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
				sw := &state.SessionPopoutWindow{SessionID: s.ID}
				h.app.SessionWindows = map[string]*state.SessionPopoutWindow{s.ID: sw}
				submit := h.app.chat.composer.SubmitComposer
				if window == "独立窗" {
					submit = func(raw string, later bool, setText func(string)) {
						h.app.chat.composer.SubmitPopoutComposer(s.ID, raw, later, setText)
					}
				}
				draft := state.SessionDraft{
					Text:        raw,
					Attachments: []state.PendingAttachment{{Id: "img", Kind: "image", Label: "图片 1", IsImage: true, Loading: raw == "图片说明"}},
					Quotes:      []state.DraftQuote{{Id: "quote", Text: "参考"}},
				}
				h.app.UpdateSessionDraft(s.ID, draft)
				submit(raw, false, nil)
				if raw == "/commands" {
					draft.Text = ""
					if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecCommands {
						t.Error("应打开命令设置")
					}
					h.app.Settings.SettingsOpen = false
				}
				if h.app.CurrentID != s.ID || len(h.app.Views[s.ID].Messages) != 0 || sw.Expanding {
					t.Error("不应切会话、启动投递或遗留展开状态")
				}
				popout := sw.EnsurePane().EnsureComposer()
				for _, got := range []state.SessionDraft{
					h.app.SavedSessionDraft(s.ID),
					{Text: h.app.Composer.Input, Attachments: h.app.Composer.Attachments, Quotes: h.app.Composer.Quotes},
					{Text: popout.Input, Attachments: popout.Attachments, Quotes: popout.Quotes},
				} {
					if got.Text != draft.Text || !slices.Equal(got.Attachments, draft.Attachments) || !state.DraftQuotesEqual(got.Quotes, draft.Quotes) {
						t.Fatalf("两窗与保存的草稿应一致，got=%+v want=%+v", got, draft)
					}
				}
			})
		}
	}
}

func TestPopoutSessionWindowSlashCommands(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	om := &orderedTurnModel{
		release: make(chan struct{}),
		notify:  func() { h.app.RT.Dispatch(func() {}) },
	}
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(om.release) }) }
	t.Cleanup(releaseAll)
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model { return om }

	dirA := t.TempDir()
	dirB := t.TempDir()
	projA := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirA)
	projB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirB)
	cmdDirB := filepath.Join(dirB, ".plume", "commands")
	writeTestCommandFile(t, cmdDirB, "review.md", "---\ndescription: 独立窗审查\nargument-hint: <file>\n---\n审查目标：$ARGUMENTS\n")
	writeTestCommandFile(t, cmdDirB, "nudge.md", "---\ndeliver: steer\n---\n独立窗纠偏：$ARGUMENTS\n")

	ctx := context.Background()
	sA, err := h.store.CreateInProject(ctx, projA.ID, projA.Path)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.CreateInProject(ctx, projB.ID, projB.Path)
	if err != nil {
		t.Fatal(err)
	}
	list, err := h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list

	mainFocused := 0
	h.app.Host.FocusMainWindow = func() { mainFocused++ }
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }

	// 主窗停留在 projA 的 sA；独立窗打开 projB 的 sB。
	h.app.sessions.OpenSession(sA.ID)
	h.applyUntil("加载 sA", func() bool { return !h.app.Views[sA.ID].Loading })
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sB.ID)
	h.applyUntil("加载 sB", func() bool { return h.app.Views[sB.ID] != nil && !h.app.Views[sB.ID].Loading })
	sw := h.app.SessionWindows[sB.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.Frame()

	// 1. 无模型时 /commands 与 /clear 均免模型校验放行，带参拒收并弹 Toast 保留输入。
	m := locales.In("zh")
	swDraft := sw.EnsurePane().EnsureComposer()
	swDraft.Input = "/commands extra"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	if h.app.Settings.SettingsOpen || swDraft.Input != "/commands extra" || len(sw.PendingToasts) == 0 || sw.PendingToasts[0].Type != "error" || sw.PendingToasts[0].Title != m.CmdNoArgs() {
		t.Fatalf("独立窗 /commands 带参应弹 error Toast 并保留输入：settings=%v input=%q toasts=%+v", h.app.Settings.SettingsOpen, swDraft.Input, sw.PendingToasts)
	}
	sw.PendingToasts = nil

	swDraft.Input = "/commands"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecCommands || swDraft.Input != "" || mainFocused == 0 {
		t.Fatalf("独立窗 /commands 无参（无模型）应清输入、打开命令设置并聚焦主窗：open=%v sec=%q input=%q focused=%d", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection, swDraft.Input, mainFocused)
	}
	h.app.Settings.SettingsOpen = false

	swDraft.Input = "/clear extra"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	if h.app.CurrentID != sA.ID || swDraft.Input != "/clear extra" || len(sw.PendingToasts) == 0 || sw.PendingToasts[0].Type != "warning" || sw.PendingToasts[0].Title != m.CmdNoArgs() {
		t.Fatalf("独立窗 /clear 带参应弹 warning Toast 并保留输入：cur=%q input=%q toasts=%+v", h.app.CurrentID, swDraft.Input, sw.PendingToasts)
	}
	sw.PendingToasts = nil

	prevFocus := mainFocused
	swDraft.Input = "/clear"
	h.app.Prefs.SelectedProjectID = projA.ID
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	if h.app.CurrentID != "" || h.app.Prefs.SelectedProjectID != projB.ID || h.app.CurrentSessionCWD() != projB.Path || swDraft.Input != "" || mainFocused <= prevFocus {
		t.Fatalf("独立窗 /clear 应清输入、继承 sB 项目归属并聚焦主窗开新对话：cur=%q selected=%q cwd=%q input=%q", h.app.CurrentID, h.app.Prefs.SelectedProjectID, h.app.CurrentSessionCWD(), swDraft.Input)
	}

	h.app.Composer.Input = "项目 B 主窗草稿"
	h.app.SelectDraftProject(projA.ID)
	projectDraft := h.app.DraftTarget("")
	h.app.Composer.Input = "项目 A 主窗草稿"
	swDraft.Input = "/clear"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	if h.app.Composer.Input != "项目 B 主窗草稿" || h.app.SavedDraft(projectDraft).Text != "项目 A 主窗草稿" {
		t.Fatal("独立窗 /clear 不得覆盖任一项目的空白页草稿")
	}

	// 2. 独立窗按 sB 工作区自动加载命令缓存，且输入框内不渲染多余灰色参数提示行。
	swDraft.PendingDraft = "/review "
	swDraft.PendingDraftSet = true
	swTester.Frame()
	h.applyUntil("独立窗加载 sB 命令缓存", func() bool {
		return !swDraft.Ac.ExtCacheLoading && !swDraft.Ac.ExtCacheAt.IsZero()
	})
	swTester.Frame()
	if swTester.HasText("/review <file>") {
		t.Fatalf("独立窗输入框内不应渲染多余灰色参数提示 /review <file>，画面上是 %q", swTester.Texts())
	}
	hasReview := false
	for _, c := range swDraft.Ac.Commands {
		if c.Name == "review" {
			hasReview = true
			break
		}
	}
	if !hasReview {
		t.Fatalf("独立窗应已加载 sB 工作区 review 命令，got=%+v", swDraft.Ac.Commands)
	}

	// 3. 接上网关后：不可读命令失败保原稿；自定义命令展开发送；忙时支持 steer 与 ⌘+Enter 排队。
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	if os.Geteuid() != 0 {
		brokenPath := writeTestCommandFile(t, cmdDirB, "broken.md", "secret")
		if err := os.Chmod(brokenPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(brokenPath, 0o600) })
		swDraft.Input = "/broken arg"
		sw.PendingToasts = nil
		deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
		h.applyUntil("等待独立窗不可读命令报错", func() bool { return !sw.Expanding && len(sw.PendingToasts) > 0 })
		if sw.PendingToasts[0].Type != "error" || swDraft.Input != "/broken arg" {
			t.Fatalf("独立窗不可读命令应弹 error Toast 并保留输入：input=%q toasts=%+v", swDraft.Input, sw.PendingToasts)
		}
		sw.PendingToasts = nil
	}

	swDraft.Input = "/review main.go"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	h.applyUntil("独立窗自定义命令展开并启动", func() bool { return !sw.Expanding && len(om.promptsCopy()) == 1 })
	if got := om.promptsCopy()[0]; got != "审查目标：main.go" {
		t.Fatalf("独立窗自定义命令展开错误：got=%q", got)
	}
	if swDraft.Input != "" {
		t.Fatalf("独立窗成功发送后应清空输入：input=%q", swDraft.Input)
	}

	// 忙时 ⌘+Enter（later=true）排普通队尾，普通 Enter（later=false）进入步骤边界插话队列排在普通队前。
	swDraft.Input = "/nudge 稍后再说"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, true, nil)
	h.applyUntil("独立窗 ⌘+Enter steer 排队", func() bool { return !sw.Expanding && len(h.app.Views[sB.ID].Queue) == 1 })

	swDraft.Input = "/nudge 立刻纠偏"
	deskwin.SubmitSessionWindowComposer(&h.app.App, &h.app.desktop.windows, sw, swDraft.Input, false, nil)
	h.applyUntil("独立窗 steer 插到队首", func() bool {
		q := h.app.Views[sB.ID].Queue
		return !sw.Expanding && len(q) == 2 && q[0].Steered && q[0].Text == "独立窗纠偏：立刻纠偏"
	})
	releaseAll()
	h.applyUntil("等待独立窗全部轮次收敛", func() bool {
		return h.app.Views[sB.ID].Cancel == nil && len(h.app.Views[sB.ID].Queue) == 0 && len(om.promptsCopy()) == 3
	})
	gotSteer := strings.TrimSuffix(strings.TrimPrefix(om.promptsCopy()[1], delivery.SteerNoteText), delivery.SteerAfterNoteText)
	if gotSteer != "独立窗纠偏：立刻纠偏" {
		t.Fatalf("步骤边界 steer 应先于普通排队项执行：got=%q", gotSteer)
	}
	if got := om.promptsCopy()[2]; got != "独立窗纠偏：稍后再说" {
		t.Fatalf("排队命令应在纠偏后继续执行：got=%q", got)
	}
}
