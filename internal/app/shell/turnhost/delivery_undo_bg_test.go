package turnhost

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	corescripts "plume/internal/core/workspace/project/scripts"
)

func TestHasActiveBackgroundWorkForUndoDetectsRunningScriptAndSameCWD(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s-1", CWD: dir},
			{ID: "s-2", CWD: dir},
		},
		AgentRuntime: state.AgentRuntimeState{
			RunningScripts: map[string]*envview.RunningScriptInfo{
				"s-2": {ScriptID: "dev", Name: "dev", JobID: "tab-1"},
			},
		},
	}
	if !hasActiveBackgroundWorkForUndo(a, "s-1", dir) {
		t.Fatal("同目录下其他会话运行项目托管脚本时应判定存在写冲突风险")
	}
	if !hasActiveBackgroundWorkForUndo(a, "s-2", t.TempDir()) {
		t.Fatal("当前会话自身运行项目托管脚本时应判定存在写冲突风险")
	}
	cwds := RunningCWDs(a, "s-1")
	if !filechanges.HasOverlappingRunningSession(dir, cwds) {
		t.Fatalf("RunningCWDs 应包含运行中项目脚本的工作目录，实际=%v", cwds)
	}

	delete(a.AgentRuntime.RunningScripts, "s-2")
	if hasActiveBackgroundWorkForUndo(a, "s-1", dir) {
		t.Fatal("停止托管脚本后不应再拦截交付撤销")
	}
}

type stubScriptTermExec struct {
	stopped []string
	started []string
}

func (s *stubScriptTermExec) Run(_ context.Context, opts bgjobs.TerminalRunOptions) (bgjobs.TerminalRunResult, error) {
	s.started = append(s.started, opts.Title)
	return bgjobs.TerminalRunResult{TabID: "tab-new"}, nil
}
func (s *stubScriptTermExec) Reveal(string, string)     {}
func (s *stubScriptTermExec) CloseByTag(string, string) {}
func (s *stubScriptTermExec) StopTabImmediate(sessionID, tabID string) error {
	s.stopped = append(s.stopped, sessionID+":"+tabID)
	return nil
}
func (s *stubScriptTermExec) RunFromUIWithExit(_ context.Context, opts bgjobs.TerminalRunOptions, _ func(string, int)) (bgjobs.TerminalRunResult, error) {
	s.started = append(s.started, opts.Title)
	return bgjobs.TerminalRunResult{TabID: "tab-" + opts.Title}, nil
}

func TestRunProjectScriptStopsPreviousRunningScriptBeforeLaunchingNext(t *testing.T) {
	dir := t.TempDir()
	store := corescripts.NewStore(dir)
	if err := store.SetForProject("proj-1", []corescripts.ProjectScript{
		{ID: "dev", Name: "dev", Command: "echo dev"},
		{ID: "test", Name: "test", Command: "echo test"},
	}, ""); err != nil {
		t.Fatal(err)
	}
	execStub := &stubScriptTermExec{}
	a := &state.App{
		Sessions: []session.Summary{{ID: "s-1", ProjectID: "proj-1", CWD: dir}},
		AgentRuntime: state.AgentRuntimeState{
			RunningScripts: map[string]*envview.RunningScriptInfo{
				"s-1": {ScriptID: "dev", Name: "dev", JobID: "tab-old-dev"},
			},
		},
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{
				Scripts:  store,
				TermExec: execStub,
			},
		},
	}

	RunProjectScript(a, nil, "s-1", "proj-1", dir, "test")

	if len(execStub.stopped) != 1 || execStub.stopped[0] != "s-1:tab-old-dev" {
		t.Fatalf("切换新脚本前必须先停止旧运行中脚本，stopped=%v", execStub.stopped)
	}
	if len(execStub.started) != 1 || execStub.started[0] != "test" {
		t.Fatalf("应启动新选中的 test 脚本，started=%v", execStub.started)
	}
	cur := a.AgentRuntime.RunningScripts["s-1"]
	if cur == nil || cur.ScriptID != "test" || cur.JobID != "tab-test" {
		t.Fatalf("RunningScripts 应更新为新脚本信息，actual=%+v", cur)
	}
}

func TestRefreshWorkspaceAfterDiskChangeForwardsPopoutSyncCallback(t *testing.T) {
	repoA := t.TempDir()
	a := &state.App{CurrentID: "s-cur"}

	// SyncPopoutPanelsForCWD 为 nil 时必须安全返回、不 panic。
	RefreshWorkspaceAfterDiskChange(a, &Host{}, repoA, "")

	var gotScopes []string
	h := &Host{WorkspaceOps: WorkspaceOps{
		SyncPopoutPanelsForCWD: func(cleanScope string) {
			gotScopes = append(gotScopes, cleanScope)
		},
	}}
	RefreshWorkspaceAfterDiskChange(a, h, repoA, "")

	if len(gotScopes) != 1 || gotScopes[0] != canonicalWorkspaceDir(repoA) {
		t.Fatalf("磁盘变更刷新应将规范化工作区路径透传给 SyncPopoutPanelsForCWD，got=%v want=%q", gotScopes, canonicalWorkspaceDir(repoA))
	}
}

func TestPersistSessionChatWorkspaceOnTouchM033(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 1. 正常散聊非空临时工作区：经 SetChatWorkspaceIfEmpty 持久化并经 ApplyPersistedChatWorkspace 通知侧栏与面板。
	// 因为 ValidateChatWorkspaceRoot 禁止聊天工作区根目录与 dataDir 重叠，所以使用独立的 t.TempDir()。
	chatRoot := t.TempDir()
	loose, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Loose Chat"})
	if err != nil {
		t.Fatal(err)
	}
	chatDir, err := workspace.ChatWorkspaceDir(chatRoot, dataDir, loose.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chatDir, "out.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	doneCh := make(chan struct{}, 4)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir: dataDir,
		Store:   store,
		Dispatch: func(fn func()) {
			fn()
			select {
			case doneCh <- struct{}{}:
			default:
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:       rt,
		DataDir:  dataDir,
		Prefs:    state.Preferences{ChatWorkspaceRoot: chatRoot},
		Sessions: []session.Summary{loose},
	}
	sidebarBefore := a.Signals.Signal(kit.DomainSidebar).Peek()
	panelBefore := a.Signals.Signal(kit.DomainPanel).Peek()

	persistSessionChatWorkspaceOnTouch(a, loose.ID, chatDir)
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待散聊工作区持久化回流超时")
	}
	rt.FlushDB()

	gotSum, ok := a.FindSession(loose.ID)
	if !ok || gotSum.CWD != chatDir {
		t.Fatalf("成功落库后应通过 ApplyPersistedChatWorkspace 更新 CWD: got=%+v want=%q", gotSum, chatDir)
	}
	if a.Signals.Signal(kit.DomainSidebar).Peek() == sidebarBefore || a.Signals.Signal(kit.DomainPanel).Peek() == panelBefore {
		t.Fatal("成功更新散聊 CWD 后应通知 DomainSidebar 与 DomainPanel")
	}
	if persisted, err := store.Get(ctx, loose.ID); err != nil || persisted.CWD != chatDir {
		t.Fatalf("SQLite 应持久化 CWD=%q，got=%+v err=%v", chatDir, persisted, err)
	}

	// 2. 数据库中已被移入项目（条件不成立）：绝不向 UI 写入虚假 CWD，也不误发刷新通知。
	moved, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Moved Concurrently"})
	if err != nil {
		t.Fatal(err)
	}
	movedChatDir, err := workspace.ChatWorkspaceDir(chatRoot, dataDir, moved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(movedChatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movedChatDir, "a.txt"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveToProject(ctx, moved.ID, "proj-1", filepath.Join(dataDir, "proj-1")); err != nil {
		t.Fatal(err)
	}
	a.InsertSessionSummary(moved, 0)
	sbBefore2 := a.Signals.Signal(kit.DomainSidebar).Peek()
	persistSessionChatWorkspaceOnTouch(a, moved.ID, movedChatDir)
	rt.WaitTurns()
	rt.FlushDB()
	if cur, ok := a.FindSession(moved.ID); !ok || cur.CWD != "" {
		t.Fatalf("条件更新被拒时不得发布虚假 CWD: %+v", cur)
	}
	if a.Signals.Signal(kit.DomainSidebar).Peek() != sbBefore2 {
		t.Fatal("未发生实际持久化更新时不得误发侧栏刷新")
	}

	// 3. ReadDir 失败（目标路径是普通文件而非目录）：上报错误提示且绝不发布虚假 CWD。
	badSess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Bad Dir"})
	if err != nil {
		t.Fatal(err)
	}
	badFile, err := workspace.ChatWorkspaceDir(chatRoot, dataDir, badSess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(badFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badFile, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.InsertSessionSummary(badSess, 0)
	toastsBefore := len(a.PendingToasts)
	persistSessionChatWorkspaceOnTouch(a, badSess.ID, badFile)
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待 ReadDir 错误回流超时")
	}
	if cur, _ := a.FindSession(badSess.ID); cur.CWD != "" {
		t.Fatalf("ReadDir 失败不得发布虚假 CWD: %+v", cur)
	}
	if len(a.PendingToasts) <= toastsBefore {
		t.Fatal("ReadDir 真实错误应上报错误 Toast")
	}
}
