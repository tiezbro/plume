// chat.go 聚合 App 嵌入的输入框/多窗格状态、state/kit/pane 透明类型别名与模型及窗格访问方法。
package state

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
)

// ComposerUIState 封装窗口级跨窗格共享缓存、主窗格唯一输入框状态容器与多窗格管理器 Panes。
type ComposerUIState struct {
	pane.SharedComposerCaches
	pane.ComposerUIState

	Panes             pane.Manager
	VisibleChildPanes []*ChatPane
}

// 透明转导出 state/kit/pane 类型，保持全仓既有调用零破坏兼容。
type (
	ChatPane                   = pane.ChatPane
	PaneKind                   = pane.PaneKind
	MdAnimPaletteKey           = pane.MdAnimPaletteKey
	MdThemeKey                 = pane.MdThemeKey
	WorkspaceFileRefCache      = pane.WorkspaceFileRefCache
	FileCandidatesMenuState    = pane.FileCandidatesMenuState
	WorkspaceFileRef           = pane.WorkspaceFileRef
	WorkspacePathKind          = pane.WorkspacePathKind
	WorkspacePathMatch         = pane.WorkspacePathMatch
	MdOptionBinding            = pane.MdOptionBinding
	PendingAttachment          = pane.PendingAttachment
	AttachmentChipSessionState = pane.AttachmentChipSessionState
	MediaBitmapEntry           = pane.MediaBitmapEntry
	MediaBitmapCache           = pane.MediaBitmapCache
	MarkdownImageEntry         = pane.MarkdownImageEntry
	MarkdownImageCache         = pane.MarkdownImageCache
	DraftQuote                 = pane.DraftQuote
	ComposerTriggerKind        = pane.ComposerTriggerKind
	ComposerTrigger            = pane.ComposerTrigger
	AcItemKind                 = pane.AcItemKind
	AcItem                     = pane.AcItem
	AcFileEntry                = pane.AcFileEntry
	LocalSkill                 = pane.LocalSkill
	AcItemsCacheKey            = pane.AcItemsCacheKey
	ComposerAutocompleteState  = pane.ComposerAutocompleteState
	ComposerModel              = pane.ComposerModel
	ModelRailPick              = pane.ModelRailPick
	ModelGroup                 = pane.ModelGroup
	ModelSearchEntry           = pane.ModelSearchEntry
	ModelMenuCache             = pane.ModelMenuCache
)

const (
	PanePrimary           = pane.PanePrimary
	PaneSplit             = pane.PaneSplit
	PanePopout            = pane.PanePopout
	PaneChild             = pane.PaneChild
	ModeFull              = pane.ModeFull
	ModeChild             = pane.ModeChild
	ModePopout            = pane.ModePopout
	FileRefCacheLimit     = pane.FileRefCacheLimit
	FileRefCacheSlotLimit = pane.FileRefCacheSlotLimit
	WorkspacePathMissing  = pane.WorkspacePathMissing
	WorkspacePathFile     = pane.WorkspacePathFile
	WorkspacePathDir      = pane.WorkspacePathDir
	TriggerNone           = pane.TriggerNone
	TriggerSlash          = pane.TriggerSlash
	TriggerAt             = pane.TriggerAt
	TriggerDollar         = pane.TriggerDollar
	AcKindCommand         = pane.AcKindCommand
	AcKindClear           = pane.AcKindClear
	AcKindManage          = pane.AcKindManage
	AcKindFile            = pane.AcKindFile
	AcKindDir             = pane.AcKindDir
	AcKindSession         = pane.AcKindSession
	AcKindPickFile        = pane.AcKindPickFile
	AcKindSkill           = pane.AcKindSkill
	RailPickAll           = pane.RailPickAll
	RailPickFavourites    = pane.RailPickFavourites
)

// NewChatPane 转导出 state/kit/pane.NewChatPane，便于各垂直域与单测统一构造非空 ChatPane。
var NewChatPane = pane.NewChatPane

// DraftPanes 返回持有活输入的舞台、子会话和独立窗格，供附件回填和媒体回收使用。
func (a *App) DraftPanes() []*ChatPane {
	panes := append(a.VisiblePanes(), a.Composer.VisibleChildPanes...)
	for _, sw := range a.Panels.SessionWindows {
		if sw != nil && !sw.Closing && sw.Pane != nil {
			panes = append(panes, sw.Pane)
		}
	}
	return panes
}

// EnsurePanes 惰性初始化窗格管理器，将主槽（PanePrimary）永久绑定到 App 唯一输入框容器并在单屏下同步 CurrentID/Stage 尺寸。
func (a *App) EnsurePanes() *pane.Manager {
	if a == nil {
		return nil
	}
	a.Composer.Panes.BindPrimaryComposer(&a.Composer.ComposerUIState)
	a.Composer.Panes.EnsureInit()
	if !a.Composer.Panes.IsSplit() && a.Composer.Panes.Primary != nil {
		a.Composer.Panes.Primary.SessionID = a.CurrentID
		a.Composer.Panes.Primary.StageW = a.ChatSplit.StageW
		a.Composer.Panes.Primary.StageH = a.ChatSplit.StageH
	}
	return &a.Composer.Panes
}

// PrimaryPane 返回主窗口主会话槽对应的非空 ChatPane（仅 a == nil 时返回 nil）。
func (a *App) PrimaryPane() *pane.ChatPane {
	if m := a.EnsurePanes(); m != nil {
		return m.Primary
	}
	return nil
}

// ActivePane 返回当前获得焦点的聊天窗格。
func (a *App) ActivePane() *pane.ChatPane {
	if m := a.EnsurePanes(); m != nil {
		return m.Active()
	}
	return nil
}

// Pane 按窗格 ID 返回对应的聊天窗格，不存在时返回 nil。
func (a *App) Pane(id string) *pane.ChatPane {
	if m := a.EnsurePanes(); m != nil {
		return m.PaneByID(id)
	}
	return nil
}

// ActiveSessionID 返回当前激活窗格的会话 ID；单屏模式等价于 CurrentID。
func (a *App) ActiveSessionID() string {
	if p := a.ActivePane(); p != nil {
		return p.SessionID
	}
	if a == nil {
		return ""
	}
	return a.CurrentID
}

// ResetVisibleChildPanes 在主窗口每帧渲染开始时清空可见可写子窗格登记表，避免隐藏或只读面板残留旧坐标。
func (a *App) ResetVisibleChildPanes() {
	if a == nil {
		return
	}
	a.Composer.VisibleChildPanes = a.Composer.VisibleChildPanes[:0]
}

// RegisterVisibleChildPane 登记当前帧停靠在主窗口内可见且可写的 ModeChild 窗格，供窗口级文件拖放命中检测。
func (a *App) RegisterVisibleChildPane(cp *ChatPane) {
	if a == nil || cp == nil || !cp.IsChild() {
		return
	}
	for _, existing := range a.Composer.VisibleChildPanes {
		if existing == cp || (cp.ID != "" && existing.ID == cp.ID) {
			return
		}
	}
	a.Composer.VisibleChildPanes = append(a.Composer.VisibleChildPanes, cp)
}

// ChildPaneAtPoint 返回主窗口中包含坐标 (x, y) 的可见可写子窗格；未命中时返回 nil。
func (a *App) ChildPaneAtPoint(x, y float32) *ChatPane {
	if a == nil {
		return nil
	}
	for i := len(a.Composer.VisibleChildPanes) - 1; i >= 0; i-- {
		cp := a.Composer.VisibleChildPanes[i]
		if cp == nil {
			continue
		}
		r := cp.PaneRect
		if r.W > 0 && r.H > 0 && x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H {
			return cp
		}
	}
	return nil
}

// ChildPaneWithinRect 返回中心点落在给定面板容器矩形内的首个可见可写子窗格，未命中返回 nil。
func (a *App) ChildPaneWithinRect(container ui.Rect) *ChatPane {
	if a == nil || container.W <= 0 || container.H <= 0 {
		return nil
	}
	for i := len(a.Composer.VisibleChildPanes) - 1; i >= 0; i-- {
		cp := a.Composer.VisibleChildPanes[i]
		if cp == nil {
			continue
		}
		r := cp.PaneRect
		if r.W <= 0 || r.H <= 0 {
			continue
		}
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		if cx >= container.X && cx <= container.X+container.W && cy >= container.Y && cy <= container.Y+container.H {
			return cp
		}
	}
	return nil
}

// ViewForPane 返回目标窗格绑定的 SessionView；非空 SessionID 严格查 Views 防双屏串会话，空 ID 返回 Draft。
func (a *App) ViewForPane(cp *ChatPane) *SessionView {
	if a == nil {
		return nil
	}
	if cp == nil {
		return a.CurrentView()
	}
	if cp.SessionID != "" {
		return a.Views[cp.SessionID]
	}
	return a.Draft
}

// CurrentComposerModel 按越界安全下标返回候选模型条目。
func (a *App) CurrentComposerModel(idx int) ComposerModel {
	if len(a.Models) == 0 {
		return ComposerModel{}
	}
	if idx < 0 || idx >= len(a.Models) {
		idx = 0
	}
	return a.Models[idx]
}

// ActiveModel 返回当前选中的模型；无可用模型时 ok 为 false。
func (a *App) ActiveModel() (ComposerModel, bool) {
	if len(a.Models) == 0 {
		return ComposerModel{}, false
	}
	return a.CurrentComposerModel(a.ModelIdx), true
}

// ModelIndexByID 返回模型 ID 在当前可选模型切片中的下标，未找到返回 -1。
func (a *App) ModelIndexByID(id string) int {
	for i, m := range a.Models {
		if m.Id == id {
			return i
		}
	}
	return -1
}

// IsModelStarred 判断指定模型是否已被收藏。
func (a *App) IsModelStarred(id string) bool {
	for _, s := range a.Prefs.StarredModels {
		if s == id {
			return true
		}
	}
	return false
}

// OpenPluginRailPage 在主窗口打开指定插件活动栏独立页，并同步收起扩展中心页、设置弹窗与主窗临时浮层。
func (a *App) OpenPluginRailPage(pageID string) {
	if a == nil {
		return
	}
	mainWin := a.MainWindow()
	mainWin.ActivePluginRailPage = pageID
	if pageID == "" {
		a.Signals.Notify(kit.DomainOverlays, kit.DomainLayout, kit.DomainSidebar)
		return
	}
	a.CloseSettings()
	mainWin.CmdK.Open = false
	mainWin.SyncCmdKSignals()
	mainWin.CloseTransientPopovers()
	a.AgentRuntime.LeaveExtensions()
	a.Signals.Notify(kit.DomainOverlays, kit.DomainLayout, kit.DomainSidebar)
}

// LeavePluginRailPage 退出主窗口当前插件活动栏独立页并回到聊天视图。
func (a *App) LeavePluginRailPage() {
	if a != nil {
		a.MainWindow().ActivePluginRailPage = ""
		a.Signals.Notify(kit.DomainOverlays, kit.DomainLayout, kit.DomainSidebar)
	}
}

// EnsurePane 惰性初始化并返回独立会话窗口绑定的 ModePopout / PanePopout 聊天窗格。
func (sw *SessionPopoutWindow) EnsurePane() *ChatPane {
	if sw == nil {
		return nil
	}
	wantID := pane.PopoutPrefix + sw.SessionID
	if sw.Pane == nil {
		sw.Pane = pane.NewChatPaneWithComposer(wantID, pane.ModePopout, pane.PanePopout, pane.NewComposerUIState())
	}
	if sw.Pane.ID == "" || (sw.SessionID != "" && sw.Pane.ID == pane.PopoutPrefix) {
		sw.Pane.ID = wantID
	}
	sw.Pane.Kind = pane.PanePopout
	sw.Pane.Mode = pane.ModePopout
	sw.Pane.SessionID = sw.SessionID
	sw.Pane.EnsureComposer()
	return sw.Pane
}

// SyncToPane 仅同步另一窗口实际变更的内容，保留本地输入与芯片的瞬态状态。
func (draft SessionDraft) SyncToPane(target *ChatPane) bool {
	composer := target.EnsureComposer()
	changed := composer.Input != draft.Text
	if changed {
		composer.Input = draft.Text
		composer.PendingDraft = draft.Text
		composer.PendingDraftSet = true
		composer.PendingDraftFromMain = target.IsPopout()
		composer.PendingDraftFromPopout = !target.IsPopout()
	}
	if slices.Equal(composer.Attachments, draft.Attachments) && DraftQuotesEqual(composer.Quotes, draft.Quotes) {
		return changed
	}
	composer.Attachments = slices.Clone(draft.Attachments)
	composer.Quotes = slices.Clone(draft.Quotes)
	if len(composer.Attachments) == 0 {
		composer.AttachmentChips.Reset()
	} else {
		composer.AttachmentChips.Version++
	}
	if len(composer.Quotes) == 0 {
		composer.QuotePreviewID = ""
		composer.QuoteChips.Reset()
	} else {
		composer.QuoteChips.Version++
	}
	return true
}

// SyncDraft 只唤醒有变化的独立窗，输入域通知由本次写入的发起方合发。
func (sw *SessionPopoutWindow) SyncDraft(draft SessionDraft) {
	if sw == nil || sw.Closing || !draft.SyncToPane(sw.EnsurePane()) {
		return
	}
	sw.InputDirty = false
	if sw.Win != nil {
		sw.Win.Update(func() {})
	}
}

// IsPopoutPaneID 判断窗格 ID 是否归属任意独立会话弹出窗口。
func (a *App) IsPopoutPaneID(id string) bool {
	if pane.IsPopoutID(id) {
		return true
	}
	if a == nil || id == "" {
		return false
	}
	for _, sw := range a.Panels.SessionWindows {
		if sw != nil && sw.Pane != nil && sw.Pane.ID == id {
			return true
		}
	}
	return false
}

// PopoutWindowForPane 按窗格 ID 查找对应的独立会话窗口，未命中返回 nil。
func (a *App) PopoutWindowForPane(paneID string) *SessionPopoutWindow {
	if a == nil || paneID == "" {
		return nil
	}
	for _, sw := range a.Panels.SessionWindows {
		if sw != nil && sw.Pane != nil && sw.Pane.ID == paneID {
			return sw
		}
	}
	return nil
}

// EnvCardStateFor 返回目标窗格所属窗口的环境卡片状态（主窗与独立会话窗均由各自 WindowScope 独占）。
func (a *App) EnvCardStateFor(cp *ChatPane) *envview.State {
	if a == nil {
		return nil
	}
	return &a.WindowForPane(cp).EnvCard
}

// EnvRuntimeStateFor 返回目标窗格所属窗口的环境卡片分节瞬态（脚本菜单开关与锚点句柄），确保多窗口互不串扰。
func (a *App) EnvRuntimeStateFor(cp *ChatPane) *envview.RuntimeState {
	if a == nil {
		return nil
	}
	return &a.WindowForPane(cp).EnvRuntime
}

// HasPopoutModalOpen 判断指定独立会话窗格所属窗口当前是否存在模态确认框、Cmd+K 或图片灯箱。
func (a *App) HasPopoutModalOpen(paneID string) bool {
	if a == nil || paneID == "" {
		return false
	}
	win := a.Window(paneID)
	if win == nil {
		return false
	}
	if win.Lightbox.Active != nil || win.CmdK.Open {
		return true
	}
	if a.RetryConfirmationInWindow(win.Confirms.Retry, paneID) {
		return true
	}
	cf := &win.Confirms
	if cf.FullAccess || cf.Revert != nil || cf.ModelSwitch != nil {
		return true
	}
	if win.HasSessionDialog() {
		return true
	}
	if rm := a.AgentRuntime.Workflow.RevertModal; rm != nil && win.OwnsSharedConfirm(rm.WindowID) {
		return true
	}
	if uc := a.AgentRuntime.Workflow.UndoConfirm; uc != nil && win.OwnsSharedConfirm(uc.WindowID) {
		return true
	}
	return false
}

// RequestRetryConfirmation 一次提交目标窗格与会话到对应 WindowScope，后续导航不改变确认请求的目标。
func (a *App) RequestRetryConfirmation(paneID, sessionID string) {
	if a == nil {
		return
	}
	if sessionID == "" {
		sessionID = a.ActiveSessionID()
	}
	win := a.WindowForPaneID(paneID)
	win.Confirms.Retry = &RetryConfirmState{PaneID: paneID, SessionID: sessionID}
	win.SyncConfirmDialogSignals()
	a.Signals.Notify(kit.DomainOverlays)
}

// CloseRetryConfirmation 关闭指定窗口的重试确认请求（win 为 nil 时回退主窗）并同步该窗口细粒度信号。
func (a *App) CloseRetryConfirmation(win *WindowScope) {
	if a == nil {
		return
	}
	if win == nil {
		win = a.MainWindow()
	}
	win.Confirms.Retry = nil
	win.SyncConfirmDialogSignals()
	a.Signals.Notify(kit.DomainOverlays)
}

// RetryConfirmationInWindow 统一主窗和独立会话窗对重试请求的归属判断。
func (a *App) RetryConfirmationInWindow(request *RetryConfirmState, paneID string) bool {
	if request == nil {
		return false
	}
	if paneID != "" {
		return request.PaneID == paneID
	}
	return !a.IsPopoutPaneID(request.PaneID)
}

// ResolveMessageModel 解析指定消息或当前会话实际使用的模型 ID 与展示名，供思考/运行行动态展示对应厂商微动效图标。
func (a *App) ResolveMessageModel(cp *ChatPane, view *SessionView, msgs ...*ChatMessage) (modelID, displayName string) {
	pick := func(id string) (string, string) {
		if id = strings.TrimSpace(id); id != "" && a != nil {
			if idx := a.ModelIndexByID(id); idx >= 0 {
				return id, a.Models[idx].Name
			}
		}
		return id, ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && strings.TrimSpace(msgs[i].ModelID) != "" {
			return pick(msgs[i].ModelID)
		}
	}
	if cp != nil && strings.TrimSpace(cp.Composer.DraftModelID) != "" {
		return pick(cp.Composer.DraftModelID)
	}
	if a != nil {
		if m, ok := a.ActiveModel(); ok && strings.TrimSpace(m.Id) != "" {
			return m.Id, m.Name
		}
		if strings.TrimSpace(a.Prefs.Model) != "" {
			return pick(a.Prefs.Model)
		}
	}
	if view != nil {
		for i := len(view.Messages) - 1; i >= 0; i-- {
			if m := view.Messages[i]; m != nil && strings.TrimSpace(m.ModelID) != "" {
				return pick(m.ModelID)
			}
		}
	}
	return "", ""
}

// VisiblePanes 返回主窗口当前所有可见聊天窗格（单屏 1 个，双分屏 2 个）。
func (a *App) VisiblePanes() []*ChatPane {
	if a == nil {
		return nil
	}
	m := a.EnsurePanes()
	if m == nil {
		return nil
	}
	var out []*ChatPane
	if m.Primary != nil {
		out = append(out, m.Primary)
	}
	if m.Secondary != nil {
		out = append(out, m.Secondary)
	}
	return out
}

// PaneAtPoint 返回包含窗口坐标 (x, y) 的可见聊天窗格；未命中时返回 nil。
func (a *App) PaneAtPoint(x, y float32) *ChatPane {
	for _, cp := range a.VisiblePanes() {
		r := cp.PaneRect
		if r.W > 0 && r.H > 0 && x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H {
			return cp
		}
	}
	return nil
}

// IsActivePane 报告目标窗格当前是否为获得焦点的主舞台窗格（双分屏快捷键与横幅门控）。
func (a *App) IsActivePane(cp *ChatPane) bool {
	if a == nil || cp == nil {
		return true
	}
	if cp.IsChild() || cp.IsPopout() {
		return false
	}
	if !a.Composer.Panes.IsSplit() {
		return a.Composer.Panes.Primary == nil || cp == a.Composer.Panes.Primary || cp.ID == a.Composer.Panes.ActiveID
	}
	active := a.Composer.Panes.Active()
	return active != nil && (cp == active || cp.ID == active.ID)
}

// SetAnchorPane 记录主窗口打开锚定弹层的来源窗格（独立窗口请直接调用对应 WindowScope.SetAnchorPane）。
func (a *App) SetAnchorPane(cp *ChatPane) {
	if a == nil {
		return
	}
	a.WindowForPane(cp).SetAnchorPane(cp)
}

// ClearAnchorPane 清空当前渲染窗口（无头时回退主窗口）的锚定弹层来源窗格记录。
func (a *App) ClearAnchorPane() {
	if a != nil {
		a.CurrentWindow().ClearAnchorPane()
	}
}

// AnchorPane 返回当前渲染窗口（无头时回退主窗口）的锚定弹层来源窗格。
func AnchorPane(a *App) *ChatPane {
	if a == nil {
		return nil
	}
	return a.CurrentWindow().AnchorPane()
}

// AnchorPaneHandle 返回当前渲染窗口锚定弹层所在窗格的列容器元素。
func AnchorPaneHandle(a *App) ui.Element {
	if a == nil {
		return ui.Element{}
	}
	return a.CurrentWindow().AnchorPaneHandle()
}

// AnchorButtonHandle 返回当前渲染窗口锚定弹层来源窗格上的触发按钮元素，未绑定时平滑回落备用句柄。
func AnchorButtonHandle(a *App, pick func(*ChatPane) ui.Element, fallback ui.Element) ui.Element {
	if a == nil {
		return fallback
	}
	return a.CurrentWindow().AnchorButtonHandle(pick, fallback)
}

// AnchorSessionID 返回当前渲染窗口锚定弹层所属窗格的会话 ID；无目标窗格时回落 ActiveSessionID。
func AnchorSessionID(a *App) string {
	if a == nil {
		return ""
	}
	return a.CurrentWindow().AnchorSessionID()
}
