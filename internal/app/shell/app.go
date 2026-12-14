// app.go 定义主应用状态结构体 app 与初始化/收尾入口 newApp / close。
package shell

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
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
	shellbuiltin "plume/internal/app/shell/builtin"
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
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/tools"
	"plume/internal/core/llm"
	"plume/internal/core/llm/anthropic"
	"plume/internal/core/llm/ops"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
)

type panelHosts struct {
	files      panelfiles.Host
	preview    panelpreview.Host
	git        panelgit.Host
	plan       panelplan.Host
	terminal   panelterminal.Host
	skinstudio panelskinstudio.Host
	frame      panelframe.Host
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
	overlayBuilders        deskoverlays.OverlayBuilders
	settings               settingsHosts
	panels                 panelHosts
	sidebar                sidebarHosts
	desktop                desktopHosts
	onboarding             deskonboarding.State
	chat                   chatHosts
	turnHost               turnhost.Host
	builtinHost            shellbuiltin.Host
	pluginUIMgr            *pluginui.Manager
	extUI                  *pluginui.ExternalUIAdapter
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
	worktreeChipMounted    sync.Map
	buildBackdropLayer     func(scope string)
	claimStewardFn         func(pluginID string) error
	stopStewardFn          func()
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
		Panels: state.PanelHostState{
			NewTerminal:    terminal.New,
			SessionWindows: map[string]*state.SessionPopoutWindow{},
		},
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
		if a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := shellbuiltin.Shutdown(shutCtx, &a.App); err != nil {
				log.Printf("builtin plugins shutdown warning: %v", err)
			}
			shutCancel()
		}
		deskwin.CloseAllSessionTerminals(&a.App, &a.desktop.windows)
	})
}

func anthropicModel(gateway magpie.Gateway, modelID string) agent.Model {
	if api := llm.APIFormat(gateway.API); api == llm.APIOpenAIResponses || api == llm.APIOpenAIChat {
		return ops.NewProviderClient(llm.ProviderConfig{
			ID: "magpie", Name: "Magpie", API: api, BaseURL: gateway.BaseURL, APIKey: gateway.APIKey, Enabled: true,
		}, modelID, llm.DefaultMaxOutputTokens, nil)
	}
	// Magpie 的网关替 Chat Completions、Responses、Anthropic Messages 都做翻译，默认走 Messages 协议。
	return anthropic.NewAnthropic(anthropic.AnthropicConfig{BaseURL: gateway.BaseURL, APIKey: gateway.APIKey, Model: modelID, Provider: "magpie"})
}

func (a *app) inspectLocalPluginDir(dir string) (turnhost.LocalInspectInfo, error) {
	res, err := pluginruntime.InspectLocalDir(dir)
	if err != nil {
		return turnhost.LocalInspectInfo{}, err
	}
	return turnhost.LocalInspectInfo{
		Dir: res.Dir, ID: res.ID, DisplayName: res.DisplayName, Version: res.Version,
		Description: res.Description, Runtime: res.Runtime, ProtocolVersion: res.ProtocolVersion,
		Observe: res.Observe, Manage: res.Manage,
		Capabilities: append([]string(nil), res.Capabilities...), Domains: append([]string(nil), res.Domains...),
		Engines: append([]string(nil), res.Engines...), ProcessBinaries: append([]string(nil), res.ProcessBinaries...),
		ManifestSHA256: res.ManifestSHA256, ArtifactPath: res.ArtifactPath,
		ArtifactSHA256: res.ArtifactSHA256, UIAssetsDigest: res.UIAssetsDigest, HasSettings: res.HasSettings,
	}, nil
}

func (a *app) pluginDetailMeta(pluginID string) (turnhost.PluginDetailInfo, bool) {
	rt := a.pluginRT.Load()
	if rt == nil || pluginID == "" {
		return turnhost.PluginDetailInfo{}, false
	}
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == pluginID {
			hasInline := a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil && a.RT.Ext.Plugins.SettingsContributorFor(e.ID) != nil
			return turnhost.PluginDetailInfo{
				ID: e.ID, Name: e.Name, Description: e.Description, Version: e.Version,
				Runtime: e.Runtime, Observe: e.Observe, Manage: e.Manage,
				Permissions: append([]string(nil), e.Capabilities...), Dir: e.Dir,
				HasSettings: e.HasSettings || hasInline, HasInlineSettings: hasInline,
			}, true
		}
	}
	return turnhost.PluginDetailInfo{}, false
}

func (a *app) installedPluginMetaMap() map[string]turnhost.InstalledPluginMeta {
	rt := a.pluginRT.Load()
	if rt == nil {
		return nil
	}
	entries := rt.CatalogSnapshot()
	if len(entries) == 0 {
		return nil
	}
	out := make(map[string]turnhost.InstalledPluginMeta, len(entries))
	for _, e := range entries {
		var conflicts []turnhost.PluginServiceConflict
		if len(e.ServiceConflicts) > 0 {
			conflicts = make([]turnhost.PluginServiceConflict, len(e.ServiceConflicts))
			for i, c := range e.ServiceConflicts {
				conflicts[i] = turnhost.PluginServiceConflict{
					Service:        c.Service,
					WinnerPluginID: c.WinnerPluginID,
					IsWinner:       c.IsWinner,
					Others:         append([]string(nil), c.Others...),
				}
			}
		}
		out[e.ID] = turnhost.InstalledPluginMeta{
			ID: e.ID, Dir: e.Dir, Origin: e.Origin, Runtime: e.Runtime,
			Status: e.Status, DesiredEnabled: e.DesiredEnabled, Phase: e.Phase,
			Reason: e.Reason, Observe: e.Observe, Manage: e.Manage,
			Capabilities: append([]string(nil), e.Capabilities...),
			HasSettings:  e.HasSettings, LocalTrustPending: e.LocalTrustPending,
			ServiceConflicts: conflicts,
		}
	}
	return out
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

func buildSessionObsPayload(ev stateplugins.SessionEvent) pluginruntime.SessionLifecyclePayload {
	p := pluginruntime.SessionLifecyclePayload{
		Outcome: ev.Outcome, TurnID: ev.TurnID, ParentID: ev.ParentID, Deleted: ev.Deleted,
	}.WithTimestamp(ev.Timestamp)
	if ev.Kind == stateplugins.EventSessionArchived || ev.Archived {
		archived := ev.Archived
		p.Archived = &archived
	}
	return p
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
		emitter.SyncDiff(a.collectSessionStatusSnaps(), func(sid string) (int64, int64) { return sessionViewTimestamps(a.Views[sid], false) })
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
				st.StartedAtMs, st.FinishedAtMs = sessionViewTimestamps(v, st.Running)
				out[sid] = st
			}
		}
	}
	return out
}

func sessionViewTimestamps(v *state.SessionView, running bool) (startedAtMs, finishedAtMs int64) {
	if v == nil {
		return 0, 0
	}
	if !v.TurnRun.StartedAt.IsZero() {
		startedAtMs = v.TurnRun.StartedAt.UnixMilli()
	}
	for i := len(v.Messages) - 1; i >= 0; i-- {
		msg := v.Messages[i]
		if msg == nil || (msg.Done && running) {
			continue
		}
		if startedAtMs == 0 {
			if !msg.RunStartedAt.IsZero() {
				startedAtMs = msg.RunStartedAt.UnixMilli()
			} else if !msg.StartedAt.IsZero() {
				startedAtMs = msg.StartedAt.UnixMilli()
			}
		}
		if msg.Done && !msg.FinishedAt.IsZero() {
			finishedAtMs = msg.FinishedAt.UnixMilli()
			break
		}
	}
	return startedAtMs, finishedAtMs
}

func (b *externalCommandMentionBridge) MentionItems(req stateplugins.MentionQuery, _ locales.Messages) []stateplugins.MentionItem {
	if b == nil || b.pluginRT == nil || b.pluginRT.MentionHub() == nil {
		return nil
	}
	key, snap := req.Query+"\x00"+req.SessionID+"\x00"+req.CWD, b.mentionCache.Load()
	if snap != nil && snap.key == key && time.Since(snap.at) < 2*time.Second {
		return snap.items
	}
	if issued := b.mentionIssued.Load(); b.rt != nil && (issued == nil || issued.key != key || time.Since(issued.at) >= 2*time.Second) {
		b.mentionIssued.Store(&extMentionReq{key: key, at: time.Now()})
		seq := b.mentionSeq.Add(1)
		hub := b.pluginRT.MentionHub()
		rt := b.rt
		q := req.Query
		sid := req.SessionID
		cwd := req.CWD
		rt.Spawn(func() {
			timer, parent := time.NewTimer(60*time.Millisecond), cmp.Or(rt.LifeCtx, context.Background())
			defer timer.Stop()
			select {
			case <-parent.Done():
				return
			case <-timer.C:
			}
			if b.mentionSeq.Load() != seq {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
			raw := hub.Query(ctx, q, sid, cwd, 25)
			cancel()
			if b.mentionSeq.Load() != seq {
				return
			}
			items := make([]stateplugins.MentionItem, 0, len(raw))
			for _, r := range raw {
				items = append(items, stateplugins.MentionItem{
					ID:         "ext:" + r.PluginID + ":" + cmp.Or(r.ID, r.Label),
					InsertText: cmp.Or(r.InsertText, "@"+r.Label),
					Title:      r.Label,
					Subtitle:   cmp.Or(r.Description, r.PluginID),
					Category:   cmp.Or(r.Kind, r.PluginID),
					Icon:       icons.Puzzle,
					Priority:   100,
				})
			}
			b.mentionCache.Store(&extMentionSnapshot{key: key, at: time.Now(), items: items})
			rt.Dispatch(func() { b.app.Signals.Notify(kit.DomainComposer) })
		})
	}
	if snap != nil && snap.key == key {
		return snap.items
	}
	return nil
}

func (a *app) isScheduledSessionBusyOnUI(sid string) bool {
	if a == nil || sid == "" {
		return false
	}
	hasApproval := func(target string) bool {
		if chattools.HasPendingApprovalForSession(&a.App, target) {
			return true
		}
		return slices.ContainsFunc(a.AgentRuntime.Approvals, func(pa *state.PendingApproval) bool {
			return pa != nil && (pa.Req.SessionID == target || (pa.HumanReq != nil && pa.HumanReq.SessionID == target))
		})
	}
	if a.IsRunning(sid) || hasApproval(sid) {
		return true
	}
	if a.RT != nil && a.RT.Collab != nil {
		if ct := a.RT.Collab.ChildTasks(); ct != nil {
			if cnt, _ := ct.PendingSummary(sid); cnt > 0 {
				return true
			}
		}
		if a.RT.Collab.Waiters != nil {
			if cnt, _ := a.RT.Collab.Waiters.PendingSummary(sid); cnt > 0 {
				return true
			}
		}
	}
	for _, s := range a.Sessions {
		if s.ParentSessionID == sid && strings.TrimSpace(s.Owner) == "plume.subagents" {
			_, tracked := a.scheduledRunning.Load(s.ID)
			if a.IsRunning(s.ID) || tracked || hasApproval(s.ID) {
				return true
			}
		}
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.List(sid) {
			st := strings.ToLower(strings.TrimSpace(string(job.Status)))
			if job.FinishedAt == nil && (st == "running" || st == "stopping") &&
				!job.Standing && !strings.EqualFold(strings.TrimSpace(string(job.Kind)), "monitor") &&
				len(job.Advertised) == 0 && !strings.Contains(strings.ToLower(job.Command), "schedule_wakeup") {
				return true
			}
		}
	}
	return false
}
