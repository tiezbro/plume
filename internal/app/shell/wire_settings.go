// wire_settings.go 在壳层装配设置垂直业务域（providers/models/appearance/storage/dialog）与外观宿主的局部 Host 结构体。
package shell

import (
	"time"

	chatcomposer "plume/internal/app/chat/composer"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chattools "plume/internal/app/chat/tools"
	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	deskonboarding "plume/internal/app/desktop/onboarding"
	deskoverlays "plume/internal/app/desktop/overlays"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelpreview "plume/internal/app/panel/preview"
	setappearance "plume/internal/app/settings/appearance"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/core/agent"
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
		OpenURL:                   a.actions.OpenURL,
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
