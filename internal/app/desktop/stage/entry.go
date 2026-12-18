// entry.go 定义主舞台双会话分屏的渲染请求契约、宿主回调契约 Host、主线程控制器 Controller 及可见性/生命周期同步入口。
package stage

import (
	"slices"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
)

// PaneRenderReq 描述主舞台渲染单个会话窗格时的纯值请求参数。
type PaneRenderReq struct {
	PaneID     string
	SessionID  string
	Focused    bool
	Split      bool
	IsChild    bool
	Width      float32
	Height     float32
	HeaderSlot StageHeaderSlot
	OnFocus    func()
}

// StageHeaderSlot 描述单个窗格标题栏中由主舞台注入的右侧操作区（如关闭当前分屏按钮）。
type StageHeaderSlot struct {
	ShowClose bool
	CloseTip  func() string
	OnClose   func()
}

// StagePaneTopRowReq 描述分屏窗格在窗口顶行（macOS）或卡片首行（Windows/Linux）的标题栏渲染上下文。
type StagePaneTopRowReq struct {
	PaneID    string
	SessionID string
	Focused   bool
	Split     bool
	Side      string
	Width     float32
	Height    float32
	PadLeft   float32
	PadRight  float32
	CloseTip  func() string
	OnClose   func()
	OnFocus   func()
}

type dividerDragState struct {
	active      bool
	started     bool
	dirty       bool
	startWinX   float32
	startLeftW  float32
	startShare  float32
	deltaX      float32
	pointerY    float32
	hasPointerY bool
	handle      ui.Element
}

func (d *dividerDragState) reset() {
	d.active = false
	d.started = false
	d.dirty = false
	d.startWinX = 0
	d.startLeftW = 0
	d.startShare = 0
	d.deltaX = 0
}

// Host 定义主舞台双会话分屏控制器对主壳层的显式回调依赖。
type Host struct {
	IsPanelOpen                       func() bool
	OnPaneFocusChanged                func(sessionID, paneID, cwd string)
	OnWorkspaceChanged                func()
	PreserveSplitPanelOpenState       func(prevOpen, enteredSplit bool)
	RestoreSessionPanelState          func(sessionID string)
	SaveCurrentSessionPanelState      func()
	SessionTitleByID                  func(id string) string
	SetSessionActivity                func(sessionID string, activity state.SessionActivity)
	ShowSession                       func(id string)
	SyncOpenPanelsWorkspace           func(force bool)
	SyncSessionModelAndEffortOnSwitch func()
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

// Controller 驱动主舞台内建双会话分屏的 UI 布局、拖拽交互与宿主联动（主线程独占，零互斥锁）。
type Controller struct {
	app   *state.App
	host  *Host
	drag  dividerDragState
	uiRev *ui.Signal[uint64]
}

// New 构造绑定指定应用状态内核与壳层回调的主舞台双会话分屏控制器。
func New(a *state.App, h *Host) *Controller {
	host := h.orEmpty()
	if a == nil {
		return &Controller{host: host}
	}
	a.EnsureSplitStage()
	return &Controller{
		app:  a,
		host: host,
	}
}

// Mount 根据当前用户偏好将双屏可见性查询注册到 desktop/windows（禁用时注销）。
func (c *Controller) Mount() {
	if c == nil || c.app == nil {
		return
	}
	if c.app.IsSplitViewEnabled() {
		deskwin.SetExtraSessionVisibilityCheck(c.app, c.IsSessionVisible)
		return
	}
	deskwin.SetExtraSessionVisibilityCheck(c.app, nil)
}

// Controller 返回挂在状态内核上的底层纯分屏状态机（供壳层与集成测试核验）。
func (c *Controller) Controller() *pane.SplitController {
	if c == nil || c.app == nil {
		return nil
	}
	return c.app.EnsureSplitStage()
}

// SetEnabled 切换常规设置中的双会话分屏总开关：关闭时保存双屏草稿并收拢回当前激活单屏，开启时恢复可见性钩子。
func (c *Controller) SetEnabled(enabled bool) {
	if c == nil || c.app == nil {
		return
	}
	if !enabled {
		c.drag.reset()
		deskwin.SetExtraSessionVisibilityCheck(c.app, nil)
		c.app.CollapseSplitToActiveSinglePane()
		c.app.Prefs.SetSplitViewEnabled(false)
		c.app.SavePreferences()
		c.app.SyncSettingsSignals()
		c.app.Signals.Notify(kit.DomainSettings, kit.DomainLayout, kit.DomainChat, kit.DomainSidebar)
		c.bumpUI()
		return
	}
	c.app.Prefs.SetSplitViewEnabled(true)
	c.app.SavePreferences()
	c.Mount()
	c.app.SyncSettingsSignals()
	c.app.Signals.Notify(kit.DomainSettings, kit.DomainLayout, kit.DomainSidebar)
	c.bumpUI()
}

// IsSessionVisible 报告指定会话当前是否通过双会话分屏在主舞台上可见。
func (c *Controller) IsSessionVisible(sessionID string) bool {
	if c == nil || c.app == nil || !c.app.IsSplitViewEnabled() || sessionID == "" {
		return false
	}
	return slices.Contains(c.VisibleSessionIDs(), sessionID)
}

// OnSessionDeleted 响应会话被删除事件，必要时收起分屏并放弃已删会话草稿。
func (c *Controller) OnSessionDeleted(sessionID string) {
	if c == nil || c.app == nil {
		return
	}
	changed, collapsed := c.app.HandleSplitSessionRemoval(sessionID, false)
	if collapsed {
		c.drag.reset()
	}
	if changed {
		c.bumpUI()
	}
}

// OnSessionArchived 响应会话归档状态变更，在归档发生时收起或清空对应分屏槽位并保留草稿。
func (c *Controller) OnSessionArchived(sessionID string, archived bool) {
	if c == nil || c.app == nil || !archived {
		return
	}
	changed, collapsed := c.app.HandleSplitSessionRemoval(sessionID, true)
	if collapsed {
		c.drag.reset()
	}
	if changed {
		c.bumpUI()
	}
}

// OnSessionOpened 响应宿主打开或切换会话，确保空白页切离收起与跨屏对调同步回分屏控制器。
func (c *Controller) OnSessionOpened(sessionID string) {
	if c == nil || c.app == nil {
		return
	}
	changed, collapsed := c.app.SyncSplitOnSessionOpened(sessionID)
	if collapsed {
		c.drag.reset()
	}
	if changed {
		c.bumpUI()
	}
}

// OnPaneFocusChanged 响应宿主外部切焦事件，保持分屏控制器焦点侧与窗格槽位一致。
func (c *Controller) OnPaneFocusChanged(sessionID string) {
	if c == nil || c.app == nil {
		return
	}
	changed, collapsed := c.app.SyncSplitOnPaneFocusChanged(sessionID)
	if collapsed {
		c.drag.reset()
	}
	if changed {
		c.bumpUI()
	}
}

func (c *Controller) ensureRev() *ui.Signal[uint64] {
	if c.uiRev == nil {
		c.uiRev = ui.NewSignal[uint64](0)
	}
	return c.uiRev
}

func (c *Controller) bumpUI() {
	if c == nil {
		return
	}
	if c.uiRev != nil {
		c.uiRev.Set(c.uiRev.Peek() + 1)
	}
	if c.app != nil {
		c.app.Signals.Notify(kit.DomainLayout, kit.DomainChat)
	}
}

func (c *Controller) emitPaneFocusChanged(sessionID, paneID string) {
	if c == nil || c.app == nil || c.host.OnPaneFocusChanged == nil {
		return
	}
	c.host.OnPaneFocusChanged(sessionID, paneID, c.app.SessionCWD(sessionID))
}

func tryCurrentUI() (ctx *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func (c *Controller) messages() locales.Messages {
	if ctx := tryCurrentUI(); ctx != nil {
		return locales.In(ui.Untrack(ctx.Locale))
	}
	return locales.In(i18n.Locale())
}

func (c *Controller) messagesReader() func() locales.Messages {
	if ctx := tryCurrentUI(); ctx != nil {
		return func() locales.Messages { return locales.In(ctx.Locale()) }
	}
	return func() locales.Messages { return locales.In(i18n.Locale()) }
}

func (c *Controller) windowWidth() float32 {
	if ctx := tryCurrentUI(); ctx != nil {
		if sz := ui.Untrack(ctx.Size().Get); sz.Width > 0 {
			return sz.Width
		}
	}
	if c.app != nil {
		if mainWin := c.app.MainWindow(); mainWin != nil && mainWin.LastWinW > 0 {
			return mainWin.LastWinW
		}
		if c.app.Host.MainWindowBounds != nil {
			if b := c.app.Host.MainWindowBounds(); b.Width > 0 {
				return float32(b.Width)
			}
		}
	}
	return 0
}

func (c *Controller) setMemoryShare(share float32) float32 {
	if c == nil || c.app == nil {
		return pane.SplitDefaultShare
	}
	norm := c.app.SetSplitShare(share)
	c.bumpUI()
	return norm
}

func sideToPaneID(side pane.SplitSide) string {
	if side == pane.SplitSideRight {
		return pane.SecondaryID
	}
	return pane.PrimaryID
}

func parseSideFromPaneID(paneID string) (pane.SplitSide, bool) {
	switch paneID {
	case pane.SplitPaneLeftID, pane.PrimaryID:
		return pane.SplitSideLeft, true
	case pane.SplitPaneRightID, pane.SecondaryID:
		return pane.SplitSideRight, true
	default:
		return pane.SplitSideLeft, false
	}
}
