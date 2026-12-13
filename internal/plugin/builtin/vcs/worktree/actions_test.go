// actions_test.go 端到端验证输入框芯片各状态（冲突/收回/建树失败/清空）、合并/同步/放弃同步/移除/项目开关动作、
// 脏树与干净树 session.deleteNote RPC、SlotDeleteNote 轻槽位生命周期以及中英语言实时刷新。
package worktree

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestComposerChipActionsLifecycleAndProjectPick(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-conf"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-conf",
		ProjectID:         "proj-a",
		HasActiveWorktree: true,
		Branch:            "plume/sync-branch",
		Base:              "main",
		Root:              "/var/tmp/wt/s-conf",
		Exists:            true,
		Conflicted:        true,
		ConflictFiles:     []string{"a.go", "b.go"},
		UnmergedCount:     1,
		BehindCount:       2,
	}
	fb.statuses["s-err"] = pluginapi.WorktreeStatusResponse{
		SessionID: "s-err",
		ProjectID: "proj-a",
		Error:     "git worktree add failed: branch already checked out",
	}
	fb.statuses["s-none"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-none",
		ProjectID:         "proj-a",
		HasActiveWorktree: false,
	}
	fb.statuses["s-det"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-det",
		ProjectID:         "proj-a",
		HasActiveWorktree: true,
		Branch:            "plume/detached-branch",
		Base:              "main",
		Detached:          true,
		Exists:            false,
	}
	fb.items = []pluginapi.WorktreeManagedItem{
		{
			SessionID:         "s-conf",
			ProjectID:         "proj-a",
			HasActiveWorktree: true,
			Branch:            "plume/sync-branch",
			Base:              "main",
			Root:              "/var/tmp/wt/s-conf",
			Exists:            true,
			Conflicted:        true,
			ConflictFiles:     []string{"a.go", "b.go"},
			UnmergedCount:     1,
			BehindCount:       2,
			Active:            true,
		},
		{
			SessionID:         "s-det",
			ProjectID:         "proj-a",
			HasActiveWorktree: true,
			Branch:            "plume/detached-branch",
			Base:              "main",
			Detached:          true,
			Exists:            false,
		},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithSessionID("s-conf"),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	// 1. 冲突态芯片包含 abort_sync，且 merge 禁用。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "s-conf",
	}); err != nil {
		t.Fatalf("MountUI composer_chip failed: %v", err)
	}
	_, confChip := waitForPublishedUI(t, h, "conflicted composer chip", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-conf:worktree_chip" && !doc.Disabled && doc.Badge == "冲突"
	})
	if _, ok := findNodeByID(confChip.Nodes, actionAbortSync); !ok {
		t.Fatalf("conflicted chip missing abort_sync button: %+v", confChip.Nodes)
	}
	if mergeBtn, ok := findNodeByID(confChip.Nodes, actionMerge); !ok || !mergeBtn.Disabled {
		t.Fatalf("expected merge button disabled while conflicted, got %+v", mergeBtn)
	}

	// 2. 触发 abort_sync -> 清除冲突态，芯片恢复 sync + merge 可用。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SlotID:    ComposerChipSlotID,
		ActionID:  actionAbortSync,
		SessionID: "s-conf",
	}); err != nil {
		t.Fatalf("abort_sync failed: %v", err)
	}
	fb.mu.Lock()
	abortedReq := fb.lastSyncReq
	fb.mu.Unlock()
	if abortedReq.SessionID != "s-conf" || !abortedReq.Abort {
		t.Fatalf("expected sync(abort=true) for s-conf, got %+v", abortedReq)
	}
	waitForPublishedUI(t, h, "chip recovered after abort_sync", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		if pub.SurfaceID != "session:s-conf:worktree_chip" || doc.Disabled {
			return false
		}
		_, hasSync := findNodeByID(doc.Nodes, actionSync)
		return hasSync
	})

	// 3. 依次通过 worktree.* RPC 执行 sync、merge、list、save_config 与 remove。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: ComposerChipSlotID,
		Method:    rpcMethodSync,
		SessionID: "s-conf",
		Args:      json.RawMessage(`{"sessionId":"s-conf"}`),
	}); err != nil {
		t.Fatalf("worktree.sync RPC failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: ComposerChipSlotID,
		Method:    rpcMethodMerge,
		SessionID: "s-conf",
		Args:      json.RawMessage(`{"sessionId":"s-conf"}`),
	}); err != nil {
		t.Fatalf("worktree.merge RPC failed: %v", err)
	}
	fb.mu.Lock()
	mergedSID := fb.lastMergeReq.SessionID
	fb.mu.Unlock()
	if mergedSID != "s-conf" {
		t.Fatalf("expected merge for s-conf, got %q", mergedSID)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodList,
		Args:      json.RawMessage(`{"refresh":true}`),
	}); err != nil {
		t.Fatalf("worktree.list RPC failed: %v", err)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodRemove,
		Args:      json.RawMessage(`{"sessionId":"s-det","force":true}`),
	}); err != nil {
		t.Fatalf("worktree.remove RPC failed: %v", err)
	}
	fb.mu.Lock()
	remReq := fb.lastRemoveReq
	fb.mu.Unlock()
	if remReq.SessionID != "s-det" || !remReq.Force || remReq.ClearErrorOnly {
		t.Fatalf("unexpected remove request for s-det: %+v", remReq)
	}

	// 4. 建树失败态芯片与 clear_error 动作。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-err",
		SessionID: "s-err",
	}); err != nil {
		t.Fatal(err)
	}
	_, errChip := waitForPublishedUI(t, h, "error chip for s-err", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-err:worktree_chip" && !doc.Disabled && doc.Badge == "失败"
	})
	if _, ok := findNodeByID(errChip.Nodes, actionClearError); !ok {
		t.Fatalf("error chip missing clear_error button: %+v", errChip.Nodes)
	}
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: "session:s-err:worktree_chip",
		SlotID:    ComposerChipSlotID,
		ActionID:  actionClearError,
		SessionID: "s-err",
	}); err != nil {
		t.Fatalf("clear_error failed: %v", err)
	}
	fb.mu.Lock()
	clearReq := fb.lastRemoveReq
	fb.mu.Unlock()
	if clearReq.SessionID != "s-err" || !clearReq.ClearErrorOnly {
		t.Fatalf("expected remove(clearErrorOnly=true) for s-err, got %+v", clearReq)
	}
	waitForPublishedUI(t, h, "s-err chip cleared", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-err:worktree_chip" && doc.Disabled && len(doc.Nodes) == 0
	})

	// 5. 无工作树会话发布 Disabled=true 清空。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-none",
		SessionID: "s-none",
	}); err != nil {
		t.Fatal(err)
	}
	waitForPublishedUI(t, h, "no-worktree session cleared", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-none:worktree_chip" && doc.Disabled && len(doc.Nodes) == 0
	})

	// 6. 项目新对话勾选切换（set_project_pick）与 slot.invoke 路由。
	pickResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: ComposerChipSlotID,
		Method:    rpcMethodSlotInvoke,
		SessionID: "s-none",
		Args: json.RawMessage(`{
			"slotId":"worktree_chip",
			"actionId":"set_project_pick",
			"payload":{"projectId":"proj-a","enabled":true}
		}`),
	})
	if err != nil {
		t.Fatalf("slot.invoke(set_project_pick) failed: %v", err)
	}
	var pickOut pluginapi.WorktreeSetProjectPickResponse
	if err := json.Unmarshal(pickResp.Result, &pickOut); err != nil || pickOut.ProjectID != "proj-a" || !pickOut.Enabled {
		t.Fatalf("unexpected set_project_pick result: %s err=%v", string(pickResp.Result), err)
	}

	// 7. open_settings 强校验 gestureToken；带真实令牌时触发 HostActionOpenPanel。
	err = h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SlotID:    ComposerChipSlotID,
		ActionID:  actionOpenSettings,
		SessionID: "s-conf",
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("open_settings without gestureToken must fail with CodeInvalidArgument, got %v", err)
	}
	openPayload := mustMarshalJSON(t, uischema.ActionEvent{
		DocumentID:   ComposerChipSlotID,
		Slot:         uischema.SlotComposerChip,
		Revision:     1,
		ActionID:     actionOpenSettings,
		GestureToken: "tok-open-settings-1",
		Values:       map[string]json.RawMessage{},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SlotID:    ComposerChipSlotID,
		ActionID:  actionOpenSettings,
		SessionID: "s-conf",
		Payload:   openPayload,
	}); err != nil {
		t.Fatalf("open_settings with gestureToken failed: %v", err)
	}
	var openedSettings bool
	for _, a := range h.HostActions() {
		if a.Kind == uischema.HostActionOpenPanel && a.Target == SettingsSlotID && a.GestureToken == "tok-open-settings-1" {
			openedSettings = true
			break
		}
	}
	if !openedSettings {
		t.Fatalf("expected HostActionOpenPanel(settings), got %+v", h.HostActions())
	}

	// 8. 会话删除与关闭后立即清空芯片。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-conf",
		SessionID: "s-conf",
	}); err != nil {
		t.Fatal(err)
	}
	waitForPublishedUI(t, h, "deleted session chip cleared", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-conf:worktree_chip" && doc.Disabled && len(doc.Nodes) == 0
	})
}

func TestDeleteNoteRPCAndLocaleSwitch(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-dirty"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-dirty",
		HasActiveWorktree: true,
		Branch:            "plume/dirty-task",
		Base:              "main",
		Root:              "/var/tmp/wt/s-dirty",
		Exists:            true,
		Dirty:             true,
		Uncommitted:       []string{"main.go", "util.go"},
		UnmergedCount:     3,
	}
	fb.statuses["s-clean"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-clean",
		HasActiveWorktree: true,
		Branch:            "plume/clean-task",
		Base:              "main",
		Root:              "/var/tmp/wt/s-clean",
		Exists:            true,
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithSessionID("s-dirty"),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	// 1. 脏树 session.deleteNote RPC：触发 Refresh=true 并返回完整风险结构。
	dirtyResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DeleteNoteSlotID,
		Method:    rpcMethodDeleteNote,
		SessionID: "s-dirty",
		Args:      json.RawMessage(`{"sessionId":"s-dirty"}`),
	})
	if err != nil {
		t.Fatalf("session.deleteNote(s-dirty) failed: %v", err)
	}
	fb.mu.Lock()
	lastStatus := fb.lastStatusReq
	fb.mu.Unlock()
	if lastStatus.SessionID != "s-dirty" || !lastStatus.Refresh {
		t.Fatalf("expected Refresh=true status probe for s-dirty, got %+v", lastStatus)
	}
	var dirtyOut deleteNoteRPCResult
	if err := json.Unmarshal(dirtyResp.Result, &dirtyOut); err != nil {
		t.Fatalf("decode dirty deleteNote result: %v", err)
	}
	if !dirtyOut.Show || dirtyOut.Branch != "plume/dirty-task" || len(dirtyOut.Uncommitted) != 2 || dirtyOut.Unmerged != 3 ||
		!strings.Contains(dirtyOut.Title, "plume/dirty-task") || !strings.Contains(dirtyOut.Detail, "2 个未提交文件") {
		t.Fatalf("unexpected dirty deleteNote result: %+v", dirtyOut)
	}

	// 2. 干净树 session.deleteNote RPC 返回 show:false。
	cleanResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DeleteNoteSlotID,
		Method:    rpcMethodDeleteNote,
		SessionID: "s-clean",
		Args:      json.RawMessage(`{"sessionId":"s-clean"}`),
	})
	if err != nil {
		t.Fatalf("session.deleteNote(s-clean) failed: %v", err)
	}
	var cleanOut deleteNoteRPCResult
	if err := json.Unmarshal(cleanResp.Result, &cleanOut); err != nil {
		t.Fatalf("decode clean deleteNote result: %v", err)
	}
	if cleanOut.Show || cleanOut.Title != "" || cleanOut.Detail != "" || len(cleanOut.Uncommitted) != 0 || cleanOut.Unmerged != 0 {
		t.Fatalf("expected clean tree show=false with empty fields, got %+v", cleanOut)
	}

	// 3. 显式挂载 SlotDeleteNote 与 SlotComposerChip 后切换至 en，核验双语同步刷新。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "session:s-dirty:delete_note",
		SlotID:    DeleteNoteSlotID,
		Kind:      pluginapi.UISlotDeleteNote,
		SessionID: "s-dirty",
	}); err != nil {
		t.Fatalf("MountUI(delete_note) failed: %v", err)
	}
	waitForPublishedUI(t, h, "zh delete_note banner", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-dirty:delete_note" && doc.Slot == uischema.SlotDeleteNote &&
			!doc.Disabled && strings.Contains(doc.Title, "未保存改动")
	})

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "session:s-dirty:worktree_chip",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "s-dirty",
	}); err != nil {
		t.Fatalf("MountUI(worktree_chip) failed: %v", err)
	}

	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatal(err)
	}

	waitForPublishedUI(t, h, "en native_settings", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.Title == "Worktrees"
	})
	waitForPublishedUI(t, h, "en composer_chip", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		if pub.SurfaceID != "session:s-dirty:worktree_chip" || doc.Disabled {
			return false
		}
		btn, ok := findNodeByID(doc.Nodes, actionMerge)
		return ok && btn.Label == "Merge"
	})
	waitForPublishedUI(t, h, "en delete_note banner", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-dirty:delete_note" && doc.Slot == uischema.SlotDeleteNote &&
			!doc.Disabled && strings.Contains(doc.Title, "unsaved work")
	})

	enRPC, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: DeleteNoteSlotID,
		Method:    rpcMethodDeleteNote,
		SessionID: "s-dirty",
		Args:      json.RawMessage(`{"sessionId":"s-dirty"}`),
	})
	if err != nil {
		t.Fatalf("en session.deleteNote failed: %v", err)
	}
	var enOut deleteNoteRPCResult
	if err := json.Unmarshal(enRPC.Result, &enOut); err != nil || !enOut.Show || !strings.Contains(enOut.Detail, "uncommitted file") {
		t.Fatalf("expected English deleteNote detail after locale switch, got %+v err=%v", enOut, err)
	}

	// 4. 卸载 delete_note 槽位后自动发送 Disabled=true 清空文档。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: "session:s-dirty:delete_note",
		Reason:    "dialog_closed",
	}); err != nil {
		t.Fatalf("UnmountUI(delete_note) failed: %v", err)
	}
	waitForPublishedUI(t, h, "unmounted delete_note cleared", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-dirty:delete_note" && doc.Disabled && len(doc.Nodes) == 0
	})
}
