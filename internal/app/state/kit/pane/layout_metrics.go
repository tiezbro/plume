// layout_metrics.go 维护 ChatPane 主对话列宽、底部输入框占高与浮动审批卡实时渲染高度的响应式信号。
package pane

import "github.com/egoist/mygo/ui"

func setMeasuredDim(sig *ui.Signal[float32], v float32, allowZero bool) {
	if sig == nil {
		return
	}
	if v <= 0 {
		if !allowZero {
			return
		}
		v = 0
	}
	cur := sig.Peek()
	if (v == 0 && cur != 0) || cur-v > 0.5 || v-cur > 0.5 {
		sig.Set(v)
	}
}

// EnsureMainColWidth 返回主对话列的响应式宽度信号（供消息流与输入框共用的单一列宽事实源）。
func (p *ChatPane) EnsureMainColWidth() *ui.Signal[float32] {
	if p == nil {
		return nil
	}
	if p.MainColWidthSig == nil {
		initW := p.StageW
		if initW <= 0 {
			initW = p.PaneRect.W
		}
		p.MainColWidthSig = ui.NewSignal(initW)
	}
	return p.MainColWidthSig
}

// SetMainColWidth 更新主对话列实时宽度（阈值 0.5px 防抖，仅在 Watch 回调中调用）。
func (p *ChatPane) SetMainColWidth(w float32) {
	if p != nil {
		setMeasuredDim(p.EnsureMainColWidth(), w, false)
	}
}

// MainColWidthReader 返回响应式主对话列宽读取器，未测量首帧时自动回退 fallback。
func (p *ChatPane) MainColWidthReader(fallback func() float32) func() float32 {
	sig := p.EnsureMainColWidth()
	return func() float32 {
		if sig != nil {
			if w := sig.Get(); w > 0 {
				return w
			}
		}
		if fallback != nil {
			if w := fallback(); w > 0 {
				return w
			}
		}
		if p != nil && p.StageW > 0 {
			return p.StageW
		}
		return 0
	}
}

// EnsureComposerDockH 返回底部输入区总高度的响应式信号（供审批浮动覆盖层精准锚定在输入区正上方）。
func (p *ChatPane) EnsureComposerDockH() *ui.Signal[float32] {
	if p == nil {
		return nil
	}
	if p.ComposerDockHSig == nil {
		p.ComposerDockHSig = ui.NewSignal(float32(0))
	}
	return p.ComposerDockHSig
}

// SetComposerDockH 更新底部输入区实时高度（忽略未测量零值，阈值 0.5px 防抖）。
func (p *ChatPane) SetComposerDockH(h float32) {
	if p != nil {
		setMeasuredDim(p.EnsureComposerDockH(), h, false)
	}
}

// EnsureApprovalFloatH 返回输入框上方浮动交互卡实时渲染高度的响应式信号（用于平滑抬高对话流底部留白）。
func (p *ChatPane) EnsureApprovalFloatH() *ui.Signal[float32] {
	if p == nil {
		return nil
	}
	if p.ApprovalFloatHSig == nil {
		p.ApprovalFloatHSig = ui.NewSignal(float32(0))
	}
	return p.ApprovalFloatHSig
}

// SetApprovalFloatH 更新浮动交互卡实时高度（允许关闭时归零，阈值 0.5px 防抖）。
func (p *ChatPane) SetApprovalFloatH(h float32) {
	if p != nil {
		setMeasuredDim(p.EnsureApprovalFloatH(), h, true)
	}
}

// EnsureApprovalExiting 返回浮动审批/问答卡是否正处于受控退场窗口的响应式信号，
// 供浮动宿主冻结 Bottom 基准值，并供内联待办/Agent Plan 卡片延迟承接防同帧抢位叠印。
func (p *ChatPane) EnsureApprovalExiting() *ui.Signal[bool] {
	if p == nil {
		return nil
	}
	if p.ApprovalExitingSig == nil {
		p.ApprovalExitingSig = ui.NewSignal(false)
	}
	return p.ApprovalExitingSig
}

// SetApprovalExiting 更新当前窗格审批卡受控退场状态（仅在状态变化时写入）。
func (p *ChatPane) SetApprovalExiting(exiting bool) {
	if p == nil {
		return
	}
	sig := p.EnsureApprovalExiting()
	if sig.Peek() != exiting {
		sig.Set(exiting)
	}
}

// IsApprovalExiting 以响应式方式报告当前窗格审批卡是否正处于受控退场窗口。
func (p *ChatPane) IsApprovalExiting() bool {
	if p == nil {
		return false
	}
	return p.EnsureApprovalExiting().Get()
}

// EnsureApprovalExpandFloor 返回浮动审批/提问卡从折叠态重新展开时的同帧同步预测高度底线信号，
// 消除卡片展开首帧先长高、colSize 滞后 1 帧回写导致的对话流短暂压盖。
func (p *ChatPane) EnsureApprovalExpandFloor() *ui.Signal[float32] {
	if p == nil {
		return nil
	}
	if p.ApprovalExpandFloorSig == nil {
		p.ApprovalExpandFloorSig = ui.NewSignal(float32(0))
	}
	return p.ApprovalExpandFloorSig
}

// SetApprovalExpandFloor 更新浮动审批/提问卡展开期同帧高度底线（0 表示未处于展开预推期）。
func (p *ChatPane) SetApprovalExpandFloor(h float32) {
	if p != nil {
		setMeasuredDim(p.EnsureApprovalExpandFloor(), h, true)
	}
}

// EnsureStageW 返回窗格实时总宽度（未扣除右侧停靠栏）的响应式信号，供首帧同步对齐舞台宽度。
func (p *ChatPane) EnsureStageW() *ui.Signal[float32] {
	if p == nil {
		return nil
	}
	if p.StageWSig == nil {
		initW := p.StageW
		if initW <= 0 {
			initW = p.PaneRect.W
		}
		p.StageWSig = ui.NewSignal(initW)
	}
	return p.StageWSig
}

// PanelHandoverState 描述主窗口右侧面板的终态舞台宽与实时滑行占用几何，
// 供对话窗格与右侧停靠栏协同完成严格单调、零双栏碰撞的开关交接。
type PanelHandoverState struct {
	TargetStageW  float32
	CurPanelW     float32
	TargetPanelW  float32
	PanelProgress float32
	PanelOpen     bool
	Active        bool
}

// EnsurePanelHandover 返回右侧面板交接几何信号（零值默认未接管，供分屏/弹出窗自然回退）。
func (p *ChatPane) EnsurePanelHandover() *ui.Signal[PanelHandoverState] {
	if p == nil {
		return nil
	}
	if p.PanelHandoverSig == nil {
		p.PanelHandoverSig = ui.NewSignal(PanelHandoverState{})
	}
	return p.PanelHandoverSig
}

// SetPanelHandover 原子更新右侧面板终态目标与滑行占用快照（0.5px / 0.001 精度防抖）。
func (p *ChatPane) SetPanelHandover(next PanelHandoverState) {
	if p == nil {
		return
	}
	sig := p.EnsurePanelHandover()
	cur := sig.Peek()
	if cur.Active == next.Active &&
		cur.PanelOpen == next.PanelOpen &&
		absDiff32(cur.TargetStageW, next.TargetStageW) <= 0.5 &&
		absDiff32(cur.CurPanelW, next.CurPanelW) <= 0.5 &&
		absDiff32(cur.TargetPanelW, next.TargetPanelW) <= 0.5 &&
		absDiff32(cur.PanelProgress, next.PanelProgress) <= 0.001 {
		return
	}
	sig.Set(next)
}

func absDiff32(a, b float32) float32 {
	if a > b {
		return a - b
	}
	return b - a
}

// SetStageW 同步更新窗格总宽度与响应式信号（阈值 0.5px 防抖）。
func (p *ChatPane) SetStageW(w float32) {
	if p == nil || w <= 0 {
		return
	}
	p.StageW = w
	setMeasuredDim(p.EnsureStageW(), w, false)
}

// EnsureEffDockH 返回当前窗格底部联合占高平滑结果（effDockH）的响应式观测信号。
func (p *ChatPane) EnsureEffDockH() *ui.Signal[float32] {
	if p == nil {
		return nil
	}
	if p.EffDockHSig == nil {
		p.EffDockHSig = ui.NewSignal(float32(0))
	}
	return p.EffDockHSig
}

// SetEffDockH 记录当前窗格底部联合占高平滑值（允许归零，阈值 0.5px 防抖）。
func (p *ChatPane) SetEffDockH(h float32) {
	if p != nil {
		setMeasuredDim(p.EnsureEffDockH(), h, true)
	}
}

// EnsureSessionEpoch 返回窗格会话切换世代信号，用于驱动跨会话底部占高与停靠动画首帧瞬切。
func (p *ChatPane) EnsureSessionEpoch() *ui.Signal[uint64] {
	if p == nil {
		return nil
	}
	if p.SessionEpochSig == nil {
		p.SessionEpochSig = ui.NewSignal(uint64(0))
	}
	return p.SessionEpochSig
}

// EnsureDockSnapDone 返回会话切换后首帧底部输入区测量完成信号，供底栏平滑高度机结束瞬切窗口。
func (p *ChatPane) EnsureDockSnapDone() *ui.Signal[uint64] {
	if p == nil {
		return nil
	}
	if p.DockSnapDoneSig == nil {
		p.DockSnapDoneSig = ui.NewSignal(uint64(0))
	}
	return p.DockSnapDoneSig
}

// CompleteDockSnap 在切会话首帧 DrawOver 后由 c.Post 调用，落地最新 dockH 并关闭瞬切窗口。
func (p *ChatPane) CompleteDockSnap(h float32) {
	if p == nil {
		return
	}
	if h > 0 {
		p.SetComposerDockH(h)
	}
	sig := p.EnsureDockSnapDone()
	sig.Set(sig.Peek() + 1)
}

// BumpSessionEpoch 递增窗格跨会话测量世代，并立即清零旧会话的审批退场/展开预推态。
func (p *ChatPane) BumpSessionEpoch() {
	if p == nil {
		return
	}
	p.SetApprovalExiting(false)
	p.SetApprovalExpandFloor(0)
	p.DockSnapPending = true
	sig := p.EnsureSessionEpoch()
	sig.Set(sig.Peek() + 1)
}
