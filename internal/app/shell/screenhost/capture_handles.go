// capture_handles.go 实现标注选区的 4 边带平移与 8 手柄缩放拖拽交互、
// 图像/浮层坐标映射、虚拟桌面选窗映射、进入标注阶段初始化、无损 PNG 合成导出与工具栏多语言标签构建。
package screenhost

import (
	"image"
	"math"
	"os"

	st "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/infra/platform/screencap"
	eng "plume/internal/ui/engines/annotate"
	"plume/internal/ui/tokens/theme"
)

func (s *Service) buildSelectionEdgeAndHandles(palReader ui.Reader[theme.Palette], sess *captureSession, resolveSel func() (ui.Rect, ui.Rect), imgB image.Rectangle) {
	half := edgeGrabPx / 2
	edgeSpecs := [4]struct {
		key  string
		rect func(selR ui.Rect) ui.Rect
	}{
		{"shot-edge-t", func(selR ui.Rect) ui.Rect { return ui.Rect{X: selR.X, Y: selR.Y - half, W: selR.W, H: edgeGrabPx} }},
		{"shot-edge-b", func(selR ui.Rect) ui.Rect {
			return ui.Rect{X: selR.X, Y: selR.Y + selR.H - half, W: selR.W, H: edgeGrabPx}
		}},
		{"shot-edge-l", func(selR ui.Rect) ui.Rect { return ui.Rect{X: selR.X - half, Y: selR.Y, W: edgeGrabPx, H: selR.H} }},
		{"shot-edge-r", func(selR ui.Rect) ui.Rect {
			return ui.Rect{X: selR.X + selR.W - half, Y: selR.Y, W: edgeGrabPx, H: selR.H}
		}},
	}
	for _, spec := range edgeSpecs {
		sp := spec
		var lastWin ui.Point
		el := ui.Box().Key(sp.key).Style(
			st.Position(st.Absolute), st.Cursor(st.CursorMove),
			st.Dynamic(func() st.Attr {
				_ = sess.watchUI()
				selR, _ := resolveSel()
				r := sp.rect(selR)
				return st.Of(st.Left(r.X), st.Top(r.Y), st.Width(r.W), st.Height(r.H))
			}),
		)
		el.OnPointer(func(ev ui.PointerEvent) {
			selR, bounds := untrackSelPair(resolveSel)
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				lastWin = ev.Window
				applySelMoveDrag(sess, 0, 0, true, false, selR, bounds, imgB)
			case ui.PointerMove:
				if sess.dragKind != selDragMove {
					return
				}
				dx, dy := ev.Window.X-lastWin.X, ev.Window.Y-lastWin.Y
				lastWin = ev.Window
				applySelMoveDrag(sess, dx, dy, true, false, selR, bounds, imgB)
				sess.bump()
			case ui.PointerRelease:
				applySelMoveDrag(sess, 0, 0, false, false, selR, bounds, imgB)
				sess.bump()
			case ui.PointerCancel:
				applySelMoveDrag(sess, 0, 0, false, true, selR, bounds, imgB)
				sess.bump()
			}
		})
	}

	// 四边手柄先放、四角手柄后放，确保小选区角手柄叠在上层优先命中。
	accentCol := theme.ColorOf(palReader, func(cur theme.Palette) st.Color { return cur.Accent })
	order := []SelHandle{HandleN, HandleE, HandleS, HandleW, HandleNW, HandleNE, HandleSE, HandleSW}
	for _, h := range order {
		hnd := h
		var lastWin ui.Point
		el := ui.Box().Key("shot-h-"+string(hnd)).Style(
			st.Position(st.Absolute), st.Width(10), st.Height(10), st.Radius(5),
			st.Background(accentCol), st.BorderWidth(2), st.BorderColor(st.RGB(255, 255, 255)),
			st.Shadow(st.BoxShadow{Y: 1, Blur: 3, Color: st.RGBA(0, 0, 0, 0.35)}),
			st.Cursor(selHandleCursor(hnd)),
			st.Dynamic(func() st.Attr {
				_ = sess.watchUI()
				selR, _ := resolveSel()
				hx, hy := selHandlePoint(selR, hnd)
				return st.Of(st.Left(hx-5), st.Top(hy-5))
			}),
		)
		el.OnPointer(func(ev ui.PointerEvent) {
			selR, bounds := untrackSelPair(resolveSel)
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				lastWin = ev.Window
				applySelResizeDrag(sess, hnd, 0, 0, true, false, selR, bounds, imgB)
			case ui.PointerMove:
				if sess.dragKind != selDragResize || sess.dragHandle != hnd {
					return
				}
				dx, dy := ev.Window.X-lastWin.X, ev.Window.Y-lastWin.Y
				lastWin = ev.Window
				applySelResizeDrag(sess, hnd, dx, dy, true, false, selR, bounds, imgB)
				sess.bump()
			case ui.PointerRelease:
				applySelResizeDrag(sess, hnd, 0, 0, false, false, selR, bounds, imgB)
				sess.bump()
			case ui.PointerCancel:
				applySelResizeDrag(sess, hnd, 0, 0, false, true, selR, bounds, imgB)
				sess.bump()
			}
		})
	}
}

func untrackSelPair(resolveSel func() (ui.Rect, ui.Rect)) (ui.Rect, ui.Rect) {
	pair := ui.Untrack(func() [2]ui.Rect {
		r, b := resolveSel()
		return [2]ui.Rect{r, b}
	})
	return pair[0], pair[1]
}

func (sess *captureSession) resetSelDrag() {
	sess.dragKind = selDragNone
	sess.dragHandle = HandleNone
	sess.dragAccumX = 0
	sess.dragAccumY = 0
}

func (sess *captureSession) beginSelDrag(kind selDragKind, h SelHandle, orig ui.Rect) {
	sess.dragKind = kind
	sess.dragHandle = h
	sess.dragOrig = orig
	sess.dragAccumX = 0
	sess.dragAccumY = 0
}

func applySelMoveDrag(sess *captureSession, dx, dy float32, held, canceled bool, curSel, bounds ui.Rect, imgB image.Rectangle) {
	if canceled && sess.dragKind == selDragMove {
		sess.selection = overlayRectToImg(sess.dragOrig, bounds, imgB)
		sess.resetSelDrag()
		return
	}
	if held {
		if sess.dragKind != selDragMove {
			sess.beginSelDrag(selDragMove, HandleNone, curSel)
		} else {
			sess.dragAccumX += dx
			sess.dragAccumY += dy
			moved := moveSelectionRect(sess.dragOrig, sess.dragAccumX, sess.dragAccumY, bounds.W, bounds.H)
			sess.selection = overlayRectToImg(moved, bounds, imgB)
		}
		return
	}
	if sess.dragKind == selDragMove {
		sess.resetSelDrag()
	}
}

func applySelResizeDrag(sess *captureSession, h SelHandle, dx, dy float32, held, canceled bool, curSel, bounds ui.Rect, imgB image.Rectangle) {
	if canceled && sess.dragKind == selDragResize && sess.dragHandle == h {
		sess.selection = overlayRectToImg(sess.dragOrig, bounds, imgB)
		sess.resetSelDrag()
		return
	}
	if held {
		if sess.dragKind != selDragResize || sess.dragHandle != h {
			sess.beginSelDrag(selDragResize, h, curSel)
		} else {
			sess.dragAccumX += dx
			sess.dragAccumY += dy
			hx, hy := selHandlePoint(sess.dragOrig, h)
			resized := clampRectToViewport(resizeSelectionRect(sess.dragOrig, h, hx+sess.dragAccumX, hy+sess.dragAccumY), bounds.W, bounds.H)
			if resized.W >= minSelectionPx && resized.H >= minSelectionPx {
				sess.selection = overlayRectToImg(resized, bounds, imgB)
			}
		}
		return
	}
	if sess.dragKind == selDragResize && sess.dragHandle == h {
		sess.resetSelDrag()
	}
}

func imgRectToOverlay(imgR, imgB image.Rectangle, bounds ui.Rect) ui.Rect {
	if imgR.Empty() || imgB.Empty() || bounds.W <= 0 || bounds.H <= 0 {
		return ui.Rect{}
	}
	sx := bounds.W / max(float32(1), float32(imgB.Dx()))
	sy := bounds.H / max(float32(1), float32(imgB.Dy()))
	return ui.Rect{
		X: bounds.X + float32(imgR.Min.X-imgB.Min.X)*sx,
		Y: bounds.Y + float32(imgR.Min.Y-imgB.Min.Y)*sy,
		W: float32(imgR.Dx()) * sx,
		H: float32(imgR.Dy()) * sy,
	}
}

func overlayRectToImg(r, bounds ui.Rect, imgB image.Rectangle) image.Rectangle {
	if bounds.W <= 0 || bounds.H <= 0 || imgB.Empty() {
		return image.Rectangle{}
	}
	sx := float64(imgB.Dx()) / float64(bounds.W)
	sy := float64(imgB.Dy()) / float64(bounds.H)
	return image.Rect(
		imgB.Min.X+int(math.Round(float64(r.X-bounds.X)*sx)),
		imgB.Min.Y+int(math.Round(float64(r.Y-bounds.Y)*sy)),
		imgB.Min.X+int(math.Round(float64(r.X+r.W-bounds.X)*sx)),
		imgB.Min.Y+int(math.Round(float64(r.Y+r.H-bounds.Y)*sy)),
	).Canon().Intersect(imgB)
}

func clampImagePoint(x, y float64, imgB image.Rectangle) (float32, float32) {
	if imgB.Empty() {
		return 0, 0
	}
	cx := min(float64(imgB.Max.X-1), max(float64(imgB.Min.X), x))
	cy := min(float64(imgB.Max.Y-1), max(float64(imgB.Min.Y), y))
	return float32(cx), float32(cy)
}

// pickWindowRectInImage 将图像局部像素点叠加虚拟桌面起点偏移 res.Bounds.Min 与缩放映射回桌面逻辑坐标选窗，
// 再把命中的窗口矩形减回 Min 偏移并缩放回图像像素空间，修复左侧/上方负坐标副屏与 Retina 错位。
func pickWindowRectInImage(res *screencap.CaptureResult, imgX, imgY float32) (image.Rectangle, bool) {
	if res == nil || res.Image == nil {
		return image.Rectangle{}, false
	}
	imgB := res.Image.Bounds()
	capB := res.Bounds
	if capB.Empty() {
		capB = imgB
	}
	logPerImgX := float64(capB.Dx()) / max(1.0, float64(imgB.Dx()))
	logPerImgY := float64(capB.Dy()) / max(1.0, float64(imgB.Dy()))
	// 使用 Floor 将同一逻辑点覆盖的多个物理像素（如 Retina 2x 的 2k/2k+1）一致映射回该逻辑点，
	// 避免窗口右/底最后 1 物理像素因 Round 进位到 Max 边界而漏选。
	screenX := capB.Min.X + int(math.Floor(float64(imgX-float32(imgB.Min.X))*logPerImgX))
	screenY := capB.Min.Y + int(math.Floor(float64(imgY-float32(imgB.Min.Y))*logPerImgY))
	screenX = min(capB.Max.X-1, max(capB.Min.X, screenX))
	screenY = min(capB.Max.Y-1, max(capB.Min.Y, screenY))
	winRect, ok := screencap.PickWindowAt(res.Windows, screenX, screenY)
	if !ok {
		return image.Rectangle{}, false
	}
	rel := winRect.Bounds.Sub(capB.Min)
	imgPerLogX := float64(imgB.Dx()) / max(1.0, float64(capB.Dx()))
	imgPerLogY := float64(imgB.Dy()) / max(1.0, float64(capB.Dy()))
	mapped := image.Rect(
		imgB.Min.X+int(math.Round(float64(rel.Min.X)*imgPerLogX)),
		imgB.Min.Y+int(math.Round(float64(rel.Min.Y)*imgPerLogY)),
		imgB.Min.X+int(math.Round(float64(rel.Max.X)*imgPerLogX)),
		imgB.Min.Y+int(math.Round(float64(rel.Max.Y)*imgPerLogY)),
	).Intersect(imgB)
	if mapped.Empty() {
		return image.Rectangle{}, false
	}
	return mapped, true
}

func enterAnnotatePhase(sess *captureSession) {
	if sess == nil || sess.res == nil || sess.res.Image == nil {
		return
	}
	if cropped := screencap.CropImage(sess.res.Image, sess.selection); cropped != nil {
		sess.croppedImg = cropped
		sess.croppedBmp = ui.NewBitmap(cropped)
	}
	imgB := sess.res.Image.Bounds()
	scale := sess.res.Scale
	if scale <= 0 {
		scale = 1.0
	}
	if sess.doc == nil {
		sess.doc = eng.NewDocumentWithUnit(imgB.Dx(), imgB.Dy(), scale)
	}
	sess.canvas.ResetDrag()
	sess.toolbar.reset()
	sess.setPhase(phaseAnnotate)
}

func exportSessionPNG(sess *captureSession) ([]byte, *image.NRGBA, error) {
	if sess == nil || sess.res == nil || sess.res.Image == nil {
		return nil, nil, os.ErrInvalid
	}
	if sess.doc != nil {
		sess.canvas.FlushText(sess.doc)
	}
	crop := sess.selection.Canon().Intersect(sess.res.Image.Bounds())
	if crop.Empty() {
		if sess.croppedImg != nil {
			composed := eng.Composite(sess.croppedImg, sess.doc)
			raw, err := screencap.EncodePNG(composed)
			return raw, composed, err
		}
		return nil, nil, os.ErrInvalid
	}
	if sess.doc != nil && sess.doc.Width == sess.res.Image.Bounds().Dx() && sess.doc.Height == sess.res.Image.Bounds().Dy() {
		return eng.ExportRegionPNG(sess.res.Image, sess.doc, crop)
	}
	cropped := screencap.CropImage(sess.res.Image, crop)
	if cropped == nil {
		return nil, nil, os.ErrInvalid
	}
	composed := eng.Composite(cropped, sess.doc)
	raw, err := screencap.EncodePNG(composed)
	return raw, composed, err
}

func overlayToolbarLabels(m locales.Messages) eng.ToolbarLabels {
	return eng.ToolbarLabels{
		Pen: m.AnnotateToolPen(), Arrow: m.AnnotateToolArrow(), Line: m.AnnotateToolLine(),
		Rect: m.AnnotateToolRect(), Ellipse: m.AnnotateToolEllipse(), Step: m.AnnotateToolStep(),
		Text: m.AnnotateToolText(), Mosaic: m.AnnotateToolMosaic(),
		Undo: m.AnnotateUndoShortcut(), Redo: m.AnnotateRedo(),
		DeleteSelected: m.AnnotateDeleteSelected(), Clear: m.AnnotateClear(),
		Pin: m.ShotActionPinTip(), Download: m.ShotActionDownloadTip(),
		Cancel: m.ShotActionCancel(), Confirm: m.ShotActionDone(),
		Thin: m.AnnotateThin(), Medium: m.AnnotateMedium(), Thick: m.AnnotateThick(),
		ColorRed: m.AnnotateColorRed(), ColorBlue: m.AnnotateColorBlue(),
		ColorGreen: m.AnnotateColorGreen(), ColorYellow: m.AnnotateColorYellow(), ColorBlack: m.AnnotateColorBlack(),
		BgTransparent: m.AnnotateBgTransparent(), BgWhite: m.AnnotateBgWhite(),
		BgBlack: m.AnnotateBgBlack(), BgPaleYellow: m.AnnotateBgPaleYellow(),
	}
}
