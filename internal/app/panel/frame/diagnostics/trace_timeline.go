// trace_timeline.go 渲染调用轨迹的 40px 两行可框选时间线（request 与 tool-call）及按轮折叠的轨迹条目列表。
package diagnostics

import (
	"fmt"
	"math"
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

const (
	timelineBarHeight  float32 = 10
	timelineMinBarPx   float32 = 3
	timelineReqTop     float32 = 5
	timelineToolTop    float32 = 23
	traceRowHeight     float32 = 34
	timelineDragThresh float32 = 4
)

type traceRowKey struct {
	isTurn  bool
	turn    int
	turnIdx int
	entryID string
}

type timelineBarGeom struct {
	left, width, top float32
}

func entryStartMs(e corediag.Entry) int64 {
	if e.StartedAt > 0 {
		return e.StartedAt
	}
	return e.TS
}

func entryEndMs(e corediag.Entry) int64 {
	if e.FinishedAt > 0 {
		return e.FinishedAt
	}
	st := entryStartMs(e)
	if e.DurationMs > 0 {
		return st + e.DurationMs
	}
	return st + 1
}

// buildTraceTimeline 渲染 40px 两行可框选时间线：上行 request、下行 tool-call，支持水平框选时间范围与单条点击定位。
func buildTraceTimeline(
	st *statediag.TracePanelState, bridge *traceBridge, timelineMemo *ui.Memo[*traceTimelineSnapshot],
) {
	pal := theme.Reader()
	hasCalls := ui.NewMemo(func() bool { return len(timelineMemo.Get().calls) > 0 })
	ui.Show(hasCalls, func() {
		callIDs := ui.NewMemoFunc(func() []string {
			calls := timelineMemo.Get().calls
			out := make([]string, len(calls))
			for i, e := range calls {
				out[i] = e.ID
			}
			return out
		}, slices.Equal)

		ui.Column().Key("diag-trace-tl-wrap").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(theme.Space6, theme.Space12, theme.Space2, theme.Space12), s.Gap(theme.Space4),
		).Children(func() {
			track := ui.Box().Key("diag-trace-timeline").Style(
				s.Width(s.Fill), s.Height(statediag.TimelineHeight),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })), s.Overflow(s.Clip),
			).Label(locales.DiagTimelineLabel)
			trackSize := track.Size()
			bindTimelinePointer(track, st, bridge, timelineMemo)

			track.Children(func() {
				ui.Show(func() bool { return trackSize.Get().Width > 0 }, func() {
					ui.For(callIDs, func(id string) string { return id }, func(entID string) {
						buildTimelineBar(bridge, entID, trackSize, timelineMemo)
					})
					buildTimelineRangeOverlay(st, bridge, trackSize, timelineMemo)
				})
			})

			footMeta := s.Of(
				s.FontSize(theme.FontLabel),
				s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.SingleLine(true),
			)
			ui.Row().Key("diag-trace-tl-foot").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Text(func() string { return FormatMillisClock(timelineMemo.Get().fromMs) }).Style(footMeta)
				ui.Spacer()
				ui.Show(watchRev(bridge.rev, func() bool { return st.TimeRange != nil }), func() {
					action.Button(action.ButtonSpec{
						Key:   "diag-tl-clear-range",
						Label: locales.DiagClearRange,
						Tone:  action.ToneGhost,
						Size:  action.SizeXS,
						OnClick: func() {
							st.ClearTimeRange()
							bridge.bump()
						},
					})
					ui.Spacer()
				})
				ui.Text(func() string {
					snap := timelineMemo.Get()
					return FormatDurationMs(snap.toMs - snap.fromMs)
				}).Style(footMeta)
			})
		})
	})
}

func bindTimelinePointer(track ui.Element, st *statediag.TracePanelState, bridge *traceBridge, timelineMemo *ui.Memo[*traceTimelineSnapshot]) {
	posToMs := func(x float32) int64 {
		snap := timelineMemo.Peek()
		fromMs, toMs := snap.fromMs, snap.toMs
		trackW := track.Bounds().W
		if trackW <= 0 {
			return fromMs
		}
		span := float64(max(int64(1), toMs-fromMs))
		frac := float64(min(float32(1), max(float32(0), x/trackW)))
		return fromMs + int64(math.Round(frac*span))
	}
	track.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				st.TimelineDragging = true
				st.TimelineStartX = ev.X
				st.TimelineStartMs = posToMs(ev.X)
			}
		case ui.PointerMove:
			if st.TimelineDragging && float32(math.Abs(float64(ev.X-st.TimelineStartX))) >= timelineDragThresh {
				st.SetTimeRange(st.TimelineStartMs, posToMs(ev.X))
				bridge.bump()
			}
		case ui.PointerRelease:
			if st.TimelineDragging {
				if float32(math.Abs(float64(ev.X-st.TimelineStartX))) >= timelineDragThresh {
					st.SetTimeRange(st.TimelineStartMs, posToMs(ev.X))
				}
				st.TimelineDragging = false
				bridge.bump()
			}
		case ui.PointerCancel:
			st.TimelineDragging = false
		}
	})
}

func buildTimelineBar(bridge *traceBridge, entID string, trackSize ui.Reader[ui.Size], timelineMemo *ui.Memo[*traceTimelineSnapshot]) {
	geomMemo := ui.NewMemo(func() timelineBarGeom {
		snap := timelineMemo.Get()
		ent, ok := snap.byID[entID]
		trackW := trackSize.Get().Width
		if !ok || trackW <= 0 {
			return timelineBarGeom{width: timelineMinBarPx, top: timelineReqTop}
		}
		span := float64(max(int64(1), snap.toMs-snap.fromMs))
		left := max(float32(0), float32(float64(entryStartMs(ent)-snap.fromMs)/span)*trackW)
		width := max(timelineMinBarPx, float32(float64(max(int64(1), entryEndMs(ent)-entryStartMs(ent)))/span)*trackW)
		if left+width > trackW {
			width = max(timelineMinBarPx, trackW-left)
		}
		top := timelineReqTop
		if ent.Source == corediag.SourceToolCall {
			top = timelineToolTop
		}
		return timelineBarGeom{left: left, width: width, top: top}
	})

	pal := theme.Reader()
	initEnt := ui.Untrack(timelineMemo.Get).byID[entID]
	tipText := timelineTip(initEnt)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     "diag-tl-bar-" + entID,
		Label:   func() string { return timelineMemo.Get().byID[entID].Summary },
		Tooltip: func() string { return tipText },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusXS,
		Height:  timelineBarHeight,
		ExtraStyle: []s.Attr{
			s.Position(s.Absolute),
			s.Left(func() s.Length { return s.Px(geomMemo.Get().left) }),
			s.Top(func() s.Length { return s.Px(geomMemo.Get().top) }),
			s.Width(func() s.Length { return s.Px(geomMemo.Get().width) }),
			s.Background(func() s.Color {
				cur := pal.Get()
				ent := timelineMemo.Get().byID[entID]
				if ent.Status == corediag.StatusError {
					return cur.Danger
				}
				if ent.Source == corediag.SourceToolCall {
					return cur.Ok
				}
				return cur.Accent
			}),
			s.Opacity(0.68),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				activeBar := s.Of(s.Opacity(1), s.BorderWidth(1), s.BorderColor(cur.InkMuted))
				attrs := []s.Attr{s.Radius(cur.RXS), s.Hover(activeBar), theme.HoverAttr(cur.Animating)}
				if bridge.selectedID.Get() == entID {
					attrs = append(attrs, activeBar)
				}
				return s.Of(attrs...)
			}),
		},
		OnClick: func() {
			if ent, ok := timelineMemo.Peek().byID[entID]; ok {
				bridge.selectEntry(ent)
			}
		},
	})
}

func buildTimelineRangeOverlay(st *statediag.TracePanelState, bridge *traceBridge, trackSize ui.Reader[ui.Size], timelineMemo *ui.Memo[*traceTimelineSnapshot]) {
	pal := theme.Reader()
	ui.Show(watchRev(bridge.rev, func() bool { return st.TimeRange != nil }), func() {
		rangeGeom := func() (lPx, width float32) {
			_ = bridge.rev.Get()
			tr, trackW := st.TimeRange, trackSize.Get().Width
			if tr == nil || trackW <= 0 {
				return 0, 0
			}
			snap := timelineMemo.Get()
			span := float64(max(int64(1), snap.toMs-snap.fromMs))
			lPx = max(float32(0), min(trackW, float32(float64(tr.From-snap.fromMs)/span)*trackW))
			rPx := max(lPx+2, min(trackW, float32(float64(tr.To-snap.fromMs)/span)*trackW))
			return lPx, rPx - lPx
		}
		ui.Box().Key("diag-tl-range").Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0),
			s.Left(func() s.Length {
				l, _ := rangeGeom()
				return s.Px(l)
			}),
			s.Width(func() s.Length {
				_, w := rangeGeom()
				return s.Px(w)
			}),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.AccentDim })),
			s.BorderWidth(1), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })),
		).IgnoreInput(true)
	})
}

func buildTraceList(
	st *statediag.TracePanelState, bridge *traceBridge, filteredMemo *ui.Memo[*traceEntriesSnapshot], ic Icons,
) {
	listScroll := st.ListScrollState()
	type followSnap struct {
		follow bool
		sel    string
		maxY   float32
	}
	ui.Watch(func() followSnap {
		return followSnap{follow: bridge.followLatest.Get(), sel: bridge.selectedID.Get(), maxY: listScroll.MaxY()}
	}, func(cur, _ followSnap) {
		if cur.follow && cur.sel == "" && cur.maxY > 0 {
			listScroll.ScrollTo(0, cur.maxY)
		}
	})

	rowKeys := ui.NewMemoFunc(func() []traceRowKey {
		rows := st.BuildTraceRows(filteredMemo.Get().entries)
		out := make([]traceRowKey, 0, len(rows))
		for idx, r := range rows {
			if r.Entry == nil {
				out = append(out, traceRowKey{isTurn: true, turn: r.Turn, turnIdx: idx})
			} else {
				out = append(out, traceRowKey{entryID: r.Entry.ID})
			}
		}
		return out
	}, slices.Equal)

	layout.NativeScroll("diag-trace-list-scroll", listScroll, layout.NativeScrollOptions{
		TopInset: 4, BottomInset: func() float32 { return 4 },
		OnScrollEvent: func(ev ui.ScrollEvent) {
			if ev.DY < 0 {
				st.FollowLatest = false
				bridge.followLatest.Set(false)
			}
		},
	}, func() {
		ui.Column().Key("diag-trace-rows").Style(
			s.Width(s.Fill), s.Padding(theme.Space2, theme.Space6, theme.Space12, theme.Space6), s.Gap(2),
		).Children(func() {
			ui.For(rowKeys, func(k traceRowKey) traceRowKey { return k }, func(k traceRowKey) {
				if k.isTurn {
					buildTurnHeaderRow(st, bridge, k.turn, k.turnIdx, ic)
					return
				}
				buildTraceEntryRow(st, bridge, k.entryID, filteredMemo)
			})
		})
	}).Style(s.MinWidth(0), s.Height(s.Fill))
}

func buildTurnHeaderRow(st *statediag.TracePanelState, bridge *traceBridge, turn, idx int, ic Icons) {
	pal := theme.Reader()
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	isOpen := watchRev(bridge.rev, func() bool { return !st.CollapsedTurns[turn] })
	turnLabel := locales.DiagTurnLabel(turn)
	// 因为 turnLabel 携带 MyGo i18n.Say 印记，须直接以 string 传入 .Label(...) 保留切语言原地更新。
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:      fmt.Sprintf("diag-turn-%d-%d", turn, idx),
		Tone:     primitive.ToneSoft,
		Radius:   primitive.RadiusSM,
		Height:   traceRowHeight,
		Padding:  s.Padding(0, theme.Space10),
		Expanded: isOpen,
		OnClick: func() {
			st.ToggleTurnCollapse(turn)
			bridge.bump()
		},
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
				ui.Icon(ic.Chevron).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true),
					s.Rotate(func() float32 {
						if isOpen() {
							return 90
						}
						return 0
					}))
				ui.Text(turnLabel).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(inkFaint), s.SingleLine(true))
			})
		},
	}).Label(turnLabel)
}

func buildTraceEntryRow(st *statediag.TracePanelState, bridge *traceBridge, entID string, filteredMemo *ui.Memo[*traceEntriesSnapshot]) {
	pal := theme.Reader()
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	lookup := func() (corediag.Entry, bool) { return filteredMemo.Get().lookup(entID) }
	entrySummary := func(ent corediag.Entry) string {
		if ent.Summary != "" {
			return ent.Summary
		}
		if ent.Source == corediag.SourceLifecycle {
			if ent.Status == corediag.StatusDone {
				return locales.DiagEndedTurn()
			}
			return locales.DiagStartedTurn()
		}
		return diagSourceText(ent.Source)
	}
	row := action.RowSurface(primitive.ClickableBoxSpec{
		Key:     "diag-entry-" + entID,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  traceRowHeight,
		Padding: s.Padding(0, theme.Space10),
		Label: func() string {
			ent, _ := lookup()
			return fmt.Sprintf("#%d %s %s", ent.Seq, diagSourceText(ent.Source), entrySummary(ent))
		},
		ExtraStyle: []s.Attr{
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				bg := s.Transparent
				if bridge.selectedID.Get() == entID {
					bg = cur.CardHover
				}
				return s.Of(
					s.Radius(cur.RSM), s.Background(bg),
					s.Hover(s.Background(cur.CardHover.Alpha(0.65))),
					s.Pressed(s.Background(cur.CardHover)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			if ent, ok := filteredMemo.Peek().lookup(entID); ok {
				bridge.selectEntry(ent)
			}
		},
		Children: func(primitive.InteractiveState) {
			faintNum := s.Of(s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
			readText := func(fn func(corediag.Entry) string) func() string {
				return func() string {
					ent, _ := lookup()
					return fn(ent)
				}
			}
			readStatus := func() corediag.Status {
				ent, _ := lookup()
				return ent.Status
			}
			hasDuration := func() bool {
				ent, ok := lookup()
				return ok && ent.DurationMs > 0
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(readText(func(ent corediag.Entry) string {
					return strconv.FormatInt(ent.Seq, 10)
				})).Style(s.Width(28), s.TextAlign(s.End), faintNum)
				ui.DynamicOn(readStatus, func(status corediag.Status) {
					feedback.StatusDot(6, traceStatusColor(pal.Peek(), status), false)
				})
				ui.Text(readText(func(ent corediag.Entry) string {
					return diagSourceText(ent.Source)
				})).Style(
					s.Width(74), s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true),
				)
				ui.Text(readText(entrySummary)).Style(
					s.FontSize(theme.FontSmall),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				ui.Show(hasDuration, func() {
					ui.Text(readText(func(ent corediag.Entry) string {
						return FormatDurationMs(ent.DurationMs)
					})).Style(faintNum)
				})
			})
		},
	})
	ui.Watch(bridge.targetEntryID.Get, func(target, _ string) {
		if target == entID && row.Valid() {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			st.TargetEntryID = ""
		}
	})
}

func timelineTip(e corediag.Entry) string {
	if e.DurationMs > 0 {
		return e.Summary + "\n" + FormatDurationMs(e.DurationMs)
	}
	return e.Summary
}
