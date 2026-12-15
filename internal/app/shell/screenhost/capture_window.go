// capture_window.go 实现无状态原生全屏交互式选区/选窗/取色/标注采集覆盖窗（screen.capture/interactive）。
package screenhost

import (
	"context"
	"image"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/platform/screencap"
	"plume/internal/plugin/runtime/capext"
	eng "plume/internal/ui/engines/annotate"
	"plume/internal/ui/tokens/theme"
)

type capturePhase uint8

const (
	phasePick capturePhase = iota
	phaseAnnotate
)

type selDragKind uint8

const (
	selDragNone selDragKind = iota
	selDragCreate
	selDragMove
	selDragResize
)

type captureOutcome struct {
	action   string
	png      []byte
	width    int
	height   int
	bounds   *capext.ScreenRect
	colorHex string
	err      error
}

type captureSession struct {
	ownerPlugin   string
	res           *screencap.CaptureResult
	fullBmp       *ui.Bitmap
	phase         capturePhase
	showLoupe     bool
	allowAnnotate bool
	allowPin      bool
	allowSave     bool

	hoverX       float32
	hoverY       float32
	hasHover     bool
	loupeCopied  bool
	animateEnter bool
	revealed     atomic.Bool
	phaseSig     *ui.Signal[capturePhase]
	uiRev        *ui.Signal[uint64]
	revealedSig  *ui.Signal[bool]

	dragging     bool
	dragKind     selDragKind
	dragHandle   SelHandle
	dragStartX   float32
	dragStartY   float32
	dragStartWin ui.Point
	dragOrig     ui.Rect
	dragAccumX   float32
	dragAccumY   float32
	selection    image.Rectangle

	croppedImg *image.NRGBA
	croppedBmp *ui.Bitmap
	doc        *eng.Document
	canvas     eng.CanvasState
	toolbar    toolbarPlacementState

	doneOnce sync.Once
	doneCh   chan captureOutcome
}

func (sess *captureSession) initSignals() {
	if sess == nil {
		return
	}
	if sess.phaseSig == nil {
		sess.phaseSig = ui.NewSignal(sess.phase)
	}
	if sess.uiRev == nil {
		sess.uiRev = ui.NewSignal[uint64](0)
	}
	if sess.revealedSig == nil {
		sess.revealedSig = ui.NewSignal(sess.revealed.Load())
	}
}

func (sess *captureSession) setPhase(ph capturePhase) {
	if sess == nil {
		return
	}
	sess.phase = ph
	if sess.phaseSig != nil {
		sess.phaseSig.Set(ph)
	}
}

func (sess *captureSession) watchUI() uint64 {
	if sess == nil || sess.uiRev == nil {
		return 0
	}
	return sess.uiRev.Get()
}

func (sess *captureSession) bump() {
	if sess != nil && sess.uiRev != nil {
		sess.uiRev.Set(sess.uiRev.Peek() + 1)
	}
}

func (sess *captureSession) resolve(out captureOutcome) {
	if sess == nil {
		return
	}
	sess.doneOnce.Do(func() {
		sess.doneCh <- out
	})
}

func optBoolDefault(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

// CaptureInteractive 启动一次无状态全屏交互式选区/取色/标注采集，用户确认或取消后返回 media:// 与区域坐标。
func (s *Service) CaptureInteractive(ctx context.Context, pluginID string, req capext.CaptureInteractiveRequest) (capext.CaptureInteractiveResult, error) {
	if s == nil {
		return capext.CaptureInteractiveResult{}, pluginapi.NewError(pluginapi.CodeProcessExited, "screenhost unavailable")
	}
	if !s.isPermissionAllowed() {
		return capext.CaptureInteractiveResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "screen recording permission not granted")
	}
	if !s.capturing.CompareAndSwap(false, true) {
		if ref := s.captureWin.Load(); ref != nil && ref.win != nil {
			s.postUI(func() { ref.win.Focus() })
		}
		if cur := s.activeCapture.Load(); cur != nil && cur.ownerPlugin == pluginID {
			return capext.CaptureInteractiveResult{Action: "cancel"}, nil
		}
		return capext.CaptureInteractiveResult{}, pluginapi.NewError(pluginapi.CodeBusy, "interactive screen capture already in progress")
	}

	capCtx, capCancel := context.WithTimeout(ctx, 15*time.Second)
	captureFn := s.cfg.CaptureScreenFn
	if captureFn == nil {
		captureFn = screencap.CaptureScreen
	}
	res, err := captureFn(capCtx)
	capCancel()
	if err != nil || res == nil || res.Image == nil {
		s.capturing.Store(false)
		if err != nil {
			return capext.CaptureInteractiveResult{}, err
		}
		return capext.CaptureInteractiveResult{}, os.ErrInvalid
	}

	sess := &captureSession{
		ownerPlugin:   pluginID,
		res:           res,
		fullBmp:       ui.NewBitmap(res.Image),
		phase:         phasePick,
		showLoupe:     optBoolDefault(req.ShowLoupe, true),
		allowAnnotate: optBoolDefault(req.AllowAnnotate, true),
		allowPin:      optBoolDefault(req.AllowPin, true),
		allowSave:     optBoolDefault(req.AllowSave, true),
		animateEnter:  true,
		doneCh:        make(chan captureOutcome, 1),
	}
	sess.initSignals()
	s.postUI(func() { s.openCaptureOverlayWindow(sess) })

	var out captureOutcome
	select {
	case out = <-sess.doneCh:
	case <-ctx.Done():
		s.postUI(func() {
			if s.activeCapture.Load() == sess {
				s.closeCaptureWindow(captureOutcome{action: "cancel"})
			}
		})
		return capext.CaptureInteractiveResult{}, ctx.Err()
	case <-s.lifeContext().Done():
		s.postUI(func() {
			if s.activeCapture.Load() == sess {
				s.closeCaptureWindow(captureOutcome{action: "cancel"})
			}
		})
		return capext.CaptureInteractiveResult{Action: "cancel"}, nil
	}

	if out.err != nil {
		return capext.CaptureInteractiveResult{}, out.err
	}
	if out.action == "" || out.action == "cancel" {
		return capext.CaptureInteractiveResult{Action: "cancel"}, nil
	}
	if out.action == "color" {
		return capext.CaptureInteractiveResult{
			Action:       "color",
			ColorHex:     out.colorHex,
			GestureToken: s.issueGesture(pluginID, "capture:color"),
		}, nil
	}
	if len(out.png) == 0 {
		return capext.CaptureInteractiveResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "captured image is empty")
	}
	if s.cfg.SaveMedia == nil {
		return capext.CaptureInteractiveResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "media store unavailable")
	}
	mediaRef, err := s.cfg.SaveMedia(ctx, "image/png", out.png)
	if err != nil {
		return capext.CaptureInteractiveResult{}, err
	}
	return capext.CaptureInteractiveResult{
		Action:       out.action,
		MediaRef:     mediaRef,
		Width:        out.width,
		Height:       out.height,
		Bounds:       out.bounds,
		GestureToken: s.issueGesture(pluginID, "capture:"+out.action),
	}, nil
}

func (s *Service) openCaptureOverlayWindow(sess *captureSession) {
	if sess == nil || sess.res == nil || sess.res.Image == nil {
		s.capturing.Store(false)
		sess.resolve(captureOutcome{action: "cancel"})
		return
	}
	bounds := sess.res.Bounds
	if bounds.Empty() {
		bounds = sess.res.Image.Bounds()
	}
	seedInitialHover(sess, sess.res, bounds)
	winW := max(320, bounds.Dx())
	winH := max(240, bounds.Dy())
	pos := mygo.Point{X: bounds.Min.X, Y: bounds.Min.Y}
	opts := mygo.WindowOptions{
		Title:         "Plume Screen Capture",
		X:             pos.X,
		Y:             pos.Y,
		Position:      &pos,
		Width:         winW,
		Height:        winH,
		Hidden:        true,
		Frameless:     true,
		Transparent:   true,
		Panel:         true,
		AlwaysOnTop:   true,
		DisableResize: true,
		DisableMove:   true,
		DisableShadow: true,
		SkipTaskbar:   true,
		Content: ui.View(func() {
			if s.cfg.UsePointerCursor != nil {
				theme.BindPointerCursor(ui.NewMemo(s.cfg.UsePointerCursor))
			}
			s.buildCaptureOverlayView(sess)
		}),
	}
	s.activeCapture.Store(sess)

	win := s.cfg.WindowFactory(opts)
	if win == nil {
		s.activeCapture.CompareAndSwap(sess, nil)
		s.capturing.Store(false)
		sess.resolve(captureOutcome{action: "cancel"})
		return
	}
	ref := &windowHandleRef{win: win}
	s.captureWin.Store(ref)
	win.OnClosed(func() {
		if s.captureWin.CompareAndSwap(ref, nil) {
			s.activeCapture.CompareAndSwap(sess, nil)
		}
		s.capturing.Store(false)
		sess.resolve(captureOutcome{action: "cancel"})
	})
	if co, ok := win.(interface{ ConfigureOverlay(string) }); ok {
		co.ConfigureOverlay(opts.Title)
	}
	targetBounds := mygo.Rectangle{X: bounds.Min.X, Y: bounds.Min.Y, Width: winW, Height: winH}
	if sb, ok := win.(interface{ SetBounds(mygo.Rectangle) }); ok {
		sb.SetBounds(targetBounds)
	} else if sp, ok := win.(interface{ SetPosition(int, int) }); ok {
		sp.SetPosition(bounds.Min.X, bounds.Min.Y)
	}
	s.scheduleWindowReveal(win, func() bool {
		return s.activeCapture.Load() == sess
	}, func() {
		sess.revealed.Store(true)
		if sess.revealedSig != nil {
			sess.revealedSig.Set(true)
		}
		sess.bump()
		if sh, ok := win.(interface{ Show() }); ok {
			sh.Show()
		}
		win.Focus()
		if gb, ok := win.(interface{ Bounds() mygo.Rectangle }); ok {
			if sb, ok := win.(interface{ SetBounds(mygo.Rectangle) }); ok {
				if overlayBoundsOff(gb.Bounds(), targetBounds) {
					sb.SetBounds(targetBounds)
				}
			}
		}
	})
}

func (s *Service) closeCaptureWindow(out captureOutcome) {
	sess := s.activeCapture.Swap(nil)
	old := s.captureWin.Swap(nil)
	s.capturing.Store(false)
	if sess != nil {
		sess.resolve(out)
	}
	if old != nil && old.win != nil {
		old.win.Close()
	}
}

func (s *Service) completeCaptureAction(sess *captureSession, action string) {
	raw, composed, err := exportSessionPNG(sess)
	if err != nil {
		s.closeCaptureWindow(captureOutcome{err: err})
		return
	}
	w, h := 0, 0
	if composed != nil {
		w, h = composed.Bounds().Dx(), composed.Bounds().Dy()
	}
	at := computeSelectionLogicalBounds(sess, w, h)
	s.closeCaptureWindow(captureOutcome{
		action: action,
		png:    raw,
		width:  w,
		height: h,
		bounds: &capext.ScreenRect{X: at.X, Y: at.Y, W: at.Width, H: at.Height},
	})
}
