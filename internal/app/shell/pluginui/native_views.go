// native_views.go 实现内置可信插件原生视图的静态注册表（PluginID + Slot + SlotID）、
// 目录双向一致性核验 ValidateBuiltinViewBindings、来源强隔离查找 LookupNativeView，
// 以及面向内置原生视图的 pluginsurface.View 装配（绑定挂载生命周期的 Call/Subscribe/Gesture）。
package pluginui

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

const nativeViewRPCTimeout = 30 * time.Second

// NativeViewKey 以 (PluginID, Slot, SlotID) 唯一标识内置可信插件的原生 Go 视图渲染入口。
type NativeViewKey struct {
	PluginID string
	Slot     pluginapi.UISlotKind
	SlotID   string
}

// NativeViewRenderer 是绑定至单个内置槽位的原生 MyGo 视图构造函数。
type NativeViewRenderer func(pluginsurface.View)

// NativeViewContext 承载宿主挂载内置原生视图时的输入身份、展示尺寸与请求卡参数（仅用于 pluginui 挂载边界）。
type NativeViewContext struct {
	PluginID          string
	DisplayName       string
	Generation        string
	SlotID            string
	SurfaceID         string
	Slot              pluginapi.UISlotKind
	SessionID         string
	OwnerSessionID    string
	PaneID            string
	WindowID          string
	TabID             int
	InitialContext    json.RawMessage
	Width             float32
	Height            float32
	Shown             bool
	Popout            bool
	ExtraCount        func() int
	ExpiresAt         time.Time
	HostManagedMotion bool
}

func normalizeNativeViewKey(key NativeViewKey) NativeViewKey {
	return NativeViewKey{
		PluginID: strings.TrimSpace(key.PluginID),
		Slot:     pluginapi.UISlotKind(strings.TrimSpace(string(key.Slot))),
		SlotID:   strings.TrimSpace(key.SlotID),
	}
}

func isNativeViewMountableSlot(kind pluginapi.UISlotKind) bool {
	switch kind {
	case pluginapi.UISlotPage,
		pluginapi.UISlotPageSidebar,
		pluginapi.UISlotPanel,
		pluginapi.UISlotSettings,
		pluginapi.UISlotNativeSettings,
		pluginapi.UISlotToolCard,
		pluginapi.UISlotRequestCard,
		pluginapi.UISlotComposerChip,
		pluginapi.UISlotComposerAbove,
		pluginapi.UISlotCodeBlock,
		pluginapi.UISlotDocumentViewer,
		pluginapi.UISlotConversationCard,
		pluginapi.UISlotAgentDelivery:
		return true
	default:
		return false
	}
}

// isMandatoryBuiltinNativeSlot 报告内置插件声明该槽位时是否必须绑定 Go 原生视图渲染函数。
// 保留声明式轻槽位（native_settings、composer_chip、composer_above、environment_section、session_mark 等）
// 允许在未登记原生键时继续由 pluginsurface 声明式文档渲染，不误报缺绑定。
func isMandatoryBuiltinNativeSlot(kind pluginapi.UISlotKind) bool {
	switch kind {
	case pluginapi.UISlotPage,
		pluginapi.UISlotPageSidebar,
		pluginapi.UISlotPanel,
		pluginapi.UISlotSettings,
		pluginapi.UISlotToolCard,
		pluginapi.UISlotRequestCard,
		pluginapi.UISlotCodeBlock,
		pluginapi.UISlotDocumentViewer,
		pluginapi.UISlotConversationCard,
		pluginapi.UISlotAgentDelivery:
		return true
	default:
		return false
	}
}

// RegisterNativeView 在管理器中一次性登记指定内置槽位的原生视图渲染函数。
// 空 PluginID/空 Slot/空 SlotID/非可挂载槽位/空 render/重复键或管理器已关闭时均返回明确错误，禁止覆盖已有键。
func (m *Manager) RegisterNativeView(key NativeViewKey, render NativeViewRenderer) error {
	if m == nil || m.st == nil {
		return ErrManagerClosed
	}
	norm := normalizeNativeViewKey(key)
	if norm.PluginID == "" || norm.Slot == "" || norm.SlotID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "native view key requires non-empty pluginId, slot, and slotId")
	}
	if !pluginapi.ValidUISlotKind(norm.Slot) || !isNativeViewMountableSlot(norm.Slot) {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("slot kind %q does not support native view registration", norm.Slot))
	}
	if render == nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("native view renderer for %s/%s/%s must not be nil", norm.PluginID, norm.Slot, norm.SlotID))
	}
	m.mu.Lock()
	if m.st.closed {
		m.mu.Unlock()
		return ErrManagerClosed
	}
	if m.st.nativeViews == nil {
		m.st.nativeViews = map[NativeViewKey]NativeViewRenderer{}
	}
	if _, dup := m.st.nativeViews[norm]; dup {
		m.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("duplicate native view registration for %s/%s/%s", norm.PluginID, norm.Slot, norm.SlotID))
	}
	m.st.nativeViews[norm] = render
	m.mu.Unlock()
	m.invalidate()
	return nil
}

// LookupNativeView 仅对 Origin == "builtin" 的可信目录项按 (PluginID, Slot.Kind, Slot.ID) 查找内置原生视图函数；
// 任何外置来源（market/local/env 等）或空来源绝不命中内置视图函数。
func (m *Manager) LookupNativeView(entry ExternalSlotEntry) (NativeViewRenderer, bool) {
	if m == nil || m.st == nil || strings.TrimSpace(entry.Origin) != "builtin" {
		return nil, false
	}
	key := normalizeNativeViewKey(NativeViewKey{
		PluginID: entry.PluginID,
		Slot:     entry.Slot.Kind,
		SlotID:   entry.Slot.ID,
	})
	if key.PluginID == "" || key.Slot == "" || key.SlotID == "" {
		return nil, false
	}
	m.mu.RLock()
	if m.st.closed {
		m.mu.RUnlock()
		return nil, false
	}
	fn, ok := m.st.nativeViews[key]
	m.mu.RUnlock()
	return fn, ok && fn != nil
}

// HasNativeViewKey 报告指定 (PluginID, Slot, SlotID) 是否已在管理器中登记内置原生视图，
// 供适配层在混合声明式槽位（native_settings/composer_chip/composer_above）上强制单生产者排他渲染。
func (m *Manager) HasNativeViewKey(key NativeViewKey) bool {
	if m == nil || m.st == nil {
		return false
	}
	norm := normalizeNativeViewKey(key)
	if norm.PluginID == "" || norm.Slot == "" || norm.SlotID == "" {
		return false
	}
	m.mu.RLock()
	if m.st.closed {
		m.mu.RUnlock()
		return false
	}
	fn, ok := m.st.nativeViews[norm]
	m.mu.RUnlock()
	return ok && fn != nil
}

// ValidateBuiltinViewBindings 在完成全部内置清单注册后执行双向绑定一致性核验：
//   - 正向：每条已登记 NativeViewKey 在 Origin == "builtin" 目录中均存在唯一匹配槽位且槽位类型一致；
//   - 反向：目录中 Origin == "builtin" 且需原生视图承载的非声明式槽位均已登记，且不存在重复键、HTML 资产残留或多生产者冲突；
//   - 保留的声明式轻槽位（native_settings/composer_above/environment_section/session_mark/delete_note 等）正常放行，不误报。
func (m *Manager) ValidateBuiltinViewBindings(catalog []ExternalSlotEntry) error {
	if m == nil || m.st == nil {
		return ErrManagerClosed
	}
	m.mu.RLock()
	if m.st.closed {
		m.mu.RUnlock()
		return ErrManagerClosed
	}
	registered := make([]NativeViewKey, 0, len(m.st.nativeViews))
	registeredSet := make(map[NativeViewKey]struct{}, len(m.st.nativeViews))
	for k, fn := range m.st.nativeViews {
		if fn != nil {
			registered = append(registered, k)
			registeredSet[k] = struct{}{}
		}
	}
	m.mu.RUnlock()

	slices.SortFunc(registered, compareNativeViewKey)

	type pluginSlotPair struct {
		pluginID string
		slotID   string
	}
	builtinByPair := make(map[pluginSlotPair]pluginapi.UISlotKind)
	builtinEntries := make([]ExternalSlotEntry, 0, len(catalog))
	pageSidebarOwner := make(map[string]NativeViewKey)
	toolCardOwner := make(map[string]NativeViewKey)
	requestCardOwner := make(map[string]NativeViewKey)
	var wildcardRequestOwner *NativeViewKey
	var errs []error

	for _, e := range catalog {
		if strings.TrimSpace(e.Origin) != "builtin" {
			continue
		}
		pid := strings.TrimSpace(e.PluginID)
		sid := strings.TrimSpace(e.Slot.ID)
		kind := e.Slot.Kind
		if pid == "" || sid == "" || !pluginapi.ValidUISlotKind(kind) {
			errs = append(errs, fmt.Errorf("invalid builtin catalog slot entry: plugin=%q slot=%q id=%q", e.PluginID, e.Slot.Kind, e.Slot.ID))
			continue
		}
		key := NativeViewKey{PluginID: pid, Slot: kind, SlotID: sid}
		if strings.TrimSpace(e.Slot.Entry) != "" {
			errs = append(errs, fmt.Errorf("builtin slot %s/%s/%s must not declare HTML entry %q", pid, kind, sid, e.Slot.Entry))
		}
		if strings.TrimSpace(string(e.Slot.Presentation)) != "" {
			errs = append(errs, fmt.Errorf("builtin slot %s/%s/%s must omit presentation %q", pid, kind, sid, e.Slot.Presentation))
		}
		pair := pluginSlotPair{pluginID: pid, slotID: sid}
		if prevKind, dup := builtinByPair[pair]; dup {
			errs = append(errs, fmt.Errorf("duplicate builtin slot id %s/%s (kinds %s and %s)", pid, sid, prevKind, kind))
			continue
		}
		builtinByPair[pair] = kind
		builtinEntries = append(builtinEntries, e)
		errs = append(errs, checkBuiltinDualProducer(e, key, pageSidebarOwner, toolCardOwner, requestCardOwner, &wildcardRequestOwner)...)
	}

	for _, key := range registered {
		gotKind, ok := builtinByPair[pluginSlotPair{pluginID: key.PluginID, slotID: key.SlotID}]
		if !ok {
			errs = append(errs, fmt.Errorf("registered native view %s/%s/%s has no matching builtin manifest slot", key.PluginID, key.Slot, key.SlotID))
			continue
		}
		if gotKind != key.Slot {
			errs = append(errs, fmt.Errorf("registered native view %s/%s/%s slot kind mismatch: manifest declares %s", key.PluginID, key.Slot, key.SlotID, gotKind))
		}
	}

	slices.SortFunc(builtinEntries, func(a, b ExternalSlotEntry) int {
		return compareNativeViewKey(
			NativeViewKey{PluginID: strings.TrimSpace(a.PluginID), Slot: a.Slot.Kind, SlotID: strings.TrimSpace(a.Slot.ID)},
			NativeViewKey{PluginID: strings.TrimSpace(b.PluginID), Slot: b.Slot.Kind, SlotID: strings.TrimSpace(b.Slot.ID)},
		)
	})
	for _, e := range builtinEntries {
		if !isMandatoryBuiltinNativeSlot(e.Slot.Kind) {
			continue
		}
		key := NativeViewKey{
			PluginID: strings.TrimSpace(e.PluginID),
			Slot:     e.Slot.Kind,
			SlotID:   strings.TrimSpace(e.Slot.ID),
		}
		if _, ok := registeredSet[key]; !ok {
			errs = append(errs, fmt.Errorf("builtin slot %s/%s/%s is missing a registered native view", key.PluginID, key.Slot, key.SlotID))
		}
	}
	return errors.Join(errs...)
}

func checkBuiltinDualProducer(
	e ExternalSlotEntry,
	key NativeViewKey,
	pageSidebarOwner map[string]NativeViewKey,
	toolCardOwner map[string]NativeViewKey,
	requestCardOwner map[string]NativeViewKey,
	wildcardRequestOwner **NativeViewKey,
) []error {
	var errs []error
	switch e.Slot.Kind {
	case pluginapi.UISlotPageSidebar:
		pageID := strings.TrimSpace(e.Slot.PageID)
		if pageID == "" {
			errs = append(errs, fmt.Errorf("builtin page_sidebar %s/%s requires non-empty pageId", key.PluginID, key.SlotID))
		} else {
			pk := key.PluginID + ":" + pageID
			if prev, dup := pageSidebarOwner[pk]; dup {
				errs = append(errs, fmt.Errorf("duplicate builtin page_sidebar for %s: %s and %s", pk, prev.SlotID, key.SlotID))
			} else {
				pageSidebarOwner[pk] = key
			}
		}
	case pluginapi.UISlotToolCard:
		for _, tn := range e.Slot.Tools {
			tool := strings.TrimSpace(tn)
			if tool == "" {
				continue
			}
			for _, tk := range builtinToolKeys(key.PluginID, tool) {
				if prev, dup := toolCardOwner[tk]; dup && prev != key {
					errs = append(errs, fmt.Errorf("dual builtin tool_card producer for %q: %s/%s and %s/%s", tk, prev.PluginID, prev.SlotID, key.PluginID, key.SlotID))
				} else {
					toolCardOwner[tk] = key
				}
			}
		}
	case pluginapi.UISlotRequestCard:
		if len(e.Slot.Tools) == 0 {
			if *wildcardRequestOwner != nil && **wildcardRequestOwner != key {
				prev := **wildcardRequestOwner
				errs = append(errs, fmt.Errorf("dual builtin wildcard request_card producer: %s/%s and %s/%s", prev.PluginID, prev.SlotID, key.PluginID, key.SlotID))
			} else {
				cp := key
				*wildcardRequestOwner = &cp
			}
		} else {
			for _, tn := range e.Slot.Tools {
				tool := strings.TrimSpace(tn)
				if tool == "" {
					continue
				}
				for _, tk := range builtinToolKeys(key.PluginID, tool) {
					if prev, dup := requestCardOwner[tk]; dup && prev != key {
						errs = append(errs, fmt.Errorf("dual builtin request_card producer for %q: %s/%s and %s/%s", tk, prev.PluginID, prev.SlotID, key.PluginID, key.SlotID))
					} else {
						requestCardOwner[tk] = key
					}
				}
			}
		}
	}
	return errs
}

func builtinToolKeys(pluginID, tool string) []string {
	if strings.Contains(tool, "/") {
		return []string{tool}
	}
	return []string{tool, pluginID + "/" + tool}
}

func compareNativeViewKey(a, b NativeViewKey) int {
	return cmp.Or(
		cmp.Compare(a.PluginID, b.PluginID),
		cmp.Compare(string(a.Slot), string(b.Slot)),
		cmp.Compare(a.SlotID, b.SlotID),
	)
}

func (m *Manager) buildNativeView(nvCtx NativeViewContext, mountSeq uint64, uiCtx *ui.Context, measuredSize ui.Reader[ui.Size]) pluginsurface.View {
	pluginID := strings.TrimSpace(nvCtx.PluginID)
	slotID := firstNonEmptyStr(nvCtx.SlotID, string(nvCtx.Slot))
	surfaceID := strings.TrimSpace(nvCtx.SurfaceID)
	sessionID := strings.TrimSpace(nvCtx.SessionID)
	ownerSessionID := strings.TrimSpace(nvCtx.OwnerSessionID)
	paneID := strings.TrimSpace(nvCtx.PaneID)
	windowID := strings.TrimSpace(nvCtx.WindowID)

	var inst *nativeViewInstance
	var instGen string
	var baseWidthSig, baseHeightSig *ui.Signal[float32]
	var baseShownSig *ui.Signal[bool]
	if m != nil && m.st != nil {
		m.mu.RLock()
		if cur := m.st.nativeInstances[surfaceID]; cur != nil && cur.pluginID == pluginID && cur.mountSeq == mountSeq {
			inst, instGen = cur, cur.instanceGeneration
			baseWidthSig, baseHeightSig, baseShownSig = cur.widthSig, cur.heightSig, cur.shownSig
		}
		m.mu.RUnlock()
	}
	if baseWidthSig == nil {
		baseWidthSig = ui.NewSignal(nvCtx.Width)
	}
	if baseHeightSig == nil {
		baseHeightSig = ui.NewSignal(nvCtx.Height)
	}
	if baseShownSig == nil {
		baseShownSig = ui.NewSignal(nvCtx.Shown)
	}
	widthReader, heightReader, shownReader := bindNativeViewMetricReaders(nvCtx.Slot, baseWidthSig, baseHeightSig, baseShownSig, uiCtx, measuredSize)

	rpcSessionID := firstNonEmptyStr(sessionID, ownerSessionID)
	postUI := func(fn func()) {
		if fn == nil {
			return
		}
		if uiCtx != nil {
			uiCtx.Post(fn)
			return
		}
		fn()
	}

	callFn := func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		cleanMethod := strings.TrimSpace(method)
		if cleanMethod == "" {
			postUI(func() {
				if done != nil {
					done(nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui.rpc method must not be empty"))
				}
			})
			return
		}
		cleanArgs := bytes.Clone(bytes.TrimSpace(args))
		if len(cleanArgs) == 0 {
			cleanArgs = json.RawMessage(`{}`)
		} else if !json.Valid(cleanArgs) {
			postUI(func() {
				if done != nil {
					done(nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui.rpc args must be valid JSON"))
				}
			})
			return
		}
		if cleanMethod == hostOverlayStateMethod {
			m.handleHostOverlayStateCall(pluginID, nvCtx.Slot, surfaceID, cleanArgs, postUI, done)
			return
		}
		if m == nil || m.cfg.Runtime == nil {
			postUI(func() {
				if done != nil {
					done(nil, pluginapi.NewError(pluginapi.CodeUnsupported, "plugin runtime unavailable"))
				}
			})
			return
		}
		if inst == nil || inst.mountCtx == nil || inst.mountCtx.Err() != nil {
			return
		}
		mountCtx := inst.mountCtx
		go func() {
			if mountCtx.Err() != nil {
				return
			}
			committedGen, err := m.waitNativeMountCommitted(mountCtx, inst)
			if err != nil {
				if mountCtx.Err() != nil {
					return
				}
				if done != nil {
					postUI(func() {
						if mountCtx.Err() == nil {
							done(nil, err)
						}
					})
				}
				return
			}
			rpcCtx, cancel := context.WithTimeout(mountCtx, nativeViewRPCTimeout)
			resp, rpcErr := m.cfg.Runtime.InvokeUIRPC(rpcCtx, pluginID, committedGen, mountSeq, pluginapi.UIRPCRequest{
				SurfaceID: surfaceID,
				Method:    cleanMethod,
				SessionID: rpcSessionID,
				Args:      cleanArgs,
			})
			cancel()
			if mountCtx.Err() != nil {
				return
			}
			if rpcErr != nil {
				m.reportError(pluginID, rpcErr)
				if done != nil {
					postUI(func() {
						if mountCtx.Err() == nil {
							done(nil, rpcErr)
						}
					})
				}
				return
			}
			res := bytes.Clone(bytes.TrimSpace(resp.Result))
			if len(res) == 0 {
				res = json.RawMessage(`{}`)
			}
			if done != nil {
				postUI(func() {
					if mountCtx.Err() == nil {
						done(res, nil)
					}
				})
			}
		}()
	}

	subscribeFn := func(receive func(topic string, payload json.RawMessage)) func() {
		if m == nil || inst == nil || receive == nil {
			return func() {}
		}
		return m.subscribeNativeInstance(inst, uiCtx, receive)
	}

	gestureFn := func(actionID, targetID string) (string, error) {
		if m == nil || m.st == nil || inst == nil {
			return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "native view mount inactive")
		}
		m.mu.RLock()
		active := !m.st.closed && m.st.nativeInstances[surfaceID] == inst && inst.mountSeq == mountSeq
		curGen := inst.instanceGeneration
		m.mu.RUnlock()
		if !active {
			return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "native view mount inactive")
		}
		if curGen == "" {
			curGen = m.activePluginGeneration(pluginID)
		}
		return m.IssueGesture(pluginID, curGen, surfaceID, mountSeq, actionID, targetID)
	}

	cacheGen := firstNonEmptyStr(nvCtx.Generation, "gen0")
	return pluginsurface.View{
		PluginID:           pluginID,
		SlotID:             slotID,
		SurfaceID:          surfaceID,
		InstanceGeneration: instGen,
		SessionID:          sessionID,
		OwnerSessionID:     ownerSessionID,
		PaneID:             paneID,
		WindowID:           windowID,
		MountSeq:           mountSeq,
		TabID:              nvCtx.TabID,
		Width:              widthReader,
		Height:             heightReader,
		Shown:              shownReader,
		Popout:             nvCtx.Popout,
		InitialContext:     bytes.Clone(bytes.TrimSpace(nvCtx.InitialContext)),
		ExtraCount:         nvCtx.ExtraCount,
		ExpiresAt:          nvCtx.ExpiresAt,
		HostManagedMotion:  nvCtx.HostManagedMotion,
		Call:               callFn,
		Subscribe:          subscribeFn,
		Gesture:            gestureFn,
		Cache:              m.bindViewCache(pluginID, cacheGen, windowID),
	}
}

func (m *Manager) waitNativeMountCommitted(ctx context.Context, inst *nativeViewInstance) (string, error) {
	if m == nil || m.st == nil || inst == nil {
		return "", pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted")
	}
	for {
		m.mu.RLock()
		if m.st.closed {
			m.mu.RUnlock()
			return "", ErrManagerClosed
		}
		committed := inst.mountCommitted
		gen := inst.instanceGeneration
		mountErr := inst.mountErr
		done := inst.mountDone
		active := m.st.nativeInstances[inst.surfaceID] == inst
		m.mu.RUnlock()

		if mountErr != nil {
			return "", mountErr
		}
		if committed || done == nil {
			if !active {
				return "", context.Canceled
			}
			return gen, nil
		}
		select {
		case <-done:
			continue
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

type instanceGenerationProvider interface {
	InstanceGeneration(pluginID string) (string, bool)
}

type instanceGenerationStringProvider interface {
	InstanceGeneration(pluginID string) string
}

// activePluginGeneration 在冷启动 MountUI 尚未回填实例代际时，先查询运行态当前活跃实例代际，
// 无运行时查询能力时再回退检索同插件已提交的活跃表面代际，避免首击瞬时误拒。
func (m *Manager) activePluginGeneration(pluginID string) string {
	pid := strings.TrimSpace(pluginID)
	if m == nil || pid == "" {
		return ""
	}
	if m.cfg.Runtime != nil {
		if gp, ok := m.cfg.Runtime.(instanceGenerationProvider); ok {
			if gen, alive := gp.InstanceGeneration(pid); alive {
				if clean := strings.TrimSpace(gen); clean != "" {
					return clean
				}
			}
		} else if sp, ok := m.cfg.Runtime.(instanceGenerationStringProvider); ok {
			if clean := strings.TrimSpace(sp.InstanceGeneration(pid)); clean != "" {
				return clean
			}
		}
	}
	if m.st == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.st.closed {
		return ""
	}
	var bestGen string
	var bestSeq uint64
	for _, other := range m.st.nativeInstances {
		if other != nil && other.pluginID == pid && other.mountCommitted && other.instanceGeneration != "" {
			if bestGen == "" || other.mountSeq > bestSeq {
				bestGen, bestSeq = other.instanceGeneration, other.mountSeq
			}
		}
	}
	for _, other := range m.st.instances {
		if other != nil && other.desc.PluginID == pid && other.instanceGeneration != "" {
			if bestGen == "" || other.mountSeq > bestSeq {
				bestGen, bestSeq = other.instanceGeneration, other.mountSeq
			}
		}
	}
	return bestGen
}
