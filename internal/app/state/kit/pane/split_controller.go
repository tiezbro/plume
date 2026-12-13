// split_controller.go 实现主线程独占零锁的双会话分屏状态机 SplitController，封装开启/切焦/关闭/开关与删档流转。
package pane

// SplitController 维护主舞台双会话分屏的状态机（主线程独占，零互斥锁，与 pane.Manager 保持一致）。
type SplitController struct {
	state SplitState
}

// NewSplitController 构造初始为单屏态的双会话分屏控制器，并以归一化后的 initialShare 初始化左右比例。
func NewSplitController(initialShare float32) *SplitController {
	return &SplitController{
		state: SplitState{
			Active:      false,
			OtherSide:   SplitSideRight,
			FocusedSide: SplitSideLeft,
			Share:       NormalizeSplitShare(initialShare),
		},
	}
}

// State 返回当前分屏状态的只读值快照。
func (c *SplitController) State() SplitState {
	if c == nil {
		return SplitState{
			OtherSide:   SplitSideRight,
			FocusedSide: SplitSideLeft,
			Share:       SplitDefaultShare,
		}
	}
	return c.state
}

// Active 报告分屏内存态当前是否开启（含窄屏临时退化期）。
func (c *SplitController) Active() bool {
	return c != nil && c.state.Active
}

// Share 返回当前归一化后的左屏占比。
func (c *SplitController) Share() float32 {
	if c == nil {
		return SplitDefaultShare
	}
	return NormalizeSplitShare(c.state.Share)
}

// SetShare 更新并归一化左屏占比，返回实际生效比例。
func (c *SplitController) SetShare(share float32) float32 {
	if c == nil {
		return SplitDefaultShare
	}
	c.state.Share = NormalizeSplitShare(share)
	return c.state.Share
}

// Reset 清空运行期分屏会话状态与内存比例，供关闭分屏开关或收拢回单屏时调用。
func (c *SplitController) Reset() {
	if c == nil {
		return
	}
	c.collapse(SplitSideLeft)
}

func (c *SplitController) collapse(surviving SplitSide) {
	c.state.Active = false
	c.state.OtherSessionID = ""
	c.state.OtherSide = surviving.Opposite()
	c.state.FocusedSide = surviving
	c.state.Share = SplitDefaultShare
}

func (c *SplitController) swapFocus(currentID string) {
	c.state.OtherSessionID = currentID
	c.state.OtherSide = c.state.OtherSide.Opposite()
	c.state.FocusedSide = c.state.OtherSide.Opposite()
}

// VisibleSessionIDs 按从左到右顺序返回当前所有非空会话 ID（单屏最多 1 个，双屏最多 2 个且绝不重复）。
func (c *SplitController) VisibleSessionIDs(currentID string) []string {
	st := c.State()
	if !st.Active {
		if currentID == "" {
			return nil
		}
		return []string{currentID}
	}
	var leftID, rightID string
	if st.OtherSide == SplitSideLeft {
		leftID = st.OtherSessionID
		rightID = currentID
	} else {
		leftID = currentID
		rightID = st.OtherSessionID
	}
	out := make([]string, 0, 2)
	if leftID != "" {
		out = append(out, leftID)
	}
	if rightID != "" && rightID != leftID {
		out = append(out, rightID)
	}
	return out
}

// OpenSplit 在另一侧打开目标会话并维持同会话禁双开不变量：
// - 窗口宽 < 760px 返回 ErrSplitTooNarrow；
// - 目标已是当前焦点或另一屏会话时返回聚焦或原子对调指令；
// - currentID 非空时新会话落在另一侧并成为焦点，原会话留原侧成为非焦点；
// - currentID 为空（焦点屏为空白页）时将目标置于另一侧且保留空白页焦点。
func (c *SplitController) OpenSplit(currentID, targetID string, windowW float32) SplitOpenResult {
	if c == nil {
		return SplitOpenResult{Action: SplitActionNone, NextCurrentID: currentID}
	}
	if targetID == "" {
		return SplitOpenResult{Action: SplitActionNone, NextCurrentID: currentID, SplitActive: c.state.Active, State: c.state, Err: ErrSplitEmptyTarget}
	}
	if targetID == currentID {
		return SplitOpenResult{Action: SplitActionFocus, NextCurrentID: currentID, SplitActive: c.state.Active, State: c.state}
	}
	if c.state.Active && targetID == c.state.OtherSessionID {
		// 目标已在另一屏：若焦点屏为空白页则按既定规则收起分屏，否则原子互换焦点与 OtherSide。
		if currentID == "" {
			c.collapse(c.state.OtherSide)
			return SplitOpenResult{Action: SplitActionCollapse, NextCurrentID: targetID, SplitActive: false, State: c.state}
		}
		c.swapFocus(currentID)
		return SplitOpenResult{Action: SplitActionSwapFocus, NextCurrentID: targetID, SplitActive: true, State: c.state}
	}
	if windowW < SplitCompactMaxWidth {
		return SplitOpenResult{Action: SplitActionNone, NextCurrentID: currentID, SplitActive: c.state.Active, State: c.state, Err: ErrSplitTooNarrow}
	}

	targetSide := SplitSideRight
	if c.state.Active {
		targetSide = c.state.OtherSide
	}
	c.state.Share = NormalizeSplitShare(c.state.Share)
	c.state.Active = true

	if currentID == "" {
		// 焦点屏为空白页：保留空白页焦点，将 targetID 置于另一侧并提示宿主清除其未读标记。
		c.state.OtherSessionID = targetID
		c.state.OtherSide = targetSide
		c.state.FocusedSide = targetSide.Opposite()
		return SplitOpenResult{Action: SplitActionOpen, NextCurrentID: "", ReadSessionID: targetID, SplitActive: true, State: c.state}
	}

	// currentID 非空：原会话留在原侧（targetSide.Opposite()）成为非焦点，新会话落在 targetSide 并成为焦点。
	c.state.OtherSessionID = currentID
	c.state.OtherSide = targetSide.Opposite()
	c.state.FocusedSide = targetSide
	return SplitOpenResult{Action: SplitActionOpen, NextCurrentID: targetID, SplitActive: true, State: c.state}
}

// SelectSession 处理打开/切换目标会话：
// - 若目标已在另一屏，原子互换焦点与 OtherSide（两会话原地不动，绝不双开同会话）；
// - 若焦点屏为空白页且切离，自动收起分屏；
// - 其余情况保持分屏仅替换焦点屏会话。
func (c *SplitController) SelectSession(currentID, targetID string) SplitSelectResult {
	if c == nil {
		return SplitSelectResult{Action: SplitActionNone, NextCurrentID: currentID}
	}
	if !c.state.Active {
		if targetID == currentID {
			return SplitSelectResult{Action: SplitActionNone, NextCurrentID: currentID, SplitActive: false, State: c.state}
		}
		return SplitSelectResult{Action: SplitActionSwitch, NextCurrentID: targetID, SplitActive: false, State: c.state}
	}
	if targetID == currentID {
		return SplitSelectResult{Action: SplitActionFocus, NextCurrentID: currentID, SplitActive: true, State: c.state}
	}
	if currentID == "" {
		// 焦点屏为空白页且切离：自动收起分屏。
		surviving := c.state.FocusedSide
		if targetID == c.state.OtherSessionID {
			surviving = c.state.OtherSide
		}
		c.collapse(surviving)
		return SplitSelectResult{Action: SplitActionCollapse, NextCurrentID: targetID, SplitActive: false, State: c.state}
	}
	if targetID != "" && targetID == c.state.OtherSessionID {
		// 原子互换焦点与 OtherSide，两会话保持各自物理左右侧不动。
		c.swapFocus(currentID)
		return SplitSelectResult{Action: SplitActionSwapFocus, NextCurrentID: targetID, SplitActive: true, State: c.state}
	}
	return SplitSelectResult{Action: SplitActionSwitch, NextCurrentID: targetID, SplitActive: true, State: c.state}
}

// CloseScreen 关闭指定分屏并退回单屏：关非焦点屏保留焦点屏，关焦点屏将另一屏扶正为单屏焦点。
func (c *SplitController) CloseScreen(currentID, closeSessionID string) SplitCloseResult {
	if c == nil {
		return SplitCloseResult{Action: SplitActionNone, NextCurrentID: currentID, SurvivingPaneID: SplitPaneLeftID}
	}
	if !c.state.Active {
		return SplitCloseResult{
			Action:          SplitActionNone,
			NextCurrentID:   currentID,
			SurvivingPaneID: c.state.FocusedSide.PaneID(),
			SplitActive:     false,
			State:           c.state,
		}
	}

	switch closeSessionID {
	case c.state.OtherSessionID:
		surviving := c.state.FocusedSide
		c.collapse(surviving)
		return SplitCloseResult{
			Action: SplitActionClose, NextCurrentID: currentID, ClosedFocused: false,
			SurvivingPaneID: surviving.PaneID(), SplitActive: false, State: c.state,
		}
	case currentID:
		promoted := c.state.OtherSessionID
		surviving := c.state.OtherSide
		c.collapse(surviving)
		return SplitCloseResult{
			Action: SplitActionClose, NextCurrentID: promoted, ClosedFocused: true,
			SurvivingPaneID: surviving.PaneID(), SplitActive: false, State: c.state,
		}
	default:
		return SplitCloseResult{
			Action: SplitActionNone, NextCurrentID: currentID,
			SurvivingPaneID: c.state.FocusedSide.PaneID(), SplitActive: true, State: c.state,
		}
	}
}

// ToggleSplit 切换分屏：已分屏时关闭非焦点屏保留焦点屏；未分屏时在另一侧打开 fallbackOtherID。
func (c *SplitController) ToggleSplit(currentID, fallbackOtherID string, windowW float32) SplitToggleResult {
	if c == nil {
		return SplitToggleResult{Action: SplitActionNone, NextCurrentID: currentID}
	}
	if c.state.Active {
		res := c.CloseScreen(currentID, c.state.OtherSessionID)
		return SplitToggleResult{
			Action:        res.Action,
			NextCurrentID: res.NextCurrentID,
			SplitActive:   res.SplitActive,
			State:         res.State,
		}
	}
	if windowW < SplitCompactMaxWidth {
		return SplitToggleResult{
			Action:        SplitActionNone,
			NextCurrentID: currentID,
			SplitActive:   false,
			State:         c.state,
			Err:           ErrSplitTooNarrow,
		}
	}
	if fallbackOtherID == "" || fallbackOtherID == currentID {
		return SplitToggleResult{
			Action:        SplitActionNone,
			NextCurrentID: currentID,
			SplitActive:   false,
			State:         c.state,
			Err:           ErrSplitNoOtherSession,
		}
	}
	openRes := c.OpenSplit(currentID, fallbackOtherID, windowW)
	return SplitToggleResult{
		Action:        openRes.Action,
		NextCurrentID: openRes.NextCurrentID,
		ReadSessionID: openRes.ReadSessionID,
		SplitActive:   openRes.SplitActive,
		State:         openRes.State,
		Err:           openRes.Err,
	}
}

// FocusOther 在左右两屏之间互切焦点（若当前焦点为空白页则按切离规则自动收起分屏并扶正另一屏）。
func (c *SplitController) FocusOther(currentID string) SplitFocusResult {
	if c == nil {
		return SplitFocusResult{Action: SplitActionNone, NextCurrentID: currentID}
	}
	if !c.state.Active || c.state.OtherSessionID == "" {
		return SplitFocusResult{
			Action:        SplitActionNone,
			NextCurrentID: currentID,
			SplitActive:   c.state.Active,
			State:         c.state,
		}
	}
	sel := c.SelectSession(currentID, c.state.OtherSessionID)
	return SplitFocusResult{
		Action:        sel.Action,
		NextCurrentID: sel.NextCurrentID,
		SplitActive:   sel.SplitActive,
		State:         sel.State,
	}
}

// OnSessionRemoved 响应会话删除或归档事件：
// - 查看原本已归档会话（archived && viewingArchived）不触发赶出；
// - 删除或新归档非焦点屏自动收起分屏；
// - 删除或新归档焦点屏将焦点屏置为空白页并保留另一屏。
func (c *SplitController) OnSessionRemoved(currentID, removedID string, archived bool, viewingArchived bool) SplitRemoveResult {
	if c == nil {
		return SplitRemoveResult{Action: SplitActionNone, NextCurrentID: currentID}
	}
	if removedID == "" || !c.state.Active {
		return SplitRemoveResult{
			Action:        SplitActionNone,
			NextCurrentID: currentID,
			SplitActive:   c.state.Active,
			State:         c.state,
		}
	}
	if archived && viewingArchived {
		return SplitRemoveResult{
			Action:        SplitActionNone,
			NextCurrentID: currentID,
			SplitActive:   true,
			State:         c.state,
		}
	}

	if removedID == c.state.OtherSessionID {
		c.collapse(c.state.FocusedSide)
		return SplitRemoveResult{Action: SplitActionCollapse, NextCurrentID: currentID, SplitActive: false, State: c.state}
	}
	if removedID == currentID {
		return SplitRemoveResult{Action: SplitActionClearFocused, NextCurrentID: "", SplitActive: true, State: c.state}
	}
	return SplitRemoveResult{Action: SplitActionNone, NextCurrentID: currentID, SplitActive: true, State: c.state}
}
