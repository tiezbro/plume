// wire.go 在壳层装配全部垂直业务域的显式 Host 结构体、OverlayBuilders 与 turnhost.Host。
package shell

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	chatfilelink "plume/internal/app/chat/filelink"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskannotate "plume/internal/app/desktop/annotate"
	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	deskonboarding "plume/internal/app/desktop/onboarding"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskstage "plume/internal/app/desktop/stage"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/pluginops/actions"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarrail "plume/internal/app/sidebar/rail"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
)

func bind0(s *state.App, fn func(*state.App)) func()             { return func() { fn(s) } }
func bind0R[R any](s *state.App, fn func(*state.App) R) func() R { return func() R { return fn(s) } }
func bind1[A any](s *state.App, fn func(*state.App, A)) func(A)  { return func(x A) { fn(s, x) } }
func bind1R[A, R any](s *state.App, fn func(*state.App, A) R) func(A) R {
	return func(x A) R { return fn(s, x) }
}
func bind0H[H any](s *state.App, h *H, fn func(*state.App, *H)) func() { return func() { fn(s, h) } }
func bind0HR[H, R any](s *state.App, h *H, fn func(*state.App, *H) R) func() R {
	return func() R { return fn(s, h) }
}
func bind1H[H, A any](s *state.App, h *H, fn func(*state.App, *H, A)) func(A) {
	return func(a A) { fn(s, h, a) }
}
func bind1HR[H, A, R any](s *state.App, h *H, fn func(*state.App, *H, A) R) func(A) R {
	return func(a A) R { return fn(s, h, a) }
}
func bind1HR2[H, A, R1, R2 any](s *state.App, h *H, fn func(*state.App, *H, A) (R1, R2)) func(A) (R1, R2) {
	return func(a A) (R1, R2) { return fn(s, h, a) }
}
func bind2H[H, A, B any](s *state.App, h *H, fn func(*state.App, *H, A, B)) func(A, B) {
	return func(a A, b B) { fn(s, h, a, b) }
}
func bind2HR[H, A, B, R any](s *state.App, h *H, fn func(*state.App, *H, A, B) R) func(A, B) R {
	return func(a A, b B) R { return fn(s, h, a, b) }
}
func bind3H[H, A, B, C any](s *state.App, h *H, fn func(*state.App, *H, A, B, C)) func(A, B, C) {
	return func(a A, b B, c C) { fn(s, h, a, b, c) }
}
func bind4H[H, A, B, C, D any](s *state.App, h *H, fn func(*state.App, *H, A, B, C, D)) func(A, B, C, D) {
	return func(a A, b B, c C, d D) { fn(s, h, a, b, c, d) }
}
func bind2[A, B any](s *state.App, fn func(*state.App, A, B)) func(A, B) {
	return func(x A, y B) { fn(s, x, y) }
}
func bind2R[A, B, R any](s *state.App, fn func(*state.App, A, B) R) func(A, B) R {
	return func(x A, y B) R { return fn(s, x, y) }
}
func bind2R2[A, B, R1, R2 any](s *state.App, fn func(*state.App, A, B) (R1, R2)) func(A, B) (R1, R2) {
	return func(x A, y B) (R1, R2) { return fn(s, x, y) }
}
func bind3[A, B, C any](s *state.App, fn func(*state.App, A, B, C)) func(A, B, C) {
	return func(x A, y B, z C) { fn(s, x, y, z) }
}
func bind4[A, B, C, D any](s *state.App, fn func(*state.App, A, B, C, D)) func(A, B, C, D) {
	return func(x A, y B, z C, w D) { fn(s, x, y, z, w) }
}
func bindVar1[A any](s *state.App, fn func(*state.App, ...A)) func(...A) {
	return func(xs ...A) { fn(s, xs...) }
}

// wireHosts 按稳定构造顺序一次性装配插件宿主、面板控制器、五大垂直业务域与浮层构建器。
func (a *app) wireHosts() {
	s := &a.App
	a.wirePluginOpsHosts()
	s.Host.OpenURL = a.actions.OpenURL
	s.Host.PushPanelWindowToast = func(t ui.Toast) bool {
		return deskwin.PushToastToFocusedPanelWindow(s, &a.desktop.windows, t)
	}
	s.Host.IsPanelAddMenuOpen = func() bool { return a.panelCtrl != nil && a.panelCtrl.HasAddMenuOpen() }
	s.Host.ClosePanelAddMenu = func() {
		if a.panelCtrl != nil {
			a.panelCtrl.CloseAddMenu()
		}
	}
	s.Host.IsPluginFooterPopoverOpen = func() bool { return a.extUI.HasFooterPopoverOpen() }
	s.Host.ClosePluginFooterPopover = func() { a.extUI.DismissFooterPopover() }
	a.wireSettingsHosts()
	a.wirePanelHosts()
	a.wireWebHost()
	a.wireSidebarHosts()
	a.turns.BindSessionSync()
	a.wireSessionControllerCallbacks()
	s.Host.OnSessionChanged = a.onActiveSessionChanged
	s.Host.ReloadSessions = a.sessions.ReloadSessions
	a.wireDesktopHosts()
	a.wireChatHosts()
	a.wireRuntimeHosts()
	a.overlayBuilders = deskoverlays.OverlayBuilders{
		BuildSidebarDrawer:                   bind1H(s, &a.sidebar.rail, sidebarrail.BuildSidebarDrawer),
		BuildSidebarShortcutsPicker:          bind0H(s, &a.sidebar.rail, sidebarrail.BuildSidebarShortcutsPicker),
		BuildSessionMenu:                     bind1H(s, &a.sidebar.sessions, sidebarsess.BuildSessionMenuFor),
		BuildProjectMenu:                     bind0H(s, &a.sidebar.projects, sidebarproj.BuildProjectMenu),
		BuildProjectSortMenu:                 bind0H(s, &a.sidebar.sessions, sidebarsess.BuildProjectSortMenu),
		BuildProjectPickerPopover:            bind1H(s, &a.sidebar.projects, sidebarproj.BuildProjectPickerPopoverFor),
		BuildBranchMenuPopover:               bind1H(s, &a.sidebar.projects, sidebarproj.BuildBranchMenuPopoverFor),
		BuildPermissionMenu:                  bind2H(s, &a.chat.tools, chattools.BuildPermissionMenuFor),
		BuildComposerAutocompletePopover:     bind2H(s, &a.chat.composer, chatcomposer.BuildComposerAutocompletePopoverFor),
		BuildThinkingMenu:                    bind2H(s, &a.chat.running, chatrun.BuildThinkingMenuFor),
		BuildPanelAddMenu:                    bind0H(s, &a.panels.frame, panelframe.BuildPanelAddMenu),
		BuildStartPaneOverlays:               bind0H(s, &a.panels.frame, panelframe.BuildStartPaneOverlays),
		BuildModelMenu:                       bind2H(s, &a.chat.modelmenu, chatmodelmenu.BuildModelMenuFor),
		BuildDiagnosticsOverlays:             bind0H(s, &a.panels.frame, panelframe.BuildDiagnosticsOverlays),
		BuildEnvCommitDialogOverlay:          bind0H(s, &a.panels.git, panelgit.BuildEnvCommitDialogOverlay),
		BuildSettingsOverlay:                 bind0H(s, &a.settings.dialog, setdialog.BuildSettingsOverlay),
		BuildSettingsModelsOverlays:          bind0H(s, &a.settings.models, setmodels.BuildSettingsModelsOverlays),
		BuildCommandsSettingsOverlays:        bind0H(s, &a.settings.dialog, setdialog.BuildCommandsSettingsOverlays),
		BuildPersonalizationSettingsOverlays: bind0H(s, &a.settings.dialog, setdialog.BuildPersonalizationSettingsOverlays),
		BuildScriptsSettingsOverlays:         bind0(s, setdialog.BuildScriptsSettingsOverlays),
		BuildSettingsExtOverlays:             bind0H(s, &a.settings.dialog, setdialog.BuildSettingsExtOverlays),
		BuildExtensionsOverlays:              bind0H(s, &a.turnHost, turnhost.BuildExtensionsOverlays),
		IsUpdateDialogOpen:                   bind0R(s, deskupdater.IsUpdateDialogOpen),
		BuildUpdateDialog:                    bind0H(s, &a.desktop.updater, deskupdater.BuildUpdateDialog),
		IsHeaderUpdatePopoverOpen:            bind0R(s, deskupdater.IsHeaderUpdatePopoverOpen),
		BuildHeaderUpdatePopover:             bind0H(s, &a.desktop.updater, deskupdater.BuildHeaderUpdatePopover),
		BuildSessionRenameDialog:             bind1H(s, &a.sidebar.sessions, sidebarsess.BuildSessionRenameDialogFor),
		BuildSessionDeleteDialog:             bind1H(s, &a.sidebar.sessions, sidebarsess.BuildSessionDeleteDialogFor),
		BuildProjectFoldersDialog:            bind0H(s, &a.sidebar.projects, sidebarproj.BuildProjectFoldersDialog),
		BuildProjectRemoveDialog:             bind0H(s, &a.sidebar.projects, sidebarproj.BuildProjectRemoveDialog),
		BuildProjectCreateDialog:             bind0H(s, &a.sidebar.projects, sidebarproj.BuildProjectCreateDialog),
		BuildFullAccessConfirmDialog:         bind1H(s, &a.chat.tools, chattools.BuildFullAccessConfirmDialogFor),
		BuildStorageAndArchiveConfirmDialogs: bind1H(s, &a.settings.storage, setstorage.BuildStorageAndArchiveConfirmDialogsFor),
		BuildTerminalCloseConfirmDialog:      bind1H(s, &a.panels.terminal, panelterminal.BuildTerminalCloseConfirmDialogFor),
		BuildTerminalRenameDialog:            bind1H(s, &a.panels.terminal, panelterminal.BuildTerminalRenameDialogFor),
		BuildFilesConfirmDialogs:             bind1H(s, &a.panels.files, panelfiles.BuildFilesConfirmDialogsFor),
		BuildFileCandidatesPopover:           bind1H(s, &a.chat.filelink, chatfilelink.BuildFileCandidatesPopoverFor),
		BuildModelSwitchConfirmDialog:        bind1H(s, &a.chat.modelmenu, chatmodelmenu.BuildModelSwitchConfirmDialogFor),
		BuildRailMeterPopover:                bind0H(s, &a.sidebar.rail, sidebarrail.BuildRailMeterPopover),
		BuildPluginNativeOverlays:            func() { a.extUI.BuildNativeSlotOverlays() },
		BuildSidebarHoverCard:                bind1H(s, &a.sidebar.sessions, sidebarsess.BuildSidebarHoverCard),
		BuildSidebarCarriedPill:              bind0(s, sidebarproj.BuildSidebarCarriedPill),
	}
}

func (a *app) wireSessionControllerCallbacks() {
	s := &a.App
	a.sessions.IsPanelOpen = func() bool { return a.panelCtrl.IsPanelOpen() }
	a.sessions.PersistPanelScope = func(sid string) { a.panelCtrl.PersistScope(sid) }
	a.sessions.ActivatePanelScope = func(sid string) {
		a.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid})
	}
	a.sessions.PreserveSplitPanelOpenState = func(p, e bool) { a.panelCtrl.PreserveSplitOpenState(p, e) }
	a.sessions.SyncOpenPanels = func(force bool) { a.panelCtrl.SyncOpenPanelsWorkspace(force) }
	a.sessions.SyncStageGeometry = a.syncStageGeometryForCurrentSession
	a.sessions.OnWorkspaceMutated = func(cwd string, paths ...string) {
		a.turns.SyncBarrier().OnWorkspaceMutated(cwd, paths...)
	}
	a.sessions.OnSessionDeletedUI = bind1(s, turnhost.OnSessionDeletedUI)
	a.sessions.ForgetTurnSyncSession = func(sid string) { a.turns.SyncBarrier().ForgetSessionOnUI(sid) }
	a.sessions.ClearSubagentTabs = func(sid string) {
		a.panels.subagentTabs.ClearSessionBindings(sid, func(tabID int) string {
			if ref, ok := a.panelCtrl.TabByID(tabID); ok {
				return ref.Owner.SessionID
			}
			return ""
		}, a.RT.Collab.Tasks())
	}
	a.sessions.OnSessionArchivedRuntime = bind1(s, turnhost.OnSessionArchivedRuntime)
	a.sessions.OnStageSessionDeleted = func(sid string) {
		if a.stage != nil {
			a.stage.OnSessionDeleted(sid)
		}
	}
	a.sessions.OnStageSessionArchived = func(sid string, archived bool) {
		if a.stage != nil {
			a.stage.OnSessionArchived(sid, archived)
		}
	}
	a.sessions.PublishLifecycleHook = a.publishLifecycle
	a.sessions.PublishObservation = a.publishObservation
	a.sessions.OnSessionOpenedNotify = func(sid string) {
		a.collab.Scheduled().OnSessionOpened(sid)
	}
	a.sessions.OnSessionDeletedNotify = func(sid string) {
		a.collab.Scheduled().OnSessionDeleted(a.pluginRT.Load(), sid)
		a.web.OnSessionDeleted(sid)
	}
	a.sessions.RunWorktreeInit = bind2R2(s, turnhost.RunWorktreeInitForSession)
	a.sessions.PanelFiles = &a.panels.files
	a.sessions.PanelGit = &a.panels.git
	a.sessions.PanelPreview = &a.panels.preview
}

func (a *app) wireRuntimeHosts() {
	s := &a.App
	a.turnHost = a.buildTurnHost()
	cmds := a.actions.Commands()
	a.turns.Worktree = a.worktreeCoord
	a.turns.RunWorktreeInit = bind2R2(s, turnhost.RunWorktreeInitForSession)
	a.turns.OnWorktreeCWDChanged = a.sessions.OnWorktreeCWDChanged
	a.turns.HasPluginSlashCommand = cmds.HasSlashCommand
	a.turns.ExecutePluginSlashCommand = cmds.ExecuteSlashCommand
	a.turns.HasPluginDollarCommand = cmds.HasDollarCommand
	a.turns.ExecutePluginDollarCommand = cmds.ExecuteDollarCommand
	a.turns.OnSessionOpened = a.sessions.PublishSessionOpened
	a.turns.AdoptDraftPanel = a.web.AdoptDraftPanel
	a.turns.SnapshotWorkspacePanelState = a.snapshotWorkspacePanelState
	a.turns.SnapshotBrowserPanelContext = a.web.SnapshotBrowserPanelContext
	a.turns.ResolveComposerModelPricing = bind1HR(s, &a.settings.providers, setproviders.ResolveComposerModelPricing)
	a.turns.NotifyPopoutWindows = func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) }
	a.turns.OnTurnStarted = a.publishTurnStarted
	a.turns.OnTurnFinished = a.publishTurnFinished
}

func (a *app) buildTurnHost() turnhost.Host {
	s := &a.App
	return turnhost.Host{
		SessionOps: turnhost.SessionOps{
			FileLink:                     &a.chat.filelink,
			ApplyCompactionProgress:      chattranscript.ApplyCompactionProgressToView,
			InvalidateAutocompleteCaches: bind0(s, chatcomposer.InvalidateAutocompleteCaches),
			OpenMemoryDocumentPreview: func(sessionID, docID, name string, raw []byte) error {
				return panelpreview.OpenMemoryDocumentPreview(s, &a.panels.preview, sessionID, docID, name, raw)
			},
			OpenPlanPanel: func(sid, reqID, title, filePath, md string) {
				turnhost.OpenPlanPanel(s, a.panelCtrl, &a.panels.plan, sid, reqID, title, filePath, md)
			},
			OpenSession: a.sessions.OpenSession,
		},
		TurnOps: turnhost.TurnOps{
			CreateTurnModel:               bind1R(s, setproviders.CreateTurnModel),
			RunOneshotText:                a.turns.RunOneshotText,
			ResolveComposerModelPricing:   bind1HR(s, &a.settings.providers, setproviders.ResolveComposerModelPricing),
			SendMessageToViewWithDelivery: a.turns.SendMessageToViewWithDelivery,
			OnAssistantDelta:              a.onAssistantDelta,
			CancelApproval:                func(id string) { chattools.CancelApprovalWithHost(s, &a.chat.tools, id) },
			ClaimSteward:                  a.steward.Claim,
			StopSteward:                   a.steward.Stop,
		},
		WorkspaceOps: turnhost.WorkspaceOps{
			SyncOpenPanelsWorkspace: a.sidebar.projects.SyncOpenPanelsWorkspace,
			SyncPopoutPanelsForCWD:  a.sessions.SyncPopoutPanelsForCWD,
			SetDeliveryReviewUndoing: func(sid, turnKey string, undoing bool) {
				panelpreview.SetDeliveryReviewUndoing(&a.panels.preview, sid, turnKey, undoing)
			},
			SyncDeliveryReviewSummary: func(sid, turnKey string, sum filechanges.Summary, undoing bool) {
				turnhost.SyncDeliveryReviewSummary(s, &a.panels.preview, sid, turnKey, sum, undoing)
			},
			NotifyPopoutWindows: func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
			OnWorkspaceMutated:  a.sessions.NotifyWorkspaceMutated,
		},
		ExtensionOps: turnhost.ExtensionOps{
			RefreshPlugins:      a.actions.RefreshPlugins,
			InspectLocalDir:     actions.InspectLocalPluginDir,
			PluginDetailMeta:    a.actions.PluginDetailMeta,
			InstalledPluginMeta: a.actions.InstalledPluginMetaMap,
			SetPluginEnabled:    a.actions.SetPluginEnabled,
			OnPluginUninstalled: a.actions.OnPluginUninstalled,
			OpenPluginSettings:  bind1H(s, &a.settings.dialog, setdialog.OpenPluginSettings),
			HasPluginSettings:   func(pluginID string) bool { return a.extUI != nil && a.extUI.HasPluginSettings(pluginID) },
			BuildPluginSettings: func(pluginID string) {
				if a.extUI != nil {
					a.extUI.BuildPluginSettingsBody(pluginID)
				}
			},
			CleanupRequestCard: func(id string) {
				if a.extUI != nil {
					a.extUI.CleanupRequestCard(id)
				}
			},
		},
	}
}

func (a *app) wireDesktopHosts() {
	s := &a.App
	// 预先捕获不可变的 RT 与默认保存框句柄，确保 annotate 后台协程不直接读取主线程独占字段。
	rt := s.RT
	saveDlg := s.Host.SaveFileDialog
	if saveDlg == nil {
		saveDlg = mygo.Dialog.Save
	}
	a.desktop.annotate = deskannotate.Host{
		Signals:            &s.Signals,
		ApplyComposerDraft: a.sessions.ApplyComposerDraft,
		AttachFallbackPNG: func(sessionID, outName string, raw []byte) error {
			att, err := deskmedia.SaveImageAttachment(s, outName, raw, "image/png")
			if err != nil {
				return err
			}
			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				sid = s.ActiveSessionID()
			}
			draft := s.SnapshotSessionDraft(sid)
			draft.Attachments = append(draft.Attachments, att)
			s.UpdateSessionDraft(sid, draft)
			return nil
		},
		PushToast:      s.PushToast,
		CloseLightbox:  s.CloseImageLightbox,
		MediaDir:       func() string { return deskmedia.MediaDir(s) },
		SaveFileDialog: saveDlg,
		PostUI: func(fn func()) {
			if rt != nil {
				rt.PostUI(fn)
			}
		},
	}
	a.desktop.onboarding = deskonboarding.Host{
		Signals: &s.Signals,
		SetGlobalShortcutsSuspended: func(suspended bool) {
			if a.screenHost != nil {
				a.screenHost.SetShortcutsSuspended(suspended)
			}
		},
		BuildWindowsCaptionButtons: bind1H(s, &a.desktop.bridge, deskbridge.BuildWindowsCaptionButtons),
		WatchReduceMotion:          s.WatchReduceMotion,
		IsOpen:                     func() bool { return s.MainWindow().OnboardingOpen },
		SetOpen:                    func(open bool) { s.MainWindow().OnboardingOpen = open },
		PrepareOpen: func() {
			mainWin := s.MainWindow()
			mainWin.CloseTransientPopovers()
			s.CloseSettings()
			mainWin.CmdK.Open = false
			mainWin.SyncCmdKSignals()
		},
		CompleteOnboarding: func() {
			if !s.Prefs.OnboardingCompleted {
				s.Prefs.OnboardingCompleted = true
				s.SavePreferences()
			}
		},
	}
	a.desktop.updater = deskupdater.Host{
		ResolvedThemePalette: bind0HR(s, &a.appearanceHost, appearancehost.ResolvedThemePalette),
	}
	a.desktop.bridge = a.buildDesktopBridgeHost()
	a.desktop.overlays = a.buildDesktopOverlaysHost()
	a.desktop.windows = a.buildDesktopWindowsHost()
	a.desktop.stage = deskstage.Host{
		IsPanelOpen:                 func() bool { return a.panelCtrl.IsPanelOpen() },
		OnPaneFocusChanged:          a.sessions.PublishPaneFocusChanged,
		OnWorkspaceChanged:          func() { sidebarproj.OnWorkspaceChanged(s, &a.sidebar.projects) },
		PreserveSplitPanelOpenState: func(prevOpen, enteredSplit bool) { a.panelCtrl.PreserveSplitOpenState(prevOpen, enteredSplit) },
		RestoreSessionPanelState: func(sid string) {
			a.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid})
		},
		SaveCurrentSessionPanelState:      func() { a.panelCtrl.PersistScope(s.CurrentID) },
		SessionTitleByID:                  a.sessions.SessionTitleByID,
		SetSessionActivity:                bind2(s, sidebarsess.SetSessionActivity),
		ShowSession:                       a.sessions.ShowSession,
		SyncOpenPanelsWorkspace:           a.sidebar.projects.SyncOpenPanelsWorkspace,
		SyncSessionModelAndEffortOnSwitch: s.SyncSessionModelAndEffortOnSwitch,
	}
	a.stage = deskstage.New(s, &a.desktop.stage)
	a.stage.Mount()
	a.sessions.DeskWin = &a.desktop.windows
	a.sessions.OnSplitPaneFocusChanged = a.stage.OnPaneFocusChanged
	a.sessions.OnSplitSessionOpened = a.stage.OnSessionOpened
}

func (a *app) buildDesktopBridgeHost() deskbridge.Host {
	s := &a.App
	return deskbridge.Host{
		FocusPane: a.sessions.FocusPane,
		ActivePanelDropTarget: func() (bool, ui.Rect, state.PanelTabKind, int) {
			if a.panelCtrl == nil || !a.panelCtrl.IsPanelOpen() {
				return false, ui.Rect{}, "", 0
			}
			ref, ok := a.panelCtrl.ActiveTab()
			if !ok {
				return false, ui.Rect{}, "", 0
			}
			var rect ui.Rect
			if handle := a.panelCtrl.PanelHandle(); handle.Valid() {
				rect = handle.Bounds()
			}
			return true, rect, state.PanelTabKind(ref.Kind), ref.ID
		},
		AttachFilePaths:          a.sessions.AttachFilePathsFor,
		CloseAllSessionTerminals: func() { deskwin.CloseAllSessionTerminals(s, &a.desktop.windows) },
		HandleFilesExternalDrop:  func(paths []string) bool { return a.panelCtrl.HandleFilesExternalDrop(paths) },
		HandleTerminalExternalDrop: func(tabID int, paths []string) bool {
			return panelterminal.PasteExternalDropPaths(&a.panels.terminal, tabID, paths)
		},
		HasDiagnosticsModalOpen: bind0R(s, panelframe.HasDiagnosticsModalOpen),
		HasExtensionsModalOpen:  bind0R(s, turnhost.HasExtensionsModalOpen),
		HasFocusedPopoutWindow:  bind0R(s, deskwin.HasFocusedPopoutWindow),
		HasMainGitDialog: func() bool {
			return panelgit.HasMainGitDialog(&a.panels.git, a.panelCtrl.MainTabIDsByKind(state.PanelGit))
		},
		HasPluginModalOpen:           func() bool { return a.extUI != nil && a.extUI.HasNativeModalOpen() },
		HasSettingsChildOverlay:      func() bool { return setdialog.HasSettingsChildOverlay(s, &a.settings.dialog) },
		HasSettingsCommandsOverlay:   bind0HR(s, &a.settings.dialog, setdialog.HasSettingsCommandsOverlay),
		IsOpenAtLogin:                bind0R(s, deskupdater.IsOpenAtLogin),
		NotifyPopoutWindows:          func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
		OnMainWindowFocused:          a.onMainWindowFocused,
		OpenAboutAndCheckUpdates:     bind0(s, deskupdater.OpenAboutAndCheckUpdates),
		OpenLooseNewChat:             a.sessions.OpenLooseNewChat,
		OpenSession:                  a.sessions.OpenSession,
		SaveCurrentSessionPanelState: func() { a.panelCtrl.PersistScope(s.CurrentID) },
		StartAutoUpdateLoop:          bind1(s, deskupdater.StartAutoUpdateLoop),
		ToggleOpenAtLogin:            bind1(s, deskupdater.ToggleOpenAtLogin),
		TogglePanelKindShortcut:      bind1H(s, &a.panels.frame, panelframe.TogglePanelKindShortcut),
	}
}

func (a *app) buildDesktopOverlaysHost() deskoverlays.Host {
	s := &a.App
	return deskoverlays.Host{
		OverlayCoreHost: deskoverlays.OverlayCoreHost{
			Builders:                    &a.overlayBuilders,
			Annotate:                    &a.desktop.annotate,
			ChooseSkinStudioSystemTheme: func(src mygo.ThemeSource) { _ = appearancehost.SwitchSystemTheme(s, &a.appearanceHost, src) },
			HasActiveStudioSkin:         bind0R(s, appearancehost.HasActiveSkin),
			NotifyPopoutWindows:         func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
			OpenFilePreview:             func(p string) { panelpreview.OpenFilePreview(s, &a.panels.preview, p) },
			OpenLightboxAnnotate: func(src string, fromBubble bool, sid string) {
				deskannotate.Open(&a.desktop.annotate, src, fromBubble, sid)
			},
			OpenURL: a.actions.OpenURL,
		},
		SessionActionsHost: deskoverlays.SessionActionsHost{
			ConfirmRevertMessage:         func() { sessionops.ConfirmRevertMessage(s) },
			ContextUsageForSession:       bind1HR2(s, &a.chat.composer, chatcomposer.ContextUsageForSession),
			CurrentContextUsage:          func() (state.ContextUsageInfo, bool) { return chatcomposer.CurrentContextUsage(s, &a.chat.composer) },
			DeleteAllArchivedSessions:    func() { setstorage.DeleteAllArchivedSessions(s, &a.settings.storage) },
			ExecuteDeliveryUndo:          bind0H(s, &a.turnHost, turnhost.ExecuteDeliveryUndo),
			ExecuteRevertWithFiles:       func(undoFiles bool) { turnhost.ExecuteRevertWithFiles(s, &a.turnHost, undoFiles, a.turns.StartTurn) },
			HasPendingApprovalForSession: bind1R(s, chattools.HasPendingApprovalForSession),
			IsSessionVisible:             bind1R(s, deskwin.IsSessionVisible),
			OpenSession:                  a.sessions.OpenSession,
			ProjectNameForSession:        bind1R(s, sidebarsess.ProjectNameForSession),
			RetryLastTurn: func(sid string) {
				if sid == "" {
					sid = s.ActiveSessionID()
				}
				sessionops.RetryLastTurnFor(s, sid, a.turns.TruncateAndRunTurn)
			},
		},
		SessionMetaHost: deskoverlays.SessionMetaHost{
			AddProjectFromDialog: func() { sidebarproj.AddProjectFromDialog(s, &a.sidebar.projects) },
			NewChatInProject:     func(pid string) { sidebarproj.NewChatInProject(s, &a.sidebar.projects, pid) },
			OpenSideChatSession:  a.collab.OpenSideChatSession,
			OpenSubagentTask:     a.collab.OpenSubagentTask,
			SetSessionArchived:   func(id string, archived bool) { sidebarsess.SetSessionArchived(s, &a.sidebar.sessions, id, archived) },
			SetSessionPinned:     func(id string, pinned bool) { sidebarsess.SetSessionPinned(s, &a.sidebar.sessions, id, pinned) },
		},
		PanelNavigationHost: deskoverlays.PanelNavigationHost{
			CollectStartPanePlugins: a.actions.CollectStartPanePlugins,
			HasEnvCommitDialog:      func() bool { return panelgit.HasEnvCommitDialog(&a.panels.git) },
			HasStartPaneMenuOpen:    func() bool { return a.panelCtrl.HasStartPaneMenuOpen() },
			IsPanelAddMenuOpen:      func() bool { return a.panelCtrl.HasAddMenuOpen() },
			IsTerminalPanelActive: func() bool {
				if !a.panelCtrl.IsPanelOpen() {
					return false
				}
				ref, ok := a.panelCtrl.ActiveTab()
				return ok && ref.Kind == string(state.PanelTerminal)
			},
			LaunchPanelKind:       func(kind state.PanelTabKind) { panelframe.LaunchPanelKind(s, &a.panels.frame, kind) },
			OpenFilesPanel:        func() { panelfiles.OpenFilesPanel(s, &a.panels.files) },
			OpenGitPanel:          func() { panelgit.OpenGitPanel(s, &a.panels.git) },
			OpenMemoryFilePreview: bind2(s, turnhost.OpenMemoryFilePreview),
			OpenPlanPanel: func(sid, reqID, title, filePath, md string) {
				turnhost.OpenPlanPanel(s, a.panelCtrl, &a.panels.plan, sid, reqID, title, filePath, md)
			},
			OpenPluginMarket:        a.panels.frame.OpenPluginMarket,
			OpenRailPage:            a.actions.OpenRailPage,
			OpenTasksPanel:          func(id string) { panelframe.OpenTasksPanel(s, &a.panels.frame, id) },
			OpenTracePanel:          func(sid string) { panelframe.OpenTracePanel(s, &a.panels.frame, sid) },
			TogglePanelKindShortcut: bind1H(s, &a.panels.frame, panelframe.TogglePanelKindShortcut),
		},
		EnvironmentOpsHost: deskoverlays.EnvironmentOpsHost{
			OpenScriptEditor:           bind2(s, setdialog.OpenScriptEditor),
			OpenScriptsSettings:        bind1(s, setdialog.OpenScriptsSettings),
			PopulateEnvironmentGitHost: bind2H(s, &a.panels.git, panelgit.PopulateEnvironmentGitHost),
			RevealProjectScript:        bind2(s, turnhost.RevealProjectScript),
			RunProjectScript:           bind4(s, turnhost.RunProjectScript),
			StopProjectScript:          bind2(s, turnhost.StopProjectScript),
			TriggerEndpointDiscovery:   bind1(s, panelframe.TriggerEndpointDiscoveryForSession),
		},
		PluginSlotsHost: a.desktopOverlaysPluginSlots(),
	}
}

func (a *app) buildDesktopWindowsHost() deskwin.Host {
	s := &a.App
	return deskwin.Host{
		WindowChromeHost: deskwin.WindowChromeHost{
			Bridge:               &a.desktop.bridge,
			Overlays:             &a.desktop.overlays,
			ActiveSkinOverride:   bind0R(s, appearancehost.ActiveSkinOverride),
			BuildBackdropLayer:   bind1H(s, &a.appearanceHost, appearancehost.BuildBackdropLayer),
			EffectiveDarkTarget:  func() bool { return appearancehost.EffectiveDarkTarget(s, &a.appearanceHost) },
			ResolvedDarkTarget:   bind0R(s, appearancehost.ResolvedDarkTarget),
			ResolvedThemePalette: bind0HR(s, &a.appearanceHost, appearancehost.ResolvedThemePalette),
			OnWorkspaceChanged:   func() { sidebarproj.OnWorkspaceChanged(s, &a.sidebar.projects) },
			SyncStageGeometry:    a.syncStageGeometryForCurrentSession,
		},
		SessionPopoutHost: deskwin.SessionPopoutHost{
			BuildChatPaneFor: func(_ *state.WindowScope, ps *state.PaneScope) {
				if ps != nil {
					chattranscript.BuildChatPaneFor(s, &a.chat.transcript, ps.Pane)
				}
			},
			BuildChatTitleControlFor: func(_ *state.WindowScope, sessionID string, ps *state.PaneScope) {
				var cp *state.ChatPane
				if ps != nil {
					cp = ps.Pane
				}
				a.sessions.BuildChatTitleControlForPane(sessionID, cp)
			},
			BuildComposerFor: func(_ *state.WindowScope, ps *state.PaneScope) {
				if ps != nil {
					chatcomposer.BuildComposerFor(s, &a.chat.composer, ps.Pane)
				}
			},
			ObserveSelectionQuotePopoutInput: bind2(s, chattranscript.ObserveSelectionQuotePopoutInput),
			OpenCommandsSettings:             bind0H(s, &a.settings.dialog, setdialog.OpenCommandsSettings),
			OpenSession:                      a.sessions.OpenSession,
			ShowSession:                      a.sessions.ShowSession,
			SessionTitleByID:                 a.sessions.SessionTitleByID,
			DisposeSessionView:               a.sessions.DisposeSessionView,
		},
		SessionTurnHost: deskwin.SessionTurnHost{
			ApplySessionProjectForClear: bind1(s, chatcomposer.ApplySessionProjectForClear),
			ExecuteCompactForSession:    a.turns.ExecuteCompactForSession,
			ExpandComposerForSessionAsync: func(sid, raw string, onDone func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
				return chatcomposer.ExpandComposerForSessionAsync(s, sid, raw, onDone)
			},
			ModelForSession:               s.ModelForSession,
			SendMessageToViewWithDelivery: a.turns.SendMessageToViewWithDelivery,
			TogglePlanModeFor:             bind1(s, turnhost.TogglePlanModeFor),
		},
		PanelPopoutMetaHost: deskwin.PanelPopoutMetaHost{
			DetachPanelTab:      func(id int, winID string) (statewf.PanelTabRef, bool) { return a.panelCtrl.Detach(id, winID) },
			DockPanelTab:        func(id int, sc statewf.PanelOwnerKey) (statewf.PanelTabRef, bool) { return a.panelCtrl.Dock(id, sc) },
			ClosePanelTab:       func(tabID int, force bool) { a.panelCtrl.Close(tabID, force) },
			DeleteSessionPanels: func(sessionID string) { a.panelCtrl.DeleteSession(sessionID) },
			CloseAllPanels:      func() { a.panelCtrl.CloseAll() },
			BindPopoutWebViewFactory: func(tabID int, newWV func(mygo.WebViewOptions) (*mygo.WebView, error)) {
				a.panelCtrl.BindPopoutWebViewFactory(tabID, newWV)
			},
			RefreshPreviewTab: func(tabID int) { panelpreview.RefreshTabIfChanged(s, &a.panels.preview, tabID) },
			BuildSinglePanelTabContent: func(_ *state.WindowScope, ref statewf.PanelTabRef, frozenTermW float32) {
				panelframe.BuildSinglePanelTabContent(s, &a.panels.frame, ref, frozenTermW)
			},
			PanelTabLabel:             func(ref statewf.PanelTabRef, m locales.Messages) string { return a.panelCtrl.TabLabelFor(ref, m) },
			PanelTabIcon:              func(ref statewf.PanelTabRef) *ui.SVG { return a.panelCtrl.TabIconFor(ref) },
			PanelTabMeta:              a.panelTabMeta,
			PanelTabNeedsCloseConfirm: func(tabID int) bool { return panelterminal.NeedsCloseConfirm(s, &a.panels.terminal, tabID) },
			PanelTabHasGitDialog:      func(tabID int) bool { return panelgit.TabHasDialog(&a.panels.git, tabID) },
			ClosePanelAddMenu:         func() { a.panelCtrl.CloseAddMenu() },
		},
		PluginSlotsHost: a.desktopWindowsPluginSlots(),
	}
}
