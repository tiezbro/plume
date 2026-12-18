// session_ops_convergence_test.go 覆盖 M026（ApplyTruncatedHistory 局部补丁与 TurnStop 深拷贝）、
// M030（ApplyPersistedChatWorkspace 统一条件写入）与 M035（ForkAtMessageFor 登记、取消复位、来源/目标已删孤儿回收及失败重读）。
package sessionops

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestApplyPersistedChatWorkspace(t *testing.T) {
	if ApplyPersistedChatWorkspace(nil, "s1", "/tmp/ws") {
		t.Fatal("nil App 应返回 false")
	}

	a := &state.App{}
	a.ReplaceSessionList([]session.Summary{
		{ID: "s-loose", Title: "散聊", Model: "claude-sonnet-4"},
		{ID: "s-has-cwd", Title: "已有目录", CWD: "/existing"},
		{ID: "s-has-proj", Title: "已归属项目", ProjectID: "proj-1"},
	})
	baseRev := a.SessionListRevision()

	// 1. 无效参数、缺失目标、已有目录、已有项目均返回 false 且不推进修订号。
	for _, tc := range []struct {
		name string
		sid  string
		cwd  string
	}{
		{name: "blank_sid", sid: " ", cwd: "/tmp/ws"},
		{name: "blank_cwd", sid: "s-loose", cwd: " \t "},
		{name: "missing_session", sid: "s-missing", cwd: "/tmp/ws"},
		{name: "already_has_cwd", sid: "s-has-cwd", cwd: "/tmp/ws-new"},
		{name: "already_has_project", sid: "s-has-proj", cwd: "/tmp/ws-new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ApplyPersistedChatWorkspace(a, tc.sid, tc.cwd) {
				t.Fatalf("场景 %s 不应写入", tc.name)
			}
		})
	}
	if a.SessionListRevision() != baseRev {
		t.Fatalf("未实际写入不得推进修订号：got=%d want=%d", a.SessionListRevision(), baseRev)
	}

	// 2. 条件成立时写入修剪后的 CWD、保留其余字段、推进一次修订号；重复写入返回 false。
	if !ApplyPersistedChatWorkspace(a, "s-loose", "  /tmp/chat-ws/s-loose  ") {
		t.Fatal("空白散聊首次补写目录应返回 true")
	}
	if a.SessionListRevision() != baseRev+1 {
		t.Fatalf("成功补写应递增修订号：got=%d want=%d", a.SessionListRevision(), baseRev+1)
	}
	got, ok := a.FindSession("s-loose")
	if !ok || got.CWD != "/tmp/chat-ws/s-loose" || got.Title != "散聊" || got.Model != "claude-sonnet-4" || got.ProjectID != "" {
		t.Fatalf("补写目录后摘要字段不符：got=%+v ok=%v", got, ok)
	}
	if ApplyPersistedChatWorkspace(a, "s-loose", "/tmp/chat-ws/other") {
		t.Fatal("重复补写目录必须返回 false")
	}
	if a.SessionListRevision() != baseRev+1 {
		t.Fatalf("重复补写被拒不得再次推进修订号：got=%d want=%d", a.SessionListRevision(), baseRev+1)
	}
}

func TestApplyTruncatedHistoryPatchesSummaryAndClonesStop(t *testing.T) {
	a := &state.App{}
	a.ReplaceSessionList([]session.Summary{
		{
			ID:             "s1",
			Title:          "等待期间改过的新标题",
			TitleEdited:    true,
			Model:          "claude-opus-4",
			ThinkingEffort: "high",
			ProjectID:      "proj-9",
			CWD:            "/repo/proj-9",
			Pinned:         true,
			Unread:         true,
			Steward:        "steward-a",
			MessageCount:   10,
			UpdatedAt:      1000,
		},
	})
	revBefore := a.SessionListRevision()
	view := &state.SessionView{Id: "s1"}

	srcStop := &session.TurnStop{Reason: session.StopReasonError, Error: "rate limited", PreStart: true}
	updated := session.Summary{
		ID:           "s1",
		Title:        "旧数据库标题不应覆盖",
		Model:        "old-model",
		ProjectID:    "old-proj",
		Pinned:       false,
		MessageCount: 4,
		Stop:         srcStop,
		UpdatedAt:    2500,
	}
	ctxRec := session.ContextRecord{
		Runs:     []session.CompactionRun{{ID: "compact-1", Status: "done"}},
		Estimate: &session.ContextEstimate{SystemPrompt: 120},
	}

	ApplyTruncatedHistory(a, view, updated, ctxRec)
	if a.SessionListRevision() != revBefore+1 {
		t.Fatalf("ApplyTruncatedHistory 应经 PatchSessionSummary 推进修订号：got=%d want=%d", a.SessionListRevision(), revBefore+1)
	}

	// 1. 仅合并 MessageCount / Stop / UpdatedAt，保留等待期间的改名、模型、项目与侧栏属性。
	got, ok := a.FindSession("s1")
	if !ok {
		t.Fatal("s1 应仍存在于列表")
	}
	if got.MessageCount != 4 || got.UpdatedAt != 2500 || got.Stop == nil || got.Stop.Error != "rate limited" || !got.Stop.PreStart {
		t.Fatalf("截断字段合并结果异常：%+v", got)
	}
	if got.Title != "等待期间改过的新标题" || !got.TitleEdited || got.Model != "claude-opus-4" ||
		got.ThinkingEffort != "high" || got.ProjectID != "proj-9" || got.CWD != "/repo/proj-9" ||
		!got.Pinned || !got.Unread || got.Steward != "steward-a" {
		t.Fatalf("ApplyTruncatedHistory 不得覆盖非截断字段：%+v", got)
	}

	// 2. view.LastStop、Summary.Stop 与 updated.Stop 必须是三份完全独立的指针拷贝。
	if view.LastStop == nil || view.LastStop == srcStop || view.LastStop == got.Stop || got.Stop == srcStop {
		t.Fatalf("Stop 指针不得共享：src=%p view=%p summary=%p", srcStop, view.LastStop, got.Stop)
	}
	srcStop.Error = "mutated-src"
	view.LastStop.Error = "mutated-view"
	gotAfter, _ := a.FindSession("s1")
	if gotAfter.Stop == nil || gotAfter.Stop.Error != "rate limited" {
		t.Fatalf("改写入参或视图 LastStop 不得穿透到摘要 Stop：got=%+v", gotAfter.Stop)
	}
	if len(view.CompactionRuns) != 1 || view.ContextEstimate == nil || view.ContextEstimate.SystemPrompt != 120 {
		t.Fatalf("视图上下文未正确同步：runs=%+v est=%+v", view.CompactionRuns, view.ContextEstimate)
	}

	// 3. updated.Stop == nil 时清空两者。
	ApplyTruncatedHistory(a, view, session.Summary{ID: "s1", MessageCount: 0, UpdatedAt: 3000}, session.ContextRecord{})
	gotNil, _ := a.FindSession("s1")
	if view.LastStop != nil || gotNil.Stop != nil || gotNil.MessageCount != 0 {
		t.Fatalf("nil Stop 应清零视图与摘要 Stop：view=%+v sum=%+v", view.LastStop, gotNil.Stop)
	}
}

func TestForkAtMessageForConvergenceAndOrphanCleanup(t *testing.T) {
	ctx := context.Background()

	openStoreWithMsgs := func(t *testing.T) (*session.Store, session.Summary) {
		t.Helper()
		st, err := session.Open(ctx, filepath.Join(t.TempDir(), "fork.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		src, err := st.CreateWithOptions(ctx, session.CreateOptions{Title: "原会话"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Append(ctx, src.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一问"}}}); err != nil {
			t.Fatal(err)
		}
		if err := st.Append(ctx, src.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第一答"}}}); err != nil {
			t.Fatal(err)
		}
		return st, src
	}

	t.Run("success_inserts_via_collection_and_restores_user_draft", func(t *testing.T) {
		store, src := openStoreWithMsgs(t)
		rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

		var hookedSrc, hookedFork string
		rt.Ext.OnSessionForked = func(s, f string) {
			hookedSrc, hookedFork = s, f
		}
		a := &state.App{RT: rt, CurrentID: src.ID}
		a.ReplaceSessionList([]session.Summary{src})
		v, _ := a.EnsureSessionView(src.ID)
		userMsg := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Text: "第一问", Done: true}
		v.Messages = []*state.ChatMessage{userMsg}

		revBefore := a.SessionListRevision()
		var openedID string
		ForkAtMessageFor(a, src.ID, userMsg, func(id string) { openedID = id }, nil)

		if a.MainWindow().Confirms.ForkingSession {
			t.Fatal("分叉完成后必须复位 ForkingSession")
		}
		if openedID == "" || openedID == src.ID {
			t.Fatalf("应打开新分叉会话，got=%q", openedID)
		}
		if a.SessionListRevision() != revBefore+1 || len(a.Sessions) != 2 || a.Sessions[0].ID != openedID {
			t.Fatalf("新分叉会话应经 InsertSessionSummary 插入首位：rev=%d->%d sessions=%+v", revBefore, a.SessionListRevision(), a.Sessions)
		}
		if hookedSrc != src.ID || hookedFork != openedID {
			t.Fatalf("OnSessionForked 回调未正确触发：got=(%q,%q)", hookedSrc, hookedFork)
		}
		if draft := a.SavedSessionDraft(openedID); draft.Text != "第一问" {
			t.Fatalf("用户消息分叉应将正文恢复到新会话草稿，got=%+v", draft)
		}
	})

	t.Run("life_ctx_cancelled_resets_forking_flag_in_async_and_sync", func(t *testing.T) {
		for _, asyncMode := range []bool{false, true} {
			store, src := openStoreWithMsgs(t)
			uiCh := make(chan func(), 4)
			opts := state.RuntimeOptions{DataDir: t.TempDir(), Store: store}
			if asyncMode {
				opts.Dispatch = func(fn func()) { uiCh <- fn }
			}
			rt := state.NewRuntime(opts)
			t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
			rt.LifeCancel()

			a := &state.App{RT: rt, CurrentID: src.ID}
			a.ReplaceSessionList([]session.Summary{src})
			v, _ := a.EnsureSessionView(src.ID)
			replyMsg := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Text: "第一答", Done: true}
			v.Messages = []*state.ChatMessage{replyMsg}

			ForkAtMessageFor(a, src.ID, replyMsg, nil, nil)
			if asyncMode {
				select {
				case fn := <-uiCh:
					fn()
				case <-time.After(3 * time.Second):
					t.Fatal("异步取消路径等待 UI 复位回流超时")
				}
			}
			if a.MainWindow().Confirms.ForkingSession {
				t.Fatalf("lifeCtx 已取消时必须复位 ForkingSession（async=%v）", asyncMode)
			}
			if len(a.PendingToasts) == 0 {
				t.Fatalf("lifeCtx 取消退出应提示错误 Toast（async=%v）", asyncMode)
			}
			list, err := store.List(ctx)
			if err != nil || len(list) != 1 {
				t.Fatalf("取消前不应产生孤儿分叉会话（async=%v）：list=%+v err=%v", asyncMode, list, err)
			}
		}
	})

	t.Run("source_disposed_before_apply_discards_ui_and_deletes_orphan", func(t *testing.T) {
		store, src := openStoreWithMsgs(t)
		uiCh := make(chan func(), 8)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { uiCh <- fn },
		})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

		a := &state.App{RT: rt, CurrentID: src.ID}
		a.ReplaceSessionList([]session.Summary{src})
		v, _ := a.EnsureSessionView(src.ID)
		replyMsg := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Text: "第一答", Done: true}
		v.Messages = []*state.ChatMessage{replyMsg}

		opened := false
		ForkAtMessageFor(a, src.ID, replyMsg, func(string) { opened = true }, nil)

		var applyFn func()
		select {
		case applyFn = <-uiCh:
		case <-time.After(3 * time.Second):
			t.Fatal("等待分叉后台完成超时")
		}
		// 在 UI apply 执行前标记来源视图已释放并摘除，模拟来源会话已被删除。
		v.Disposed = true
		a.DetachSessionView(src.ID, v)

		deletedCh := make(chan string, 2)
		unsub := store.OnDeleted(func(id string) { deletedCh <- id })
		defer unsub()

		applyFn()

		if a.MainWindow().Confirms.ForkingSession {
			t.Fatal("来源已删路径必须复位 ForkingSession")
		}
		if opened || len(a.Sessions) != 1 {
			t.Fatalf("来源已删时必须丢弃晚到 UI 登记：opened=%v sessions=%+v", opened, a.Sessions)
		}
		select {
		case orphanID := <-deletedCh:
			if orphanID == "" || orphanID == src.ID {
				t.Fatalf("回收的孤儿 ID 异常：%q", orphanID)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("等待孤儿分叉记录异步删库超时")
		}
		list, err := store.List(ctx)
		if err != nil || len(list) != 1 || list[0].ID != src.ID {
			t.Fatalf("孤儿分叉记录回收后库中仅应剩原会话：list=%+v err=%v", list, err)
		}
	})

	t.Run("source_disposed_orphan_delete_failure_reports_and_reloads", func(t *testing.T) {
		store, src := openStoreWithMsgs(t)
		uiCh := make(chan func(), 8)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { uiCh <- fn },
		})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

		reloaded := 0
		a := &state.App{RT: rt, CurrentID: src.ID}
		a.ReplaceSessionList([]session.Summary{src})
		v, _ := a.EnsureSessionView(src.ID)
		replyMsg := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Text: "第一答", Done: true}
		v.Messages = []*state.ChatMessage{replyMsg}

		ForkAtMessageFor(a, src.ID, replyMsg, nil, func() { reloaded++ })

		var applyFn func()
		select {
		case applyFn = <-uiCh:
		case <-time.After(3 * time.Second):
			t.Fatal("等待分叉后台完成超时")
		}
		// 来源已删且关闭数据库，令随后的孤儿删库确定性失败。
		v.Disposed = true
		a.DetachSessionView(src.ID, v)
		_ = store.Close()

		applyFn()

		select {
		case reportFn := <-uiCh:
			reportFn()
		case <-time.After(3 * time.Second):
			t.Fatal("等待孤儿删库失败回流超时")
		}
		if a.MainWindow().Confirms.ForkingSession {
			t.Fatal("删库失败路径 ForkingSession 应已复位")
		}
		if reloaded != 1 || len(a.PendingToasts) == 0 {
			t.Fatalf("孤儿删库失败必须报告错误并触发重读：reloaded=%d toasts=%d", reloaded, len(a.PendingToasts))
		}
	})

	t.Run("target_deleted_before_apply_discards_ui_registration", func(t *testing.T) {
		store, src := openStoreWithMsgs(t)
		uiCh := make(chan func(), 8)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { uiCh <- fn },
		})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

		a := &state.App{RT: rt, CurrentID: src.ID}
		a.ReplaceSessionList([]session.Summary{src})
		v, _ := a.EnsureSessionView(src.ID)
		replyMsg := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Text: "第一答", Done: true}
		v.Messages = []*state.ChatMessage{replyMsg}

		opened := false
		ForkAtMessageFor(a, src.ID, replyMsg, func(string) { opened = true }, nil)

		var applyFn func()
		select {
		case applyFn = <-uiCh:
		case <-time.After(3 * time.Second):
			t.Fatal("等待分叉后台完成超时")
		}
		// 定位刚生成的分叉目标并在 UI apply 前删除之。
		list, err := store.List(ctx)
		if err != nil || len(list) != 2 {
			t.Fatalf("分叉后库中应有 2 条会话，got=%+v err=%v", list, err)
		}
		var forkedID string
		for _, item := range list {
			if item.ID != src.ID {
				forkedID = item.ID
			}
		}
		if err := store.Delete(ctx, forkedID); err != nil {
			t.Fatal(err)
		}

		applyFn()

		if a.MainWindow().Confirms.ForkingSession {
			t.Fatal("目标已删路径必须复位 ForkingSession")
		}
		if opened || len(a.Sessions) != 1 || a.Sessions[0].ID != src.ID {
			t.Fatalf("目标已删时不得登记晚到分叉会话：opened=%v sessions=%+v", opened, a.Sessions)
		}
	})

	t.Run("concurrent_reload_already_present_dedupes_and_still_opens_and_restores_draft", func(t *testing.T) {
		store, src := openStoreWithMsgs(t)
		uiCh := make(chan func(), 8)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { uiCh <- fn },
		})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

		a := &state.App{RT: rt, CurrentID: src.ID}
		a.ReplaceSessionList([]session.Summary{src})
		v, _ := a.EnsureSessionView(src.ID)
		userMsg := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Text: "第一问", Done: true}
		v.Messages = []*state.ChatMessage{userMsg}

		var openedIDs []string
		ForkAtMessageFor(a, src.ID, userMsg, func(id string) { openedIDs = append(openedIDs, id) }, nil)

		var applyFn func()
		select {
		case applyFn = <-uiCh:
		case <-time.After(3 * time.Second):
			t.Fatal("等待分叉后台完成超时")
		}
		// 模拟并发 ReloadSessions 在 apply() 之前已将新分叉会话载入 a.Sessions。
		reloadedList, err := store.List(ctx)
		if err != nil || len(reloadedList) != 2 {
			t.Fatalf("分叉后库中应有 2 条会话，got=%+v err=%v", reloadedList, err)
		}
		var forkedID string
		for _, item := range reloadedList {
			if item.ID != src.ID {
				forkedID = item.ID
			}
		}
		a.ReplaceSessionList(reloadedList)
		revAfterReload := a.SessionListRevision()

		applyFn()

		if a.MainWindow().Confirms.ForkingSession {
			t.Fatal("并发重读命中后必须复位 ForkingSession")
		}
		if len(a.Sessions) != 2 || a.SessionListRevision() != revAfterReload {
			t.Fatalf("并发重读已载入时不得重复插行或无效推进修订号：len=%d rev=%d->%d", len(a.Sessions), revAfterReload, a.SessionListRevision())
		}
		if len(openedIDs) != 1 || openedIDs[0] != forkedID {
			t.Fatalf("并发重读已载入时仍必须打开新分叉会话一次：got=%v want=[%s]", openedIDs, forkedID)
		}
		if draft := a.SavedSessionDraft(forkedID); draft.Text != "第一问" {
			t.Fatalf("并发重读已载入时仍必须恢复用户消息草稿：got=%+v", draft)
		}
	})
}
