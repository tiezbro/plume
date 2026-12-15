// webview_host.go 管理交互网页的沙箱 WebView 生命周期（mygo.NewEphemeralSession + Untrusted:true）：
// 离屏预检、单飞防并发 TOCTOU 句柄泄漏、静帧 CapturePage 缓存、点击激活、移入右侧面板停对话流与资源释放。
package preview

import (
	"context"
	"encoding/json"
	"maps"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/web/capture"
	"plume/internal/app/state"
	domain "plume/internal/plugin/builtin/web/preview"
)

const (
	previewCheckCaptureTimeout    = 3 * time.Second
	previewCheckWinCaptureTimeout = 2 * time.Second
)

// wvHandle 封装 *mygo.WebView 的最小操作集合，便于无头并发单测确定性验证单飞与防泄漏逻辑。
type wvHandle interface {
	WebView() *mygo.WebView
	Page() *mygo.Page
	CapturePage() ([]byte, error)
	IsDestroyed() bool
	Destroy()
}

type realWVHandle struct {
	wv *mygo.WebView
}

func (r realWVHandle) WebView() *mygo.WebView       { return r.wv }
func (r realWVHandle) Page() *mygo.Page             { return r.wv.Page() }
func (r realWVHandle) CapturePage() ([]byte, error) { return r.wv.CapturePage() }
func (r realWVHandle) IsDestroyed() bool            { return r.wv == nil || r.wv.IsDestroyed() }
func (r realWVHandle) Destroy() {
	if r.wv != nil && !r.wv.IsDestroyed() {
		if pg := r.wv.Page(); pg != nil {
			pg.SetAudioMuted(true)
			_ = pg.LoadURL("about:blank")
		}
		r.wv.Destroy()
	}
}

type resizeDebounceState struct {
	committedW float32
	pendingW   float32
	changedAt  time.Time
	debouncing bool
}

// cardRuntime 保存单张交互网页卡片在对话流与右侧面板中的实时/静帧渲染状态（不可变快照值）。
type cardRuntime struct {
	seq               uint64
	snapshotID        string
	activeInChat      bool
	movedToPanel      bool
	chatCreating      bool
	panelCreating     bool
	checkingCount     int
	lastUserGestureAt time.Time
	chatWV            wvHandle
	panelWV           wvHandle
	posterPNG         []byte
	posterBmp         *ui.Bitmap
	tweakOpen         bool
	tweakValues       map[string]any
	tweakDirty        bool
	lastErr           string
	chatResize        resizeDebounceState
	panelResize       resizeDebounceState
}

type hostState struct {
	disposed       bool
	gen            uint64
	nextCardSeq    uint64
	cards          map[string]cardRuntime
	boundPages     map[*mygo.Page]boundPageInfo
	panelFactories map[string]windowFactoryEntry
	chatFactories  map[string]windowFactoryEntry
}

func newHostState() *hostState {
	return &hostState{
		cards:          map[string]cardRuntime{},
		boundPages:     map[*mygo.Page]boundPageInfo{},
		panelFactories: map[string]windowFactoryEntry{},
		chatFactories:  map[string]windowFactoryEntry{},
	}
}

func (s *hostState) clone() *hostState {
	out := &hostState{
		disposed:       s.disposed,
		gen:            s.gen,
		nextCardSeq:    s.nextCardSeq,
		cards:          maps.Clone(s.cards),
		boundPages:     maps.Clone(s.boundPages),
		panelFactories: maps.Clone(s.panelFactories),
		chatFactories:  maps.Clone(s.chatFactories),
	}
	if out.cards == nil {
		out.cards = map[string]cardRuntime{}
	}
	if out.boundPages == nil {
		out.boundPages = map[*mygo.Page]boundPageInfo{}
	}
	if out.panelFactories == nil {
		out.panelFactories = map[string]windowFactoryEntry{}
	}
	if out.chatFactories == nil {
		out.chatFactories = map[string]windowFactoryEntry{}
	}
	return out
}

func (s *hostState) ensureCard(id string) cardRuntime {
	rt, ok := s.cards[id]
	if !ok {
		s.nextCardSeq++
		rt = cardRuntime{
			seq:        s.nextCardSeq,
			snapshotID: id,
		}
		s.cards[id] = rt
	}
	return rt
}

// WebViewHost 封装沙箱 Ephemeral WebView 单飞创建、离屏预检、静帧缓存与多窗工厂切换（全无锁 CAS 状态机）。
type WebViewHost struct {
	app                 *state.App
	hasAnyWindowFocused func() bool
	st                  atomic.Pointer[hostState]
	onChange            func()
	// testCreateHandle 仅用于同包并发/多窗单测注入确定性句柄工厂，生产恒为 nil。
	testCreateHandle func(snapID string, isCheck bool, factory func(mygo.WebViewOptions) (*mygo.WebView, error)) (wvHandle, error)
}

// NewWebViewHost 构造交互网页沙箱宿主管理器。
func NewWebViewHost(a *state.App, hasAnyWindowFocused func() bool, onChange func()) *WebViewHost {
	h := &WebViewHost{
		app:                 a,
		hasAnyWindowFocused: hasAnyWindowFocused,
		onChange:            onChange,
	}
	h.st.Store(newHostState())
	return h
}

func (h *WebViewHost) loadState() *hostState {
	if s := h.st.Load(); s != nil {
		return s
	}
	return newHostState()
}

func (h *WebViewHost) mutate(fn func(next *hostState) bool) {
	for {
		cur := h.st.Load()
		var base *hostState
		if cur != nil {
			base = cur.clone()
		} else {
			base = newHostState()
		}
		if !fn(base) {
			return
		}
		if h.st.CompareAndSwap(cur, base) {
			return
		}
	}
}

func (h *WebViewHost) cardSnapshot(snapID string) cardRuntime {
	return h.loadState().cards[snapID]
}

// NewSandboxedWebView 在独立临时会话（零磁盘）与 Untrusted:true 下创建只读沙箱 WebView（先绑 Page 再 LoadURL）。
func (h *WebViewHost) NewSandboxedWebView(snapID string) (*mygo.WebView, error) {
	var factory func(mygo.WebViewOptions) (*mygo.WebView, error)
	if h.app != nil {
		factory = h.app.Host.NewWebView
	}
	handle, err := h.createSandboxedHandle(snapID, false, factory, nil)
	if err != nil || handle == nil {
		return nil, err
	}
	return handle.WebView(), nil
}

// NewSandboxedWebViewAndWait 创建临时沙箱 WebView 并先挂 OnDidFinishLoad 再 LoadURL，等待首帧加载完成防截屏白图。
func (h *WebViewHost) NewSandboxedWebViewAndWait(ctx context.Context, snapID string, isCheck bool) (wvHandle, error) {
	var factory func(mygo.WebViewOptions) (*mygo.WebView, error)
	if h.app != nil {
		h.app.RT.CallUI(ctx, func() {
			factory = h.app.Host.NewWebView
		})
	}
	doneCh := make(chan struct{}, 1)
	handle, err := h.createSandboxedHandle(snapID, isCheck, factory, doneCh)
	if err != nil || handle == nil {
		return nil, err
	}
	if handle.Page() != nil {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			h.destroyHandle(handle)
			return nil, ctx.Err()
		case <-doneCh:
		case <-timer.C:
		}
	}
	return handle, nil
}

func (h *WebViewHost) createSandboxedHandle(
	snapID string,
	isCheck bool,
	factory func(mygo.WebViewOptions) (*mygo.WebView, error),
	onFinishLoad chan<- struct{},
) (wvHandle, error) {
	testFn := h.testCreateHandle
	if testFn != nil {
		handle, err := testFn(snapID, isCheck, factory)
		if err != nil || handle == nil {
			return nil, err
		}
		if pg := handle.Page(); pg != nil {
			h.BindPage(snapID, pg, isCheck)
		}
		if onFinishLoad != nil {
			select {
			case onFinishLoad <- struct{}{}:
			default:
			}
		}
		return handle, nil
	}
	if factory == nil || !mygo.WebViewAvailable() {
		return nil, nil
	}
	// 初始 URL 留空，拿到 *mygo.Page 完成 CallerPage 强绑定、同源导航守卫与加载监听后再 LoadURL，杜绝竞态。
	wv, err := factory(mygo.WebViewOptions{
		Page: mygo.PageOptions{
			Session:   mygo.NewEphemeralSession(),
			Untrusted: true,
			DevTools:  mygo.DevToolsDisabled,
		},
	})
	if err != nil || wv == nil {
		return nil, err
	}
	handle := realWVHandle{wv: wv}
	if pg := wv.Page(); pg != nil {
		h.BindPage(snapID, pg, isCheck)
		pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		wantPrefix := domain.PreviewScheme + "://" + strings.ToLower(strings.TrimSpace(snapID)) + "/"
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e != nil && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(e.URL)), wantPrefix) {
				e.PreventDefault()
			}
		})
		if onFinishLoad != nil {
			var off func()
			off = pg.OnDidFinishLoad(func() {
				select {
				case onFinishLoad <- struct{}{}:
				default:
				}
				if off != nil {
					off()
				}
			})
		}
		if lErr := pg.LoadURL(SnapshotURL(snapID)); lErr != nil {
			h.destroyHandle(handle)
			return nil, lErr
		}
	}
	return handle, nil
}

func (h *WebViewHost) destroyHandle(wv wvHandle) {
	if wv == nil {
		return
	}
	if pg := wv.Page(); pg != nil {
		h.UnbindPage(pg)
	}
	if !wv.IsDestroyed() {
		wv.Destroy()
	}
}

// Check 实现 domain.OffscreenChecker：创建临时沙箱 WebView 离屏渲染，预检期间绝对禁止 plume.send。
func (h *WebViewHost) Check(ctx context.Context, snap domain.Snapshot) (domain.CheckResult, error) {
	h.BeginCheck(snap.ID)
	defer h.EndCheck(snap.ID)

	wv, err := h.NewSandboxedWebViewAndWait(ctx, snap.ID, true)
	if err != nil {
		return domain.CheckResult{}, err
	}
	if wv == nil {
		return domain.CheckResult{Height: max(snap.Height, 320), Width: 640}, nil
	}
	defer h.destroyHandle(wv)

	res := domain.CheckResult{Height: max(snap.Height, 320), Width: 640}
	if pg := wv.Page(); pg != nil {
		if val, evalErr := pg.EvalContext(ctx, "window.__plumeMeasure ? window.__plumeMeasure() : ''"); evalErr == nil {
			if raw, ok := val.(string); ok && raw != "" {
				var m struct {
					Width         int      `json:"width"`
					Height        int      `json:"height"`
					Exceptions    []string `json:"exceptions"`
					ConsoleErrors []string `json:"consoleErrors"`
				}
				if json.Unmarshal([]byte(raw), &m) == nil {
					if m.Width > 0 {
						res.Width = m.Width
					}
					if m.Height > 0 {
						res.Height = m.Height
					}
					res.Exceptions = m.Exceptions
					res.ConsoleErrors = m.ConsoleErrors
				}
			}
		}
	}
	capTimeout := previewCheckCaptureTimeout
	if runtime.GOOS == "windows" {
		capTimeout = previewCheckWinCaptureTimeout
	}
	var capGate capture.Gate
	if shot, cErr := capGate.Run(ctx, capTimeout, wv.CapturePage); cErr == nil && len(shot) > 0 {
		res.ScreenshotPNG = shot
		h.StorePoster(snap.ID, shot)
	}
	return res, nil
}

// StorePoster 缓存卡片的静帧 PNG 与解码后的 Bitmap。
func (h *WebViewHost) StorePoster(snapID string, pngBytes []byte) {
	if len(pngBytes) == 0 {
		return
	}
	bmp, _ := ui.DecodeBitmap(pngBytes)
	copied := append([]byte(nil), pngBytes...)
	h.mutate(func(next *hostState) bool {
		if next.disposed {
			return false
		}
		rt := next.ensureCard(snapID)
		rt.posterPNG = copied
		if bmp != nil {
			rt.posterBmp = bmp
		}
		next.cards[snapID] = rt
		return true
	})
}
