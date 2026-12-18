// wire_domains.go 在壳层装配设置、面板与侧栏三大垂直业务域的局部 Host 结构体，彻底取代全局 state.Bus。
package shell

import (
	"time"

	"github.com/egoist/mygo/plugins/terminal"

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
	panelterminal "plume/internal/app/panel/terminal"
	setappearance "plume/internal/app/settings/appearance"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarrail "plume/internal/app/sidebar/rail"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func (a *app) wireSettingsHosts() {
	s := &a.App
	syncModelEffort := s.SyncSessionModelAndEffortOnSwitch
	a.settings.providers = setproviders.Host{
		EffectiveProjectImageModel:        func(cwd string) string { return sidebarproj.EffectiveProjectConfigFor(s, cwd).Effective.ImageModel },
		NotifyPopoutWindows:               func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
		SetGateway:                        bind1H(s, &a.settings.providers, setproviders.SetGateway),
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
	a.appearanceHost = appearancehost.Host{
		NotifyPopoutWindows: func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
		ResolvedDarkTarget:  bind0R(s, appearancehost.ResolvedDarkTarget),
		SetThemeSource:      bind1H(s, &a.appearanceHost, appearancehost.SetThemeSource),
	}
	a.settings.appearance = setappearance.Host{
		ActiveSkinOverride:   bind0R(s, appearancehost.ActiveSkinOverride),
		ActiveStudioSkinInfo: func(m locales.Messages) (string, string, bool) { return appearancehost.ActiveSkinDisplayInfo(s, m) },
		ApplySkinStudioID: func(id *string) bool {
			return appearancehost.ApplyOrClearSkinID(s, &a.appearanceHost, id)
		},
		NotifyPopoutWindows:        func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
		ResolvedDarkTarget:         bind0R(s, appearancehost.ResolvedDarkTarget),
		SetFontSmoothingPreference: bind2(s, appearancehost.SetFontSmoothingPreference),
		SetThemeSource:             bind1H(s, &a.appearanceHost, appearancehost.SetThemeSource),
		SetWindowVibrancy:          bind1(s, appearancehost.SetWindowVibrancy),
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
		HasPluginModalOpen:           func() bool { return a.extUI != nil && a.extUI.HasNativeModalOpen() },
		InvalidateAutocompleteCaches: bind0(s, chatcomposer.InvalidateAutocompleteCaches),
		IsOpenAtLogin:                bind0R(s, deskupdater.IsOpenAtLogin),
		MemorySummarizeDisabledReason: func() string {
			turnhost.ResolveMemorySummarizeCapability(s, &a.turnHost, "")
			return s.AgentRuntime.MemoryPreview.SummarizeDisabledReason()
		},
		NotifyPopoutWindows:   func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
		OpenFilePreviewAtLine: func(p string, line int) { panelpreview.OpenFilePreviewAtLine(s, &a.panels.preview, p, line) },
		OpenOnboarding: func() {
			deskonboarding.Open(&a.desktop.onboarding, &a.onboarding, time.Now())
			if a.screenHost != nil {
				a.screenHost.SetShortcutsSuspended(true)
			}
		},
		OpenSession:                 a.sessions.OpenSession,
		OpenSessionDeleteConfirm:    func(sum session.Summary) { sidebarsess.OpenSessionDeleteConfirm(s, &a.sidebar.sessions, sum) },
		RefreshPendingHooks:         bind1(s, turnhost.RefreshPendingHooksForWorkspace),
		RequestPermissionModeChange: func(mode agent.PermissionMode) { chattools.RequestPermissionModeChange(s, &a.chat.tools, mode) },
		SetSessionArchived:          func(id string, archived bool) { sidebarsess.SetSessionArchived(s, &a.sidebar.sessions, id, archived) },
		SetSideChatDefaultModel:     a.collab.SetSideChatDefaultModel,
		SetSplitViewEnabled: func(on bool) {
			if a.stage != nil {
				a.stage.SetEnabled(on)
			}
		},
		SideChatDefaultModel:              a.collab.SideChatDefaultModel,
		SyncSessionModelAndEffortOnSwitch: syncModelEffort,
		ToggleCmdK:                        bind0(s, deskoverlays.ToggleCmdK),
		ToggleOpenAtLogin:                 bind1(s, deskupdater.ToggleOpenAtLogin),
	}
}

func (a *app) wirePanelHosts() {
	s := &a.App
	s.Host.HasActiveTerminals = func() bool { return panelterminal.HasAnyLiveTerminal(&a.panels.terminal) }
	notifyPopout := func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) }
	editorTheme, replyMdTheme := bind2R(s, chatmd.PlumeEditorTheme), bind1R(s, chatmd.PreviewMarkdownTheme)
	docMdTheme := bind1R(s, chatmd.DocumentMarkdownTheme)
	openPreview := func(path string) { panelpreview.OpenFilePreview(s, &a.panels.preview, path) }
	openPreviewLine := func(path string, line int) { panelpreview.OpenFilePreviewAtLine(s, &a.panels.preview, path, line) }
	docMdOpts := bind4H(s, &a.chat.markdown, chatmd.ConfigureDocumentMarkdownOptions)

	a.panels.files = panelfiles.Host{
		CurrentScope:         bind0R(s, sidebarproj.CurrentScope),
		PromoteChatWorkspace: func(sid, dir string) { sidebarproj.PromoteChatWorkspace(s, &a.sidebar.projects, sid, dir) },
		RefreshGitStatusFor:  bind2(s, sidebarproj.RefreshGitStatusFor),
		NotifyPopoutWindows:  notifyPopout,
	}
	a.panels.preview = panelpreview.Host{
		ConfigureDocumentMarkdownOptions: docMdOpts,
		OpenURL:                          a.actions.OpenURL,
		PlumeEditorTheme:                 editorTheme,
		ReplyMarkdownTheme:               replyMdTheme,
		RequestDeliveryUndo:              func(sid, cwd, tk, sp string, ids []string) { turnhost.RequestDeliveryUndo(s, sid, cwd, tk, sp, ids) },
		NotifyPopoutWindows:              notifyPopout,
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
		AppendComposerPrompt:        a.sessions.AppendComposerPrompt,
		CreateAndSwitchGitBranch:    func(cwd, target string) { sidebarproj.CreateAndSwitchGitBranch(s, &a.sidebar.projects, cwd, target) },
		CreateTurnModel:             bind1R(s, setproviders.CreateTurnModel),
		LoadBranchesFor:             func(cwd string) { sidebarproj.LoadBranchesFor(s, &a.sidebar.projects, cwd) },
		PlumeEditorTheme:            editorTheme,
		RefreshGitStatusFor:         bind2(s, sidebarproj.RefreshGitStatusFor),
		ResolveComposerModelPricing: bind1HR(s, &a.settings.providers, setproviders.ResolveComposerModelPricing),
		RunOneshotText:              a.turns.RunOneshotText,
		SendDiffCommentsToAgent: func(sessionID, prompt string, fromPopout bool) {
			if fromPopout && s.Host.FocusMainWindow != nil {
				s.Host.FocusMainWindow()
			}
			_ = a.turns.SendDiffCommentsToSession(sessionID, prompt)
		},
		SwitchGitBranch:     func(cwd, target string) { sidebarproj.SwitchGitBranch(s, &a.sidebar.projects, cwd, target) },
		NotifyPopoutWindows: notifyPopout,
	}
	a.panels.plan = panelplan.Host{
		ConfigureDocumentMarkdownOptions: docMdOpts,
		DocumentMarkdownTheme:            docMdTheme,
		PlumeEditorTheme:                 editorTheme,
		ReplyMarkdownTheme:               replyMdTheme,
		NotifyPopoutWindows:              notifyPopout,
	}
	a.wirePlanPanelCallbacks(&a.panels.plan, openPreview)
	a.panels.terminal = panelterminal.Host{
		NewTerminal:           terminal.New,
		FocusPreviewPanel:     func() { panelpreview.FocusPreviewPanel(s, &a.panels.preview) },
		HasBlockingNavModal:   bind2HR(s, &a.desktop.bridge, deskbridge.HasBlockingNavModal),
		OpenFilePreviewAtLine: openPreviewLine,
		OpenURL:               a.actions.OpenURL,
		ToggleSidebarClean:    bind0(s, deskbridge.ToggleSidebarClean),
		NotifyPopoutWindows:   notifyPopout,
		RunInTerminal: func(req stateplugins.TerminalRunReq, onFallback func(), onError func(error)) bool {
			if a.extUI == nil {
				return false
			}
			return a.extUI.RunInTerminal(req, onFallback, onError)
		},
	}
	a.panels.frame = panelframe.Host{
		Files: &a.panels.files, Git: &a.panels.git, Plan: &a.panels.plan, Preview: &a.panels.preview, Terminal: &a.panels.terminal,
		PluginSlotsHost: a.panelFramePluginSlots(),
		ClosePopoutWindowByTabID: func(tabID int, disposeTab bool) {
			deskwin.ClosePanelWindowByTabID(s, &a.desktop.windows, tabID, disposeTab)
		},
		FocusPopoutWindowByTabID: func(tabID int) bool { return deskwin.FocusPanelWindowByTabID(&a.desktop.windows, tabID) },
		PopoutPanelTab:           func(id int) { deskwin.PopoutPanelTab(s, &a.desktop.windows, id) },
		OnPopoutSessionAdopted:   func(oldSID, newSID string) { deskwin.UpdatePopoutSessionOwner(&a.desktop.windows, oldSID, newSID) },
		SyncStageGeometry:        a.syncStageGeometryForCurrentSession,
		OnPanelTabMountSeq:       a.onPanelTabMountSeq,
		UpdateExtraLeafOwner:     func(state.PanelTabKind, int, statewf.PanelOwnerKey) {},
		SessionTitleByID:         a.sessions.SessionTitleByID, StopSession: a.turns.StopSession,
		OpenURL: a.actions.OpenURL, OpenFilePreview: openPreview,
		OpenPlanPanel: func(sid, reqID, title, filePath, md string) {
			turnhost.OpenPlanPanel(s, a.panelCtrl, &a.panels.plan, sid, reqID, title, filePath, md)
		},
		OpenImagesLightbox: func(imgs []llm.Content, idx int) { deskoverlays.OpenContentImagesLightbox(s, imgs, idx) },
		OpenPluginMarket: func() {
			s.OpenPluginMarket()
			s.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
		},
		OpenRailPage:            a.actions.OpenRailPage,
		CollectStartPanePlugins: a.actions.CollectStartPanePlugins,
		OpenPullRequest:         a.actions.OpenDevicePullRequestSlot,
		OpenSubagentTask:        a.collab.OpenSubagentTask,
		OpenSideChatSession:     a.collab.OpenSideChatSession,
		OpenSession:             a.sessions.OpenSession,
		OpenPluginSlot:          a.actions.OpenPluginSlot,
		HasModalBackdropOpen:    func() bool { return deskbridge.HasModalBackdropOpen(s, &a.desktop.bridge) },
		AttachFilePaths:         a.sessions.AttachFilePathsFor,
	}
	a.panelCtrl = panelframe.NewController(s, &a.panels.frame)
}

func (a *app) wireSidebarHosts() {
	s := &a.App
	syncOpenPanels := a.turns.MakeSyncOpenPanelsWithBarrier(a.panelCtrl.SyncOpenPanelsWorkspace, a.sessions.NotifyBranchWorkspaceMutated)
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
		OnSessionArchivedOrDeleted:   a.sessions.OnSessionArchivedOrDeleted,
		PublishSessionLifecycle:      a.sessions.PublishSidebarSessionLifecycle,
		SidebarMenuItems: func(req stateplugins.SidebarSessionReq, m locales.Messages) []stateplugins.SidebarMenuItem {
			return a.extUI.SessionMenuItems(req, m)
		},
		OpenSessionWindow: func(sid string) { deskwin.OpenSessionWindow(s, &a.desktop.windows, sid) },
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
		PrepareDeleteWarning:     a.actions.PrepareDeleteWarning,
	}
	a.sidebar.projects = sidebarproj.Host{
		Sessions: &a.sidebar.sessions,
		BuildSessionTreeNodes: func(kp, pid string, nodes []state.SessionTreeNode, roots []string, drag bool, now time.Time) {
			sidebarrail.BuildSessionTreeNodes(s, &a.sidebar.rail, kp, pid, nodes, roots, drag, now)
		},
		Worktree: a.worktreeCoord,
		BuildWorktreeComposerBar: func(sid, paneID, windowID string) {
			if a.extUI != nil {
				a.extUI.BuildComposerChips(sid, paneID, windowID)
			}
		},
		SessionHasWorktree:           a.worktreeCoord.HasActiveWorktree,
		WorktreePickForProject:       a.worktreeCoord.PickForProject,
		SetWorktreePickForProject:    a.worktreeCoord.SetPickForProject,
		IsPluginEnabled:              a.actions.IsPluginEnabled,
		DiscardDraft:                 a.sessions.DiscardDraft,
		InvalidateAutocompleteCaches: bind0(s, chatcomposer.InvalidateAutocompleteCaches),
		NotifyPopoutWindows:          func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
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
		OnWorkspaceMutated:                a.sessions.NotifyWorkspaceMutated,
	}
	a.sidebar.rail = sidebarrail.Host{
		Projects:                      &a.sidebar.projects,
		Sessions:                      &a.sidebar.sessions,
		PluginSlotsHost:               a.sidebarRailPluginSlots(),
		HasModalBackdropOpen:          func() bool { return deskbridge.HasModalBackdropOpen(s, &a.desktop.bridge) },
		IsSessionHighlightedInSidebar: bind1R(s, deskwin.IsSessionHighlightedInSidebar),
		OpenPluginSettings:            bind1H(s, &a.settings.dialog, setdialog.OpenPluginSettings),
		OpenSession:                   a.sessions.OpenSession,
		Worktree:                      a.worktreeCoord,
		SessionWorktreeMark:           a.worktreeCoord.SessionMark,
		StepHistory:                   a.sessions.StepHistory,
		ToggleCmdK:                    bind0(s, deskoverlays.ToggleCmdK),
		ToggleSidebarClean:            bind0(s, deskbridge.ToggleSidebarClean),
		UnreadNotificationCount:       func() int { return deskoverlays.UnreadNotificationCount(s, &a.desktop.overlays) },
	}
	a.sessions.SidebarProj = &a.sidebar.projects
	a.sessions.SidebarSess = &a.sidebar.sessions
	a.turns.SidebarSess = &a.sidebar.sessions
}

func (a *app) wirePlanPanelCallbacks(h *panelplan.Host, openPreview func(string)) {
	s, carryOn := &a.App, func(sid, p string) {
		if a.turns != nil {
			a.turns.CarryOnSession(sid, p)
		}
	}
	h.OnOpenFile = func(path string) { openPreview(panelplan.ResolveFilePath(s, h, path)) }
	h.OnRetryStep = func(id string) {
		turnhost.TriggerPlanStepAction(s, panelplan.ResolveSessionID(s, h), id, false, carryOn)
	}
	h.OnSkipStep = func(id string) {
		turnhost.TriggerPlanStepAction(s, panelplan.ResolveSessionID(s, h), id, true, carryOn)
	}
	h.OnKeepPlanning = func() { turnhost.TriggerPlanDecision(s, &a.turnHost, panelplan.ResolveSessionID(s, h), false) }
	h.OnApprovePlan = func() { turnhost.TriggerPlanDecision(s, &a.turnHost, panelplan.ResolveSessionID(s, h), true) }
	h.OnOpenTask = a.collab.OpenSubagentTask
	h.OnOpenSubagent = func(id string) { a.collab.OpenSubagentTask(panelplan.ResolveSessionID(s, h), id) }
}
