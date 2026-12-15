// card_actions.go 实现对话流生图卡片的控制器、卸载清理守卫、media_gallery.action 动作派发、
// 批注血缘回写、受控另存为/访达定位以及窗口隔离的 L2 多图全屏灯箱状态与飞行集成。
package image

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay/lightbox"
	"plume/internal/ui/tokens/theme"
)

type cardController struct {
	c         *ui.Context
	r         ui.Reader[theme.Palette]
	v         pluginsurface.View
	deps      Deps
	cardKey   string
	reducedOf func() bool
	disposed  bool

	stateSig     *ui.Signal[*cardState]
	actionErrSig *ui.Signal[string]
	flashRevSig  *ui.Signal[uint64]

	flashActive  bool
	flashStartAt time.Time
	flashUntil   time.Time
	needScroll   bool

	// 多图灯箱状态（归属当前卡片所在窗口 ui.Context，独立副窗绝不串弹主窗）。
	lbOpenSig        *ui.Signal[bool]
	lbIdxSig         *ui.Signal[int]
	lbScaleSig       *ui.Signal[float32]
	lbOffXSig        *ui.Signal[float32]
	lbOffYSig        *ui.Signal[float32]
	lbFitScaleSig    *ui.Signal[float32]
	lbTransformedSig *ui.Signal[bool]
	lbAnimSig        *ui.Signal[bool]
	lbSlideSig       *ui.Signal[bool]
	lbCopiedSig      *ui.Signal[bool]
	lbRevSig         *ui.Signal[uint64]
	lbFlight         lightbox.FlightController
	lbSlide          lightbox.SlideTrack
	lbLastSrc        ui.ImageSource
	lbLastRest       ui.Rect
	lbOpenRect       ui.Rect
	lbOpenSent       bool
	lbHiddenRef      *ui.Signal[string]
	cancelLBCopy     func()
	tileEls          map[int]ui.Element
}

func newCardController(
	c *ui.Context,
	r ui.Reader[theme.Palette],
	v pluginsurface.View,
	deps Deps,
	initState cardState,
) *cardController {
	st := initState
	return &cardController{
		c:                c,
		r:                r,
		v:                v,
		deps:             deps,
		cardKey:          buildCardRootKey(v, st),
		reducedOf:        theme.ReducedOf(r),
		stateSig:         ui.NewSignal(&st),
		actionErrSig:     ui.NewSignal(""),
		flashRevSig:      ui.NewSignal[uint64](0),
		lbOpenSig:        ui.NewSignal(false),
		lbIdxSig:         ui.NewSignal(0),
		lbScaleSig:       ui.NewSignal[float32](1),
		lbOffXSig:        ui.NewSignal[float32](0),
		lbOffYSig:        ui.NewSignal[float32](0),
		lbFitScaleSig:    ui.NewSignal[float32](1),
		lbTransformedSig: ui.NewSignal(false),
		lbAnimSig:        ui.NewSignal(false),
		lbSlideSig:       ui.NewSignal(false),
		lbCopiedSig:      ui.NewSignal(false),
		lbRevSig:         ui.NewSignal[uint64](0),
		lbHiddenRef:      ui.NewSignal(""),
		tileEls:          make(map[int]ui.Element),
	}
}

func (ctrl *cardController) dispose() {
	ctrl.disposed = true
	ctrl.cancelCopyTimer()
	ctrl.syncLightboxOwner("")
}

func (ctrl *cardController) syncLightboxOwner(mediaRef string) {
	if ctrl != nil && ctrl.deps.SetLightboxOwned != nil {
		ctrl.deps.SetLightboxOwned(strings.TrimSpace(mediaRef))
	}
}

func (ctrl *cardController) cancelCopyTimer() {
	if ctrl.cancelLBCopy != nil {
		ctrl.cancelLBCopy()
		ctrl.cancelLBCopy = nil
	}
}

func (ctrl *cardController) requireActiveShot(shot cardShot, checkSafe bool) bool {
	if ctrl.disposed {
		return false
	}
	st := ctrl.stateSig.Peek()
	if st.sessionDeleted || !shot.ValidMedia || (checkSafe && !pluginapi.IsSafeMediaRef(shot.MediaRef)) {
		ctrl.setActionError(cardPeekMessages(ctrl.c).ImgGenLoadFailed())
		return false
	}
	return true
}

func (ctrl *cardController) applyResult(resp pluginapi.MediaGalleryActionResponse) bool {
	if ctrl.disposed {
		return false
	}
	if !resp.OK {
		msg := strings.TrimSpace(resp.Message)
		if msg == "" {
			msg = cardPeekMessages(ctrl.c).ImgGenFailedTitle()
		}
		ctrl.setActionError(msg)
		return false
	}
	if ctrl.deps.ApplyResult == nil {
		ctrl.clearActionError()
		return true
	}
	if _, err := ctrl.deps.ApplyResult(resp); err != nil {
		ctrl.setActionError(err.Error())
		return false
	}
	ctrl.clearActionError()
	return true
}

func (ctrl *cardController) callGalleryAction(
	itemID, actionID string,
	params map[string]string,
	onOK func(*pluginapi.MediaGalleryActionResponse) bool,
	onErr func(error),
) {
	rawArgs, err := json.Marshal(pluginapi.MediaGalleryActionRequest{
		ItemID:   itemID,
		ActionID: actionID,
		Params:   params,
	})
	if err != nil {
		ctrl.setActionError(err.Error())
		return
	}
	ctrl.v.Call(pluginapi.MediaGalleryRPCAction, rawArgs, func(raw json.RawMessage, callErr error) {
		if ctrl.disposed {
			return
		}
		if callErr != nil {
			if onErr != nil {
				onErr(callErr)
				return
			}
			ctrl.setActionError(callErr.Error())
			return
		}
		var resp pluginapi.MediaGalleryActionResponse
		if len(raw) > 0 {
			if decErr := json.Unmarshal(raw, &resp); decErr != nil {
				if onErr != nil {
					onErr(decErr)
					return
				}
				ctrl.setActionError(decErr.Error())
				return
			}
		} else {
			resp.OK = true
		}
		if resp.OK && onOK != nil {
			if !onOK(&resp) {
				return
			}
		}
		if !resp.OK && onErr != nil {
			onErr(nil)
			return
		}
		ctrl.applyResult(resp)
	})
}

func (ctrl *cardController) buildActionParams(shot cardShot, extraParams map[string]string) map[string]string {
	st := ctrl.stateSig.Peek()
	params := make(map[string]string, len(extraParams)+2)
	for k, val := range extraParams {
		if strings.TrimSpace(val) != "" {
			params[k] = val
		}
	}
	if shot.MediaRef != "" {
		params["mediaRef"] = shot.MediaRef
	}
	if sid := cardFirstNonEmpty(shot.SessionID, st.sessionID); sid != "" {
		params["sessionId"] = sid
	}
	return params
}

// dispatchAction 经 media_gallery.action 与 deps.ApplyResult 执行卡片图片动作（复制/附加等）。
func (ctrl *cardController) dispatchAction(shot cardShot, actionID string, extraParams map[string]string) {
	ctrl.dispatchActionWithApplied(shot, actionID, extraParams, nil)
}

func (ctrl *cardController) dispatchActionWithApplied(
	shot cardShot,
	actionID string,
	extraParams map[string]string,
	onApplied func(),
) {
	if !ctrl.requireActiveShot(shot, false) {
		return
	}
	if ctrl.v.Call == nil {
		if ctrl.applyOfflineFallbackAction(shot, actionID) && onApplied != nil {
			onApplied()
		}
		return
	}
	params := ctrl.buildActionParams(shot, extraParams)
	ctrl.callGalleryAction(shot.ID, actionID, params, func(resp *pluginapi.MediaGalleryActionResponse) bool {
		if ctrl.applyResult(*resp) && onApplied != nil {
			onApplied()
		}
		return false
	}, nil)
}

func (ctrl *cardController) applyOfflineFallbackAction(shot cardShot, actionID string) bool {
	switch actionID {
	case cardActionCopy:
		return ctrl.applyResult(pluginapi.MediaGalleryActionResponse{
			OK:           true,
			CopyMediaRef: shot.MediaRef,
		})
	case cardActionAttach:
		return ctrl.applyResult(pluginapi.MediaGalleryActionResponse{
			OK:              true,
			AttachMediaRefs: []string{shot.MediaRef},
			OpenSessionID:   shot.SessionID,
		})
	case cardActionDownload:
		return ctrl.applyResult(pluginapi.MediaGalleryActionResponse{
			OK:           true,
			SelectItemID: shot.ID,
		})
	default:
		ctrl.setActionError(cardPeekMessages(ctrl.c).ImgGenFailedTitle())
		return false
	}
}

// downloadShot 先经后端 media_gallery.action(download) 校验合法性与授权，通过后再调用 deps.SaveMedia 真实另存为。
func (ctrl *cardController) downloadShot(shot cardShot) {
	if !ctrl.requireActiveShot(shot, true) {
		return
	}
	saveNow := func() bool {
		if ctrl.deps.SaveMedia == nil {
			return true
		}
		if err := ctrl.deps.SaveMedia(shot.MediaRef); err != nil {
			ctrl.setActionError(err.Error())
			return false
		}
		return true
	}
	if ctrl.v.Call == nil {
		if ctrl.deps.SaveMedia != nil {
			if saveNow() {
				ctrl.clearActionError()
			}
			return
		}
		ctrl.applyOfflineFallbackAction(shot, cardActionDownload)
		return
	}
	params := ctrl.buildActionParams(shot, nil)
	ctrl.callGalleryAction(shot.ID, cardActionDownload, params, func(_ *pluginapi.MediaGalleryActionResponse) bool {
		return saveNow()
	}, nil)
}

// revealShot 经 deps.RevealMedia 在系统文件管理器中定位当前受授权图片。
func (ctrl *cardController) revealShot(shot cardShot) {
	if !ctrl.requireActiveShot(shot, true) {
		return
	}
	if ctrl.deps.RevealMedia == nil {
		ctrl.setActionError(cardPeekMessages(ctrl.c).ImgGenLoadFailed())
		return
	}
	if err := ctrl.deps.RevealMedia(shot.MediaRef); err != nil {
		ctrl.setActionError(err.Error())
		return
	}
	ctrl.clearActionError()
}

// openShotInTab 对齐 c9e681b7「在新标签页中打开」：有手势令牌时先请求文件预览标签，不可用时回退灯箱预览。
func (ctrl *cardController) openShotInTab(idx int, shot cardShot, originRect ui.Rect, originRadius float32) {
	if !ctrl.requireActiveShot(shot, false) {
		return
	}
	if ctrl.v.Call != nil && ctrl.v.Gesture != nil {
		if tok, err := ctrl.v.Gesture("openPanel", "file_preview"); err == nil && strings.TrimSpace(tok) != "" {
			params := ctrl.buildActionParams(shot, map[string]string{"gestureToken": strings.TrimSpace(tok)})
			ctrl.callGalleryAction(shot.ID, cardActionOpenInTab, params, nil, func(_ error) {
				if !ctrl.disposed {
					ctrl.openLightboxAt(idx, originRect, originRadius)
				}
			})
			return
		}
	}
	ctrl.openLightboxAt(idx, originRect, originRadius)
}

// triggerAnnotate 经 deps.Annotate 打开宿主批注浮层；保存回调返回安全派生 media:// 后先登记谱系再附加回来源会话。
// 若宿主未接线 Annotate 回调，则对齐 c9e681b7 安全降级为将原图附加到来源会话输入框。
func (ctrl *cardController) triggerAnnotate(shot cardShot) {
	if !ctrl.requireActiveShot(shot, false) {
		return
	}
	if ctrl.deps.Annotate == nil {
		ctrl.dispatchAction(shot, cardActionAttach, nil)
		return
	}
	targetShot := shot
	ctrl.deps.Annotate(targetShot.MediaRef, func(derivedRef string) {
		if ctrl.disposed {
			return
		}
		cleanRef := strings.TrimSpace(derivedRef)
		if !pluginapi.IsSafeMediaRef(cleanRef) {
			ctrl.setActionError(cardPeekMessages(ctrl.c).ImgGenLoadFailed())
			return
		}
		sid := cardFirstNonEmpty(targetShot.SessionID, ctrl.stateSig.Peek().sessionID)
		if ctrl.v.Call == nil {
			ctrl.applyResult(pluginapi.MediaGalleryActionResponse{
				OK:              true,
				AttachMediaRefs: []string{cleanRef},
				OpenSessionID:   sid,
			})
			return
		}
		ctrl.callGalleryAction(targetShot.ID, cardActionRecordAnnotation, map[string]string{
			"mediaRef":        cleanRef,
			"parentMediaRef":  targetShot.MediaRef,
			"sessionId":       sid,
			"attachToSession": "true",
		}, func(resp *pluginapi.MediaGalleryActionResponse) bool {
			// 确保标注派生图与来源会话 ID 随 ApplyResult 一并附回输入框（保护已有草稿）。
			if len(resp.AttachMediaRefs) == 0 {
				resp.AttachMediaRefs = []string{cleanRef}
			}
			if resp.OpenSessionID == "" && sid != "" {
				resp.OpenSessionID = sid
			}
			return true
		}, nil)
	})
}

func (ctrl *cardController) syncLightboxTransform() {
	if ctrl.disposed {
		return
	}
	ctrl.lbTransformedSig.Set(lightbox.IsTransformed(ctrl.lbScaleSig.Peek(), ctrl.lbOffXSig.Peek(), ctrl.lbOffYSig.Peek()))
}

func (ctrl *cardController) resetLightboxTransform() {
	if ctrl.disposed {
		return
	}
	ctrl.lbScaleSig.Set(1)
	ctrl.lbOffXSig.Set(0)
	ctrl.lbOffYSig.Set(0)
	ctrl.lbTransformedSig.Set(false)
}

func (ctrl *cardController) markLightboxCopied() {
	if ctrl.disposed {
		return
	}
	ctrl.lbCopiedSig.Set(true)
	ctrl.cancelCopyTimer()
	if ctrl.c != nil {
		ctrl.cancelLBCopy = ctrl.c.After(1500*time.Millisecond, func() {
			ctrl.cancelLBCopy = nil
			if !ctrl.disposed {
				ctrl.lbCopiedSig.Set(false)
			}
		})
	}
}

func (ctrl *cardController) openLightboxAt(idx int, originRect ui.Rect, originRadius float32) {
	if ctrl.disposed {
		return
	}
	st := ctrl.stateSig.Peek()
	if st.sessionDeleted || len(st.shots) == 0 {
		return
	}
	if idx < 0 || idx >= len(st.shots) {
		idx = 0
	}
	sh := st.shots[idx]
	if !sh.ValidMedia {
		ctrl.setActionError(cardPeekMessages(ctrl.c).ImgGenLoadFailed())
		return
	}
	ctrl.cancelCopyTimer()
	ctrl.lbCopiedSig.Set(false)
	ctrl.lbIdxSig.Set(idx)
	ctrl.lbFitScaleSig.Set(1)
	ctrl.resetLightboxTransform()
	ctrl.lbSlide.Reset()
	ctrl.lbSlideSig.Set(false)
	ctrl.lbLastRest = ui.Rect{}
	ctrl.lbOpenRect = originRect
	ctrl.lbOpenSent = false
	ctrl.lbHiddenRef.Set(sh.MediaRef)
	ctrl.syncLightboxOwner(sh.MediaRef)
	origin := lightbox.OriginFromRect(originRect, ui.Rect{}, originRadius)
	ctrl.lbFlight.StartOpen(ctrl.c.Now(), origin, ui.Untrack(ctrl.reducedOf))
	ctrl.lbAnimSig.Set(ctrl.lbFlight.Animating())
	ctrl.lbOpenSig.Set(true)
	ctrl.lbRevSig.Set(ctrl.lbRevSig.Peek() + 1)
}

func (ctrl *cardController) closeLightbox() {
	if ctrl.disposed || !ctrl.lbOpenSig.Peek() {
		return
	}
	ctrl.cancelCopyTimer()
	ctrl.lbCopiedSig.Set(false)
	ctrl.lbOpenSent = false
	idx := ctrl.lbIdxSig.Peek()
	var targetRect ui.Rect
	var mediaRef, shotID string
	st := ctrl.stateSig.Peek()
	if idx >= 0 && idx < len(st.shots) {
		mediaRef = st.shots[idx].MediaRef
		shotID = st.shots[idx].ID
	}
	if el, ok := ctrl.tileEls[idx]; ok && el.Valid() {
		targetRect = el.Bounds()
	}
	if ctrl.deps.Flight != nil && mediaRef != "" {
		ctrl.deps.Flight(ctrl.cardKey+"-flight-"+shotID, mediaRef, ctrl.lbLastRest, targetRect, false)
	}
	targetOrigin := lightbox.OriginFromRect(targetRect, ui.Rect{}, ctrl.r.Peek().RCard)
	ctrl.lbOpenSig.Set(false)
	ctrl.lbFlight.StartClose(
		ctrl.c.Now(), ctrl.lbLastRest, ctrl.r.Peek().RCard,
		ctrl.lbScaleSig.Peek(), ctrl.lbOffXSig.Peek(), ctrl.lbOffYSig.Peek(),
		targetOrigin, ui.Untrack(ctrl.reducedOf),
	)
	ctrl.lbAnimSig.Set(ctrl.lbFlight.Animating())
	if !ctrl.lbFlight.Animating() {
		ctrl.lbHiddenRef.Set("")
		ctrl.syncLightboxOwner("")
	}
}

func (ctrl *cardController) stepLightbox(delta int) {
	if ctrl.disposed {
		return
	}
	st := ctrl.stateSig.Peek()
	n := len(st.shots)
	if n < 2 || delta == 0 {
		return
	}
	next := (ctrl.lbIdxSig.Peek() + delta + n) % n
	now, rCard := ctrl.c.Now(), ctrl.r.Peek().RCard
	partingRect := ctrl.lbSlide.PartingRectAt(now, ctrl.lbLastRest, rCard, ctrl.lbScaleSig.Peek(), ctrl.lbOffXSig.Peek(), ctrl.lbOffYSig.Peek())
	ctrl.lbSlide.Start(now, delta, ctrl.c.Size().Peek().Width, ctrl.lbLastSrc, partingRect, rCard, ui.Untrack(ctrl.reducedOf))
	ctrl.lbFlight.Settle()
	ctrl.lbAnimSig.Set(false)
	ctrl.lbLastRest = ui.Rect{}
	ctrl.lbSlideSig.Set(ctrl.lbSlide.Active)
	ctrl.lbIdxSig.Set(next)
	ctrl.resetLightboxTransform()
	ctrl.lbHiddenRef.Set(st.shots[next].MediaRef)
	ctrl.syncLightboxOwner(st.shots[next].MediaRef)
}

func (ctrl *cardController) setLightboxScale(next float32) {
	if ctrl.disposed || math.IsNaN(float64(next)) || math.IsInf(float64(next), 0) {
		return
	}
	if ctrl.lbSlide.Active {
		ctrl.lbSlide.Reset()
		ctrl.lbSlideSig.Set(false)
	}
	clamped := min(cardLBMaxScale, max(cardLBMinScale, next))
	ctrl.lbScaleSig.Set(clamped)
	if clamped <= 1.01 {
		ctrl.lbOffXSig.Set(0)
		ctrl.lbOffYSig.Set(0)
	}
	ctrl.syncLightboxTransform()
}

func (ctrl *cardController) buildCardLightbox() {
	lightbox.View(lightbox.ViewSpec{
		Key:     ctrl.cardKey + "-lb",
		Flight:  &ctrl.lbFlight,
		Slide:   &ctrl.lbSlide,
		Open:    ctrl.lbOpenSig.Get,
		Reduced: ctrl.reducedOf,
		Index:   ctrl.lbIdxSig.Get,
		Count:   func() int { return len(ctrl.stateSig.Get().shots) },
		Scale:   ctrl.lbScaleSig.Get,
		OffsetX: ctrl.lbOffXSig.Get,
		OffsetY: ctrl.lbOffYSig.Get,
		RenderRevision: func() [2]uint64 {
			return [2]uint64{ctrl.stateSig.Get().rev, ctrl.lbRevSig.Get()}
		},
		ResolveSource: func(idx int) (ui.ImageSource, bool, string) {
			st := ctrl.stateSig.Peek()
			if idx < 0 || idx >= len(st.shots) {
				return nil, false, ""
			}
			sh := st.shots[idx]
			title := cardShotTitle(sh)
			if !sh.ValidMedia || ctrl.deps.Bitmap == nil {
				return nil, false, title
			}
			fullBmp, fullLoading := ctrl.deps.Bitmap(sh.MediaRef, 0)
			if fullBmp != nil {
				return fullBmp, false, title
			}
			thumbBmp, thumbLoading := ctrl.deps.Bitmap(sh.MediaRef, 800)
			if thumbBmp != nil {
				return thumbBmp, false, title
			}
			return nil, fullLoading || thumbLoading, title
		},
		FallbackView: func(loading bool, title string) {
			ui.Box().Style(s.Padding(24, 32), theme.StyleOf(ctrl.r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Float))
			})).Children(func() {
				ui.Text(func() string {
					lm := cardLiveMessages(ctrl.c)
					if loading {
						return lm.CommonLoading()
					}
					return lm.LightboxLoadFailed(title)
				}).Style(
					s.FontSize(theme.FontControl),
					s.TextColor(theme.ColorOf(ctrl.r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
			})
		},
		OnRestRectUpdated: func(rest ui.Rect) {
			if ctrl.disposed || ctrl.lbOpenSent || !ctrl.lbOpenSig.Peek() || rest.W <= 0 || rest.H <= 0 {
				return
			}
			ctrl.lbOpenSent = true
			if ctrl.deps.Flight == nil {
				return
			}
			st := ctrl.stateSig.Peek()
			idx := ctrl.lbIdxSig.Peek()
			if idx >= 0 && idx < len(st.shots) {
				sh := st.shots[idx]
				ctrl.deps.Flight(ctrl.cardKey+"-flight-"+sh.ID, sh.MediaRef, ctrl.lbOpenRect, rest, true)
			}
		},
		OnFitScaleChanged: func(fit float32) {
			if !ctrl.disposed && math.Abs(float64(fit-ctrl.lbFitScaleSig.Peek())) > 0.005 {
				ctrl.lbFitScaleSig.Set(fit)
			}
		},
		OnRequestClose: ctrl.closeLightbox,
		OnSetScale:     ctrl.setLightboxScale,
		OnPanDelta: func(dx, dy float32) {
			if ctrl.disposed {
				return
			}
			ctrl.lbOffXSig.Set(ctrl.lbOffXSig.Peek() + dx)
			ctrl.lbOffYSig.Set(ctrl.lbOffYSig.Peek() + dy)
			ctrl.syncLightboxTransform()
		},
		OnResetTransform: ctrl.resetLightboxTransform,
		OnStepIndex:      ctrl.stepLightbox,
		OnCloseComplete: func() {
			if !ctrl.disposed {
				ctrl.lbHiddenRef.Set("")
			}
			ctrl.syncLightboxOwner("")
		},
		AnimatingSig: ctrl.lbAnimSig,
		SlidingSig:   ctrl.lbSlideSig,
		LastSource:   &ctrl.lbLastSrc,
		LastRest:     &ctrl.lbLastRest,
		Labels: lightbox.Labels{
			DialogLabel: func() string {
				st := ctrl.stateSig.Get()
				idx := ctrl.lbIdxSig.Get()
				title := ""
				if idx >= 0 && idx < len(st.shots) {
					title = cardShotTitle(st.shots[idx])
				}
				return cardLiveMessages(ctrl.c).LightboxLabel(title)
			},
		},
		RenderChrome: ctrl.buildLightboxChrome,
	})
}
