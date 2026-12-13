package turnctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"os"
	"os/exec"
	"path/filepath"
	turnengine "plume/internal/plugin/engine"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

func initTestGitRepo(t *testing.T, initialFiles map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("环境无 git")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	for rel, body := range initialFiles {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if len(initialFiles) > 0 {
		runGit("add", ".")
		runGit("commit", "-m", "init")
	}
	return dir
}

func collectStoredChangeRefs(t *testing.T, st *session.Store, sid string) []*llm.FileChangeRef {
	t.Helper()
	msgs, err := st.Messages(context.Background(), sid)
	if err != nil {
		t.Fatalf("st.Messages(%s): %v", sid, err)
	}
	var refs []*llm.FileChangeRef
	for _, m := range msgs {
		if m.FileChanges != nil {
			refs = append(refs, m.FileChanges)
		}
		for _, b := range m.Content {
			if b.Type == "tool_result" && b.Changes != nil {
				refs = append(refs, b.Changes)
			}
		}
	}
	return refs
}

func flattenRefIDs(refs []*llm.FileChangeRef) []string {
	var ids []string
	for _, r := range refs {
		if r != nil {
			ids = append(ids, r.IDs...)
		}
	}
	return ids
}

func TestPluginEngineFileChangesGitSnapshotAndUndo(t *testing.T) {
	t.Run("merges_into_last_tool_result_and_undoes_cleanly", func(t *testing.T) {
		ws := initTestGitRepo(t, map[string]string{
			"existing.txt": "line1\nold\n",
		})
		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-edit", ToolName: "edit", ToolInput: json.RawMessage(`{"path":"existing.txt"}`)})
			if err := os.WriteFile(filepath.Join(req.CWD, "existing.txt"), []byte("line1\nnew\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := os.WriteFile(filepath.Join(req.CWD, "created.txt"), []byte("hello new\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "call-edit", ToolName: "edit", ToolOutput: "updated files"})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已完成修改并创建新文件。"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.CreateInProject(context.Background(), "proj-1", ws)
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "请修改 existing.txt 并新建 created.txt", nil, false, engModel)
		waitCond(t, updates, "外部引擎文件变更轮次完成", func() bool {
			return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
		})
		drainUpdates(updates)

		toolStep, reply := view.Messages[1], view.Messages[2]
		if len(toolStep.ToolCalls) != 1 || toolStep.ToolCalls[0].Id != "call-edit" || !toolStep.ToolCalls[0].Done {
			t.Fatalf("工具步应保留 call-edit 记录，got=%+v", toolStep.ToolCalls)
		}
		if len(reply.ToolCalls) != 0 || reply.FileChanges == nil || len(reply.FileChanges.IDs) != 2 {
			t.Fatalf("回合文件变更应挂在最终正文步 FileChanges 上且不污染 ToolCalls，got tools=%+v fc=%+v", reply.ToolCalls, reply.FileChanges)
		}
		if a.AgentRuntime.Workflow.Delivery == nil || a.AgentRuntime.Workflow.Delivery.Revision == 0 {
			t.Fatal("写入 FileChanges 后应在 FinishReply 触发 Delivery.Bump()")
		}

		storedRefs := collectStoredChangeRefs(t, st, sum.ID)
		ids := flattenRefIDs(storedRefs)
		if len(ids) != 2 {
			t.Fatalf("SQLite 落盘 FileChanges.IDs 数量异常: %+v", storedRefs)
		}

		fcMgr := a.RT.Data.FileChanges
		turnSum := fcMgr.CollectTurnSummary(sum.ID, ws, storedRefs)
		if len(turnSum.Files) != 2 || !turnSum.Files[0].CanUndo || !turnSum.Files[1].CanUndo {
			t.Fatalf("原生文件交付摘要应全部支持一键撤回: %+v", turnSum)
		}

		restored, err := fcMgr.UndoFiles(sum.ID, ws, ids, nil)
		if err != nil || len(restored) != 2 {
			t.Fatalf("UndoFiles 失败: restored=%v err=%v", restored, err)
		}
		gotExisting, err := os.ReadFile(filepath.Join(ws, "existing.txt"))
		if err != nil || string(gotExisting) != "line1\nold\n" {
			t.Fatalf("existing.txt 撤回后未还原: got=%q err=%v", string(gotExisting), err)
		}
		if _, err := os.Stat(filepath.Join(ws, "created.txt")); !os.IsNotExist(err) {
			t.Fatalf("created.txt 撤回后应被删除，got err=%v", err)
		}
	})

	t.Run("attaches_turn_file_changes_without_synthetic_tool_when_no_tool_calls_emitted", func(t *testing.T) {
		ws := initTestGitRepo(t, map[string]string{
			"note.txt": "v1\n",
		})
		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			if err := os.WriteFile(filepath.Join(req.CWD, "note.txt"), []byte("v2\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := os.WriteFile(filepath.Join(req.CWD, "extra.txt"), []byte("extra\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "直接完成了文件更新。"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.CreateInProject(context.Background(), "proj-2", ws)
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}

		var cbCalls []llm.Content
		res, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
			SessionID: sum.ID, Text: "更新 note.txt", Scope: workspace.Scope{CWD: ws, DataDir: a.DataDir},
		}, engModel, agent.TurnCallbacks{
			OnToolDone: func(call, _ llm.Content) { cbCalls = append(cbCalls, call) },
		})
		if err != nil {
			t.Fatalf("runPluginEngineTurn 失败: %v", err)
		}
		if len(cbCalls) != 0 {
			t.Fatalf("无工具轮次不应合成伪工具回调 OnToolDone: calls=%+v", cbCalls)
		}
		if res.Reply.FileChanges == nil || len(res.Reply.FileChanges.IDs) != 2 {
			t.Fatalf("无工具轮次应在 Reply.FileChanges 挂出 2 条快照 ID: %+v", res.Reply.FileChanges)
		}

		// 验证重开会话回放完整保留 FileChanges 且不会误判为 interrupted，也不含伪工具调用。
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "回放回合级 FileChanges 会话", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		reloaded := a.Views[sum.ID]
		if reloaded.LastStop != nil {
			t.Fatalf("回放不应误判中断停机: %+v", reloaded.LastStop)
		}
		if len(reloaded.Messages) != 2 || len(reloaded.Messages[1].ToolCalls) != 0 || reloaded.Messages[1].FileChanges == nil || len(reloaded.Messages[1].FileChanges.IDs) != 2 {
			t.Fatalf("回放消息应恢复独立 FileChanges 且无伪工具调用: %+v", reloaded.Messages)
		}

		ids := res.Reply.FileChanges.IDs
		if _, err := a.RT.Data.FileChanges.UndoFiles(sum.ID, ws, ids, nil); err != nil {
			t.Fatalf("UndoFiles 失败: %v", err)
		}
		if raw, err := os.ReadFile(filepath.Join(ws, "note.txt")); err != nil || string(raw) != "v1\n" {
			t.Fatalf("note.txt 未还原: got=%q err=%v", string(raw), err)
		}
		if _, err := os.Stat(filepath.Join(ws, "extra.txt")); !os.IsNotExist(err) {
			t.Fatalf("extra.txt 应已删除，got err=%v", err)
		}
	})

	t.Run("non_git_diff_path_fallback_records_and_undoes", func(t *testing.T) {
		ws := t.TempDir()
		dataDir := t.TempDir()
		fcMgr := filechanges.NewManager(dataDir)

		existing := filepath.Join(ws, "doc.txt")
		created := filepath.Join(ws, "new.txt")
		if err := os.WriteFile(existing, []byte("after\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(created, []byte("brand new\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		obs, err := turnengine.BeginFileObservation(context.Background(), fcMgr, agent.TurnRequest{
			SessionID: "sess-nongit",
			Scope:     workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatalf("turnengine.BeginFileObservation: %v", err)
		}
		defer obs.Close()
		if obs.IsGitObserved() {
			t.Fatal("非 Git 目录不应标记为 gitObserved")
		}
		obs.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "doc.txt", DiffOld: "before\n", DiffNew: "after\n"}, "")
		obs.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "new.txt", DiffOld: "", DiffNew: "brand new\n"}, "")
		ref := obs.Finish(context.Background())
		obs.Close()

		if ref == nil || len(ref.IDs) != 2 {
			t.Fatalf("非 Git 目录 DiffPath 兜底应产出 2 条快照 ID: %+v", ref)
		}
		if _, err := fcMgr.UndoFiles("sess-nongit", ws, ref.IDs, nil); err != nil {
			t.Fatalf("非 Git 兜底快照 UndoFiles 失败: %v", err)
		}
		if raw, err := os.ReadFile(existing); err != nil || string(raw) != "before\n" {
			t.Fatalf("doc.txt 未还原: got=%q err=%v", string(raw), err)
		}
		if _, err := os.Stat(created); !os.IsNotExist(err) {
			t.Fatalf("new.txt 应已删除，got err=%v", err)
		}
	})
}

func TestPluginEngineFileChangesReadOnlySkipsObservation(t *testing.T) {
	ws := initTestGitRepo(t, map[string]string{
		"tracked.txt": "orig\n",
	})
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		if !req.ReadOnly {
			t.Errorf("Plan 只读模式必须向引擎透传 ReadOnly=true")
		}
		// 即使模拟引擎意外改盘，只读模式也绝不启动变更观测、不生成快照。
		_ = os.WriteFile(filepath.Join(req.CWD, "tracked.txt"), []byte("mutated\n"), 0o644)
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "只读分析完成"})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.CreateInProject(context.Background(), "proj-ro", ws)
	if err != nil {
		t.Fatal(err)
	}
	var gotToolDone int
	_, err = tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "仅做方案规划",
		Scope:     workspace.Scope{CWD: ws, DataDir: a.DataDir},
		Prompt:    agent.PromptConfig{ReadOnly: true},
	}, engModel, agent.TurnCallbacks{
		OnToolDone: func(_, _ llm.Content) { gotToolDone++ },
	})
	if err != nil {
		t.Fatalf("只读轮次应正常完成: %v", err)
	}
	if gotToolDone != 0 {
		t.Fatalf("只读轮次不应触发文件变更 OnToolDone，got=%d", gotToolDone)
	}
	if refs := collectStoredChangeRefs(t, st, sum.ID); len(refs) != 0 {
		t.Fatalf("只读轮次不应落盘任何 Changes: %+v", refs)
	}
	if entries, rErr := os.ReadDir(filepath.Join(a.DataDir, "changes")); rErr == nil && len(entries) > 0 {
		t.Fatalf("只读轮次不应在 changes 目录创建快照: %v", entries)
	}
	rel, lErr := a.RT.Data.FileChanges.Lock.BeginUndoFor(ws)
	if lErr != nil {
		t.Fatalf("只读轮次不得遗留 ChangeLock: %v", lErr)
	}
	rel()
}

func TestPluginEngineFileChangesSensitivePathsSkipSnapshotWithWarning(t *testing.T) {
	t.Run("git_mode_blocks_dotenv_and_datadir_snapshots", func(t *testing.T) {
		ws := initTestGitRepo(t, map[string]string{
			"safe.txt": "v1\n",
		})
		nestedDataDir := filepath.Join(ws, ".appdata")
		if err := os.MkdirAll(nestedDataDir, 0o700); err != nil {
			t.Fatal(err)
		}

		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			if err := os.WriteFile(filepath.Join(req.CWD, ".env"), []byte("API_KEY=top-secret-dotenv\n"), 0o600); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := os.WriteFile(filepath.Join(nestedDataDir, "preferences.json"), []byte(`{"token":"secret-datadir"}`), 0o600); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := os.WriteFile(filepath.Join(req.CWD, "safe.txt"), []byte("v2\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "执行完毕"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
		sum, err := st.CreateInProject(context.Background(), "proj-sec", ws)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
			SessionID: sum.ID,
			Text:      "写入配置",
			Scope:     workspace.Scope{CWD: ws, DataDir: nestedDataDir},
		}, engModel, agent.TurnCallbacks{})
		if err != nil {
			t.Fatalf("runPluginEngineTurn 失败: %v", err)
		}

		refs := collectStoredChangeRefs(t, st, sum.ID)
		if len(refs) != 1 {
			t.Fatalf("期望持久化 1 组 Changes 引用，got=%+v", refs)
		}
		ref := refs[0]
		if !strings.Contains(ref.Warning, "敏感") {
			t.Fatalf("涉及 .env / DataDir 时必须保留安全警告，got warning=%q", ref.Warning)
		}
		if !slices.Equal(ref.Paths, []string{"safe.txt"}) || len(ref.IDs) != 1 {
			t.Fatalf("敏感路径不得生成快照，应仅保留 safe.txt: %+v", ref)
		}
		// 扫描磁盘快照目录，确保绝不落盘任何敏感文本。
		_ = filepath.Walk(filepath.Join(a.DataDir, "changes"), func(p string, info os.FileInfo, wErr error) error {
			if wErr != nil || info == nil || info.IsDir() {
				return nil
			}
			raw, rErr := os.ReadFile(p)
			if rErr == nil {
				s := string(raw)
				if strings.Contains(s, "top-secret-dotenv") || strings.Contains(s, "secret-datadir") {
					t.Errorf("快照文件 %s 泄露了敏感内容", p)
				}
			}
			return nil
		})
	})

	t.Run("non_git_diff_blocks_sensitive_oversized_and_binary", func(t *testing.T) {
		ws := t.TempDir()
		dataDir := t.TempDir()
		fcMgr := filechanges.NewManager(dataDir)

		envPath := filepath.Join(ws, ".env")
		_ = os.WriteFile(envPath, []byte("SECRET=1\n"), 0o600)
		if ref := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "s-sec", ws, dataDir, envPath, "", "SECRET=1\n", nil); ref == nil || len(ref.IDs) != 0 || !strings.Contains(ref.Warning, "敏感") {
			t.Fatalf(".env 应拒绝快照并保留敏感警告: %+v", ref)
		}

		prefPath := filepath.Join(dataDir, "preferences.json")
		_ = os.WriteFile(prefPath, []byte(`{"k":"v"}`), 0o600)
		if ref := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "s-sec", ws, dataDir, prefPath, "", `{"k":"v"}`, nil); ref == nil || len(ref.IDs) != 0 || !strings.Contains(ref.Warning, "敏感") {
			t.Fatalf("DataDir 下文件应拒绝快照并保留敏感警告: %+v", ref)
		}

		bigText := strings.Repeat("a", filechanges.MaxObservedFileBytes+1)
		if ref := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "s-sec", ws, dataDir, filepath.Join(ws, "big.txt"), "", bigText, nil); ref == nil || len(ref.IDs) != 0 || !strings.Contains(ref.Warning, "2 MiB") {
			t.Fatalf("超 2 MiB 内容应跳过快照并告警: %+v", ref)
		}

		if ref := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "s-sec", ws, dataDir, filepath.Join(ws, "bin.dat"), "", "abc\x00def", nil); ref == nil || len(ref.IDs) != 0 || !strings.Contains(ref.Warning, "二进制") {
			t.Fatalf("二进制内容应跳过快照并告警: %+v", ref)
		}
	})
}

func TestPluginEngineFileChangesConcurrentDifferentProjectsDoNotBlock(t *testing.T) {
	repoA := initTestGitRepo(t, map[string]string{"a.txt": "a-old\n"})
	repoB := initTestGitRepo(t, map[string]string{"b.txt": "b-old\n"})

	startedA := make(chan struct{})
	startedB := make(chan struct{})
	releaseBoth := make(chan struct{})

	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		switch req.CWD {
		case repoA:
			close(startedA)
			<-releaseBoth
			if err := os.WriteFile(filepath.Join(repoA, "a.txt"), []byte("a-new\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
		case repoB:
			close(startedB)
			<-releaseBoth
			if err := os.WriteFile(filepath.Join(repoB, "b.txt"), []byte("b-new\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
		default:
			t.Errorf("unexpected cwd: %q", req.CWD)
		}
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "done"})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sumA, err := st.CreateInProject(context.Background(), "proj-a", repoA)
	if err != nil {
		t.Fatal(err)
	}
	sumB, err := st.CreateInProject(context.Background(), "proj-b", repoB)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	runOne := func(sid, cwd string) {
		defer wg.Done()
		_, rErr := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
			SessionID: sid,
			Text:      "concurrent edit",
			Scope:     workspace.Scope{CWD: cwd, DataDir: a.DataDir},
		}, engModel, agent.TurnCallbacks{})
		errs <- rErr
	}

	wg.Add(2)
	go runOne(sumA.ID, repoA)
	go runOne(sumB.ID, repoB)

	timeout := time.After(5 * time.Second)
	select {
	case <-startedA:
	case <-timeout:
		t.Fatal("项目 A 外部引擎回合未及时启动（疑似被阻塞）")
	}
	select {
	case <-startedB:
	case <-timeout:
		t.Fatal("项目 B 外部引擎回合未与项目 A 并发启动（疑似互斥阻塞）")
	}
	close(releaseBoth)
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("并发外部引擎回合返回错误: %v", e)
		}
	}

	idsA := flattenRefIDs(collectStoredChangeRefs(t, st, sumA.ID))
	idsB := flattenRefIDs(collectStoredChangeRefs(t, st, sumB.ID))
	if len(idsA) != 1 || len(idsB) != 1 {
		t.Fatalf("两项目应各自独立记录 1 条变更快照: idsA=%v idsB=%v", idsA, idsB)
	}
	if _, err := a.RT.Data.FileChanges.UndoFiles(sumA.ID, repoA, idsA, nil); err != nil {
		t.Fatalf("Undo repoA failed: %v", err)
	}
	if _, err := a.RT.Data.FileChanges.UndoFiles(sumB.ID, repoB, idsB, nil); err != nil {
		t.Fatalf("Undo repoB failed: %v", err)
	}
	if rawA, _ := os.ReadFile(filepath.Join(repoA, "a.txt")); string(rawA) != "a-old\n" {
		t.Fatalf("repoA/a.txt 未还原: %q", string(rawA))
	}
	if rawB, _ := os.ReadFile(filepath.Join(repoB, "b.txt")); string(rawB) != "b-old\n" {
		t.Fatalf("repoB/b.txt 未还原: %q", string(rawB))
	}
}

func TestPluginEngineFileChangesRejectsWhenUndoBusy(t *testing.T) {
	ws := initTestGitRepo(t, map[string]string{"a.txt": "v1\n"})
	runner := newMockEngineRunner()
	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.CreateInProject(context.Background(), "proj-busy", ws)
	if err != nil {
		t.Fatal(err)
	}

	relUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(ws)
	if err != nil {
		t.Fatalf("BeginUndoFor: %v", err)
	}

	_, runErr := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "撤销期间发起的新回合",
		Scope:     workspace.Scope{CWD: ws, DataDir: a.DataDir},
	}, engModel, agent.TurnCallbacks{})
	if !errors.Is(runErr, filechanges.ErrUndoBusy) {
		relUndo()
		t.Fatalf("Undo 持有锁期间发起外部引擎回合应返回 ErrUndoBusy，got=%v", runErr)
	}
	runner.mu.Lock()
	calls := len(runner.runCalls)
	runner.mu.Unlock()
	if calls != 0 {
		relUndo()
		t.Fatalf("被 ErrUndoBusy 拦截时不应调用 RunEngineTurn，got calls=%d", calls)
	}
	if msgs, mErr := st.Messages(context.Background(), sum.ID); mErr != nil || len(msgs) != 0 {
		relUndo()
		t.Fatalf("被 ErrUndoBusy 拦截时不应先写用户消息，len=%d err=%v", len(msgs), mErr)
	}

	// 释放 Undo 锁后应恢复放行。
	relUndo()
	if _, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "撤销完成后的新回合",
		Scope:     workspace.Scope{CWD: ws, DataDir: a.DataDir},
	}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("释放 Undo 锁后外部引擎回合应恢复正常: %v", err)
	}
}

func TestEngineFileChangesMultiTurnSameFileUndo(t *testing.T) {
	ws := initTestGitRepo(t, map[string]string{
		"a.go": "package main\n// v0\n",
	})
	turnIdx := 0
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		turnIdx++
		nextBody := "package main\n// v1\n"
		if turnIdx == 2 {
			nextBody = "package main\n// v2\n"
		}
		emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-" + string(rune('0'+turnIdx)), ToolName: "edit", ToolInput: json.RawMessage(`{"path":"a.go"}`)})
		if err := os.WriteFile(filepath.Join(req.CWD, "a.go"), []byte(nextBody), 0o644); err != nil {
			return pluginapi.EngineTurnResult{}, err
		}
		emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "call-" + string(rune('0'+turnIdx)), ToolName: "edit", ToolOutput: "ok"})
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已更新 a.go"})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.CreateInProject(context.Background(), "proj-multi", ws)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
			SessionID: sum.ID,
			Text:      "修改 a.go",
			Scope:     workspace.Scope{CWD: ws, DataDir: a.DataDir},
		}, engModel, agent.TurnCallbacks{}); err != nil {
			t.Fatalf("第 %d 轮执行失败: %v", i, err)
		}
	}

	refs := collectStoredChangeRefs(t, st, sum.ID)
	ids := flattenRefIDs(refs)
	if len(ids) != 2 {
		t.Fatalf("两轮修改同一文件应记录 2 条快照 ID，got=%+v", refs)
	}
	fcMgr := a.RT.Data.FileChanges
	plan := fcMgr.ComputeRevertPlan(sum.ID, ws, refs)
	if !plan.AllSafe() || len(plan.Files) != 1 || plan.Files[0].Problem != filechanges.ProblemNone {
		t.Fatalf("多轮修改同文件预演不得报 ProblemInterleaved，got=%+v", plan)
	}
	restored, err := fcMgr.UndoFiles(sum.ID, ws, ids, nil)
	if err != nil || len(restored) != 1 {
		t.Fatalf("一次退回两轮修改失败: restored=%v err=%v", restored, err)
	}
	raw, err := os.ReadFile(filepath.Join(ws, "a.go"))
	if err != nil || string(raw) != "package main\n// v0\n" {
		t.Fatalf("a.go 未精确还原为初始内容: got=%q err=%v", string(raw), err)
	}

	// 再验证第 1 轮修改 + 第 2 轮删除同一文件后一次退回两轮（透传删除前 BeforeStat）。
	t.Run("modify_then_delete_same_file_multi_turn_undo", func(t *testing.T) {
		wsDel := initTestGitRepo(t, map[string]string{
			"del.go": "package main\n// orig\n",
		})
		step := 0
		delRunner := newMockEngineRunner()
		delRunner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			step++
			if step == 1 {
				if err := os.WriteFile(filepath.Join(req.CWD, "del.go"), []byte("package main\n// edited\n"), 0o644); err != nil {
					return pluginapi.EngineTurnResult{}, err
				}
			} else {
				if err := os.Remove(filepath.Join(req.CWD, "del.go")); err != nil {
					return pluginapi.EngineTurnResult{}, err
				}
			}
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "done"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		dtc, _, da, dst, _, deng := newEngineTestHarness(t, delRunner)
		dsum, err := dst.CreateInProject(context.Background(), "proj-del", wsDel)
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 2; i++ {
			if _, err := dtc.runPluginEngineTurn(context.Background(), dst, da.RT.Agent, agent.TurnRequest{
				SessionID: dsum.ID, Text: "变更 del.go", Scope: workspace.Scope{CWD: wsDel, DataDir: da.DataDir},
			}, deng, agent.TurnCallbacks{}); err != nil {
				t.Fatalf("第 %d 轮失败: %v", i, err)
			}
		}
		drefs := collectStoredChangeRefs(t, dst, dsum.ID)
		dplan := da.RT.Data.FileChanges.ComputeRevertPlan(dsum.ID, wsDel, drefs)
		if !dplan.AllSafe() || len(dplan.Files) != 1 || dplan.Files[0].Problem != filechanges.ProblemNone {
			t.Fatalf("多轮修改后删除预演不得报 ProblemInterleaved: %+v", dplan)
		}
		if _, err := da.RT.Data.FileChanges.UndoFiles(dsum.ID, wsDel, flattenRefIDs(drefs), nil); err != nil {
			t.Fatalf("多轮修改后删除 UndoFiles 失败: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(wsDel, "del.go"))
		if err != nil || string(got) != "package main\n// orig\n" {
			t.Fatalf("del.go 未还原为初始内容: got=%q err=%v", string(got), err)
		}
	})
}

func TestEngineFileChangesNonGitMultipleEditsSameFileUndo(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	fcMgr := filechanges.NewManager(dataDir)

	target := filepath.Join(ws, "b.txt")
	if err := os.WriteFile(target, []byte("v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	obs, err := turnengine.BeginFileObservation(context.Background(), fcMgr, agent.TurnRequest{
		SessionID: "sess-nongit-multi",
		Scope:     workspace.Scope{CWD: ws, DataDir: dataDir},
	}, false, dataDir)
	if err != nil {
		t.Fatalf("turnengine.BeginFileObservation: %v", err)
	}
	defer obs.Close()

	// 同轮第一次编辑：v0 -> v1
	if err := os.WriteFile(target, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "b.txt", DiffOld: "v0\n", DiffNew: "v1\n"}, "")

	// 同轮第二次编辑：v1 -> v2（确保 mtime/内容变更后仍串联 BeforeStat == prev.AfterStat）
	if err := os.WriteFile(target, []byte("v2\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "b.txt", DiffOld: "v1\n", DiffNew: "v2\nline2\n"}, "")

	// 同轮先清空为 0 字节再写入 v3，验证区分既有 0 字节文件与新建文件且不断链。
	if err := os.WriteFile(target, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "b.txt", DiffOld: "v2\nline2\n", DiffNew: ""}, "")
	if err := os.WriteFile(target, []byte("v3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "b.txt", DiffOld: "", DiffNew: "v3\n"}, "")

	ref := obs.Finish(context.Background())
	obs.Close()
	if ref == nil || len(ref.IDs) != 4 || ref.Warning != "" {
		t.Fatalf("同轮 4 次连续编辑应产出 4 条无告警快照: %+v", ref)
	}

	plan := fcMgr.ComputeRevertPlan("sess-nongit-multi", ws, []*llm.FileChangeRef{ref})
	if !plan.AllSafe() || len(plan.Files) != 1 || plan.Files[0].Problem != filechanges.ProblemNone {
		t.Fatalf("非 Git 同轮多次修改预演不得报 ProblemInterleaved: %+v", plan)
	}
	if _, err := fcMgr.UndoFiles("sess-nongit-multi", ws, ref.IDs, nil); err != nil {
		t.Fatalf("非 Git 同轮多次修改 UndoFiles 失败: %v", err)
	}
	raw, err := os.ReadFile(target)
	if err != nil || string(raw) != "v0\n" {
		t.Fatalf("b.txt 未精确还原为初始内容 v0: got=%q err=%v", string(raw), err)
	}

	// 验证截断标记与磁盘内容不符时安全跳过落盘并记录 Warning。
	t.Run("skips_truncated_diff_and_disk_mismatch_with_warning", func(t *testing.T) {
		mismatchPath := filepath.Join(ws, "mismatch.txt")
		if err := os.WriteFile(mismatchPath, []byte("real-disk\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		refTrunc := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "sess-nongit-guard", ws, dataDir, "mismatch.txt", "old\n[...Diff 内容超出 256 KiB 已安全截断]", "real-disk\n", nil)
		if refTrunc == nil || len(refTrunc.IDs) != 0 || refTrunc.Warning == "" {
			t.Fatalf("含截断标记的 Diff 必须跳过落盘并返回 Warning: %+v", refTrunc)
		}
		refTrunc2 := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "sess-nongit-guard", ws, dataDir, "mismatch.txt", "old\n... (已截断)", "real-disk\n", nil)
		if refTrunc2 == nil || len(refTrunc2.IDs) != 0 || refTrunc2.Warning == "" {
			t.Fatalf("含已截断标记的 Diff 必须跳过落盘并返回 Warning: %+v", refTrunc2)
		}
		refMis := turnengine.RecordNonGitEngineDiffWithStats(fcMgr, "sess-nongit-guard", ws, dataDir, "mismatch.txt", "old\n", "stale-diff-new\n", nil)
		if refMis == nil || len(refMis.IDs) != 0 || refMis.Warning == "" {
			t.Fatalf("磁盘内容与 DiffNew 不符时必须跳过落盘并返回 Warning: %+v", refMis)
		}
	})

	// 验证 Git 仓库脏文件超过 MaxObservedFiles 导致 CommandObserver 降级时，自动启用非 Git Diff 兜底。
	t.Run("git_degraded_over_max_observed_files_enables_diff_fallback", func(t *testing.T) {
		wsGit := initTestGitRepo(t, map[string]string{"tracked.txt": "init\n"})
		for i := 0; i <= filechanges.MaxObservedFiles; i++ {
			p := filepath.Join(wsGit, fmt.Sprintf("dirty_%03d.txt", i))
			if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		dDir := t.TempDir()
		mgr := filechanges.NewManager(dDir)
		o, err := turnengine.BeginFileObservation(context.Background(), mgr, agent.TurnRequest{
			SessionID: "sess-git-degraded",
			Scope:     workspace.Scope{CWD: wsGit, DataDir: dDir},
		}, false, dDir)
		if err != nil {
			t.Fatalf("turnengine.BeginFileObservation: %v", err)
		}
		defer o.Close()
		if o.IsGitObserved() {
			t.Fatal("Git 观测超限降级时 gitObserved 必须为 false（依据 cmdObs.IsActive()）")
		}
		targetPath := filepath.Join(wsGit, "tracked.txt")
		if err := os.WriteFile(targetPath, []byte("fallback-new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		o.RecordToolResultIfNeeded(llm.Content{Type: "tool_result", DiffPath: "tracked.txt", DiffOld: "init\n", DiffNew: "fallback-new\n"}, "")
		fref := o.Finish(context.Background())
		o.Close()
		if fref == nil || len(fref.IDs) != 1 {
			t.Fatalf("Git 降级后应由非 Git Diff 兜底落盘 1 条快照，got=%+v", fref)
		}
		if _, err := mgr.UndoFiles("sess-git-degraded", wsGit, fref.IDs, nil); err != nil {
			t.Fatalf("Git 降级兜底快照 UndoFiles 失败: %v", err)
		}
		if raw, err := os.ReadFile(targetPath); err != nil || string(raw) != "init\n" {
			t.Fatalf("tracked.txt 未还原为 init: got=%q err=%v", string(raw), err)
		}
	})
}
