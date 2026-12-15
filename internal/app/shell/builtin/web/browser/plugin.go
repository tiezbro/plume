// Package browser 实现 plume.browser（内置浏览器，内置不可卸载、支持热停用 CanDisable: true）的 L3 原生桌面插件适配器：
// 提供 OpenURL 外链分流、5 个 browser_* 工具与内置技能、右侧多标签面板、虚拟光标锁态、快捷键、设置页与会话清理。
// plugin.go 定义 Plugin 主结构体、Host 契约、Manifest、生命周期 Activate/Deactivate、OpenURL 分流与事件订阅。
package browser

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/icons"
)

const browserPluginPriority = 40

var (
	_ stateplugins.BuiltinPlugin              = (*Plugin)(nil)
	_ stateplugins.Prioritized                = (*Plugin)(nil)
	_ stateplugins.AgentContributor           = (*Plugin)(nil)
	_ stateplugins.PanelTabContributor        = (*Plugin)(nil)
	_ stateplugins.PanelTabMetaProvider       = (*Plugin)(nil)
	_ stateplugins.CommandContributor         = (*Plugin)(nil)
	_ stateplugins.SettingsContributor        = (*Plugin)(nil)
	_ stateplugins.SettingsOverlayContributor = (*Plugin)(nil)
	_ stateplugins.SessionEventSubscriber     = (*Plugin)(nil)
	_ stateplugins.LinkOpenerContributor      = (*Plugin)(nil)
)

// Host 定义内置浏览器插件对主壳层的显式回调依赖。
type Host struct {
	MainWindow                         func() *mygo.Window
	OpenExternal                       func(rawURL, sessionID string, forceExternal bool) error
	StopSession                        func(sessionID string)
	SyncCurrentSessionPanelPersistence func()
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type browserLifecycle struct {
	host      stateplugins.HostContext
	runCtx    context.Context
	runCancel context.CancelFunc
}

// Plugin 是 plume.browser 内置插件的 L3 原生宿主适配器（不可停用）。
type Plugin struct {
	app          *state.App
	shellHost    *Host
	settings     *domain.SettingsStore
	driver       *MyGoDriver
	mgr          *domain.Manager
	syncer       *domain.ChromeSyncer
	searchRunner *WebViewSearchRunner
	tools        []agent.Tool
	hooks        []agent.Hook
	batchSC      *domain.BatchShortCircuit

	life          atomic.Pointer[browserLifecycle]
	enabled       atomic.Bool
	uiNotif       browserUINotifier
	reloadingTabs sync.Map                           // "sid\x00tabID" -> struct{}，去重后台 LRU 懒重载
	inspectCancel atomic.Pointer[context.CancelFunc] // 后台元素检查轮询取消句柄
	inspectResult atomic.Pointer[pendingInspectHit]  // 后台捕获到的元素结果（供主线程消费）

	// 以下均为 UI 主线程独占状态（零锁）。
	inBuild                                                              bool
	panelRev, settingsRev, bookmarkRev, inspectRev, overlayRev, focusRev *ui.Signal[uint64]
	addrDrafts                                                           map[string]string // sessionID -> 地址栏输入草稿
	addrDraftSigs                                                        map[string]*ui.Signal[string]
	addrFocused                                                          map[string]bool
	pendingNewTab                                                        map[string]bool // sessionID -> ⌘T/+ 新建标签待回车以 newTab=true 打开
	addrEls                                                              map[string]*ui.Element
	emptyAddrEls                                                         map[string]*ui.Element
	popoutState                                                          map[int]bool      // tabID -> 上一帧是否独立窗（变化时卸载该会话句柄按新工厂重建）
	panelTabSessions                                                     map[int]string    // panelTabID -> poolSessionID，供关标签时精准静音销毁句柄
	userDismissedPanel                                                   map[string]bool   // poolSessionID -> 本轮用户主动收起/关闭浏览器面板，禁止 Agent 强弹打断
	lastPanelTabTitle                                                    map[string]string // poolSessionID -> 上次已广播给外层面板顶栏的标题（去重防导航风暴重绘）
	userPinnedTab                                                        map[string]bool   // sessionID -> 用户在多 Agent 运行期间手动切过标签，避免强制拉回视角
	viewportMenuOpen                                                     bool
	viewportAnchor                                                       ui.Element
	moreMenuOpen                                                         bool
	moreAnchor                                                           ui.Element
	vpCustomWSig, vpCustomHSig                                           *ui.Signal[string]
	inspectActive                                                        bool
	inspectCard                                                          *InspectCapture
	inspectSession                                                       string
	settingsUI                                                           browserSettingsUIState
	startPage                                                            *startPageController
}

// New 构造绑定指定共享应用内核的 plume.browser 插件实例。
func New(a *state.App, h *Host) *Plugin {
	dataDir := ""
	if a != nil {
		dataDir = a.DataDir
	}
	sh := h.orEmpty()
	st := domain.NewSettingsStore(dataDir)
	p := &Plugin{
		app:                a,
		shellHost:          sh,
		settings:           st,
		panelRev:           ui.NewSignal[uint64](0),
		settingsRev:        ui.NewSignal[uint64](0),
		bookmarkRev:        ui.NewSignal[uint64](0),
		inspectRev:         ui.NewSignal[uint64](0),
		overlayRev:         ui.NewSignal[uint64](0),
		focusRev:           ui.NewSignal[uint64](0),
		addrDrafts:         map[string]string{},
		addrDraftSigs:      map[string]*ui.Signal[string]{},
		addrFocused:        map[string]bool{},
		pendingNewTab:      map[string]bool{},
		addrEls:            map[string]*ui.Element{},
		emptyAddrEls:       map[string]*ui.Element{},
		popoutState:        map[int]bool{},
		panelTabSessions:   map[int]string{},
		userDismissedPanel: map[string]bool{},
		lastPanelTabTitle:  map[string]string{},
		userPinnedTab:      map[string]bool{},
		vpCustomWSig:       ui.NewSignal("1280"),
		vpCustomHSig:       ui.NewSignal("800"),
	}
	p.driver = NewMyGoDriver(a, sh.MainWindow, p.openBackgroundTab, p.notifyLocalUI)
	p.driver.onPageMeta = p.onPageMetaChanged
	p.mgr = domain.NewManager(p.driver, st)
	p.driver.onPopupLogin = func(sessionID, tabID string, res domain.PopupLoginResult) {
		p.mgr.RecordPopupLoginResult(sessionID, tabID, res)
	}
	p.mgr.SetSessionPoolResolver(p.resolveWorkspacePool)
	p.mgr.SetOnChange(p.requestRepaint)
	p.mgr.SetOnActivityChange(p.notifyLocalUI)
	p.mgr.SetRevokeCallbacks(RevokeLocalHTMLByTab, RevokeLocalHTMLBySession, RevokeAllLocalHTML)
	p.driver.SetApprovedOriginChecker(p.mgr.IsOriginApproved)
	p.syncer = domain.NewChromeSyncer(nil, p.driver)
	p.syncer.SetOnStatus(func(domain.ChromeSyncStatus) { p.notifyLocalUI() })
	p.searchRunner = NewWebViewSearchRunner(p)
	p.tools, p.batchSC = domain.NewTools(p.mgr, domain.ToolOptions{
		DataDir:         dataDir,
		OnPageOpened:    p.onAgentOpenedPage,
		OnAgentActivity: p.onAgentActivity,
	})
	p.hooks = []agent.Hook{
		domain.NewSkillPromptHook(),
		domain.NewBatchResetHook(p.batchSC),
	}
	p.startPage = newStartPageController(startPageHost{
		Settings: st,
		LifeCtx:  p.lifeCtx,
		OpenInput: func(sessionID, cwd, raw string) {
			p.consumePendingNewTab(sessionID)
			p.navigateFromOmnibox(locNow(), sessionID, cwd, raw, true)
		},
		NotifyToast: p.notifyToast,
		NotifySearchEngineChanged: func() {
			p.bumpSignal(p.settingsRev)
		},
	})
	return p
}

// Manager 返回底层纯领域标签页管理器（供测试与集成核验）。
func (p *Plugin) Manager() *domain.Manager { return p.mgr }

// SettingsStore 返回浏览器持久化配置存储。
func (p *Plugin) SettingsStore() *domain.SettingsStore { return p.settings }

// Manifest 声明 plume.browser 为默认开启、不可卸载但允许用户热停用（CanDisable: true）的内置工作区插件。
func (p *Plugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             domain.PluginID,
		Version:        "1.0.0",
		Name:           func(m locales.Messages) string { return m.BrowserPluginName() },
		Desc:           func(m locales.Messages) string { return m.BrowserPluginDesc() },
		Category:       stateplugins.CategoryWorkspace,
		Icon:           icons.Compass,
		DefaultEnabled: true,
		CanDisable:     true,
		Capabilities:   []string{"agent.tools", "agent.hooks", "panel.tabs", "commands", "settings"},
	}
}

// Priority 返回确定性贡献派发顺序。
func (p *Plugin) Priority() int { return browserPluginPriority }

// Activate 激活内置浏览器：创建插件独立运行上下文、加载配置、启动可选 Chrome Cookie 同步并注册工具与钩子。
func (p *Plugin) Activate(ctx stateplugins.HostContext) error {
	baseCtx := context.Background()
	if ctx != nil && ctx.Context() != nil {
		baseCtx = ctx.Context()
	} else if p.app != nil && p.app.RT != nil && p.app.RT.LifeCtx != nil {
		baseCtx = p.app.RT.LifeCtx
	}
	runCtx, runCancel := context.WithCancel(baseCtx)

	old := p.life.Swap(&browserLifecycle{
		host:      ctx,
		runCtx:    runCtx,
		runCancel: runCancel,
	})
	if old != nil && old.runCancel != nil {
		old.runCancel()
	}

	if ctx != nil && strings.TrimSpace(ctx.DataDir()) != "" && p.settings.Path() == "" {
		p.settings = domain.NewSettingsStore(ctx.DataDir())
		p.startPage = newStartPageController(startPageHost{
			Settings: p.settings,
			LifeCtx:  p.lifeCtx,
			OpenInput: func(sessionID, cwd, raw string) {
				p.consumePendingNewTab(sessionID)
				p.navigateFromOmnibox(locNow(), sessionID, cwd, raw, true)
			},
			NotifyToast: p.notifyToast,
			NotifySearchEngineChanged: func() {
				p.bumpSignal(p.settingsRev)
			},
		})
	}
	settingsErr := p.settings.Reload()
	cur := p.settings.Get()

	if ctx != nil {
		for _, tl := range p.tools {
			ctx.RegisterAgentTool(tl)
		}
		for _, hk := range p.hooks {
			ctx.RegisterAgentHook(hk)
		}
	}
	p.enabled.Store(true)
	if p.app != nil && p.app.RT != nil && p.app.RT.Ext != nil && p.app.RT.Ext.ExtBundle != nil {
		if p.app.RT.Ext.ExtBundle.SearchEngine != nil {
			p.app.RT.Ext.ExtBundle.SearchEngine.SetBrowserBackend(p.searchRunner)
		}
		if p.app.RT.Ext.ExtBundle.Fetcher != nil {
			p.app.RT.Ext.ExtBundle.Fetcher.SetBrowserRenderer(p.searchRunner)
		}
	}

	if settingsErr != nil {
		p.notifyToast(locales.BrowserSettingsChromePaused(), true)
		return nil
	}
	if path := p.settings.Path(); path != "" {
		if err := p.syncer.LoadCleanupIndex(filepath.Join(filepath.Dir(path), "chrome-cleanup.json")); err != nil {
			p.notifyToast(locales.BrowserSettingsChromeCleanupFailed(), true)
			return nil
		}
	}
	status := p.syncer.Status()
	resume := cur.ChromeCookieSync && cur.ChromeSyncConfirmed && !status.Paused
	cleanup := !cur.ChromeCookieSync && status.SyncedCount > 0
	if resume || cleanup {
		p.applyChromeSettings()
	}
	return nil
}

// applyChromeSettings 只应用最后一次明确的开关状态，防止旧的异步请求在关闭后重新启动轮询。
func (p *Plugin) applyChromeSettings() {
	cur := p.settings.Get()
	if cur.ChromeCookieSync && !cur.ChromeSyncConfirmed {
		return
	}
	apply := p.syncer.RequestConfiguration(cur.ChromeCookieSync, cur.ChromeProfile)
	p.runAsyncIfEnabled(func(ctx context.Context) {
		if err := apply(ctx); err != nil && ctx.Err() == nil {
			p.notifyLocalUI()
		}
	})
}

// Deactivate 停用并立即取消插件运行上下文、释放后台同步协程、吊销全部本地令牌与关闭 WebView 句柄。
func (p *Plugin) Deactivate(_ context.Context) error {
	p.enabled.Store(false)
	if p.app != nil && p.app.RT != nil && p.app.RT.Ext != nil && p.app.RT.Ext.ExtBundle != nil {
		if p.app.RT.Ext.ExtBundle.SearchEngine != nil {
			p.app.RT.Ext.ExtBundle.SearchEngine.SetBrowserBackend(nil)
		}
		if p.app.RT.Ext.ExtBundle.Fetcher != nil {
			p.app.RT.Ext.ExtBundle.Fetcher.SetBrowserRenderer(nil)
		}
	}
	old := p.life.Swap(nil)
	if old != nil && old.runCancel != nil {
		old.runCancel()
	}
	p.stopInspectPoller()
	p.inspectResult.Store(nil)
	p.searchRunner.Close()
	p.syncer.Stop()
	p.mgr.CloseAll()
	RevokeAllLocalHTML()
	p.driver.Close()
	p.closeAllBrowserPanels()
	if p.startPage != nil {
		p.startPage.resetTransient()
	}
	p.uiNotif.Clear()
	if old != nil && old.host != nil {
		old.host.RequestRepaint()
	}
	return nil
}

// OpenLink 实现 stateplugins.LinkOpenerContributor，接管外链与本地 .html 的安全协议校验与内置/外部浏览器分流。
func (p *Plugin) OpenLink(rawURL, sessionID string, forceExternal bool) (bool, error) {
	if p == nil {
		return false, nil
	}
	return true, p.OpenURL(rawURL, sessionID, forceExternal)
}

// OpenURL 统一处理外链与本地 .html 分流：强制校验 scheme 白名单，按设置与 forceExternal 在内置浏览器与外部浏览器间分流。
func (p *Plugin) OpenURL(rawURL, sessionID string, forceExternal bool) error {
	// 强制协议白名单：严禁将 file://、smb://、UNC \\host\share、javascript:、data: 等非 http/https 交给 OpenExternal。
	_, isLocalCandidate, err := domain.ValidateOpenURLScheme(rawURL)
	if err != nil {
		return err
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" && p.app != nil {
		sid = p.app.ActiveSessionID()
	}
	if isLocalCandidate {
		if forceExternal || !p.enabled.Load() {
			return &domain.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
		}
		return p.OpenURLInPanel(sid, rawURL, true)
	}

	st := p.settings.Get()
	if !p.enabled.Load() || !domain.ShouldRouteExternalLinkInApp(rawURL, st, forceExternal) {
		if p.shellHost.OpenExternal != nil {
			return p.shellHost.OpenExternal(rawURL, sessionID, forceExternal)
		}
		if p.app != nil && p.app.OpenExternalURL != nil {
			return p.app.OpenExternalURL(rawURL)
		}
		return mygo.Shell.OpenExternal(rawURL)
	}
	return p.OpenURLInPanel(sid, rawURL, true)
}

// OpenURLInPanel 在指定会话的内置浏览器标签页中打开 URL 或本地 .html，并展开右侧浏览器面板（主线程零阻塞）。
func (p *Plugin) OpenURLInPanel(sessionID, rawURL string, newTab bool) error {
	cwd, dataDir := "", ""
	if p.app != nil {
		cwd = p.app.SessionCWD(sessionID)
		dataDir = p.app.DataDir
	}
	target, err := domain.ResolveTarget(rawURL, domain.PolicyOptions{CWD: cwd, DataDir: dataDir})
	if err != nil {
		return err
	}
	_, err = p.openTargetFromUI(sessionID, target, newTab, true)
	return err
}

// openBackgroundTab 处理无尺寸 window.open / target=_blank：仅放行 http/https（严禁本地 HTML），
// 且必须以 fromAgent: false 打开，绝不劫持 agentActiveID 或永久置位 turnActive 阻塞 LRU 淘汰。
func (p *Plugin) openBackgroundTab(sessionID, rawURL string) {
	if !p.enabled.Load() {
		return
	}
	target, err := domain.ResolveTarget(rawURL, domain.PolicyOptions{})
	if err != nil || target.Kind != domain.TargetHTTP {
		return
	}
	ctx, cancel := context.WithTimeout(p.lifeCtx(), browserAsyncOpTimeout)
	defer cancel()
	_, _, _ = p.mgr.OpenTab(ctx, sessionID, target, true, false)
	p.requestRepaint()
}

func (p *Plugin) onAgentOpenedPage(sessionID, _ string) {
	p.requestRepaint()
	p.postRevealPanelForAgent(sessionID)
}

func (p *Plugin) onAgentActivity(sessionID, _, _ string) {
	// 高频动作步进仅刷新浏览器局部视图，绝不借 DomainPanel 触发主窗口整壳重排；
	// 礼貌揭示：不抢走用户正在使用的「侧边聊天」等其他面板标签，也不在用户手动关闭后反复强弹。
	p.notifyLocalUI()
	p.postRevealPanelForAgent(sessionID)
}

// OpenPanelForSession 在 UI 主线程主动展开或聚焦指定会话对应的右侧内置浏览器面板（用户主动操作清除本轮抑制）。
func (p *Plugin) OpenPanelForSession(sessionID string) {
	if !p.enabled.Load() {
		return
	}
	poolSID, _ := p.mgr.ResolveActor(sessionID, "", "")
	delete(p.userDismissedPanel, poolSID)
	p.ensurePanelOpen(sessionID)
	p.bumpPanel()
}

// stopAgentAndUnlock 在 UI 主线程响应「停止并接管」按钮：解除该工作区全部 Agent 锁并中断活跃 Agent 轮次。
func (p *Plugin) stopAgentAndUnlock(sessionID string) {
	agents := p.mgr.ActiveAgentSessions(sessionID)
	p.mgr.ReleaseAgentLock(sessionID, "user_stop")
	if p.shellHost != nil && p.shellHost.StopSession != nil {
		stopped := map[string]struct{}{}
		if strings.TrimSpace(sessionID) != "" {
			p.shellHost.StopSession(sessionID)
			stopped[sessionID] = struct{}{}
		}
		for _, ag := range agents {
			if ag.AgentID != "" {
				if _, seen := stopped[ag.AgentID]; !seen {
					p.shellHost.StopSession(ag.AgentID)
					stopped[ag.AgentID] = struct{}{}
				}
			}
		}
	}
	p.bumpPanel()
	p.requestRepaint()
}

// stopSingleAgentAndUnlock 仅停止单个指定 Agent 并释放其租约，不影响其他并发 Agent 继续工作。
func (p *Plugin) stopSingleAgentAndUnlock(sessionID, agentID string) {
	p.mgr.ReleaseAgentLockForActor(sessionID, agentID, "user_stop_agent")
	if p.shellHost != nil && p.shellHost.StopSession != nil && strings.TrimSpace(agentID) != "" {
		p.shellHost.StopSession(agentID)
	}
	p.notifyLocalUI()
}

// --- AgentContributor ---

func (p *Plugin) AgentTools() []agent.Tool {
	if !p.enabled.Load() {
		return nil
	}
	return p.tools
}

func (p *Plugin) AgentHooks() []agent.Hook {
	if !p.enabled.Load() {
		return nil
	}
	return p.hooks
}

func (p *Plugin) AllowToolForSession(_ string, _ string) bool {
	return p.enabled.Load()
}

// --- SessionEventSubscriber ---

func (p *Plugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	if strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	switch ev.Kind {
	case stateplugins.EventTurnStarted:
		poolSID, actor := p.mgr.ResolveActor(ev.SessionID, "", "")
		p.mgr.ReleaseAgentLockForActor(ev.SessionID, actor.ID, "turn_started")
		p.batchSC.ResetTurn(ev.SessionID, ev.TurnID)
		delete(p.userDismissedPanel, poolSID)
	case stateplugins.EventTurnFinished:
		p.mgr.OnTurnFinished(ev.SessionID)
		p.batchSC.ResetTurn(ev.SessionID, "")
	case stateplugins.EventSessionDeleted:
		p.mgr.OnSessionDeleted(ev.SessionID)
		RevokeLocalHTMLBySession(ev.SessionID)
		p.driver.ClearSessionFactory(ev.SessionID)
		delete(p.addrDrafts, ev.SessionID)
		delete(p.addrDraftSigs, ev.SessionID)
		delete(p.addrFocused, ev.SessionID)
		delete(p.pendingNewTab, ev.SessionID)
		delete(p.addrEls, ev.SessionID)
		delete(p.emptyAddrEls, ev.SessionID)
		delete(p.userPinnedTab, ev.SessionID)
		delete(p.userDismissedPanel, ev.SessionID)
		p.bumpPanel()
	}
}

func (p *Plugin) lifeCtx() context.Context {
	if st := p.life.Load(); st != nil {
		if st.runCtx != nil {
			return st.runCtx
		}
		if st.host != nil && st.host.Context() != nil {
			return st.host.Context()
		}
	}
	if p.app != nil && p.app.RT != nil && p.app.RT.LifeCtx != nil {
		return p.app.RT.LifeCtx
	}
	return context.Background()
}

func (p *Plugin) notifyLocalUI() {
	p.uiNotif.Notify()
}

// notifyPanelDomain 仅经主线程调度通知 kit.DomainPanel（覆盖主面板顶栏、弹出窗标题栏与开始页），
// 不再经 HostContext.RequestRepaint 广播 kit.DomainPlugins，避免浏览器常态事件触发聊天区 snapMemo 重建。
func (p *Plugin) notifyPanelDomain() {
	if p.app == nil || p.app.RT == nil {
		return
	}
	p.app.RT.Dispatch(func() {
		if !p.enabled.Load() {
			return
		}
		p.app.Signals.Notify(kit.DomainPanel)
	})
}

// onPageMetaChanged 处理网页标题或主地址变化：始终刷新浏览器内部视图，
// 仅当该页属于当前可见面板标题、弹出窗标题或开始页展示范围时补发 kit.DomainPanel。
func (p *Plugin) onPageMetaChanged(sessionID, tabID string) {
	p.uiNotif.Notify()
	if p.app == nil || p.app.RT == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(tabID)
	p.app.RT.Dispatch(func() {
		if !p.enabled.Load() || !p.shouldNotifyPanelForPageMeta(sid, tid) {
			return
		}
		// 仅当外层面板标题实际变化时通知 DomainPanel，彻底避免 404/SPA 高频 URL 跳转引发外层面板风暴重绘。
		poolSID, _ := p.mgr.ResolveActor(sid, "", "")
		nextTitle := ""
		for _, t := range p.mgr.ListTabs(poolSID) {
			if t.ActiveForUser {
				nextTitle = strings.TrimSpace(t.Title)
				break
			}
		}
		if p.lastPanelTabTitle == nil {
			p.lastPanelTabTitle = map[string]string{}
		}
		if prev, seen := p.lastPanelTabTitle[poolSID]; seen && prev == nextTitle {
			return
		}
		p.lastPanelTabTitle[poolSID] = nextTitle
		p.app.Signals.Notify(kit.DomainPanel)
	})
}

// shouldNotifyPanelForPageMeta 在 UI 主线程判断某标签元数据变化是否影响外层面板或弹出窗标题。
func (p *Plugin) shouldNotifyPanelForPageMeta(sessionID, tabID string) bool {
	if p.app == nil {
		return false
	}
	a := p.app
	activeSID := strings.TrimSpace(a.ActiveSessionID())
	kind := state.PanelTabKind(domain.PanelKind)

	// 独立浏览器弹出窗顶栏订阅 kit.DomainPanel，若同会话激活标签变更标题须同步刷新。
	if pw := findOpenBrowserPopout(a, kind, sessionID); pw != nil {
		ownerSID := strings.TrimSpace(pw.OwnerSessionID)
		if (ownerSID == "" || sessionID == "" || ownerSID == sessionID) && p.isActiveUserTab(sessionID, tabID) {
			return true
		}
	}
	if !a.Panels.PanelOpen {
		return false
	}
	if sessionID != "" && activeSID != "" && sessionID != activeSID {
		return false
	}
	activePanel := a.ActivePanelTab()
	if activePanel == nil || activePanel.Kind == state.PanelStart {
		return true
	}
	return a.FindPanelTabByKind(kind) != nil && p.isActiveUserTab(sessionID, tabID)
}

func (p *Plugin) isActiveUserTab(sessionID, tabID string) bool {
	if p.mgr == nil || tabID == "" {
		return false
	}
	for _, t := range p.mgr.ListTabs(sessionID) {
		if t.ID == tabID {
			return t.ActiveForUser
		}
	}
	return false
}

func (p *Plugin) requestRepaint() {
	p.uiNotif.Notify()
	p.notifyPanelDomain()
}

func (p *Plugin) notifyToast(text string, isErr bool) {
	if st := p.life.Load(); st != nil && st.host != nil {
		st.host.NotifyToast(text, isErr)
		return
	}
	if p.app != nil && p.app.RT != nil && p.app.RT.HasDispatch() {
		tp := ""
		if isErr {
			tp = "error"
		}
		p.app.RT.PostUI(func() {
			p.app.PushToast(ui.Toast{Title: text, Type: tp})
		})
	}
}
