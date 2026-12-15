// browser_manager_ops.go 实现 BrowserManager 的标签查询、不抢视角切换、关闭、视口更新、
// 正文稳定等待、面板只读快照、轮次保活查询、登录弹窗回写与风险维度审批回写。
package web

import (
	"context"
	"slices"
	"strings"
	"time"

	"plume/internal/app/state/extensions/browserdata"
)

// hydrateTabInfoFromHandle 在状态快照外从无锁页面句柄同步最新加载态、实际地址、网页标题与音频态，
// 避免页面跳转或 SPA 标题更新后标签页仍滞留在初始创建时的占位 URL。
func hydrateTabInfoFromHandle(info *TabInfo, h BrowserPageHandle) {
	if info == nil || h == nil {
		return
	}
	info.Loading = h.IsLoading()
	if u := strings.TrimSpace(h.URL()); u != "" && !strings.HasPrefix(u, LocalScheme+"://") {
		info.URL = u
	}
	if title := strings.TrimSpace(h.Title()); title != "" {
		info.Title = title
	}
	if mp, ok := h.(MediaControlPage); ok && mp != nil {
		info.Audible = mp.IsAudible()
		info.AudioMuted = mp.IsAudioMuted()
	}
}

// ListTabs 返回指定会话工作区的所有标签页快照（纯无锁读取元数据，再采样句柄最新状态）。
func (m *BrowserManager) ListTabs(sessionID string) []TabInfo {
	pool := m.loadState().sessions[m.resolvePoolSID(sessionID)]
	if pool == nil || len(pool.tabs) == 0 {
		return nil
	}
	out := make([]TabInfo, len(pool.tabs))
	for i, t := range pool.tabs {
		info, h := tabToInfo(pool, t)
		hydrateTabInfoFromHandle(&info, h)
		out[i] = info
	}
	return out
}

// TabInfoByID 返回单个标签页只读快照。
func (m *BrowserManager) TabInfoByID(sessionID, tabID string) (TabInfo, bool) {
	pool := m.loadState().sessions[m.resolvePoolSID(sessionID)]
	t := findTab(pool, tabID)
	if t == nil {
		return TabInfo{}, false
	}
	info, h := tabToInfo(pool, t)
	hydrateTabInfoFromHandle(&info, h)
	return info, true
}

// TryResolveHandle 非阻塞解析指定会话与标签页的当前句柄与状态快照，专供 UI 帧安全读取。
func (m *BrowserManager) TryResolveHandle(sessionID, tabID string) (TabInfo, BrowserPageHandle, bool, bool) {
	pool := m.loadState().sessions[m.resolvePoolSID(sessionID)]
	if pool == nil || len(pool.tabs) == 0 {
		return TabInfo{}, nil, false, false
	}
	targetID := strings.TrimSpace(tabID)
	if targetID == "" {
		targetID = pool.userActiveID
	}
	t := findTab(pool, targetID)
	if t == nil {
		t = pool.tabs[len(pool.tabs)-1]
	}
	info, h := tabToInfo(pool, t)
	needsReload := h == nil && !t.creating
	hydrateTabInfoFromHandle(&info, h)
	return info, h, needsReload, true
}

func (m *BrowserManager) promoteSurfaceMountSeq(lease Lease, surfaceID string, newSeq uint64) {
	var toPromote []interface{ promoteMountSeq(uint64) }
	m.mutate(func(next *browserManagerState) bool {
		toPromote = toPromote[:0]
		changed := false
		for _, pool := range next.sessions {
			for _, t := range pool.tabs {
				if t.lease == lease && t.surfaceID == surfaceID && t.mountSeq < newSeq {
					t.mountSeq = newSeq
					if p, ok := t.handle.(interface{ promoteMountSeq(uint64) }); ok && p != nil {
						toPromote = append(toPromote, p)
					}
					changed = true
				}
			}
		}
		return changed
	})
	for _, p := range toPromote {
		p.promoteMountSeq(newSeq)
	}
}

// HandleByID 返回指定标签页当前已加载的底层句柄（不触发自动重载）。
func (m *BrowserManager) HandleByID(sessionID, tabID string) BrowserPageHandle {
	t := findTab(m.loadState().sessions[m.resolvePoolSID(sessionID)], tabID)
	if t == nil {
		return nil
	}
	return t.handle
}

// ReloadTabHandle 关闭旧句柄并按原地址重建 WebView（用于弹出独立窗或收回主面板时重载）。
func (m *BrowserManager) ReloadTabHandle(ctx context.Context, sessionID, tabID string) (TabInfo, BrowserPageHandle, error) {
	sid := m.resolvePoolSID(sessionID)
	var old BrowserPageHandle
	found := false
	m.mutate(func(next *browserManagerState) bool {
		old, found = nil, false
		t := findTab(next.sessions[sid], tabID)
		if t == nil {
			return false
		}
		found = true
		old = t.handle
		t.gen++
		t.handle, t.loaded = nil, false
		t.lastPushedLock = browserdata.LockPushSig{}
		return true
	})
	if !found {
		return TabInfo{}, nil, ErrTabNotFound
	}
	if old != nil {
		old.Close()
	}
	return m.ResolveHandle(ctx, sid, tabID, false)
}

// SwitchTab 切换目标页；forAgent 为 true 时仅切换 Agent 目标页，绝不抢占用户当前可见标签页。
func (m *BrowserManager) SwitchTab(sessionID, tabID string, forAgent bool) (TabInfo, error) {
	return m.SwitchTabForActor(sessionID, AgentActor{}, tabID, forAgent)
}

// SwitchTabForActor 为指定 AgentActor 切换目标标签页，绝不抢占用户或其他并行 Agent 的目标视角。
func (m *BrowserManager) SwitchTabForActor(sessionID string, actor AgentActor, tabID string, forAgent bool) (TabInfo, error) {
	sid, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	var (
		info  TabInfo
		h     BrowserPageHandle
		found bool
	)
	m.mutate(func(next *browserManagerState) bool {
		info, h, found = TabInfo{}, nil, false
		pool := next.sessions[sid]
		t := findTab(pool, tabID)
		if t == nil {
			return false
		}
		found = true
		pool.lastTouched = m.touchSeq.Add(1)
		if forAgent {
			if pool.agentTabs == nil {
				pool.agentTabs = map[string]string{}
			}
			pool.agentTabs[normActor.ID] = t.id
			pool.agentActiveID = t.id
		} else {
			pool.userActiveID = t.id
		}
		info, h = tabToInfo(pool, t)
		return true
	})
	if !found {
		return TabInfo{}, ErrTabNotFound
	}
	hydrateTabInfoFromHandle(&info, h)
	m.notifyChange()
	return info, nil
}

// CloseTab 关闭并销毁单个标签页（先吊销 plume-local 令牌、仅释放该页租约，保留其他并发标签页的 Agent 锁态）。
func (m *BrowserManager) CloseTab(sessionID, tabID string) error {
	sid := m.resolvePoolSID(sessionID)
	if findTab(m.loadState().sessions[sid], tabID) == nil {
		return ErrTabNotFound
	}
	if m.svc != nil {
		m.svc.RevokeLocalHTMLByTab(sid, tabID)
	}
	var (
		found     bool
		removedID string
		handle    BrowserPageHandle
		syncs     []tabLockSyncItem
	)
	m.mutate(func(next *browserManagerState) bool {
		found, removedID, handle = false, "", nil
		syncs = syncs[:0]
		pool := next.sessions[sid]
		if pool == nil {
			return false
		}
		idx := -1
		for i, t := range pool.tabs {
			if t.id == tabID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return false
		}
		found = true
		removed := pool.tabs[idx]
		removedID = removed.id
		handle = removed.handle
		pool.tabs = append(pool.tabs[:idx], pool.tabs[idx+1:]...)
		fallback := fallbackTabID(pool.tabs, idx)
		if pool.userActiveID == removed.id {
			pool.userActiveID = fallback
		}
		if pool.agentActiveID == removed.id {
			pool.agentActiveID = fallback
		}
		for aid, mapped := range pool.agentTabs {
			if mapped == removed.id {
				if fallback != "" {
					pool.agentTabs[aid] = fallback
				} else {
					delete(pool.agentTabs, aid)
				}
			}
		}
		if len(removed.leases) > 0 {
			clear(removed.leases)
			if _, item := collectTabLockSync(removed, "tab_closed"); item != nil {
				syncs = append(syncs, *item)
			}
		}
		if prev, ok := next.agentLocks[sid]; ok && prev.Locked && (prev.TabID == removed.id || len(pool.tabs) == 0) {
			delete(next.agentLocks, sid)
		}
		refreshSessionLockSummary(next, sid)
		if !hasAnyPoolLease(pool) {
			delete(next.turnActive, sid)
		}
		return true
	})
	if !found {
		return ErrTabNotFound
	}
	pushTabLockSyncs(syncs)
	if ptr := m.onTabRevoke.Load(); ptr != nil && *ptr != nil {
		(*ptr)(sid, removedID)
	}
	if handle != nil {
		handle.Close()
	}
	m.notifyChange()
	return nil
}

// UpdateViewportNonBlocking 在 UI 主线程安全记录标签页视口与缩放配置（零阻塞）。
func (m *BrowserManager) UpdateViewportNonBlocking(sessionID, tabID string, vp ViewportSpec) (TabInfo, BrowserPageHandle, bool) {
	defaultZoom := m.defaultViewport().Zoom
	sid := m.resolvePoolSID(sessionID)
	var (
		info  TabInfo
		h     BrowserPageHandle
		found bool
	)
	m.mutate(func(next *browserManagerState) bool {
		info, h, found = TabInfo{}, nil, false
		pool := next.sessions[sid]
		if pool == nil {
			return false
		}
		targetID := strings.TrimSpace(tabID)
		if targetID == "" {
			targetID = pool.userActiveID
		}
		t := findTab(pool, targetID)
		if t == nil {
			return false
		}
		found = true
		t.viewport = preserveZoomIfUnset(vp, t.viewport.Zoom, defaultZoom)
		info, h = tabToInfo(pool, t)
		return true
	})
	if !found {
		return TabInfo{}, nil, false
	}
	hydrateTabInfoFromHandle(&info, h)
	m.notifyChange()
	return info, h, true
}

// UpdateViewport 记录并应用标签页视口与缩放配置。
func (m *BrowserManager) UpdateViewport(ctx context.Context, sessionID, tabID string, vp ViewportSpec, forAgent bool) (TabInfo, error) {
	return m.UpdateViewportForActor(ctx, sessionID, AgentActor{}, tabID, vp, forAgent)
}

// UpdateViewportForActor 为指定 AgentActor 更新并应用目标标签页视口与缩放配置。
func (m *BrowserManager) UpdateViewportForActor(ctx context.Context, sessionID string, actor AgentActor, tabID string, vp ViewportSpec, forAgent bool) (TabInfo, error) {
	info, handle, err := m.ResolveHandleForActor(ctx, sessionID, actor, tabID, forAgent)
	if err != nil {
		return TabInfo{}, err
	}
	norm := preserveZoomIfUnset(vp, info.Viewport.Zoom, m.defaultViewport().Zoom)
	if err := handle.SetViewport(ctx, norm); err != nil {
		return TabInfo{}, err
	}
	sid := m.resolvePoolSID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		t := findTab(next.sessions[sid], info.ID)
		if t == nil {
			return false
		}
		t.viewport = norm
		return true
	})
	m.notifyChange()
	updated, _ := m.TabInfoByID(sid, info.ID)
	return updated, nil
}

// WaitStable 在最长 maxWait（默认 5 秒）内等待页面正文稳定并返回最新快照；
// 真实 WebView 句柄优先使用 QuickProbePage 无回流轻探针，稳定后再执行单次完整快照。
func (m *BrowserManager) WaitStable(ctx context.Context, h BrowserPageHandle, maxWait time.Duration) (PageSnapshot, error) {
	if h == nil {
		return PageSnapshot{}, ErrDriverUnavailable
	}
	if maxWait <= 0 {
		maxWait = time.Duration(DefaultStableWaitMs) * time.Millisecond
	}
	if fnPtr := m.stableWait.Load(); fnPtr != nil && *fnPtr != nil {
		return (*fnPtr)(ctx, h, maxWait)
	}
	if qp, ok := h.(QuickProbePage); ok && qp != nil {
		return waitStableWithQuickProbe(ctx, h, qp, maxWait)
	}
	return waitStableBySnapshot(ctx, h, maxWait)
}

func (m *BrowserManager) syncTabMeta(sid, tabID string, h BrowserPageHandle) {
	if h == nil {
		return
	}
	u := strings.TrimSpace(h.URL())
	title := strings.TrimSpace(h.Title())
	m.mutate(func(next *browserManagerState) bool {
		t := findTab(next.sessions[sid], tabID)
		if t == nil {
			return false
		}
		changed := false
		if u != "" && !strings.HasPrefix(u, LocalScheme+"://") && t.url != u {
			t.url = u
			changed = true
		}
		if title != "" && t.title != title {
			t.title = title
			changed = true
		}
		return changed
	})
}

func (m *BrowserManager) defaultViewport() ViewportSpec {
	zoom := 1.0
	if m.settings != nil {
		zoom = m.settings.Get().DefaultZoom
	}
	return NormalizeViewport(ViewportSpec{Zoom: zoom})
}

func loadedHandlesInState(st *browserManagerState, sid string) []BrowserPageHandle {
	pool := st.sessions[sid]
	if pool == nil || len(pool.tabs) == 0 {
		return nil
	}
	out := make([]BrowserPageHandle, 0, len(pool.tabs))
	for _, t := range pool.tabs {
		if t.handle != nil {
			out = append(out, t.handle)
		}
	}
	return out
}

func syncLockToHandles(handles []BrowserPageHandle, st AgentLockState) {
	for _, h := range handles {
		if sp, ok := h.(AgentLockSyncPage); ok && sp != nil {
			sp.SyncAgentLock(st)
		}
	}
}

func preserveZoomIfUnset(vp ViewportSpec, currentZoom, defaultZoom float64) ViewportSpec {
	if vp.Zoom <= 0 {
		if currentZoom > 0 {
			vp.Zoom = currentZoom
		} else {
			vp.Zoom = defaultZoom
		}
	}
	return NormalizeViewport(vp)
}

// ResolveSessionForTab 根据首选会话与目标 tabID 解析实际归属会话（优先首选会话，再扫描温会话）。
func (m *BrowserManager) ResolveSessionForTab(preferredSID, tabID string) string {
	sid, tid := strings.TrimSpace(preferredSID), strings.TrimSpace(tabID)
	if tid == "" || m == nil {
		return sid
	}
	if sid != "" {
		if _, ok := m.TabInfoByID(sid, tid); ok {
			return sid
		}
	}
	for _, cand := range m.WarmSessionIDs() {
		if _, ok := m.TabInfoByID(cand, tid); ok {
			return cand
		}
	}
	return sid
}

// ResolveControlHandle 非阻塞解析指定标签或活跃标签的原生页面句柄（供 DevTools / StopLoading / Inspect 等控制调用）。
func (m *BrowserManager) ResolveControlHandle(sid, tabID string) (BrowserPageHandle, string) {
	if m == nil {
		return nil, ""
	}
	if tid := strings.TrimSpace(tabID); tid != "" {
		if h := m.HandleByID(sid, tid); h != nil {
			return h, tid
		}
	}
	if info, h, _, ok := m.TryResolveHandle(sid, tabID); ok && h != nil {
		return h, info.ID
	}
	return nil, ""
}

// UserNavigate 为用户主动触发的后退/前进/刷新/崩溃恢复/休眠唤醒提供非阻塞路径，
// 绝不加 Agent 锁、绝不触发跨源审批或 MarkTurnUsingBrowser。
func (m *BrowserManager) UserNavigate(ctx context.Context, sessionID, tabID, action string) (TabInfo, BrowserPageHandle, error) {
	_, _, needsReload, _ := m.TryResolveHandle(sessionID, tabID)
	info, handle, err := m.ResolveHandle(ctx, sessionID, tabID, false)
	if err != nil {
		return TabInfo{}, nil, err
	}
	switch action {
	case "back":
		if nb, ok := handle.(interface{ GoBackNonBlocking() }); ok {
			nb.GoBackNonBlocking()
		} else if _, err := handle.Act(ctx, ActRequest{Action: "back"}); err != nil {
			return TabInfo{}, nil, err
		}
	case "forward":
		if nb, ok := handle.(interface{ GoForwardNonBlocking() }); ok {
			nb.GoForwardNonBlocking()
		} else if _, err := handle.Act(ctx, ActRequest{Action: "forward"}); err != nil {
			return TabInfo{}, nil, err
		}
	case "reload":
		if cp, ok := handle.(interface {
			IsCrashed() bool
			RecoverCrash()
		}); ok && cp.IsCrashed() {
			cp.RecoverCrash()
		} else if needsReload {
			// 休眠标签已由 ResolveHandle 完成重建加载，避免二次刷新。
		} else if nb, ok := handle.(interface{ ReloadNonBlocking() }); ok {
			nb.ReloadNonBlocking()
		} else if _, err := handle.Act(ctx, ActRequest{Action: "reload"}); err != nil {
			return TabInfo{}, nil, err
		}
	}
	return info, handle, nil
}

// ApproveByKind 按风险维度（eval / local_file / navigation）回写对应会话白名单，避免不同权限维度串台。
func (m *BrowserManager) ApproveByKind(sid, origin, kind string, polOpts PolicyOptions) {
	if m == nil || strings.TrimSpace(origin) == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "eval":
		m.ApproveEvalOrigin(sid, origin)
	case "local_file":
		if tgt, err := ResolveTarget(origin, polOpts); err == nil && tgt.LocalPath != "" {
			m.ApproveFile(sid, tgt.LocalPath)
			return
		}
		m.ApproveFile(sid, origin)
	default:
		if tgt, err := ResolveTarget(origin, polOpts); err == nil && tgt.Kind == TargetLocalHTML && tgt.LocalPath != "" {
			m.ApproveFile(sid, tgt.LocalPath)
			return
		}
		m.ApproveOrigin(sid, origin)
	}
}

// SnapshotSessionTabs 返回指定会话池下全部内置浏览器网页标签的只读快照，供 <workspace_panel_state> 动态采样。
func (m *BrowserManager) SnapshotSessionTabs(sessionID string) []BrowserPanelTabSnap {
	if m == nil {
		return nil
	}
	tabs := m.ListTabs(sessionID)
	if len(tabs) == 0 {
		return nil
	}
	out := make([]BrowserPanelTabSnap, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, BrowserPanelTabSnap{
			TabID: t.ID, Title: strings.TrimSpace(t.Title), URL: strings.TrimSpace(t.URL),
			LocalPath: strings.TrimSpace(t.LocalPath), Active: t.ActiveForUser,
			Loading: t.Loading || t.Creating, ViewportLabel: browserdata.FormatViewportSnapLabel(t.Viewport),
			AgentCount: len(t.ActiveAgents),
		})
	}
	return out
}

// WarmSessionIDs 返回当前至少有 1 个已加载 WebView 的会话 ID 列表。
func (m *BrowserManager) WarmSessionIDs() []string {
	var ids []string
	for sid, pool := range m.loadState().sessions {
		for _, t := range pool.tabs {
			if t.loaded && t.handle != nil {
				ids = append(ids, sid)
				break
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// IsTurnActive 返回指定会话工作区当前是否处于 Agent 轮次保活状态。
func (m *BrowserManager) IsTurnActive(sessionID string) bool {
	return m.loadState().turnActive[m.resolvePoolSID(sessionID)]
}

// MarkTurnUsingBrowser 标记指定会话工作区在当前轮次中正在使用浏览器，确保不被 LRU 卸载。
func (m *BrowserManager) MarkTurnUsingBrowser(sessionID string) {
	sid := m.resolvePoolSID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		next.turnActive[sid] = true
		if pool := next.sessions[sid]; pool != nil {
			pool.lastTouched = m.touchSeq.Add(1)
		}
		return true
	})
}

// RecordPopupLoginResult 记录登录弹窗关闭后的回写结果并同步来源页元数据。
func (m *BrowserManager) RecordPopupLoginResult(sessionID, tabID string, res PopupLoginResult) {
	sid := m.resolvePoolSID(sessionID)
	changed := false
	m.mutate(func(next *browserManagerState) bool {
		changed = false
		t := findTab(next.sessions[sid], tabID)
		if t == nil {
			return false
		}
		cp := res
		t.lastPopupLogin = &cp
		if u := strings.TrimSpace(res.OpenerURL); u != "" && !strings.HasPrefix(u, LocalScheme+"://") {
			t.url = u
		}
		if title := strings.TrimSpace(res.OpenerTitle); title != "" {
			t.title = title
		}
		changed = true
		return true
	})
	if changed {
		m.notifyChange()
	}
}

// LastPopupLoginResult 返回指定标签页最近一次登录弹窗回写结果快照。
func (m *BrowserManager) LastPopupLoginResult(sessionID, tabID string) (PopupLoginResult, bool) {
	t := findTab(m.loadState().sessions[m.resolvePoolSID(sessionID)], tabID)
	if t == nil || t.lastPopupLogin == nil {
		return PopupLoginResult{}, false
	}
	return *t.lastPopupLogin, true
}

// ClearPopupLoginResult 清除指定标签页已消费或因新导航失效的登录弹窗回写快照。
func (m *BrowserManager) ClearPopupLoginResult(sessionID, tabID string) {
	sid := m.resolvePoolSID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		t := findTab(next.sessions[sid], tabID)
		if t == nil || t.lastPopupLogin == nil {
			return false
		}
		t.lastPopupLogin = nil
		return true
	})
}

// SilenceSessionMedia 对指定工作区池内所有已加载标签页立即硬件静音并暂停音视频播放。
func (m *BrowserManager) SilenceSessionMedia(sessionID string) {
	if m == nil {
		return
	}
	for _, h := range loadedHandlesInState(m.loadState(), m.resolvePoolSID(sessionID)) {
		if mp, ok := h.(MediaControlPage); ok && mp != nil {
			mp.PauseAndMuteMedia()
		}
	}
}

// RestoreSessionMediaMute 在浏览器面板重新回到可见状态时，恢复未由用户手动静音的标签页音频通道。
func (m *BrowserManager) RestoreSessionMediaMute(sessionID string) {
	if m == nil {
		return
	}
	for _, h := range loadedHandlesInState(m.loadState(), m.resolvePoolSID(sessionID)) {
		if mp, ok := h.(MediaControlPage); ok && mp != nil {
			mp.RestoreHiddenMute()
		}
	}
}

// ToggleTabAudioMute 切换单个标签页的用户级静音状态（对应标签页扬声器按钮）。
func (m *BrowserManager) ToggleTabAudioMute(sessionID, tabID string) bool {
	if m == nil {
		return false
	}
	if mp, ok := m.HandleByID(sessionID, tabID).(MediaControlPage); ok && mp != nil {
		next := !mp.IsAudioMuted()
		mp.SetUserMuted(next)
		m.notifyActivity()
		return next
	}
	return false
}
