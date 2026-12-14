// adapter_extra_slots.go 补齐设置页、环境分区、侧栏扩展、四类额外 HTML 槽位（request_card/code_block/document_viewer/conversation_card）
// 以及全部原生轻槽位（composer_item/composer_chip/composer_above/session_toolbar/turn_footer/reply_action/welcome_line/composer_hint/delete_note）。
package pluginui

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

// BuildSettingsBody 渲染全部已启用外部插件的 HTML 设置视图与原生轻设置表单；无声明时零输出。
func (a *ExternalUIAdapter) BuildSettingsBody(_ locales.Messages) {
	a.BuildPluginSettingsBody("")
}

// HasPluginSettings 以 O(1) 预编译索引报告目标外部插件是否声明了 HTML/原生设置槽位或已发布原生轻设置表单。
func (a *ExternalUIAdapter) HasPluginSettings(pluginID string) bool {
	if a == nil {
		return false
	}
	if snap := a.catalogSnapshot(); snap != nil {
		if pluginID == "" {
			if len(snap.hasSettingsPlugin) > 0 {
				return true
			}
		} else if snap.hasSettingsPlugin[pluginID] {
			return true
		}
	}
	if surfSnap := a.surfaceSnapshot(); surfSnap != nil {
		if pluginID == "" {
			return len(surfSnap.nativeSettingsPlugins) > 0
		}
		return surfSnap.nativeSettingsPlugins[pluginID]
	}
	return false
}

// BuildPluginSettingsBody 渲染指定外部插件（pluginID 为空则全部）的 HTML 设置页与原生轻设置表单。
func (a *ExternalUIAdapter) BuildPluginSettingsBody(pluginID string) {
	htmlSlots := a.slotsByKind(pluginapi.UISlotSettings, pluginID)
	nativeSlots := a.slotsByKind(pluginapi.UISlotNativeSettings, pluginID)
	nativeDocs := a.nativeSurfacesBySlot(uischema.SlotNativeSettings, pluginID)
	if len(htmlSlots) == 0 && len(nativeSlots) == 0 && len(nativeDocs) == 0 {
		return
	}
	winID := a.resolveWindowID("", false)
	a.ensureNativeSettingsMounted(nativeSlots)
	ui.Column().Key("ext-settings-"+pluginID).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		a.renderNativeSettingsSection(pluginID, nativeSlots, nativeDocs)
		for _, e := range htmlSlots {
			sid := externalSlotKey(e.PluginID, e.Slot.ID)
			desc := descriptorFromEntry(e, sid, uischema.SlotSettings, "")
			desc.WindowID = winID
			a.buildHTMLSurface(desc, 0, 0, defaultSettingsHeight, true, nil)
		}
	})
}

// EnvironmentSections 返回预编译只读的环境卡片外部插件分区列表；调用方不得修改返回切片。
func (a *ExternalUIAdapter) EnvironmentSections(_ stateplugins.EnvironmentSectionReq, _ locales.Messages) []environment.SectionSnapshot {
	surfSnap := a.surfaceSnapshot()
	if surfSnap == nil || len(surfSnap.envSections) == 0 {
		return nil
	}
	return surfSnap.envSections
}

// SessionBadges 返回预编译只读的外部插件会话角标列表（按主题 Accent 与表面版本缓存）；调用方不得修改返回切片。
func (a *ExternalUIAdapter) SessionBadges(_ stateplugins.SidebarSessionReq, _ locales.Messages) []stateplugins.SidebarBadge {
	surfSnap := a.surfaceSnapshot()
	if surfSnap == nil || len(surfSnap.sessionBadges) == 0 {
		return nil
	}
	return surfSnap.sessionBadges
}

// SessionMenuItems 返回外部插件声明的 session_menu_item 上下文菜单条目，点击经 ui.rpc "slot.invoke" 路由。
func (a *ExternalUIAdapter) SessionMenuItems(req stateplugins.SidebarSessionReq, _ locales.Messages) (out []stateplugins.SidebarMenuItem) {
	for _, e := range a.slotsByKind(pluginapi.UISlotSessionMenuItem, "") {
		entry := e
		out = append(out, stateplugins.SidebarMenuItem{
			Key: externalSlotKey(entry.PluginID, entry.Slot.ID), Placement: stateplugins.SidebarMenuMain,
			Icon: resolveSlotIcon(entry.Slot.Icon), Title: firstNonEmptyStr(entry.Slot.Title, entry.Slot.ID),
			OnClick: func() { a.fireAction(entry, "click", req.SessionID, nil) },
		})
	}
	return out
}

// InterceptSessionClick 外部插件默认不拦截侧栏会话点击。
func (*ExternalUIAdapter) InterceptSessionClick(_ string, _ ui.Modifiers) bool {
	return false
}

// HasRequestCard 以 O(1) 预编译索引报告是否有外部插件声明接管目标审批/人工提问卡片（request_card）。
func (a *ExternalUIAdapter) HasRequestCard(req stateplugins.RequestCardReq) bool {
	_, ok := a.matchRequestCard(req)
	return ok
}

// MatchRequestCard 报告是否有外部插件声明接管目标审批/人工提问卡片（request_card）。
func (a *ExternalUIAdapter) MatchRequestCard(req stateplugins.RequestCardReq) bool {
	return a.HasRequestCard(req)
}

// BuildRequestCard 渲染外部插件接管的 request_card 隔离 HTML 卡片，挂载失败时回退至 BuildFallback。
func (a *ExternalUIAdapter) BuildRequestCard(req stateplugins.RequestCardReq) bool {
	e, ok := a.matchRequestCard(req)
	if !ok {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
	}
	sid := fmt.Sprintf("%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), sanitizeSurfaceSegment(firstNonEmptyStr(req.RequestID, req.CallID, "req")))
	obj := map[string]any{
		"sessionId": req.SessionID, "requestId": req.RequestID, "callId": req.CallID,
		"kind": req.Kind, "toolName": req.ToolName, "title": req.Title, "summary": req.Summary,
	}
	if raw := bytes.TrimSpace(req.Payload); len(raw) > 0 && json.Valid(raw) {
		obj["payload"] = json.RawMessage(raw)
	}
	ctxRaw, _ := json.Marshal(obj)
	winID := a.resolveWindowID(req.WindowID, req.Popout)
	if e.Slot.Presentation == pluginapi.PresentationHostNative {
		nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, req.PaneID, ctxRaw, req.Width, req.Height, req.BuildFallback)
		nvCtx.Details = req.Payload
		nvCtx.Title = firstNonEmptyStr(req.Title, nvCtx.Title)
		nvCtx.Summary = req.Summary
		nvCtx.Popout = req.Popout
		nvCtx.WindowID = winID
		return a.renderHostNativeView(nvCtx)
	}
	return a.mountExtraHTML(e, sid, uischema.SlotRequestCard, req.SessionID, "", req.Popout, winID, req.NewWebView,
		ctxRaw, req.Width, req.Height, defaultCardHeight, req.BuildFallback)
}

// HasCodeBlock 以 O(1) 预编译索引报告是否有外部插件声明接管目标围栏语言的代码块 HTML 渲染（code_block）。
func (a *ExternalUIAdapter) HasCodeBlock(lang string) bool {
	_, ok := a.matchCodeBlock(lang)
	return ok
}

// MatchCodeBlock 报告是否有外部插件声明接管目标围栏语言的代码块 HTML 渲染（code_block）。
func (a *ExternalUIAdapter) MatchCodeBlock(req stateplugins.CodeBlockReq) bool {
	return a.HasCodeBlock(req.Language)
}

// BuildCodeBlock 渲染外部插件接管的 code_block 隔离 HTML 视图，挂载失败时回退至 BuildFallback。
func (a *ExternalUIAdapter) BuildCodeBlock(req stateplugins.CodeBlockReq) bool {
	e, ok := a.matchCodeBlock(req.Language)
	if !ok {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
	}
	seg := sanitizeSurfaceSegment(firstNonEmptyStr(req.BlockID, strings.ToLower(strings.TrimSpace(req.Language)), "code"))
	sid := fmt.Sprintf("%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), seg)
	ctxRaw, _ := json.Marshal(map[string]any{
		"sessionId": req.SessionID, "blockId": req.BlockID, "language": req.Language, "code": req.Code,
	})
	return a.mountExtraHTML(e, sid, uischema.SlotCodeBlock, req.SessionID, "", req.Popout, req.WindowID, req.NewWebView,
		ctxRaw, req.Width, req.Height, defaultCardHeight, req.BuildFallback)
}

// HasDocumentViewer 以 O(1) 预编译索引报告是否有外部插件声明接管目标文件扩展名的只读文档查看器（document_viewer）。
func (a *ExternalUIAdapter) HasDocumentViewer(filePath string) bool {
	_, ok := a.matchDocumentViewer(filePath)
	return ok
}

// MatchDocumentViewer 报告是否有外部插件声明接管目标文件扩展名的只读文档查看器（document_viewer）。
func (a *ExternalUIAdapter) MatchDocumentViewer(req stateplugins.DocumentViewerReq) bool {
	return a.HasDocumentViewer(req.FilePath)
}

// BuildDocumentViewer 渲染外部插件只读文档查看器 HTML 视图，严格绑定 DocumentPath 供 ResolveDocumentFile 校验。
func (a *ExternalUIAdapter) BuildDocumentViewer(req stateplugins.DocumentViewerReq) bool {
	e, ok := a.matchDocumentViewer(req.FilePath)
	if !ok {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
	}
	cleanPath := filepath.Clean(strings.TrimSpace(req.FilePath))
	seg := sanitizeSurfaceSegment(firstNonEmptyStr(req.ViewerID, filepath.Base(cleanPath), "doc"))
	sid := fmt.Sprintf("%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), seg)
	if strings.TrimSpace(req.ViewerID) != "" && a.cfg.Manager != nil {
		suffix := ":" + seg
		a.cfg.Manager.UnmountMatching(func(d SurfaceDescriptor) bool {
			return d.Slot == uischema.SlotDocumentViewer && strings.HasSuffix(d.SurfaceID, suffix) && d.SurfaceID != sid
		}, "viewer_switched")
	}
	fileURL := "/" + url.PathEscape(sid) + "/__plume_file?path=" + url.QueryEscape(cleanPath)
	ctxRaw, _ := json.Marshal(map[string]any{
		"sessionId": req.SessionID, "viewerId": req.ViewerID,
		"filePath": cleanPath, "fileName": filepath.Base(cleanPath), "fileUrl": fileURL,
	})
	return a.mountExtraHTML(e, sid, uischema.SlotDocumentViewer, req.SessionID, cleanPath, req.Popout, req.WindowID, req.NewWebView,
		ctxRaw, req.Width, req.Height, 0, req.BuildFallback)
}

// HasConversationCards 以 O(1) 预编译快照标志报告当前是否存在已启用的外部插件 conversation_card 对话流富卡片槽位。
func (a *ExternalUIAdapter) HasConversationCards(_ string) bool {
	snap := a.catalogSnapshot()
	return snap != nil && snap.hasConversationCards
}

// BuildConversationCards 依次渲染全部已启用外部插件声明的 conversation_card 隔离 HTML 卡片。
func (a *ExternalUIAdapter) BuildConversationCards(req stateplugins.ConversationCardReq) bool {
	entries := a.slotsByKind(pluginapi.UISlotConversationCard, strings.TrimSpace(req.PluginID))
	if len(entries) == 0 {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
	}
	rendered := false
	ui.Column().Key("ext-conv-cards-"+sanitizeSurfaceSegment(firstNonEmptyStr(req.CardID, req.SessionID, "cards"))).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		for _, e := range entries {
			if req.SlotID != "" && e.Slot.ID != req.SlotID {
				continue
			}
			itemReq := req
			itemReq.PluginID, itemReq.SlotID, itemReq.BuildFallback = e.PluginID, e.Slot.ID, nil
			if a.BuildConversationCard(itemReq) {
				rendered = true
			}
		}
	})
	if !rendered && req.BuildFallback != nil {
		req.BuildFallback()
	}
	return rendered
}

// MatchConversationCard 报告是否有外部插件声明提供 conversation_card 对话流富卡片。
func (a *ExternalUIAdapter) MatchConversationCard(req stateplugins.ConversationCardReq) bool {
	_, ok := a.matchConversationCard(req)
	return ok
}

// BuildConversationCard 渲染外部插件声明的 conversation_card 隔离 HTML 卡片，挂载失败时回退至 BuildFallback。
func (a *ExternalUIAdapter) BuildConversationCard(req stateplugins.ConversationCardReq) bool {
	e, ok := a.matchConversationCard(req)
	if !ok {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
	}
	sid := fmt.Sprintf("%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), sanitizeSurfaceSegment(firstNonEmptyStr(req.CardID, "card")))
	obj := map[string]any{"sessionId": req.SessionID, "cardId": req.CardID}
	if raw := bytes.TrimSpace(req.Payload); len(raw) > 0 && json.Valid(raw) {
		obj["payload"] = json.RawMessage(raw)
	}
	ctxRaw, _ := json.Marshal(obj)
	winID := a.resolveWindowID(req.WindowID, req.Popout)
	if e.Slot.Presentation == pluginapi.PresentationHostNative {
		nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, "", ctxRaw, req.Width, req.Height, req.BuildFallback)
		nvCtx.Details = req.Payload
		nvCtx.Popout = req.Popout
		nvCtx.WindowID = winID
		return a.renderHostNativeView(nvCtx)
	}
	return a.mountExtraHTML(e, sid, uischema.SlotConversationCard, req.SessionID, "", req.Popout, winID, req.NewWebView,
		ctxRaw, req.Width, req.Height, defaultCardHeight, req.BuildFallback)
}

// BuildNativeSlot 按原生轻槽位类型零 WebView 渲染已投影全局快照；无活跃快照时零输出返回 false。
func (a *ExternalUIAdapter) BuildNativeSlot(slot uischema.SlotKind) bool {
	return a != nil && a.cfg.Surfaces != nil && slot.IsNativeSlot() && a.cfg.Surfaces.BuildSlot(slot)
}

// BuildNativeSlotForSession 按原生轻槽位类型与会话作用域渲染全局及当前会话私有快照。
func (a *ExternalUIAdapter) BuildNativeSlotForSession(slot uischema.SlotKind, sessionID string) bool {
	return a != nil && a.cfg.Surfaces != nil && slot.IsNativeSlot() && a.cfg.Surfaces.BuildSlotForSession(slot, sessionID)
}

// BuildComposerChips 渲染 composer_chip 原生状态小签，供侧栏/输入框窄 Host 槽位调用。
func (a *ExternalUIAdapter) BuildComposerChips(sessionID, paneID, windowID string) {
	_, _ = paneID, windowID
	a.BuildNativeSlotForSession(uischema.SlotComposerChip, sessionID)
}

// BuildComposerAbove 渲染 composer_above 原生轻状态条，供输入框上方窄 Host 槽位调用。
func (a *ExternalUIAdapter) BuildComposerAbove(_ locales.Messages, req stateplugins.ComposerAboveReq) {
	a.BuildNativeSlotForSession(uischema.SlotComposerAbove, req.SessionID)
}

// BuildComposerItems 渲染 composer_item 原生轻槽位。
func (a *ExternalUIAdapter) BuildComposerItems(sessionID string) bool {
	return a.BuildNativeSlotForSession(uischema.SlotComposerItem, sessionID)
}

// BuildSessionToolbar 渲染 session_toolbar 原生轻槽位。
func (a *ExternalUIAdapter) BuildSessionToolbar(sessionID string) bool {
	return a.BuildNativeSlotForSession(uischema.SlotSessionToolbar, sessionID)
}

// BuildTurnFooter 渲染 turn_footer 原生轻槽位。
func (a *ExternalUIAdapter) BuildTurnFooter(_ string) bool {
	return a.BuildNativeSlot(uischema.SlotTurnFooter)
}

// BuildReplyActions 渲染 reply_action 原生轻槽位。
func (a *ExternalUIAdapter) BuildReplyActions(_ string) bool {
	return a.BuildNativeSlot(uischema.SlotReplyAction)
}

// BuildWelcomeLine 渲染 welcome_line 原生轻槽位。
func (a *ExternalUIAdapter) BuildWelcomeLine() bool {
	return a.BuildNativeSlot(uischema.SlotWelcomeLine)
}

// BuildComposerHint 渲染 composer_hint 原生轻槽位。
func (a *ExternalUIAdapter) BuildComposerHint(sessionID string) bool {
	return a.BuildNativeSlotForSession(uischema.SlotComposerHint, sessionID)
}

// BuildDeleteNote 渲染 delete_note 原生轻槽位。
func (a *ExternalUIAdapter) BuildDeleteNote(_ string) bool {
	return a.BuildNativeSlot(uischema.SlotDeleteNote)
}

// HasWelcomeLine 基于预编译槽位快照报告当前是否存在已发布或已声明 welcome_line 槽位的插件。
func (a *ExternalUIAdapter) HasWelcomeLine() bool {
	if a == nil {
		return false
	}
	if a.cfg.Surfaces != nil && a.cfg.Surfaces.HasSlot(uischema.SlotWelcomeLine) {
		return true
	}
	snap := a.catalogSnapshot()
	return snap != nil && snap.hasWelcomeSlot
}

// CurrentWelcomeLine 返回优先级最高的插件 welcome_line 文本，供欢迎页窄 Host 槽位渲染；
// 已声明槽位但尚未首推时返回 ("", false) 以保留占位并触发按需挂载；插件显式推送 Disabled 文档时视为已就绪留空。
func (a *ExternalUIAdapter) CurrentWelcomeLine(_ string) (string, bool) {
	surfaces := a.nativeSurfacesBySlot(uischema.SlotWelcomeLine, "")
	for _, surf := range surfaces {
		if surf.Document.Disabled {
			continue
		}
		if text := firstNonEmptyStr(surf.Document.Title, surf.Document.Subtitle, firstNodeSummaryText(surf.Document.Nodes)); text != "" {
			return text, true
		}
	}
	if len(surfaces) > 0 || len(a.slotsByKind(pluginapi.UISlotWelcomeLine, "")) == 0 {
		return "", true
	}
	return "", false
}

// RefreshWelcomeLine 按 (surfaceID, generation) 去重异步触发声明了 welcome_line 槽位的插件挂载。
func (a *ExternalUIAdapter) RefreshWelcomeLine(_ context.Context, _ string) {
	a.ensureNativeSlotsMounted(a.slotsByKind(pluginapi.UISlotWelcomeLine, ""), pluginapi.UISlotWelcomeLine)
}

func (a *ExternalUIAdapter) matchRequestCard(req stateplugins.RequestCardReq) (ExternalSlotEntry, bool) {
	snap := a.catalogSnapshot()
	if snap == nil {
		return ExternalSlotEntry{}, false
	}
	var best ExternalSlotEntry
	bestRank := -1
	consider := func(e ExternalSlotEntry, rank int) {
		if bestRank < 0 || rank < bestRank {
			best = e
			bestRank = rank
		}
	}
	if tool := strings.TrimSpace(req.ToolName); tool != "" {
		if e, ok := snap.requestCardByTool[tool]; ok {
			consider(e, snap.requestCardRank[tool])
		}
		if e, ok := snap.requestCardByQualifiedTool[tool]; ok {
			consider(e, snap.requestCardQualifiedRank[tool])
		}
	}
	if kind := strings.TrimSpace(req.Kind); kind != "" {
		if e, ok := snap.requestCardByTool[kind]; ok {
			consider(e, snap.requestCardRank[kind])
		}
	}
	if bestRank >= 0 {
		return best, true
	}
	if snap.wildcardRequestCard != nil {
		return *snap.wildcardRequestCard, true
	}
	return ExternalSlotEntry{}, false
}

func (a *ExternalUIAdapter) matchCodeBlock(lang string) (ExternalSlotEntry, bool) {
	target := strings.ToLower(strings.TrimSpace(lang))
	if target == "" {
		return ExternalSlotEntry{}, false
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return ExternalSlotEntry{}, false
	}
	e, ok := snap.codeBlockByLang[target]
	return e, ok
}

func (a *ExternalUIAdapter) matchDocumentViewer(filePath string) (ExternalSlotEntry, bool) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimSpace(filePath)), "."))
	if ext == "" {
		return ExternalSlotEntry{}, false
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return ExternalSlotEntry{}, false
	}
	e, ok := snap.docViewerByExt[ext]
	return e, ok
}

func (a *ExternalUIAdapter) matchConversationCard(req stateplugins.ConversationCardReq) (ExternalSlotEntry, bool) {
	pluginID := strings.TrimSpace(req.PluginID)
	slotID := strings.TrimSpace(req.SlotID)
	if pluginID != "" && slotID != "" {
		return a.findSlot(pluginapi.UISlotConversationCard, externalSlotKey(pluginID, slotID))
	}
	entries := a.slotsByKind(pluginapi.UISlotConversationCard, pluginID)
	if len(entries) == 0 {
		return ExternalSlotEntry{}, false
	}
	if slotID == "" {
		return entries[0], true
	}
	for _, e := range entries {
		if e.Slot.ID == slotID {
			return e, true
		}
	}
	return ExternalSlotEntry{}, false
}

func (a *ExternalUIAdapter) buildSlotSurfaceCache(
	cat *slotCatalogCache,
	hasCatVer bool,
	catVer, catFP, metaVer, invSeq, surfRev uint64,
	accent s.Color,
	accentRGBA uint32,
) *slotSurfaceCache {
	catKey := catFP
	if hasCatVer {
		catKey = catVer
	}
	cache := &slotSurfaceCache{
		catalog:          cat,
		hasCatalogVer:    hasCatVer,
		catalogVer:       catVer,
		catalogFP:        catFP,
		metaVer:          metaVer,
		invalidationSeq:  invSeq,
		surfaceRev:       surfRev,
		accentRGBA:       accentRGBA,
		composerAboveSig: fmt.Sprintf("ext:%d:%d", catKey, surfRev),
	}

	var firstNativeSettings map[string]pluginsurface.Surface
	if a.cfg.Surfaces != nil {
		nativeDocs := a.cfg.Surfaces.SurfacesForSlot(uischema.SlotNativeSettings)
		if len(nativeDocs) > 0 {
			cache.nativeSettingsPlugins = make(map[string]bool, len(nativeDocs))
			firstNativeSettings = make(map[string]pluginsurface.Surface, len(nativeDocs))
			for _, doc := range nativeDocs {
				cache.nativeSettingsPlugins[doc.Owner] = true
				if _, exists := firstNativeSettings[doc.Owner]; !exists {
					firstNativeSettings[doc.Owner] = doc
				}
			}
		}
		cache.envSections = a.compileEnvSections()
		cache.sessionBadges = a.compileSessionBadges(accent)
		cache.railMeters = a.compileRailMeters(cat)
	}
	cache.settingsNavEntries = compileSettingsNavEntries(cat, firstNativeSettings)
	return cache
}

func compileSettingsNavEntries(
	cat *slotCatalogCache,
	firstNativeSettings map[string]pluginsurface.Surface,
) []stateplugins.SettingsNavEntry {
	if cat == nil {
		return nil
	}
	var out []stateplugins.SettingsNavEntry
	seen := make(map[string]struct{})
	for _, kind := range []pluginapi.UISlotKind{pluginapi.UISlotNativeSettings, pluginapi.UISlotSettings} {
		for _, e := range cat.byKind[kind] {
			if e.Slot.SettingsNavGroup == "" {
				continue
			}
			if _, dup := seen[e.PluginID]; dup {
				continue
			}
			seen[e.PluginID] = struct{}{}
			title := firstNonEmptyStr(e.Slot.Title, e.DisplayName, e.PluginID)
			sub := ""
			if kind == pluginapi.UISlotNativeSettings {
				if doc, ok := firstNativeSettings[e.PluginID]; ok {
					title = firstNonEmptyStr(doc.Document.Title, title)
					sub = strings.TrimSpace(doc.Document.Subtitle)
				}
			}
			out = append(out, stateplugins.SettingsNavEntry{
				SectionID: "ext-settings:" + e.PluginID,
				PluginID:  e.PluginID,
				GroupID:   string(e.Slot.SettingsNavGroup),
				Title:     title,
				Subtitle:  sub,
				Icon:      resolveSlotIcon(e.Slot.Icon),
				Order:     e.Slot.Order,
			})
		}
	}
	slices.SortStableFunc(out, func(x, y stateplugins.SettingsNavEntry) int {
		return cmp.Or(
			cmp.Compare(x.Order, y.Order),
			cmp.Compare(x.Title, y.Title),
			cmp.Compare(x.PluginID, y.PluginID),
			cmp.Compare(x.SectionID, y.SectionID),
		)
	})
	return slices.Clip(out)
}

func (a *ExternalUIAdapter) compileEnvSections() []environment.SectionSnapshot {
	items := a.cfg.Surfaces.SurfacesForSlot(uischema.SlotEnvSection)
	if len(items) == 0 {
		return nil
	}
	out := make([]environment.SectionSnapshot, 0, len(items))
	for _, item := range items {
		surf := item
		place := cmp.Or(envPositionMap[item.Document.EffectivePosition()], environment.PlaceBackground)
		out = append(out, environment.SectionSnapshot{
			ID:         environment.SectionID(externalSlotKey(surf.Owner, surf.Document.ID)),
			Place:      place,
			Order:      surf.Document.Priority,
			Label:      firstNonEmptyStr(surf.Document.Title, surf.OwnerName, surf.Owner),
			HasContent: len(surf.Document.Nodes) > 0 || strings.TrimSpace(surf.Document.Subtitle) != "",
			Render: func() {
				if a.cfg.Surfaces != nil {
					a.cfg.Surfaces.BuildSurfaceCard(surf)
				}
			},
		})
	}
	return slices.Clip(out)
}

func (a *ExternalUIAdapter) compileSessionBadges(accent s.Color) []stateplugins.SidebarBadge {
	items := a.cfg.Surfaces.SurfacesForSlot(uischema.SlotSessionMark)
	if len(items) == 0 {
		return nil
	}
	var out []stateplugins.SidebarBadge
	for _, surf := range items {
		if strings.HasPrefix(surf.Document.ID, "row:") {
			continue
		}
		if lbl := firstNonEmptyStr(surf.Document.Badge, surf.Document.Title); lbl != "" {
			out = append(out, stateplugins.SidebarBadge{
				Key:     externalSlotKey(surf.Owner, surf.Document.ID),
				Label:   lbl,
				Tooltip: surf.Document.Tooltip,
				Icon:    resolveSlotIcon(surf.Document.Icon),
				Color:   accent,
			})
		}
	}
	return slices.Clip(out)
}
