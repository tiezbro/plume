// chat_selection_quote.go 管理正文划词选区监听状态、多窗格 PaneRect 命中与悬浮“引用选中内容”及插件扩展气泡弹层。
package transcript

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/engines/nativeui"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type selQuoteVisKey struct {
	hasAnchor, dismissed, keyboardPending, pressing bool
	ax, ay, ah                                      float32
	readyNano                                       int64
}

func selQuoteStateKey(q *state.SelectionQuoteState) (selQuoteVisKey, bool) {
	active := q.HasAnchor || q.KeyboardPending || q.Pressing || q.ClickingCard
	return selQuoteVisKey{
		q.HasAnchor, q.Dismissed, q.KeyboardPending, q.Pressing,
		q.AnchorLocalX, q.AnchorTopDocY, q.AnchorSpanH, q.ReadyAt.UnixNano(),
	}, active
}

func observeSelQuote(q *state.SelectionQuoteState, ev ui.InputEvent, now time.Time, scrollY, lineH float32) bool {
	before, wasActive := selQuoteStateKey(q)
	q.ObserveRootInput(ev, now, scrollY, lineH)
	after, nowActive := selQuoteStateKey(q)
	return (wasActive || nowActive) && before != after
}

func (a *view) observeSelectionQuoteRootInput(ev ui.InputEvent) {
	now, lineH := ui.Current().Now(), a.prefs.FontSizeValue()*1.6
	seen, hitPane := map[*state.SessionView]bool{}, a.paneAtPoint(ev.X, ev.Y)
	for _, cp := range a.visiblePanes() {
		sv := a.viewForPane(cp)
		if sv == nil || seen[sv] || (ev.Kind == ui.InputPointerUp && !sv.SelQuote.Pressing && hitPane != nil && hitPane != cp) {
			continue
		}
		seen[sv] = true
		if observeSelQuote(&sv.SelQuote, ev, now, kit.ScrollY(sv.ScrollState), lineH) {
			sv.SelQuote.Bump()
		}
	}
	if sv := a.currentView(); sv != nil && !seen[sv] {
		if observeSelQuote(&sv.SelQuote, ev, now, kit.ScrollY(sv.ScrollState), lineH) {
			sv.SelQuote.Bump()
		}
	}
}

func (a *view) observeSelectionQuotePopoutInput(sw *state.SessionPopoutWindow, ev ui.InputEvent) {
	if sw != nil && observeSelQuote(&sw.Viewport.SelQuote, ev, ui.Current().Now(), kit.ScrollY(sw.Viewport.ScrollState), a.prefs.FontSizeValue()*1.6) {
		sw.Viewport.SelQuote.Bump()
	}
}

type selQuoteGeom struct {
	visible               bool
	readyAt               time.Time
	side                  ui.Side
	placement             overlay.PopoverPlacement
	anchorWinX, top, h    float32
	quote, from, pluginID string
}

func (a *view) pluginSelectionActions(
	cp *pane.ChatPane,
	view *state.SessionView,
	quote, from string,
	msgs locales.Messages,
) []stateplugins.SelectionActionItem {
	if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil {
		return nil
	}
	return a.rt.Ext.Plugins.SelectionActions(stateplugins.SelectionActionReq{
		PaneID:       paneID(cp),
		SessionID:    paneSessionID(cp, view),
		SelectedText: quote,
		FromLabel:    from,
		IsChild:      cp != nil && cp.IsChild(),
	}, msgs)
}

// buildSelectionQuotePopoverFor 保留静态快照入口以兼容测试直接调用。
func (a *view) buildSelectionQuotePopoverFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	listEl ui.Element,
	listRect, focusedRowRect ui.Rect,
	selectedQuote, selectedFrom string,
	_ time.Time,
) {
	a.buildSelectionQuoteHostCore(
		view,
		cp,
		listEl,
		func() ui.Rect { return listRect },
		func() ui.Rect { return focusedRowRect },
		func() string { return selectedQuote },
		func() string { return selectedFrom },
		func() float32 { return kit.ScrollY(a.transcriptViewportFor(cp, view).ScrollState) },
		nil,
		theme.Reader(),
	)
}

// buildSelectionQuoteHostFor 常驻挂载选区浮条宿主：仅在可见性/上下翻转/插件项变更时重挂，滚动期间 s.Left/s.Top 响应式跟随零重建。
func (a *view) buildSelectionQuoteHostFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	selectHost ui.Element,
	listEl *ui.ListElement[state.TranscriptItem, string],
	scrollSt *ui.ScrollState,
	focusedRowRect *ui.Signal[ui.Rect],
	focusedFrom *ui.Signal[string],
	quoteTick *ui.Signal[uint64],
	chipCopyMap map[ui.Element]map[int]string,
	pal ui.Reader[theme.Palette],
) {
	a.buildSelectionQuoteHostCore(
		view,
		cp,
		selectHost,
		listEl.Bounds,
		focusedRowRect.Get,
		func() string { return display.FormatSelectedTexts(selectHost.SelectedTexts(), chipCopyMap) },
		focusedFrom.Get,
		scrollSt.Y,
		quoteTick,
		pal,
	)
}

func (a *view) buildSelectionQuoteHostCore(
	view *state.SessionView,
	cp *pane.ChatPane,
	selectHost ui.Element,
	readListRect, readRowRect func() ui.Rect,
	readQuote, readFrom func() string,
	readScrollY func() float32,
	quoteTick *ui.Signal[uint64],
	pal ui.Reader[theme.Palette],
) {
	vp := a.transcriptViewportFor(cp, view)
	if vp == nil {
		return
	}
	c := ui.Current()
	q := &vp.SelQuote
	winSize := c.Size()
	readMsgs := localeMsgsReader(c)
	geomMemo := ui.NewMemo(func() selQuoteGeom {
		if quoteTick != nil {
			_ = quoteTick.Get()
		}
		_, scrollY := q.EnsureTick().Get(), readScrollY()
		a.watchDomains(kit.DomainOverlays, kit.DomainPlugins)
		if selectHost.Selecting() || q.Pressing {
			return selQuoteGeom{}
		}
		selQuote := readQuote()
		if selQuote == "" {
			q.Reset()
			return selQuoteGeom{}
		}
		popoutBlocked := false
		if cp != nil && cp.IsPopout() {
			popWin := a.windowForPane(cp)
			popoutBlocked = a.hasPopoutModalOpen(cp.ID) || (popWin != nil && (popWin.AnchorPaneID == cp.ID || popWin.HasAnyPanePopoverOpen()))
		}
		mainBlocked := (cp == nil || !cp.IsPopout()) && a.host.HasAnyOverlayOpen != nil && a.host.HasAnyOverlayOpen()
		if popoutBlocked || mainBlocked {
			return selQuoteGeom{}
		}
		if !selectHost.FocusWithin() {
			if q.LastQuote != "" {
				q.HasAnchor, q.ReadyAt, q.Dismissed, q.LastQuote = false, time.Time{}, true, selQuote
			}
			return selQuoteGeom{}
		}
		listRect, rowRect := readListRect(), readRowRect()
		if !q.HasAnchor && q.KeyboardPending {
			q.KeyboardPending = false
			if rowRect.W > 0 && rowRect.H > 0 && listRect.W > 0 && (!q.Dismissed || selQuote != q.LastQuote) {
				lineH := a.prefs.FontSizeValue() * 1.6
				q.AnchorLocalX = min(max(rowRect.X+rowRect.W/2-listRect.X, 0), listRect.W)
				q.AnchorTopDocY, q.AnchorSpanH = max(float32(0), rowRect.Y-listRect.Y+scrollY), min(rowRect.H, lineH*1.1)
				q.HasAnchor, q.Dismissed, q.ReadyAt = true, false, time.Time{}
			}
		}
		if !q.HasAnchor || q.Dismissed || listRect.W <= 0 || listRect.H <= 0 {
			return selQuoteGeom{}
		}
		if !q.ReadyAt.IsZero() && c.Now().Before(q.ReadyAt) {
			return selQuoteGeom{readyAt: q.ReadyAt}
		}
		viewTop, viewBot := listRect.Y+q.AnchorTopDocY-scrollY, listRect.Y+q.AnchorTopDocY-scrollY+q.AnchorSpanH
		if viewBot <= listRect.Y+2 || viewTop >= listRect.Y+listRect.H-2 {
			return selQuoteGeom{}
		}
		visTop := max(viewTop, listRect.Y)
		visBot := max(visTop+1, min(viewBot, listRect.Y+listRect.H))
		placement, side := overlay.PlacementTop, ui.SideTop
		if visTop-selectionQuoteGap-30 < listRect.Y && visBot+selectionQuoteGap+30 <= listRect.Y+listRect.H {
			placement, side = overlay.PlacementBottom, ui.SideBottom
		}
		anchorWinX, halfW := listRect.X+q.AnchorLocalX, q.CardWidth/2
		if halfW <= 0 {
			halfW = 58
		}
		var col ui.Rect
		if cp != nil {
			if col = cp.PaneRect; col.W <= 0 && cp.PaneHandle.Valid() {
				col = cp.PaneHandle.Bounds()
			}
		}
		if col.W <= 0 && (cp == nil || cp.IsPrimary()) && a.chatPaneHandle != nil && a.chatPaneHandle.Valid() {
			col = a.chatPaneHandle.Bounds()
		}
		minX, maxX := overlay.PopoverEdgeMargin+halfW, winSize.Get().Width-overlay.PopoverEdgeMargin-halfW
		if col.W > 0 {
			minX, maxX = max(minX, col.X+8+halfW), min(maxX, col.X+col.W-8-halfW)
		}
		if maxX >= minX {
			anchorWinX = min(max(anchorWinX, minX), maxX)
		}
		from, pSig := readFrom(), ""
		for _, it := range a.pluginSelectionActions(cp, view, selQuote, from, readMsgs()) {
			pSig += "|" + it.Key + ":" + it.Label
		}
		q.LastQuote = selQuote
		return selQuoteGeom{true, time.Time{}, side, placement, anchorWinX, visTop, visBot - visTop, selQuote, from, pSig}
	})
	var readyCancel func()
	stopReady := func() {
		if readyCancel != nil {
			readyCancel()
			readyCancel = nil
		}
	}
	ui.OnCleanup(stopReady)
	ui.Watch(func() int64 { return geomMemo.Get().readyAt.UnixNano() }, func(ns, _ int64) {
		stopReady()
		if ns > 0 {
			if wait := time.Unix(0, ns).Sub(c.Now()); wait > 0 {
				readyCancel = c.After(max(time.Millisecond, wait), func() {
					readyCancel = nil
					q.Bump()
				})
			}
		}
	})
	type barMountKey struct {
		visible   bool
		side      ui.Side
		placement overlay.PopoverPlacement
		pluginSig string
	}
	mountMemo := ui.NewMemo(func() barMountKey {
		g := geomMemo.Get()
		return barMountKey{g.visible, g.side, g.placement, g.pluginID}
	})
	ui.DynamicOn(mountMemo.Get, func(mk barMountKey) {
		if !mk.visible {
			return
		}
		dismiss := func() {
			q.Dismiss()
			q.Bump()
		}
		g := ui.Untrack(geomMemo.Get)
		pluginActions := a.pluginSelectionActions(cp, view, g.quote, g.from, ui.Untrack(readMsgs))
		ui.Overlay(func() {
			target := ui.Box().Key(paneScopedKey(cp, "selection-quote-anchor")).Style(
				s.Position(s.Absolute), s.Width(1),
				s.Left(func() s.Length { return s.Px(geomMemo.Get().anchorWinX) }),
				s.Top(func() s.Length { return s.Px(geomMemo.Get().top) }),
				s.Height(func() s.Length { return s.Px(max(float32(1), geomMemo.Get().h)) }),
			).IgnoreInput(true)
			ui.AttachTo(target, ui.Placement{Side: mk.side, Align: s.Center, Offset: selectionQuoteGap, EdgeMargin: overlay.PopoverEdgeMargin}, func(panel ui.Element) {
				motionWrap := theme.ApplyMotion(
					ui.Box().Key(paneScopedKey(cp, "selection-quote-motion")).Style(s.Overflow(s.Visible)),
					overlay.PopoverMotion(mk.placement),
				)
				motionWrap.Children(func() {
					card := ui.Row().Key(paneScopedKey(cp, "selection-quote-bar")).Style(
						s.Align(s.Center), s.BorderWidth(1), s.Overflow(s.Clip),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Float), s.BorderColor(cur.LineFloat), theme.PopoverShadowAttr(cur.DarkMix))
						}),
					).KeepFocus().Role(ui.RoleMenu).Label(locales.ChatQuoteSelectionLabel)
					card.ObserveInput(func(ev ui.InputEvent) { q.ObserveCardInput(ev) })
					card.OverlayShortcut(0, ui.KeyEscape, dismiss)
					card.DrawOver(func(_ *ui.Painter, r ui.Rect) {
						if r.W > 0 {
							q.CardWidth = r.W
						}
					})
					card.Children(func() {
						a.selectionPopoverActionBtn(paneScopedKey(cp, "selection-quote-btn"), icons.QuoteOpen, locales.ChatQuoteToComposer, "", pal, func() {
							g := geomMemo.Peek()
							a.addQuoteForPane(cp, g.quote, g.from)
							dismiss()
						})
						for _, item := range pluginActions {
							act := item
							ui.Box().Style(s.Width(1), s.Height(16), s.Background(palLine(pal)))
							a.selectionPopoverActionBtn(paneScopedKey(cp, "selection-plugin-"+act.Key), act.Icon, func() string { return act.Label }, act.Tooltip, pal, func() {
								if act.OnClick != nil {
									act.OnClick()
								}
								dismiss()
							})
						}
					})
				})
			})
		})
	})
}

func (a *view) selectionPopoverActionBtn(key string, icon *ui.SVG, labelFn func() string, tip string, pal ui.Reader[theme.Palette], onClick func()) {
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key(key).Style(
		s.Height(28), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Cursor(theme.ControlCursor()), theme.HoverOf(pal),
		s.Background(func() s.Color {
			if hovered.Get() {
				return pal.Get().CardHover
			}
			return s.Transparent
		}),
	).KeepFocus().Role(ui.RoleMenuItem).Label(labelFn).OnHover(hovered.Set).OnClick(onClick)
	if tip != "" {
		btn.Tooltip(tip)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(12.5), s.Height(12.5), s.TextColor(palMuted(pal)))
		}
		ui.Text(labelFn).Style(s.FontSize(12), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(pal)), s.SingleLine(true))
	})
}

func nativeUIStatesByIndexForMessage(view *state.SessionView, m *state.ChatMessage) map[int]*nativeui.BlockState {
	if view == nil || m == nil {
		return nil
	}
	msgPrefix, seqPrefix := fmt.Sprintf("msg:%d:idx:", m.Id), ""
	if m.Seq >= 0 {
		seqPrefix = fmt.Sprintf("seq:%d:idx:", m.Seq)
	}
	matchPrefix := func(k string) (int, bool) {
		if seqPrefix != "" {
			if idx, ok := parseNativeUIKeyIndex(k, seqPrefix); ok {
				return idx, true
			}
		}
		if m.Id > 0 {
			return parseNativeUIKeyIndex(k, msgPrefix)
		}
		return 0, false
	}
	states := map[int]*nativeui.BlockState{}
	for k, raw := range view.NativeUI.Raw {
		if idx, ok := matchPrefix(k); ok && len(raw) > 0 {
			states[idx] = nativeui.UnmarshalState(raw)
		}
	}
	for k, st := range view.NativeUI.Live {
		if idx, ok := matchPrefix(k); ok && st != nil {
			states[idx] = st
		}
	}
	if len(states) == 0 {
		return nil
	}
	return states
}
func parseNativeUIKeyIndex(key, prefix string) (int, bool) {
	if !strings.HasPrefix(key, prefix) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(key, prefix))
	return n, err == nil
}

// buildArcReplyCoreControlsFor 渲染对齐 Arc 参考图的极简回复操作栏（< 1 / 2 > 版本切换、复制、重试、赞、踩）。
func (a *view) buildArcReplyCoreControlsFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	m *state.ChatMessage,
	sid string,
	userSeq int,
	isLastRound, sessionRunning bool,
	metaTipFn func() string,
	copiedSig *ui.Signal[bool],
	feedbackSig *ui.Signal[int],
) {
	c, pal := ui.Current(), theme.Reader()
	readMsgs := localeMsgsReader(c)
	readRed := a.reducedReader(pal)
	curP := pal.Peek()
	verActive, verTotal := view.TurnVersionInfo(userSeq)
	if verTotal >= 2 {
		verBtn := func(key string, icon *ui.SVG, labelFn func() string, disabled bool, delta int) {
			action.IconButton(action.IconSpec{
				Key:      key,
				Icon:     icon,
				Label:    labelFn,
				Tooltip:  labelFn,
				Size:     26,
				IconSize: 13.5,
				Radius:   curP.RSM,
				Disabled: func() bool { return disabled },
				OnClick: func() {
					if view.SwitchTurnVersion(userSeq, delta) {
						a.signals.Notify(kit.DomainChat)
					}
				},
			})
		}
		ui.Row().Key(paneScopedKey(cp, fmt.Sprintf("versions-%d-%d", userSeq, m.Id))).Style(
			s.Height(30), s.Gap(2), s.Align(s.Center),
		).Label(func() string { return readMsgs().ChatVersionStatus(verActive+1, verTotal) }).Children(func() {
			verBtn(paneScopedKey(cp, fmt.Sprintf("ver-prev-%d", m.Id)), icons.ChevronLeft, func() string { return readMsgs().ChatVersionPrev() }, sessionRunning || verActive <= 0, -1)
			ui.Text(fmt.Sprintf("%d / %d", verActive+1, verTotal)).Style(
				s.FontSize(12), s.TextColor(palMuted(pal)), s.FontFeatures("tnum"), s.Padding(0, 4), s.SingleLine(true),
			).Unselectable()
			verBtn(paneScopedKey(cp, fmt.Sprintf("ver-next-%d", m.Id)), icons.Chevron, func() string { return readMsgs().ChatVersionNext() }, sessionRunning || verActive >= verTotal-1, +1)
		})
	}
	a.copyMiniButtonWithTipFor(view, cp, m, metaTipFn, copiedSig)
	hasTailStopRow := m.Stopped || m.Failed != "" ||
		(view != nil && view.LastStop != nil && view.LastStop.Reason != "" && view.LastStop.Reason != session.StopReasonDone)
	if isLastRound && !sessionRunning && !hasTailStopRow && a.host.RetryLastTurnFor != nil && sid != "" {
		action.IconButton(action.IconSpec{
			Key:      paneScopedKey(cp, fmt.Sprintf("reply-retry-%d", m.Id)),
			Icon:     icons.RotateCcw,
			Label:    func() string { return readMsgs().RetryConfirmButton() },
			Tooltip:  func() string { return readMsgs().ChatRegenerateTooltip() },
			Size:     30,
			IconSize: 15,
			Radius:   curP.RBtn,
			OnClick:  func() { a.host.RetryLastTurnFor(sid) },
		})
	}
	// TurnVersions 为纯内存快照，SQLite 仅保存最新版本；仅在最新已落库版本展示分叉入口，避免切回旧版本时分出不匹配内容。
	isLatestVersion := verTotal < 2 || verActive == verTotal-1
	if m.Seq >= 0 && m.Done && !sessionRunning && isLatestVersion && (cp == nil || !cp.IsChild()) && a.host.ForkAtMessage != nil {
		msgRef := m
		action.IconButton(action.IconSpec{
			Key:      paneScopedKey(cp, fmt.Sprintf("reply-fork-%d", m.Id)),
			Icon:     icons.Split,
			Rotate90: true,
			Label:    func() string { return readMsgs().ChatForkHere() },
			Tooltip:  func() string { return readMsgs().ChatForkHere() },
			Size:     30,
			IconSize: 15,
			Radius:   curP.RBtn,
			OnClick: func() {
				if !a.windowForPane(cp).Confirms.ForkingSession {
					a.host.ForkAtMessage(cp, msgRef)
				}
			},
		})
	}
	feedbackBtn := func(suffix string, offIcon, onIcon *ui.SVG, labelFn func() string, val int) {
		isActive := ui.NewMemo(func() bool { return feedbackSig.Get() == val })
		ui.DynamicOn(isActive.Get, func(active bool) {
			ic := offIcon
			if active {
				ic = onIcon
			}
			btn := action.IconButton(action.IconSpec{
				Key:      paneScopedKey(cp, fmt.Sprintf("reply-%s-%d", suffix, m.Id)),
				Icon:     ic,
				Label:    labelFn,
				Tooltip:  labelFn,
				Size:     30,
				IconSize: 15,
				Radius:   pal.Peek().RBtn,
				Emphasis: active,
				OnClick: func() {
					if m.Feedback == val {
						m.Feedback = 0
					} else {
						m.Feedback = val
					}
					feedbackSig.Set(m.Feedback)
				},
			})
			if active && !ui.Untrack(readRed) {
				anim.AnimateFrom(
					btn,
					s.Transform{Scale: 1.22, OriginX: s.Frac(0.5), OriginY: s.Frac(0.5)},
					s.Transform{Scale: 1, OriginX: s.Frac(0.5), OriginY: s.Frac(0.5)},
					1,
					1,
					ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut},
				)
			}
		})
	}
	feedbackBtn("up", icons.ThumbsUp, icons.ThumbsUpFilled, func() string { return readMsgs().ChatGoodResponse() }, 1)
	feedbackBtn("down", icons.ThumbsDown, icons.ThumbsDownFilled, func() string { return readMsgs().ChatBadResponse() }, -1)
}

func bindTranscriptRowFocusHover(rowEl ui.Element, it state.TranscriptItem, hoveredTurn *ui.Signal[int], focusedFrom *ui.Signal[string], focusedRowRect *ui.Signal[ui.Rect]) {
	if it.Kind != state.ItemUser && it.Kind != state.ItemShowEarlier && it.Kind != state.ItemShowLater && it.Turn >= 0 {
		turn := it.Turn
		rowEl.OnHover(func(in bool) {
			if in {
				hoveredTurn.Set(turn)
			} else if hoveredTurn.Peek() == turn {
				hoveredTurn.Set(-1)
			}
		})
	}
	ui.Watch(rowEl.FocusWithin, func(in, _ bool) {
		if in {
			from := "assistant"
			if it.Kind == state.ItemUser {
				from = "user"
			}
			focusedFrom.Set(from)
			focusedRowRect.Set(rowEl.Bounds())
		}
	})
}
