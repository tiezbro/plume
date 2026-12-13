// capture_view.go 实现全屏采集覆盖窗的选区手势、取色快捷键与标注阶段快捷键分流视图渲染。
package screenhost

import (
	"image"
	"math"

	st "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/platform/screencap"
	"plume/internal/ui/tokens/theme"
)

func (s *Service) buildCaptureOverlayView(sess *captureSession) {
	if sess == nil || sess.res == nil || sess.res.Image == nil {
		return
	}
	sess.initSignals()
	c := ui.Current()
	palBound := theme.IsBound()
	palReader := theme.Reader()
	palReduced := theme.ReducedOf(palReader)
	reducedFn := func() bool {
		if s != nil && s.cfg.ReduceMotion != nil {
			return s.cfg.ReduceMotion()
		}
		if palBound {
			return palReduced()
		}
		return s.reduceMotion()
	}
	c.Root().Style(st.Background(st.Transparent))

	var host ui.Element
	host = ui.Box().Key("shot-overlay-host").Ref(&host).Style(st.Width(st.Fill), st.Height(st.Fill))
	hostSize := host.Size()
	host.Children(func() {
		ui.DynamicOn(sess.phaseSig.Get, func(ph capturePhase) {
			if ph == phasePick {
				s.buildPickPhase(palReader, c.Locale, sess, reducedFn)
				return
			}
			s.buildAnnotatePhase(palReader, c.Locale, sess, host, hostSize)
		})
	})
}

func (s *Service) bindAnnotateShortcuts(root ui.Element, sess *captureSession) {
	c := ui.Current()
	root.OverlayShortcut(0, ui.KeyEscape, func() {
		if sess.canvas.TextFocused() {
			sess.canvas.FlushText(sess.doc)
			sess.canvas.BlurText()
			return
		}
		if sess.doc != nil && sess.doc.SelectedID != 0 {
			sess.doc.Select(0)
			sess.canvas.SyncTextSelection(sess.doc)
			sess.bump()
			return
		}
		s.closeCaptureWindow(captureOutcome{action: "cancel"})
	})

	redoFn := func() {
		if sess.canvas.TextFocused() || sess.doc == nil {
			return
		}
		if sess.doc.Redo() {
			sess.canvas.SyncTextSelection(sess.doc)
			sess.bump()
		}
	}
	root.OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyZ, redoFn)
	root.OverlayShortcut(ui.Ctrl, ui.KeyY, redoFn)
	root.OverlayShortcut(ui.Cmd, ui.KeyZ, func() {
		if sess.canvas.TextFocused() || sess.doc == nil {
			return
		}
		if sess.doc.Undo() {
			sess.canvas.SyncTextSelection(sess.doc)
			sess.bump()
		}
	})

	delFn := func() {
		if sess.canvas.TextFocused() || sess.doc == nil {
			return
		}
		if sess.doc.DeleteSelected() {
			sess.canvas.SyncTextSelection(sess.doc)
			sess.bump()
		}
	}
	root.OverlayShortcut(0, ui.KeyDelete, delFn)
	root.OverlayShortcut(0, ui.KeyBackspace, delFn)

	nudge := func(dx, dy float64) {
		if sess.canvas.TextFocused() || sess.doc == nil {
			return
		}
		step := max(1.0, sess.doc.Unit)
		if c.Modifiers()&ui.Shift != 0 {
			step *= 10.0
		}
		if sess.doc.NudgeSelected(dx*step, dy*step) {
			sess.bump()
		}
	}
	root.OverlayShortcut(0, ui.KeyLeft, func() { nudge(-1, 0) })
	root.OverlayShortcut(ui.Shift, ui.KeyLeft, func() { nudge(-1, 0) })
	root.OverlayShortcut(0, ui.KeyRight, func() { nudge(1, 0) })
	root.OverlayShortcut(ui.Shift, ui.KeyRight, func() { nudge(1, 0) })
	root.OverlayShortcut(0, ui.KeyUp, func() { nudge(0, -1) })
	root.OverlayShortcut(ui.Shift, ui.KeyUp, func() { nudge(0, -1) })
	root.OverlayShortcut(0, ui.KeyDown, func() { nudge(0, 1) })
	root.OverlayShortcut(ui.Shift, ui.KeyDown, func() { nudge(0, 1) })

	root.OverlayShortcut(0, ui.KeyEnter, func() {
		if sess.canvas.TextFocused() {
			return
		}
		s.completeCaptureAction(sess, "copy")
	})
}

func (s *Service) buildPickPhase(palReader ui.Reader[theme.Palette], locFn func() string, sess *captureSession, reducedFn func() bool) {
	imgB := sess.res.Image.Bounds()
	root := ui.Box().Key("shot-overlay-root").Style(
		st.Width(st.Fill), st.Height(st.Fill), st.Cursor(st.CursorCrosshair),
	)
	root.OverlayShortcut(0, ui.KeyEscape, func() {
		s.closeCaptureWindow(captureOutcome{action: "cancel"})
	})

	if sess.showLoupe {
		copyColor := func() {
			if _, _, _, hex, ok := screencap.SampleColor(sess.res.Image, int(sess.hoverX), int(sess.hoverY)); ok {
				sess.loupeCopied = true
				s.closeCaptureWindow(captureOutcome{action: "color", colorHex: hex})
			}
		}
		root.OverlayShortcut(ui.Cmd, ui.KeyC, copyColor)
		root.OverlayShortcut(ui.Ctrl, ui.KeyC, copyColor)
	}

	scaleFactors := func() (float64, float64) {
		bounds := root.Bounds()
		if bounds.W <= 0 || bounds.H <= 0 {
			return 1, 1
		}
		return float64(imgB.Dx()) / float64(bounds.W), float64(imgB.Dy()) / float64(bounds.H)
	}

	root.OnPointerMove(func(x, y float32) {
		if sess.dragging {
			return
		}
		sx, sy := scaleFactors()
		sess.hoverX, sess.hoverY = clampImagePoint(float64(imgB.Min.X)+float64(x)*sx, float64(imgB.Min.Y)+float64(y)*sy, imgB)
		sess.hasHover = true
		sess.loupeCopied = false
		sess.bump()
	})
	root.OnPointer(func(ev ui.PointerEvent) {
		sx, sy := scaleFactors()
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			sess.hoverX, sess.hoverY = clampImagePoint(float64(imgB.Min.X)+float64(ev.X)*sx, float64(imgB.Min.Y)+float64(ev.Y)*sy, imgB)
			sess.hasHover = true
			sess.loupeCopied = false
			sess.dragging = true
			sess.dragKind = selDragCreate
			sess.dragStartX, sess.dragStartY = sess.hoverX, sess.hoverY
			sess.dragStartWin = ev.Window
			sess.dragAccumX, sess.dragAccumY = 0, 0
			sess.selection = image.Rectangle{}
			sess.bump()
		case ui.PointerMove:
			if !sess.dragging {
				return
			}
			sess.dragAccumX = ev.Window.X - sess.dragStartWin.X
			sess.dragAccumY = ev.Window.Y - sess.dragStartWin.Y
			curX := sess.dragStartX + float32(float64(sess.dragAccumX)*sx)
			curY := sess.dragStartY + float32(float64(sess.dragAccumY)*sy)
			sess.selection = image.Rect(int(sess.dragStartX), int(sess.dragStartY), int(curX), int(curY)).Canon().Intersect(imgB)
			sess.bump()
		case ui.PointerRelease:
			if !sess.dragging {
				return
			}
			minImgPx := int(math.Round(float64(minSelectionPx) * max(sx, sy)))
			if math.Hypot(float64(sess.dragAccumX), float64(sess.dragAccumY)) < float64(minSelectionPx) {
				if mapped, ok := pickWindowRectInImage(sess.res, sess.dragStartX, sess.dragStartY); ok {
					sess.selection = mapped
				} else {
					sess.selection = image.Rectangle{}
				}
			}
			sess.dragging = false
			sess.dragKind = selDragNone
			sess.dragAccumX, sess.dragAccumY = 0, 0
			if sess.selection.Dx() >= max(8, minImgPx) && sess.selection.Dy() >= max(8, minImgPx) {
				if !sess.allowAnnotate {
					s.completeCaptureAction(sess, "copy")
					return
				}
				enterAnnotatePhase(sess)
				return
			}
			sess.bump()
		case ui.PointerCancel:
			sess.dragging = false
			sess.dragKind = selDragNone
			sess.dragAccumX, sess.dragAccumY = 0, 0
			sess.bump()
		}
	})

	// 底图：100% 不透明定格快照，与真实桌面 1:1 重合，不参与淡入。
	root.Draw(func(painter *ui.Painter, r ui.Rect) {
		if sess.fullBmp != nil {
			painter.ImageRegion(sess.fullBmp, ui.Rect{}, r, ui.ImageOptions{})
		}
	})
	root.Children(func() {
		buildPickOverlayLayer(sess, imgB, palReader, locFn, reducedFn)
	})
}
