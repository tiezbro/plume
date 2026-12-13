// server_test.go 通过 plugintest 真双工管道验证 plume.worktree 纯契约插件的
// 假宿主基础设施、清单合法性与外部发行身份可移植性、启动挂载发布、配置保存/清理与错误透传。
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

func findNodeByID(nodes []uischema.Node, id string) (uischema.Node, bool) {
	for _, n := range nodes {
		if n.ID == id {
			return n, true
		}
		if len(n.Children) > 0 {
			if found, ok := findNodeByID(n.Children, id); ok {
				return found, true
			}
		}
	}
	return uischema.Node{}, false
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

	// 1. 启动自动发布设置页与活跃会话工作树芯片。
	_, initSettings := waitForPublishedUI(t, h, "startup native_settings", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.ID == SettingsSlotID && doc.Badge == "2"
	})
	if _, ok := findNodeByID(initSettings.Nodes, ctrlRootDir); !ok {
		t.Fatalf("settings missing %s input", ctrlRootDir)
	}
	chipPub, initChip := waitForPublishedUI(t, h, "startup active composer_chip", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-active:worktree_chip" && doc.Slot == uischema.SlotComposerChip && !doc.Disabled
	})
	if initChip.Title != "plume/feat-login" || initChip.Badge != "↑2" || chipPub.SlotID != ComposerChipSlotID {
		t.Fatalf("unexpected startup chip: pub=%+v doc=%+v", chipPub, initChip)
	}

	// 2. 通过 ActionEvent 保存配置并校验新配置与成功 Toast。
	savePayload := mustMarshalJSON(t, uischema.ActionEvent{
		DocumentID: SettingsSlotID,
		Slot:       uischema.SlotNativeSettings,
		Revision:   1,
		ActionID:   actionSaveConfig,
		Values: map[string]json.RawMessage{
			ctrlRootDir:    json.RawMessage(`"~/custom-wt"`),
			ctrlFetchFirst: json.RawMessage(`true`),
			ctrlAutoClean:  json.RawMessage(`true`),
			ctrlKeepLimit:  json.RawMessage(`"24"`),
		},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionSaveConfig,
		Payload:   savePayload,
	}); err != nil {
		t.Fatalf("save_config action failed: %v", err)
	}
	_, updatedSettings := waitForPublishedUI(t, h, "updated settings after save", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		if doc.Slot != uischema.SlotNativeSettings {
			return false
		}
		keepNode, ok := findNodeByID(doc.Nodes, ctrlKeepLimit)
		if !ok {
			return false
		}
		v, _ := keepNode.StringValue()
		return v == "24"
	})
	fetchNode, _ := findNodeByID(updatedSettings.Nodes, ctrlFetchFirst)
	if b, _ := fetchNode.BoolValue(); !b {
		t.Fatalf("expected fetch_first=true after save, got %+v", fetchNode)
	}

	// 3. 非法 keep_limit 返回 CodeInvalidArgument 并推送错误 Toast。
	badKeepPayload := mustMarshalJSON(t, uischema.ActionEvent{
		DocumentID: SettingsSlotID,
		Slot:       uischema.SlotNativeSettings,
		Revision:   2,
		ActionID:   actionSaveConfig,
		Values: map[string]json.RawMessage{
			ctrlKeepLimit: json.RawMessage(`"not-a-num"`),
		},
	})
	err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionSaveConfig,
		Payload:   badKeepPayload,
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument for invalid keep_limit, got %v", err)
	}

	// 4. 立即清理闲置目录：清理 s-idle、刷新设置页计数为 1 并推送成功 Toast。
	cleanPayload := mustMarshalJSON(t, uischema.ActionEvent{
		DocumentID: SettingsSlotID,
		Slot:       uischema.SlotNativeSettings,
		Revision:   2,
		ActionID:   actionCleanNow,
		Values:     map[string]json.RawMessage{},
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionCleanNow,
		Payload:   cleanPayload,
	}); err != nil {
		t.Fatalf("clean_now failed: %v", err)
	}
	fb.mu.Lock()
	cleanIgnoreFlag := fb.lastCleanReq.IgnoreAutoCleanFlag
	fb.mu.Unlock()
	if !cleanIgnoreFlag {
		t.Fatal("expected clean_now to pass ignoreAutoCleanFlag=true")
	}
	waitForPublishedUI(t, h, "settings refreshed after clean", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.Badge == "1"
	})
	waitForPublishedUI(t, h, "cleaned session chip disabled", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return pub.SurfaceID == "session:s-idle:worktree_chip" && doc.Disabled && len(doc.Nodes) == 0
	})

	// 5. 宿主保存配置返回错误时绝不吞错且发出 error Toast。
	fb.mu.Lock()
	fb.saveConfigErr = pluginapi.NewError(pluginapi.CodeHandlerError, "disk full")
	fb.mu.Unlock()
	err = h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionSaveConfig,
		Payload:   savePayload,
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
