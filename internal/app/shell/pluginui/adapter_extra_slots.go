// adapter_extra_slots.go 补齐设置页、环境分区、侧栏扩展、四类额外 HTML 槽位（request_card/code_block/document_viewer/conversation_card）
// 以及全部原生轻槽位（composer_item/composer_chip/composer_above/session_toolbar/turn_footer/reply_action/welcome_line/composer_hint/delete_note）。
package pluginui

import (
	"bytes"
	"cmp"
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

// HasPluginSettings 报告目标外部插件当前是否存在可用的 HTML/原生设置槽位或已发布原生轻设置表单。
// 若插件仅声明了声明式 native_settings 且挂载已失败或首推宽限到期仍无文档，返回 false 以隐藏不可用配置区。
func (a *ExternalUIAdapter) HasPluginSettings(pluginID string) bool {
	if a == nil {
		return false
	}
	if surfSnap := a.surfaceSnapshot(); surfSnap != nil {
		if pluginID == "" {
			if len(surfSnap.nativeSettingsPlugins) > 0 {
				return true
			}
		} else if surfSnap.nativeSettingsPlugins[pluginID] {
			return true
		}
	}
	snap := a.catalogSnapshot()
	if snap == nil {
		return false
	}
	if pluginID == "" {
		if len(snap.hasSettingsPlugin) == 0 {
			return false
		}
	} else if !snap.hasSettingsPlugin[pluginID] {
		return false
	}
	if a.cfg.Manager == nil {
		return true
	}
	if len(a.slotsByKind(pluginapi.UISlotSettings, pluginID)) > 0 {
		return true
	}
	for _, e := range a.slotsByKind(pluginapi.UISlotNativeSettings, pluginID) {
		if _, ok := a.cfg.Manager.LookupNativeView(e); ok {
			return true
		}
		if a.cfg.Manager.IsNativeSlotUsable(externalSlotKey(e.PluginID, e.Slot.ID), e.Generation) {
			return true
		}
	}
	return false
}

// BuildPluginSettingsBody 渲染指定插件（pluginID 为空则全部）的原生设置视图、声明式轻设置表单与外置 HTML 设置页。
// 对已登记内置原生视图的槽位强制单生产者排他渲染，绝不同时触发声明式加载占位或重复渲染。
func (a *ExternalUIAdapter) BuildPluginSettingsBody(pluginID string) {
	settingsSlots := a.slotsByKind(pluginapi.UISlotSettings, pluginID)
	nativeSlots := a.slotsByKind(pluginapi.UISlotNativeSettings, pluginID)
	nativeDocs := a.filterDeclarativeSurfaces(pluginapi.UISlotNativeSettings, a.nativeSurfacesBySlot(uischema.SlotNativeSettings, pluginID))
	var registeredNative, declarativeNative []ExternalSlotEntry
	for _, e := range nativeSlots {
		if _, ok := a.cfg.Manager.LookupNativeView(e); ok {
			registeredNative = append(registeredNative, e)
		} else {
			declarativeNative = append(declarativeNative, e)
		}
	}
	if len(settingsSlots) == 0 && len(nativeSlots) == 0 && len(nativeDocs) == 0 {
		return
	}
	winID := a.resolveWindowID("", false)
	sessionID := a.cfg.Manager.CurrentSessionID()
	a.ensureNativeSettingsMounted(declarativeNative)
	ui.Column().Key("ext-settings-"+pluginID).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		for _, e := range registeredNative {
			sid := externalSlotKey(e.PluginID, e.Slot.ID)
			nvCtx := a.nativeViewCtxFromEntry(e, sid, sessionID, "", nil, 0, 0)
			nvCtx.WindowID = winID
			nvCtx.Shown = true
			a.mountNativeView(e, nvCtx)
		}
		a.renderNativeSettingsSection(pluginID, declarativeNative, nativeDocs)
		for _, e := range settingsSlots {
			sid := externalSlotKey(e.PluginID, e.Slot.ID)
			nvCtx := a.nativeViewCtxFromEntry(e, sid, sessionID, "", nil, 0, 0)
			nvCtx.WindowID = winID
			nvCtx.Shown = true
			if a.mountNativeView(e, nvCtx) {
				continue
			}
			if strings.TrimSpace(e.Origin) == "builtin" {
				continue
			}
			desc := descriptorFromEntry(e, sid, uischema.SlotSettings, sessionID)
			desc.WindowID = winID
			a.buildHTMLSurface(desc, 0, 0, settingsFallbackHeight(e.PluginID), true, nil)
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

// BuildRequestCard 渲染插件接管的 request_card 视图：内置可信槽位命中注册键时渲染原生 Go 视图，外置插件挂载隔离 HTML。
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
	nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, req.PaneID, ctxRaw, req.Width, req.Height)
	nvCtx.Shown = true
	nvCtx.Popout = req.Popout
	nvCtx.WindowID = winID
	nvCtx.ExtraCount = req.ExtraCount
	nvCtx.ExpiresAt = req.ExpiresAt
	nvCtx.HostManagedMotion = req.HostManagedMotion
	if a.mountNativeView(e, nvCtx) {
		return true
	}
	if strings.TrimSpace(e.Origin) == "builtin" {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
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

// BuildConversationCard 渲染插件声明的 conversation_card 卡片：内置可信槽位命中注册键时渲染原生 Go 视图，外置插件挂载隔离 HTML。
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
	nvCtx := a.nativeViewCtxFromEntry(e, sid, req.SessionID, "", ctxRaw, req.Width, req.Height)
	nvCtx.Shown = true
	nvCtx.Popout = req.Popout
	nvCtx.WindowID = winID
	if a.mountNativeView(e, nvCtx) {
		return true
	}
	if strings.TrimSpace(e.Origin) == "builtin" {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return false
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

// BuildComposerChips 渲染 composer_chip 槽位：先挂载已登记内置原生视图，再渲染非冲突声明式小签。
func (a *ExternalUIAdapter) BuildComposerChips(sessionID, paneID, windowID string) {
	winID := a.resolveWindowID(windowID, false)
	paneSeg := sanitizeSurfaceSegment(firstNonEmptyStr(paneID, "main"))
	sessSeg := sanitizeSurfaceSegment(firstNonEmptyStr(sessionID, "draft"))
	var initCtx json.RawMessage
	if sid := strings.TrimSpace(sessionID); sid != "" {
		initCtx, _ = json.Marshal(map[string]any{"sessionId": sid})
	}
	for _, e := range a.slotsByKind(pluginapi.UISlotComposerChip, "") {
		sid := fmt.Sprintf("%s:%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), paneSeg, sessSeg)
		nvCtx := a.nativeViewCtxFromEntry(e, sid, strings.TrimSpace(sessionID), paneID, initCtx, 0, 0)
		nvCtx.WindowID = winID
		nvCtx.Shown = true
		a.mountNativeView(e, nvCtx)
	}
	a.buildDeclarativeSlotExcludingNative(pluginapi.UISlotComposerChip, uischema.SlotComposerChip, sessionID, nil)
}

// BuildComposerAbove 渲染 composer_above 槽位：先挂载已登记内置原生视图，再渲染保留声明式状态条（如定时任务提醒）。
func (a *ExternalUIAdapter) BuildComposerAbove(_ locales.Messages, req stateplugins.ComposerAboveReq) {
	winID := a.resolveWindowID(req.WindowID, false)
	paneSeg := sanitizeSurfaceSegment(firstNonEmptyStr(req.PaneID, "main"))
	sessSeg := sanitizeSurfaceSegment(firstNonEmptyStr(req.SessionID, "draft"))
	initObj := map[string]any{"sessionId": strings.TrimSpace(req.SessionID)}
	if cwd := strings.TrimSpace(req.CWD); cwd != "" {
		initObj["cwd"] = cwd
	}
	if req.IsChild {
		initObj["isChild"] = true
	}
	if req.Focused {
		initObj["focused"] = true
	}
	initCtx, _ := json.Marshal(initObj)
	for _, e := range a.slotsByKind(pluginapi.UISlotComposerAbove, "") {
		sid := fmt.Sprintf("%s:%s:%s", externalSlotKey(e.PluginID, e.Slot.ID), paneSeg, sessSeg)
		nvCtx := a.nativeViewCtxFromEntry(e, sid, strings.TrimSpace(req.SessionID), req.PaneID, initCtx, req.Width, 0)
		nvCtx.WindowID = winID
		nvCtx.Shown = true
		a.mountNativeView(e, nvCtx)
	}
	var extraFilter func(pluginsurface.Surface) bool
	if req.IsChild {
		// 因为子会话窗格已由专属子会话条承载状态，所以跳过全局 composer_above 提醒（如定时任务告警），仅保留绑定到本子会话的声明式文档。
		extraFilter = func(surf pluginsurface.Surface) bool {
			return strings.TrimSpace(surf.SessionID) != ""
		}
	}
	a.buildDeclarativeSlotExcludingNative(pluginapi.UISlotComposerAbove, uischema.SlotComposerAbove, req.SessionID, extraFilter)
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
