// plan_handoff_spawn_test.go 验证 BuildPlanSessionLauncher 经 Store.CreateWithOptions 写入完整 SpawnedFromMeta（含 ToolCallID、ReportBack 与 SpawnedFrom 兼容字段）并纳入兄弟追踪。
package turnhost

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestBuildPlanSessionLauncherWritesSpawnedFromMetaAndReportBack(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	origin, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-plan", CWD: t.TempDir(), Title: "Plan Origin", Model: "p/m1", ThinkingEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 在来源会话写入一条 submit_plan tool_use，供无显式 ToolCallID 时自动回查。
	_ = store.Append(ctx, origin.ID, llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "tool_use", ID: "call-submit-plan-fallback", Name: "submit_plan"}},
	})

	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    store,
		Dispatch: func(fn func()) { fn() },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: origin.ID,
		Models: []state.ComposerModel{
			{Id: "p/m1", ProviderID: "p", ModelID: "m1", Name: "M1"},
			{Id: "p/m2", ProviderID: "p", ModelID: "m2", Name: "M2"},
		},
		ModelIdx: 0,
		Sessions: []session.Summary{origin},
		Views:    map[string]*state.SessionView{origin.ID: {Id: origin.ID}},
	}

	var startedIDs []string
	launcher := BuildPlanSessionLauncher(a, nil, func(view *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		startedIDs = append(startedIDs, view.Id)
		return true
	})

	// 1. 显式传入 ToolCallID：原子写入 SpawnedFromMeta + SpawnedFrom，保持顶层会话身份并登记 SpawnedReports。
	id1, err := launcher(ctx, workflow.PlanHandoffRequest{
		SourceSessionID: origin.ID,
		ToolCallID:      "call-submit-plan-explicit",
		Title:           "执行计划 A",
		ModelID:         "p/m2",
		Prompt:          "<approved-plan>plan A</approved-plan>",
	})
	if err != nil {
		t.Fatalf("explicit plan handoff failed: %v", err)
	}
	got1, err := store.Get(ctx, id1)
	if err != nil {
		t.Fatal(err)
	}
	if got1.IsChild() || got1.SpawnOriginID() != origin.ID || got1.ParentID() != origin.ID {
		t.Fatalf("plan handoff session must be top-level spawned from origin: %+v", got1)
	}
	if got1.SpawnedFromMeta == nil || got1.SpawnedFromMeta.SessionID != origin.ID ||
		got1.SpawnedFromMeta.ToolCallID != "call-submit-plan-explicit" || !got1.SpawnedFromMeta.ReportBack {
		t.Fatalf("unexpected SpawnedFromMeta: %+v", got1.SpawnedFromMeta)
	}
	if got1.Model != "p/m2" || got1.ThinkingEffort != "high" || got1.Title != "执行计划 A" {
		t.Fatalf("unexpected model/effort/title: %+v", got1)
	}
	sibState := a.RT.Collab.SpawnedReports().SiblingWaitState(origin.ID)
	if len(sibState.Active) != 1 || sibState.Active[0].SessionID != id1 {
		t.Fatalf("plan handoff session must register in SpawnedReports: %+v", sibState)
	}

	// 2. 未显式传 ToolCallID 时自动从来源会话记录提取最近的 submit_plan CallID。
	id2, err := launcher(ctx, workflow.PlanHandoffRequest{
		SourceSessionID: origin.ID,
		Title:           "执行计划 B",
		Prompt:          "<approved-plan>plan B</approved-plan>",
	})
	if err != nil {
		t.Fatalf("fallback ToolCallID plan handoff failed: %v", err)
	}
	got2, err := store.Get(ctx, id2)
	if err != nil {
		t.Fatal(err)
	}
	if got2.SpawnedFromMeta == nil || got2.SpawnedFromMeta.ToolCallID != "call-submit-plan-fallback" || !got2.SpawnedFromMeta.ReportBack {
		t.Fatalf("expected fallback submit_plan ToolCallID, got %+v", got2.SpawnedFromMeta)
	}

	// 3. 来源会话尚无 submit_plan 记录且未传 ToolCallID（兼容既有单测）：仍应通过 AllowReportWithoutToolCall 成功并带 ReportBack=true。
	bareOrigin, err := store.CreateWithOptions(ctx, session.CreateOptions{CWD: t.TempDir(), Title: "Bare Origin"})
	if err != nil {
		t.Fatal(err)
	}
	id3, err := launcher(ctx, workflow.PlanHandoffRequest{
		SourceSessionID: bareOrigin.ID,
		Title:           "兼容执行计划",
		Prompt:          "<approved-plan>compat</approved-plan>",
	})
	if err != nil {
		t.Fatalf("bare origin plan handoff failed: %v", err)
	}
	got3, err := store.Get(ctx, id3)
	if err != nil {
		t.Fatal(err)
	}
	if got3.SpawnOriginID() != bareOrigin.ID || got3.SpawnedFromMeta == nil || !got3.SpawnedFromMeta.ReportBack {
		t.Fatalf("expected SpawnedFromMeta with ReportBack=true on bare origin, got %+v", got3)
	}
	if len(startedIDs) != 3 {
		t.Fatalf("expected 3 started handoff turns, got %d", len(startedIDs))
	}
}

func TestPlanSessionLauncherCancelTimingAtomicOwnership(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	origin, err := store.CreateWithOptions(ctx, session.CreateOptions{
		CWD: t.TempDir(), Title: "Origin", Model: "p/m1",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 场景 1：UI 回调排队期间 ctx 取消 -> 取消方先抢占并立即删库，随后排队的 UI 回调绝不得注册视图或启动回合。
	queuedUI := make(chan func(), 4)
	rt1 := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    store,
		Dispatch: func(fn func()) { queuedUI <- fn },
	})
	t.Cleanup(func() { rt1.Close(time.Second, nil, nil) })
	a1 := &state.App{
		RT:        rt1,
		CurrentID: origin.ID,
		Models:    []state.ComposerModel{{Id: "p/m1", ProviderID: "p", ModelID: "m1"}},
		Sessions:  []session.Summary{origin},
		Views:     map[string]*state.SessionView{origin.ID: {Id: origin.ID}},
	}
	var started1 atomic.Int32
	launcher1 := BuildPlanSessionLauncher(a1, nil, func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		started1.Add(1)
		return true
	})

	reqCtx1, cancel1 := context.WithCancel(ctx)
	resCh1 := make(chan error, 1)
	go func() {
		_, lErr := launcher1(reqCtx1, workflow.PlanHandoffRequest{SourceSessionID: origin.ID, Title: "Canceled", Prompt: "go"})
		resCh1 <- lErr
	}()
	var uiCb func()
	select {
	case uiCb = <-queuedUI:
	case <-time.After(3 * time.Second):
		t.Fatal("等待计划移交 UI 回调入队超时")
	}
	cancel1()
	select {
	case lErr := <-resCh1:
		if !errors.Is(lErr, context.Canceled) {
			t.Fatalf("排队期取消应返回 context.Canceled，got=%v", lErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消后 launcher 未及时返回")
	}
	// 回放迟到的 UI 回调：必须直接退出，不增会话、不建视图、不启轮。
	uiCb()
	if started1.Load() != 0 || len(a1.Sessions) != 1 || len(a1.Views) != 1 {
		t.Fatalf("已取消移交的迟到 UI 回调不得启动回合或污染视图：started=%d sessions=%d views=%d", started1.Load(), len(a1.Sessions), len(a1.Views))
	}
	if all, _ := store.List(ctx); len(all) != 1 {
		t.Fatalf("已取消移交的新会话应已从数据库删除，剩余=%d", len(all))
	}

	// 场景 2：UI 已抢占提交权并在 OpenSession 期间发生 ctx 取消 -> 后台取消方必须等待 UI 移交结果且绝不删库。
	enteredOpen := make(chan struct{})
	releaseOpen := make(chan struct{})
	rt2 := state.NewRuntime(state.RuntimeOptions{
		DataDir: t.TempDir(),
		Store:   store,
		Dispatch: func(fn func()) {
			go fn()
		},
	})
	t.Cleanup(func() { rt2.Close(time.Second, nil, nil) })
	a2 := &state.App{
		RT:        rt2,
		CurrentID: origin.ID,
		Models:    []state.ComposerModel{{Id: "p/m1", ProviderID: "p", ModelID: "m1"}},
		Sessions:  []session.Summary{origin},
		Views:     map[string]*state.SessionView{origin.ID: {Id: origin.ID}},
	}
	var started2 atomic.Int32
	host2 := &Host{
		SessionOps: SessionOps{
			OpenSession: func(id string) {
				close(enteredOpen)
				<-releaseOpen
				a2.CurrentID = id
			},
		},
	}
	launcher2 := BuildPlanSessionLauncher(a2, host2, func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		started2.Add(1)
		return true
	})

	reqCtx2, cancel2 := context.WithCancel(ctx)
	type handoffRes struct {
		id  string
		err error
	}
	resCh2 := make(chan handoffRes, 1)
	go func() {
		id, lErr := launcher2(reqCtx2, workflow.PlanHandoffRequest{SourceSessionID: origin.ID, Title: "Committed", Prompt: "go"})
		resCh2 <- handoffRes{id: id, err: lErr}
	}()
	select {
	case <-enteredOpen:
	case <-time.After(3 * time.Second):
		t.Fatal("等待 UI 进入提交阶段超时")
	}
	// UI 已进入提交期后取消 ctx，放行提交完成。
	cancel2()
	close(releaseOpen)
	var r2 handoffRes
	select {
	case r2 = <-resCh2:
	case <-time.After(3 * time.Second):
		t.Fatal("等待已提交移交收敛超时")
	}
	if r2.err != nil || r2.id == "" || started2.Load() != 1 {
		t.Fatalf("UI 已抢占提交权时移交必须完成而非边启动边失败：res=%+v started=%d", r2, started2.Load())
	}
	if _, err := store.Get(ctx, r2.id); err != nil {
		t.Fatalf("已启动的移交会话绝不得被后台取消方误删：%v", err)
	}
}

func TestPlanHandoffInheritsExternalEngineModelAndApprovalTier(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	origin, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID:      "proj-ext",
		CWD:            t.TempDir(),
		Title:          "External Engine Plan Origin",
		Model:          "codex/gpt-5.4",
		HarnessID:      "codex",
		ThinkingEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    store,
		Dispatch: func(fn func()) { fn() },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: origin.ID,
		Prefs:     state.Preferences{PermissionMode: string(agent.PermissionAsk)},
		Models: []state.ComposerModel{
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5", Name: "GPT-5"},
			{Id: "codex/gpt-5.4", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4", Name: "Codex 5.4"},
		},
		ModelIdx: 0, // 全局默认选中直连模型，但原会话绑定 codex 外部引擎。
		Sessions: []session.Summary{origin},
		Views:    map[string]*state.SessionView{origin.ID: {Id: origin.ID}},
	}

	// 通过 ResolvePlanApproval(Handoff=true, EnableAuto=true) 审批，验证原会话升档后交接给新执行会话。
	respCh := make(chan workflow.HumanResponse, 1)
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind:        statewf.RequestKindPlan,
		Req:         agent.ApprovalRequest{ID: "plan-req-1", SessionID: origin.ID},
		HumanRespCh: respCh,
	}}
	ResolvePlanApproval(a, nil, "plan-req-1", statewf.PlanReply{Accept: true, Handoff: true, EnableAuto: true})
	<-respCh

	var gotModel state.ComposerModel
	var gotPerm agent.PermissionMode
	launcher := BuildPlanSessionLauncher(a, nil, func(view *state.SessionView, _ string, _ []llm.Content, _ bool, model state.ComposerModel, _ ...llm.FileAttachment) bool {
		gotModel = model
		gotPerm = sessionops.ResolveSessionBasePermission(a, view.Id)
		return true
	})
	newID, err := launcher(ctx, workflow.PlanHandoffRequest{
		SourceSessionID: origin.ID,
		Title:           "执行外部引擎计划",
		Prompt:          "<approved-plan>run</approved-plan>",
	})
	if err != nil {
		t.Fatalf("external engine plan handoff failed: %v", err)
	}
	created, err := store.Get(ctx, newID)
	if err != nil {
		t.Fatal(err)
	}
	if created.HarnessID != "codex" || created.Model != "codex/gpt-5.4" {
		t.Fatalf("handoff session must inherit external HarnessID & Model, got %+v", created)
	}
	if gotModel.AgentID != "codex" || gotModel.Id != "codex/gpt-5.4" {
		t.Fatalf("startTurn must receive inherited external engine model, got %+v", gotModel)
	}
	if gotPerm != agent.PermissionAuto {
		t.Fatalf("handoff session must inherit auto approval tier, got %q", gotPerm)
	}
	if a.Prefs.PermissionMode != string(agent.PermissionAsk) {
		t.Fatalf("handoff approval must not mutate global pref, got %q", a.Prefs.PermissionMode)
	}
}

func TestPlanHandoffRefusesSilentFallbackWhenExternalEngineUninstalled(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	origin, err := store.CreateWithOptions(ctx, session.CreateOptions{
		CWD:       t.TempDir(),
		Title:     "Uninstalled Codex Origin",
		Model:     "codex/gpt-5.4",
		HarnessID: "codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    store,
		Dispatch: func(fn func()) { fn() },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	// codex 插件已卸载，候选列表仅剩收费直连模型 openai/gpt-5。
	a := &state.App{
		RT:        rt,
		CurrentID: origin.ID,
		Models: []state.ComposerModel{
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5", Name: "Paid GPT-5"},
		},
		ModelIdx: 0,
		Sessions: []session.Summary{origin},
		Views:    map[string]*state.SessionView{origin.ID: {Id: origin.ID}},
	}

	var started atomic.Int32
	launcher := BuildPlanSessionLauncher(a, nil, func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		started.Add(1)
		return true
	})
	newID, err := launcher(ctx, workflow.PlanHandoffRequest{
		SourceSessionID: origin.ID,
		Title:           "不应静默偷换",
		Prompt:          "<approved-plan>run</approved-plan>",
	})
	if err == nil || newID != "" {
		t.Fatalf("expected explicit error when bound external engine uninstalled, got id=%q err=%v", newID, err)
	}
	if !strings.Contains(err.Error(), "codex") {
		t.Fatalf("expected error to mention missing harness codex, got %v", err)
	}
	if started.Load() != 0 {
		t.Fatalf("must never invoke startTurn with fallback paid model, started=%d", started.Load())
	}
	if all, _ := store.List(ctx); len(all) != 1 {
		t.Fatalf("failed handoff must clean up created session, remaining=%d", len(all))
	}
}
