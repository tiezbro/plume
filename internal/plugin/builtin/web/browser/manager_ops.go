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

// ListTabs 返回指定会话的所有标签页快照（锁内零 PageHandle 调用，解锁后再采样 Loading 状态）。
func (m *Manager) ListTabs(sessionID string) []TabInfo {
	sid := normalizeSessionID(sessionID)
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
		if h != nil {
			out[i].Loading = h.IsLoading()
		}
	}
	return out
}

// TabInfoByID 返回单个标签页只读快照（锁内零 PageHandle 调用，解锁后再采样 Loading 状态）。
func (m *Manager) TabInfoByID(sessionID, tabID string) (TabInfo, bool) {
	sid := normalizeSessionID(sessionID)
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
	if h != nil {
		info.Loading = h.IsLoading()
	}
	return info, true
}

// TryResolveHandle 非阻塞解析指定会话与标签页的当前句柄与状态快照（专供 UI 主线程视图构建体使用）：
//   - 已加载：返回 (info, handle, false, true)；
//   - 后台建页/重载中（Creating==true）：返回 (info, nil, false, true)，绝不等待 <-createDone；
//   - 已休眠卸载（!Loaded && !Creating）：返回 (info, nil, true, true)，由调用方派发去重后台协程异步重载。
func (m *Manager) TryResolveHandle(sessionID, tabID string) (info TabInfo, handle PageHandle, needsReload bool, ok bool) {
	sid := normalizeSessionID(sessionID)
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
	if handle != nil {
		info.Loading = handle.IsLoading()
	}
	return info, handle, needsReload, true
}

// HandleByID 返回指定标签页当前已加载的底层 PageHandle（不触发自动重载，供 UI 帧安全读取）。
func (m *Manager) HandleByID(sessionID, tabID string) PageHandle {
	sid := normalizeSessionID(sessionID)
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
	sid := normalizeSessionID(sessionID)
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
	m.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return m.ResolveHandle(ctx, sid, tabID, false)
}

// SwitchTab 切换目标页；forAgent == true 时仅切换 Agent 目标页，绝不抢占用户当前可见标签页。
func (m *Manager) SwitchTab(sessionID, tabID string, forAgent bool) (TabInfo, error) {
	sid := normalizeSessionID(sessionID)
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

// CloseTab 关闭并销毁单个标签页。
func (m *Manager) CloseTab(sessionID, tabID string) error {
	sid := normalizeSessionID(sessionID)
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
	if pool.userActiveID == removed.id {
		pool.userActiveID = fallbackTabID(pool.tabs, idx)
	}
	if pool.agentActiveID == removed.id {
		pool.agentActiveID = fallbackTabID(pool.tabs, idx)
	}
	var unlockHandles []PageHandle
	releasedLock := false
	if curLock, locked := m.agentLocks[sid]; locked && (curLock.TabID == removed.id || len(pool.tabs) == 0) {
		releasedLock, unlockHandles = m.clearLockLocked(sid)
	}
	handle := removed.handle
	removed.handle = nil
	removed.loaded = false
	cb := m.onChange
	revokeTab := m.onTabRevoke
	m.mu.Unlock()
	if releasedLock {
		syncLockToHandles(unlockHandles, AgentLockState{Locked: false, Reason: "tab_closed"})
	}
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
	sid := normalizeSessionID(sessionID)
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
	info, handle, err := m.ResolveHandle(ctx, sessionID, tabID, forAgent)
	if err != nil {
		return TabInfo{}, err
	}
	norm := preserveZoomIfUnset(vp, info.Viewport.Zoom, m.defaultViewport().Zoom)
	if err := handle.SetViewport(ctx, norm); err != nil {
		return TabInfo{}, err
	}
	sid := normalizeSessionID(sessionID)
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

// IsTurnActive 返回指定会话当前是否被标记为 Agent 轮次保活状态（供防泄漏回归测试核验）。
func (m *Manager) IsTurnActive(sessionID string) bool {
	sid := normalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.turnActive[sid]
}

// AgentLock 返回指定会话当前的 Agent 独占操作锁定状态快照（纯内存无阻塞，供 UI 帧安全读取）。
func (m *Manager) AgentLock(sessionID string) AgentLockState {
	sid := normalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentLocks[sid]
}

// SetAgentLock 开启或刷新指定会话的 Agent 独占操作锁，并在解锁互斥锁后把锁态同步到该会话已加载的页面句柄。
func (m *Manager) SetAgentLock(sessionID, tabID, actionLabel string, stepIndex, stepTotal int) AgentLockState {
	sid := normalizeSessionID(sessionID)
	m.mu.Lock()
	prev := m.agentLocks[sid]
	resolvedTab := strings.TrimSpace(tabID)
	if resolvedTab == "" {
		if pool := m.sessions[sid]; pool != nil {
			resolvedTab = firstNonEmpty(pool.agentActiveID, prev.TabID)
		} else {
			resolvedTab = prev.TabID
		}
	}
	next := AgentLockState{
		Locked:      true,
		Phase:       LockPhaseActing,
		TabID:       resolvedTab,
		ActionLabel: strings.TrimSpace(actionLabel),
		StepIndex:   stepIndex,
		StepTotal:   stepTotal,
		UpdatedAt:   time.Now(),
	}
	m.agentLocks[sid] = next
	m.turnActive[sid] = true
	handles := m.loadedHandlesLocked(sid)
	cb := m.onChange
	m.mu.Unlock()

	syncLockToHandles(handles, next)
	if cb != nil {
		cb()
	}
	return next
}

// SetAgentThinking 将已锁定的浏览器会话柔切为思考等待态，提示网页虚拟光标展示 2×2 呼吸点阵与思考计时。
func (m *Manager) SetAgentThinking(sessionID, tabID string) AgentLockState {
	sid := normalizeSessionID(sessionID)
	m.mu.Lock()
	cur, ok := m.agentLocks[sid]
	if !ok || !cur.Locked {
		m.mu.Unlock()
		return AgentLockState{}
	}
	resolvedTab := strings.TrimSpace(tabID)
	if resolvedTab == "" {
		resolvedTab = cur.TabID
	}
	next := AgentLockState{
		Locked:    true,
		Phase:     LockPhaseThinking,
		TabID:     resolvedTab,
		UpdatedAt: time.Now(),
	}
	m.agentLocks[sid] = next
	handles := m.loadedHandlesLocked(sid)
	cb := m.onChange
	m.mu.Unlock()

	syncLockToHandles(handles, next)
	if cb != nil {
		cb()
	}
	return next
}

// ReleaseAgentLock 幂等解除指定会话的 Agent 独占操作锁，并异步通知页面撤销拦截遮罩与 UI 恢复工具栏交互。
func (m *Manager) ReleaseAgentLock(sessionID, reason string) bool {
	sid := normalizeSessionID(sessionID)
	m.mu.Lock()
	wasLocked, handles := m.clearLockLocked(sid)
	cb := m.onChange
	m.mu.Unlock()
	if !wasLocked {
		return false
	}
	syncLockToHandles(handles, AgentLockState{Locked: false, Reason: strings.TrimSpace(reason), UpdatedAt: time.Now()})
	if cb != nil {
		cb()
	}
	return true
}

func (m *Manager) clearLockLocked(sid string) (bool, []PageHandle) {
	cur, ok := m.agentLocks[sid]
	delete(m.agentLocks, sid)
	if !ok || !cur.Locked {
		return false, nil
	}
	return true, m.loadedHandlesLocked(sid)
}

func (m *Manager) loadedHandlesLocked(sid string) []PageHandle {
	pool := m.sessions[sid]
	if pool == nil || len(pool.tabs) == 0 {
		return nil
	}
	out := make([]PageHandle, 0, len(pool.tabs))
	for _, t := range pool.tabs {
		if t.handle != nil {
			out = append(out, t.handle)
		}
	}
	return out
}

func syncLockToHandles(handles []PageHandle, st AgentLockState) {
	for _, h := range handles {
		if sp, ok := h.(AgentLockSyncPage); ok && sp != nil {
			sp.SyncAgentLock(st)
		}
	}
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
	sid := normalizeSessionID(sessionID)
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
	sid := normalizeSessionID(sessionID)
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
