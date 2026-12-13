// child_pane.go 提供面向子会话嵌入式面板（如 subagents、side-chat 与只读观测视图）的通用原生聊天窗格组件。
// 核心入口为 NewChildPane、ChildPane.Build 与 BuildChildMarkdown，直接复用 ModeChild 消息流、输入与拖放管线。
package transcript

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/tokens/theme"
)

const defaultChildPaneID = "child-pane"

// ChildPaneOptions 描述嵌入式子会话聊天窗格的隔离标识、尺寸、读写/插话模式、可选插槽与审批认领钩子。
type ChildPaneOptions struct {
	PaneID             string
	SessionID          string
	Width              float32
	Height             float32
	ReadOnly           bool
	SteerMode          bool
	ComposerDisabled   bool
	ReadOnlyModelBadge bool
	ModelBadgeTip      string
	Popout             bool
	Placeholder        string
	HeaderSlot         func()
	EmptySlot          func()
	AboveComposerSlot  func()
	RenderFirstUserMsg func(msgText string, msgID int, maxW float32) bool
	RenderTurnFooter   func(maxW float32)
	FilterReplyText    func(msgID int, isLastReply bool, text string) string
	ClaimApprovals     bool
	OnClaim            func(sessionID, owner string) func()
}

// childPaneEntry 记录单个嵌入式子会话窗格的隔离状态；仅持有窄子状态指针与窗格回收回调，不持有 *state.App。
type childPaneEntry struct {
	pane          *pane.ChatPane
	composer      *state.ComposerUIState
	windowForPane func(*pane.ChatPane) *state.WindowScope
	claimedSID    string
	claimRelease  func()
	regGen        uint64
}

// ChildPane 管理按 PaneID 隔离的子会话 *pane.ChatPane 实例与审批认领生命周期（主线程 UI 独占，零锁）。
// 零值可直接使用，适合由面板标签页或业务宿主持有并在关闭/停用时调用 Release/ReleaseAll 回收。
type ChildPane struct {
	host  *Host
	panes map[string]*childPaneEntry
}

// NewChildPane 创建新的嵌入式子会话聊天窗格包装器。
func NewChildPane(h *Host) *ChildPane {
	return &ChildPane{
		host:  h,
		panes: map[string]*childPaneEntry{},
	}
}

// BuildChildMarkdown 复用主会话当前主题渲染静态只读 Markdown 正文（供子会话任务简报与最终报告卡片使用）。
func BuildChildMarkdown(a *state.App, key, text string) {
	BuildStaticMarkdown(a, key, text)
}

func normalizeChildPaneID(id string) string {
	if id == "" {
		return defaultChildPaneID
	}
	return id
}

func (cp *ChildPane) ensureEntry(paneID string) *childPaneEntry {
	id := normalizeChildPaneID(paneID)
	if cp.panes == nil {
		cp.panes = map[string]*childPaneEntry{}
	}
	entry, ok := cp.panes[id]
	if !ok || entry == nil {
		entry = &childPaneEntry{
			pane: pane.NewChatPane(id, pane.ModeChild),
		}
		cp.panes[id] = entry
	}
	if entry.pane == nil {
		entry.pane = pane.NewChatPane(id, pane.ModeChild)
	}
	entry.pane.ID = id
	entry.pane.Mode = pane.ModeChild
	return entry
}

// Pane 返回指定 PaneID 对应的隔离 *pane.ChatPane，不存在时按 ModeChild 惰性创建。
func (cp *ChildPane) Pane(paneID string) *pane.ChatPane {
	if cp == nil {
		return nil
	}
	return cp.ensureEntry(paneID).pane
}

// Lookup 只读查找已创建的子会话 *pane.ChatPane，不存在时返回 nil。
func (cp *ChildPane) Lookup(paneID string) *pane.ChatPane {
	if cp == nil {
		return nil
	}
	id := normalizeChildPaneID(paneID)
	if entry := cp.panes[id]; entry != nil {
		return entry.pane
	}
	return nil
}

// FocusComposer 将键盘焦点移至指定 PaneID 对应的子会话输入框。
func (cp *ChildPane) FocusComposer(paneID string) {
	if cp == nil {
		return
	}
	if p := cp.Lookup(paneID); p != nil && p.Composer.InputHandle != (ui.Element{}) {
		p.Composer.InputHandle.Focus()
	}
}

func unregisterVisibleChildPane(comp *state.ComposerUIState, target *pane.ChatPane) {
	if comp == nil || target == nil {
		return
	}
	comp.VisibleChildPanes = slices.DeleteFunc(comp.VisibleChildPanes, func(existing *pane.ChatPane) bool {
		return existing == target || (target.ID != "" && existing != nil && existing.ID == target.ID)
	})
}

// Release 释放指定 PaneID 的审批认领句柄、注销可见子窗格并移除其缓存的 ChatPane 状态。
func (cp *ChildPane) Release(paneID string) {
	if cp == nil {
		return
	}
	id := normalizeChildPaneID(paneID)
	entry := cp.panes[id]
	delete(cp.panes, id)
	if entry == nil {
		return
	}
	release := entry.claimRelease
	entry.claimRelease = nil
	entry.claimedSID = ""
	unregisterVisibleChildPane(entry.composer, entry.pane)
	if entry.windowForPane != nil {
		if win := entry.windowForPane(entry.pane); win != nil {
			win.DisposePane(id)
		}
	}
	if release != nil {
		release()
	}
}

// ReleaseAll 释放全部子会话窗格的审批认领句柄并清空缓存（供面板关闭或宿主停用时调用）。
func (cp *ChildPane) ReleaseAll() {
	if cp == nil {
		return
	}
	type paneDisposeTarget struct {
		win *state.WindowScope
		id  string
	}
	var releases []func()
	var disposeTargets []paneDisposeTarget
	for id, entry := range cp.panes {
		if entry != nil {
			unregisterVisibleChildPane(entry.composer, entry.pane)
			if entry.windowForPane != nil {
				if win := entry.windowForPane(entry.pane); win != nil {
					disposeTargets = append(disposeTargets, paneDisposeTarget{win: win, id: id})
				}
			}
			if entry.claimRelease != nil {
				releases = append(releases, entry.claimRelease)
				entry.claimRelease = nil
				entry.claimedSID = ""
			}
		}
		delete(cp.panes, id)
	}
	for _, tgt := range disposeTargets {
		tgt.win.DisposePane(tgt.id)
	}
	for _, fn := range releases {
		fn()
	}
}

func (cp *ChildPane) syncClaim(a *state.App, entry *childPaneEntry, paneID string, opts ChildPaneOptions) {
	onClaim := opts.OnClaim
	if onClaim == nil && a != nil && a.RT != nil && a.RT.Collab != nil && a.RT.Collab.ApprovalClaims != nil {
		onClaim = a.RT.Collab.ApprovalClaims.Claim
	}
	wantClaim := opts.ClaimApprovals && opts.SessionID != "" && onClaim != nil

	curSID := entry.claimedSID
	curRelease := entry.claimRelease

	if !wantClaim {
		if curRelease == nil {
			return
		}
		if entry.claimedSID == curSID {
			entry.claimedSID = ""
			entry.claimRelease = nil
		}
		curRelease()
		return
	}

	if curSID == opts.SessionID && curRelease != nil {
		return
	}

	// 因为审批认领按引用计数判定归属，所以必须先认领新会话再释放旧句柄，避免切换瞬间归零闪烁。
	newRelease := onClaim(opts.SessionID, paneID)
	oldRelease := entry.claimRelease
	entry.claimedSID = opts.SessionID
	entry.claimRelease = newRelease
	if oldRelease != nil {
		oldRelease()
	}
}

// Build 以 pane.ModeChild 模式渲染子会话完整聊天区（含可选头部插槽、消息流、输入框上方插槽、拖放与富文本输入）。
func (cp *ChildPane) Build(a *state.App, opts ChildPaneOptions) {
	if cp == nil || a == nil {
		return
	}
	id := normalizeChildPaneID(opts.PaneID)
	entry := cp.ensureEntry(id)
	entry.composer = &a.Composer
	entry.windowForPane = a.WindowForPane
	chatPane := entry.pane
	chatPane.Mode = pane.ModeChild
	prevSID := chatPane.SessionID
	if prevSID != opts.SessionID {
		// 切换子会话前先落存旧会话草稿，再为新绑定会话回填已保存的草稿（如划选提问写入的引用草稿）。
		if prevSID != "" {
			a.SavePaneDraft(chatPane)
		}
		chatPane.SessionID = opts.SessionID
		if opts.SessionID != "" {
			comp := chatPane.EnsureComposer()
			hasLocal := comp.Input != "" || len(comp.Attachments) > 0 || len(comp.Quotes) > 0
			if prevSID != "" || (!hasLocal && a.HasSessionDraft(opts.SessionID)) {
				a.RestorePaneDraft(chatPane)
			}
		}
	} else {
		chatPane.SessionID = opts.SessionID
	}
	chatPane.Composer.PlaceholderOverride = opts.Placeholder
	chatPane.Child = pane.ChildHooks{
		SteerMode:          opts.SteerMode,
		ComposerDisabled:   opts.ComposerDisabled,
		ReadOnlyModelBadge: opts.ReadOnlyModelBadge,
		ModelBadgeTip:      opts.ModelBadgeTip,
		RenderFirstUserMsg: opts.RenderFirstUserMsg,
		RenderTurnFooter:   opts.RenderTurnFooter,
		FilterReplyText:    opts.FilterReplyText,
	}
	if opts.Width > 0 {
		chatPane.StageW = opts.Width
	}
	cp.syncClaim(a, entry, id, opts)

	r := theme.Reader()
	shellCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })
	rootAttrs := []s.Attr{s.Background(shellCol), s.Overflow(s.Clip)}
	// 因为停靠面板与弹出窗由外层容器掌宽，所以仅在显式定宽高时锁定尺寸，避免单帧滞后引发裁切或右侧空缝。
	if opts.Width > 0 && opts.Height > 0 {
		rootAttrs = append(rootAttrs, s.Width(opts.Width), s.NoShrink(true))
	} else {
		rootAttrs = append(rootAttrs, s.Grow(1), s.MinWidth(0), s.Width(s.Fill))
	}
	if opts.Height > 0 {
		rootAttrs = append(rootAttrs, s.Height(opts.Height), s.NoShrink(true))
	} else {
		rootAttrs = append(rootAttrs, s.Grow(1), s.MinHeight(0), s.Height(s.Fill))
	}
	root := ui.Column().Key("childchat-root-" + id).Style(rootAttrs...)
	if opts.Width <= 0 {
		root.DrawOver(func(_ *ui.Painter, rect ui.Rect) {
			if rect.W > 0 {
				chatPane.StageW = rect.W
			}
		})
	}

	canWrite := !opts.ReadOnly && !opts.ComposerDisabled
	entry.regGen++
	gen := entry.regGen
	compRef := &a.Composer
	if canWrite && !opts.Popout {
		a.RegisterVisibleChildPane(chatPane)
		// 因为重渲染会先建新节点再清理旧节点，所以按递增 regGen 守卫 OnCleanup 避免旧回调误删新注册项。
		ui.OnCleanup(func() {
			if entry.regGen == gen {
				unregisterVisibleChildPane(compRef, chatPane)
			}
		})
	} else {
		unregisterVisibleChildPane(compRef, chatPane)
	}

	root.Children(func() {
		if opts.HeaderSlot != nil {
			ui.Column().Key(chatPane.ScopedKey("childchat-header")).Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
				opts.HeaderSlot()
			})
		}

		// 默认读写模式且无额外空态或输入框上方插槽时直接委托 BuildChatPaneFor（完整复用拖放与 ModeChild 管线）。
		if canWrite && opts.EmptySlot == nil && opts.AboveComposerSlot == nil {
			ui.Row().Key(chatPane.ScopedKey("childchat-body")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
				BuildChatPaneFor(a, cp.host, chatPane)
			})
			return
		}

		cp.buildCustomChildPaneBody(a, chatPane, opts, canWrite, shellCol)
	})
}

func (cp *ChildPane) buildCustomChildPaneBody(
	a *state.App,
	chatPane *pane.ChatPane,
	opts ChildPaneOptions,
	canWrite bool,
	shellCol func() s.Color,
) {
	dragOver := ui.NewSignal(false)
	isModalOpen := func() bool {
		return cp.host != nil && cp.host.HasModalBackdropOpen != nil && cp.host.HasModalBackdropOpen()
	}
	paneEl := ui.Column().Key(chatPane.ScopedKey("childchat-pane")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(shellCol))
	chatPane.PaneHandle = paneEl
	paneEl.DrawOver(func(_ *ui.Painter, rect ui.Rect) { chatPane.PaneRect = rect })
	if canWrite {
		paneEl.OnFileDragOver(func(over bool) {
			dragOver.Set(over && !isModalOpen())
		}).OnFileDrop(func(files []string) {
			dragOver.Set(false)
			if isModalOpen() || len(files) == 0 {
				return
			}
			if cp.host != nil && cp.host.AttachFilePaths != nil {
				cp.host.AttachFilePaths(chatPane, files)
			}
		})
	}

	bodyMode := ui.NewMemo(func() int {
		_ = a.Signals.Watch(kit.DomainChat)
		sv := a.ViewForPane(chatPane)
		if sv != nil && !sv.Loading && len(sv.Messages) > 0 {
			return 2
		}
		if opts.EmptySlot != nil && (sv == nil || !sv.Loading) {
			return 1
		}
		return 0
	})
	paneEl.Children(func() {
		ui.DynamicOn(bodyMode.Get, func(mode int) {
			switch mode {
			case 2:
				if sv := a.ViewForPane(chatPane); sv != nil {
					BuildTranscriptFor(a, cp.host, sv, chatPane)
				}
			case 1:
				opts.EmptySlot()
			default:
				ui.Box().Key(chatPane.ScopedKey("transcript-wrap")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			}
		})
		if opts.AboveComposerSlot != nil {
			ui.Column().Key(chatPane.ScopedKey("above-composer-slot")).Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
				opts.AboveComposerSlot()
			})
		}
		if !opts.ReadOnly {
			var compHost *composer.Host
			if cp.host != nil {
				compHost = cp.host.Composer
			}
			composer.BuildComposerFor(a, compHost, chatPane)
		}
		ui.Show(dragOver, func() {
			BuildFileDropOverlay(chatPane.ScopedKey("chat-drop-overlay"))
		})
	})
}
