package turnctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	wt "plume/internal/core/workspace/gitutil/worktree"
)

func TestTurnChatWorkspacePreparePersistAndEmptyCleanup(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	chatRoot := filepath.Join(base, "workspaces")
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	defer func() { _ = store.Close() }()

	// 1. 纯问答散聊：prepare 惰性赋路径不建目录；即使被空物化，回合结束也静默清理且不落库 CWD。
	s1, err := store.CreateInProject(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	a := &state.App{
		DataDir:  dataDir,
		Prefs:    state.Preferences{ChatWorkspaceRoot: chatRoot},
		Sessions: []session.Summary{s1},
	}
	scope1 := workspace.Scope{DataDir: dataDir}
	snap1 := captureTurnChatWorkspaceSnap(a, s1.ID, "", scope1)
	prepareTurnChatWorkspace(&scope1, s1.ID, snap1)
	if !scope1.ChatWorkspace || !workspace.IsChatWorkspacePath(chatRoot, dataDir, scope1.CWD) {
		t.Fatalf("无项目散聊应自动绑定惰性聊天工作区：%+v", scope1)
	}
	if _, err := os.Stat(scope1.CWD); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prepare 阶段绝不应提前创建空目录：%v", err)
	}
	// 模拟外部引擎/命令建了空目录但未产出文件：finalize 必须静默回收。
	if err := workspace.EnsureScopeWorkspace(scope1); err != nil {
		t.Fatal(err)
	}
	if persisted, err := finalizeTurnChatWorkspace(store, s1.ID, scope1, snap1); err != nil || persisted != "" {
		t.Fatalf("空目录回合不应持久化 CWD，got=%q err=%v", persisted, err)
	}
	if _, err := os.Stat(scope1.CWD); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("空目录回合结束后应回收空目录，err=%v", err)
	}

	// 2. 写代码散聊：物化并生成文件后，finalize 原子持久化 session.CWD 并经 sessionops 更新内存摘要。
	s2, err := store.CreateInProject(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.InsertSessionSummary(s2, len(a.Sessions))
	scope2 := workspace.Scope{DataDir: dataDir}
	snap2 := captureTurnChatWorkspaceSnap(a, s2.ID, "", scope2)
	prepareTurnChatWorkspace(&scope2, s2.ID, snap2)
	if err := workspace.EnsureScopeWorkspace(scope2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scope2.CWD, "fibonacci.py"), []byte("print(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	persisted, err := finalizeTurnChatWorkspace(store, s2.ID, scope2, snap2)
	if err != nil || persisted != scope2.CWD {
		t.Fatalf("有产出的聊天工作区应持久化 CWD：got=%q want=%q err=%v", persisted, scope2.CWD, err)
	}
	if !sessionops.ApplyPersistedChatWorkspace(a, s2.ID, persisted) {
		t.Fatal("ApplyPersistedChatWorkspace 应更新空 CWD 的无项目会话")
	}
	gotDB, err := store.Get(context.Background(), s2.ID)
	if err != nil || gotDB.CWD != scope2.CWD {
		t.Fatalf("数据库应保存聊天工作区 CWD：got=%+v err=%v", gotDB, err)
	}
	if gotMem, ok := a.FindSession(s2.ID); !ok || gotMem.CWD != scope2.CWD {
		t.Fatalf("内存会话摘要应同步聊天工作区 CWD：got=%+v ok=%v", gotMem, ok)
	}

	// 3. 绑定项目的会话不受影响。
	projDir := filepath.Join(base, "real-proj")
	scope3 := workspace.Scope{CWD: projDir, DataDir: dataDir}
	snap3 := captureTurnChatWorkspaceSnap(a, "", "proj-1", scope3)
	prepareTurnChatWorkspace(&scope3, "sess-proj", snap3)
	if scope3.ChatWorkspace || scope3.CWD != projDir {
		t.Fatalf("已绑定项目的会话不得被覆写为聊天工作区：%+v", scope3)
	}
}

func TestU06ChatWorkspaceConditionalPersistAndWorktreeStaleReject(t *testing.T) {
	ctx := context.Background()

	t.Run("chat_workspace_rejects_moved_existing_deleted_write_err_and_inspect_err", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		chatRoot := filepath.Join(base, "workspaces")
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		a := &state.App{DataDir: dataDir, Prefs: state.Preferences{ChatWorkspaceRoot: chatRoot}}

		// 1. 回合执行期间会话被移入项目：SetChatWorkspaceIfEmpty 条件拒绝，不覆盖项目归属与目录。
		sMoved, err := store.CreateInProject(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(sMoved, 0)
		scopeMoved := workspace.Scope{DataDir: dataDir}
		snapMoved := captureTurnChatWorkspaceSnap(a, sMoved.ID, "", scopeMoved)
		prepareTurnChatWorkspace(&scopeMoved, sMoved.ID, snapMoved)
		if err := workspace.EnsureScopeWorkspace(scopeMoved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scopeMoved.CWD, "a.txt"), []byte("hi"), 0o644); err != nil {
			t.Fatal(err)
		}
		projDir := filepath.Join(base, "proj-dir")
		if _, err := store.MoveToProject(ctx, sMoved.ID, "proj-1", projDir); err != nil {
			t.Fatal(err)
		}
		a.PatchSessionSummary(sMoved.ID, func(row *session.Summary) {
			row.ProjectID = "proj-1"
			row.CWD = projDir
		})
		if persisted, fErr := finalizeTurnChatWorkspace(store, sMoved.ID, scopeMoved, snapMoved); fErr != nil || persisted != "" {
			t.Fatalf("已移入项目的会话不得回写聊天目录: persisted=%q err=%v", persisted, fErr)
		}
		if got, err := store.Get(ctx, sMoved.ID); err != nil || got.ProjectID != "proj-1" || got.CWD != projDir {
			t.Fatalf("数据库项目归属应保持不变: got=%+v err=%v", got, err)
		}

		// 2. 已有非空 CWD 的会话不得被覆盖。
		sHasCWD, err := store.CreateInProject(ctx, "", projDir)
		if err != nil {
			t.Fatal(err)
		}
		scopeHas := workspace.Scope{CWD: scopeMoved.CWD, ChatWorkspace: true, ChatWorkspaceRoot: chatRoot, DataDir: dataDir}
		if persisted, fErr := finalizeTurnChatWorkspace(store, sHasCWD.ID, scopeHas, snapMoved); fErr != nil || persisted != "" {
			t.Fatalf("已有目录的会话不得被覆盖: persisted=%q err=%v", persisted, fErr)
		}

		// 3. 目标已删除：返回存储错误且绝不伪造 CWD。
		sDel, err := store.CreateInProject(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Delete(ctx, sDel.ID); err != nil {
			t.Fatal(err)
		}
		if persisted, fErr := finalizeTurnChatWorkspace(store, sDel.ID, scopeHas, snapMoved); fErr == nil || persisted != "" {
			t.Fatalf("已删会话补写应返回错误且不返回虚假 CWD: persisted=%q err=%v", persisted, fErr)
		}

		// 4. 目录检查错误（不可读目录或符号链接）：原样返回错误，绝不静默伪造。
		if runtime.GOOS != "windows" {
			sUnreadable, err := store.CreateInProject(ctx, "", "")
			if err != nil {
				t.Fatal(err)
			}
			scopeUnreadable := workspace.Scope{DataDir: dataDir}
			snapUnreadable := captureTurnChatWorkspaceSnap(a, sUnreadable.ID, "", scopeUnreadable)
			prepareTurnChatWorkspace(&scopeUnreadable, sUnreadable.ID, snapUnreadable)
			if err := workspace.EnsureScopeWorkspace(scopeUnreadable); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(scopeUnreadable.CWD, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(scopeUnreadable.CWD, 0o755) })
			if persisted, fErr := finalizeTurnChatWorkspace(store, sUnreadable.ID, scopeUnreadable, snapUnreadable); fErr == nil || persisted != "" {
				t.Fatalf("不可读目录检查应返回错误: persisted=%q err=%v", persisted, fErr)
			}
		}

		// 5. 端到端回合末持久化失败：回复只结清一次，且弹出错误提示、不伪造内存 CWD。
		runner := newMockEngineRunner()
		var finishCalls atomic.Int32
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			if err := os.MkdirAll(req.CWD, 0o755); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := os.WriteFile(filepath.Join(req.CWD, "artifact.txt"), []byte("done"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "ok"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, appTurn, stTurn, updates, engModel := newEngineTestHarness(t, runner)
		appTurn.Prefs.ChatWorkspaceRoot = filepath.Join(t.TempDir(), "chat-ws")
		tc.OnTurnFinished = func(string, string) { finishCalls.Add(1) }
		sFail, err := stTurn.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
		if err != nil {
			t.Fatal(err)
		}
		appTurn.InsertSessionSummary(sFail, 0)
		vFail, _ := appTurn.EnsureSessionView(sFail.ID)
		execQueueTriggerSQL(t, stTurn.Path(), `
			CREATE TRIGGER fail_chat_ws_update
			BEFORE UPDATE ON sessions
			WHEN NEW.summary LIKE '%chat-%'
			BEGIN
				SELECT RAISE(ABORT, 'disk_full_chat_ws');
			END;
		`)
		defer execQueueTriggerSQL(t, stTurn.Path(), `DROP TRIGGER IF EXISTS fail_chat_ws_update;`)
		if !tc.StartTurn(vFail, "写文件", nil, false, engModel) {
			t.Fatal("StartTurn 应启动")
		}
		waitCond(t, updates, "等待回合完成", func() bool {
			return vFail.Cancel == nil && len(vFail.Messages) >= 2 && vFail.Messages[1].Done
		})
		if finishCalls.Load() != 1 {
			t.Fatalf("聊天目录落库失败时回复只能结清一次，got=%d", finishCalls.Load())
		}
		if got, ok := appTurn.FindSession(sFail.ID); !ok || got.CWD != "" {
			t.Fatalf("聊天目录落库失败绝不得伪造内存 CWD: ok=%v got=%+v", ok, got)
		}
		if len(appTurn.PendingToasts) == 0 {
			t.Fatal("聊天目录落库失败应向活跃视图弹出错误提示")
		}
	})

	t.Run("prepare_turn_workspace_rejects_project_switch_archive_delete_and_preserves_other_fields", func(t *testing.T) {
		repo := initTurnCtlGitRepoWithPlumeConfig(t, "auto")
		tc, a, st := newTestTurnController(t)
		coord := wt.NewCoordinator(a.DataDir)
		tc.Worktree = coord

		// 子场景 A：同项目下并发改名置顶，工作树落库回包只合并 ProjectID/CWD。
		sKeep, err := st.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: repo, Title: "原名"})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(sKeep, 0)
		vKeep, _ := a.EnsureSessionView(sKeep.ID)
		replyKeep := tc.NewMessage(false, "", time.Now())
		var deferredA []func()
		sel := true
		snapA := turnLaunchSnapshot{
			rt: a.RT, UpdateAndNotify: func(fn func()) { deferredA = append(deferredA, fn) },
			view: vKeep, reply: replyKeep, scopeSnap: workspace.Scope{CWD: repo},
			worktreeCoord: coord, worktreeProjectID: "proj-a", worktreeProjectRoot: repo, worktreeSelected: &sel,
		}
		if !tc.prepareTurnWorkspaceForTurn(ctx, &snapA, st, sKeep.ID, replyKeep) {
			t.Fatalf("prepareTurnWorkspaceForTurn 应成功: %q", replyKeep.Failed)
		}
		a.PatchSessionSummary(sKeep.ID, func(row *session.Summary) {
			row.Title = "工作树准备期间新标题"
			row.Pinned = true
		})
		for _, fn := range deferredA {
			fn()
		}
		if got, ok := a.FindSession(sKeep.ID); !ok || got.Title != "工作树准备期间新标题" || !got.Pinned || got.CWD == repo {
			t.Fatalf("工作树回包应只更新目录并保留新标题与置顶: ok=%v got=%+v", ok, got)
		}

		// 子场景 B：回调前已切换项目、已归档或已删除，均不得覆盖新归属或触发目录回调。
		for _, mode := range []string{"switched_project", "archived", "deleted"} {
			sCase, err := st.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: repo})
			if err != nil {
				t.Fatal(err)
			}
			a.InsertSessionSummary(sCase, 0)
			vCase, _ := a.EnsureSessionView(sCase.ID)
			replyCase := tc.NewMessage(false, "", time.Now())
			var deferred []func()
			notified := 0
			snap := turnLaunchSnapshot{
				rt: a.RT, UpdateAndNotify: func(fn func()) { deferred = append(deferred, fn) },
				view: vCase, reply: replyCase, scopeSnap: workspace.Scope{CWD: repo},
				worktreeCoord: coord, worktreeProjectID: "proj-a", worktreeProjectRoot: repo, worktreeSelected: &sel,
				onWorktreeCWDChange: func(string, string, string) { notified++ },
			}
			if !tc.prepareTurnWorkspaceForTurn(ctx, &snap, st, sCase.ID, replyCase) {
				t.Fatalf("%s: prepareTurnWorkspaceForTurn 失败: %q", mode, replyCase.Failed)
			}
			switch mode {
			case "switched_project":
				a.PatchSessionSummary(sCase.ID, func(row *session.Summary) { row.ProjectID = "proj-b"; row.CWD = "/moved" })
			case "archived":
				a.PatchSessionSummary(sCase.ID, func(row *session.Summary) { row.Archived = true })
			case "deleted":
				a.RemoveSessionSummaries(map[string]bool{sCase.ID: true})
			}
			for _, fn := range deferred {
				fn()
			}
			if notified != 0 {
				t.Fatalf("%s: 过期工作树回包不得触发 onWorktreeCWDChange", mode)
			}
			if mode == "switched_project" {
				if got, ok := a.FindSession(sCase.ID); !ok || got.ProjectID != "proj-b" || got.CWD != "/moved" {
					t.Fatalf("切项目后的迟到工作树回包不得覆写归属: ok=%v got=%+v", ok, got)
				}
			} else if mode == "archived" {
				if got, ok := a.FindSession(sCase.ID); !ok || !got.Archived || got.CWD != repo {
					t.Fatalf("归档后的迟到工作树回包不得覆写目录: ok=%v got=%+v", ok, got)
				}
			} else if _, ok := a.FindSession(sCase.ID); ok {
				t.Fatal("已删会话的迟到工作树回包不得复活摘要")
			}
		}
	})
}
