// app.go 定义 Plume 主线程 UI 状态内核 App、宿主桥接状态、工作区缓存与会话 UI 单一事实源。
package state

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/ui/engines/pluginsurface"
)

// App 是主线程独占的窗口与界面状态内核（零互斥锁）；
// 所有后台持久化、Agent 与并发运行时服务统一收敛在不可变指针 RT (*Runtime) 中，后台通过 RT.Dispatch 回流主线程。
type App struct {
	// 后台并发运行时唯一入口（构造期一次建齐）
	RT      *Runtime
	Signals kit.UISignals

	// 数据目录、偏好与模型网关（主线程独占）
	DataDir, ErrorText, GatewayError, ChatgptAccountLabel string
	AgentRuntime                                          AgentRuntimeState
	NewModel                                              ModelFactory
	PendingToasts                                         []ui.Toast
	Prefs                                                 Preferences
	Gateway                                               magpie.Gateway
	MagpieFallback                                        providers.MagpieFallbackTracker
	Providers, ChatgptProviders, PluginProviders          []llm.ProviderConfig
	ProviderRegistry                                      *providers.Registry
	ProviderStore                                         *providers.Store
	ChatgptSource                                         *providers.ChatGPTSource
	ProviderHTTPClient                                    *http.Client
	OpenExternalURL                                       func(string) error
	NewProviderModel                                      func(ComposerModel) agent.Model
	Models                                                []ComposerModel
	ProjectModelOverrideFor                               func(cwd string) ProjectModelOverride
	ModelIdx                                              int

	// 会话列表、视图缓存与导航历史
	Sessions              []session.Summary
	Projects              []project.Project
	Views                 map[string]*SessionView
	Draft                 *SessionView
	drafts                map[DraftTarget]SessionDraft
	CurrentID             string
	History               []string
	HistoryIdx, NextMsgID int

	// 侧栏与主内容列宽布局
	SidebarOpen                                  bool
	SidebarResizer                               kit.EdgeResizerState
	SidebarScroll, SidebarDrawerScroll           *ui.ScrollState
	SessionList                                  SessionListState
	SessionMenuAnchorHandle, ChatTitleMenuHandle ui.Element
	ChatPaneHandle                               ui.Element
	ChatSplit                                    ChatSplitState
	SplitStage                                   *pane.SplitController

	// 命名子域状态（显式命名字段，取消匿名嵌入）
	Host      HostBridgeState
	Workspace WorkspaceUIState
	Panels    PanelHostState
	Settings  SettingsUIState
	Composer  ComposerUIState
	Overlays  OverlayUIState

	// 声明式插件 UI 表面快照（仅消费不可变 uischema 快照与纯值回调）与换肤工坊内置扩展状态
	PluginSurfaces *pluginsurface.State
	SkinStudio     SkinStudioState

	// 主线程独占的 Toast 窗口所有权与票据状态（零互斥锁）。
	toastOwners *toastOwnershipState
}

// WorkspaceCacheEntry 缓存单个工作目录的 Git 状态与项目级安全配置快照，避免分屏不同项目时互相覆盖。
type WorkspaceCacheEntry struct {
	GitStatus                       gitutil.Status
	HasGit, GitStatusLoading        bool
	ProjectCfg                      project.ProjectConfig
	HasCfg, CfgLoading              bool
	CfgSnapSig                      uint64
	Branches                        gitutil.BranchList
	HasBranch, BranchLoading        bool
	GitFiles                        []string
	GitFilesLoaded, GitFilesLoading bool
}

// HostBridgeState 封装主线程调用的宿主原生桌面回调（零并发原语）。
type HostBridgeState struct {
	OnSessionChanged                           func(sessionID string)
	SetVibrancy, SetFontSmoothing              func(bool)
	ApplyThemeSource                           func(mygo.ThemeSource)
	NotifyDesktop                              func(sessionID, title, body string)
	NotifiedApprovalKeys                       map[string]bool
	NotifiedApprovalOrder                      []string
	PendingDoneNotify                          map[string]bool
	OpenURL                                    func(rawURL, sessionID string, forceExternal bool) error
	SetKeepAwake                               func(active, keepDisplay bool)
	MainWindowBounds                           func() mygo.Rectangle
	IsWindowFocused                            func() bool
	FocusMainWindow, MinimizeMainWindow        func()
	ToggleMaximizeMainWindow, CloseMainWindow  func()
	RefreshTray                                func()
	OpenAtLogin                                func() bool
	SetOpenAtLogin                             func(bool) error
	ChosenLocale                               func() string
	SetLocale                                  func(string)
	Updater                                    AppUpdater
	Upd                                        UpdateState
	NewPopoutWindow                            PopoutWindowFactory
	NewWebView                                 func(opts mygo.WebViewOptions) (*mygo.WebView, error)
	OpenFileDialog, OpenDirDialog              func(opts mygo.OpenDialogOptions) ([]string, error)
	SaveFileDialog                             func(opts mygo.SaveDialogOptions) (string, error)
	ReadClipboardImage                         func() []byte
	ReadClipboardFiles                         func() ([]string, error)
	WriteClipboardText                         func(string)
	WriteClipboardImage                        func([]byte) error
	OpenPathFn, OpenCommandFileFn, TrashPathFn func(path string) error
	RevealPathFn                               func(path string)
	KeepAwakeActive                            bool
	KeepAwakeDisplayActive                     bool
}

// WorkspaceUIState 封装项目菜单、多源目录、Git 分支状态、项目配置与按目录索引的 WorkspaceCache。
type WorkspaceUIState struct {
	ProjectMenu                                  *ProjectMenuState
	ProjectMenuAnchorHandle, ProjectPickerHandle ui.Element
	ProjectPickerOpen                            bool
	ProjectPickerQuery, ProjectFoldersModal      string
	ProjectSearchHandle, ProjectEditInput        ui.Element
	ProjectPickerScroll, BranchMenuScroll        *ui.ScrollState
	ProjectEditName                              string
	ProjectRemoveConfirm                         *ProjectRemoveState
	ProjectCreate                                *ProjectCreateState
	BranchMenuOpen, BranchSwitching              bool
	BranchChipHandle, BranchSearchHandle         ui.Element
	BranchMenuQuery, BranchLoadingCWD            string
	BranchCache                                  map[string]gitutil.BranchList
	BranchLoadGen, GitStatusGen, ProjectCfgGen   int
	GitStatusPath, ProjectCfgCWD                 string
	GitStatus                                    *gitutil.Status
	GitStatusCache                               map[string]gitutil.Status
	GitStatusBusy, ProjectCfgLoaded              bool
	EnvCommitState                               *GitPanelState
	ProjectCfg                                   project.ProjectConfig
	WorkspaceCache                               map[string]*WorkspaceCacheEntry
}

func (a *App) WorkspaceCacheEntryFor(cwd string) *WorkspaceCacheEntry {
	if cwd == "" {
		return nil
	}
	if a.Workspace.WorkspaceCache == nil {
		a.Workspace.WorkspaceCache = map[string]*WorkspaceCacheEntry{}
	}
	e, ok := a.Workspace.WorkspaceCache[cwd]
	if !ok {
		e = &WorkspaceCacheEntry{}
		a.Workspace.WorkspaceCache[cwd] = e
	}
	return e
}

// CommitActiveSession 在主线程发布当前会话，通知宿主前先同步后台读取的快照。
func (a *App) CommitActiveSession(sessionID string) {
	changed := a.CurrentID != sessionID
	a.CurrentID = sessionID
	a.RT.setCurrentSessionID(sessionID)
	if changed && a.Host.OnSessionChanged != nil {
		a.Host.OnSessionChanged(sessionID)
	}
}

// BuildRuntimeConfig 从主线程偏好构造只读运行时配置快照，深拷贝插件显式启停状态供后台无锁并发读取。
func BuildRuntimeConfig(p Preferences) RuntimeConfig {
	cfg := RuntimeConfig{RetryPolicy: p.ResolvedRetryPolicy(), nativeUIDisabled: !p.IsNativeUIEnabled()}
	if len(p.Plugins) == 0 {
		return cfg
	}
	enabled := make(map[string]bool, len(p.Plugins))
	for id, pref := range p.Plugins {
		if pref.Enabled == nil {
			continue
		}
		if key := strings.TrimSpace(id); key != "" {
			enabled[key] = *pref.Enabled
		}
	}
	if len(enabled) > 0 {
		cfg.pluginEnabled = enabled
	}
	return cfg
}

// IsPluginEnabled 查询配置快照中指定插件的显式启停状态；未显式记录时回退到 defaultEnabled。
func (c RuntimeConfig) IsPluginEnabled(id string, defaultEnabled bool) bool {
	if enabled, ok := c.pluginEnabled[strings.TrimSpace(id)]; ok {
		return enabled
	}
	return defaultEnabled
}

// SyncRuntimeConfig 将主线程当前偏好单向同步发布为后台协程可读的只读运行时配置快照。
func (a *App) SyncRuntimeConfig() {
	if a != nil && a.RT != nil {
		a.RT.PublishConfig(BuildRuntimeConfig(a.Prefs))
	}
}

// SavePreferences 在主线程上同步只读配置快照并拍下当前偏好 JSON，交由后台顺序写入器落盘。
func (a *App) SavePreferences() {
	a.SyncRuntimeConfig()
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.AlwaysAllow != nil {
		a.Prefs.AlwaysAllow = a.RT.Data.AlwaysAllow.List()
	}
	a.SyncSettingsSignals()
	body, err := json.MarshalIndent(a.Prefs, "", "  ")
	if err != nil {
		a.ErrorText = err.Error()
		return
	}
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.PrefsWriter != nil {
		a.RT.Data.PrefsWriter.Write(body)
	}
}

// AppearanceColorsSnap、AppearanceModeSnap 与 CodeAppearanceSnap 供设置子域消费细粒度外观快照，避免直引 state/prefs。
type AppearanceColorsSnap = prefs.AppearanceColorsSnap
type AppearanceModeSnap = prefs.AppearanceModeSnap
type CodeAppearanceSnap = prefs.CodeAppearanceSnap

// WatchSettingsDomainBridge 挂载粗粒度 DomainSettings/DomainOverlays 到细粒度信号的唯一差量桥接。
func (a *App) WatchSettingsDomainBridge() {
	_ = a.SettingsSignals()
	firstSync := true
	ui.Watch(func() [2]uint64 {
		return [2]uint64{a.Signals.Watch(kit.DomainSettings), a.Signals.Watch(kit.DomainOverlays)}
	}, func(_, _ [2]uint64) {
		if firstSync {
			firstSync = false
			return
		}
		a.SyncSettingsSignals()
	})
}

type toastWindowOwner struct {
	mounted   bool
	unmounted bool
	closing   bool
}

func (o *toastWindowOwner) alive() bool {
	return o == nil || (!o.closing && !o.unmounted)
}

func (o *toastWindowOwner) canConsume() bool {
	return o != nil && o.mounted && !o.closing && !o.unmounted
}

type toastTicket struct {
	id        string
	gen       int
	origClose func()
	owner     *toastWindowOwner
	closed    bool
}

type toastOwnershipState struct {
	main    *toastWindowOwner
	popouts map[any]*toastWindowOwner
	pending map[*[]ui.Toast][]*toastTicket
}

func (a *App) ensureToastOwnership() *toastOwnershipState {
	if a.toastOwners == nil {
		a.toastOwners = &toastOwnershipState{
			main:    &toastWindowOwner{},
			popouts: map[any]*toastWindowOwner{},
			pending: map[*[]ui.Toast][]*toastTicket{},
		}
	}
	return a.toastOwners
}

func (a *App) toastOwnerFor(ownerKey any) *toastWindowOwner {
	st := a.ensureToastOwnership()
	if ownerKey == nil {
		return st.main
	}
	if o, ok := st.popouts[ownerKey]; ok && o != nil {
		return o
	}
	o := &toastWindowOwner{}
	st.popouts[ownerKey] = o
	return o
}

func (a *App) syncedToastTickets(queue *[]ui.Toast) []*toastTicket {
	st := a.ensureToastOwnership()
	tickets := st.pending[queue]
	if len(tickets) != len(*queue) {
		tickets = make([]*toastTicket, len(*queue))
		st.pending[queue] = tickets
	}
	return tickets
}

func (a *App) wrapToastOnClose(tk *toastTicket) func() {
	return func() {
		if tk.closed {
			return
		}
		tk.closed = true
		if tk.id != "" && a.Overlays.ToastCountGen[tk.id] == tk.gen {
			delete(a.Overlays.ToastCounts, tk.id)
		}
		// 过期回调到达时检查归属窗口生命周期：已关闭/卸载的窗口不再执行业务清理回调。
		if !tk.owner.alive() {
			return
		}
		if tk.origClose != nil {
			tk.origClose()
		}
	}
}

func (a *App) enqueueToastInto(queue *[]ui.Toast, owner *toastWindowOwner, t ui.Toast, existing *toastTicket) {
	if queue == nil {
		return
	}
	tickets := a.syncedToastTickets(queue)
	tk := existing
	if tk == nil {
		tk = &toastTicket{id: t.ID, origClose: t.OnClose, owner: owner}
		if t.ID != "" {
			if a.Overlays.ToastCounts == nil {
				a.Overlays.ToastCounts = map[string]int{}
			}
			if a.Overlays.ToastCountGen == nil {
				a.Overlays.ToastCountGen = map[string]int{}
			}
			a.Overlays.ToastCounts[t.ID]++
			a.Overlays.ToastCountGen[t.ID]++
			tk.gen = a.Overlays.ToastCountGen[t.ID]
		}
		t.OnClose = a.wrapToastOnClose(tk)
	} else {
		tk.owner = owner
		if tk.id != "" {
			if a.Overlays.ToastCountGen == nil {
				a.Overlays.ToastCountGen = map[string]int{}
			}
			a.Overlays.ToastCountGen[tk.id]++
			tk.gen = a.Overlays.ToastCountGen[tk.id]
		}
	}

	if t.ID != "" {
		for i := range *queue {
			if (*queue)[i].ID == t.ID {
				(*queue)[i] = t
				tickets[i] = tk
				a.toastOwners.pending[queue] = tickets
				a.Signals.Notify(kit.DomainOverlays)
				return
			}
		}
	}
	*queue = append(*queue, t)
	a.toastOwners.pending[queue] = append(tickets, tk)
	a.Signals.Notify(kit.DomainOverlays)
}

// PushToast 将提示定向推送至当前聚焦的未关闭独立子窗口，否则入队到主窗口待展示列表。
func (a *App) PushToast(t ui.Toast) {
	for _, sw := range a.Panels.SessionWindows {
		if sw != nil && !sw.Closing && sw.Win != nil && sw.Win.IsFocused() {
			a.EnqueueSessionWindowToast(sw, t)
			return
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && !pw.Closing && pw.Win != nil && pw.Win.IsFocused() {
			a.EnqueuePanelWindowToast(pw, t)
			return
		}
	}
	a.EnqueueToast(t)
}

// EnqueueToast 将提示加入主窗口待展示队列，支持按 ID 原地去重累加计数并绑定主窗生命周期。
func (a *App) EnqueueToast(t ui.Toast) {
	a.enqueueToastInto(&a.PendingToasts, a.toastOwnerFor(nil), t, nil)
}

// EnqueueSessionWindowToast 将提示入队至指定独立会话窗（已关闭时回退至主窗），同步触发信号与窗口帧唤醒。
func (a *App) EnqueueSessionWindowToast(sw *SessionPopoutWindow, t ui.Toast) {
	if sw == nil || sw.Closing {
		a.EnqueueToast(t)
		return
	}
	a.enqueueToastInto(&sw.PendingToasts, a.toastOwnerFor(sw), t, nil)
	if sw.Win != nil {
		sw.Win.Update(func() {})
	}
}

// EnqueuePanelWindowToast 将提示入队至指定独立面板窗（已关闭时回退至主窗），同步触发信号与窗口帧唤醒。
func (a *App) EnqueuePanelWindowToast(pw *PanelPopoutWindow, t ui.Toast) {
	if pw == nil || pw.Closing {
		a.EnqueueToast(t)
		return
	}
	a.enqueueToastInto(&pw.PendingToasts, a.toastOwnerFor(pw), t, nil)
	if pw.Win != nil {
		pw.Win.Update(func() {})
	}
}

// DrainPopoutToasts 在独立弹出窗关闭前先标记其生命周期结束，并将尚未消费的 Toast 原子迁回主窗（保留既有同 ID 计数不重复累加）。
// 当对应弹出窗未曾挂载或已卸载时立即删除 popouts 映射项，避免永久强引用已关闭窗口；若仍挂载则留待根 ui.OnCleanup 释放。
func (a *App) DrainPopoutToasts(ownerKey any, pending *[]ui.Toast) {
	if ownerKey != nil && a.toastOwners != nil {
		if o, ok := a.toastOwners.popouts[ownerKey]; ok && o != nil {
			o.closing = true
			if !o.mounted {
				delete(a.toastOwners.popouts, ownerKey)
			}
		}
	}
	if pending == nil || len(*pending) == 0 {
		if pending != nil && a.toastOwners != nil {
			delete(a.toastOwners.pending, pending)
		}
		return
	}
	st := a.ensureToastOwnership()
	tickets := a.syncedToastTickets(pending)
	items := append([]ui.Toast(nil), (*pending)...)
	copiedTickets := append([]*toastTicket(nil), tickets...)
	*pending = (*pending)[:0]
	delete(st.pending, pending)

	mainOwner := a.toastOwnerFor(nil)
	for i, t := range items {
		a.enqueueToastInto(&a.PendingToasts, mainOwner, t, copiedTickets[i])
	}
}

// MountPendingToastConsumer 在窗口根作用域挂载待展示 Toast 消费者：仅确认当前窗口仍挂载存活时于 UI 线程消费一次。
func (a *App) MountPendingToastConsumer(c *ui.Context, ownerKey any, pending *[]ui.Toast, allow func() bool) {
	if a == nil || c == nil || pending == nil {
		return
	}
	owner := a.toastOwnerFor(ownerKey)
	if !owner.closing {
		owner.mounted = true
		owner.unmounted = false
	}
	scheduled := false
	ui.OnCleanup(func() {
		owner.mounted = false
		owner.unmounted = true
		if ownerKey != nil && owner.closing && a.toastOwners != nil && a.toastOwners.popouts[ownerKey] == owner {
			delete(a.toastOwners.popouts, ownerKey)
		}
	})
	canRun := func() bool {
		return owner.canConsume() && (allow == nil || allow()) && len(*pending) > 0
	}
	ui.Effect(func() {
		_ = a.Signals.Watch(kit.DomainOverlays)
		if scheduled || !canRun() {
			return
		}
		scheduled = true
		c.Post(func() {
			scheduled = false
			if !canRun() {
				return
			}
			items := append([]ui.Toast(nil), (*pending)...)
			*pending = (*pending)[:0]
			if a.toastOwners != nil {
				delete(a.toastOwners.pending, pending)
			}
			for _, t := range items {
				c.AddToast(t)
			}
		})
	})
}

// currentUIContext 返回当前渲染/事件回调绑定的窗口上下文，在无头纯逻辑调用中无活跃窗口时安全返回 nil。
func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

// ReduceMotion 返回三态「减少动态效果」瞬时快照（视图构建体零 UntrackedRead）；
// WatchReduceMotion 在跟随系统时订阅窗口偏好变更，供 theme.NewResolver/ui.NewMemo 等追踪闭包调用。
func (a *App) ReduceMotion() bool      { return a.reduceMotion(false) }
func (a *App) WatchReduceMotion() bool { return a.reduceMotion(true) }
func (a *App) reduceMotion(track bool) bool {
	if m := a.Prefs.ReduceMotionMode(); m != "system" {
		return m == "on"
	}
	if c := currentUIContext(); c != nil {
		if track {
			return c.Preferences().ReduceMotion
		}
		return ui.Untrack(c.Preferences).ReduceMotion
	}
	return false
}

// ChatMaxWidth 返回当前对话主栏内容最大宽度。
func (a *App) ChatMaxWidth() float32 {
	if a.Prefs.WideChat {
		return kit.ContentWideMaxWidth
	}
	return kit.ContentMaxWidth
}

// CloseTransientPopovers 统一关闭全部临时下拉弹层、右键菜单、悬停预览卡与划词浮条。
func (a *App) CloseTransientPopovers() {
	hadOther := a.SessionList.Menu != nil || a.Workspace.ProjectMenu != nil ||
		a.SessionList.ProjectSortMenuOpen || a.Workspace.ProjectPickerOpen || a.Workspace.BranchMenuOpen ||
		a.SessionList.Shortcuts.HasOverlay() || a.Overlays.Popovers.PermOpen ||
		a.Overlays.Popovers.NotifyOpen || a.Overlays.Popovers.ThinkingOpen || a.Overlays.Popovers.ThinkingHelpOpen ||
		a.SkinStudio.QuickPopoverOpen || a.Panels.PanelAddMenuOpen || a.Composer.QuotePreviewID != "" ||
		a.Overlays.Popovers.FileCandidates != nil || a.Composer.Ac.Open || len(a.Panels.SessionWindows) > 0
	a.DismissSidebarHoverCard()
	if a.SessionList.Menu != nil {
		a.CloseSessionMenu()
	}
	a.Workspace.ProjectMenu = nil
	a.SessionList.ProjectSortMenuOpen, a.Workspace.ProjectPickerOpen, a.Workspace.BranchMenuOpen = false, false, false
	a.SessionList.Shortcuts.CloseTransient()
	a.Overlays.Popovers.PermOpen, a.Overlays.ModelMenu.Open = false, false
	a.Overlays.Popovers.NotifyOpen, a.Overlays.Popovers.ContextOpen = false, false
	a.Overlays.Popovers.ThinkingOpen, a.Overlays.Popovers.ThinkingHelpOpen = false, false
	a.SkinStudio.DismissQuickPopover()
	a.ClosePanelAddMenu()
	a.Composer.QuotePreviewID = ""
	a.Overlays.Popovers.FileCandidates = nil
	a.Composer.Ac.Open = false
	a.Overlays.EnvCard.CloseTransient()
	a.AgentRuntime.Workflow.ClosePopovers()
	a.ClearAnchorPane()
	a.closePopoutTransientPopovers()
	if v := a.CurrentView(); v != nil {
		v.SelQuote.Dismiss()
	}
	a.SyncOverlaySignals()
	if hadOther || a.Overlays.Reactive == nil {
		a.Signals.Notify(kit.DomainOverlays)
	}
}

// ResolvedCodeFont 返回带中文回退链的最终生效代码字体栈。
func (a *App) ResolvedCodeFont() string {
	raw := a.Prefs.CodeFontRaw()
	if raw == "" {
		return "monospace"
	}
	return WithHanFallback(raw)
}

// OpenImageLightbox 在主窗口中打开全屏图片灯箱并关闭所有临时弹层。
func (a *App) OpenImageLightbox(images []LightboxImage, index int) {
	a.OpenImageLightboxFor("", images, index)
}

// CloseImageLightbox 关闭当前图片灯箱。
func (a *App) CloseImageLightbox() {
	a.Overlays.Lightbox.Active = nil
	a.Signals.Notify(kit.DomainOverlays)
}

// BindWindowPopout 将当前渲染窗口的 ui.Context 绑定到独立会话弹出窗口，供帧内跨组件识别所在窗口。
func (a *App) BindWindowPopout(sw *SessionPopoutWindow) {
	c := ui.Current()
	if a == nil || sw == nil || c == nil {
		return
	}
	sw.UICtx = c
	if a.Panels.SessionWindows == nil {
		a.Panels.SessionWindows = map[string]*SessionPopoutWindow{}
	}
	if _, ok := a.Panels.SessionWindows[sw.SessionID]; !ok {
		a.Panels.SessionWindows[sw.SessionID] = sw
	}
	ui.OnCleanup(func() {
		if sw.UICtx == c {
			sw.UICtx = nil
		}
	})
}

// WindowPopout 返回当前渲染窗口绑定的独立会话弹出窗口；主窗口返回 nil。
func (a *App) WindowPopout() *SessionPopoutWindow {
	if a == nil || len(a.Panels.SessionWindows) == 0 {
		return nil
	}
	c := currentUIContext()
	if c == nil {
		return nil
	}
	for _, sw := range a.Panels.SessionWindows {
		if sw != nil && sw.UICtx == c {
			return sw
		}
	}
	return nil
}

// WindowPopoutPane 与 WindowPopoutPaneID 返回当前渲染窗口所属的独立会话窗格及其 ID；主窗口返回空值。
func (a *App) WindowPopoutPane() *ChatPane {
	if sw := a.WindowPopout(); sw != nil {
		return sw.EnsurePane()
	}
	return nil
}
func (a *App) WindowPopoutPaneID() string {
	if cp := a.WindowPopoutPane(); cp != nil {
		return cp.ID
	}
	return ""
}
