// events_unmount_test.go 回归验证 worktree.changed 定向推送、OnUIUnmount 按 (surfaceID, mountSeq) 注销、
// 迟到旧卸载不误伤新挂载、只读 RPC 零重查环以及 I24 会话作用域一致性校验。
package worktree

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func collectChangedEvents(pubs []pluginapi.UIPublishBody, fromIdx int) []pluginapi.UIPublishBody {
	var out []pluginapi.UIPublishBody
	for i := fromIdx; i < len(pubs); i++ {
		if pubs[i].Event == EventWorktreeChanged {
			out = append(out, pubs[i])
		}
	}
	return out
}

func TestWorktreeChangedTargetedDeliveryAndUnmountIsolation(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-1"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-1",
		ProjectID:         "proj-a",
		HasActiveWorktree: true,
		Branch:            "plume/s-1",
		Base:              "main",
		Root:              "/var/tmp/wt/s-1",
		Exists:            true,
		UnmergedCount:     1,
		BehindCount:       1,
	}
	fb.statuses["s-2"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-2",
		ProjectID:         "proj-b",
		HasActiveWorktree: true,
		Branch:            "plume/s-2",
		Base:              "main",
		Root:              "/var/tmp/wt/s-2",
		Exists:            true,
	}
	fb.items = []pluginapi.WorktreeManagedItem{
		{SessionID: "s-1", ProjectID: "proj-a", HasActiveWorktree: true, Branch: "plume/s-1", Base: "main", Exists: true, Active: true},
		{SessionID: "s-2", ProjectID: "proj-b", HasActiveWorktree: true, Branch: "plume/s-2", Base: "main", Exists: true, Active: true},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	const (
		settingsSurf = "plume.worktree:settings"
		chipS1Surf   = "plume.worktree:worktree_chip:pane1:s-1"
		chipS2Surf   = "plume.worktree:worktree_chip:pane2:s-2"
		chipProjSurf = "plume.worktree:worktree_chip:pane3:new-proj-a"
	)

	// 1. 以正 MountSeq 挂载 4 个原生视图表面（设置页、s-1 芯片、s-2 芯片、proj-a 新会话开关）。
	mounts := []pluginapi.UIMountRequest{
		{SurfaceID: settingsSurf, SlotID: SettingsSlotID, Kind: pluginapi.UISlotNativeSettings, MountSeq: 1},
		{SurfaceID: chipS1Surf, SlotID: ComposerChipSlotID, Kind: pluginapi.UISlotComposerChip, SessionID: "s-1", MountSeq: 2},
		{SurfaceID: chipS2Surf, SlotID: ComposerChipSlotID, Kind: pluginapi.UISlotComposerChip, SessionID: "s-2", MountSeq: 3},
		{
			SurfaceID: chipProjSurf,
			SlotID:    ComposerChipSlotID,
			Kind:      pluginapi.UISlotComposerChip,
			// plugintest.MountUI 会在 SessionID=="" 时自动回填默认 "test-session"，传单空格经 TrimSpace 还原空会话语义。
			SessionID: " ",
			Context:   json.RawMessage(`{"projectId":"proj-a"}`),
			MountSeq:  4,
		},
	}
	for _, req := range mounts {
		if err := h.MountUI(req); err != nil {
			t.Fatalf("MountUI(%s) failed: %v", req.SurfaceID, err)
		}
	}

	// 2. 对 s-1 执行 merge：仅设置页与 s-1 芯片收到 worktree.changed，s-2 与新会话开关不收到。
	mark := len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: chipS1Surf,
		SessionID: "s-1",
		Method:    rpcMethodMerge,
		Args:      json.RawMessage(`{"sessionId":"s-1"}`),
	}); err != nil {
		t.Fatalf("worktree.merge failed: %v", err)
	}
	evs := collectChangedEvents(h.PublishedUIs(), mark)
	if len(evs) != 2 {
		t.Fatalf("expected 2 targeted worktree.changed events after s-1 merge, got %d: %+v", len(evs), evs)
	}
	seenSeq := map[string]uint64{}
	for _, ev := range evs {
		if ev.Revision == 0 || ev.MountSeq == 0 || ev.SlotID == "" {
			t.Fatalf("invalid worktree.changed envelope: %+v", ev)
		}
		var payload worktreeChangedPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil || payload.SessionID != "s-1" {
			t.Fatalf("unexpected worktree.changed payload: %s err=%v", string(ev.Payload), err)
		}
		if payload.Running != nil || payload.Archived != nil {
			t.Fatalf("ordinary merge must omit running/archived flags, got %s", string(ev.Payload))
		}
		seenSeq[ev.SurfaceID] = ev.MountSeq
	}
	if seenSeq[settingsSurf] != 1 || seenSeq[chipS1Surf] != 2 {
		t.Fatalf("unexpected targets after s-1 merge: %+v", seenSeq)
	}

	// 3. 切换 proj-a 项目开关：命中 proj-a 新会话开关与 proj-a 会话芯片，不打扰设置页与 proj-b 芯片。
	mark = len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: chipProjSurf,
		Method:    rpcMethodSetProjectPick,
		Args:      json.RawMessage(`{"projectId":"proj-a","enabled":true}`),
	}); err != nil {
		t.Fatalf("worktree.set_project_pick failed: %v", err)
	}
	evs = collectChangedEvents(h.PublishedUIs(), mark)
	seenSeq = map[string]uint64{}
	for _, ev := range evs {
		var payload worktreeChangedPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil || payload.ProjectID != "proj-a" || payload.SessionID != "" {
			t.Fatalf("unexpected project pick changed payload: %s err=%v", string(ev.Payload), err)
		}
		seenSeq[ev.SurfaceID] = ev.MountSeq
	}
	if seenSeq[chipProjSurf] != 4 || seenSeq[chipS1Surf] != 2 || seenSeq[settingsSurf] != 0 || seenSeq[chipS2Surf] != 0 {
		t.Fatalf("unexpected targets after set_project_pick(proj-a): %+v", seenSeq)
	}

	// 4. 只读 RPC（status / list / get_config）绝不发出新的 worktree.changed，杜绝重查死循环。
	mark = len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: chipS1Surf, SessionID: "s-1", Method: rpcMethodStatus, Args: json.RawMessage(`{"sessionId":"s-1"}`),
	}); err != nil {
		t.Fatalf("worktree.status failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurf, Method: rpcMethodList, Args: json.RawMessage(`{"refresh":false}`),
	}); err != nil {
		t.Fatalf("worktree.list failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurf, Method: rpcMethodGetConfig,
	}); err != nil {
		t.Fatalf("worktree.get_config failed: %v", err)
	}
	if readEvs := collectChangedEvents(h.PublishedUIs(), mark); len(readEvs) != 0 {
		t.Fatalf("read-only RPCs must not emit worktree.changed, got %+v", readEvs)
	}

	// 5. 同表面以新 MountSeq=5 重挂后，迟到的旧序号 MountSeq=2 卸载不得误删新挂载（W35）。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: chipS1Surf, SlotID: ComposerChipSlotID, Kind: pluginapi.UISlotComposerChip, SessionID: "s-1", MountSeq: 5,
	}); err != nil {
		t.Fatalf("remount chipS1Surf seq=5 failed: %v", err)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: chipS1Surf, Reason: "stale_unmount", MountSeq: 2,
	}); err != nil {
		t.Fatalf("stale UnmountUI seq=2 failed: %v", err)
	}
	mark = len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: chipS1Surf, SessionID: "s-1", Method: rpcMethodSync, Args: json.RawMessage(`{"sessionId":"s-1"}`),
	}); err != nil {
		t.Fatalf("worktree.sync failed: %v", err)
	}
	evs = collectChangedEvents(h.PublishedUIs(), mark)
	var gotNewSeq uint64
	for _, ev := range evs {
		if ev.SurfaceID == chipS1Surf {
			gotNewSeq = ev.MountSeq
		}
	}
	if gotNewSeq != 5 {
		t.Fatalf("expected chipS1Surf to still receive worktree.changed with mountSeq=5 after stale unmount, got %d (evs=%+v)", gotNewSeq, evs)
	}

	// 6. 精确匹配 (SurfaceID, MountSeq) 卸载后，后续变更不再向已卸载表面发送 worktree.changed。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: chipS1Surf, Reason: "closed", MountSeq: 5,
	}); err != nil {
		t.Fatalf("UnmountUI chipS1Surf seq=5 failed: %v", err)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: settingsSurf, Reason: "closed", MountSeq: 1,
	}); err != nil {
		t.Fatalf("UnmountUI settingsSurf seq=1 failed: %v", err)
	}
	mark = len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurf, Method: rpcMethodSaveConfig, Args: json.RawMessage(`{"keepLimit":20}`),
	}); err != nil {
		t.Fatalf("worktree.save_config failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: chipS1Surf, SessionID: "s-1", Method: rpcMethodSync, Args: json.RawMessage(`{"sessionId":"s-1"}`),
	}); err != nil {
		t.Fatalf("worktree.sync after unmount failed: %v", err)
	}
	if afterEvs := collectChangedEvents(h.PublishedUIs(), mark); len(afterEvs) != 0 {
		t.Fatalf("unmounted surfaces must not receive worktree.changed, got %+v", afterEvs)
	}
}

func TestWorktreeRPCSessionScopeMismatchRejected(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-1"] = pluginapi.WorktreeStatusResponse{
		SessionID: "s-1", HasActiveWorktree: true, Branch: "plume/s-1", Base: "main", Exists: true,
	}
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	methods := []string{
		rpcMethodStatus,
		rpcMethodMerge,
		rpcMethodSync,
		rpcMethodAbortSync,
		rpcMethodRemove,
		rpcMethodClearError,
	}
	for _, method := range methods {
		_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: ComposerChipSlotID,
			SessionID: "s-1",
			Method:    method,
			Args:      json.RawMessage(`{"sessionId":"s-2"}`),
		})
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("method %s with mismatched sessionId must fail with CodeInvalidArgument, got %v", method, err)
		}
	}
}

func TestWorktreeLifecycleEventsEmitTargetedChanged(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-a"] = pluginapi.WorktreeStatusResponse{
		SessionID: "s-a", HasActiveWorktree: true, Branch: "plume/a", Base: "main", Exists: true,
	}
	fb.statuses["s-b"] = pluginapi.WorktreeStatusResponse{
		SessionID: "s-b", HasActiveWorktree: true, Branch: "plume/b", Base: "main", Exists: true,
	}
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	const (
		settingsSurf = "plume.worktree:settings"
		chipASurf    = "plume.worktree:worktree_chip:s-a"
		chipBSurf    = "plume.worktree:worktree_chip:s-b"
	)
	for _, req := range []pluginapi.UIMountRequest{
		{SurfaceID: settingsSurf, SlotID: SettingsSlotID, Kind: pluginapi.UISlotNativeSettings, MountSeq: 1},
		{SurfaceID: chipASurf, SlotID: ComposerChipSlotID, Kind: pluginapi.UISlotComposerChip, SessionID: "s-a", MountSeq: 2},
		{SurfaceID: chipBSurf, SlotID: ComposerChipSlotID, Kind: pluginapi.UISlotComposerChip, SessionID: "s-b", MountSeq: 3},
	} {
		if err := h.MountUI(req); err != nil {
			t.Fatalf("MountUI(%s) failed: %v", req.SurfaceID, err)
		}
	}

	mark := len(h.PublishedUIs())
	// 1. turn.started 仅向对应会话芯片推送 running=true，不打扰设置页或其他会话。
	if err := h.EmitSessionEvent(pluginapi.SessionEventBody{
		Event:     "turn.started",
		SessionID: "s-a",
	}); err != nil {
		t.Fatalf("EmitSessionEvent(turn.started) failed: %v", err)
	}
	waitChanged := func(from, want int, desc string) []pluginapi.UIPublishBody {
		t.Helper()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for {
			evs := collectChangedEvents(h.PublishedUIs(), from)
			if len(evs) >= want {
				return evs
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				t.Fatalf("timed out waiting for %d %s worktree.changed events, got %+v", want, desc, evs)
			}
		}
	}

	startEvs := waitChanged(mark, 1, "turn.started")
	if len(startEvs) != 1 || startEvs[0].SurfaceID != chipASurf {
		t.Fatalf("turn.started(s-a) must notify only chipA, got %+v", startEvs)
	}
	var startPayload worktreeChangedPayload
	if err := json.Unmarshal(startEvs[0].Payload, &startPayload); err != nil ||
		startPayload.SessionID != "s-a" || startPayload.Running == nil || !*startPayload.Running {
		t.Fatalf("turn.started must carry running=true for s-a, got %s err=%v", string(startEvs[0].Payload), err)
	}

	// 2. EventTurnFinished 通知设置页与 s-a 芯片，并携带 running=false 解锁运行态。
	mark = len(h.PublishedUIs())
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-turn-a",
		SessionID: "s-a",
		TurnID:    "t-1",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook(EventTurnFinished) failed: %v", err)
	}
	evs := waitChanged(mark, 2, "turn.finished")
	seen := map[string]bool{}
	for _, ev := range evs {
		if ev.MountSeq == 0 || ev.Revision == 0 {
			t.Fatalf("invalid lifecycle changed event: %+v", ev)
		}
		var payload worktreeChangedPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil ||
			payload.SessionID != "s-a" || payload.Running == nil || *payload.Running {
			t.Fatalf("EventTurnFinished must carry running=false for s-a, got %s err=%v", string(ev.Payload), err)
		}
		seen[ev.SurfaceID] = true
	}
	if !seen[settingsSurf] || !seen[chipASurf] || seen[chipBSurf] {
		t.Fatalf("EventTurnFinished(s-a) must notify only settings and chipA, got %+v", seen)
	}

	// 3. EventSessionStopped 向 s-a 芯片发送 running=false。
	mark = len(h.PublishedUIs())
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionStopped,
		EventID:   "ev-stop-a",
		SessionID: "s-a",
	}); err != nil {
		t.Fatalf("EmitHook(EventSessionStopped) failed: %v", err)
	}
	stopEvs := waitChanged(mark, 1, "session.stopped")
	var stopPayload worktreeChangedPayload
	if stopEvs[0].SurfaceID != chipASurf ||
		json.Unmarshal(stopEvs[0].Payload, &stopPayload) != nil ||
		stopPayload.Running == nil || *stopPayload.Running {
		t.Fatalf("EventSessionStopped must emit running=false to chipA, got %+v", stopEvs)
	}

	// 4. EventSessionArchived 携带 archived=true 且不覆写 running。
	mark = len(h.PublishedUIs())
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionArchived,
		EventID:   "ev-arch-a",
		SessionID: "s-a",
		Payload:   json.RawMessage(`{"archived":true}`),
	}); err != nil {
		t.Fatalf("EmitHook(EventSessionArchived) failed: %v", err)
	}
	archEvs := waitChanged(mark, 2, "session.archived")
	for _, ev := range archEvs {
		var payload worktreeChangedPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil ||
			payload.Archived == nil || !*payload.Archived || payload.Running != nil {
			t.Fatalf("EventSessionArchived must carry archived=true and omit running, got %s err=%v", string(ev.Payload), err)
		}
	}
}

func TestWorktreeMountFailureNoLeakAndNewSessionNoActiveFallback(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-active"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-active",
		ProjectID:         "proj-old",
		HasActiveWorktree: true,
		Branch:            "plume/old",
		Base:              "main",
		Root:              "/var/tmp/wt/s-active",
		Exists:            true,
	}
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	// 先挂载 s-active 芯片，使服务端记录 activeSessionID="s-active"。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "plume.worktree:worktree_chip:s-active",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "s-active",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI(s-active) failed: %v", err)
	}

	// 1. 新会话芯片（SessionID 经 TrimSpace 为空、仅含 projectId）挂载绝不回退探测或发布 s-active，但仍跟踪项目表面。
	fb.mu.Lock()
	actionsBefore := len(fb.actionsCalled)
	fb.mu.Unlock()
	pubBefore := len(h.PublishedUIs())
	const newProjSurf = "plume.worktree:worktree_chip:new-proj"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: newProjSurf,
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		// plugintest.MountUI 会在 SessionID=="" 时自动回填默认 "test-session"，传单空格经 TrimSpace 覆盖新会话空串路径。
		SessionID: " ",
		Context:   json.RawMessage(`{"projectId":"proj-new"}`),
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI(new-proj) failed: %v", err)
	}
	fb.mu.Lock()
	actionsAfter := len(fb.actionsCalled)
	fb.mu.Unlock()
	if actionsAfter != actionsBefore || len(h.PublishedUIs()) != pubBefore {
		t.Fatalf("new-session chip mount must not probe or publish activeSessionID: actions=%d->%d pubs=%d->%d",
			actionsBefore, actionsAfter, pubBefore, len(h.PublishedUIs()))
	}

	// 白盒直测字面量 SessionID==""（不经 plugintest 默认填充），确认仅登记 projectId 表面且绝不读取 activeSessionID。
	directSvc := &worktreeService{
		readyCh:         make(chan struct{}),
		activeSessionID: "s-active",
		mountedSurfaces: make(map[string]mountedSurface),
	}
	close(directSvc.readyCh)
	if err := directSvc.handleUIMount(t.Context(), pluginapi.UIMountRequest{
		SurfaceID: "direct:new-proj",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "",
		Context:   json.RawMessage(`{"projectId":"proj-direct"}`),
		MountSeq:  9,
	}, nil); err != nil {
		t.Fatalf("direct handleUIMount(empty sessionID) failed: %v", err)
	}
	tracked, ok := directSvc.mountedSurfaces["direct:new-proj"]
	if !ok || tracked.sessionID != "" || tracked.projectID != "proj-direct" || tracked.mountSeq != 9 {
		t.Fatalf("expected direct new-session mount tracked without activeSessionID fallback, got ok=%v entry=%+v", ok, tracked)
	}

	// 验证新会话项目表面已正确登记，set_project_pick(proj-new) 可定向命中。
	mark := len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: newProjSurf,
		Method:    rpcMethodSetProjectPick,
		Args:      json.RawMessage(`{"projectId":"proj-new","enabled":true}`),
	}); err != nil {
		t.Fatalf("set_project_pick(proj-new) failed: %v", err)
	}
	pickEvs := collectChangedEvents(h.PublishedUIs(), mark)
	if len(pickEvs) != 1 || pickEvs[0].SurfaceID != newProjSurf || pickEvs[0].MountSeq != 2 {
		t.Fatalf("expected set_project_pick(proj-new) to notify only newProjSurf seq=2, got %+v", pickEvs)
	}

	// 2. 设置页挂载失败时不得泄漏 tracked surface，后续配置变更不得向其发送 worktree.changed。
	fb.mu.Lock()
	fb.failAction = pluginapi.WorktreeActionList
	fb.mu.Unlock()
	const failedSettingsSurf = "plume.worktree:settings:failed"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: failedSettingsSurf,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  3,
	}); err == nil {
		t.Fatal("expected settings MountUI to fail when worktree.list fails")
	}
	fb.mu.Lock()
	fb.failAction = ""
	fb.mu.Unlock()

	mark = len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodSaveConfig,
		Args:      json.RawMessage(`{"keepLimit":22}`),
	}); err != nil {
		t.Fatalf("save_config failed: %v", err)
	}
	for _, ev := range collectChangedEvents(h.PublishedUIs(), mark) {
		if ev.SurfaceID == failedSettingsSurf {
			t.Fatalf("failed settings mount must not be tracked or receive events, got %+v", ev)
		}
	}
}
