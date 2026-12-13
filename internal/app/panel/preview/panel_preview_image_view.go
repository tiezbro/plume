// panel_preview_image_view.go 渲染对齐 Electron ImagePane 的交互式图片预览器：
// 14px 透明棋盘格底纹、裁剪直绘防超大离屏纹理、SVG 4096 上限安全回退、小图像素锐化及底部控制栏。
package preview

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	imageCheckerCell      = 7 // 7px 格 = 14px 周期（对齐 Electron .file-image-checker）
	imageCheckerTileSide  = imageCheckerCell * 40
	imageGlideDuration    = 120 * time.Millisecond
	imageSVGDirectMaxPhys = 2048.0 // MyGo drawSVG 硬上限 4096 物理像素；超 2048 或动画期改走缓存位图裁剪直绘
)

var (
	checkerTileOnce sync.Once
	checkerTileBmp  *ui.Bitmap
)

func getCheckerTileBitmap() *ui.Bitmap {
	checkerTileOnce.Do(func() {
		img := image.NewNRGBA(image.Rect(0, 0, imageCheckerTileSide, imageCheckerTileSide))
		white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		for y := range imageCheckerTileSide {
			rowOdd := (y / imageCheckerCell) & 1
			for x := range imageCheckerTileSide {
				if ((x/imageCheckerCell)+rowOdd)&1 == 0 {
					img.SetNRGBA(x, y, white)
				}
			}
		}
		checkerTileBmp = ui.NewBitmap(img).Pixelated()
	})
	return checkerTileBmp
}

func drawImageCheckerboard(painter *ui.Painter, r ui.Rect, tint s.Color) {
	tile := getCheckerTileBitmap()
	if tile == nil || r.W <= 0 || r.H <= 0 || tint.A <= 0 {
		return
	}
	tileSide := float32(imageCheckerTileSide)
	endX, endY := r.X+r.W, r.Y+r.H
	opts := ui.ImageOptions{Tint: tint}
	for y := r.Y; y < endY; y += tileSide {
		h := min(tileSide, endY-y)
		for x := r.X; x < endX; x += tileSide {
			w := min(tileSide, endX-x)
			painter.ImageRegion(tile, ui.Rect{W: w, H: h}, ui.Rect{X: x, Y: y, W: w, H: h}, opts)
		}
	}
}

type imageViewSnapshot struct {
	scale    float32
	offX     float32
	offY     float32
	gliding  bool
	dragging bool
	canPan   bool
}

func (a *view) buildImagePreviewPane(tab *state.PanelTab, st *state.PreviewPanelState) {
	iv := &st.ImgView
	if st.Bitmap == nil && iv.SVG == nil {
		return
	}
	pal := theme.Reader()
	imgRev := ui.NewSignal(0)
	bump := func() { imgRev.Set(imgRev.Peek() + 1) }

	ui.Column().Key(fmt.Sprintf("prev-img-wrap-%d", tab.Id)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		viewport := ui.Box().Key(fmt.Sprintf("prev-img-stage-%d-%d", tab.Id, st.ContentGen)).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
		).Ref(&st.ImgViewportHandle)

		vpSize := viewport.Size()
		viewSnap := ui.NewMemo(func() imageViewSnapshot {
			_ = imgRev.Get()
			sz := vpSize.Get()
			if sz.Width > 0 && sz.Height > 0 {
				resized := math.Abs(float64(sz.Width-iv.LastViewW)) > 0.5 || math.Abs(float64(sz.Height-iv.LastViewH)) > 0.5
				iv.LastViewW, iv.LastViewH = sz.Width, sz.Height
				iv.FittedScale = computeImageFitScale(sz.Width, sz.Height, st.ImgW, st.ImgH)
				if resized {
					if !iv.HasCustomScale {
						// 面板拖宽拖窄时适应倍率即时跟随，不触发滞后滑行。
						iv.Gliding = false
					} else {
						clampImageOffset(iv, st.ImgW, st.ImgH)
					}
				}
			}
			return imageViewSnapshot{
				scale:    effectiveImageScale(iv),
				offX:     iv.OffsetX,
				offY:     iv.OffsetY,
				gliding:  iv.Gliding,
				dragging: iv.Dragging,
				canPan:   canPanImage(iv, st.ImgW, st.ImgH),
			}
		})

		viewport.Style(s.Cursor(func() s.CursorShape {
			snap := viewSnap.Get()
			switch {
			case snap.dragging:
				return s.CursorGrabbing
			case snap.canPan:
				return s.CursorGrab
			default:
				return s.CursorDefault
			}
		}))

		// 平滑过渡（对齐 Electron 120ms linear）与减弱动效瞬切（严禁零值 ui.Animation{}）。
		glideAnim := ui.Animation{Duration: imageGlideDuration, Ease: ui.Linear}
		shouldJump := func() bool {
			snap := viewSnap.Get()
			return !snap.gliding || snap.dragging || a.reduceMotion() || pal.Get().Reduced
		}
		scaleAnim := theme.AnimateToOrJump(func() float32 { return viewSnap.Get().scale }, glideAnim, shouldJump)
		offXAnim := theme.AnimateToOrJump(func() float32 { return viewSnap.Get().offX }, glideAnim, shouldJump)
		offYAnim := theme.AnimateToOrJump(func() float32 { return viewSnap.Get().offY }, glideAnim, shouldJump)

		ui.Effect(func() {
			snap := viewSnap.Get()
			if snap.scale >= imagePixelatedMinScale && !st.ImgScaled && st.Bitmap != nil && iv.SVG == nil {
				a.maybeStartPixelatedDecode(st)
			}
		})
		ui.Effect(func() {
			_ = scaleAnim.Get()
			_ = offXAnim.Get()
			_ = offYAnim.Get()
			_ = viewSnap.Get()
			viewport.Repaint()
		})
		panelRev := a.signals.Signal(kit.DomainPanel)
		firstPanelWatch := true
		ui.Watch(panelRev.Get, func(_, _ uint64) {
			if firstPanelWatch {
				firstPanelWatch = false
				return
			}
			if viewport.Valid() {
				viewport.Repaint()
			}
		})
		theme.RepaintOn(viewport, pal)

		svgSrc := iv.SVG
		imgW, imgH := st.ImgW, st.ImgH

		viewport.Draw(func(painter *ui.Painter, r ui.Rect) {
			drawImageCheckerboard(painter, r, pal.Peek().Ink.Alpha(0.06))
			snap := viewSnap.Peek()
			drawScale := scaleAnim.Peek()
			drawOffX, drawOffY := offXAnim.Peek(), offYAnim.Peek()
			if r.W > 0 && r.H > 0 && !iv.HasCustomScale && (iv.LastViewW <= 0 || math.Abs(float64(r.W-iv.LastViewW)) > 0.5 || math.Abs(float64(r.H-iv.LastViewH)) > 0.5) {
				drawScale = computeImageFitScale(r.W, r.H, imgW, imgH)
				drawOffX, drawOffY = 0, 0
			}
			animatingScale := math.Abs(float64(drawScale-snap.scale)) > 1e-4
			activeBmp := st.Bitmap
			if drawScale >= imagePixelatedMinScale && iv.PixelatedBmp != nil {
				activeBmp = iv.PixelatedBmp
			}
			if svgSrc != nil && imgW > 0 && imgH > 0 {
				drawW := float32(imgW) * drawScale
				drawH := float32(imgH) * drawScale
				physScale := max(float32(1), painter.Scale())
				useDirectSVG := !animatingScale && drawW*physScale <= imageSVGDirectMaxPhys && drawH*physScale <= imageSVGDirectMaxPhys
				if useDirectSVG || activeBmp == nil {
					dst := ui.Rect{
						X: r.X + r.W/2 + drawOffX - drawW/2,
						Y: r.Y + r.H/2 + drawOffY - drawH/2,
						W: drawW,
						H: drawH,
					}
					painter.Clip(r, 0, func() {
						painter.Image(svgSrc, dst, ui.Contain)
					})
					return
				}
			}
			if activeBmp != nil {
				bmpW, bmpH := activeBmp.Size()
				if src, dst, ok := computeVisibleImageDraw(r, imgW, imgH, bmpW, bmpH, drawScale, drawOffX, drawOffY); ok {
					painter.ImageRegion(activeBmp, src, dst, ui.ImageOptions{})
				}
			}
		})

		viewport.OnScroll(func(ev ui.ScrollEvent) bool {
			if handleImageScroll(iv, st.ImgW, st.ImgH, ev) {
				bump()
				return true
			}
			return false
		})
		viewport.OnPinch(func(ev ui.Pinch) {
			if handleImagePinch(iv, st.ImgW, st.ImgH, ev) {
				bump()
			}
		})
		viewport.OnPointer(func(ev ui.PointerEvent) {
			if handleImagePointer(iv, st.ImgW, st.ImgH, ev) {
				bump()
			}
		})

		a.buildImageControlBar(tab, st, viewSnap, bump)
	})
}

func (a *view) buildImageControlBar(
	tab *state.PanelTab,
	st *state.PreviewPanelState,
	viewSnap *ui.Memo[imageViewSnapshot],
	bump func(),
) {
	pal := theme.Reader()
	iv := &st.ImgView

	ui.Row().Key(fmt.Sprintf("prev-img-bar-%d", tab.Id)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 8), s.Gap(4),
		s.Align(s.Center), s.BorderWidth(1, 0, 0, 0),
		s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		ctrlBtn := func(suffix string, ic *ui.SVG, labelFn func() string, onClick func()) {
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("prev-img-%s-%d", suffix, tab.Id),
				Icon:       ic,
				Label:      labelFn,
				Tooltip:    labelFn,
				Size:       20,
				IconSize:   12,
				Radius:     pal.Peek().RSM,
				ShrinkZero: true,
				OnClick:    onClick,
			})
		}

		ctrlBtn("zoom-out", icons.Minus, locales.LightboxZoomOutLabel, func() {
			zoomImageAt(iv, 1.0/imageZoomStep, iv.LastViewW, iv.LastViewH, 0, 0, false, true, st.ImgW, st.ImgH)
			bump()
		})
		ctrlBtn("zoom-in", icons.Plus, locales.LightboxZoomInLabel, func() {
			zoomImageAt(iv, imageZoomStep, iv.LastViewW, iv.LastViewH, 0, 0, false, true, st.ImgW, st.ImgH)
			bump()
		})
		ctrlBtn("actual", icons.Maximize2, locales.PreviewImageActualSize, func() {
			from := effectiveImageScale(iv)
			zoomImageAt(iv, 1.0/from, iv.LastViewW, iv.LastViewH, 0, 0, false, true, st.ImgW, st.ImgH)
			bump()
		})
		ctrlBtn("fit", icons.RotateCcw, locales.LightboxZoomFitLabel, func() {
			resetImageFit(iv)
			bump()
		})

		ui.Text(func() string {
			return fmt.Sprintf("%d%%", int(math.Round(float64(viewSnap.Get().scale)*100)))
		}).Style(
			s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.FontFeatures("tnum"), s.Padding(0, 0, 0, 4), s.SingleLine(true), s.NoShrink(true),
		)
		ui.Spacer().Style(s.MinWidth(8))

		if st.ImgW > 0 && st.ImgH > 0 {
			dimFn := func() string {
				if st.ImgScaled {
					return locales.PreviewImageScaledMeta(st.ImgW, st.ImgH)
				}
				return fmt.Sprintf("%d × %d", st.ImgW, st.ImgH)
			}
			ui.Text(dimFn).Style(
				s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.FontFeatures("tnum"), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
			).Tooltip(dimFn)
		}
	})
}
