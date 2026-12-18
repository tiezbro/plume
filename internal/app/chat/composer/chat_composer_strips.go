// chat_composer_strips.go 渲染输入框上方的引用条、附件条、上下文环形指示器与连接引导按钮（排队条拆至 composer_queue_strip.go）。
package composer

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/richinput"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildComposerInlineChipsFor(draft *pane.ComposerDraftState, m locales.Messages) []richinput.InlineChip {
	attChips, quoteChips := a.buildInlineAttachmentChipsFor(draft, m), draft.InlineQuoteChips(icons.QuoteOpen)
	if len(quoteChips) == 0 {
		return attChips
	}
	if len(attChips) == 0 {
		return quoteChips
	}
	return append(append(make([]richinput.InlineChip, 0, len(attChips)+len(quoteChips)), attChips...), quoteChips...)
}
func (a *view) materializePendingQuotesFor(pc paneComposer, cardW float32) bool {
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	if !pc.draft.MaterializePendingQuotes(icons.QuoteOpen, availW, fontSize, lineH) {
		return false
	}
	a.syncDraftCrossWindow(pc)
	return true
}
func (a *view) clearPaneAnchor(cp *pane.ChatPane) {
	win := a.app.WindowForPane(cp)
	if win == nil {
		return
	}
	if cp == nil || win.AnchorPaneID == cp.ID {
		win.ClearAnchorPane()
	}
	win.SyncAnyPanePopoverSignal()
}

func (a *view) reconcileQuotesFromEditorFor(pc paneComposer) {
	changed, closedPreview := pc.draft.ReconcileQuotesFromEditor()
	if closedPreview {
		a.clearPaneAnchor(pc.cp)
	}
	if changed {
		a.syncDraftCrossWindow(pc)
	}
}
func (a *view) pruneRemovedQuoteChipsFor(pc paneComposer, cardW float32, m locales.Messages) bool {
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	if !pc.draft.PruneRemovedQuoteChips(a.buildComposerInlineChipsFor(pc.draft, m), availW, fontSize, lineH) {
		return false
	}
	a.syncDraftCrossWindow(pc)
	return true
}

func (a *view) toggleQuotePreviewFor(pc paneComposer, quoteID string, rect ui.Rect) {
	if quoteID == "" {
		return
	}
	win := a.app.WindowForPane(pc.cp)
	ps := win.EnsurePane(pc.cp)
	if pc.draft.QuotePreviewID == quoteID {
		pc.draft.QuotePreviewID, pc.draft.QuoteChips.AnchorRect = "", ui.Rect{}
		pc.draft.QuoteChips.Version++
		a.clearPaneAnchor(pc.cp)
		a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		return
	}
	ps.CloseTransientPopovers()
	pc.draft.QuotePreviewID, pc.draft.QuoteChips.AnchorRect = quoteID, rect
	pc.draft.QuoteChips.Version++
	win.SetAnchorPane(pc.cp)
	win.SyncAnyPanePopoverSignal()
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) removeQuoteChipFor(locale string, pc paneComposer, cardW float32, quoteID string) {
	if quoteID == "" {
		return
	}
	draft := pc.draft
	if q, ok := draft.FindQuoteByID(quoteID); ok {
		draft.StashDetachedQuote(q)
	}
	if pc.cp != nil && pc.cp.IsPrimary() && !a.app.Composer.Panes.IsSplit() && a.host.RemoveQuote != nil {
		if draft.QuotePreviewID == quoteID {
			a.clearPaneAnchor(pc.cp)
		}
		a.host.RemoveQuote(quoteID)
	} else if _, closedPreview := draft.RemoveQuoteByID(quoteID); closedPreview {
		a.clearPaneAnchor(pc.cp)
	}
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	draft.ComposerField.SyncChipsInDoc(a.buildComposerInlineChipsFor(draft, locales.In(locale)), true, availW, fontSize, lineH, &draft.Input)
	draft.SyncInsertedChips()
	draft.QuoteChips.Version++
	a.syncDraftCrossWindow(pc)
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) buildQuoteChipContextMenuFor(pc paneComposer, cardW float32, q state.DraftQuote, menu *ui.Menu) {
	c := ui.Current()
	loc := ui.Untrack(c.Locale)
	m := locales.In(loc)
	menu.Item(m.QuotePopoverLabel()).OnClick(func() { a.toggleQuotePreviewFor(pc, q.Id, pc.draft.ComposerField.ChipRect(pane.QuoteChipID(q.Id))) })
	menu.Item(m.CommonCopy()).OnClick(func() {
		c.WriteClipboard(q.Text)
		a.app.PushToast(ui.Toast{Title: m.GalleryCopied(), Type: "success"})
	})
	menu.Separator()
	menu.Item(m.ChatRemoveQuote()).Danger().OnClick(func() { a.removeQuoteChipFor(loc, pc, cardW, q.Id) })
}

func (a *view) buildAttachmentStripFor(pc paneComposer, cardW func() float32) {
	c, pal := ui.Current(), theme.Reader()
	readRed, readMsgs := a.reducedReader(pal), func() locales.Messages { return locales.In(c.Locale()) }
	inkFaintCol, inkMutedCol := palFaint(pal), palMuted(pal)
	// 按 AttachmentChips.Version + ui.For 按 att.Id 挂载，打字与流式吐 token 期间零重建、不重播弹出动画。
	imgIDsMemo := ui.NewMemoFunc(func() []string {
		a.watchDomains(kit.DomainComposer)
		_ = pc.draft.AttachmentChips.Version
		var ids []string
		for _, item := range pc.draft.Attachments {
			if item.IsImage {
				ids = append(ids, item.Id)
			}
		}
		return ids
	}, slices.Equal)
	type attThumbSnap struct {
		name, mediaPath string
		loading         bool
	}
	type thumbKey struct {
		loading, imgLoad bool
		bmp              *ui.Bitmap
	}
	layout.NativeScrollHorizontal(
		pc.scoped("composer-attachments-scroll"),
		pc.draft.AttachmentChips.EnsureStripScroll(),
		layout.NativeScrollHorizontalOptions{},
		func(sc ui.Element) { sc.Style(s.Width(s.Fill)) },
		func() {
			ui.Row().Key(pc.scoped("composer-attachments")).Style(s.Padding(10, 16, 0, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.For(imgIDsMemo, func(id string) string { return id }, func(attID string) {
					attMemo := ui.NewMemo(func() attThumbSnap {
						a.watchDomains(kit.DomainComposer)
						if att, ok := findAttachmentByID(pc.draft.Attachments, attID); ok {
							return attThumbSnap{att.Name, att.MediaPath, att.Loading}
						}
						return attThumbSnap{}
					})
					wrapHovered := ui.NewSignal(false)
					ui.Box().Key(pc.scoped("att-wrap-"+attID)).Style(s.NoShrink(true), theme.MotionAttr(motion.TagPopSpec())).OnHover(wrapHovered.Set).Children(func() {
						tile := primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key: pc.scoped("att-tile-" + attID), Tone: primitive.ToneBare,
							Radius: primitive.RadiusBtn, Width: 56, Height: 56, Justify: s.Center,
							Label: func() string { return readMsgs().ChatPreviewImageLabel(attMemo.Get().name) },
							Tooltip: func() string {
								return attMemo.Get().name + "\n" + kit.AttachmentKindLabel(readMsgs(), kit.AttachmentKindImage)
							},
							ExtraStyle: []s.Attr{
								s.BorderWidth(1), s.Overflow(s.Clip), theme.HoverOf(pal),
								theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
									return s.Of(s.BorderColor(cur.Line), s.Background(cur.Card), s.Hover(s.BorderColor(cur.LineFloat), s.Opacity(0.92)))
								}),
							},
							OnClick: func() {
								if att, ok := findAttachmentByID(pc.draft.Attachments, attID); ok && !att.Loading && att.MediaPath != "" {
									a.previewImageAttachmentFor(pc.cp.ID, pc.draft.Attachments, att)
								}
							},
							Children: func(_ primitive.InteractiveState) {
								thumbMemo := ui.NewMemo(func() thumbKey {
									_ = a.app.Composer.MediaBitmaps.EnsureVersion().Get()
									sn := attMemo.Get()
									if sn.loading {
										return thumbKey{loading: true}
									}
									var bmp *ui.Bitmap
									var imgLoad bool
									if a.host.MediaThumbBitmapState != nil && sn.mediaPath != "" {
										bmp, imgLoad = a.host.MediaThumbBitmapState(sn.mediaPath, state.MediaThumbSmallMax)
									}
									return thumbKey{imgLoad: imgLoad, bmp: bmp}
								})
								ui.DynamicOn(thumbMemo.Get, func(tk thumbKey) {
									switch {
									case tk.loading:
										anim.DrawStatusSpinner(15, inkFaintCol, ui.Untrack(readRed))
									case tk.bmp != nil:
										ui.Image(tk.bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
									case tk.imgLoad:
										ui.Icon(icons.Image).Style(s.Width(16), s.Height(16), s.TextColor(inkFaintCol))
									default:
										ui.Icon(icons.Image).Style(s.Width(16), s.Height(16), s.TextColor(inkMutedCol))
									}
								})
							},
						})
						tile.ContextMenu(func(menu *ui.Menu) {
							if att, ok := findAttachmentByID(pc.draft.Attachments, attID); ok {
								a.buildAttachmentContextMenuFor(pc, cardW(), att, menu)
							}
						})
						rmAlpha := anim.AnimateToOrJump(func() float32 { return anim.FadeRevealOpacity(wrapHovered.Get()) }, anim.HoverFadeAnimation(), readRed)
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key: pc.scoped("att-rm-" + attID), Tone: primitive.ToneBare,
							Width: 18, Height: 18, CustomRadius: 9, Justify: s.Center,
							Label:   func() string { return readMsgs().ChatRemoveAttachmentLabel(attMemo.Get().name) },
							Tooltip: func() string { return readMsgs().ChatRemoveAttachmentTooltip(attMemo.Get().name) },
							ExtraStyle: []s.Attr{
								s.Position(s.Absolute), s.Top(s.Offset(-6)), s.Right(s.Offset(-6)), s.BorderWidth(1), ui.LiveOpacity(rmAlpha),
								theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
									return s.Of(s.Background(cur.Float), s.BorderColor(cur.Line), s.Hover(s.Background(cur.CardHover)))
								}),
							},
							OnClick: func() { a.detachAttachmentFor(ui.Untrack(c.Locale), pc, cardW(), attID) },
							Children: func(st primitive.InteractiveState) {
								ui.Icon(icons.Close).Style(s.Width(10), s.Height(10), s.TextColor(func() s.Color {
									cur := pal.Get()
									if st.Hovered() {
										return cur.Ink
									}
									return cur.InkMuted
								}))
							},
						})
					})
				})
			})
		})
}

func pendingAsSentAttachment(att state.PendingAttachment) kit.SentAttachment {
	return kit.SentAttachment{
		Key: att.Id, Name: att.Name, Label: att.Label, Kind: resolveAttachmentKind(att),
		Path: strings.TrimSpace(att.SourcePath), MediaPath: strings.TrimSpace(att.MediaPath),
		IsImage: att.IsImage, IsFolder: att.IsFolder || att.Kind == kit.AttachmentKindFolder, Bodiless: att.Bodiless,
	}
}

func (a *view) openAttachmentTargetFor(pc paneComposer, att state.PendingAttachment) {
	a.openSentAttachmentTargetFor(pc.sid(), pendingAsSentAttachment(att), func() { a.previewImageAttachmentFor(pc.cp.ID, pc.draft.Attachments, att) })
}
func (a *view) openSentAttachmentTargetFor(sid string, target kit.SentAttachment, onPreviewImage func()) {
	c := ui.Current()
	m := locales.In(ui.Untrack(c.Locale))
	if target.IsFolder && target.Path != "" {
		if !a.checkSentPathExists(m, target.Label, target.Name, target.Path) {
			return
		}
		a.app.OpenLocalPath(target.Path)
		return
	}
	if target.IsImage {
		if onPreviewImage != nil {
			onPreviewImage()
		}
		return
	}
	if target.Path == "" || !a.checkSentPathExists(m, target.Label, target.Name, target.Path) {
		return
	}
	if c.Modifiers()&(ui.Cmd|ui.Ctrl) == 0 && (a.isPathInWorkspaceFor(sid, target.Path) || kit.IsPreviewVideoExt(filepath.Ext(target.Path))) && a.host.OpenFilePreview != nil {
		a.host.OpenFilePreview(target.Path)
		return
	}
	mygo.Shell.ShowItemInFolder(target.Path)
}
func (a *view) buildAttachmentContextMenuFor(pc paneComposer, cardW float32, att state.PendingAttachment, menu *ui.Menu) {
	loc := ui.Untrack(ui.Current().Locale)
	a.buildSentAttachmentContextMenu(
		pendingAsSentAttachment(att),
		func() { a.previewImageAttachmentFor(pc.cp.ID, pc.draft.Attachments, att) },
		func() { a.detachAttachmentFor(loc, pc, cardW, att.Id) },
		menu,
	)
}
func (a *view) buildSentAttachmentContextMenu(target kit.SentAttachment, onPreviewImage, onRemove func(), menu *ui.Menu) {
	c := ui.Current()
	m := locales.In(ui.Untrack(c.Locale))
	onDisk, canCopyImg := strings.TrimSpace(target.Path) != "", target.IsImage && strings.TrimSpace(target.MediaPath) != ""
	canPreviewVideo := !target.IsImage && !target.IsFolder && onDisk && kit.IsPreviewVideoExt(filepath.Ext(target.Path)) && a.host.OpenFilePreview != nil
	canPreview, canCopy := (target.IsImage && onPreviewImage != nil) || canPreviewVideo, canCopyImg || onDisk
	copyPath := func() {
		c.WriteClipboard(target.Path)
		a.app.PushToast(ui.Toast{Title: ui.Untrack(locales.MdContextCopiedPathToast), Type: "success"})
	}
	copyPrimary := func() {
		if canCopyImg {
			if a.host.CopyImageToClipboard != nil {
				if err := a.host.CopyImageToClipboard(target.MediaPath); err != nil {
					a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
					return
				}
				a.app.PushToast(ui.Toast{Title: ui.Untrack(locales.ChatAttachmentImageCopiedToast), Type: "success"})
			}
			return
		}
		if onDisk {
			copyPath()
		}
	}
	hasTop := false
	if canPreview {
		hasTop = true
		onPreview := onPreviewImage
		if canPreviewVideo {
			onPreview = func() { a.openVideoPreview(m, target) }
		}
		menu.Item(ui.Untrack(locales.ChatAttachmentMenuPreview)).OnClick(onPreview)
	}
	if onDisk {
		hasTop = true
		menu.Item(ui.Untrack(locales.ChatAttachmentMenuOpen)).OnClick(func() { a.openSentAttachmentExternal(m, target) })
		menu.Item(kit.PreferredEditorRevealLabel(m)).OnClick(func() {
			if a.checkSentPathExists(m, target.Label, target.Name, target.Path) {
				mygo.Shell.ShowItemInFolder(target.Path)
			}
		})
	}
	if canCopy {
		if hasTop {
			menu.Separator()
		}
		copyLabel := ui.Untrack(locales.SettingsModelsCopyPath)
		if canCopyImg {
			copyLabel = ui.Untrack(locales.ChatAttachmentMenuCopyImage)
		}
		menu.Item(copyLabel).OnClick(copyPrimary)
		if canCopyImg && onDisk {
			menu.Item(ui.Untrack(locales.SettingsModelsCopyPath)).OnClick(copyPath)
		}
	}
	if onRemove != nil {
		if hasTop || canCopy {
			menu.Separator()
		}
		if canCopy {
			menu.Item(ui.Untrack(locales.ChatAttachmentMenuCut)).OnClick(func() {
				copyPrimary()
				onRemove()
			})
		}
		menu.Item(ui.Untrack(locales.CommonRemove)).Danger().OnClick(onRemove)
	}
}
func (a *view) buildConnectMagpieButtonFor(pc paneComposer) {
	pal, readLabel := theme.Reader(), locales.ChatConnectMagpie
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: pc.scoped("connect-magpie"), Label: readLabel, Tone: primitive.ToneGhost,
		Radius: primitive.RadiusBtn, Height: 28, Padding: s.Padding(0, 8), Gap: 5,
		ExtraStyle: []s.Attr{s.Shrink(1), s.MinWidth(0)},
		OnClick: func() {
			if a.app.Gateway.Connected && a.host.SelectSettingsProvider != nil {
				a.host.SelectSettingsProvider(state.MagpieVirtualProviderID)
			}
			a.app.OpenSettings(state.SecModels)
			if pc.cp.IsPopout() {
				if rt := a.app.RT; rt != nil && rt.HasDispatch() {
					rt.Dispatch(func() {})
				}
				if a.app.Host.FocusMainWindow != nil {
					a.app.Host.FocusMainWindow()
				}
			}
		},
		Children: func(st primitive.InteractiveState) {
			fgFn := func() s.Color {
				cur := pal.Get()
				if st.Hovered() {
					return cur.Ink
				}
				return cur.InkMuted
			}
			ui.Icon(icons.Layers).Style(s.Width(13), s.Height(13), s.TextColor(fgFn), s.NoShrink(true))
			ui.Text(readLabel).Style(s.FontSize(theme.FontControl), s.TextColor(fgFn), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
		},
	})
}
func (a *view) applyPendingDraftAndQuotes(loc string, pc paneComposer, cardW float32, isPopout, userTyped bool, chips []richinput.InlineChip, syncCross func()) {
	doCrossSync := func() {
		if syncCross != nil {
			syncCross()
			return
		}
		a.syncDraftCrossWindow(pc)
	}
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	if pc.draft.PendingDraft != "" || pc.draft.PendingDraftSet {
		appliedDraft, fromPeer := pc.draft.PendingDraft, pc.draft.PendingDraftFromPopout
		if isPopout {
			fromPeer = pc.draft.PendingDraftFromMain
		}
		pc.draft.PendingDraft = ""
		pc.draft.PendingDraftSet = false
		pc.draft.PendingDraftFromPopout = false
		pc.draft.PendingDraftFromMain = false
		if fromPeer && userTyped {
			doCrossSync()
		} else {
			pc.draft.ComposerField.ReplaceMarkdownWithChips(appliedDraft, &pc.draft.Input, chips, availW, fontSize, lineH)
			syncInsertedChipSetFor(pc.draft)
			if !fromPeer {
				doCrossSync()
			}
		}
	} else if userTyped {
		doCrossSync()
	}
	_ = a.materializePendingQuotesFor(pc, cardW) || (!userTyped && a.pruneRemovedQuoteChipsFor(pc, cardW, locales.In(loc)))
	if pc.ac.PendingCursor >= 0 {
		pc.draft.ComposerField.SetCaret(pc.ac.PendingCursor)
		pc.ac.PendingCursor = -1
	} else if pc.draft.PendingFocusEnd {
		pc.draft.ComposerField.SetCaretEnd()
		pc.draft.PendingFocusEnd = false
	}
}
func (a *view) openVideoPreview(m locales.Messages, target kit.SentAttachment) {
	if a.checkSentPathExists(m, target.Label, target.Name, target.Path) {
		a.host.OpenFilePreview(target.Path)
	}
}
func (a *view) openSentAttachmentExternal(m locales.Messages, target kit.SentAttachment) {
	if !a.checkSentPathExists(m, target.Label, target.Name, target.Path) {
		return
	}
	if pref := strings.TrimSpace(a.app.Prefs.PreferredEditor); !target.IsFolder && pref != "" && pref != kit.PreferredEditorReveal {
		if ed, ok := kit.PreferredEditorFor(pref); ok {
			if err := kit.OpenPathInEditor(ed, target.Path, 0); err != nil {
				a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
			return
		}
	}
	a.app.OpenLocalPath(target.Path)
}

const bgQueueDeliveredHeader = "[Background delivery — automated notification from a finished background task or subagent, not a direct user message.]"

// IsHumanQueueItem 判断排队项是否为面向用户展示与操作的人类手动排队消息：
// 严格排除后台任务、子会话、插件代管、结构化回报与原始内部协议 XML，杜绝其进入人类「排队消息」卡片。
func IsHumanQueueItem(it session.QueueItem) bool {
	orig := strings.ToLower(strings.TrimSpace(it.Origin))
	if orig != "" && orig != "user" {
		return false
	}
	if it.Delivery != nil || strings.TrimSpace(it.ChildID) != "" || strings.TrimSpace(it.FromPlugin) != "" {
		return false
	}
	trimmed := strings.TrimSpace(it.Text)
	if strings.HasPrefix(trimmed, "<background_job ") ||
		strings.HasPrefix(trimmed, "<background_monitor ") ||
		strings.HasPrefix(trimmed, "<scheduled_wakeup ") ||
		strings.HasPrefix(trimmed, bgQueueDeliveredHeader) {
		return false
	}
	return true
}

func hasHumanQueueItems(items []session.QueueItem) bool {
	return slices.ContainsFunc(items, IsHumanQueueItem)
}

func humanQueueItems(items []session.QueueItem) []session.QueueItem {
	var out []session.QueueItem
	for _, it := range items {
		if IsHumanQueueItem(it) {
			out = append(out, it)
		}
	}
	return out
}

func humanQueueIDs(items []session.QueueItem) []string {
	var ids []string
	for _, it := range items {
		if IsHumanQueueItem(it) {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

func countSteeredQueueItems(items []session.QueueItem) (n int) {
	for _, it := range items {
		if it.Steered {
			n++
		}
	}
	return n
}

func queueHasDragTarget(view *state.SessionView) bool {
	return slices.ContainsFunc(view.Queue, func(it session.QueueItem) bool {
		return IsHumanQueueItem(it) && it.ID == view.QueueDragID && !it.Steered
	})
}

func resolveHumanMoveDelta(items []session.QueueItem, fromHumanIdx, toHumanIdx int) int {
	if fromHumanIdx == toHumanIdx || fromHumanIdx < 0 || toHumanIdx < 0 {
		return 0
	}
	rawIndices := make([]int, 0, len(items))
	for i, it := range items {
		if IsHumanQueueItem(it) {
			rawIndices = append(rawIndices, i)
		}
	}
	if fromHumanIdx >= len(rawIndices) || toHumanIdx >= len(rawIndices) {
		return toHumanIdx - fromHumanIdx
	}
	return rawIndices[toHumanIdx] - rawIndices[fromHumanIdx]
}

// buildSessionQueueSlotFor 为单一会话提供受控排队条入退场宿主：
// 同一会话内队列排空时平滑折叠淡出，切换会话时由外层会话键或 sessionSwitched 单帧卸载，严禁 flagExiting 跨会话残影。
func (a *view) buildSessionQueueSlotFor(sv *state.SessionView, pc paneComposer) {
	pal := theme.Reader()
	readRed := a.reducedReader(pal)
	// 按 *state.SessionView 指针判定是否仍在同一会话，兼容空白草稿首条消息发送后 Draft→Views[newID] 原地晋升。
	sessionSwitched := func() bool { return a.app.ViewForPane(pc.cp) != sv }
	hasQueueMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainChat, kit.DomainComposer)
		return !sessionSwitched() && hasHumanQueueItems(sv.Queue)
	})
	exitSpec := ui.Animation{Duration: motion.CollapseSpec().Transition.ExitDuration, Ease: motion.EaseIn, NonMotion: true}
	initVis := float32(0)
	if ui.Untrack(hasQueueMemo.Get) {
		initVis = 1
	}
	exitProg := ui.NewAnimated(initVis, exitSpec)
	firstVis := true
	ui.Watch(hasQueueMemo.Get, func(nowVis, _ bool) {
		if firstVis {
			firstVis = false
			return
		}
		if nowVis {
			exitProg.Jump(1)
			return
		}
		if sessionSwitched() || ui.Untrack(readRed) {
			exitProg.Jump(0)
			return
		}
		exitProg.Animate(0, exitSpec)
	})
	mountedMemo := ui.NewMemo(func() bool {
		a.watchDomains(kit.DomainChat)
		return !sessionSwitched() && (hasQueueMemo.Get() || exitProg.Get() > 0.005)
	})
	ui.Show(mountedMemo, func() {
		clip := ui.Box().Key(pc.scoped("queue-slot")).Style(s.Width(s.Fill), s.Shrink(0))
		var innerSize ui.Reader[ui.Size]
		clip.Children(func() {
			inner := ui.Box().Key(pc.scoped("queue-slot-inner")).Style(
				s.Width(s.Fill), s.Shrink(0),
				s.When(func() bool { return exitProg.Get() < 0.998 },
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
				),
			).IgnoreInput(func() bool { return !hasQueueMemo.Get() })
			innerSize = inner.Size()
			inner.Children(func() {
				a.buildQueueStripFor(sv, pc)
			})
		})
		clip.Style(s.Dynamic(func() s.Attr {
			g := exitProg.Get()
			if g >= 0.998 {
				return s.Attr{}
			}
			return s.Of(
				s.Overflow(s.ClipY),
				s.Height(max(float32(0), g*innerSize.Get().Height)),
				s.Opacity(min(float32(1), g*1.25)),
			)
		}))
	})
}

func (a *view) hasDockedPlanForPane(cp *pane.ChatPane, sv *state.SessionView) bool {
	win := a.app.CurrentWindow()
	prev := win.RenderPane
	win.RenderPane = cp
	// 新建草稿落盘后 sv.UiKey() 仍保留 draft-0x...，优先按 sv.Id 对齐 UnifiedPlanManager。
	ok := cards.HasDockedComposerPlan(a.app, sv, cmp.Or(strings.TrimSpace(sv.Id), sv.UiKey()))
	win.RenderPane = prev
	return ok
}

func (a *view) composerAuxFlags(
	pc paneComposer,
	centered, isChild bool,
	currentView func() *state.SessionView,
	suppressTodo func() bool,
) (handedOff, planOrTodo, queue bool) {
	a.watchDomains(kit.DomainChat, kit.DomainLayout, kit.DomainOverlays, kit.DomainSettings, kit.DomainSidebar)
	sv := currentView()
	if sv == nil {
		return false, false, false
	}
	queue = hasHumanQueueItems(sv.Queue)
	if centered {
		return false, false, queue
	}
	rightBusy, planKey := false, cmp.Or(strings.TrimSpace(sv.Id), sv.UiKey())
	if !isChild {
		handedOff = cards.HasHandedOffStripForSession(a.app, pc.sid())
		if envSt := a.app.EnvCardStateFor(pc.cp); envSt != nil {
			_ = envSt.Version()
			rightBusy = envSt.IsRightPlanDocked() || envSt.IsRightPlanAlive()
		}
		a.app.AgentRuntime.Workflow.EnsureInit()
		_ = a.app.AgentRuntime.Workflow.Plans.SessionSignal(planKey).Get()
		if !rightBusy && (suppressTodo == nil || !suppressTodo()) {
			planOrTodo = a.hasDockedPlanForPane(pc.cp, sv)
		}
	}
	if !planOrTodo && !rightBusy && !a.app.Prefs.TodoInTranscript() && (suppressTodo == nil || !suppressTodo()) {
		planOrTodo = cards.HasOpenSessionTodos(a.app, sv)
	}
	return handedOff, planOrTodo, queue
}
