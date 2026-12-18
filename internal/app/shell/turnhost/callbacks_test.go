// callbacks_test.go 验证外部引擎工具完成携带 DiffPath 或 Changes 时自动触发工作区刷新。
package turnhost

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestApplyToolDoneRefreshesWorkspaceForExternalDiffAndChanges(t *testing.T) {
	cwd := t.TempDir()

	newDeps := func(onSync func(force bool)) (CallbackDeps, *state.App, *state.ChatMessage) {
		view := &state.SessionView{Id: "s-1"}
		reply := &state.ChatMessage{Id: 1}
		curReply := reply
		app := &state.App{
			CurrentID: "s-1",
			Sessions:  []session.Summary{{ID: "s-1", CWD: cwd}},
			Views:     map[string]*state.SessionView{"s-1": view},
			Composer: state.ComposerUIState{
				FileExistCWD: cwd,
			},
		}
		deps := CallbackDeps{
			App: app,
			Host: &Host{
				WorkspaceOps: WorkspaceOps{
					SyncOpenPanelsWorkspace: onSync,
				},
			},
			View:            view,
			CurReply:        &curReply,
			ScopeCWD:        cwd,
			SessionID:       "s-1",
			Update:          func(fn func()) { fn() },
			UpdateAndNotify: func(fn func()) { fn() },
			NewMessage: func(mine bool, text string, at time.Time) *state.ChatMessage {
				return &state.ChatMessage{Mine: mine, Text: text}
			},
			MarkWaitingRetries: func(*state.ChatMessage, string) {},
			RecordRetryWaiting: func(*state.ChatMessage, llm.RetryNotice, time.Time) {},
			RecordTouchedFile:  func(*state.SessionView, string, string, json.RawMessage, string) {},
		}
		return deps, app, reply
	}

	t.Run("external tool with DiffPath triggers workspace refresh", func(t *testing.T) {
		syncCount := 0
		gotForce := false
		deps, _, reply := newDeps(func(force bool) {
			syncCount++
			gotForce = force
		})
		cb := BuildTurnCallbacks(deps)
		cb.OnToolDone(
			llm.Content{ID: "tc-1", Name: "edit_file", Input: json.RawMessage(`{"path":"src/main.go"}`)},
			llm.Content{
				ToolUseID: "tc-1",
				Name:      "edit_file",
				DiffPath:  "src/main.go",
				DiffOld:   "old\n",
				DiffNew:   "new\nline2\n",
			},
		)
		if syncCount != 1 || !gotForce {
			t.Fatalf("携带 DiffPath 的外部工具完成应强制刷新工作区面板: syncCount=%d force=%v", syncCount, gotForce)
		}
		if len(reply.ToolCalls) != 1 || reply.ToolCalls[0].DiffAdded != 2 || reply.ToolCalls[0].DiffRemoved != 1 {
			t.Fatalf("应记录 Diff 增删统计: got=%+v", reply.ToolCalls)
		}
	})

	t.Run("external tool with Changes triggers workspace refresh", func(t *testing.T) {
		syncCount := 0
		deps, app, _ := newDeps(func(force bool) {
			if force {
				syncCount++
			}
		})
		cb := BuildTurnCallbacks(deps)
		cb.OnToolDone(
			llm.Content{ID: "tc-2", Name: "apply_patch", Input: json.RawMessage(`{"path":"README.md"}`)},
			llm.Content{
				ToolUseID: "tc-2",
				Name:      "apply_patch",
				Changes:   &llm.FileChangeRef{IDs: []string{"chg-1"}},
			},
		)
		if syncCount != 1 {
			t.Fatalf("携带非空 Changes 的外部工具完成应刷新工作区面板: syncCount=%d", syncCount)
		}
		if app.AgentRuntime.Workflow.Delivery == nil {
			t.Fatal("携带 Changes 时应初始化并推进交付版本")
		}
	})

	t.Run("errored or readonly external tools do not refresh workspace", func(t *testing.T) {
		syncCount := 0
		deps, _, _ := newDeps(func(bool) { syncCount++ })
		cb := BuildTurnCallbacks(deps)

		// 失败工具不刷新。
		cb.OnToolDone(
			llm.Content{ID: "tc-err", Name: "edit_file"},
			llm.Content{ToolUseID: "tc-err", Name: "edit_file", DiffPath: "src/main.go", IsError: true},
		)
		// 只读工具且无 DiffPath/Changes 不刷新。
		cb.OnToolDone(
			llm.Content{ID: "tc-ro", Name: "read_file", Input: json.RawMessage(`{"path":"src/main.go"}`)},
			llm.Content{ToolUseID: "tc-ro", Name: "read_file", Result: "ok"},
		)
		// 空 Changes 切片不刷新。
		cb.OnToolDone(
			llm.Content{ID: "tc-empty-chg", Name: "apply_patch"},
			llm.Content{ToolUseID: "tc-empty-chg", Name: "apply_patch", Changes: &llm.FileChangeRef{}},
		)
		if syncCount != 0 {
			t.Fatalf("失败/只读/空 Changes 的外部工具不应触发工作区刷新: syncCount=%d", syncCount)
		}
	})

	t.Run("tool_done updates delayed input and name on existing tool entry", func(t *testing.T) {
		deps, _, reply := newDeps(func(bool) {})
		cb := BuildTurnCallbacks(deps)
		cb.OnToolStart(llm.Content{ID: "tc-delay", Name: "", Input: json.RawMessage(`{}`)})
		if len(reply.ToolCalls) != 1 || string(reply.ToolCalls[0].Input) != `{}` {
			t.Fatalf("OnToolStart 初始状态不符: %+v", reply.ToolCalls)
		}
		cb.OnToolDone(
			llm.Content{ID: "tc-delay", Name: "edit_file", Input: json.RawMessage(`{"path":"foo.go"}`)},
			llm.Content{ToolUseID: "tc-delay", Name: "edit_file", Result: "ok"},
		)
		if string(reply.ToolCalls[0].Input) != `{"path":"foo.go"}` {
			t.Fatalf("OnToolDone 必须实时回填延迟到达的 Input，got=%s", string(reply.ToolCalls[0].Input))
		}
		if reply.ToolCalls[0].Name != "edit_file" {
			t.Fatalf("OnToolDone 必须实时更新延迟到达的 Name，got=%q", reply.ToolCalls[0].Name)
		}
	})

	t.Run("cross_step_tool_output_and_done_update_original_step_in_place", func(t *testing.T) {
		deps, _, step1 := newDeps(func(bool) {})
		step1.Seq = 1
		step2 := &state.ChatMessage{Id: 2, Text: "后续正文"}
		deps.View.Messages = []*state.ChatMessage{
			{Id: 0, Seq: 0, Mine: true, Text: "提问", Done: true},
			step1,
			step2,
		}
		cb := BuildTurnCallbacks(deps)
		cb.OnToolStart(llm.Content{ID: "tc-bg", Name: "bash", Input: json.RawMessage(`{"command":"sleep 1"}`)})
		// 切到第 2 步正文消息后，再收到原第 1 步工具的输出与完成事件。
		*deps.CurReply = step2
		cb.OnToolOutputDelta("tc-bg", "running...\n")
		cb.OnToolDone(
			llm.Content{ID: "tc-bg", Name: "bash", Input: json.RawMessage(`{"command":"sleep 1"}`)},
			llm.Content{ToolUseID: "tc-bg", Name: "bash", Result: "all done"},
		)
		if len(step1.ToolCalls) != 1 || !step1.ToolCalls[0].Done || step1.ToolCalls[0].LiveOutput != "running...\n" || step1.ToolCalls[0].Result != "all done" {
			t.Fatalf("跨步事件应回填到原工具步: got=%+v", step1.ToolCalls)
		}
		if len(step2.ToolCalls) != 0 {
			t.Fatalf("跨步事件不得污染当前正文步: got=%+v", step2.ToolCalls)
		}
	})

	t.Run("on_warning_dedups_truncates_and_suppresses_subsession", func(t *testing.T) {
		deps, app, _ := newDeps(func(bool) {})
		cb := BuildTurnCallbacks(deps)
		longMsg := "line1\n" + strings.Repeat("警", 220)
		cb.OnWarning(longMsg)
		cb.OnWarning(longMsg)
		if len(app.PendingToasts) != 1 {
			t.Fatalf("重复告警应按去重 ID 合并，got=%d toasts", len(app.PendingToasts))
		}
		if gotRunes := len([]rune(app.PendingToasts[0].Title)); gotRunes > 180 || strings.Contains(app.PendingToasts[0].Title, "\n") {
			t.Fatalf("告警 Toast 应压单行且截断至 180 字符内，got len=%d title=%q", gotRunes, app.PendingToasts[0].Title)
		}
		// 后台子会话不得弹全局 Toast。
		subDeps, subApp, _ := newDeps(func(bool) {})
		subDeps.SessionID = "sub-1"
		subApp.Sessions = append(subApp.Sessions, session.Summary{ID: "sub-1", ParentSessionID: "s-1", Owner: "subagents"})
		BuildTurnCallbacks(subDeps).OnWarning("background warning")
		if len(subApp.PendingToasts) != 0 {
			t.Fatalf("后台子会话告警不应弹出全局 Toast，got=%+v", subApp.PendingToasts)
		}
	})
}

func TestStreamCallbacksSyncStreamAndChatSignals(t *testing.T) {
	view := &state.SessionView{Id: "s-stream"}
	reply := &state.ChatMessage{Id: 1}
	stream := reply.EnsureStream()
	curReply := reply
	app := &state.App{
		CurrentID: "s-stream",
		Views:     map[string]*state.SessionView{"s-stream": view},
	}
	chatSig := app.Signals.Signal(kit.DomainChat)
	cb := BuildTurnCallbacks(CallbackDeps{
		App:             app,
		View:            view,
		CurReply:        &curReply,
		SessionID:       "s-stream",
		Update:          func(fn func()) { fn() },
		UpdateAndNotify: func(fn func()) { fn() },
		NewMessage: func(mine bool, text string, _ time.Time) *state.ChatMessage {
			return &state.ChatMessage{Mine: mine, Text: text}
		},
		MarkWaitingRetries: func(*state.ChatMessage, string) {},
		RecordRetryWaiting: func(*state.ChatMessage, llm.RetryNotice, time.Time) {},
		RecordTouchedFile:  func(*state.SessionView, string, string, json.RawMessage, string) {},
	})

	cb.OnThinking("step-1")
	if stream.Thinking.Peek() != "step-1" || stream.Progress.Peek() == 0 {
		t.Fatalf("OnThinking 应同步流式思考信号: thinking=%q progress=%d", stream.Thinking.Peek(), stream.Progress.Peek())
	}
	afterFirstThink := chatSig.Peek()
	cb.OnThinking(" more")
	if stream.Thinking.Peek() != "step-1 more" || chatSig.Peek() != afterFirstThink {
		t.Fatalf("连续思考增量应走 StreamSignals 热路径，不触发无关全聊域重绘: rev=%d->%d", afterFirstThink, chatSig.Peek())
	}

	cb.OnText("hello")
	afterFirstWord := chatSig.Peek()
	if stream.Text.Peek() != "hello" || afterFirstWord <= afterFirstThink {
		t.Fatalf("首字应同步 StreamSignals 并通知 DomainChat: text=%q rev=%d->%d", stream.Text.Peek(), afterFirstThink, afterFirstWord)
	}
	cb.OnText(" world")
	if stream.Text.Peek() != "hello world" || chatSig.Peek() != afterFirstWord {
		t.Fatalf("中间文本增量应仅推 StreamSignals: text=%q rev=%d->%d", stream.Text.Peek(), afterFirstWord, chatSig.Peek())
	}

	cb.OnStepStart(1, 2)
	if !stream.Done.Peek() || chatSig.Peek() <= afterFirstWord || curReply == reply {
		t.Fatalf("OnStepStart 应将旧步流式信号置 Done 并切换新步通知 DomainChat: done=%v rev=%d->%d", stream.Done.Peek(), afterFirstWord, chatSig.Peek())
	}
}

func TestBackgroundSubagentStreamDeltasDoNotSpamDomainChat(t *testing.T) {
	parentView := &state.SessionView{Id: "parent-sess"}
	app := &state.App{
		CurrentID: "parent-sess",
		Views:     map[string]*state.SessionView{"parent-sess": parentView},
	}
	chatSig := app.Signals.Signal(kit.DomainChat)
	baseRev := chatSig.Peek()

	type subFixture struct {
		view  *state.SessionView
		reply *state.ChatMessage
		cb    agent.TurnCallbacks
	}
	subs := make([]subFixture, 4)
	for i := range subs {
		sid := "sub-bg-" + string(rune('1'+i))
		v := &state.SessionView{Id: sid}
		r := &state.ChatMessage{Id: 100 + i}
		cur := r
		app.Views[sid] = v
		cb := BuildTurnCallbacks(CallbackDeps{
			App:             app,
			View:            v,
			CurReply:        &cur,
			SessionID:       sid,
			Update:          func(fn func()) { fn() },
			UpdateAndNotify: func(fn func()) { fn() },
			NewMessage: func(mine bool, text string, _ time.Time) *state.ChatMessage {
				return &state.ChatMessage{Mine: mine, Text: text}
			},
			MarkWaitingRetries: func(*state.ChatMessage, string) {},
			RecordRetryWaiting: func(*state.ChatMessage, llm.RetryNotice, time.Time) {},
			RecordTouchedFile:  func(*state.SessionView, string, string, json.RawMessage, string) {},
		})
		subs[i] = subFixture{view: v, reply: r, cb: cb}
	}

	// 4 个后台不可见子代理（cur.Stream == nil）并发各推 500 思考 + 500 正文 + 200 工具参数 + 200 工具输出（共 5600 次 delta）。
	for idx := range subs {
		s := &subs[idx]
		s.cb.OnToolUseStart("tc-1", "write")
		for k := 0; k < 500; k++ {
			s.cb.OnThinking("思")
		}
		for k := 0; k < 500; k++ {
			s.cb.OnText("文")
		}
		for k := 0; k < 200; k++ {
			s.cb.OnToolUseDelta("tc-1", `{"content":"x"}`)
			s.cb.OnToolOutputDelta("tc-1", "line\n")
		}
	}

	notifies := chatSig.Peek() - baseRev
	// 每个子代理仅 OnToolUseStart(1) + firstThink(1) + firstWord(1) = 3 次，4 个共 12 次；旧代码会狂轰 5600+ 次。
	if notifies > 16 {
		t.Fatalf("后台不可见子代理 5600 次流式 delta 绝不可轰炸全局 DomainChat：实际通知 %d 次", notifies)
	}
	for idx, s := range subs {
		if len([]rune(s.reply.Thinking)) != 500 || len([]rune(s.reply.Text)) != 500 {
			t.Fatalf("子代理 %d 内存内容必须完整无损：think=%d text=%d", idx, len([]rune(s.reply.Thinking)), len([]rune(s.reply.Text)))
		}
		if len(s.reply.ToolCalls) != 1 || s.reply.ToolCalls[0].LiveOutput == "" {
			t.Fatalf("子代理 %d 工具输出应完整保留在内存", idx)
		}
	}
}

func TestBuildApproverTimeoutWrapsDeadlineExceeded(t *testing.T) {
	var canceledID string
	app := &state.App{}
	approver := BuildApprover(CallbackDeps{
		App:             app,
		SessionID:       "s-timeout",
		ApprovalTimeout: 20 * time.Millisecond,
		Host: &Host{
			CancelApproval: func(id string) {
				canceledID = id
			},
		},
		UpdateAndNotify: func(fn func()) { fn() },
	})

	dec, err := approver(context.Background(), agent.ApprovalRequest{
		ID:       "apr-timeout-1",
		ToolName: "bash",
	})
	if dec != agent.DecisionDeny {
		t.Fatalf("expected DecisionDeny on approval timeout, got %v", dec)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("approval timeout must wrap context.DeadlineExceeded, got %v", err)
	}
	if canceledID != "apr-timeout-1" {
		t.Fatalf("expected CancelApproval called for apr-timeout-1, got %q", canceledID)
	}
}

func TestBuildApproverStewardFailClosedAndNoUIRace(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	ses, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "steward-ses", Steward: "com.demo.st"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 当后台 DB 报错（关闭 Store）时，DecisionAlwaysAllow 必须 fail-closed 降级为 DecisionAllowOnce。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	app := &state.App{
		RT: &state.Runtime{
			Data: &state.DataHub{Store: store},
			Ext:  &state.ExtensionHub{},
		},
	}
	var observedAllowAlways bool
	approver := BuildApprover(CallbackDeps{
		App:             app,
		SessionID:       ses.ID,
		ApprovalTimeout: time.Second,
		UpdateAndNotify: func(fn func()) {
			fn()
			if len(app.AgentRuntime.Approvals) > 0 {
				pa := app.AgentRuntime.Approvals[len(app.AgentRuntime.Approvals)-1]
				observedAllowAlways = pa.Req.AllowAlways
				pa.RespCh <- agent.DecisionAlwaysAllow
			}
		},
	})
	dec, err := approver(ctx, agent.ApprovalRequest{
		ID:          "apr-failclosed",
		SessionID:   ses.ID,
		ToolName:    "bash",
		AllowAlways: true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if observedAllowAlways {
		t.Fatal("DB 查验失败时应 fail-closed 剥离 AllowAlways")
	}
	if dec != agent.DecisionAllowOnce {
		t.Fatalf("DB 查验失败时 DecisionAlwaysAllow 必须 fail-closed 降级为 DecisionAllowOnce，got=%v", dec)
	}

	// 2. 并发改写主线程 UI Steward.Active 横幅态时，后台 BuildApprover 绝不得触碰 UI 字段导致 -race 竞态。
	store2, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store2.Close() })
	plainSes, err := store2.CreateWithOptions(ctx, session.CreateOptions{Title: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	app2 := &state.App{
		RT: &state.Runtime{
			Data: &state.DataHub{Store: store2},
			Ext:  &state.ExtensionHub{},
		},
	}
	uiCh := make(chan func(), 16)
	stopUI := make(chan struct{})
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		for {
			select {
			case fn := <-uiCh:
				fn()
			case <-stopUI:
				return
			default:
				// 模拟主线程持续刷新 Steward 横幅 UI 字段。
				app2.AgentRuntime.Steward.Active = !app2.AgentRuntime.Steward.Active
			}
		}
	}()
	approver2 := BuildApprover(CallbackDeps{
		App:             app2,
		SessionID:       plainSes.ID,
		ApprovalTimeout: time.Second,
		UpdateAndNotify: func(fn func()) {
			uiCh <- func() {
				fn()
				if len(app2.AgentRuntime.Approvals) > 0 {
					pa := app2.AgentRuntime.Approvals[len(app2.AgentRuntime.Approvals)-1]
					pa.RespCh <- agent.DecisionAlwaysAllow
				}
			}
		},
	})
	for i := 0; i < 10; i++ {
		if _, err := approver2(ctx, agent.ApprovalRequest{
			ID:          "apr-norace",
			SessionID:   plainSes.ID,
			ToolName:    "bash",
			AllowAlways: true,
		}); err != nil {
			close(stopUI)
			<-uiDone
			t.Fatalf("approver2 failed: %v", err)
		}
	}
	close(stopUI)
	<-uiDone
}
