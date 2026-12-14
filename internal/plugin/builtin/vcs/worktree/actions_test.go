// actions_test.go 端到端验证 I24 强类型工作树 RPC（status/list/merge/sync/abort_sync/remove/clear_error/set_project_pick）、
// 禁止活跃会话写目标回退与同义键拒收、脏树与干净树 session.deleteNote RPC、SlotDeleteNote 轻槽位生命周期以及中英语言实时刷新。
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

	// 1. 挂载冲突态芯片后通过 worktree.status 读取状态并触发 worktree.abort_sync 解除冲突。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "s-conf",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI composer_chip failed: %v", err)
	}
	stResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SessionID: "s-conf",
		Method:    rpcMethodStatus,
		Args:      json.RawMessage(`{"sessionId":"s-conf","refresh":true}`),
	})
	if err != nil {
		t.Fatalf("worktree.status failed: %v", err)
	}
	var stOut pluginapi.WorktreeStatusResponse
	if err := json.Unmarshal(stResp.Result, &stOut); err != nil || !stOut.Conflicted || len(stOut.ConflictFiles) != 2 {
		t.Fatalf("unexpected conflicted status: %s err=%v", string(stResp.Result), err)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SessionID: "s-conf",
		Method:    rpcMethodAbortSync,
		Args:      json.RawMessage(`{"sessionId":"s-conf"}`),
	}); err != nil {
		t.Fatalf("worktree.abort_sync failed: %v", err)
	}
	fb.mu.Lock()
	abortedReq := fb.lastSyncReq
	fb.mu.Unlock()
	if abortedReq.SessionID != "s-conf" || !abortedReq.Abort {
		t.Fatalf("expected sync(abort=true) for s-conf, got %+v", abortedReq)
	}

	// 2. 依次通过 worktree.* RPC 执行 sync、merge、list 与 remove，并验证缺失 sessionId 绝不回退到活跃会话（D21）。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodMerge,
		Args:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("worktree.merge without sessionId must fail instead of falling back to active session")
	}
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

	// 3. 建树失败态与 clear_error 动作。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-err:worktree_chip",
		SessionID: "s-err",
		Method:    rpcMethodClearError,
		Args:      json.RawMessage(`{"sessionId":"s-err"}`),
	}); err != nil {
		t.Fatalf("worktree.clear_error failed: %v", err)
	}
	fb.mu.Lock()
	clearReq := fb.lastRemoveReq
	fb.mu.Unlock()
	if clearReq.SessionID != "s-err" || !clearReq.ClearErrorOnly {
		t.Fatalf("expected remove(clearErrorOnly=true) for s-err, got %+v", clearReq)
	}

	// 4. 项目新对话勾选切换（set_project_pick）仅接受规范 projectId/enabled（I24 禁止同义键）。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: ComposerChipSlotID,
		Method:    rpcMethodSetProjectPick,
		Args:      json.RawMessage(`{"project_id":"proj-a","value":true}`),
	}); err == nil {
		t.Fatal("set_project_pick must reject deprecated synonym keys project_id/value")
	}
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

	// 5. open_settings 强校验 gestureToken；带真实令牌时触发 HostActionOpenPanel。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SessionID: "s-conf",
		Method:    rpcMethodSlotInvoke,
		Args:      json.RawMessage(`{"slotId":"worktree_chip","actionId":"open_settings"}`),
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("open_settings without gestureToken must fail with CodeInvalidArgument, got %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-conf:worktree_chip",
		SessionID: "s-conf",
		Method:    rpcMethodSlotInvoke,
		Args:      json.RawMessage(`{"slotId":"worktree_chip","actionId":"open_settings","gestureToken":"tok-open-settings-1"}`),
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

	// 6. 全流程严禁发布非 delete_note 的声明式文档（D20/D21）。
	for _, pub := range h.PublishedUIs() {
		if len(pub.Document) > 0 && pub.SlotID != DeleteNoteSlotID {
			t.Fatalf("unexpected declarative document published for slot %q: %+v", pub.SlotID, pub)
		}
	}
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

	// 3. 显式挂载 SlotDeleteNote 后切换至 en，核验仅 delete_note 声明式横幅随语言刷新。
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

	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatal(err)
	}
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
