package state

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit/pane"
)

func TestDefaultPreferencesAndCaches(t *testing.T) {
	def := DefaultPreferences()
	if def.ResolvedThinkingEffort() != "" {
		t.Fatalf("未设置 ThinkingEffort 时应返回空串，实际 %q", def.ResolvedThinkingEffort())
	}
	if def.ResolvedProjectSortMode() != "created" {
		t.Fatalf("默认项目排序应为 created，实际 %q", def.ResolvedProjectSortMode())
	}
	var a App
	ws := a.WorkspaceCacheEntryFor("/tmp/demo")
	if ws == nil || a.WorkspaceCacheEntryFor("/tmp/demo") != ws {
		t.Fatal("WorkspaceCacheEntryFor 应稳定复用目录条目")
	}

	// 单屏模式下 EnsurePanes / ActivePane 应与 CurrentID 保持同步。
	a.CurrentID = "s1"
	if p := a.ActivePane(); p == nil || p.ID != pane.PrimaryID || p.SessionID != "s1" {
		t.Fatalf("单屏模式下 ActivePane 应同步 CurrentID：got=%+v", p)
	}
	a.CurrentID = "s2"
	if a.ActiveSessionID() != "s2" || a.Pane(pane.PrimaryID).SessionID != "s2" {
		t.Fatalf("单屏切换 CurrentID 后 Primary 应实时同步：got=%q", a.ActiveSessionID())
	}

	// 双分屏开启后各窗格独立持有各自 SessionID，不被 CurrentID 覆盖。
	if sec, ok := a.EnsurePanes().OpenSecondary("s3"); !ok || sec.SessionID != "s3" {
		t.Fatalf("开启副窗格失败：ok=%v sec=%+v", ok, sec)
	}
	if a.ActiveSessionID() != "s3" || a.Pane(pane.PrimaryID).SessionID != "s2" || a.Pane(pane.SecondaryID).SessionID != "s3" {
		t.Fatalf("双分屏会话归属异常：active=%q primary=%q secondary=%q", a.ActiveSessionID(), a.Pane(pane.PrimaryID).SessionID, a.Pane(pane.SecondaryID).SessionID)
	}
}

func TestPluginRailPageStateTransitions(t *testing.T) {
	var nilApp *App
	nilApp.OpenPluginRailPage("scheduled")
	nilApp.LeavePluginRailPage()

	var a App
	mainWin := a.MainWindow()
	a.Settings.SettingsOpen = true
	mainWin.CmdK.Open = true
	mainWin.NotifyOpen = true
	a.AgentRuntime.SidebarNav.SwitchTo(stateext.PageExtensions)

	a.OpenPluginRailPage("scheduled")
	if mainWin.ActivePluginRailPage != "scheduled" {
		t.Fatalf("OpenPluginRailPage 应设置 ActivePluginRailPage，实际=%q", mainWin.ActivePluginRailPage)
	}
	if a.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatal("OpenPluginRailPage 应同步离开扩展中心页")
	}
	if a.Settings.SettingsOpen || mainWin.CmdK.Open || mainWin.NotifyOpen {
		t.Fatalf("OpenPluginRailPage 应同步收起设置、Cmd+K 与临时浮层：settings=%v cmdk=%v notify=%v", a.Settings.SettingsOpen, mainWin.CmdK.Open, mainWin.NotifyOpen)
	}

	a.LeavePluginRailPage()
	if mainWin.ActivePluginRailPage != "" {
		t.Fatalf("LeavePluginRailPage 应清空 ActivePluginRailPage，实际=%q", mainWin.ActivePluginRailPage)
	}
}

func TestPopoutFocusAtomicStateConcurrent(t *testing.T) {
	var nilApp *App
	nilApp.SetPopoutWindowFocused("k1", true)
	if nilApp.HasFocusedPopoutAtomic() {
		t.Fatal("nil App 不应报告弹出窗聚焦")
	}

	rt := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	defer rt.Close(time.Second, nil, nil)
	a := App{RT: rt}
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("初始态 HasFocusedPopoutAtomic 应为 false")
	}
	// 幂等重复置位与多窗叠加。
	a.SetPopoutWindowFocused("w1", true)
	a.SetPopoutWindowFocused("w1", true)
	a.SetPopoutWindowFocused("w2", true)
	if !a.HasFocusedPopoutAtomic() {
		t.Fatal("w1/w2 聚焦时应返回 true")
	}
	a.SetPopoutWindowFocused("w1", false)
	if !a.HasFocusedPopoutAtomic() {
		t.Fatal("w2 仍聚焦时应保持返回 true")
	}
	a.SetPopoutWindowFocused("w2", false)
	a.SetPopoutWindowFocused("w2", false)
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("全部弹出窗失焦后应返回 false")
	}

	var wg sync.WaitGroup
	for i := range 8 {
		key := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 100 {
				a.SetPopoutWindowFocused(key, true)
				a.SetPopoutWindowFocused(key, false)
			}
		}()
		go func() {
			defer wg.Done()
			for range 100 {
				_ = a.HasFocusedPopoutAtomic()
			}
		}()
	}
	wg.Wait()
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("并发收尾后全部弹出窗均已清零，应返回 false")
	}
}

func TestUpdateSessionDraftMirrorsPopoutWithoutTakingFocus(t *testing.T) {
	app := &App{CurrentID: "main"}
	app.Composer.Input = "主窗内容"
	window := &SessionPopoutWindow{SessionID: "other"}
	app.SessionWindows = map[string]*SessionPopoutWindow{"other": window}
	composer := window.EnsurePane().EnsureComposer()
	draft := SessionDraft{
		Text:        "后台更新",
		Attachments: []PendingAttachment{{Id: "attachment"}},
		Quotes:      []DraftQuote{{Id: "quote"}},
	}
	app.UpdateSessionDraft("other", draft)
	if composer.Input != draft.Text || !composer.PendingDraftSet || composer.PendingDraft != draft.Text || composer.PendingFocus {
		t.Fatal("定向更新应同步独立窗输入框，不改变焦点")
	}
	if app.ActiveSessionID() != "main" || app.Composer.Input != "主窗内容" || app.Composer.PendingDraftSet {
		t.Fatal("后台更新不得触碰当前会话")
	}
	composer.Attachments[0].Id = "edited"
	composer.Quotes[0].Id = "edited"
	saved := app.SavedSessionDraft("other")
	if saved.Attachments[0].Id != "attachment" || saved.Quotes[0].Id != "quote" || draft.Quotes[0].Id != "quote" {
		t.Fatal("独立窗和草稿快照不得共享切片")
	}
	window.Closing = true
	app.UpdateSessionDraft("other", SessionDraft{Text: "关闭后"})
	if composer.Input != draft.Text || app.SnapshotSessionDraft("other").Text != "关闭后" {
		t.Fatal("关闭中的独立窗不得再参与草稿读写")
	}
}

func TestBlankDraftDoesNotAliasSessionID(t *testing.T) {
	app := &App{}
	app.SelectDraftProject("project")
	app.SaveSessionDraft("", SessionDraft{Text: "空白页"})
	app.SaveSessionDraft("blank:project", SessionDraft{Text: "会话"})
	if app.SavedSessionDraft("").Text != "空白页" || app.SavedSessionDraft("blank:project").Text != "会话" {
		t.Fatal("项目草稿和会话 ID 必须独立寻址")
	}
}

func TestSessionDraftHasContentAndAppLookup(t *testing.T) {
	if (SessionDraft{}).HasContent() {
		t.Fatal("空草稿不应判定为有内容")
	}
	if (SessionDraft{Text: " \t\n "}).HasContent() {
		t.Fatal("仅空白字符的草稿不应判定为有内容")
	}
	if !(SessionDraft{Text: "待发送草稿"}).HasContent() {
		t.Fatal("非空文本草稿应判定为有内容")
	}
	if !(SessionDraft{Attachments: []PendingAttachment{{Name: "notes.md"}}}).HasContent() {
		t.Fatal("仅含附件的草稿应判定为有内容")
	}
	if !(SessionDraft{Quotes: []DraftQuote{{Id: "q-1", Text: "quoted"}}}).HasContent() {
		t.Fatal("仅含引用的草稿应判定为有内容")
	}

	var nilApp *App
	if nilApp.HasSessionDraft("s-1") {
		t.Fatal("nil App 不应报告存在草稿")
	}

	appDraft := SessionDraft{Attachments: []PendingAttachment{{Name: "a.png"}}, Quotes: []DraftQuote{{Id: "q-1"}}}
	a := &App{}
	a.SaveSessionDraft("s-text", SessionDraft{Text: "未发送内容"})
	a.SaveSessionDraft("s-ws", SessionDraft{Text: "   \n\t"})
	a.SaveSessionDraft("s-att", SessionDraft{Attachments: appDraft.Attachments})
	a.SaveSessionDraft("s-quote", SessionDraft{Quotes: appDraft.Quotes})
	a.SaveSessionDraft("", appDraft)
	appDraft.Attachments[0].Name = "changed"
	appDraft.Quotes[0].Id = "changed"
	saved := a.SavedSessionDraft("")
	if saved.Attachments[0].Name != "a.png" || saved.Quotes[0].Id != "q-1" {
		t.Fatal("保存草稿不能共享输入切片")
	}
	saved.Attachments[0].Name = "changed"
	saved.Quotes[0].Id = "changed"
	again := a.SavedSessionDraft("")
	if again.Attachments[0].Name != "a.png" || again.Quotes[0].Id != "q-1" {
		t.Fatal("读取草稿不能暴露内部切片")
	}
	if a.HasSessionDraft("") {
		t.Fatal("空 sessionID 不应报告存在草稿")
	}
	if !a.HasSessionDraft("s-text") || !a.HasSessionDraft("s-att") || !a.HasSessionDraft("s-quote") {
		t.Fatal("已保存的草稿中含文本/附件/引用的会话应返回 true")
	}
	if a.HasSessionDraft("s-ws") {
		t.Fatal("已保存的草稿中仅含空白字符的会话应返回 false")
	}
	if a.SavedSessionDraft("s-ws").Text != "   \n\t" || a.HasSessionDraft("s-missing") {
		t.Fatal("必须保留空白文本并区分不存在的草稿")
	}
	a.SaveSessionDraft("s-text", SessionDraft{})
	if a.HasSessionDraft("s-text") || a.SavedDraftCount() != 4 {
		t.Fatal("清空后应移除对应的存储槽")
	}
}

func TestClearingDraftPreservesPanelSessionPrefs(t *testing.T) {
	a := &App{}
	a.Prefs.PanelSessions = map[string]SavedPanelState{"s-panel": {Width: 360}}
	if a.HasSessionDraft("s-panel") {
		t.Fatal("仅有面板偏好的会话不应显示草稿标记")
	}
	a.SaveSessionDraft("s-panel", SessionDraft{Text: "草稿"})
	a.SaveSessionDraft("s-panel", SessionDraft{})
	if a.HasSessionDraft("s-panel") || a.SavedDraftCount() != 0 || a.Prefs.PanelSessions["s-panel"].Width != 360 {
		t.Fatal("清空草稿后应保留原会话面板偏好")
	}
}

func TestDraftMediaIncludesEveryEditingSurface(t *testing.T) {
	app := &App{CurrentID: "main"}
	window := &SessionPopoutWindow{SessionID: "popout"}
	app.SessionWindows = map[string]*SessionPopoutWindow{"popout": window}
	child := NewChatPane("child", pane.ModeChild)
	app.RegisterVisibleChildPane(child)
	secondary, ok := app.EnsurePanes().OpenSecondary("other")
	if !ok {
		t.Fatal("未能开启副窗格")
	}
	for path, target := range map[string]*ChatPane{"main": app.PrimaryPane(), "other": secondary, "popout": window.EnsurePane(), "child": child} {
		target.EnsureComposer().Attachments = []PendingAttachment{{MediaPath: path}}
	}
	app.SaveSessionDraft("offline", SessionDraft{Attachments: []PendingAttachment{{MediaPath: "saved"}}})
	seen := map[string]bool{}
	app.VisitDraftMediaPaths(func(path string) { seen[path] = true })
	for _, path := range []string{"main", "other", "popout", "child", "saved"} {
		if !seen[path] {
			t.Errorf("媒体回收遗漏了草稿引用：%s", path)
		}
	}
}

func TestWindowPopoutBindingAndStreamSignals(t *testing.T) {
	a := &App{}
	sw := &SessionPopoutWindow{SessionID: "s-pop"}
	var gotID string
	var gotPane *ChatPane
	tt := ui.NewTester(func() {
		a.BindWindowPopout(sw)
		gotID = a.WindowPopoutPaneID()
		gotPane = a.WindowPopoutPane()
		ui.Text("popout")
	}, 200, 120)
	tt.Frame()
	if gotID != pane.PopoutPrefix+"s-pop" || gotPane == nil {
		t.Fatalf("BindWindowPopout 应绑定当前 ui.Context：id=%q pane=%v", gotID, gotPane)
	}
	if a.WindowPopout() != nil {
		t.Fatalf("窗口作用域外 WindowPopout 应返回 nil")
	}

	msg := &ChatMessage{Text: "hello", Thinking: "step1"}
	ss := msg.EnsureStream()
	if ss == nil || ss.Text.Peek() != "hello" || ss.Thinking.Peek() != "step1" || ss.Done.Peek() {
		t.Fatalf("EnsureStream 初始信号值异常")
	}
	msg.Text = "hello world"
	msg.Done = true
	msg.SyncStream(true)
	if ss.Text.Peek() != "hello world" || !ss.Done.Peek() || ss.Progress.Peek() != 1 {
		t.Fatalf("SyncStream 应增量同步流式信号")
	}
}

func TestReduceMotionSnapshotAndWatchContract(t *testing.T) {
	a := &App{Prefs: DefaultPreferences()}
	var watchedVal bool
	var bodyInit bool

	tt := ui.NewTester(func() {
		bodyInit = a.ReduceMotion()
		watched := ui.NewMemo(func() bool { return a.WatchReduceMotion() })
		ui.Effect(func() { watchedVal = watched.Get() })
		ui.Text("rm")
	}, 200, 120)
	tt.Frame()

	if bodyInit {
		t.Fatal("默认系统未开启 ReduceMotion 时构建体快照应为 false")
	}
	if watchedVal {
		t.Fatal("默认系统未开启 ReduceMotion 时 WatchReduceMotion 应为 false")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("视图构建体调用 ReduceMotion 不应产生 Untracked 读取: %v", u)
	}

	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if !watchedVal {
		t.Fatal("系统开启 ReduceMotion 后 WatchReduceMotion 应响应式更新为 true")
	}

	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	tt.Frame()
	if watchedVal {
		t.Fatal("系统关闭 ReduceMotion 后 WatchReduceMotion 应响应式恢复为 false")
	}

	a.Prefs.ReduceMotion = "on"
	if !a.ReduceMotion() || !a.WatchReduceMotion() {
		t.Fatal("显式 ReduceMotion=on 时两套读取器均应返回 true")
	}
	a.Prefs.ReduceMotion = "off"
	if a.ReduceMotion() || a.WatchReduceMotion() {
		t.Fatal("显式 ReduceMotion=off 时两套读取器均应返回 false")
	}
}

func TestDraftQuotesEqualContract(t *testing.T) {
	q1 := DraftQuote{Id: "q-1", Text: "第一段引用", From: "assistant"}
	q2 := DraftQuote{Id: "q-2", Text: "第二段引用", From: "user"}

	var handleA, handleB ui.Element
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			handleA = ui.Box().Key("draft-quote-handle-a")
			handleB = ui.Box().Key("draft-quote-handle-b")
		})
	}, 200, 120)
	tt.Frame()
	if !handleA.Valid() || !handleB.Valid() || handleA == handleB {
		t.Fatalf("应构造两个有效且互不相同的 ui.Element 句柄：valid=(%v,%v) same=%v", handleA.Valid(), handleB.Valid(), handleA == handleB)
	}

	cases := []struct {
		name string
		a, b []DraftQuote
		want bool
	}{
		{name: "双 nil 相等", a: nil, b: nil, want: true},
		{name: "nil 与空切片相等", a: nil, b: []DraftQuote{}, want: true},
		{name: "空切片与 nil 相等", a: []DraftQuote{}, b: nil, want: true},
		{name: "双空切片相等", a: []DraftQuote{}, b: []DraftQuote{}, want: true},
		{name: "长度不同不等", a: []DraftQuote{q1}, b: []DraftQuote{q1, q2}, want: false},
		{name: "顺序不同不等", a: []DraftQuote{q1, q2}, b: []DraftQuote{q2, q1}, want: false},
		{
			name: "仅 Id 不同不等",
			a:    []DraftQuote{q1},
			b:    []DraftQuote{{Id: "q-other", Text: q1.Text, From: q1.From}},
			want: false,
		},
		{
			name: "仅 Text 不同不等",
			a:    []DraftQuote{q1},
			b:    []DraftQuote{{Id: q1.Id, Text: "已修改正文", From: q1.From}},
			want: false,
		},
		{
			name: "仅 From 不同不等",
			a:    []DraftQuote{q1},
			b:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: "user"}},
			want: false,
		},
		{name: "多元素完全相等", a: []DraftQuote{q1, q2}, b: []DraftQuote{q1, q2}, want: true},
		{
			name: "忽略瞬态 PendingInsert 字段差异",
			a:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From, PendingInsert: true}},
			b:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From, PendingInsert: false}},
			want: true,
		},
		{
			name: "忽略瞬态 Handle 字段差异（两不同非空元素）",
			a:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From, Handle: handleA}},
			b:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From, Handle: handleB}},
			want: true,
		},
		{
			name: "忽略瞬态 Handle 与 PendingInsert 同时不同",
			a:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From, Handle: handleA, PendingInsert: true}},
			b:    []DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From}},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DraftQuotesEqual(tc.a, tc.b); got != tc.want {
				t.Fatalf("DraftQuotesEqual(%+v, %+v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestWorkspaceCacheBranchLoadingAndGitProbeLifecycle(t *testing.T) {
	var nilApp *App
	if nilApp.BranchLoadingFor("/tmp/repo") || nilApp.BeginGitStatusProbe("/tmp/repo", true) != 0 || nilApp.AbandonGitStatusProbe("/tmp/repo", 1) {
		t.Fatal("nil App 的工作区缓存辅助方法必须安全返回零值")
	}

	var a App
	if a.BranchLoadingFor("") || a.BranchLoadingFor("   ") || a.BranchLoadingFor("/tmp/missing") {
		t.Fatal("空目录或未缓存目录的 BranchLoadingFor 应返回 false")
	}
	if a.Workspace.WorkspaceCache != nil {
		t.Fatal("只读 BranchLoadingFor 不得分配 WorkspaceCache")
	}
	if a.BeginGitStatusProbe("  ", true) != 0 || a.AbandonGitStatusProbe("/tmp/missing", 1) {
		t.Fatal("空目录或不存在缓存条目不应推进代际或报告清除忙碌态")
	}

	const dir = "/tmp/repo-probe"
	gen1 := a.BeginGitStatusProbe(dir, false)
	if gen1 != 1 || a.GitStatusBusyFor(dir) {
		t.Fatalf("markBusy=false 应推进代际且保持非忙碌：gen=%d busy=%v", gen1, a.GitStatusBusyFor(dir))
	}
	if a.AbandonGitStatusProbe(dir, 0) {
		t.Fatal("非法 gen<=0 不得清除忙碌态")
	}
	if a.AbandonGitStatusProbe(dir, gen1) {
		t.Fatal("原本非忙碌时 AbandonGitStatusProbe 应返回 false")
	}

	gen2 := a.BeginGitStatusProbe(dir, true)
	if gen2 != 2 || !a.GitStatusBusyFor(dir) {
		t.Fatalf("markBusy=true 应推进代际并置位忙碌：gen=%d busy=%v", gen2, a.GitStatusBusyFor(dir))
	}
	if a.AbandonGitStatusProbe(dir, gen1) || !a.GitStatusBusyFor(dir) {
		t.Fatal("过期代际 AbandonGitStatusProbe 不得清除较新探测的忙碌态")
	}

	gen3 := a.BeginGitStatusProbe(dir, false)
	if gen3 != 3 || !a.GitStatusBusyFor(dir) {
		t.Fatalf("markBusy=false 覆盖在途刷新时应保留已有忙碌态：gen=%d busy=%v", gen3, a.GitStatusBusyFor(dir))
	}
	if !a.AbandonGitStatusProbe(dir, gen3) || a.GitStatusBusyFor(dir) {
		t.Fatal("匹配当前代际的 AbandonGitStatusProbe 应清除忙碌态并返回 true")
	}
	if a.AbandonGitStatusProbe(dir, gen3) {
		t.Fatal("重复 AbandonGitStatusProbe 应幂等返回 false")
	}

	e := a.WorkspaceCacheEntryFor(dir)
	e.BranchLoading = true
	if !a.BranchLoadingFor(" " + dir + " ") {
		t.Fatal("BranchLoadingFor 应按归一化目录返回 true")
	}
}
