// split_stage.go 维护主舞台内建双会话分屏控制器的状态访问、窗格同步、草稿保护与会话生命周期联动（主线程独占零锁）。
package state

import (
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
)

// SplitDraftSnapshot 记录单/双屏形态切换前的可见窗格与对应会话绑定，供切换后按目标窗格精准迁回草稿。
type SplitDraftSnapshot struct {
	WasSplit        bool
	PrevPrimaryID   string
	PrevSecondaryID string
}

// EnsureSplitStage 惰性初始化并返回挂在状态内核上的主舞台双会话分屏控制器。
func (a *App) EnsureSplitStage() *pane.SplitController {
	if a == nil {
		return nil
	}
	if a.SplitStage == nil {
		share := a.ChatSplit.Share
		if share <= 0 {
			share = pane.SplitDefaultShare
		}
		a.SplitStage = pane.NewSplitController(share)
	}
	if a.ChatSplit.Share <= 0 {
		a.ChatSplit.Share = a.SplitStage.Share()
	}
	return a.SplitStage
}

// IsSplitViewEnabled 报告用户当前是否在常规设置中启用了内建双会话分屏能力。
func (a *App) IsSplitViewEnabled() bool {
	return a != nil && a.Prefs.IsSplitViewEnabled()
}

// IsSplitStageActive 报告主舞台双会话分屏当前是否处于激活接管态（含窄屏临时退化保活期）。
func (a *App) IsSplitStageActive() bool {
	return a != nil && a.Prefs.IsSplitViewEnabled() && a.SplitStage != nil && a.SplitStage.Active()
}

// IsSplitVisibleNow 报告双会话分屏在最近已知窗口与舞台尺寸下是否实际并排渲染双屏。
func (a *App) IsSplitVisibleNow() bool {
	if !a.IsSplitStageActive() {
		return false
	}
	winW := a.MainWindow().LastWinW
	if winW <= 0 {
		winW = pane.SplitCompactMaxWidth
	}
	stageW := a.ChatSplit.LastStageW
	if stageW <= 0 {
		stageW = pane.MinSplitStageWidth
	}
	return a.SplitStage.ComputeLayout(a.CurrentID, winW, stageW).SplitRendered
}

// IsSplitStageRendered 报告在给定窗口与舞台宽度下当前帧是否实际并排渲染双屏（未因窄窗退化）。
func (a *App) IsSplitStageRendered(winW, stageW float32) bool {
	if !a.IsSplitStageActive() {
		return false
	}
	if winW <= 0 {
		winW = stageW
	}
	return a.SplitStage.ComputeLayout(a.CurrentID, winW, stageW).SplitRendered
}

// ActiveStageSessionID 返回双会话分屏激活时主舞台当前聚焦的会话 ID；未处于分屏接管态时返回空串。
func (a *App) ActiveStageSessionID() string {
	if !a.IsSplitStageActive() {
		return ""
	}
	return a.CurrentID
}

// VisibleStageSessionIDs 返回双会话分屏激活时屏上实际可见的非空会话 ID（窄屏退化单屏时仅返回焦点会话；未激活返回 nil）。
func (a *App) VisibleStageSessionIDs() []string {
	if !a.IsSplitStageActive() {
		return nil
	}
	if !a.IsSplitVisibleNow() {
		if a.CurrentID == "" {
			return nil
		}
		return []string{a.CurrentID}
	}
	return a.SplitStage.VisibleSessionIDs(a.CurrentID)
}

// SetSplitShare 更新主舞台分屏内存比例并同步回 ChatSplit.Share，返回归一化后的实际比例。
func (a *App) SetSplitShare(share float32) float32 {
	if a == nil {
		return pane.SplitDefaultShare
	}
	norm := a.EnsureSplitStage().SetShare(share)
	a.ChatSplit.Share = norm
	return norm
}

// SyncSplitPanesFromController 将 SplitStage 当前左右会话绑定同步回 Composer.Panes，保持主副窗格槽位与焦点一致。
func (a *App) SyncSplitPanesFromController(focusedID string) {
	if a == nil {
		return
	}
	mgr := a.EnsurePanes()
	if mgr == nil {
		return
	}
	st := a.EnsureSplitStage().State()
	if !st.Active {
		if mgr.IsSplit() {
			if mgr.ActiveID == pane.SecondaryID {
				mgr.ClosePane(pane.PrimaryID)
			} else {
				mgr.ClosePane(pane.SecondaryID)
			}
			a.MainWindow().DisposePane(pane.SecondaryID)
		}
		if mgr.Primary != nil {
			mgr.Primary.SessionID = focusedID
			mgr.ActiveID = mgr.Primary.ID
		}
		return
	}

	if mgr.Secondary == nil {
		mgr.Secondary = pane.NewChatPaneWithComposer(pane.SecondaryID, pane.ModeFull, pane.PaneSplit, pane.NewComposerUIState())
	} else {
		mgr.Secondary.Kind = pane.PaneSplit
		mgr.Secondary.EnsureComposer()
	}
	if st.OtherSide == pane.SplitSideLeft {
		mgr.Primary.SessionID = st.OtherSessionID
		mgr.Secondary.SessionID = focusedID
		mgr.SetActive(pane.SecondaryID)
	} else {
		mgr.Primary.SessionID = focusedID
		mgr.Secondary.SessionID = st.OtherSessionID
		mgr.SetActive(pane.PrimaryID)
	}
}

// CaptureSplitDraftSnapshot 在单/双屏形态切换前保存可见窗格草稿；discardSessionID 非空时放弃该已删会话的草稿。
func (a *App) CaptureSplitDraftSnapshot(discardSessionID string) SplitDraftSnapshot {
	if a == nil {
		return SplitDraftSnapshot{}
	}
	mgr := a.EnsurePanes()
	snap := SplitDraftSnapshot{
		WasSplit: mgr.IsSplit(),
	}
	if mgr.Primary != nil {
		snap.PrevPrimaryID = mgr.Primary.SessionID
	}
	if mgr.Secondary != nil {
		snap.PrevSecondaryID = mgr.Secondary.SessionID
	}
	for _, cp := range []*ChatPane{mgr.Primary, mgr.Secondary} {
		if cp == nil || (discardSessionID != "" && cp.SessionID == discardSessionID) {
			continue
		}
		a.SavePaneDraft(cp)
	}
	return snap
}

// RestoreSplitDraftsAfterTransition 按形态切换结果将草稿迁入目标窗格，同会话原地切焦不覆盖活输入框状态。
func (a *App) RestoreSplitDraftsAfterTransition(snap SplitDraftSnapshot) {
	if a == nil {
		return
	}
	mgr := a.EnsurePanes()
	if !mgr.IsSplit() {
		if a.CurrentID != snap.PrevPrimaryID {
			a.RestorePaneDraft(mgr.Primary)
		}
		return
	}
	if mgr.Primary.SessionID != snap.PrevPrimaryID {
		a.RestorePaneDraft(mgr.Primary)
	}
	if !snap.WasSplit || mgr.Secondary.SessionID != snap.PrevSecondaryID {
		a.RestorePaneDraft(mgr.Secondary)
	}
}

// CollapseSplitToActiveSinglePane 保留当前激活会话与双屏草稿并安全收拢回单屏，重置分屏控制器与内存比例。
func (a *App) CollapseSplitToActiveSinglePane() {
	if a == nil {
		return
	}
	mgr := a.EnsurePanes()
	if mgr != nil {
		snap := a.CaptureSplitDraftSnapshot("")
		if mgr.IsSplit() {
			if mgr.ActiveID == pane.SecondaryID {
				mgr.ClosePane(pane.PrimaryID)
			} else {
				mgr.ClosePane(pane.SecondaryID)
			}
			a.MainWindow().DisposePane(pane.SecondaryID)
		}
		if mgr.Primary != nil {
			mgr.Primary.SessionID = a.CurrentID
			mgr.ActiveID = mgr.Primary.ID
		}
		a.RestoreSplitDraftsAfterTransition(snap)
	}
	if a.SplitStage != nil {
		a.SplitStage.Reset()
	}
	a.ChatSplit.Share = pane.SplitDefaultShare
	a.ChatSplit.LastStageW = 0
}

// HandleSplitSessionRemoval 在会话被删除或归档时同步双会话分屏状态并保护剩余会话草稿，返回是否发生变化与是否收起分屏。
func (a *App) HandleSplitSessionRemoval(removedID string, archived bool) (changed bool, collapsed bool) {
	if a == nil || !a.IsSplitStageActive() || removedID == "" {
		return false, false
	}
	curID := a.CurrentID
	if curID != removedID {
		if active := a.Composer.Panes.Active(); active != nil && active.SessionID == removedID {
			curID = removedID
		}
	}
	res := a.SplitStage.OnSessionRemoved(curID, removedID, archived, false)
	switch res.Action {
	case pane.SplitActionCollapse:
		discardSessionID := removedID
		if archived {
			discardSessionID = ""
		}
		snap := a.CaptureSplitDraftSnapshot(discardSessionID)
		a.ChatSplit.Share = a.SplitStage.Share()
		a.ChatSplit.LastStageW = 0
		a.SyncSplitPanesFromController(a.CurrentID)
		a.RestoreSplitDraftsAfterTransition(snap)
		a.Signals.Notify(kit.DomainLayout, kit.DomainChat)
		return true, true
	case pane.SplitActionClearFocused:
		if mgr := a.EnsurePanes(); mgr != nil {
			if active := mgr.Active(); active != nil {
				active.SessionID = ""
			}
		}
		a.Signals.Notify(kit.DomainLayout, kit.DomainChat)
		return true, false
	default:
		return false, false
	}
}

// SyncSplitOnPaneFocusChanged 在宿主外部切焦或打开另一屏会话时原子同步分屏控制器与窗格草稿。
func (a *App) SyncSplitOnPaneFocusChanged(sessionID string) (changed bool, collapsed bool) {
	if a == nil || !a.IsSplitStageActive() || sessionID == "" {
		return false, false
	}
	st := a.SplitStage.State()
	if sessionID != st.OtherSessionID {
		a.SyncSplitPanesFromController(a.CurrentID)
		a.Signals.Notify(kit.DomainLayout, kit.DomainChat)
		return true, false
	}
	// 宿主（如 openSession）直接切到了另一屏会话：从另一窗格读取原焦点会话并原子同步控制器，幂等防重复对调。
	snap := a.CaptureSplitDraftSnapshot("")
	prevFocused := a.otherSplitPaneSession(sessionID)
	res := a.SplitStage.SelectSession(prevFocused, sessionID)
	collapsed = res.Action == pane.SplitActionCollapse
	if collapsed {
		a.ChatSplit.Share = a.SplitStage.Share()
		a.ChatSplit.LastStageW = 0
	}
	a.SyncSplitPanesFromController(a.CurrentID)
	a.RestoreSplitDraftsAfterTransition(snap)
	a.Signals.Notify(kit.DomainLayout, kit.DomainChat)
	return true, collapsed
}

// SyncSplitOnSessionOpened 在宿主打开新会话或从空白页切离收起分屏后同步 SplitStage 与窗格绑定。
func (a *App) SyncSplitOnSessionOpened(sessionID string) (changed bool, collapsed bool) {
	if a == nil || !a.IsSplitStageActive() {
		return false, false
	}
	if !a.Composer.Panes.IsSplit() {
		a.SplitStage.Reset()
		a.ChatSplit.Share = pane.SplitDefaultShare
		a.ChatSplit.LastStageW = 0
		a.Signals.Notify(kit.DomainLayout, kit.DomainChat)
		return true, true
	}
	return a.SyncSplitOnPaneFocusChanged(sessionID)
}

func (a *App) otherSplitPaneSession(focusedID string) string {
	if a == nil {
		return ""
	}
	if a.Composer.Panes.Primary != nil && a.Composer.Panes.Primary.SessionID != focusedID {
		return a.Composer.Panes.Primary.SessionID
	}
	if a.Composer.Panes.Secondary != nil && a.Composer.Panes.Secondary.SessionID != focusedID {
		return a.Composer.Panes.Secondary.SessionID
	}
	return ""
}
