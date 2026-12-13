// trace_detail.go 渲染调用轨迹右侧 360–720px 可拖拽+键盘左右方向键调宽的详情抽屉（内容/信息/原始、脱敏入参出参、钩子层级与关联跳转）。
package diagnostics

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

func buildTraceDetailDrawer(
	st *statediag.TracePanelState,
	host TraceHost,
	bridge *traceBridge,
	allMemo *ui.Memo[*traceEntriesSnapshot],
	filteredMemo *ui.Memo[*traceEntriesSnapshot],
	narrowMemo *ui.Memo[bool],
	panelWFn func() float32,
	ic Icons,
) {
	pal := theme.Reader()
	lookupSelected := func() (corediag.Entry, bool) {
		selID := bridge.selectedID.Get()
		if selID == "" {
			return corediag.Entry{}, false
		}
		return allMemo.Get().lookup(selID)
	}

	// 宽面板下左侧渲染 8px 可拖拽分栏缝（同步支持键盘左右方向键微调宽度 360–720px）。
	ui.Show(func() bool { return !narrowMemo.Get() }, func() {
		buildTraceDetailResizer(st, bridge)
	})

	drawer := ui.Column().Key("diag-trace-detail").Style(
		s.Height(s.Fill), s.MinHeight(0), s.MinWidth(0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if narrowMemo.Get() {
				return s.Grow(1)
			}
			drawerW := statediag.ClampDetailWidth(bridge.detailWidth.Get())
			if panelW := panelWFn(); panelW > 0 {
				maxAvail := panelW - 320
				if maxAvail >= statediag.DetailMinWidth && drawerW > maxAvail {
					drawerW = maxAvail
				}
			}
			return s.Of(
				s.Width(drawerW), s.NoShrink(true),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(cur.LineSoft),
			)
		}),
	).Label(locales.DiagDetails)

	drawer.Children(func() {
		buildTraceDetailHead(st, bridge, lookupSelected, filteredMemo, ic)
		buildTraceDetailTabs(st, bridge)

		layout.NativeScroll("diag-trace-detail-scroll", st.DetailScrollState(), layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
		}, func() {
			c := ui.Current()
			ui.Column().Key("diag-trace-detail-body").Style(s.Width(s.Fill), s.Padding(theme.Space12), s.Gap(theme.Space10)).Children(func() {
				type traceDetailKey struct {
					tab      statediag.TraceDetailTab
					selID    string
					entrySig uint64
					locale   string
				}
				ui.DynamicOn(func() traceDetailKey {
					_ = bridge.rev.Get()
					tab := statediag.TraceDetailTab(bridge.detailTab.Get())
					selID := bridge.selectedID.Get()
					loc := c.Locale()
					if selID == "" {
						return traceDetailKey{tab: tab, locale: loc}
					}
					allSnap := allMemo.Get()
					entry, ok := allSnap.lookup(selID)
					if !ok {
						return traceDetailKey{tab: tab, selID: selID, locale: loc}
					}
					return traceDetailKey{
						tab:      tab,
						selID:    selID,
						entrySig: traceDetailContentSignature(st, entry, allSnap.entries),
						locale:   loc,
					}
				}, func(k traceDetailKey) {
					if k.selID == "" || k.entrySig == 0 {
						return
					}
					allSnap := ui.Untrack(allMemo.Get)
					entry, ok := allSnap.lookup(k.selID)
					if !ok {
						return
					}
					switch k.tab {
					case statediag.TraceTabInfo:
						buildDetailInfoTab(entry, host, ic)
					case statediag.TraceTabRaw:
						buildDetailRawTab(entry, host, ic)
					default:
						buildDetailContentTab(st, bridge, entry, allSnap.entries, host, ic)
					}
				})
			})
		})
	})
}

func diagFnvMixU64(h, v uint64) uint64 {
	const prime = 1099511628211
	h ^= v
	return h * prime
}

func diagFnvMixStr(h uint64, s string) uint64 {
	const prime = 1099511628211
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime
	}
	return diagFnvMixU64(h, 0xff)
}

func traceDetailContentSignature(st *statediag.TracePanelState, entry corediag.Entry, all []corediag.Entry) uint64 {
	h := uint64(14695981039346656037)
	h = diagFnvMixU64(h, uint64(entry.Seq))
	h = diagFnvMixStr(h, string(entry.Source))
	h = diagFnvMixStr(h, string(entry.Status))
	h = diagFnvMixStr(h, entry.Provider)
	h = diagFnvMixStr(h, entry.Model)
	h = diagFnvMixStr(h, entry.CallID)
	h = diagFnvMixStr(h, entry.RequestID)
	h = diagFnvMixU64(h, uint64(entry.StartedAt))
	h = diagFnvMixU64(h, uint64(entry.FinishedAt))
	h = diagFnvMixU64(h, uint64(entry.DurationMs))
	h = diagFnvMixStr(h, entry.Summary)
	h = diagFnvMixStr(h, entry.Input)
	h = diagFnvMixStr(h, entry.Output)
	h = diagFnvMixStr(h, entry.Detail)
	if entry.Usage != nil {
		h = diagFnvMixU64(h, uint64(entry.Usage.Input))
		h = diagFnvMixU64(h, uint64(entry.Usage.Output))
		h = diagFnvMixU64(h, uint64(entry.Usage.CacheRead))
		h = diagFnvMixU64(h, uint64(entry.Usage.CacheWrite))
		h = diagFnvMixU64(h, uint64(entry.Usage.CostUSD*1e6))
	}
	if entry.RequestID != "" && st.LoadedRequestID == entry.RequestID {
		h = diagFnvMixStr(h, st.LoadedRequestJSON)
	}
	if entry.RequestID != "" {
		h = diagFnvMixStr(h, st.LoadedRequestErr)
	}
	h = diagFnvMixU64(h, uint64(len(entry.Hooks)))
	for _, hk := range entry.Hooks {
		h = diagFnvMixStr(h, hk.Hook)
		h = diagFnvMixStr(h, hk.Inner)
		h = diagFnvMixU64(h, uint64(len(hk.Layers)))
		for _, layer := range hk.Layers {
			h = diagFnvMixStr(h, layer.Plugin)
			h = diagFnvMixU64(h, uint64(layer.Order))
			h = diagFnvMixStr(h, layer.Outcome)
			if layer.ChangedInput {
				h = diagFnvMixU64(h, 1)
			}
			if layer.ChangedOutput {
				h = diagFnvMixU64(h, 2)
			}
		}
	}
	related := statediag.RelatedEntries(all, entry)
	h = diagFnvMixU64(h, uint64(len(related)))
	for _, rel := range related {
		h = diagFnvMixStr(h, rel.ID)
		h = diagFnvMixU64(h, uint64(rel.Seq))
		h = diagFnvMixStr(h, string(rel.Source))
	}
	if h == 0 {
		return 1
	}
	return h
}

func buildTraceDetailResizer(st *statediag.TracePanelState, bridge *traceBridge) {
	pal := theme.Reader()
	var dragStartWinX float32

	sep := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "diag-trace-resizer",
		Role:       ui.RoleSeparator,
		Label:      locales.DiagResizeDetail,
		Tone:       primitive.ToneBare,
		Width:      8,
		ShrinkZero: true,
		Ref:        &st.DetailResizeFocus,
		ExtraStyle: []s.Attr{
			s.Height(s.Fill),
			s.Cursor(s.CursorResizeColumn),
			theme.HoverOf(pal),
		},
		OnClick: func() {
			st.FocusField = "trace-resizer"
			bridge.focusField.Set("trace-resizer")
		},
		Children: func(primitive.InteractiveState) {
			ui.Box().Style(
				s.Width(2), s.Height(s.Fill),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					bg := s.Transparent
					if bridge.detailResizing.Get() || (st.DetailResizeFocus.Valid() && st.DetailResizeFocus.Focused()) {
						bg = cur.Accent.Alpha(0.45)
					}
					return s.Of(s.Background(bg), s.GroupHover(s.Background(cur.Accent.Alpha(0.45))), theme.HoverAttr(cur.Animating))
				}),
			).IgnoreInput(true)
		},
	})
	sep.FocusBind(bridge.focusField, "trace-resizer")

	sep.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			st.DetailResizing = true
			st.DetailDragStartW = statediag.ClampDetailWidth(st.DetailWidth)
			st.DetailDragAccumX = 0
			dragStartWinX = ev.Window.X
			bridge.detailResizing.Set(true)
		case ui.PointerMove:
			if !st.DetailResizing {
				return
			}
			delta := ev.Window.X - dragStartWinX
			st.DetailDragAccumX = delta
			// 抽屉在右侧，向左拖动（delta < 0）加宽，向右拖动（delta > 0）收窄。
			next := st.SetDetailWidth(st.DetailDragStartW - delta)
			bridge.detailWidth.Set(next)
		case ui.PointerRelease, ui.PointerCancel:
			if st.DetailResizing {
				st.DetailResizing = false
				st.DetailDragAccumX = 0
				bridge.detailResizing.Set(false)
			}
		}
	})

	// 键盘左右方向键微调宽度：左键加宽 +20px，右键收窄 -20px，限位 360–720px。
	sep.OnShortcut(0, ui.KeyLeft, func() {
		next := st.StepDetailWidth(statediag.DetailStepWidth)
		bridge.detailWidth.Set(next)
	})
	sep.OnShortcut(0, ui.KeyRight, func() {
		next := st.StepDetailWidth(-statediag.DetailStepWidth)
		bridge.detailWidth.Set(next)
	})
}

func buildTraceDetailHead(
	st *statediag.TracePanelState,
	bridge *traceBridge,
	lookupSelected func() (corediag.Entry, bool),
	filteredMemo *ui.Memo[*traceEntriesSnapshot],
	ic Icons,
) {
	hasPrev := ui.NewMemo(func() bool {
		selID := bridge.selectedID.Get()
		return selID != "" && filteredMemo.Get().neighbor(selID, -1) != nil
	})
	hasNext := ui.NewMemo(func() bool {
		selID := bridge.selectedID.Get()
		return selID != "" && filteredMemo.Get().neighbor(selID, 1) != nil
	})

	ui.Row().Key("diag-trace-detail-head").Style(
		s.Width(s.Fill), s.Height(36), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space6), s.Align(s.Center),
	).Children(func() {
		action.IconButton(action.IconSpec{
			Key:      "diag-trace-detail-close",
			Icon:     ic.Back,
			Label:    locales.DiagCloseDetail,
			Tooltip:  locales.DiagCloseDetail,
			Size:     theme.HeightSM,
			IconSize: 14,
			OnClick:  bridge.clearSelection,
		})
		ui.Text(func() string {
			entry, ok := lookupSelected()
			if !ok {
				return ""
			}
			return fmt.Sprintf("#%d · %s", entry.Seq, diagSourceText(entry.Source))
		}).Style(
			s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.InkMuted })),
			s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
		)

		ui.Show(hasPrev, func() {
			action.IconButton(action.IconSpec{
				Key:      "diag-trace-detail-prev",
				Icon:     ic.Prev,
				Label:    locales.DiagPrevious,
				Tooltip:  locales.DiagPrevious,
				Size:     theme.HeightSM,
				IconSize: 14,
				OnClick: func() {
					if target := filteredMemo.Peek().neighbor(bridge.selectedID.Peek(), -1); target != nil {
						bridge.selectEntry(*target)
					}
				},
			})
		}, func() {
			action.IconButton(action.IconSpec{
				Key:      "diag-trace-detail-prev",
				Icon:     ic.Prev,
				Label:    locales.DiagPrevious,
				Tooltip:  locales.DiagPrevious,
				Size:     theme.HeightSM,
				IconSize: 14,
				Disabled: func() bool { return true },
			})
		})

		ui.Show(hasNext, func() {
			action.IconButton(action.IconSpec{
				Key:      "diag-trace-detail-next",
				Icon:     ic.Next,
				Label:    locales.DiagNext,
				Tooltip:  locales.DiagNext,
				Size:     theme.HeightSM,
				IconSize: 14,
				OnClick: func() {
					if target := filteredMemo.Peek().neighbor(bridge.selectedID.Peek(), 1); target != nil {
						bridge.selectEntry(*target)
					}
				},
			})
		}, func() {
			action.IconButton(action.IconSpec{
				Key:      "diag-trace-detail-next",
				Icon:     ic.Next,
				Label:    locales.DiagNext,
				Tooltip:  locales.DiagNext,
				Size:     theme.HeightSM,
				IconSize: 14,
				Disabled: func() bool { return true },
			})
		})
	})
}

func buildTraceDetailTabs(st *statediag.TracePanelState, bridge *traceBridge) {
	pal := theme.Reader()
	ui.Row().Key("diag-trace-detail-tabs").Style(
		s.Width(s.Fill), s.NoShrink(true),
		s.Padding(0, theme.Space8, theme.Space6, theme.Space8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		form.SegmentedOptions("diag-trace-detail-seg", bridge.detailTab, []form.SegmentedOption{
			{Label: locales.DiagTabContent},
			{Label: locales.DiagTabInfo},
			{Label: locales.DiagTabRaw},
		}, true, func(tab int) {
			st.DetailTab = statediag.TraceDetailTab(tab)
			st.DetailScrollState().ScrollTo(0, 0)
		})
	})
}

func buildDetailContentTab(
	st *statediag.TracePanelState,
	bridge *traceBridge,
	entry corediag.Entry,
	all []corediag.Entry,
	host TraceHost,
	ic Icons,
) {
	pal := theme.Reader()
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	if entry.Summary != "" {
		ui.Text(entry.Summary).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
	}

	inputText := entry.Input
	if inputText == "" && entry.RequestID != "" && st.LoadedRequestID == entry.RequestID {
		inputText = st.LoadedRequestJSON
	}
	if st.LoadedRequestErr != "" && entry.RequestID != "" {
		ui.Text(st.LoadedRequestErr).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
	}
	buildDetailCodeBlock("input", locales.DiagInput(), inputText, host, ic)
	buildDetailCodeBlock("output", locales.DiagOutput(), entry.Output, host, ic)
	buildDetailCodeBlock("detail", locales.DiagDetails(), entry.Detail, host, ic)
	buildHookLayersSection(entry.Hooks)

	related := statediag.RelatedEntries(all, entry)
	if len(related) > 0 {
		ui.Column().Key("diag-detail-related").Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
			ui.Text(locales.DiagRelated).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
			for _, raw := range related {
				other := raw
				relLabel := fmt.Sprintf("#%d · %s", other.Seq, diagSourceText(other.Source))
				action.RowSurface(primitive.ClickableBoxSpec{
					Key:     "diag-rel-" + other.ID,
					Label:   func() string { return relLabel },
					Tone:    primitive.ToneGhost,
					Radius:  primitive.RadiusSM,
					Height:  theme.HeightMD,
					Padding: s.Padding(0, theme.Space8),
					OnClick: func() { bridge.selectEntry(other) },
					Children: func(primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
							ui.Text(relLabel).Style(
								s.FontSize(theme.FontSmall), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
							)
							ui.Icon(ic.LinkJump).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true))
						})
					},
				})
			}
		})
	}
}
