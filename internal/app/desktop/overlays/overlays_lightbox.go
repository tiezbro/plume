// overlays_lightbox.go 薄装配全屏图片灯箱：委托 L2 lightbox.View 单层连续状态机
// （320ms SatinOpen 原位展开 / 260ms SatinBack 原位回飞 / 220ms SatinInOut 缩放回正 / 单击图片本体切换缩放），
// 保持窗口级来源隔离、多图横滑与剪贴板/另存为/标注业务回调。
package overlays

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay/lightbox"
	"plume/internal/ui/tokens/theme"
)

var (
	lbGlassBg     = s.RGBA(20, 20, 22, 0.72)
	lbGlassBorder = s.RGBA(255, 255, 255, 0.14)
	lbWhite       = s.RGB(255, 255, 255)
	lbIconBtnAttr = s.Of(
		s.Width(30), s.Height(30), s.Radius(15), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(theme.ControlCursor()), s.Hover(s.Background(s.RGBA(255, 255, 255, 0.16))),
	)
)

func cancelTimer(fn *func()) {
	if *fn != nil {
		(*fn)()
		*fn = nil
	}
}

func (a *view) buildImageLightbox() {
	a.buildImageLightboxFor(a.app.MainWindow(), func(lb *state.ImageLightboxState) bool {
		return lb != nil && len(lb.Images) > 0
	})
}

func (a *view) buildImageLightboxFor(win *state.WindowScope, match func(*state.ImageLightboxState) bool) {
	if win == nil {
		win = a.app.MainWindow()
	}
	c := ui.Current()
	r := theme.Reader()
	reducedOf := theme.ReducedOf(r)

	var localMotion lightboxMotionState
	st := &localMotion
	if a.host != nil && !win.Popout {
		st = &a.host.lightboxMotion
	}
	isReduced := func() bool { return ui.Untrack(reducedOf) || a.app.ReduceMotion() }
	watchReduced := func() bool { return reducedOf() || a.app.WatchReduceMotion() }
	readLB := func() *state.ImageLightboxState {
		a.app.Signals.Watch(kit.DomainOverlays)
		if lb := win.Lightbox.Active; match(lb) {
			return lb
		}
		return nil
	}

	initLB := ui.Untrack(readLB)
	initOpen, initAnim, initSliding := st.syncFromApp(c, initLB, r.Peek().RCard, isReduced(), a.resolveLightboxSource)
	openSig := ui.NewSignal(initOpen)
	animSig := ui.NewSignal(initAnim)
	slidingSig := ui.NewSignal(initSliding)

	initIdx, initScale, initOffX, initOffY := 0, float32(1), float32(0), float32(0)
	initCopied := false
	if initLB != nil && len(initLB.Images) > 0 {
		initIdx = max(0, min(len(initLB.Images)-1, initLB.Index))
		if initLB.Scale > 0 {
			initScale = initLB.Scale
		}
		initOffX, initOffY = initLB.OffsetX, initLB.OffsetY
		initCopied = c.Now().Before(initLB.CopiedUntil)
	}

	ctrl := &lightboxModalCtrl{
		v:              a,
		c:              c,
		r:              r,
		st:             st,
		winSize:        c.Size(),
		curLB:          readLB,
		isReduced:      isReduced,
		watchReduced:   watchReduced,
		animSig:        animSig,
		slidingSig:     slidingSig,
		idxSig:         ui.NewSignal(initIdx),
		scaleSig:       ui.NewSignal(initScale),
		offXSig:        ui.NewSignal(initOffX),
		offYSig:        ui.NewSignal(initOffY),
		fitScaleSig:    ui.NewSignal[float32](1),
		transformedSig: ui.NewSignal(lightbox.IsTransformed(initScale, initOffX, initOffY)),
		copiedSig:      ui.NewSignal(initCopied),
	}
	ui.OnCleanup(func() {
		cancelTimer(&ctrl.cancelCopied)
		if !st.wasOpen {
			anim.SetLightboxOwnedSource(c, "")
		}
	})
	if initCopied && initLB != nil {
		ctrl.scheduleCopiedReset(initLB.CopiedUntil.Sub(c.Now()))
	}

	ui.Watch(readLB, func(lb, _ *state.ImageLightboxState) {
		open, animating, sliding := st.syncFromApp(c, lb, r.Peek().RCard, isReduced(), a.resolveLightboxSource)
		animSig.Set(animating)
		slidingSig.Set(sliding)
		openSig.Set(open)
		if open && lb != nil {
			ctrl.idxSig.Set(lb.Index)
			ctrl.syncSignalsFromLB(lb)
			if c.Now().Before(lb.CopiedUntil) {
				ctrl.copiedSig.Set(true)
				ctrl.scheduleCopiedReset(lb.CopiedUntil.Sub(c.Now()))
			}
		}
	})

	lightbox.View(lightbox.ViewSpec{
		Key:     "lightbox",
		Flight:  &st.flight,
		Slide:   &st.slide,
		Open:    openSig.Get,
		Reduced: watchReduced,
		Index:   ctrl.idxSig.Get,
		Count: func() int {
			if lb := readLB(); lb != nil {
				return len(lb.Images)
			}
			return 0
		},
		Scale:   ctrl.scaleSig.Get,
		OffsetX: ctrl.offXSig.Get,
		OffsetY: ctrl.offYSig.Get,
		RenderRevision: func() [2]uint64 {
			return [2]uint64{a.app.Signals.Watch(kit.DomainOverlays), a.app.Composer.MediaBitmaps.EnsureVersion().Get()}
		},
		ResolveSource: func(idx int) (ui.ImageSource, bool, string) {
			cur := ctrl.imageAt(idx)
			st.lastImage = cur
			src, loading := a.resolveLightboxSource(cur)
			return src, loading, cur.Title
		},
		FallbackView: func(loading bool, title string) {
			ui.Box().Style(s.Padding(24, 32), theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Float))
			})).Children(func() {
				ui.Text(func() string {
					if loading {
						return locales.CommonLoading()
					}
					return locales.LightboxLoadFailed(title)
				}).Style(s.FontSize(13), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
			})
		},
		OnFitScaleChanged: func(fit float32) {
			if math.Abs(float64(fit-ctrl.fitScaleSig.Peek())) > 0.005 {
				ctrl.fitScaleSig.Set(fit)
			}
		},
		OnRequestClose:   win.CloseImageLightbox,
		OnSetScale:       ctrl.setScale,
		OnPanDelta:       ctrl.panBy,
		OnResetTransform: ctrl.resetTransform,
		OnStepIndex:      ctrl.stepIndex,
		OnCloseComplete: func() {
			// 同帧先恢复源缩略图可见性，避免回飞落地瞬间出现 1 帧白闪。
			st.syncOwnedSource(c, false)
		},
		AnimatingSig: animSig,
		SlidingSig:   slidingSig,
		LastSource:   &st.lastSource,
		LastRest:     &st.lastRest,
		Labels: lightbox.Labels{
			DialogLabel: func() string {
				return locales.LightboxLabel(ctrl.imageAt(ctrl.idxSig.Get()).Title)
			},
		},
		RenderChrome: func(zoomIn, zoomOut func()) {
			a.buildLightboxBars(ctrl, zoomIn, zoomOut)
		},
	})
}

type lightboxModalCtrl struct {
	v                          *view
	c                          *ui.Context
	r                          ui.Reader[theme.Palette]
	st                         *lightboxMotionState
	winSize                    ui.Reader[ui.Size]
	curLB                      func() *state.ImageLightboxState
	isReduced, watchReduced    func() bool
	animSig, slidingSig        *ui.Signal[bool]
	idxSig                     *ui.Signal[int]
	scaleSig, offXSig, offYSig *ui.Signal[float32]
	fitScaleSig                *ui.Signal[float32]
	transformedSig, copiedSig  *ui.Signal[bool]
	cancelCopied               func()
}

func (ctrl *lightboxModalCtrl) syncSignalsFromLB(lb *state.ImageLightboxState) {
	if lb == nil {
		return
	}
	sc := lb.Scale
	if sc <= 0 {
		sc = 1
	}
	ctrl.st.lastScale, ctrl.st.lastOffX, ctrl.st.lastOffY = sc, lb.OffsetX, lb.OffsetY
	ctrl.scaleSig.Set(sc)
	ctrl.offXSig.Set(lb.OffsetX)
	ctrl.offYSig.Set(lb.OffsetY)
	ctrl.transformedSig.Set(lightbox.IsTransformed(sc, lb.OffsetX, lb.OffsetY))
}

func (ctrl *lightboxModalCtrl) panBy(dx, dy float32) {
	lb := ui.Untrack(ctrl.curLB)
	if lb == nil {
		return
	}
	lb.OffsetX += dx
	lb.OffsetY += dy
	ctrl.syncSignalsFromLB(lb)
}

func (ctrl *lightboxModalCtrl) scheduleCopiedReset(d time.Duration) {
	cancelTimer(&ctrl.cancelCopied)
	if d <= 0 {
		ctrl.copiedSig.Set(false)
		return
	}
	ctrl.cancelCopied = ctrl.c.After(d, func() {
		ctrl.cancelCopied = nil
		ctrl.copiedSig.Set(false)
	})
}

func (ctrl *lightboxModalCtrl) markCopied() {
	if lb := ui.Untrack(ctrl.curLB); lb != nil {
		lb.CopiedUntil = ctrl.c.Now().Add(1500 * time.Millisecond)
	}
	ctrl.copiedSig.Set(true)
	ctrl.scheduleCopiedReset(1500 * time.Millisecond)
}
