// adapter_terminal.go 实现 ExternalUIAdapter 的终端接管槽位（terminal_opener/terminal_runner）、
// 左侧栏环形指标轻槽位（rail_meter）、v2 视图主动卸载与视口卡片 SurfaceID 统一计算。
package pluginui

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	terminalRPCTimeout = 500 * time.Millisecond
	maxRailMeters      = 4
	maxRailMeterRings  = 2
)

// OpenTerminal 将「新建终端」请求依次路由给声明了 terminal_opener 槽位的已启用外部插件（ui.rpc "terminal.open"）。
// 仅当插件明确返回 handled=true 时短路接管；超时、错误或 handled=false 自动回退至下一个或内置终端面板。
func (a *ExternalUIAdapter) OpenTerminal(req stateplugins.TerminalOpenReq) (bool, error) {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() {
		return false, nil
	}
	entries := a.slotsByKind(pluginapi.UISlotTerminalOpener, "")
	args, err := marshalRaw(map[string]any{"sessionId": req.SessionID, "cwd": req.CWD, "title": req.Title})
	if len(entries) == 0 || err != nil {
		return false, nil
	}
	return a.invokeTerminalRPC(entries, "terminal.open", req.SessionID, args)
}

// RunInTerminal 将「在终端中运行命令」请求依次路由给声明了 terminal_runner 槽位的已启用外部插件（ui.rpc "terminal.run"）。
// 仅当插件明确返回 handled=true 时短路接管；超时、错误或 handled=false 自动回退至内置 PTY 终端。
func (a *ExternalUIAdapter) RunInTerminal(req stateplugins.TerminalRunReq) (bool, error) {
	if a == nil || a.cfg.Manager == nil || !a.cfg.Manager.HasRuntime() {
		return false, nil
	}
	entries := a.slotsByKind(pluginapi.UISlotTerminalRunner, "")
	args, err := marshalRaw(map[string]any{"sessionId": req.SessionID, "cwd": req.CWD, "command": req.Command})
	if len(entries) == 0 || err != nil {
		return false, nil
	}
	return a.invokeTerminalRPC(entries, "terminal.run", req.SessionID, args)
}

func (a *ExternalUIAdapter) invokeTerminalRPC(entries []ExternalSlotEntry, method, sessionID string, args json.RawMessage) (bool, error) {
	for _, e := range entries {
		ctx, cancel := context.WithTimeout(context.Background(), terminalRPCTimeout)
		resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, "", 0, pluginapi.UIRPCRequest{
			SurfaceID: e.Slot.ID, Method: method, SessionID: sessionID, Args: args,
		})
		cancel()
		var res struct {
			Handled bool   `json:"handled"`
			Error   string `json:"error"`
		}
		if rpcErr == nil && len(bytes.TrimSpace(resp.Result)) > 0 && json.Unmarshal(resp.Result, &res) == nil && res.Handled {
			if msg := strings.TrimSpace(res.Error); msg != "" {
				return true, errors.New(msg)
			}
			return true, nil
		}
	}
	return false, nil
}

// CleanupRequestCard 在审批、提问或计划请求结算/取消后立即卸载关联的 request_card 视图（同时覆盖 HTML 与宿主原生实例）。
func (a *ExternalUIAdapter) CleanupRequestCard(requestID string) {
	if a == nil || a.cfg.Manager == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	suffix := ":" + sanitizeSurfaceSegment(requestID)
	a.cfg.Manager.UnmountMatching(func(d SurfaceDescriptor) bool {
		return d.Slot == uischema.SlotRequestCard && strings.HasSuffix(d.SurfaceID, suffix)
	}, "request_settled")
	a.cfg.Manager.UnmountNativeMatching(func(slot pluginapi.UISlotKind, surfaceID string) bool {
		return slot == pluginapi.UISlotRequestCard && strings.HasSuffix(surfaceID, suffix)
	}, "request_settled")
}

// CleanupDocumentViewer 在关闭预览页签、切换源码或切走文件时立即卸载关联的 document_viewer 视图。
func (a *ExternalUIAdapter) CleanupDocumentViewer(viewerID string) {
	if a == nil || a.cfg.Manager == nil || strings.TrimSpace(viewerID) == "" {
		return
	}
	suffix := ":" + sanitizeSurfaceSegment(viewerID)
	a.cfg.Manager.UnmountMatching(func(d SurfaceDescriptor) bool {
		return d.Slot == uischema.SlotDocumentViewer && strings.HasSuffix(d.SurfaceID, suffix)
	}, "viewer_closed")
}

// HasComposerHint 报告当前是否存在已投影的 composer_hint 原生轻槽位快照。
func (a *ExternalUIAdapter) HasComposerHint(_ string) bool {
	return a != nil && a.cfg.Surfaces != nil && a.cfg.Surfaces.HasSlot(uischema.SlotComposerHint)
}

// HasTurnFooter 报告当前是否存在已投影的 turn_footer 原生轻槽位快照。
func (a *ExternalUIAdapter) HasTurnFooter(_ string) bool {
	return a != nil && a.cfg.Surfaces != nil && a.cfg.Surfaces.HasSlot(uischema.SlotTurnFooter)
}

// RailMeters 返回预编译只读的左侧栏环形指标项列表，并在首次可见或清理后幂等按需触发 rail_meter 挂载；
// 空节点且非禁用、无错误提示的文档视为隐藏态（0px 不占位）；最多展示 4 项；调用方不得修改返回切片。
func (a *ExternalUIAdapter) RailMeters() []stateplugins.RailMeterItem {
	if a == nil {
		return nil
	}
	a.ensureRailMetersMounted()
	surfSnap := a.surfaceSnapshot()
	if surfSnap == nil || len(surfSnap.railMeters) == 0 {
		return nil
	}
	return surfSnap.railMeters
}

func (a *ExternalUIAdapter) compileRailMeters(cat *slotCatalogCache) []stateplugins.RailMeterItem {
	surfaces := a.cfg.Surfaces.SurfacesForSlot(uischema.SlotRailMeter)
	if len(surfaces) == 0 {
		return nil
	}
	out := make([]stateplugins.RailMeterItem, 0, len(surfaces))
	for _, surf := range surfaces {
		item, visible := a.buildRailMeterItem(cat, surf)
		if !visible {
			continue
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	// 先按最终生效的 (Order, ID) 稳定排序再截断至上限，避免 Document.Priority == 0 回填 Slot.Order 时低 Order 项被提前截断。
	slices.SortStableFunc(out, func(x, y stateplugins.RailMeterItem) int {
		return cmp.Or(cmp.Compare(x.Order, y.Order), cmp.Compare(x.ID, y.ID))
	})
	if len(out) > maxRailMeters {
		out = out[:maxRailMeters]
	}
	return slices.Clip(out)
}

func (a *ExternalUIAdapter) buildRailMeterItem(cat *slotCatalogCache, surf pluginsurface.Surface) (stateplugins.RailMeterItem, bool) {
	doc := surf.Document
	var rings []stateplugins.RailMeterRing
	var details []stateplugins.RailMeterKV
	var notice, noticeTone, refreshActionID string
	collectRailMeterNodes(doc.Nodes, doc.Disabled, &rings, &details, &notice, &noticeTone, &refreshActionID)

	if len(doc.Nodes) == 0 && !doc.Disabled && strings.TrimSpace(doc.Badge) == "" {
		return stateplugins.RailMeterItem{}, false
	}

	iconName := doc.Icon
	order := doc.Priority
	if cat != nil {
		if slotEntry, ok := cat.byKey[pluginapi.UISlotRailMeter][externalSlotKey(surf.Owner, doc.ID)]; ok {
			if iconName == "" {
				iconName = slotEntry.Slot.Icon
			}
			if order == 0 {
				order = slotEntry.Slot.Order
			}
		}
	}
	var onRefresh func()
	if refreshActionID != "" && !doc.Disabled && a.cfg.Surfaces != nil {
		snap := surf
		actID := refreshActionID
		surfaces := a.cfg.Surfaces
		onRefresh = func() {
			// 旧修订点击由 SubmitActionForRevision 静默拦截，正常提交失败由 runtime.OnAction 诊断通道上报。
			_ = surfaces.SubmitActionForRevision(snap, "rail-meter", actID)
		}
	}
	var renderPopover func()
	if a.cfg.Surfaces != nil {
		surfaces, snap := a.cfg.Surfaces, surf
		renderPopover = func() { surfaces.BuildPopoverBody(snap) }
	}
	return stateplugins.RailMeterItem{
		ID: externalSlotKey(surf.Owner, doc.ID), PluginID: surf.Owner, SlotID: doc.ID,
		Title: firstNonEmptyStr(doc.Title, surf.OwnerName, surf.Owner), Subtitle: doc.Subtitle, Badge: doc.Badge,
		IconName: strings.ToLower(strings.TrimSpace(iconName)), Icon: resolveSlotIcon(iconName),
		Rings: rings, Details: details, Notice: notice, NoticeTone: noticeTone,
		Disabled: doc.Disabled || len(rings) == 0, Order: order, OnRefresh: onRefresh, RenderPopover: renderPopover,
	}, true
}

func collectRailMeterNodes(
	nodes []uischema.Node,
	docDisabled bool,
	rings *[]stateplugins.RailMeterRing,
	details *[]stateplugins.RailMeterKV,
	notice, noticeTone, refreshActionID *string,
) {
	for _, nd := range nodes {
		switch nd.Kind {
		case uischema.NodeProgress:
			if len(*rings) < maxRailMeterRings {
				if val, ok := nd.NumberValue(); ok {
					maxVal := nd.EffectiveMax()
					pct := 0.0
					if maxVal > 0 {
						pct = math.Min(100, math.Max(0, (val/maxVal)*100))
					}
					*rings = append(*rings, stateplugins.RailMeterRing{
						Label:            nd.Label,
						RemainingPercent: pct,
						ResetText:        nd.Tooltip,
					})
				}
			}
		case uischema.NodeKV:
			if val, ok := nd.StringValue(); ok {
				*details = append(*details, stateplugins.RailMeterKV{Key: nd.Key, Value: val, Mono: nd.Mono})
			}
		case uischema.NodeText:
			if strings.TrimSpace(nd.Text) != "" {
				*details = append(*details, stateplugins.RailMeterKV{Value: nd.Text, Mono: nd.Mono})
			}
		case uischema.NodeCallout:
			if *notice == "" {
				*notice = firstNonEmptyStr(nd.Text, nd.Title)
				*noticeTone = string(nd.EffectiveTone())
			}
		case uischema.NodeButton:
			if *refreshActionID == "" && !nd.Disabled && !docDisabled {
				*refreshActionID = nd.ID
			}
		case uischema.NodeRow, uischema.NodeStack:
			if len(nd.Children) > 0 {
				collectRailMeterNodes(nd.Children, docDisabled, rings, details, notice, noticeTone, refreshActionID)
			}
		}
	}
}

// CollectVisibleCardSurfaceIDs 按与 BuildToolCard/BuildDeliveryRow/BuildConversationCard/BuildCodeBlock 严格一致的规则
// 生成当前帧可见的卡片视图 SurfaceID 集合，作为对话流视口离屏回收的单一事实源。
func CollectVisibleCardSurfaceIDs(
	pluginID string,
	slots []pluginapi.UISlotDecl,
	sessionID string,
	callIDs map[string]struct{},
	deliverySeqs map[int]struct{},
	conversationCardIDs map[string]struct{},
	codeBlockIDs map[string]struct{},
	dst map[string]struct{},
) {
	for _, slot := range slots {
		prefix := externalSlotKey(pluginID, slot.ID)
		switch uischema.SlotKind(slot.Kind) {
		case uischema.SlotToolCard:
			for cid := range callIDs {
				dst[fmt.Sprintf("%s:%s", prefix, cid)] = struct{}{}
			}
		case uischema.SlotAgentDelivery:
			if sessionID != "" {
				for seq := range deliverySeqs {
					dst[fmt.Sprintf("%s:%s:%d", prefix, sessionID, seq)] = struct{}{}
				}
			}
		case uischema.SlotConversationCard:
			for cardID := range conversationCardIDs {
				dst[fmt.Sprintf("%s:%s", prefix, sanitizeSurfaceSegment(firstNonEmptyStr(cardID, "card")))] = struct{}{}
			}
		case uischema.SlotCodeBlock:
			for blockID := range codeBlockIDs {
				dst[fmt.Sprintf("%s:%s", prefix, sanitizeSurfaceSegment(firstNonEmptyStr(blockID, "code")))] = struct{}{}
			}
		}
	}
}

func (a *ExternalUIAdapter) findPageSidebarSlot(pageID string) (ExternalSlotEntry, bool) {
	if a == nil || !strings.HasPrefix(pageID, externalSlotPrefix) {
		return ExternalSlotEntry{}, false
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return ExternalSlotEntry{}, false
	}
	e, ok := snap.pageSidebarByPageID[pageID]
	return e, ok
}

// HasRailPageSidebar 报告目标外部插件独立页是否声明了自定义 page_sidebar 原生侧栏槽位。
func (a *ExternalUIAdapter) HasRailPageSidebar(pageID string) bool {
	_, ok := a.findPageSidebarSlot(pageID)
	return ok
}

// BuildRailPageSidebar 在宿主左侧主侧栏主体区内零 WebView 渲染插件 page_sidebar：
// 内置可信槽位命中注册键时渲染原生 Go 侧栏视图，否则回落至声明式 pluginsurface 侧栏。
func (a *ExternalUIAdapter) BuildRailPageSidebar(_ locales.Messages, req stateplugins.PageSidebarReq) {
	if a == nil {
		return
	}
	entry, ok := a.findPageSidebarSlot(req.PageID)
	if !ok {
		return
	}
	sid := externalSlotKey(entry.PluginID, entry.Slot.ID)
	if kp := strings.TrimSpace(req.KeyPrefix); kp != "" {
		sid += ":" + sanitizeSurfaceSegment(kp)
	}
	initCtx, _ := json.Marshal(map[string]any{
		"keyPrefix":     req.KeyPrefix,
		"vibrantOuter":  req.VibrantOuter,
		"reducedMotion": req.ReducedMotion,
		"drawer":        strings.Contains(req.KeyPrefix, "drawer"),
	})
	nvCtx := a.nativeViewCtxFromEntry(entry, sid, "", "", initCtx, req.Width, 0)
	nvCtx.WindowID = a.resolveWindowID("", false)
	nvCtx.Shown = true
	if a.mountNativeView(entry, nvCtx) {
		return
	}
	if strings.TrimSpace(entry.Origin) == "builtin" {
		return
	}
	if a.cfg.Surfaces == nil {
		return
	}
	r := theme.Reader()
	inkMutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	scrollKey := req.KeyPrefix + "ext-page-sidebar-scroll-" + sanitizeSurfaceSegment(req.PageID)
	title := firstNonEmptyStr(entry.Slot.Title, entry.DisplayName, entry.PluginID)
	a.cfg.Surfaces.BuildPageSidebarPane(scrollKey, req.KeyPrefix, entry.PluginID, entry.Slot.ID, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 4), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
			ui.Icon(resolveSlotIcon(entry.Slot.Icon)).Style(s.Width(14), s.Height(14), s.TextColor(inkMutedCol), s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(theme.WeightMedium), s.TextColor(inkMutedCol), s.SingleLine(true), s.MinWidth(0))
		})
		ui.Text("等待插件推送侧栏内容…").Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkFaintCol), s.Padding(4, 4))
	})
}

func boxHeightAttr(height float32) s.Attr {
	if height > 0 {
		return s.Height(height)
	}
	return s.Of(s.Grow(1), s.MinHeight(0))
}

func surfaceHeightAttr(ver *ui.Signal[uint64], mgr *Manager, surfaceID string, fixedH, fallbackH float32, dynamicH bool) s.Attr {
	if !dynamicH {
		return boxHeightAttr(fixedH)
	}
	return s.Dynamic(func() s.Attr {
		_ = ver.Get()
		return boxHeightAttr(mgr.SurfaceHeight(surfaceID, fallbackH))
	})
}

func (a *ExternalUIAdapter) ensureNativeSlotsMounted(slots []ExternalSlotEntry, kind pluginapi.UISlotKind) {
	if a == nil || a.cfg.Manager == nil || len(slots) == 0 {
		return
	}
	for _, e := range slots {
		a.cfg.Manager.EnsureNativeSlotMounted(e.PluginID, e.Generation, e.Slot.ID, externalSlotKey(e.PluginID, e.Slot.ID), kind)
	}
}

func (a *ExternalUIAdapter) ensureRailMetersMounted() {
	if a == nil || a.cfg.Manager == nil {
		return
	}
	cat := a.catalogSnapshot()
	if cat == nil || !cat.hasRailMeterSlot {
		return
	}
	mountVer := a.cfg.Manager.nativeMountResetVersion()
	if mark := a.railMetersMounted.Load(); mark != nil && mark.catalog == cat && mark.mountVer == mountVer {
		return
	}
	a.ensureNativeSlotsMounted(cat.byKind[pluginapi.UISlotRailMeter], pluginapi.UISlotRailMeter)
	a.railMetersMounted.Store(&railMeterMountMark{catalog: cat, mountVer: mountVer})
}

func (a *ExternalUIAdapter) ensureNativeSettingsMounted(slots []ExternalSlotEntry) {
	a.ensureNativeSlotsMounted(slots, pluginapi.UISlotNativeSettings)
}

func (a *ExternalUIAdapter) hasNativeViewForSurface(slotKind pluginapi.UISlotKind, surf pluginsurface.Surface) bool {
	if a == nil || a.cfg.Manager == nil {
		return false
	}
	slotID := strings.TrimSpace(surf.Document.ID)
	if slotID == "" {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(surf.SurfaceID), externalSlotPrefix+surf.Owner+":"); ok {
			slotID = strings.TrimSpace(rest)
		}
	}
	return a.cfg.Manager.HasNativeViewKey(NativeViewKey{PluginID: surf.Owner, Slot: slotKind, SlotID: slotID})
}

func (a *ExternalUIAdapter) filterDeclarativeSurfaces(slotKind pluginapi.UISlotKind, items []pluginsurface.Surface) []pluginsurface.Surface {
	if a == nil || a.cfg.Manager == nil || len(items) == 0 {
		return items
	}
	var out []pluginsurface.Surface
	for _, surf := range items {
		if a.hasNativeViewForSurface(slotKind, surf) {
			continue
		}
		out = append(out, surf)
	}
	return out
}

func (a *ExternalUIAdapter) buildDeclarativeSlotExcludingNative(
	slotKind pluginapi.UISlotKind,
	uiSlot uischema.SlotKind,
	sessionID string,
	extraFilter func(pluginsurface.Surface) bool,
) {
	if a == nil || a.cfg.Surfaces == nil || !uiSlot.IsNativeSlot() {
		return
	}
	// 统一经 BuildSlotForSessionFiltered 挂载响应式列表，保证混排槽位既排除原生已接管键，
	// 又保留槽位专属渲染形态、空禁用隐藏规则与后续 SetSurfaces 增量同步。
	a.cfg.Surfaces.BuildSlotForSessionFiltered(uiSlot, sessionID, func(surf pluginsurface.Surface) bool {
		if a.hasNativeViewForSurface(slotKind, surf) {
			return false
		}
		if extraFilter != nil && !extraFilter(surf) {
			return false
		}
		return true
	})
}

func (a *ExternalUIAdapter) renderNativeSettingsSection(
	pluginID string, nativeSlots []ExternalSlotEntry, nativeDocs []pluginsurface.Surface,
) {
	if len(nativeDocs) > 0 && a.cfg.Surfaces != nil {
		if pluginID != "" {
			a.cfg.Surfaces.BuildNativeSettings(pluginID)
		} else {
			seen := make(map[string]struct{}, len(nativeDocs))
			for _, doc := range nativeDocs {
				if _, dup := seen[doc.Owner]; dup {
					continue
				}
				seen[doc.Owner] = struct{}{}
				a.cfg.Surfaces.BuildNativeSettings(doc.Owner)
			}
		}
		return
	}
	if len(nativeSlots) == 0 {
		return
	}
	r := theme.Reader()
	ui.Row().Key("ext-native-settings-loading-"+pluginID).Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text("正在加载原生配置…").Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
	})
}

// SettingsNavEntries 返回预编译只读的已启用外部插件设置左侧导航条目（已排序去重）；调用方不得修改返回切片。
func (a *ExternalUIAdapter) SettingsNavEntries(_ locales.Messages) []stateplugins.SettingsNavEntry {
	surfSnap := a.surfaceSnapshot()
	if surfSnap == nil || len(surfSnap.settingsNavEntries) == 0 {
		return nil
	}
	return surfSnap.settingsNavEntries
}

func indexCompiledSlotKind(cache *slotCatalogCache, kind pluginapi.UISlotKind, list []ExternalSlotEntry) {
	switch kind {
	case pluginapi.UISlotToolCard:
		for _, e := range list {
			for _, tn := range e.Slot.Tools {
				if _, exists := cache.toolIndex[tn]; !exists {
					cache.toolIndex[tn] = e
				}
				if !strings.Contains(tn, "/") {
					qualified := e.PluginID + "/" + tn
					if _, exists := cache.toolIndex[qualified]; !exists {
						cache.toolIndex[qualified] = e
					}
				}
			}
		}
	case pluginapi.UISlotRequestCard:
		for i, e := range list {
			if len(e.Slot.Tools) == 0 {
				cp := e
				cache.wildcardRequestCard = &cp
				// 排好序后的首个通配槽位会匹配一切请求，其后的声明不会胜出。
				break
			}
			for _, tn := range e.Slot.Tools {
				if tn == "" {
					continue
				}
				if _, exists := cache.requestCardByTool[tn]; !exists {
					cache.requestCardByTool[tn] = e
					cache.requestCardRank[tn] = i
				}
				if !strings.Contains(tn, "/") {
					qualified := e.PluginID + "/" + tn
					if _, exists := cache.requestCardByQualifiedTool[qualified]; !exists {
						cache.requestCardByQualifiedTool[qualified] = e
						cache.requestCardQualifiedRank[qualified] = i
					}
				}
			}
		}
	case pluginapi.UISlotCodeBlock:
		for _, e := range list {
			for _, lang := range e.Slot.Languages {
				if norm := strings.ToLower(strings.TrimSpace(lang)); norm != "" {
					if _, exists := cache.codeBlockByLang[norm]; !exists {
						cache.codeBlockByLang[norm] = e
					}
				}
			}
		}
	case pluginapi.UISlotDocumentViewer:
		for _, e := range list {
			for _, ext := range e.Slot.Extensions {
				if norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), ".")); norm != "" {
					if _, exists := cache.docViewerByExt[norm]; !exists {
						cache.docViewerByExt[norm] = e
					}
				}
			}
		}
	case pluginapi.UISlotPageSidebar:
		for _, e := range list {
			if e.Slot.PageID != "" {
				pageKey := externalSlotKey(e.PluginID, e.Slot.PageID)
				if _, exists := cache.pageSidebarByPageID[pageKey]; !exists {
					cache.pageSidebarByPageID[pageKey] = e
				}
			}
		}
	case pluginapi.UISlotPage:
		pages := make([]stateplugins.RailPageSpec, 0, len(list))
		pageSet := make(map[string]struct{}, len(list))
		for _, e := range list {
			id := externalSlotKey(e.PluginID, e.Slot.ID)
			title := firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID)
			pages = append(pages, stateplugins.RailPageSpec{
				ID:             id,
				Title:          title,
				Tooltip:        title,
				Icon:           resolveSlotIcon(e.Slot.Icon),
				BadgeCount:     e.BadgeCount,
				Order:          e.Slot.Order,
				NavPlacement:   stateplugins.RailNavPlacement(e.Slot.NavPlacement),
				DefaultNavSlot: stateplugins.RailNavSlot(e.Slot.DefaultNavSlot),
			})
			pageSet[id] = struct{}{}
		}
		cache.railPages = slices.Clip(pages)
		cache.railPageSet = pageSet
	case pluginapi.UISlotPanel:
		specs := make([]stateplugins.PluginPanelSpec, 0, len(list))
		kindSet := make(map[string]struct{}, len(list))
		for _, e := range list {
			kindID := externalSlotKey(e.PluginID, e.Slot.ID)
			spec := stateplugins.PluginPanelSpec{
				Kind:        kindID,
				Title:       firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID),
				Description: e.DisplayName,
				Icon:        resolveSlotIcon(e.Slot.Icon),
				Multiple:    e.Slot.MultiInstance,
				Order:       e.Slot.Order,
			}
			applyBuiltinPanelSpecMetadata(e, &spec)
			specs = append(specs, spec)
			kindSet[kindID] = struct{}{}
		}
		cache.panelSpecs = slices.Clip(specs)
		cache.panelKindSet = kindSet
	case pluginapi.UISlotSettings, pluginapi.UISlotNativeSettings:
		for _, e := range list {
			cache.hasSettingsPlugin[e.PluginID] = true
		}
	case pluginapi.UISlotQuoteAction:
		cache.selectionSlotCount = len(list)
	case pluginapi.UISlotQueueAction:
		cache.queueSlotCount = len(list)
	case pluginapi.UISlotAgentDelivery:
		cache.hasDeliveryRow = len(list) > 0
	case pluginapi.UISlotConversationCard:
		cache.hasConversationCards = len(list) > 0
	case pluginapi.UISlotWelcomeLine:
		cache.hasWelcomeSlot = len(list) > 0
	case pluginapi.UISlotRailMeter:
		cache.hasRailMeterSlot = len(list) > 0
	}
}

func colorRGBAKey(c s.Color) uint32 {
	return uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | uint32(c.A)
}

func mixSlotSnapshotVersion(catKey, metaVer, surfRev, invSeq uint64) uint64 {
	const (
		m1 uint64 = 0xbf58476d1ce4e5b9
		m2 uint64 = 0x94d049bb133111eb
		c1 uint64 = 0x9e3779b97f4a7c15
	)
	h := catKey + c1
	h = (h ^ (h >> 30)) * m1
	h ^= metaVer + c1 + (h << 6) + (h >> 2)
	h = (h ^ (h >> 27)) * m2
	h ^= surfRev + c1 + (h << 6) + (h >> 2)
	h = (h ^ (h >> 30)) * m1
	h ^= invSeq + c1 + (h << 6) + (h >> 2)
	h = (h ^ (h >> 27)) * m2
	return h ^ (h >> 31)
}
