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
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	mcpstore "plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/commands"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	opsessioncards "plume/internal/plugin/builtin/ops/sessioncards"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	turnengine "plume/internal/plugin/engine"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
)

// RegisterBuiltinContractPlugins 将全部纯契约内置插件经 InMemoryTransport 注册进插件微内核。
// 首次激活时读取旧 Prefs 配置作为种子并导入插件 KV，仅在全部确认保存后才消费清理旧字段。
func RegisterBuiltinContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	var errs []error
	var cardsSeed *opsessioncards.Settings
	var reviewSeed *collabreview.Settings
	if a != nil {
		var savedCards opsessioncards.Settings
		if ok, err := a.Prefs.DecodeLegacyPluginSetting(opsessioncards.PluginID, &savedCards); err == nil && ok &&
			(savedCards.ShowTimer != nil || savedCards.ClearDoneOnView != nil) {
			cardsSeed = &savedCards
		}
		var savedReview collabreview.Settings
		if ok, err := a.Prefs.DecodeLegacyPluginSetting(collabreview.PluginID, &savedReview); err == nil && ok &&
			strings.TrimSpace(string(savedReview.DefaultEffort)) != "" {
			reviewSeed = &savedReview
		}
	}
	register := func(spec pluginruntime.BuiltinContractSpec) {
		if err := rt.RegisterBuiltinContractPlugin(spec); err != nil {
			errs = append(errs, err)
		}
	}
	cardsManifest, cardsRun := opsessioncards.ContractSpec(
		pluginapi.Identity{ID: opsessioncards.PluginID, Version: "1.0.0"},
		cardsSeed,
	)
	register(pluginruntime.BuiltinContractSpec{Manifest: cardsManifest, RunStream: cardsRun})
	usageManifest, usageRun := opsusage.ContractSpec(
		pluginapi.Identity{ID: opsusage.PluginID, Version: "1.0.0"},
	)
	register(pluginruntime.BuiltinContractSpec{Manifest: usageManifest, RunStream: usageRun})
	reviewManifest, reviewRun := collabreview.ContractSpec(
		pluginapi.Identity{ID: collabreview.PluginID, Version: "1.0.0"},
		reviewSeed,
	)
	register(pluginruntime.BuiltinContractSpec{Manifest: reviewManifest, RunStream: reviewRun})
	sessionsManifest, sessionsRun := collabsessions.ContractSpec(
		pluginapi.Identity{ID: collabsessions.PluginID, Version: "1.0.0"},
	)
	register(pluginruntime.BuiltinContractSpec{Manifest: sessionsManifest, RunStream: sessionsRun})
	if err := registerCollabWorktreeContractPlugins(rt); err != nil {
		errs = append(errs, err)
	}
	if err := registerCollabSubsessionContractPlugins(a, rt); err != nil {
		errs = append(errs, err)
	}
	if err := registerDeviceSurfaceContractPlugins(resolveAppDataDir(a), rt); err != nil {
		errs = append(errs, err)
	}
	if a != nil {
		if legacy := a.Prefs.LegacyPluginSettings(); len(legacy) > 0 {
			if _, err := rt.ImportLegacyPluginSettings(legacy); err != nil {
				errs = append(errs, err)
			} else {
				a.Prefs.ConsumeLegacyPluginSettings()
				a.SavePreferences()
			}
		}
	}
	return errors.Join(errs...)
}

// initPluginUIManager 构造隔离 HTML/原生视图管理器、登记全部 26 个内置原生视图并绑定停用卸载回调。
func (a *app) initPluginUIManager(pluginRT *pluginruntime.Runtime, dataDir string) error {
	mediaStore := sessionops.PluginMediaStore{DataDir: dataDir}
	a.pluginUIMgr = pluginui.NewManager(pluginui.ManagerConfig{
		Runtime: pluginRT, HostActionFn: a.handlePluginHostAction, ResolveRequestFn: a.resolvePluginUIRequest,
		ResolveMediaFileFn: func(_, _, mediaRef string) (string, string, error) { return mediaStore.ResolveMediaFile(mediaRef) },
		SessionIDFn:        a.RT.CurrentSessionID,
		OnInvalidate: func() {
			a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPlugins, kit.DomainPanel, kit.DomainChat, kit.DomainOverlays) })
		},
		OnError:      func(pluginID string, err error) { log.Printf("pluginui %s error: %v", pluginID, err) },
		OnErrorToast: func(msg string) { a.RT.Dispatch(func() { a.PushToast(ui.Toast{Title: msg, Type: "error"}) }) },
	})
	a.pluginUIMgr.SetOnPanelMetaInvalidate(func() { a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPanel) }) })
	a.ensureSSHHost(dataDir)
	a.ensureWebHost(dataDir)
	a.initScreenHost(pluginRT, dataDir)
	for _, reg := range []func(*pluginui.Manager) error{
		a.registerWorktreeScheduledNativeViews,
		a.registerCollabNativeViews,
		a.registerDeviceSurfacesAndSSHNativeViews,
		a.registerWebAndUsageNativeViews,
	} {
		if err := reg(a.pluginUIMgr); err != nil {
			return err
		}
	}
	a.pluginUIMgr.BindProtocol()
	if a.PluginSurfaces != nil {
		a.PluginSurfaces.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
			return a.pluginUIMgr.IssueDeclarativeGesture(owner, generation, surfaceID, actionID, targetID)
		})
	}
	pluginRT.SetHostActionGestureVerifier(func(pluginID, generation, surfaceID, actionID, targetID, token string) bool {
		return a.pluginUIMgr.VerifyHostActionGesture(pluginID, generation, surfaceID, actionID, targetID, token)
	})
	pluginRT.SetUIHTMLPublishCallback(a.handlePluginHTMLPublishEvent)
	pluginRT.SetHTMLStateSyncCallback(func(pluginID, topic string, payload any) {
		if a.pluginUIMgr != nil {
			a.pluginUIMgr.DispatchHTMLEvent(pluginID, "", topic, payload)
		}
	})
	pluginRT.SetMountSeqProvider(a.pluginUIMgr.CurrentMountSeq)
	pluginRT.SetOnPluginDisabledCallback(func(ev pluginruntime.PluginDisabledEvent) {
		stillDisabled := pluginRT.PluginStateEpoch(ev.PluginID) == ev.StateEpoch && !pluginRT.IsPluginEnabled(ev.PluginID)
		if stillDisabled {
			if a.screenHost != nil {
				a.screenHost.ClosePlugin(ev.PluginID)
			}
			a.onCollabWorktreePluginDisabled(ev.PluginID)
		}
		if svc := a.sshHost.Load(); svc != nil {
			svc.RevokePluginBefore(ev.PluginID, ev.CutoffInstanceGen, stillDisabled)
		}
		a.revokeWebPluginBefore(ev.PluginID, ev.CutoffInstanceGen)
		a.syncBrowserSearchRunner()
		a.RT.Dispatch(func() {
			if a.extUI != nil {
				a.extUI.CleanupPlugin(ev.PluginID, ev.CutoffMountSeq)
			} else if a.pluginUIMgr != nil {
				a.pluginUIMgr.UnmountPlugin(ev.PluginID, ev.CutoffMountSeq)
			}
			if pluginRT.PluginStateEpoch(ev.PluginID) == ev.StateEpoch && !pluginRT.IsPluginEnabled(ev.PluginID) {
				a.closeCollabSubsessionPanelsOnUI(ev.PluginID)
			}
		})
	})
	pluginRT.SetOnInstanceStoppedCallback(func(id string, instanceGen uint64) {
		if a.extUI != nil {
			a.extUI.InvalidateCatalogCache()
		}
		if a.pluginUIMgr != nil {
			a.pluginUIMgr.ClearNativeMounts(id, instanceGen, pluginRT.InstanceGen(id))
		}
	})
	return nil
}

func (a *app) registerPluginInstanceCleanup(pluginID string, instanceGen uint64, name string, cleanup func()) bool {
	if a == nil {
		return false
	}
	rt := a.pluginRT.Load()
	return rt == nil || rt.RegisterInstanceCleanup(pluginID, instanceGen, name, cleanup)
}

func (a *app) syncPanelWebMount(pluginID, surfaceID string, minSeq uint64, winID string, popout bool, newWV func(mygo.WebViewOptions) *mygo.WebView) {
	turnhost.SyncWebHostSurfaceMount(a.webHost.Load(), a.webLease(pluginID), a.registerPluginInstanceCleanup, surfaceID, true, minSeq, winID, popout, newWV)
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
				// 因为内置契约插件没有外部落盘目录，过滤空 Dir 可避免误读当前工作目录下的 .mcp.json。
				if entry.Status == "enabled" && strings.TrimSpace(entry.Dir) != "" {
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
	backendHost := newCapextBackendHost(rt, pluginRT, store, dataDir, deps.ProviderReg)
	pluginRT.BindExtendedCapabilities(backendHost.buildCapextDeps())
	pluginRT.BindHostServices(backendHost.hostServices())
	var cleaned atomic.Bool
	return func() {
		if !cleaned.CompareAndSwap(false, true) {
			return
		}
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
		RunAsyncUI: a.runAsyncUI,
		WindowIDFn: func() string {
			if w := a.CurrentWindow(); w != nil {
				return w.WindowID
			}
			return state.MainWindowID
		},
		CatalogFn: func() (out []pluginui.ExternalSlotEntry) {
			for _, e := range pluginRT.CatalogSnapshot() {
				for _, slot := range e.UISlots {
					if e.Status == "enabled" {
						out = append(out, pluginui.ExternalSlotEntry{
							PluginID: e.ID, Origin: e.Origin, DisplayName: e.Name, Generation: e.Generation, EnabledOrder: e.EnabledOrder, Slot: slot,
						})
					}
				}
			}
			return out
		},
	})
	a.extUI = extUI
	if a.PluginSurfaces != nil {
		pluginRT.SetActionResultCallback(func(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool) {
			ack := func() {
				a.PluginSurfaces.AckActionResult(owner, generation, surfaceID, sessionID, docID, revision, success)
				a.Signals.Notify(kit.DomainPlugins, kit.DomainSettings, kit.DomainSidebar)
			}
			if rt != nil {
				rt.PostUI(ack)
			} else {
				ack()
			}
		})
		pluginRT.Attach(func(surfaces []pluginsurface.Surface) {
			ch := a.PluginSurfaces.SetSurfacesWithChange(surfaces)
			switch {
			case ch.SessionMarkChanged && ch.StartPaneChanged:
				a.Signals.Notify(kit.DomainSidebar, kit.DomainPanel, kit.DomainPlugins)
			case ch.SessionMarkChanged:
				a.Signals.Notify(kit.DomainSidebar, kit.DomainPlugins)
			case ch.StartPaneChanged:
				a.Signals.Notify(kit.DomainPanel, kit.DomainPlugins)
			case ch.AnySurfaceChanged:
				a.Signals.Notify(kit.DomainPlugins)
			}
		})
	}
	statusEmitter, unwatchStatus := a.startPluginSessionStatusObserver(pluginRT)
	cmdBridge := &externalCommandMentionBridge{app: a, rt: rt, pluginRT: pluginRT}
	a.cmdBridge = cmdBridge
	pluginRT.SetOnPluginStateChangedCallback(a.handlePluginStateChanged)
	dataDir := a.DataDir
	var catalogDispatchPending atomic.Bool
	pluginRT.SetOnCatalogChangedCallback(func() {
		cmdBridge.invalidate()
		extUI.InvalidateCatalogCache()
		a.syncScheduledSchedulerState(pluginRT)
		a.syncBrowserSearchRunner()
		// 因为目录变更回调可能由 UI 线程按需激活同步触发，所以把 MCP 同步放入受控后台协程避免阻塞主线程。
		if rt != nil {
			rt.Spawn(func() { turnhost.SyncMCPServersForRuntime(rt, dataDir, "", false) })
		}
		// 因为单次热启停会连续触发多次目录/阶段通知，所以合批折叠为单次待执行的 UI 刷新。
		if rt != nil && catalogDispatchPending.CompareAndSwap(false, true) {
			rt.Dispatch(func() {
				catalogDispatchPending.Store(false)
				turnhost.InvalidateExtensionsHubCache(&a.App)
				a.panelCtrl.ReconcileCatalog()
				statusEmitter()
				a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainSettings, kit.DomainPanel)
			})
		}
	})
	statusEmitter()
	a.bindPluginRuntimeToAgent(pluginRT)
	a.pluginPersistReady.Store(true)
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
			rt.PostUI(func() {
				a.ReconcileSkinMotionOwner(owner)
				a.Signals.Notify(kit.DomainTheme, kit.DomainPlugins)
			})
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
		pluginRT.SetOnPluginStateChangedCallback(nil)
		pluginRT.SetActionResultCallback(nil)
		if a.PluginSurfaces != nil {
			pluginRT.Attach(a.PluginSurfaces.SetSurfaces)
		}
		if a.cmdBridge == cmdBridge {
			a.cmdBridge = nil
		}
		if a.extUI == extUI {
			a.extUI = nil
		}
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

// handlePluginHostAction 统一处理隔离 HTML 视图与原生槽位的宿主动作；并发安全的元数据动作直接执行，其余 UI 状态访问经 RT.CallUI 切回主线程。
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
	target := strings.TrimSpace(act.Target)
	// 元数据更新内部已由 pluginUIMgr 互斥锁加异步派发保护，直接执行避免同步 UI RPC（如 panel.beforeClose）期间互等死锁。
	switch act.Kind {
	case uischema.HostActionSetBadge:
		cnt := parseHostBadgeCount(act.Payload)
		if a.pluginUIMgr != nil {
			a.pluginUIMgr.SetSlotBadge(pluginID, target, cnt)
		}
		return marshalHostActionJSON(map[string]any{"ok": true, "kind": string(act.Kind), "target": target, "count": cnt})
	case uischema.HostActionSetTitle:
		title := pstr("title", "text", "label")
		if a.pluginUIMgr != nil {
			a.pluginUIMgr.SetSlotTitle(pluginID, target, title)
		}
		return marshalHostActionJSON(map[string]any{"ok": true, "kind": string(act.Kind), "target": target, "title": title})
	case uischema.HostActionSetUnread:
		unread := parseHostBool(act.Payload, "unread", "value")
		if a.pluginUIMgr != nil {
			a.pluginUIMgr.SetSlotUnread(pluginID, target, unread)
		}
		return marshalHostActionJSON(map[string]any{"ok": true, "kind": string(act.Kind), "target": target, "unread": unread})
	case uischema.HostActionResize:
		return marshalHostActionJSON(map[string]any{"ok": true, "kind": string(act.Kind)})
	}
	res, actErr := map[string]any{"ok": true}, error(nil)
	if !a.RT.CallUI(ctx, func() {
		sid := cmp.Or(target, pstr("sessionId"))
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
			if kind == "" {
				actErr = fmt.Errorf("panel target %q not registered for plugin %q", panelTarget, pluginID)
				break
			}
			panelframe.LaunchPanelKind(&a.App, &a.panels.frame, kind)
			res["panel"] = string(kind)
		case uischema.HostActionClosePanel:
			a.closeHostPanelTargetWithPayload(pluginID, cmp.Or(target, pstr("panel", "kind")), act.Payload)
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
	if a == nil || a.turns == nil || a.RT == nil || a.RT.Agent == nil {
		return "", errors.New("turn controller unavailable")
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("message text must not be empty")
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
	if fc := a.AgentRuntime.Workflow.FileChanges; (v != nil && (v.Loading || v.Truncating || v.Compacting)) || (fc != nil && fc.Lock.IsUndoing()) {
		return "", errors.New("target session is busy and cannot accept message")
	}
	before := snapshotSendView(v)
	a.turns.SendMessageToViewWithDelivery(v, allowCreate, text, nil, nil, deliver, deliver == commands.DeliveryFollowUp)
	if v == nil && allowCreate {
		v = a.Draft
	}
	if !before.accepted(v) {
		return "", errors.New("target session rejected message delivery")
	}
	if len(v.Messages) > 0 {
		return fmt.Sprintf("turn-%s-%d", cmp.Or(v.Id, sid), v.Messages[len(v.Messages)-1].Id), nil
	}
	return fmt.Sprintf("turn-%s-%d", cmp.Or(v.Id, sid), time.Now().UnixNano()), nil
}

// resolveHostPanelKind 仅放行归属当前 pluginID 且已在启用目录注册的面板槽位，杜绝跨插件伪造或越权拉起核心面板。
func (a *app) resolveHostPanelKind(pluginID, target string) state.PanelTabKind {
	pid, tgt := strings.TrimSpace(pluginID), strings.TrimSpace(target)
	if a == nil || a.extUI == nil || pid == "" || tgt == "" {
		return ""
	}
	ext := tgt
	if strings.HasPrefix(tgt, "ext:") {
		if !strings.HasPrefix(tgt, "ext:"+pid+":") {
			return ""
		}
	} else {
		ext = "ext:" + pid + ":" + tgt
	}
	if a.extUI.HasPanelKind(ext) {
		return state.PanelTabKind(ext)
	}
	return ""
}
