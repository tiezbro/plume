// actions.go 实现双会话分屏的开启、切焦、关闭与焦点切换联动（含草稿保护与会话面板态保存/恢复）。
package stage

import (
	"errors"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
)

// OpenSplit 在另一侧打开目标会话并同步更新 Composer.Panes 与右侧面板态；窗口宽 < 760px 时弹警告 Toast 拒绝分屏。
func (c *Controller) OpenSplit(sessionID string) bool {
	if c == nil || c.app == nil || !c.app.IsSplitViewEnabled() || sessionID == "" {
		return false
	}
	winW := c.windowWidth()
	if winW <= 0 {
		// 非渲染测试尚未记录窗口宽度时，默认按宽屏基线执行；若显式传入或记录窄宽则严格触发 < 760px 拦截。
		winW = pane.SplitCompactMaxWidth
	}

	curID := c.app.CurrentID
	ctrl := c.app.EnsureSplitStage()
	res := ctrl.OpenSplit(curID, sessionID, winW)
	if errors.Is(res.Err, pane.ErrSplitTooNarrow) {
		c.app.PushToast(ui.Toast{Title: c.messages().SplitTooNarrow(), Type: "warning"})
		return false
	}
	if res.Err != nil {
		return false
	}

	c.app.MainWindow().CloseTransientPopovers()
	switch res.Action {
	case pane.SplitActionFocus:
		c.app.SyncSplitPanesFromController(c.app.CurrentID)
		c.bumpUI()
		return true
	case pane.SplitActionSwapFocus:
		c.switchFocusedSession(res.NextCurrentID, res.State.FocusedSide, false, "")
		return true
	case pane.SplitActionCollapse:
		closedPane := pane.SecondaryID
		if res.State.FocusedSide == pane.SplitSideRight {
			closedPane = pane.PrimaryID
		}
		c.switchFocusedSession(res.NextCurrentID, res.State.FocusedSide, true, closedPane)
		return true
	case pane.SplitActionOpen:
		if c.host.ShowSession != nil {
			c.host.ShowSession(sessionID)
		}
		if c.host.SetSessionActivity != nil {
			c.host.SetSessionActivity(sessionID, state.ActivityNone)
		}
		if res.NextCurrentID != c.app.CurrentID {
			c.switchFocusedSession(res.NextCurrentID, res.State.FocusedSide, false, "")
		} else {
			snap := c.app.CaptureSplitDraftSnapshot("")
			c.app.SyncSplitPanesFromController(c.app.CurrentID)
			c.app.RestoreSplitDraftsAfterTransition(snap)
			c.bumpUI()
		}
		return true
	default:
		return false
	}
}

// FocusPane 将焦点同步切换至目标窗格（接受 "left"/"right" 或 "primary"/"secondary"），
// 按「保存旧面板态 → 切换 CurrentID 与 ActivePane → 恢复新面板态 → 刷新工作区与广播 pane.focus_changed」顺序执行，绝不销毁后台终端 PTY。
func (c *Controller) FocusPane(paneID string) bool {
	if !c.IsStageActive() {
		return false
	}
	targetSide, ok := parseSideFromPaneID(paneID)
	if !ok {
		return false
	}
	ctrl := c.app.EnsureSplitStage()
	st := ctrl.State()
	curID := c.app.CurrentID
	if targetSide == st.FocusedSide {
		c.app.SyncSplitPanesFromController(curID)
		return false
	}

	res := ctrl.SelectSession(curID, st.OtherSessionID)
	switch res.Action {
	case pane.SplitActionSwapFocus:
		c.app.MainWindow().CloseTransientPopovers()
		c.switchFocusedSession(res.NextCurrentID, res.State.FocusedSide, false, "")
		return true
	case pane.SplitActionCollapse:
		c.app.MainWindow().CloseTransientPopovers()
		closedPane := pane.SecondaryID
		if res.State.FocusedSide == pane.SplitSideRight {
			closedPane = pane.PrimaryID
		}
		c.switchFocusedSession(res.NextCurrentID, res.State.FocusedSide, true, closedPane)
		return true
	default:
		return false
	}
}

// CloseScreen 关闭包含 sessionID 的分屏并退回单屏：关非焦点屏保留焦点屏，关焦点屏将另一屏扶正。
func (c *Controller) CloseScreen(sessionID string) bool {
	if !c.IsStageActive() {
		return false
	}
	ctrl := c.app.EnsureSplitStage()
	curID := c.app.CurrentID
	res := ctrl.CloseScreen(curID, sessionID)
	if res.Action != pane.SplitActionClose {
		return false
	}

	c.app.MainWindow().CloseTransientPopovers()
	c.drag.reset()
	closedPane := pane.SecondaryID
	if res.SurvivingPaneID == pane.SplitPaneRightID {
		closedPane = pane.PrimaryID
	}

	if res.ClosedFocused && res.NextCurrentID != curID {
		c.switchFocusedSession(res.NextCurrentID, pane.SplitSideLeft, true, closedPane)
		return true
	}

	snap := c.app.CaptureSplitDraftSnapshot("")
	mgr := c.app.EnsurePanes()
	if mgr != nil && mgr.IsSplit() {
		mgr.ClosePane(closedPane)
	}
	if mgr != nil && mgr.Primary != nil {
		mgr.Primary.SessionID = c.app.CurrentID
		mgr.ActiveID = mgr.Primary.ID
	}
	c.app.ChatSplit.Share = ctrl.Share()
	c.app.ChatSplit.LastStageW = 0
	c.app.RestoreSplitDraftsAfterTransition(snap)
	// 关闭非焦点屏回到单屏后自动把光标交回输入框，减少额外点击。
	c.app.Composer.ComposerDraftState.PendingFocus = true
	c.bumpUI()
	return true
}

// switchFocusedSession 执行焦点切换并完整保留双屏各自的常驻会话面板态（不销毁任何后台终端 PTY）。
func (c *Controller) switchFocusedSession(nextSessionID string, focusedSide pane.SplitSide, collapse bool, closedPaneID string) {
	if c == nil || c.app == nil {
		return
	}
	snap := c.app.CaptureSplitDraftSnapshot("")
	prevPanelOpen := c.host.IsPanelOpen != nil && c.host.IsPanelOpen()
	if c.host.SaveCurrentSessionPanelState != nil {
		c.host.SaveCurrentSessionPanelState()
	}

	if collapse {
		c.app.ChatSplit.Share = c.app.EnsureSplitStage().Share()
		c.app.ChatSplit.LastStageW = 0
		mgr := c.app.EnsurePanes()
		if mgr != nil && mgr.IsSplit() && closedPaneID != "" {
			mgr.ClosePane(closedPaneID)
		}
		if mgr != nil && mgr.Primary != nil {
			mgr.Primary.SessionID = nextSessionID
			mgr.ActiveID = mgr.Primary.ID
		}
	} else {
		c.app.SyncSplitPanesFromController(nextSessionID)
	}
	c.app.CommitActiveSession(nextSessionID)

	if c.host.ShowSession != nil {
		c.host.ShowSession(nextSessionID)
	}
	c.app.RestoreSplitDraftsAfterTransition(snap)
	if collapse {
		c.app.Composer.ComposerDraftState.PendingFocus = true
	}
	if c.host.RestoreSessionPanelState != nil {
		c.host.RestoreSessionPanelState(nextSessionID)
	}
	if !collapse && c.host.PreserveSplitPanelOpenState != nil {
		c.host.PreserveSplitPanelOpenState(prevPanelOpen, !snap.WasSplit)
	}
	if nextSessionID != "" && c.host.SetSessionActivity != nil {
		c.host.SetSessionActivity(nextSessionID, state.ActivityNone)
	}
	if c.host.SyncSessionModelAndEffortOnSwitch != nil {
		c.host.SyncSessionModelAndEffortOnSwitch()
	}
	if c.host.OnWorkspaceChanged != nil {
		c.host.OnWorkspaceChanged()
	}
	if c.host.SyncOpenPanelsWorkspace != nil {
		c.host.SyncOpenPanelsWorkspace(false)
	}

	activePaneID := pane.PrimaryID
	if !collapse {
		activePaneID = sideToPaneID(focusedSide)
	}
	c.emitPaneFocusChanged(nextSessionID, activePaneID)
	c.bumpUI()
}
