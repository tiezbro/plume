package turnctl

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"os"
	"path/filepath"
	"testing"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/core/session"
)

func TestPluginEngineAutoStepSplitOnPostToolTextAndConcurrentTools(t *testing.T) {
	t.Run("splits_post_tool_text_into_clean_reply_step_live_and_on_reload", func(t *testing.T) {
		runner := newMockEngineRunner()
		textStarted := make(chan struct{})
		releaseFinish := make(chan struct{})
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			for i := 1; i <= 10; i++ {
				id := fmt.Sprintf("call-%d", i)
				emit(pluginapi.EngineTurnEvent{Kind: "tool_use_start", ToolCallID: id, ToolName: "inspect_code"})
				emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: id, ToolName: "inspect_code", ToolInput: json.RawMessage(`{"idx":1}`)})
				emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: id, ToolName: "inspect_code", ToolOutput: "ok"})
			}
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "1. 发送和调度。\n2. 执行回合。\n3. 刷新界面和恢复历史。"})
			close(textStarted)
			<-releaseFinish
			return pluginapi.EngineTurnResult{StopReason: "done", OutputTokens: 2700}, nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "总结一下链路", nil, false, engModel)
		<-textStarted
		waitCond(t, updates, "流式正文落到视图", func() bool {
			return len(view.Messages) > 0 && view.Messages[len(view.Messages)-1].Text != ""
		})

		// 流式期间：工具步与正文步必须分离，最后一条正文消息不含前置 ToolCalls。
		if len(view.Messages) != 3 {
			close(releaseFinish)
			t.Fatalf("期望 [user, toolsStep, replyStep] 共 3 条消息，实际 len=%d (last.Text=%q last.ToolCalls=%d)",
				len(view.Messages), view.Messages[len(view.Messages)-1].Text, len(view.Messages[len(view.Messages)-1].ToolCalls))
		}
		toolStep, replyStep := view.Messages[1], view.Messages[2]
		if !toolStep.Done || len(toolStep.ToolCalls) != 10 || toolStep.Text != "" {
			close(releaseFinish)
			t.Fatalf("工具步状态异常: done=%v tools=%d text=%q", toolStep.Done, len(toolStep.ToolCalls), toolStep.Text)
		}
		if replyStep.Done || len(replyStep.ToolCalls) != 0 || replyStep.Text == "" {
			close(releaseFinish)
			t.Fatalf("流式正文步不得附带前置工具调用: done=%v tools=%d text=%q", replyStep.Done, len(replyStep.ToolCalls), replyStep.Text)
		}

		close(releaseFinish)
		waitCond(t, updates, "回合结束", func() bool {
			return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
		})
		drainUpdates(updates)

		// 重开会话从 SQLite 回放，顺序与分步必须一致。
		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "SQLite 回放完成", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		reloaded := a.Views[sum.ID]
		if len(reloaded.Messages) != 3 {
			t.Fatalf("SQLite 回放期望 3 条消息，实际 len=%d", len(reloaded.Messages))
		}
		if len(reloaded.Messages[1].ToolCalls) != 10 || reloaded.Messages[1].Text != "" {
			t.Fatalf("回放工具步异常: tools=%d text=%q", len(reloaded.Messages[1].ToolCalls), reloaded.Messages[1].Text)
		}
		if len(reloaded.Messages[2].ToolCalls) != 0 || reloaded.Messages[2].Text == "" {
			t.Fatalf("回放正文步异常: tools=%d text=%q", len(reloaded.Messages[2].ToolCalls), reloaded.Messages[2].Text)
		}
	})

	t.Run("concurrent_open_tool_splits_prose_and_updates_original_step_on_tool_done", func(t *testing.T) {
		runner := newMockEngineRunner()
		proseEmitted := make(chan struct{})
		releaseToolDone := make(chan struct{})
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "bg-1", ToolName: "bash", ToolInput: json.RawMessage(`{"command":"sleep 1"}`)})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "命令已在运行，下面是初步说明。"})
			close(proseEmitted)
			<-releaseToolDone
			emit(pluginapi.EngineTurnEvent{Kind: "tool_output_delta", ToolCallID: "bg-1", ToolOutput: "chunk-1\n"})
			emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "bg-1", ToolName: "bash", ToolOutput: "bg finished"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "后台执行并说明", nil, false, engModel)
		<-proseEmitted
		waitCond(t, updates, "并发正文落到新步", func() bool {
			return len(view.Messages) >= 2 && view.Messages[len(view.Messages)-1].Text != ""
		})
		if len(view.Messages) != 3 {
			close(releaseToolDone)
			t.Fatalf("工具未完成时来正文也应立即切步，期望 3 条消息，实际 len=%d", len(view.Messages))
		}
		close(releaseToolDone)
		waitCond(t, updates, "并发工具回合结束", func() bool {
			return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
		})
		drainUpdates(updates)

		toolStep, replyStep := view.Messages[1], view.Messages[2]
		if len(toolStep.ToolCalls) != 1 || !toolStep.ToolCalls[0].Done || toolStep.ToolCalls[0].Result != "bg finished" {
			t.Fatalf("跨步 tool_done 必须回填到原工具步: got=%+v", toolStep.ToolCalls)
		}
		if len(replyStep.ToolCalls) != 0 {
			t.Fatalf("跨步 tool_done 不得在正文步重复追加工具: got=%+v", replyStep.ToolCalls)
		}

		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "并发工具回放完成", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		reloaded := a.Views[sum.ID]
		if len(reloaded.Messages) != 3 || len(reloaded.Messages[1].ToolCalls) != 1 || reloaded.Messages[1].ToolCalls[0].Result != "bg finished" || len(reloaded.Messages[2].ToolCalls) != 0 {
			t.Fatalf("SQLite 回放顺序或工具结果异常: msgs=%+v", reloaded.Messages)
		}
	})

	t.Run("preamble_then_tool_then_explicit_step_start_does_not_create_empty_step", func(t *testing.T) {
		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "先检查代码。"})
			emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "t-1", ToolName: "read", ToolInput: json.RawMessage(`{"path":"a.go"}`)})
			emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "t-1", ToolName: "read", ToolOutput: "package a"})
			emit(pluginapi.EngineTurnEvent{Kind: "step_start"})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "检查完毕。"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "检查 a.go", nil, false, engModel)
		waitCond(t, updates, "显式 step_start 回合结束", func() bool {
			return view.Cancel == nil && len(view.Messages) >= 3 && view.Messages[len(view.Messages)-1].Done
		})
		drainUpdates(updates)

		if len(view.Messages) != 3 {
			t.Fatalf("旁白+工具与后续正文应为 3 条消息，实际 len=%d", len(view.Messages))
		}
		if view.Messages[1].Text != "先检查代码。" || len(view.Messages[1].ToolCalls) != 1 {
			t.Fatalf("第 1 步应保留旁白与工具: text=%q tools=%d", view.Messages[1].Text, len(view.Messages[1].ToolCalls))
		}
		if view.Messages[2].Text != "检查完毕。" || len(view.Messages[2].ToolCalls) != 0 {
			t.Fatalf("第 2 步应为纯净正文: text=%q tools=%d", view.Messages[2].Text, len(view.Messages[2].ToolCalls))
		}
	})

	t.Run("git_file_changes_attach_without_polluting_final_prose_tool_calls", func(t *testing.T) {
		ws := initTestGitRepo(t, map[string]string{"app.txt": "before\n"})
		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "edit-1", ToolName: "edit", ToolInput: json.RawMessage(`{"path":"app.txt"}`)})
			if err := os.WriteFile(filepath.Join(req.CWD, "app.txt"), []byte("after\n"), 0o644); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "edit-1", ToolName: "edit", ToolOutput: "ok"})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已修改 app.txt。"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.CreateInProject(context.Background(), "proj-clean", ws)
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "修改 app.txt", nil, false, engModel)
		waitCond(t, updates, "Git 修改回合完成", func() bool {
			return view.Cancel == nil && len(view.Messages) >= 2 && view.Messages[len(view.Messages)-1].Done
		})
		drainUpdates(updates)

		if len(view.Messages) != 3 {
			t.Fatalf("期望 3 条消息 [user, toolStep, replyStep]，实际 len=%d", len(view.Messages))
		}
		if len(view.Messages[2].ToolCalls) != 0 {
			t.Fatalf("最终正文步不得混入 engine_changes 等工具调用: %+v", view.Messages[2].ToolCalls)
		}
		refs, ids := turnhost.CollectChangeRefsFromSeq(view, 0)
		if len(refs) == 0 || len(ids) != 1 {
			t.Fatalf("最终正文步的回合文件变更必须可被撤回收集: refs=%+v ids=%v", refs, ids)
		}

		delete(a.Views, sum.ID)
		sc.ShowSession(sum.ID)
		waitCond(t, updates, "SQLite 回放完成", func() bool {
			v := a.Views[sum.ID]
			return v != nil && !v.Loading
		})
		reloaded := a.Views[sum.ID]
		if len(reloaded.Messages) != 3 || len(reloaded.Messages[2].ToolCalls) != 0 {
			t.Fatalf("回放后最终正文步仍应无伪工具: len=%d", len(reloaded.Messages))
		}
		rRefs, rIDs := turnhost.CollectChangeRefsFromSeq(reloaded, 0)
		if len(rRefs) == 0 || len(rIDs) != 1 {
			t.Fatalf("回放后应保留可撤回快照引用: refs=%+v ids=%v", rRefs, rIDs)
		}
		if _, err := a.RT.Data.FileChanges.UndoFiles(sum.ID, ws, rIDs, nil); err != nil {
			t.Fatalf("UndoFiles 失败: %v", err)
		}
		if raw, err := os.ReadFile(filepath.Join(ws, "app.txt")); err != nil || string(raw) != "before\n" {
			t.Fatalf("撤回后 app.txt 未还原: got=%q err=%v", string(raw), err)
		}
	})
}
