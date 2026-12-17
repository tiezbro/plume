// session_reload_regression_test.go 回归列表读盘回包与后续模型选择、属性更新的交错。
package sessionctl_test

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"plume/internal/app/chat/modelmenu"
	"plume/internal/app/shell/sessionctl"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestReloadSessionsPreservesNewerSelectionsAndRefreshesOtherFields(t *testing.T) {
	for _, selection := range []struct {
		name   string
		model  bool
		effort bool
	}{
		{name: "model", model: true},
		{name: "effort", effort: true},
		{name: "both", model: true, effort: true},
	} {
		for _, completed := range []bool{false, true} {
			phase := "pending"
			if completed {
				phase = "committed"
			}
			t.Run(selection.name+"/"+phase, func(t *testing.T) {
				a, store, ctrl, updates := newSessionReloadHarness(t)
				ctx := context.Background()
				original := a.Sessions[0]
				removed, err := store.Create(ctx)
				if err != nil {
					t.Fatal(err)
				}
				ctrl.ReloadSessions()
				staleReload := nextSessionReloadUpdate(t, updates)

				// 列表已经读出旧选择，控制写队列使旧回包分别晚于乐观更新或写入确认。
				release := make(chan struct{})
				t.Cleanup(func() {
					select {
					case <-release:
					default:
						close(release)
					}
				})
				if !a.RT.Data.DBWriter.Submit(func() { <-release }) {
					t.Fatal("写队列拒绝测试屏障")
				}
				host := &modelmenu.Host{SaveSelection: ctrl.SaveSelection}
				wantModel, wantHarness, wantEffort := original.Model, original.HarnessID, original.ThinkingEffort
				if selection.model {
					modelmenu.ChooseModel(a, host, 1)
					wantModel, wantHarness = a.Models[1].Id, a.Models[1].AgentID
				}
				if selection.effort {
					modelmenu.ChooseThinkingEffortForCurrent(a, host, llm.ThinkingHigh)
					wantEffort = string(llm.ThinkingHigh)
				}
				if _, err := store.Rename(ctx, original.ID, "列表刷新后应显示的新标题"); err != nil {
					t.Fatal(err)
				}
				if _, err := store.SetPinned(ctx, original.ID, true); err != nil {
					t.Fatal(err)
				}
				if _, err := store.Create(ctx); err != nil {
					t.Fatal(err)
				}
				if err := store.Delete(ctx, removed.ID); err != nil {
					t.Fatal(err)
				}
				if completed {
					close(release)
					a.RT.FlushDB()
					for len(updates) > 0 {
						(<-updates)()
					}
				}

				staleReload()
				assertReloadSelection(t, a, original.ID, wantModel, wantHarness, wantEffort)
				if !completed {
					close(release)
				}
				a.RT.FlushDB()
				want, err := store.List(ctx)
				if err != nil {
					t.Fatal(err)
				}
				for !reflect.DeepEqual(a.Sessions, want) {
					nextSessionReloadUpdate(t, updates)()
					assertReloadSelection(t, a, original.ID, wantModel, wantHarness, wantEffort)
				}
			})
		}
	}
}

func TestReloadSessionsKeepsLatestRequestedSnapshot(t *testing.T) {
	a, store, ctrl, updates := newSessionReloadHarness(t)
	id := a.Sessions[0].ID
	ctrl.ReloadSessions()
	older := nextSessionReloadUpdate(t, updates)
	updated, err := store.Rename(context.Background(), id, "第二次列表刷新取得的新标题")
	if err != nil {
		t.Fatal(err)
	}
	ctrl.ReloadSessions()
	nextSessionReloadUpdate(t, updates)()
	older()
	if len(a.Sessions) != 1 || a.Sessions[0].Title != updated.Title || !a.Sessions[0].TitleEdited {
		t.Fatalf("较早列表回包覆盖了较新请求: %+v", a.Sessions)
	}
}

func TestReloadSessionsReadsAfterPendingSelectionWrites(t *testing.T) {
	a, store, ctrl, updates := newSessionReloadHarness(t)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	if !a.RT.Data.DBWriter.Submit(func() { <-release }) {
		t.Fatal("写队列拒绝测试屏障")
	}
	host := &modelmenu.Host{SaveSelection: ctrl.SaveSelection}
	modelmenu.ChooseModel(a, host, 1)
	modelmenu.ChooseThinkingEffortForCurrent(a, host, llm.ThinkingHigh)
	ctrl.ReloadSessions()
	close(release)
	a.RT.FlushDB()
	for len(updates) > 0 {
		(<-updates)()
	}
	want, err := store.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Sessions, want) {
		t.Fatalf("刷新未读取此前接收的模型与档位写入: got=%+v want=%+v", a.Sessions, want)
	}
	assertReloadSelection(t, a, want[0].ID, a.Models[1].Id, a.Models[1].AgentID, "high")
}

func newSessionReloadHarness(t *testing.T) (*state.App, *session.Store, *sessionctl.Controller, chan func()) {
	t.Helper()
	dir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	original, err := store.CreateWithOptions(context.Background(), session.CreateOptions{Model: "native/initial", ThinkingEffort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	updates := make(chan func(), 32)
	rt := state.NewRuntime(state.RuntimeOptions{Store: store, Dispatch: func(fn func()) { updates <- fn }})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT: rt, CurrentID: original.ID, Sessions: []session.Summary{original},
		Models: []state.ComposerModel{
			{Id: original.Model},
			{Id: "external/new", AgentID: "external", PluginID: "example.engine"},
		},
	}
	a.EnsurePanes().Primary.SessionID = original.ID
	return a, store, sessionctl.New(a), updates
}

func nextSessionReloadUpdate(t *testing.T, updates <-chan func()) func() {
	t.Helper()
	select {
	case update := <-updates:
		return update
	case <-time.After(5 * time.Second):
		t.Fatal("等待列表或选择回包超时")
		return nil
	}
}

func assertReloadSelection(t *testing.T, a *state.App, id, model, harness, effort string) {
	t.Helper()
	got, found := a.FindSession(id)
	if !found || got.Model != model || got.HarnessID != harness || got.ThinkingEffort != effort {
		t.Fatalf("列表回包覆盖了较新选择: found=%v model=%q harness=%q effort=%q want=%q/%q/%q", found, got.Model, got.HarnessID, got.ThinkingEffort, model, harness, effort)
	}
}

func TestU03SessionReloadSelectionInterleaveAndFailure(t *testing.T) {
	t.Run("interleaved_insert_delete_pin_and_selection_only_publishes_latest", func(t *testing.T) {
		a, store, ctrl, updates := newSessionReloadHarness(t)
		ctx := context.Background()
		a.SessionList = sidebarsess.NewSessionListState()
		ctrl.SidebarProj = &sidebarproj.Host{}

		original := a.Sessions[0]
		toDelete, err := store.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(toDelete, len(a.Sessions))

		// 发起旧重读并扣住其 UI 回包。
		ctrl.ReloadSessions()
		staleReload := nextSessionReloadUpdate(t, updates)

		// 在旧重读回流前交错执行：新增、删除、置顶与模型写入。
		added, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "并发新增会话"})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(added, 0)

		if err := store.Delete(ctx, toDelete.ID); err != nil {
			t.Fatal(err)
		}
		ctrl.CleanupDeletedSessions([]string{toDelete.ID}, nil)

		if _, err := store.SetPinned(ctx, original.ID, true); err != nil {
			t.Fatal(err)
		}
		a.PatchSessionSummary(original.ID, func(row *session.Summary) { row.Pinned = true })

		host := &modelmenu.Host{SaveSelection: ctrl.SaveSelection}
		modelmenu.ChooseModel(a, host, 1)
		a.RT.FlushDB()
		for len(updates) > 0 {
			(<-updates)()
		}

		// 放行旧快照：必须因修订号变化丢弃旧快照并仅重排最新重读，不能复活已删或吞掉新增/置顶/模型。
		staleReload()
		if _, found := a.FindSession(toDelete.ID); found {
			t.Fatal("旧重读回包不得复活已删除会话")
		}
		if _, found := a.FindSession(added.ID); !found {
			t.Fatal("旧重读回包不得吞掉并发新增会话")
		}
		if got, ok := a.FindSession(original.ID); !ok || !got.Pinned || got.Model != a.Models[1].Id {
			t.Fatalf("旧重读回包不得覆盖置顶与模型选择: ok=%v got=%+v", ok, got)
		}

		a.RT.FlushDB()
		want, err := store.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for !reflect.DeepEqual(a.Sessions, want) {
			nextSessionReloadUpdate(t, updates)()
		}
	})

	t.Run("reload_store_error_reports_without_requeue_and_preserves_list", func(t *testing.T) {
		a, store, ctrl, updates := newSessionReloadHarness(t)
		original := a.Sessions[0]
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		ctrl.ReloadSessions()
		failedCB := nextSessionReloadUpdate(t, updates)

		// 即使在错误回包前列表修订号发生了变化，出错分支也必须报告并退出而不自动重排重读。
		a.PatchSessionSummary(original.ID, func(row *session.Summary) { row.Pinned = true })
		failedCB()
		a.RT.FlushDB()

		if a.ErrorText == "" {
			t.Fatal("读取失败应写入 ErrorText 报告给用户")
		}
		if got, ok := a.FindSession(original.ID); !ok || !got.Pinned {
			t.Fatalf("读取失败不得清空或覆写现有会话列表: ok=%v got=%+v", ok, got)
		}
		if len(updates) != 0 {
			t.Fatalf("读取失败不得因修订号变化自动重排重读，got pending callbacks=%d", len(updates))
		}
	})

	t.Run("closed_dbwriter_rejects_reload_and_selection_without_optimistic_write", func(t *testing.T) {
		a, _, ctrl, _ := newSessionReloadHarness(t)
		original := a.Sessions[0]
		revBefore := a.SessionListRevision()
		a.RT.Data.DBWriter.Close()

		ctrl.ReloadSessions()
		if !strings.Contains(a.ErrorText, context.Canceled.Error()) {
			t.Fatalf("写队列关闭时 ReloadSessions 应沿错误流报告，got=%q", a.ErrorText)
		}

		saved := ctrl.SaveSelection(original.ID, session.ModelChange{
			Model:         a.Models[1].Id,
			HarnessID:     a.Models[1].AgentID,
			UpdateHarness: true,
		})
		if saved {
			t.Fatal("写队列关闭时 SaveSelection 必须返回 false")
		}
		if a.SessionListRevision() != revBefore {
			t.Fatalf("被拒的 SaveSelection 不得推进列表修订号: before=%d after=%d", revBefore, a.SessionListRevision())
		}
		if got, ok := a.FindSession(original.ID); !ok || got.Model != original.Model {
			t.Fatalf("被拒的 SaveSelection 不得执行乐观修改: ok=%v got=%+v", ok, got)
		}
		if len(a.PendingToasts) == 0 {
			t.Fatal("写队列拒收 SaveSelection 应弹出错误提示")
		}
	})

	t.Run("deleted_session_cancels_inflight_selection_callbacks_and_pane_switch_isolated", func(t *testing.T) {
		a, store, ctrl, updates := newSessionReloadHarness(t)
		ctx := context.Background()
		a.SessionList = sidebarsess.NewSessionListState()
		ctrl.SidebarProj = &sidebarproj.Host{}

		s1 := a.Sessions[0]
		s2, err := store.CreateWithOptions(ctx, session.CreateOptions{Model: "native/initial", ThinkingEffort: "low"})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(s2, len(a.Sessions))

		// 阻塞 DBWriter，使 s1 的模型/档位写库在删除前已入队但在删除后才失败回流。
		release := make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		if !a.RT.Data.DBWriter.Submit(func() { <-release }) {
			t.Fatal("写队列拒绝测试屏障")
		}
		if !ctrl.SaveSelection(s1.ID, session.ModelChange{Model: a.Models[1].Id, HarnessID: a.Models[1].AgentID, UpdateHarness: true}) {
			t.Fatal("模型选择应成功入队")
		}
		if !ctrl.SaveSelection(s1.ID, session.ModelChange{ThinkingEffort: string(llm.ThinkingHigh)}) {
			t.Fatal("档位选择应成功入队")
		}

		// 删除 s1 并切往 s2（保留 s2 草稿），再关闭库模拟在途选择写库失败。
		ctrl.OpenSession(s2.ID)
		a.Composer.Input = "s2 正在输入的草稿"
		ctrl.CleanupDeletedSessions([]string{s1.ID}, nil)
		toastsBefore := len(a.PendingToasts)
		if err := store.Delete(ctx, s1.ID); err != nil {
			t.Fatal(err)
		}
		close(release)
		a.RT.FlushDB()
		for len(updates) > 0 {
			(<-updates)()
		}

		if len(a.PendingToasts) != toastsBefore {
			t.Fatalf("已删会话的迟到选择失败回包不得弹出错误提示，got=%+v", a.PendingToasts[toastsBefore:])
		}
		if _, found := a.FindSession(s1.ID); found {
			t.Fatal("已删会话的迟到选择回包不得伪造摘要行")
		}
		if a.CurrentID != s2.ID || a.Composer.Input != "s2 正在输入的草稿" {
			t.Fatalf("重读或选择回包期间切窗不得污染新会话与草稿: cur=%q input=%q", a.CurrentID, a.Composer.Input)
		}
	})
}
