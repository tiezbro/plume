// app.go 定义主应用状态结构体 app 与初始化/收尾入口 newApp / close。
package shell

import (
	"errors"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	chatfilelink "plume/internal/app/chat/filelink"
	chatmd "plume/internal/app/chat/markdown"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskannotate "plume/internal/app/desktop/annotate"
	deskbridge "plume/internal/app/desktop/bridge"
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
	panelterminal "plume/internal/app/panel/terminal"
	setappearance "plume/internal/app/settings/appearance"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/pluginops/actions"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/shell/pluginops/collab"
	sshops "plume/internal/app/shell/pluginops/ssh"
	webops "plume/internal/app/shell/pluginops/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/screenhost"
	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnctl"
	"plume/internal/app/shell/turnhost"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarrail "plume/internal/app/sidebar/rail"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/tools"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/infra/locales"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
)

type panelHosts struct {
	files        panelfiles.Host
	preview      panelpreview.Host
	git          panelgit.Host
	plan         panelplan.Host
	terminal     panelterminal.Host
	frame        panelframe.Host
	subagentTabs *turnhost.SubagentTabBinder
}

type settingsHosts struct {
	providers  setproviders.Host
	models     setmodels.Host
	appearance setappearance.Host
	storage    setstorage.Host
	dialog     setdialog.Host
}

type sidebarHosts struct {
	projects sidebarproj.Host
	sessions sidebarsess.Host
	rail     sidebarrail.Host
}

type desktopHosts struct {
	annotate   deskannotate.Host
	bridge     deskbridge.Host
	onboarding deskonboarding.Host
	overlays   deskoverlays.Host
	stage      deskstage.Host
	updater    deskupdater.Host
	windows    deskwin.Host
}

type chatHosts struct {
	filelink   chatfilelink.Host
	modelmenu  chatmodelmenu.Host
	markdown   chatmd.Host
	cards      chattranscript.CardsHost
	tools      chattools.Host
	running    chatrun.Host
	composer   chatcomposer.Host
	transcript chattranscript.Host
}

// app 值嵌入共享状态内核 state.App，并作为唯一组合根持有各业务控制器与五个插件宿主句柄。
type app struct {
	state.App
	sessions           *sessionctl.Controller
	turns              *turnctl.Controller
	stage              *deskstage.Controller
	panelCtrl          *panelframe.Controller
	overlayBuilders    deskoverlays.OverlayBuilders
	settings           settingsHosts
	panels             panelHosts
	sidebar            sidebarHosts
	desktop            desktopHosts
	onboarding         deskonboarding.State
	chat               chatHosts
	turnHost           turnhost.Host
	appearanceHost     appearancehost.Host
	pluginUIMgr        *pluginui.Manager
	extUI              *pluginui.ExternalUIAdapter
	actions            *actions.Host
	collab             *collab.Host
	ssh                *sshops.Host
	web                *webops.Host
	steward            *capabilities.Steward
	pluginPersistReady atomic.Bool
	closing            atomic.Bool
	screenHost         *screenhost.Service
	pluginRT           atomic.Pointer[pluginruntime.Runtime]
	unregPluginV2      atomic.Pointer[func()]
	mainWin            atomic.Pointer[mygo.Window]
	worktreeCoord      *wt.Coordinator
}

// newApp 构造停在新对话上的主应用，并一次性建齐并发安全 Runtime、各业务控制器与插件宿主句柄。
func newApp(dataDir string, store *session.Store, pref state.Preferences, update func(fn func())) *app {
	pref.SidebarWidth = state.NormalizeSidebarWidth(pref.SidebarWidth)
	pref.PanelWidth = state.NormalizePanelWidth(pref.PanelWidth)
	migratedSplit := pref.MigrateSplitViewPref()
	migratedNativeUI := pref.MigrateNativeUIPref()

	var a *app
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:   dataDir,
		Store:     store,
		Dispatch:  update,
		TrashItem: mygo.Shell.TrashItem,
		OnPrefsWriteErr: func(err error) {
			message := locales.ErrorPrefsSaveFailed(err.Error())
			if a != nil && a.RT != nil {
				a.RT.Dispatch(func() {
					a.ErrorText = message
					a.Signals.Notify(kit.DomainChat, kit.DomainOverlays)
				})
			}
		},
		InitialConfig: state.BuildRuntimeConfig(pref),
	})

	a = &app{App: state.App{
		RT:          rt,
		DataDir:     dataDir,
		NewModel:    setproviders.AnthropicModel,
		Prefs:       pref,
		Views:       map[string]*state.SessionView{},
		SidebarOpen: true,
		SessionList: sidebarsess.NewSessionListState(),
		Host: state.HostBridgeState{
			ApplyThemeSource:    mygo.Theme.SetSource,
			Updater:             deskupdater.NewDefaultUpdater(dataDir),
			NewPopoutWindow:     deskwin.DefaultPopoutWindowFactory,
			OpenFileDialog:      mygo.Dialog.Open,
			OpenDirDialog:       mygo.Dialog.Open,
			SaveFileDialog:      mygo.Dialog.Save,
			ReadClipboardImage:  mygo.Clipboard.ReadImage,
			ReadClipboardFiles:  mygo.Clipboard.ReadFiles,
			WriteClipboardText:  mygo.Clipboard.WriteText,
			WriteClipboardImage: mygo.Clipboard.WriteImage,
		},
		HostRuntime: state.HostRuntimeState{
			Upd: state.UpdateState{Channel: pref.ResolvedUpdateChannel()},
		},
		Workspace: state.WorkspaceUIState{
			WorkspaceCache: map[string]*state.WorkspaceCacheEntry{},
		},
		SessionWindows: map[string]*state.SessionPopoutWindow{},
		Settings: state.SettingsUIState{
			SettingsSection:  state.SecGeneral,
			ArchivedSelected: map[string]bool{},
		},
		PluginSurfaces: pluginsurface.NewState(nil),
	}}
	a.PushHistory("")
	rt.Ext.ShutdownPlugins = a.shutdownPluginsAndDevices
	if pref.PreMagpieModel != "" {
		a.MagpieFallback.Restore(setproviders.ParseModelRefString(pref.PreMagpieModel))
	}
	rt.Data.AlwaysAllow.SetOnChange(func() {
		rt.Dispatch(func() { a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays) })
	})
	a.Composer.InitDefaults()
	a.EnsurePanes()
	if primaryPS := a.MainWindow().EnsurePane(a.PrimaryPane()); primaryPS != nil {
		primaryPS.ModelMenu.Pick = state.RailPickAll
		primaryPS.ModelMenu.LastPtr = ui.Point{X: -1, Y: -1}
	}
	a.EnsureSplitStage()
	if migratedSplit || migratedNativeUI {
		a.SavePreferences()
	}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.FileChanges = rt.Data.FileChanges
	a.sessions = sessionctl.New(&a.App)
	a.turns = turnctl.New(&a.App, a.sessions)
	a.panels.subagentTabs = turnhost.NewSubagentTabBinder()
	a.worktreeCoord = a.sessions.InitWorktree(dataDir)
	a.wireHosts()
	appearancehost.Init(&a.App, &a.appearanceHost)
	deskupdater.CleanupOldFilesAsync(&a.App)
	if store != nil {
		reg := agent.NewRegistry()
		tools.RegisterBuiltins(reg)
		reg.RegisterTool(agent.NewNativeUIHelpTool())
		reg.RegisterHook(agent.NewNativeUIHook(rt.Data.NativeUIDiags, func() bool {
			return rt.Config().NativeUIEnabled()
		}))
		rt.Agent = agent.NewKernel(store, reg)
		rt.Agent.SetSessionToolFilter(agent.NativeUISessionToolFilter(
			func() bool { return rt.Config().NativeUIEnabled() },
			a.IsTopLevelSession,
		))
		rt.Agent.SetAlwaysAllowStore(rt.Data.AlwaysAllow)
		rt.Agent.SetPresetStore(rt.Data.PromptPresets)
		rt.Agent.SetScratchManager(rt.Data.ScratchMgr)
		rt.Agent.SetFileChangesManager(rt.Data.FileChanges)
		a.wireCollabHub()
		turnhost.InitJobsRuntime(&a.App, reg, &a.panels.terminal, func(sid, payload string) {
			if sid != "" && payload != "" {
				sourceID, _ := delivery.ExtractBackgroundSourceID(payload)
				a.turns.DeliverBackgroundNotice(sid, sourceID, payload)
			}
		})
		if a.RT.Ext.BgJobs != nil && rt.Agent != nil {
			bus := rt.Agent.DeliveryBus()
			a.RT.Ext.BgJobs.SetOnRetract(func(sid, jobID string) {
				bus.RetractBackgroundNotice(sid, jobID)
			})
			bus.SetBackgroundFlushHook(func(sid string) {
				rt.Dispatch(func() {
					a.turns.OnBackgroundNoticesReady(sid)
				})
			})
		}
		turnhost.InitExtensionsRuntime(&a.App, &a.turnHost, reg)
		turnhost.PruneStartupOrphansAsync(rt)
	}
	return a
}

// wireCollabHub 由组合根独占绑定 turns/sessions 的协作唤醒回调，并纳入 collab.Host 的单调世代对称清理闭环。
func (a *app) wireCollabHub() func() {
	if a == nil || a.collab == nil {
		return func() {}
	}
	turns := a.turns
	sessions := a.sessions
	collabHost := a.collab
	return collabHost.WireCollabHub(func(isActive func() bool, hub *delivery.CollabHub) func() {
		wiredWake := false
		if turns != nil {
			wiredWake = true
			turns.WakeCollabSession = func(sid string) {
				if !isActive() {
					return
				}
				collabHost.WakeCollabSessionOnUI(sid)
			}
		}
		wiredLoaded := false
		if sessions != nil && hub != nil {
			wiredLoaded = true
			sessions.OnSessionLoaded = func(sid string) {
				if !isActive() {
					return
				}
				if hub.ReadyCount(sid) > 0 {
					collabHost.WakeCollabSessionOnUI(sid)
				}
			}
		}
		return func() {
			if wiredWake {
				turns.WakeCollabSession = nil
			}
			if wiredLoaded {
				sessions.OnSessionLoaded = nil
			}
		}
	})
}

// close 幂等回收全部运行中会话、更新任务、OAuth 流程、面板终端、后台串行写盘队列与全部设备宿主服务。
func (a *app) close() {
	if a == nil || a.RT == nil {
		return
	}
	a.RT.Close(2*time.Second, func() {
		for _, view := range a.Views {
			if view != nil && view.Cancel != nil {
				view.Cancel()
			}
		}
		if a.Draft != nil && a.Draft.Cancel != nil {
			a.Draft.Cancel()
		}
		deskupdater.ShutdownAndFlush(&a.App, deskupdater.DefaultShutdownFlushTimeout)
		a.AgentRuntime.ExtensionsHub.CancelAllOAuth()
		a.SessionList.HoverCard.CancelLoad()
	}, func() {
		deskwin.CloseAllSessionTerminals(&a.App, &a.desktop.windows)
	})
}

// closeDeviceServices 按稳定逆序幂等回收全局热键/采屏、协作定时调度、SSH、WebView 与动作宿主。
func (a *app) closeDeviceServices() {
	if a == nil {
		return
	}
	a.closing.Store(true)
	if a.screenHost != nil {
		a.screenHost.CloseAll()
	}
	if a.collab != nil {
		a.collab.Close()
	}
	if a.ssh != nil {
		a.ssh.Close()
	}
	if a.web != nil {
		a.web.Close()
	}
	if a.actions != nil {
		a.actions.Close()
	}
}

// bootstrapBuiltinPlugins 在取得设备服务前完成文件读取、设置导入与整批注册；失败时仅撤销本次 UI 绑定。
func (a *app) bootstrapBuiltinPlugins(pluginRT *pluginruntime.Runtime, dataDir string) error {
	if pluginRT == nil || pluginRT.IsClosed() {
		return errors.New("plugin runtime unavailable")
	}
	seeds, err := capabilities.LoadStartupSeeds(dataDir, collabsidechat.PluginID)
	if err != nil {
		return err
	}
	if _, err := capabilities.ImportStartupPluginSettings(&a.App, pluginRT); err != nil {
		return err
	}
	if err := a.initPluginUIManager(pluginRT, dataDir); err != nil {
		return err
	}
	if err := RegisterBuiltinContractPlugins(pluginRT, a.pluginUIMgr, seeds); err != nil {
		a.rollbackPluginUIManager(pluginRT)
		return err
	}
	a.ssh.EnsureService(dataDir)
	a.web.EnsureService()
	a.initScreenHost(pluginRT, dataDir)
	return nil
}

// validateBuiltinViewBindings 对现有目录及即将提交的全部清单（含停用项）做双向核验。
func validateBuiltinViewBindings(manager *pluginui.Manager, pluginRT *pluginruntime.Runtime, specs []pluginruntime.BuiltinContractSpec) error {
	var catalog []pluginui.ExternalSlotEntry
	for _, spec := range specs {
		for _, slot := range spec.Manifest.UISlots {
			catalog = append(catalog, pluginui.ExternalSlotEntry{PluginID: spec.Manifest.ID, Origin: "builtin", Slot: slot})
		}
	}
	for _, e := range pluginRT.CatalogSnapshot() {
		if e.Origin != "builtin" {
			continue
		}
		for _, slot := range e.UISlots {
			catalog = append(catalog, pluginui.ExternalSlotEntry{
				PluginID: e.ID, Origin: e.Origin, DisplayName: e.Name,
				Generation: e.Generation, EnabledOrder: e.EnabledOrder, Slot: slot,
			})
		}
	}
	return manager.ValidateBuiltinViewBindings(catalog)
}

func (a *app) runAsyncUI(bg func() func()) bool {
	if a == nil || a.RT == nil || a.RT.DispatchFn() == nil || bg == nil {
		return false
	}
	rt := a.RT
	rt.Spawn(func() {
		if uiFn := bg(); uiFn != nil {
			rt.PostUI(uiFn)
		}
	})
	return true
}
