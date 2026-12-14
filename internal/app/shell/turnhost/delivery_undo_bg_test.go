package turnhost

import (
	"context"
	"testing"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/session"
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

	RunProjectScript(a, "s-1", "proj-1", dir, "test")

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
