// runtime_ui.go 负责插件面渲染桥接、浮层态判断、主窗焦点刷新、采屏宿主初始化与生命周期事件转发。
package shell

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskbridge "plume/internal/app/desktop/bridge"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/shell/screenhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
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
	menuInMain := a.SessionList.Menu != nil && (a.SessionList.Menu.WindowID == "" || a.SessionList.Menu.WindowID == state.MainWindowID)
	pickerInMain := a.Workspace.ProjectPickerOpen && (a.Workspace.ProjectPickerWindowID == "" || a.Workspace.ProjectPickerWindowID == state.MainWindowID)
	branchInMain := a.Workspace.BranchMenuOpen && (a.Workspace.BranchMenuWindowID == "" || a.Workspace.BranchMenuWindowID == state.MainWindowID)
	return menuInMain || mainWin.HasSessionDialog() || a.Workspace.ProjectMenu != nil ||
		a.SessionList.ProjectSortMenuOpen || a.SessionList.Shortcuts.HasOverlay() ||
		pickerInMain || branchInMain ||
		mainWin.HasAnyPanePopoverOpen() ||
		mainWin.NotifyOpen || a.extUI.HasFooterPopoverOpen() ||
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
	if !ok || a.web == nil || a.web.Service() == nil {
		return
	}
	_, _, _, newWV := a.panelCtrl.ResolveWebViewTarget(tabID, nil)
	a.web.SyncPanelSurfaceMount(pluginID, surfaceID, synced, windowID, popout, newWV)
}

func (a *app) hasAnyWindowFocused() bool {
	return (a.Host.IsWindowFocused != nil && a.Host.IsWindowFocused()) || a.HasFocusedPopoutAtomic()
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
			raw, err := sessionops.ReadBoundedDeviceMediaBytes(absPath)
			return mimeType, raw, err
		},
		WriteClipboardText: a.Host.WriteClipboardText, WriteClipboardImage: a.Host.WriteClipboardImage, OnShortcutTriggered: pluginRT.SendShortcutTriggered,
		IssueGesture: a.pluginUIMgr.NewActivePluginGestureIssuer(pluginRT.InstanceGeneration),
	})
	if a.MainWindow().OnboardingOpen {
		a.screenHost.SetShortcutsSuspended(true)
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

func (a *app) publishObservation(topic, sessionID string, payload any) {
	if a == nil {
		return
	}
	if rt := a.pluginRT.Load(); rt != nil {
		rt.PublishObservationPayload(topic, sessionID, payload)
	}
}

func (a *app) publishAssistantDelta(sessionID, delta string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" || delta == "" {
		return
	}
	rt := a.pluginRT.Load()
	if rt == nil {
		return
	}
	hub := rt.ObservationHub()
	if hub == nil {
		rt.PublishObservationEvent("assistant.delta", sid, delta, true)
		return
	}
	var payload json.RawMessage
	if tid := a.activeTurnID(sid); tid != "" {
		payload, _ = json.Marshal(map[string]string{"turnId": tid})
	}
	hub.Publish(pluginapi.SessionEventBody{Event: "draft.assistant.delta", SessionID: sid, Draft: delta, Payload: payload})
}

func (a *app) activeTurnID(sessionID string) string {
	if a == nil || a.turns == nil {
		return ""
	}
	return a.turns.ActiveTurnID(sessionID)
}

// publishTurnStarted 在后台安全广播回合开始观察载荷并通知定时任务与浏览器宿主（严禁访问非线程安全 UI 状态）。
func (a *app) publishTurnStarted(sessionID, parentID, _ string) {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return
	}
	a.collab.Scheduled().OnTurnStarted(sid)
	a.web.OnTurnStarted(sid)
	a.publishObservation("turn.started", sid, pluginruntime.SessionLifecyclePayload{
		TurnID:   a.activeTurnID(sid),
		ParentID: strings.TrimSpace(parentID),
	}.WithTimestamp(time.Now()))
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
		TurnID:    a.activeTurnID(sid),
		Outcome:   capabilities.NormalizeHookOutcome(outcome),
	})
	a.sessions.OnWorktreeTurnFinished(sid)
	a.collab.Scheduled().OnTurnFinished(rt, sid, outcome)
	a.web.OnTurnFinished(sid)
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}
