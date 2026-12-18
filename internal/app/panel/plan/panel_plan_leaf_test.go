// panel_plan_leaf_test.go 验证计划面板的 LeafPanel 四方法生命周期、LoadGen 异步防竞态、
// 归属键过户、标题/提示/Escape 消费查询以及 ResolveSessionID/ResolveFilePath/OpenPlanPanel 行为。
package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestPlanLeafRestoreSnapshotVisibilityAndDispose(t *testing.T) {
	tmp := t.TempDir()
	planFile := filepath.Join(tmp, "restored.md")
	const planMD = "# 恢复的计划\n\n正文内容。\n"
	if err := os.WriteFile(planFile, []byte(planMD), 0o600); err != nil {
		t.Fatal(err)
	}

	detailsRaw, err := json.Marshal(corewf.PlanDetails{
		Title:  "已批准计划 A",
		Plan:   "# Approved",
		File:   planFile,
		Status: "approved",
	})
	if err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		CurrentID: "sess-a",
		Views: map[string]*state.SessionView{
			"sess-a": {
				Messages: []*state.ChatMessage{{
					ToolCalls: []*state.ToolCallEntry{{
						Id:      "tc-1",
						Name:    "submit_plan",
						Details: detailsRaw,
					}},
				}},
			},
		},
	}
	h := &Host{}
	leaf := NewLeaf(a, h)

	// 1. 非法引用、非法版本与损坏 JSON 均拒绝且不污染运行态表。
	if err := leaf.Restore(statewf.PanelTabRef{ID: 0, Kind: "plan"}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("ID=0 的非法 PanelTabRef 应被拒绝")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: ""}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("空 Kind 的非法 PanelTabRef 应被拒绝")
	}
	ref := statewf.PanelTabRef{
		ID:    7,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{WindowID: "main", PaneID: "pane-1", SessionID: "sess-a"},
	}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1+1, nil); err == nil {
		t.Fatal("未知恢复版本号应返回错误")
	}
	if err := leaf.Restore(ref, -1, nil); err == nil {
		t.Fatal("负数恢复版本号应返回错误")
	}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, json.RawMessage(`{"title":`)); err == nil {
		t.Fatal("非法 JSON RestoreBlob 应返回错误")
	}
	if _, ok := leaf.Snapshot(ref.ID); ok {
		t.Fatal("失败的 Restore 不应写入标签状态")
	}

	// 2. 合法 v1 Restore（文件存在）：无异步调度器时同步读盘，同时收集已批准计划列表。
	blob := json.RawMessage(`{"title":"重构计划","filePath":` + mustJSONQuote(t, planFile) + `,"requestId":"req-9","showSource":true}`)
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("Restore 应成功: %v", err)
	}
	st := h.tabState(ref.ID)
	if st == nil {
		t.Fatal("Restore 后宿主表应存在对应 TabState")
	}
	if st.SessionID != "sess-a" || st.Title != "重构计划" || st.FilePath != planFile || st.RequestID != "req-9" || !st.ShowSource {
		t.Fatalf("Restore 字段不符: %+v", st)
	}
	if st.Markdown != planMD {
		t.Fatalf("磁盘计划文件存在时应加载正文，got=%q", st.Markdown)
	}
	if len(st.Plans) != 1 || st.Plans[0].Title != "已批准计划 A" {
		t.Fatalf("应收集已批准计划列表，got=%+v", st.Plans)
	}

	// 3. Snapshot 导出 v1 快照并可完整往返解码。
	snap, ok := leaf.Snapshot(ref.ID)
	if !ok {
		t.Fatal("活跃标签 Snapshot 应返回 true")
	}
	if snap.Title != "重构计划" || snap.RestoreVersion != statewf.PanelRestoreVersionV1 {
		t.Fatalf("Snapshot 元数据不符: %+v", snap)
	}
	var decoded planRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(snap.RestoreBlob, &decoded); err != nil {
		t.Fatalf("解码 Snapshot RestoreBlob 失败: %v", err)
	}
	if decoded.Title != "重构计划" || decoded.FilePath != planFile || decoded.RequestID != "req-9" || !decoded.ShowSource {
		t.Fatalf("Snapshot RestoreBlob 往返不一致: %+v", decoded)
	}

	// 4. SetVisible(false) 关闭 PickerOpen，SetVisible(true) 置回可见。
	st.PickerOpen = true
	if !ConsumesEscape(h, ref.ID) {
		t.Fatal("PickerOpen=true 时 ConsumesEscape 应返回 true")
	}
	leaf.SetVisible(ref.ID, false)
	if st.Visible || st.PickerOpen {
		t.Fatalf("SetVisible(false) 应置 Visible=false 并关闭 PickerOpen，got=%+v", st)
	}
	if ConsumesEscape(h, ref.ID) {
		t.Fatal("PickerOpen 关闭且无聚焦输入框时 ConsumesEscape 应返回 false")
	}
	leaf.SetVisible(ref.ID, true)
	if !st.Visible {
		t.Fatal("SetVisible(true) 应置 Visible=true")
	}

	// 5. 全零值计划标签 Snapshot 省略 RestoreBlob（nil），与 preferences_panel_upgrade.go 保持一致。
	zeroRef := statewf.PanelTabRef{
		ID:    9,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{WindowID: "main", SessionID: "sess-a"},
	}
	if err := leaf.Restore(zeroRef, 0, nil); err != nil {
		t.Fatalf("空 blob Restore 应成功: %v", err)
	}
	zeroSnap, ok := leaf.Snapshot(zeroRef.ID)
	if !ok {
		t.Fatal("全零值标签 Snapshot 应返回 true")
	}
	if zeroSnap.RestoreVersion != statewf.PanelRestoreVersionV1 || len(zeroSnap.RestoreBlob) != 0 {
		t.Fatalf("全零值计划标签 Snapshot 应省略 RestoreBlob，got=%+v", zeroSnap)
	}

	// 6. 缺失磁盘文件回落：清空 FilePath 且不弹错误 Toast。
	missingRef := statewf.PanelTabRef{
		ID:    8,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{WindowID: "main", SessionID: "sess-a"},
	}
	missingBlob := json.RawMessage(`{"title":"已删文件计划","filePath":` + mustJSONQuote(t, filepath.Join(tmp, "gone.md")) + `}`)
	if err := leaf.Restore(missingRef, statewf.PanelRestoreVersionV1, missingBlob); err != nil {
		t.Fatalf("缺失文件 Restore 应安全回落而非报错: %v", err)
	}
	missingSt := h.tabState(missingRef.ID)
	if missingSt == nil || missingSt.FilePath != "" || missingSt.Title != "已删文件计划" {
		t.Fatalf("缺失文件应清空 FilePath 并保留标题，got=%+v", missingSt)
	}
	if len(a.PendingToasts) != 0 {
		t.Fatalf("缺失文件回落不应弹出报错 Toast，got=%+v", a.PendingToasts)
	}

	// 6. Dispose 清理资源并保证二次 Dispose 幂等。
	scroll := st.ScrollState()
	scroll.ScrollTo(0, 120)
	st.ResetScroll()
	if scroll.Y() != 0 {
		t.Fatalf("ResetScroll 应归零 Y，got=%v", scroll.Y())
	}
	var nilState *TabState
	if nilState.ScrollState() == nil {
		t.Fatal("nil TabState.ScrollState 应安全返回非 nil ScrollState")
	}
	nilState.ResetScroll()

	st.PickerOpen = true
	genBefore := st.LoadGen
	leaf.Dispose(ref.ID)
	if st.LoadGen <= genBefore || st.PickerOpen || st.Scroll != nil {
		t.Fatalf("Dispose 应递增 LoadGen 并清空 PickerOpen/Scroll，got=%+v", st)
	}
	if _, ok := leaf.Snapshot(ref.ID); ok {
		t.Fatal("Dispose 后 Snapshot 应返回 false")
	}
	leaf.Dispose(ref.ID)
	leaf.Dispose(999)
}

func TestPlanLeafDisposeDropsInFlightAsyncReadViaLoadGen(t *testing.T) {
	tmp := t.TempDir()
	planFile := filepath.Join(tmp, "async.md")
	if err := os.WriteFile(planFile, []byte("# 异步计划内容"), 0o600); err != nil {
		t.Fatal(err)
	}

	dispatchCh := make(chan func(), 4)
	a := &state.App{
		CurrentID: "sess-async",
		RT:        &state.Runtime{},
	}
	a.RT.BindDispatch(func(fn func()) { dispatchCh <- fn })

	popoutNotified := 0
	h := &Host{
		NotifyPopoutWindows: func() { popoutNotified++ },
	}
	leaf := NewLeaf(a, h)
	ref := statewf.PanelTabRef{
		ID:    15,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{WindowID: "main", SessionID: "sess-async"},
	}
	blob := json.RawMessage(`{"title":"异步计划","filePath":` + mustJSONQuote(t, planFile) + `}`)
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("Restore 异步加载计划失败: %v", err)
	}
	st := h.tabState(ref.ID)
	if st == nil || !st.Loading {
		t.Fatalf("异步读盘启动后应处于 Loading=true，got=%+v", st)
	}
	genDuringLoad := st.LoadGen

	var cb func()
	select {
	case cb = <-dispatchCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待后台读盘投递主线程回调超时")
	}

	panelRevBefore := a.Signals.Signal(kit.DomainPanel).Peek()
	leaf.Dispose(ref.ID)
	if st.LoadGen <= genDuringLoad {
		t.Fatalf("Dispose 必须递增 LoadGen，before=%d after=%d", genDuringLoad, st.LoadGen)
	}

	// 执行已过期的在途主线程回调：必须完全静默丢弃。
	cb()
	if st.Markdown != "" || st.Loading {
		t.Fatalf("Dispose 后过期异步读盘结果不得写回 TabState，got=%+v", st)
	}
	if len(a.PendingToasts) != 0 || popoutNotified != 0 || a.Signals.Signal(kit.DomainPanel).Peek() != panelRevBefore {
		t.Fatalf("Dispose 后过期回调不得触发 Toast/弹窗通知/信号刷新：toasts=%d popout=%d rev=%d->%d",
			len(a.PendingToasts), popoutNotified, panelRevBefore, a.Signals.Signal(kit.DomainPanel).Peek())
	}
	if h.tabState(ref.ID) != nil {
		t.Fatal("Dispose 后宿主表不应重新出现已释放标签")
	}
}

func TestPlanOwnerMetadataResolveAndOpenPlanPanel(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-fallback",
		Sessions: []session.Summary{
			{ID: "sess-active", CWD: "/workspace/alpha"},
			{ID: "sess-other", CWD: "/workspace/beta"},
			{ID: "sess-fallback", CWD: "/workspace/fallback"},
		},
	}

	activeID := 0
	closeMenuCalls := 0
	popoutCalls := 0
	var persistedIDs []int
	var ensureRef statewf.PanelTabRef
	var ensurePopped bool

	h := &Host{
		ActivePlanTabID:     func() int { return activeID },
		ClosePanelAddMenu:   func() { closeMenuCalls++ },
		NotifyPopoutWindows: func() { popoutCalls++ },
		OnPersistNeeded:     func(tabID int) { persistedIDs = append(persistedIDs, tabID) },
		EnsurePlanTab: func(sessionID string) (statewf.PanelTabRef, bool) {
			if ensureRef.ID > 0 {
				return ensureRef, ensurePopped
			}
			return statewf.PanelTabRef{
				ID:    21,
				Kind:  "plan",
				Owner: statewf.PanelOwnerKey{WindowID: "main", SessionID: sessionID},
			}, false
		},
	}
	leaf := NewLeaf(a, h)

	// 1. 无活计划标签时，ResolveSessionID 回落至 ActiveSessionID。
	if got := ResolveSessionID(a, h); got != "sess-fallback" {
		t.Fatalf("无活标签时应回落 ActiveSessionID，got=%q", got)
	}
	if got := ResolveFilePath(a, h, "src/main.go"); got != filepath.Join("/workspace/fallback", "src/main.go") {
		t.Fatalf("ResolveFilePath 回落路径错误，got=%q", got)
	}

	// 2. 草稿标签通过 UpdateTabOwner 过户后同步更新 Owner 与 SessionID。
	draftRef := statewf.PanelTabRef{ID: 10, Kind: "plan", Owner: statewf.PanelOwnerKey{WindowID: "main", PaneID: "p1"}}
	if err := leaf.Restore(draftRef, 0, nil); err != nil {
		t.Fatalf("Restore 草稿标签失败: %v", err)
	}
	UpdateTabOwner(h, draftRef.ID, statewf.PanelOwnerKey{WindowID: "pop-1", PaneID: "p2", SessionID: " sess-other "})
	draftSt := h.tabState(draftRef.ID)
	if draftSt.Owner.WindowID != "pop-1" || draftSt.Owner.PaneID != "p2" || draftSt.SessionID != "sess-other" {
		t.Fatalf("UpdateTabOwner 未同步归属与会话 ID: %+v", draftSt)
	}

	// 3. 多个活计划标签时，ResolveSessionID 优先 ActivePlanTabID 对应标签。
	activeRef := statewf.PanelTabRef{ID: 11, Kind: "plan", Owner: statewf.PanelOwnerKey{WindowID: "main", SessionID: "sess-active"}}
	if err := leaf.Restore(activeRef, statewf.PanelRestoreVersionV1, json.RawMessage(`{"title":"主计划"}`)); err != nil {
		t.Fatalf("Restore 主计划失败: %v", err)
	}
	activeID = activeRef.ID
	if got := ResolveSessionID(a, h); got != "sess-active" {
		t.Fatalf("应优先返回 ActivePlanTabID 对应会话，got=%q", got)
	}
	if got := ResolveFilePath(a, h, "pkg/app.go"); got != filepath.Join("/workspace/alpha", "pkg/app.go") {
		t.Fatalf("ResolveFilePath 应使用解析会话的 CWD，got=%q", got)
	}
	if got := ResolveFilePath(a, h, "/abs/path.go"); got != "/abs/path.go" {
		t.Fatalf("绝对路径应原样返回，got=%q", got)
	}

	// ActivePlanTabID 返回 0 时回落到其余活计划标签（按确定顺序）。
	activeID = 0
	leaf.SetVisible(activeRef.ID, true)
	if got := ResolveSessionID(a, h); got != "sess-active" {
		t.Fatalf("无激活 ID 时应优先返回可见活计划标签，got=%q", got)
	}

	// 4. TabLabel 与 TabTooltip 测试。
	m := locales.In("zh-Hans")
	if got := TabLabel(h, activeRef.ID, m); got != "主计划" {
		t.Fatalf("TabLabel 应返回计划标题，got=%q", got)
	}
	if got := TabLabel(h, 999, m); got != m.PlanPanelTab() {
		t.Fatalf("不存在标签的 TabLabel 应回落默认文案，got=%q", got)
	}
	if got := TabTooltip(h, activeRef.ID, m); got != "主计划" {
		t.Fatalf("无文件路径时 TabTooltip 应回落标题，got=%q", got)
	}
	h.tabState(activeRef.ID).FilePath = "/tmp/sample-plan.md"
	if got := TabTooltip(h, activeRef.ID, m); got != "/tmp/sample-plan.md" {
		t.Fatalf("有文件路径时 TabTooltip 应返回精简路径，got=%q", got)
	}

	// 5. OpenPlanPanel：停靠模式触发 OnPersistNeeded；弹出窗模式触发 NotifyPopoutWindows。
	OpenPlanPanel(a, h, "sess-active", "req-dock", "停靠计划", "", "# Docked")
	if closeMenuCalls != 1 || len(persistedIDs) != 1 || persistedIDs[0] != 21 || popoutCalls != 0 {
		t.Fatalf("停靠打开回调异常: close=%d persist=%v popout=%d", closeMenuCalls, persistedIDs, popoutCalls)
	}
	if st := h.tabState(21); st == nil || st.Title != "停靠计划" || st.Markdown != "# Docked" {
		t.Fatalf("停靠打开后运行态异常: %+v", st)
	}

	ensureRef = statewf.PanelTabRef{ID: 33, Kind: "plan", Owner: statewf.PanelOwnerKey{WindowID: "pop-33", SessionID: "sess-active"}}
	ensurePopped = true
	OpenPlanPanel(a, h, "sess-active", "req-pop", "弹出计划", "", "# Popout")
	if closeMenuCalls != 2 || len(persistedIDs) != 1 || popoutCalls != 1 {
		t.Fatalf("弹出窗打开回调异常: close=%d persist=%v popout=%d", closeMenuCalls, persistedIDs, popoutCalls)
	}
	if st := h.tabState(33); st == nil || st.Title != "弹出计划" || st.Owner.WindowID != "pop-33" {
		t.Fatalf("弹出窗打开后运行态异常: %+v", st)
	}

	// 6. 无 EnsurePlanTab 回调时使用本地回退 ID 分配并避开既有 ID 冲突。
	localHost := &Host{}
	localLeaf := NewLeaf(a, localHost)
	if err := localLeaf.Restore(statewf.PanelTabRef{ID: 1, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: "sess-other"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	OpenPlanPanel(a, localHost, "sess-active", "", "本地计划", "", "# Local")
	if localHost.tabState(1) == nil || localHost.tabState(1).SessionID != "sess-other" {
		t.Fatal("本地回退 ID 分配不应覆盖已有 tabID=1")
	}
	if localHost.tabState(2) == nil || localHost.tabState(2).Title != "本地计划" {
		t.Fatalf("本地回退 ID 应避让并落入 tabID=2，got=%+v", localHost.tabState(2))
	}
}

func TestPlanTabLabelAndTooltipFollowLivePlan(t *testing.T) {
	a := &state.App{CurrentID: "sess-live"}
	a.AgentRuntime.Workflow.EnsureInit()
	h := &Host{}
	leaf := NewLeaf(a, h)
	ref := statewf.PanelTabRef{ID: 42, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: "sess-live"}}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, json.RawMessage(`{"title":"旧计划标题"}`)); err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	m := locales.In("zh-Hans")
	if got := TabLabel(h, ref.ID, m); got != "旧计划标题" {
		t.Fatalf("无活跃计划时应回落 TabState.Title，got=%q", got)
	}
	a.AgentRuntime.Workflow.Plans.SyncTodos("sess-live", "新计划目标 A", []corewf.TodoItem{
		{ID: "s1", Content: "步骤一", Status: corewf.TodoInProgress},
	})
	if got := TabLabel(h, ref.ID, m); got != "新计划目标 A" {
		t.Fatalf("TabLabel 应实时返回活跃计划 DisplayGoal，got=%q", got)
	}
	if got := TabTooltip(h, ref.ID, m); got != "新计划目标 A" {
		t.Fatalf("TabTooltip 应实时返回活跃计划 DisplayGoal，got=%q", got)
	}
	a.AgentRuntime.Workflow.Plans.UpdateGoal("sess-live", "新计划目标 B")
	if got := TabLabel(h, ref.ID, m); got != "新计划目标 B" {
		t.Fatalf("目标更新后 TabLabel 应同步变为新标题，got=%q", got)
	}
}

func mustJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
