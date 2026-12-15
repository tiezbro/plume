// app.go 定义主应用状态结构体 app 与初始化/收尾入口 newApp / close。
package shell

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	chatfilelink "plume/internal/app/chat/filelink"
	chatmd "plume/internal/app/chat/markdown"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskannotate "plume/internal/app/desktop/annotate"
	deskbridge "plume/internal/app/desktop/bridge"
	deskweb "plume/internal/app/desktop/bridge/web"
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
	setappearance "plume/internal/app/settings/appearance"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/screenhost"
	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnctl"
	"plume/internal/app/shell/turnhost"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarrail "plume/internal/app/sidebar/rail"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/tools"
	"plume/internal/core/llm"
	"plume/internal/core/llm/anthropic"
	"plume/internal/core/llm/ops"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
)

type panelHosts struct {
	files        panelfiles.Host
	preview      panelpreview.Host
	git          panelgit.Host
	plan         panelplan.Host
	terminal     panelterminal.Host
	skinstudio   panelskinstudio.Host
	frame        panelframe.Host
	subagentTabs *turnhost.SubagentTabBinder
	browserCtrl  *turnhost.BrowserPanelController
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

// app 值嵌入共享状态内核 state.App，并组合无窗口依赖的会话控制器 sessions 与轮次控制器 turns。
type app struct {
	state.App
	sessions               *sessionctl.Controller
	turns                  *turnctl.Controller
	stage                  *deskstage.Controller
	panelCtrl              *panelframe.Controller
	overlayBuilders        deskoverlays.OverlayBuilders
	settings               settingsHosts
	panels                 panelHosts
	sidebar                sidebarHosts
	desktop                desktopHosts
	onboarding             deskonboarding.State
	chat                   chatHosts
	turnHost               turnhost.Host
	pluginUIMgr            *pluginui.Manager
	extUI                  *pluginui.ExternalUIAdapter
	cmdBridge              *externalCommandMentionBridge
	pluginPersistReady     atomic.Bool
	screenHost             *screenhost.Service
	sshHost                atomic.Pointer[sshhost.Service]
	webHost                atomic.Pointer[deskweb.Service]
	webInspectCancels      sync.Map
	visiblePluginCards     map[string]map[string]struct{}
	frameVisibleCodeBlocks map[string]map[string]struct{}
	pluginRT               atomic.Pointer[pluginruntime.Runtime]
	mainWin                atomic.Pointer[mygo.Window]
	worktreeCoord          *wt.Coordinator
	scheduledSched         *capext.ScheduledTaskScheduler
	scheduledEnabled       atomic.Bool
	scheduledRunning       sync.Map
	buildBackdropLayer     func(scope string)
	claimStewardFn         func(pluginID string) error
	stopStewardFn          func()
	startTurnFn            func(*state.SessionView, string, []llm.Content, bool, state.ComposerModel, ...llm.FileAttachment)
}

func (a *app) startTurn(view *state.SessionView, text string, imgs []llm.Content, isContinue bool, mdl state.ComposerModel, files ...llm.FileAttachment) {
	if a == nil {
		return
	}
	if a.startTurnFn != nil {
		a.startTurnFn(view, text, imgs, isContinue, mdl, files...)
		return
	}
	if a.turns != nil {
		a.turns.StartTurn(view, text, imgs, isContinue, mdl, files...)
	}
}

// newApp 构造停在新对话上的主应用，并一次性建齐并发安全 Runtime、全部协作句柄与串行落盘队列。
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
		NewModel:    anthropicModel,
		Prefs:       pref,
		Views:       map[string]*state.SessionView{},
		History:     []string{""},
		SidebarOpen: true,
		SessionList: sidebarsess.NewSessionListState(),
		Host: state.HostBridgeState{
			ApplyThemeSource:    mygo.Theme.SetSource,
			Updater:             deskupdater.NewDefaultUpdater(dataDir),
			Upd:                 state.UpdateState{Channel: pref.ResolvedUpdateChannel()},
			NewPopoutWindow:     deskwin.DefaultPopoutWindowFactory,
			OpenFileDialog:      mygo.Dialog.Open,
			OpenDirDialog:       mygo.Dialog.Open,
			SaveFileDialog:      mygo.Dialog.Save,
			ReadClipboardImage:  mygo.Clipboard.ReadImage,
			ReadClipboardFiles:  mygo.Clipboard.ReadFiles,
			WriteClipboardText:  mygo.Clipboard.WriteText,
			WriteClipboardImage: mygo.Clipboard.WriteImage,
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
	a.panels.browserCtrl = turnhost.NewBrowserPanelController()
	a.claimStewardFn = func(string) error { return errors.New("plugin runtime unavailable") }
	a.stopStewardFn = func() { a.AgentRuntime.Steward = state.StewardBannerState{} }
	a.initCollabWorktreeServices()
	a.wireHosts()
	panelskinstudio.InitSkinStudio(&a.App, &a.panels.skinstudio)
	deskupdater.CleanupOldFilesAsync(&a.App)
	if store != nil {
		reg := agent.NewRegistry()
		tools.RegisterBuiltins(reg)
		reg.RegisterTool(agent.NewNativeUIHelpTool())
		reg.RegisterHook(agent.NewNativeUIHook(rt.Data.NativeUIDiags, func() bool {
			return rt.Config().NativeUIEnabled()
		}))
		skinstudio.RegisterTool(reg, a.SkinStudio.Store)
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
		fcStore, lifeCtx := rt.Data.FileChanges.Store, rt.LifeCtx
		rt.Spawn(func() {
			if lifeCtx != nil && lifeCtx.Err() != nil {
				return
			}
			list, err := store.List(context.Background())
			if err != nil {
				return
			}
			alive := make([]string, 0, len(list))
			for _, s := range list {
				if s.ID != "" {
					alive = append(alive, s.ID)
				}
			}
			_ = fcStore.Prune(alive)
			turnhost.PruneOrphanDiagnostics(rt, alive)
		})
	}
	return a
}

// close 幂等回收全部运行中会话、更新任务、OAuth 流程、面板终端及后台串行写盘队列。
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
		if a.screenHost != nil {
			a.screenHost.CloseAll()
		}
		a.closeCollabWorktreeServices()
		if svc := a.sshHost.Load(); svc != nil {
			svc.Close()
		}
		a.closeWebHost()
		deskwin.CloseAllSessionTerminals(&a.App, &a.desktop.windows)
	})
}

func anthropicModel(gateway magpie.Gateway, modelID string) agent.Model {
	gm := magpie.Model{ID: modelID}
	for _, item := range gateway.Models {
		if item.ID == modelID {
			gm = item
			break
		}
	}
	maxOut := providers.ResolveMagpieProviderModel(gateway.BaseURL, gm).MaxOutputTokens
	if api := llm.APIFormat(gateway.API); api == llm.APIOpenAIResponses || api == llm.APIOpenAIChat {
		return ops.NewProviderClient(llm.ProviderConfig{
			ID: "magpie", Name: "Magpie", API: api, BaseURL: gateway.BaseURL, APIKey: gateway.APIKey, Enabled: true,
		}, modelID, maxOut, nil)
	}
	// Magpie 的网关替 Chat Completions、Responses、Anthropic Messages 都做翻译，默认走 Messages 协议。
	return anthropic.NewAnthropic(anthropic.AnthropicConfig{
		BaseURL: gateway.BaseURL, APIKey: gateway.APIKey, Model: modelID, Provider: "magpie", MaxTokens: maxOut,
	})
}

func installScrollGestureBridge() func() {
	stopMon := platform.InstallMacScrollPhaseMonitor()
	restore := anim.SetScrollGestureResolver(func(ev ui.ScrollEvent) anim.ScrollGestureInfo {
		if m, ok := platform.LookupMacScrollWheelMeta(time.Now(), ev.DX, ev.DY, ev.Precise, ev.Momentum); ok {
			return anim.ScrollGestureInfo{
				Known:            true,
				Precise:          m.Precise,
				Phase:            anim.ScrollPhase(m.Phase),
				MomentumPhase:    anim.ScrollPhase(m.MomentumPhase),
				RealTouchGesture: m.RealTouchGesture,
			}
		}
		return anim.ScrollGestureInfo{Precise: ev.Precise}
	})
	return func() {
		restore()
		stopMon()
	}
}

// bootstrapBuiltinPlugins 按两步装配全部 26 个内置原生视图与 14 个内置清单，并执行启动期绑定全量核验。
func (a *app) bootstrapBuiltinPlugins(pluginRT *pluginruntime.Runtime, dataDir string) error {
	if err := a.initPluginUIManager(pluginRT, dataDir); err != nil {
		return err
	}
	regErr := RegisterBuiltinContractPlugins(&a.App, pluginRT)
	bindErr := a.validateBuiltinViewBindings(pluginRT)
	return errors.Join(regErr, bindErr)
}

// validateBuiltinViewBindings 汇总全部内置插件清单（含用户停用项）并交由 pluginui.Manager 核验双向完备性。
func (a *app) validateBuiltinViewBindings(pluginRT *pluginruntime.Runtime) error {
	if a == nil || a.pluginUIMgr == nil || pluginRT == nil {
		return errors.New("builtin view binding validation requires initialized manager and runtime")
	}
	var catalog []pluginui.ExternalSlotEntry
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
	return a.pluginUIMgr.ValidateBuiltinViewBindings(catalog)
}

// startPluginSessionStatusObserver 在 UI 主线程基于 a.Signals 变化（零轮询、零锁）追踪各会话状态摘要并推送 "session.status"。
func (a *app) startPluginSessionStatusObserver(pluginRT *pluginruntime.Runtime) (syncReady func(), stop func()) {
	emitter := pluginruntime.NewSessionStatusEmitter(pluginRT, a.collectSessionStatusSnaps())
	var disposed atomic.Bool
	firstSync := true
	ui.Watch(func() [4]uint64 {
		if disposed.Load() {
			return [4]uint64{}
		}
		return [4]uint64{a.Signals.Watch(kit.DomainSidebar), a.Signals.Watch(kit.DomainOverlays), a.Signals.Watch(kit.DomainChat), a.Signals.Watch(kit.DomainLayout)}
	}, func(_, _ [4]uint64) {
		// 因为 ui.Watch 挂载时会同步跑一次 apply，初态已播种给 emitter，所以跳过首帧避免重复广播。
		if disposed.Load() || firstSync {
			firstSync = false
			return
		}
		emitter.SyncDiff(a.collectSessionStatusSnaps(), func(sid string) (int64, int64) { return turnhost.SessionViewTimestamps(a.Views[sid], false) })
	})
	syncReady = func() {
		if !disposed.Load() {
			emitter.SyncReady(a.collectSessionStatusSnaps)
		}
	}
	return syncReady, func() { disposed.Store(true) }
}

func (a *app) collectSessionStatusSnaps() map[string]pluginruntime.SessionStatusSnapshot {
	out := map[string]pluginruntime.SessionStatusSnapshot{}
	for _, sid := range slices.Concat([]string{a.CurrentID}, a.Composer.Panes.VisibleSessionIDs(), a.VisibleStageSessionIDs()) {
		if sid != "" {
			st := out[sid]
			st.Active = true
			out[sid] = st
		}
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Req.SessionID != "" {
			st := out[pa.Req.SessionID]
			st.WaitingCount++
			out[pa.Req.SessionID] = st
		}
	}
	for sid, act := range a.SessionList.Activity {
		if sid != "" && act == state.ActivityDone {
			st := out[sid]
			st.Done = true
			out[sid] = st
		}
	}
	for sid, v := range a.Views {
		if sid != "" && v != nil {
			st, exists := out[sid]
			if v.Cancel != nil || exists {
				st.Running = v.Cancel != nil
				st.StartedAtMs, st.FinishedAtMs = turnhost.SessionViewTimestamps(v, st.Running)
				out[sid] = st
			}
		}
	}
	return out
}

type webInspectPollerEntry struct {
	pluginID string
	cancel   context.CancelFunc
	done     chan struct{}
}

func cancelWebInspectEntry(raw any) {
	if entry, ok := raw.(*webInspectPollerEntry); ok && entry != nil && entry.cancel != nil {
		entry.cancel()
	}
}

func (a *app) cancelWebInspectPoller(sid string) {
	if a != nil {
		if prev, loaded := a.webInspectCancels.LoadAndDelete(sid); loaded {
			cancelWebInspectEntry(prev)
		}
	}
}

func (a *app) cancelWebInspectPollersByPlugin(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if a == nil || pid == "" {
		return
	}
	a.webInspectCancels.Range(func(k, v any) bool {
		if entry, ok := v.(*webInspectPollerEntry); ok && entry != nil && entry.pluginID == pid {
			if a.webInspectCancels.CompareAndDelete(k, v) {
				cancelWebInspectEntry(v)
			}
		}
		return true
	})
}

func (a *app) cancelAllWebInspectPollers() {
	if a != nil {
		a.webInspectCancels.Range(func(k, v any) bool {
			a.webInspectCancels.Delete(k)
			cancelWebInspectEntry(v)
			return true
		})
	}
}

func (a *app) pushErrorToast(msg string) {
	if msg = strings.TrimSpace(msg); msg == "" || a == nil || a.RT == nil || !a.RT.HasDispatch() {
		return
	}
	a.RT.Dispatch(func() { a.PushToast(ui.Toast{Title: msg, Type: "error"}) })
}

func (a *app) pickUsageExportDir(done func(string, error)) {
	if done == nil {
		return
	}
	dlg, screenHost, rt := a.Host.OpenDirDialog, a.screenHost, a.RT
	if dlg == nil {
		err := errors.New("directory dialog unavailable")
		a.pushErrorToast(err.Error())
		done("", err)
		return
	}
	run := func() {
		paths, err := dlg(mygo.OpenDialogOptions{Title: cmp.Or(strings.TrimSpace(locales.UsageExportCSV()), "Select Directory"), Directory: true})
		picked := ""
		if err == nil && len(paths) > 0 {
			picked = strings.TrimSpace(paths[0])
		}
		if err == nil && picked != "" && screenHost != nil {
			err = screenHost.AllowExportDir(opsusage.PluginID, picked)
		}
		if err != nil {
			picked = ""
			a.pushErrorToast(err.Error())
		}
		done(picked, err)
	}
	if rt != nil {
		rt.Spawn(run)
	} else {
		go run()
	}
}

func (a *app) scheduledSessionLiveStateOnUI(sid string) (running, waiting bool) {
	if a == nil || sid == "" {
		return false, false
	}
	hasApproval := func(target string) bool {
		return chattools.HasPendingApprovalForSession(&a.App, target) || slices.ContainsFunc(a.AgentRuntime.Approvals, func(pa *state.PendingApproval) bool {
			return pa != nil && (pa.Req.SessionID == target || (pa.HumanReq != nil && pa.HumanReq.SessionID == target))
		})
	}
	waiting, running = hasApproval(sid), a.IsRunning(sid)
	for _, s := range a.Sessions {
		if s.ParentSessionID == sid && strings.TrimSpace(s.Owner) == "plume.subagents" {
			_, tracked := a.scheduledRunning.Load(s.ID)
			waiting, running = waiting || hasApproval(s.ID), running || a.IsRunning(s.ID) || tracked
		}
	}
	if running || waiting {
		return running, waiting
	}
	if a.RT != nil && a.RT.Collab != nil {
		if ct := a.RT.Collab.ChildTasks(); ct != nil {
			if cnt, _ := ct.PendingSummary(sid); cnt > 0 {
				return true, false
			}
		}
		if a.RT.Collab.Waiters != nil {
			if cnt, _ := a.RT.Collab.Waiters.PendingSummary(sid); cnt > 0 {
				return true, false
			}
		}
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.List(sid) {
			st := strings.ToLower(strings.TrimSpace(string(job.Status)))
			if job.FinishedAt == nil && (st == "running" || st == "stopping") &&
				!job.Standing && !strings.EqualFold(strings.TrimSpace(string(job.Kind)), "monitor") &&
				len(job.Advertised) == 0 && !strings.Contains(strings.ToLower(job.Command), "schedule_wakeup") {
				return true, false
			}
		}
	}
	return false, false
}

func (a *app) inspectScheduledTaskSessions(ctx context.Context, sessionIDs []string) map[string]pluginapi.ScheduledTaskSessionStatus {
	if a == nil || a.RT == nil || len(sessionIDs) == 0 {
		return nil
	}
	out := make(map[string]pluginapi.ScheduledTaskSessionStatus, len(sessionIDs))
	for _, sid := range sessionIDs {
		_, tracked := a.scheduledRunning.Load(sid)
		exists := false
		if a.RT.Data != nil && a.RT.Data.Store != nil {
			_, err := a.RT.Data.Store.Get(ctx, sid)
			exists = err == nil
		}
		out[sid] = pluginapi.ScheduledTaskSessionStatus{Exists: exists, Running: tracked}
	}
	_ = a.RT.CallUI(ctx, func() {
		for _, sid := range sessionIDs {
			st := out[sid]
			_, found := a.FindSession(sid)
			running, waiting := a.scheduledSessionLiveStateOnUI(sid)
			st.Exists = st.Exists || found || (a.Views != nil && a.Views[sid] != nil)
			st.Running = st.Running || running
			st.WaitingApproval = waiting
			out[sid] = st
		}
	})
	return out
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
