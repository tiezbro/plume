// delivery_undo.go 编排交付卡与审核面板的单文件/整轮原子撤销、运行态校验与已开审核面板同步刷新。
package turnhost

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	chatfilelink "plume/internal/app/chat/filelink"
	deskwin "plume/internal/app/desktop/windows"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
)

// SyncDeliveryReviewSummary 将异步水合或撤销刷新后的交付摘要同步回审核面板，并通知面板域重绘。
func SyncDeliveryReviewSummary(
	a *state.App,
	previewHost *panelpreview.Host,
	sessionID, turnKey string,
	sum filechanges.Summary,
	undoing bool,
) {
	panelpreview.SyncDeliveryReviewSummary(previewHost, sessionID, turnKey, sum, undoing)
	if a != nil {
		a.Signals.Notify(kit.DomainPanel)
	}
}

// RequestDeliveryUndo 打开交付卡单文件或整轮撤销的二次确认弹窗。
func RequestDeliveryUndo(a *state.App, sessionID, cwd, turnKey, singlePath string, changeIDs []string) {
	if a == nil || len(changeIDs) == 0 {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	title := locales.DeliveryUndoAllTitle()
	detail := locales.DeliveryUndoAllDetail()
	if singlePath != "" {
		title = locales.DeliveryUndoFileTitle(filepath.Base(singlePath))
		detail = locales.DeliveryUndoFileDetail(singlePath)
	}
	a.AgentRuntime.Workflow.UndoConfirm = &statewf.DeliveryUndoConfirm{
		SessionID: sessionID,
		WindowID:  a.ResolveConfirmWindowID(sessionID),
		CWD:       cwd,
		TurnKey:   turnKey,
		Title:     title,
		Detail:    detail,
		ChangeIDs: append([]string(nil), changeIDs...),
		Single:    singlePath,
	}
	notifyDomains(a, kit.DomainOverlays)
}

// ExecuteDeliveryUndo 执行交付卡或审核面板确认后的单文件/整轮原子撤销，并联动审核面板锁定与结果刷新。
func ExecuteDeliveryUndo(a *state.App, h *Host) {
	req := a.AgentRuntime.Workflow.UndoConfirm
	if req == nil {
		return
	}
	a.AgentRuntime.Workflow.UndoConfirm = nil
	notifyDomains(a, kit.DomainOverlays)
	mgr := a.AgentRuntime.Workflow.FileChanges
	if mgr == nil || len(req.ChangeIDs) == 0 {
		return
	}
	if view := a.Views[req.SessionID]; view != nil && (view.Cancel != nil || view.Truncating || view.Compacting) {
		a.PushToast(ui.Toast{Title: locales.FileUndoFailedToast(filechanges.ErrUndoRunning.Error()), Type: "error"})
		return
	}
	if hasActiveBackgroundWorkForUndo(a, req.SessionID, req.CWD) {
		a.PushToast(ui.Toast{Title: locales.FileUndoFailedToast(filechanges.ErrUndoRunning.Error()), Type: "error"})
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	entry := a.AgentRuntime.Workflow.Delivery.Entry(req.TurnKey)
	if entry.Undoing {
		return
	}
	entry.Undoing = true
	if h != nil && h.SetDeliveryReviewUndoing != nil {
		h.SetDeliveryReviewUndoing(req.SessionID, req.TurnKey, true)
	}
	notifyDomains(a, kit.DomainChat, kit.DomainPanel)
	runningCWDs := RunningCWDs(a, req.SessionID)
	rt := a.RT
	sid := req.SessionID
	cwd := req.CWD
	turnKey := req.TurnKey
	ids := append([]string(nil), req.ChangeIDs...)
	run := func(async bool) {
		restored, err := mgr.UndoFiles(sid, cwd, ids, runningCWDs)
		apply := func() {
			entry.Undoing = false
			if h != nil && h.SetDeliveryReviewUndoing != nil {
				h.SetDeliveryReviewUndoing(sid, turnKey, false)
			}
			a.AgentRuntime.Workflow.Delivery.Bump()
			notifyDomains(a, kit.DomainChat, kit.DomainPanel)
			if err != nil {
				a.PushToast(ui.Toast{Title: locales.FileUndoFailedToast(err.Error()), Type: "error"})
				return
			}
			if h != nil && h.OnWorkspaceMutated != nil {
				h.OnWorkspaceMutated(cwd, restored...)
			}
			refreshOpenReviewPanelsAsync(a, h, mgr, sid, cwd, turnKey, entry, ids)
			refreshAfterDiskChange(a, h, cwd)
			a.PushToast(ui.Toast{Title: locales.FileUndoSuccessToast(len(restored)), Type: "success"})
			notifyPopoutWindowsForHost(a, h)
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}

func notifyPopoutWindowsForHost(a *state.App, h *Host) {
	if h != nil && h.NotifyPopoutWindows != nil {
		h.NotifyPopoutWindows()
		return
	}
	deskwin.NotifyPopoutWindows(a)
}

func refreshOpenReviewPanelsAsync(
	a *state.App,
	h *Host,
	mgr *filechanges.Manager,
	sid, cwd, turnKey string,
	entry *statewf.DeliveryEntry,
	fallbackIDs []string,
) {
	if a == nil || mgr == nil || h == nil || h.SyncDeliveryReviewSummary == nil {
		return
	}
	var allIDs []string
	var origWarns []string
	var origUnrecorded bool
	if entry != nil && len(entry.Summary.Files) > 0 {
		for _, f := range entry.Summary.Files {
			allIDs = append(allIDs, f.ChangeIDs...)
		}
		origWarns = append([]string(nil), entry.Summary.Warnings...)
		origUnrecorded = entry.Summary.Unrecorded
	}
	inputs := a.CaptureRestoredReviewInputs(sid, cwd, turnKey)
	if len(allIDs) == 0 {
		allIDs = append([]string(nil), fallbackIDs...)
	}
	refs := []*llm.FileChangeRef{{IDs: allIDs}}
	collect := func() filechanges.Summary {
		var next filechanges.Summary
		if len(allIDs) > 0 {
			next = mgr.CollectTurnSummary(sid, cwd, refs)
		}
		if len(next.Files) == 0 {
			next = state.BuildRestoredReviewSummary(inputs)
		}
		if len(next.Warnings) == 0 && len(origWarns) > 0 {
			next.Warnings = origWarns
		}
		if !next.Unrecorded && origUnrecorded {
			next.Unrecorded = true
		}
		return next
	}
	if !a.RT.HasDispatch() {
		h.SyncDeliveryReviewSummary(sid, turnKey, collect(), false)
		notifyDomains(a, kit.DomainPanel)
		return
	}
	update := a.RT.Dispatch
	doneTurn := a.RT.TrackTurn()
	go func() {
		defer doneTurn()
		nextSum := collect()
		update(func() {
			h.SyncDeliveryReviewSummary(sid, turnKey, nextSum, false)
			notifyDomains(a, kit.DomainPanel)
			notifyPopoutWindowsForHost(a, h)
		})
	}()
}

func refreshAfterDiskChange(a *state.App, h *Host, cwd string) {
	RefreshWorkspaceAfterDiskChange(a, h, cwd, "")
}

// RefreshWorkspaceAfterDiskChange 在工具写文件或撤销回滚后按目标工作区精准刷新文件缓存、Git 状态与匹配面板，
// 防止后台会话修改项目 B 触发激活会话项目 A 的缓存清空与面板震荡。
func RefreshWorkspaceAfterDiskChange(a *state.App, h *Host, scopeCWD, touchedPath string) {
	if a == nil {
		return
	}
	host := h.orEmpty()
	cleanScope := canonicalWorkspaceDir(scopeCWD)
	absTouched := resolveTouchedAbsPath(cleanScope, touchedPath)

	if activeWorkspaceMatchesDiskChange(a, cleanScope, absTouched) {
		chatfilelink.InvalidateFileExistCache(a, host.FileLink)
	} else {
		invalidateExternalAndIndexForCWD(a, cleanScope, absTouched)
	}

	curCWD := canonicalWorkspaceDir(a.CurrentSessionCWD())
	gitPath := canonicalWorkspaceDir(a.Workspace.GitStatusPath)
	if a.RT.HasDispatch() && cleanScope != "" && (dirsOverlap(cleanScope, curCWD) || dirsOverlap(cleanScope, gitPath)) {
		sidebarproj.RefreshGitStatusFor(a, scopeCWD, true)
	}

	if (cleanScope == "" || activePanelWorkspaceMatches(a, cleanScope)) && host.SyncOpenPanelsWorkspace != nil {
		host.SyncOpenPanelsWorkspace(true)
	}
	if cleanScope != "" && host.SyncPopoutPanelsForCWD != nil {
		host.SyncPopoutPanelsForCWD(cleanScope)
	}
}

func activeWorkspaceMatchesDiskChange(a *state.App, cleanScope, absTouched string) bool {
	if cleanScope == "" {
		return true
	}
	curCWD := canonicalWorkspaceDir(a.CurrentSessionCWD())
	existCWD := canonicalWorkspaceDir(a.Composer.FileExistCWD)
	if dirsOverlap(cleanScope, curCWD) || dirsOverlap(cleanScope, existCWD) {
		return true
	}
	if absTouched != "" && (dirsOverlap(absTouched, curCWD) || dirsOverlap(absTouched, existCWD)) {
		return true
	}
	if proj := a.CurrentProject(); proj != nil {
		for _, extra := range proj.ExtraFolders() {
			cleanExtra := canonicalWorkspaceDir(extra)
			if dirsOverlap(cleanScope, cleanExtra) || (absTouched != "" && dirsOverlap(absTouched, cleanExtra)) {
				return true
			}
		}
	}
	return false
}

func activePanelWorkspaceMatches(a *state.App, cleanScope string) bool {
	if cleanScope == "" {
		return true
	}
	if dirsOverlap(cleanScope, canonicalWorkspaceDir(a.CurrentSessionCWD())) {
		return true
	}
	if proj := a.CurrentProject(); proj != nil {
		for _, extra := range proj.ExtraFolders() {
			if dirsOverlap(cleanScope, canonicalWorkspaceDir(extra)) {
				return true
			}
		}
	}
	return false
}

func invalidateExternalAndIndexForCWD(a *state.App, cleanScope, absTouched string) {
	if a.Composer.ExtFileExistCache != nil {
		if absTouched != "" {
			delete(a.Composer.ExtFileExistCache, absTouched)
		}
		if cleanScope != "" {
			for p := range a.Composer.ExtFileExistCache {
				if dirsOverlap(cleanScope, canonicalWorkspaceDir(p)) {
					delete(a.Composer.ExtFileExistCache, p)
				}
			}
		}
	}
	if cleanScope == "" {
		return
	}
	idx := &chatfilelink.MarkdownWorkspaceIndexes
	idx.Mu.Lock()
	for root, entry := range idx.Roots {
		if entry != nil && dirsOverlap(cleanScope, canonicalWorkspaceDir(root)) {
			entry.At = time.Time{}
			if entry.Indexing {
				entry.Dirty = true
			}
		}
	}
	idx.Mu.Unlock()
}

func resolveTouchedAbsPath(cleanScope, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	p := raw
	if !filepath.IsAbs(p) {
		if cleanScope == "" {
			return ""
		}
		p = filepath.Join(cleanScope, filepath.FromSlash(p))
	}
	return canonicalWorkspaceDir(p)
}

func canonicalWorkspaceDir(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	clean := filepath.Clean(raw)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

func dirsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return pathWithinDir(a, b) || pathWithinDir(b, a)
}

func pathWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "" || rel == "." {
		return err == nil && rel == "."
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// persistSessionChatWorkspaceOnTouch 在工具首次向散聊临时工作区落盘后异步校验非空并按条件持久化 session.CWD，
// 让用户在回合进行中即可直接预览刚生成的文件并打开文件树；读盘、写库或写队列失败时绝不发布虚假 CWD。
func persistSessionChatWorkspaceOnTouch(a *state.App, sessionID, scopeCWD string) {
	if a == nil || sessionID == "" || scopeCWD == "" || !a.IsChatWorkspacePath(scopeCWD) {
		return
	}
	s, ok := a.FindSession(sessionID)
	if !ok || s.ProjectID != "" || s.CWD != "" || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	rt := a.RT
	store := rt.Data.Store
	dbWriter := rt.Data.DBWriter
	hasDispatch := rt.HasDispatch()
	sid := sessionID
	cwd := scopeCWD
	reportErr := func(op string, err error) {
		log.Printf("plume: %s for %q: %v", op, sid, err)
		if !hasDispatch {
			return
		}
		rt.Dispatch(func() {
			if _, exists := a.FindSession(sid); exists {
				a.PushToast(ui.Toast{Title: locales.AppHistoryUpdateFailedToast(err.Error()), Type: "error"})
			}
		})
	}
	persist := func() {
		_, persisted, err := store.SetChatWorkspaceIfEmpty(context.Background(), sid, cwd)
		if err != nil {
			reportErr("persist chat workspace failed", err)
			return
		}
		if !persisted || !hasDispatch {
			return
		}
		rt.Dispatch(func() {
			if sessionops.ApplyPersistedChatWorkspace(a, sid, cwd) {
				notifyDomains(a, kit.DomainSidebar, kit.DomainPanel)
			}
		})
	}
	rt.Spawn(func() {
		entries, err := os.ReadDir(cwd)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				reportErr("inspect chat workspace failed", err)
			}
			return
		}
		if len(entries) == 0 {
			return
		}
		if dbWriter != nil {
			if !dbWriter.Submit(persist) {
				reportErr("persist chat workspace rejected by db writer", context.Canceled)
			}
			return
		}
		persist()
	})
}
