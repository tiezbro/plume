// runtime_ui.go 负责插件面渲染桥接、浮层态判断、主窗焦点刷新、主题/毛玻璃外观控制与 Magpie 网关切换。
package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskbridge "plume/internal/app/desktop/bridge"
	deskweb "plume/internal/app/desktop/bridge/web"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	setdialog "plume/internal/app/settings/dialog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/screenhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/icons"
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
	menuInMain := a.SessionList.Menu != nil && (a.SessionList.Menu.WindowID == "" || a.SessionList.Menu.WindowID == state.MainWindowID)
	pickerInMain := a.Workspace.ProjectPickerOpen && (a.Workspace.ProjectPickerWindowID == "" || a.Workspace.ProjectPickerWindowID == state.MainWindowID)
	branchInMain := a.Workspace.BranchMenuOpen && (a.Workspace.BranchMenuWindowID == "" || a.Workspace.BranchMenuWindowID == state.MainWindowID)
	return menuInMain || mainWin.HasSessionDialog() || a.Workspace.ProjectMenu != nil ||
		a.SessionList.ProjectSortMenuOpen || a.SessionList.Shortcuts.HasOverlay() ||
		pickerInMain || branchInMain ||
		mainWin.HasAnyPanePopoverOpen() ||
		mainWin.NotifyOpen || a.SkinStudio.QuickPopoverOpen ||
		a.panelCtrl.HasAddMenuOpen() ||
		a.Composer.QuotePreviewID != "" || a.Composer.Ac.Open ||
		mainWin.EnvCard.HasOpenMenu() || mainWin.EnvCard.OverlayOpen ||
		a.AgentRuntime.Workflow.HasOpenPopover() ||
		a.hasOpenPreviewTreePopover() || mainWin.EnvRuntime.HasOpenMenu() ||
		(mainWin.ActivePluginRailPage != "" && a.extUI.HasRailPageOverlay(mainWin.ActivePluginRailPage)) ||
		panelframe.HasDiagnosticsPopoverOpen(&a.App) ||
		panelframe.HasDiagnosticsModalOpen(&a.App)
}

func (a *app) hasOpenPreviewTreePopover() bool {
	if !a.panelCtrl.IsPanelOpen() {
		return false
	}
	ref, ok := a.panelCtrl.ActiveTab()
	return ok && ref.Kind == string(state.PanelPreview) && panelpreview.HasOpenTreePopover(&a.panels.preview, ref.ID)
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
	for _, id := range a.panelCtrl.MainTabIDsByKind(state.PanelPreview) {
		panelpreview.RefreshTabIfChanged(&a.App, &a.panels.preview, id)
	}
	for _, ref := range deskwin.PopoutTabRefs(&a.desktop.windows) {
		if ref.Kind == string(state.PanelPreview) {
			panelpreview.RefreshTabIfChanged(&a.App, &a.panels.preview, ref.ID)
		}
	}
	if a.pluginUIMgr != nil {
		a.pluginUIMgr.DispatchHostEventToSlot(pluginapi.UISlotPage, "", "host.window_focused", nil)
		a.pluginUIMgr.DispatchHostEventToSlot(pluginapi.UISlotPageSidebar, "", "host.window_focused", nil)
	}
	a.Signals.Notify(kit.DomainPlugins)
}

func (a *app) onPanelTabMountSeq(tabID int, kind, windowID string, popout bool, mountSeq uint64) {
	if a == nil || a.extUI == nil {
		return
	}
	pluginID, surfaceID, synced, ok := a.extUI.SyncPanelMountSeq(tabID, kind, windowID, mountSeq)
	if !ok {
		return
	}
	if svc := a.webHost.Load(); svc != nil {
		_, _, _, newWV := a.panelCtrl.ResolveWebViewTarget(tabID, nil)
		svc.SyncSurfaceMountSeq(a.webLease(pluginID), surfaceID, true, synced, windowID, popout, newWV)
	}
}

func (a *app) syncPopoutPanelsForCWD(cleanScope string) {
	if cleanScope == "" {
		return
	}
	s := &a.App
	overlaps := func(dir string) bool {
		if dir == "" {
			return false
		}
		aDir, bDir := filepath.Clean(cleanScope), filepath.Clean(dir)
		if aDir == bDir {
			return true
		}
		if r, err := filepath.Rel(aDir, bDir); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return true
		}
		if r, err := filepath.Rel(bDir, aDir); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return true
		}
		return false
	}
	for _, ref := range deskwin.PopoutTabRefs(&a.desktop.windows) {
		if ref.Owner.SessionID == s.CurrentID {
			continue
		}
		switch state.PanelTabKind(ref.Kind) {
		case state.PanelFiles:
			if cwd := s.SessionCWD(ref.Owner.SessionID); overlaps(cwd) {
				var extra []string
				if proj := s.ProjectForSession(ref.Owner.SessionID); proj != nil {
					extra = proj.ExtraFolders()
				}
				panelfiles.RebindTab(s, &a.panels.files, ref.ID, cwd, extra, true)
			}
		case state.PanelGit:
			if cwd := s.SessionCWD(ref.Owner.SessionID); overlaps(cwd) {
				panelgit.RefreshTab(s, &a.panels.git, ref.ID, cwd, true)
			}
		case state.PanelPreview:
			panelpreview.RefreshTabIfChanged(s, &a.panels.preview, ref.ID)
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
	deskwin.NotifyPopoutWindowsWithHost(&a.App, &a.desktop.windows)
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
func (a *app) resolveActiveRailPageID() string {
	mainWin := a.MainWindow()
	if a.AgentRuntime.SidebarNav.IsExtensions() {
		mainWin.ActivePluginRailPage = ""
		return ""
	}
	if mainWin.ActivePluginRailPage != "" && a.extUI != nil && a.extUI.HasRailPage(mainWin.ActivePluginRailPage) {
		return mainWin.ActivePluginRailPage
	}
	mainWin.ActivePluginRailPage = ""
	return ""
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
	return a.routeOpenURL(rawURL, sessionID, forceExternal)
}

// routeOpenURL 统一执行外链与本地单 .html 协议白名单检查，按优先级路由 LinkOpeners 并绝不将非 http/https 交给 OpenExternal。
func (a *app) routeOpenURL(rawURL, sessionID string, forceExternal bool) error {
	_, isLocal, err := deskweb.ValidateOpenURLScheme(rawURL)
	if err != nil {
		return err
	}
	if isLocal && forceExternal {
		return &deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
	}
	if a != nil && a.extUI != nil {
		if handled, oErr := a.extUI.OpenLink(rawURL, sessionID, forceExternal); handled {
			return oErr
		}
	}
	if isLocal {
		return &deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
	}
	return a.defaultOpenExternalURL(rawURL, sessionID, forceExternal)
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
		IssueGesture: a.pluginUIMgr.NewActivePluginGestureIssuer(pluginRT.InstanceGeneration),
	})
	if a.MainWindow().OnboardingOpen {
		a.screenHost.SetShortcutsSuspended(true)
	}
}

func normalizeHookOutcome(raw string) pluginapi.HookOutcome {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(pluginapi.OutcomeCancelled), "canceled":
		return pluginapi.OutcomeCancelled
	case string(pluginapi.OutcomeFailed), "error", "max_turns", "stalled":
		return pluginapi.OutcomeFailed
	default:
		return pluginapi.OutcomeCompleted
	}
}

func (a *app) lifecycleCtx() context.Context {
	if a != nil && a.RT != nil && a.RT.LifeCtx != nil {
		return a.RT.LifeCtx
	}
	return context.Background()
}

func (a *app) publishLifecycle(ev pluginapi.HookEvent) {
	if a == nil {
		return
	}
	if rt := a.pluginRT.Load(); rt != nil {
		rt.PublishLifecycle(a.lifecycleCtx(), ev)
	}
}

func (a *app) publishSessionLifecycle(kind, sessionID, paneID string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	switch strings.TrimSpace(kind) {
	case string(pluginapi.EventSessionOpened):
		a.publishSessionOpened(sid)
	case string(pluginapi.EventSessionClosed):
		a.publishSessionClosed(sid)
	case "pane.focus_changed":
		a.publishPaneFocusChanged(sid, paneID, a.SessionCWD(sid))
	}
}

func (a *app) publishSidebarSessionLifecycle(kind, sessionID, _, projectID, cwd string, deleted, archived bool) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	switch strings.TrimSpace(kind) {
	case string(pluginapi.EventSessionDeleted):
		a.publishSessionDeleted(sid)
	case string(pluginapi.EventSessionArchived):
		a.publishSessionArchived(sid, projectID, cwd, archived)
	case string(pluginapi.EventSessionOpened):
		a.publishSessionOpened(sid)
	case string(pluginapi.EventSessionClosed):
		a.publishSessionClosed(sid)
	default:
		if deleted {
			a.publishSessionDeleted(sid)
		}
	}
}

func (a *app) publishSessionOpened(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	rt := a.pluginRT.Load()
	a.publishLifecycle(pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, SessionID: sid})
	a.onCollabWorktreeSessionOpened(rt, sid)
}

func (a *app) publishSessionClosed(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	a.publishLifecycle(pluginapi.HookEvent{Name: pluginapi.EventSessionClosed, SessionID: sid})
}

func (a *app) publishSessionArchiveOrDelete(sessionID string, deleted, wasArchived bool) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	if deleted {
		a.publishSessionDeleted(sid)
		return
	}
	if !wasArchived {
		projectID := ""
		if sum, ok := a.FindSession(sid); ok {
			projectID = sum.ProjectID
		}
		a.publishSessionArchived(sid, projectID, a.SessionCWD(sid), true)
	}
}

func (a *app) publishSessionArchived(sessionID, projectID, cwd string, archived bool) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	if archived {
		a.publishLifecycle(pluginapi.HookEvent{Name: pluginapi.EventSessionArchived, SessionID: sid})
	} else if rt := a.pluginRT.Load(); rt != nil {
		// 恢复归档不触发 session.archived 清理钩子，仅以 archived=false 通知观察流与工作树恢复器。
		f := false
		rt.PublishObservationPayload(string(pluginapi.EventSessionArchived), sid, pluginruntime.SessionLifecyclePayload{
			Archived: &f,
		}.WithTimestamp(time.Now()))
	}
	a.handleWorktreeSessionArchived(sid, projectID, cwd, archived)
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}

func (a *app) publishSessionDeleted(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	rt := a.pluginRT.Load()
	a.publishLifecycle(pluginapi.HookEvent{Name: pluginapi.EventSessionDeleted, SessionID: sid})
	a.onCollabWorktreeSessionDeleted(rt, sid)
	a.onBrowserSessionDeleted(sid)
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}

// publishTurnStarted 在后台安全广播回合开始观察载荷并标记定时任务运行态（严禁访问非线程安全 UI 状态）。
func (a *app) publishTurnStarted(sessionID, parentID, _ string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	a.scheduledRunning.Store(sid, true)
	a.onBrowserTurnStarted(sid)
	if rt := a.pluginRT.Load(); rt != nil {
		rt.PublishObservationPayload("turn.started", sid, pluginruntime.SessionLifecyclePayload{ParentID: strings.TrimSpace(parentID)}.WithTimestamp(time.Now()))
	}
}

func (a *app) publishTurnFinished(sessionID, outcome string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	rt := a.pluginRT.Load()
	a.publishLifecycle(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: sid,
		Outcome:   normalizeHookOutcome(outcome),
	})
	a.onCollabWorktreeTurnFinished(rt, sid, outcome)
	if svc := a.webHost.Load(); svc != nil {
		svc.BrowserManager().OnTurnFinished(sid)
	}
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}

func (a *app) publishPaneFocusChanged(sessionID, paneID, cwd string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	if rt := a.pluginRT.Load(); rt != nil {
		rt.PublishObservationPayload("pane.focus_changed", sid, map[string]any{
			"sessionId": sid,
			"paneId":    strings.TrimSpace(paneID),
			"cwd":       strings.TrimSpace(cwd),
		})
	}
}

func (a *app) collectStartPanePlugins(sessionID, _ string, m locales.Messages) state.StartPanePluginSnapshot {
	var snap state.StartPanePluginSnapshot
	if a == nil || a.RT == nil {
		return snap
	}
	sid := strings.TrimSpace(sessionID)
	if a.isPluginEnabled("plume.subagents") && a.RT.Collab != nil && a.RT.Collab.Tasks() != nil && sid != "" {
		for _, t := range a.RT.Collab.Tasks().ListForParent(sid) {
			if !isSubagentCapsuleRecord(t) {
				continue
			}
			title := cmp.Or(strings.TrimSpace(t.Description), "@"+strings.TrimSpace(t.Agent))
			elapsed := ""
			if t.StartedAt > 0 {
				endMs := time.Now().UnixMilli()
				if t.FinishedAt > 0 {
					endMs = t.FinishedAt
				}
				if diffMs := endMs - t.StartedAt; diffMs >= 1000 {
					elapsed = (time.Duration(diffMs) * time.Millisecond).Round(time.Second).String()
				}
			}
			snap.Subagents = append(snap.Subagents, state.StartPaneSubagentItem{
				TaskID: t.ID, SessionID: t.ChildSessionID, Agent: strings.TrimSpace(t.Agent),
				Title: title, Running: t.State.IsActive(), Status: string(t.State), Elapsed: elapsed,
			})
		}
	}
	if a.extUI != nil {
		seen := map[string]struct{}{}
		for _, spec := range a.extUI.RailPages(m) {
			id := strings.TrimSpace(spec.ID)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			ic := spec.Icon
			if ic == nil {
				ic = icons.Puzzle
			}
			snap.RailPages = append(snap.RailPages, state.StartPaneRailPageItem{
				ID:    id,
				Title: cmp.Or(strings.TrimSpace(spec.Title), id),
				Icon:  ic,
			})
		}
	}
	return snap
}

func (a *app) openRailPage(pageID string) {
	if a == nil || strings.TrimSpace(pageID) == "" {
		return
	}
	a.OpenPluginRailPage(strings.TrimSpace(pageID))
	a.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
}

func (a *app) openPluginSlot(pluginID, slotID string) {
	slot := strings.TrimSpace(slotID)
	if a == nil || slot == "" {
		return
	}
	if a.extUI != nil {
		nav := pluginui.StartPaneNavigator{
			OpenRailPage:  a.openRailPage,
			OpenPanelKind: func(kind string) { panelframe.LaunchPanelKind(&a.App, &a.panels.frame, state.PanelTabKind(kind)) },
			OpenSession:   a.sessions.OpenSession,
			OpenURL:       func(rawURL string) { _ = a.openURL(rawURL, a.ActiveSessionID(), false) },
		}
		if a.extUI.NavigateStartPaneTarget(pluginui.StartPaneTarget{PluginID: pluginID, SlotID: slot}, nav) {
			return
		}
	}
	if kind := a.resolveHostPanelKind(pluginID, slot); kind != "" {
		panelframe.LaunchPanelKind(&a.App, &a.panels.frame, kind)
	}
}
