// runtime_ui.go 负责插件面渲染桥接、浮层态判断、主窗焦点刷新、主题/毛玻璃外观控制与 Magpie 网关切换。
package shell

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	setdialog "plume/internal/app/settings/dialog"
	setproviders "plume/internal/app/settings/providers"
	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/shell/screenhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
)

func (a *app) syncPluginUIFrame() {
	if a.pluginUIMgr == nil {
		return
	}
	a.pluginUIMgr.SyncTheme()
	settingsOpen := a.Settings.SettingsOpen
	secondaryAboveSettings := deskbridge.HasBlockingNavModal(&a.App, &a.desktop.bridge, true, false) ||
		deskupdater.IsUpdateDialogOpen(&a.App) ||
		(settingsOpen && setdialog.HasSettingsChildOverlay(&a.App, &a.settings.dialog))
	mainModalOpen := secondaryAboveSettings || a.hasMainNonSettingsOverlayOpen()
	a.pluginUIMgr.SetOcclusionState(mainModalOpen, settingsOpen, secondaryAboveSettings)
}

func (a *app) hasMainNonSettingsOverlayOpen() bool {
	mainWin := a.MainWindow()
	if mainWin.ActivePluginRailPage != "" && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		if rc := a.RT.Ext.Plugins.RailPageContributorFor(mainWin.ActivePluginRailPage, locales.Messages{}); rc != nil {
			if oc, ok := rc.(stateplugins.RailPageOverlayContributor); ok && oc.HasRailPageOverlay() {
				return true
			}
		}
	}
	menuInMain := a.SessionList.Menu != nil && (a.SessionList.Menu.WindowID == "" || a.SessionList.Menu.WindowID == state.MainWindowID)
	pickerInMain := a.Workspace.ProjectPickerOpen && (a.Workspace.ProjectPickerWindowID == "" || a.Workspace.ProjectPickerWindowID == state.MainWindowID)
	branchInMain := a.Workspace.BranchMenuOpen && (a.Workspace.BranchMenuWindowID == "" || a.Workspace.BranchMenuWindowID == state.MainWindowID)
	return menuInMain || mainWin.HasSessionDialog() || a.Workspace.ProjectMenu != nil ||
		a.SessionList.ProjectSortMenuOpen || a.SessionList.Shortcuts.HasOverlay() ||
		pickerInMain || branchInMain ||
		mainWin.HasAnyPanePopoverOpen() ||
		mainWin.NotifyOpen || a.SkinStudio.QuickPopoverOpen ||
		a.Panels.PanelAddMenuOpen ||
		a.Composer.QuotePreviewID != "" || a.Composer.Ac.Open ||
		mainWin.EnvCard.HasOpenMenu() || mainWin.EnvCard.OverlayOpen ||
		a.AgentRuntime.Workflow.HasOpenPopover() ||
		a.HasOpenPreviewTreePopover() || mainWin.EnvRuntime.HasOpenMenu() ||
		panelframe.HasDiagnosticsPopoverOpen(&a.App) ||
		panelframe.HasDiagnosticsModalOpen(&a.App)
}

func (a *app) hasAnyOverlayOpen() bool {
	return deskbridge.HasModalBackdropOpen(&a.App, &a.desktop.bridge) || a.hasMainNonSettingsOverlayOpen()
}

// onMainWindowFocused 在主窗口重获焦点时失效外部命令缓存、刷新当前项目配置，并在命令/常规设置页打开时立即重扫磁盘。
func (a *app) onMainWindowFocused() {
	a.Composer.Ac.ExtCacheAt, a.Composer.Ac.CachedItemsValid = time.Time{}, false
	for _, cp := range [2]*state.ChatPane{a.Composer.Panes.Primary, a.Composer.Panes.Secondary} {
		if cp != nil {
			cp.Composer.Ac.ExtCacheAt, cp.Composer.Ac.CachedItemsValid = time.Time{}, false
		}
	}
	if cwd := a.CurrentSessionCWD(); cwd != "" {
		sidebarproj.RefreshProjectConfigFor(&a.App, &a.sidebar.projects, cwd)
	}
	if a.Settings.SettingsOpen {
		switch a.Settings.SettingsSection {
		case state.SecCommands:
			setdialog.RefreshSettingsCommands(&a.App, &a.settings.dialog, true)
		case state.SecGeneral:
			a.Settings.ProjectLayers.Loaded = false
		case state.SecPersonalization:
			setdialog.RefreshSettingsPersonalization(&a.App, &a.settings.dialog)
		}
	}
	for _, tab := range a.Panels.PanelTabs {
		if tab != nil && tab.Kind == state.PanelPreview && tab.Preview != nil {
			panelpreview.RefreshPreviewIfChanged(&a.App, &a.panels.preview, tab.Preview)
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Kind == state.PanelPreview && pw.Tab.Preview != nil {
			panelpreview.RefreshPreviewIfChanged(&a.App, &a.panels.preview, pw.Tab.Preview)
		}
	}
}

// setGateway 换上 Magpie 写进来的网关，挑出输入框用的模型：
// Magpie 接入切换模型前先记住并持久化原非 Magpie 默认模型；断开时保留上次 MagpieDefault 记忆并优先恢复 PreMagpieModel。
func (a *app) setGateway(gateway magpie.Gateway) {
	wasMagpieModel := strings.HasPrefix(a.Prefs.Model, "magpie/")
	a.Gateway = gateway
	if gateway.Connected && gateway.IsEnabled() && gateway.DefaultModel != "" && gateway.DefaultModel != a.Prefs.MagpieDefault {
		if prev := setproviders.ParseModelRefString(a.Prefs.Model); prev.ProviderID != "" && prev.ProviderID != state.MagpieVirtualProviderID {
			a.MagpieFallback.RememberBeforeMagpie(prev)
			a.Prefs.PreMagpieModel = prev.ProviderID + "/" + prev.ModelID
		}
		a.Prefs.MagpieDefault = gateway.DefaultModel
		a.Prefs.Model = "magpie/" + gateway.DefaultModel
		a.SavePreferences()
	}
	if !gateway.Connected {
		setproviders.RebuildModels(&a.App, &a.settings.providers)
		if wasMagpieModel {
			setproviders.RestorePreMagpieModel(&a.App, &a.settings.providers)
		}
		a.SyncSessionModelAndEffortOnSwitch()
		return
	}
	setproviders.RebuildModels(&a.App, &a.settings.providers)
	a.SyncSessionModelAndEffortOnSwitch()
	a.Signals.Notify(kit.DomainComposer, kit.DomainSettings, kit.DomainChat)
}

func currentUIContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}

// resolvedDarkTarget 返回本帧目标明暗：显式固定为浅色/深色时当帧零等待生效（不等 macOS AppKit 异步 KVO 回调），
// 跟随系统时读取原生窗口主题。
func (a *app) resolvedDarkTarget() bool {
	switch mygo.ThemeSource(a.Prefs.Theme) {
	case mygo.ThemeDark:
		return true
	case mygo.ThemeLight:
		return false
	default:
		if c := currentUIContext(); c != nil {
			return c.Theme().Dark
		}
		return false
	}
}

// setThemeSource 统一所有明暗主题切换入口：写入偏好、通知原生外观并同步刷新所有独立弹出窗口。
func (a *app) setThemeSource(source mygo.ThemeSource) {
	a.Prefs.Theme = string(source)
	if a.Host.ApplyThemeSource != nil {
		a.Host.ApplyThemeSource(source)
	}
	a.SavePreferences()
	a.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	deskwin.NotifyPopoutWindows(&a.App)
}

// setWindowVibrancy 切换窗口毛玻璃并落盘偏好；底层窗口经 setVibrancy 钩子同步系统材质。
func (a *app) setWindowVibrancy(on bool) {
	if a.Prefs.Vibrancy != nil && *a.Prefs.Vibrancy == on {
		return
	}
	v := on
	a.Prefs.Vibrancy = &v
	a.SavePreferences()
	if a.Host.SetVibrancy != nil {
		a.Host.SetVibrancy(on)
	}
	a.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
}

// setFontSmoothingPreference 切换 macOS 字体平滑偏好、同步应用域 NSUserDefaults 并提示重启生效。
func (a *app) setFontSmoothingPreference(on bool, restartToast string) {
	if a.Prefs.FontSmoothingEnabled() == on {
		return
	}
	v := on
	a.Prefs.FontSmoothing = &v
	a.SavePreferences()
	if a.Host.SetFontSmoothing != nil {
		a.Host.SetFontSmoothing(on)
	}
	if restartToast != "" {
		a.PushToast(ui.Toast{Title: restartToast})
	}
	a.Signals.Notify(kit.DomainSettings)
}

// validateSafeExternalURL 严格校验外链协议，仅放行具备有效 Host 的 http:// 与 https://，拦截 file://、smb://、UNC 与脚本协议。
func validateSafeExternalURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("empty external url")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "", fmt.Errorf("blocked unsafe external url: %q", trimmed)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid external url: %w", err)
	}
	if scheme := strings.ToLower(strings.TrimSpace(u.Scheme)); scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("blocked unsafe url scheme %q: only http/https allowed", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("invalid external url without host: %q", trimmed)
	}
	return trimmed, nil
}
func (a *app) defaultOpenExternalURL(rawURL, _ string, _ bool) error {
	cleanURL, err := validateSafeExternalURL(rawURL)
	if err != nil {
		return err
	}
	if a.OpenExternalURL != nil {
		return a.OpenExternalURL(cleanURL)
	}
	if a.mainWin.Load() != nil {
		return mygo.Shell.OpenExternal(cleanURL)
	}
	return nil
}
func (a *app) hasAnyWindowFocused() bool {
	return (a.Host.IsWindowFocused != nil && a.Host.IsWindowFocused()) || a.HasFocusedPopoutAtomic()
}

func (a *app) renderBackdropLayer(scope string) {
	if a.buildBackdropLayer != nil {
		a.buildBackdropLayer(scope)
	}
}
func (a *app) resolveActiveRailPage(m locales.Messages) stateplugins.RailPageContributor {
	mainWin := a.MainWindow()
	if a.AgentRuntime.SidebarNav.IsExtensions() {
		mainWin.ActivePluginRailPage = ""
		return nil
	}
	if mainWin.ActivePluginRailPage != "" && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		if rc := a.RT.Ext.Plugins.RailPageContributorFor(mainWin.ActivePluginRailPage, m); rc != nil {
			return rc
		}
	}
	mainWin.ActivePluginRailPage = ""
	return nil
}
func (a *app) watchDomains(domains ...kit.UIDomain) {
	for _, d := range domains {
		_ = a.Signals.Watch(d)
	}
}
func boolToFloat32(b bool) float32 {
	if b {
		return 1
	}
	return 0
}
func (a *app) openURL(rawURL, sessionID string, forceExternal bool) error {
	return shellbuiltin.OpenURL(&a.App, rawURL, sessionID, forceExternal, a.defaultOpenExternalURL)
}

func (a *app) initScreenHost(pluginRT *pluginruntime.Runtime, dataDir string) {
	mediaStore := sessionops.PluginMediaStore{DataDir: dataDir}
	a.screenHost = screenhost.New(screenhost.Config{
		UsePointerCursor: func() bool {
			a.Signals.Watch(kit.DomainSettings)
			return a.Prefs.UsePointerCursorEnabled()
		},
		DataDir: dataDir, LifeCtx: func() context.Context { return a.RT.LifeCtx }, PostUI: a.RT.PostUI, ReduceMotion: a.WatchReduceMotion,
		SaveMedia: func(ctx context.Context, mime string, data []byte) (string, error) {
			return mediaStore.Save(ctx, sessionops.ScreenCaptureMediaSessionID, mime, data)
		},
		ReadMedia: func(_ context.Context, mediaRef string) (string, []byte, error) {
			absPath, mimeType, err := mediaStore.ResolveMediaFile(mediaRef)
			if err != nil {
				return "", nil, err
			}
			if info, err := os.Stat(absPath); err != nil {
				return "", nil, err
			} else if info.Size() > sessionops.MaxPluginMediaBytes {
				return "", nil, errors.New("media object exceeds 16 MiB limit")
			}
			raw, err := os.ReadFile(absPath)
			return mimeType, raw, err
		},
		WriteClipboardText: a.Host.WriteClipboardText, WriteClipboardImage: a.Host.WriteClipboardImage, OnShortcutTriggered: pluginRT.SendShortcutTriggered,
	})
	if a.MainWindow().OnboardingOpen {
		a.screenHost.SetShortcutsSuspended(true)
	}
}
