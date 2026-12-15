// browser_types.go 定义内置浏览器的页面句柄与可选能力接口、browserdata 类型别名、标签快照模型，
// 以及与页面句柄协作的稳定等待（含无回流 QuickProbe）、条件轮询、导航收敛与视觉节拍辅助函数。
package web

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"plume/internal/app/state/extensions/browserdata"
)

type tabLockSyncItem struct {
	handle BrowserPageHandle
	state  AgentLockState
}

type sessionIDSetter interface {
	SetSessionID(sessionID string)
}

func collectTabLockSync(t *managedTab, reason string) (AgentLockState, *tabLockSyncItem) {
	st := browserdata.ComputeTabLockFromLeases(t.id, t.leases, reason)
	if t == nil || t.handle == nil {
		return st, nil
	}
	sig := browserdata.MakeLockPushSig(st)
	if t.lastPushedLock == sig {
		return st, nil
	}
	t.lastPushedLock = sig
	return st, &tabLockSyncItem{handle: t.handle, state: st}
}

func pushTabLockSyncs(items []tabLockSyncItem) {
	for _, it := range items {
		if sp, ok := it.handle.(AgentLockSyncPage); ok && sp != nil {
			sp.SyncAgentLock(it.state)
		}
	}
}

func hasAnyPoolLease(pool *sessionPool) bool {
	if pool == nil {
		return false
	}
	for _, t := range pool.tabs {
		if len(t.leases) > 0 {
			return true
		}
	}
	return false
}

func refreshSessionLockSummary(st *browserManagerState, poolSID string) {
	pool := st.sessions[poolSID]
	if pool == nil {
		delete(st.agentLocks, poolSID)
		return
	}
	var best AgentLockState
	found := false
	totalAgents := map[string]struct{}{}
	queuedCount := 0
	for _, t := range pool.tabs {
		if len(t.leases) == 0 {
			continue
		}
		for _, ls := range t.leases {
			totalAgents[ls.AgentID] = struct{}{}
			if ls.Phase == LockPhaseQueued {
				queuedCount++
			}
		}
		cand := browserdata.ComputeTabLockFromLeases(t.id, t.leases, "")
		if !found ||
			browserdata.LeasePhaseRank(cand.Phase) < browserdata.LeasePhaseRank(best.Phase) ||
			(browserdata.LeasePhaseRank(cand.Phase) == browserdata.LeasePhaseRank(best.Phase) && cand.UpdatedAt.After(best.UpdatedAt)) {
			best = cand
			found = true
		}
	}
	if !found {
		if prev, ok := st.agentLocks[poolSID]; ok && prev.Locked && prev.TabID == "" {
			return
		}
		delete(st.agentLocks, poolSID)
		return
	}
	best.ActiveCount = len(totalAgents)
	best.QueuedCount = queuedCount
	st.agentLocks[poolSID] = best
}

func clearAllTabLeases(st *browserManagerState, poolSID, reason string) (bool, []tabLockSyncItem) {
	changed := false
	var syncs []tabLockSyncItem
	if prev, ok := st.agentLocks[poolSID]; ok && prev.Locked {
		changed = true
	}
	delete(st.agentLocks, poolSID)
	if pool := st.sessions[poolSID]; pool != nil {
		for _, t := range pool.tabs {
			if len(t.leases) == 0 {
				continue
			}
			clear(t.leases)
			changed = true
			if _, item := collectTabLockSync(t, reason); item != nil {
				syncs = append(syncs, *item)
			}
		}
	}
	return changed, syncs
}

func mergeStringSetMap(store map[string]map[string]struct{}, fromSID, toSID string) bool {
	src := store[fromSID]
	if len(src) == 0 {
		delete(store, fromSID)
		return false
	}
	dst := store[toSID]
	if dst == nil {
		store[toSID] = src
	} else {
		for k := range src {
			dst[k] = struct{}{}
		}
	}
	delete(store, fromSID)
	return true
}

func normalizeSessionID(sessionID string) string {
	s := strings.TrimSpace(sessionID)
	if s == "" {
		return "_default"
	}
	return s
}

func ensurePool(st *browserManagerState, sid string) *sessionPool {
	pool := st.sessions[sid]
	if pool == nil {
		pool = &sessionPool{sessionID: sid, agentTabs: map[string]string{}}
		st.sessions[sid] = pool
	} else if pool.agentTabs == nil {
		pool.agentTabs = map[string]string{}
	}
	return pool
}

func findTab(pool *sessionPool, tabID string) *managedTab {
	if pool == nil {
		return nil
	}
	for _, t := range pool.tabs {
		if t.id == tabID {
			return t
		}
	}
	return nil
}

func rollbackNewTab(pool *sessionPool, tabID, prevUser, prevAgent string) {
	for i, t := range pool.tabs {
		if t.id != tabID {
			continue
		}
		pool.tabs = append(pool.tabs[:i], pool.tabs[i+1:]...)
		if pool.userActiveID == tabID {
			pool.userActiveID = fallbackOrPrev(pool, prevUser, i)
		}
		if pool.agentActiveID == tabID {
			pool.agentActiveID = fallbackOrPrev(pool, prevAgent, i)
		}
		return
	}
}

func fallbackOrPrev(pool *sessionPool, prev string, idx int) string {
	if prev != "" && findTab(pool, prev) != nil {
		return prev
	}
	return fallbackTabID(pool.tabs, idx)
}

func fallbackTabID(tabs []*managedTab, removedIdx int) string {
	if len(tabs) == 0 {
		return ""
	}
	if removedIdx >= len(tabs) {
		removedIdx = len(tabs) - 1
	}
	return tabs[removedIdx].id
}

func closeBrowserHandles(handles []BrowserPageHandle) {
	for _, h := range handles {
		if h != nil {
			h.Close()
		}
	}
}

func evictExcessSessions(st *browserManagerState) []BrowserPageHandle {
	type cand struct {
		sid   string
		touch int64
	}
	var evictable []cand
	for sid, pool := range st.sessions {
		if st.turnActive[sid] {
			continue
		}
		for _, t := range pool.tabs {
			if t.loaded && t.handle != nil {
				evictable = append(evictable, cand{sid: sid, touch: pool.lastTouched})
				break
			}
		}
	}
	if len(evictable) <= MaxWarmSessions {
		return nil
	}
	slices.SortFunc(evictable, func(a, b cand) int {
		if a.touch > b.touch {
			return -1
		}
		if a.touch < b.touch {
			return 1
		}
		return strings.Compare(a.sid, b.sid)
	})
	var toClose []BrowserPageHandle
	for _, c := range evictable[MaxWarmSessions:] {
		for _, t := range st.sessions[c.sid].tabs {
			if t.handle != nil {
				toClose = append(toClose, t.handle)
				t.handle, t.loaded = nil, false
				t.lastPushedLock = browserdata.LockPushSig{}
			}
		}
	}
	return toClose
}

func tabToInfo(pool *sessionPool, t *managedTab) (TabInfo, BrowserPageHandle) {
	var popupCopy *PopupLoginResult
	if t.lastPopupLogin != nil {
		cp := *t.lastPopupLogin
		popupCopy = &cp
	}
	return TabInfo{
		ID: t.id, SessionID: t.sessionID, URL: t.url, Title: t.title, LocalPath: t.target.LocalPath,
		ActiveForUser: pool.userActiveID == t.id, ActiveForBot: pool.agentActiveID == t.id || len(t.leases) > 0,
		ActiveAgents: browserdata.SnapshotTabLeases(t.leases),
		Loaded:       t.loaded && t.handle != nil, Creating: t.creating, Viewport: t.viewport, LastPopupLogin: popupCopy,
	}, t.handle
}

// BrowserPageHandle 是内置浏览器底层真实 WebView 或无头测试 Fake 页面的最小抽象接口。
type BrowserPageHandle interface {
	Load(ctx context.Context, target ResolvedTarget) error
	URL() string
	Title() string
	IsLoading() bool
	CanGoBack() bool
	CanGoForward() bool
	SetAgentMode(agentActive bool)
	ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error)
	Act(ctx context.Context, req ActRequest) (ActOutcome, error)
	SetViewport(ctx context.Context, vp ViewportSpec) error
	Screenshot(ctx context.Context) (ScreenshotResult, error)
	Close()
}

// AgentLockSyncPage 是可选页面锁态同步接口，由真实 WebView 句柄实现以驱动虚拟光标与防误触遮罩。
type AgentLockSyncPage interface {
	SyncAgentLock(state AgentLockState)
}

// QuickProbePage 是可选的高性能无回流轻探针接口，由真实 WebView 句柄实现以降低 WaitStable 轮询回流。
type QuickProbePage interface {
	ProbeStable(ctx context.Context) (QuickProbe, bool)
}

// MediaControlPage 是可选的页面音视频控制接口，用于杜绝隐藏/关闭后后台出声及标签页静音切换。
type MediaControlPage interface {
	PauseAndMuteMedia()
	RestoreHiddenMute()
	SetUserMuted(muted bool)
	IsAudible() bool
	IsAudioMuted() bool
}

// 多智能体协作、墙检测、视口/快照/动作与起始页配置类型别名（与 browserdata 共享权威定义，零跨包复制）。
type (
	AgentActor          = browserdata.AgentActor
	AgentLease          = browserdata.AgentLease
	ActiveAgentEntry    = browserdata.ActiveAgentEntry
	AgentLockState      = browserdata.AgentLockState
	SessionPoolResolver = browserdata.SessionPoolResolver
	QuickProbe          = browserdata.QuickProbe
	SearchEnginePreset  = browserdata.SearchEnginePreset
	Bookmark            = browserdata.Bookmark
	StartPageApp        = browserdata.StartPageApp
	StartPageBackground = browserdata.StartPageBackground
	StartPageConfig     = browserdata.StartPageConfig
	WallKind            = browserdata.WallKind
	WallInputSignal     = browserdata.WallInputSignal
	WallWidgetSignal    = browserdata.WallWidgetSignal
	WallSignals         = browserdata.WallSignals
	WallResult          = browserdata.WallResult
	InspectCapture      = browserdata.InspectCapture
	ViewportPreset      = browserdata.ViewportPreset
	ViewportSpec        = browserdata.ViewportSpec
	InteractiveElement  = browserdata.InteractiveElement
	PopupLoginResult    = browserdata.PopupLoginResult
	PageReadRequest     = browserdata.PageReadRequest
	DialogRecord        = browserdata.DialogRecord
	PageSnapshot        = browserdata.PageSnapshot
	ActRequest          = browserdata.ActRequest
	ActOutcome          = browserdata.ActOutcome
	ScreenshotResult    = browserdata.ScreenshotResult
)

const (
	LockPhaseActing   = browserdata.LockPhaseActing
	LockPhaseThinking = browserdata.LockPhaseThinking
	LockPhaseQueued   = browserdata.LockPhaseQueued

	WallNone         = browserdata.WallNone
	WallSignIn       = browserdata.WallSignIn
	WallVerification = browserdata.WallVerification

	ViewportResponsive = browserdata.ViewportResponsive
	ViewportDesktop    = browserdata.ViewportDesktop
	ViewportTablet     = browserdata.ViewportTablet
	ViewportMobile     = browserdata.ViewportMobile
	ViewportCustom     = browserdata.ViewportCustom

	MinCustomViewportWidth  = browserdata.MinCustomViewportWidth
	MaxCustomViewportWidth  = browserdata.MaxCustomViewportWidth
	MinCustomViewportHeight = browserdata.MinCustomViewportHeight
	MaxCustomViewportHeight = browserdata.MaxCustomViewportHeight
)

// AgentColorIndex 为任意 Agent ID 计算确定性的柔和色槽索引（0..5）。
func AgentColorIndex(agentID string) int { return browserdata.AgentColorIndex(agentID) }

// DetectWall 根据页面信号判定是否命中验证墙或登录墙（验证墙优先于登录墙）。
func DetectWall(sig WallSignals) WallResult { return browserdata.DetectWall(sig) }

// FormatInspectPrompt 将元素检视捕获结果格式化为紧凑 Markdown 上下文块。
func FormatInspectPrompt(cap *InspectCapture) string { return browserdata.FormatInspectPrompt(cap) }

// NormalizeViewport 归一化视口预设与缩放倍率（缩放 0.25..3.0，自定义宽高 320..3840 × 240..2160）。
func NormalizeViewport(v ViewportSpec) ViewportSpec { return browserdata.NormalizeViewport(v) }

// MergeDialogs 合并动作阶段与后续读页阶段收集到的弹窗日志。
func MergeDialogs(a, b []DialogRecord) []DialogRecord { return browserdata.MergeDialogs(a, b) }

// IsSensitiveBrowserTarget 根据选择器或标签判断当前输入是否为密码等敏感凭据字段（用于界面脱敏）。
func IsSensitiveBrowserTarget(selector, label string) bool {
	return browserdata.IsSensitiveBrowserTarget(selector, label)
}

// DescribeActLabel 将单步浏览器动作转换为供虚拟光标与锁定提示展示的简洁中文短语。
func DescribeActLabel(req ActRequest) string { return browserdata.DescribeActLabel(req) }

// TabInfo 是对外暴露的只读标签页元信息快照。
type TabInfo struct {
	ID             string            `json:"id"`
	SessionID      string            `json:"sessionId"`
	URL            string            `json:"url"`
	Title          string            `json:"title"`
	LocalPath      string            `json:"localPath,omitempty"`
	ActiveForUser  bool              `json:"activeForUser"`
	ActiveForBot   bool              `json:"activeForAgent"`
	ActiveAgents   []AgentLease      `json:"activeAgents,omitempty"`
	Loaded         bool              `json:"loaded"`
	Loading        bool              `json:"loading"`
	Audible        bool              `json:"audible,omitempty"`
	AudioMuted     bool              `json:"audioMuted,omitempty"`
	Creating       bool              `json:"creating,omitempty"`
	Viewport       ViewportSpec      `json:"viewport"`
	LastPopupLogin *PopupLoginResult `json:"lastPopupLogin,omitempty"`
}

// PreparedOpenTab 保存 PrepareOpenTab 同步预留的标签页槽位状态，供后台协程完成建页。
type PreparedOpenTab struct {
	Info            TabInfo
	sessionID       string
	tabID           string
	target          ResolvedTarget
	fromAgent       bool
	hadHandle       bool
	createdNewTab   bool
	prevUserActive  string
	prevAgentActive string
	toEvict         []BrowserPageHandle
}

// BrowserPanelTabSnap 描述内置浏览器单个网页标签的只读快照，供每轮 <workspace_panel_state> 动态上下文采样。
type BrowserPanelTabSnap struct {
	TabID         string
	Title         string
	URL           string
	LocalPath     string
	Active        bool
	Loading       bool
	ViewportLabel string
	AgentCount    int
}

func waitStableWithQuickProbe(ctx context.Context, h BrowserPageHandle, qp QuickProbePage, maxWait time.Duration) (PageSnapshot, error) {
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	// 自适应轮询节拍（80ms -> 100ms -> 140ms -> 180ms），兼顾快速加载响应与多 Agent 并发低负载。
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

func waitStableBySnapshot(ctx context.Context, h BrowserPageHandle, maxWait time.Duration) (PageSnapshot, error) {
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
