// browser_manager.go 实现零互斥锁多会话浏览器管理器 BrowserManager 的核心 CAS 状态机、
// 每会话 ≤20 页去重开页、3 会话 LRU 保活、句柄解析与无锁单飞建页 ensureTabHandle。
package web

import (
	"context"
	"fmt"
	"maps"
	"plume/internal/app/state/extensions/browserdata"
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
	opGate         chan struct{}
	leases         map[string]*AgentLease
	lastPushedLock browserdata.LockPushSig
	lastPopupLogin *PopupLoginResult
}

func (t *managedTab) clone() *managedTab {
	cp := *t
	if t.lastPopupLogin != nil {
		p := *t.lastPopupLogin
		cp.lastPopupLogin = &p
	}
	if len(t.leases) > 0 {
		cp.leases = make(map[string]*AgentLease, len(t.leases))
		for k, v := range t.leases {
			if v != nil {
				lv := *v
				cp.leases[k] = &lv
			}
		}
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
	agentTabs     map[string]string
	lastTouched   int64
}

func (p *sessionPool) clone() *sessionPool {
	cp := &sessionPool{
		sessionID:     p.sessionID,
		userActiveID:  p.userActiveID,
		agentActiveID: p.agentActiveID,
		agentTabs:     maps.Clone(p.agentTabs),
		lastTouched:   p.lastTouched,
	}
	if cp.agentTabs == nil {
		cp.agentTabs = map[string]string{}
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
	poolResolver    atomic.Pointer[SessionPoolResolver]
	onChangePtr     atomic.Pointer[func()]
	onActivityPtr   atomic.Pointer[func()]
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
	return m.PrepareOpenTabForActor(Lease{}, sessionID, "", AgentActor{}, target, newTab, fromAgent)
}

// PrepareOpenTabWithLease 按指定 Lease 与 SurfaceID 同步预留或更新标签页槽位。
func (m *BrowserManager) PrepareOpenTabWithLease(
	lease Lease,
	sessionID, surfaceID string,
	target ResolvedTarget,
	newTab, fromAgent bool,
) (PreparedOpenTab, error) {
	return m.PrepareOpenTabForActor(lease, sessionID, surfaceID, AgentActor{}, target, newTab, fromAgent)
}

// PrepareOpenTabForActor 按指定 AgentActor 同步预留或复用标签页槽位：
// 多 Agent 并发打开不同网址时各自绑定独立标签，绝不互相覆盖正在操作的页面；Agent 页默认采用桌面视口 1280×800。
func (m *BrowserManager) PrepareOpenTabForActor(
	lease Lease,
	sessionID, surfaceID string,
	actor AgentActor,
	target ResolvedTarget,
	newTab, fromAgent bool,
) (PreparedOpenTab, error) {
	sid, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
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
		prep, existingHandle, prepErr = PreparedOpenTab{}, nil, nil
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
			if fromAgent {
				candID := firstNonEmptyString(pool.agentTabs[normActor.ID], pool.agentActiveID)
				if cand := findTab(pool, candID); cand != nil && !browserdata.OtherAgentOwnsTab(cand.leases, normActor.ID) &&
					(!normLease.Valid() || !cand.lease.Valid() || cand.lease == normLease) {
					tab = cand
				}
			} else if cand := findTab(pool, pool.userActiveID); cand != nil &&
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
			initVP := defaultVP
			if fromAgent {
				initVP = NormalizeViewport(ViewportSpec{Preset: ViewportDesktop, Zoom: defaultVP.Zoom})
			}
			tab = &managedTab{
				id: newTabID, sessionID: sid, lease: normLease, surfaceID: surf, mountSeq: mountSeq,
				target: target, url: target.URL, title: target.DisplayLabel, viewport: initVP,
				opGate: make(chan struct{}, 1),
			}
			pool.tabs = append(pool.tabs, tab)
			createdNewTab = true
		} else {
			if CanonicalURLKey(tab.url) != urlKey {
				tab.lastPopupLogin = nil
			}
			if normLease.Valid() {
				tab.lease, tab.surfaceID, tab.mountSeq = normLease, surf, mountSeq
			}
			tab.target, tab.url = target, target.URL
			if tab.title == "" {
				tab.title = target.DisplayLabel
			}
			if fromAgent && tab.viewport.Preset == ViewportResponsive {
				tab.viewport = NormalizeViewport(ViewportSpec{Preset: ViewportDesktop, Zoom: tab.viewport.Zoom})
			}
		}
		if fromAgent {
			pool.agentTabs[normActor.ID] = tab.id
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
		hydrateTabInfoFromHandle(&prep.Info, existingHandle)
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
	if prep.hadHandle && !createdNow {
		handle.SetAgentMode(prep.fromAgent)
		if err := handle.Load(ctx, prep.target); err != nil {
			return TabInfo{}, nil, err
		}
		if prep.fromAgent && prep.Info.Viewport.Preset != ViewportResponsive {
			_ = handle.SetViewport(ctx, prep.Info.Viewport)
		}
	} else {
		handle.SetAgentMode(prep.fromAgent)
	}
	m.syncTabMeta(prep.sessionID, prep.tabID, handle)
	m.notifyChange()
	info, _ := m.TabInfoByID(prep.sessionID, prep.tabID)
	return info, handle, nil
}

// OpenTab 按会话打开或去重复用标签页。
func (m *BrowserManager) OpenTab(ctx context.Context, sessionID string, target ResolvedTarget, newTab, fromAgent bool) (TabInfo, BrowserPageHandle, error) {
	return m.OpenTabForActor(ctx, Lease{}, sessionID, "", AgentActor{}, target, newTab, fromAgent)
}

// OpenTabWithLease 按租约与表面打开或去重复用标签页，自动强绑定五元组。
func (m *BrowserManager) OpenTabWithLease(
	ctx context.Context, lease Lease, sessionID, surfaceID string,
	target ResolvedTarget, newTab, fromAgent bool,
) (TabInfo, BrowserPageHandle, error) {
	return m.OpenTabForActor(ctx, lease, sessionID, surfaceID, AgentActor{}, target, newTab, fromAgent)
}

// OpenTabForActor 按指定 AgentActor 打开或去重复用标签页。
func (m *BrowserManager) OpenTabForActor(
	ctx context.Context, lease Lease, sessionID, surfaceID string, actor AgentActor,
	target ResolvedTarget, newTab, fromAgent bool,
) (TabInfo, BrowserPageHandle, error) {
	prep, err := m.PrepareOpenTabForActor(lease, sessionID, surfaceID, actor, target, newTab, fromAgent)
	if err != nil {
		return TabInfo{}, nil, err
	}
	return m.CompleteOpenTab(ctx, prep)
}

// ResolveHandle 获取指定会话与标签页的活句柄；若此前被 LRU 卸载则自动按原目标重载。
func (m *BrowserManager) ResolveHandle(ctx context.Context, sessionID, tabID string, forAgent bool) (TabInfo, BrowserPageHandle, error) {
	return m.ResolveHandleForActor(ctx, sessionID, AgentActor{}, tabID, forAgent)
}

// ResolveHandleForActor 按指定 AgentActor 解析活跃或指定标签页句柄，并在休眠态自动重建加载。
func (m *BrowserManager) ResolveHandleForActor(ctx context.Context, sessionID string, actor AgentActor, tabID string, forAgent bool) (TabInfo, BrowserPageHandle, error) {
	sid, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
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
				targetID = firstNonEmptyString(pool.agentTabs[normActor.ID], pool.agentActiveID)
			} else {
				targetID = pool.userActiveID
			}
		}
		tab := findTab(pool, targetID)
		if tab == nil {
			tab = pool.tabs[len(pool.tabs)-1]
		}
		if forAgent {
			pool.agentTabs[normActor.ID] = tab.id
			pool.agentActiveID = tab.id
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
		if curLock := m.TabLockState(sid, tabID); curLock.Locked {
			syncLockToHandles([]BrowserPageHandle{h}, curLock)
		}
		m.notifyChange()
		return h, true, nil
	}
}
