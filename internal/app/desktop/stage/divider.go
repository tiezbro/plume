// divider.go 渲染双分屏 9px 拖拽热区、指针跟随 3×30px 握把、双击复位及键盘微调（MyGo 1.0 OnPointer + Signals）。
package stage

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

const (
	splitGripWidth  float32 = 3
	splitGripHeight float32 = 30
)

// buildDividerHitZone 渲染 9px 分割线拖拽热区（左 1px + 右 8px 避让左屏滚动条），
// 使用 1.0 OnPointer 完整处理 0px 单击、拖拽改比例、双击复位 0.5 与 PointerCancel 回滚清态。
func (c *Controller) buildDividerHitZone(
	r ui.Reader[theme.Palette],
	readMsgs func() locales.Messages,
	layMemo *ui.Memo[pane.SplitLayout],
	stageW func() float32,
	reducedFn func() bool,
) {
	hoveredSig := ui.NewSignal(false)
	focusedSig := ui.NewSignal(false)
	draggingSig := ui.NewSignal(false)

	hit := ui.Box().Key("split-divider-hit").Ref(&c.drag.handle).Style(
		s.Position(s.Absolute),
		s.Left(func() s.Length {
			return s.Offset(max(float32(0), layMemo.Get().DividerX-pane.SplitDragHitLeft))
		}),
		s.Top(0), s.Bottom(0),
		s.Width(pane.SplitDragHitWidth),
		s.ZIndex(25),
		s.Cursor(s.CursorResizeColumn),
	).Focusable().Role(ui.RoleSplitter).Label(func() string { return readMsgs().SplitDividerLabel() })
	theme.RepaintOn(hit, r)

	hit.OnHover(func(in bool) {
		hoveredSig.Set(in)
		hit.Repaint()
	})
	hit.OnFocus(func(in bool) {
		focusedSig.Set(in)
		hit.Repaint()
	})
	hit.OnPointerMove(func(_, py float32) {
		c.drag.pointerY = py
		c.drag.hasPointerY = true
		hit.Repaint()
	})
	hit.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			c.drag.pointerY = ev.Y
			c.drag.hasPointerY = true
			if ev.Clicks >= 2 {
				c.drag.reset()
				draggingSig.Set(false)
				c.setMemoryShare(pane.SplitDefaultShare)
				return
			}
			curLay := ui.Untrack(layMemo.Get)
			c.drag.active = true
			c.drag.started = false
			c.drag.dirty = false
			c.drag.startWinX = ev.Window.X
			c.drag.startLeftW = curLay.LeftWidth
			c.drag.startShare = curLay.Share
			c.drag.deltaX = 0
		case ui.PointerMove:
			if !c.drag.active {
				return
			}
			c.drag.pointerY = ev.Y
			c.drag.hasPointerY = true
			c.drag.deltaX = ev.Window.X - c.drag.startWinX
			if !c.drag.started && math.Abs(float64(c.drag.deltaX)) > 1 {
				c.drag.started = true
				draggingSig.Set(true)
			}
			if c.drag.started {
				next := c.app.EnsureSplitStage().ApplyDrag(c.drag.startLeftW, c.drag.deltaX, stageW())
				c.drag.dirty = true
				c.app.ChatSplit.Share = next
				c.bumpUI()
				hit.Repaint()
			}
		case ui.PointerRelease:
			if !c.drag.active {
				return
			}
			wasStarted := c.drag.started
			wasDirty := c.drag.dirty
			c.drag.reset()
			draggingSig.Set(false)
			if wasDirty {
				c.setMemoryShare(c.app.EnsureSplitStage().Share())
			}
			if !wasStarted {
				hit.Focus()
			}
			hit.Repaint()
		case ui.PointerCancel:
			if c.drag.active && c.drag.dirty {
				c.setMemoryShare(c.drag.startShare)
			}
			c.drag.reset()
			draggingSig.Set(false)
			hit.Repaint()
		}
	})
	ui.OnCleanup(func() {
		c.drag.reset()
	})

	hit.OnKey(func(ev ui.KeyEvent) bool {
		if !focusedSig.Peek() {
			return false
		}
		w := stageW()
		switch {
		case ev.Mods == ui.Shift && ev.Key == ui.KeyLeft:
			c.stepMemoryShare(w, -pane.SplitKeyboardFastStepPx)
			return true
		case ev.Mods == 0 && ev.Key == ui.KeyLeft:
			c.stepMemoryShare(w, -pane.SplitKeyboardStepPx)
			return true
		case ev.Mods == ui.Shift && ev.Key == ui.KeyRight:
			c.stepMemoryShare(w, pane.SplitKeyboardFastStepPx)
			return true
		case ev.Mods == 0 && ev.Key == ui.KeyRight:
			c.stepMemoryShare(w, pane.SplitKeyboardStepPx)
			return true
		case ev.Mods == 0 && ev.Key == ui.KeyHome:
			c.setMemoryShare(pane.SplitDefaultShare)
			return true
		default:
			return false
		}
	})

	gripAlpha := theme.AnimateToOrJump(func() float32 {
		if hoveredSig.Get() || draggingSig.Get() || focusedSig.Get() {
			return 1
		}
		return 0
	}, anim.HoverFadeAnimation(), reducedFn)
	ui.Watch(gripAlpha.Get, func(_, _ float32) {
		hit.Repaint()
	})

	hit.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		alpha := gripAlpha.Peek()
		if alpha <= 0.005 {
			return
		}
		curPal := r.Peek()
		gripColor := curPal.InkFaint.Alpha(theme.Lerp(0.42, 0.52, curPal.DarkMix) * alpha)
		if draggingSig.Peek() || focusedSig.Peek() {
			gripColor = curPal.Accent.Alpha(alpha)
		}
		centerY := rect.Y + rect.H/2
		if c.drag.hasPointerY {
			centerY = rect.Y + c.drag.pointerY
		}
		minY := rect.Y + splitGripHeight/2 + 8
		maxY := rect.Y + rect.H - splitGripHeight/2 - 8
		if maxY >= minY {
			centerY = min(max(centerY, minY), maxY)
		}
		gripX := rect.X + pane.SplitDragHitLeft + (pane.SplitDividerWidth-splitGripWidth)/2
		gripRect := ui.Rect{
			X: gripX,
			Y: centerY - splitGripHeight/2,
			W: splitGripWidth,
			H: splitGripHeight,
		}
		painter.Fill(gripRect, gripColor, splitGripWidth/2)
	})
}

func (c *Controller) stepMemoryShare(stageW, deltaPx float32) {
	if c == nil || c.app == nil {
		return
	}
	next := c.app.EnsureSplitStage().StepKeyboard(stageW, deltaPx)
	c.setMemoryShare(next)
}
