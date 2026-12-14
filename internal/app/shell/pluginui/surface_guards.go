// surface_guards.go 维护原生视图活跃子弹层守卫（供设置弹窗/独立页/右侧面板拦截 Escape 与遮罩误关）、
// 活跃会话查询、SlotMeta 显式清理与按槽位广播宿主事件。
package pluginui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const hostOverlayStateMethod = "host.overlay_state"

type surfaceOverlayState struct {
	pluginID string
	slot     pluginapi.UISlotKind
	open     bool
}

type surfaceOverlayGuard struct {
	id       uint64
	pluginID string
	slot     pluginapi.UISlotKind
	fn       func() bool
}

// CurrentSessionID 返回宿主当前活跃主会话 ID（未注入或为空时返回空串）。
func (m *Manager) CurrentSessionID() string {
	if m == nil || m.cfg.SessionIDFn == nil {
		return ""
	}
	return strings.TrimSpace(m.cfg.SessionIDFn())
}

// ClearSurfaceSlotMeta 主动清理指定表面 ID 的动态标题/未读/角标元数据，并仅在存在变更时递增 SlotMetaVersion。
func (m *Manager) ClearSurfaceSlotMeta(surfaceID string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return false
	}
	m.mu.Lock()
	cleared := clearSurfaceSlotMetaLocked(m.st, surfaceID)
	if cleared {
		m.slotMetaVer.Add(1)
	}
	m.mu.Unlock()
	if cleared {
		m.invalidate()
	}
	return cleared
}

// SetSurfaceOverlayOpen 记录指定原生/外部视图表面当前是否存在活跃子弹层（菜单/日历/编辑器/确认框等）。
func (m *Manager) SetSurfaceOverlayOpen(surfaceID string, open bool) {
	m.setSurfaceOverlayState("", "", surfaceID, open)
}

func (m *Manager) setSurfaceOverlayState(pluginID string, slot pluginapi.UISlotKind, surfaceID string, open bool) {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return
	}
	pluginID = strings.TrimSpace(pluginID)
	changed := false
	m.mu.Lock()
	if !m.st.closed {
		if m.st.surfaceOverlays == nil {
			m.st.surfaceOverlays = map[string]surfaceOverlayState{}
		}
		if open {
			if pluginID == "" || slot == "" {
				if inst := m.st.nativeInstances[surfaceID]; inst != nil {
					if pluginID == "" {
						pluginID = inst.pluginID
					}
					if slot == "" {
						slot = inst.slot
					}
				} else if pluginID == "" {
					pluginID = pluginIDFromExternalSurface(surfaceID)
				}
			}
			prev, exists := m.st.surfaceOverlays[surfaceID]
			next := surfaceOverlayState{pluginID: pluginID, slot: slot, open: true}
			if !exists || prev != next {
				m.st.surfaceOverlays[surfaceID] = next
				changed = true
			}
		} else if _, exists := m.st.surfaceOverlays[surfaceID]; exists {
			delete(m.st.surfaceOverlays, surfaceID)
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
}

// RegisterSurfaceOverlayGuard 为指定表面注册动态子弹层探测回调，返回幂等注销函数；
// 探测回调始终在锁外执行，避免与 UI 信号或插件状态形成锁顺序环。
func (m *Manager) RegisterSurfaceOverlayGuard(surfaceID string, guard func() bool) func() {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" || guard == nil {
		return func() {}
	}
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		return func() {}
	}
	if m.st.surfaceOverlayGuards == nil {
		m.st.surfaceOverlayGuards = map[string][]surfaceOverlayGuard{}
	}
	m.st.overlayGuardSeq++
	id := m.st.overlayGuardSeq
	pluginID := pluginIDFromExternalSurface(surfaceID)
	var slot pluginapi.UISlotKind
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		pluginID = inst.pluginID
		slot = inst.slot
	}
	m.st.surfaceOverlayGuards[surfaceID] = append(m.st.surfaceOverlayGuards[surfaceID], surfaceOverlayGuard{
		id: id, pluginID: pluginID, slot: slot, fn: guard,
	})
	m.mu.Unlock()
	m.invalidate()

	return func() {
		if m == nil || m.st == nil {
			return
		}
		removed := false
		m.mu.Lock()
		list := m.st.surfaceOverlayGuards[surfaceID]
		for i, item := range list {
			if item.id == id {
				list = append(list[:i], list[i+1:]...)
				removed = true
				break
			}
		}
		if removed {
			if len(list) == 0 {
				delete(m.st.surfaceOverlayGuards, surfaceID)
			} else {
				m.st.surfaceOverlayGuards[surfaceID] = list
			}
		}
		m.mu.Unlock()
		if removed {
			m.invalidate()
		}
	}
}

// HasSurfaceOverlay 报告指定表面当前是否存在活跃子弹层（含上报态与动态守卫回调）。
func (m *Manager) HasSurfaceOverlay(surfaceID string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return false
	}
	var guards []func() bool
	m.mu.RLock()
	if !m.st.closed {
		if st, ok := m.st.surfaceOverlays[surfaceID]; ok && st.open {
			m.mu.RUnlock()
			return true
		}
		for _, g := range m.st.surfaceOverlayGuards[surfaceID] {
			if g.fn != nil {
				guards = append(guards, g.fn)
			}
		}
	}
	m.mu.RUnlock()
	for _, fn := range guards {
		if fn() {
			return true
		}
	}
	return false
}

// HasSlotKindOverlay 报告指定槽位类型（及可选 pluginID，空串匹配全部插件）下是否存在任意活跃子弹层。
func (m *Manager) HasSlotKindOverlay(slot pluginapi.UISlotKind, pluginID string) bool {
	if m == nil || m.st == nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	var guards []func() bool
	m.mu.RLock()
	if !m.st.closed {
		for sid, st := range m.st.surfaceOverlays {
			if !st.open {
				continue
			}
			effPID, effSlot := m.resolveOverlayOwnerLocked(sid, st.pluginID, st.slot)
			if matchOverlayFilter(effPID, effSlot, pid, slot) {
				m.mu.RUnlock()
				return true
			}
		}
		for sid, list := range m.st.surfaceOverlayGuards {
			for _, g := range list {
				if g.fn == nil {
					continue
				}
				effPID, effSlot := m.resolveOverlayOwnerLocked(sid, g.pluginID, g.slot)
				if matchOverlayFilter(effPID, effSlot, pid, slot) {
					guards = append(guards, g.fn)
				}
			}
		}
	}
	m.mu.RUnlock()
	for _, fn := range guards {
		if fn() {
			return true
		}
	}
	return false
}

func (m *Manager) resolveOverlayOwnerLocked(surfaceID, pluginID string, slot pluginapi.UISlotKind) (string, pluginapi.UISlotKind) {
	if inst := m.st.nativeInstances[surfaceID]; inst != nil {
		if pluginID == "" {
			pluginID = inst.pluginID
		}
		if slot == "" {
			slot = inst.slot
		}
	}
	if pluginID == "" {
		pluginID = pluginIDFromExternalSurface(surfaceID)
	}
	return pluginID, slot
}

func matchOverlayFilter(effPID string, effSlot pluginapi.UISlotKind, wantPID string, wantSlot pluginapi.UISlotKind) bool {
	if wantPID != "" && effPID != wantPID {
		return false
	}
	if wantSlot != "" && effSlot != wantSlot {
		return false
	}
	return true
}

func pluginIDFromExternalSurface(surfaceID string) string {
	if !strings.HasPrefix(surfaceID, externalSlotPrefix) {
		return ""
	}
	rest := strings.TrimPrefix(surfaceID, externalSlotPrefix)
	if idx := strings.IndexByte(rest, ':'); idx > 0 {
		return rest[:idx]
	}
	return ""
}

func clearSurfaceOverlaysLocked(st *managerState, surfaceID string) bool {
	changed := false
	if _, ok := st.surfaceOverlays[surfaceID]; ok {
		delete(st.surfaceOverlays, surfaceID)
		changed = true
	}
	if _, ok := st.surfaceOverlayGuards[surfaceID]; ok {
		delete(st.surfaceOverlayGuards, surfaceID)
		changed = true
	}
	return changed
}

func clearPluginOverlaysLocked(st *managerState, pluginID string) bool {
	changed := false
	prefix := externalSlotPrefix + pluginID + ":"
	for sid, ov := range st.surfaceOverlays {
		if ov.pluginID == pluginID || strings.HasPrefix(sid, prefix) {
			delete(st.surfaceOverlays, sid)
			changed = true
		}
	}
	for sid, list := range st.surfaceOverlayGuards {
		if strings.HasPrefix(sid, prefix) {
			delete(st.surfaceOverlayGuards, sid)
			changed = true
			continue
		}
		kept := list[:0]
		for _, g := range list {
			if g.pluginID == pluginID {
				changed = true
			} else {
				kept = append(kept, g)
			}
		}
		if len(kept) == 0 {
			delete(st.surfaceOverlayGuards, sid)
		} else {
			st.surfaceOverlayGuards[sid] = kept
		}
	}
	return changed
}

func (m *Manager) handleHostOverlayStateCall(
	pluginID string,
	slot pluginapi.UISlotKind,
	surfaceID string,
	args json.RawMessage,
	postUI func(func()),
	done func(json.RawMessage, error),
) {
	var body struct {
		Open           *bool `json:"open"`
		ConsumesEscape *bool `json:"consumesEscape"`
	}
	if raw := bytes.TrimSpace(args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		_ = json.Unmarshal(raw, &body)
	}
	open := false
	switch {
	case body.Open != nil:
		open = *body.Open
	case body.ConsumesEscape != nil:
		open = *body.ConsumesEscape
	}
	m.setSurfaceOverlayState(pluginID, slot, surfaceID, open)
	if done != nil {
		postUI(func() { done(json.RawMessage(`{"ok":true}`), nil) })
	}
}

// DispatchHostEventToSlot 向指定槽位类型（及可选 pluginID）的当前已挂载原生视图广播宿主事件（如窗口重获焦点）。
func (m *Manager) DispatchHostEventToSlot(slot pluginapi.UISlotKind, pluginID, event string, payload json.RawMessage) int {
	event = strings.TrimSpace(event)
	pid := strings.TrimSpace(pluginID)
	if m == nil || m.st == nil || event == "" {
		return 0
	}
	type target struct{ surfaceID, slotID string }
	var targets []target
	m.mu.RLock()
	if !m.st.closed {
		for sid, inst := range m.st.nativeInstances {
			if inst == nil {
				continue
			}
			if slot != "" && inst.slot != slot {
				continue
			}
			if pid != "" && inst.pluginID != pid {
				continue
			}
			targets = append(targets, target{surfaceID: sid, slotID: inst.slotID})
		}
	}
	m.mu.RUnlock()
	sent := 0
	for _, tgt := range targets {
		if m.DispatchHostNativeViewEvent(tgt.surfaceID, tgt.slotID, event, payload) {
			sent++
		}
	}
	return sent
}

// HasSettingsChildOverlay 报告指定插件（空串匹配全部插件）的设置页原生/HTML 视图当前是否存在活跃子弹层。
func (a *ExternalUIAdapter) HasSettingsChildOverlay(pluginID string) bool {
	if a == nil || a.cfg.Manager == nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	return a.cfg.Manager.HasSlotKindOverlay(pluginapi.UISlotNativeSettings, pid) ||
		a.cfg.Manager.HasSlotKindOverlay(pluginapi.UISlotSettings, pid)
}

// HasRailPageOverlay 报告指定独立页（含配套左侧栏槽位）当前是否存在活跃内部浮层（如详情层/搜索框/确认弹窗）。
func (a *ExternalUIAdapter) HasRailPageOverlay(pageID string) bool {
	pageID = strings.TrimSpace(pageID)
	if a == nil || a.cfg.Manager == nil || pageID == "" || !strings.HasPrefix(pageID, externalSlotPrefix) {
		return false
	}
	if a.cfg.Manager.HasSurfaceOverlay(pageID) {
		return true
	}
	if snap := a.catalogSnapshot(); snap != nil {
		if sb, ok := snap.pageSidebarByPageID[pageID]; ok {
			if a.cfg.Manager.HasSurfaceOverlay(externalSlotKey(sb.PluginID, sb.Slot.ID)) {
				return true
			}
		}
	}
	if pid := pluginIDFromExternalSurface(pageID); pid != "" {
		return a.cfg.Manager.HasSlotKindOverlay(pluginapi.UISlotPage, pid) ||
			a.cfg.Manager.HasSlotKindOverlay(pluginapi.UISlotPageSidebar, pid)
	}
	return false
}

func (a *ExternalUIAdapter) hasPanelEscapeOverlay(tabID int, kind string) bool {
	if a == nil || !strings.HasPrefix(kind, externalSlotPrefix) {
		return false
	}
	if cur := a.closePrompt.Load(); cur != nil && cur.tabID == tabID && cur.kind == kind {
		return true
	}
	if a.cfg.Manager == nil {
		return false
	}
	if a.cfg.Manager.HasSurfaceOverlay(fmt.Sprintf("%s:%d", kind, tabID)) {
		return true
	}
	e, ok := a.findSlot(pluginapi.UISlotPanel, kind)
	if !ok || !e.Slot.MultiInstance {
		return a.cfg.Manager.HasSurfaceOverlay(kind)
	}
	return false
}
