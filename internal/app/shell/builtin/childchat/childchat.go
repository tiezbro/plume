// Package childchat 提供面向子会话右侧面板（如 subagents 与 side-chat）的轻量原生聊天包装器。
// 本包直接复用 chat/transcript 与 chat/composer 的 pane.ModeChild 模式，零重复实现消息流与输入框渲染，
// 同时保持 panel 与 chat 垂直业务域的零横向依赖边界，严禁反向导入 plume/internal/app/shell。
package childchat

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	"plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/tokens/theme"
)

const defaultPaneID = "child-pane"

// Options 描述子会话聊天窗格的隔离标识、尺寸、只读/插话模式、可选插槽、输入框占位文案与审批认领钩子。
type Options struct {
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

type paneEntry struct {
	pane         *pane.ChatPane
	app          *state.App
	claimedSID   string
	claimRelease func()
	regGen       uint64
}

// Host 是子会话聊天窗格所需的宿主依赖，直接复用 transcript.Host 契约以避免插件层直引 chat/*。
type Host = transcript.Host

// ComposerHost 复用 composer.Host 契约，便于子会话单测构造轻量宿主。
type ComposerHost = composer.Host

// ChildPane 管理按 PaneID 隔离的子会话 *pane.ChatPane 实例与审批认领生命周期（主线程 UI 独占，零锁）。
// 零值可直接使用，适合由面板标签页或内置插件持有并在关闭/停用时调用 Release/ReleaseAll 回收。
type ChildPane struct {
	host  *Host
	panes map[string]*paneEntry
}

// New 创建新的子会话聊天窗格包装器。
func New(h *Host) *ChildPane {
	return &ChildPane{
		host:  h,
		panes: map[string]*paneEntry{},
	}
}

func normalizePaneID(id string) string {
	if id == "" {
		return defaultPaneID
	}
	return id
}

func (cp *ChildPane) ensureEntry(paneID string) *paneEntry {
	id := normalizePaneID(paneID)
	if cp.panes == nil {
		cp.panes = map[string]*paneEntry{}
	}
	entry, ok := cp.panes[id]
	if !ok || entry == nil {
		entry = &paneEntry{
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
	id := normalizePaneID(paneID)
	if entry := cp.panes[id]; entry != nil {
		return entry.pane
	}
	return nil
}

// BuildMarkdown 复用主会话当前主题渲染静态只读 Markdown 正文（供子智能体任务简报与最终报告卡片使用）。
func BuildMarkdown(a *state.App, key, text string) {
	transcript.BuildStaticMarkdown(a, key, text)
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

func unregisterVisibleChildPane(a *state.App, target *pane.ChatPane) {
	if a == nil || target == nil {
		return
	}
	a.Composer.VisibleChildPanes = slices.DeleteFunc(a.Composer.VisibleChildPanes, func(existing *pane.ChatPane) bool {
		return existing == target || (target.ID != "" && existing != nil && existing.ID == target.ID)
	})
}

// Release 释放指定 PaneID 的审批认领句柄并移除其缓存的 ChatPane 状态。
func (cp *ChildPane) Release(paneID string) {
	if cp == nil {
		return
	}
	id := normalizePaneID(paneID)
	entry := cp.panes[id]
	delete(cp.panes, id)
	var release func()
	var appRef *state.App
	if entry != nil {
		release = entry.claimRelease
		appRef = entry.app
		entry.claimRelease = nil
		entry.claimedSID = ""
	}
	if appRef != nil {
		var p *pane.ChatPane
		if entry != nil {
			p = entry.pane
			unregisterVisibleChildPane(appRef, p)
		}
		if win := appRef.WindowForPane(p); win != nil {
			win.DisposePane(id)
		}
	}
	if release != nil {
		release()
	}
}

// ReleaseAll 释放全部子会话窗格的审批认领句柄并清空缓存（供插件 Deactivate 调用）。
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
			if entry.app != nil {
				unregisterVisibleChildPane(entry.app, entry.pane)
				if win := entry.app.WindowForPane(entry.pane); win != nil {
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

func (cp *ChildPane) syncClaim(a *state.App, entry *paneEntry, paneID string, opts Options) {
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

	// 先认领新会话再释放旧句柄，避免审批认领引用计数在切换会话瞬间归零闪烁。
	newRelease := onClaim(opts.SessionID, paneID)
	oldRelease := entry.claimRelease
	entry.claimedSID = opts.SessionID
	entry.claimRelease = newRelease
	if oldRelease != nil {
		oldRelease()
	}
}

// Build 以 pane.ModeChild 模式渲染子会话完整聊天区（含可选头部插槽、消息流、输入框上方插槽与富文本输入）。
func (cp *ChildPane) Build(a *state.App, opts Options) {
	if cp == nil || a == nil {
		return
	}
	id := normalizePaneID(opts.PaneID)
	entry := cp.ensureEntry(id)
	entry.app = a
	chatPane := entry.pane
	chatPane.Mode = pane.ModeChild
	chatPane.SessionID = opts.SessionID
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
	// 仅在显式定宽高（独立定框测试）时锁定宽度；停靠面板与弹出窗由外层容器掌宽，避免单帧滞后引发右溢裁切或右侧空缝。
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
		root.DrawOver(func(_ *ui.Painter, r ui.Rect) {
			if r.W > 0 {
				chatPane.StageW = r.W
			}
		})
	}

	canWrite := !opts.ReadOnly && !opts.ComposerDisabled
	entry.regGen++
	gen := entry.regGen
	if canWrite && !opts.Popout {
		a.RegisterVisibleChildPane(chatPane)
		ui.OnCleanup(func() {
			if entry.regGen == gen {
				unregisterVisibleChildPane(a, chatPane)
			}
		})
	} else {
		unregisterVisibleChildPane(a, chatPane)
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
				transcript.BuildChatPaneFor(a, cp.host, chatPane)
			})
			return
		}

		dragOver := ui.NewSignal(false)
		isModalOpen := func() bool {
			return cp.host != nil && cp.host.HasModalBackdropOpen != nil && cp.host.HasModalBackdropOpen()
		}
		paneEl := ui.Column().Key(chatPane.ScopedKey("childchat-pane")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(shellCol))
		chatPane.PaneHandle = paneEl
		paneEl.DrawOver(func(_ *ui.Painter, r ui.Rect) { chatPane.PaneRect = r })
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
						transcript.BuildTranscriptFor(a, cp.host, sv, chatPane)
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
				transcript.BuildFileDropOverlay(chatPane.ScopedKey("chat-drop-overlay"))
			})
		})
	})
}
