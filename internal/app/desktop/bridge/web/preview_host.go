// preview_host.go 维护交互网页预览宿主的核心状态机、五元组 CallerPage 鉴权、
// 2s 一次性原生用户手势消费、快照创建/发布强门禁与离屏预检 Check。
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

const (
	previewUserGestureWindow      = 2 * time.Second
	previewCheckCaptureTimeout    = 3 * time.Second
	previewCheckWinCaptureTimeout = 2 * time.Second
	previewSliceCaptureTimeout    = 5 * time.Second
	previewEvictCaptureTimeout    = 2 * time.Second
)

type resizeDebounceState struct {
	committedW float32
	pendingW   float32
	changedAt  time.Time
	debouncing bool
}

type boundPreviewPage struct {
	binding PageBinding
	isCheck bool
}

type previewSlot struct {
	wv        PageHandle
	binding   PageBinding
	lastTouch uint64
	creating  bool
}

type previewCardRuntime struct {
	seq               uint64
	snapshotID        string
	activeInChat      bool
	movedToPanel      bool
	checkingCount     int
	lastUserGestureAt time.Time
	chat              previewSlot
	panel             previewSlot
	posterPNG         []byte
	tweakValues       map[string]any
	tweakDirty        bool
	lastErr           string
	chatResize        resizeDebounceState
	panelResize       resizeDebounceState
}

func (rt *previewCardRuntime) slot(isPanel bool) *previewSlot {
	if isPanel {
		return &rt.panel
	}
	return &rt.chat
}

type previewHostState struct {
	disposed    bool
	gen         uint64
	nextCardSeq uint64
	touchSeq    uint64
	cards       map[string]previewCardRuntime
	boundPages  map[*mygo.Page]boundPreviewPage
}

func newPreviewHostState() *previewHostState {
	return &previewHostState{
		cards:      map[string]previewCardRuntime{},
		boundPages: map[*mygo.Page]boundPreviewPage{},
	}
}

func (s *previewHostState) clone() *previewHostState {
	out := &previewHostState{
		disposed:    s.disposed,
		gen:         s.gen,
		nextCardSeq: s.nextCardSeq,
		touchSeq:    s.touchSeq,
		cards:       maps.Clone(s.cards),
		boundPages:  maps.Clone(s.boundPages),
	}
	if out.cards == nil {
		out.cards = map[string]previewCardRuntime{}
	}
	if out.boundPages == nil {
		out.boundPages = map[*mygo.Page]boundPreviewPage{}
	}
	return out
}

func (s *previewHostState) ensureCard(id string) previewCardRuntime {
	rt, ok := s.cards[id]
	if !ok {
		s.nextCardSeq++
		rt = previewCardRuntime{seq: s.nextCardSeq, snapshotID: id}
		s.cards[id] = rt
	}
	return rt
}

type evictedPreviewHandle struct {
	snapshotID string
	handle     PageHandle
}

// PreviewHost 无互斥锁管理交互网页的 Ephemeral 沙箱 WebView 池、五元组鉴权、预检、发布与 LRU 回收。
type PreviewHost struct {
	svc *Service
	st  atomic.Pointer[previewHostState]
}

// NewPreviewHost 构造绑定到指定桌面 WebView 宿主服务的交互网页预览管理器。
func NewPreviewHost(svc *Service) *PreviewHost {
	h := &PreviewHost{svc: svc}
	h.st.Store(newPreviewHostState())
	return h
}

func (h *PreviewHost) loadState() *previewHostState {
	if cur := h.st.Load(); cur != nil {
		return cur
	}
	return newPreviewHostState()
}

func (h *PreviewHost) mutate(fn func(next *previewHostState) bool) {
	for {
		cur := h.st.Load()
		base := newPreviewHostState()
		if cur != nil {
			base = cur.clone()
		}
		if !fn(base) {
			return
		}
		if h.st.CompareAndSwap(cur, base) {
			return
		}
	}
}

// PoolStats 统计当前存活的对话流卡片 WebView 数与面板 WebView 数。
func (h *PreviewHost) PoolStats() PoolStats {
	st := h.loadState()
	stats := PoolStats{MaxChatCards: MaxActiveChatCardWebViews, MaxPanels: MaxActivePanelWebViews}
	for _, rt := range st.cards {
		if rt.chat.wv != nil && !rt.chat.wv.IsDestroyed() {
			stats.ActiveChatCards++
		}
		if rt.panel.wv != nil && !rt.panel.wv.IsDestroyed() {
			stats.ActivePanels++
		}
	}
	return stats
}

// IsMovedToPanel 报告指定预览快照当前是否处于右侧面板承载态。
func (h *PreviewHost) IsMovedToPanel(snapID string) bool {
	if h == nil {
		return false
	}
	rt, ok := h.loadState().cards[strings.TrimSpace(snapID)]
	return ok && rt.movedToPanel
}

// TweakDirty 报告指定预览快照是否存在尚未发送给模型的旋钮参数修改。
func (h *PreviewHost) TweakDirty(snapID string) bool {
	if h == nil {
		return false
	}
	rt, ok := h.loadState().cards[strings.TrimSpace(snapID)]
	return ok && rt.tweakDirty
}

// ClearTweakDirty 清除指定预览快照尚未发送的旋钮脏标记。
func (h *PreviewHost) ClearTweakDirty(snapID string) {
	if h == nil {
		return
	}
	id := strings.TrimSpace(snapID)
	if id == "" {
		return
	}
	h.mutate(func(next *previewHostState) bool {
		rt, ok := next.cards[id]
		if !ok || !rt.tweakDirty {
			return false
		}
		rt.tweakDirty = false
		next.cards[id] = rt
		return true
	})
}

// ResetTweaks 将指定预览快照的旋钮值重置为默认值、清零脏标记并下发给活跃预览页。
func (h *PreviewHost) ResetTweaks(snapID string, defaults map[string]any) {
	if h == nil {
		return
	}
	id := strings.TrimSpace(snapID)
	if id == "" {
		return
	}
	cp := maps.Clone(defaults)
	if cp == nil {
		cp = map[string]any{}
	}
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(id)
		rt.tweakValues = maps.Clone(cp)
		rt.tweakDirty = false
		next.cards[id] = rt
		return true
	})
	h.ApplyTweaksToLiveWebView(id, cp)
}

// BindPage 将原生 *mygo.Page 与五元组强绑定（在 LoadURL 前调用，阻断首帧竞态 403）。
func (h *PreviewHost) BindPage(pg *mygo.Page, binding PageBinding, isCheck bool) {
	norm := binding.Normalize()
	if pg == nil || !norm.Valid() {
		return
	}
	h.mutate(func(next *previewHostState) bool {
		if next.disposed {
			return false
		}
		next.boundPages[pg] = boundPreviewPage{binding: norm, isCheck: isCheck}
		return true
	})
}

// UnbindPage 解除指定 *mygo.Page 的快照绑定。
func (h *PreviewHost) UnbindPage(pg *mygo.Page) {
	if pg == nil {
		return
	}
	h.mutate(func(next *previewHostState) bool {
		if _, ok := next.boundPages[pg]; !ok {
			return false
		}
		delete(next.boundPages, pg)
		return true
	})
}

// AuthorizeCallerPage 按五元组强校验请求来源 Page；forSend 为 true 时额外禁止预检页与预检中快照。
func (h *PreviewHost) AuthorizeCallerPage(snapID string, caller *mygo.Page, forSend bool) bool {
	id := strings.TrimSpace(snapID)
	if h == nil || h.svc == nil || caller == nil || id == "" {
		return false
	}
	st := h.loadState()
	if st.disposed {
		return false
	}
	info, ok := st.boundPages[caller]
	if !ok {
		return false
	}
	b := info.binding
	if !b.Valid() || b.ResourceID != id || !h.svc.IsLeaseActive(b.Lease) {
		return false
	}
	if curSeq := h.svc.CurrentSurfaceMountSeq(b.Lease, b.SurfaceID); curSeq == 0 || curSeq != b.MountSeq {
		return false
	}
	snap, exists := h.svc.previewStore.Get(id)
	if !exists || snap.SessionID != b.SessionID {
		return false
	}
	if forSend {
		if info.isCheck {
			return false
		}
		if rt, exists := st.cards[id]; exists && rt.checkingCount > 0 {
			return false
		}
	}
	return true
}

// MarkUserGesture 记录指定预览快照的当前原生用户手势时间。
func (h *PreviewHost) MarkUserGesture(snapID string) {
	h.MarkUserGestureAt(snapID, h.svc.now())
}

// MarkUserGestureAt 按指定时间记录真实用户手势。
func (h *PreviewHost) MarkUserGestureAt(snapID string, at time.Time) {
	id := strings.TrimSpace(snapID)
	if id == "" {
		return
	}
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(id)
		rt.lastUserGestureAt = at
		next.cards[id] = rt
		return true
	})
}

// ConsumeRecentUserGesture 原子校验并一次性消费 2s 窗口内的原生手势。
func (h *PreviewHost) ConsumeRecentUserGesture(snapID string, now time.Time) bool {
	id := strings.TrimSpace(snapID)
	if id == "" {
		return false
	}
	ok := false
	h.mutate(func(next *previewHostState) bool {
		ok = false
		rt, exists := next.cards[id]
		if !exists || rt.checkingCount > 0 || rt.lastUserGestureAt.IsZero() {
			return false
		}
		elapsed := now.Sub(rt.lastUserGestureAt)
		if elapsed < 0 {
			return false
		}
		rt.lastUserGestureAt = time.Time{}
		next.cards[id] = rt
		ok = elapsed <= previewUserGestureWindow
		return true
	})
	return ok
}

// BeginCheck 递增快照的离屏预检计数（预检期间绝对禁止 plume.send）。
func (h *PreviewHost) BeginCheck(snapID string) { h.adjustCheckCount(snapID, 1) }

// EndCheck 递减快照的离屏预检计数。
func (h *PreviewHost) EndCheck(snapID string) { h.adjustCheckCount(snapID, -1) }

func (h *PreviewHost) adjustCheckCount(snapID string, delta int) {
	id := strings.TrimSpace(snapID)
	if id == "" {
		return
	}
	h.mutate(func(next *previewHostState) bool {
		rt := next.ensureCard(id)
		if rt.checkingCount+delta < 0 {
			return false
		}
		rt.checkingCount += delta
		next.cards[id] = rt
		return true
	})
}

// CreateOrUpdate 创建或更新预览快照，支持 check:true 离屏预检与无异常凭 ID 发布门禁。
func (h *PreviewHost) CreateOrUpdate(ctx context.Context, lease Lease, req PreviewCreateRequest) (PreviewSnapshot, *PreviewCheckResult, error) {
	sid := normalizeSessionID(req.SessionID)
	hasSource := strings.TrimSpace(req.HTML) != "" || len(req.Files) > 0 || strings.TrimSpace(req.Path) != ""
	id := strings.TrimSpace(req.ID)
	if id != "" {
		if err := ValidateSnapshotID(id); err != nil {
			return PreviewSnapshot{}, nil, err
		}
	}
	if !req.Check && !hasSource {
		return h.publishByID(sid, id, req)
	}
	snap, err := h.buildSnapshot(sid, id, req, hasSource)
	if err != nil {
		return PreviewSnapshot{}, nil, err
	}
	if req.Check {
		snap.Published = false
		savedPre, uErr := h.svc.previewStore.Upsert(snap)
		if uErr != nil {
			return PreviewSnapshot{}, nil, uErr
		}
		res, cErr := h.Check(ctx, lease, savedPre)
		if cErr != nil {
			return PreviewSnapshot{}, nil, cErr
		}
		saved, sErr := h.svc.previewStore.RecordCheckResult(savedPre.ID, res.OK(), res.AllErrors(), res.Height)
		return saved, &res, sErr
	}
	snap.Published = true
	saved, err := h.svc.previewStore.Upsert(snap)
	if err == nil && h.svc.opts.OnPreviewPublished != nil {
		h.svc.opts.OnPreviewPublished(saved)
	}
	return saved, nil, err
}

func (h *PreviewHost) publishByID(sid, id string, req PreviewCreateRequest) (PreviewSnapshot, *PreviewCheckResult, error) {
	if id == "" {
		return PreviewSnapshot{}, nil, ErrInvalidSource
	}
	snap, ok := h.svc.previewStore.Get(id)
	if !ok || snap.SessionID != sid {
		return PreviewSnapshot{}, nil, ErrSnapshotNotFound
	}
	if !snap.Checked || !snap.CheckedOK {
		return PreviewSnapshot{}, nil, ErrPublishUnchecked
	}
	if err := applyPreviewMetaOverrides(&snap, req); err != nil {
		return PreviewSnapshot{}, nil, err
	}
	snap.Published = true
	saved, err := h.svc.previewStore.Upsert(snap)
	if err == nil && h.svc.opts.OnPreviewPublished != nil {
		h.svc.opts.OnPreviewPublished(saved)
	}
	return saved, nil, err
}

func applyPreviewMetaOverrides(snap *PreviewSnapshot, req PreviewCreateRequest) error {
	if strings.TrimSpace(req.Title) != "" {
		snap.Title = strings.TrimSpace(req.Title)
	}
	if req.Height > 0 {
		snap.Height = clampPreviewHeight(req.Height)
	}
	if len(req.State) > 0 {
		normState, err := ValidateStateJSON(req.State)
		if err != nil {
			return err
		}
		snap.State = normState
	}
	return nil
}

func (h *PreviewHost) buildSnapshot(sid, id string, req PreviewCreateRequest, hasSource bool) (PreviewSnapshot, error) {
	snap := PreviewSnapshot{ID: id, SessionID: sid}
	if id != "" {
		if existing, ok := h.svc.previewStore.Get(id); ok {
			if existing.SessionID != sid {
				return PreviewSnapshot{}, ErrSnapshotNotFound
			}
			snap = existing
		}
	}
	if err := applyPreviewMetaOverrides(&snap, req); err != nil {
		return PreviewSnapshot{}, err
	}
	if !hasSource {
		if snap.SourceKind == "" {
			return PreviewSnapshot{}, ErrInvalidSource
		}
		return snap, nil
	}
	srcCount := 0
	if strings.TrimSpace(req.HTML) != "" {
		srcCount++
	}
	if len(req.Files) > 0 {
		srcCount++
	}
	if strings.TrimSpace(req.Path) != "" {
		srcCount++
	}
	if srcCount > 1 {
		return PreviewSnapshot{}, fmt.Errorf("preview: specify only one of html, files, or path")
	}
	snap.Checked = false
	snap.CheckedOK = false
	snap.LastCheckErrors = nil
	snap.HTML = ""
	snap.Files = nil
	snap.LocalPath = ""
	switch {
	case strings.TrimSpace(req.HTML) != "":
		snap.SourceKind = SourceHTML
		snap.HTML = req.HTML
	case len(req.Files) > 0:
		cleanFiles, err := SanitizeVirtualFiles(req.Files)
		if err != nil {
			return PreviewSnapshot{}, err
		}
		snap.SourceKind = SourceFiles
		snap.Files = cleanFiles
	case strings.TrimSpace(req.Path) != "":
		cwd := req.CWD
		if strings.TrimSpace(cwd) == "" && h.svc.opts.ResolveSessionCWD != nil {
			cwd = h.svc.opts.ResolveSessionCWD(sid)
		}
		realPath, err := ValidateLocalHTMLPathWithRoots(req.Path, cwd, h.svc.opts.DataDir, req.ExtraRoots)
		if err != nil {
			return PreviewSnapshot{}, err
		}
		snap.SourceKind = SourceLocalPath
		snap.LocalPath = realPath
		snap.AllowedRoots = normalizePolicyRoots(PolicyOptions{CWD: cwd, ExtraRoots: req.ExtraRoots})
	}
	return snap, nil
}

// Check 在临时 Ephemeral 沙箱 WebView 中离屏预检快照。
func (h *PreviewHost) Check(ctx context.Context, lease Lease, snap PreviewSnapshot) (PreviewCheckResult, error) {
	h.BeginCheck(snap.ID)
	defer h.EndCheck(snap.ID)

	surfID := "preview-check:" + snap.ID
	mountSeq := h.svc.EnsureSurfaceMountSeq(lease, surfID, false)
	if mountSeq == 0 {
		return PreviewCheckResult{}, ErrLeaseRevoked
	}
	binding := PageBinding{
		Lease: lease.Normalize(), SessionID: normalizeSessionID(snap.SessionID),
		ResourceID: snap.ID, SurfaceID: surfID, MountSeq: mountSeq,
	}
	wv, err := h.createSandboxedHandleAndWait(ctx, binding, true, h.svc.opts.DefaultNewWebView)
	if err != nil {
		return PreviewCheckResult{}, err
	}
	if wv == nil {
		return PreviewCheckResult{Height: max(snap.Height, 320), Width: 640}, nil
	}
	defer h.destroyHandle(wv)

	res := PreviewCheckResult{Height: max(snap.Height, 320), Width: 640}
	if val, evalErr := wv.EvalContext(ctx, "window.__plumeMeasure ? window.__plumeMeasure() : ''"); evalErr == nil {
		if raw, ok := val.(string); ok && raw != "" {
			var m struct {
				Width         int      `json:"width"`
				Height        int      `json:"height"`
				Exceptions    []string `json:"exceptions"`
				ConsoleErrors []string `json:"consoleErrors"`
			}
			if json.Unmarshal([]byte(raw), &m) == nil {
				if m.Width > 0 {
					res.Width = m.Width
				}
				if m.Height > 0 {
					res.Height = m.Height
				}
				res.Exceptions = m.Exceptions
				res.ConsoleErrors = m.ConsoleErrors
			}
		}
	}
	capTimeout := previewCheckCaptureTimeout
	if runtime.GOOS == "windows" {
		capTimeout = previewCheckWinCaptureTimeout
	}
	capGate := wv.CaptureGate()
	if capGate == nil {
		capGate = &CaptureGate{}
	}
	if shot, cErr := capGate.Run(ctx, capTimeout, wv.CapturePage); cErr == nil && len(shot) > 0 {
		res.ScreenshotPNG = shot
		h.StorePoster(snap.ID, shot)
	}
	return res, nil
}

func clampPreviewHeight(h int) int {
	if h < 120 {
		return 120
	}
	if h > 2400 {
		return 2400
	}
	return h
}

func (s *Service) revokePluginStateBefore(pid string, maxInstanceGen uint64) {
	s.mutate(func(next *serviceState) bool {
		changed := false
		for lease := range next.activeLeases {
			if lease.PluginID == pid && lease.InstanceGen <= maxInstanceGen {
				delete(next.activeLeases, lease)
				// 仅永久封禁单调运行实例代际，保证停用后重启用产生的新代际可正常使用。
				if lease.InstanceGen > 0 {
					next.revokedLeases[lease] = struct{}{}
				}
				changed = true
			}
		}
		for k := range next.surfaces {
			if k.lease.PluginID == pid && k.lease.InstanceGen <= maxInstanceGen {
				if k.lease.InstanceGen > 0 {
					next.revokedLeases[k.lease] = struct{}{}
				}
				delete(next.surfaces, k)
				changed = true
			}
		}
		for tok, entry := range next.localTokens {
			if entry.binding.Lease.PluginID == pid && entry.binding.Lease.InstanceGen <= maxInstanceGen {
				if entry.binding.Lease.InstanceGen > 0 {
					next.revokedLeases[entry.binding.Lease] = struct{}{}
				}
				delete(next.localTokens, tok)
				changed = true
			}
		}
		return changed
	})
}

func (s *Service) recordRevokedPositiveLeases(leases []Lease) {
	if s == nil || len(leases) == 0 {
		return
	}
	s.mutate(func(next *serviceState) bool {
		changed := false
		for _, raw := range leases {
			if norm := raw.Normalize(); norm.Valid() && norm.InstanceGen > 0 {
				delete(next.activeLeases, norm)
				if _, exists := next.revokedLeases[norm]; !exists {
					next.revokedLeases[norm] = struct{}{}
					changed = true
				}
			}
		}
		return changed
	})
}
