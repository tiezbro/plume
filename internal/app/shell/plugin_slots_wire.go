// plugin_slots_wire.go 在主壳层集中装配五个 pluginops 宿主实例、五业务域插件槽位契约、Agent 工具过滤与启停持久化。
package shell

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	chatmd "plume/internal/app/chat/markdown"
	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskannotate "plume/internal/app/desktop/annotate"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	setdialog "plume/internal/app/settings/dialog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/pluginops/actions"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/shell/pluginops/collab"
	sshops "plume/internal/app/shell/pluginops/ssh"
	webops "plume/internal/app/shell/pluginops/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state"
	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	"plume/internal/ui/tokens/theme"
)

func (a *app) wirePluginOpsHosts() {
	s := &a.App
	a.steward = capabilities.NewSteward(capabilities.StewardDeps{
		App:                          s,
		TurnHost:                     &a.turnHost,
		DataDir:                      a.DataDir,
		StopSession:                  a.turns.StopSession,
		DeliverBackgroundBatchToView: a.turns.DeliverBackgroundBatchToView,
		ResolveApproval:              bind2H(s, &a.chat.tools, chattools.ResolveApprovalWithHost),
		ScopeForSession:              bind1R(s, sidebarproj.ScopeForSession),
	})
	a.ssh = sshops.New(sshops.Deps{
		App:           s,
		RT:            a.RT,
		DataDir:       a.DataDir,
		PluginRuntime: a.pluginRT.Load,
		NewAssistantPane: func() sshops.AssistantPane {
			cp := chattranscript.NewChildPane(&a.chat.transcript)
			return sshops.AssistantPane{
				Build: func(opts sshops.AssistantPaneOptions) {
					cp.Build(s, chattranscript.ChildPaneOptions{
						PaneID: opts.PaneID, SessionID: opts.SessionID, Popout: opts.Popout,
						Placeholder: opts.Placeholder, HeaderSlot: opts.HeaderSlot, EmptySlot: opts.EmptySlot,
						AboveComposerSlot: opts.AboveComposerSlot, ClaimApprovals: opts.ClaimApprovals,
					})
				},
				Pane:          cp.Pane,
				FocusComposer: cp.FocusComposer,
				ReleaseAll:    cp.ReleaseAll,
			}
		},
		SendToAssistantView: func(view *state.SessionView, text string, deliver commands.Delivery) bool {
			return a.turns.SendMessageToViewWithDelivery(view, false, text, nil, nil, deliver, false)
		},
	})
	a.collab = collab.New(collab.Deps{
		App:           s,
		Runtime:       a.RT,
		DataDir:       a.DataDir,
		Sessions:      a.sessions,
		Turns:         a.turns,
		Transcript:    &a.chat.transcript,
		SubagentTabs:  a.panels.subagentTabs,
		WorktreeCoord: a.worktreeCoord,
		PluginRuntime: a.pluginRT.Load,
		StartTurn:     a.turns.StartTurn,
		Panels: collab.PanelBridge{
			CurrentScope: func() statewf.PanelOwnerKey { return a.panelCtrl.CurrentScope() },
			LayoutSnapshot: func(sid string) collab.PanelLayoutSnapshot {
				snap := a.panelCtrl.LayoutSnapshot(sid)
				return collab.PanelLayoutSnapshot{Open: snap.Open, ActiveTabID: snap.ActiveTabID, Tabs: snap.Tabs}
			},
			MainTabIDsByKind:        func(k state.PanelTabKind) []int { return a.panelCtrl.MainTabIDsByKind(k) },
			RebindTabKey:            func(tabID int, key string) bool { return a.panelCtrl.RebindTabKey(tabID, key) },
			OpenTab:                 a.openCollabPanelTab,
			TogglePanelKindShortcut: bind1H(s, &a.panels.frame, panelframe.TogglePanelKindShortcut),
			ForceCloseMainTab:       bind1H(s, &a.panels.frame, panelframe.ForceClosePanelTab),
			PopoutTabRefs:           func() []statewf.PanelTabRef { return deskwin.PopoutTabRefs(&a.desktop.windows) },
			CloseTab:                func(tabID int, force bool) { a.panelCtrl.Close(tabID, force) },
			OpenSubagentTab: func(sid, tid string) (statewf.PanelTabRef, string, bool) {
				return turnhost.OpenSubagentTask(s, a.panelCtrl, a.panels.subagentTabs, sid, tid)
			},
			ToggleSubagentTab: func(openTask func(string, string)) {
				turnhost.ToggleSubagentPanel(s, a.panelCtrl, a.panels.subagentTabs, bind1H(s, &a.panels.frame, panelframe.TogglePanelKindShortcut), openTask)
			},
			AttachSubagentAutoReveal: func(isEnabled func() bool, openTask func(string, string)) func() {
				return turnhost.AttachSubagentAutoRevealListener(s, a.RT, a.panelCtrl, a.panels.subagentTabs, isEnabled, openTask)
			},
		},
		ResolveFilePreviewPath: func(sid, rel string) (string, error) { return capabilities.ResolveFilePreviewPath(s, sid, rel) },
		OpenFilePreview:        bind1H(s, &a.panels.preview, panelpreview.OpenFilePreview),
		OpenSplitSession:       func(sid string) bool { return a.stage != nil && a.stage.OpenSplit(sid) },
		OpenRailPage:           func(pageID string) { a.actions.OpenRailPage(pageID) },
		NotifyScheduledPageChanged: func(payload json.RawMessage) {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.DispatchHostEventToSlot(pluginapi.UISlotPage, scheduledplugin.PluginID, "scheduled.changed", payload)
			}
		},
	})
	a.actions = actions.New(actions.Deps{
		App:                    s,
		RT:                     a.RT,
		DataDir:                a.DataDir,
		PluginRT:               a.pluginRT.Load,
		PluginUIMgr:            func() *pluginui.Manager { return a.pluginUIMgr },
		ExtUI:                  func() *pluginui.ExternalUIAdapter { return a.extUI },
		MainWindow:             a.mainWin.Load,
		LaunchPanelKind:        bind1H(s, &a.panels.frame, panelframe.LaunchPanelKind),
		ClosePanelTab:          bind1H(s, &a.panels.frame, panelframe.ClosePanelTab),
		ForceClosePanelTab:     bind1H(s, &a.panels.frame, panelframe.ForceClosePanelTab),
		TabByID:                func(tabID int) (statewf.PanelTabRef, bool) { return a.panelCtrl.TabByID(tabID) },
		MainTabIDsByKind:       func(k state.PanelTabKind) []int { return a.panelCtrl.MainTabIDsByKind(k) },
		ResolveFilePreviewPath: func(sid, raw string) (string, error) { return capabilities.ResolveFilePreviewPath(s, sid, raw) },
		OpenFilePreview:        bind1H(s, &a.panels.preview, panelpreview.OpenFilePreview),
		OpenPluginSettings:     bind1H(s, &a.settings.dialog, setdialog.OpenPluginSettings),
		NewExternalEngineProbeAction: func(name string, probe func(context.Context, string) (int, error)) func(func(error)) {
			return setproviders.NewExternalEngineProbeAction(s, &a.settings.providers, name, probe)
		},
		EditorTheme: func(p theme.Palette) *editor.Theme { return chatmd.PlumeEditorTheme(s, p, p.CodeBg) },
		OpenAnnotate: func(absPath, sid string, onSaved func([]byte)) {
			deskannotate.OpenWithCallback(&a.desktop.annotate, absPath, sid, onSaved)
		},
		NewChatInProject: bind1H(s, &a.sidebar.projects, sidebarproj.NewChatInProject),
		AllowExportDir: func(pid, dir string) error {
			if a.screenHost == nil {
				return errors.New("screen host unavailable")
			}
			return a.screenHost.AllowExportDir(pid, dir)
		},
		AuthorizeSSHLocalDir: func(pid, dir string) error {
			if a.ssh.Service() == nil {
				return nil
			}
			return a.ssh.AuthorizeLocalDir(pid, dir)
		},
		SendToSession:                   a.turns.SendToSession,
		SendToView:                      a.turns.SendMessageToViewWithDelivery,
		ApplyComposerDraft:              a.sessions.ApplyDraftToTarget,
		OpenSession:                     a.sessions.OpenSession,
		ReloadSessions:                  a.sessions.ReloadSessions,
		HandleCollabSubsessionOpenPanel: a.collab.HandleSubsessionOpenPanelAction,
		HandleSideChatOpenPanel:         a.collab.HandleSideChatOpenPanelAction,
		HandleSubagentPanelToggle:       a.collab.HandleSubagentPanelToggle,
		HandleWebPublishEvent: func(pid string, instGen uint64, body pluginapi.UIPublishBody, nativeMatched bool) {
			a.web.HandlePublishedBrowserSurface(pid, instGen, body, nativeMatched)
		},
		ScheduledNotifications: func(m locales.Messages) []stateplugins.NotificationItem {
			return a.collab.Scheduled().NotificationItems(m)
		},
		PendingSSHApprovals: func() (pageID string, items []stateplugins.NotificationItem) {
			raw := a.ssh.PendingApprovals()
			if len(raw) == 0 {
				return sshops.RailBadgeTarget, nil
			}
			items = make([]stateplugins.NotificationItem, len(raw))
			for i, item := range raw {
				items[i] = stateplugins.NotificationItem{
					ID:        item.ID,
					SessionID: item.SessionID,
					Title:     item.Title,
				}
			}
			return sshops.RailBadgeTarget, items
		},
		HasWorktreeCoordinator: func() bool { return a.worktreeCoord != nil },
	})
}

func (a *app) wireWebHost() {
	s := &a.App
	a.web = webops.New(webops.Deps{
		App:                 s,
		RT:                  a.RT,
		PanelCtrl:           a.panelCtrl,
		DataDir:             a.DataDir,
		PluginRuntime:       a.pluginRT.Load,
		MainWindow:          a.mainWin.Load,
		HasAnyWindowFocused: a.hasAnyWindowFocused,
		OpenExternalURL:     a.actions.DefaultOpenExternalURL,
		OpenURL:             a.actions.OpenURL,
		OpenSettings:        a.OpenSettings,
		OpenPluginSlot:      a.actions.OpenPluginSlot,
		OpenBackgroundTab: func(kind state.PanelTabKind, title string, icon *ui.SVG, scope statewf.PanelOwnerKey) {
			a.panelCtrl.Open(panelframe.OpenRequest{Kind: kind, Title: title, Icon: icon, Background: true, Scope: scope})
		},
		SendSessionMessage: func(v *state.SessionView, text string, deliver commands.Delivery) bool {
			return a.turns.SendMessageToViewWithDelivery(v, false, text, nil, nil, deliver, false)
		},
		StopSession:        a.turns.StopSession,
		ApplyComposerDraft: a.sessions.ApplyComposerDraft,
		OpenSession:        a.sessions.OpenSession,
		ResolveApproval: func(reqID string, approved, always bool) {
			dec := agent.DecisionDeny
			if approved {
				dec = agent.DecisionAllowOnce
				if always {
					dec = agent.DecisionAlwaysAllow
				}
			}
			chattools.ResolveApprovalWithHost(s, &a.chat.tools, reqID, dec)
		},
	})
	a.panels.frame.OpenBrowserOmnibox = a.web.OpenBrowserOmnibox
	a.panels.frame.OpenPreviewArtifact = a.web.OpenPreviewArtifact
}

func (a *app) openCollabPanelTab(req collab.PanelOpenRequest) (statewf.PanelTabRef, bool) {
	return a.panelCtrl.Open(panelframe.OpenRequest{
		Kind: req.Kind, Scope: req.Scope, Key: req.Key, Multiple: req.Multiple, OpenPanel: req.OpenPanel,
	})
}

func (a *app) handlePluginStateChanged(pluginID string, enabled bool) {
	if a == nil || a.RT == nil {
		return
	}
	a.RT.PostUI(func() {
		if pluginID == "plume.side-chat" {
			modelID, _ := a.collab.SideChatDefaultModel()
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

func (a *app) chatComposerPluginSlots() chatcomposer.PluginSlotsHost {
	cmds := a.actions.Commands()
	return chatcomposer.PluginSlotsHost{
		ComposerAboveSignature: func() string { return a.extUI.ComposerAboveSignature() },
		BuildComposerAbove:     func(m locales.Messages, req stateplugins.ComposerAboveReq) { a.extUI.BuildComposerAbove(m, req) },
		BuildComposerItems:     func(sessionID string) bool { return a.extUI.BuildComposerItems(sessionID) },
		HasComposerHint:        func(sessionID string) bool { return a.extUI.HasComposerHint(sessionID) },
		BuildComposerHint:      func(sessionID string) bool { return a.extUI.BuildComposerHint(sessionID) },
		HasMentionProviders:    cmds.HasMentionProviders,
		MentionRevision:        cmds.MentionRevision,
		MentionItems:           cmds.MentionItems,
		HasCommandProviders:    cmds.HasCommandProviders,
		SlashCommands:          cmds.SlashCommands,
		ExecuteSlashCommand:    cmds.ExecuteSlashCommand,
		DollarCommands:         cmds.DollarCommands,
		ExecuteDollarCommand:   cmds.ExecuteDollarCommand,
		QueueActions: func(req stateplugins.QueueActionReq, m locales.Messages) []stateplugins.QueueActionItem {
			return a.extUI.QueueActions(req, m)
		},
	}
}

func (a *app) chatTranscriptPluginSlots() chattranscript.PluginSlotsHost {
	return chattranscript.PluginSlotsHost{
		MatchToolCard:        func(req stateplugins.ToolCardReq) bool { return a.extUI.MatchToolCard(req) },
		BuildToolCard:        func(m locales.Messages, req stateplugins.ToolCardReq) { a.extUI.BuildToolCard(m, req) },
		MatchDeliveryRow:     func(req stateplugins.DeliveryRowReq) bool { return a.extUI.MatchDeliveryRow(req) },
		BuildDeliveryRow:     func(m locales.Messages, req stateplugins.DeliveryRowReq) { a.extUI.BuildDeliveryRow(m, req) },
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

func (a *app) desktopOverlaysPluginSlots() deskoverlays.PluginSlotsHost {
	return deskoverlays.PluginSlotsHost{
		PluginSnapshotVersion: func() uint64 { return a.extUI.SlotSnapshotVersion() },
		PluginPanelSpecs:      func(m locales.Messages) []stateplugins.PluginPanelSpec { return a.extUI.PanelSpecs(m) },
		EnvironmentSections: func(req stateplugins.EnvironmentSectionReq, m locales.Messages) []environment.SectionSnapshot {
			return a.extUI.EnvironmentSections(req, m)
		},
		CmdKEntries:        a.actions.MergedCmdKEntries,
		RailPages:          func(m locales.Messages) []stateplugins.RailPageSpec { return a.extUI.RailPages(m) },
		SettingsNavEntries: func(m locales.Messages) []stateplugins.SettingsNavEntry { return a.extUI.SettingsNavEntries(m) },
		NotificationItems:  a.actions.NotificationItems,
	}
}

func (a *app) desktopWindowsPluginSlots() deskwin.PluginSlotsHost {
	return deskwin.PluginSlotsHost{
		PluginPanelSpecs:           func(m locales.Messages) []stateplugins.PluginPanelSpec { return a.extUI.PanelSpecs(m) },
		HasPluginPanelKind:         func(kind string) bool { return a.extUI.HasPanelKind(kind) },
		HandlePluginGlobalShortcut: a.collab.HandlePanelShortcuts,
		BuildPluginPanelOverlays:   func(m locales.Messages) { a.extUI.BuildPanelTabOverlay(m) },
		BuildSessionToolbar:        func(sessionID string) bool { return a.extUI.BuildSessionToolbar(sessionID) },
		ExecutePluginSlashCommand:  a.actions.Commands().ExecuteSlashCommand,
	}
}

func (a *app) sidebarRailPluginSlots() sidebarrail.PluginSlotsHost {
	return sidebarrail.PluginSlotsHost{
		RailPages:            func(m locales.Messages) []stateplugins.RailPageSpec { return a.extUI.RailPages(m) },
		HasRailPageSidebar:   func(pageID string) bool { return a.extUI.HasRailPageSidebar(pageID) },
		BuildRailPageSidebar: func(m locales.Messages, req stateplugins.PageSidebarReq) { a.extUI.BuildRailPageSidebar(m, req) },
		SidebarBadges: func(req stateplugins.SidebarSessionReq, m locales.Messages) []stateplugins.SidebarBadge {
			return a.extUI.SessionBadges(req, m)
		},
		InterceptSidebarClick:    func(sessionID string, mods ui.Modifiers) bool { return a.extUI.InterceptSessionClick(sessionID, mods) },
		RailMeters:               func() []stateplugins.RailMeterItem { return a.extUI.RailMeters() },
		BuildFooterPluginButtons: func(keyPrefix string) { a.extUI.BuildFooterPluginButtons(keyPrefix) },
	}
}

func (a *app) panelFramePluginSlots() panelframe.PluginSlotsHost {
	return panelframe.PluginSlotsHost{
		PluginPanelSpecs:     func(m locales.Messages) []stateplugins.PluginPanelSpec { return a.extUI.PanelSpecs(m) },
		HasPluginPanelKind:   func(kind string) bool { return a.extUI.HasPanelKind(kind) },
		BuildPluginPanelBody: func(m locales.Messages, req stateplugins.PanelBodyReq) { a.extUI.BuildPanelBody(m, req) },
		PanelTabMeta:         a.panelTabMeta,
		InterceptClosePanelTab: func(tabID int, kind string, confirmClose func()) bool {
			return a.extUI.InterceptClosePanelTab(tabID, kind, confirmClose)
		},
		BuildPluginPanelOverlays: func(m locales.Messages) { a.extUI.BuildPanelTabOverlay(m) },
		PanelConsumesEscape:      func(tabID int, kind string) bool { return a.extUI.PanelConsumesEscape(tabID, kind) },
		CleanupPanelTab: func(tabID int, kind string) {
			if kind == prefs.CanonicalPanelKindSubagents {
				turnhost.CleanupSubagentPanelTab(&a.App, a.panelCtrl, a.panels.subagentTabs, tabID)
			}
			if a.web != nil {
				a.web.CleanupPanelTab(tabID, kind)
			}
			if a.extUI != nil {
				a.extUI.CleanupPanelTab(tabID, kind)
			}
		},
		CleanupDocumentViewer: func(viewerID string) { a.extUI.CleanupDocumentViewer(viewerID) },
		OpenTerminal: func(req stateplugins.TerminalOpenReq, onFallback func(), onError func(error)) bool {
			return a.extUI.OpenTerminal(req, onFallback, onError)
		},
		HasRailPage: func(pageID string) bool { return a.extUI.HasRailPage(pageID) },
	}
}

func (a *app) settingsDialogPluginSlots() *setdialog.PluginSlotsHost {
	return &setdialog.PluginSlotsHost{
		Catalog:                a.actions.PluginCatalog,
		SetEnabled:             a.actions.SetPluginEnabled,
		IsEnabled:              a.actions.IsPluginEnabled,
		HasSettings:            func(pluginID string) bool { return a.extUI != nil && a.extUI.HasPluginSettings(pluginID) },
		HasChildOverlay:        func(pluginID string) bool { return a.extUI.HasSettingsChildOverlay(pluginID) },
		BuildSettings:          func(pluginID string, _ locales.Messages) { a.extUI.BuildPluginSettingsBody(pluginID) },
		BuildGeneralSettings:   func(_ locales.Messages) { a.extUI.BuildGeneralSettingsRows() },
		RefreshGeneralSettings: func() { a.extUI.RefreshGeneralSettings() },
		SettingsNavEntries:     func(m locales.Messages) []stateplugins.SettingsNavEntry { return a.extUI.SettingsNavEntries(m) },
	}
}
