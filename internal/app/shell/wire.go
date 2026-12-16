// wire.go 在壳层装配全部垂直业务域的显式 Host 结构体、OverlayBuilders 与 turnhost.Host。
package shell

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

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
	panelplan "plume/internal/app/panel/plan"
	panelpreview "plume/internal/app/panel/preview"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	panelterminal "plume/internal/app/panel/terminal"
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
	viewssubagents "plume/internal/app/state/extensions/views/collab/subagents"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
)

func bind0(s *state.App, fn func(*state.App)) func()             { return func() { fn(s) } }
func bind0R[R any](s *state.App, fn func(*state.App) R) func() R { return func() R { return fn(s) } }
func bind1[A any](s *state.App, fn func(*state.App, A)) func(A)  { return func(x A) { fn(s, x) } }
func bind1R[A, R any](s *state.App, fn func(*state.App, A) R) func(A) R {
	return func(x A) R { return fn(s, x) }
}
func bind1R2[A, R1, R2 any](s *state.App, fn func(*state.App, A) (R1, R2)) func(A) (R1, R2) {
	return func(x A) (R1, R2) { return fn(s, x) }
}
func bind0H[H any](s *state.App, h *H, fn func(*state.App, *H)) func() { return func() { fn(s, h) } }
func bind0HR[H, R any](s *state.App, h *H, fn func(*state.App, *H) R) func() R {
	return func() R { return fn(s, h) }
}
func bind1H[H, A any](s *state.App, h *H, fn func(*state.App, *H, A)) func(A) {
	return func(a A) { fn(s, h, a) }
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
func bind3R[A, B, C, R any](s *state.App, fn func(*state.App, A, B, C) R) func(A, B, C) R {
	return func(x A, y B, z C) R { return fn(s, x, y, z) }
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

// wireHosts 按固定顺序一次性装配全部垂直域 Host、浮层构建器与运行时宿主回调。
func (a *app) wireHosts() {
	s := &a.App
	s.Host.OpenURL = a.openURL
	s.Host.PushPanelWindowToast = func(t ui.Toast) bool {
		return deskwin.PushToastToFocusedPanelWindow(s, &a.desktop.windows, t)
	}
	s.Host.IsPanelAddMenuOpen = func() bool { return a.panelCtrl != nil && a.panelCtrl.HasAddMenuOpen() }
	s.Host.ClosePanelAddMenu = func() {
		if a.panelCtrl != nil {
			a.panelCtrl.CloseAddMenu()
		}
	}
	a.wireSettingsHosts()
	a.wirePanelHosts()
	a.wireSidebarHosts()
	a.turns.BindSessionSync()
	a.sessions.IsPanelOpen = func() bool { return a.panelCtrl.IsPanelOpen() }
	a.sessions.PersistPanelScope = func(sid string) { a.panelCtrl.PersistScope(sid) }
	a.sessions.ActivatePanelScope = func(sid string) {
		a.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid})
	}
	a.sessions.PreserveSplitPanelOpenState = func(prevOpen, enteredSplit bool) {
		a.panelCtrl.PreserveSplitOpenState(prevOpen, enteredSplit)
	}
	a.sessions.SyncOpenPanels = func(force bool) { a.panelCtrl.SyncOpenPanelsWorkspace(force) }
	a.sessions.SyncStageGeometry = a.syncStageGeometryForCurrentSession
	a.sessions.PublishSessionLifecycle = a.publishSessionLifecycle
	s.Host.OnSessionChanged = a.onActiveSessionChanged
	a.wireDesktopHosts()
	a.wireChatHosts()
	a.wireRuntimeHosts()
	a.buildBackdropLayer = bind1H(s, &a.panels.skinstudio, panelskinstudio.BuildBackdropLayer)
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
		BuildSkinStudioOverlay:               bind0H(s, &a.panels.skinstudio, panelskinstudio.BuildSkinStudioOverlay),
		BuildSkinStudioDialogs:               bind0H(s, &a.panels.skinstudio, panelskinstudio.BuildSkinStudioDialogs),
		BuildSidebarHoverCard:                bind1H(s, &a.sidebar.sessions, sidebarsess.BuildSidebarHoverCard),
		BuildSidebarCarriedPill:              bind0(s, sidebarproj.BuildSidebarCarriedPill),
	}
}

func (a *app) openPlanPanel(sid, reqID, title, filePath, md string) {
	targetSID := strings.TrimSpace(sid)
	if targetSID == "" {
		targetSID = a.CurrentID
	}
	if a.panelCtrl != nil && a.CurrentID != "" && targetSID == a.CurrentID && a.panelCtrl.CurrentScope().SessionID != a.CurrentID {
		a.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: a.CurrentID})
	}
	panelplan.OpenPlanPanel(&a.App, &a.panels.plan, sid, reqID, title, filePath, md)
}

func (a *app) resolveComposerModelPricing(m state.ComposerModel) *llm.ModelPricing {
	return sidebarsess.ResolveComposerModelPricing(&a.App, &a.sidebar.sessions, m)
}

func mapEngineSlashCommands(raw []pluginapi.EngineSlashCommand) []commands.Entry {
	if len(raw) == 0 {
		return nil
	}
	out := make([]commands.Entry, len(raw))
	for i, c := range raw {
		out[i] = commands.Entry{Name: c.Name, Description: c.Description, ArgumentHint: c.ArgumentHint}
	}
	return out
}

func (a *app) copyMediaImageToClipboard(relPath string) error {
	c := currentUIContext()
	if c == nil {
		return errors.New("clipboard unavailable")
	}
	return deskmedia.CopyMediaImageToClipboard(&a.App, c.Clipboard(), relPath)
}

func (a *app) wireRuntimeHosts() {
	s := &a.App
	a.turnHost = a.buildTurnHost()
	a.startTurnFn = a.turns.StartTurn
	a.turns.Worktree = a.worktreeCoord
	a.turns.RunWorktreeInit = bind2R2(s, turnhost.RunWorktreeInitForSession)
	a.turns.OnWorktreeCWDChanged = a.onWorktreeCWDChanged
	a.turns.HasPluginSlashCommand = a.hasPluginSlashCommand
	a.turns.ExecutePluginSlashCommand = a.executePluginSlashCommand
	a.turns.HasPluginDollarCommand = a.hasPluginDollarCommand
	a.turns.ExecutePluginDollarCommand = a.executePluginDollarCommand
	a.turns.OnSessionOpened = a.publishSessionOpened
	a.turns.AdoptDraftPanel = a.adoptDraftPanel
	a.turns.SnapshotWorkspacePanelState, a.turns.SnapshotBrowserPanelContext = a.snapshotWorkspacePanelState, a.snapshotBrowserPanelContext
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
			OpenPlanPanel: a.openPlanPanel,
			OpenSession:   a.sessions.OpenSession,
		},
		TurnOps: turnhost.TurnOps{
			CreateTurnModel:               bind1R(s, setproviders.CreateTurnModel),
			RunOneshotText:                a.runOneshotText,
			ResolveComposerModelPricing:   a.resolveComposerModelPricing,
			SendMessageToViewWithDelivery: a.turns.SendMessageToViewWithDelivery,
			OnAssistantDelta:              a.onAssistantDelta,
			CancelApproval:                func(id string) { chattools.CancelApprovalWithHost(s, &a.chat.tools, id) },
			ClaimSteward:                  func(pluginID string) error { return a.claimStewardFn(pluginID) },
			StopSteward:                   func() { a.stopStewardFn() },
		},
		WorkspaceOps: turnhost.WorkspaceOps{
			SyncOpenPanelsWorkspace: a.sidebar.projects.SyncOpenPanelsWorkspace,
			SyncPopoutPanelsForCWD:  a.syncPopoutPanelsForCWD,
			SetDeliveryReviewUndoing: func(sid, turnKey string, undoing bool) {
				panelpreview.SetDeliveryReviewUndoing(&a.panels.preview, sid, turnKey, undoing)
			},
			SyncDeliveryReviewSummary: a.syncDeliveryReviewSummary,
			NotifyPopoutWindows:       func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
			OnWorkspaceMutated:        func(cwd string, paths ...string) { a.notifyWorkspaceMutated(cwd, paths...) },
		},
		ExtensionOps: turnhost.ExtensionOps{
			ApproveLocalTrust:   a.approveLocalTrust,
			RevokeLocalTrust:    a.revokeLocalTrust,
			RefreshPlugins:      a.refreshPlugins,
			InspectLocalDir:     a.inspectLocalPluginDir,
			PluginDetailMeta:    a.pluginDetailMeta,
			InstalledPluginMeta: a.installedPluginMetaMap,
			SetPluginEnabled:    a.setPluginEnabled,
			OnPluginUninstalled: a.onPluginUninstalled,
			OpenPluginSettings:  bind1H(s, &a.settings.dialog, setdialog.OpenPluginSettings),
			HasPluginSettings:   a.hasPluginSettings,
			BuildPluginSettings: func(pluginID string) { a.buildPluginSettings(pluginID, locales.Messages{}) },
			CleanupRequestCard:  a.cleanupPluginRequestCard,
		},
	}
}

func (a *app) wireDesktopHosts() {
	s := &a.App
	a.desktop.annotate = deskannotate.Host{
		ApplyComposerDraft: a.sessions.ApplyComposerDraft,
	}
	a.desktop.onboarding = deskonboarding.Host{
		SetGlobalShortcutsSuspended: func(suspended bool) {
			if a.screenHost != nil {
				a.screenHost.SetShortcutsSuspended(suspended)
			}
		},
		BuildWindowsCaptionButtons: bind1H(s, &a.desktop.bridge, deskbridge.BuildWindowsCaptionButtons),
	}
	a.desktop.updater = deskupdater.Host{
		ResolvedThemePalette: bind0HR(s, &a.panels.skinstudio, panelskinstudio.ResolvedThemePalette),
	}
	a.desktop.bridge = a.buildDesktopBridgeHost()
	a.desktop.overlays = a.buildDesktopOverlaysHost()
	a.desktop.windows = a.buildDesktopWindowsHost()
	a.desktop.stage = deskstage.Host{
		IsPanelOpen:                 func() bool { return a.panelCtrl.IsPanelOpen() },
		OnPaneFocusChanged:          a.publishPaneFocusChanged,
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
		HasSettingsChildOverlay:      func() bool { return setdialog.HasSettingsChildOverlay(s, &a.settings.dialog) },
		HasSettingsCommandsOverlay:   bind0HR(s, &a.settings.dialog, setdialog.HasSettingsCommandsOverlay),
		HasSkinStudioDialog:          bind0R(s, panelskinstudio.HasSkinStudioDialog),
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
			ChooseSkinStudioSystemTheme: func(src mygo.ThemeSource) { panelskinstudio.ChooseSkinStudioSystemTheme(s, &a.panels.skinstudio, src) },
			HasActiveStudioSkin: func() bool {
				_, ok := panelskinstudio.ActiveStudioSkin(s)
				return ok
			},
			NotifyPopoutWindows:  func() { deskwin.NotifyPopoutWindowsWithHost(s, &a.desktop.windows) },
			OpenFilePreview:      func(p string) { panelpreview.OpenFilePreview(s, &a.panels.preview, p) },
			OpenLightboxAnnotate: bind3H(s, &a.desktop.annotate, deskannotate.Open),
			OpenSkinStudio:       func() { panelskinstudio.OpenSkinStudio(s, &a.panels.skinstudio) },
			OpenURL:              a.openURL,
		},
		SessionActionsHost: deskoverlays.SessionActionsHost{
			ConfirmRevertMessage:         func() { sessionops.ConfirmRevertMessage(s) },
			ContextUsageForSession:       bind1HR2(s, &a.chat.composer, chatcomposer.ContextUsageForSession),
			CurrentContextUsage:          func() (state.ContextUsageInfo, bool) { return chatcomposer.CurrentContextUsage(s, &a.chat.composer) },
			DeleteAllArchivedSessions:    func() { setstorage.DeleteAllArchivedSessions(s, &a.settings.storage) },
			ExecuteDeliveryUndo:          a.executeDeliveryUndoWithBarrier,
			ExecuteRevertWithFiles:       a.executeRevertWithFilesWithBarrier,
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
			OpenSideChatSession:  a.openSideChatSession,
			OpenSubagentTask:     a.openSubagentTask,
			SetSessionArchived:   func(id string, archived bool) { sidebarsess.SetSessionArchived(s, &a.sidebar.sessions, id, archived) },
			SetSessionPinned:     func(id string, pinned bool) { sidebarsess.SetSessionPinned(s, &a.sidebar.sessions, id, pinned) },
		},
		PanelNavigationHost: deskoverlays.PanelNavigationHost{
			CollectStartPanePlugins: a.collectStartPanePlugins,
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
			LaunchPanelKind:         func(kind state.PanelTabKind) { panelframe.LaunchPanelKind(s, &a.panels.frame, kind) },
			OpenFilesPanel:          func() { panelfiles.OpenFilesPanel(s, &a.panels.files) },
			OpenGitPanel:            func() { panelgit.OpenGitPanel(s, &a.panels.git) },
			OpenMemoryFilePreview:   bind2(s, turnhost.OpenMemoryFilePreview),
			OpenPlanPanel:           a.openPlanPanel,
			OpenPluginMarket:        a.panels.frame.OpenPluginMarket,
			OpenRailPage:            a.openRailPage,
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
			ActiveSkinOverride:   bind0R(s, panelskinstudio.ActiveSkinOverride),
			BuildBackdropLayer:   a.renderBackdropLayer,
			EffectiveDarkTarget:  func() bool { return panelskinstudio.EffectiveDarkTarget(s, &a.panels.skinstudio) },
			ResolvedDarkTarget:   a.resolvedDarkTarget,
			ResolvedThemePalette: bind0HR(s, &a.panels.skinstudio, panelskinstudio.ResolvedThemePalette),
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
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				return a.panelCtrl.Detach(tabID, targetWindowID)
			},
			DockPanelTab: func(tabID int, targetScope statewf.PanelOwnerKey) (statewf.PanelTabRef, bool) {
				return a.panelCtrl.Dock(tabID, targetScope)
			},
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

func (a *app) syncDeliveryReviewSummary(sessionID, turnKey string, sum filechanges.Summary, undoing bool) {
	panelpreview.SyncDeliveryReviewSummary(&a.panels.preview, sessionID, turnKey, sum, undoing)
	a.Signals.Notify(kit.DomainPanel)
}

func resolveScheduledTaskWorkspace(a *state.App, projectID, cwd string) (string, string) {
	pid, dir := strings.TrimSpace(projectID), strings.TrimSpace(cwd)
	if a == nil {
		return pid, dir
	}
	if pid != "" {
		if proj, _ := a.FindProject(pid); proj != nil {
			return proj.ID, cmp.Or(dir, proj.Path)
		}
	}
	if dir != "" {
		if proj, _ := a.FindProjectByPath(dir); proj != nil {
			pid = proj.ID
		}
	}
	return pid, dir
}

func scheduledModelHarnessID(m state.ComposerModel) string {
	if !m.EngineMeta().IsExternalEngine() {
		return ""
	}
	return cmp.Or(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ProviderID))
}

func findScheduledBoundModel(a *state.App, wantModel, wantHarness string) (state.ComposerModel, bool) {
	wantModel, wantHarness = strings.TrimSpace(wantModel), strings.TrimSpace(wantHarness)
	if a == nil || len(a.Models) == 0 {
		return state.ComposerModel{}, false
	}
	if wantHarness != "" {
		if idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool {
			return scheduledModelHarnessID(m) == wantHarness && (wantModel == "" || m.Id == wantModel || m.ModelID == wantModel)
		}); idx >= 0 {
			return a.Models[idx], true
		}
		return state.ComposerModel{}, false
	}
	if wantModel == "" {
		return state.ComposerModel{}, false
	}
	if idx := a.ModelIndexByID(wantModel); idx >= 0 {
		return a.Models[idx], true
	}
	if idx := slices.IndexFunc(a.Models, func(m state.ComposerModel) bool { return m.ModelID == wantModel }); idx >= 0 {
		return a.Models[idx], true
	}
	return state.ComposerModel{}, false
}

func resolveScheduledModelForTask(a *state.App, task pluginapi.ScheduledTask, lastSum session.Summary, hasLastSum bool) (state.ComposerModel, error) {
	if a == nil {
		return state.ComposerModel{}, errors.New("no available model configured")
	}
	wantHarness, wantModel := strings.TrimSpace(task.AgentID), ""
	if hasLastSum {
		wantHarness, wantModel = cmp.Or(wantHarness, strings.TrimSpace(lastSum.HarnessID)), strings.TrimSpace(lastSum.Model)
	}
	if wantHarness != "" {
		if m, ok := findScheduledBoundModel(a, wantModel, wantHarness); ok {
			return m, nil
		}
		if m, ok := findScheduledBoundModel(a, "", wantHarness); wantModel != "" && ok {
			return m, nil
		}
		return state.ComposerModel{}, fmt.Errorf("%w: harness=%q model=%q", errScheduledBoundEngineMissing, wantHarness, wantModel)
	}
	for _, want := range []string{strings.TrimSpace(a.Prefs.Model), wantModel} {
		if want == "" {
			continue
		}
		if m, ok := findScheduledBoundModel(a, want, ""); ok {
			return m, nil
		}
		return state.ComposerModel{}, fmt.Errorf("%w: model=%q", errScheduledBoundEngineMissing, want)
	}
	if m, ok := a.ActiveModel(); ok {
		return m, nil
	}
	if len(a.Models) > 0 {
		return a.Models[0], nil
	}
	return state.ComposerModel{}, errors.New("no available model configured")
}

// subagentChildLiveMeta 实时读取子智能体本地子会话的审批、重连、活跃工具与写入状态，供 V12/V13 响应式投影。
func (a *app) subagentChildLiveMeta(childSessionID string) viewssubagents.ChildLiveMeta {
	var meta viewssubagents.ChildLiveMeta
	if cid := strings.TrimSpace(childSessionID); a != nil && cid != "" {
		a.watchDomains(kit.DomainChat, kit.DomainOverlays)
		meta.WaitingApproval = slices.ContainsFunc(a.AgentRuntime.Approvals, func(pa *state.PendingApproval) bool {
			return pa != nil && pa.Req.SessionID == cid
		})
		if v := a.Views[cid]; v != nil && len(v.Messages) > 0 {
			for i := len(v.Messages) - 1; i >= 0; i-- {
				if m := v.Messages[i]; m != nil {
					meta.Reconnecting = meta.Reconnecting || m.Retry != nil
					for j := len(m.ToolCalls) - 1; meta.CurrentActivity == "" && j >= 0; j-- {
						if tc := m.ToolCalls[j]; tc != nil && !tc.Done {
							meta.CurrentActivity = cmp.Or(strings.TrimSpace(tc.EnsureParsedArgs().Description), strings.TrimSpace(tc.Summary), tc.Name)
						}
					}
				}
			}
			last := v.Messages[len(v.Messages)-1]
			meta.Writing = meta.CurrentActivity != "" || (last != nil && !last.Mine && (strings.TrimSpace(last.Text) != "" || len(last.ToolCalls) > 0))
		}
	}
	return meta
}
