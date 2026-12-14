// state.go 承载交互网页预览视图的挂载级零锁控制器 surfaceController：
// 管理挂载生命周期、140ms 拖宽防抖、失焦与隐藏暂停恢复、手势输入观察与共享错态恢复条。
package preview

import (
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	resizeDebounce = 140 * time.Millisecond
	tweakDebounce  = 80 * time.Millisecond

	eventSurfaceUpdated = "web_surface.updated"
	eventSurfaceTweaks  = "web_surface.tweaks_updated"
	eventSurfaceCapture = "web_surface.captured"

	actionActivate        = "activate"
	actionDeactivate      = "deactivate"
	actionMoveToPanel     = "move_to_panel"
	actionReturnFromPanel = "return_from_panel"
	actionToggleTweaks    = "toggle_tweaks"
	actionCaptureCopy     = "capture_copy"
	actionReload          = "reload"
	actionClose           = "close"
)

type widthRenderState struct {
	effectiveW float32
	debouncing bool
}

// surfaceController 维护单个已挂载卡片或面板实例的纯主线程交互状态（零互斥锁）。
type surfaceController struct {
	view        pluginsurface.View
	deps        Deps
	ctx         *ui.Context
	r           ui.Reader[theme.Palette]
	viewKey     string
	isPanel     bool
	fixedSnapID string
	fallbackTtl string

	disposed    bool
	mountSeq    uint64
	stateGen    uint64
	viewportGen uint64

	lastState          pluginapi.WebSurfaceStateResponse
	activeInChat       bool
	pausedByBlur       bool
	blurDeactPending   bool
	returnedToChat     bool
	returnedSnapID     string
	busyAction         string
	lastErr            string
	lastErrUnavailable bool
	panelAutoActSnapID string

	// 旋钮参数本地编辑态与持久化信号（随挂载销毁，连续编辑零重建零失焦）。
	tweakSnapID       string
	tweakValues       map[string]any
	tweakDefaults     map[string]any
	tweakPending      map[string]any
	tweakFlushGen     uint64
	tweakSyncInFlight bool
	tweakTimerCancel  func()
	tweakBoolSigs     map[string]*ui.Signal[bool]
	tweakFloatSigs    map[string]*ui.Signal[float64]
	tweakTextSigs     map[string]*ui.Signal[string]

	// 140ms 拖宽防抖状态（仅在受控视口存活时生效；静帧与移入面板态即时提交最新宽度）。
	committedW       float32
	pendingW         float32
	widthDebouncing  bool
	widthTimerCancel func()

	revSig        *ui.Signal[uint64]
	tweakDirtySig *ui.Signal[bool]
	tweakBusySig  *ui.Signal[bool]
	widthSig      *ui.Signal[widthRenderState]
}

func newSurfaceController(
	v pluginsurface.View,
	deps Deps,
	viewKey string,
	isPanel bool,
	initialArt *pluginapi.PreviewArtifactView,
	fixedSnapID string,
	fallbackTitle string,
) *surfaceController {
	c := ui.Current()
	st := pluginapi.WebSurfaceStateResponse{Mode: "preview"}
	if initialArt != nil && strings.TrimSpace(initialArt.SnapshotID) != "" {
		st.ActiveID = strings.TrimSpace(initialArt.SnapshotID)
		st.Artifacts = []pluginapi.PreviewArtifactView{*initialArt}
	} else if fixedSnapID != "" {
		st.ActiveID = fixedSnapID
	}

	initW := readWidthUntracked(v, c)
	sc := &surfaceController{
		view:           v,
		deps:           deps,
		ctx:            c,
		r:              theme.Reader(),
		viewKey:        viewKey,
		isPanel:        isPanel,
		fixedSnapID:    strings.TrimSpace(fixedSnapID),
		fallbackTtl:    strings.TrimSpace(fallbackTitle),
		mountSeq:       v.MountSeq,
		lastState:      st,
		tweakValues:    map[string]any{},
		tweakDefaults:  map[string]any{},
		tweakPending:   map[string]any{},
		tweakBoolSigs:  map[string]*ui.Signal[bool]{},
		tweakFloatSigs: map[string]*ui.Signal[float64]{},
		tweakTextSigs:  map[string]*ui.Signal[string]{},
		committedW:     initW,
		pendingW:       initW,
		revSig:         ui.NewSignal[uint64](0),
		tweakDirtySig:  ui.NewSignal(false),
		tweakBusySig:   ui.NewSignal(false),
		widthSig:       ui.NewSignal(widthRenderState{effectiveW: initW}),
	}
	if initialArt != nil && initialArt.Tweak != nil {
		sc.captureTweakDefaults(initialArt.SnapshotID, initialArt.Tweak, false)
	}
	return sc
}

func (sc *surfaceController) bindLifecycle() {
	var unsub func()
	if sc.view.Subscribe != nil {
		unsub = sc.view.Subscribe(sc.handleEvent)
	}
	ui.OnCleanup(func() {
		sc.flushPendingTweaksOnCleanup()
		sc.disposed = true
		sc.cancelWidthTimer()
		sc.cancelTweakTimer()
		if unsub != nil {
			unsub()
		}
		clear(sc.tweakBoolSigs)
		clear(sc.tweakFloatSigs)
		clear(sc.tweakTextSigs)
	})

	// 监听容器宽度变化（跳过首帧同步回调）：活视口走 140ms 防抖，非活视口态即时贴合容器宽度。
	firstWidth := true
	ui.Watch(sc.readWidth, func(nextW, _ float32) {
		if firstWidth {
			firstWidth = false
			return
		}
		if sc.disposed {
			return
		}
		sc.onWidthChanged(nextW)
	})

	// 监听可见性与焦点态变化（跳过首帧同步回调）：失焦或隐藏立即暂停并同步 sync_mount，复焦/显态后恢复。
	firstVis := true
	ui.Watch(func() [2]bool {
		return [2]bool{sc.readVisible(), sc.readFocused()}
	}, func(cur, prev [2]bool) {
		if firstVis {
			firstVis = false
			return
		}
		if sc.disposed || cur == prev {
			return
		}
		sc.onVisibilityFocusChanged(cur[0], cur[1])
	})

	// 因为视图构建期内同步写信号会触发 OwnedWrites，所以首屏 sync_mount 与 state 拉取经 c.Post 派发。
	if sc.ctx != nil {
		sc.ctx.Post(func() {
			if sc.disposed {
				return
			}
			vis := sc.peekVisible()
			foc := sc.peekFocused()
			sc.postSyncMount(vis, vis && foc)
			sc.loadState()
		})
	}
}

func (sc *surfaceController) bump() {
	if sc.disposed {
		return
	}
	sc.revSig.Set(sc.revSig.Peek() + 1)
}

func (sc *surfaceController) readWidth() float32 {
	if sc.view.Width != nil {
		return sc.view.Width.Get()
	}
	if sc.ctx != nil {
		return sc.ctx.Size().Get().Width
	}
	return 0
}

func readWidthUntracked(v pluginsurface.View, c *ui.Context) float32 {
	if v.Width != nil {
		return ui.Untrack(v.Width.Get)
	}
	if c != nil {
		return ui.Untrack(func() float32 { return c.Size().Get().Width })
	}
	return 0
}

func (sc *surfaceController) peekWidth() float32 {
	return readWidthUntracked(sc.view, sc.ctx)
}

func (sc *surfaceController) peekHeight() float32 {
	if sc.view.Height != nil {
		return ui.Untrack(sc.view.Height.Get)
	}
	if sc.ctx != nil {
		return ui.Untrack(func() float32 { return sc.ctx.Size().Get().Height })
	}
	return 0
}

func (sc *surfaceController) readVisible() bool {
	vis := true
	if sc.view.Shown != nil {
		vis = sc.view.Shown.Get()
	}
	if sc.ctx != nil && sc.ctx.WindowHidden().Get() {
		vis = false
	}
	return vis
}

func (sc *surfaceController) peekVisible() bool {
	return ui.Untrack(sc.readVisible)
}

func (sc *surfaceController) readFocused() bool {
	// 订阅主窗激活态信号以响应失焦/复焦；若宿主注入了覆盖独立副窗的 deps.Focused，则以其结果为准。
	winActive := true
	if sc.ctx != nil {
		winActive = sc.ctx.WindowActive().Get()
	}
	if sc.deps.Focused != nil {
		return sc.deps.Focused()
	}
	return winActive
}

func (sc *surfaceController) peekFocused() bool {
	return ui.Untrack(sc.readFocused)
}

func (sc *surfaceController) activeArtifact() *pluginapi.PreviewArtifactView {
	if sc.fixedSnapID != "" {
		for i := range sc.lastState.Artifacts {
			if sc.lastState.Artifacts[i].SnapshotID == sc.fixedSnapID {
				return &sc.lastState.Artifacts[i]
			}
		}
		return nil
	}
	if len(sc.lastState.Artifacts) == 0 {
		return nil
	}
	if id := strings.TrimSpace(sc.lastState.ActiveID); id != "" {
		if idx := slices.IndexFunc(sc.lastState.Artifacts, func(a pluginapi.PreviewArtifactView) bool {
			return a.SnapshotID == id
		}); idx >= 0 {
			return &sc.lastState.Artifacts[idx]
		}
	}
	for i := len(sc.lastState.Artifacts) - 1; i >= 0; i-- {
		if sc.lastState.Artifacts[i].Published {
			return &sc.lastState.Artifacts[i]
		}
	}
	return &sc.lastState.Artifacts[len(sc.lastState.Artifacts)-1]
}

func (sc *surfaceController) currentSnapID() string {
	if sc.fixedSnapID != "" {
		return sc.fixedSnapID
	}
	if art := sc.activeArtifact(); art != nil {
		return art.SnapshotID
	}
	return strings.TrimSpace(sc.lastState.ActiveID)
}

func (sc *surfaceController) isMovedToPanel() bool {
	if sc.isPanel {
		return false
	}
	art := sc.activeArtifact()
	return art != nil && art.InPanel
}

func (sc *surfaceController) hasViewport() bool {
	if sc.deps.BuildViewport == nil {
		return false
	}
	if sc.deps.WebViewAvailable != nil && !sc.deps.WebViewAvailable() {
		return false
	}
	return true
}

func (sc *surfaceController) isViewportActiveNow() bool {
	snapID := sc.currentSnapID()
	if snapID == "" || !sc.hasViewport() {
		return false
	}
	if !sc.peekVisible() || sc.lastState.Blurred || !sc.peekFocused() {
		return false
	}
	if sc.isPanel {
		return !sc.returnedToChat && sc.activeArtifact() != nil
	}
	return sc.activeInChat && !sc.isMovedToPanel()
}

func (sc *surfaceController) maybeAutoActivatePanel() {
	if !sc.isPanel || sc.disposed || sc.returnedToChat || !sc.hasViewport() || sc.deps.HasLiveHandle == nil {
		return
	}
	vis := sc.peekVisible()
	foc := sc.peekFocused()
	if !vis || sc.lastState.Blurred || !foc {
		return
	}
	art := sc.activeArtifact()
	if art == nil || strings.TrimSpace(art.SnapshotID) == "" {
		return
	}
	snapID := strings.TrimSpace(art.SnapshotID)
	if sc.deps.HasLiveHandle(snapID) {
		sc.panelAutoActSnapID = ""
		return
	}
	if sc.panelAutoActSnapID == snapID || sc.busyAction == actionMoveToPanel {
		return
	}
	sc.panelAutoActSnapID = snapID
	sc.sendAction(actionMoveToPanel, snapID, nil, false)
}

func (sc *surfaceController) cancelWidthTimer() {
	if sc.widthTimerCancel != nil {
		sc.widthTimerCancel()
		sc.widthTimerCancel = nil
	}
}

func (sc *surfaceController) commitWidthImmediate(w float32) {
	sc.cancelWidthTimer()
	if w > 0 {
		sc.committedW = w
		sc.pendingW = w
	}
	sc.widthDebouncing = false
	sc.widthSig.Set(widthRenderState{effectiveW: sc.committedW, debouncing: false})
}

func (sc *surfaceController) onWidthChanged(nextW float32) {
	if nextW <= 0 {
		return
	}
	if !sc.isViewportActiveNow() {
		sc.commitWidthImmediate(nextW)
		return
	}
	if sc.committedW <= 0 || math.Abs(float64(nextW-sc.committedW)) < 1.0 {
		sc.commitWidthImmediate(nextW)
		return
	}
	sc.pendingW = nextW
	sc.widthDebouncing = true
	sc.widthSig.Set(widthRenderState{effectiveW: sc.committedW, debouncing: true})
	sc.cancelWidthTimer()
	if sc.ctx == nil {
		sc.commitWidthImmediate(nextW)
		return
	}
	sc.widthTimerCancel = sc.ctx.After(resizeDebounce, func() {
		if sc.disposed {
			return
		}
		sc.widthTimerCancel = nil
		sc.committedW = sc.pendingW
		sc.widthDebouncing = false
		sc.widthSig.Set(widthRenderState{effectiveW: sc.committedW, debouncing: false})
		vis := sc.peekVisible()
		foc := sc.peekFocused()
		sc.postSyncMount(vis, vis && foc)
	})
}

func (sc *surfaceController) onVisibilityFocusChanged(vis, foc bool) {
	sc.postSyncMount(vis, vis && foc)
	snapID := sc.currentSnapID()
	if !vis || !foc {
		sc.commitWidthImmediate(sc.peekWidth())
		if !sc.isPanel && sc.activeInChat && !sc.isMovedToPanel() && snapID != "" {
			sc.pausedByBlur = true
			sc.blurDeactPending = true
			sc.sendAction(actionDeactivate, snapID, nil, false)
		} else if sc.isPanel && sc.activeArtifact() != nil && !sc.returnedToChat {
			sc.pausedByBlur = true
		}
		sc.bump()
		return
	}

	// 恢复可见且获焦：卡片自动重新激活，面板刷新挂载并重建受控视口。
	if !sc.isPanel && sc.pausedByBlur && sc.activeInChat && !sc.isMovedToPanel() && snapID != "" {
		sc.pausedByBlur = false
		sc.blurDeactPending = false
		sc.sendAction(actionActivate, snapID, nil, false)
	} else if sc.isPanel && sc.pausedByBlur {
		sc.pausedByBlur = false
		sc.panelAutoActSnapID = ""
		sc.viewportGen++
		sc.loadState()
	} else if sc.isPanel {
		sc.panelAutoActSnapID = ""
		sc.maybeAutoActivatePanel()
	}
	sc.bump()
}

func (sc *surfaceController) clearError() {
	sc.lastErr = ""
	sc.lastErrUnavailable = false
}

func (sc *surfaceController) setErrorMessage(msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed != "" {
		sc.lastErr = trimmed
		sc.lastErrUnavailable = false
		return
	}
	sc.lastErr = ""
	sc.lastErrUnavailable = true
}

func (sc *surfaceController) recoverFromError() {
	sc.clearError()
	sc.bump()
	sc.loadState()
	if snapID := sc.currentSnapID(); snapID != "" && sc.isViewportActiveNow() {
		sc.sendAction(actionReload, snapID, nil, false)
	}
}

func (sc *surfaceController) toggleTweaks() {
	snapID := sc.currentSnapID()
	if snapID == "" {
		return
	}
	nextOpen := !sc.lastState.TweakOpen
	sc.lastState.TweakOpen = nextOpen
	sc.bump()
	openStr := "false"
	if nextOpen {
		openStr = "true"
	}
	sc.sendAction(actionToggleTweaks, snapID, map[string]string{"open": openStr}, false)
}

func (sc *surfaceController) observeLiveGesture(snapID string) func(ui.InputEvent) {
	return func(ev ui.InputEvent) {
		if sc.deps.MarkGesture != nil && isRealGestureEvent(ev) {
			sc.deps.MarkGesture(snapID)
		}
	}
}

type errorBarKey struct {
	msg         string
	unavailable bool
}

func (sc *surfaceController) buildErrorBar(keyPrefix string) {
	danger := theme.ColorOf(sc.r, func(cur theme.Palette) s.Color { return cur.Danger })
	errBg := theme.ColorOf(sc.r, func(cur theme.Palette) s.Color { return cur.Danger.Alpha(0.10) })

	ui.DynamicOn(func() errorBarKey {
		_ = sc.revSig.Get()
		return errorBarKey{msg: sc.lastErr, unavailable: sc.lastErrUnavailable}
	}, func(ek errorBarKey) {
		if ek.msg == "" && !ek.unavailable {
			return
		}
		textFn := func() string {
			if ek.msg != "" {
				return ek.msg
			}
			return locales.PreviewWebUnavailable()
		}
		ui.Row().Key(keyPrefix+"-err").Style(
			s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10),
			s.Align(s.Center), s.Gap(theme.Space8), s.Background(errBg),
		).Children(func() {
			ui.Text(textFn).Style(
				s.FontSize(theme.FontCaption), s.TextColor(danger),
				s.Grow(1), s.MinWidth(0),
			)
			action.Button(action.ButtonSpec{
				Key:     keyPrefix + "-err-retry",
				Label:   locales.CommonRetry,
				Icon:    icons.RefreshCw,
				Tone:    action.ToneOutline,
				Size:    action.SizeXS,
				OnClick: sc.recoverFromError,
			})
		})
	})
}

func cardChromeAttr(r ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
	})
}

func isRealGestureEvent(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputKeyDown:
		return true
	case ui.InputPointerUp:
		return !ev.Canceled
	default:
		return false
	}
}

func sanitizeKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func cloneAnyMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return map[string]any{}
	}
	return maps.Clone(src)
}
