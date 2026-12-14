// browser_manager_ops.go 实现 BrowserManager 的标签查询、不抢视角切换、关闭、视口更新、
// 正文稳定等待、条件轮询与批量动作视觉节拍控制。
package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ListTabs 返回指定会话的所有标签页快照（纯无锁读取元数据，再采样 Loading 状态）。
func (m *BrowserManager) ListTabs(sessionID string) []TabInfo {
	pool := m.loadState().sessions[normalizeSessionID(sessionID)]
	if pool == nil || len(pool.tabs) == 0 {
		return nil
	}
	out := make([]TabInfo, len(pool.tabs))
	for i, t := range pool.tabs {
		info, h := tabToInfo(pool, t)
		if h != nil {
			info.Loading = h.IsLoading()
		}
		out[i] = info
	}
	return out
}

// TabInfoByID 返回单个标签页只读快照。
func (m *BrowserManager) TabInfoByID(sessionID, tabID string) (TabInfo, bool) {
	pool := m.loadState().sessions[normalizeSessionID(sessionID)]
	t := findTab(pool, tabID)
	if t == nil {
		return TabInfo{}, false
	}
	info, h := tabToInfo(pool, t)
	if h != nil {
		info.Loading = h.IsLoading()
	}
	return info, true
}

// TryResolveHandle 非阻塞解析指定会话与标签页的当前句柄与状态快照，专供 UI 帧安全读取。
func (m *BrowserManager) TryResolveHandle(sessionID, tabID string) (TabInfo, BrowserPageHandle, bool, bool) {
	pool := m.loadState().sessions[normalizeSessionID(sessionID)]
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
	if h != nil {
		info.Loading = h.IsLoading()
	}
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
	t := findTab(m.loadState().sessions[normalizeSessionID(sessionID)], tabID)
	if t == nil {
		return nil
	}
	return t.handle
}

// ReloadTabHandle 关闭旧句柄并按原地址重建 WebView（用于弹出独立窗或收回主面板时重载）。
func (m *BrowserManager) ReloadTabHandle(ctx context.Context, sessionID, tabID string) (TabInfo, BrowserPageHandle, error) {
	sid := normalizeSessionID(sessionID)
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
		t.handle = nil
		t.loaded = false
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
	sid := normalizeSessionID(sessionID)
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
	if h != nil {
		info.Loading = h.IsLoading()
	}
	m.notifyChange()
	return info, nil
}

// CloseTab 关闭并销毁单个标签页，先吊销其 plume-local 令牌再移除标签页杜绝并发放行窗口。
func (m *BrowserManager) CloseTab(sessionID, tabID string) error {
	sid := normalizeSessionID(sessionID)
	if findTab(m.loadState().sessions[sid], tabID) == nil {
		return ErrTabNotFound
	}
	if m.svc != nil {
		m.svc.RevokeLocalHTMLByTab(sid, tabID)
	}
	var (
		found         bool
		removedID     string
		handle        BrowserPageHandle
		releasedLock  bool
		unlockHandles []BrowserPageHandle
	)
	m.mutate(func(next *browserManagerState) bool {
		found, removedID, handle = false, "", nil
		releasedLock, unlockHandles = false, nil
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
		if pool.userActiveID == removed.id {
			pool.userActiveID = fallbackTabID(pool.tabs, idx)
		}
		if pool.agentActiveID == removed.id {
			pool.agentActiveID = fallbackTabID(pool.tabs, idx)
		}
		if curLock, locked := next.agentLocks[sid]; locked && (curLock.TabID == removed.id || len(pool.tabs) == 0) {
			releasedLock, unlockHandles = clearLockInState(next, sid)
		}
		return true
	})
	if !found {
		return ErrTabNotFound
	}
	if releasedLock {
		syncLockToHandles(unlockHandles, AgentLockState{Locked: false, Reason: "tab_closed"})
	}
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
	sid := normalizeSessionID(sessionID)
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
	if h != nil {
		info.Loading = h.IsLoading()
	}
	m.notifyChange()
	return info, h, true
}

// UpdateViewport 记录并应用标签页视口与缩放配置。
func (m *BrowserManager) UpdateViewport(ctx context.Context, sessionID, tabID string, vp ViewportSpec, forAgent bool) (TabInfo, error) {
	info, handle, err := m.ResolveHandle(ctx, sessionID, tabID, forAgent)
	if err != nil {
		return TabInfo{}, err
	}
	norm := preserveZoomIfUnset(vp, info.Viewport.Zoom, m.defaultViewport().Zoom)
	if err := handle.SetViewport(ctx, norm); err != nil {
		return TabInfo{}, err
	}
	sid := normalizeSessionID(sessionID)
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

// WaitStable 在最长 maxWait（默认 5 秒）内等待页面正文稳定并返回最新快照。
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
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	var (
		lastSnap         PageSnapshot
		collectedDialogs []DialogRecord
		lastSig          string
		stableHits       int
	)
	attachDialogs := func(snap PageSnapshot) PageSnapshot {
		if len(collectedDialogs) > 0 {
			snap.Dialogs = append([]DialogRecord(nil), collectedDialogs...)
		}
		return snap
	}
	sample := func() (PageSnapshot, bool, error) {
		snap, err := h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
		if err != nil {
			return PageSnapshot{}, false, err
		}
		if len(snap.Dialogs) > 0 {
			collectedDialogs = append(collectedDialogs, snap.Dialogs...)
		}
		lastSnap = attachDialogs(snap)
		sig := fmt.Sprintf("%s|%d|%d", snap.Title, snap.TotalChars, len(snap.Elements))
		hasRealContent := snap.TotalChars > 0 || len(snap.Elements) > 0 || hasRealPageTitle(snap.Title, snap.URL)
		if !h.IsLoading() && sig == lastSig && hasRealContent {
			stableHits++
			if stableHits >= 2 {
				return lastSnap, true, nil
			}
		} else {
			lastSig = sig
			stableHits = 0
		}
		return lastSnap, false, nil
	}
	if snap, done, err := sample(); err != nil {
		return PageSnapshot{}, err
	} else if done {
		return snap, nil
	}
	for {
		select {
		case <-ctx.Done():
			return attachDialogs(lastSnap), ctx.Err()
		case <-deadline.C:
			return attachDialogs(lastSnap), nil
		case <-ticker.C:
			if snap, done, err := sample(); err != nil {
				return attachDialogs(lastSnap), err
			} else if done {
				return snap, nil
			}
		}
	}
}

func hasRealPageTitle(title, rawURL string) bool {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return false
	}
	_, origin, host, ok := NormalizeOrigin(rawURL)
	if !ok {
		return true
	}
	return !strings.EqualFold(trimmed, origin) && !strings.EqualFold(trimmed, host) && !strings.EqualFold(trimmed, rawURL)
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

func clearLockInState(st *browserManagerState, sid string) (bool, []BrowserPageHandle) {
	cur, ok := st.agentLocks[sid]
	delete(st.agentLocks, sid)
	if !ok || !cur.Locked {
		return false, nil
	}
	return true, loadedHandlesInState(st, sid)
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

// RunWaitForCondition 按 50ms 周期轮询条件是否就绪（支持 ctx 随时取消）。
func RunWaitForCondition(ctx context.Context, h BrowserPageHandle, req ActRequest) (ActOutcome, error) {
	if req.Selector == "" && req.Ref == "" && strings.TrimSpace(req.Text) == "" {
		return ActOutcome{OK: false, Message: "wait_for requires ref, selector, or text"}, nil
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = time.Duration(DefaultWaitForTimeoutMs) * time.Millisecond
	}
	if timeout > time.Duration(MaxWaitForTimeoutMs)*time.Millisecond {
		timeout = time.Duration(MaxWaitForTimeoutMs) * time.Millisecond
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	lastOut, err := h.Act(ctx, req)
	if err != nil || lastOut.OK {
		return lastOut, err
	}
	for {
		select {
		case <-ctx.Done():
			return ActOutcome{}, ctx.Err()
		case <-deadline.C:
			msg := lastOut.Message
			if msg == "" {
				msg = fmt.Sprintf("wait_for timed out after %dms", timeout.Milliseconds())
			}
			return ActOutcome{OK: false, Message: msg, Dialogs: lastOut.Dialogs}, nil
		case <-ticker.C:
			out, pollErr := h.Act(ctx, req)
			if pollErr != nil {
				return ActOutcome{}, pollErr
			}
			lastOut = out
			if out.OK {
				return out, nil
			}
		}
	}
}

// SettleNavigationAfterAct 在导航类动作或触发换页的交互后等待页面稳定。
func SettleNavigationAfterAct(
	ctx context.Context, mgr *BrowserManager, h BrowserPageHandle,
	action, beforeURL string, mayNavigate bool,
) (PageSnapshot, bool, error) {
	if mgr == nil || h == nil {
		return PageSnapshot{}, false, nil
	}
	needsSettle := action == "back" || action == "forward" || action == "reload"
	if !needsSettle && (action == "click" || action == "press") {
		needsSettle = h.IsLoading() || strings.TrimSpace(h.URL()) != strings.TrimSpace(beforeURL)
		if !needsSettle && mayNavigate {
			needsSettle = probeAsyncNavigationStart(ctx, h, beforeURL)
		}
	}
	if !needsSettle {
		return PageSnapshot{}, false, nil
	}
	snap, err := mgr.WaitStable(ctx, h, time.Duration(DefaultStableWaitMs)*time.Millisecond)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return snap, true, err
	}
	return snap, true, nil
}

func probeAsyncNavigationStart(ctx context.Context, h BrowserPageHandle, beforeURL string) bool {
	if _, isVisual := h.(AgentLockSyncPage); !isVisual {
		return false
	}
	trimmedBefore := strings.TrimSpace(beforeURL)
	deadline := time.NewTimer(45 * time.Millisecond)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return h.IsLoading() || strings.TrimSpace(h.URL()) != trimmedBefore
		case <-ticker.C:
			if h.IsLoading() || strings.TrimSpace(h.URL()) != trimmedBefore {
				return true
			}
		}
	}
}

// PaceBatchVisualStep 在真实 WebView 的多步动作间插入可取消的视觉节拍，不拖慢无头测试。
func PaceBatchVisualStep(ctx context.Context, h BrowserPageHandle, curAction, nextAction string) error {
	if _, isVisual := h.(AgentLockSyncPage); !isVisual {
		return nil
	}
	if curAction == "read" || curAction == "wait" || curAction == "wait_for" || nextAction == "read" {
		return nil
	}
	t := time.NewTimer(210 * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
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
	_, _, wasLoaded, _ := m.TryResolveHandle(sessionID, tabID)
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
		} else if !wasLoaded {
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
