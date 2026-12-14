// actions.go 实现经 CapWorktree 调用的全部受管工作树业务动作执行器及成功/警告/错误 Toast 反馈。
package worktree

import (
	"context"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (s *worktreeService) execGetConfig(ctx context.Context, host *pluginsdk.Host) (pluginapi.WorktreeConfigResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeConfigResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	resp, err := h.Worktree().GetConfig(ctx)
	if err != nil {
		return pluginapi.WorktreeConfigResponse{}, err
	}
	s.applyConfigSnapshot(resp)
	return resp, nil
}

func (s *worktreeService) execSaveConfig(
	ctx context.Context,
	ar actionRequest,
	host *pluginsdk.Host,
) (pluginapi.WorktreeConfigResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeConfigResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))

	s.mu.Lock()
	baseCfg := s.config
	s.mu.Unlock()

	nextCfg, err := mergeConfigFromAction(baseCfg, ar, txt)
	if err != nil {
		// 保留参数校验错误并尽量推送错误提示，不让 Toast 错误覆盖根因错误。
		_ = s.notifyHost(ctx, h, "error", txt.toastConfigFailed, err.Error())
		return pluginapi.WorktreeConfigResponse{}, err
	}

	resp, err := h.Worktree().SaveConfig(ctx, pluginapi.WorktreeSaveConfigRequest{Config: nextCfg})
	if err != nil {
		// 保留宿主 SaveConfig 失败错误，不让提示通知结果掩盖原始失败。
		_ = s.notifyHost(ctx, h, "error", txt.toastConfigFailed, err.Error())
		return pluginapi.WorktreeConfigResponse{}, err
	}

	s.applyConfigSnapshot(resp)
	if err := s.publishSettings(ctx, h); err != nil {
		return pluginapi.WorktreeConfigResponse{}, err
	}
	s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{notifySettings: true})
	if err := s.notifyHost(ctx, h, "success", txt.toastConfigSaved, resp.ResolvedRootDir); err != nil {
		return pluginapi.WorktreeConfigResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execClean(
	ctx context.Context,
	ar actionRequest,
	host *pluginsdk.Host,
) (pluginapi.WorktreeCleanResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeCleanResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))

	ignoreFlag := true
	if v, ok, err := readBoolValue(ar.values, "ignoreAutoCleanFlag", "ignore_auto_clean_flag"); err != nil {
		return pluginapi.WorktreeCleanResponse{}, err
	} else if ok {
		ignoreFlag = v
	}

	resp, err := h.Worktree().Clean(ctx, pluginapi.WorktreeCleanRequest{IgnoreAutoCleanFlag: ignoreFlag})
	if err != nil {
		// 保留 Clean 根因错误，通知失败不掩盖原始错误。
		_ = s.notifyHost(ctx, h, "error", txt.toastCleanFailed, err.Error())
		return pluginapi.WorktreeCleanResponse{}, err
	}

	for _, sid := range resp.CleanedSessionIDs {
		cleanSID := strings.TrimSpace(sid)
		if cleanSID == "" {
			continue
		}
		s.mu.Lock()
		delete(s.statuses, cleanSID)
		delete(s.publishedChips, cleanSID)
		wasNote := s.deleteNoteMounted[cleanSID]
		s.mu.Unlock()
		_ = s.clearSessionChip(ctx, h, cleanSID)
		if wasNote {
			_ = s.clearSessionDeleteNote(ctx, h, cleanSID)
		}
		s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{sessionID: cleanSID})
	}

	if listResp, listErr := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: true}); listErr == nil {
		s.applyListSnapshot(listResp, false)
	}
	if err := s.publishSettings(ctx, h); err != nil {
		return pluginapi.WorktreeCleanResponse{}, err
	}
	s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{notifySettings: true})

	toastMsg := txt.toastCleanResult(len(resp.CleanedSessionIDs), resp.SkippedDirty, resp.SkippedActive)
	if err := s.notifyHost(ctx, h, "success", toastMsg, ""); err != nil {
		return pluginapi.WorktreeCleanResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execRefreshList(
	ctx context.Context,
	ar actionRequest,
	host *pluginsdk.Host,
) (pluginapi.WorktreeListResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeListResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))

	refresh := ar.actionID == actionRefreshList
	if v, ok, err := readBoolValue(ar.values, "refresh"); err != nil {
		return pluginapi.WorktreeListResponse{}, err
	} else if ok {
		refresh = v
	}

	resp, err := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: refresh})
	if err != nil {
		// 保留 List 根因错误，通知失败不掩盖原始错误。
		_ = s.notifyHost(ctx, h, "error", txt.toastRefreshFailed, err.Error())
		return pluginapi.WorktreeListResponse{}, err
	}
	s.applyListSnapshot(resp, false)
	if err := s.publishSettings(ctx, h); err != nil {
		return pluginapi.WorktreeListResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execTurnPage(ctx context.Context, delta int, host *pluginsdk.Host) (map[string]any, error) {
	s.mu.Lock()
	totalPages := 1
	if len(s.items) > 0 {
		totalPages = (len(s.items) + settingsPageSize - 1) / settingsPageSize
	}
	next := s.settingsPage + delta
	if next < 0 {
		next = 0
	}
	if next >= totalPages {
		next = totalPages - 1
	}
	s.settingsPage = next
	s.mu.Unlock()

	if err := s.publishSettings(ctx, host); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "page": next}, nil
}

func (s *worktreeService) execSetProjectPick(
	ctx context.Context,
	ar actionRequest,
	host *pluginsdk.Host,
) (pluginapi.WorktreeSetProjectPickResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeSetProjectPickResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))

	pid, _, err := readStringValue(ar.values, "projectId", "project_id")
	if err != nil {
		return pluginapi.WorktreeSetProjectPickResponse{}, err
	}
	pid = strings.TrimSpace(pid)
	if pid == "" {
		err := pluginapi.NewError(pluginapi.CodeInvalidArgument, "set_project_pick requires non-empty projectId")
		_ = s.notifyHost(ctx, h, "error", txt.toastPickFailed, err.Error())
		return pluginapi.WorktreeSetProjectPickResponse{}, err
	}

	enabled, hasEnabled, err := readBoolValue(ar.values, "enabled", "value")
	if err != nil {
		_ = s.notifyHost(ctx, h, "error", txt.toastPickFailed, err.Error())
		return pluginapi.WorktreeSetProjectPickResponse{}, err
	}
	if !hasEnabled {
		s.mu.Lock()
		enabled = !s.projectPicks[pid]
		s.mu.Unlock()
	}

	resp, err := h.Worktree().SetProjectPick(ctx, pluginapi.WorktreeSetProjectPickRequest{
		ProjectID: pid,
		Enabled:   enabled,
	})
	if err != nil {
		// 保留 SetProjectPick 根因错误，不让 Toast 错误覆盖。
		_ = s.notifyHost(ctx, h, "error", txt.toastPickFailed, err.Error())
		return pluginapi.WorktreeSetProjectPickResponse{}, err
	}

	s.mu.Lock()
	s.projectPicks[resp.ProjectID] = resp.Enabled
	s.mu.Unlock()
	s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{projectID: resp.ProjectID})

	title := txt.toastPickDisabled
	if resp.Enabled {
		title = txt.toastPickEnabled
	}
	if err := s.notifyHost(ctx, h, "success", title, ""); err != nil {
		return pluginapi.WorktreeSetProjectPickResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execStatus(
	ctx context.Context,
	ar actionRequest,
	host *pluginsdk.Host,
) (pluginapi.WorktreeStatusResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeStatusResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	sid, _, err := readStringValue(ar.values, "sessionId", "session_id")
	if err != nil {
		return pluginapi.WorktreeStatusResponse{}, err
	}
	pid, _, err := readStringValue(ar.values, "projectId", "project_id")
	if err != nil {
		return pluginapi.WorktreeStatusResponse{}, err
	}
	refresh, _, err := readBoolValue(ar.values, "refresh")
	if err != nil {
		return pluginapi.WorktreeStatusResponse{}, err
	}
	sid = strings.TrimSpace(sid)
	reqSID := strings.TrimSpace(ar.sessionID)
	if !s.isSettingsSurface(ar.slotID) && sid != "" && reqSID != "" && sid != reqSID {
		return pluginapi.WorktreeStatusResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			"sessionId mismatch between request scope and arguments",
		)
	}
	sid = firstNonEmpty(sid, reqSID)
	if sid == "" && strings.TrimSpace(pid) == "" {
		sid = s.resolveTargetSession("")
	}

	resp, err := h.Worktree().Status(ctx, pluginapi.WorktreeStatusRequest{
		SessionID: sid,
		ProjectID: strings.TrimSpace(pid),
		Refresh:   refresh,
	})
	if err != nil {
		return pluginapi.WorktreeStatusResponse{}, err
	}

	targetSID := firstNonEmpty(resp.SessionID, sid)
	if targetSID != "" {
		resp.SessionID = targetSID
		s.mu.Lock()
		s.statuses[targetSID] = resp
		noteMounted := s.deleteNoteMounted[targetSID]
		s.mu.Unlock()
		if err := s.publishSessionChipFromCache(ctx, h, targetSID); err != nil {
			return pluginapi.WorktreeStatusResponse{}, err
		}
		if noteMounted {
			_ = s.publishSessionDeleteNoteFromCache(ctx, h, targetSID)
		}
	}
	return resp, nil
}

func (s *worktreeService) execMerge(
	ctx context.Context,
	ar actionRequest,
	host *pluginsdk.Host,
) (pluginapi.WorktreeMergeResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeMergeResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))
	sid, err := s.resolveActionSession(ar)
	if err != nil {
		_ = s.notifyHost(ctx, h, "error", txt.toastMergeFailed, err.Error())
		return pluginapi.WorktreeMergeResponse{}, err
	}
	if sid == "" {
		err := pluginapi.NewError(pluginapi.CodeInvalidArgument, "merge requires non-empty sessionId")
		_ = s.notifyHost(ctx, h, "error", txt.toastMergeFailed, err.Error())
		return pluginapi.WorktreeMergeResponse{}, err
	}

	resp, err := h.Worktree().Merge(ctx, pluginapi.WorktreeMergeRequest{SessionID: sid})
	if err != nil {
		// 保留 Merge 根因错误，通知结果不覆盖原错。
		_ = s.notifyHost(ctx, h, "error", txt.toastMergeFailed, err.Error())
		return pluginapi.WorktreeMergeResponse{}, err
	}

	s.refreshAfterSessionMutation(ctx, h, sid)
	s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{notifySettings: true, sessionID: sid})

	level, msg := describeMergeToast(txt, resp)
	if err := s.notifyHost(ctx, h, level, msg, ""); err != nil {
		return pluginapi.WorktreeMergeResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execSync(
	ctx context.Context,
	ar actionRequest,
	forceAbort bool,
	host *pluginsdk.Host,
) (pluginapi.WorktreeSyncResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeSyncResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))
	sid, err := s.resolveActionSession(ar)
	if err != nil {
		_ = s.notifyHost(ctx, h, "error", txt.toastSyncFailed, err.Error())
		return pluginapi.WorktreeSyncResponse{}, err
	}
	if sid == "" {
		err := pluginapi.NewError(pluginapi.CodeInvalidArgument, "sync requires non-empty sessionId")
		_ = s.notifyHost(ctx, h, "error", txt.toastSyncFailed, err.Error())
		return pluginapi.WorktreeSyncResponse{}, err
	}

	abort := forceAbort
	if !abort {
		if v, ok, err := readBoolValue(ar.values, "abort"); err != nil {
			return pluginapi.WorktreeSyncResponse{}, err
		} else if ok {
			abort = v
		}
	}

	resp, err := h.Worktree().Sync(ctx, pluginapi.WorktreeSyncRequest{
		SessionID: sid,
		Abort:     abort,
	})
	if err != nil {
		// 保留 Sync 根因错误，通知结果不覆盖原错。
		_ = s.notifyHost(ctx, h, "error", txt.toastSyncFailed, err.Error())
		return pluginapi.WorktreeSyncResponse{}, err
	}

	s.refreshAfterSessionMutation(ctx, h, sid)
	s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{notifySettings: true, sessionID: sid})

	level, msg := describeSyncToast(txt, resp)
	if err := s.notifyHost(ctx, h, level, msg, ""); err != nil {
		return pluginapi.WorktreeSyncResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execRemove(
	ctx context.Context,
	ar actionRequest,
	forceClearErrorOnly bool,
	host *pluginsdk.Host,
) (pluginapi.WorktreeRemoveResponse, error) {
	h := s.resolveHost(host)
	if h == nil {
		return pluginapi.WorktreeRemoveResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	txt := textsForLocale(s.currentLocale(h))
	sid, err := s.resolveActionSession(ar)
	if err != nil {
		_ = s.notifyHost(ctx, h, "error", txt.toastRemoveFailed, err.Error())
		return pluginapi.WorktreeRemoveResponse{}, err
	}
	if sid == "" {
		err := pluginapi.NewError(pluginapi.CodeInvalidArgument, "remove requires non-empty sessionId")
		_ = s.notifyHost(ctx, h, "error", txt.toastRemoveFailed, err.Error())
		return pluginapi.WorktreeRemoveResponse{}, err
	}

	forceVal, _, err := readBoolValue(ar.values, "force")
	if err != nil {
		return pluginapi.WorktreeRemoveResponse{}, err
	}
	clearOnly := forceClearErrorOnly
	if !clearOnly {
		if v, ok, err := readBoolValue(ar.values, "clearErrorOnly", "clear_error_only"); err != nil {
			return pluginapi.WorktreeRemoveResponse{}, err
		} else if ok {
			clearOnly = v
		}
	}

	failTitle := txt.toastRemoveFailed
	if clearOnly {
		failTitle = txt.toastClearErrFailed
	}

	resp, err := h.Worktree().Remove(ctx, pluginapi.WorktreeRemoveRequest{
		SessionID:      sid,
		Force:          forceVal,
		ClearErrorOnly: clearOnly,
	})
	if err != nil {
		// 保留 Remove 根因错误，通知结果不覆盖原错。
		_ = s.notifyHost(ctx, h, "error", failTitle, err.Error())
		return pluginapi.WorktreeRemoveResponse{}, err
	}

	s.mu.Lock()
	delete(s.statuses, sid)
	delete(s.publishedChips, sid)
	wasNote := s.deleteNoteMounted[sid]
	s.items = removeManagedItemBySession(s.items, sid)
	s.mu.Unlock()

	_ = s.clearSessionChip(ctx, h, sid)
	if wasNote {
		_ = s.clearSessionDeleteNote(ctx, h, sid)
	}
	if listResp, listErr := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: true}); listErr == nil {
		s.applyListSnapshot(listResp, false)
	}
	_ = s.publishSettings(ctx, h)
	s.emitWorktreeChanged(ctx, h, worktreeChangedOpts{notifySettings: true, sessionID: sid})

	okTitle := txt.toastRemoveSuccess
	if clearOnly {
		okTitle = txt.toastClearErrDone
	}
	if err := s.notifyHost(ctx, h, "success", okTitle, resp.Branch); err != nil {
		return pluginapi.WorktreeRemoveResponse{}, err
	}
	return resp, nil
}

func (s *worktreeService) execOpenSettings(ctx context.Context, ar actionRequest, host *pluginsdk.Host) (map[string]any, error) {
	// 因为 HostActionOpenPanel 属于敏感导航动作（RequiresGesture()==true），
	// 所以此处严禁伪造 gestureToken，缺失真实令牌时直接返回 CodeInvalidArgument。
	token := strings.TrimSpace(ar.gestureToken)
	if token == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "open_settings requires non-empty gestureToken")
	}
	h := s.resolveHost(host)
	if h == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := h.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       SettingsSlotID,
		Payload:      map[string]any{"section": "worktree", "slotId": SettingsSlotID},
		GestureToken: token,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "target": SettingsSlotID}, nil
}

func (s *worktreeService) refreshAfterSessionMutation(ctx context.Context, h *pluginsdk.Host, sid string) {
	s.mu.Lock()
	noteMounted := s.deleteNoteMounted[sid]
	s.mu.Unlock()
	// 变更操作已成功提交，后续视图刷新失败仅降级跳过，避免将已成功的 Git 操作误报失败。
	_ = s.refreshAndPublishSession(ctx, h, sid, sessionRefreshOpts{refresh: true, publishDeleteNote: noteMounted})
	if listResp, listErr := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: true}); listErr == nil {
		s.applyListSnapshot(listResp, false)
		_ = s.publishSettings(ctx, h)
	}
}

func (s *worktreeService) resolveActionSession(ar actionRequest) (string, error) {
	explicit, _, err := readStringValue(ar.values, "sessionId", "session_id")
	if err != nil {
		return "", err
	}
	explicit = strings.TrimSpace(explicit)
	reqSID := strings.TrimSpace(ar.sessionID)
	// I24：会话级命令以 req.SessionID 绑定，二者并存时必须相等；全局设置页按选中记录的 args.sessionId 定位。
	if !s.isSettingsSurface(ar.slotID) && explicit != "" && reqSID != "" && explicit != reqSID {
		return "", pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			"sessionId mismatch between request scope and arguments",
		)
	}
	if explicit != "" {
		return explicit, nil
	}
	s.mu.Lock()
	bound := s.pageBindings[strings.TrimSpace(ar.actionID)]
	active := s.activeSessionID
	s.mu.Unlock()
	return firstNonEmpty(bound, reqSID, active), nil
}

func (s *worktreeService) isSettingsSurface(surfaceOrSlotID string) bool {
	id := strings.TrimSpace(surfaceOrSlotID)
	if id == "" {
		return false
	}
	if id == SettingsSlotID || strings.HasSuffix(id, ":"+SettingsSlotID) {
		return true
	}
	s.mu.Lock()
	ms, ok := s.mountedSurfaces[id]
	s.mu.Unlock()
	return ok && ms.kind == pluginapi.UISlotNativeSettings
}

func describeMergeToast(txt worktreeTexts, resp pluginapi.WorktreeMergeResponse) (level, title string) {
	switch {
	case len(resp.ConflictFiles) > 0:
		return "warning", txt.toastMergeConflict(resp.BaseBranch, resp.ConflictFiles)
	case resp.UncommittedCount > 0:
		return "warning", txt.toastUncommittedWarn(resp.UncommittedCount)
	case resp.AlreadyUpToDate:
		return "info", txt.toastMergeUpToDate
	default:
		return "success", txt.toastMerged(resp.Commits, resp.BaseBranch)
	}
}

func describeSyncToast(txt worktreeTexts, resp pluginapi.WorktreeSyncResponse) (level, title string) {
	switch {
	case resp.Aborted:
		return "info", txt.toastSyncAborted
	case resp.Conflicted:
		return "warning", txt.toastSyncConflict(resp.BaseBranch, resp.ConflictFiles)
	case resp.UncommittedCount > 0:
		return "warning", txt.toastUncommittedWarn(resp.UncommittedCount)
	case resp.AlreadyUpToDate:
		return "info", txt.toastSyncUpToDate
	default:
		return "success", txt.toastSynced(resp.Commits, resp.BaseBranch)
	}
}
