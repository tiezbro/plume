// plugin.go 定义 plume.subagents L3 原生内置插件主结构体、清单、生命周期与 Agent/会话事件贡献实现。
package subagents

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/childchat"
	"plume/internal/app/shell/builtin/collab/subagents/nativeview"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/resources"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/tokens/icons"
)

var (
	_ stateplugins.BuiltinPlugin                    = (*Plugin)(nil)
	_ stateplugins.Prioritized                      = (*Plugin)(nil)
	_ stateplugins.AgentContributor                 = (*Plugin)(nil)
	_ stateplugins.SessionEventSubscriber           = (*Plugin)(nil)
	_ stateplugins.PanelTabContributor              = (*Plugin)(nil)
	_ stateplugins.PanelTabMetaProvider             = (*Plugin)(nil)
	_ stateplugins.ChatCardContributor              = (*Plugin)(nil)
	_ stateplugins.RoundTranscriptStatusContributor = (*Plugin)(nil)
	_ stateplugins.MentionContributor               = (*Plugin)(nil)
	_ stateplugins.MentionVersionProvider           = (*Plugin)(nil)
	_ stateplugins.EnvironmentSectionContributor    = (*Plugin)(nil)
	_ stateplugins.CommandContributor               = (*Plugin)(nil)
	_ stateplugins.SettingsContributor              = (*Plugin)(nil)
	_ stateplugins.SettingsOverlayContributor       = (*Plugin)(nil)
)

// Host 定义子智能体插件对主壳层的显式回调依赖。
type Host struct {
	ChildChat                          *childchat.Host
	HasPendingApprovalForSession       func(sessionID string) bool
	ModelForSession                    func(sessionID string) (state.ComposerModel, bool)
	StartTurn                          func(v *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment)
	StopSession                        func(sessionID string)
	SyncCurrentSessionPanelPersistence func()
	TogglePanelKindShortcut            func(kind state.PanelTabKind)
}

type uiMount struct {
	ctx         *ui.Context
	rev         *ui.Signal[uint64]
	overlayOnly bool
}

// Plugin 是 plume.subagents 内置插件的 L3 原生宿主适配器。
type Plugin struct {
	app              *state.App
	shellHost        *Host
	mu               sync.RWMutex
	host             stateplugins.HostContext
	uiMounts         []*uiMount
	store            *domain.Store
	reg              *domain.Registry
	childPane        *childchat.ChildPane
	enabled          atomic.Bool
	selectedTask     map[string]string
	panelTabTasks    map[int]string
	ui               *panelUIState
	manualClosed     map[string]bool
	cancelTruncation func()
	settings         *settingsUIState
}

// New 构造绑定指定应用状态内核的子智能体内置插件实例。
func New(a *state.App, h *Host) *Plugin {
	if h == nil {
		h = &Host{}
	}
	st := domain.NewMemoryStore()
	p := &Plugin{
		app: a, shellHost: h, store: st, childPane: childchat.New(h.ChildChat),
		selectedTask: map[string]string{}, panelTabTasks: map[int]string{}, ui: newPanelUIState(),
		manualClosed: map[string]bool{}, settings: newSettingsUIState(),
	}
	p.reg = p.newRegistry(st)
	st.SetOnChange(func() { p.requestRepaint() })
	return p
}

func (p *Plugin) newRegistry(st *domain.Store) *domain.Registry {
	homeDir, _ := os.UserHomeDir()
	opts := domain.RegistryOptions{Store: st, Runner: &appRunner{plugin: p}, UserHomeDir: homeDir}
	if p.app != nil {
		opts.CollabHub, opts.ChildTasks = p.app.RT.Collab.Hub(), p.app.RT.Collab.ChildTasks()
	}
	reg := domain.NewRegistry(opts)
	reg.SetToolsProvider(p.availableToolOptions)
	return reg
}

// Registry 返回底层 L1 纯领域子智能体调度器（供测试与诊断核验）。
func (p *Plugin) Registry() *domain.Registry {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.reg
}

func (p *Plugin) hostCtx() stateplugins.HostContext {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.host
}

// Manifest 声明 plume.subagents 的保留 ID、双语展示文案、分类、图标与热停用元数据。
func (p *Plugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID: domain.PluginID, Version: "1.0.0",
		Name:     func(m locales.Messages) string { return bundleFor(m).PluginName },
		Desc:     func(m locales.Messages) string { return bundleFor(m).PluginDesc },
		Category: stateplugins.CategoryCollaboration, Icon: icons.Bot,
		DefaultEnabled: true, CanDisable: true,
		Capabilities: []string{
			"agent.tools", "agent.hooks", "panel.tab", "chat.cards",
			"transcript.status", "composer.mentions", "environment.section", "commands", "settings",
		},
	}
}

// Priority 返回子智能体插件的确定性贡献派发顺序。
func (p *Plugin) Priority() int { return 20 }

// Activate 激活子智能体插件：打开原子持久化库、执行启动 Reconcile、注册 agent:// 资源协议并同步运行时句柄。
func (p *Plugin) Activate(ctx stateplugins.HostContext) error {
	dataDir := ""
	if ctx != nil {
		dataDir = strings.TrimSpace(ctx.DataDir())
	}
	if dataDir == "" && p.app != nil {
		dataDir = strings.TrimSpace(p.app.DataDir)
	}
	st := domain.NewMemoryStore()
	if dataDir != "" {
		if opened, err := domain.OpenStore(dataDir); err == nil {
			st = opened
		}
	}
	reg := p.newRegistry(st)
	st.SetOnChange(func() { p.requestRepaint() })
	reg.SetOnChange(func() { p.requestRepaint() })
	if liveIDs := p.collectLiveSessionIDs(); liveIDs != nil {
		_, _ = st.Reconcile(liveIDs)
	}

	p.mu.Lock()
	p.host, p.store, p.reg = ctx, st, reg
	p.mu.Unlock()

	p.hookStoreTruncation()
	p.registerResourceProxy(reg)
	p.enabled.Store(true)
	p.requestRepaint()
	return nil
}

func (p *Plugin) registerResourceProxy(reg *domain.Registry) {
	if p.app == nil || p.app.RT.Agent == nil || p.app.RT.Agent.ResourceRouter() == nil {
		return
	}
	router, baseHandler := p.app.RT.Agent.ResourceRouter(), reg.ResourceHandler()
	_ = router.Register(&resources.FuncHandler{
		SchemeName: baseHandler.Scheme(), Desc: baseHandler.Description(),
		ListFn: func(ctx context.Context, scope resources.Scope) ([]resources.Entry, error) {
			if cur := p.Registry(); p.enabled.Load() && cur != nil {
				return cur.ResourceHandler().List(ctx, scope)
			}
			return nil, nil
		},
		ResolveFn: func(ctx context.Context, parsed resources.ParsedURL, scope resources.Scope) (resources.Resource, error) {
			if cur := p.Registry(); p.enabled.Load() && cur != nil {
				return cur.ResourceHandler().Resolve(ctx, parsed, scope)
			}
			return resources.Resource{}, resources.ErrNotFound
		},
	})
}

// Deactivate 热停用子智能体插件：取消在途子任务、释放所有 ChildPane 审批认领与暂态状态。
func (p *Plugin) Deactivate(_ context.Context) error {
	p.enabled.Store(false)
	p.mu.Lock()
	host, reg := p.host, p.reg
	p.host = nil
	p.mu.Unlock()
	if p.cancelTruncation != nil {
		p.cancelTruncation()
		p.cancelTruncation = nil
	}
	if reg != nil {
		reg.SetOnChange(nil)
		reg.StopAll()
	}
	if p.childPane != nil {
		p.childPane.ReleaseAll()
	}
	clear(p.selectedTask)
	clear(p.panelTabTasks)
	p.ui = newPanelUIState()
	clear(p.manualClosed)
	p.resetSettingsOverlaysQuiet()
	p.notifyMounts(false, kit.DomainPanel, kit.DomainPlugins, kit.DomainSettings, kit.DomainOverlays)
	if host != nil {
		host.RequestRepaint()
	}
	return nil
}

// AgentTools 贡献 task、stop_subagent、yield 三个原生子智能体工具。
func (p *Plugin) AgentTools() []agent.Tool {
	if reg := p.Registry(); reg != nil {
		return reg.Tools()
	}
	return nil
}

// AgentHooks 贡献子智能体会话提示词与父会话防空转监控钩子。
func (p *Plugin) AgentHooks() []agent.Hook {
	if reg := p.Registry(); reg != nil {
		return []agent.Hook{reg.AgentHook()}
	}
	return nil
}

// AllowToolForSession 按角色工具白名单与子会话安全规则过滤可见工具。
func (p *Plugin) AllowToolForSession(sessionID, toolName string) bool {
	if reg := p.Registry(); p.enabled.Load() && reg != nil {
		return reg.AllowToolForSession(sessionID, toolName)
	}
	return true
}

// OnSessionEvent 监听 session.deleted、session.archived 与 turn.finished 生命周期事件并驱动清理/状态推进。
func (p *Plugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	reg := p.Registry()
	if !p.enabled.Load() || ev.SessionID == "" || reg == nil {
		return
	}
	switch ev.Kind {
	case stateplugins.EventSessionDeleted:
		reg.OnParentRemoved(ev.SessionID, true)
		delete(p.selectedTask, ev.SessionID)
		p.clearSessionTabBindings(ev.SessionID)
		delete(p.manualClosed, ev.SessionID)
		p.requestRepaint()
	case stateplugins.EventSessionArchived:
		if ev.Archived {
			reg.OnParentRemoved(ev.SessionID, false)
			p.requestRepaint()
		}
	case stateplugins.EventTurnFinished:
		if _, isChild := reg.Store().FindBySession(ev.SessionID); isChild {
			errMsg := ""
			if p.app != nil && p.app.Views[ev.SessionID] != nil && p.app.Views[ev.SessionID].LastStop != nil {
				errMsg = strings.TrimSpace(p.app.Views[ev.SessionID].LastStop.Error)
			}
			reg.OnChildTurnFinished(ev.SessionID, ev.Outcome, errMsg)
			return
		}
		if ev.Outcome == "cancelled" {
			reg.OnParentStopped(ev.SessionID)
		}
	}
}

func (p *Plugin) collectLiveSessionIDs() map[string]bool {
	if p.app == nil {
		return nil
	}
	live := map[string]bool{}
	if p.app.RT.Data.Store != nil {
		if ids, err := p.app.RT.Data.Store.ListLiveIDs(context.Background()); err == nil {
			for _, id := range ids {
				live[id] = true
			}
			return live
		}
	}
	if len(p.app.Sessions) == 0 && len(p.app.Views) == 0 {
		return nil
	}
	for _, s := range p.app.Sessions {
		live[s.ID] = true
	}
	for id := range p.app.Views {
		live[id] = true
	}
	delete(live, "")
	return live
}

func (p *Plugin) mountSignal(overlayOnly bool) *ui.Signal[uint64] {
	rev, c := ui.NewSignal[uint64](0), currentUIContext()
	if p == nil || c == nil {
		return rev
	}
	m := &uiMount{ctx: c, rev: rev, overlayOnly: overlayOnly}
	p.mu.Lock()
	p.uiMounts = append(p.uiMounts, m)
	p.mu.Unlock()
	ui.OnCleanup(func() {
		p.mu.Lock()
		p.uiMounts = slices.DeleteFunc(p.uiMounts, func(cur *uiMount) bool { return cur == m })
		p.mu.Unlock()
	})
	return rev
}

func (p *Plugin) mountUISignal() *ui.Signal[uint64]      { return p.mountSignal(false) }
func (p *Plugin) mountOverlaySignal() *ui.Signal[uint64] { return p.mountSignal(true) }

// notifyMounts 线程安全地向已挂载视图投递修订号更新，并把宿主域信号并入窗口主线程，杜绝窗口外同步 flush panic。
func (p *Plugin) notifyMounts(overlayOnly bool, domains ...kit.UIDomain) {
	if p == nil {
		return
	}
	p.mu.RLock()
	mounts := append([]*uiMount(nil), p.uiMounts...)
	p.mu.RUnlock()
	postedDomains := false
	for _, m := range mounts {
		if (overlayOnly && !m.overlayOnly) || m.ctx == nil {
			continue
		}
		mount := m
		emitDomains := !postedDomains && p.app != nil && len(domains) > 0
		postedDomains = postedDomains || emitDomains
		mount.ctx.Post(func() {
			mount.rev.Update(func(v uint64) uint64 { return v + 1 })
			if emitDomains {
				p.app.Signals.Notify(domains...)
			}
		})
	}
	if !postedDomains && p.app != nil && len(domains) > 0 && p.app.RT != nil && p.app.RT.HasDispatch() {
		p.app.RT.PostUI(func() { p.app.Signals.Notify(domains...) })
	}
}

func (p *Plugin) bump(overlayOnly bool, domains ...kit.UIDomain) {
	if currentUIContext() != nil {
		p.notifyMounts(overlayOnly)
		if p != nil && p.app != nil && len(domains) > 0 {
			p.app.Signals.Notify(domains...)
		}
		return
	}
	p.notifyMounts(overlayOnly, domains...)
}

func (p *Plugin) bumpUI(domains ...kit.UIDomain) { p.bump(false, domains...) }
func (p *Plugin) bumpOverlay()                   { p.bump(true, kit.DomainOverlays) }

func (p *Plugin) dispatchUI(fn func()) {
	if fn != nil && p.app != nil {
		p.app.RT.PostUI(fn)
	} else if fn != nil {
		fn()
	}
}

func (p *Plugin) requestRepaint() {
	p.notifyMounts(false, kit.DomainPanel, kit.DomainPlugins)
	if host := p.hostCtx(); host != nil {
		host.RequestRepaint()
	} else if p.app != nil && p.app.RT.HasDispatch() {
		p.app.RT.Dispatch(func() {})
	}
}

func (p *Plugin) notifyToast(text string, isError bool) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if host := p.hostCtx(); host != nil {
		host.NotifyToast(text, isError)
	} else if p.app != nil {
		p.dispatchUI(func() { p.app.PushToast(ui.Toast{Title: text, Type: chooseStr(isError, "error", "")}) })
	}
}

func (p *Plugin) hasPendingApproval(sessionID string) bool {
	return p.app != nil && sessionID != "" && p.shellHost.HasPendingApprovalForSession != nil && p.shellHost.HasPendingApprovalForSession(sessionID)
}

// SetEngineMetaResolver 将外部引擎展示元数据动态解析器注入 nativeview（传 nil 复位为通用回退）。
func SetEngineMetaResolver(fn func(provider string) (id, pluginID, engineID, displayName, icon string, ok bool)) {
	if fn == nil {
		nativeview.SetMetaResolver(nil)
		return
	}
	nativeview.SetMetaResolver(func(provider string) (nativeview.EngineMeta, bool) {
		id, pid, eid, name, icon, ok := fn(provider)
		return nativeview.EngineMeta{ID: id, PluginID: pid, EngineID: eid, DisplayName: name, Icon: icon}, ok
	})
}
