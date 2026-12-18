// overlays_popovers.go 渲染活动栏通知菜单、引用预览弹层及上下文分段条绘制与图例辅助。
package overlays

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildNotifyMenu(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}

	r := theme.Reader()
	overlay.PopoverHost(func() bool {
		a.app.Signals.Watch(kit.DomainOverlays)
		return win.NotifyOpen
	}, overlay.PopoverHostOptions{}, func() {
		c := ui.Current()
		type notifySnap struct {
			entries []NotificationEntry
			keys    []string
			byKey   map[string]int
		}
		snapMemo := ui.NewMemoFunc(func() notifySnap {
			a.app.Signals.Watch(kit.DomainOverlays)
			a.app.Signals.Watch(kit.DomainSidebar)
			a.app.Signals.Watch(kit.DomainChat)
			entries := a.notificationEntries(locales.In(c.Locale()))
			keys := make([]string, len(entries))
			byKey := make(map[string]int, len(entries))
			for i, item := range entries {
				k := fmt.Sprintf("notif-%d-%s-%s", i, item.ID, item.SessionID)
				keys[i] = k
				byKey[k] = i
			}
			return notifySnap{entries: entries, keys: keys, byKey: byKey}
		}, nil)
		keysMemo := ui.NewMemoFunc(func() []string { return snapMemo.Get().keys }, slices.Equal)
		inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
		inkMutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
		inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

		spec := overlay.PopoverSpec{
			Key:       "notify-menu",
			Anchor:    win.NotifyBtnHandle,
			Placement: overlay.PlacementTop,
			Align:     overlay.AlignStart,
			Width:     overlay.PopoverWidthPanel,
			MaxHeight: overlay.PopoverMaxHeight,
			Role:      ui.RoleMenu,
			Label:     func() string { return ui.Untrack(locales.RailNotifications) },
			OnClose: func() {
				win.NotifyOpen = false
				win.NotifyClosedAt = c.Now()
				a.app.Signals.Notify(kit.DomainOverlays)
			},
		}
		if !win.NotifyBtnHandle.Valid() {
			spec.Anchor = ui.Element{}
			spec.FromPoint = true
			spec.Point = ui.Point{X: 16, Y: kit.MainToolbarHeight + 8}
			spec.Placement = overlay.PlacementBottom
		}
		spec.Body = func(_ ui.Element) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8, 6, 8), s.Align(s.Center)).Children(func() {
					ui.Text(locales.RailNotifications).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(inkMutedCol))
					ui.Spacer()
					ui.Show(func() bool { return len(keysMemo.Get()) > 0 }, func() {
						ui.Text(func() string { return locales.NotifyItemCount(len(keysMemo.Get())) }).Style(s.FontSize(11.5), s.TextColor(inkFaintCol))
					})
				})
				ui.Show(func() bool { return len(keysMemo.Get()) == 0 }, func() {
					ui.Box().Style(s.Width(s.Fill), s.Padding(16, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(locales.NotifyEmpty).Style(s.FontSize(12.5), s.TextColor(inkFaintCol))
					})
				})
				ui.For(keysMemo, func(k string) string { return k }, func(rowKey string) {
					lookup := func() NotificationEntry {
						snap := snapMemo.Get()
						if idx, ok := snap.byKey[rowKey]; ok && idx < len(snap.entries) {
							return snap.entries[idx]
						}
						return NotificationEntry{}
					}
					action.RowSurface(primitive.ClickableBoxSpec{
						Key:     rowKey,
						Tone:    primitive.ToneGhost,
						Padding: s.Padding(8, 8),
						Role:    ui.RoleMenuItem,
						Label: func() string {
							e := lookup()
							return e.Title + " · " + e.Status
						},
						ExtraStyle: []s.Attr{s.Radius(overlay.PopoverRowRadius())},
						OnClick: func() {
							snap := snapMemo.Peek()
							idx, ok := snap.byKey[rowKey]
							win.NotifyOpen = false
							a.app.Signals.Notify(kit.DomainOverlays)
							if !ok || idx >= len(snap.entries) {
								return
							}
							e := snap.entries[idx]
							if e.OnClick != nil {
								e.OnClick()
								return
							}
							if e.SessionID != "" && a.host.OpenSession != nil {
								a.host.OpenSession(e.SessionID)
							}
						},
						Children: func(_ primitive.InteractiveState) {
							ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Box().Style(
									s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true),
									s.Background(func() s.Color { return lookup().Color }),
								)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(func() string { return lookup().Title }).Style(s.FontSize(13), s.TextColor(inkCol), s.SingleLine(true))
									ui.Text(func() string { return lookup().Status }).Style(
										s.FontSize(11.5), s.SingleLine(true),
										s.TextColor(func() s.Color { return lookup().Color }),
									)
								})
								ui.Icon(icons.ArrowUpRight).Style(s.Width(13), s.Height(13), s.TextColor(inkFaintCol), s.NoShrink(true))
							})
						},
					})
				})
			})
		}
		overlay.Popover(spec)
	})
}

// buildQuotePreviewPopoverFor 点开指定窗格的行内引文芯片后在其正上方弹出 6 行完整引文及右上角移除图标按钮。
func (a *view) buildQuotePreviewPopoverFor(win *state.WindowScope, ps *state.PaneScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if ps == nil {
		ps = win.ActivePaneScope()
	}

	r := theme.Reader()
	overlay.PopoverHostKeyed(func() string {
		a.app.Signals.Watch(kit.DomainOverlays)
		a.app.Signals.Watch(kit.DomainComposer)
		if ps != nil && ps.Pane != nil {
			return ps.Pane.EnsureComposer().QuotePreviewID
		}
		return a.app.Composer.QuotePreviewID
	}, overlay.PopoverHostOptions{}, func(quoteID string) {
		draft := &a.app.Composer.ComposerDraftState
		if ps != nil && ps.Pane != nil {
			draft = &ps.Pane.EnsureComposer().ComposerDraftState
		}
		current, ok := draft.FindQuoteByID(quoteID)
		if !ok {
			draft.QuotePreviewID = ""
			draft.QuoteChips.AnchorRect = ui.Rect{}
			if ps != nil && win.AnchorPaneID == ps.PaneID {
				win.ClearAnchorPane()
			}
			return
		}
		anchorRect := draft.QuoteChipRect(current.Id)
		overlay.Popover(overlay.PopoverSpec{
			Key:        ps.ScopedOverlayKey("quote-preview-popover"),
			Anchor:     current.Handle,
			AnchorRect: func() ui.Rect { return anchorRect },
			Column:     ps.PaneHandle(),
			Placement:  overlay.PlacementTop,
			Align:      overlay.AlignStart,
			Width:      overlay.PopoverWidthPanel,
			MaxHeight:  360,
			Surface:    overlay.SurfacePanel,
			Role:       ui.RoleDialog,
			Label:      func() string { return ui.Untrack(locales.QuotePopoverLabel) },
			OnClose: func() {
				draft.QuotePreviewID = ""
				draft.QuoteChips.AnchorRect = ui.Rect{}
				draft.QuoteChips.Version++
				if ps != nil && win.AnchorPaneID == ps.PaneID {
					win.ClearAnchorPane()
				}
				a.app.Signals.Notify(kit.DomainOverlays, kit.DomainComposer)
			},
			Body: func(_ ui.Element) {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 8, 8, 12), s.Gap(8), s.Align(s.Start)).Children(func() {
					ui.Box().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Padding(1, 0)).Children(func() {
						ui.Text(current.Text).Style(
							s.FontSize(13), s.LineHeight(1.5),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
							s.MaxLines(6),
						).Selectable()
					})
					rmTip := locales.ChatRemoveQuote
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:              "quote-preview-rm",
						Label:            rmTip,
						Tooltip:          rmTip,
						TooltipPlacement: theme.TooltipTop,
						Tone:             primitive.ToneBare,
						Radius:           primitive.RadiusXS,
						Width:            22,
						Height:           22,
						Justify:          s.Center,
						ShrinkZero:       true,
						ExtraStyle: []s.Attr{
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(
									s.TextColor(cur.InkFaint),
									s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
									theme.HoverAttr(cur.Animating),
								)
							}),
						},
						OnClick: func() {
							draft.RemoveQuoteByID(current.Id)
							if ps != nil && win.AnchorPaneID == ps.PaneID {
								win.ClearAnchorPane()
							}
							a.app.Signals.Notify(kit.DomainOverlays, kit.DomainComposer)
						},
						Children: func(_ primitive.InteractiveState) {
							kit.AnimatedIconGroup("quote-preview-rm-ic", icons.Close, 12, s.Color{})
						},
					})
				})
			},
		})
	})
}

func buildMainBarSegments(info state.ContextUsageInfo, cur theme.Palette) []display.BarSegment {
	if len(info.Segments) > 0 {
		segs := make([]display.BarSegment, 0, len(info.Segments))
		for _, seg := range info.Segments {
			segs = append(segs, display.BarSegment{Key: seg.Key, Value: float32(seg.Tokens), Color: kit.ContextSegmentColor(seg.Key, cur)})
		}
		return segs
	}
	if info.UsedTokens > 0 {
		return []display.BarSegment{{Key: "used", Value: float32(info.UsedTokens), Color: kit.ContextSegmentColor("messages", cur)}}
	}
	return nil
}

func buildCacheBarSegments(snap ctxUsageSnap, cur theme.Palette) []display.BarSegment {
	if !snap.info.Measured || snap.stepTotal <= 0 {
		return nil
	}
	var segs []display.BarSegment
	if snap.cacheReused > 0 {
		segs = append(segs, display.BarSegment{Key: "cacheReuse", Value: float32(snap.cacheReused), Color: kit.ContextSegmentColor("cacheReuse", cur)})
	}
	if snap.newInput > 0 {
		segs = append(segs, display.BarSegment{Key: "newInput", Value: float32(snap.newInput), Color: kit.ContextSegmentColor("newInput", cur)})
	}
	return segs
}

func dimBarSegments(segs []display.BarSegment, activeKey string) []display.BarSegment {
	if len(segs) == 0 {
		return nil
	}
	out := make([]display.BarSegment, len(segs))
	for i, seg := range segs {
		seg.Opacity = 1
		if activeKey != "" && activeKey != seg.Key {
			seg.Opacity = ctxDimBarOpacity
		}
		out[i] = seg
	}
	return out
}

func paintSegmentedBarRects(painter *ui.Painter, rect ui.Rect, gap, total float32, segs []display.BarSegment, fallback s.Color) {
	if rect.W <= 0 || rect.H <= 0 || len(segs) == 0 {
		return
	}
	var sum float32
	for _, seg := range segs {
		if seg.Value > 0 {
			sum += seg.Value
		}
	}
	total = max(total, sum)
	if total <= 0 {
		return
	}
	type barItem struct {
		pct float32
		col s.Color
	}
	items := make([]barItem, 0, len(segs))
	var sumPct float32
	for _, seg := range segs {
		if seg.Value <= 0 {
			continue
		}
		pct := max(float32(0.8), (seg.Value/total)*100)
		col := seg.Color
		if !col.IsSet() || col.A == 0 {
			col = fallback
		}
		if seg.Opacity > 0 && seg.Opacity < 1 {
			col = col.Alpha(float32(col.A) / 255 * seg.Opacity)
		}
		items = append(items, barItem{pct: pct, col: col})
		sumPct += pct
	}
	if len(items) == 0 {
		return
	}
	if sumPct > 100 {
		sc := 100 / sumPct
		for i := range items {
			items[i].pct *= sc
		}
	}
	if gap < 0 || len(items) == 1 {
		gap = 0
	}
	if totalGaps := gap * float32(len(items)-1); totalGaps >= rect.W*0.4 {
		gap = (rect.W * 0.4) / float32(len(items)-1)
	}
	avail := rect.W - gap*float32(len(items)-1)
	if avail <= 0 {
		return
	}
	widths := make([]float32, len(items))
	var sumW float32
	for i, it := range items {
		widths[i] = max(float32(4), rect.W*(it.pct/100))
		sumW += widths[i]
	}
	if sumW > avail {
		sc := avail / sumW
		for i := range widths {
			widths[i] *= sc
		}
	}
	maxR := rect.H / 2
	var x float32
	for i, it := range items {
		if widths[i] > 0 {
			painter.Fill(ui.Rect{X: rect.X + x, Y: rect.Y, W: widths[i], H: rect.H}, it.col, min(maxR, widths[i]/2))
		}
		x += widths[i] + gap
	}
}

func buildContextSwatch(r ui.Reader[theme.Palette], kind ctxSwatchKind, colFn func(theme.Palette) s.Color) {
	switch kind {
	case ctxSwatchFreeSquare:
		ui.Box().Style(
			s.Width(ctxSwatchSlotSize), s.Height(ctxSwatchSlotSize), s.Radius(3), s.BorderWidth(1), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Ink.Alpha(0.10)), s.BorderColor(cur.Ink.Alpha(0.24)))
			}),
		)
	case ctxSwatchCircle:
		ui.Box().Style(s.Width(ctxSwatchSlotSize), s.Height(ctxSwatchSlotSize), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(theme.ColorOf(r, colFn)))
		})
	default:
		ui.Box().Style(s.Width(ctxSwatchSlotSize), s.Height(ctxSwatchSlotSize), s.Radius(3), s.Background(theme.ColorOf(r, colFn)), s.NoShrink(true))
	}
}

func formatContextPercent(part, total int) string {
	if total <= 0 || part <= 0 {
		return "0.0%"
	}
	pct := min(100.0, (float64(part)/float64(total))*100)
	if pct < 0.05 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

func popoverSegmentLabel(m locales.Messages, key string) string {
	switch key {
	case "systemPrompt":
		return m.ContextSegSystem()
	case "memoryFiles":
		return m.ContextSegMemoryFiles()
	case "tools":
		return m.ContextSegTools()
	case "subagents":
		return m.ContextSegSubagents()
	case "plugins":
		return m.ContextSegPlugins()
	case "mcpTools":
		return m.ContextSegMCPTools()
	case "skills":
		return m.ContextSegSkills()
	case "messages":
		return m.ContextSegMessages()
	default:
		return m.ContextSegFree()
	}
}
