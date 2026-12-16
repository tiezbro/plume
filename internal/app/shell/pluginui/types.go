// types.go 定义隔离 HTML 插件 WebView 宿主（plume-plugin-ui://）的跨文件共享契约、
// 视图实例与原生 WebView 句柄适配器、目录缓存索引、请求类型与资源上限常量。
package pluginui

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
)

const (
	// PluginUIScheme 是外部插件 HTML 视图专用的隔离内存协议名。
	PluginUIScheme = "plume-plugin-ui"
	// MaxActiveCardWebViews 是单个窗口对话流中同时活跃的插件卡片 WebView 硬上限。
	MaxActiveCardWebViews = 4
	// MaxActivePanelWebViews 是全局右侧面板与左侧独立页同时活跃的插件 WebView LRU 上限。
	MaxActivePanelWebViews = 6
	// MaxBridgeRequestBytes 是单次 /__plume_bridge POST 载荷上限（256 KiB）。
	MaxBridgeRequestBytes = 256 * 1024
	// MaxGestureRequestBytes 是单次 /__plume_gesture POST 载荷上限（4 KiB）。
	MaxGestureRequestBytes = 4 * 1024
	// MaxFileStreamBytes 是 /__plume_file 受控只读文档与媒体预览流单文件上限（16 MiB）。
	MaxFileStreamBytes = 16 * 1024 * 1024
)

var (
	// ErrManagerClosed 表示插件 WebView 管理器已关闭，拒绝继续挂载。
	ErrManagerClosed = errors.New("pluginui manager closed")
	// ErrWebViewUnavailable 表示当前运行环境无可用原生 WebView 后端。
	ErrWebViewUnavailable = errors.New("native webview unavailable")
)

// WebViewHandle 封装隔离插件 WebView 的最小可控句柄，生产由 *mygo.WebView 实装，测试可注入无头假实现。
type WebViewHandle interface {
	WebView() *mygo.WebView
	Page() *mygo.Page
	LoadURL(rawURL string) error
	Eval(js string) error
	IsDestroyed() bool
	Destroy()
}

// WebViewFactory 按目标窗口与隔离参数创建插件 WebView 句柄。
type WebViewFactory func(win *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error)

// ManagerConfig 配置隔离 HTML 插件 WebView 宿主的运行时门面、请求解析、媒体读取与宿主回调。
type ManagerConfig struct {
	Runtime            RuntimeFacade
	HostActionFn       func(ctx context.Context, pluginID string, act uischema.HostAction) (json.RawMessage, error)
	ResolveRequestFn   func(ctx context.Context, pluginID, surfaceID, requestID, decision string, payload json.RawMessage) (json.RawMessage, error)
	ResolveMediaFileFn func(pluginID, surfaceID, mediaRef string) (string, string, error)
	SessionIDFn        func() string
	OnResize           func(surfaceID string, height float32)
	OnError            func(pluginID string, err error)
	OnErrorToast       func(msg string)
	OnInvalidate       func()
	WebViewFactory     WebViewFactory
}

// BridgeRequest 描述隔离页面经 window.plume 向 /__plume_bridge 提交的结构化桥接请求。
type BridgeRequest struct {
	Kind         string          `json:"kind"`
	Method       string          `json:"method,omitempty"`
	Key          string          `json:"key,omitempty"`
	Value        json.RawMessage `json:"value,omitempty"`
	Args         json.RawMessage `json:"args,omitempty"`
	SessionID    string          `json:"sessionId,omitempty"`
	Action       string          `json:"action,omitempty"`
	Target       string          `json:"target,omitempty"`
	Payload      map[string]any  `json:"payload,omitempty"`
	GestureToken string          `json:"gestureToken,omitempty"`
	Height       float64         `json:"height,omitempty"`
	Text         string          `json:"text,omitempty"`
	RequestID    string          `json:"requestId,omitempty"`
	Decision     string          `json:"decision,omitempty"`
}

// SurfaceDescriptor 描述一个待挂载或已挂载的插件 HTML 视图实例。
type SurfaceDescriptor struct {
	PluginID, DisplayName, Generation, SurfaceID, SlotID string
	Slot                                                 uischema.SlotKind
	Entry, Title, Icon, SessionID, DocumentPath          string
	WindowID                                             string
	Popout                                               bool
	NewWebView                                           func(mygo.WebViewOptions) *mygo.WebView
	InitialContext                                       json.RawMessage
	Order                                                int
	PreferredHeight                                      float32
	MultiInstance                                        bool
}

// SlotMeta 记录外部插件经 setBadge/setTitle/setUnread 动态更新的实时槽位与面板元数据。
type SlotMeta struct {
	PluginID   string
	Title      string
	HasTitle   bool
	BadgeCount int
	HasBadge   bool
	Unread     bool
	HasUnread  bool
	mountSeq   uint64
}

// ExternalSlotEntry 描述已启用外部插件声明的单个 UI 槽位元信息，供壳层从目录快照投影传入。
type ExternalSlotEntry struct {
	PluginID     string
	Origin       string
	DisplayName  string
	Generation   string
	EnabledOrder uint64
	Slot         pluginapi.UISlotDecl
	BadgeCount   int
}

// BridgeReceiver 由 Manager 实现并注册给 protocol.go，确保零跨包依赖与无头可测性。
type BridgeReceiver interface {
	AuthorizeCallerPage(pluginID, surfaceID string, caller *mygo.Page) bool
	ResolveStagedFile(pluginID, surfaceID, relPath string) (absPath string, allowed bool)
	OpenUIAsset(pluginID, surfaceID, relPath string) (rc io.ReadCloser, size int64, status int)
	ResolveThemeCSS(pluginID, surfaceID string) string
	ResolveDocumentFile(pluginID, surfaceID, requestedPath string) (absPath string, allowed bool)
	ResolveMediaFile(pluginID, surfaceID, mediaRef string) (absPath, mimeType string, err error)
	IssueGestureToken(pluginID, surfaceID string, caller *mygo.Page, eventType string) (string, error)
	HandleBridgeCall(ctx context.Context, pluginID, surfaceID string, caller *mygo.Page, req BridgeRequest) (json.RawMessage, error)
}

// RuntimeFacade 抽象 pluginui 依赖的最小外部插件运行时能力，支持无头测试注入假后端。
type RuntimeFacade interface {
	StagedUIAssets(pluginID string) (dir, generation string, assets []pluginapi.AssetDigest, ok bool)
	MountUI(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error)
	UnmountUI(ctx context.Context, pluginID, instanceGeneration string, body pluginapi.UIUnmountBody) error
	InvokeUIRPC(ctx context.Context, pluginID, instanceGeneration string, mountSeq uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error)
	InvokeCapability(ctx context.Context, pluginID string, cap pluginapi.Capability, action, sessionID string, payload json.RawMessage) (json.RawMessage, error)
}

type pageBinding struct{ pluginID, surfaceID string }

type surfaceInstance struct {
	desc               SurfaceDescriptor
	instanceGeneration string
	win                *mygo.Window
	handle             WebViewHandle
	page               *mygo.Page
	mountCancel        context.CancelFunc
	mountDone          chan struct{}
	mountErr           error
	mountSeq           uint64
	visible            bool
	ready              bool
	height             float32
	lastUsedSeq        uint64
}

// WebView 返回底层原生 *mygo.WebView（无头假句柄或已销毁时返回 nil）。
func (s *surfaceInstance) WebView() *mygo.WebView {
	if s == nil || s.handle == nil || s.handle.IsDestroyed() {
		return nil
	}
	return s.handle.WebView()
}

// Page 返回该实例绑定的 *mygo.Page。
func (s *surfaceInstance) Page() *mygo.Page {
	if s == nil {
		return nil
	}
	return s.page
}

type realWebViewHandle struct{ wv *mygo.WebView }

func (r realWebViewHandle) WebView() *mygo.WebView { return r.wv }
func (r realWebViewHandle) IsDestroyed() bool      { return r.wv == nil || r.wv.IsDestroyed() }
func (r realWebViewHandle) Page() *mygo.Page {
	if r.wv == nil {
		return nil
	}
	return r.wv.Page()
}
func (r realWebViewHandle) LoadURL(rawURL string) error {
	if pg := r.Page(); pg != nil {
		return pg.LoadURL(rawURL)
	}
	return errors.New("webview page unavailable")
}
func (r realWebViewHandle) Eval(js string) error {
	if pg := r.Page(); pg != nil {
		_, err := pg.Eval(js)
		return err
	}
	return nil
}
func (r realWebViewHandle) Destroy() {
	if r.wv != nil && !r.wv.IsDestroyed() {
		r.wv.Destroy()
	}
}

func isAllowedSurfaceNavigation(pluginID, rawURL string) bool {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, PluginUIScheme) && strings.EqualFold(u.Host, pid)
}

func hardenWebViewPage(wv *mygo.WebView, pluginID string, onError func(string, error)) {
	if wv == nil {
		return
	}
	if pg := wv.Page(); pg != nil {
		pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		// 显式锁定同源导航，既防止 Untrusted 页面跳转外站，也避免 MyGo 单布尔 programmatic 竞态误取消首屏加载。
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e != nil && !isAllowedSurfaceNavigation(pluginID, e.URL) {
				e.PreventDefault()
			}
		})
		if onError != nil {
			pg.OnDidFailLoad(func(loadErr *mygo.LoadError) {
				if loadErr != nil {
					onError(pluginID, fmt.Errorf("webview load failed (%d): %s (%s)", loadErr.Code, loadErr.Description, loadErr.URL))
				}
			})
		}
	}
}

type slotCatalogCache struct {
	hasVersion                 bool
	version                    uint64
	metaVersion                uint64
	invalidationSeq            uint64
	rawLen                     int
	fingerprint                uint64
	byKind                     map[pluginapi.UISlotKind][]ExternalSlotEntry
	byKindPlugin               map[pluginapi.UISlotKind]map[string][]ExternalSlotEntry
	byKey                      map[pluginapi.UISlotKind]map[string]ExternalSlotEntry
	toolIndex                  map[string]ExternalSlotEntry
	requestCardByTool          map[string]ExternalSlotEntry
	requestCardRank            map[string]int
	requestCardByQualifiedTool map[string]ExternalSlotEntry
	requestCardQualifiedRank   map[string]int
	wildcardRequestCard        *ExternalSlotEntry
	codeBlockByLang            map[string]ExternalSlotEntry
	docViewerByExt             map[string]ExternalSlotEntry
	pageSidebarByPageID        map[string]ExternalSlotEntry
	railPages                  []stateplugins.RailPageSpec
	railPagesEN                []stateplugins.RailPageSpec
	railPageSet                map[string]struct{}
	panelSpecs                 []stateplugins.PluginPanelSpec
	panelSpecsEN               []stateplugins.PluginPanelSpec
	panelKindSet               map[string]struct{}
	hasSettingsPlugin          map[string]bool
	selectionSlotCount         int
	queueSlotCount             int
	hasDeliveryRow             bool
	hasConversationCards       bool
	hasWelcomeSlot             bool
	hasRailMeterSlot           bool
}

type slotSurfaceCache struct {
	catalog               *slotCatalogCache
	hasCatalogVer         bool
	catalogVer            uint64
	catalogFP             uint64
	metaVer               uint64
	invalidationSeq       uint64
	surfaceRev            uint64
	accentRGBA            uint32
	settingsNavEntries    []stateplugins.SettingsNavEntry
	envSections           []environment.SectionSnapshot
	sessionBadges         []stateplugins.SidebarBadge
	railMeters            []stateplugins.RailMeterItem
	nativeSettingsPlugins map[string]bool
	composerAboveSig      string
}

type railMeterMountMark struct {
	catalog  *slotCatalogCache
	mountVer uint64
}

func isTakeoverSlot(kind pluginapi.UISlotKind) bool {
	return kind == pluginapi.UISlotTerminalOpener || kind == pluginapi.UISlotTerminalRunner
}

func resolveLiveBadge(metaSnap map[string]SlotMeta, pluginID, slotID string, fallback int) int {
	if len(metaSnap) == 0 {
		return fallback
	}
	raw := strings.TrimSpace(slotID)
	if raw == "" {
		return fallback
	}
	pid := strings.TrimSpace(pluginID)
	if pid != "" && !strings.HasPrefix(raw, externalSlotPrefix) {
		if meta, ok := metaSnap[externalSlotKey(pid, raw)]; ok {
			if meta.HasBadge {
				return meta.BadgeCount
			}
			return fallback
		}
	}
	if meta, ok := metaSnap[raw]; ok && meta.HasBadge {
		return meta.BadgeCount
	}
	return fallback
}

func buildSlotCatalogCache(
	raw []ExternalSlotEntry,
	metaSnap map[string]SlotMeta,
	hasVer bool,
	ver, metaVer, invSeq, fp uint64,
) *slotCatalogCache {
	cache := &slotCatalogCache{
		hasVersion:                 hasVer,
		version:                    ver,
		metaVersion:                metaVer,
		invalidationSeq:            invSeq,
		rawLen:                     len(raw),
		fingerprint:                fp,
		byKind:                     make(map[pluginapi.UISlotKind][]ExternalSlotEntry),
		byKindPlugin:               make(map[pluginapi.UISlotKind]map[string][]ExternalSlotEntry),
		byKey:                      make(map[pluginapi.UISlotKind]map[string]ExternalSlotEntry),
		toolIndex:                  make(map[string]ExternalSlotEntry),
		requestCardByTool:          make(map[string]ExternalSlotEntry),
		requestCardRank:            make(map[string]int),
		requestCardByQualifiedTool: make(map[string]ExternalSlotEntry),
		requestCardQualifiedRank:   make(map[string]int),
		codeBlockByLang:            make(map[string]ExternalSlotEntry),
		docViewerByExt:             make(map[string]ExternalSlotEntry),
		pageSidebarByPageID:        make(map[string]ExternalSlotEntry),
		hasSettingsPlugin:          make(map[string]bool),
	}
	type indexedEntry struct {
		entry ExternalSlotEntry
		idx   int
	}
	byKindIdx := make(map[pluginapi.UISlotKind][]indexedEntry)
	for i, e := range raw {
		if strings.TrimSpace(e.PluginID) != "" && strings.TrimSpace(e.Slot.ID) != "" {
			byKindIdx[e.Slot.Kind] = append(byKindIdx[e.Slot.Kind], indexedEntry{entry: e, idx: i})
		}
	}
	for kind, indexed := range byKindIdx {
		if isTakeoverSlot(kind) {
			// 接管类槽位按显式 Order 升序，同优先级下「后启用/后注册优先」，停用后自动回落前者。
			slices.SortStableFunc(indexed, func(x, y indexedEntry) int {
				return cmp.Or(
					cmp.Compare(x.entry.Slot.Order, y.entry.Slot.Order),
					cmp.Compare(y.entry.EnabledOrder, x.entry.EnabledOrder),
					cmp.Compare(y.idx, x.idx),
					cmp.Compare(y.entry.PluginID, x.entry.PluginID),
					cmp.Compare(y.entry.Slot.ID, x.entry.Slot.ID),
				)
			})
		} else {
			slices.SortStableFunc(indexed, func(x, y indexedEntry) int {
				return cmp.Or(
					cmp.Compare(x.entry.Slot.Order, y.entry.Slot.Order),
					cmp.Compare(x.entry.PluginID, y.entry.PluginID),
					cmp.Compare(x.entry.Slot.ID, y.entry.Slot.ID),
				)
			})
		}
		list := make([]ExternalSlotEntry, len(indexed))
		km := make(map[string]ExternalSlotEntry, len(indexed))
		byPlugin := make(map[string][]ExternalSlotEntry)
		for i, item := range indexed {
			e := item.entry
			e.BadgeCount = resolveLiveBadge(metaSnap, e.PluginID, e.Slot.ID, e.BadgeCount)
			list[i] = e
			km[externalSlotKey(e.PluginID, e.Slot.ID)] = e
			byPlugin[e.PluginID] = append(byPlugin[e.PluginID], e)
		}
		// 锁死所有预编译发布切片的 cap == len，防止调用方 append 覆写共享缓存底层数组。
		for pid, items := range byPlugin {
			byPlugin[pid] = slices.Clip(items)
		}
		list = slices.Clip(list)
		cache.byKind[kind] = list
		cache.byKindPlugin[kind] = byPlugin
		cache.byKey[kind] = km
		indexCompiledSlotKind(cache, kind, list)
	}
	return cache
}

func catalogFingerprint(raw []ExternalSlotEntry) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	putU64 := func(v uint64) {
		binary.LittleEndian.PutUint64(buf[:], v)
		_, _ = h.Write(buf[:])
	}
	putStr := func(s string) {
		putU64(uint64(len(s)))
		_, _ = h.Write([]byte(s))
	}
	putSlice := func(xs []string) {
		putU64(uint64(len(xs)))
		for _, s := range xs {
			putStr(s)
		}
	}
	putU64(uint64(len(raw)))
	for _, e := range raw {
		putStr(e.PluginID)
		putStr(e.Origin)
		putStr(e.DisplayName)
		putStr(e.Generation)
		putStr(string(e.Slot.Kind))
		putStr(e.Slot.ID)
		putStr(e.Slot.Title)
		putStr(e.Slot.Entry)
		putStr(string(e.Slot.Presentation))
		putStr(e.Slot.Icon)
		putStr(e.Slot.PageID)
		putStr(string(e.Slot.NavPlacement))
		putStr(string(e.Slot.DefaultNavSlot))
		putStr(string(e.Slot.SettingsNavGroup))
		putU64(uint64(e.Slot.Order))
		putU64(e.EnabledOrder)
		putU64(uint64(e.BadgeCount))
		if e.Slot.MultiInstance {
			putU64(1)
		}
		putSlice(e.Slot.Tools)
		putSlice(e.Slot.Languages)
		putSlice(e.Slot.Extensions)
	}
	return h.Sum64()
}

func normalizeDescriptor(desc SurfaceDescriptor) (SurfaceDescriptor, error) {
	desc.PluginID, desc.SurfaceID = strings.TrimSpace(desc.PluginID), strings.TrimSpace(desc.SurfaceID)
	desc.SlotID, desc.WindowID = strings.TrimSpace(desc.SlotID), strings.TrimSpace(desc.WindowID)
	desc.InitialContext = bytes.Clone(bytes.TrimSpace(desc.InitialContext))
	if desc.Entry = strings.TrimSpace(desc.Entry); desc.Entry == "" {
		desc.Entry = defaultEntryPath
	}
	if desc.PluginID == "" || desc.SurfaceID == "" {
		return SurfaceDescriptor{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "pluginId and surfaceId are required")
	}
	if !desc.Slot.IsHTMLSurface() {
		return SurfaceDescriptor{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "slot is not an HTML surface slot")
	}
	return desc, nil
}

func isCardSlot(slot uischema.SlotKind) bool {
	switch slot {
	case uischema.SlotToolCard, uischema.SlotRequestCard, uischema.SlotCodeBlock,
		uischema.SlotAgentDelivery, uischema.SlotConversationCard:
		return true
	default:
		return false
	}
}

func descriptorFromEntry(e ExternalSlotEntry, surfaceID string, slot uischema.SlotKind, sessionID string) SurfaceDescriptor {
	return SurfaceDescriptor{
		PluginID: e.PluginID, DisplayName: e.DisplayName, Generation: e.Generation,
		SurfaceID: surfaceID, SlotID: e.Slot.ID, Slot: slot,
		Entry: e.Slot.Entry, Title: firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID), Icon: e.Slot.Icon,
		SessionID: sessionID, Order: e.Slot.Order, MultiInstance: e.Slot.MultiInstance,
	}
}

func sanitizeSurfaceSegment(s string) string {
	var b strings.Builder
	b.Grow(min(len(s), 48))
	for i := 0; i < len(s) && b.Len() < 48; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" || out == "." || out == ".." || strings.Contains(out, "..") {
		return "item"
	}
	return out
}
