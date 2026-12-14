// slot_meta.go 维护外部插件动态面板与侧栏槽位元数据（setBadge/setTitle/setUnread）、
// 分层模态弹窗遮挡态（设置页不受自身弹窗遮挡，仅受二级弹窗遮挡）及无锁 1.0 响应式通知器。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type uiWatcher struct {
	id  uint64
	ctx *ui.Context
	fn  func()
}

// uiNotifier 提供零互斥锁的跨线程 UI 版本通知器：后台或主线程触发 Notify 时，
// 通过订阅视图捕获的 *ui.Context.Post 切回主线程更新本地 Signal，严格遵守 MyGo 1.0 线程契约。
type uiNotifier struct {
	rev, seq atomic.Uint64
	watchers atomic.Pointer[[]uiWatcher]
}

func (n *uiNotifier) Version() uint64 {
	if n == nil {
		return 0
	}
	return n.rev.Load()
}

func (n *uiNotifier) Watch(c *ui.Context, fn func()) func() {
	if n == nil || c == nil || fn == nil {
		return func() {}
	}
	id := n.seq.Add(1)
	for {
		cur := n.watchers.Load()
		var next []uiWatcher
		if cur != nil {
			next = append(next, *cur...)
		}
		next = append(next, uiWatcher{id: id, ctx: c, fn: fn})
		if n.watchers.CompareAndSwap(cur, &next) {
			break
		}
	}
	return func() {
		for {
			cur := n.watchers.Load()
			if cur == nil || len(*cur) == 0 {
				return
			}
			next, removed := make([]uiWatcher, 0, len(*cur)), false
			for _, w := range *cur {
				if w.id == id {
					removed = true
				} else {
					next = append(next, w)
				}
			}
			if !removed || n.watchers.CompareAndSwap(cur, &next) {
				return
			}
		}
	}
}

func (n *uiNotifier) Notify() {
	if n == nil {
		return
	}
	n.rev.Add(1)
	if cur := n.watchers.Load(); cur != nil {
		for _, w := range *cur {
			if w.ctx != nil && w.fn != nil {
				w.ctx.Post(w.fn)
			}
		}
	}
}

func (n *uiNotifier) Clear() {
	if n != nil {
		n.watchers.Store(nil)
	}
}

// SetModalOccluded 协同主窗模态弹窗状态（向后兼容单参入口）：打开时同时遮挡全部槽位，关闭后恢复。
func (m *Manager) SetModalOccluded(occluded bool) { m.SetOcclusionState(occluded, false, occluded) }

// SetOcclusionState 分层同步主窗与设置弹窗的遮挡态：
// SlotSettings 位于设置弹窗内部，仅受上方二级弹窗（secondaryAboveSettings）遮挡，不受 settingsModalOpen 自身遮挡。
func (m *Manager) SetOcclusionState(mainModalOpen, settingsModalOpen, secondaryAboveSettings bool) {
	if m == nil || m.st == nil {
		return
	}
	anyOpen := mainModalOpen || settingsModalOpen || secondaryAboveSettings
	m.mu.Lock()
	changed := m.st.mainModalOpen != mainModalOpen || m.st.settingsModalOpen != settingsModalOpen ||
		m.st.secondaryAboveSettings != secondaryAboveSettings || m.st.modalOccluded != anyOpen
	if changed {
		m.st.mainModalOpen = mainModalOpen
		m.st.settingsModalOpen = settingsModalOpen
		m.st.secondaryAboveSettings = secondaryAboveSettings
		m.st.modalOccluded = anyOpen
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
}

// IsModalOccluded 报告当前主窗是否存在任意覆盖模态弹窗。
func (m *Manager) IsModalOccluded() bool {
	if m == nil || m.st == nil {
		return false
	}
	m.mu.RLock()
	occluded := m.st.modalOccluded
	m.mu.RUnlock()
	return occluded
}

// IsOccludedFor 报告指定槽位在当前分层模态状态下是否应隐藏原生 WebView 以防止穿透。
func (m *Manager) IsOccludedFor(slot uischema.SlotKind) bool {
	if m == nil || m.st == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if slot == uischema.SlotSettings {
		return m.st.secondaryAboveSettings
	}
	return m.st.mainModalOpen || m.st.settingsModalOpen || m.st.secondaryAboveSettings
}

// SlotMetaVersion 返回动态槽位元数据（setBadge/setTitle/setUnread 及卸载清理）的单调版本号，
// 仅在 slotMeta 发生真实增改删时递增，避免 WebView 高度变化或普通重绘击穿槽位目录快照缓存。
func (m *Manager) SlotMetaVersion() uint64 {
	if m == nil {
		return 0
	}
	return m.slotMetaVer.Load()
}

func (m *Manager) nativeMountResetVersion() uint64 {
	if m == nil {
		return 0
	}
	return m.nativeMountVer.Load()
}

func (m *Manager) snapshotSlotMeta() map[string]SlotMeta {
	if m == nil || m.st == nil || m.slotMetaVer.Load() == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.st.slotMeta) == 0 {
		return nil
	}
	snap := make(map[string]SlotMeta, len(m.st.slotMeta))
	for k, v := range m.st.slotMeta {
		snap[k] = v
	}
	return snap
}

func (m *Manager) updateSlotMeta(pluginID, target string, panelOnly bool, update func(*SlotMeta) bool) {
	key := normalizeMetaKey(pluginID, target)
	if m == nil || m.st == nil || key == "" {
		return
	}
	trimmedPID := strings.TrimSpace(pluginID)
	m.mu.Lock()
	changed := false
	if !m.st.closed {
		cur := m.st.slotMeta[key]
		if update(&cur) || (trimmedPID != "" && cur.PluginID != trimmedPID) {
			if trimmedPID != "" {
				cur.PluginID = trimmedPID
			}
			m.st.slotMeta[key] = cur
			changed = true
			// 因为读路径会在检测到新版本号后再读 slotMeta，所以在持写锁状态下递增版本号以保证可见性顺序。
			m.slotMetaVer.Add(1)
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidateMeta(panelOnly)
	}
}

// SetSlotBadge 更新指定槽位或视图的实时角标计数（负值归零），并在值变化时触发宿主重绘。
func (m *Manager) SetSlotBadge(pluginID, target string, count int) {
	count = max(0, count)
	m.updateSlotMeta(pluginID, target, false, func(cur *SlotMeta) bool {
		if cur.HasBadge && cur.BadgeCount == count {
			return false
		}
		cur.BadgeCount, cur.HasBadge = count, true
		return true
	})
}

// SetSlotTitle 更新指定槽位或面板标签页的动态标题（空串清除覆写以恢复默认标题），并在值变化时仅触发面板域重绘。
func (m *Manager) SetSlotTitle(pluginID, target, title string) {
	trimmed := strings.TrimSpace(title)
	hasTitle := trimmed != ""
	m.updateSlotMeta(pluginID, target, true, func(cur *SlotMeta) bool {
		if cur.HasTitle == hasTitle && cur.Title == trimmed {
			return false
		}
		cur.Title, cur.HasTitle = trimmed, hasTitle
		return true
	})
}

// SetSlotUnread 更新指定槽位或面板标签页的未读红点状态，并在值变化时触发宿主重绘。
func (m *Manager) SetSlotUnread(pluginID, target string, unread bool) {
	m.updateSlotMeta(pluginID, target, false, func(cur *SlotMeta) bool {
		if cur.HasUnread && cur.Unread == unread {
			return false
		}
		cur.Unread, cur.HasUnread = unread, true
		return true
	})
}

// SlotMeta 查询指定槽位或表面 ID 当前的动态元数据快照。
func (m *Manager) SlotMeta(pluginID, target string) (SlotMeta, bool) {
	raw := strings.TrimSpace(target)
	if m == nil || m.st == nil || raw == "" {
		return SlotMeta{}, false
	}
	pid := strings.TrimSpace(pluginID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if pid != "" && !strings.HasPrefix(raw, externalSlotPrefix) {
		if meta, ok := m.st.slotMeta[externalSlotKey(pid, raw)]; ok {
			return meta, true
		}
	}
	meta, ok := m.st.slotMeta[raw]
	return meta, ok
}

// SlotBadgeCount 返回指定外部插件槽位当前的实时角标数，无动态覆写时回落至 fallback。
func (m *Manager) SlotBadgeCount(pluginID, slotID string, fallback int) int {
	if meta, ok := m.SlotMeta(pluginID, slotID); ok && meta.HasBadge {
		return meta.BadgeCount
	}
	return fallback
}

// PanelMeta 返回指定面板标签页当前的动态标题与未读红点，优先匹配多实例 tab 专属键，再回退到面板 kind 键。
func (m *Manager) PanelMeta(tabID int, kind string) (SlotMeta, bool) {
	if kind = strings.TrimSpace(kind); m == nil || m.st == nil || kind == "" {
		return SlotMeta{}, false
	}
	tabKey := fmt.Sprintf("%s:%d", kind, tabID)
	m.mu.RLock()
	tabMeta, hasTab := m.st.slotMeta[tabKey]
	merged, hasKind := m.st.slotMeta[kind]
	m.mu.RUnlock()
	if !hasTab && !hasKind {
		return SlotMeta{}, false
	}
	if hasTab {
		if tabMeta.HasTitle {
			merged.Title, merged.HasTitle = tabMeta.Title, true
		}
		if tabMeta.HasUnread {
			merged.Unread, merged.HasUnread = tabMeta.Unread, true
		}
		if tabMeta.HasBadge {
			merged.BadgeCount, merged.HasBadge = tabMeta.BadgeCount, true
		}
		if merged.PluginID == "" {
			merged.PluginID = tabMeta.PluginID
		}
	}
	return merged, true
}

func (m *Manager) applySlotMetaAction(pluginID, surfaceID string, act uischema.HostAction) (map[string]any, bool, error) {
	switch act.Kind {
	case uischema.HostActionSetBadge, uischema.HostActionSetTitle, uischema.HostActionSetUnread:
	default:
		return nil, false, nil
	}
	pid := strings.TrimSpace(pluginID)
	target := strings.TrimSpace(act.Target)
	if target == "" {
		target = strings.TrimSpace(surfaceID)
	} else if !strings.HasPrefix(target, externalSlotPrefix) && target != surfaceID && pid != "" {
		m.mu.RLock()
		inst := m.st.instances[target]
		owned := inst != nil && inst.desc.PluginID == pid
		m.mu.RUnlock()
		if !owned {
			target = externalSlotKey(pid, target)
		}
	}
	key := normalizeMetaKey(pid, target)
	if key == "" {
		return nil, true, pluginapi.NewError(pluginapi.CodePermissionDenied, "slot metadata target does not belong to caller plugin")
	}
	switch act.Kind {
	case uischema.HostActionSetBadge:
		count := extractBadgeCount(act.Payload)
		m.SetSlotBadge(pid, key, count)
		return map[string]any{"ok": true, "kind": string(act.Kind), "target": target, "count": count}, true, nil
	case uischema.HostActionSetTitle:
		title := strings.TrimSpace(extractPayload[string](act.Payload, "title", "text", "label"))
		m.SetSlotTitle(pid, key, title)
		return map[string]any{"ok": true, "kind": string(act.Kind), "target": target, "title": title}, true, nil
	case uischema.HostActionSetUnread:
		unread := extractPayload[bool](act.Payload, "unread", "value")
		m.SetSlotUnread(pid, key, unread)
		return map[string]any{"ok": true, "kind": string(act.Kind), "target": target, "unread": unread}, true, nil
	}
	return nil, false, nil
}

func clearSurfaceSlotMetaLocked(next *managerState, surfaceID string) bool {
	if _, ok := next.slotMeta[surfaceID]; !ok {
		return false
	}
	delete(next.slotMeta, surfaceID)
	return true
}

func clearPluginSlotMetaLocked(next *managerState, pluginID string) bool {
	deleted := false
	for k, meta := range next.slotMeta {
		if meta.PluginID == pluginID || strings.HasPrefix(k, externalSlotPrefix+pluginID+":") {
			delete(next.slotMeta, k)
			deleted = true
		}
	}
	return deleted
}

func clearPluginNativeMountsLocked(next *managerState, pluginID string) bool {
	deleted := false
	for k := range next.nativeMounts {
		if strings.HasPrefix(k, externalSlotPrefix+pluginID+":") {
			delete(next.nativeMounts, k)
			deleted = true
		}
	}
	return deleted
}

// EnsureNativeSlotMounted 按 (surfaceID, generation) 去重异步触发一次 MountUI，唤醒 onDemand 原生轻槽位插件。
func (m *Manager) EnsureNativeSlotMounted(pluginID, generation, slotID, surfaceID string, kind pluginapi.UISlotKind) {
	if m == nil || m.st == nil || m.cfg.Runtime == nil || pluginID == "" || surfaceID == "" {
		return
	}
	genKey, shouldMount := firstNonEmptyStr(generation, "gen0"), false
	m.mu.Lock()
	if !m.st.closed && m.st.nativeMounts[surfaceID] != genKey {
		if m.st.nativeMounts == nil {
			m.st.nativeMounts = map[string]string{}
		}
		m.st.nativeMounts[surfaceID], shouldMount = genKey, true
	}
	m.mu.Unlock()
	if !shouldMount {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.lifeCtx, mountRPCTimeout)
		defer cancel()
		if _, _, err := m.cfg.Runtime.MountUI(ctx, pluginID, pluginapi.UIMountRequest{SurfaceID: surfaceID, SlotID: slotID, Kind: kind}); err != nil {
			m.mu.Lock()
			if m.st.nativeMounts[surfaceID] == genKey {
				delete(m.st.nativeMounts, surfaceID)
				m.nativeMountVer.Add(1)
			}
			m.mu.Unlock()
			m.reportError(pluginID, err)
			return
		}
		m.invalidate()
	}()
}

// normalizeMetaKey 归一化槽位元数据键；对带 "ext:" 前缀的目标强制校验归属调用插件，阻断跨插件覆写。
func normalizeMetaKey(pluginID, target string) string {
	raw, pid := strings.TrimSpace(target), strings.TrimSpace(pluginID)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, externalSlotPrefix) {
		prefix := externalSlotPrefix + pid + ":"
		if pid == "" || !strings.HasPrefix(raw, prefix) || len(raw) <= len(prefix) {
			return ""
		}
		return raw
	}
	if pid != "" {
		return externalSlotKey(pid, raw)
	}
	return raw
}

func extractBadgeCount(payload map[string]any) int {
	for _, key := range []string{"count", "badge", "value"} {
		switch x := payload[key].(type) {
		case float64:
			if !math.IsNaN(x) && !math.IsInf(x, 0) {
				return max(0, int(x))
			}
		case int:
			return max(0, x)
		case int64:
			return max(0, int(x))
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				return max(0, n)
			}
		}
	}
	return 0
}

func extractPayload[T any](payload map[string]any, keys ...string) T {
	for _, k := range keys {
		if v, ok := payload[k].(T); ok {
			return v
		}
	}
	var zero T
	return zero
}

func detachSurfaceLocked(next *managerState, surfaceID string) *surfaceInstance {
	inst := next.instances[surfaceID]
	if inst != nil {
		delete(next.instances, surfaceID)
		if inst.page != nil {
			delete(next.boundPages, inst.page)
		}
	}
	return inst
}

func externalSlotKey(pluginID, slotID string) string {
	return "ext:" + strings.TrimSpace(pluginID) + ":" + strings.TrimSpace(slotID)
}

func panelSurfaceID(kind string, tabID int, multi bool) string {
	if multi {
		return fmt.Sprintf("%s:%d", kind, tabID)
	}
	return kind
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func encodeNativeEventPayload(payload any) (json.RawMessage, bool) {
	if payload == nil {
		return json.RawMessage(`{}`), true
	}
	switch v := payload.(type) {
	case json.RawMessage:
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), true
		}
		if !json.Valid(trimmed) {
			return nil, false
		}
		return bytes.Clone(trimmed), true
	case []byte:
		trimmed := bytes.TrimSpace(v)
		if len(trimmed) == 0 {
			return json.RawMessage(`{}`), true
		}
		if !json.Valid(trimmed) {
			return nil, false
		}
		return bytes.Clone(trimmed), true
	default:
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, false
		}
		return json.RawMessage(raw), true
	}
}

func pruneExpiredGesturesLocked(next *managerState, now time.Time) bool {
	changed := false
	for tok, rec := range next.gestures {
		if !now.Before(rec.expiresAt) {
			delete(next.gestures, tok)
			changed = true
		}
	}
	cutoff := now.Add(-gestureRateWindow)
	for sid, times := range next.gestureRates {
		filtered := filterRecentTimes(times, cutoff)
		if len(filtered) == 0 {
			delete(next.gestureRates, sid)
			changed = true
		} else if len(filtered) != len(times) {
			next.gestureRates[sid] = filtered
			changed = true
		}
	}
	return changed
}

func evictExcessGesturesLocked(next *managerState, pluginID, surfaceID string, maxKeep int) {
	maxKeep = max(0, maxKeep)
	for {
		count, oldestTok := 0, ""
		var oldestAt time.Time
		for tok, rec := range next.gestures {
			if rec.pluginID != pluginID || rec.surfaceID != surfaceID {
				continue
			}
			count++
			if oldestTok == "" || rec.issuedAt.Before(oldestAt) {
				oldestTok, oldestAt = tok, rec.issuedAt
			}
		}
		if count <= maxKeep || oldestTok == "" {
			return
		}
		delete(next.gestures, oldestTok)
	}
}

func clearSurfaceGesturesLocked(next *managerState, surfaceID string) {
	for tok, rec := range next.gestures {
		if rec.surfaceID == surfaceID {
			delete(next.gestures, tok)
		}
	}
	delete(next.gestureRates, surfaceID)
}

func clearPluginGesturesLocked(next *managerState, pluginID string) {
	for tok, rec := range next.gestures {
		if rec.pluginID == pluginID {
			delete(next.gestures, tok)
		}
	}
}

func filterRecentTimes(src []time.Time, cutoff time.Time) []time.Time {
	if len(src) == 0 {
		return nil
	}
	out := make([]time.Time, 0, len(src))
	for _, ts := range src {
		if !ts.Before(cutoff) {
			out = append(out, ts)
		}
	}
	return out
}

func firstNodeSummaryText(nodes []uischema.Node) string {
	for _, n := range nodes {
		if t := firstNonEmptyStr(n.Text, n.Title, n.Label); t != "" {
			return t
		}
		if sub := firstNodeSummaryText(n.Children); sub != "" {
			return sub
		}
	}
	return ""
}

// SurfaceHeight 返回视图经 resize 记录的高度，未设置时返回 fallback。
func (m *Manager) SurfaceHeight(surfaceID string, fallback float32) float32 {
	if m == nil || m.st == nil {
		return fallback
	}
	id := strings.TrimSpace(surfaceID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	if h := m.st.heights[id]; h > 0 {
		return h
	}
	if inst := m.st.instances[id]; inst != nil && inst.height > 0 {
		return inst.height
	}
	return fallback
}

// bindNativeViewMetricReaders 为内置原生视图组合单轨响应式的宽高与显隐读取器：
// 优先采用构建期绑定的容器 Size()，未完成首帧布局时回退至实例基础信号，并叠加窗口隐藏态。
func bindNativeViewMetricReaders(
	slot pluginapi.UISlotKind,
	baseWidthSig, baseHeightSig *ui.Signal[float32],
	baseShownSig *ui.Signal[bool],
	uiCtx *ui.Context,
	measuredSize ui.Reader[ui.Size],
) (widthReader, heightReader ui.Reader[float32], shownReader ui.Reader[bool]) {
	widthReader, heightReader, shownReader = baseWidthSig, baseHeightSig, baseShownSig
	if measuredSize != nil {
		widthReader = ui.NewMemo(func() float32 {
			if sz := measuredSize.Get(); sz.Width > 0 {
				return sz.Width
			}
			return baseWidthSig.Get()
		})
		if slot == pluginapi.UISlotPage || slot == pluginapi.UISlotPanel {
			heightReader = ui.NewMemo(func() float32 {
				if sz := measuredSize.Get(); sz.Height > 0 {
					return sz.Height
				}
				return baseHeightSig.Get()
			})
		}
	}
	if uiCtx != nil {
		winHidden := uiCtx.WindowHidden()
		shownReader = ui.NewMemo(func() bool {
			return baseShownSig.Get() && !winHidden.Get()
		})
	}
	return widthReader, heightReader, shownReader
}
