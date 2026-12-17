// adapter.go 提供 ExternalUIAdapter 连接隔离 HTML 宿主 Manager 与原生轻槽位 pluginsurface.State，
// 维护按 SlotKind 索引的无锁目录快照缓存，并实现 MyGo 1.0 Retained 主视图挂载、独立页与右侧面板（含副窗）接入。
package pluginui

import (
	"cmp"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui/nativeslots"
	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const externalSlotPrefix, defaultCardHeight, defaultSettingsHeight = "ext:", float32(280), float32(320)

var (
	slotIconMap = map[string]*ui.SVG{
		"grid": icons.LayoutGrid, "code": icons.Code2, "terminal": icons.Terminal, "git": icons.GitBranch, "git-fork": icons.GitFork, "camera": icons.Camera, "scissors": icons.Scissors,
		"settings": icons.Settings, "search": icons.Search, "bell": icons.Bell, "clock": icons.Clock, "folder": icons.FolderOpen, "pin": icons.Pin,
		"file": icons.FileText, "file-text": icons.FileText, "file-search": icons.FileSearch, "globe": icons.Globe, "sparkles": icons.Sparkles,
		"wrench": icons.Wrench, "download": icons.Download, "eraser": icons.Eraser, "house": icons.House, "home": icons.House,
		"server": icons.Server, "images": icons.Images, "rotate-ccw": icons.RotateCcw, "send": icons.Send, "arrow-up-right": icons.ArrowUpRight,
		"eye": icons.Eye, "circle-alert": icons.CircleAlert, "check": icons.Check, "check-circle": icons.CheckCircle, "link": icons.Link2,
		"bot": icons.Bot, "messages-square": icons.MessagesSquare, "git-pull-request": icons.GitPullRequest, "list-checks": icons.ListChecks,
		"compass": icons.Compass, "palette": icons.Palette, "paintbrush": icons.Paintbrush, "sliders": icons.Sliders, "layers": icons.Layers,
	}
	envPositionMap = map[uischema.EnvPosition]environment.Place{
		uischema.EnvPositionTop: environment.PlaceHead, uischema.EnvPositionBeforeTools: environment.PlaceVCS,
		uischema.EnvPositionAfterTools: environment.PlaceBackground, uischema.EnvPositionInline: environment.PlaceOutput,
		uischema.EnvPositionFooter: environment.PlaceFoot,
	}
)

// ExternalUIAdapterConfig 配置外部插件双层 UI 适配器所需的宿主管理器、原生轻槽位状态与目录快照源。
type ExternalUIAdapterConfig struct {
	Manager          *Manager
	Surfaces         *pluginsurface.State
	WindowFn         func() *mygo.Window
	WindowIDFn       func() string
	CatalogFn        func() []ExternalSlotEntry
	CatalogVersionFn func() uint64
	// RunAsyncUI 在异步 UI 运行态将 bg 卸载至受控后台协程，完成后将返回的 UI 回调投递回主线程；
	// 返回 false 表示无头同步模式，调用方回退至同步内联执行。
	RunAsyncUI func(bg func() func()) bool
	// OpenModalFn 供 Cmd+K 通用打开任意声明了 modal 槽位的外部插件原生模态窗。
	OpenModalFn func(pluginID, slotID string)
}

// ExternalUIAdapter 统一承接插件第一层隔离 HTML 视图与第二层原生轻槽位，经预编译槽位索引与窄 Host 契约接入桌面壳层。
type ExternalUIAdapter struct {
	cfg               ExternalUIAdapterConfig
	catalog           atomic.Pointer[slotCatalogCache]
	surfaceCache      atomic.Pointer[slotSurfaceCache]
	railMetersMounted atomic.Pointer[railMeterMountMark]
	invalidationSeq   atomic.Uint64
	closePrompt       atomic.Pointer[panelClosePrompt]
	promptNotif       uiNotifier
	// 仅在 UI 主线程（含 PostUI 回调）读写，用于去重同标签在途关页探测并丢弃已关页的过期结果。
	closeCheckSeq     uint64
	pendingCloseCheck map[closeCheckKey]uint64
	nativeSlots       *nativeslots.Controller
}

// NewExternalUIAdapter 构造插件双层 UI 预编译槽位适配器。
func NewExternalUIAdapter(cfg ExternalUIAdapterConfig) *ExternalUIAdapter {
	a := &ExternalUIAdapter{cfg: cfg}
	if a.cfg.OpenModalFn == nil {
		a.cfg.OpenModalFn = func(pluginID, slotID string) { a.OpenNativeModal(pluginID, slotID) }
	}
	return a
}

// InvalidateCatalogCache 主动清空目录快照、表面投影与按需挂载缓存，强制下次查询重建。
func (a *ExternalUIAdapter) InvalidateCatalogCache() {
	if a != nil {
		// 因为后台线程可能与 UI 线程并发失效，所以必须先递增 invalidationSeq 再置空指针，防止在途读回写旧快照吞掉失效。
		a.invalidationSeq.Add(1)
		a.catalog.Store(nil)
		a.surfaceCache.Store(nil)
		a.railMetersMounted.Store(nil)
	}
}

// BuildHTMLSurface 挂载并渲染单个外部插件隔离 HTML 视图；按槽位分层判断遮挡（设置页不受自身弹窗遮挡）。
func (a *ExternalUIAdapter) BuildHTMLSurface(desc SurfaceDescriptor, width, height float32) {
	a.BuildHTMLSurfaceWithFallback(desc, width, height, nil)
}

// BuildHTMLSurfaceWithFallback 挂载并渲染单个隔离 HTML 视图；自动响应模态遮挡切换，挂载失败时回退至 fallback 或空态占位。
func (a *ExternalUIAdapter) BuildHTMLSurfaceWithFallback(desc SurfaceDescriptor, width, height float32, fallback func()) bool {
	return a.buildHTMLSurface(desc, width, height, 0, false, fallback)
}

func (a *ExternalUIAdapter) buildHTMLSurface(desc SurfaceDescriptor, width, fixedH, fallbackH float32, dynamicH bool, fallback func()) bool {
	if a == nil || a.cfg.Manager == nil {
		if fallback != nil {
			fallback()
		}
		return false
	}
	mgr, r := a.cfg.Manager, theme.Reader()
	mgr.SyncTheme()
	if theme.IsBound() {
		ui.Watch(r.Get, func(next, _ theme.Palette) { mgr.SyncTheme() })
	}
	title, ver := firstNonEmptyStr(desc.Title, desc.DisplayName, desc.PluginID), ui.NewSignal(mgr.UIVersion())
	ui.OnCleanup(mgr.watchUI(ui.Current(), func() { ver.Set(mgr.UIVersion()) }))
	heightAttr := surfaceHeightAttr(ver, mgr, desc.SurfaceID, fixedH, fallbackH, dynamicH)
	initialOK, firstRun := false, true
	ui.DynamicOn(func() bool {
		_ = ver.Get()
		return !desc.Popout && mgr.IsOccludedFor(desc.Slot)
	}, func(occluded bool) {
		ok := a.renderHTMLSurfaceBranch(r, mgr, ver, desc, title, width, heightAttr, occluded, fallback)
		if firstRun {
			firstRun, initialOK = false, ok
		}
	})
	return initialOK
}

func (a *ExternalUIAdapter) renderHTMLSurfaceBranch(
	r ui.Reader[theme.Palette], mgr *Manager, ver *ui.Signal[uint64], desc SurfaceDescriptor, title string,
	width float32, heightAttr s.Attr, occluded bool, fallback func(),
) bool {
	if occluded {
		ui.Column().Key("ext-wv-occ-"+desc.SurfaceID).Style(
			s.Width(s.Fill), heightAttr, s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft), s.Radius(cur.RCard))
			}),
		).Children(func() {
			ui.Text(title).Style(
				s.FontSize(theme.FontCaption),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					return cur.InkMuted.Alpha(theme.Lerp(0.75, 0.85, cur.DarkMix))
				})),
			)
		})
		return true
	}
	var win *mygo.Window
	if !desc.Popout && a.cfg.WindowFn != nil {
		win = a.cfg.WindowFn()
	}
	inst, err := mgr.EnsureMounted(win, desc)
	if err == nil && inst != nil && inst.WebView() != nil {
		wAttr := s.Width(s.Fill)
		if width > 0 {
			wAttr = s.Width(width)
		}
		// 因为 MyGo 的 scene.OpHole 按绘制序擦除透明度，所以底层挂载真实 WebView 以完成后台加载与测高，
		// 在其后叠加不透明原生统一骨架屏覆盖层，就绪后以 180ms Cross-Fade 平滑淡出并零重建撤罩。
		ui.Box().Key("ext-wv-stage-"+desc.SurfaceID).Style(wAttr, heightAttr, s.Position(s.Relative), s.Overflow(s.Clip)).Children(func() {
			ui.WebView(inst.WebView()).Key("ext-wv-"+desc.SurfaceID).Style(s.Width(s.Fill), s.Height(s.Fill))
			renderSurfaceLoadingOverlay(r, mgr, ver, desc)
		})
		return true
	}
	if fallback != nil {
		fallback()
		return false
	}
	sub := "隔离视图就绪"
	if err != nil {
		sub = err.Error()
	}
	ui.Column().Key("ext-wv-fb-"+desc.SurfaceID).Style(
		s.Width(s.Fill), heightAttr, s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft), s.Radius(cur.RCard))
		}),
	).Children(func() {
		feedback.EmptyState(feedback.EmptySpec{
			Key:      "ext-wv-empty-" + desc.SurfaceID,
			Icon:     resolveSlotIcon(desc.Icon),
			Title:    func() string { return title },
			Subtitle: func() string { return sub },
		})
	})
	return false
}

// RailPages 直接返回预编译只读的外部插件 page 槽位清单（已烘焙实时角标并按 m 匹配内置页双语标题），无声明时返回 nil；调用方不得修改返回切片。
func (a *ExternalUIAdapter) RailPages(m locales.Messages) []stateplugins.RailPageSpec {
	return a.catalogSnapshot().railPagesFor(m)
}

// HasRailPage 以 O(1) 预编译索引报告是否存在目标外部插件独立主舞台页。
func (a *ExternalUIAdapter) HasRailPage(pageID string) bool {
	pageID = strings.TrimSpace(pageID)
	if a == nil || pageID == "" {
		return false
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return false
	}
	_, ok := snap.railPageSet[pageID]
	return ok
}

// IsNativeRailPage 报告目标独立主舞台页是否由内置原生视图承载（非外置 WKWebView OpHole）。
func (a *ExternalUIAdapter) IsNativeRailPage(pageID string) bool {
	if a == nil || a.cfg.Manager == nil {
		return false
	}
	e, ok := a.findSlot(pluginapi.UISlotPage, strings.TrimSpace(pageID))
	if !ok {
		return false
	}
	_, hasNative := a.cfg.Manager.LookupNativeView(e)
	return hasNative
}

// BuildRailPage 渲染目标插件独立主舞台页面：内置可信槽位命中注册键时渲染原生 Go 视图，外置插件挂载隔离 HTML。
func (a *ExternalUIAdapter) BuildRailPage(_ locales.Messages, pageID string, width, height float32) {
	if e, ok := a.findSlot(pluginapi.UISlotPage, pageID); ok {
		winID := a.resolveWindowID("", false)
		nvCtx := a.nativeViewCtxFromEntry(e, pageID, "", "", nil, width, height)
		nvCtx.WindowID = winID
		nvCtx.Shown = true
		if a.mountNativeView(e, nvCtx) {
			return
		}
		if strings.TrimSpace(e.Origin) == "builtin" {
			return
		}
		desc := descriptorFromEntry(e, pageID, uischema.SlotPage, "")
		desc.WindowID = winID
		a.mountPane("ext-rail-page-"+pageID, desc, width, height)
	}
}

// PanelSpecs 直接返回预编译只读的外部插件 panel 槽位清单（按 m 匹配内置面板双语标题），无声明时返回 nil；调用方不得修改返回切片。
func (a *ExternalUIAdapter) PanelSpecs(m locales.Messages) []stateplugins.PluginPanelSpec {
	return a.catalogSnapshot().panelSpecsFor(m)
}

// HasPanelKind 以 O(1) 预编译索引报告是否存在目标外部插件右侧面板类型。
func (a *ExternalUIAdapter) HasPanelKind(kind string) bool {
	kind = strings.TrimSpace(kind)
	if a == nil || kind == "" {
		return false
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return false
	}
	_, ok := snap.panelKindSet[kind]
	return ok
}

// ComposerAboveSignature 返回预编译的输入框上方槽位版本签名，零分配且不触发响应式订阅。
func (a *ExternalUIAdapter) ComposerAboveSignature() string {
	if surfSnap := a.surfaceSnapshot(); surfSnap != nil {
		return surfSnap.composerAboveSig
	}
	return ""
}

// SlotSnapshotVersion 返回综合目录版本、动态元数据版本与原生表面版本的无锁快照版本号，
// 使用 RevPeek 避免在非响应式调用处产生 untracked signal 读，供浮层缓存签名精准失效。
func (a *ExternalUIAdapter) SlotSnapshotVersion() uint64 {
	if a == nil {
		return 0
	}
	var catKey uint64
	if a.cfg.CatalogVersionFn != nil {
		catKey = a.cfg.CatalogVersionFn()
	} else if snap := a.catalogSnapshot(); snap != nil {
		catKey = snap.fingerprint
	}
	var metaVer uint64
	if a.cfg.Manager != nil {
		metaVer = a.cfg.Manager.SlotMetaVersion()
	}
	var surfRev uint64
	if a.cfg.Surfaces != nil {
		surfRev = a.cfg.Surfaces.RevPeek()
	}
	return mixSlotSnapshotVersion(catKey, metaVer, surfRev, a.invalidationSeq.Load())
}

// CleanupPlugin 在插件停用或卸载时清理其隔离 HTML 视图、宿主原生视图与关闭确认弹窗，并失效槽位快照缓存。
// 仅回收序号 <= maxMountSeq 的旧挂载（传 UnmountAllMountSeq 表示无上界全清），防止异步停用回调误伤随后重启用产生的新挂载。
func (a *ExternalUIAdapter) CleanupPlugin(pluginID string, maxMountSeq uint64) bool {
	pluginID = strings.TrimSpace(pluginID)
	if a == nil || pluginID == "" {
		return false
	}
	clearedAll := true
	var removedSurfaces map[string]struct{}
	if a.cfg.Manager != nil {
		clearedAll, removedSurfaces = a.cfg.Manager.unmountPluginTracked(pluginID, maxMountSeq)
	}
	if cur := a.closePrompt.Load(); cur != nil && cur.pluginID == pluginID {
		_, surfaceRemoved := removedSurfaces[cur.surfaceID]
		seqExpired := cur.mountSeq > 0 && cur.mountSeq <= maxMountSeq
		if clearedAll || surfaceRemoved || seqExpired {
			if a.closePrompt.CompareAndSwap(cur, nil) {
				a.promptNotif.Notify()
			}
		}
	}
	if clearedAll {
		a.onNativePluginDisabled(pluginID)
	}
	a.InvalidateCatalogCache()
	return clearedAll
}

// BuildPanelBody 渲染右侧面板或独立副窗中的插件标签页内容：内置可信槽位命中注册键时渲染原生 Go 视图，外置插件挂载隔离 HTML。
func (a *ExternalUIAdapter) BuildPanelBody(_ locales.Messages, req stateplugins.PanelBodyReq) {
	if e, ok := a.findSlot(pluginapi.UISlotPanel, req.Kind); ok && req.Shown {
		sid := panelSurfaceID(req.Kind, req.TabID, e.Slot.MultiInstance)
		sessID := firstNonEmptyStr(req.SessionID, req.OwnerSessionID)
		winID := a.resolveWindowID(req.WindowID, req.Popout)
		initMap := map[string]any{}
		if cwd := strings.TrimSpace(req.CWD); cwd != "" {
			initMap["cwd"] = cwd
		}
		if tabKey := strings.TrimSpace(req.TabKey); tabKey != "" {
			initMap["tabKey"] = tabKey
		}
		if req.TabID > 0 {
			initMap["tabId"] = req.TabID
		}
		var initCtx json.RawMessage
		if len(initMap) > 0 {
			if raw, err := json.Marshal(initMap); err == nil {
				initCtx = raw
			}
		}
		nvCtx := a.nativeViewCtxFromEntry(e, sid, sessID, "", initCtx, req.PanelW, req.PanelH)
		nvCtx.OwnerSessionID = strings.TrimSpace(req.OwnerSessionID)
		nvCtx.TabID = req.TabID
		nvCtx.Shown = req.Shown
		nvCtx.Popout = req.Popout
		nvCtx.WindowID = winID
		if a.mountNativeView(e, nvCtx) {
			return
		}
		if strings.TrimSpace(e.Origin) == "builtin" {
			return
		}
		desc := descriptorFromEntry(e, sid, uischema.SlotPanel, sessID)
		desc.Popout, desc.WindowID, desc.NewWebView = req.Popout, winID, req.NewWebView
		desc.InitialContext = initCtx
		a.mountPane("ext-panel-body-"+sid, desc, 0, req.PanelH)
	}
}

// CleanupPanelTab 在关闭外部插件面板标签页时立即销毁对应 WebView、清理关闭守卫状态与 SlotMeta 并通知 UnmountUI。
func (a *ExternalUIAdapter) CleanupPanelTab(tabID int, kind string) {
	a.cleanupPanelTab(tabID, kind)
}

// SyncPanelMountSeq 将外部插件面板对应的原生视图窗口归属与 MountSeq 推进至至少 mountSeq，返回插件 ID、SurfaceID 与同步后世代号。
func (a *ExternalUIAdapter) SyncPanelMountSeq(tabID int, kind, windowID string, mountSeq uint64) (pluginID, surfaceID string, synced uint64, ok bool) {
	if a == nil || a.cfg.Manager == nil || !strings.HasPrefix(kind, externalSlotPrefix) {
		return "", "", 0, false
	}
	e, found := a.findSlot(pluginapi.UISlotPanel, kind)
	if !found {
		return "", "", 0, false
	}
	sid := panelSurfaceID(kind, tabID, e.Slot.MultiInstance)
	return e.PluginID, sid, a.cfg.Manager.SyncNativeViewMountSeq(sid, windowID, mountSeq), true
}

func (a *ExternalUIAdapter) resolveWindowID(explicit string, popout bool) string {
	if id := strings.TrimSpace(explicit); id != "" {
		return id
	}
	if popout {
		// 副窗上下文缺失显式 WindowID 时严禁用主窗口推断，避免副窗实例串并主窗。
		return ""
	}
	if a != nil && a.cfg.WindowIDFn != nil {
		return strings.TrimSpace(a.cfg.WindowIDFn())
	}
	return ""
}

// PanelConsumesEscape 在存在挂起关闭确认框或面板内部活跃子弹层（检视/视口菜单/确认弹窗）时优先消费 Escape。
func (a *ExternalUIAdapter) PanelConsumesEscape(tabID int, kind string) bool {
	return a.hasPanelEscapeOverlay(tabID, kind)
}

func (a *ExternalUIAdapter) mountPane(key string, desc SurfaceDescriptor, w, h float32) {
	r := theme.Reader()
	ui.Column().Key(key).Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Overflow(s.Clip),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		a.BuildHTMLSurface(desc, w, h)
	})
}

func (a *ExternalUIAdapter) mountExtraHTML(
	e ExternalSlotEntry, sid string, slot uischema.SlotKind,
	sessionID, docPath string, popout bool, windowID string, newWV func(mygo.WebViewOptions) *mygo.WebView,
	initCtx json.RawMessage, width, height, fallbackH float32, fallback func(),
) bool {
	desc := descriptorFromEntry(e, sid, slot, sessionID)
	desc.DocumentPath, desc.Popout, desc.WindowID = docPath, popout, strings.TrimSpace(windowID)
	desc.NewWebView, desc.InitialContext = newWV, initCtx
	return a.buildHTMLSurface(desc, width, height, fallbackH, height <= 0, fallback)
}

func (a *ExternalUIAdapter) catalogSnapshot() *slotCatalogCache {
	if a == nil || a.cfg.CatalogFn == nil {
		return nil
	}
	invSeq := a.invalidationSeq.Load()
	var metaVer uint64
	if a.cfg.Manager != nil {
		metaVer = a.cfg.Manager.SlotMetaVersion()
	}
	cur := a.catalog.Load()
	if a.cfg.CatalogVersionFn != nil {
		ver := a.cfg.CatalogVersionFn()
		if cur != nil && cur.invalidationSeq == invSeq && cur.hasVersion && cur.version == ver && cur.metaVersion == metaVer {
			return cur
		}
		raw := a.cfg.CatalogFn()
		next := buildSlotCatalogCache(raw, a.cfg.Manager.snapshotSlotMeta(), true, ver, metaVer, invSeq, catalogFingerprint(raw))
		if a.invalidationSeq.Load() == invSeq {
			a.catalog.Store(next)
		}
		return next
	}
	raw := a.cfg.CatalogFn()
	if len(raw) == 0 {
		if cur != nil && cur.invalidationSeq == invSeq && !cur.hasVersion && cur.rawLen == 0 && cur.metaVersion == metaVer {
			return cur
		}
		empty := &slotCatalogCache{metaVersion: metaVer, invalidationSeq: invSeq}
		if a.invalidationSeq.Load() == invSeq {
			a.catalog.Store(empty)
		}
		return empty
	}
	fp := catalogFingerprint(raw)
	if cur != nil && cur.invalidationSeq == invSeq && !cur.hasVersion && cur.rawLen == len(raw) && cur.fingerprint == fp && cur.metaVersion == metaVer {
		return cur
	}
	next := buildSlotCatalogCache(raw, a.cfg.Manager.snapshotSlotMeta(), false, 0, metaVer, invSeq, fp)
	if a.invalidationSeq.Load() == invSeq {
		a.catalog.Store(next)
	}
	return next
}

func (a *ExternalUIAdapter) surfaceSnapshot() *slotSurfaceCache {
	if a == nil {
		return nil
	}
	invSeq := a.invalidationSeq.Load()
	cat := a.catalogSnapshot()
	var hasCatVer bool
	var catVer, catFP, metaVer uint64
	if cat != nil {
		hasCatVer = cat.hasVersion
		catVer = cat.version
		catFP = cat.fingerprint
		metaVer = cat.metaVersion
	} else if a.cfg.Manager != nil {
		metaVer = a.cfg.Manager.SlotMetaVersion()
	}
	var surfRev uint64
	if a.cfg.Surfaces != nil {
		// 因为表面缓存读取可能位于非响应式路径，所以必须使用 RevPeek 避免产生 untracked signal 读。
		surfRev = a.cfg.Surfaces.RevPeek()
	}
	accent := theme.Reader().Peek().Accent
	accentRGBA := colorRGBAKey(accent)

	cur := a.surfaceCache.Load()
	if cur != nil &&
		cur.invalidationSeq == invSeq &&
		cur.catalog == cat &&
		cur.hasCatalogVer == hasCatVer &&
		cur.catalogVer == catVer &&
		cur.catalogFP == catFP &&
		cur.metaVer == metaVer &&
		cur.surfaceRev == surfRev &&
		cur.accentRGBA == accentRGBA {
		return cur
	}
	next := a.buildSlotSurfaceCache(cat, hasCatVer, catVer, catFP, metaVer, invSeq, surfRev, accent, accentRGBA)
	if a.invalidationSeq.Load() == invSeq {
		a.surfaceCache.Store(next)
	}
	return next
}

func (a *ExternalUIAdapter) slotsByKind(kind pluginapi.UISlotKind, pluginID string) []ExternalSlotEntry {
	snap := a.catalogSnapshot()
	if snap == nil {
		return nil
	}
	if pluginID == "" {
		return snap.byKind[kind]
	}
	return snap.byKindPlugin[kind][pluginID]
}

func (a *ExternalUIAdapter) findSlot(kind pluginapi.UISlotKind, key string) (ExternalSlotEntry, bool) {
	if snap := a.catalogSnapshot(); snap != nil {
		if e, ok := snap.byKey[kind][key]; ok {
			return e, true
		}
	}
	return ExternalSlotEntry{}, false
}

func (a *ExternalUIAdapter) matchToolCard(toolName string) (ExternalSlotEntry, bool) {
	if toolName = strings.TrimSpace(toolName); toolName != "" {
		if snap := a.catalogSnapshot(); snap != nil {
			if e, ok := snap.toolIndex[toolName]; ok {
				return e, true
			}
			if lower := strings.ToLower(toolName); lower != toolName {
				if e, ok := snap.toolIndex[lower]; ok {
					return e, true
				}
			}
			if pid, local, hasSlash := strings.Cut(toolName, "/"); hasSlash && pid != "" && local != "" {
				if e, ok := snap.toolIndex[local]; ok && e.PluginID == pid {
					return e, true
				}
				if lowerLocal := strings.ToLower(local); lowerLocal != local {
					if e, ok := snap.toolIndex[lowerLocal]; ok && e.PluginID == pid {
						return e, true
					}
				}
			}
		}
	}
	return ExternalSlotEntry{}, false
}

func (a *ExternalUIAdapter) nativeViewCtxFromEntry(
	e ExternalSlotEntry, surfaceID, sessionID, paneID string, initCtx json.RawMessage,
	width, height float32,
) NativeViewContext {
	return NativeViewContext{
		PluginID:       e.PluginID,
		DisplayName:    e.DisplayName,
		Generation:     e.Generation,
		SlotID:         e.Slot.ID,
		SurfaceID:      surfaceID,
		Slot:           e.Slot.Kind,
		SessionID:      sessionID,
		PaneID:         paneID,
		InitialContext: initCtx,
		Width:          width,
		Height:         height,
	}
}

func (a *ExternalUIAdapter) nativeSurfacesBySlot(slot uischema.SlotKind, pluginID string) (out []pluginsurface.Surface) {
	if a == nil || a.cfg.Surfaces == nil {
		return nil
	}
	if slot == uischema.SlotNativeSettings && pluginID != "" {
		return a.cfg.Surfaces.NativeSettingsFor(pluginID)
	}
	items := a.cfg.Surfaces.SurfacesForSlot(slot)
	if pluginID == "" {
		return items
	}
	for _, item := range items {
		if item.Owner == pluginID {
			out = append(out, item)
		}
	}
	return out
}

func resolveSlotIcon(name string) *ui.SVG {
	return cmp.Or(slotIconMap[strings.ToLower(strings.TrimSpace(name))], icons.Puzzle)
}

// FooterSlotEntries 返回已启用插件声明的 sidebar_footer_item 静态槽位清单副本（按 Order、PluginID、SlotID 稳定排序）。
func (a *ExternalUIAdapter) FooterSlotEntries() []ExternalSlotEntry {
	return a.slotsByKind(pluginapi.UISlotSidebarFooter, "")
}

// ModalSlotEntries 返回已启用插件声明的 modal 静态槽位清单副本（按 Order、PluginID、SlotID 稳定排序）。
func (a *ExternalUIAdapter) ModalSlotEntries() []ExternalSlotEntry {
	return a.slotsByKind(pluginapi.UISlotModal, "")
}

// EnsureDeclarativeSlotMounted 按需触发声明式轻槽位（如 sidebar_footer_item / modal）的异步 MountUI。
func (a *ExternalUIAdapter) EnsureDeclarativeSlotMounted(pluginID, generation, slotID, surfaceID string, kind pluginapi.UISlotKind) {
	if a == nil || a.cfg.Manager == nil {
		return
	}
	a.cfg.Manager.EnsureNativeSlotMounted(pluginID, generation, slotID, surfaceID, kind)
}

// UnmountDeclarativeSlot 卸载声明式轻槽位并通知插件 UnmountUI，以便 onDemand 进程恢复 60s 空闲回收。
func (a *ExternalUIAdapter) UnmountDeclarativeSlot(pluginID, surfaceID, reason string) {
	if a == nil || a.cfg.Manager == nil {
		return
	}
	a.cfg.Manager.UnmountNativeSlot(pluginID, surfaceID, reason)
}
