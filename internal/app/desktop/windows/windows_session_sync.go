// windows_session_sync.go 管理独立会话窗草稿双向同步、Toast 迁回、关闭清理与可见性判定。
package windows

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
)

// sessionWindowsMap 集中封装 SessionWindows 字段读写入口。
func sessionWindowsMap(a *state.App) *map[string]*state.SessionPopoutWindow {
	if a == nil {
		return nil
	}
	return &a.SessionWindows
}

// extraSessionVisibilityCheckSlot 集中封装 ExtraSessionVisible 宿主回调读写入口。
func extraSessionVisibilityCheckSlot(a *state.App) *func(sessionID string) bool {
	if a == nil {
		return nil
	}
	return &a.Host.ExtraSessionVisible
}

func (a *view) sessionWindows() map[string]*state.SessionPopoutWindow {
	if a == nil || !a.ready || a.sessionWindowsRef == nil {
		return nil
	}
	if m := a.sessionWindowsRef(); m != nil {
		return *m
	}
	return nil
}

func (a *view) ensureSessionWindows() map[string]*state.SessionPopoutWindow {
	if a == nil || !a.ready || a.sessionWindowsRef == nil {
		return nil
	}
	m := a.sessionWindowsRef()
	if m == nil {
		return nil
	}
	if *m == nil {
		*m = map[string]*state.SessionPopoutWindow{}
	}
	return *m
}

func (a *view) extraVisibilityCheck() func(sessionID string) bool {
	if a == nil || !a.ready || a.extraVisibilitySlot == nil {
		return nil
	}
	if slot := a.extraVisibilitySlot(); slot != nil {
		return *slot
	}
	return nil
}

func (a *view) drainPopoutToasts(ownerKey any, pending *[]ui.Toast) {
	a.drainPopoutToastsFn(ownerKey, pending)
}

func (a *view) syncSessionWindowDraftByID(sessionID string) {
	sessWins := a.sessionWindows()
	if sessionID == "" || sessWins == nil {
		return
	}
	if sw := sessWins[sessionID]; sw != nil {
		sw.InputDirty = true
		a.syncSessionWindowDraft(sw)
	}
}

func (a *view) syncSessionWindowDraft(sw *state.SessionPopoutWindow) {
	a.syncSessionWindowDraftWithMedia(sw, false)
}

func (a *view) mainDraftWithText(main *state.ChatPane, sessionID, text string) state.SessionDraft {
	if main != nil {
		composer := main.EnsureComposer()
		return state.SessionDraft{Text: text, Attachments: composer.Attachments, Quotes: composer.Quotes}
	}
	draft := a.savedSessionDraft(sessionID)
	draft.Text = text
	return draft
}

func (a *view) syncSessionWindowDraftWithMedia(sw *state.SessionPopoutWindow, syncEmptyMedia bool) {
	if sw == nil || sw.Closing || sw.SessionID == "" {
		return
	}
	sw.InputDirty = false
	main := a.mainDraftPane(sw.SessionID)
	source := sw.EnsurePane().EnsureComposer()
	draft := state.SessionDraft{Text: source.Input, Attachments: source.Attachments, Quotes: source.Quotes}
	mediaEdited := len(source.AttachmentChips.Detached) > 0 || len(source.QuoteChips.Detached) > 0
	if !syncEmptyMedia && !mediaEdited && len(source.Attachments) == 0 && len(source.Quotes) == 0 {
		draft = a.mainDraftWithText(main, sw.SessionID, source.Input)
	}
	a.saveSessionDraft(sw.SessionID, draft)
	if main != nil && draft.SyncToPane(main) {
		a.signals.Notify(kit.DomainComposer)
		if dispatch := a.rt.DispatchFn(); dispatch != nil {
			dispatch(func() {})
		}
	}
}

// pushDraftToSessionWindow 将主窗口对当前会话草稿的编辑或清空实时同步到打开中的独立会话窗。
func (a *view) pushDraftToSessionWindow(sessionID, text string) {
	sw := a.sessionWindows()[sessionID]
	if sessionID == "" || sw == nil || sw.Closing {
		return
	}
	sw.SyncDraft(a.mainDraftWithText(a.mainDraftPane(sessionID), sessionID, text))
}

func (a *view) cleanupSessionWindowOverlays(sw *state.SessionPopoutWindow) {
	if sw == nil {
		return
	}
	sw.Viewport.SelQuote.Dismiss()
	// 优先直接操作本窗口持有的 sw.Scope，避免旧窗延迟清理时按固定 sessionID 反查误伤重开的新窗作用域。
	swScope := sw.Scope
	if swScope == nil && a.sessionWindows()[sw.SessionID] == sw {
		swScope = a.windowByID(state.SessionWindowID(sw.SessionID))
	}
	if swScope != nil {
		swScope.CloseTransientPopovers()
		swScope.CloseImageLightbox()
		if rm := a.agentRuntime.Workflow.RevertModal; rm != nil && swScope.OwnsSharedConfirm(rm.WindowID) {
			a.agentRuntime.Workflow.RevertModal = nil
		}
		if uc := a.agentRuntime.Workflow.UndoConfirm; uc != nil && swScope.OwnsSharedConfirm(uc.WindowID) {
			a.agentRuntime.Workflow.UndoConfirm = nil
		}
		if rn := a.sessionList.Rename; rn != nil && swScope.OwnsSharedConfirm(rn.WindowID) {
			a.sessionList.Rename = nil
		}
		if dl := a.sessionList.ConfirmDelete; dl != nil && swScope.OwnsSharedConfirm(dl.WindowID) {
			a.sessionList.ConfirmDelete = nil
		}
		swScope.Confirms = state.ConfirmDialogsUIState{}
		swScope.FileCandidates = nil
		swScope.SyncConfirmDialogSignals()
	}
	a.signals.Notify(kit.DomainOverlays)
}

func panelPopoutPaneID(pw *PanelPopoutWindow) string {
	if pw == nil {
		return ""
	}
	return pw.windowID()
}

func (a *view) cleanupPanelWindowOverlays(pw *PanelPopoutWindow) {
	if pw == nil {
		return
	}
	pwScope := a.windowByID(pw.windowID())
	if pwScope == nil {
		pwScope = pw.Scope
	}
	if pwScope != nil {
		pwScope.CloseImageLightbox()
		pwScope.CloseTransientPopovers()
	}
}

func (a *view) closeSessionWindow(sessionID string) {
	sessWins := a.sessionWindows()
	sw := sessWins[sessionID]
	if sw == nil || sw.Closing {
		return
	}
	if sw.InputDirty {
		a.syncSessionWindowDraft(sw)
	}
	sw.Closing = true
	a.drainPopoutToasts(sw, &sw.PendingToasts)
	a.cleanupSessionWindowOverlays(sw)
	a.setPopoutWindowFocused(sw, false)
	delete(sessWins, sessionID)
	a.disposeWindowIf(state.SessionWindowID(sessionID), sw.Scope)
	if sw.Win != nil {
		sw.Win.Close()
	}
}

func (a *view) sendToSession(sessionID, text string) {
	if sessionID == "" {
		return
	}
	view := a.viewByID(sessionID)
	if view == nil || view.Disposed {
		return
	}
	a.host.SendMessageToViewWithDelivery(view, false, text, nil, nil, commands.DeliveryDefault, false)
}

func (a *view) pushSessionWindowToast(sw *state.SessionPopoutWindow, t ui.Toast) {
	a.enqueueSessionWindowToast(sw, t)
}

func (a *view) clearSessionWindowInput(sw *state.SessionPopoutWindow, setText func(string)) {
	if sw == nil {
		return
	}
	cp := sw.EnsurePane()
	draft := cp.EnsureComposer()
	draft.Attachments = nil
	draft.AttachmentChips.Reset()
	draft.Quotes = nil
	draft.QuoteChips.Reset()
	draft.QuotePreviewID = ""
	draft.Ac.Open = false
	draft.Ac.Items = nil
	draft.Ac.SlashWasActive = false
	draft.InputHistoryCursor = -1
	draft.InputHistoryBackup = ""
	draft.PendingDraft = ""
	draft.PendingDraftFromMain = false
	draft.PendingDraftFromPopout = false
	if setText != nil {
		draft.PendingDraftSet = false
		setText("")
	} else {
		draft.PendingDraftSet = true
	}
	draft.Input = ""
	sw.InputDirty = true
	// 因为独立窗清空输入（尤其 setText==nil 写入 PendingDraftSet=true）在主窗未打开同会话时不会由跨窗同步发出信号，
	// 所以须在 Batch 内合并通知 DomainComposer/DomainOverlays，确保编辑器当场消费清空指令而不残留冲掉后续新输入。
	a.signals.Batch(func() {
		a.syncSessionWindowDraftWithMedia(sw, true)
		a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
	})
}

// --- 会话可见性与侧栏高亮 ---

// SetExtraSessionVisibilityCheck 为指定应用实例注册附加会话可见性判定钩子（如双会话分屏插件），传入 nil 解除注册。
func SetExtraSessionVisibilityCheck(a *state.App, check func(sessionID string) bool) {
	if slot := extraSessionVisibilityCheckSlot(a); slot != nil {
		*slot = check
	}
}

// IsSessionVisibleWith 判断会话是否在主窗当前会话、独立会话窗、已注册双屏检查钩子或给定附加可见集合中可见。
func IsSessionVisibleWith(a *state.App, sessionID string, extraVisible ...string) bool {
	return newView(a, nil).isSessionVisibleWith(sessionID, extraVisible...)
}

// IsSessionHighlightedInSidebarWith 判断会话在侧栏是否应高亮展示（支持双屏检查钩子与附加可见集合）。
func IsSessionHighlightedInSidebarWith(a *state.App, sessionID string, extraVisible ...string) bool {
	return newView(a, nil).isSessionVisibleWith(sessionID, extraVisible...)
}

func (a *view) isSessionVisible(sessionID string) bool {
	return a.isSessionVisibleWith(sessionID)
}

func (a *view) isSessionVisibleWith(sessionID string, extraVisible ...string) bool {
	if a == nil || !a.ready || sessionID == "" {
		return false
	}
	if a.currentID() == sessionID {
		return true
	}
	if sessWins := a.sessionWindows(); sessWins != nil && sessWins[sessionID] != nil {
		return true
	}
	for _, id := range extraVisible {
		if id == sessionID {
			return true
		}
	}
	if check := a.extraVisibilityCheck(); check != nil && check(sessionID) {
		return true
	}
	return false
}

func (a *view) isSessionHighlightedInSidebar(sessionID string) bool {
	return a.isSessionVisible(sessionID)
}

func (a *view) onSessionArchivedOrDeleted(sessionID string, deleted bool, wasArchived bool) {
	if a == nil || !a.ready || sessionID == "" {
		return
	}
	if sw := a.sessionWindows()[sessionID]; sw != nil && (deleted || !wasArchived) {
		if deleted {
			// 删除不保留未发送草稿，关闭及 OnClosed 回调都必须放弃副窗尚未提交的输入。
			sw.InputDirty = false
		}
		a.closeSessionWindow(sessionID)
	}
	if deleted {
		// 先拍快照再关闭，避免 closePanelWindow 原地删除 h.panelWindows 元素导致跳过相邻窗口。
		var owned []*PanelPopoutWindow
		for _, pw := range a.host.panelWindows {
			if pw != nil && pw.TabRef.Owner.SessionID == sessionID {
				owned = append(owned, pw)
			}
		}
		disposeViaCloseTab := a.host.DeleteSessionPanels == nil
		for _, pw := range owned {
			a.closePanelWindow(pw, disposeViaCloseTab)
		}
		if a.host.DeleteSessionPanels != nil {
			a.host.DeleteSessionPanels(sessionID)
		}
	}
}
