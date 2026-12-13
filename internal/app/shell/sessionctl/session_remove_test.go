package sessionctl

import (
	"slices"
	"testing"
	"time"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/session"
)

func TestCleanupDeletedSessions(t *testing.T) {
	runtime := state.NewRuntime(state.RuntimeOptions{})
	t.Cleanup(func() { runtime.Close(time.Second, nil, nil) })
	canceled := 0
	active := &state.SessionView{Id: "active", Cancel: func() { canceled++ }}
	app := &state.App{
		RT:          runtime,
		Views:       map[string]*state.SessionView{"active": active},
		Sessions:    []session.Summary{{ID: "keep"}, {ID: "active"}, {ID: "unloaded"}},
		History:     []string{"keep", "unloaded", "keep", "active"},
		HistoryIdx:  3,
		SessionList: sidebarsess.NewSessionListState(),
	}
	app.Composer.InitDefaults()
	app.AgentRuntime.Workflow.EnsureInit()
	app.CommitActiveSession("active")
	pane := app.ActivePane()
	app.SaveSessionDraft("", state.SessionDraft{Text: "新对话草稿"})
	for _, summary := range app.Sessions {
		id := summary.ID
		app.SaveSessionDraft(id, state.SessionDraft{Text: id})
		app.SessionList.Activity[id] = state.ActivityDone
		app.AgentRuntime.Workflow.PlanModeBySess[id] = true
		approval := &state.PendingApproval{}
		approval.Req.SessionID = id
		app.AgentRuntime.Approvals = append(app.AgentRuntime.Approvals, approval)
	}
	var events, changes []string
	app.Host.OnSessionChanged = func(id string) { changes = append(changes, id) }
	controller := New(app)
	controller.SidebarSess = &sidebarsess.Host{
		OnSessionArchivedOrDeleted: func(id string, deleted, wasArchived bool) {
			if _, exists := app.FindSession(id); !exists || !deleted || wasArchived {
				t.Fatal("删除事件应在移除会话摘要前发布")
			}
			events = append(events, id)
			app.SaveSessionDraft("active", state.SessionDraft{Text: "关窗写回"})
		},
	}
	controller.CleanupDeletedSessions([]string{"active", "", "unloaded", "active"}, nil)
	if !slices.Equal(events, []string{"active", "unloaded"}) || !slices.Equal(changes, []string{""}) {
		t.Fatalf("每个会话应只删除一次，空白页只切换一次：events=%v changes=%q", events, changes)
	}
	if !active.Disposed || canceled != 1 || len(app.Views) != 0 {
		t.Fatal("删除时应取消并释放活跃视图一次")
	}
	if app.CurrentID != "" || pane.SessionID != "" || app.RT.CurrentSessionID() != "" || app.Composer.Input != "新对话草稿" {
		t.Fatal("删除当前会话应同步切回空白页并恢复原有草稿")
	}
	if !slices.Equal(app.History, []string{"keep", ""}) || app.HistoryIdx != 1 {
		t.Fatalf("批量删除应去重历史并同步游标：history=%q index=%d", app.History, app.HistoryIdx)
	}
	if len(app.AgentRuntime.Approvals) != 1 || app.AgentRuntime.Approvals[0].Req.SessionID != "keep" {
		t.Fatal("只应保留未删除会话的审批")
	}
	if len(app.Sessions) != 1 || app.Sessions[0].ID != "keep" || !app.HasSessionDraft("keep") || !app.AgentRuntime.Workflow.PlanModeBySess["keep"] {
		t.Fatal("未删除会话的摘要、草稿和工作流应保留")
	}
	for _, id := range events {
		if app.HasSessionDraft(id) || app.AgentRuntime.Workflow.PlanModeBySess[id] || app.SessionList.Activity[id] != state.ActivityNone {
			t.Fatalf("已删会话 %s 的草稿、工作流或活动标记残留", id)
		}
	}
}
