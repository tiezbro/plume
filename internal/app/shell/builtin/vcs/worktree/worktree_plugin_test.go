// worktree_plugin_test.go 测试 plume.worktree 内置插件的生命周期、Bus 回调、设置页交互、工作树签菜单与 Diff 评论发送。
package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func initPluginTestRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "init")
	return dir
}

func TestPlugin_PrepareAndSendDiffComments(t *testing.T) {
	repo := initPluginTestRepo(t)
	dataDir := t.TempDir()

	var (
		mu          sync.Mutex
		initCalled  bool
		initReq     corescripts.WorktreeInitRequest
		mainFocused int
		submitted   []string
	)

	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "sess12345678",
		Projects:  []project.Project{{ID: "p1", Name: "Demo", Path: repo}},
		Sessions:  []session.Summary{{ID: "sess12345678", ProjectID: "p1", CWD: repo}},
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) { fn() },
		}),
		Host: state.HostBridgeState{
			FocusMainWindow: func() { mainFocused++ },
		},
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })

	initDone := make(chan struct{}, 1)
	pl := New(a, &Host{
		RunWorktreeInit: func(_ context.Context, req corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
			mu.Lock()
			initCalled = true
			initReq = req
			mu.Unlock()
			select {
			case initDone <- struct{}{}:
			default:
			}
			return corescripts.WorktreeInitOutcome{}, nil
		},
		SubmitComposer: func(raw string, _ bool, _ func(string)) {
			submitted = append(submitted, raw)
		},
	})
	if err := pl.Activate(nil); err != nil {
		t.Fatal(err)
	}
	pl.SetWorktreePickForProject("p1", true)

	// 1. 首条发送前建树：应消费并复位内存开关、创建工作树、更新会话 CWD、触发 Host.RunWorktreeInit。
	newCWD, err := pl.PrepareSessionWorktreeBeforeSend(t.Context(), "sess12345678", "p1", repo)
	if err != nil || newCWD == "" || newCWD == repo {
		t.Fatalf("应创建隔离工作树并返回新 CWD：cwd=%q err=%v", newCWD, err)
	}
	if pl.WorktreePickForProject("p1") {
		t.Fatal("首条发送消费后工作树开关应自动复位为关闭")
	}
	if a.Sessions[0].CWD != newCWD {
		t.Fatalf("会话摘要 CWD 应已同步为新工作树：got=%q want=%q", a.Sessions[0].CWD, newCWD)
	}
	select {
	case <-initDone:
	case <-time.After(3 * time.Second):
	}
	mu.Lock()
	if !initCalled || initReq.WorktreePath != newCWD {
		t.Fatalf("建树后应联动 RunWorktreeInit 驱动 SetupBar：called=%v req=%+v", initCalled, initReq)
	}
	mu.Unlock()

	// 2. 侧栏热路径 Mark 应命中并返回分支名。
	br, detached, conflict, ok := pl.SessionWorktreeMark("sess12345678")
	if !ok || !strings.HasPrefix(br, wt.BranchPrefix) || detached || conflict {
		t.Fatalf("SessionWorktreeMark 状态异常：br=%q detached=%v conflict=%v ok=%v", br, detached, conflict, ok)
	}

	// 3. 修改文件后删除警告应列出未提交文件。
	if err := os.WriteFile(filepath.Join(newCWD, "dirty.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	uncommitted, _, warnBranch, warnOK := pl.WorktreeDeleteWarning("sess12345678")
	if !warnOK || len(uncommitted) == 0 || warnBranch != br {
		t.Fatalf("WorktreeDeleteWarning 应返回未提交文件：ok=%v files=%v br=%q", warnOK, uncommitted, warnBranch)
	}

	// 4. SendDiffCommentsToAgent：空框直发 + 弹出窗转主窗。
	pl.SendDiffCommentsToAgent("sess12345678", "(1) `a.txt:1`\n改一下", true)
	if mainFocused != 1 || len(submitted) != 1 || !strings.Contains(submitted[0], "a.txt:1") {
		t.Fatalf("空框+弹出窗应聚焦主窗并直发：focused=%d submitted=%v", mainFocused, submitted)
	}

	// 5. 输入框有草稿时应追加而不直发。
	a.Composer.Input = "已有草稿"
	pl.SendDiffCommentsToAgent("sess12345678", "(1) `b.txt:2`\n补充建议", false)
	if len(submitted) != 1 || !strings.Contains(a.Composer.Input, "已有草稿") || !strings.Contains(a.Composer.Input, "b.txt:2") {
		t.Fatalf("有草稿时应追加到输入框：input=%q submitted=%v", a.Composer.Input, submitted)
	}

	// 6. 订阅删除事件应强制删树与分支。
	pl.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventSessionDeleted, SessionID: "sess12345678", Deleted: true})
	deadline := time.After(5 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, _, _, exists := pl.SessionWorktreeMark("sess12345678"); !exists {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("删除会话事件后工作树标记未及时清理")
		}
	}
	if _, err := os.Stat(newCWD); err == nil {
		t.Fatal("删除会话事件后工作树目录应已强制移除")
	}
}

func assertCleanWorktreeSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestPlugin_ComposerBarSettingsAndModals(t *testing.T) {
	uiQ := make(chan func(), 64)
	drainUI := func() {
		for {
			select {
			case fn := <-uiQ:
				fn()
			default:
				return
			}
		}
	}
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "s-err",
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				select {
				case uiQ <- fn:
				default:
				}
			},
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	pl := New(a, nil)
	if err := pl.Activate(nil); err != nil {
		t.Fatal(err)
	}
	errRec := wt.SessionRecord{
		Project: "p1",
		CWD:     "/tmp/demo",
		Error:   "fatal: invalid reference: broken-branch",
	}
	_ = pl.engine.Store().PutSession("s-err", errRec)
	pl.setRecordSnapshot("s-err", errRec, nil)

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		pl.BuildWorktreeComposerBar("s-err")
	}, 640, 480)
	drainUI()
	tester.Frame()

	// 点击建树失败琥珀图标按钮应展开轻量 Popover 并展示说明与完整 git 原话。
	if err := tester.Click(locales.WtFailedTitle()); err != nil {
		t.Fatalf("应展示建树失败常驻琥珀图标按钮：%v (texts=%v)", err, tester.Texts())
	}
	drainUI()
	tester.Frame()
	failTexts := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(failTexts, locales.WtFailedDetail()) || !strings.Contains(failTexts, "invalid reference: broken-branch") {
		t.Fatalf("失败详情 Popover 应展示说明与完整 git 原话，实际=%v", tester.Texts())
	}
	assertCleanWorktreeSignals(t, tester)

	// 验证工作树签（↑↓ 距离标）与菜单状态摘要、禁用原因、冲突区块与底部归档结果。
	// 占位 s-1 正在探测中，避免异步后台对虚构路径 /tmp/wt-1 覆盖预置 UI 探测快照。
	pl.probing.Store("s-1", struct{}{})
	defer pl.probing.Delete("s-1")
	wtRec := wt.SessionRecord{Project: "p1", Root: "/tmp/wt-1", CWD: "/tmp/wt-1", Branch: "plume/session-11112222", Base: "main"}
	_ = pl.engine.Store().PutSession("s-1", wtRec)
	pl.setRecordSnapshot("s-1", wtRec, &wt.ProbeStatus{
		Exists:        true,
		Dirty:         true,
		Uncommitted:   []string{"x.go"},
		UnmergedCount: 2,
		BehindCount:   1,
	})
	chipTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		pl.BuildWorktreeComposerBar("s-1")
	}, 640, 480)
	drainUI()
	chipTester.Frame()
	chipJoined := strings.Join(chipTester.Texts(), "\n")
	if !strings.Contains(chipJoined, "plume/session-11112222") || !strings.Contains(chipJoined, "↑2") || !strings.Contains(chipJoined, "↓1") {
		t.Fatalf("工作树签应展示完整分支名与 ↑2 ↓1 距离标，实际=%v", chipTester.Texts())
	}
	if err := chipTester.Click("plume/session-11112222"); err != nil {
		t.Fatalf("点击工作树签打开菜单失败：%v", err)
	}
	drainUI()
	chipTester.Frame()
	menuJoined := strings.Join(chipTester.Texts(), "\n")
	if !strings.Contains(menuJoined, locales.WtStatusCutFrom("main")) || !strings.Contains(menuJoined, locales.WtWhyUncommitted(1)) {
		t.Fatalf("工作树菜单应展示状态摘要与禁用原因，实际=%v", chipTester.Texts())
	}

	// 冲突态菜单：显示冲突文件点名（4 个 + 还有 1 个）、解决/放弃项，并隐藏同步项；且底部可展示合并结果与归档项。
	pl.setRecordSnapshot("s-1", wtRec, &wt.ProbeStatus{
		Exists:        true,
		Conflicted:    true,
		ConflictFiles: []string{"a.go", "b.go", "c.go", "d.go", "e.go"},
		UnmergedCount: 2,
		BehindCount:   1,
	})
	pl.composer.menuNote = &composerMenuNote{
		sessionID: "s-1",
		tone:      "ok",
		text:      locales.WtNoteMerged(2, "main"),
		archive:   true,
	}
	pl.notifyMenuUI()
	drainUI()
	chipTester.Frame()
	conflictJoined := strings.Join(chipTester.Texts(), "\n")
	if !strings.Contains(conflictJoined, locales.WtMenuConflicts("main")) || !strings.Contains(conflictJoined, locales.WtMenuMoreFiles(1)) {
		t.Fatalf("冲突态菜单应展示冲突标题与 4+N 文件列表，实际=%v", chipTester.Texts())
	}
	if strings.Contains(conflictJoined, locales.WtMenuSyncFromBase("main")) {
		t.Fatalf("冲突态菜单应隐藏「从基分支同步」，实际=%v", chipTester.Texts())
	}
	if !strings.Contains(conflictJoined, locales.WtMenuArchive()) {
		t.Fatalf("合并结果底部应附带「归档这个对话」，实际=%v", chipTester.Texts())
	}
	assertCleanWorktreeSignals(t, chipTester)

	// 验证设置页与删除确认浮层（写入 sessions.json 走真实 ListManaged 路径）。
	managed := []wt.ManagedWorktree{{
		SessionID: "s-1",
		Record:    wtRec,
		Probe:     wt.ProbeStatus{Exists: true, Dirty: true, Uncommitted: []string{"x.go"}, UnmergedCount: 2},
	}}
	pl.managed.Store(&managed)
	pl.settings.initialized = true
	pl.settings.keepDraft = "15"

	setTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		m := locales.In(ui.Current().Locale())
		pl.BuildSettingsBody(m)
		pl.BuildSettingsOverlays(m)
	}, 720, 680)
	drainUI()
	setTester.Frame()
	if err := setTester.Click(locales.WtSettingsDeleteConfirmTitle()); err != nil {
		t.Fatalf("设置页列表应渲染删除按钮：%v (texts=%v)", err, setTester.Texts())
	}
	drainUI()
	setTester.Frame()
	if !pl.HasSettingsOverlay() {
		t.Fatal("点击删除按钮后 HasSettingsOverlay 应为 true")
	}
	joined := strings.Join(setTester.Texts(), "\n")
	if !strings.Contains(joined, "plume/session-11112222") {
		t.Fatalf("删除确认弹窗应展示分支名，实际=%s", joined)
	}
	assertCleanWorktreeSignals(t, setTester)
}

func TestPlugin_ConcurrentLifecycleZeroRace(t *testing.T) {
	repo := initPluginTestRepo(t)
	uiQueue := make(chan func(), 256)
	stopUI := make(chan struct{})
	uiDone := make(chan struct{})

	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "s-race-1",
		Projects:  []project.Project{{ID: "p1", Name: "Demo", Path: repo}},
		Sessions:  []session.Summary{{ID: "s-race-1", ProjectID: "p1", CWD: repo}},
		Views:     map[string]*state.SessionView{},
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				select {
				case uiQueue <- fn:
				case <-stopUI:
				}
			},
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })

	pl := New(a, nil)

	// 模拟真实 UI 主线程：串行排空 Update 队列并持续写入内存开关/Views/Projects/Sessions/CurrentID。
	go func() {
		defer close(uiDone)
		for i := 0; ; i++ {
			select {
			case <-stopUI:
				return
			case fn := <-uiQueue:
				fn()
			default:
				pl.SetWorktreePickForProject("p1", i%2 == 0)
				pl.SetWorktreePickForProject("p-other", i%3 == 0)
				a.CurrentID = "s-race-1"
				if i%2 == 0 {
					a.Views["s-race-1"] = &state.SessionView{Cancel: func() {}}
				} else {
					delete(a.Views, "s-race-1")
				}
				a.Projects = []project.Project{{ID: "p1", Name: "Demo", Path: repo}}
				a.Sessions = []session.Summary{{ID: "s-race-1", ProjectID: "p1", CWD: repo}}
				select {
				case fn := <-uiQueue:
					fn()
				case <-stopUI:
					return
				case <-time.After(time.Millisecond):
				}
			}
		}
	}()

	actDone := make(chan error, 1)
	uiQueue <- func() {
		actDone <- pl.Activate(nil)
	}
	if err := <-actDone; err != nil {
		close(stopUI)
		<-uiDone
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 6 {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			sid := "s-bg-" + string(rune('a'+idx))
			_, _ = pl.PrepareSessionWorktreeBeforeSend(t.Context(), sid, "p-other", repo)
			_, _ = pl.RestoreSessionWorktreeIfNeeded(t.Context(), sid)
			_ = pl.isSessionRunningAsync(context.Background(), "s-race-1")
		}()
	}
	wg.Wait()

	// 也验证 UI 线程触发 runManualClean / OnSessionEvent 启后台协程时与主线程并发修改 0 竞态。
	uiTriggerDone := make(chan struct{})
	uiQueue <- func() {
		pl.runManualClean()
		pl.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventSessionArchived, SessionID: "s-race-1", Archived: true})
		close(uiTriggerDone)
	}
	<-uiTriggerDone

	close(stopUI)
	<-uiDone
	_ = pl.Deactivate(context.Background())
}

func TestPlugin_RunAbortSyncBlockedWhileRunning(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "s-run",
		Views: map[string]*state.SessionView{
			"s-run": {Cancel: func() {}},
		},
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) { fn() },
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	pl := New(a, nil)
	if err := pl.Activate(nil); err != nil {
		t.Fatal(err)
	}
	pl.runAbortSync("s-run")
	if pl.isComposerBusy("s-run") {
		t.Fatal("会话运行中时 runAbortSync 必须拦截且不得进入 busy 状态")
	}
	if len(a.PendingToasts) == 0 || a.PendingToasts[len(a.PendingToasts)-1].Title != locales.WtChipRunningDisabled() {
		t.Fatalf("会话运行中时 runAbortSync 应弹运行中禁用提示，got=%+v", a.PendingToasts)
	}
}

func TestPlugin_ComposerBarPerSessionMenuHandleIsolation(t *testing.T) {
	uiQ := make(chan func(), 64)
	drainUI := func() {
		for {
			select {
			case fn := <-uiQ:
				fn()
			default:
				return
			}
		}
	}
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "s-left",
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				select {
				case uiQ <- fn:
				default:
				}
			},
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	pl := New(a, nil)
	if err := pl.Activate(nil); err != nil {
		t.Fatal(err)
	}
	pl.setRecordSnapshot("s-left", wt.SessionRecord{
		Project: "p1", Root: "/tmp/wt-left", CWD: "/tmp/wt-left", Branch: "plume/left-branch", Base: "main",
	}, &wt.ProbeStatus{Exists: true})
	pl.setRecordSnapshot("s-right", wt.SessionRecord{
		Project: "p1", Root: "/tmp/wt-right", CWD: "/tmp/wt-right", Branch: "plume/right-branch", Base: "main",
	}, &wt.ProbeStatus{Exists: true})

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	leftPane := state.NewChatPane("primary", state.ModeFull)
	leftPane.SessionID = "s-left"
	rightPane := state.NewChatPane("secondary", state.ModeFull)
	rightPane.SessionID = "s-right"

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Row().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
			a.MainWindow().RenderPane = leftPane
			pl.BuildWorktreeComposerBar("s-left")
			a.MainWindow().RenderPane = rightPane
			pl.BuildWorktreeComposerBar("s-right")
			a.MainWindow().RenderPane = nil
		})
	}, 800, 320)
	drainUI()
	tester.Frame()

	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, "left-branch") || !strings.Contains(joined, "right-branch") {
		t.Fatalf("双分屏应各自展示对应会话分支签，实际=%v", tester.Texts())
	}

	hLeft := pl.composer.menuAnchors["primary:s-left"]
	hRight := pl.composer.menuAnchors["secondary:s-right"]
	if hLeft == nil || hRight == nil || hLeft == hRight {
		t.Fatalf("不同分屏/会话的工作树签必须绑定独立 menuAnchor 句柄：left=%p right=%p", hLeft, hRight)
	}

	if err := tester.Click("plume/left-branch"); err != nil {
		t.Fatalf("点击左屏分支签失败：%v", err)
	}
	drainUI()
	tester.Frame()
	openSID := pl.composer.menuSessionID
	openSlot := pl.composer.menuSlotKey
	if openSID != "s-left" || openSlot != "primary:s-left" {
		t.Fatalf("菜单应仅绑定左屏槽位，got sid=%q slot=%q", openSID, openSlot)
	}
	assertCleanWorktreeSignals(t, tester)
}

func TestPlugin_SendDiffCommentsUsesApplyComposerDraft(t *testing.T) {
	type draftCall struct {
		sid    string
		text   string
		append bool
		attach []string
	}
	var calls []draftCall
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "s-main",
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) { fn() },
		}),
	}
	a.Composer.Input = "主屏草稿"
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })

	pl := New(a, &Host{
		ApplyComposerDraft: func(sessionID, text string, appendMode bool, attachPaths []string) {
			calls = append(calls, draftCall{sid: sessionID, text: text, append: appendMode, attach: attachPaths})
		},
		SubmitComposer: func(string, bool, func(string)) {
			t.Fatal("非焦点会话或已有草稿时不应错误直发主屏 SubmitComposer")
		},
	})
	if err := pl.Activate(nil); err != nil {
		t.Fatal(err)
	}

	// 1. 当前会话已有草稿时应走 ApplyComposerDraft(appendMode=true)。
	pl.SendDiffCommentsToAgent("s-main", "(1) `a.go:3`\n检查空指针", false)
	// 2. 非焦点目标会话 s-secondary 应走 ApplyComposerDraft("s-secondary", ..., true, nil) 且不污染主屏 Input。
	pl.SendDiffCommentsToAgent("s-secondary", "(1) `b.go:9`\n补充边界测试", false)

	if len(calls) != 2 {
		t.Fatalf("期望 2 次 ApplyComposerDraft 调用，实际=%+v", calls)
	}
	if calls[0].sid != "s-main" || !calls[0].append || !strings.Contains(calls[0].text, "a.go:3") {
		t.Fatalf("第 1 次调用参数异常：%+v", calls[0])
	}
	if calls[1].sid != "s-secondary" || !calls[1].append || !strings.Contains(calls[1].text, "b.go:9") {
		t.Fatalf("第 2 次调用参数异常：%+v", calls[1])
	}
	if a.Composer.Input != "主屏草稿" {
		t.Fatalf("走 ApplyComposerDraft 时不应直接篡改主屏 a.Composer.Input，实际=%q", a.Composer.Input)
	}
}
