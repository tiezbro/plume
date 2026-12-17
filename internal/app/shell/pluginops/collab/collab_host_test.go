package collab

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnctl"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func TestSideChatDefaultModelReadsOnlyCurrentKVNeverLegacyPrefs(t *testing.T) {
	store := newCollabTestStore(t)
	a, rt, _ := newCollabTestState(t, store)

	// 构造包含旧版 Prefs 插件设置的偏好对象（模拟历史数据仍在 Prefs 中未消费或未清除）。
	p := prefs.DefaultPreferences()
	rawLegacy := []byte(`{
		"plugins": {
			"plume.side-chat": {
				"enabled": true,
				"settings": {"defaultModelId": "legacy/old-model"}
			}
		}
	}`)
	if upgraded, err := prefs.UpgradeRawPreferences(rawLegacy, &p); err != nil || !upgraded {
		t.Fatalf("UpgradeRawPreferences: upgraded=%v err=%v", upgraded, err)
	}
	var checkLegacy collabsidechat.Settings
	if err := json.Unmarshal(p.LegacyPluginSettings()[collabsidechat.PluginID], &checkLegacy); err != nil || checkLegacy.DefaultModelID != "legacy/old-model" {
		t.Fatalf("前置条件失败：旧偏好未携带 legacy/old-model: cfg=%+v err=%v", checkLegacy, err)
	}
	a.Prefs = p

	pluginRT := pluginruntime.NewWithOptions(a.DataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	sideM, sideRun := collabsidechat.ContractSpec(pluginapi.Identity{
		ID:      collabsidechat.PluginID,
		Version: collabsidechat.DefaultVersion,
	}, nil)
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  sideM,
		RunStream: sideRun,
	}); err != nil {
		t.Fatalf("register sidechat plugin: %v", err)
	}

	host := New(Deps{
		App:           a,
		Runtime:       rt,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
	})
	t.Cleanup(host.Close)

	// K016 / G017 断言 1：当前 KV 尚无 settings 键时，严禁回读旧 Prefs 的 legacy/old-model。
	if gotModel, enabled := host.SideChatDefaultModel(); gotModel != "" || !enabled {
		t.Fatalf("KV 尚无 settings 时不得回读旧偏好: gotModel=%q enabled=%v", gotModel, enabled)
	}

	waitSideChatSync := func() {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for host.sideChatModelSyncing.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if host.sideChatModelSyncing.Load() {
			t.Fatal("等待侧边聊天默认模型异步同步收敛超时")
		}
	}

	// K016 / G017 断言 2：写入当前 KV 后读取最新 KV 值，与旧偏好完全隔离。
	if err := host.SetSideChatDefaultModel("openai/gpt-5"); err != nil {
		t.Fatalf("SetSideChatDefaultModel: %v", err)
	}
	waitSideChatSync()
	if gotModel, enabled := host.SideChatDefaultModel(); gotModel != "openai/gpt-5" || !enabled {
		t.Fatalf("更新 KV 后应返回新值: gotModel=%q enabled=%v", gotModel, enabled)
	}

	// K016 / G017 断言 3：用户将当前 KV 重置为空字符串后，依然返回空，绝不回落至旧偏好。
	if err := host.SetSideChatDefaultModel(""); err != nil {
		t.Fatalf("SetSideChatDefaultModel empty: %v", err)
	}
	waitSideChatSync()
	if gotModel, _ := host.SideChatDefaultModel(); gotModel != "" {
		t.Fatalf("清空当前 KV 后绝不可回读旧偏好: gotModel=%q", gotModel)
	}

	// 核对底层 KV 确实已写入空 defaultModelId。
	rawKV, ok, err := pluginRT.ReadPluginStoreKey(collabsidechat.PluginID, "settings")
	if err != nil || !ok {
		t.Fatalf("ReadPluginStoreKey: ok=%v err=%v", ok, err)
	}
	var persisted collabsidechat.Settings
	if err := json.Unmarshal(rawKV, &persisted); err != nil || persisted.DefaultModelID != "" {
		t.Fatalf("持久化 KV 内容不符: raw=%s err=%v", string(rawKV), err)
	}
}

func TestTaskProjectionAndSelectedSubagentTaskID(t *testing.T) {
	store := newCollabTestStore(t)
	a, rt, _ := newCollabTestState(t, store)
	binder := turnhost.NewSubagentTabBinder()
	host := New(Deps{
		App:          a,
		Runtime:      rt,
		SubagentTabs: binder,
	})
	t.Cleanup(host.Close)

	proj := host.TaskProjection()
	parentID := "parent-1"

	var notified atomic.Int32
	unsub := proj.Subscribe(func(pid string) {
		if pid == parentID {
			notified.Add(1)
		}
	})
	defer unsub()

	ledger := rt.Collab.Tasks()
	_ = ledger.Upsert(delivery.TaskRecord{
		ID:              "t-local",
		ParentSessionID: parentID,
		ChildSessionID:  "c-local",
		Origin:          delivery.TaskOriginLocal,
		Agent:           "researcher",
		Description:     "Inspect API",
		State:           delivery.TaskRunning,
	})
	_ = ledger.Upsert(delivery.TaskRecord{
		ID:              "t-native",
		ParentSessionID: parentID,
		Origin:          delivery.TaskOriginProviderNative,
		Provider:        "claude-code",
		Agent:           "explorer",
		State:           delivery.TaskRunning,
	})
	_ = ledger.Upsert(delivery.TaskRecord{
		ID:              "t-spawn",
		ParentSessionID: parentID,
		Origin:          delivery.TaskOriginSpawn,
		State:           delivery.TaskRunning,
	})
	_ = ledger.Upsert(delivery.TaskRecord{
		ID:              "t-side",
		ParentSessionID: parentID,
		Origin:          delivery.TaskOriginSidechat,
		State:           delivery.TaskRunning,
	})

	if proj.Version(parentID) == 0 || notified.Load() == 0 {
		t.Fatalf("TaskProjection 应反映账本版本与订阅通知: ver=%d notified=%d", proj.Version(parentID), notified.Load())
	}
	items := proj.ListTasks(parentID)
	if len(items) != 2 {
		t.Fatalf("任务胶囊只应包含 local 与 provider_native 两类记录，实际 %d: %+v", len(items), items)
	}
	byID := map[string]chattranscript.TaskCapsuleItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if !byID["t-local"].CanStop || byID["t-local"].Origin != "" {
		t.Fatalf("local 活跃任务应允许停止且 Origin 为空: %+v", byID["t-local"])
	}
	if byID["t-native"].CanStop || byID["t-native"].Origin != chattranscript.TaskCapsuleOriginProviderNative {
		t.Fatalf("provider_native 任务不应允许本地强停且应标注 Origin: %+v", byID["t-native"])
	}

	host.SetSelectedSubagentTaskID(parentID, "t-local")
	if got := host.SelectedSubagentTaskID(parentID); got != "t-local" {
		t.Fatalf("SelectedSubagentTaskID 不符: got=%q", got)
	}
	if got := binder.SelectedTaskID(parentID); got != "t-local" {
		t.Fatalf("SubagentTabBinder 应同步选中任务 ID: got=%q", got)
	}
}

func TestSideChatPanelOpenReuseRebindAndCloseSubsessionPanels(t *testing.T) {
	kindStr := prefs.CanonicalPanelKindSideChat
	if !IsBareSideChatTabKey(kindStr, "") || !IsBareSideChatTabKey(kindStr, kindStr) || !IsBareSideChatTabKey(kindStr, kindStr+":42") {
		t.Fatal("空键、裸 kind 及纯数字后缀应判定为 bare 侧聊标签键")
	}
	if IsBareSideChatTabKey(kindStr, kindStr+":sess-abc") {
		t.Fatal("绑定真实会话 ID 的侧聊标签键不应判定为 bare")
	}
	if got := ParseSideChatPanelTabID(kindStr, kindStr+":17", nil); got != 17 {
		t.Fatalf("ParseSideChatPanelTabID surfaceId 解析错误: got=%d", got)
	}
	if got := ParseSideChatPanelTabID(kindStr, "", map[string]any{"panelTabId": 29}); got != 29 {
		t.Fatalf("ParseSideChatPanelTabID payload 解析错误: got=%d", got)
	}

	store := newCollabTestStore(t)
	a, rt, _ := newCollabTestState(t, store)

	var (
		reboundID   int
		reboundKey  string
		openedReq   PanelOpenRequest
		closedMain  []int
		closedPopup []int
	)
	host := New(Deps{
		App:     a,
		Runtime: rt,
		Panels: PanelBridge{
			CurrentScope: func() statewf.PanelOwnerKey {
				return statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "parent-1"}
			},
			LayoutSnapshot: func(string) PanelLayoutSnapshot {
				return PanelLayoutSnapshot{
					Open:        true,
					ActiveTabID: 7,
					Tabs: []statewf.PanelTabRef{
						{ID: 7, Kind: kindStr, Key: kindStr + ":1"},
					},
				}
			},
			RebindTabKey: func(tabID int, newKey string) bool {
				reboundID, reboundKey = tabID, newKey
				return true
			},
			OpenTab: func(req PanelOpenRequest) (statewf.PanelTabRef, bool) {
				openedReq = req
				return statewf.PanelTabRef{ID: 7, Kind: string(req.Kind), Key: req.Key}, true
			},
			MainTabIDsByKind: func(kind state.PanelTabKind) []int {
				if kind == state.PanelTabKind(kindStr) {
					return []int{7, 8}
				}
				return nil
			},
			ForceCloseMainTab: func(tabID int) { closedMain = append(closedMain, tabID) },
			PopoutTabRefs: func() []statewf.PanelTabRef {
				return []statewf.PanelTabRef{
					{ID: 99, Kind: kindStr},
					{ID: 100, Kind: prefs.CanonicalPanelKindSubagents},
				}
			},
			CloseTab: func(tabID int, force bool) {
				if force {
					closedPopup = append(closedPopup, tabID)
				}
			},
		},
	})
	t.Cleanup(host.Close)

	res := map[string]any{}
	if !host.HandleSideChatOpenPanelAction(collabsidechat.PluginID, collabsidechat.PanelSlotID, map[string]any{
		"parentSessionId": "parent-1",
		"sideSessionId":   "side-42",
	}, res) {
		t.Fatal("HandleSideChatOpenPanelAction 应成功处理侧聊打开请求")
	}
	wantKey := kindStr + ":side-42"
	if reboundID != 7 || reboundKey != wantKey || openedReq.Key != wantKey {
		t.Fatalf("空侧聊标签应原地复用并重绑稳定键: rebound=(%d,%q) opened=%+v", reboundID, reboundKey, openedReq)
	}
	if res["surfaceId"] != kindStr+":7" || res["sessionId"] != "side-42" {
		t.Fatalf("返回载荷不符: %+v", res)
	}

	host.CloseSubsessionPanelsOnUI(collabsidechat.PluginID)
	if len(closedMain) != 2 || len(closedPopup) != 1 || closedPopup[0] != 99 {
		t.Fatalf("CloseSubsessionPanelsOnUI 应精准关闭主窗与弹出窗同类标签: main=%v popout=%v", closedMain, closedPopup)
	}
	// 无关插件应忽略。
	host.CloseSubsessionPanelsOnUI("plume.unknown")
	if len(closedPopup) != 1 {
		t.Fatalf("未知插件不应触发面板关闭: %v", closedPopup)
	}
	// 确认 subagents 也可精准清理。
	host.CloseSubsessionPanelsOnUI(collabsubagents.PluginID)
	if len(closedPopup) != 2 || closedPopup[1] != 100 {
		t.Fatalf("subagents 停用应关闭其弹出窗标签: %v", closedPopup)
	}
}

func TestResolveTurnModelStrictNoFallbackAndOpenSession(t *testing.T) {
	store := newCollabTestStore(t)
	a, rt, _ := newCollabTestState(t, store)
	a.Sessions = []session.Summary{
		{ID: "parent-ext", HarnessID: "missing-harness", Model: "missing/m1"},
		{ID: "top-spawn", Model: "openai/gpt-5"},
	}
	sessCtl := sessionctl.New(a)
	var splitOpened string
	host := New(Deps{
		App:              a,
		Runtime:          rt,
		Sessions:         sessCtl,
		OpenSplitSession: func(sid string) bool { splitOpened = sid; return true },
	})
	t.Cleanup(host.Close)

	if _, err := host.ResolveTurnModelOnUI("nonexistent/model", "child-1", "parent-ext", "", false); err == nil {
		t.Fatal("显式绑定模型不可用时必须报错并拒绝静默回退")
	}
	if _, err := host.ResolveTurnModelOnUI("", "child-1", "parent-ext", "missing-harness", false); err == nil {
		t.Fatal("父外部引擎不可用时必须报错并拒绝静默回退")
	}
	mdl, err := host.ResolveTurnModelOnUI("", "top-spawn", "parent-ext", "missing-harness", true)
	if err != nil || mdl.Id != "openai/gpt-5" {
		t.Fatalf("顶层派生会话应沿自身/默认链解析模型: mdl=%+v err=%v", mdl, err)
	}

	if err := host.OpenSession("", false); err == nil {
		t.Fatal("空会话 ID 应报错")
	}
	if err := host.OpenSession("missing-sid", false); err == nil {
		t.Fatal("不存在的会话应报错")
	}
	if err := host.OpenSession("top-spawn", true); err != nil || splitOpened != "top-spawn" {
		t.Fatalf("分屏打开应路由至 OpenSplitSession: err=%v opened=%q", err, splitOpened)
	}

	// WireCollabHub + 重复 WireCollabHub + Close 幂等性核验。
	host.WireCollabHub()
	host.WireCollabHub()
	host.Close()
	host.Close()
}

func TestCollabSubsessionLifecycleCompensationAndWakeU09(t *testing.T) {
	ctx := context.Background()

	t.Run("on_session_created_dedupes_and_deleted_protects_running_view", func(t *testing.T) {
		store := newCollabTestStore(t)
		a, rt, _ := newCollabTestState(t, store)
		rt.BindDispatch(func(fn func()) { fn() })
		var reloaded atomic.Int32
		a.Host.ReloadSessions = func() { reloaded.Add(1) }

		host := New(Deps{App: a, Runtime: rt})
		t.Cleanup(host.Close)

		// 1. 已有较新摘要与活视图时，迟到的 OnSessionCreated 绝不覆盖新标题或替换视图指针。
		newer := session.Summary{ID: "child-live", ParentSessionID: "parent-1", Owner: collabsubagents.PluginID, Title: "User Renamed"}
		a.InsertSessionSummary(newer, 0)
		liveView, _ := a.EnsureSessionView(newer.ID)
		liveView.Messages = append(liveView.Messages, &state.ChatMessage{Text: "keep"})

		host.onSubsessionCreatedUI(session.Summary{ID: "child-live", ParentSessionID: "parent-1", Owner: collabsubagents.PluginID, Title: "Stale Title"})
		got, ok := a.FindSession("child-live")
		if !ok || got.Title != "User Renamed" || a.Views["child-live"] != liveView || len(liveView.Messages) != 1 {
			t.Fatalf("OnSessionCreated 不得用过期整行覆盖已有摘要或视图: sum=%+v view=%p msgs=%d", got, a.Views["child-live"], len(liveView.Messages))
		}

		// 2. OnSessionDeleted 对未启轮视图置 Disposed 并摘除，对已启轮活视图拒绝误摘并触发对账。
		idle := session.Summary{ID: "child-idle", ParentSessionID: "parent-1", Owner: collabsubagents.PluginID}
		a.InsertSessionSummary(idle, 0)
		idleView, _ := a.EnsureSessionView(idle.ID)
		host.onSubsessionDeletedUI(idle.ID)
		if !idleView.Disposed || a.Views[idle.ID] != nil {
			t.Fatalf("未启轮补偿视图应置 Disposed 并摘除: disposed=%v inMap=%v", idleView.Disposed, a.Views[idle.ID] != nil)
		}
		if _, still := a.FindSession(idle.ID); still {
			t.Fatal("OnSessionDeleted 后未启轮摘要应从列表移除")
		}

		liveView.Cancel = func() {}
		host.onSubsessionDeletedUI(newer.ID)
		if liveView.Disposed || a.Views[newer.ID] != liveView {
			t.Fatalf("存在活跃轮次的视图绝不可被补偿回调强摘: disposed=%v inMap=%v", liveView.Disposed, a.Views[newer.ID] == liveView)
		}
		if reloaded.Load() == 0 {
			t.Fatal("遇到已运行活视图时应触发对账重读")
		}
	})

	t.Run("launch_delete_rollback_failure_triggers_on_session_reconcile", func(t *testing.T) {
		store := newCollabTestStore(t)
		a, rt, _ := newCollabTestState(t, store)
		rt.BindDispatch(func(fn func()) { fn() })
		parent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Parent"})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(parent, 0)
		var reconciled atomic.Int32
		a.Host.ReloadSessions = func() { reconciled.Add(1) }

		host := New(Deps{
			App:     a,
			Runtime: rt,
			StartTurn: func(view *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
				// 触发 StartTurn 拒启前关闭 store，使 LIFO 删库补偿失败并走 OnSessionReconcile。
				_ = store.Close()
				return false
			},
		})
		t.Cleanup(host.Close)

		var capDeps capext.Deps
		host.BindCapextDeps(&capDeps, store)
		_, launchErr := capDeps.CollabSubsessionOps.Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: parent.ID,
			Owner:           collabsubagents.PluginID,
			Kind:            "subagent",
			StartTurn:       true,
			Prompt:          "fail rollback delete",
		})
		if launchErr == nil || !strings.Contains(launchErr.Error(), "rollback delete session") {
			t.Fatalf("删库补偿失败应保留主错误并附带回滚错误，got=%v", launchErr)
		}
		if reconciled.Load() != 1 {
			t.Fatalf("删库补偿失败必须经 OnSessionReconcile 触发权威重读，reconciled=%d", reconciled.Load())
		}
	})

	t.Run("start_subsession_turn_reject_detaches_only_transient_view_and_blocks_disposed", func(t *testing.T) {
		store := newCollabTestStore(t)
		a, rt, _ := newCollabTestState(t, store)
		rt.BindDispatch(func(fn func()) { fn() })
		parent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Parent"})
		if err != nil {
			t.Fatal(err)
		}
		childExisting, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parent.ID, Owner: collabsubagents.PluginID})
		if err != nil {
			t.Fatal(err)
		}
		childTransient, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parent.ID, Owner: collabsubagents.PluginID})
		if err != nil {
			t.Fatal(err)
		}
		a.InsertSessionSummary(parent, 0)
		a.InsertSessionSummary(childExisting, 0)
		a.InsertSessionSummary(childTransient, 0)
		existingView, _ := a.EnsureSessionView(childExisting.ID)

		var startCalls atomic.Int32
		host := New(Deps{
			App:     a,
			Runtime: rt,
			StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
				startCalls.Add(1)
				return false
			},
		})
		t.Cleanup(host.Close)

		// 1. 已有活视图拒启：保留原视图不置 Disposed。
		if _, err := host.StartSubsessionTurn(ctx, capext.SubsessionTurnRequest{SessionID: childExisting.ID, ParentSessionID: parent.ID, Prompt: "hi"}); err == nil {
			t.Fatal("StartTurn 拒绝时必须返回错误")
		}
		if existingView.Disposed || a.Views[childExisting.ID] != existingView {
			t.Fatalf("拒启不得摘除原本已存在的活视图: disposed=%v same=%v", existingView.Disposed, a.Views[childExisting.ID] == existingView)
		}

		// 2. 临时新建视图拒启：置 Disposed 并摘除。
		if _, err := host.StartSubsessionTurn(ctx, capext.SubsessionTurnRequest{SessionID: childTransient.ID, ParentSessionID: parent.ID, Prompt: "hi"}); err == nil {
			t.Fatal("StartTurn 拒绝时必须返回错误")
		}
		if a.Views[childTransient.ID] != nil {
			t.Fatal("拒启必须摘除本次临时新建的视图")
		}

		// 3. 已释放视图：直接拒绝且绝不调用 StartTurn。
		callsBefore := startCalls.Load()
		existingView.Disposed = true
		if _, err := host.StartSubsessionTurn(ctx, capext.SubsessionTurnRequest{SessionID: childExisting.ID, ParentSessionID: parent.ID, Prompt: "hi"}); err == nil {
			t.Fatal("已释放视图必须拒绝启动轮次")
		}
		if startCalls.Load() != callsBefore {
			t.Fatal("已释放视图拦截路径不得调用 StartTurn")
		}
	})

	t.Run("wake_collab_session_restores_held_batch_and_detaches_transient_view_on_reject", func(t *testing.T) {
		dataDir := t.TempDir()
		rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
		rt.BindDispatch(func(fn func()) { fn() })
		// 保持 rt.Agent == nil，使 DeliverBackgroundBatchToView 返回 false 以验证拒收归还与临时视图清理。
		a := &state.App{
			RT:      rt,
			DataDir: dataDir,
			Views:   map[string]*state.SessionView{},
			Models:  []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}},
		}
		a.InsertSessionSummary(session.Summary{ID: "parent-wake", Title: "Parent"}, 0)
		a.InsertSessionSummary(session.Summary{ID: "archived-wake", Title: "Archived", Archived: true}, 0)

		sessCtl := sessionctl.New(a)
		turnCtl := turnctl.New(a, sessCtl)
		host := New(Deps{App: a, Runtime: rt, Sessions: sessCtl, Turns: turnCtl})
		t.Cleanup(host.Close)

		hub := rt.Collab.Hub()
		hub.RestoreReady("parent-wake", delivery.Batch{
			Items: []delivery.ReadyItem{{
				Kind: delivery.ReadyOther,
				Report: &delivery.ReportItem{
					ID:        "rep-1",
					SessionID: "parent-wake",
					ChildID:   "child-1",
					Title:     "Worker",
					Status:    "done",
					Summary:   "all good",
				},
			}},
		})
		if hub.ReadyCount("parent-wake") == 0 {
			t.Fatal("前置条件失败：CollabHub 未入队就绪汇报")
		}

		host.WakeCollabSessionOnUI("parent-wake")
		if hub.HeldCount("parent-wake") == 0 {
			t.Fatal("DeliverBackgroundBatchToView 拒收时必须经 RestoreHeld 归还批次至 held 队列")
		}
		if a.Views["parent-wake"] != nil {
			t.Fatal("DeliverBackgroundBatchToView 拒收时必须摘除本次临时新建的视图")
		}

		// 归档会话不得被唤醒、不得新建视图，也不得消费批次。
		hub.RestoreReady("archived-wake", delivery.Batch{
			Items: []delivery.ReadyItem{{
				Kind: delivery.ReadyOther,
				Report: &delivery.ReportItem{
					ID:        "rep-2",
					SessionID: "archived-wake",
					ChildID:   "child-2",
					Status:    "done",
					Summary:   "skip archived",
				},
			}},
		})
		host.WakeCollabSessionOnUI("archived-wake")
		if a.Views["archived-wake"] != nil || hub.ReadyCount("archived-wake") == 0 {
			t.Fatalf("归档会话不得新建视图或消费就绪批次: view=%v ready=%d", a.Views["archived-wake"], hub.ReadyCount("archived-wake"))
		}
	})
}
