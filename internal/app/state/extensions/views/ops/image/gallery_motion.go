// gallery_motion.go 实现画廊详情层与全屏灯箱的共享元素 FLIP 飞行状态机、遮罩淡变、
// 控件延迟微浮、图块可见矩形重测、虚拟卸载淡出降级以及 deps.Flight 宿主联动调用。
package image

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/molecules/overlay/lightbox"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	galleryFlightDuration      = 300 * time.Millisecond
	galleryBackdropDuration    = theme.DialogEnterDuration
	galleryChromeDelay         = 70 * time.Millisecond
	galleryChromeEnterDuration = theme.DialogEnterDuration
	galleryChromeExitDuration  = theme.DialogExitDuration
	galleryFallbackEnterDur    = 200 * time.Millisecond
	galleryFallbackExitDur     = 160 * time.Millisecond
	galleryFallbackEnterScale  = float32(0.92)
	galleryFallbackExitScale   = float32(0.96)
	galleryFlightEpsilon       = float32(0.001)
)

type galleryFlightPhase uint8

const (
	flightPhaseIdle galleryFlightPhase = iota
	flightPhaseOpening
	flightPhaseSettled
	flightPhaseClosing
)

type galleryFlightRect struct {
	Rect   ui.Rect
	Radius float32
}

func (r galleryFlightRect) valid() bool { return r.Rect.W > 0 && r.Rect.H > 0 }

func (r galleryFlightRect) toPose(opacity float32) motion.FlightPose {
	return motion.FlightPose{
		Rect:    motion.FlightRect{X: r.Rect.X, Y: r.Rect.Y, W: r.Rect.W, H: r.Rect.H},
		Radius:  r.Radius,
		Opacity: opacity,
	}
}

func poseToFlightRect(p motion.FlightPose) galleryFlightRect {
	return galleryFlightRect{
		Rect:   ui.Rect{X: p.Rect.X, Y: p.Rect.Y, W: p.Rect.W, H: p.Rect.H},
		Radius: p.Radius,
	}
}

func scaleFlightRect(r galleryFlightRect, scale float32) galleryFlightRect {
	w, h := r.Rect.W*scale, r.Rect.H*scale
	return galleryFlightRect{
		Rect: ui.Rect{
			X: r.Rect.X + (r.Rect.W-w)/2,
			Y: r.Rect.Y + (r.Rect.H-h)/2,
			W: w,
			H: h,
		},
		Radius: r.Radius * scale,
	}
}

type galleryFlightTrack struct {
	Phase        galleryFlightPhase
	From         galleryFlightRect
	To           galleryFlightRect
	StartAt      time.Time
	StartPending bool
	Duration     time.Duration
	FadeOnly     bool
}

func (t *galleryFlightTrack) startOpen(now time.Time, from galleryFlightRect, reduced bool) {
	if reduced {
		*t = galleryFlightTrack{Phase: flightPhaseSettled, From: from, StartAt: now}
		return
	}
	fadeOnly := !from.valid()
	dur := galleryFlightDuration
	if fadeOnly {
		dur = galleryFallbackEnterDur
	}
	*t = galleryFlightTrack{
		Phase:        flightPhaseOpening,
		From:         from,
		StartAt:      now,
		StartPending: true,
		Duration:     dur,
		FadeOnly:     fadeOnly,
	}
}

func (t *galleryFlightTrack) startClose(now time.Time, current, target galleryFlightRect, reduced bool) {
	if reduced || !current.valid() {
		*t = galleryFlightTrack{}
		return
	}
	fadeOnly := !target.valid()
	dur := galleryFlightDuration
	if fadeOnly {
		dur = galleryFallbackExitDur
	}
	*t = galleryFlightTrack{
		Phase:    flightPhaseClosing,
		From:     current,
		To:       target,
		StartAt:  now,
		Duration: dur,
		FadeOnly: fadeOnly,
	}
}

func (t *galleryFlightTrack) setTarget(rect ui.Rect, radius float32) {
	if rect.W > 0 && rect.H > 0 {
		t.To = galleryFlightRect{Rect: rect, Radius: radius}
	}
}

func (t *galleryFlightTrack) elapsed(now time.Time) time.Duration {
	if t == nil || t.Duration <= 0 {
		return 0
	}
	if t.StartPending && now.After(t.StartAt) {
		t.StartAt = now
		t.StartPending = false
	}
	if !now.After(t.StartAt) {
		return 0
	}
	return now.Sub(t.StartAt)
}

func clamp01(v float32) float32 { return min(float32(1), max(float32(0), v)) }

func (t *galleryFlightTrack) sample(now time.Time) (k float32, moving bool) {
	if t == nil || (t.Phase != flightPhaseOpening && t.Phase != flightPhaseClosing) || t.Duration <= 0 {
		return 1, false
	}
	elapsed := t.elapsed(now)
	if elapsed <= 0 {
		return 0, true
	}
	if elapsed >= t.Duration {
		return 1, false
	}
	u := float32(elapsed.Seconds() / t.Duration.Seconds())
	ease := theme.EasePlumeOut
	if t.FadeOnly && t.Phase == flightPhaseClosing {
		ease = theme.EasePlumeIn
	}
	return clamp01(ease(u)), true
}

func (t *galleryFlightTrack) sampleVisual(now time.Time) (cur galleryFlightRect, alpha float32, moving, ok bool) {
	if t == nil || (t.Phase != flightPhaseOpening && t.Phase != flightPhaseClosing) {
		return galleryFlightRect{}, 0, false, false
	}
	k, mov := t.sample(now)
	if t.Phase == flightPhaseOpening {
		if !t.To.valid() {
			return galleryFlightRect{}, 0, mov, false
		}
		fromPose := t.From.toPose(1)
		if t.FadeOnly {
			fromPose = scaleFlightRect(t.To, galleryFallbackEnterScale).toPose(0)
		}
		pose := motion.InterpolateFlightPose(fromPose, t.To.toPose(1), k)
		return poseToFlightRect(pose), pose.Opacity, mov, true
	}
	if !t.From.valid() {
		return galleryFlightRect{}, 0, mov, false
	}
	toPose := t.To.toPose(1)
	if t.FadeOnly {
		toPose = scaleFlightRect(t.From, galleryFallbackExitScale).toPose(0)
	}
	pose := motion.InterpolateFlightPose(t.From.toPose(1), toPose, k)
	return poseToFlightRect(pose), pose.Opacity, mov, true
}

func (t *galleryFlightTrack) backdropAlpha(now time.Time) (float32, bool) {
	if t == nil || t.Phase == flightPhaseIdle {
		return 0, false
	}
	if t.Phase == flightPhaseSettled {
		return 1, false
	}
	opening := t.Phase == flightPhaseOpening
	elapsed := t.elapsed(now)
	if elapsed <= 0 {
		if opening {
			return 0, true
		}
		return 1, true
	}
	if elapsed >= galleryBackdropDuration {
		if opening {
			return 1, false
		}
		return 0, false
	}
	k := clamp01(theme.EasePlumeOut(float32(elapsed.Seconds() / galleryBackdropDuration.Seconds())))
	if opening {
		return k, true
	}
	return 1 - k, true
}

func (t *galleryFlightTrack) chromeState(now time.Time) (alpha, offsetY float32, moving bool) {
	if t == nil || t.Phase == flightPhaseIdle {
		return 0, 0, false
	}
	if t.Phase == flightPhaseSettled {
		return 1, 0, false
	}
	elapsed := t.elapsed(now)
	if t.Phase == flightPhaseOpening {
		if elapsed <= galleryChromeDelay {
			return 0, 6, true
		}
		if rel := elapsed - galleryChromeDelay; rel < galleryChromeEnterDuration {
			k := clamp01(theme.EasePlumeOut(float32(rel.Seconds() / galleryChromeEnterDuration.Seconds())))
			return k, 6 * (1 - k), true
		}
		return 1, 0, false
	}
	if elapsed <= 0 {
		return 1, 0, true
	}
	if elapsed >= galleryChromeExitDuration {
		return 0, 0, false
	}
	k := clamp01(theme.EasePlumeOut(float32(elapsed.Seconds() / galleryChromeExitDuration.Seconds())))
	return 1 - k, 0, true
}

type galleryDetailMotion struct {
	track        galleryFlightTrack
	flightItemID string
	flightMedia  string
	openSent     bool
	stageRect    ui.Rect
	albumBounds  ui.Rect
	tileBounds   map[string]ui.Rect
	tileEls      map[string]ui.Element
	closingItem  pluginapi.MediaGalleryItem
	hasClosing   bool
}

func (m *galleryDetailMotion) reset() {
	m.track = galleryFlightTrack{}
	m.flightItemID = ""
	m.flightMedia = ""
	m.openSent = false
	m.stageRect = ui.Rect{}
	m.closingItem = pluginapi.MediaGalleryItem{}
	m.hasClosing = false
}

func (m *galleryDetailMotion) settleOpen() {
	m.reset()
	m.track.Phase = flightPhaseSettled
}

func (m *galleryDetailMotion) beginTileFrame() {
	if m.tileBounds == nil {
		m.tileBounds = map[string]ui.Rect{}
	} else {
		clear(m.tileBounds)
	}
	if m.tileEls == nil {
		m.tileEls = map[string]ui.Element{}
	} else {
		clear(m.tileEls)
	}
}

func (m *galleryDetailMotion) registerTileElement(itemID string, el ui.Element) {
	if itemID == "" {
		return
	}
	if m.tileEls == nil {
		m.tileEls = map[string]ui.Element{}
	}
	m.tileEls[itemID] = el
}

func (m *galleryDetailMotion) recordTileBounds(itemID string, rect ui.Rect) {
	if itemID == "" || rect.W <= 0 || rect.H <= 0 {
		return
	}
	if m.tileBounds == nil {
		m.tileBounds = map[string]ui.Rect{}
	}
	m.tileBounds[itemID] = rect
}

// measureVisibleTileRect 在关闭详情时重新测量目标图块实时矩形；若图块已被虚拟卸载或滚出视口则返回空矩形，触发淡出降级。
func (m *galleryDetailMotion) measureVisibleTileRect(itemID string, radius float32) galleryFlightRect {
	if itemID == "" {
		return galleryFlightRect{}
	}
	var rect ui.Rect
	if el, ok := m.tileEls[itemID]; ok && el.Valid() {
		rect = el.Bounds()
	}
	if rect.W <= 0 || rect.H <= 0 {
		rect = m.tileBounds[itemID]
	}
	if rect.W <= 0 || rect.H <= 0 {
		return galleryFlightRect{}
	}
	if ab := m.albumBounds; ab.W > 0 && ab.H > 0 {
		if rect.X+rect.W <= ab.X || rect.X >= ab.X+ab.W || rect.Y+rect.H <= ab.Y || rect.Y >= ab.Y+ab.H {
			return galleryFlightRect{}
		}
	}
	return galleryFlightRect{Rect: rect, Radius: radius}
}

func (m *galleryDetailMotion) hidesTile(itemID string) bool {
	if itemID == "" || m.flightItemID != itemID || m.track.FadeOnly {
		return false
	}
	return m.track.Phase == flightPhaseOpening || m.track.Phase == flightPhaseClosing
}

func (m *galleryDetailMotion) flyingOpen() bool { return m.track.Phase == flightPhaseOpening }

func (m *galleryDetailMotion) closingActive() bool {
	return m.hasClosing && m.track.Phase == flightPhaseClosing
}

func (m *galleryDetailMotion) currentStageBox(now time.Time, stageRadius float32) galleryFlightRect {
	if m.track.Phase == flightPhaseOpening {
		if cur, _, _, ok := m.track.sampleVisual(now); ok && cur.valid() {
			return cur
		}
	}
	if m.stageRect.W > 0 && m.stageRect.H > 0 {
		return galleryFlightRect{Rect: m.stageRect, Radius: stageRadius}
	}
	return galleryFlightRect{}
}

func (st *galleryState) mountMotionLoop(reducedFn func() bool) {
	loop := ui.OnFrame(func(f ui.Frame) bool {
		return st.stepGalleryMotion(f.Now, ui.Untrack(reducedFn))
	})
	st.motionLoop = loop
	if st.detailMotion.track.Phase == flightPhaseOpening || st.detailMotion.track.Phase == flightPhaseClosing {
		loop.Start()
	}
	ui.OnCleanup(func() {
		loop.Stop()
		if st.motionLoop == loop {
			st.motionLoop = nil
		}
	})
}

func (st *galleryState) stepGalleryMotion(now time.Time, reduced bool) bool {
	if reduced {
		if st.openItemID != "" {
			st.detailMotion.settleOpen()
		} else {
			st.detailMotion.reset()
		}
		setSignalIfChanged(st.closingDetailSig, false)
		bumpRev(st.motionRevSig)
		return false
	}
	_, trackMoving := st.detailMotion.track.sample(now)
	_, _, chromeMoving := st.detailMotion.track.chromeState(now)
	_, backMoving := st.detailMotion.track.backdropAlpha(now)
	if !trackMoving {
		if st.detailMotion.track.Phase == flightPhaseOpening {
			st.detailMotion.track.Phase = flightPhaseSettled
			st.detailMotion.flightItemID = ""
			st.detailMotion.flightMedia = ""
		} else if st.detailMotion.track.Phase == flightPhaseClosing {
			st.detailMotion.reset()
			setSignalIfChanged(st.closingDetailSig, false)
			bumpRev(st.motionRevSig)
			return false
		}
	}
	bumpRev(st.motionRevSig)
	return trackMoving || chromeMoving || backMoving
}

func (st *galleryState) openDetailSettled(itemID string) {
	wasClosed := st.openItemID == ""
	st.setOpenItemID(itemID)
	st.clearDetailTransient()
	st.detailMotion.hasClosing = false
	st.detailMotion.closingItem = pluginapi.MediaGalleryItem{}
	st.detailMotion.flightItemID = ""
	st.detailMotion.flightMedia = ""
	st.detailMotion.openSent = false
	setSignalIfChanged(st.closingDetailSig, false)
	if st.openItemID != "" {
		st.detailMotion.track = galleryFlightTrack{Phase: flightPhaseSettled}
		st.loadDetail(st.openItemID)
	}
	bumpRev(st.motionRevSig)
	if wasClosed && st.openItemID != "" {
		st.pendingDetailBack = true
		if st.detailBackEl.Valid() {
			st.detailBackEl.Focus()
			st.pendingDetailBack = false
		}
	}
}

func (st *galleryState) openDetailFromTile(item pluginapi.MediaGalleryItem, tileRect ui.Rect, tileRadius float32, now time.Time, reduced bool) {
	wasClosed := st.openItemID == ""
	st.setOpenItemID(item.ID)
	st.clearDetailTransient()
	st.detailMotion.hasClosing = false
	st.detailMotion.closingItem = pluginapi.MediaGalleryItem{}
	st.detailMotion.stageRect = ui.Rect{}
	st.detailMotion.openSent = false
	setSignalIfChanged(st.closingDetailSig, false)
	if st.openItemID != "" {
		st.loadDetail(st.openItemID)
	}
	if wasClosed && st.openItemID != "" {
		st.pendingDetailBack = true
		if st.detailBackEl.Valid() {
			st.detailBackEl.Focus()
			st.pendingDetailBack = false
		}
		st.detailMotion.flightItemID = item.ID
		st.detailMotion.flightMedia = item.MediaRef
		st.detailMotion.track.startOpen(now, galleryFlightRect{Rect: tileRect, Radius: tileRadius}, reduced)
		if !reduced && st.motionLoop != nil {
			st.motionLoop.Start()
		}
	} else {
		st.detailMotion.track = galleryFlightTrack{Phase: flightPhaseSettled}
		st.detailMotion.flightItemID = ""
		st.detailMotion.flightMedia = ""
	}
	bumpRev(st.motionRevSig)
}

func (st *galleryState) notifyDetailOpenFlight(item pluginapi.MediaGalleryItem, stageRect ui.Rect) {
	if st.detailMotion.openSent || stageRect.W <= 0 || stageRect.H <= 0 {
		return
	}
	st.detailMotion.openSent = true
	if st.deps.Flight != nil && st.detailMotion.track.From.valid() {
		st.deps.Flight("detail:"+item.ID, item.MediaRef, st.detailMotion.track.From.Rect, stageRect, true)
	}
}

func (st *galleryState) closeDetailImmediate() {
	if st.lb.openSig.Peek() {
		st.closeLightboxImmediate()
	}
	st.setOpenItemID("")
	st.setEditDraft("")
	setSignalIfChanged(st.editFocusedSig, false)
	st.pendingDetailBack = false
	st.detailMotion.reset()
	setSignalIfChanged(st.closingDetailSig, false)
	st.clearDetailTransient()
	bumpRev(st.motionRevSig)
}

func (st *galleryState) closeDetailAnimated(item pluginapi.MediaGalleryItem, now time.Time, tileRadius, stageRadius float32, reduced bool) {
	current := st.detailMotion.currentStageBox(now, stageRadius)
	var target galleryFlightRect
	if isDrawnItem(item) {
		target = st.detailMotion.measureVisibleTileRect(item.ID, tileRadius)
	}
	if st.deps.Flight != nil && current.valid() {
		st.deps.Flight("detail:"+item.ID, item.MediaRef, current.Rect, target.Rect, false)
	}
	st.closeDetailImmediate()
	if reduced || !current.valid() {
		return
	}
	st.detailMotion.closingItem = item
	st.detailMotion.hasClosing = true
	st.detailMotion.flightItemID = item.ID
	st.detailMotion.flightMedia = item.MediaRef
	st.detailMotion.track.startClose(now, current, target, false)
	setSignalIfChanged(st.closingDetailSig, true)
	if st.motionLoop != nil {
		st.motionLoop.Start()
	}
	bumpRev(st.motionRevSig)
}

func (st *galleryState) paintGalleryBackdrop(painter *ui.Painter, rect ui.Rect, shellCol s.Color) {
	alpha, moving := st.detailMotion.track.backdropAlpha(painter.Now())
	if moving {
		painter.AnimationFrame()
	}
	if alpha > galleryFlightEpsilon {
		painter.Fill(rect, shellCol.Alpha(alpha), 0)
	}
}

func (st *galleryState) buildGalleryFlightLayer(item pluginapi.MediaGalleryItem) {
	ui.Show(func() bool {
		_ = st.motionRevSig.Get()
		ph := st.detailMotion.track.Phase
		return ph == flightPhaseOpening || ph == flightPhaseClosing
	}, func() {
		ui.DynamicOn(func() *ui.Bitmap { return st.flightBitmap(item) }, func(bmp *ui.Bitmap) {
			if bmp == nil {
				return
			}
			ui.Box().Key("gallery-detail-flight").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
			).IgnoreInput(true).Draw(func(painter *ui.Painter, _ ui.Rect) {
				cur, alpha, moving, ok := st.detailMotion.track.sampleVisual(painter.Now())
				if moving {
					painter.AnimationFrame()
				}
				if ok && alpha > galleryFlightEpsilon {
					lightbox.PaintPoseImage(painter, bmp, cur.toPose(clamp01(alpha)))
				}
			})
		})
	})
}

func (st *galleryState) bitmapState(ref string, maxSide int) (*ui.Bitmap, bool) {
	if st.deps.Bitmap == nil || strings.TrimSpace(ref) == "" {
		return nil, false
	}
	return st.deps.Bitmap(ref, maxSide)
}

func (st *galleryState) thumbBitmap(ref string, maxSide int) *ui.Bitmap {
	bmp, _ := st.bitmapState(ref, maxSide)
	return bmp
}

func (st *galleryState) fullBitmap(ref string) *ui.Bitmap {
	bmp, _ := st.bitmapState(ref, 0)
	return bmp
}

func (st *galleryState) flightBitmap(item pluginapi.MediaGalleryItem) *ui.Bitmap {
	if full := st.fullBitmap(item.MediaRef); full != nil {
		return full
	}
	return st.thumbBitmap(firstNonEmpty(item.ThumbRef, item.MediaRef), galleryTileThumb)
}

func (st *galleryState) galleryChromeAttr() s.Attr {
	return s.Dynamic(func() s.Attr {
		_ = st.motionRevSig.Get()
		alpha, offsetY, _ := st.detailMotion.track.chromeState(st.now())
		return s.Of(s.Opacity(max(float32(0), alpha)), s.Y(offsetY))
	})
}

func (st *galleryState) canHandleDetailNav(leaving bool) bool {
	return !leaving && !st.editFocusedSig.Get() && !st.lb.openSig.Get()
}

func (st *galleryState) canHandleDetailNavNow(leaving bool) bool {
	if leaving || st.editFocusedSig.Peek() || st.lb.openSig.Peek() {
		return false
	}
	return !(st.editEl.Valid() && ui.Untrack(st.editEl.Focused))
}

func galleryLightboxChromeSpec(reduced bool) motion.Spec {
	if reduced {
		return motion.Spec{
			Transition: ui.Transition{
				Animation:    ui.Animation{Duration: -1},
				Opacity:      true,
				Pose:         true,
				ExitDuration: -1,
			},
		}
	}
	return motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: motion.DurationLightboxBackdrop, Ease: motion.EaseOut},
			Opacity:      true,
			Pose:         true,
			ExitDuration: motion.DurationLightboxBackdrop,
			ExitEase:     motion.SatinBack,
		},
		Enter:    s.Opacity(0),
		Exit:     s.Opacity(0),
		HasEnter: true,
		HasExit:  true,
	}
}
