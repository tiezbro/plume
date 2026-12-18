// host.go 定义 actions.Host、Deps 依赖契约、生命周期取消控制（New/Close）与用量导出目录受控选择。
package actions

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/theme"
)

// VisibleCards 汇总单帧对话流视口内可见的外部插件卡片标识，供主线程驱动离屏 WebView 回收。
type VisibleCards struct {
	CallIDs             map[string]struct{}
	DeliverySeqs        map[int]struct{}
	ConversationCardIDs map[string]struct{}
}

// Deps 声明 actions.Host 所需的全部窄回调与共享底座句柄。
// 所有跨垂直业务域操作（面板、设置、侧栏、对话、标注、目录授权、协作、网页）均由组合根按需注入。
type Deps struct {
	// App 是主线程共享应用状态根，用于读写主窗状态、Toast、信号与会话视图。
	App *state.App
	// RT 是并发安全运行时内核；未单独指定时自动取 App.RT。
	RT *state.Runtime
	// DataDir 是默认数据目录；为空时回退读取 App.DataDir 或 RT.Data.DataDir。
	DataDir string

	// 动态运行期句柄按回调实时读取，支持构造后绑定、重载与安全置空，避免捕获过期指针。
	PluginRT    func() *pluginruntime.Runtime
	PluginUIMgr func() *pluginui.Manager
	ExtUI       func() *pluginui.ExternalUIAdapter
	MainWindow  func() *mygo.Window

	// OpenExternal 允许注入自定义外链打开器（主要用于无头单测替身），未设置且存在主窗时回落原生 mygo.Shell.OpenExternal。
	OpenExternal func(string) error

	// 面板与文件预览受控操作（由组合根绑定 panel/frame、panel/preview 与 capabilities）。
	LaunchPanelKind        func(kind state.PanelTabKind)
	ClosePanelTab          func(tabID int)
	ForceClosePanelTab     func(tabID int)
	TabByID                func(tabID int) (statewf.PanelTabRef, bool)
	MainTabIDsByKind       func(kind state.PanelTabKind) []int
	ResolveFilePreviewPath func(sessionID, rawPath string) (string, error)
	OpenFilePreview        func(absPath string)

	// 设置与外部引擎探测入口（由组合根绑定 settings/dialog 与 settings/providers）。
	OpenPluginSettings           func(pluginID string)
	NewExternalEngineProbeAction func(displayName string, probe func(ctx context.Context, cwd string) (int, error)) func(onDone func(error))

	// PR 与图像原生视图所需的跨业务域能力（由组合根绑定 chat/markdown、desktop/annotate、sidebar/projects）。
	EditorTheme      func(p theme.Palette) *editor.Theme
	OpenAnnotate     func(absPath, sessionID string, onSaved func(rawPNG []byte))
	NewChatInProject func(projectID string)

	// 目录授权回调（由组合根绑定 screenhost.Service 与 SSH 宿主）。
	AllowExportDir       func(pluginID, dir string) error
	AuthorizeSSHLocalDir func(pluginID, dir string) error

	// 会话导航、草稿回填与消息投递（由组合根绑定 sessionctl 与 turnctl）。
	SendToSession      func(sessionID, text string, deliver commands.Delivery) (string, error)
	SendToView         func(v *state.SessionView, allowCreate bool, raw string, atts []state.PendingAttachment, qs []state.DraftQuote, deliver commands.Delivery, later bool) bool
	ApplyComposerDraft func(target state.DraftTarget, text string, appendMode bool, attachPaths []string)
	OpenSession        func(sessionID string)
	ReloadSessions     func()

	// 协作子面板路由回调（由组合根绑定 pluginops/collab）。
	HandleCollabSubsessionOpenPanel func(pluginID, panelTarget string, payload, res map[string]any) bool
	HandleSideChatOpenPanel         func(pluginID, panelTarget string, payload, res map[string]any) bool
	HandleSubagentPanelToggle       func(pluginID, slotID string, payload map[string]any) bool

	// 网页事件转发回调（由组合根绑定 pluginops/web）。
	HandleWebPublishEvent func(pluginID string, instanceGen uint64, body pluginapi.UIPublishBody, nativeMatched bool)

	// 通知来源与工作树协调器状态查询（由组合根绑定 collab、ssh 与 worktreeCoord）。
	ScheduledNotifications func(m locales.Messages) []stateplugins.NotificationItem
	PendingSSHApprovals    func() (pageID string, items []stateplugins.NotificationItem)
	HasWorktreeCoordinator func() bool
}

// Host 是插件动作、命令/提及、发布分发、页面路由、可见卡片与原生视图动作的独立宿主。
// 实例生命周期由 New 创建、Close 幂等结束；退出时取消全部在途后台工作并阻断迟到回写。
type Host struct {
	deps        Deps
	rt          *state.Runtime
	baseDataDir string
	ctx         context.Context
	cancel      context.CancelFunc
	closed      atomic.Bool
	cmds        *Commands

	// visibleCards 与 frameCodeBlocks 由 UI 主线程独占访问，严禁跨线程读写。
	visibleCards    map[string]map[string]struct{}
	frameCodeBlocks map[string]map[string]struct{}

	// showItemInFolder 允许包内单测替身覆盖系统文件管理器展示动作，生产默认走 mygo.Shell.ShowItemInFolder。
	showItemInFolder func(absPath string)
	// openExternal 以无锁原子指针保存可选外链打开替身，支持并发安全替换并保持单一路径。
	openExternal atomic.Pointer[func(string) error]
}

// New 构造独立的 actions.Host，初始化生命周期取消上下文、命令/提及缓存与可见卡片追踪器。
func New(deps Deps) *Host {
	rt := deps.RT
	if rt == nil && deps.App != nil {
		rt = deps.App.RT
	}
	parentCtx := context.Background()
	if rt != nil && rt.LifeCtx != nil {
		parentCtx = rt.LifeCtx
	}
	baseDataDir := strings.TrimSpace(deps.DataDir)
	if baseDataDir == "" && deps.App != nil {
		baseDataDir = strings.TrimSpace(deps.App.DataDir)
	}
	if baseDataDir == "" && rt != nil && rt.Data != nil {
		baseDataDir = strings.TrimSpace(rt.Data.DataDir)
	}
	ctx, cancel := context.WithCancel(parentCtx)
	h := &Host{
		deps:             deps,
		rt:               rt,
		baseDataDir:      baseDataDir,
		ctx:              ctx,
		cancel:           cancel,
		showItemInFolder: mygo.Shell.ShowItemInFolder,
	}
	if deps.OpenExternal != nil {
		h.SetOpenExternal(deps.OpenExternal)
	}
	h.cmds = newCommands(h)
	return h
}

// SetOpenExternal 原子设置可选的外链打开回调（传 nil 恢复原生 Shell 路径），可并发安全供测试替身调用。
func (h *Host) SetOpenExternal(fn func(string) error) {
	if h == nil {
		return
	}
	if fn == nil {
		h.openExternal.Store(nil)
		return
	}
	h.openExternal.Store(&fn)
}

// Close 幂等关闭宿主，取消所有在途后台任务（命令/提及拉取、PR 匹配、目录导出、媒体保存等）并失效缓存。
// 可在任意线程重复调用。
func (h *Host) Close() {
	if h == nil {
		return
	}
	h.closed.Store(true)
	if h.cancel != nil {
		h.cancel()
	}
	if h.cmds != nil {
		h.cmds.close()
	}
}

// Commands 返回本宿主独占的外部插件命令与 @ 提及缓存桥接器。
func (h *Host) Commands() *Commands {
	if h == nil {
		return nil
	}
	return h.cmds
}

// PushErrorToast 在存在受控 UI 调度器时将错误提示安全投递回主线程。
// 可在任意线程调用；宿主已关闭或无调度器时静默忽略。
func (h *Host) PushErrorToast(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" || h == nil || h.closed.Load() {
		return
	}
	rt := h.rt
	if rt == nil || !rt.HasDispatch() {
		return
	}
	app := h.deps.App
	if app == nil {
		return
	}
	rt.Dispatch(func() {
		if h.closed.Load() {
			return
		}
		app.PushToast(ui.Toast{Title: msg, Type: "error"})
	})
}

// PickUsageExportDir 为 plume.usage 弹出原生目录选择器并执行导出目录授权（须在 UI 主线程调用）。
// 仅当用户确认目录且授权成功时回调非空路径；用户取消返回空路径与 nil；授权失败或宿主关闭时绝不返回路径且仅报告错误。
func (h *Host) PickUsageExportDir(done func(string, error)) {
	if done == nil {
		return
	}
	if h == nil || h.closed.Load() {
		done("", context.Canceled)
		return
	}
	var dlg func(mygo.OpenDialogOptions) ([]string, error)
	if h.deps.App != nil {
		dlg = h.deps.App.Host.OpenDirDialog
	}
	if dlg == nil {
		err := errors.New("directory dialog unavailable")
		h.PushErrorToast(err.Error())
		done("", err)
		return
	}
	allowExport := h.deps.AllowExportDir
	rt := h.rt
	workCtx := h.workCtx()
	title := cmp.Or(strings.TrimSpace(locales.UsageExportCSV()), "Select Directory")
	run := func() {
		if h.closed.Load() || workCtx.Err() != nil {
			done("", cmp.Or(workCtx.Err(), context.Canceled))
			return
		}
		paths, err := dlg(mygo.OpenDialogOptions{Title: title, Directory: true})
		if h.closed.Load() || workCtx.Err() != nil {
			done("", cmp.Or(workCtx.Err(), context.Canceled))
			return
		}
		picked := ""
		if err == nil && len(paths) > 0 {
			picked = strings.TrimSpace(paths[0])
		}
		if err == nil && picked != "" {
			if allowExport == nil {
				err = errors.New("export directory authorization unavailable")
			} else {
				err = allowExport(opsusage.PluginID, picked)
			}
		}
		if err != nil {
			// 因为授权或选择失败绝不能暴露未授权路径，所以清空 picked 并仅展示错误提示。
			picked = ""
			h.PushErrorToast(err.Error())
		}
		done(picked, err)
	}
	if rt != nil {
		rt.Spawn(run)
		return
	}
	go run()
}

func (h *Host) pluginRT() *pluginruntime.Runtime {
	if h == nil || h.deps.PluginRT == nil {
		return nil
	}
	return h.deps.PluginRT()
}

func (h *Host) pluginUIMgr() *pluginui.Manager {
	if h == nil || h.deps.PluginUIMgr == nil {
		return nil
	}
	return h.deps.PluginUIMgr()
}

func (h *Host) extUI() *pluginui.ExternalUIAdapter {
	if h == nil || h.deps.ExtUI == nil {
		return nil
	}
	return h.deps.ExtUI()
}

func (h *Host) mainWindow() *mygo.Window {
	if h == nil || h.deps.MainWindow == nil {
		return nil
	}
	return h.deps.MainWindow()
}

func (h *Host) workCtx() context.Context {
	if h != nil && h.ctx != nil {
		return h.ctx
	}
	return context.Background()
}

func (h *Host) resolveDataDirOnUI() string {
	if h == nil {
		return ""
	}
	if dir := strings.TrimSpace(h.deps.DataDir); dir != "" {
		return dir
	}
	if h.deps.App != nil {
		if dir := strings.TrimSpace(h.deps.App.DataDir); dir != "" {
			return dir
		}
	}
	if rt := h.rt; rt != nil && rt.Data != nil {
		if dir := strings.TrimSpace(rt.Data.DataDir); dir != "" {
			return dir
		}
	}
	return h.baseDataDir
}

func (h *Host) resolveDataDirSafe() string {
	if h == nil {
		return ""
	}
	if dir := strings.TrimSpace(h.deps.DataDir); dir != "" {
		return dir
	}
	if rt := h.rt; rt != nil && rt.Data != nil {
		if dir := strings.TrimSpace(rt.Data.DataDir); dir != "" {
			return dir
		}
	}
	return h.baseDataDir
}

func (h *Host) activeSessionIDOnUI() string {
	if h != nil && h.deps.App != nil {
		return strings.TrimSpace(h.deps.App.ActiveSessionID())
	}
	if rt := h.rt; rt != nil {
		return strings.TrimSpace(rt.CurrentSessionID())
	}
	return ""
}

func (h *Host) currentSessionCWDOnUI() string {
	if h != nil && h.deps.App != nil {
		return strings.TrimSpace(h.deps.App.CurrentSessionCWD())
	}
	return ""
}

func (h *Host) sessionCWDOnUI(sid string) string {
	if h != nil && h.deps.App != nil {
		return strings.TrimSpace(h.deps.App.SessionCWD(sid))
	}
	return ""
}

func (h *Host) pushToastOnUI(t ui.Toast) {
	if h != nil && h.deps.App != nil {
		h.deps.App.PushToast(t)
	}
}

func (h *Host) notifySignalsOnUI(domains ...kit.UIDomain) {
	if h != nil && h.deps.App != nil {
		h.deps.App.Signals.Notify(domains...)
	}
}

func (h *Host) leavePluginRailPageOnUI() {
	if h != nil && h.deps.App != nil {
		h.deps.App.LeavePluginRailPage()
	}
}

func (h *Host) dismissOverlaysAfterRailPageOpen() {
	if h == nil || h.deps.App == nil {
		return
	}
	app := h.deps.App
	app.CloseSettings()
	mainWin := app.MainWindow()
	mainWin.CmdK.Open = false
	mainWin.NotifyOpen = false
	mainWin.CloseTransientPopovers()
	app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays, kit.DomainPlugins)
}

func pluginCatalogEntry(pluginRT *pluginruntime.Runtime, pluginID string) (pluginruntime.PluginEntry, bool) {
	if pluginRT == nil || pluginID == "" {
		return pluginruntime.PluginEntry{}, false
	}
	snap := pluginRT.CatalogSnapshot()
	idx := slices.IndexFunc(snap, func(e pluginruntime.PluginEntry) bool { return e.ID == pluginID })
	if idx < 0 {
		return pluginruntime.PluginEntry{}, false
	}
	return snap[idx], true
}

func uiDispatchErr(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("ui dispatch unavailable")
}

func currentUIContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}
