// panel_diagnostics_trace_test.go 验证后台任务面板子 Agent 注入、端口发现导出入口与历史会话轨迹回退缓存。
package frame

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/runtime/bgjobs"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type stubSubagentPlugin struct {
	openedParent string
	openedTask   string
}

func (s *stubSubagentPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.subagents",
		Version:        "1.0.0",
		Name:           func(locales.Messages) string { return "Subagents" },
		Category:       stateplugins.CategoryCollaboration,
		DefaultEnabled: true,
	}
}
func (s *stubSubagentPlugin) Activate(stateplugins.HostContext) error { return nil }
func (s *stubSubagentPlugin) Deactivate(context.Context) error        { return nil }
func (s *stubSubagentPlugin) OpenPanelForTask(parentID, taskID string) {
	s.openedParent = parentID
	s.openedTask = taskID
}

func TestTasksHostInjectsSubagentsAndEndpointDiscoveryExport(t *testing.T) {
	a := &state.App{
		RT:        state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()}),
		CurrentID: "sess-1",
		Views:     map[string]*state.SessionView{},
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })
	a.RT.Ext.BgJobs = bgjobs.NewManager(nil, nil, nil)
	a.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "task-1", ParentID: "sess-1", ChildID: "child-1", Title: "审阅 Diff", Status: delivery.ChildTaskRunning,
	})
	a.Sessions = []session.Summary{
		{ID: "child-hist", ParentSessionID: "sess-1", Owner: "plume.subagents", Title: "历史子任务", CreatedAt: 1000, UpdatedAt: 2000},
	}

	reg := stateplugins.NewRegistry()
	stub := &stubSubagentPlugin{}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	a.RT.Ext.Plugins = reg

	var stoppedSession string
	v := newView(a, &Host{StopSession: func(id string) { stoppedSession = id }})
	host := v.tasksHost(true)
	if host.OnOpenURL != nil {
		t.Fatal("无内置浏览器时 tasksHost 不应同时注入 OnOpenURL 造成双外部打开按钮")
	}
	subs := host.Subagents()
	if len(subs) != 2 {
		t.Fatalf("tasksHost 应注入 ChildTasks + 历史子会话共 2 项，got=%d (%+v)", len(subs), subs)
	}
	host.OnOpenSubagent("sess-1", "task-1")
	if stub.openedParent != "sess-1" || stub.openedTask != "task-1" {
		t.Fatalf("OnOpenSubagent 应委派到 plume.subagents.OpenPanelForTask，got=(%q,%q)", stub.openedParent, stub.openedTask)
	}
	if err := host.OnStopSubagent("task-1"); err != nil {
		t.Fatalf("OnStopSubagent 失败：%v", err)
	}
	if stoppedSession != "child-1" {
		t.Fatalf("OnStopSubagent 应中止子会话 child-1，got=%q", stoppedSession)
	}
	if tk, ok := a.RT.Collab.ChildTasks().Get("task-1"); !ok || tk.Status != delivery.ChildTaskCancelled {
		t.Fatalf("OnStopSubagent 应将 ChildTask 置为 cancelled，got=%+v", tk)
	}

	// 验证导出的按需端口发现辅助函数（空任务集应立即落盘空表并标记 EndpointsLoaded）。
	TriggerEndpointDiscoveryForSession(a, "sess-1")
	if !a.AgentRuntime.JobsPanel.EndpointsLoaded || a.AgentRuntime.JobsPanel.EndpointsSessionID != "sess-1" {
		t.Fatalf("TriggerEndpointDiscoveryForSession 应触发并记录端点发现态：loaded=%v sid=%q",
			a.AgentRuntime.JobsPanel.EndpointsLoaded, a.AgentRuntime.JobsPanel.EndpointsSessionID)
	}
}

func TestTraceHostFallsBackToSessionHistoryAndCaches(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatalf("打开 session store 失败：%v", err)
	}
	defer store.Close()

	diagStore, err := corediag.Open(filepath.Join(dir, "diagnostics.db"))
	if err != nil {
		t.Fatalf("打开 diagnostics store 失败：%v", err)
	}
	defer diagStore.Close()

	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, sum.ID, llm.Message{
		Role: llm.RoleUser, DisplayText: "旧会话提问",
		Content: []llm.Content{{Type: "text", Text: "旧会话提问"}}, Timestamp: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, sum.ID, llm.Message{
		Role: llm.RoleAssistant, StopReason: llm.StopDone, Timestamp: 1200,
		Content: []llm.Content{{Type: "text", Text: "旧会话回答"}},
	}); err != nil {
		t.Fatal(err)
	}
	refreshedSum, _ := store.Get(ctx, sum.ID)

	uiQueue := make(chan func(), 4)
	var updateCalls atomic.Int32
	a := &state.App{
		RT: &state.Runtime{
			UI: state.NewUIDispatcher(nil, nil),
			Data: &state.DataHub{
				Store:       store,
				Diagnostics: diagStore,
			},
		},
		CurrentID: sum.ID,
		Sessions:  []session.Summary{refreshedSum},
	}
	a.RT.BindDispatch(func(fn func()) {
		updateCalls.Add(1)
		uiQueue <- fn
	})

	v := newView(a, &Host{})
	_ = v.traceHost(true, 0)
	select {
	case fn := <-uiQueue:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待历史轨迹回退加载超时")
	}

	a.Panels.PanelRect.W = 400
	host := v.traceHost(true, 820)
	if w := host.PanelWidth(); w != 820 {
		t.Fatalf("traceHost 应优先采用当帧 bodyW 避免跨阈值滞后 1 帧：got=%.1f want=820", w)
	}
	entries := host.Entries()
	if len(entries) != 2 {
		t.Fatalf("diagnostics.db 为空时应回退还原历史会话 2 条记录，got=%d (%+v)", len(entries), entries)
	}
	if entries[0].Source != corediag.SourceUser || entries[1].Source != corediag.SourceAssistant {
		t.Fatalf("还原来源不符：%+v", entries)
	}
	// 再次渲染不应重复查库触发 Update。
	before := updateCalls.Load()
	_ = v.traceHost(true, 0)
	if updateCalls.Load() != before {
		t.Fatalf("版本未变时 traceHost 应命中缓存，不应重复加载：before=%d after=%d", before, updateCalls.Load())
	}
}
