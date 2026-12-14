// adapter.go 提供 ExternalUIAdapter 连接隔离 HTML 宿主 Manager 与原生轻槽位 pluginsurface.State，
// 维护按 SlotKind 索引的无锁目录快照缓存，并实现 MyGo 1.0 Retained 主视图挂载、独立页与右侧面板（含副窗）接入。
package pluginui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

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
	_ stateplugins.RailPageContributor              = (*ExternalUIAdapter)(nil)
	_ stateplugins.PanelTabContributor              = (*ExternalUIAdapter)(nil)
	_ stateplugins.PanelTabMetaProvider             = (*ExternalUIAdapter)(nil)
	_ stateplugins.PanelTabCloseGuard               = (*ExternalUIAdapter)(nil)
	_ stateplugins.SettingsContributor              = (*ExternalUIAdapter)(nil)
	_ stateplugins.ExternalSettingsProvider         = (*ExternalUIAdapter)(nil)
	_ stateplugins.ComposerAboveContributor         = (*ExternalUIAdapter)(nil)
	_ stateplugins.ComposerChipContributor          = (*ExternalUIAdapter)(nil)
	_ stateplugins.EnvironmentSectionContributor    = (*ExternalUIAdapter)(nil)
	_ stateplugins.SidebarContributor               = (*ExternalUIAdapter)(nil)
	_ stateplugins.ChatCardContributor              = (*ExternalUIAdapter)(nil)
	_ stateplugins.SelectionActionContributor       = (*ExternalUIAdapter)(nil)
	_ stateplugins.QueueActionContributor           = (*ExternalUIAdapter)(nil)
	_ stateplugins.LinkOpenerContributor            = (*ExternalUIAdapter)(nil)
	_ stateplugins.DeleteNoteContributor            = (*ExternalUIAdapter)(nil)
	_ stateplugins.WelcomeLineContributor           = (*ExternalUIAdapter)(nil)
	_ stateplugins.CodeBlockContributor             = (*ExternalUIAdapter)(nil)
	_ stateplugins.DocumentViewerContributor        = (*ExternalUIAdapter)(nil)
	_ stateplugins.DocumentViewerCleanupContributor = (*ExternalUIAdapter)(nil)
	_ stateplugins.RequestCardContributor           = (*ExternalUIAdapter)(nil)
	_ stateplugins.RequestCardCleanupContributor    = (*ExternalUIAdapter)(nil)
	_ stateplugins.ConversationCardContributor      = (*ExternalUIAdapter)(nil)
	_ stateplugins.ComposerSlotContributor          = (*ExternalUIAdapter)(nil)
	_ stateplugins.TurnSlotContributor              = (*ExternalUIAdapter)(nil)
	_ stateplugins.TerminalOpenerContributor        = (*ExternalUIAdapter)(nil)
	_ stateplugins.TerminalRunnerContributor        = (*ExternalUIAdapter)(nil)
	_ stateplugins.RailMeterContributor             = (*ExternalUIAdapter)(nil)
	_ stateplugins.RailPageSidebarContributor       = (*ExternalUIAdapter)(nil)

	slotIconMap = map[string]*ui.SVG{
		"grid": icons.LayoutGrid, "code": icons.Code2, "terminal": icons.Terminal, "git": icons.GitBranch, "camera": icons.Camera, "scissors": icons.Scissors,
		"settings": icons.Settings, "search": icons.Search, "bell": icons.Bell, "clock": icons.Clock, "folder": icons.FolderOpen, "pin": icons.Pin,
		"file": icons.FileText, "file-text": icons.FileText, "file-search": icons.FileSearch, "globe": icons.Globe, "sparkles": icons.Sparkles,
		"wrench": icons.Wrench, "download": icons.Download, "eraser": icons.Eraser, "house": icons.House, "home": icons.House,
		"server": icons.Server, "images": icons.Images, "rotate-ccw": icons.RotateCcw, "send": icons.Send, "arrow-up-right": icons.ArrowUpRight,
		"eye": icons.Eye, "circle-alert": icons.CircleAlert, "check": icons.Check, "check-circle": icons.CheckCircle, "link": icons.Link2,
		"bot": icons.Bot, "messages-square": icons.MessagesSquare, "git-pull-request": icons.GitPullRequest, "list-checks": icons.ListChecks,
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
	CatalogFn        func() []ExternalSlotEntry
	CatalogVersionFn func() uint64
	OnSlotAction     func(pluginID, slotID, actionID, sessionID string, payload map[string]any)
}

type panelClosePrompt struct {
	pluginID, surfaceID, kind, title, message string
	tabID                                     int
	confirmClose                              func()
}

// ExternalUIAdapter 统一承接外部插件第一层隔离 HTML 视图与第二层原生轻槽位，按标准 Contributor 契约接入桌面壳层。
type ExternalUIAdapter struct {
	cfg         ExternalUIAdapterConfig
	catalog     atomic.Pointer[slotCatalogCache]
	closePrompt atomic.Pointer[panelClosePrompt]
	promptNotif uiNotifier
}

// NewExternalUIAdapter 构造外部插件双层 UI Contributor 适配器。
func NewExternalUIAdapter(cfg ExternalUIAdapterConfig) *ExternalUIAdapter {
	return &ExternalUIAdapter{cfg: cfg}
}

// InvalidateCatalogCache 主动清空按 SlotKind 索引的目录快照缓存，强制下次查询重建。
func (a *ExternalUIAdapter) InvalidateCatalogCache() {
	if a != nil {
		a.catalog.Store(nil)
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
		ok := a.renderHTMLSurfaceBranch(r, mgr, desc, title, width, heightAttr, occluded, fallback)
		if firstRun {
			firstRun, initialOK = false, ok
		}
	})
	return initialOK
}

func (a *ExternalUIAdapter) renderHTMLSurfaceBranch(
	r ui.Reader[theme.Palette], mgr *Manager, desc SurfaceDescriptor, title string,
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
		ui.WebView(inst.WebView()).Key("ext-wv-"+desc.SurfaceID).Style(wAttr, heightAttr)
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

// RailPages 汇总外部插件声明的 page 槽位并透传实时动态角标计数，无声明时返回 nil。
func (a *ExternalUIAdapter) RailPages(_ locales.Messages) (out []stateplugins.RailPageSpec) {
	entries := a.slotsByKind(pluginapi.UISlotPage, "")
	if len(entries) == 0 {
		return nil
	}
	out = make([]stateplugins.RailPageSpec, 0, len(entries))
	for _, e := range entries {
		t := firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID)
		out = append(out, stateplugins.RailPageSpec{
			ID:             externalSlotKey(e.PluginID, e.Slot.ID),
			Title:          t,
			Tooltip:        t,
			Icon:           resolveSlotIcon(e.Slot.Icon),
			BadgeCount:     e.BadgeCount,
			Order:          e.Slot.Order,
			NavPlacement:   stateplugins.RailNavPlacement(e.Slot.NavPlacement),
			DefaultNavSlot: stateplugins.RailNavSlot(e.Slot.DefaultNavSlot),
		})
	}
	return out
}

// BuildRailPage 渲染目标外部插件独立主舞台页面（支持隔离 HTML 或 host_native 原生视图）。
func (a *ExternalUIAdapter) BuildRailPage(_ locales.Messages, pageID string, width, height float32) {
	if e, ok := a.findSlot(pluginapi.UISlotPage, pageID); ok {
		if e.Slot.Presentation == pluginapi.PresentationHostNative {
			a.renderHostNativeView(a.nativeViewCtxFromEntry(e, pageID, "", "", nil, width, height, nil))
			return
		}
		a.mountPane("ext-rail-page-"+pageID, descriptorFromEntry(e, pageID, uischema.SlotPage, ""), width, height)
	}
}

// PanelSpecs 汇总外部插件声明的 panel 槽位，无声明时返回 nil。
func (a *ExternalUIAdapter) PanelSpecs(_ locales.Messages) (out []stateplugins.PluginPanelSpec) {
	entries := a.slotsByKind(pluginapi.UISlotPanel, "")
	if len(entries) == 0 {
		return nil
	}
	out = make([]stateplugins.PluginPanelSpec, 0, len(entries))
	for _, e := range entries {
		out = append(out, stateplugins.PluginPanelSpec{
			Kind: externalSlotKey(e.PluginID, e.Slot.ID), Title: firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID),
			Description: e.DisplayName, Icon: resolveSlotIcon(e.Slot.Icon), Multiple: e.Slot.MultiInstance, Order: e.Slot.Order,
		})
	}
	return out
}

// BuildPanelBody 渲染右侧面板或独立副窗中的外部插件标签页内容（支持隔离 HTML 或 host_native 原生视图）。
func (a *ExternalUIAdapter) BuildPanelBody(_ locales.Messages, req stateplugins.PanelBodyReq) {
	if e, ok := a.findSlot(pluginapi.UISlotPanel, req.Kind); ok && req.Shown {
		sid := panelSurfaceID(req.Kind, req.TabID, e.Slot.MultiInstance)
		sessID := firstNonEmptyStr(req.SessionID, req.OwnerSessionID)
		if e.Slot.Presentation == pluginapi.PresentationHostNative {
			nvCtx := a.nativeViewCtxFromEntry(e, sid, sessID, "", nil, req.PanelW, req.PanelH, nil)
			nvCtx.TabID = req.TabID
			nvCtx.Shown = req.Shown
			nvCtx.Popout = req.Popout
			nvCtx.WindowID = strings.TrimSpace(req.WindowID)
			nvCtx.CWD = strings.TrimSpace(req.CWD)
			nvCtx.PanelW = req.PanelW
			nvCtx.NewWebView = req.NewWebView
			a.renderHostNativeView(nvCtx)
			return
		}
		desc := descriptorFromEntry(e, sid, uischema.SlotPanel, sessID)
		desc.Popout, desc.WindowID, desc.NewWebView = req.Popout, strings.TrimSpace(req.WindowID), req.NewWebView
		a.mountPane("ext-panel-body-"+sid, desc, 0, req.PanelH)
	}
}

// CleanupPanelTab 在关闭外部插件面板标签页时立即销毁对应 WebView、清理关闭守卫状态并通知 UnmountUI。
func (a *ExternalUIAdapter) CleanupPanelTab(tabID int, kind string) {
	if a == nil || !strings.HasPrefix(kind, externalSlotPrefix) {
		return
	}
	if cur := a.closePrompt.Load(); cur != nil && cur.tabID == tabID && cur.kind == kind && a.closePrompt.CompareAndSwap(cur, nil) {
		a.promptNotif.Notify()
	}
	if a.cfg.Manager != nil {
		tabSID := fmt.Sprintf("%s:%d", kind, tabID)
		a.cfg.Manager.UnmountSurface(tabSID, "panel_closed")
		a.cfg.Manager.UnmountSurface(kind, "panel_closed")
		// 同步清理 host_native 面板实例与实时载荷，防止关闭标签后残留挂载状态。
		a.cfg.Manager.UnmountNativeView(tabSID, "panel_closed")
		a.cfg.Manager.UnmountNativeView(kind, "panel_closed")
	}
}

// PanelConsumesEscape 在存在挂起关闭确认框时优先消费 Escape，避免直接关窗。
func (a *ExternalUIAdapter) PanelConsumesEscape(tabID int, kind string) bool {
	if a == nil || !strings.HasPrefix(kind, externalSlotPrefix) {
		return false
	}
	cur := a.closePrompt.Load()
	return cur != nil && cur.tabID == tabID && cur.kind == kind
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
	cur := a.catalog.Load()
	if a.cfg.CatalogVersionFn != nil {
		ver := a.cfg.CatalogVersionFn()
		if cur != nil && cur.hasVersion && cur.version == ver {
			return cur
		}
		raw := a.cfg.CatalogFn()
		next := buildSlotCatalogCache(raw, true, ver, catalogFingerprint(raw))
		a.catalog.Store(next)
		return next
	}
	if raw := a.cfg.CatalogFn(); len(raw) == 0 {
		if cur != nil && cur.rawLen == 0 {
			return cur
		}
		empty := &slotCatalogCache{}
		a.catalog.Store(empty)
		return empty
	} else if fp := catalogFingerprint(raw); cur != nil && !cur.hasVersion && cur.rawLen == len(raw) && cur.fingerprint == fp {
		return cur
	} else {
		next := buildSlotCatalogCache(raw, false, 0, fp)
		a.catalog.Store(next)
		return next
	}
}

func (a *ExternalUIAdapter) slotsByKind(kind pluginapi.UISlotKind, pluginID string) []ExternalSlotEntry {
	snap := a.catalogSnapshot()
	if snap == nil || len(snap.byKind[kind]) == 0 {
		return nil
	}
	if pluginID == "" {
		return a.withLiveBadges(snap.byKind[kind])
	}
	var out []ExternalSlotEntry
	for _, e := range snap.byKind[kind] {
		if e.PluginID == pluginID {
			out = append(out, a.applyLiveBadge(e))
		}
	}
	return out
}

func (a *ExternalUIAdapter) withLiveBadges(items []ExternalSlotEntry) []ExternalSlotEntry {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.hasSlotMeta() {
		return items
	}
	out := make([]ExternalSlotEntry, len(items))
	for i, e := range items {
		out[i] = a.applyLiveBadge(e)
	}
	return out
}

func (a *ExternalUIAdapter) applyLiveBadge(e ExternalSlotEntry) ExternalSlotEntry {
	if a != nil && a.cfg.Manager != nil {
		e.BadgeCount = a.cfg.Manager.SlotBadgeCount(e.PluginID, e.Slot.ID, e.BadgeCount)
	}
	return e
}

func (a *ExternalUIAdapter) findSlot(kind pluginapi.UISlotKind, key string) (ExternalSlotEntry, bool) {
	if snap := a.catalogSnapshot(); snap != nil {
		if e, ok := snap.byKey[kind][key]; ok {
			return a.applyLiveBadge(e), true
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
			if pid, local, hasSlash := strings.Cut(toolName, "/"); hasSlash && pid != "" && local != "" {
				if e, ok := snap.toolIndex[local]; ok && e.PluginID == pid {
					return e, true
				}
			}
		}
	}
	return ExternalSlotEntry{}, false
}

func (a *ExternalUIAdapter) nativeViewCtxFromEntry(
	e ExternalSlotEntry, surfaceID, sessionID, paneID string, initCtx json.RawMessage,
	width, height float32, fallback func(),
) NativeViewContext {
	return NativeViewContext{
		Manager:        a.cfg.Manager,
		PluginID:       e.PluginID,
		DisplayName:    e.DisplayName,
		Generation:     e.Generation,
		SlotID:         e.Slot.ID,
		SurfaceID:      surfaceID,
		Slot:           e.Slot.Kind,
		Kind:           e.Slot.NativeView,
		SessionID:      sessionID,
		PaneID:         paneID,
		Title:          firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID),
		Icon:           e.Slot.Icon,
		InitialContext: initCtx,
		Width:          width,
		Height:         height,
		BuildFallback:  fallback,
	}
}

func (a *ExternalUIAdapter) renderHostNativeView(nvCtx NativeViewContext) bool {
	if a == nil || a.cfg.Manager == nil {
		if nvCtx.BuildFallback != nil {
			nvCtx.BuildFallback()
		}
		return false
	}
	renderer, ok := a.cfg.Manager.LookupNativeView(NativeViewKey{Slot: nvCtx.Slot, Kind: nvCtx.Kind})
	if !ok {
		if nvCtx.BuildFallback != nil {
			nvCtx.BuildFallback()
		}
		return false
	}
	a.cfg.Manager.EnsureNativeViewMounted(nvCtx)
	renderer(nvCtx)
	return true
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
