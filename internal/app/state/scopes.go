// scopes.go 定义非重叠的三级窗口/窗格生命周期作用域（App -> WindowScope -> PaneScope）及每窗口/每窗格独立细粒度信号。
package state

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
)

// MainWindowID 是主窗口作用域的固定标识，进程生命周期内始终存活且不可 Dispose。
const MainWindowID = "main"

// SessionWindowID 返回独立会话弹出窗口对应的稳定窗口作用域标识（与 Popout ChatPane.ID 保持一致）。
func SessionWindowID(sessionID string) string {
	return pane.PopoutPrefix + sessionID
}

// PanelWindowID 返回独立工具面板弹出窗口对应的稳定窗口作用域标识。
func PanelWindowID(id int) string {
	return fmt.Sprintf("popout:panel:%d", id)
}

// PaneReactiveSignals 封装单个持久聊天窗格独占的细粒度响应式信号（模型菜单与上下文/思考/权限弹层），
// 确保同一窗口左右双分屏及独立会话副窗各自独立响应、零跨屏串扰。
type PaneReactiveSignals struct {
	ModelMenuOpen       *ui.Signal[bool]
	ModelMenuQuery      *ui.Signal[string]
	ModelMenuPick       *ui.Signal[ModelRailPick]
	ModelMenuActive     *ui.Signal[int]
	ModelMenuKeyed      *ui.Signal[bool]
	ModelMenuCatalogRev *ui.Signal[uint64]
	ContextMenuOpen     *ui.Signal[bool]
	ThinkingOpen        *ui.Signal[bool]
	PermOpen            *ui.Signal[bool]

	modelCatalogHash uint64
}

// PaneScope 绑定单个持久聊天窗格（Primary / Secondary / Popout / Child）独占的窗格级瞬态交互状态，
// 生命周期与所在 WindowScope 内的持久 ChatPane 一致，绝不在每帧渲染时重建临时副本。
type PaneScope struct {
	WindowID string
	PaneID   string
	Pane     *ChatPane

	// 窗格级模型菜单、思考档位、权限与上下文弹层（单一真实所有者；触发按钮句柄由持久 ChatPane 唯一持有）
	ModelMenu         ModelMenuUIState
	ThinkingOpen      bool
	ThinkingHelpOpen  bool
	ThinkingSliderVal float64
	PermOpen          bool
	ContextOpen       bool

	// 窗格级输入框焦点记忆
	ComposerFocusedLast bool

	// 窗格专属细粒度响应式信号
	Reactive *PaneReactiveSignals

	win *WindowScope
}

// WindowScope 封装单个原生窗口（主窗、独立会话副窗、独立面板副窗）独占的窗口级浮层、
// 模态确认弹窗、看图灯箱、环境卡片与每窗口独立响应式信号集（主线程独占，零互斥锁）。
type WindowScope struct {
	WindowID string
	Popout   bool
	Win      PopoutWindow
	UICtx    *ui.Context

	// 窗口级模态与浮层（单一真实所有者，绝不与 PaneScope 重复）
	CmdK                 CmdKUIState
	Confirms             ConfirmDialogsUIState
	Lightbox             LightboxUIState
	EnvCard              EnvCardUIState
	EnvRuntime           envview.RuntimeState
	NotifyOpen           bool
	NotifyClosedAt       time.Time
	NotifyBtnHandle      ui.Element
	FileCandidates       *FileCandidatesMenuState
	ActivePluginRailPage string
	OnboardingOpen       bool

	// 窗口级几何尺寸、修饰键与当前锚定/渲染窗格引用
	AnchorPaneID  string
	AnchorPaneRef *ChatPane
	RenderPane    *ChatPane
	LastWinW      float32
	ShiftHeld     bool

	// 本窗口持有的持久窗格作用域表（按 paneID 持久存活，绝不每帧新建）
	panes map[string]*PaneScope

	// 每窗口独立的细粒度响应式信号集与域桥接上下文
	Reactive          *OverlayReactiveSignals
	domainBridgeOwner *ui.Context

	app *App
}

// MainWindow 惰性初始化并返回主窗口作用域（MainWindowID）；仅当 a == nil 时返回 nil。
func (a *App) MainWindow() *WindowScope {
	if a == nil {
		return nil
	}
	return a.EnsureWindow(MainWindowID, false)
}

// EnsureWindow 惰性创建并登记指定窗口 ID 对应的 WindowScope（幂等复用已有实例）。
func (a *App) EnsureWindow(windowID string, popout bool) *WindowScope {
	if a == nil {
		return nil
	}
	if windowID == "" {
		windowID = MainWindowID
		popout = false
	}
	if a.windows == nil {
		a.windows = map[string]*WindowScope{}
	}
	if existing := a.windows[windowID]; existing != nil {
		if existing.app == nil {
			existing.app = a
		}
		if existing.panes == nil {
			existing.panes = map[string]*PaneScope{}
		}
		return existing
	}
	w := &WindowScope{
		WindowID: windowID,
		Popout:   popout,
		panes:    map[string]*PaneScope{},
		app:      a,
	}
	a.windows[windowID] = w
	return w
}

// Window 按窗口 ID 查询已登记的 WindowScope，不存在时返回 nil（不会隐式创建）。
func (a *App) Window(windowID string) *WindowScope {
	if a == nil || a.windows == nil || windowID == "" {
		return nil
	}
	return a.windows[windowID]
}

// DisposeWindow 在独立副窗关闭时彻底清理该窗口的浮层、确认框、灯箱、窗格作用域与映射表项，防止残留泄漏。
// 主窗口作用域（MainWindowID）与进程同寿，调用 DisposeWindow(MainWindowID) 为安全空操作。
func (a *App) DisposeWindow(windowID string) {
	if a == nil || a.windows == nil || windowID == "" || windowID == MainWindowID {
		return
	}
	a.DisposeWindowIf(windowID, a.windows[windowID])
}

// DisposeWindowIf 仅当窗口表中当前登记的实例与 expected 一致时才销毁作用域，避免旧窗晚到的 OnClosed 回调误杀重开的新窗。
func (a *App) DisposeWindowIf(windowID string, expected *WindowScope) {
	if a == nil || a.windows == nil || windowID == "" || windowID == MainWindowID || expected == nil {
		return
	}
	w := a.windows[windowID]
	if w == nil || w != expected {
		return
	}
	w.CloseTransientPopovers()
	w.CmdK = CmdKUIState{}
	w.Confirms = ConfirmDialogsUIState{}
	w.Lightbox = LightboxUIState{}
	w.EnvCard.CloseTransient()
	w.EnvRuntime.CloseMenus()
	w.FileCandidates = nil
	w.ActivePluginRailPage = ""
	w.OnboardingOpen = false
	w.AnchorPaneID = ""
	w.AnchorPaneRef = nil
	w.RenderPane = nil
	w.ShiftHeld = false
	w.Win = nil
	w.UICtx = nil
	w.domainBridgeOwner = nil
	w.SyncOverlaySignals()
	clear(w.panes)
	delete(a.windows, windowID)
}

// ResolveConfirmWindowID 解析共享确认弹窗（RevertModal/UndoConfirm）应归属的窗口 ID。
// 有活跃 UI 上下文时严格以触发窗口为准：仅独立会话副窗归属自身，主窗与不承载撤销弹窗的面板弹出窗统一落回主窗；
// 无头测试（无 UI 上下文）下才按副窗 TargetPaneID 兜底。
func (a *App) ResolveConfirmWindowID(sessionID string) string {
	if a == nil {
		return MainWindowID
	}
	if c := currentUIContext(); c != nil {
		cur := a.WindowForContext(c)
		if cur != nil && cur.Popout && !strings.HasPrefix(cur.WindowID, "popout:panel:") {
			return cur.WindowID
		}
		return MainWindowID
	}
	if sessionID != "" {
		if pw := a.Window(SessionWindowID(sessionID)); pw != nil && pw.Confirms.TargetPaneID != "" && pw.Confirms.TargetSessionID == sessionID {
			return pw.WindowID
		}
	}
	return MainWindowID
}

// NotifyAllEnvCardsChanged 刷新主窗与全部已打开独立副窗的环境卡片修订信号（供进程共享缓存回流时调用）。
func (a *App) NotifyAllEnvCardsChanged() {
	if a == nil {
		return
	}
	a.MainWindow().NotifyEnvCardChanged()
	for id, w := range a.windows {
		if id != MainWindowID && w != nil {
			w.NotifyEnvCardChanged()
		}
	}
}

// WindowForContext 返回与给定 ui.Context 绑定的 WindowScope；未命中时回退至主窗口作用域。
func (a *App) WindowForContext(c *ui.Context) *WindowScope {
	if a == nil {
		return nil
	}
	if c != nil && len(a.windows) > 0 {
		for _, w := range a.windows {
			if w != nil && w.UICtx == c {
				return w
			}
		}
	}
	return a.MainWindow()
}

// CurrentWindow 返回当前渲染/事件回调所在的 WindowScope；无头调用或未绑定时安全回退至主窗口。
func (a *App) CurrentWindow() *WindowScope {
	if a == nil {
		return nil
	}
	return a.WindowForContext(currentUIContext())
}

// WindowForPaneID 按窗格或窗口 ID 解析所属 WindowScope（独立会话窗、独立面板窗或主窗口）。
func (a *App) WindowForPaneID(paneID string) *WindowScope {
	if a == nil {
		return nil
	}
	if paneID == "" || paneID == MainWindowID {
		return a.MainWindow()
	}
	if w := a.Window(paneID); w != nil {
		return w
	}
	if strings.HasPrefix(paneID, "popout:panel:") {
		return a.EnsureWindow(paneID, true)
	}
	if pane.IsPopoutID(paneID) {
		return a.EnsureWindow(paneID, true)
	}
	if sw := a.PopoutWindowForPane(paneID); sw != nil {
		return sw.EnsureScope(a)
	}
	return a.MainWindow()
}

// WindowForPane 返回目标 ChatPane 所属的 WindowScope；cp 为 nil 时回退主窗口。
func (a *App) WindowForPane(cp *ChatPane) *WindowScope {
	if a == nil {
		return nil
	}
	if cp != nil && cp.IsPopout() {
		if cp.ID != "" {
			return a.WindowForPaneID(cp.ID)
		}
		if cp.SessionID != "" {
			return a.EnsureWindow(SessionWindowID(cp.SessionID), true)
		}
	}
	return a.MainWindow()
}

// PaneScopeFor 返回目标 ChatPane 对应的持久 PaneScope；cp 为 nil 时返回当前主窗口激活窗格的 PaneScope。
func (a *App) PaneScopeFor(cp *ChatPane) *PaneScope {
	if a == nil {
		return nil
	}
	win := a.WindowForPane(cp)
	if cp == nil {
		cp = a.ActivePane()
	}
	return win.EnsurePane(cp)
}

// ActivePaneScope 返回主窗口当前激活聊天窗格的持久 PaneScope。
func (a *App) ActivePaneScope() *PaneScope {
	if a == nil {
		return nil
	}
	return a.MainWindow().EnsurePane(a.ActivePane())
}

// BindContext 将当前渲染窗口的 ui.Context 绑定到该 WindowScope，卸载时自动解绑防泄漏。
func (w *WindowScope) BindContext(c *ui.Context) {
	if w == nil || c == nil {
		return
	}
	w.UICtx = c
	ui.OnCleanup(func() {
		if w.UICtx == c {
			w.UICtx = nil
		}
	})
}

// IsCompact 报告当前窗口是否处于窄屏紧凑宽度（< 760px）。
func (w *WindowScope) IsCompact() bool {
	return w != nil && w.LastWinW > 0 && w.LastWinW < kit.CompactWindowWidth
}

// EnsurePane 惰性获取或创建绑定到目标持久 ChatPane 的 PaneScope（按 paneID 持久复用，绝不每帧新建）。
func (w *WindowScope) EnsurePane(cp *ChatPane) *PaneScope {
	if w == nil {
		return nil
	}
	if cp == nil {
		if !w.Popout && w.app != nil {
			cp = w.app.ActivePane()
		} else if w.AnchorPaneRef != nil {
			cp = w.AnchorPaneRef
		}
	}
	id := pane.PrimaryID
	if cp != nil && cp.ID != "" {
		id = cp.ID
	} else if w.Popout && w.WindowID != "" {
		id = w.WindowID
	}
	if w.panes == nil {
		w.panes = map[string]*PaneScope{}
	}
	if existing := w.panes[id]; existing != nil {
		if cp != nil {
			existing.Pane = cp
		}
		existing.win = w
		existing.WindowID = w.WindowID
		return existing
	}
	ps := &PaneScope{
		WindowID: w.WindowID,
		PaneID:   id,
		Pane:     cp,
		win:      w,
	}
	w.panes[id] = ps
	return ps
}

// Pane 按窗格 ID 查询本窗口已登记的持久 PaneScope，不存在时返回 nil。
func (w *WindowScope) Pane(paneID string) *PaneScope {
	if w == nil || w.panes == nil || paneID == "" {
		return nil
	}
	return w.panes[paneID]
}

// ActivePaneScope 返回本窗口当前活跃或锚定的持久 PaneScope。
func (w *WindowScope) ActivePaneScope() *PaneScope {
	if w == nil {
		return nil
	}
	if w.AnchorPaneID != "" {
		if ps := w.Pane(w.AnchorPaneID); ps != nil {
			return ps
		}
	}
	if !w.Popout && w.app != nil {
		return w.EnsurePane(w.app.ActivePane())
	}
	if ps := w.Pane(w.WindowID); ps != nil {
		return ps
	}
	for _, ps := range w.panes {
		if ps != nil {
			return ps
		}
	}
	return nil
}

// DisposePane 移除并清理本窗口内已关闭的窗格作用域（如收起右侧分屏或销毁子窗格时）。
func (w *WindowScope) DisposePane(paneID string) {
	if w == nil || w.panes == nil || paneID == "" {
		return
	}
	if ps := w.panes[paneID]; ps != nil {
		ps.CloseTransientPopovers()
		delete(w.panes, paneID)
	}
	if w.AnchorPaneID == paneID {
		w.ClearAnchorPane()
	}
	if w.RenderPane != nil && w.RenderPane.ID == paneID {
		w.RenderPane = nil
	}
	w.SyncAnyPanePopoverSignal()
}

// ActiveOverlayPaneIDs 返回本窗口当前应挂载独立弹层宿主的稳定有序窗格 ID 列表。
func (w *WindowScope) ActiveOverlayPaneIDs() []string {
	if w == nil {
		return nil
	}
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if !w.Popout && w.app != nil {
		if primary := w.app.PrimaryPane(); primary != nil {
			w.EnsurePane(primary)
			add(primary.ID)
		}
		if sec := w.app.Composer.Panes.Secondary; sec != nil {
			w.EnsurePane(sec)
			add(sec.ID)
		}
	}
	var extras []string
	for id, ps := range w.panes {
		if ps == nil || seen[id] {
			continue
		}
		if w.Popout || ps.HasTransientPopoverOpen() || id == w.AnchorPaneID {
			extras = append(extras, id)
		}
	}
	slices.Sort(extras)
	for _, id := range extras {
		add(id)
	}
	return ids
}

// SetAnchorPane 记录本窗口当前打开锚定弹层的来源窗格（互不干扰其他窗口）。
func (w *WindowScope) SetAnchorPane(cp *ChatPane) {
	if w == nil {
		return
	}
	if cp == nil {
		w.AnchorPaneID = ""
		w.AnchorPaneRef = nil
		return
	}
	w.AnchorPaneID = cp.ID
	w.AnchorPaneRef = cp
	w.EnsurePane(cp)
}

// ClearAnchorPane 清空本窗口的锚定弹层来源窗格记录。
func (w *WindowScope) ClearAnchorPane() {
	if w == nil {
		return
	}
	w.AnchorPaneID = ""
	w.AnchorPaneRef = nil
}

// AnchorPane 返回本窗口当前锚定弹层的来源窗格；未显式记录时回退本窗口默认窗格。
func (w *WindowScope) AnchorPane() *ChatPane {
	if w == nil {
		return nil
	}
	if w.AnchorPaneID != "" {
		if !w.Popout && w.app != nil {
			if cp := w.app.Composer.Panes.PaneByID(w.AnchorPaneID); cp != nil {
				return cp
			}
		}
		if ps := w.Pane(w.AnchorPaneID); ps != nil && ps.Pane != nil {
			return ps.Pane
		}
		if w.AnchorPaneRef != nil && w.AnchorPaneRef.ID == w.AnchorPaneID {
			return w.AnchorPaneRef
		}
	}
	if !w.Popout && w.app != nil {
		return w.app.ActivePane()
	}
	if ps := w.ActivePaneScope(); ps != nil {
		return ps.Pane
	}
	return nil
}

// AnchorPaneHandle 返回本窗口当前锚定窗格的列容器句柄，未绑定时平滑回落主窗列容器。
func (w *WindowScope) AnchorPaneHandle() ui.Element {
	if w == nil {
		return ui.Element{}
	}
	if cp := w.AnchorPane(); cp != nil && cp.PaneHandle != (ui.Element{}) {
		return cp.PaneHandle
	}
	if !w.Popout && w.app != nil {
		return w.app.ChatPaneHandle
	}
	return ui.Element{}
}

// AnchorButtonHandle 返回本窗口当前锚定窗格的触发按钮元素，未绑定时回落给定备用句柄。
func (w *WindowScope) AnchorButtonHandle(pick func(*ChatPane) ui.Element, fallback ui.Element) ui.Element {
	if w != nil && pick != nil {
		if cp := w.AnchorPane(); cp != nil {
			if h := pick(cp); h != (ui.Element{}) {
				return h
			}
		}
	}
	return fallback
}

// AnchorSessionID 返回本窗口当前锚定窗格的会话 ID；未命中时回退窗口默认会话。
func (w *WindowScope) AnchorSessionID() string {
	if w == nil {
		return ""
	}
	if cp := w.AnchorPane(); cp != nil {
		return cp.SessionID
	}
	if !w.Popout && w.app != nil {
		return w.app.ActiveSessionID()
	}
	return ""
}

// SetConfirmTarget 记录本窗口确认弹窗的目标窗格与目标会话。
func (w *WindowScope) SetConfirmTarget(paneID, sessionID string) {
	if w == nil {
		return
	}
	w.Confirms.TargetPaneID = paneID
	w.Confirms.TargetSessionID = sessionID
}

// ClearConfirmTarget 清空本窗口确认弹窗的目标窗格与会话归属。
func (w *WindowScope) ClearConfirmTarget() {
	if w == nil {
		return
	}
	w.Confirms.TargetPaneID = ""
	w.Confirms.TargetSessionID = ""
}

// OwnsSharedConfirm 判断共享确认弹窗（Rename/ConfirmDelete/RevertModal/UndoConfirm）是否归属本窗口。
// 若 ownerWinID 非空则按窗口 ID 精确匹配；若为空（兼容旧测试直接构造结构体），副窗按 TargetPaneID 归属，主窗仅在无活跃副窗认领时接管。
func (w *WindowScope) OwnsSharedConfirm(ownerWinID string) bool {
	if w == nil {
		return false
	}
	if ownerWinID != "" {
		return ownerWinID == w.WindowID
	}
	if w.Popout {
		return w.Confirms.TargetPaneID != "" && w.ownsPaneID(w.Confirms.TargetPaneID)
	}
	if w.app != nil {
		if w.app.IsPopoutPaneID(w.Confirms.TargetPaneID) {
			return false
		}
		for id, other := range w.app.windows {
			if id != MainWindowID && other != nil && other.Confirms.TargetPaneID != "" && other.ownsPaneID(other.Confirms.TargetPaneID) {
				return false
			}
		}
	}
	return true
}

// HasSessionDialog 判断本窗口是否存在归属自身的会话重命名或删除确认弹窗。
func (w *WindowScope) HasSessionDialog() bool {
	if w == nil || w.app == nil {
		return false
	}
	if r := w.app.SessionList.Rename; r != nil && w.OwnsSharedConfirm(r.WindowID) {
		return true
	}
	if d := w.app.SessionList.ConfirmDelete; d != nil && w.OwnsSharedConfirm(d.WindowID) {
		return true
	}
	return false
}

// OpenImageLightbox 在本窗口内打开全屏图片灯箱并关闭本窗口内的临时弹层，不影响其他窗口。
func (w *WindowScope) OpenImageLightbox(paneID string, images []LightboxImage, index int) {
	if w == nil || len(images) == 0 {
		return
	}
	if index < 0 || index >= len(images) {
		index = 0
	}
	w.CloseTransientPopovers()
	cp := make([]LightboxImage, len(images))
	copy(cp, images)
	w.Lightbox.Active = &ImageLightboxState{PaneID: paneID, Images: cp, Index: index, Scale: 1}
	if w.app != nil {
		w.app.Signals.Notify(kit.DomainOverlays)
	}
}

// CloseImageLightbox 仅关闭本窗口的图片灯箱，不影响其他窗口已打开的灯箱。
func (w *WindowScope) CloseImageLightbox() {
	if w == nil {
		return
	}
	w.Lightbox.Active = nil
	if w.app != nil {
		w.app.Signals.Notify(kit.DomainOverlays)
	}
}
