// plugin_runtime_wire.go 提供零 *state.App 耦合的纯后端插件装配入口 wirePluginBackendRuntime，
// 并将双层 UI 槽位、工具行规则、命令/提及、HostAction 与供应商 UI 刷新接入桌面壳层。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	deskweb "plume/internal/app/desktop/bridge/web"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	mcpstore "plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/commands"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	opsessioncards "plume/internal/plugin/builtin/ops/sessioncards"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	turnengine "plume/internal/plugin/engine"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
)

// RegisterBuiltinContractPlugins 将全部纯契约内置插件经 InMemoryTransport 注册进插件微内核。
// 首次激活 plume.session-status-cards 与 plume.review 时，读取旧 Prefs 配置作为一次性种子迁入插件 KV。
func RegisterBuiltinContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	var errs []error
	var cardsSeed *opsessioncards.Settings
	var reviewSeed *collabreview.Settings
	if a != nil {
		var savedCards opsessioncards.Settings
		if err := a.Prefs.LoadPluginSettings(opsessioncards.PluginID, &savedCards); err == nil &&
			(savedCards.ShowTimer != nil || savedCards.ClearDoneOnView != nil) {
			cardsSeed = &savedCards
		}
		var savedReview collabreview.Settings
		if err := a.Prefs.LoadPluginSettings(collabreview.PluginID, &savedReview); err == nil &&
			strings.TrimSpace(string(savedReview.DefaultEffort)) != "" {
			reviewSeed = &savedReview
		}
	}
	cardsManifest, cardsRun := opsessioncards.ContractSpec(
		pluginapi.Identity{ID: opsessioncards.PluginID, Version: "1.0.0"},
		cardsSeed,
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  cardsManifest,
		RunStream: cardsRun,
	}); err != nil {
		errs = append(errs, err)
	}
	usageManifest, usageRun, usageFiles := opsusage.ContractSpec(
		pluginapi.Identity{ID: opsusage.PluginID, Version: "1.0.0"},
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  usageManifest,
		RunStream: usageRun,
		UIFiles:   usageFiles,
	}); err != nil {
		errs = append(errs, err)
	}
	reviewManifest, reviewRun := collabreview.ContractSpec(
		pluginapi.Identity{ID: collabreview.PluginID, Version: "1.0.0"},
		reviewSeed,
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  reviewManifest,
		RunStream: reviewRun,
	}); err != nil {
		errs = append(errs, err)
	}
	sessionsManifest, sessionsRun := collabsessions.ContractSpec(
		pluginapi.Identity{ID: collabsessions.PluginID, Version: "1.0.0"},
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  sessionsManifest,
		RunStream: sessionsRun,
	}); err != nil {
		errs = append(errs, err)
	}
	if err := registerCollabWorktreeContractPlugins(rt); err != nil {
		errs = append(errs, err)
	}
	if err := registerCollabSubsessionContractPlugins(a, rt); err != nil {
		errs = append(errs, err)
	}
	if err := registerDeviceSurfaceContractPlugins(a, rt); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// initPluginUIManager 构造并绑定隔离 HTML 插件 WebView 管理器及停用卸载回调。
func (a *app) initPluginUIManager(pluginRT *pluginruntime.Runtime, dataDir string) {
	mediaStore := sessionops.PluginMediaStore{DataDir: dataDir}
	a.pluginUIMgr = pluginui.NewManager(pluginui.ManagerConfig{
		Runtime: pluginRT, HostActionFn: a.handlePluginHostAction, ResolveRequestFn: a.resolvePluginUIRequest,
		ResolveMediaFileFn: func(_, _, mediaRef string) (string, string, error) { return mediaStore.ResolveMediaFile(mediaRef) },
		SessionIDFn:        a.RT.CurrentSessionID,
		OnInvalidate:       func() { a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPlugins, kit.DomainPanel, kit.DomainChat) }) },
		OnError:            func(pluginID string, err error) { log.Printf("pluginui %s error: %v", pluginID, err) },
		OnErrorToast:       func(msg string) { a.RT.Dispatch(func() { a.PushToast(ui.Toast{Title: msg, Type: "error"}) }) },
	})
	a.wireDeviceRichNativeViews()
	a.ensureSSHHost(dataDir)
	a.wireDeviceTerminalNativeView()
	a.ensureWebHost(dataDir)
	a.wireDeviceWebNativeView()
	a.initScreenHost(pluginRT, dataDir)
	a.registerCollabChildSessionViews()
	a.pluginUIMgr.BindProtocol()
	pluginRT.SetUIHTMLPublishEventCallback(a.handlePluginHTMLPublishEvent)
	pluginRT.SetOnPluginDisabledCallback(func(id string) {
		if a.screenHost != nil {
			a.screenHost.ClosePlugin(id)
		}
		a.onCollabWorktreePluginDisabled(id)
		a.onCollabSubsessionPluginDisabled(id)
		if svc := a.sshHost.Load(); svc != nil {
			svc.RevokePlugin(id)
		}
		a.revokeWebPlugin(id)
		a.syncBrowserSearchRunner()
		a.RT.Dispatch(func() {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.UnmountPlugin(id)
			}
		})
	})
	pluginRT.SetOnInstanceStoppedCallback(func(id string, instanceGen uint64) {
		if svc := a.sshHost.Load(); svc != nil && instanceGen > 0 {
			svc.RevokeLease(sshhost.Lease{PluginID: id, InstanceGen: instanceGen})
		}
		if svc := a.webHost.Load(); svc != nil && instanceGen > 0 {
			svc.RevokeLease(deskweb.Lease{PluginID: id, InstanceGen: instanceGen})
		}
		a.cancelWebInspectPollersByPlugin(id)
		// 因为 screenhost 实例级全局快捷键与运行中贴图已由 PluginLease 按精确 instanceGen 撤销，
		// 所以实例停止回调不再调用整插件异步清场的 screenHost.ClosePlugin，仅按代际回收原生槽位挂载状态。
		if !shouldClearPluginNativeMountsOnInstanceStopped(instanceGen, pluginRT.InstanceGen(id)) {
			return
		}
		if a.pluginUIMgr != nil {
			a.pluginUIMgr.ClearNativeMounts(id)
		}
	})
}

// shouldClearPluginNativeMountsOnInstanceStopped 判定实例停止回调是否仍需清空插件原生槽位挂载状态。
// 因为插件可能已热重启切换至更新代际（curGen > 0 且 stoppedGen != curGen），此时跳过 ClearNativeMounts，
// 避免旧代际异步停止误伤当前活跃实例；screenhost 实例级快捷键与贴图由 PluginLease 按精确 instanceGen 撤销。
func shouldClearPluginNativeMountsOnInstanceStopped(stoppedGen, curGen uint64) bool {
	if curGen == 0 {
		return true
	}
	return stoppedGen > 0 && stoppedGen == curGen
}

// pluginBackendWireDeps 汇集外部插件纯后端运行时装配所需的底座句柄，编译期严禁持有 *app 或 *state.App。
type pluginBackendWireDeps struct {
	RT          *state.Runtime
	PluginRT    *pluginruntime.Runtime
	Store       *session.Store
	DataDir     string
	ProviderReg *providers.Registry
}

// wirePluginBackendRuntime 装配外部插件纯后端能力宿主、动态 MCP、供应商注册表、观察流转发与会话删除清理，返回幂等反注册闭包。
func wirePluginBackendRuntime(deps pluginBackendWireDeps) func() {
	pluginRT := deps.PluginRT
	if pluginRT == nil {
		return func() {}
	}
	rt := deps.RT
	store := deps.Store
	if store == nil && rt != nil && rt.Data != nil {
		store = rt.Data.Store
	}
	dataDir := strings.TrimSpace(deps.DataDir)
	if dataDir == "" && rt != nil && rt.Data != nil {
		dataDir = strings.TrimSpace(rt.Data.DataDir)
	}
	if rt != nil && rt.Ext != nil {
		rt.Ext.DynamicMCPServers = pluginRT.DynamicMCPServers
		if rt.Ext.ExtBundle != nil && rt.Ext.ExtBundle.MCP != nil {
			rt.Ext.ExtBundle.MCP.SetPluginTransportFactory(pluginRT.PluginMCPTransport)
		}
		rt.Ext.PluginMCPDirs = func() []mcpstore.PluginDir {
			var dirs []mcpstore.PluginDir
			for _, entry := range pluginRT.CatalogSnapshot() {
				if entry.Status == "enabled" {
					dirs = append(dirs, mcpstore.PluginDir{Name: entry.ID, Dir: entry.Dir})
				}
			}
			return dirs
		}
	}
	if rt != nil && rt.Agent != nil {
		pluginRT.BindMCPBridgeAgent(rt.Agent)
	}
	if deps.ProviderReg != nil {
		pluginRT.BindProviderRegistry(deps.ProviderReg)
	}
	unsubObs := func() {}
	if rt != nil && rt.Ext != nil && rt.Ext.Plugins != nil {
		unsubObs = rt.Ext.Plugins.Subscribe(func(ev stateplugins.SessionEvent) {
			switch ev.Kind {
			case stateplugins.EventSessionOpened, stateplugins.EventSessionClosed, stateplugins.EventSessionDeleted,
				stateplugins.EventSessionArchived, stateplugins.EventTurnStarted, stateplugins.EventTurnFinished:
				pluginRT.PublishObservationPayload(string(ev.Kind), ev.SessionID, buildSessionObsPayload(ev))
			}
		})
	}
	unsubStore := func() {}
	unregisterStoreCleanup := func() {}
	if cr := pluginRT.CapRouter(); store != nil && cr != nil {
		unsubStore = store.OnDeleted(func(sessionID string) {
			pluginRT.DeleteSessionMCPBridge(sessionID)
			if err := cr.DeleteSessionData(sessionID); err != nil {
				log.Printf("plugin session data cleanup %s warning: %v", sessionID, err)
			}
		})
		if rt != nil {
			unregisterStoreCleanup = rt.OnClose(unsubStore)
		}
	}
	backendHost := newCapextBackendHost(rt, store, dataDir, deps.ProviderReg)
	pluginRT.BindExtendedCapabilities(backendHost.buildCapextDeps())
	pluginRT.BindHostServices(backendHost.hostServices())
	var cleaned atomic.Bool
	return func() {
		if !cleaned.CompareAndSwap(false, true) {
			return
		}
		unsubObs()
		unregisterStoreCleanup()
		unsubStore()
	}
}

// wirePluginRuntimeV2 在纯后端插件装配之上叠加双层 UI、工具行求值、命令/提及、HostAction 与 UI 能力桥接，返回幂等反注册闭包。
func (a *app) wirePluginRuntimeV2(pluginRT *pluginruntime.Runtime, store *session.Store) func() {
	if a == nil || pluginRT == nil {
		return func() {}
	}
	rt := a.RT
	unregBackend := wirePluginBackendRuntime(pluginBackendWireDeps{
		RT:          rt,
		PluginRT:    pluginRT,
		Store:       store,
		DataDir:     a.DataDir,
		ProviderReg: a.ProviderRegistry,
	})
	extUI := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: a.pluginUIMgr, Surfaces: a.PluginSurfaces, WindowFn: a.mainWin.Load, CatalogVersionFn: pluginRT.CatalogVersion,
		CatalogFn: func() (out []pluginui.ExternalSlotEntry) {
			for _, e := range pluginRT.CatalogSnapshot() {
				for _, slot := range e.UISlots {
					if e.Status == "enabled" {
						out = append(out, pluginui.ExternalSlotEntry{PluginID: e.ID, DisplayName: e.Name, Generation: e.Generation, EnabledOrder: e.EnabledOrder, Slot: slot})
					}
				}
			}
			return out
		},
		OnSlotAction: func(pid, sid, aid, sess string, p map[string]any) {
			dispatchExternalSlotAction(pluginRT, pid, sid, aid, sess, p)
		},
	})
	a.extUI = extUI
	if a.PluginSurfaces != nil {
		pluginRT.Attach(func(surfaces []pluginsurface.Surface) {
			prevStartFP := a.PluginSurfaces.StartPaneFingerprint()
			markChanged := a.PluginSurfaces.SetSurfacesDetectSessionMarkChange(surfaces)
			startChanged := a.PluginSurfaces.StartPaneFingerprint() != prevStartFP
			switch {
			case markChanged && startChanged:
				a.Signals.Notify(kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins)
			case markChanged:
				a.Signals.Notify(kit.DomainSidebar, kit.DomainPlugins)
			case startChanged:
				a.Signals.Notify(kit.DomainPanel, kit.DomainPlugins)
			}
		})
	}
	statusEmitter, unwatchStatus := a.startPluginSessionStatusObserver(pluginRT)
	cmdBridge := &externalCommandMentionBridge{app: a, rt: rt, pluginRT: pluginRT}
	pluginRT.SetOnCatalogChangedCallback(func() {
		cmdBridge.invalidate()
		extUI.InvalidateCatalogCache()
		a.syncScheduledSchedulerState(pluginRT)
		a.syncBrowserSearchRunner()
		if rt != nil {
			rt.Dispatch(func() {
				turnhost.SyncMCPServersForApp(&a.App, false)
				turnhost.InvalidateExtensionsHubCache(&a.App)
				deskwin.RehydrateDeferredPluginPanels(&a.App, &a.desktop.windows, a.CurrentID)
				statusEmitter()
				a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainSettings, kit.DomainPanel)
			})
		}
	})
	statusEmitter()
	unregUI := func() {}
	unregCmd := func() {}
	if rt != nil && rt.Ext != nil && rt.Ext.Plugins != nil {
		unregUI = rt.Ext.Plugins.RegisterExternalContributor(stateplugins.ExternalContributor{ID: "plume.external-ui-adapter", Contributor: extUI})
		unregCmd = rt.Ext.Plugins.RegisterExternalContributor(stateplugins.ExternalContributor{ID: "plume.external-commands-mentions", Contributor: cmdBridge})
	}
	pluginRT.AttachToolLineRules(func(owner string, rules []uischema.ToolLineRule) {
		if copied := slices.Clone(rules); rt != nil {
			rt.PostUI(func() {
				a.PluginSurfaces.SetToolLineRules(owner, copied)
				a.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
			})
		}
	})
	pluginRT.AttachSkinManifests(func(owner string, skins []uischema.SkinManifest) {
		if a.SkinStudio.Store == nil {
			return
		}
		var converted []skinstudio.StudioSkin
		for _, sm := range skins {
			if items, err := skinstudio.ConvertPluginSkinManifest(owner, sm); err != nil {
				log.Printf("plugin skin %s/%s rejected: %v", owner, sm.ID, err)
			} else {
				converted = append(converted, items...)
			}
		}
		a.SkinStudio.Store.SetExternalSkins(owner, converted)
		if rt != nil {
			rt.PostUI(func() { a.Signals.Notify(kit.DomainTheme, kit.DomainPlugins) })
		}
	})
	pluginRT.AttachReplyTransformRules(func(owner string, rules []uischema.ReplyTransformRule) {
		if copied := slices.Clone(rules); rt != nil {
			rt.PostUI(func() {
				a.PluginSurfaces.SetReplyTransformRules(owner, copied)
				a.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
			})
		}
	})
	chattools.SetToolLineEvaluator(func(toolName, lang string, args, details map[string]any) (string, string, string, []chattools.ToolLineExpandField, bool) {
		ev, hit := a.PluginSurfaces.EvalToolLineFor(toolName, lang, args, details)
		var expand []chattools.ToolLineExpandField
		for _, f := range ev.ExpandFields {
			expand = append(expand, chattools.ToolLineExpandField{Label: f.Label, Value: f.Value, Kind: string(f.Kind)})
		}
		return ev.Verb, cmp.Or(ev.Target, ev.Path), ev.Detail, expand, hit
	})
	pluginRT.SetHostActionBridge(a.handlePluginHostAction)
	roleStore := &collabRolePolicyStore{}
	a.bindPluginExtendedCapabilitiesWithRoleStore(pluginRT, store, roleStore)
	unregCollabWT := a.attachCollabWorktreeRuntime(pluginRT)
	unregCollabSub := a.attachCollabSubsessionsRuntime(pluginRT, store, roleStore)
	unregDeviceWeb := a.attachDeviceWebRuntime(store)
	return func() {
		unregDeviceWeb()
		unregCollabSub()
		unregCollabWT()
		unwatchStatus()
		if a.PluginSurfaces != nil {
			pluginRT.Attach(a.PluginSurfaces.SetSurfaces)
		}
		unregUI()
		unregCmd()
		unregBackend()
		chattools.SetToolLineEvaluator(nil)
	}
}

func (a *app) wirePluginProviders(pluginRT *pluginruntime.Runtime) {
	if a == nil || pluginRT == nil {
		return
	}
	provReg, rt := providers.NewRegistry(setproviders.EnsureProviderStore(&a.App)), a.RT
	a.ProviderRegistry = provReg
	if rt != nil {
		pluginRT.SetProvidersChangedCallback(func(_ string) {
			rt.Dispatch(func() { setproviders.SyncPluginProviders(&a.App, &a.settings.providers) })
		})
		pluginRT.SetEngineCommandsChangedCallback(func(_ string) { rt.Dispatch(func() {}) })
		if rt.Agent != nil {
			pluginRT.BindMCPBridgeAgent(rt.Agent)
		}
	}
	pluginRT.BindProviderRegistry(provReg)
	if a.turns != nil {
		a.turns.EngineRunner = turnengine.NewRuntimeRunner(pluginRT)
	}
	setproviders.SyncPluginProviders(&a.App, &a.settings.providers)
}
func dispatchExternalSlotAction(pluginRT *pluginruntime.Runtime, pluginID, slotID, actionID, sessionID string, payload map[string]any) {
	gen, vals := "", make(map[string]json.RawMessage, len(payload)+1)
	for _, e := range pluginRT.CatalogSnapshot() {
		if e.ID == pluginID {
			gen = e.Generation
			break
		}
	}
	for k, v := range payload {
		if raw, err := json.Marshal(v); err == nil {
			vals[k] = raw
		}
	}
	if sessionID != "" {
		if raw, err := json.Marshal(sessionID); err == nil {
			vals["sessionId"] = raw
		}
	}
	slotKind := cmp.Or(map[string]uischema.SlotKind{"quote": uischema.SlotReplyAction, "queue": uischema.SlotComposerItem}[actionID], uischema.SlotSessionToolbar)
	ev := uischema.ActionEvent{
		DocumentID:   slotID,
		Slot:         slotKind,
		Revision:     1,
		ActionID:     actionID,
		Values:       vals,
		GestureToken: fmt.Sprintf("slot-%d", time.Now().UnixNano()),
	}
	if err := pluginRT.OnAction(pluginID, gen, ev); err != nil {
		log.Printf("plugin slot action %s/%s failed: %v", pluginID, actionID, err)
	}
}

// handlePluginHostAction 统一处理隔离 HTML 视图与原生槽位的宿主动作，所有 UI 状态访问均经 RT.CallUI 切回主线程。
func (a *app) handlePluginHostAction(ctx context.Context, pluginID string, act uischema.HostAction) (json.RawMessage, error) {
	if a == nil || a.RT == nil {
		return nil, errors.New("host runtime unavailable")
	}
	if err := act.Validate(); err != nil {
		return nil, err
	}
	pstr := func(keys ...string) string {
		for _, k := range keys {
			if s, _ := act.Payload[k].(string); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	if act.Kind == uischema.HostActionPickDirectory {
		var dlg func(mygo.OpenDialogOptions) ([]string, error)
		if !a.RT.CallUI(ctx, func() { dlg = a.Host.OpenDirDialog }) {
			return nil, uiDispatchErr(ctx)
		}
		if dlg == nil {
			return nil, errors.New("directory dialog unavailable")
		}
		paths, err := dlg(mygo.OpenDialogOptions{Title: cmp.Or(pstr("title"), "Select Directory"), Directory: true})
		if err != nil {
			return nil, err
		}
		var picked string
		if len(paths) > 0 && paths[0] != "" {
			picked = paths[0]
			if a.screenHost != nil {
				if err := a.screenHost.AllowExportDir(pluginID, picked); err != nil {
					return nil, err
				}
			}
			if svc := a.sshHost.Load(); svc != nil {
				if err := svc.AuthorizeLocalDir(pluginID, picked); err != nil {
					return nil, err
				}
			}
		}
		return marshalHostActionJSON(map[string]any{"path": picked, "paths": paths, "cancelled": picked == ""})
	}
	res, actErr := map[string]any{"ok": true}, error(nil)
	if !a.RT.CallUI(ctx, func() {
		target, sid := strings.TrimSpace(act.Target), cmp.Or(strings.TrimSpace(act.Target), pstr("sessionId"))
		switch act.Kind {
		case uischema.HostActionNotify:
			t := map[string]string{"success": "success", "warning": "warning", "warn": "warning", "error": "error"}[strings.ToLower(pstr("type", "level"))]
			a.PushToast(ui.Toast{Title: cmp.Or(pstr("title", "message"), target, pluginID), Description: pstr("body", "description"), Type: cmp.Or(t, "info")})
		case uischema.HostActionOpenSession:
			a.sessions.OpenSession(sid)
			res["sessionId"] = sid
		case uischema.HostActionOpenExternal:
			rawURL := cmp.Or(target, pstr("url"))
			actErr, res["url"] = a.openURL(rawURL, pstr("sessionId"), true), rawURL
		case uischema.HostActionOpenPanel:
			panelTarget := cmp.Or(target, pstr("panel", "kind"))
			if handled, hErr := a.handleCollabOpenPanelAction(pluginID, panelTarget, act.Payload, res); handled {
				actErr = hErr
				break
			}
			if strings.EqualFold(panelTarget, "file_preview") {
				rawPath := pstr("path", "targetPath")
				if rawPath == "" {
					actErr = errors.New("file_preview requires non-empty path")
					break
				}
				resolvedPath, err := a.resolveHostFilePreviewPath(pstr("sessionId"), rawPath)
				if err != nil {
					actErr = err
					break
				}
				panelpreview.OpenFilePreview(&a.App, &a.panels.preview, resolvedPath)
				res["panel"], res["path"] = "file_preview", resolvedPath
				break
			}
			if a.openHostRailPageIfRegistered(pluginID, panelTarget) {
				res["panel"] = panelTarget
				break
			}
			kind := a.resolveHostPanelKind(pluginID, panelTarget)
			panelframe.LaunchPanelKind(&a.App, &a.panels.frame, kind)
			res["panel"] = string(kind)
		case uischema.HostActionClosePanel:
			a.closeHostPanelTarget(pluginID, cmp.Or(target, pstr("panel", "kind")))
		case uischema.HostActionDraftInSession:
			a.handleDraftInSessionHostAction(sid, pstr("text"), act)
			res["sessionId"] = sid
		case uischema.HostActionSend:
			if text := pstr("text"); text == "" {
				actErr = errors.New("send requires non-empty text")
			} else {
				var turnID string
				turnID, actErr = a.sendToSessionOnUI(sid, text, commands.DeliveryDefault)
				res["sessionId"], res["turnId"] = sid, turnID
			}
		case uischema.HostActionSetBadge:
			cnt := parseHostBadgeCount(act.Payload)
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.SetSlotBadge(pluginID, target, cnt)
			}
			res["kind"], res["target"], res["count"] = string(act.Kind), target, cnt
		case uischema.HostActionSetTitle:
			title := pstr("title", "text", "label")
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.SetSlotTitle(pluginID, target, title)
			}
			res["kind"], res["target"], res["title"] = string(act.Kind), target, title
		case uischema.HostActionSetUnread:
			unread := parseHostBool(act.Payload, "unread", "value")
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.SetSlotUnread(pluginID, target, unread)
			}
			res["kind"], res["target"], res["unread"] = string(act.Kind), target, unread
		case uischema.HostActionResize:
			res["kind"] = string(act.Kind)
		default:
			actErr = fmt.Errorf("unsupported host action %q", act.Kind)
		}
	}) {
		return nil, uiDispatchErr(ctx)
	}
	if actErr != nil {
		return nil, actErr
	}
	return marshalHostActionJSON(res)
}
func (a *app) sendToSessionOnUI(sessionID, text string, deliver commands.Delivery) (string, error) {
	if a == nil || a.turns == nil {
		return "", errors.New("turn controller unavailable")
	}
	sid := strings.TrimSpace(sessionID)
	v, allowCreate := a.CurrentView(), sid == ""
	if sid == "" {
		sid = a.CurrentID
	} else if v = a.Views[sid]; v == nil {
		if a.Views == nil {
			a.Views = map[string]*state.SessionView{}
		}
		v = &state.SessionView{Id: sid, GroupExpanded: map[string]bool{}, QnavHovered: -1}
		a.Views[sid] = v
	}
	if _, ok := a.ModelForSession(sid); !ok {
		return "", errors.New("no available model for target session")
	}
	a.turns.SendMessageToViewWithDelivery(v, allowCreate, text, nil, nil, deliver, deliver == commands.DeliveryFollowUp)
	if v != nil && len(v.Messages) > 0 {
		return fmt.Sprintf("turn-%s-%d", cmp.Or(v.Id, sid), v.Messages[len(v.Messages)-1].Id), nil
	}
	return fmt.Sprintf("turn-%s-%d", sid, time.Now().UnixNano()), nil
}

var hostPanelKindByName = map[string]state.PanelTabKind{
	"files":    state.PanelFiles,
	"git":      state.PanelGit,
	"terminal": state.PanelTerminal,
	"tasks":    state.PanelTasks,
	"trace":    state.PanelTrace,
}

func (a *app) resolveHostPanelKind(pluginID, target string) state.PanelTabKind {
	if k, ok := hostPanelKindByName[strings.ToLower(strings.TrimSpace(target))]; ok {
		return k
	}
	if !strings.HasPrefix(target, "ext:") && pluginID != "" && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		ext := "ext:" + pluginID + ":" + target
		if a.RT.Ext.Plugins.PanelTabContributorFor(ext, locales.Messages{}) != nil {
			return state.PanelTabKind(ext)
		}
	}
	return state.PanelTabKind(target)
}
func (a *app) closeHostPanelTarget(pluginID, target string) {
	if target == "" && a.Panels.PanelOpen {
		panelframe.TogglePanel(&a.App, &a.panels.frame)
		return
	}
	for _, tab := range slices.Clone(a.Panels.PanelTabs) {
		if tab != nil && (string(tab.Kind) == target || string(tab.Kind) == "ext:"+pluginID+":"+target) {
			panelframe.ClosePanelTab(&a.App, &a.panels.frame, tab.Id)
		}
	}
}
