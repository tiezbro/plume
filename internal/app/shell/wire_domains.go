// wire_domains.go 在壳层装配各垂直业务域的局部 Host 结构体，彻底取代全局 state.Bus。
package shell

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	chatmd "plume/internal/app/chat/markdown"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chattools "plume/internal/app/chat/tools"
	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	deskonboarding "plume/internal/app/desktop/onboarding"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelplan "plume/internal/app/panel/plan"
	panelpreview "plume/internal/app/panel/preview"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	panelterminal "plume/internal/app/panel/terminal"
	setappearance "plume/internal/app/settings/appearance"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarrail "plume/internal/app/sidebar/rail"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/extproviders"
)

func (a *app) wireSettingsHosts() {
	s := &a.App
	syncModelEffort := s.SyncSessionModelAndEffortOnSwitch
	a.settings.providers = setproviders.Host{
		EffectiveProjectImageModel:        func(cwd string) string { return sidebarproj.EffectiveProjectConfigFor(s, cwd).Effective.ImageModel },
		NotifyPopoutWindows:               bind0(s, deskwin.NotifyPopoutWindows),
		SetGateway:                        a.setGateway,
		SyncSessionModelAndEffortOnSwitch: syncModelEffort,
		ExternalEngines: &setproviders.ExternalEngineSource{
			CatalogVersion: func() uint64 { return 0 },
			RegistryGen:    func() uint64 { return 0 },
			Snapshot:       func() ([]setproviders.ExternalEngineModel, bool) { return nil, false },
			WarmupAll:      func() {},
		},
	}
	a.settings.models = setmodels.Host{
		ToggleModelStar: bind1(s, chatmodelmenu.ToggleModelStar),
		Providers:       &a.settings.providers,
	}
	a.settings.appearance = setappearance.Host{
		ActiveSkinOverride: bind0R(s, panelskinstudio.ActiveSkinOverride),
		ActiveStudioSkinInfo: func(m locales.Messages) (string, string, bool) {
			skin, ok := panelskinstudio.ActiveStudioSkin(s)
			if !ok {
				return "", "", false
			}
			return panelskinstudio.SkinStudioDisplayName(m, skin), skin.Base, true
		},
		ApplySkinStudioID:          func(id *string) bool { return panelskinstudio.ApplySkinStudioID(s, &a.panels.skinstudio, id) },
		NotifyPopoutWindows:        bind0(s, deskwin.NotifyPopoutWindows),
		OpenSkinStudio:             func() { panelskinstudio.OpenSkinStudio(s, &a.panels.skinstudio) },
		ResolvedDarkTarget:         a.resolvedDarkTarget,
		SetFontSmoothingPreference: a.setFontSmoothingPreference,
		SetThemeSource:             a.setThemeSource,
		SetWindowVibrancy:          a.setWindowVibrancy,
	}
	a.settings.storage = setstorage.Host{
		AppVersionString:          bind0R(s, deskupdater.AppVersionString),
		CancelPendingUpdate:       bind0(s, deskupdater.CancelPendingUpdate),
		CheckForUpdates:           bind1(s, deskupdater.CheckForUpdates),
		CleanupDeletedSessions:    func(ids []string) { a.sessions.CleanupDeletedSessions(ids, nil) },
		ExportAllSQLite:           a.sessions.ExportAllSQLite,
		ForgetSessionScratchAsync: bindVar1(s, sessionops.ForgetSessionScratchAsync),
		GarbageCollectMediaAsync:  bind0(s, deskmedia.GarbageCollectMediaAsync),
		InstallPendingUpdate:      bind0(s, deskupdater.InstallPendingUpdate),
		LocalizedUpdateNotes:      deskupdater.SelectLocalizedNotes,
		PausePendingUpdate:        bind0(s, deskupdater.PausePendingUpdate),
		RelaunchForUpdate:         bind0(s, deskupdater.RelaunchForUpdate),
		ReloadSessions:            a.sessions.ReloadSessions,
		ResumePendingUpdate:       bind0(s, deskupdater.ResumePendingUpdate),
		SetUpdateChannel:          bind1(s, deskupdater.SetUpdateChannel),
		UpdateProgressRatio:       bind0R(s, deskupdater.UpdateProgressRatio),
	}
	a.settings.dialog = setdialog.Host{
		Appearance:                   &a.settings.appearance,
		Models:                       &a.settings.models,
		Providers:                    &a.settings.providers,
		Storage:                      &a.settings.storage,
		Plugins:                      a.settingsDialogPluginSlots(),
		ChangeLocale:                 bind1(s, deskbridge.ChangeLocale),
		CurrentChosenLocale:          bind0R(s, deskbridge.CurrentChosenLocale),
		HasBlockingNavModal:          bind2HR(s, &a.desktop.bridge, deskbridge.HasBlockingNavModal),
		HasSkinStudioDialog:          bind0R(s, panelskinstudio.HasSkinStudioDialog),
		InvalidateAutocompleteCaches: bind0(s, chatcomposer.InvalidateAutocompleteCaches),
		IsOpenAtLogin:                bind0R(s, deskupdater.IsOpenAtLogin),
		MemorySummarizeDisabledReason: func() string {
			turnhost.ResolveMemorySummarizeCapability(s, &a.turnHost, "")
			return s.AgentRuntime.MemoryPreview.SummarizeDisabledReason()
		},
		NotifyPopoutWindows:   bind0(s, deskwin.NotifyPopoutWindows),
		OpenFilePreviewAtLine: func(p string, line int) { panelpreview.OpenFilePreviewAtLine(s, &a.panels.preview, p, line) },
		OpenHookRunsModal:     bind1(s, turnhost.OpenHookRunsModal),
		OpenOnboarding: func() {
			deskonboarding.Open(s, &a.onboarding, time.Now())
			if a.screenHost != nil {
				a.screenHost.SetShortcutsSuspended(true)
			}
		},
		OpenSession:                 a.sessions.OpenSession,
		OpenSessionDeleteConfirm:    func(sum session.Summary) { sidebarsess.OpenSessionDeleteConfirm(s, &a.sidebar.sessions, sum) },
		RefreshPendingHooks:         bind1(s, turnhost.RefreshPendingHooksForWorkspace),
		RequestPermissionModeChange: func(mode agent.PermissionMode) { chattools.RequestPermissionModeChange(s, &a.chat.tools, mode) },
		SetSessionArchived:          func(id string, archived bool) { sidebarsess.SetSessionArchived(s, &a.sidebar.sessions, id, archived) },
		SetSideChatDefaultModel:     a.setSideChatDefaultModel,
		SetSplitViewEnabled: func(on bool) {
			if a.stage != nil {
				a.stage.SetEnabled(on)
			}
		},
		SideChatDefaultModel:              a.sideChatDefaultModel,
		SyncSessionModelAndEffortOnSwitch: syncModelEffort,
		ToggleCmdK:                        bind0(s, deskoverlays.ToggleCmdK),
		ToggleOpenAtLogin:                 bind1(s, deskupdater.ToggleOpenAtLogin),
	}
}

func (a *app) wirePanelHosts() {
	s := &a.App
	syncPanelPersist := func() { deskwin.SyncCurrentSessionPanelPersistenceWithHost(s, &a.desktop.windows) }
	notifyPopout := bind0(s, deskwin.NotifyPopoutWindows)
	windowSyncer := &shellPanelWindowSyncer{a: a}
	editorTheme, replyMdTheme := bind2R(s, chatmd.PlumeEditorTheme), bind1R(s, chatmd.ReplyMarkdownTheme)
	docMdTheme := bind1R(s, chatmd.DocumentMarkdownTheme)
	closePanelWin := bind2H(s, &a.desktop.windows, deskwin.ClosePanelWindow)
	forceCloseTab := func(id int) { panelframe.ForceClosePanelTab(s, &a.panels.frame, id) }
	openPreview := func(path string) { panelpreview.OpenFilePreview(s, &a.panels.preview, path) }
	openPreviewLine := func(path string, line int) { panelpreview.OpenFilePreviewAtLine(s, &a.panels.preview, path, line) }
	docMdOpts := bind4H(s, &a.chat.markdown, chatmd.ConfigureDocumentMarkdownOptions)

	a.panels.files = panelfiles.Host{
		ClosePanelWindow:     closePanelWin,
		CurrentScope:         bind0R(s, sidebarproj.CurrentScope),
		ForceClosePanelTab:   forceCloseTab,
		OpenFilePreview:      openPreview,
		PreviewRelPath:       bind1R(s, panelpreview.PreviewRelPath),
		PromoteChatWorkspace: func(sid, dir string) { sidebarproj.PromoteChatWorkspace(s, &a.sidebar.projects, sid, dir) },
		RefreshGitStatusFor:  bind2(s, sidebarproj.RefreshGitStatusFor),
		StartTerminal:        func(tab *state.PanelTab) { panelterminal.StartTerminal(s, &a.panels.terminal, tab) },
		WindowSyncer:         windowSyncer,
	}
	a.panels.preview = panelpreview.Host{
		BuildPreviewFileTree: func(kp string, st *state.FilesPanelState, openPath string, onPick func(string)) {
			panelfiles.BuildPreviewFileTree(s, &a.panels.files, kp, st, openPath, onPick)
		},
		ConfigureDocumentMarkdownOptions: docMdOpts,
		OpenFilesPanel:                   func() { panelfiles.OpenFilesPanel(s, &a.panels.files) },
		OpenURL:                          a.openURL,
		PlumeEditorTheme:                 editorTheme,
		PreparePreviewFileTree:           bind4H(s, &a.panels.files, panelfiles.PreparePreviewFileTree),
		ReplyMarkdownTheme:               replyMdTheme,
		RequestDeliveryUndo:              func(sid, cwd, tk, sp string, ids []string) { turnhost.RequestDeliveryUndo(s, sid, cwd, tk, sp, ids) },
		WindowSyncer:                     windowSyncer,
		MatchDocumentViewer: func(req stateplugins.DocumentViewerReq) bool {
			return a.extUI != nil && a.extUI.MatchDocumentViewer(req)
		},
		BuildDocumentViewer: func(req stateplugins.DocumentViewerReq) bool {
			return a.extUI != nil && a.extUI.BuildDocumentViewer(req)
		},
		CleanupDocumentViewer: func(viewerID string) {
			if a.extUI != nil {
				a.extUI.CleanupDocumentViewer(viewerID)
			}
		},
	}
	a.panels.git = panelgit.Host{
		AppendComposerPrompt: a.sessions.AppendComposerPrompt,
		CreateAndSwitchGitBranch: func(cwd, target string) {
			sidebarproj.CreateAndSwitchGitBranch(s, &a.sidebar.projects, cwd, target)
		},
		CreateTurnModel:             bind1R(s, setproviders.CreateTurnModel),
		LoadBranchesFor:             func(cwd string) { sidebarproj.LoadBranchesFor(s, &a.sidebar.projects, cwd) },
		OpenFilePreview:             openPreview,
		PlumeEditorTheme:            editorTheme,
		RefreshGitStatusFor:         bind2(s, sidebarproj.RefreshGitStatusFor),
		ResolveComposerModelPricing: a.resolveComposerModelPricing,
		RunOneshotText:              a.runOneshotText,
		SendDiffCommentsToAgent:     a.sendDiffCommentsToSession,
		SwitchGitBranch: func(cwd, target string) {
			sidebarproj.SwitchGitBranch(s, &a.sidebar.projects, cwd, target)
		},
		WindowSyncer: windowSyncer,
	}
	a.panels.plan = panelplan.Host{
		ConfigureDocumentMarkdownOptions: docMdOpts,
		DocumentMarkdownTheme:            docMdTheme,
		PlumeEditorTheme:                 editorTheme,
		ReplyMarkdownTheme:               replyMdTheme,
		WindowSyncer:                     windowSyncer,
	}
	a.wirePlanPanelCallbacks(&a.panels.plan, openPreview)
	a.panels.terminal = panelterminal.Host{
		ClosePanelWindow:      closePanelWin,
		FocusPreviewPanel:     func() { panelpreview.FocusPreviewPanel(s, &a.panels.preview) },
		ForceClosePanelTab:    forceCloseTab,
		HasBlockingNavModal:   bind2HR(s, &a.desktop.bridge, deskbridge.HasBlockingNavModal),
		NewTerminalTab:        func() *state.PanelTab { return panelframe.NewTerminalTab(s, &a.panels.frame) },
		OpenFilePreviewAtLine: openPreviewLine,
		OpenURL:               a.openURL,
		ToggleSidebarClean:    bind0(s, deskbridge.ToggleSidebarClean),
		ToggleTerminalPanel:   func() { panelframe.TogglePanelKindShortcut(s, &a.panels.frame, state.PanelTerminal) },
		WindowSyncer:          windowSyncer,
		RunInTerminal: func(req stateplugins.TerminalRunReq) (bool, error) {
			if a.extUI == nil {
				return false, nil
			}
			return a.extUI.RunInTerminal(req)
		},
	}
	a.panels.skinstudio = panelskinstudio.Host{
		AppendComposerPrompt: a.sessions.AppendComposerPrompt,
		HasModalBackdropOpen: func() bool { return deskbridge.HasModalBackdropOpen(s, &a.desktop.bridge) },
		NotifyPopoutWindows:  notifyPopout,
		ResolvedDarkTarget:   a.resolvedDarkTarget,
		SetThemeSource:       a.setThemeSource,
	}
	a.panels.frame = panelframe.Host{
		Files: &a.panels.files, Git: &a.panels.git, Plan: &a.panels.plan, Preview: &a.panels.preview, Terminal: &a.panels.terminal,
		ClosePanelWindow: closePanelWin, PopoutPanelTab: func(id int) { deskwin.PopoutPanelTab(s, &a.desktop.windows, id) },
		SessionTitleByID: a.sessions.SessionTitleByID, StopSession: a.turns.StopSession, SyncCurrentSessionPanelPersistence: syncPanelPersist,
		OpenBrowserOmnibox: a.openBrowserOmnibox,
		OpenURL:            a.openURL,
		OpenFilePreview:    openPreview,
		OpenPlanPanel:      a.openPlanPanel,
		OpenImagesLightbox: func(imgs []llm.Content, idx int) { deskoverlays.OpenContentImagesLightbox(s, imgs, idx) },
		OpenPluginMarket: func() {
			s.OpenPluginMarket()
			s.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
		},
		OpenRailPage:            a.openRailPage,
		CollectStartPanePlugins: a.collectStartPanePlugins,
		OpenPullRequest:         func(prKey string) { a.openDevicePullRequestSlot(prKey) },
		OpenSubagentTask:        a.openSubagentTask,
		OpenSideChatSession:     a.openSideChatSession,
		OpenPreviewArtifact:     a.openPreviewArtifact,
		OpenSession:             a.sessions.OpenSession,
		OpenPluginSlot:          a.openPluginSlot,
		PluginSlotsHost:         a.panelFramePluginSlots(),
	}
}

func (a *app) wireSidebarHosts() {
	s := &a.App
	syncOpenPanels := a.makeSyncOpenPanelsWithBarrier()
	syncModelEffort := s.SyncSessionModelAndEffortOnSwitch
	a.sidebar.sessions = sidebarsess.Host{
		AllDisplayProviders:          bind0R(s, setproviders.AllDisplayProviders),
		CleanupDeletedSessions:       a.sessions.CleanupDeletedSessions,
		ExportSessionMarkdown:        a.sessions.ExportSessionMarkdown,
		ExportSessionSQLite:          a.sessions.ExportSessionSQLite,
		ForgetSessionScratchAsync:    bindVar1(s, sessionops.ForgetSessionScratchAsync),
		GarbageCollectMediaAsync:     bind0(s, deskmedia.GarbageCollectMediaAsync),
		HasAnyOverlayOpen:            a.hasAnyOverlayOpen,
		HasPendingApprovalForSession: bind1R(s, chattools.HasPendingApprovalForSession),
		MoveSessionToProject:         func(sid, pid string) { sidebarproj.MoveSessionToProject(s, &a.sidebar.projects, sid, pid) },
		OnSessionArchivedOrDeleted: func(sid string, deleted, wasArchived bool) {
			if deleted {
				turnhost.OnSessionDeletedUI(s, sid)
				a.turns.SyncBarrier().ForgetSessionOnUI(sid)
			} else if !wasArchived {
				turnhost.OnSessionArchivedRuntime(s, sid)
			}
			deskwin.OnSessionArchivedOrDeleted(s, &a.desktop.windows, sid, deleted, wasArchived)
			if a.stage != nil {
				if deleted {
					a.stage.OnSessionDeleted(sid)
				} else if !wasArchived {
					a.stage.OnSessionArchived(sid, true)
				}
			}
			a.publishSessionArchiveOrDelete(sid, deleted, wasArchived)
		},
		PublishSessionLifecycle: a.publishSidebarSessionLifecycle,
		SidebarMenuItems:        a.sidebarSessionMenuItems,
		OpenSessionWindow:       func(sid string) { deskwin.OpenSessionWindow(s, &a.desktop.windows, sid) },
		OpenSplitSession: func(sid string) {
			if a.stage != nil {
				a.stage.OpenSplit(sid)
			}
		},
		OpenTracePanel:           func(sid string) { panelframe.OpenTracePanel(s, &a.panels.frame, sid) },
		ReloadSessions:           a.sessions.ReloadSessions,
		ResetActiveSession:       a.sessions.ResetActiveSession,
		SetAllProjectsCollapsed:  bind1(s, sidebarproj.SetAllProjectsCollapsed),
		SetGlobalProjectSortMode: bind1(s, sidebarproj.SetGlobalProjectSortMode),
		Worktree:                 a.worktreeCoord,
		WorktreeDeleteWarning:    a.worktreeDeleteWarning,
	}
	a.sidebar.projects = sidebarproj.Host{
		Sessions: &a.sidebar.sessions,
		BuildSessionTreeNodes: func(kp, pid string, nodes []state.SessionTreeNode, roots []string, drag bool, now time.Time) {
			sidebarrail.BuildSessionTreeNodes(s, &a.sidebar.rail, kp, pid, nodes, roots, drag, now)
		},
		Worktree: a.worktreeCoord,
		BuildWorktreeComposerBar: func(sid string) {
			a.ensureWorktreeComposerChipMounted(sid)
			if a.extUI != nil {
				a.extUI.BuildComposerChips(sid)
			}
		},
		SessionHasWorktree:           a.worktreeCoord.HasActiveWorktree,
		WorktreePickForProject:       a.worktreeCoord.PickForProject,
		SetWorktreePickForProject:    a.worktreeCoord.SetPickForProject,
		IsPluginEnabled:              a.isPluginEnabled,
		DisposeSessionView:           a.sessions.DisposeSessionView,
		InvalidateAutocompleteCaches: bind0(s, chatcomposer.InvalidateAutocompleteCaches),
		NotifyPopoutWindows:          bind0(s, deskwin.NotifyPopoutWindows),
		OpenFilesPanelFor:            func(cwd string, extra []string) { panelfiles.OpenFilesPanelFor(s, &a.panels.files, cwd, extra) },
		OpenGitPanel: func(cwd string) {
			if cwd != "" {
				panelgit.OpenGitPanelFor(s, &a.panels.git, cwd)
				return
			}
			panelgit.OpenGitPanel(s, &a.panels.git)
		},
		OpenSession:                       a.sessions.OpenSession,
		ReloadSessions:                    a.sessions.ReloadSessions,
		ShowSession:                       a.sessions.ShowSession,
		SyncOpenPanelsWorkspace:           syncOpenPanels,
		SyncSessionModelAndEffortOnSwitch: syncModelEffort,
		OnWorkspaceMutated:                func(cwd string, paths ...string) { a.notifyWorkspaceMutated(cwd, paths...) },
	}
	a.sidebar.rail = sidebarrail.Host{
		Projects:                      &a.sidebar.projects,
		Sessions:                      &a.sidebar.sessions,
		PluginSlotsHost:               a.sidebarRailPluginSlots(),
		HasModalBackdropOpen:          func() bool { return deskbridge.HasModalBackdropOpen(s, &a.desktop.bridge) },
		HasUpdateIndicator:            bind0R(s, deskupdater.HasUpdateIndicator),
		IsSessionHighlightedInSidebar: bind1R(s, deskwin.IsSessionHighlightedInSidebar),
		OpenPluginSettings:            bind1H(s, &a.settings.dialog, setdialog.OpenPluginSettings),
		OpenSession:                   a.sessions.OpenSession,
		OpenSkinStudio:                func() { panelskinstudio.OpenSkinStudio(s, &a.panels.skinstudio) },
		OpenUpdateDialog:              bind0(s, deskupdater.OpenUpdateDialog),
		Worktree:                      a.worktreeCoord,
		SessionWorktreeMark:           a.worktreeCoord.SessionMark,
		StepHistory:                   a.sessions.StepHistory,
		ToggleCmdK:                    bind0(s, deskoverlays.ToggleCmdK),
		ToggleSidebarClean:            bind0(s, deskbridge.ToggleSidebarClean),
		UnreadNotificationCount:       func() int { return deskoverlays.UnreadNotificationCount(s, &a.desktop.overlays) },
		UpdateProgressRatio:           bind0R(s, deskupdater.UpdateProgressRatio),
	}
	a.sessions.SidebarProj = &a.sidebar.projects
	a.sessions.SidebarSess = &a.sidebar.sessions
	a.turns.SidebarSess = &a.sidebar.sessions
}

func (a *app) runOneshotText(ctx context.Context, model state.ComposerModel, sessionID, cwd, systemPrompt, userPrompt string) (string, pluginapi.EngineTurnUsage, error) {
	if a == nil || a.turns == nil {
		return "", pluginapi.EngineTurnUsage{}, errors.New("turn controller unavailable")
	}
	ctx = cmp.Or(ctx, context.Background())
	var store *session.Store
	var turnAgent *agent.Kernel
	if a.RT != nil {
		store, turnAgent = a.RT.Data.Store, a.RT.Agent
	}
	var turnModel agent.Model
	var pricing *llm.ModelPricing
	if !model.EngineMeta().IsExternalEngine() {
		if !a.RT.CallUI(ctx, func() {
			turnModel = setproviders.CreateTurnModel(&a.App, model)
			pricing = a.resolveComposerModelPricing(model)
		}) {
			return "", pluginapi.EngineTurnUsage{}, cmp.Or(ctx.Err(), errors.New("ui thread unavailable"))
		}
	}
	eng := a.turns.TurnEngineFor(model, store, turnAgent, turnModel, pricing, nil)
	return eng.RunOneshotText(ctx, sessionID, cwd, model.ModelID, systemPrompt, userPrompt)
}

func (a *app) engineSlashCommands(agentID, cwd string) []commands.Entry {
	if a == nil {
		return nil
	}
	if rt := a.pluginRT.Load(); rt != nil {
		return mapEngineSlashCommands(rt.EngineSlashCommandsForCWD(agentID, cwd))
	}
	return nil
}

func (a *app) bindExternalEngineModels(pluginRT *pluginruntime.Runtime) {
	if pluginRT != nil {
		a.bindAgentRegistryModels(pluginRT.AgentRegistry(), pluginRT.CatalogVersion)
	}
}

func (a *app) bindAgentRegistryModels(reg *extproviders.AgentRegistry, catalogVersion func() uint64) {
	rt := a.RT
	if reg == nil {
		return
	}
	a.settings.providers.ExternalEngines = &setproviders.ExternalEngineSource{
		CatalogVersion: catalogVersion,
		RegistryGen:    reg.Generation,
		WarmupAll:      func() { _ = reg.AllEngineModels() },
		Snapshot: func() (out []setproviders.ExternalEngineModel, unloaded bool) {
			for _, ag := range reg.ListAgents() {
				if ag.Builtin || ag.ModelMode == pluginapi.EngineModelModeHostModels {
					continue
				}
				cached := reg.CachedModelsForAgent(ag.ID)
				unloaded = unloaded || (len(cached) == 0 && ag.Status == extproviders.AgentStatusIdle)
				for _, em := range cached {
					out = append(out, setproviders.ExternalEngineModel{
						AgentID: em.AgentID, PluginID: em.PluginID, EngineID: em.EngineID, AgentName: em.AgentName, Icon: em.Icon,
						ModelMode: em.ModelMode, Capabilities: em.Capabilities, NativeTools: em.NativeTools, Model: em.Model,
					})
				}
			}
			return out, unloaded
		},
	}
	reg.OnChanged(func(_ string) {
		rt.Dispatch(func() { setproviders.OnExternalEnginesChanged(&a.App, &a.settings.providers) })
	})
}

func (a *app) makeSyncOpenPanelsWithBarrier() func(bool) {
	s := &a.App
	lastBranch := map[string]string{}
	return func(force bool) {
		panelframe.SyncOpenPanelsWorkspace(s, &a.panels.frame, force)
		cwd := s.CurrentSessionCWD()
		if cur := s.Workspace.BranchCache[cwd].Current; cwd != "" && cur != "" {
			if prev, seen := lastBranch[cwd]; seen && prev != cur {
				a.notifyBranchWorkspaceMutated(cwd)
			}
			lastBranch[cwd] = cur
		}
		turnhost.OnWorkspaceOrSessionChanged(s, s.CurrentID, cwd)
	}
}

func (a *app) executeDeliveryUndoWithBarrier() { turnhost.ExecuteDeliveryUndo(&a.App, &a.turnHost) }
func (a *app) executeRevertWithFilesWithBarrier(undoFiles bool) {
	turnhost.ExecuteRevertWithFiles(&a.App, &a.turnHost, undoFiles, a.turns.StartTurn)
}
func (a *app) notifyWorkspaceMutated(cwd string, paths ...string) {
	if a != nil && a.turns != nil && strings.TrimSpace(cwd) != "" {
		a.turns.SyncBarrier().OnWorkspaceMutated(cwd, paths...)
	}
}
func (a *app) notifyBranchWorkspaceMutated(cwd string) { a.notifyWorkspaceMutated(cwd, ".git/HEAD") }
func (a *app) wirePlanPanelCallbacks(h *panelplan.Host, openPreview func(string)) {
	s, carryOn := &a.App, func(sid, p string) {
		if a.turns != nil {
			a.turns.CarryOnSession(sid, p)
		}
	}
	h.OnOpenFile = func(path string) { openPreview(panelplan.ResolveFilePath(s, path)) }
	h.OnRetryStep = func(id string) { turnhost.TriggerPlanStepAction(s, panelplan.ResolveSessionID(s), id, false, carryOn) }
	h.OnSkipStep = func(id string) { turnhost.TriggerPlanStepAction(s, panelplan.ResolveSessionID(s), id, true, carryOn) }
	h.OnKeepPlanning = func() { turnhost.TriggerPlanDecision(s, &a.turnHost, panelplan.ResolveSessionID(s), false) }
	h.OnApprovePlan = func() { turnhost.TriggerPlanDecision(s, &a.turnHost, panelplan.ResolveSessionID(s), true) }
	h.OnOpenTask = a.openSubagentTask
	h.OnOpenSubagent = func(id string) { a.openSubagentTask(panelplan.ResolveSessionID(s), id) }
}

func (a *app) worktreeDeleteWarning(sessionID string) (uncommitted []string, unmerged int, branch string, ok bool) {
	if a == nil {
		return nil, 0, "", false
	}
	seen := map[string]bool{}
	merge := func(files []string, count int, br string) {
		ok, branch, unmerged = true, cmp.Or(branch, strings.TrimSpace(br)), max(unmerged, count)
		for _, f := range files {
			if f != "" && !seen[f] {
				seen[f] = true
				uncommitted = append(uncommitted, f)
			}
		}
	}
	if a.worktreeCoord != nil {
		// 复用 1 秒内刚探测过的快照避免同一删除对话框打开流程重复触发 git status。
		if snap, exists := a.worktreeCoord.SnapshotOf(sessionID); exists && !snap.ProbedAt.IsZero() && time.Since(snap.ProbedAt) < time.Second {
			if snap.HasRisk {
				merge(snap.Uncommitted, snap.UnmergedCount, snap.Branch)
			}
		} else {
			baseCtx := context.Background()
			if a.RT != nil && a.RT.LifeCtx != nil {
				baseCtx = a.RT.LifeCtx
			}
			probeCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
			snap, hasRisk := a.worktreeCoord.InspectDeleteRisk(probeCtx, sessionID)
			cancel()
			if hasRisk {
				merge(snap.Uncommitted, snap.UnmergedCount, snap.Branch)
			}
		}
	}
	if a.extUI != nil {
		if note, hasNote := a.extUI.SessionDeleteNote(sessionID); hasNote {
			if len(note.Uncommitted) > 0 || note.Unmerged > 0 || strings.TrimSpace(note.Branch) != "" {
				merge(note.Uncommitted, note.Unmerged, note.Branch)
			} else if label, detail := cmp.Or(strings.TrimSpace(note.Title), strings.TrimSpace(note.PluginID)), strings.TrimSpace(note.Detail); label != "" || detail != "" {
				var items []string
				if detail != "" {
					items = []string{detail}
				}
				merge(items, 0, label)
			}
		}
	}
	return uncommitted, unmerged, branch, ok
}

// sendDiffCommentsToSession 将 Git 面板聚合的行内 Diff 评论直连投递至目标会话，不依赖 plume.worktree 启用状态。
func (a *app) sendDiffCommentsToSession(sessionID, prompt string, fromPopout bool) {
	if a == nil {
		return
	}
	text := strings.TrimSpace(prompt)
	if text == "" {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), strings.TrimSpace(a.CurrentID))
	if fromPopout && a.Host.FocusMainWindow != nil {
		a.Host.FocusMainWindow()
	}
	count := panelgit.CountDiffCommentsInPrompt(text)
	hasDraft := func(target string) bool {
		if target == "" {
			return strings.TrimSpace(a.Composer.Input) != "" || len(a.Composer.Attachments) > 0 || len(a.Composer.Quotes) > 0
		}
		return a.SnapshotSessionDraft(target).HasContent()
	}
	appendDraft := func() {
		a.sessions.ApplyComposerDraft(sid, text, true, nil)
		a.PushToast(ui.Toast{Title: locales.GitP8CommentsAppendedToast(count), Type: "info"})
	}
	if hasDraft(sid) {
		appendDraft()
		return
	}
	if sid != "" && sid != a.CurrentID {
		a.sessions.OpenSession(sid)
	}
	if hasDraft(sid) {
		appendDraft()
		return
	}
	submit := a.chat.composer.SubmitComposer
	if submit == nil && a.turns != nil {
		submit = a.turns.SubmitComposer
	}
	if submit != nil && (sid == "" || sid == a.CurrentID) {
		submit(text, false, func(next string) {
			a.Composer.Input, a.Composer.PendingDraft, a.Composer.PendingDraftSet = next, next, true
		})
		a.PushToast(ui.Toast{Title: locales.GitP8CommentsSentToast(count), Type: "success"})
		return
	}
	appendDraft()
}

func (a *app) handleCollabOpenPanelAction(pluginID, panelTarget string, payload, res map[string]any) (bool, error) {
	if a == nil {
		return false, nil
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, _ := payload[k].(string); strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if a.handleCollabSubsessionOpenPanelAction(pluginID, panelTarget, payload, res) {
		return true, nil
	}
	if strings.EqualFold(panelTarget, "settings") {
		if strings.EqualFold(strField("section"), "worktree") {
			a.OpenSettings(state.SecWorktree)
			a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			res["panel"], res["section"] = "settings", string(state.SecWorktree)
			return true, nil
		}
		if pid := strings.TrimSpace(pluginID); pid != "" {
			setdialog.OpenPluginSettings(&a.App, &a.settings.dialog, pid)
			a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			res["panel"], res["pluginId"] = "settings", pid
			return true, nil
		}
	}
	pageID := cmp.Or(strings.TrimSpace(panelTarget), strField("pageId"))
	if pageID == "" {
		return false, nil
	}
	extKey := pageID
	if pid := strings.TrimSpace(pluginID); pid != "" && !strings.HasPrefix(pageID, "ext:") {
		extKey = "ext:" + pid + ":" + pageID
	}
	var openKey string
	if a.extUI != nil {
		if a.extUI.HasRailPage(extKey) {
			openKey = extKey
		} else if a.extUI.HasRailPage(pageID) {
			openKey = pageID
		}
	}
	if openKey == "" && strings.EqualFold(strField("slotKind"), string(pluginapi.UISlotPage)) {
		openKey = extKey
	}
	if openKey == "" {
		return false, nil
	}
	a.CloseSettings()
	mainWin := a.MainWindow()
	mainWin.CmdK.Open, mainWin.NotifyOpen = false, false
	mainWin.CloseTransientPopovers()
	a.openRailPage(openKey)
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays, kit.DomainPlugins)
	res["panel"], res["page"] = openKey, openKey
	return true, nil
}
