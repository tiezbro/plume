// manager_ops.go 实现 Manager 的标签查询、不抢视角切换、关闭、视口更新、正文稳定等待与重载辅助操作。
package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// hydrateTabInfoFromHandle 在解锁后从无锁页面句柄同步最新加载态、实际地址、网页标题与音频态，
// 避免页面跳转或 SPA 标题更新后标签页仍滞留在初始创建时的占位 URL。
func hydrateTabInfoFromHandle(info *TabInfo, h PageHandle) {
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

// ListTabs 返回指定会话的所有标签页快照（锁内零 PageHandle 调用，解锁后再采样最新标题、地址与加载态）。
func (m *Manager) ListTabs(sessionID string) []TabInfo {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil || len(pool.tabs) == 0 {
		m.mu.Unlock()
		return nil
	}
	out := make([]TabInfo, len(pool.tabs))
	handles := make([]PageHandle, len(pool.tabs))
	for i, t := range pool.tabs {
		out[i], handles[i] = tabToInfoLocked(pool, t)
	}
	m.mu.Unlock()
	for i, h := range handles {
		hydrateTabInfoFromHandle(&out[i], h)
	}
	return out
}

// TabInfoByID 返回单个标签页只读快照（锁内零 PageHandle 调用，解锁后再采样最新标题、地址与加载态）。
func (m *Manager) TabInfoByID(sessionID, tabID string) (TabInfo, bool) {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil {
		m.mu.Unlock()
		return TabInfo{}, false
	}
	t := findTabLocked(pool, tabID)
	if t == nil {
		m.mu.Unlock()
		return TabInfo{}, false
	}
	info, h := tabToInfoLocked(pool, t)
	m.mu.Unlock()
	hydrateTabInfoFromHandle(&info, h)
	return info, true
}

// TryResolveHandle 非阻塞解析指定会话与标签页的当前句柄与状态快照（专供 UI 主线程视图构建体使用）：
//   - 已加载：返回 (info, handle, false, true)；
//   - 后台建页/重载中（Creating==true）：返回 (info, nil, false, true)，绝不等待 <-createDone；
//   - 已休眠卸载（!Loaded && !Creating）：返回 (info, nil, true, true)，由调用方派发去重后台协程异步重载。
func (m *Manager) TryResolveHandle(sessionID, tabID string) (info TabInfo, handle PageHandle, needsReload bool, ok bool) {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil || len(pool.tabs) == 0 {
		m.mu.Unlock()
		return TabInfo{}, nil, false, false
	}
	targetID := strings.TrimSpace(tabID)
	if targetID == "" {
		targetID = pool.userActiveID
	}
	t := findTabLocked(pool, targetID)
	if t == nil {
		t = pool.tabs[len(pool.tabs)-1]
	}
	info, handle = tabToInfoLocked(pool, t)
	needsReload = handle == nil && !t.creating
	m.mu.Unlock()
	hydrateTabInfoFromHandle(&info, handle)
	return info, handle, needsReload, true
}

// HandleByID 返回指定标签页当前已加载的底层 PageHandle（不触发自动重载，供 UI 帧安全读取）。
func (m *Manager) HandleByID(sessionID, tabID string) PageHandle {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	pool := m.sessions[sid]
	if pool == nil {
		return nil
	}
	t := findTabLocked(pool, tabID)
	if t == nil {
		return nil
	}
	return t.handle
}

// ReloadTabHandle 关闭指定标签的旧句柄并按原地址重建 WebView（用于弹出独立窗或收回主面板时重载）。
func (m *Manager) ReloadTabHandle(ctx context.Context, sessionID, tabID string) (TabInfo, PageHandle, error) {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil {
		m.mu.Unlock()
		return TabInfo{}, nil, ErrTabNotFound
	}
	t := findTabLocked(pool, tabID)
	if t == nil {
		m.mu.Unlock()
		return TabInfo{}, nil, ErrTabNotFound
	}
	old := t.handle
	t.gen++
	t.handle = nil
	t.loaded = false
	t.lastPushedLock = lockPushSig{}
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return m.ResolveHandle(ctx, sid, tabID, false)
}

// SwitchTab 切换目标页；forAgent == true 时仅切换 Agent 目标页，绝不抢占用户当前可见标签页。
func (m *Manager) SwitchTab(sessionID, tabID string, forAgent bool) (TabInfo, error) {
	return m.SwitchTabForActor(sessionID, AgentActor{}, tabID, forAgent)
}

// SwitchTabForActor 为指定 AgentActor 切换目标标签页，绝不抢占用户或其他并行 Agent 的目标视角。
func (m *Manager) SwitchTabForActor(sessionID string, actor AgentActor, tabID string, forAgent bool) (TabInfo, error) {
	sid, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil {
		m.mu.Unlock()
		return TabInfo{}, ErrTabNotFound
	}
	t := findTabLocked(pool, tabID)
	if t == nil {
		m.mu.Unlock()
		return TabInfo{}, ErrTabNotFound
	}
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
	info, h := tabToInfoLocked(pool, t)
	cb := m.onChange
	m.mu.Unlock()
	if h != nil {
		info.Loading = h.IsLoading()
	}
	if cb != nil {
		cb()
	}
	return info, nil
}

// CloseTab 关闭并销毁单个标签页（仅释放该页租约，保留其他并发标签页的 Agent 锁态）。
func (m *Manager) CloseTab(sessionID, tabID string) error {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil {
		m.mu.Unlock()
		return ErrTabNotFound
	}
	idx := -1
	for i, t := range pool.tabs {
		if t.id == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return ErrTabNotFound
	}
	removed := pool.tabs[idx]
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
	var syncs []tabLockSyncItem
	if len(removed.leases) > 0 {
		clear(removed.leases)
		if _, item := collectTabLockSyncLocked(removed, "tab_closed"); item != nil {
			syncs = append(syncs, *item)
		}
	}
	if prev, ok := m.agentLocks[sid]; ok && prev.Locked && (prev.TabID == removed.id || len(pool.tabs) == 0) {
		delete(m.agentLocks, sid)
	}
	m.refreshSessionLockSummaryLocked(sid)
	if !hasAnyPoolLeaseLocked(pool) {
		delete(m.turnActive, sid)
	}
	handle := removed.handle
	removed.handle = nil
	removed.loaded = false
	cb := m.onChange
	revokeTab := m.onTabRevoke
	m.mu.Unlock()

	pushTabLockSyncs(syncs)
	if revokeTab != nil {
		revokeTab(sid, removed.id)
	}
	if handle != nil {
		handle.Close()
	}
	if cb != nil {
		cb()
	}
	return nil
}

// UpdateViewportNonBlocking 在 UI 主线程安全记录标签页视口与缩放配置（绝不阻塞等待建页）：
// 立即写入内存目标视口（建页中/休眠中的标签在建页完成时自动应用），若已有活句柄则一并返回供异步应用。
func (m *Manager) UpdateViewportNonBlocking(sessionID, tabID string, vp ViewportSpec) (TabInfo, PageHandle, bool) {
	defaultZoom := m.defaultViewport().Zoom
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	pool := m.sessions[sid]
	if pool == nil {
		m.mu.Unlock()
		return TabInfo{}, nil, false
	}
	targetID := strings.TrimSpace(tabID)
	if targetID == "" {
		targetID = pool.userActiveID
	}
	t := findTabLocked(pool, targetID)
	if t == nil {
		m.mu.Unlock()
		return TabInfo{}, nil, false
	}
	t.viewport = preserveZoomIfUnset(vp, t.viewport.Zoom, defaultZoom)
	info, h := tabToInfoLocked(pool, t)
	cb := m.onChange
	m.mu.Unlock()
	if h != nil {
		info.Loading = h.IsLoading()
	}
	if cb != nil {
		cb()
	}
	return info, h, true
}

// UpdateViewport 记录并应用标签页视口与缩放配置。
func (m *Manager) UpdateViewport(ctx context.Context, sessionID, tabID string, vp ViewportSpec, forAgent bool) (TabInfo, error) {
	return m.UpdateViewportForActor(ctx, sessionID, AgentActor{}, tabID, vp, forAgent)
}

// UpdateViewportForActor 为指定 AgentActor 更新并应用目标标签页视口与缩放配置。
func (m *Manager) UpdateViewportForActor(ctx context.Context, sessionID string, actor AgentActor, tabID string, vp ViewportSpec, forAgent bool) (TabInfo, error) {
	info, handle, err := m.ResolveHandleForActor(ctx, sessionID, actor, tabID, forAgent)
	if err != nil {
		return TabInfo{}, err
	}
	norm := preserveZoomIfUnset(vp, info.Viewport.Zoom, m.defaultViewport().Zoom)
	if err := handle.SetViewport(ctx, norm); err != nil {
		return TabInfo{}, err
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	if pool := m.sessions[sid]; pool != nil {
		if t := findTabLocked(pool, info.ID); t != nil {
			t.viewport = norm
		}
	}
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
	updated, _ := m.TabInfoByID(sid, info.ID)
	return updated, nil
}

// WaitStable 在最长 maxWait（默认 5 秒）内等待页面正文稳定并返回最新快照。
// 若句柄实现 QuickProbePage（真实 WebView），优先以自适应间隔做无回流轻探针，稳定后再做 1 次完整快照以消除高频卡顿。
func (m *Manager) WaitStable(ctx context.Context, h PageHandle, maxWait time.Duration) (PageSnapshot, error) {
	if h == nil {
		return PageSnapshot{}, ErrDriverUnavailable
	}
	if maxWait <= 0 {
		maxWait = time.Duration(DefaultStableWaitMs) * time.Millisecond
	}
	if m.stableWaitFn != nil {
		return m.stableWaitFn(ctx, h, maxWait)
	}
	if qp, ok := h.(QuickProbePage); ok && qp != nil {
		return waitStableWithQuickProbe(ctx, h, qp, maxWait)
	}
	return waitStableBySnapshot(ctx, h, maxWait)
}

func waitStableWithQuickProbe(ctx context.Context, h PageHandle, qp QuickProbePage, maxWait time.Duration) (PageSnapshot, error) {
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	// 自适应轮询节拍（80ms -> 120ms -> 180ms），兼顾快速加载响应与多 Agent 并发低负载。
	intervals := []time.Duration{80 * time.Millisecond, 100 * time.Millisecond, 140 * time.Millisecond, 180 * time.Millisecond}
	step := 0
	var lastSig string
	stableHits := 0
	checkProbe := func() bool {
		probe, ok := qp.ProbeStable(ctx)
		if !ok {
			lastSig = ""
			stableHits = 0
			return false
		}
		sig := fmt.Sprintf("%s|%s|%d|%d", probe.Title, probe.ReadyState, probe.BodyKids, probe.TextLen)
		hasContent := probe.TextLen > 0 || probe.BodyKids > 0 || hasRealPageTitle(probe.Title, probe.URL)
		ready := !h.IsLoading() && (probe.ReadyState == "complete" || probe.ReadyState == "interactive")
		if ready && sig == lastSig && hasContent {
			stableHits++
			return stableHits >= 2
		}
		lastSig = sig
		stableHits = 0
		return false
	}
	if checkProbe() {
		return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
	}
	for {
		delay := intervals[min(step, len(intervals)-1)]
		step++
		waitTimer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			waitTimer.Stop()
			return PageSnapshot{}, ctx.Err()
		case <-deadline.C:
			waitTimer.Stop()
			return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
		case <-waitTimer.C:
			if checkProbe() {
				return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
			}
		}
	}
}

func waitStableBySnapshot(ctx context.Context, h PageHandle, maxWait time.Duration) (PageSnapshot, error) {
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	var lastSnap PageSnapshot
	var collectedDialogs []DialogRecord
	var lastSig string
	stableHits := 0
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

// WarmSessionIDs 返回当前至少有 1 个已加载 WebView 的会话 ID 列表（供 LRU 回归测试核验）。
func (m *Manager) WarmSessionIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for sid, pool := range m.sessions {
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

// SetRevokeCallbacks 注册在关闭标签、删除会话或全量关闭时的协议令牌吊销回调。
func (m *Manager) SetRevokeCallbacks(onTab func(sessionID, tabID string), onSession func(sessionID string), onAll func()) {
	m.mu.Lock()
	m.onTabRevoke = onTab
	m.onSessionRevoke = onSession
	m.onAllRevoke = onAll
	m.mu.Unlock()
}

// IsTurnActive 返回指定会话工作区当前是否被标记为 Agent 轮次保活状态（供防泄漏回归测试核验）。
func (m *Manager) IsTurnActive(sessionID string) bool {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.turnActive[sid]
}

// paceBatchVisualStep 在真实 WebView 的多步流水线相邻写动作间插入 210ms 可取消视觉节拍，让圆润光标滑行与波纹清晰舒展且零拖慢单测。
func paceBatchVisualStep(ctx context.Context, h PageHandle, curAction, nextAction string) error {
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

// runWaitForCondition 按 50ms 周期轮询条件是否就绪（支持 ctx 随时取消），命中即立刻放行。
func runWaitForCondition(ctx context.Context, h PageHandle, req ActRequest) (ActOutcome, error) {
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

	checkOnce := func() (ActOutcome, bool, error) {
		out, err := h.Act(ctx, req)
		if err != nil {
			return ActOutcome{}, false, err
		}
		if out.OK {
			return out, true, nil
		}
		return out, false, nil
	}
	lastOut, done, err := checkOnce()
	if err != nil || done {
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
			out, matched, pollErr := checkOnce()
			if pollErr != nil {
				return ActOutcome{}, pollErr
			}
			lastOut = out
			if matched {
				return out, nil
			}
		}
	}
}

func (m *Manager) defaultViewport() ViewportSpec {
	zoom := 1.0
	if m.settings != nil {
		zoom = m.settings.Get().DefaultZoom
	}
	return NormalizeViewport(ViewportSpec{Zoom: zoom})
}

// RecordPopupLoginResult 记录登录弹窗关闭后的回写结果并同步来源页元数据与 UI 通知。
func (m *Manager) RecordPopupLoginResult(sessionID, tabID string, res PopupLoginResult) {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	var cb func()
	if pool := m.sessions[sid]; pool != nil {
		if t := findTabLocked(pool, tabID); t != nil {
			cp := res
			t.lastPopupLogin = &cp
			if u := strings.TrimSpace(res.OpenerURL); u != "" && !strings.HasPrefix(u, LocalScheme+"://") {
				t.url = u
			}
			if title := strings.TrimSpace(res.OpenerTitle); title != "" {
				t.title = title
			}
			cb = m.onChange
		}
	}
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// LastPopupLoginResult 返回指定标签页最近一次登录弹窗回写结果快照。
func (m *Manager) LastPopupLoginResult(sessionID, tabID string) (PopupLoginResult, bool) {
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if pool := m.sessions[sid]; pool != nil {
		if t := findTabLocked(pool, tabID); t != nil && t.lastPopupLogin != nil {
			return *t.lastPopupLogin, true
		}
	}
	return PopupLoginResult{}, false
}

// settleNavigationAfterAct 在导航类动作（back/forward/reload）或触发加载/换页的 click/press 后等待页面稳定。
func settleNavigationAfterAct(ctx context.Context, mgr *Manager, h PageHandle, action, beforeURL string, mayNavigate bool) (PageSnapshot, bool, error) {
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
