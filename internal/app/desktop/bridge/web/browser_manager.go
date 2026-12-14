// browser_manager.go 实现零互斥锁多会话浏览器管理器 BrowserManager 的核心 CAS 状态机、
// 每会话 ≤20 页去重开页、3 会话 LRU 保活、句柄解析与无锁单飞建页 ensureTabHandle。
package web

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type managedTab struct {
	id             string
	sessionID      string
	lease          Lease
	surfaceID      string
	mountSeq       uint64
	target         ResolvedTarget
	url            string
	title          string
	viewport       ViewportSpec
	handle         BrowserPageHandle
	loaded         bool
	creating       bool
	createDone     chan struct{}
	gen            uint64
	lastPopupLogin *PopupLoginResult
}

func (t *managedTab) clone() *managedTab {
	cp := *t
	if t.lastPopupLogin != nil {
		p := *t.lastPopupLogin
		cp.lastPopupLogin = &p
	}
	return &cp
}

func (t *managedTab) pageBinding(mountSeq uint64) PageBinding {
	seq := mountSeq
	if seq == 0 {
		seq = t.mountSeq
	}
	return PageBinding{
		Lease:      t.lease,
		SessionID:  t.sessionID,
		ResourceID: t.id,
		SurfaceID:  t.surfaceID,
		MountSeq:   seq,
	}
}

type sessionPool struct {
	sessionID     string
	tabs          []*managedTab
	userActiveID  string
	agentActiveID string
	lastTouched   int64
}

func (p *sessionPool) clone() *sessionPool {
	cp := &sessionPool{
		sessionID:     p.sessionID,
		userActiveID:  p.userActiveID,
		agentActiveID: p.agentActiveID,
		lastTouched:   p.lastTouched,
	}
	if len(p.tabs) > 0 {
		cp.tabs = make([]*managedTab, len(p.tabs))
		for i, t := range p.tabs {
			cp.tabs[i] = t.clone()
		}
	}
	return cp
}

type browserManagerState struct {
	epoch               uint64
	sessions            map[string]*sessionPool
	turnActive          map[string]bool
	agentLocks          map[string]AgentLockState
	approvedOrigins     map[string]map[string]struct{}
	approvedFiles       map[string]map[string]struct{}
	approvedEvalOrigins map[string]map[string]struct{}
}

func newBrowserManagerState() *browserManagerState {
	return &browserManagerState{
		sessions:            map[string]*sessionPool{},
		turnActive:          map[string]bool{},
		agentLocks:          map[string]AgentLockState{},
		approvedOrigins:     map[string]map[string]struct{}{},
		approvedFiles:       map[string]map[string]struct{}{},
		approvedEvalOrigins: map[string]map[string]struct{}{},
	}
}

func cloneNestedSet(src map[string]map[string]struct{}) map[string]map[string]struct{} {
	out := make(map[string]map[string]struct{}, len(src))
	for k, inner := range src {
		out[k] = maps.Clone(inner)
	}
	return out
}

func (s *browserManagerState) clone() *browserManagerState {
	out := &browserManagerState{
		epoch:               s.epoch,
		sessions:            make(map[string]*sessionPool, len(s.sessions)),
		turnActive:          maps.Clone(s.turnActive),
		agentLocks:          maps.Clone(s.agentLocks),
		approvedOrigins:     cloneNestedSet(s.approvedOrigins),
		approvedFiles:       cloneNestedSet(s.approvedFiles),
		approvedEvalOrigins: cloneNestedSet(s.approvedEvalOrigins),
	}
	for sid, pool := range s.sessions {
		if pool != nil {
			out.sessions[sid] = pool.clone()
		}
	}
	if out.turnActive == nil {
		out.turnActive = map[string]bool{}
	}
	if out.agentLocks == nil {
		out.agentLocks = map[string]AgentLockState{}
	}
	return out
}

// BrowserManager 采用纯 CAS 写时复制管理所有会话的标签页、双视角、20 页去重与 3 会话 LRU 保活。
type BrowserManager struct {
	svc             *Service
	settings        *BrowserSettingsStore
	driverPtr       atomic.Pointer[PageDriver]
	st              atomic.Pointer[browserManagerState]
	touchSeq        atomic.Int64
	nextTabSeq      atomic.Int64
	onChangePtr     atomic.Pointer[func()]
	onTabRevoke     atomic.Pointer[func(sessionID, tabID string)]
	onSessionRevoke atomic.Pointer[func(sessionID string)]
	onAllRevoke     atomic.Pointer[func()]
	stableWait      atomic.Pointer[func(ctx context.Context, h BrowserPageHandle, maxWait time.Duration) (PageSnapshot, error)]
}

// NewBrowserManager 构造零互斥锁的内置浏览器标签与审批管理器。
func NewBrowserManager(svc *Service, driver PageDriver, settings *BrowserSettingsStore) *BrowserManager {
	if settings == nil {
		settings = NewBrowserSettingsStore("")
	}
	m := &BrowserManager{svc: svc, settings: settings}
	m.st.Store(newBrowserManagerState())
	if driver != nil {
		d := driver
		m.driverPtr.Store(&d)
	}
	return m
}

// SetDriver 替换或延迟绑定底层页面驱动。
func (m *BrowserManager) SetDriver(driver PageDriver) {
	if driver == nil {
		m.driverPtr.Store(nil)
		return
	}
	d := driver
	m.driverPtr.Store(&d)
}

func (m *BrowserManager) driver() PageDriver {
	if ptr := m.driverPtr.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// SetOnChange 注册标签集合或状态变更通知回调。
func (m *BrowserManager) SetOnChange(fn func()) {
	if fn == nil {
		m.onChangePtr.Store(nil)
		return
	}
	cp := fn
	m.onChangePtr.Store(&cp)
}

func (m *BrowserManager) notifyChange() {
	if ptr := m.onChangePtr.Load(); ptr != nil && *ptr != nil {
		(*ptr)()
	}
}

// SetRevokeCallbacks 注册在关闭标签、删除会话或全量关闭时的额外吊销回调。
func (m *BrowserManager) SetRevokeCallbacks(onTab func(sessionID, tabID string), onSession func(sessionID string), onAll func()) {
	if onTab == nil {
		m.onTabRevoke.Store(nil)
	} else {
		cp := onTab
		m.onTabRevoke.Store(&cp)
	}
	if onSession == nil {
		m.onSessionRevoke.Store(nil)
	} else {
		cp := onSession
		m.onSessionRevoke.Store(&cp)
	}
	if onAll == nil {
		m.onAllRevoke.Store(nil)
	} else {
		cp := onAll
		m.onAllRevoke.Store(&cp)
	}
}

// Settings 返回绑定的浏览器设置存储。
func (m *BrowserManager) Settings() *BrowserSettingsStore { return m.settings }

func (m *BrowserManager) loadState() *browserManagerState {
	if cur := m.st.Load(); cur != nil {
		return cur
	}
	return newBrowserManagerState()
}

func (m *BrowserManager) mutate(fn func(next *browserManagerState) bool) {
	for {
		cur := m.st.Load()
		next := newBrowserManagerState()
		if cur != nil {
			next = cur.clone()
		}
		if !fn(next) {
			return
		}
		if m.st.CompareAndSwap(cur, next) {
			return
		}
	}
}

// PrepareOpenTab 同步预留或更新标签页槽位（不绑定特定插件租约，供常规无头调用）。
func (m *BrowserManager) PrepareOpenTab(sessionID string, target ResolvedTarget, newTab, fromAgent bool) (PreparedOpenTab, error) {
	return m.PrepareOpenTabWithLease(Lease{}, sessionID, "", target, newTab, fromAgent)
}

// PrepareOpenTabWithLease 按指定 Lease 与 SurfaceID 同步预留或更新标签页槽位。
func (m *BrowserManager) PrepareOpenTabWithLease(
	lease Lease,
	sessionID, surfaceID string,
	target ResolvedTarget,
	newTab, fromAgent bool,
) (PreparedOpenTab, error) {
	sid := normalizeSessionID(sessionID)
	normLease := lease.Normalize()
	surf := strings.TrimSpace(surfaceID)
	var mountSeq uint64
	if normLease.Valid() {
		if surf == "" {
			surf = "browser-panel:" + sid
		}
		if m.svc == nil {
			return PreparedOpenTab{}, ErrLeaseRevoked
		}
		mountSeq = m.svc.EnsureSurfaceMountSeq(normLease, surf, true)
		if mountSeq == 0 {
			return PreparedOpenTab{}, ErrLeaseRevoked
		}
	}
	if m.driver() == nil {
		return PreparedOpenTab{}, ErrDriverUnavailable
	}
	urlKey := CanonicalURLKey(target.URL)
	defaultVP := m.defaultViewport()
	var (
		prep           PreparedOpenTab
		existingHandle BrowserPageHandle
		prepErr        error
		newTabID       string
	)
	m.mutate(func(next *browserManagerState) bool {
		prep = PreparedOpenTab{}
		existingHandle = nil
		prepErr = nil
		pool := ensurePool(next, sid)
		pool.lastTouched = m.touchSeq.Add(1)
		if fromAgent {
			next.turnActive[sid] = true
		}
		var tab *managedTab
		for _, existing := range pool.tabs {
			if urlKey != "" && CanonicalURLKey(existing.url) == urlKey &&
				(!normLease.Valid() || !existing.lease.Valid() || existing.lease == normLease) {
				tab = existing
				break
			}
		}
		if tab == nil && !newTab {
			activeID := pool.userActiveID
			if fromAgent {
				activeID = pool.agentActiveID
			}
			if cand := findTab(pool, activeID); cand != nil &&
				(!normLease.Valid() || !cand.lease.Valid() || cand.lease == normLease) {
				tab = cand
			}
		}
		createdNewTab := false
		prevUser, prevAgent := pool.userActiveID, pool.agentActiveID
		if tab == nil {
			if len(pool.tabs) >= MaxTabsPerSession {
				prepErr = ErrTabLimitReached
				return false
			}
			if newTabID == "" {
				newTabID = fmt.Sprintf("tab-%d", m.nextTabSeq.Add(1))
			}
			tab = &managedTab{
				id: newTabID, sessionID: sid, lease: normLease, surfaceID: surf, mountSeq: mountSeq,
				target: target, url: target.URL, title: target.DisplayLabel, viewport: defaultVP,
			}
			pool.tabs = append(pool.tabs, tab)
			createdNewTab = true
		} else {
			if CanonicalURLKey(tab.url) != urlKey {
				tab.lastPopupLogin = nil
			}
			if normLease.Valid() {
				tab.lease = normLease
				tab.surfaceID = surf
				tab.mountSeq = mountSeq
			}
			tab.target = target
			tab.url = target.URL
			if tab.title == "" {
				tab.title = target.DisplayLabel
			}
		}
		if fromAgent {
			pool.agentActiveID = tab.id
			if pool.userActiveID == "" {
				pool.userActiveID = tab.id
			}
		} else {
			pool.userActiveID = tab.id
		}
		var info TabInfo
		info, existingHandle = tabToInfo(pool, tab)
		prep = PreparedOpenTab{
			Info: info, sessionID: sid, tabID: tab.id, target: target,
			fromAgent: fromAgent, hadHandle: existingHandle != nil, createdNewTab: createdNewTab,
			prevUserActive: prevUser, prevAgentActive: prevAgent, toEvict: evictExcessSessions(next),
		}
		return true
	})
	if prepErr != nil {
		return PreparedOpenTab{}, prepErr
	}
	if existingHandle != nil {
		prep.Info.Loading = existingHandle.IsLoading()
	}
	m.notifyChange()
	return prep, nil
}

// CompleteOpenTab 完成预留标签页的句柄创建、模式同步、导航加载与状态刷新。
func (m *BrowserManager) CompleteOpenTab(ctx context.Context, prep PreparedOpenTab) (TabInfo, BrowserPageHandle, error) {
	closeBrowserHandles(prep.toEvict)
	handle, createdNow, err := m.ensureTabHandle(
		ctx, prep.sessionID, prep.tabID, prep.target, prep.fromAgent,
		prep.createdNewTab, prep.prevUserActive, prep.prevAgentActive,
	)
	if err != nil {
		return TabInfo{}, nil, err
	}
	handle.SetAgentMode(prep.fromAgent)
	if prep.hadHandle && !createdNow {
		if err := handle.Load(ctx, prep.target); err != nil {
			return TabInfo{}, nil, err
		}
	}
	m.syncTabMeta(prep.sessionID, prep.tabID, handle)
	m.notifyChange()
	info, _ := m.TabInfoByID(prep.sessionID, prep.tabID)
	return info, handle, nil
}

// OpenTab 按会话打开或去重复用标签页。
func (m *BrowserManager) OpenTab(ctx context.Context, sessionID string, target ResolvedTarget, newTab, fromAgent bool) (TabInfo, BrowserPageHandle, error) {
	prep, err := m.PrepareOpenTab(sessionID, target, newTab, fromAgent)
	if err != nil {
		return TabInfo{}, nil, err
	}
	return m.CompleteOpenTab(ctx, prep)
}

// OpenTabWithLease 按租约与表面打开或去重复用标签页，自动强绑定五元组。
func (m *BrowserManager) OpenTabWithLease(
	ctx context.Context, lease Lease, sessionID, surfaceID string,
	target ResolvedTarget, newTab, fromAgent bool,
) (TabInfo, BrowserPageHandle, error) {
	prep, err := m.PrepareOpenTabWithLease(lease, sessionID, surfaceID, target, newTab, fromAgent)
	if err != nil {
		return TabInfo{}, nil, err
	}
	return m.CompleteOpenTab(ctx, prep)
}

// ResolveHandle 获取指定会话与标签页的活句柄；若此前被 LRU 卸载则自动按原目标重载。
func (m *BrowserManager) ResolveHandle(ctx context.Context, sessionID, tabID string, forAgent bool) (TabInfo, BrowserPageHandle, error) {
	sid := normalizeSessionID(sessionID)
	var (
		target     ResolvedTarget
		resolvedID string
		toEvict    []BrowserPageHandle
		notFound   bool
	)
	m.mutate(func(next *browserManagerState) bool {
		notFound, toEvict = false, nil
		pool := next.sessions[sid]
		if pool == nil || len(pool.tabs) == 0 {
			notFound = true
			return false
		}
		pool.lastTouched = m.touchSeq.Add(1)
		if forAgent {
			next.turnActive[sid] = true
		}
		targetID := strings.TrimSpace(tabID)
		if targetID == "" {
			if forAgent {
				targetID = pool.agentActiveID
			} else {
				targetID = pool.userActiveID
			}
		}
		tab := findTab(pool, targetID)
		if tab == nil {
			tab = pool.tabs[len(pool.tabs)-1]
		}
		target, resolvedID = tab.target, tab.id
		toEvict = evictExcessSessions(next)
		return true
	})
	if notFound {
		return TabInfo{}, nil, ErrTabNotFound
	}
	closeBrowserHandles(toEvict)

	handle, _, err := m.ensureTabHandle(ctx, sid, resolvedID, target, forAgent, false, "", "")
	if err != nil {
		return TabInfo{}, nil, err
	}
	handle.SetAgentMode(forAgent)
	m.syncTabMeta(sid, resolvedID, handle)
	info, _ := m.TabInfoByID(sid, resolvedID)
	return info, handle, nil
}

func (m *BrowserManager) ensureTabHandle(
	ctx context.Context, sid, tabID string, target ResolvedTarget, fromAgent bool,
	rollbackOnFail bool, prevUserActive, prevAgentActive string,
) (BrowserPageHandle, bool, error) {
	for {
		var (
			existing    BrowserPageHandle
			waitCh      chan struct{}
			doneCh      chan struct{}
			createEpoch uint64
			createGen   uint64
			curTarget   ResolvedTarget
			binding     PageBinding
			claimErr    error
		)
		drv := m.driver()
		m.mutate(func(next *browserManagerState) bool {
			existing, waitCh, claimErr = nil, nil, nil
			pool := next.sessions[sid]
			tab := findTab(pool, tabID)
			if tab == nil {
				claimErr = ErrTabNotFound
				return false
			}
			if tab.handle != nil {
				existing = tab.handle
				return false
			}
			if tab.creating {
				waitCh = tab.createDone
				return false
			}
			if drv == nil {
				claimErr = ErrDriverUnavailable
				if rollbackOnFail {
					rollbackNewTab(pool, tab.id, prevUserActive, prevAgentActive)
					return true
				}
				return false
			}
			mountSeq := tab.mountSeq
			if tab.lease.Valid() {
				if m.svc == nil || !m.svc.IsLeaseActive(tab.lease) {
					claimErr = ErrLeaseRevoked
				} else if mountSeq = m.svc.CurrentSurfaceMountSeq(tab.lease, tab.surfaceID); mountSeq == 0 {
					claimErr = ErrLeaseRevoked
				}
				if claimErr != nil {
					if rollbackOnFail {
						rollbackNewTab(pool, tab.id, prevUserActive, prevAgentActive)
						return true
					}
					return false
				}
				tab.mountSeq = mountSeq
			}
			if doneCh == nil {
				doneCh = make(chan struct{})
			}
			tab.creating = true
			tab.createDone = doneCh
			createEpoch, createGen = next.epoch, tab.gen
			curTarget = tab.target
			if curTarget.URL == "" {
				curTarget = target
			}
			binding = tab.pageBinding(mountSeq)
			return true
		})
		if existing != nil {
			return existing, false, nil
		}
		if claimErr != nil {
			return nil, false, claimErr
		}
		if waitCh != nil {
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, false, ctx.Err()
			}
		}

		var closeOnce sync.Once
		closeDone := func() { closeOnce.Do(func() { close(doneCh) }) }

		var polOpts PolicyOptions
		var factory WebViewFactory
		if m.svc != nil {
			polOpts = m.svc.policyOptionsFor(sid, curTarget.AllowedRoots)
			if binding.Lease.Valid() && binding.SurfaceID != "" {
				factory, _ = m.svc.resolveSurfaceFactory(binding.Lease, binding.SurfaceID)
			}
		}
		h, err := drv.NewBrowserPage(ctx, BrowserPageCreateRequest{
			Binding: binding, Target: curTarget, PolicyOpts: polOpts, Factory: factory, FromAgent: fromAgent,
		})

		var (
			rolledBack, stale, retryGen bool
			reusedHandle                BrowserPageHandle
			vp                          ViewportSpec
			latestTarget                ResolvedTarget
			postEvict                   []BrowserPageHandle
		)
		m.mutate(func(next *browserManagerState) bool {
			rolledBack, stale, retryGen = false, false, false
			reusedHandle, postEvict = nil, nil
			pool := next.sessions[sid]
			tab := findTab(pool, tabID)
			if tab != nil && tab.createDone == doneCh {
				tab.creating = false
				tab.createDone = nil
			}
			if err != nil {
				if rollbackOnFail && next.epoch == createEpoch && tab != nil && tab.handle == nil && tab.gen == createGen {
					rollbackNewTab(pool, tab.id, prevUserActive, prevAgentActive)
					rolledBack = true
				}
				return tab != nil
			}
			leaseOK := !binding.Lease.Valid() || (m.svc != nil &&
				m.svc.IsLeaseActive(binding.Lease) &&
				m.svc.CurrentSurfaceMountSeq(binding.Lease, binding.SurfaceID) == binding.MountSeq)
			stillAlive := next.epoch == createEpoch && tab != nil && leaseOK
			if !stillAlive || tab.gen != createGen || tab.handle != nil {
				stale = true
				if stillAlive && tab.gen == createGen && tab.handle != nil {
					reusedHandle = tab.handle
				} else if stillAlive && tab.gen != createGen {
					retryGen = true
				}
				return tab != nil
			}
			tab.handle = h
			tab.loaded = true
			vp, latestTarget = tab.viewport, tab.target
			postEvict = evictExcessSessions(next)
			return true
		})
		closeDone()

		if err != nil {
			if rolledBack {
				m.notifyChange()
			}
			return nil, false, err
		}
		if stale {
			if h != nil {
				h.Close()
			}
			if reusedHandle != nil {
				return reusedHandle, false, nil
			}
			if retryGen {
				continue
			}
			return nil, false, ErrTabNotFound
		}
		closeBrowserHandles(postEvict)
		if latestTarget.URL != "" && latestTarget.URL != curTarget.URL {
			_ = h.Load(ctx, latestTarget)
		}
		if vp.Preset != ViewportResponsive || vp.Zoom != 1.0 || vp.Width > 0 {
			_ = h.SetViewport(ctx, vp)
		}
		if curLock := m.AgentLock(sid); curLock.Locked {
			syncLockToHandles([]BrowserPageHandle{h}, curLock)
		}
		m.notifyChange()
		return h, true, nil
	}
}
