// gallery_motion.go 管理生图卡片与画廊页面的 MyGo 1.0 响应式信号、状态同步以及
// 画廊详情页打开/关闭 FLIP 图片飞行动画、遮罩淡变、控件延迟微浮与图块矩形追踪。
package image

import (
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/tokens/theme"
)

func liveMessages(c *ui.Context, fallback locales.Messages) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return fallback
}

func peekMessages(c *ui.Context, fallback locales.Messages) locales.Messages {
	if c != nil {
		return locales.In(ui.Untrack(c.Locale))
	}
	return fallback
}

func (p *Plugin) reduceMotionFn(r ui.Reader[theme.Palette]) func() bool {
	themeReduced := theme.ReducedOf(r)
	return func() bool {
		return (p != nil && p.app != nil && p.app.ReduceMotion()) || themeReduced()
	}
}

func (p *Plugin) canHandleDetailNav(leaving bool) bool {
	if leaving {
		return false
	}
	if p.editFocusedSig != nil && p.editFocusedSig.Get() {
		return false
	}
	if p.app != nil {
		_ = p.app.Signals.Watch(kit.DomainOverlays)
		_ = p.app.Signals.Watch(kit.DomainSettings)
		mainWin := p.app.MainWindow()
		if mainWin.Lightbox.Active != nil || p.app.Settings.SettingsOpen || mainWin.CmdK.Open {
			return false
		}
	}
	if p.shellHost.HasAnnotateOpen != nil && p.shellHost.HasAnnotateOpen() {
		return false
	}
	return true
}

func (p *Plugin) canHandleDetailNavNow(leaving bool) bool {
	if leaving {
		return false
	}
	if p.editFocusedSig != nil && p.editFocusedSig.Peek() {
		return false
	}
	if p.editEl.Valid() && ui.Untrack(p.editEl.Focused) {
		return false
	}
	if p.app != nil {
		mainWin := p.app.MainWindow()
		if mainWin.Lightbox.Active != nil || p.app.Settings.SettingsOpen || mainWin.CmdK.Open {
			return false
		}
	}
	if p.shellHost.HasAnnotateOpen != nil && p.shellHost.HasAnnotateOpen() {
		return false
	}
	return true
}

type galleryDetailMotion struct {
	track        anim.ImageFlightTrack
	flightMedia  string
	stageRect    ui.Rect
	albumBounds  ui.Rect
	tileBounds   map[string]ui.Rect
	closingEntry domain.GalleryEntry
	hasClosing   bool
}

func (m *galleryDetailMotion) reset() {
	m.track.Reset()
	m.flightMedia = ""
	m.stageRect = ui.Rect{}
	m.closingEntry = domain.GalleryEntry{}
	m.hasClosing = false
}

func (m *galleryDetailMotion) settleOpen() {
	m.reset()
	m.track.Phase = anim.ImageFlightSettled
}

func (m *galleryDetailMotion) beginTileFrame() {
	if m.tileBounds == nil {
		m.tileBounds = map[string]ui.Rect{}
		return
	}
	clear(m.tileBounds)
}

func (m *galleryDetailMotion) recordTileBounds(media string, rect ui.Rect) {
	if media == "" || rect.W <= 0 || rect.H <= 0 {
		return
	}
	if m.tileBounds == nil {
		m.tileBounds = map[string]ui.Rect{}
	}
	m.tileBounds[media] = rect
}

func (m *galleryDetailMotion) visibleTileRect(media string, radius float32) anim.ImageFlightRect {
	if media == "" || len(m.tileBounds) == 0 {
		return anim.ImageFlightRect{}
	}
	r, ok := m.tileBounds[media]
	if !ok || r.W <= 0 || r.H <= 0 {
		return anim.ImageFlightRect{}
	}
	if ab := m.albumBounds; ab.W > 0 && ab.H > 0 {
		if r.X+r.W <= ab.X || r.X >= ab.X+ab.W || r.Y+r.H <= ab.Y || r.Y >= ab.Y+ab.H {
			return anim.ImageFlightRect{}
		}
	}
	return anim.ImageFlightRect{Rect: r, Radius: radius}
}

func (m *galleryDetailMotion) hidesTile(media string) bool {
	if media == "" || m.flightMedia != media || m.track.FadeOnly {
		return false
	}
	return m.track.Phase == anim.ImageFlightOpening || m.track.Phase == anim.ImageFlightClosing
}

func (m *galleryDetailMotion) flyingOpen() bool { return m.track.Phase == anim.ImageFlightOpening }
func (m *galleryDetailMotion) closingActive() bool {
	return m.hasClosing && m.track.Phase == anim.ImageFlightClosing
}

func (m *galleryDetailMotion) currentStageBox(now time.Time, stageRadius float32) anim.ImageFlightRect {
	if m.track.Phase == anim.ImageFlightOpening {
		if cur, _, _, ok := m.track.SampleVisual(now); ok && cur.Valid() {
			return cur
		}
	}
	if m.stageRect.W > 0 && m.stageRect.H > 0 {
		return anim.ImageFlightRect{Rect: m.stageRect, Radius: stageRadius}
	}
	return anim.ImageFlightRect{}
}

func (p *Plugin) mountGalleryMotionLoop() {
	loop := ui.OnFrame(func(f ui.Frame) bool {
		return p.stepGalleryMotion(f.Now)
	})
	p.motionLoop = loop
	if p.detailMotion.track.Phase == anim.ImageFlightOpening || p.detailMotion.track.Phase == anim.ImageFlightClosing {
		loop.Start()
	}
	ui.OnCleanup(func() {
		loop.Stop()
		if p.motionLoop == loop {
			p.motionLoop = nil
		}
	})
}

func (p *Plugin) stepGalleryMotion(now time.Time) bool {
	if p.reduceMotion() {
		if p.openMedia != "" {
			p.detailMotion.settleOpen()
		} else {
			p.detailMotion.reset()
		}
		p.setClosingDetail(false)
		p.bumpMotion()
		return false
	}
	_, trackMoving, _ := p.detailMotion.track.Sample(now)
	_, _, chromeMoving := p.detailMotion.track.GalleryChromeState(now)
	_, backMoving := p.detailMotion.track.BackdropAlpha(now, anim.GalleryBackdropDuration)
	if !trackMoving {
		if p.detailMotion.track.Phase == anim.ImageFlightOpening {
			p.detailMotion.track.Phase = anim.ImageFlightSettled
			p.detailMotion.flightMedia = ""
		} else if p.detailMotion.track.Phase == anim.ImageFlightClosing {
			p.detailMotion.reset()
			p.setClosingDetail(false)
			p.bumpMotion()
			return false
		}
	}
	p.bumpMotion()
	return trackMoving || chromeMoving || backMoving
}

func (p *Plugin) openGalleryMedia(mediaPath string) {
	wasClosed := p.openMedia == ""
	p.setOpenMedia(mediaPath)
	p.clearDetailTransient()
	p.detailMotion.hasClosing = false
	p.detailMotion.closingEntry = domain.GalleryEntry{}
	p.detailMotion.flightMedia = ""
	p.setClosingDetail(false)
	if p.openMedia != "" {
		p.detailMotion.track.Phase = anim.ImageFlightSettled
		p.detailMotion.track.StartPending = false
		p.detailMotion.track.Duration = 0
	}
	p.bumpMotion()
	if wasClosed && p.openMedia != "" {
		p.pendingDetailBack = true
		if p.detailBackEl.Valid() {
			p.detailBackEl.Focus()
			p.pendingDetailBack = false
		}
	}
}

func (p *Plugin) closeGalleryDetail() {
	p.setOpenMedia("")
	p.setEditDraft("")
	if p.editFocusedSig != nil && p.editFocusedSig.Peek() {
		p.editFocusedSig.Set(false)
	}
	p.pendingDetailBack = false
	p.detailMotion.reset()
	p.setClosingDetail(false)
	p.clearDetailTransient()
	p.bumpMotion()
}

// openGalleryMediaFrom 从相册网格点击某张图块打开详情层，并启动 300ms FLIP 飞行放大动画。
func (p *Plugin) openGalleryMediaFrom(mediaPath string, tileRect ui.Rect, tileRadius float32, now time.Time, reduced bool) {
	wasClosed := p.openMedia == ""
	p.setOpenMedia(mediaPath)
	p.clearDetailTransient()
	p.detailMotion.hasClosing = false
	p.detailMotion.closingEntry = domain.GalleryEntry{}
	p.detailMotion.stageRect = ui.Rect{}
	p.setClosingDetail(false)
	if wasClosed && p.openMedia != "" {
		p.pendingDetailBack = true
		if p.detailBackEl.Valid() {
			p.detailBackEl.Focus()
			p.pendingDetailBack = false
		}
		p.detailMotion.flightMedia = p.openMedia
		p.detailMotion.track.StartOpen(now, anim.ImageFlightRect{Rect: tileRect, Radius: tileRadius},
			anim.GalleryFlightDuration, anim.ImageFlightFallbackEnterDuration, reduced)
		if !reduced && p.motionLoop != nil {
			p.motionLoop.Start()
		}
	} else {
		p.detailMotion.track.Settle()
		p.detailMotion.flightMedia = ""
	}
	p.bumpMotion()
}

// closeGalleryDetailAnimated 关闭画廊详情层：立即清空逻辑状态与输入拦截，同时播放图片飞回缩略图与底色淡出动画。
func (p *Plugin) closeGalleryDetailAnimated(entry domain.GalleryEntry, now time.Time, tileRadius, stageRadius float32, reduced bool) {
	current := p.detailMotion.currentStageBox(now, stageRadius)
	var target anim.ImageFlightRect
	if entry.IsDrawn() {
		target = p.detailMotion.visibleTileRect(entry.Record.MediaPath, tileRadius)
	}
	p.closeGalleryDetail()
	if reduced || !current.Valid() {
		return
	}
	p.detailMotion.closingEntry = entry
	p.detailMotion.hasClosing = true
	p.detailMotion.flightMedia = entry.Record.MediaPath
	p.detailMotion.track.StartClose(now, current, target,
		anim.GalleryFlightDuration, anim.ImageFlightFallbackExitDuration, false)
	p.setClosingDetail(true)
	if p.motionLoop != nil {
		p.motionLoop.Start()
	}
	p.bumpMotion()
}

// openGalleryLightboxFrom 从画廊详情页大图舞台打开全屏灯箱，并携带舞台矩形与圆角用于 260ms 飞行放大。
func (p *Plugin) openGalleryLightboxFrom(entry domain.GalleryEntry, originRect ui.Rect, originRadius float32) {
	if p.app == nil || strings.TrimSpace(entry.Record.MediaPath) == "" {
		return
	}
	if originRect.W <= 0 || originRect.H <= 0 {
		originRect = p.detailMotion.stageRect
	}
	title := ""
	if entry.IsDrawn() {
		title = strings.TrimSpace(entry.Record.Prompt)
	}
	if title == "" {
		title = filepath.Base(entry.Record.MediaPath)
	}
	p.app.OpenImageLightbox([]state.LightboxImage{{
		Title: title, Path: entry.Record.MediaPath, FromBubble: true,
		OriginRect: originRect, OriginRadius: originRadius, OnAttach: p.setMarkedImage,
	}}, 0)
}

func (p *Plugin) galleryFlightBitmap(mediaPath string) *ui.Bitmap {
	if full, _ := p.fullBitmapState(mediaPath); full != nil {
		return full
	}
	thumb, _ := p.thumbBitmapState(mediaPath, galleryTileThumb)
	return thumb
}

func (p *Plugin) paintGalleryBackdrop(painter *ui.Painter, r ui.Rect, pal theme.Palette) {
	alpha, moving := p.detailMotion.track.BackdropAlpha(painter.Now(), anim.GalleryBackdropDuration)
	if moving {
		painter.AnimationFrame()
	}
	if alpha > 0.001 {
		painter.Fill(r, pal.Shell.Alpha(alpha), 0)
	}
}

func (p *Plugin) buildGalleryFlightLayer(mediaPath string) {
	ui.Show(func() bool {
		_ = p.motionRev.Get()
		ph := p.detailMotion.track.Phase
		return ph == anim.ImageFlightOpening || ph == anim.ImageFlightClosing
	}, func() {
		bmp := p.galleryFlightBitmap(mediaPath)
		if bmp == nil {
			return
		}
		ui.Box().Key("gallery-detail-flight").Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
		).IgnoreInput(true).Draw(func(painter *ui.Painter, _ ui.Rect) {
			cur, alpha, moving, ok := p.detailMotion.track.SampleVisual(painter.Now())
			if moving {
				painter.AnimationFrame()
			}
			if ok {
				anim.PaintFlightImage(painter, bmp, cur, alpha)
			}
		})
	})
}

func (p *Plugin) galleryChromeAttr() s.Attr {
	c := ui.Current()
	return s.Dynamic(func() s.Attr {
		_ = p.motionRev.Get()
		now := time.Now()
		if c != nil {
			now = c.Now()
		}
		alpha, offsetY, _ := p.detailMotion.track.GalleryChromeState(now)
		return s.Of(s.Opacity(max(float32(0), alpha)), s.Y(offsetY))
	})
}
