// host.go 定义 web.Host 核心结构体、依赖注入契约 Deps、窄面板接口 PanelController，
// 以及桌面 WebView 宿主的零锁构造、运行时订阅、租约撤销与幂等关闭入口。
package web

import (
	"bytes"
	"cmp"
	"context"
	"image/png"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

const (
	// WebPanelRPCTimeout 为异步面板挂载等待与 UI RPC 写回的单次超时上限。
	WebPanelRPCTimeout = 10 * time.Second
	// WebReadOnlyTimeout 为会话只读检查、CWD 查询与 UI 同步回流的有界超时。
	WebReadOnlyTimeout = 2 * time.Second
	// WebWaitStableLimit 为 Agent 打开网页后等待页面落稳的最大时限。
	WebWaitStableLimit = 8 * time.Second

	clipboardLookupTimeout = 3 * time.Second
)

// PanelController 是 web 宿主消费面板控制器的最小窄接口，
// 方法签名与 *panelframe.Controller 直接兼容，避免反向导入 internal/app/panel/frame。
type PanelController interface {
	TabByID(tabID int) (statewf.PanelTabRef, bool)
	MainTabIDsByKind(kind state.PanelTabKind) []int
	VisibleTabIDsByKind(kind state.PanelTabKind) []int
	HasPopoutTab(tabID int) bool
	ActiveTab() (statewf.PanelTabRef, bool)
	IsPanelOpen() bool
	Close(tabID int, force bool) bool
	AdoptDraft(newSessionID string)
	ResolveWebViewTarget(
		tabID int,
		fallback func(mygo.WebViewOptions) (*mygo.WebView, error),
	) (popout bool, windowID, sessionID string, newWV func(mygo.WebViewOptions) *mygo.WebView)
}

// Deps 汇总构造 web.Host 所需的全部外部协作依赖与主壳回调。
// 所有字段均对应真实消费点；无双轨备用字段。
type Deps struct {
	App         *state.App
	RT          *state.Runtime
	PluginUIMgr *pluginui.Manager
	PanelCtrl   PanelController
	DataDir     string
	Driver      deskweb.PageDriver

	PluginRuntime       func() *pluginruntime.Runtime
	MainWindow          func() *mygo.Window
	HasAnyWindowFocused func() bool
	OpenExternalURL     func(rawURL, sessionID string, forceExternal bool) error
	OpenURL             func(rawURL, sessionID string, forceExternal bool) error
	OpenSettings        func(sec state.SettingsSectionID)
	OpenPluginSlot      func(pluginID, slotID string)
	OpenBackgroundTab   func(kind state.PanelTabKind, title string, icon *ui.SVG, scope statewf.PanelOwnerKey)

	SendSessionMessage func(v *state.SessionView, text string, delivery commands.Delivery) bool
	StopSession        func(sessionID string)
	ApplyComposerDraft func(sessionID, text string, appendMode bool, attachPaths []string)
	OpenSession        func(sessionID string)
	ResolveApproval    func(reqID string, approved, always bool)
}

// Host 统一承载浏览器与交互网页预览宿主能力（capext.WebHost）、面板控制器与检视轮询生命周期。
// 内部全部跨线程状态使用 atomic 与纯 string 键 sync.Map，严禁持有互斥锁。
type Host struct {
	deps           Deps
	svc            atomic.Pointer[deskweb.Service]
	pluginUIMgr    atomic.Pointer[pluginui.Manager]
	closing        atomic.Bool
	browserCtrl    *BrowserPanelController
	inspectCancels sync.Map // sessionID(string) -> *webInspectPollerEntry
	detachRuntime  atomic.Pointer[func()]
}

var _ capext.WebHost = (*Host)(nil)

// New 构造稳定地址的 web.Host 实例；若 Deps.Driver 非空则立即初始化桌面 WebView 服务。
func New(deps Deps) *Host {
	h := &Host{
		deps:        deps,
		browserCtrl: NewBrowserPanelController(),
	}
	if deps.PluginUIMgr != nil {
		h.pluginUIMgr.Store(deps.PluginUIMgr)
	}
	if deps.Driver != nil {
		h.EnsureServiceWithDriver(deps.Driver)
	}
	return h
}

// BindPluginUIManager 在启动后期 pluginui.Manager 就绪或重建时原子绑定到当前 Host。
func (h *Host) BindPluginUIManager(mgr *pluginui.Manager) {
	if h == nil {
		return
	}
	h.pluginUIMgr.Store(mgr)
}

// Service 返回当前已初始化的 deskweb.Service；未初始化或已关闭时返回 nil，不触发懒创建。
func (h *Host) Service() *deskweb.Service {
	if h == nil {
		return nil
	}
	return h.svc.Load()
}

// BrowserController 返回主线程独占的浏览器面板控制器。
func (h *Host) BrowserController() *BrowserPanelController {
	if h == nil {
		return nil
	}
	return h.browserCtrl
}

// EnsureService 幂等初始化桌面 WebView 宿主服务，以 CAS 保证零锁单例发布并绑定协议与搜索运行器。
func (h *Host) EnsureService() *deskweb.Service {
	if h == nil {
		return nil
	}
	return h.EnsureServiceWithDriver(h.deps.Driver)
}

// EnsureServiceWithDriver 幂等初始化桌面 WebView 宿主服务，允许首次构造前指定自定义 PageDriver。
func (h *Host) EnsureServiceWithDriver(driver deskweb.PageDriver) *deskweb.Service {
	if h == nil || h.closing.Load() {
		return nil
	}
	if existing := h.svc.Load(); existing != nil {
		return existing
	}
	svc := deskweb.NewService(deskweb.ServiceOptions{
		DataDir:    h.dataDir(),
		PageDriver: driver,
		LifeCtx:    h.lifeCtx,
		MainWindow: h.mainWindow,
		DefaultNewWebView: func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			win := h.mainWindow()
			if win == nil {
				return nil, deskweb.ErrDriverUnavailable
			}
			wv, err := win.NewWebView(opts)
			if err == nil && wv == nil {
				return nil, deskweb.ErrDriverUnavailable
			}
			return wv, err
		},
		HasAnyWindowFocused: h.hasAnyWindowFocused,
		ResolveSessionCWD:   h.ResolveSessionCWD,
		ActiveSessionID: func() string {
			return h.activeSessionID("")
		},
		IsSessionReadOnly:   h.IsSessionReadOnly,
		SendSessionMessage:  h.sendWebPreviewMessage,
		OpenExternalURL:     h.deps.OpenExternalURL,
		WriteClipboardImage: h.writeWebClipboardImage,
		CallUI: func(ctx context.Context, fn func()) bool {
			return h.deps.RT != nil && h.deps.RT.CallUI(ctx, fn)
		},
		PostUI: func(fn func()) {
			if h.deps.RT != nil {
				h.deps.RT.PostUI(fn)
			}
		},
		OnPreviewChange: func(sessionID, snapshotID string) {
			h.DispatchWebHostNativeEvent(webpreview.PluginID, sessionID, "", "web_surface.updated", map[string]any{
				"sessionId":  sessionID,
				"snapshotId": snapshotID,
				"refresh":    true,
			})
		},
		OnBrowserChange: func() {
			h.NotifyBrowserPageMeta("", "")
		},
		OnBrowserPageMeta: h.NotifyBrowserPageMeta,
		OnBrowserPopupLogin: func(sessionID, tabID string, res deskweb.PopupLoginResult) {
			h.DispatchWebHostNativeEvent(webbrowser.PluginID, sessionID, webbrowser.PanelSlotID, "web_surface.popup_closed", map[string]any{
				"sessionId":   sessionID,
				"tabId":       tabID,
				"wallCleared": res.WallCleared,
				"refresh":     true,
			})
		},
		OnBrowserRevealPanel: func(sessionID string) {
			if h.deps.RT != nil {
				h.deps.RT.PostUI(func() { h.RevealBrowserPanelPolite(sessionID) })
			}
		},
		OnChromeSyncStatus: func(_ deskweb.ChromeSyncStatus) {
			h.DispatchWebHostNativeEvent(webbrowser.PluginID, "", "", "web_surface.settings_updated", map[string]any{
				"refresh": true,
			})
		},
	})
	if !h.svc.CompareAndSwap(nil, svc) {
		svc.Close()
		return h.svc.Load()
	}
	if h.closing.Load() {
		if swapped := h.svc.Swap(nil); swapped != nil {
			swapped.Close()
		}
		return nil
	}
	svc.BrowserManager().SetSessionPoolResolver(func(sid string) (string, deskweb.AgentActor) {
		var store *session.Store
		if h.deps.RT != nil && h.deps.RT.Data != nil {
			store = h.deps.RT.Data.Store
		}
		return ResolveBrowserWorkspacePool(store, sid)
	})
	svc.BrowserManager().SetOnActivityChange(h.browserCtrl.NotifyLocal)
	deskweb.BindActiveService(svc)
	h.SyncBrowserSearchRunner()
	return svc
}

// AttachRuntime 同步浏览器搜索运行器并订阅会话存储删除回调，重复绑定先摘除旧订阅，返回幂等反注册函数。
func (h *Host) AttachRuntime(store *session.Store) func() {
	if h == nil {
		return func() {}
	}
	if prev := h.detachRuntime.Swap(nil); prev != nil && *prev != nil {
		(*prev)()
	}
	h.SyncBrowserSearchRunner()
	if store == nil {
		return func() {}
	}
	var unsubbed atomic.Bool
	rawUnsub := store.OnDeleted(func(sessionID string) {
		h.CancelInspectPoller(sessionID)
		if svc := h.svc.Load(); svc != nil {
			svc.OnSessionDeleted(sessionID)
		}
	})
	unsubOnce := func() {
		if unsubbed.CompareAndSwap(false, true) && rawUnsub != nil {
			rawUnsub()
		}
	}
	unreg := func() {}
	if h.deps.RT != nil {
		unreg = h.deps.RT.OnClose(unsubOnce)
	}
	var detachFn func()
	detachFn = func() {
		h.detachRuntime.CompareAndSwap(&detachFn, nil)
		unreg()
		unsubOnce()
	}
	h.detachRuntime.Store(&detachFn)
	return detachFn
}

// Close 幂等停止全部检视轮询、解绑后台搜索渲染器、撤销运行时订阅、关闭 deskweb.Service 并清理局部通知订阅。
// 关闭后禁止再次创建新的 deskweb.Service。
func (h *Host) Close() {
	if h == nil {
		return
	}
	h.closing.Store(true)
	if prev := h.detachRuntime.Swap(nil); prev != nil && *prev != nil {
		(*prev)()
	}
	h.CancelAllInspectPollers()
	if h.deps.RT != nil && h.deps.RT.Ext != nil && h.deps.RT.Ext.ExtBundle != nil {
		if h.deps.RT.Ext.ExtBundle.SearchEngine != nil {
			h.deps.RT.Ext.ExtBundle.SearchEngine.SetBrowserBackend(nil)
		}
		if h.deps.RT.Ext.ExtBundle.Fetcher != nil {
			h.deps.RT.Ext.ExtBundle.Fetcher.SetBrowserRenderer(nil)
		}
	}
	if svc := h.svc.Swap(nil); svc != nil {
		svc.Close()
	}
	h.browserCtrl.Clear()
}

// RevokeLease 撤销指定插件实例租约并回收其关联的页面句柄与本地令牌。
func (h *Host) RevokeLease(lease capext.WebLease) {
	if h == nil {
		return
	}
	if svc := h.svc.Load(); svc != nil {
		svc.RevokeLease(ToDeskWebLease(lease))
	}
}

// IsLeaseRevoked 判断指定插件租约是否已被撤销或宿主已进入关闭态。
func (h *Host) IsLeaseRevoked(lease capext.WebLease) bool {
	if h == nil || h.closing.Load() {
		return true
	}
	if svc := h.svc.Load(); svc != nil {
		return svc.IsLeaseRevoked(ToDeskWebLease(lease))
	}
	return false
}

// WebLease 构造当前插件运行实例对应的桌面 WebView 租约标识。
func (h *Host) WebLease(pluginID string) deskweb.Lease {
	lease := deskweb.Lease{PluginID: strings.TrimSpace(pluginID)}
	if h != nil && lease.PluginID != "" {
		if rt := h.pluginRT(); rt != nil {
			lease.InstanceGen = rt.InstanceGen(lease.PluginID)
		}
	}
	return lease.Normalize()
}

// PanelSurfaceID 解析插件在目录中声明的面板真实表面标识（ext:<pluginID>:<slotID>），
// 缺失目录项时回退到默认槽位拼装，避免双拼 ext: 前缀。
func (h *Host) PanelSurfaceID(pluginID, defaultSlotID string) string {
	pid := strings.TrimSpace(pluginID)
	slotID := strings.TrimSpace(defaultSlotID)
	if strings.HasPrefix(slotID, "ext:") || pid == "" {
		return slotID
	}
	if h != nil {
		if e, ok := pluginCatalogEntry(h.pluginRT(), pid); ok {
			var firstPanel string
			for _, slot := range e.UISlots {
				if slot.Kind != pluginapi.UISlotPanel {
					continue
				}
				if sid := strings.TrimSpace(slot.ID); sid == slotID && sid != "" {
					return "ext:" + pid + ":" + sid
				} else if sid != "" {
					firstPanel = cmp.Or(firstPanel, sid)
				}
			}
			if firstPanel != "" {
				return "ext:" + pid + ":" + firstPanel
			}
		}
	}
	return "ext:" + pid + ":" + slotID
}

func (h *Host) savePNGMedia(ctx context.Context, sessionID string, raw []byte) (string, int, int, error) {
	if len(raw) == 0 {
		return "", 0, 0, nil
	}
	var w, ht int
	if cfg, err := png.DecodeConfig(bytes.NewReader(raw)); err == nil {
		w = cfg.Width
		ht = cfg.Height
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), sessionops.ScreenCaptureMediaSessionID)
	ref, err := (sessionops.PluginMediaStore{DataDir: h.dataDir()}).Save(ctx, sid, "image/png", raw)
	if err != nil {
		return "", w, ht, err
	}
	return ref, w, ht, nil
}

func (h *Host) activeSessionID(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if h != nil && h.deps.RT != nil {
		return strings.TrimSpace(h.deps.RT.CurrentSessionID())
	}
	return ""
}

func (h *Host) uiActiveSessionID() string {
	if h != nil && h.deps.App != nil {
		return strings.TrimSpace(h.deps.App.ActiveSessionID())
	}
	return h.activeSessionID("")
}

func (h *Host) dataDir() string {
	if h == nil {
		return ""
	}
	dir := strings.TrimSpace(h.deps.DataDir)
	if dir == "" && h.deps.App != nil {
		dir = strings.TrimSpace(h.deps.App.DataDir)
	}
	if dir == "" && h.deps.RT != nil && h.deps.RT.Data != nil {
		dir = strings.TrimSpace(h.deps.RT.Data.DataDir)
	}
	return dir
}

func (h *Host) lifeCtx() context.Context {
	if h != nil && h.deps.RT != nil && h.deps.RT.LifeCtx != nil {
		return h.deps.RT.LifeCtx
	}
	return context.Background()
}

func (h *Host) mainWindow() *mygo.Window {
	if h != nil && h.deps.MainWindow != nil {
		return h.deps.MainWindow()
	}
	return nil
}

func (h *Host) hasAnyWindowFocused() bool {
	if h != nil && h.deps.HasAnyWindowFocused != nil {
		return h.deps.HasAnyWindowFocused()
	}
	return false
}

func (h *Host) pluginRT() *pluginruntime.Runtime {
	if h != nil && h.deps.PluginRuntime != nil {
		return h.deps.PluginRuntime()
	}
	return nil
}

func (h *Host) pluginUIMgrRef() *pluginui.Manager {
	if h == nil {
		return nil
	}
	return h.pluginUIMgr.Load()
}

func (h *Host) isPluginEnabled(pluginID string) bool {
	pid := strings.TrimSpace(pluginID)
	if h == nil || pid == "" {
		return false
	}
	if e, ok := pluginCatalogEntry(h.pluginRT(), pid); ok {
		return e.Status == "enabled"
	}
	if h.deps.RT != nil {
		return h.deps.RT.Config().IsPluginEnabled(pid, true)
	}
	return false
}

func (h *Host) hasEnabledPluginCapability(pluginID string, cap pluginapi.Capability) bool {
	pid := strings.TrimSpace(pluginID)
	want := strings.TrimSpace(string(cap))
	if h == nil || pid == "" || want == "" {
		return false
	}
	e, ok := pluginCatalogEntry(h.pluginRT(), pid)
	return ok && e.Status == "enabled" && slices.Contains(e.Capabilities, want)
}

func (h *Host) registerPluginInstanceCleanup(pluginID string, instanceGen uint64, name string, cleanup func()) bool {
	if h == nil {
		return false
	}
	rt := h.pluginRT()
	return rt == nil || rt.RegisterInstanceCleanup(pluginID, instanceGen, name, cleanup)
}

func (h *Host) notifyPanel() {
	if h != nil && h.deps.App != nil {
		h.deps.App.Signals.Notify(kit.DomainPanel)
	}
}

func (h *Host) pushToast(toast ui.Toast) {
	if h != nil && h.deps.App != nil {
		h.deps.App.PushToast(toast)
	}
}

func pluginCatalogEntry(rt *pluginruntime.Runtime, pluginID string) (pluginruntime.PluginEntry, bool) {
	if rt != nil && pluginID != "" {
		snap := rt.CatalogSnapshot()
		if idx := slices.IndexFunc(snap, func(e pluginruntime.PluginEntry) bool { return e.ID == pluginID }); idx >= 0 {
			return snap[idx], true
		}
	}
	return pluginruntime.PluginEntry{}, false
}
