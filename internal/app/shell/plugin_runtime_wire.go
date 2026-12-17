// plugin_runtime_wire.go 负责 14 个纯契约内置插件的静态登记、UI 管理器装配、
// 单次提交的能力宿主绑定（capabilities.Bind）以及幂等 LIFO 反注册。
package shell

import (
	"cmp"
	"context"
	"io"
	"log"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	deskbridge "plume/internal/app/desktop/bridge"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	opsimage "plume/internal/plugin/builtin/ops/image"
	opsessioncards "plume/internal/plugin/builtin/ops/sessioncards"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	turnengine "plume/internal/plugin/engine"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

// RegisterBuiltinContractPlugins 静态登记 14 个内置契约。桌面启动时先核对完整槽位集合，再一次发布。
func RegisterBuiltinContractPlugins(rt *pluginruntime.Runtime, manager *pluginui.Manager, seeds capabilities.StartupSeeds) error {
	var specs []pluginruntime.BuiltinContractSpec
	register := func(manifest pluginapi.Manifest, run func(context.Context, io.Reader, io.Writer) error) {
		specs = append(specs, pluginruntime.BuiltinContractSpec{Manifest: manifest, RunStream: run})
	}
	sideSeed := &collabsidechat.Settings{SeedBindingsJSON: seeds.Bindings, SeedMarksJSON: seeds.Marks}
	register(opsessioncards.ContractSpec(pluginapi.Identity{ID: opsessioncards.PluginID, Version: "1.0.0"}, nil))
	register(opsusage.ContractSpec(pluginapi.Identity{ID: opsusage.PluginID, Version: "1.0.0"}))
	register(collabreview.ContractSpec(pluginapi.Identity{ID: collabreview.PluginID, Version: "1.0.0"}, nil))
	register(collabsessions.ContractSpec(pluginapi.Identity{ID: collabsessions.PluginID, Version: "1.0.0"}))
	register(vcsworktree.ContractSpec(pluginapi.Identity{ID: vcsworktree.PluginID, Version: vcsworktree.DefaultVersion}))
	register(scheduledplugin.ContractSpec(pluginapi.Identity{ID: scheduledplugin.PluginID, Version: scheduledplugin.DefaultVersion}))
	register(collabspawnsession.ContractSpec(pluginapi.Identity{ID: collabspawnsession.PluginID, Version: collabspawnsession.DefaultVersion}))
	register(collabsidechat.ContractSpec(pluginapi.Identity{ID: collabsidechat.PluginID, Version: collabsidechat.DefaultVersion}, sideSeed))
	register(collabsubagents.ContractSpec(pluginapi.Identity{ID: collabsubagents.PluginID, Version: collabsubagents.DefaultVersion}))
	register(vcspr.ContractSpec(pluginapi.Identity{ID: vcspr.PluginID, Version: "1.0.0"}))
	register(opsimage.ContractSpec(pluginapi.Identity{ID: opsimage.PluginID, Version: "1.0.0"}, opsimage.ParseLegacyGallerySeed(seeds.Gallery)...))
	register(opsssh.ContractSpec(pluginapi.Identity{ID: opsssh.PluginID, Version: "1.0.0"}))
	register(webpreview.ContractSpec(pluginapi.Identity{ID: webpreview.PluginID, Version: "1.0.0"}))
	register(webbrowser.ContractSpec(pluginapi.Identity{ID: webbrowser.PluginID, Version: "1.0.0"}))

	if err := validateBuiltinViewBindings(manager, rt, specs); err != nil {
		return err
	}
	return rt.RegisterBuiltinContractPlugin(specs...)
}

// initPluginUIManager 构造隔离 HTML/原生视图管理器、登记全部 27 项内置原生视图并绑定停用卸载回调。
func (a *app) initPluginUIManager(pluginRT *pluginruntime.Runtime, dataDir string) error {
	mediaStore := sessionops.PluginMediaStore{DataDir: dataDir}
	a.pluginUIMgr = pluginui.NewManager(pluginui.ManagerConfig{
		Runtime:            pluginRT,
		HostActionFn:       a.actions.Handle,
		ResolveRequestFn:   a.steward.ResolvePluginUIRequest,
		ResolveMediaFileFn: func(_, _, mediaRef string) (string, string, error) { return mediaStore.ResolveMediaFile(mediaRef) },
		SessionIDFn:        a.RT.CurrentSessionID,
		OnInvalidate: func() {
			a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPlugins, kit.DomainPanel, kit.DomainChat, kit.DomainOverlays) })
		},
		OnError:      func(pluginID string, err error) { log.Printf("pluginui %s error: %v", pluginID, err) },
		OnErrorToast: func(msg string) { a.RT.Dispatch(func() { a.PushToast(ui.Toast{Title: msg, Type: "error"}) }) },
	})
	a.pluginUIMgr.SetOnPanelMetaInvalidate(func() { a.RT.Dispatch(func() { a.Signals.Notify(kit.DomainPanel) }) })
	a.ssh.BindManager(a.pluginUIMgr)
	a.web.BindPluginUIManager(a.pluginUIMgr)
	if err := a.bindBuiltinNativeViews(a.pluginUIMgr); err != nil {
		a.rollbackPluginUIManager(pluginRT)
		return err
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
	pluginRT.SetUIHTMLPublishCallback(a.actions.Publish)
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
			a.collab.Scheduled().OnPluginDisabled(ev.PluginID)
		}
		a.ssh.RevokePluginBefore(ev.PluginID, ev.CutoffInstanceGen, stillDisabled)
		a.web.RevokePluginBefore(ev.PluginID, ev.CutoffInstanceGen)
		a.web.SyncBrowserSearchRunner()
		a.RT.Dispatch(func() {
			if a.extUI != nil {
				a.extUI.CleanupPlugin(ev.PluginID, ev.CutoffMountSeq)
			} else if a.pluginUIMgr != nil {
				a.pluginUIMgr.UnmountPlugin(ev.PluginID, ev.CutoffMountSeq)
			}
			if pluginRT.PluginStateEpoch(ev.PluginID) == ev.StateEpoch && !pluginRT.IsPluginEnabled(ev.PluginID) {
				a.collab.CloseSubsessionPanelsOnUI(ev.PluginID)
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

// rollbackPluginUIManager 在启动装配中途失败时按逆序摘除运行时 UI 回调、解绑宿主并关闭 pluginUIMgr。
func (a *app) rollbackPluginUIManager(pluginRT *pluginruntime.Runtime) {
	if a == nil {
		return
	}
	if pluginRT != nil {
		pluginRT.SetOnInstanceStoppedCallback(nil)
		pluginRT.SetOnPluginDisabledCallback(nil)
		pluginRT.SetMountSeqProvider(nil)
		pluginRT.SetHTMLStateSyncCallback(nil)
		pluginRT.SetUIHTMLPublishCallback(nil)
		pluginRT.SetHostActionGestureVerifier(nil)
	}
	if a.PluginSurfaces != nil {
		a.PluginSurfaces.SetGestureIssuer(nil)
	}
	if a.screenHost != nil {
		a.screenHost.CloseAll()
		a.screenHost = nil
	}
	if a.web != nil {
		a.web.BindPluginUIManager(nil)
	}
	if a.ssh != nil {
		a.ssh.BindManager(nil)
	}
	if mgr := a.pluginUIMgr; mgr != nil {
		a.pluginUIMgr = nil
		mgr.Close()
	}
}

// wirePluginRuntimeV2 将双层 UI 槽位、工具行规则、能力宿主（单次提交）、协作与网页运行时订阅接入桌面壳层；
// 重复调用时先幂等摘除旧接线；任一步失败时按 LIFO 逆序回收本次已登记的全部资源并返回错误，成功则返回幂等反注册闭包。
func (a *app) wirePluginRuntimeV2(pluginRT *pluginruntime.Runtime, store *session.Store) (func(), error) {
	if a == nil || pluginRT == nil {
		return func() {}, nil
	}
	if prev := a.unregPluginV2.Swap(nil); prev != nil && *prev != nil {
		(*prev)()
	}
	rt := a.RT
	var cleanups []func()
	addCleanup := func(fn func()) {
		if fn != nil {
			cleanups = append(cleanups, fn)
		}
	}
	runCleanups := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	rollback := func(err error) (func(), error) {
		runCleanups()
		return func() {}, err
	}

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
	addCleanup(func() {
		if a.extUI == extUI {
			a.extUI = nil
		}
	})
	extUI.BindNativeSlotsForApp(&a.App, pluginRT, func() bool {
		return deskbridge.HasModalBackdropOpen(&a.App, &a.desktop.bridge)
	})
	appearancehost.BindPluginSurfaceMedia(&a.App, &a.appearanceHost, extUI.IsNativeSlotSurfaceAlive)
	if a.PluginSurfaces != nil {
		// 因为媒体导入回调捕获了本次 extUI 实例，所以登记配对复位，避免失败回滚或解绑后残留悬空闭包。
		addCleanup(func() {
			a.PluginSurfaces.SetImageResolver(nil)
			a.PluginSurfaces.SetFileImportTrigger(nil)
		})
	}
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
		addCleanup(func() {
			pluginRT.SetActionResultCallback(nil)
			pluginRT.Attach(a.PluginSurfaces.SetSurfaces)
		})
	}
	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:          rt,
		PluginRT:    pluginRT,
		Store:       store,
		DataDir:     a.DataDir,
		ProviderReg: a.ProviderRegistry,
	})
	desktop := capabilities.NewDesktop(backend, capabilities.DesktopDeps{
		App:                &a.App,
		Steward:            a.steward,
		SendToSession:      a.turns.SendToSession,
		ApplyComposerDraft: a.sessions.ApplyComposerDraft,
		StopSession:        a.turns.StopSession,
		CompactSession: func(sid, inst string) {
			a.turns.ExecuteCompactForSession(sid, inst, nil, a.PushToast)
		},
		ReloadSessions: a.sessions.ReloadSessions,
		OpenPlanPanel: func(sid, reqID, title, filePath, md string) {
			turnhost.OpenPlanPanel(&a.App, a.panelCtrl, &a.panels.plan, sid, reqID, title, filePath, md)
		},
		FormatModels: setproviders.FormatCapextModels,
		ResolveTurnModel: func(want string) (agent.Model, string) {
			return setproviders.ResolveTurnModel(&a.App, want)
		},
		RunTextCompletion: setproviders.RunTextCompletion,
		ResolveImageEndpoint: func(want string) (string, string, string) {
			return setproviders.ResolveImageModelEndpoint(&a.App, &a.settings.providers, want)
		},
	})
	unregCapabilities, bindErr := capabilities.Bind(capabilities.BindOptions{
		Backend: backend,
		Desktop: desktop,
		Steward: a.steward,
		ExtraDeps: func(deps *capext.Deps) error {
			deps.DesktopOps = a.screenHost
			if rt != nil && a.sessions != nil {
				controller := a.sessions
				deps.OnSessionWrite = func(change capext.SessionWrite) {
					rt.Dispatch(func() { controller.ApplyPluginSessionWrite(change) })
				}
			}
			deps.WorktreeOps = a.sessions.WorktreeOps(store)
			a.collab.BindCapextDeps(deps, store)
			deps.SSHHost = a.ssh.EnsureService(a.DataDir)
			deps.WebHost = a.web
			deps.Appearance = appearancehost.NewCapextDeps(&a.App, &a.appearanceHost)
			deps.TrashFn = func(_ context.Context, path string) error { return mygo.Shell.TrashItem(path) }
			return nil
		},
		OnExternalEnginesBound: func(bridge capabilities.ExternalEngineBridge) error {
			src := a.applyExternalEngineBridge(bridge)
			// 写入当刻即按实例指针登记清理，既保障 Bind 后半段失败回滚清空，也避免旧解绑句柄误清重绑的新实例。
			addCleanup(func() {
				if a.settings.providers.ExternalEngines == src {
					a.settings.providers.ExternalEngines = nil
				}
			})
			return nil
		},
		OnExternalEnginesChanged: func() {
			setproviders.OnExternalEnginesChanged(&a.App, &a.settings.providers)
		},
	})
	if bindErr != nil {
		return rollback(bindErr)
	}
	addCleanup(unregCapabilities)
	if rt != nil && rt.Agent != nil {
		pluginRT.BindAgent(rt.Agent.Registry())
	}
	addCleanup(a.collab.AttachRuntime(pluginRT, store))
	addCleanup(a.web.AttachRuntime(store))

	statusEmitter, unwatchStatus := capabilities.StartSessionStatusObserver(&a.App, pluginRT)
	addCleanup(unwatchStatus)
	pluginRT.SetOnPluginStateChangedCallback(a.handlePluginStateChanged)
	addCleanup(func() { pluginRT.SetOnPluginStateChangedCallback(nil) })

	dataDir := a.DataDir
	var (
		catalogDispatchPending atomic.Bool
		catalogClosed          atomic.Bool
		mcpSyncWG              sync.WaitGroup
	)
	mcpGate := make(chan struct{}, 1)
	pluginRT.SetOnCatalogChangedCallback(func() {
		a.actions.Commands().Invalidate()
		extUI.InvalidateCatalogCache()
		a.collab.Scheduled().SyncEnabledState(pluginRT)
		a.web.SyncBrowserSearchRunner()
		// 因为目录变更回调可能由 UI 线程按需激活同步触发，所以把 MCP 同步放入受控后台协程避免阻塞主线程；
		// 通过无锁单槽门控与 WaitGroup 确保卸载期先等在途 MCP 同步退出再还原 rt.Ext 钩子。
		if rt != nil {
			mcpGate <- struct{}{}
			if !catalogClosed.Load() {
				mcpSyncWG.Add(1)
				<-mcpGate
				rt.Spawn(func() {
					defer mcpSyncWG.Done()
					turnhost.SyncMCPServersForRuntime(rt, dataDir, "", false)
				})
			} else {
				<-mcpGate
			}
		}
		// 因为单次热启停会连续触发多次目录/阶段通知，所以合批折叠为单次待执行的 UI 刷新。
		if rt != nil && catalogDispatchPending.CompareAndSwap(false, true) {
			rt.Dispatch(func() {
				catalogDispatchPending.Store(false)
				if catalogClosed.Load() {
					return
				}
				turnhost.InvalidateExtensionsHubCache(&a.App)
				a.panelCtrl.ReconcileCatalog()
				extUI.ReconcileNativeSlots()
				appearancehost.ReconcileFromRuntime(&a.App, &a.appearanceHost, pluginRT.CatalogSnapshot())
				statusEmitter()
				a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar, kit.DomainSettings, kit.DomainPanel)
			})
		}
	})
	addCleanup(func() {
		a.pluginPersistReady.Store(false)
		pluginRT.SetOnCatalogChangedCallback(nil)
		mcpGate <- struct{}{}
		catalogClosed.Store(true)
		<-mcpGate
		mcpSyncWG.Wait()
	})
	statusEmitter()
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
		appearancehost.ApplyExternalSkinManifests(&a.App, owner, skins)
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
	addCleanup(func() {
		chattools.SetToolLineEvaluator(nil)
		pluginRT.AttachReplyTransformRules(nil)
		pluginRT.AttachSkinManifests(nil)
		pluginRT.AttachToolLineRules(nil)
	})
	pluginRT.SetHostActionBridge(a.actions.Handle)
	addCleanup(func() { pluginRT.SetHostActionBridge(nil) })

	var released atomic.Bool
	var unregFn func()
	unregFn = func() {
		if !released.CompareAndSwap(false, true) {
			return
		}
		a.unregPluginV2.CompareAndSwap(&unregFn, nil)
		runCleanups()
	}
	a.unregPluginV2.Store(&unregFn)
	return unregFn, nil
}

func (a *app) applyExternalEngineBridge(bridge capabilities.ExternalEngineBridge) *setproviders.ExternalEngineSource {
	src := &setproviders.ExternalEngineSource{
		CatalogVersion: bridge.CatalogVersion,
		RegistryGen:    bridge.RegistryGen,
		WarmupAll:      bridge.WarmupAll,
		Snapshot: func() ([]setproviders.ExternalEngineModel, bool) {
			snaps, unloaded := bridge.Snapshot()
			if len(snaps) == 0 {
				return nil, unloaded
			}
			out := make([]setproviders.ExternalEngineModel, len(snaps))
			for i, em := range snaps {
				out[i] = setproviders.ExternalEngineModel{
					AgentID: em.AgentID, PluginID: em.PluginID, EngineID: em.EngineID, AgentName: em.AgentName, Icon: em.Icon,
					ModelMode: em.ModelMode, Capabilities: em.Capabilities, NativeTools: em.NativeTools, Model: em.Model,
				}
			}
			return out, unloaded
		},
	}
	a.settings.providers.ExternalEngines = src
	return src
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
	}
	pluginRT.BindProviderRegistry(provReg)
	if a.turns != nil {
		a.turns.EngineRunner = turnengine.NewRuntimeRunner(pluginRT)
	}
	setproviders.SyncPluginProviders(&a.App, &a.settings.providers)
}
