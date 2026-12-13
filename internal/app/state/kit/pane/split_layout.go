// split_layout.go 实现双会话分屏的像素布局计算、窄屏临时退化、拖拽比例更新与键盘步进钳制。
package pane

import "math"

// ComputeLayout 计算当前帧舞台布局：
// 仅当 Active && windowW >= 760 && stageW >= 641 时渲染双屏，否则保留内存态临时退化为单屏；
// 左屏宽严格钳制在 [320, stageW-1-320]，并保持聚焦侧稳定 PaneID（"left" / "right"）。
// 仅限 UI 主线程调用。
func (c *SplitController) ComputeLayout(currentID string, windowW, stageW float32) SplitLayout {
	st := c.State()

	share := NormalizeSplitShare(st.Share)
	if stageW < 0 {
		stageW = 0
	}

	if !st.Active || windowW < SplitCompactMaxWidth || stageW < MinSplitStageWidth {
		focusedSide := st.FocusedSide
		return SplitLayout{
			SplitRendered: false,
			Degraded:      st.Active,
			Share:         share,
			LeftWidth:     stageW,
			RightWidth:    0,
			DividerX:      0,
			DividerWidth:  0,
			FocusedPaneID: focusedSide.PaneID(),
			Panes: []SplitPaneSlot{
				{
					PaneID:    focusedSide.PaneID(),
					Side:      focusedSide,
					SessionID: currentID,
					Focused:   true,
					Width:     stageW,
				},
			},
		}
	}

	maxLeft := stageW - SplitDividerWidth - SplitMinPaneWidth
	rawLeft := float32(math.Round(float64(stageW * share)))
	leftW := clampSplitFloat32(rawLeft, SplitMinPaneWidth, maxLeft)
	rightW := stageW - SplitDividerWidth - leftW

	leftSession := currentID
	leftFocused := true
	rightSession := st.OtherSessionID
	rightFocused := false
	if st.OtherSide == SplitSideLeft {
		leftSession = st.OtherSessionID
		leftFocused = false
		rightSession = currentID
		rightFocused = true
	}

	return SplitLayout{
		SplitRendered: true,
		Degraded:      false,
		Share:         share,
		LeftWidth:     leftW,
		RightWidth:    rightW,
		DividerX:      leftW,
		DividerWidth:  SplitDividerWidth,
		FocusedPaneID: st.FocusedSide.PaneID(),
		Panes: []SplitPaneSlot{
			{
				PaneID:    SplitPaneLeftID,
				Side:      SplitSideLeft,
				SessionID: leftSession,
				Focused:   leftFocused,
				Width:     leftW,
			},
			{
				PaneID:    SplitPaneRightID,
				Side:      SplitSideRight,
				SessionID: rightSession,
				Focused:   rightFocused,
				Width:     rightW,
			},
		},
	}
}

// ApplyDrag 根据拖拽起点的左屏宽与累计水平位移更新并钳制分屏比例，返回最新比例（仅限 UI 主线程调用）。
func (c *SplitController) ApplyDrag(startLeftW, deltaX, stageW float32) float32 {
	if c == nil {
		return SplitDefaultShare
	}
	if stageW < MinSplitStageWidth {
		c.state.Share = NormalizeSplitShare(c.state.Share)
		return c.state.Share
	}
	maxLeft := stageW - SplitDividerWidth - SplitMinPaneWidth
	newLeft := clampSplitFloat32(startLeftW+deltaX, SplitMinPaneWidth, maxLeft)
	c.state.Share = NormalizeSplitShare(newLeft / stageW)
	return c.state.Share
}

// StepKeyboard 按像素步长调整分屏比例（供分割线聚焦后的方向键 / Shift+方向键调用，仅限 UI 主线程调用）。
func (c *SplitController) StepKeyboard(stageW, deltaPx float32) float32 {
	if c == nil {
		return SplitDefaultShare
	}
	c.state.Share = NormalizeSplitShare(c.state.Share)
	if stageW < MinSplitStageWidth {
		return c.state.Share
	}
	maxLeft := stageW - SplitDividerWidth - SplitMinPaneWidth
	curLeft := clampSplitFloat32(float32(math.Round(float64(stageW*c.state.Share))), SplitMinPaneWidth, maxLeft)
	newLeft := clampSplitFloat32(curLeft+deltaPx, SplitMinPaneWidth, maxLeft)
	c.state.Share = NormalizeSplitShare(newLeft / stageW)
	return c.state.Share
}

// ResetShare 将分屏比例重置为默认 0.5 并返回新比例（仅限 UI 主线程调用）。
func (c *SplitController) ResetShare() float32 {
	if c == nil {
		return SplitDefaultShare
	}
	c.state.Share = SplitDefaultShare
	return c.state.Share
}
