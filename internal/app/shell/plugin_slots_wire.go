// plugin_slots_wire.go 在主壳层集中装配五业务域插件槽位契约、单一插件目录快照、Agent 工具过滤与类型化生命周期事件分发。
package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	chattranscript "plume/internal/app/chat/transcript"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	setdialog "plume/internal/app/settings/dialog"
	setproviders "plume/internal/app/settings/providers"
	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state"
	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type builtinPluginPresentation struct {
	category stateplugins.PluginCategory
	icon     *ui.SVG
}

var builtinPluginMeta = map[string]builtinPluginPresentation{
	"plume.session-status-cards": {category: stateplugins.CategoryAppearance, icon: icons.Sparkles},
	"plume.usage":                {category: stateplugins.CategoryWorkspace, icon: icons.BarChart3},
	"plume.review":               {category: stateplugins.CategoryWorkflow, icon: icons.FileSearch},
	"plume.sessions":             {category: stateplugins.CategoryCollaboration, icon: icons.MessagesSquare},
	"plume.worktree":             {category: stateplugins.CategoryWorkspace, icon: icons.GitFork},
	"plume.scheduled":            {category: stateplugins.CategoryWorkflow, icon: icons.Clock},
	"plume.spawn-session":        {category: stateplugins.CategoryCollaboration, icon: icons.GitFork},
	"plume.side-chat":            {category: stateplugins.CategoryCollaboration, icon: icons.MessagesSquare},
	"plume.subagents":            {category: stateplugins.CategoryCollaboration, icon: icons.Bot},
	"plume.pull-requests":        {category: stateplugins.CategoryWorkflow, icon: icons.GitPullRequest},
	"plume.image":                {category: stateplugins.CategoryWorkspace, icon: icons.Images},
	"plume.ssh":                  {category: stateplugins.CategoryWorkspace, icon: icons.Server},
	"plume.preview":              {category: stateplugins.CategoryWorkspace, icon: icons.LayoutGrid},
	"plume.browser":              {category: stateplugins.CategoryWorkspace, icon: icons.Globe},
}

func mapPluginStatus(raw string) stateplugins.PluginStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "enabled":
		return stateplugins.StatusEnabled
	case "disabled":
		return stateplugins.StatusDisabled
	default:
		return stateplugins.StatusUnavailable
	}
}

func mapPluginOverview(e pluginruntime.PluginEntry, engines []stateplugins.PluginEngineOverview, hasInlineSettings bool) stateplugins.PluginOverview {
	name := cmp.Or(strings.TrimSpace(e.Name), e.ID)
	src := stateplugins.SourceExternal
	cat := stateplugins.CategoryExtension
	var icon *ui.SVG
	if e.Origin == "builtin" {
		src = stateplugins.SourceBuiltin
		if meta, ok := builtinPluginMeta[e.ID]; ok {
			cat, icon = meta.category, meta.icon
		}
	}
	return stateplugins.PluginOverview{
		ID:                e.ID,
		Name:              name,
		Desc:              e.Description,
		Version:           e.Version,
		Origin:            e.Origin,
		Runtime:           e.Runtime,
		Execution:         e.Execution,
		TrustSource:       e.TrustSource,
		Source:            src,
		Category:          cat,
		Icon:              icon,
		Status:            mapPluginStatus(e.Status),
		DesiredEnabled:    e.DesiredEnabled,
		Phase:             e.Phase,
		Reason:            e.Reason,
		CanDisable:        e.CanDisable,
		HasSettings:       e.HasSettings || hasInlineSettings,
		LocalTrustPending: e.LocalTrustPending,
		ToolCount:         e.ToolCount,
		Capabilities:      append([]string(nil), e.Capabilities...),
		Engines:           engines,
	}
}

func (a *app) pluginCatalog(_ locales.Messages) []stateplugins.PluginOverview {
	rt := a.pluginRT.Load()
	if rt == nil {
		return nil
	}
	entries := rt.CatalogSnapshot()
	if len(entries) == 0 {
		return nil
	}
	reg := rt.AgentRegistry()
	byPlugin, cwd := reg.AgentsByPlugin(), a.CurrentSessionCWD()
	out := make([]stateplugins.PluginOverview, 0, len(entries))
	for _, entry := range entries {
		out = append(out, mapPluginOverview(entry, a.pluginEnginesFrom(reg, byPlugin[entry.ID], cwd), a.hasPluginSettings(entry.ID)))
	}
	return out
}

func (a *app) pluginEnginesFor(reg *extproviders.AgentRegistry, pluginID string) []stateplugins.PluginEngineOverview {
	return a.pluginEnginesFrom(reg, reg.AgentsByPlugin()[pluginID], a.CurrentSessionCWD())
}

func (a *app) pluginEnginesFrom(reg *extproviders.AgentRegistry, agents []extproviders.AgentInfo, cwd string) []stateplugins.PluginEngineOverview {
	if reg == nil || len(agents) == 0 {
		return nil
	}
	out := make([]stateplugins.PluginEngineOverview, 0, len(agents))
	for _, ag := range agents {
		out = append(out, stateplugins.PluginEngineOverview{
			AgentID:      ag.ID,
			EngineID:     ag.EngineID,
			DisplayName:  ag.DisplayName,
			ModelMode:    string(ag.ModelMode),
			Status:       string(ag.Status),
			ModelCount:   ag.ModelCount,
			CommandCount: len(reg.SlashCommands(ag.ID, ag.CommandLookupCWD(cwd))),
			FromCache:    ag.FromCache,
			LastError:    ag.LastError,
			Refresh: setproviders.NewExternalEngineProbeAction(&a.App, &a.settings.providers, ag.DisplayName, func(ctx context.Context, pCWD string) (int, error) {
				m, err := reg.RefreshAgent(ctx, ag.ID, pCWD)
				return len(m), err
			}),
		})
	}
	return out
}

func (a *app) isPluginEnabled(pluginID string) bool {
	if a == nil || strings.TrimSpace(pluginID) == "" {
		return false
	}
	if rt := a.pluginRT.Load(); rt != nil {
		return rt.IsPluginEnabled(pluginID)
	}
	return false
}

func (a *app) setPluginEnabled(pluginID string, enabled bool) error {
	if a != nil {
		if rt := a.pluginRT.Load(); rt != nil {
			return rt.SetPluginEnabled(a.lifecycleCtx(), pluginID, enabled)
		}
	}
	return errors.New("plugin runtime unavailable")
}

func (a *app) handlePluginStateChanged(pluginID string, enabled bool) {
	if a == nil || a.RT == nil {
		return
	}
	a.RT.PostUI(func() {
		if pluginID == "plume.side-chat" {
			modelID, _ := a.sideChatDefaultModel()
			a.SyncSideChatSettingsSignal(modelID, enabled)
		}
		a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainSettings, kit.DomainPanel)
		if !a.pluginPersistReady.Load() {
			return
		}
		a.Prefs.SetPluginEnabled(pluginID, enabled)
		a.SavePreferences()
	})
}

func (a *app) combineSessionToolFilter(pluginRT *pluginruntime.Runtime) agent.SessionToolFilter {
	nativeUIFilter := agent.NativeUISessionToolFilter(
		func() bool { return a == nil || a.RT == nil || a.RT.Config().NativeUIEnabled() },
		func(sessionID string) bool { return a == nil || a.IsTopLevelSession(sessionID) },
	)
	var extFilter agent.SessionToolFilter
	if pluginRT != nil {
		extFilter = pluginRT.ToolFilter()
	}
	return func(sessionID string, t agent.Tool) bool {
		if !nativeUIFilter(sessionID, t) {
			return false
		}
		if extFilter != nil && !extFilter(sessionID, t) {
			return false
		}
		return true
	}
}

func (a *app) bindPluginRuntimeToAgent(pluginRT *pluginruntime.Runtime) {
	if a == nil || a.RT == nil || a.RT.Agent == nil || pluginRT == nil {
		return
	}
	if reg := a.RT.Agent.Registry(); reg != nil {
		pluginRT.BindAgent(reg)
	}
	a.RT.Agent.SetSessionToolFilter(a.combineSessionToolFilter(pluginRT))
}

func (a *app) hasPluginSettings(pluginID string) bool {
	return a != nil && a.extUI != nil && a.extUI.HasPluginSettings(pluginID)
}

func (a *app) buildPluginSettings(pluginID string, _ locales.Messages) {
	if a != nil && a.extUI != nil {
		a.extUI.BuildPluginSettingsBody(pluginID)
	}
}

func (a *app) cleanupPluginRequestCard(id string) {
	if a != nil && a.extUI != nil {
		a.extUI.CleanupRequestCard(id)
	}
}

func (a *app) hasPluginSlashCommand(name string) bool {
	return a != nil && a.cmdBridge != nil && a.cmdBridge.hasCommand("/", name)
}

func (a *app) executePluginSlashCommand(sessionID, name, args string) bool {
	return a != nil && a.cmdBridge != nil && a.cmdBridge.ExecuteSlashCommand(sessionID, name, args)
}

func (a *app) hasPluginDollarCommand(name string) bool {
	return a != nil && a.cmdBridge != nil && a.cmdBridge.hasCommand("$", name)
}

func (a *app) executePluginDollarCommand(sessionID, name, args string) bool {
	return a != nil && a.cmdBridge != nil && a.cmdBridge.ExecuteDollarCommand(sessionID, name, args)
}

func (a *app) mergedCmdKEntries(sessionID string, m locales.Messages) []stateplugins.PluginCmdKEntry {
	var uiEntries, cmdEntries []stateplugins.PluginCmdKEntry
	if a.extUI != nil {
		uiEntries = a.extUI.CmdKEntries(sessionID, m)
	}
	if a.cmdBridge != nil {
		cmdEntries = a.cmdBridge.CmdKEntries(sessionID, m)
	}
	if len(cmdEntries) == 0 {
		return uiEntries
	}
	if len(uiEntries) == 0 {
		return cmdEntries
	}
	out := make([]stateplugins.PluginCmdKEntry, 0, len(uiEntries)+len(cmdEntries))
	out = append(out, uiEntries...)
	out = append(out, cmdEntries...)
	return out
}

func (a *app) chatComposerPluginSlots() chatcomposer.PluginSlotsHost {
	return chatcomposer.PluginSlotsHost{
		ComposerAboveSignature: func() string { return a.extUI.ComposerAboveSignature() },
		BuildComposerAbove:     func(m locales.Messages, req stateplugins.ComposerAboveReq) { a.extUI.BuildComposerAbove(m, req) },
		BuildComposerItems:     func(sessionID string) bool { return a.extUI.BuildComposerItems(sessionID) },
		HasComposerHint:        func(sessionID string) bool { return a.extUI.HasComposerHint(sessionID) },
		BuildComposerHint:      func(sessionID string) bool { return a.extUI.BuildComposerHint(sessionID) },
		HasMentionProviders:    func() bool { return a.cmdBridge != nil && a.cmdBridge.hasMentionProviders() },
		MentionRevision: func() uint64 {
			if a.cmdBridge == nil {
				return 0
			}
			return a.cmdBridge.mentionRevision()
		},
		MentionItems: func(req stateplugins.MentionQuery, m locales.Messages) []stateplugins.MentionItem {
			if a.cmdBridge == nil {
				return nil
			}
			return a.cmdBridge.MentionItems(req, m)
		},
		HasCommandProviders: func() bool { return a.cmdBridge != nil && a.cmdBridge.hasCommandProviders() },
		SlashCommands: func(m locales.Messages) []commands.Entry {
			if a.cmdBridge == nil {
				return nil
			}
			return a.cmdBridge.SlashCommands(m)
		},
		ExecuteSlashCommand: a.executePluginSlashCommand,
		DollarCommands: func(m locales.Messages) []commands.Entry {
			if a.cmdBridge == nil {
				return nil
			}
			return a.cmdBridge.DollarCommands(m)
		},
		ExecuteDollarCommand: a.executePluginDollarCommand,
		QueueActions: func(req stateplugins.QueueActionReq, m locales.Messages) []stateplugins.QueueActionItem {
			return a.extUI.QueueActions(req, m)
		},
	}
}

func (a *app) sidebarSessionMenuItems(req stateplugins.SidebarSessionReq, m locales.Messages) []stateplugins.SidebarMenuItem {
	return a.extUI.SessionMenuItems(req, m)
}

func (a *app) matchToolCard(req stateplugins.ToolCardReq) bool { return a.extUI.MatchToolCard(req) }
func (a *app) buildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	a.extUI.BuildToolCard(m, req)
}
func (a *app) matchDeliveryRow(req stateplugins.DeliveryRowReq) bool {
	return a.extUI.MatchDeliveryRow(req)
}
func (a *app) buildDeliveryRow(m locales.Messages, req stateplugins.DeliveryRowReq) {
	a.extUI.BuildDeliveryRow(m, req)
}
func (a *app) matchRequestCard(req stateplugins.RequestCardReq) bool {
	return a.extUI.MatchRequestCard(req)
}
func (a *app) buildRequestCard(req stateplugins.RequestCardReq) bool {
	return a.extUI.BuildRequestCard(req)
}
func (a *app) cleanupRequestCard(id string) { a.extUI.CleanupRequestCard(id) }
func (a *app) hasWelcomeLine() bool         { return a.extUI.HasWelcomeLine() }
func (a *app) currentWelcomeLine(locale string) (string, bool) {
	return a.extUI.CurrentWelcomeLine(locale)
}
func (a *app) refreshWelcomeLine(ctx context.Context, l string) { a.extUI.RefreshWelcomeLine(ctx, l) }

func (a *app) chatTranscriptPluginSlots() chattranscript.PluginSlotsHost {
	return chattranscript.PluginSlotsHost{
		MatchToolCard:        a.matchToolCard,
		BuildToolCard:        a.buildToolCard,
		MatchDeliveryRow:     a.matchDeliveryRow,
		BuildDeliveryRow:     a.buildDeliveryRow,
		HasTurnFooter:        func(sessionID string) bool { return a.extUI.HasTurnFooter(sessionID) },
		BuildTurnFooter:      func(sessionID string) bool { return a.extUI.BuildTurnFooter(sessionID) },
		BuildReplyActions:    func(sessionID string) bool { return a.extUI.BuildReplyActions(sessionID) },
		HasConversationCards: func(sessionID string) bool { return a.extUI.HasConversationCards(sessionID) },
		BuildConversationCards: func(req stateplugins.ConversationCardReq) bool {
			return a.extUI.BuildConversationCards(req)
		},
		TranscriptStatusGroups: func(string, bool, []stateplugins.TranscriptRoundRef) []stateplugins.TranscriptStatusGroup {
			return nil
		},
		BuildTranscriptStatus: func(locales.Messages, stateplugins.TranscriptStatusReq) {},
		SelectionActions: func(req stateplugins.SelectionActionReq, m locales.Messages) []stateplugins.SelectionActionItem {
			return a.extUI.SelectionActions(req, m)
		},
	}
}

func (a *app) pluginPanelSpecs(m locales.Messages) []stateplugins.PluginPanelSpec {
	return a.extUI.PanelSpecs(m)
}
func (a *app) hasPluginPanelKind(kind string) bool         { return a.extUI.HasPanelKind(kind) }
func (a *app) buildPluginPanelOverlays(m locales.Messages) { a.extUI.BuildPanelTabOverlay(m) }
func (a *app) pluginRailPages(m locales.Messages) []stateplugins.RailPageSpec {
	return a.extUI.RailPages(m)
}
func (a *app) pluginSettingsNavEntries(m locales.Messages) []stateplugins.SettingsNavEntry {
	return a.extUI.SettingsNavEntries(m)
}

func (a *app) mergedNotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	items := a.scheduledNotificationItems(m)
	if !a.isPluginEnabled("plume.ssh") {
		return items
	}
	svc := a.sshHost.Load()
	if svc == nil || svc.Gate() == nil {
		return items
	}
	pending := svc.Gate().Pending()
	if len(pending) == 0 {
		return items
	}
	const sshPageID = "ext:plume.ssh:ssh"
	onSSHPage := a.MainWindow().ActivePluginRailPage == sshPageID
	for _, req := range pending {
		r := req
		cmd := strings.TrimSpace(r.ProposedCommand)
		if runes := []rune(cmd); len(runes) > 48 {
			cmd = string(runes[:47]) + "…"
		}
		items = append(items, stateplugins.NotificationItem{
			ID: "ssh-apr-" + r.ApprovalID, SessionID: r.SessionID, Title: cmp.Or(strings.TrimSpace(r.HostName), r.HostID) + ": " + cmd,
			Status: m.SshNotifyPendingStatus(), Color: theme.Peek().Danger, Unread: !onSSHPage, Priority: 1,
			OnClick: func() {
				a.MainWindow().NotifyOpen = false
				a.openRailPage(sshPageID)
				a.Signals.Notify(kit.DomainOverlays, kit.DomainPlugins, kit.DomainSidebar)
			},
		})
	}
	return items
}

func (a *app) desktopOverlaysPluginSlots() deskoverlays.PluginSlotsHost {
	return deskoverlays.PluginSlotsHost{
		PluginSnapshotVersion: func() uint64 { return a.extUI.SlotSnapshotVersion() },
		PluginPanelSpecs:      a.pluginPanelSpecs,
		EnvironmentSections: func(req stateplugins.EnvironmentSectionReq, m locales.Messages) []environment.SectionSnapshot {
			return a.extUI.EnvironmentSections(req, m)
		},
		CmdKEntries:        a.mergedCmdKEntries,
		RailPages:          a.pluginRailPages,
		SettingsNavEntries: a.pluginSettingsNavEntries,
		NotificationItems:  a.mergedNotificationItems,
	}
}

func (a *app) desktopWindowsPluginSlots() deskwin.PluginSlotsHost {
	return deskwin.PluginSlotsHost{
		PluginPanelSpecs:           a.pluginPanelSpecs,
		HasPluginPanelKind:         a.hasPluginPanelKind,
		HandlePluginGlobalShortcut: a.handleCollabPanelShortcuts,
		BuildPluginPanelOverlays:   a.buildPluginPanelOverlays,
		BuildSessionToolbar:        func(sessionID string) bool { return a.extUI.BuildSessionToolbar(sessionID) },
		ExecutePluginSlashCommand:  a.executePluginSlashCommand,
	}
}

func (a *app) sidebarRailPluginSlots() sidebarrail.PluginSlotsHost {
	return sidebarrail.PluginSlotsHost{
		RailPages:            a.pluginRailPages,
		HasRailPageSidebar:   func(pageID string) bool { return a.extUI.HasRailPageSidebar(pageID) },
		BuildRailPageSidebar: func(m locales.Messages, req stateplugins.PageSidebarReq) { a.extUI.BuildRailPageSidebar(m, req) },
		SidebarBadges: func(req stateplugins.SidebarSessionReq, m locales.Messages) []stateplugins.SidebarBadge {
			return a.extUI.SessionBadges(req, m)
		},
		InterceptSidebarClick: func(sessionID string, mods ui.Modifiers) bool { return a.extUI.InterceptSessionClick(sessionID, mods) },
		RailMeters:            func() []state.RailMeterItem { return a.extUI.RailMeters() },
	}
}

func (a *app) panelFramePluginSlots() panelframe.PluginSlotsHost {
	return panelframe.PluginSlotsHost{
		PluginPanelSpecs:     a.pluginPanelSpecs,
		HasPluginPanelKind:   a.hasPluginPanelKind,
		BuildPluginPanelBody: func(m locales.Messages, req stateplugins.PanelBodyReq) { a.extUI.BuildPanelBody(m, req) },
		PanelTabMeta:         a.panelTabMeta,
		InterceptClosePanelTab: func(tabID int, kind string, confirmClose func()) bool {
			return a.extUI.InterceptClosePanelTab(tabID, kind, confirmClose)
		},
		BuildPluginPanelOverlays: a.buildPluginPanelOverlays,
		PanelConsumesEscape:      func(tabID int, kind string) bool { return a.extUI.PanelConsumesEscape(tabID, kind) },
		CleanupPanelTab:          a.cleanupPanelTab,
		CleanupDocumentViewer:    func(viewerID string) { a.extUI.CleanupDocumentViewer(viewerID) },
		OpenTerminal:             func(req stateplugins.TerminalOpenReq) (bool, error) { return a.extUI.OpenTerminal(req) },
		HasRailPage:              func(pageID string) bool { return a.extUI.HasRailPage(pageID) },
	}
}

func (a *app) settingsDialogPluginSlots() *setdialog.PluginSlotsHost {
	return &setdialog.PluginSlotsHost{
		Catalog:            a.pluginCatalog,
		SetEnabled:         a.setPluginEnabled,
		IsEnabled:          a.isPluginEnabled,
		HasSettings:        a.hasPluginSettings,
		HasChildOverlay:    func(pluginID string) bool { return a.extUI.HasSettingsChildOverlay(pluginID) },
		BuildSettings:      a.buildPluginSettings,
		SettingsNavEntries: a.pluginSettingsNavEntries,
		ApproveLocalDirect: a.approveLocalDirect,
		RevokeLocalTrust:   func(pluginID string) error { return a.revokeLocalTrust(a.lifecycleCtx(), pluginID) },
	}
}

// handleSideChatOpenPanelAction 处理 plume.side-chat 的 HostActionOpenPanel：
// 优先按 surfaceId/tabId/sessionId 聚焦已有顶层多实例标签，否则按稳定键新开顶层标签。
func (a *app) handleSideChatOpenPanelAction(pluginID, panelTarget string, payload, res map[string]any) bool {
	kindStr := stateprefs.CanonicalPanelKindSideChat
	if !strings.EqualFold(strings.TrimSpace(pluginID), "plume.side-chat") ||
		(panelTarget != "" && panelTarget != "side-chat" && panelTarget != kindStr) || a == nil || a.panelCtrl == nil {
		return false
	}
	strVal := func(keys ...string) string {
		for _, k := range keys {
			if s, _ := payload[k].(string); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	parentSID := cmp.Or(strVal("parentSessionId"), a.panelCtrl.CurrentScope().SessionID, strings.TrimSpace(a.CurrentID))
	sideSID, logicalTabID := strVal("sideSessionId"), strVal("tabId")
	if cand := strVal("sessionId"); sideSID == "" && cand != parentSID {
		sideSID = cand
	}
	wantTabID := parseSideChatPanelTabID(kindStr, strVal("surfaceId"), payload)
	var sideKey, tabKey, explicitKey string
	if sideSID != "" {
		sideKey = kindStr + ":" + sideSID
	}
	if logicalTabID != "" {
		tabKey = kindStr + ":" + logicalTabID
	}
	snap := a.panelCtrl.LayoutSnapshot(parentSID)
	var bareTab statewf.PanelTabRef
	for _, ref := range snap.Tabs {
		if ref.Kind != kindStr {
			continue
		}
		if (wantTabID > 0 && ref.ID == wantTabID) || (sideKey != "" && ref.Key == sideKey) || (tabKey != "" && ref.Key == tabKey) {
			explicitKey = ref.Key
			break
		}
		if bareTab.ID == 0 && isBareSideChatTabKey(kindStr, ref.Key) {
			bareTab = ref
		} else if bareTab.ID > 0 && ref.ID == snap.ActiveTabID && isBareSideChatTabKey(kindStr, ref.Key) {
			bareTab = ref
		}
	}
	allowReuse, _ := payload["allowReuse"].(bool)
	_, hasAllowReuse := payload["allowReuse"]
	newTab, _ := payload["newTab"].(bool)
	if explicitKey == "" && bareTab.ID > 0 && sideKey != "" && !newTab && (!hasAllowReuse || allowReuse) {
		// 空侧聊标签首次绑定 sideSID 时原地复用既有 ref.ID 并补齐稳定键，防止克隆重复标签。
		if a.panelCtrl.RebindTabKey(bareTab.ID, sideKey) {
			explicitKey = sideKey
		} else {
			explicitKey = bareTab.Key
		}
	}
	ref, ok := a.panelCtrl.Open(panelframe.OpenRequest{
		Kind: state.PanelTabKind(kindStr), Scope: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: parentSID},
		Key: cmp.Or(explicitKey, sideKey, tabKey), Multiple: true, OpenPanel: true,
	})
	if !ok {
		return false
	}
	res["panel"], res["tabId"], res["surfaceId"] = kindStr, ref.ID, fmt.Sprintf("%s:%d", kindStr, ref.ID)
	if sideSID != "" {
		res["sessionId"] = sideSID
	}
	return true
}

func isBareSideChatTabKey(kindStr, key string) bool {
	if key == "" || key == kindStr {
		return true
	}
	suffix, ok := strings.CutPrefix(key, kindStr+":")
	if !ok || suffix == "" {
		return false
	}
	_, err := strconv.Atoi(suffix)
	return err == nil
}

func parseSideChatPanelTabID(kindStr, surfaceID string, payload map[string]any) int {
	if suffix, ok := strings.CutPrefix(surfaceID, kindStr+":"); ok {
		if id, err := strconv.Atoi(strings.TrimSpace(suffix)); err == nil && id > 0 {
			return id
		}
	}
	for _, k := range []string{"panelTabId", "tabId"} {
		if raw := payload[k]; raw != nil {
			if id, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw))); err == nil && id > 0 {
				return id
			}
		}
	}
	return 0
}

func (a *app) closeHostPanelTarget(pluginID, target string) {
	a.closeHostPanelTargetWithPayload(pluginID, target, nil)
}

func (a *app) closeHostPanelTargetWithPayload(pluginID, target string, payload map[string]any) {
	kind := a.resolveHostPanelKind(pluginID, target)
	if kind == "" {
		return
	}
	force := parseHostBool(payload, "force")
	closeTab := func(id int) {
		if force {
			panelframe.ForceClosePanelTab(&a.App, &a.panels.frame, id)
		} else {
			panelframe.ClosePanelTab(&a.App, &a.panels.frame, id)
		}
	}
	surfID, _ := payload["surfaceId"].(string)
	if wantID := parseSideChatPanelTabID(string(kind), strings.TrimSpace(surfID), payload); wantID > 0 {
		// 指定精确 tabId/surfaceId 时必须校验归属同 kind，防止误关闭兄弟标签或越权跨插件关闭。
		if ref, ok := a.panelCtrl.TabByID(wantID); ok && ref.Kind == string(kind) {
			closeTab(wantID)
		}
		return
	}
	for _, id := range a.panelCtrl.MainTabIDsByKind(kind) {
		closeTab(id)
	}
}

func buildExternalCmdKEntry(item extproviders.CommandEntry, pluginName string, run func()) stateplugins.PluginCmdKEntry {
	group := cmp.Or(strings.TrimSpace(pluginName), item.PluginID)
	ic := icons.Terminal
	if meta, ok := builtinPluginMeta[item.PluginID]; ok && meta.icon != nil {
		ic = meta.icon
	}
	seen := map[string]struct{}{}
	kws := make([]string, 0, 7)
	for _, raw := range []string{item.Name, item.FullName(), item.Title, item.Description, item.Usage, group, item.PluginID} {
		if v := strings.TrimSpace(raw); v != "" {
			if _, dup := seen[v]; !dup {
				seen[v] = struct{}{}
				kws = append(kws, v)
			}
		}
	}
	return stateplugins.PluginCmdKEntry{
		ID:       "ext-cmd:" + item.PluginID + ":" + item.FullName(),
		Group:    group,
		Title:    cmp.Or(item.Title, item.FullName()),
		Subtitle: cmp.Or(item.Description, item.Usage, group),
		Keywords: kws,
		Icon:     ic,
		Run:      run,
	}
}

func normalizeCommandToastType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "error", "warning", "success":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "info"
	}
}

func (b *externalCommandMentionBridge) isBuiltinPlugin(pluginID string) bool {
	if b == nil || b.pluginRT == nil || strings.TrimSpace(pluginID) == "" {
		return false
	}
	e, ok := pluginCatalogEntry(b.pluginRT, strings.TrimSpace(pluginID))
	return ok && strings.TrimSpace(e.Origin) == "builtin"
}
