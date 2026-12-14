// server_test.go 通过 plugintest 真双工管道验证 plume.worktree 纯契约插件的
// 假宿主基础设施、清单合法性与外部发行身份可移植性、强类型配置保存/清理与错误透传。
package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

var allWorktreeCaps = []pluginapi.Capability{
	pluginapi.CapWorktree,
	pluginapi.CapSessionsRead,
	pluginapi.CapUIPublish,
	pluginapi.CapUIHostAction,
}

type fakeWorktreeBackend struct {
	mu            sync.Mutex
	config        pluginapi.WorktreeConfig
	resolvedRoot  string
	items         []pluginapi.WorktreeManagedItem
	statuses      map[string]pluginapi.WorktreeStatusResponse
	projectPicks  map[string]bool
	actionsCalled []string
	lastStatusReq pluginapi.WorktreeStatusRequest
	lastMergeReq  pluginapi.WorktreeMergeRequest
	lastSyncReq   pluginapi.WorktreeSyncRequest
	lastRemoveReq pluginapi.WorktreeRemoveRequest
	lastCleanReq  pluginapi.WorktreeCleanRequest
	failAction    string
	failErr       error
	mergeRespFn   func(req pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error)
	syncRespFn    func(req pluginapi.WorktreeSyncRequest) (pluginapi.WorktreeSyncResponse, error)
	cleanRespFn   func(req pluginapi.WorktreeCleanRequest) (pluginapi.WorktreeCleanResponse, error)
	removeRespFn  func(req pluginapi.WorktreeRemoveRequest) (pluginapi.WorktreeRemoveResponse, error)
	saveConfigErr error
}

func newFakeWorktreeBackend() *fakeWorktreeBackend {
	return &fakeWorktreeBackend{
		config: pluginapi.WorktreeConfig{
			RootDir:    "~/.plume-mygo/worktrees",
			FetchFirst: false,
			AutoClean:  false,
			KeepLimit:  15,
		},
		resolvedRoot: "/var/tmp/plume-wt",
		statuses:     make(map[string]pluginapi.WorktreeStatusResponse),
		projectPicks: make(map[string]bool),
	}
}

func (f *fakeWorktreeBackend) handle(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.actionsCalled = append(f.actionsCalled, req.Action)
	if f.failAction != "" && f.failAction == req.Action {
		err := f.failErr
		if err == nil {
			err = pluginapi.NewError(pluginapi.CodeHandlerError, "injected failure")
		}
		return pluginapi.CapabilityResult{}, err
	}

	switch req.Action {
	case pluginapi.WorktreeActionGetConfig:
		return marshalCapResult(pluginapi.WorktreeConfigResponse{
			Config:          f.config,
			ResolvedRootDir: f.resolvedRoot,
		})

	case pluginapi.WorktreeActionSaveConfig:
		if f.saveConfigErr != nil {
			return pluginapi.CapabilityResult{}, f.saveConfigErr
		}
		var in pluginapi.WorktreeSaveConfigRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.config = in.Config
		if strings.TrimSpace(in.Config.RootDir) != "" {
			f.resolvedRoot = "/resolved/" + strings.TrimLeft(in.Config.RootDir, "~/")
		}
		return marshalCapResult(pluginapi.WorktreeConfigResponse{
			Config:          f.config,
			ResolvedRootDir: f.resolvedRoot,
		})

	case pluginapi.WorktreeActionList:
		cp := append([]pluginapi.WorktreeManagedItem(nil), f.items...)
		return marshalCapResult(pluginapi.WorktreeListResponse{
			Items:           cp,
			Config:          f.config,
			ResolvedRootDir: f.resolvedRoot,
		})

	case pluginapi.WorktreeActionStatus:
		var in pluginapi.WorktreeStatusRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.lastStatusReq = in
		if st, ok := f.statuses[in.SessionID]; ok {
			if st.ProjectID != "" {
				st.ProjectPicked = f.projectPicks[st.ProjectID]
			}
			return marshalCapResult(st)
		}
		return marshalCapResult(pluginapi.WorktreeStatusResponse{
			SessionID:     in.SessionID,
			ProjectID:     in.ProjectID,
			ProjectPicked: f.projectPicks[in.ProjectID],
		})

	case pluginapi.WorktreeActionSetProjectPick:
		var in pluginapi.WorktreeSetProjectPickRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.projectPicks[in.ProjectID] = in.Enabled
		return marshalCapResult(pluginapi.WorktreeSetProjectPickResponse{
			ProjectID: in.ProjectID,
			Enabled:   in.Enabled,
		})

	case pluginapi.WorktreeActionMerge:
		var in pluginapi.WorktreeMergeRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.lastMergeReq = in
		if f.mergeRespFn != nil {
			resp, err := f.mergeRespFn(in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapResult(resp)
		}
		st := f.statuses[in.SessionID]
		st.UnmergedCount = 0
		f.statuses[in.SessionID] = st
		return marshalCapResult(pluginapi.WorktreeMergeResponse{
			Commits:      2,
			BaseBranch:   firstNonEmpty(st.Base, "main"),
			SourceBranch: st.Branch,
			MergedCommit: "abc1234",
		})

	case pluginapi.WorktreeActionSync:
		var in pluginapi.WorktreeSyncRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.lastSyncReq = in
		if f.syncRespFn != nil {
			resp, err := f.syncRespFn(in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapResult(resp)
		}
		st := f.statuses[in.SessionID]
		if in.Abort {
			st.Conflicted = false
			st.ConflictFiles = nil
			f.statuses[in.SessionID] = st
			return marshalCapResult(pluginapi.WorktreeSyncResponse{
				Aborted:    true,
				BaseBranch: firstNonEmpty(st.Base, "main"),
			})
		}
		st.BehindCount = 0
		f.statuses[in.SessionID] = st
		return marshalCapResult(pluginapi.WorktreeSyncResponse{
			Commits:    3,
			BaseBranch: firstNonEmpty(st.Base, "main"),
		})

	case pluginapi.WorktreeActionRemove:
		var in pluginapi.WorktreeRemoveRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.lastRemoveReq = in
		if f.removeRespFn != nil {
			resp, err := f.removeRespFn(in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapResult(resp)
		}
		branch := f.statuses[in.SessionID].Branch
		delete(f.statuses, in.SessionID)
		f.items = removeManagedItemBySession(f.items, in.SessionID)
		return marshalCapResult(pluginapi.WorktreeRemoveResponse{
			OK:        true,
			SessionID: in.SessionID,
			Branch:    branch,
		})

	case pluginapi.WorktreeActionClean:
		var in pluginapi.WorktreeCleanRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		f.lastCleanReq = in
		if f.cleanRespFn != nil {
			resp, err := f.cleanRespFn(in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapResult(resp)
		}
		var cleaned []string
		kept := make([]pluginapi.WorktreeManagedItem, 0, len(f.items))
		for _, it := range f.items {
			if !it.Active && !it.Dirty && len(it.Uncommitted) == 0 && !it.Conflicted {
				cleaned = append(cleaned, it.SessionID)
				delete(f.statuses, it.SessionID)
				continue
			}
			kept = append(kept, it)
		}
		f.items = kept
		return marshalCapResult(pluginapi.WorktreeCleanResponse{
			CleanedSessionIDs: cleaned,
			SkippedActive:     len(kept),
		})

	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "unexpected action "+req.Action)
	}
}

func marshalCapResult(v any) (pluginapi.CapabilityResult, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return pluginapi.CapabilityResult{Data: b}, nil
}

func waitForPublishedUI(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody, doc uischema.Document) bool,
) (pluginapi.UIPublishBody, uischema.Document) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published UI document (%s): %v raw=%s", desc, err, string(pubs[i].Document))
			}
			if match(pubs[i], doc) {
				return pubs[i], doc
			}
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for published UI: %s (total=%d)", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}, uischema.Document{}
		}
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json failed: %v", err)
	}
	return raw
}

func TestManifestDefaultsAndExternalPortabilityValidation(t *testing.T) {
	srv, m := NewServer(pluginapi.Identity{})
	if srv.Identity().ID != PluginID || srv.Identity().Version != DefaultVersion {
		t.Fatalf("unexpected default identity: %+v", srv.Identity())
	}
	if m.ManifestVersion != pluginapi.ManifestVersion || m.ID != PluginID || m.Version != DefaultVersion {
		t.Fatalf("unexpected default manifest header: %+v", m)
	}
	if m.API != pluginapi.V2_2Range || m.Runtime != pluginapi.RuntimeNativeBin || m.Activation.Mode != pluginapi.ActivationOnDemand {
		t.Fatalf("unexpected api/runtime/activation: api=%+v rt=%q act=%+v", m.API, m.Runtime, m.Activation)
	}
	if m.Observe != pluginapi.StewardObserveAll {
		t.Fatalf("expected Observe=%q to receive live turn/archive events, got %q", pluginapi.StewardObserveAll, m.Observe)
	}

	wantCaps := map[pluginapi.Capability]bool{
		pluginapi.CapWorktree:     false,
		pluginapi.CapSessionsRead: false,
		pluginapi.CapUIPublish:    false,
		pluginapi.CapUIHostAction: false,
	}
	for _, cg := range m.Capabilities {
		if _, ok := wantCaps[cg.Name]; ok {
			wantCaps[cg.Name] = true
		}
	}
	for capName, seen := range wantCaps {
		if !seen {
			t.Fatalf("manifest missing required capability %q", capName)
		}
	}

	wantEvents := map[pluginapi.EventHook]bool{
		pluginapi.EventSessionOpened:   false,
		pluginapi.EventSessionClosed:   false,
		pluginapi.EventSessionArchived: false,
		pluginapi.EventSessionDeleted:  false,
		pluginapi.EventTurnFinished:    false,
	}
	for _, ev := range m.Events {
		if _, ok := wantEvents[ev]; ok {
			wantEvents[ev] = true
		}
	}
	for ev, seen := range wantEvents {
		if !seen {
			t.Fatalf("manifest missing required event %q", ev)
		}
	}

	var hasSettings, hasChip, hasDeleteNote bool
	for _, sl := range m.UISlots {
		switch sl.Kind {
		case pluginapi.UISlotNativeSettings:
			if sl.ID != SettingsSlotID || sl.SettingsNavGroup != "" {
				t.Fatalf("native_settings slot must use id=%q and empty SettingsNavGroup, got %+v", SettingsSlotID, sl)
			}
			hasSettings = true
		case pluginapi.UISlotComposerChip:
			if sl.ID != ComposerChipSlotID || sl.Icon != "git" {
				t.Fatalf("composer_chip slot mismatch: %+v", sl)
			}
			hasChip = true
		case pluginapi.UISlotDeleteNote:
			if sl.ID != DeleteNoteSlotID {
				t.Fatalf("delete_note slot mismatch: %+v", sl)
			}
			hasDeleteNote = true
		}
	}
	if !hasSettings || !hasChip || !hasDeleteNote {
		t.Fatalf("incomplete uiSlots: settings=%v chip=%v deleteNote=%v", hasSettings, hasChip, hasDeleteNote)
	}

	// 外部发行身份参数化校验：零硬编码 "plume.worktree"，附加产物后完整通过 Manifest.Validate。
	extSrv, extM := NewServer(pluginapi.Identity{
		ID:      "acme.worktree-portability",
		Version: "2.3.4",
	})
	if extSrv.Identity().ID != "acme.worktree-portability" || extM.ID != "acme.worktree-portability" || extM.Version != "2.3.4" {
		t.Fatalf("external identity not preserved: srv=%+v manifest=%+v", extSrv.Identity(), extM)
	}
	rawExt, err := json.Marshal(extM)
	if err != nil {
		t.Fatalf("marshal external manifest: %v", err)
	}
	if strings.Contains(string(rawExt), PluginID) {
		t.Fatalf("external manifest leaked hardcoded PluginID: %s", string(rawExt))
	}
	extM.Artifacts = map[string]pluginapi.Artifact{
		"linux-amd64": {
			Path:   "bin/linux-amd64/plugin",
			SHA256: strings.Repeat("b", 64),
			Size:   4096,
		},
	}
	if err := extM.Validate(); err != nil {
		t.Fatalf("external manifest Validate failed: %v", err)
	}
}

func TestStartupMountSettingsSaveCleanAndErrorPropagation(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.items = []pluginapi.WorktreeManagedItem{
		{
			SessionID:         "s-active",
			ProjectID:         "p-1",
			HasActiveWorktree: true,
			Branch:            "plume/feat-login",
			Base:              "main",
			Root:              "/var/tmp/plume-wt/s-active",
			Exists:            true,
			UnmergedCount:     2,
			Active:            true,
		},
		{
			SessionID:         "s-idle",
			ProjectID:         "p-1",
			HasActiveWorktree: true,
			Branch:            "plume/old-cleanup",
			Base:              "main",
			Root:              "/var/tmp/plume-wt/s-idle",
			Exists:            true,
			Active:            false,
		},
	}
	fb.statuses["s-active"] = statusFromManagedItem(fb.items[0])
	fb.statuses["s-idle"] = statusFromManagedItem(fb.items[1])

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithSessionID("s-active"),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	// 1. 挂载原生设置页与活跃会话芯片，不得再发布任何旧声明式 settings 或 composer_chip 文档（D20/D21）。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI(native_settings) failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "session:s-idle:worktree_chip",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "s-idle",
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI(composer_chip) failed: %v", err)
	}
	for _, pub := range h.PublishedUIs() {
		if len(pub.Document) > 0 && pub.SlotID != DeleteNoteSlotID {
			t.Fatalf("D20/D21: must not publish declarative document for slot %q: %+v", pub.SlotID, pub)
		}
	}

	// 2. 通过强类型 worktree.save_config RPC 保存配置并核验 worktree.get_config 与 worktree.changed。
	mark := len(h.PublishedUIs())
	saveResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodSaveConfig,
		Args: mustMarshalJSON(t, pluginapi.WorktreeSaveConfigRequest{
			Config: pluginapi.WorktreeConfig{
				RootDir:    "~/custom-wt",
				FetchFirst: true,
				AutoClean:  true,
				KeepLimit:  24,
			},
		}),
	})
	if err != nil {
		t.Fatalf("worktree.save_config failed: %v", err)
	}
	var savedCfg pluginapi.WorktreeConfigResponse
	if err := json.Unmarshal(saveResp.Result, &savedCfg); err != nil || !savedCfg.Config.FetchFirst || !savedCfg.Config.AutoClean || savedCfg.Config.KeepLimit != 24 {
		t.Fatalf("unexpected save_config response: %s err=%v", string(saveResp.Result), err)
	}
	if evs := collectChangedEvents(h.PublishedUIs(), mark); len(evs) != 1 || evs[0].SurfaceID != SettingsSlotID {
		t.Fatalf("expected worktree.changed for settings after save_config, got %+v", evs)
	}

	// 3. 非法 keepLimit（字符串或越界）返回 CodeInvalidArgument 并推送错误 Toast；旧同义键不再生效。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodSaveConfig,
		Args:      json.RawMessage(`{"keepLimit":"not-a-num"}`),
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument for invalid keepLimit, got %v", err)
	}
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    "page_next",
	})
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
		t.Fatalf("removed pagination action page_next must return CodeNotFound, got %v", err)
	}

	// 4. 立即清理闲置目录：清理 s-idle、定向推送 worktree.changed 并推送成功 Toast。
	mark = len(h.PublishedUIs())
	cleanResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodClean,
		Args:      mustMarshalJSON(t, pluginapi.WorktreeCleanRequest{IgnoreAutoCleanFlag: true}),
	})
	if err != nil {
		t.Fatalf("worktree.clean failed: %v", err)
	}
	var cleanOut pluginapi.WorktreeCleanResponse
	if err := json.Unmarshal(cleanResp.Result, &cleanOut); err != nil || len(cleanOut.CleanedSessionIDs) != 1 || cleanOut.CleanedSessionIDs[0] != "s-idle" {
		t.Fatalf("unexpected clean response: %s err=%v", string(cleanResp.Result), err)
	}
	fb.mu.Lock()
	cleanIgnoreFlag := fb.lastCleanReq.IgnoreAutoCleanFlag
	fb.mu.Unlock()
	if !cleanIgnoreFlag {
		t.Fatal("expected worktree.clean to pass ignoreAutoCleanFlag=true")
	}
	cleanEvs := collectChangedEvents(h.PublishedUIs(), mark)
	seenTargets := map[string]bool{}
	for _, ev := range cleanEvs {
		seenTargets[ev.SurfaceID] = true
	}
	if !seenTargets[SettingsSlotID] || !seenTargets["session:s-idle:worktree_chip"] {
		t.Fatalf("expected worktree.changed for settings and cleaned s-idle chip, got %+v", cleanEvs)
	}

	// 5. 宿主保存配置返回错误时绝不吞错且发出 error Toast。
	fb.mu.Lock()
	fb.saveConfigErr = pluginapi.NewError(pluginapi.CodeHandlerError, "disk full")
	fb.mu.Unlock()
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    rpcMethodSaveConfig,
		Args:      json.RawMessage(`{"keepLimit":10}`),
	})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("expected save_config error to propagate, got %v", err)
	}

	acts := h.HostActions()
	var seenSuccess, seenError bool
	for _, a := range acts {
		if a.Kind != uischema.HostActionNotify {
			continue
		}
		if a.Payload["type"] == "success" {
			seenSuccess = true
		}
		if a.Payload["type"] == "error" {
			seenError = true
		}
	}
	if !seenSuccess || !seenError {
		t.Fatalf("expected both success and error HostActionNotify toasts, got %+v", acts)
	}
}

func TestWorktreeMustFixLifecycleRunningArchivedAndStructuredMergeSyncToasts(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.statuses["s-live"] = pluginapi.WorktreeStatusResponse{
		SessionID:         "s-live",
		ProjectID:         "p-1",
		HasActiveWorktree: true,
		Branch:            "plume/live",
		Base:              "main",
		Root:              "/tmp/wt-live",
		Exists:            true,
		UnmergedCount:     1,
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithSessionID("s-live"),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "session:s-live:worktree_chip",
		SlotID:    ComposerChipSlotID,
		Kind:      pluginapi.UISlotComposerChip,
		SessionID: "s-live",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI failed: %v", err)
	}

	// 1. turn.started / turn.finished / session.archived 同步缓存态并下发带 running/archived 的 worktree.changed。
	mark := len(h.PublishedUIs())
	if err := h.EmitSessionEvent(pluginapi.SessionEventBody{Event: "turn.started", SessionID: "s-live"}); err != nil {
		t.Fatalf("EmitSessionEvent turn.started: %v", err)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionArchived,
		SessionID: "s-live",
		Payload:   json.RawMessage(`{"archived":true}`),
	}); err != nil {
		t.Fatalf("EmitHook session.archived: %v", err)
	}
	var sawRunningTrue, sawArchivedTrue bool
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !sawRunningTrue || !sawArchivedTrue {
		for _, ev := range collectChangedEvents(h.PublishedUIs(), mark) {
			var body struct {
				Running  *bool `json:"running"`
				Archived *bool `json:"archived"`
			}
			_ = json.Unmarshal(ev.Payload, &body)
			if body.Running != nil && *body.Running {
				sawRunningTrue = true
			}
			if body.Archived != nil && *body.Archived {
				sawArchivedTrue = true
			}
		}
		if sawRunningTrue && sawArchivedTrue {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("expected worktree.changed with running=true and archived=true, got %+v", collectChangedEvents(h.PublishedUIs(), mark))
		}
	}

	// 2. merge ElsewherePath 与脏树精确文件数、sync 脏树结构化 UncommittedCount 均弹出精确 warning Toast。
	fb.mergeRespFn = func(_ pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error) {
		return pluginapi.WorktreeMergeResponse{BaseBranch: "main", ElsewherePath: "/tmp/other-wt"}, nil
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-live:worktree_chip",
		Method:    rpcMethodMerge,
		Args:      mustMarshalJSON(t, pluginapi.WorktreeMergeRequest{SessionID: "s-live"}),
	}); err != nil {
		t.Fatalf("merge elsewhere rpc: %v", err)
	}
	fb.mergeRespFn = func(_ pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error) {
		return pluginapi.WorktreeMergeResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "worktree has uncommitted changes (3 uncommitted files)")
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-live:worktree_chip",
		Method:    rpcMethodMerge,
		Args:      mustMarshalJSON(t, pluginapi.WorktreeMergeRequest{SessionID: "s-live"}),
	}); err == nil {
		t.Fatal("dirty merge should propagate error")
	}
	fb.syncRespFn = func(_ pluginapi.WorktreeSyncRequest) (pluginapi.WorktreeSyncResponse, error) {
		return pluginapi.WorktreeSyncResponse{BaseBranch: "main", UncommittedCount: 4}, nil
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "session:s-live:worktree_chip",
		Method:    rpcMethodSync,
		Args:      mustMarshalJSON(t, pluginapi.WorktreeSyncRequest{SessionID: "s-live"}),
	}); err != nil {
		t.Fatalf("dirty sync rpc: %v", err)
	}

	var sawElsewhere, sawMergeDirty3, sawSyncDirty4 bool
	for _, a := range h.HostActions() {
		if a.Kind != uischema.HostActionNotify || a.Payload["type"] != "warning" {
			continue
		}
		title, _ := a.Payload["title"].(string)
		if strings.Contains(title, "/tmp/other-wt") {
			sawElsewhere = true
		}
		if strings.Contains(title, "3") {
			sawMergeDirty3 = true
		}
		if strings.Contains(title, "4") {
			sawSyncDirty4 = true
		}
	}
	if !sawElsewhere || !sawMergeDirty3 || !sawSyncDirty4 {
		t.Fatalf("expected structured warning toasts (elsewhere=%v mergeDirty3=%v syncDirty4=%v), acts=%+v",
			sawElsewhere, sawMergeDirty3, sawSyncDirty4, h.HostActions())
	}
}
