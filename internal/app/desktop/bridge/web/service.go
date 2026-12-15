// Package web 提供 Plume 桌面原生 WebView 宿主桥接层：统一承载零互斥锁安全预渲染沙箱（PreviewHost）、
// 持久化内置浏览器管理与驱动（BrowserManager / MyGoDriver）、本地 HTML 防 TOCTOU 协议、Chrome Cookie 同步与后台搜索池。
//
// service.go 定义零互斥锁桌面 WebView 宿主统一服务 Service 与 ServiceOptions：
// 管理插件租约、表面 MountSeq 递增与移窗回收、桥接回调派发、外链路由与全量关闭。
package web

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

// ServiceOptions 显式注入桌面宿主与壳层回调，严禁在生产结构体中持有 *state.App。
type ServiceOptions struct {
	DataDir             string
	LifeCtx             func() context.Context
	MainWindow          func() *mygo.Window
	DefaultNewWebView   WebViewFactory
	HasAnyWindowFocused func() bool
	ResolveSessionCWD   func(sessionID string) string
	ActiveSessionID     func() string
	// IsSessionReadOnly 判定目标会话是否只读；为 nil 时 fail-closed 按只读拦截 plume.send。
	IsSessionReadOnly    func(sessionID string) bool
	SendSessionMessage   func(ctx context.Context, sessionID, text string) error
	OpenExternalURL      func(rawURL, sessionID string, forceExternal bool) error
	WriteClipboardImage  func(png []byte) error
	CallUI               func(ctx context.Context, fn func()) bool
	PostUI               func(fn func())
	OnPreviewChange      func(sessionID, snapshotID string)
	OnPreviewPublished   func(snap PreviewSnapshot)
	OnBrowserChange      func()
	OnBrowserPageMeta    func(sessionID, tabID string)
	OnBrowserPopupLogin  func(sessionID, tabID string, res PopupLoginResult)
	OnBrowserRevealPanel func(sessionID string)
	OnChromeSyncStatus   func(ChromeSyncStatus)
	PageDriver           PageDriver
	ChromeCookieReader   ChromeCookieReader
	Now                  func() time.Time
	PopupSettle          func(ctx context.Context, opener PopupOpener) (PageSnapshot, error)
}

type surfaceKey struct {
	lease     Lease
	surfaceID string
}

type surfaceEntry struct {
	mountSeq   uint64
	isPanel    bool
	synced     bool
	windowID   string
	popout     bool
	factoryPtr uintptr
	create     WebViewFactory
}

type localTokenEntry struct {
	token      string
	filePath   string
	binding    PageBinding
	boundPage  *mygo.Page
	policyOpts PolicyOptions
}

type serviceState struct {
	activeLeases  map[Lease]struct{}
	revokedLeases map[Lease]struct{}
	surfaces      map[surfaceKey]surfaceEntry
	localTokens   map[string]*localTokenEntry
}

func newServiceState() *serviceState {
	return &serviceState{
		activeLeases:  map[Lease]struct{}{},
		revokedLeases: map[Lease]struct{}{},
		surfaces:      map[surfaceKey]surfaceEntry{},
		localTokens:   map[string]*localTokenEntry{},
	}
}

func (s *serviceState) clone() *serviceState {
	out := &serviceState{
		activeLeases:  maps.Clone(s.activeLeases),
		revokedLeases: maps.Clone(s.revokedLeases),
		surfaces:      maps.Clone(s.surfaces),
		localTokens:   maps.Clone(s.localTokens),
	}
	if out.activeLeases == nil {
		out.activeLeases = map[Lease]struct{}{}
	}
	if out.revokedLeases == nil {
		out.revokedLeases = map[Lease]struct{}{}
	}
	if out.surfaces == nil {
		out.surfaces = map[surfaceKey]surfaceEntry{}
	}
	if out.localTokens == nil {
		out.localTokens = map[string]*localTokenEntry{}
	}
	return out
}

// Service 收归预览沙箱、持久化内置浏览器、Chrome Cookie 同步与后台搜索池的桌面 WebView 宿主服务。
type Service struct {
	opts            ServiceOptions
	lifeCtx         context.Context
	lifeCancel      context.CancelFunc
	closed          atomic.Bool
	st              atomic.Pointer[serviceState]
	driver          PageDriver
	ownedDriver     *MyGoDriver
	previewStore    *PreviewStore
	previewHost     *PreviewHost
	browserSettings *BrowserSettingsStore
	browserMgr      *BrowserManager
	browserSyncer   *ChromeSyncer
	cleanupIndexErr atomic.Pointer[error]
	searchRunner    *SearchRunner
}

// NewService 创建桌面 WebView 宿主统一服务实例。
func NewService(opts ServiceOptions) *Service {
	baseCtx := context.Background()
	if opts.LifeCtx != nil {
		if c := opts.LifeCtx(); c != nil {
			baseCtx = c
		}
	}
	lifeCtx, lifeCancel := context.WithCancel(baseCtx)
	svc := &Service{
		opts:            opts,
		lifeCtx:         lifeCtx,
		lifeCancel:      lifeCancel,
		previewStore:    NewPreviewStore(opts.DataDir),
		browserSettings: NewBrowserSettingsStore(opts.DataDir),
	}
	svc.st.Store(newServiceState())
	if opts.PageDriver != nil {
		svc.driver = opts.PageDriver
	} else {
		drv := NewMyGoDriver(svc)
		svc.ownedDriver = drv
		svc.driver = drv
	}
	svc.previewHost = NewPreviewHost(svc)
	if opts.OnPreviewChange != nil {
		svc.previewStore.SetOnChange(opts.OnPreviewChange)
	}
	svc.browserMgr = NewBrowserManager(svc, svc.driver, svc.browserSettings)
	if opts.OnBrowserChange != nil {
		svc.browserMgr.SetOnChange(opts.OnBrowserChange)
	}
	if svc.ownedDriver != nil {
		svc.ownedDriver.SetApprovedOriginChecker(svc.browserMgr.IsOriginApproved)
	}
	svc.browserSyncer = NewChromeSyncer(opts.ChromeCookieReader, svc.driver)
	if opts.OnChromeSyncStatus != nil {
		svc.browserSyncer.SetOnStatus(opts.OnChromeSyncStatus)
	}
	svc.initChromeCleanupIndex()
	svc.searchRunner = NewSearchRunner(svc)
	return svc
}

// PreviewStore 返回交互网页预览持久化存储。
func (s *Service) PreviewStore() *PreviewStore { return s.previewStore }

// PreviewHost 返回交互网页沙箱 WebView 宿主控制器。
func (s *Service) PreviewHost() *PreviewHost { return s.previewHost }

// BrowserSettings 返回内置浏览器持久化配置存储。
func (s *Service) BrowserSettings() *BrowserSettingsStore { return s.browserSettings }

// BrowserManager 返回内置浏览器多会话标签页与审批管理器。
func (s *Service) BrowserManager() *BrowserManager { return s.browserMgr }

// ChromeSyncer 返回 macOS Chrome Cookie 单向同步调度器。
func (s *Service) ChromeSyncer() *ChromeSyncer { return s.browserSyncer }

// SearchRunner 返回 2 槽后台 WebView 搜索与动态页渲染执行器。
func (s *Service) SearchRunner() *SearchRunner { return s.searchRunner }

// PageDriver 返回当前生效的页面驱动。
func (s *Service) PageDriver() PageDriver { return s.driver }

// PoolStats 返回当前预览活跃 WebView 池的实时占用与硬上限统计。
func (s *Service) PoolStats() PoolStats {
	if s == nil || s.previewHost == nil {
		return PoolStats{MaxChatCards: MaxActiveChatCardWebViews, MaxPanels: MaxActivePanelWebViews}
	}
	return s.previewHost.PoolStats()
}

func (s *Service) now() time.Time {
	if s != nil && s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now()
}

func (s *Service) loadState() *serviceState {
	if cur := s.st.Load(); cur != nil {
		return cur
	}
	return newServiceState()
}

func (s *Service) mutate(fn func(next *serviceState) bool) {
	for {
		cur := s.st.Load()
		base := newServiceState()
		if cur != nil {
			base = cur.clone()
		}
		if !fn(base) {
			return
		}
		if s.st.CompareAndSwap(cur, base) {
			return
		}
	}
}

// RegisterLease 登记一个有效的活跃插件实例租约；已显式撤销的旧租约不可复活。
func (s *Service) RegisterLease(lease Lease) bool {
	norm := lease.Normalize()
	if s == nil || s.closed.Load() || !norm.Valid() {
		return false
	}
	ok := false
	s.mutate(func(next *serviceState) bool {
		ok = false
		if _, revoked := next.revokedLeases[norm]; revoked {
			return false
		}
		next.activeLeases[norm] = struct{}{}
		ok = true
		return true
	})
	return ok
}

// IsLeaseActive 报告给定 (PluginID, InstanceGen) 租约当前是否有效且未被撤销。
func (s *Service) IsLeaseActive(lease Lease) bool {
	norm := lease.Normalize()
	if s == nil || s.closed.Load() || !norm.Valid() {
		return false
	}
	st := s.loadState()
	if _, revoked := st.revokedLeases[norm]; revoked {
		return false
	}
	_, active := st.activeLeases[norm]
	return active
}

// EnsureSurfaceMountSeq 确保指定租约与表面已登记至少为 1 的 MountSeq。
func (s *Service) EnsureSurfaceMountSeq(lease Lease, surfaceID string, isPanel bool) uint64 {
	norm := lease.Normalize()
	surf := strings.TrimSpace(surfaceID)
	if s == nil || s.closed.Load() || !norm.Valid() || surf == "" {
		return 0
	}
	key := surfaceKey{lease: norm, surfaceID: surf}
	var seq uint64
	s.mutate(func(next *serviceState) bool {
		seq = 0
		if _, revoked := next.revokedLeases[norm]; revoked {
			return false
		}
		next.activeLeases[norm] = struct{}{}
		if cur, ok := next.surfaces[key]; ok && cur.mountSeq > 0 {
			seq = cur.mountSeq
			return false
		}
		next.surfaces[key] = surfaceEntry{mountSeq: 1, isPanel: isPanel}
		seq = 1
		return true
	})
	return seq
}

// CurrentSurfaceMountSeq 返回指定租约与表面当前的最新 MountSeq（租约失效或未登记返回 0）。
func (s *Service) CurrentSurfaceMountSeq(lease Lease, surfaceID string) uint64 {
	norm := lease.Normalize()
	surf := strings.TrimSpace(surfaceID)
	if s == nil || s.closed.Load() || !norm.Valid() || surf == "" {
		return 0
	}
	st := s.loadState()
	if _, revoked := st.revokedLeases[norm]; revoked {
		return 0
	}
	if _, active := st.activeLeases[norm]; !active {
		return 0
	}
	return st.surfaces[surfaceKey{lease: norm, surfaceID: surf}].mountSeq
}

// BumpSurfaceMountSeq 递增指定租约与表面的 MountSeq、更新移窗工厂，
// 立即销毁该表面上所有旧 MountSeq 句柄并失效旧协议令牌与回调。
func (s *Service) BumpSurfaceMountSeq(
	lease Lease, surfaceID string, isPanel bool,
	windowID string, popout bool, newWebView WebViewFactory,
) uint64 {
	var ptr uintptr
	if newWebView != nil {
		ptr = reflect.ValueOf(newWebView).Pointer()
	}
	seq, _ := s.syncSurfaceMountSeq(lease, surfaceID, isPanel, 0, windowID, popout, true, ptr, newWebView)
	return seq
}

// SyncSurfaceMountSeq 同步指定租约与表面的窗口归属及 WebView 工厂：
// 首次挂载登记至少为 max(1, minSeq) 的 MountSeq；窗口、弹出态或工厂切换时递增 MountSeq 并立即失效旧句柄与旧令牌。
func (s *Service) SyncSurfaceMountSeq(
	lease Lease, surfaceID string, isPanel bool, minSeq uint64,
	windowID string, popout bool, newWV func(mygo.WebViewOptions) *mygo.WebView,
) (uint64, bool) {
	var ptr uintptr
	var create WebViewFactory
	if newWV != nil {
		ptr = reflect.ValueOf(newWV).Pointer()
		create = func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			if wv := newWV(opts); wv != nil {
				return wv, nil
			}
			return nil, ErrDriverUnavailable
		}
	}
	return s.syncSurfaceMountSeq(lease, surfaceID, isPanel, minSeq, windowID, popout, false, ptr, create)
}

func (s *Service) syncSurfaceMountSeq(
	lease Lease, surfaceID string, isPanel bool, minSeq uint64,
	windowID string, popout, forceBump bool, ptr uintptr, create WebViewFactory,
) (uint64, bool) {
	norm := lease.Normalize()
	surf := strings.TrimSpace(surfaceID)
	winID := strings.TrimSpace(windowID)
	if s == nil || s.closed.Load() || !norm.Valid() || surf == "" {
		return 0, false
	}
	key := surfaceKey{lease: norm, surfaceID: surf}
	var seq uint64
	var changed, promoted bool
	s.mutate(func(next *serviceState) bool {
		seq, changed, promoted = 0, false, false
		if _, revoked := next.revokedLeases[norm]; revoked {
			return false
		}
		next.activeLeases[norm] = struct{}{}
		prev, existed := next.surfaces[key]
		switch {
		case forceBump:
			seq, changed = max(prev.mountSeq, minSeq)+1, true
		case !existed || (!prev.synced && prev.popout == popout):
			seq = max(uint64(1), max(prev.mountSeq, minSeq))
			// 首次主窗 UI 同步若把未同步表面从 EnsureSurfaceMountSeq 晋升到更高 minSeq，保持句柄存活并同步晋升绑定。
			promoted = existed && !prev.synced && !prev.popout && !popout && seq > prev.mountSeq
		case prev.popout != popout ||
			((prev.windowID != "" || winID != "") && prev.windowID != winID) ||
			(prev.windowID == "" && winID == "" && prev.factoryPtr != ptr):
			// 因为 Manager 已作为唯一单调 MountSeq 分配源，调用方传入更高 minSeq 时直接采用不再二次 +1。
			seq, changed = max(minSeq, prev.mountSeq+1), true
		default:
			seq = max(prev.mountSeq, minSeq)
			if seq == prev.mountSeq && prev.isPanel == isPanel && prev.factoryPtr == ptr {
				return false
			}
			// 同窗同弹出态同工厂下关闭并重开面板导致 minSeq 单调前进时，保持主窗活页存活并同步晋升绑定。
			promoted = seq > prev.mountSeq
		}
		if changed || promoted {
			for tok, entry := range next.localTokens {
				if entry.binding.Lease == norm && entry.binding.SurfaceID == surf && entry.binding.MountSeq < seq {
					if changed {
						delete(next.localTokens, tok)
					} else {
						cp := *entry
						cp.binding.MountSeq = seq
						next.localTokens[tok] = &cp
					}
				}
			}
		}
		next.surfaces[key] = surfaceEntry{mountSeq: seq, isPanel: isPanel, synced: true, windowID: winID, popout: popout, factoryPtr: ptr, create: create}
		return true
	})
	if changed {
		if s.previewHost != nil {
			s.previewHost.invalidateSurfaceMountSeq(norm, surf, seq)
		}
		if s.browserMgr != nil {
			s.browserMgr.invalidateSurfaceMountSeq(norm, surf, seq)
		}
	} else if promoted {
		if s.previewHost != nil {
			s.previewHost.promoteSurfaceMountSeq(norm, surf, seq)
		}
		if s.browserMgr != nil {
			s.browserMgr.promoteSurfaceMountSeq(norm, surf, seq)
		}
	}
	return seq, changed
}

func (s *Service) resolveSurfaceFactory(lease Lease, surfaceID string) (WebViewFactory, uint64) {
	st := s.loadState()
	key := surfaceKey{lease: lease.Normalize(), surfaceID: strings.TrimSpace(surfaceID)}
	if entry, ok := st.surfaces[key]; ok {
		if entry.create != nil {
			return entry.create, entry.mountSeq
		}
		return s.opts.DefaultNewWebView, entry.mountSeq
	}
	return s.opts.DefaultNewWebView, 0
}

// RevokeLease 仅撤销精确匹配 (PluginID, InstanceGen) 的租约与资源句柄，绝不误伤其他租约。
func (s *Service) RevokeLease(lease Lease) {
	norm := lease.Normalize()
	if s == nil || !norm.Valid() {
		return
	}
	s.mutate(func(next *serviceState) bool {
		delete(next.activeLeases, norm)
		next.revokedLeases[norm] = struct{}{}
		for k := range next.surfaces {
			if k.lease == norm {
				delete(next.surfaces, k)
			}
		}
		for tok, entry := range next.localTokens {
			if entry.binding.Lease == norm {
				delete(next.localTokens, tok)
			}
		}
		return true
	})
	if s.previewHost != nil {
		s.previewHost.revokeLease(norm)
	}
	if s.browserMgr != nil {
		s.browserMgr.revokeLease(norm)
	}
}

// RevokePlugin 撤销指定插件 ID 下的全部活跃租约与资源句柄。
func (s *Service) RevokePlugin(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if s == nil || pid == "" {
		return
	}
	var matching []Lease
	s.mutate(func(next *serviceState) bool {
		matching = matching[:0]
		changed := false
		for lease := range next.activeLeases {
			if lease.PluginID == pid {
				matching = append(matching, lease)
				delete(next.activeLeases, lease)
				next.revokedLeases[lease] = struct{}{}
				changed = true
			}
		}
		for k := range next.surfaces {
			if k.lease.PluginID == pid {
				delete(next.surfaces, k)
				changed = true
			}
		}
		for tok, entry := range next.localTokens {
			if entry.binding.Lease.PluginID == pid {
				delete(next.localTokens, tok)
				changed = true
			}
		}
		return changed
	})
	for _, lease := range matching {
		if s.previewHost != nil {
			s.previewHost.revokeLease(lease)
		}
		if s.browserMgr != nil {
			s.browserMgr.revokeLease(lease)
		}
	}
}

// OnSessionDeleted 级联清理指定会话的预览快照、浏览器标签、本地令牌与窗口工厂。
func (s *Service) OnSessionDeleted(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return
	}
	s.RevokeLocalHTMLBySession(sid)
	if s.previewStore != nil {
		snaps := s.previewStore.ListForSession(sid)
		ids := make([]string, 0, len(snaps))
		for _, snap := range snaps {
			ids = append(ids, snap.ID)
		}
		if s.previewHost != nil {
			s.previewHost.DisposeSnapshots(ids...)
		}
		_ = s.previewStore.DeleteSession(sid)
	}
	if s.browserMgr != nil {
		s.browserMgr.OnSessionDeleted(sid)
	}
	if s.ownedDriver != nil {
		s.ownedDriver.ClearSessionFactory(sid)
	}
}

// Close 停止后台搜索与同步、撤销全部租约与本地令牌并销毁全部 WebView 句柄。
func (s *Service) Close() {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return
	}
	if activeService.Load() == s {
		activeService.CompareAndSwap(s, nil)
	}
	if s.lifeCancel != nil {
		s.lifeCancel()
	}
	if s.searchRunner != nil {
		s.searchRunner.Close()
	}
	if s.browserSyncer != nil {
		s.browserSyncer.Stop()
	}
	if s.browserMgr != nil {
		s.browserMgr.CloseAll()
	}
	if s.previewHost != nil {
		s.previewHost.DisposeAll()
	}
	s.mutate(func(next *serviceState) bool {
		for lease := range next.activeLeases {
			next.revokedLeases[lease] = struct{}{}
		}
		next.activeLeases = map[Lease]struct{}{}
		next.surfaces = map[surfaceKey]surfaceEntry{}
		next.localTokens = map[string]*localTokenEntry{}
		return true
	})
	if s.driver != nil {
		s.driver.Close()
	}
}

// AuthorizePreviewCaller 按五元组强校验 plume-preview:// 或 /__plume_bridge 请求来源。
func (s *Service) AuthorizePreviewCaller(snapshotID string, caller *mygo.Page, forSend bool) bool {
	if s == nil || s.closed.Load() || s.previewHost == nil {
		return false
	}
	return s.previewHost.AuthorizeCallerPage(snapshotID, caller, forSend)
}

func (s *Service) handleBridgeState(snapshotID string, raw json.RawMessage) error {
	_, err := s.previewStore.UpdateState(snapshotID, raw, true)
	return err
}

func (s *Service) handleBridgeTweak(snapshotID string, schema TweakSchema) error {
	snap, err := s.previewStore.UpdateTweak(snapshotID, schema)
	if err != nil {
		return err
	}
	s.previewHost.MergeTweakDefaults(snapshotID, snap)
	return nil
}

func (s *Service) handleBridgeSend(ctx context.Context, snapshotID, text string) error {
	snap, ok := s.previewStore.Get(snapshotID)
	if !ok {
		return ErrSnapshotNotFound
	}
	trusted := s.previewHost.ConsumeRecentUserGesture(snapshotID, s.now())
	readOnly := s.opts.IsSessionReadOnly == nil || s.opts.IsSessionReadOnly(snap.SessionID)
	cleanText, err := ValidateSend(text, trusted, readOnly)
	if err != nil {
		return err
	}
	if s.opts.SendSessionMessage == nil {
		return ErrSendReadOnly
	}
	return s.opts.SendSessionMessage(ctx, snap.SessionID, cleanText)
}

func (s *Service) handleBridgeError(snapshotID, msg string) {
	s.previewHost.SetLastError(snapshotID, strings.TrimSpace(msg))
}

func (s *Service) policyOptionsFor(sessionID string, extraRoots []string) PolicyOptions {
	opts := PolicyOptions{DataDir: s.opts.DataDir}
	if s.opts.ResolveSessionCWD != nil {
		opts.CWD = s.opts.ResolveSessionCWD(sessionID)
	}
	if len(extraRoots) > 0 {
		opts.ExtraRoots = append([]string(nil), extraRoots...)
	}
	return opts
}

// RouteOpenURL 按严格协议白名单分流外链与本地单 .html，绝不将 file:///smb:///UNC/javascript: 交给系统 OpenExternal。
func (s *Service) RouteOpenURL(ctx context.Context, lease Lease, rawURL, sessionID string, forceExternal bool) error {
	_, isLocalCandidate, err := ValidateOpenURLScheme(rawURL)
	if err != nil {
		return err
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" && s.opts.ActiveSessionID != nil {
		sid = strings.TrimSpace(s.opts.ActiveSessionID())
	}
	if isLocalCandidate {
		if forceExternal {
			return &SchemeBlockedError{Scheme: "file", RawURL: rawURL}
		}
		target, rErr := ResolveTarget(rawURL, s.policyOptionsFor(sid, nil))
		if rErr != nil {
			return rErr
		}
		_, _, oErr := s.browserMgr.OpenTabWithLease(ctx, lease, sid, "", target, true, false)
		return oErr
	}
	if !ShouldRouteExternalLinkInApp(rawURL, s.browserSettings.Get(), forceExternal) {
		if s.opts.OpenExternalURL != nil {
			return s.opts.OpenExternalURL(rawURL, sid, forceExternal)
		}
		return mygo.Shell.OpenExternal(rawURL)
	}
	target, rErr := ResolveTarget(rawURL, s.policyOptionsFor(sid, nil))
	if rErr != nil {
		return rErr
	}
	_, _, oErr := s.browserMgr.OpenTabWithLease(ctx, lease, sid, "", target, true, false)
	return oErr
}
