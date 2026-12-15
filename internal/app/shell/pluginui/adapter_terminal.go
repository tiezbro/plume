// adapter_terminal.go 实现 ExternalUIAdapter 的终端接管槽位（terminal_opener/terminal_runner）、
// 左侧栏环形指标轻槽位（rail_meter）、v2 视图主动卸载与视口卡片 SurfaceID 统一计算。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	terminalRPCTimeout = 500 * time.Millisecond
	maxRailMeters      = 4
	maxRailMeterRings  = 2
)

var _ stateplugins.SettingsNavContributor = (*ExternalUIAdapter)(nil)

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
		resp, rpcErr := a.cfg.Manager.InvokeUIRPCSync(ctx, e.PluginID, pluginapi.UIRPCRequest{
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

// CleanupRequestCard 在审批、提问或计划请求结算/取消后立即卸载关联的 request_card 视图。
func (a *ExternalUIAdapter) CleanupRequestCard(requestID string) {
	if a == nil || a.cfg.Manager == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	suffix := ":" + sanitizeSurfaceSegment(requestID)
	a.cfg.Manager.UnmountMatching(func(d SurfaceDescriptor) bool {
		return d.Slot == uischema.SlotRequestCard && strings.HasSuffix(d.SurfaceID, suffix)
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

// RailMeters 将外部插件发布的 rail_meter 原生轻槽位快照映射为左侧栏环形指标项。
// 首次可见时幂等触发声明了 rail_meter 的外部插件挂载；空节点且非禁用、无错误提示的文档视为隐藏态（0px 不占位）；最多展示 4 项。
func (a *ExternalUIAdapter) RailMeters() []stateplugins.RailMeterItem {
	a.ensureRailMetersMounted()
	surfaces := a.nativeSurfacesBySlot(uischema.SlotRailMeter, "")
	if len(surfaces) == 0 {
		return nil
	}
	out := make([]stateplugins.RailMeterItem, 0, min(len(surfaces), maxRailMeters))
	for _, surf := range surfaces {
		item, visible := a.buildRailMeterItem(surf)
		if !visible {
			continue
		}
		out = append(out, item)
		if len(out) >= maxRailMeters {
			break
		}
	}
	return out
}

func (a *ExternalUIAdapter) buildRailMeterItem(surf pluginsurface.Surface) (stateplugins.RailMeterItem, bool) {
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
	if slotEntry, ok := a.findSlot(pluginapi.UISlotRailMeter, externalSlotKey(surf.Owner, doc.ID)); ok {
		if iconName == "" {
			iconName = slotEntry.Slot.Icon
		}
		if order == 0 {
			order = slotEntry.Slot.Order
		}
	}
	var onRefresh func()
	if refreshActionID != "" && !doc.Disabled && a.cfg.Surfaces != nil {
		owner := surf.Owner
		gen := surf.Generation
		docID := doc.ID
		rev := surf.Revision
		actID := refreshActionID
		surfaces := a.cfg.Surfaces
		onRefresh = func() {
			// 旧修订点击由 SubmitActionForRevision 静默拦截，正常提交失败由 runtime.OnAction 诊断通道上报。
			_ = surfaces.SubmitActionForRevision(owner, gen, docID, rev, actID)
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
	for _, e := range a.slotsByKind(pluginapi.UISlotPageSidebar, "") {
		if e.Slot.PageID != "" && externalSlotKey(e.PluginID, e.Slot.PageID) == pageID {
			return e, true
		}
	}
	return ExternalSlotEntry{}, false
}

// HasRailPageSidebar 报告目标外部插件独立页是否声明了自定义 page_sidebar 原生侧栏槽位。
func (a *ExternalUIAdapter) HasRailPageSidebar(pageID string) bool {
	_, ok := a.findPageSidebarSlot(pageID)
	return ok
}

// BuildRailPageSidebar 在宿主左侧主侧栏主体区内零 WebView 渲染外部插件发布的 page_sidebar 原生轻槽位文档。
func (a *ExternalUIAdapter) BuildRailPageSidebar(_ locales.Messages, req stateplugins.PageSidebarReq) {
	if a == nil || a.cfg.Surfaces == nil {
		return
	}
	entry, ok := a.findPageSidebarSlot(req.PageID)
	if !ok {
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
	a.ensureNativeSlotsMounted(a.slotsByKind(pluginapi.UISlotRailMeter, ""), pluginapi.UISlotRailMeter)
}

func (a *ExternalUIAdapter) ensureNativeSettingsMounted(slots []ExternalSlotEntry) {
	a.ensureNativeSlotsMounted(slots, pluginapi.UISlotNativeSettings)
}

func (a *ExternalUIAdapter) renderNativeSettingsSection(
	pluginID string, nativeSlots []ExternalSlotEntry, nativeDocs []pluginsurface.Surface,
) {
	if len(nativeDocs) > 0 && a.cfg.Surfaces != nil {
		if pluginID != "" {
			a.cfg.Surfaces.BuildNativeSettings(pluginID)
		} else {
			a.cfg.Surfaces.BuildSlot(uischema.SlotNativeSettings)
		}
		return
	}
	if len(nativeSlots) == 0 {
		return
	}
	feedback.SkeletonCard("ext-native-settings-loading-"+pluginID, 2)
}

// SettingsNavEntries 返回声明了 settingsNavGroup 的已启用外部插件设置左侧导航条目。
func (a *ExternalUIAdapter) SettingsNavEntries(_ locales.Messages) []stateplugins.SettingsNavEntry {
	var out []stateplugins.SettingsNavEntry
	seen := make(map[string]struct{})
	for _, kind := range []pluginapi.UISlotKind{pluginapi.UISlotNativeSettings, pluginapi.UISlotSettings} {
		for _, e := range a.slotsByKind(kind, "") {
			if e.Slot.SettingsNavGroup == "" {
				continue
			}
			if _, dup := seen[e.PluginID]; dup {
				continue
			}
			seen[e.PluginID] = struct{}{}
			title, sub := firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID), ""
			if kind == pluginapi.UISlotNativeSettings {
				if docs := a.nativeSurfacesBySlot(uischema.SlotNativeSettings, e.PluginID); len(docs) > 0 {
					title = firstNonEmptyStr(docs[0].Document.Title, title)
					sub = strings.TrimSpace(docs[0].Document.Subtitle)
				}
			}
			out = append(out, stateplugins.SettingsNavEntry{
				SectionID: "ext-settings:" + e.PluginID, PluginID: e.PluginID, GroupID: string(e.Slot.SettingsNavGroup),
				Title: title, Subtitle: sub, Icon: resolveSlotIcon(e.Slot.Icon), Order: e.Slot.Order,
			})
		}
	}
	return out
}
