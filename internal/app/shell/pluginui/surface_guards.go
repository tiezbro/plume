// surface_guards.go 维护原生视图活跃子弹层守卫（供设置弹窗/独立页/右侧面板拦截 Escape 与遮罩误关）、
// 活跃会话查询、SlotMeta 显式清理与按槽位广播宿主事件。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	hostOverlayStateMethod          = "host.overlay_state"
	maxRevokedInstanceGensPerPlugin = 256
)

type panelMountIdentity struct {
	pluginID    string
	instanceGen string
	mountSeq    uint64
}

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

func markInstanceGenRevokedLocked(st *managerState, pluginID, instGen string) {
	pid := strings.TrimSpace(pluginID)
	tag := strings.TrimSpace(instGen)
	if st == nil || pid == "" || tag == "" {
		return
	}
	if st.revokedInstanceGens == nil {
		st.revokedInstanceGens = map[string]map[string]uint64{}
	}
	gens := st.revokedInstanceGens[pid]
	if gens == nil {
		gens = map[string]uint64{}
		st.revokedInstanceGens[pid] = gens
	}
	if _, exists := gens[tag]; exists {
		return
	}
	if len(gens) >= maxRevokedInstanceGensPerPlugin {
		type revItem struct {
			tag string
			seq uint64
		}
		items := make([]revItem, 0, len(gens))
		for k, seq := range gens {
			items = append(items, revItem{tag: k, seq: seq})
		}
		slices.SortFunc(items, func(a, b revItem) int {
			if a.seq < b.seq {
				return -1
			}
			if a.seq > b.seq {
				return 1
			}
			return strings.Compare(a.tag, b.tag)
		})
		for _, old := range items[:len(items)/2] {
			delete(gens, old.tag)
		}
	}
	st.revokedGenSeq++
	gens[tag] = st.revokedGenSeq
}

func isInstanceGenRevokedLocked(st *managerState, pluginID, instGen string) bool {
	if st == nil {
		return false
	}
	tag := strings.TrimSpace(instGen)
	if tag == "" {
		return false
	}
	gens := st.revokedInstanceGens[strings.TrimSpace(pluginID)]
	if len(gens) == 0 {
		return false
	}
	_, revoked := gens[tag]
	return revoked
}

func recordLastPanelMountLocked(st *managerState, surfaceID, pluginID, instGen string, mountSeq uint64) {
	sid := strings.TrimSpace(surfaceID)
	pid := strings.TrimSpace(pluginID)
	gen := strings.TrimSpace(instGen)
	if st == nil || sid == "" || pid == "" || gen == "" || mountSeq == 0 {
		return
	}
	if st.lastPanelMounts == nil {
		st.lastPanelMounts = map[string]panelMountIdentity{}
	}
	st.lastPanelMounts[sid] = panelMountIdentity{pluginID: pid, instanceGen: gen, mountSeq: mountSeq}
}

func clearPluginLastPanelMountsLocked(st *managerState, pluginID, stoppedTag string, maxMountSeq uint64) {
	if st == nil || len(st.lastPanelMounts) == 0 {
		return
	}
	pid := strings.TrimSpace(pluginID)
	for sid, rec := range st.lastPanelMounts {
		if rec.pluginID != pid {
			continue
		}
		if stoppedTag != "" && rec.instanceGen != stoppedTag {
			continue
		}
		if rec.mountSeq > maxMountSeq {
			continue
		}
		delete(st.lastPanelMounts, sid)
	}
}

func (m *Manager) takeLastPanelMount(surfaceID string) (panelMountIdentity, bool) {
	sid := strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || sid == "" {
		return panelMountIdentity{}, false
	}
	m.mu.Lock()
	rec, ok := m.st.lastPanelMounts[sid]
	if ok {
		delete(m.st.lastPanelMounts, sid)
	}
	m.mu.Unlock()
	return rec, ok
}

func (m *Manager) clearLastPanelMount(surfaceID string) {
	sid := strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || sid == "" {
		return
	}
	m.mu.Lock()
	delete(m.st.lastPanelMounts, sid)
	m.mu.Unlock()
}

func (m *Manager) commitPendingHTMLMount(surfaceID string, inst *surfaceInstance, mountSeq uint64, cleanGen string) {
	if m == nil || m.st == nil || inst == nil {
		return
	}
	var stale *surfaceInstance
	teardownReason := "instance_stopped"
	m.mu.Lock()
	if !m.st.closed && m.st.instances[surfaceID] == inst && inst.mountSeq == mountSeq {
		switch {
		case cleanGen == "":
			inst.mountErr = pluginapi.NewError(pluginapi.CodeProcessExited, "empty plugin instance generation")
			stale = detachSurfaceLocked(m.st, surfaceID)
			clearSurfaceGesturesLocked(m.st, surfaceID)
			clearSurfaceOverlaysLocked(m.st, surfaceID)
			teardownReason = "mount_failed"
		case isInstanceGenRevokedLocked(m.st, inst.desc.PluginID, cleanGen):
			// 该 HTML 挂载在途期间其宿主实例已停止，严禁将已停代际提交为活跃视图，立即摘除并通知重绘。
			inst.mountErr = context.Canceled
			stale = detachSurfaceLocked(m.st, surfaceID)
			clearSurfaceGesturesLocked(m.st, surfaceID)
			clearSurfaceOverlaysLocked(m.st, surfaceID)
		default:
			inst.instanceGeneration = cleanGen
			if inst.desc.Slot == uischema.SlotPanel {
				recordLastPanelMountLocked(m.st, surfaceID, inst.desc.PluginID, cleanGen, mountSeq)
			}
		}
	} else {
		inst.mountErr = context.Canceled
	}
	m.mu.Unlock()
	if stale != nil {
		m.teardownInstance(stale, teardownReason)
		m.invalidate()
	}
}

// DispatchHTMLPublishEvent 在向隔离 HTML WebView 派发 ui.publish 前核对实例代际与 MountSeq，
// 并在同一把锁内锁定目标句柄后直接派发，消除校验与二次查找之间的跨挂载 TOCTOU。
func (m *Manager) DispatchHTMLPublishEvent(pluginID, instanceGeneration string, body pluginapi.UIPublishBody) bool {
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(body.SurfaceID)
	topic := strings.TrimSpace(body.Event)
	instGen := strings.TrimSpace(instanceGeneration)
	if m == nil || m.st == nil || pid == "" || sid == "" || topic == "" || body.MountSeq == 0 {
		return false
	}
	requireGen := m.cfg.Runtime != nil
	if requireGen && instGen == "" {
		return false
	}
	var target WebViewHandle
	m.mu.RLock()
	inst := m.st.instances[sid]
	allowed := !m.st.closed && inst != nil && inst.desc.PluginID == pid && inst.handle != nil && inst.mountSeq == body.MountSeq
	if allowed && (requireGen || inst.instanceGeneration != "") {
		allowed = inst.instanceGeneration != "" && inst.instanceGeneration == instGen
	}
	if allowed {
		target = inst.handle
	}
	m.mu.RUnlock()
	if !allowed || target == nil || target.IsDestroyed() {
		return false
	}
	var payload any
	if raw := bytes.TrimSpace(body.Payload); len(raw) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			return false
		}
	}
	js, err := BuildEventDispatchJS(topic, payload)
	if err != nil {
		m.reportError(pid, err)
		return false
	}
	if evalErr := target.Eval(js); evalErr != nil {
		m.reportError(pid, evalErr)
		return false
	}
	return true
}
