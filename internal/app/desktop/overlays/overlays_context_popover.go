// overlays_context_popover.go 渲染上下文窗口用量弹层：零 ui.Dynamic 稳定分段条、双列图例、记忆文件展开与底部缓存复用统计。
package overlays

import (
	"fmt"
	"path/filepath"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	ctxSwatchSlotSize float32 = 10
	ctxTokenColWidth  float32 = 56
	ctxPctColWidth    float32 = 58
	ctxMainBarHeight  float32 = 6
	ctxMainBarGap     float32 = 2
	ctxCacheBarGap    float32 = 2
	ctxDimRowOpacity  float32 = 0.36
	ctxDimBarOpacity  float32 = 0.25
)

type ctxSwatchKind uint8

const (
	ctxSwatchSquare ctxSwatchKind = iota
	ctxSwatchFreeSquare
	ctxSwatchCircle
)

type ctxUsageSnap struct {
	info        state.ContextUsageInfo
	ok          bool
	cacheReused int
	newInput    int
	stepTotal   int
}

type ctxPopoverView struct {
	c               *ui.Context
	r               ui.Reader[theme.Palette]
	reducedFn       func() bool
	usage           *ui.Memo[ctxUsageSnap]
	onOpenFile      func(path, title string)
	activeMain      *ui.Signal[string]
	activeCache     *ui.Signal[string]
	memoryFilesOpen *ui.Signal[bool]
}

func (a *view) buildContextPopoverFor(win *state.WindowScope, ps *state.PaneScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if ps == nil {
		ps = win.ActivePaneScope()
	}
	if ps == nil || !ps.ContextOpen {
		return
	}
	resolveUsage := func() (state.ContextUsageInfo, bool) {
		sid := ""
		if ps.Pane != nil {
			sid = ps.Pane.SessionID
		}
		if sid == "" && !win.Popout {
			sid = a.app.ActiveSessionID()
		}
		if sid != "" && a.host.ContextUsageForSession != nil {
			return a.host.ContextUsageForSession(sid)
		}
		if a.host.CurrentContextUsage != nil {
			return a.host.CurrentContextUsage()
		}
		return state.ContextUsageInfo{}, false
	}
	if _, ok := resolveUsage(); !ok {
		ps.ContextOpen = false
		ps.SyncContextPopoverSignals()
		if win.AnchorPaneID == ps.PaneID {
			win.ClearAnchorPane()
		}
		return
	}
	c := ui.Current()
	r := theme.Reader()
	reducedOf := theme.ReducedOf(r)
	reducedFn := func() bool { return a.app.WatchReduceMotion() || reducedOf() }
	activeMain := ui.NewSignal("")
	activeCache := ui.NewSignal("")
	memoryFilesOpen := ui.NewSignal(false)

	overlay.Popover(overlay.PopoverSpec{
		Key:       ps.ScopedOverlayKey("context-popover"),
		Column:    ps.PaneHandle(),
		Anchor:    ps.AnchorButtonHandle(func(pane *state.ChatPane) ui.Element { return pane.ContextBtnHandle }),
		Placement: overlay.PlacementTop,
		Align:     overlay.AlignCenter,
		Width:     overlay.PopoverWidthPanel,
		MaxHeight: 520,
		Surface:   overlay.SurfacePanel,
		Role:      ui.RoleDialog,
		Label:     func() string { return ui.Untrack(locales.ContextMenuLabel) },
		OnClose: func() {
			ps.ContextOpen = false
			if win.AnchorPaneID == ps.PaneID {
				win.ClearAnchorPane()
			}
			ps.SyncContextPopoverSignals()
		},
		Body: func(_ ui.Element) {
			paneSig := ps.PaneSignals()
			var lastSnap ctxUsageSnap
			usageMemo := ui.NewMemoFunc(func() ctxUsageSnap {
				_ = a.app.Signals.Watch(kit.DomainChat)
				_ = a.app.Signals.Watch(kit.DomainComposer)
				_ = a.app.Signals.Watch(kit.DomainSettings)
				_ = paneSig.ContextMenuOpen.Get()
				info, ok := resolveUsage()
				if !ok {
					if lastSnap.ok && !ps.ContextOpen {
						return lastSnap
					}
					return ctxUsageSnap{}
				}
				snap := ctxUsageSnap{info: info, ok: true}
				if info.Measured {
					snap.cacheReused = max(0, info.CacheRead)
					snap.newInput = max(0, info.Input+info.CacheWrite)
					snap.stepTotal = snap.cacheReused + snap.newInput
				}
				lastSnap = snap
				return snap
			}, nil)
			v := &ctxPopoverView{
				c: c, r: r, reducedFn: reducedFn, usage: usageMemo,
				activeMain: activeMain, activeCache: activeCache, memoryFilesOpen: memoryFilesOpen,
				onOpenFile: func(path, title string) {
					if a.host.OpenMemoryFilePreview != nil {
						ps.ContextOpen = false
						if win.AnchorPaneID == ps.PaneID {
							win.ClearAnchorPane()
						}
						ps.SyncContextPopoverSignals()
						a.host.OpenMemoryFilePreview(path, title)
					}
				},
			}
			ui.Show(func() bool { return usageMemo.Get().ok }, v.render)
		},
	})
}

func (v *ctxPopoverView) render() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(16, 8, 14, 8), s.Gap(theme.Space12)).Children(func() {
		v.renderSummaryHeader()
		v.renderLegendList()
		ui.Show(func() bool {
			snap := v.usage.Get()
			return snap.info.Measured && snap.stepTotal > 0
		}, v.renderCacheSection)
		ui.Show(func() bool { return v.usage.Get().info.Ratio >= 0.80 }, func() {
			ui.Box().Key("ctx-near-limit").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, 8, 0, 8),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				ui.Text(locales.ContextNearLimit).Style(
					s.FontSize(theme.FontCaption),
					s.TextColor(theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.Warning })),
				)
			})
		})
	})
}

func (v *ctxPopoverView) renderSummaryHeader() {
	inkCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMutedCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 8), s.Gap(theme.Space6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(locales.ContextWindowTitle).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMutedCol), s.SingleLine(true))
			ui.Spacer()
			ui.Show(func() bool { return v.usage.Get().info.CompactionCount > 0 }, func() {
				ui.Box().Key("ctx-compact-badge").Style(
					s.Height(20), s.Padding(0, 8), s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
					s.Background(theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.Ink.Alpha(theme.Lerp(0.06, 0.08, cur.DarkMix)) })),
				).Children(func() {
					ui.Text(func() string {
						return locales.ContextCompactedCount(v.usage.Get().info.CompactionCount)
					}).Style(
						s.FontSize(theme.FontMicro), s.TextColor(inkMutedCol), s.FontFeatures("tnum"), s.SingleLine(true),
					)
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Baseline), s.Gap(theme.Space8)).Children(func() {
			ui.Text(func() string {
				pctText := fmt.Sprintf("%.1f", min(max(v.usage.Get().info.Ratio, 0), 1)*100)
				return locales.ContextUsedPercentDecimal(pctText)
			}).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(inkCol), s.FontFeatures("tnum"), s.SingleLine(true))
			ui.Spacer()
			ui.Text(func() string {
				info := v.usage.Get().info
				return fmt.Sprintf("%s / %s", kit.FormatTokens(info.UsedTokens), kit.FormatTokens(info.WindowTotal))
			}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMutedCol), s.FontFeatures("tnum"), s.SingleLine(true))
		})
		barWrap := ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space4, 0, 0, 0))
		barWrap.OnPointerMove(func(x, _ float32) {
			info := v.usage.Peek().info
			segs := buildMainBarSegments(info, v.r.Peek())
			if key, hit := display.HitTestSegmentedBar(barWrap.Bounds().W, ctxMainBarGap, float32(max(1, info.WindowTotal)), segs, x); hit {
				v.activeMain.Set(key)
			} else {
				v.activeMain.Set("free")
			}
		})
		barWrap.OnHover(func(in bool) {
			if !in {
				v.activeMain.Set("")
			}
		})
		barWrap.Children(func() {
			v.buildReactiveSegmentedBar("ctx-pop-segbar", ctxMainBarHeight, ctxMainBarGap,
				func() float32 { return float32(max(1, v.usage.Peek().info.WindowTotal)) },
				func(cur theme.Palette) []display.BarSegment { return buildMainBarSegments(v.usage.Peek().info, cur) },
				func(cur theme.Palette, active string) s.Color {
					trackAlpha := theme.Lerp(0.09, 0.11, cur.DarkMix)
					if active == "free" {
						trackAlpha = theme.Lerp(0.18, 0.22, cur.DarkMix)
					}
					return cur.Ink.Alpha(trackAlpha)
				}, v.activeMain)
		})
	})
}

func (v *ctxPopoverView) renderLegendList() {
	segKeysMemo := ui.NewMemoFunc(func() []string {
		segs := v.usage.Get().info.Segments
		if len(segs) == 0 {
			return []string{"used"}
		}
		out := make([]string, len(segs))
		for i, seg := range segs {
			out[i] = seg.Key
		}
		return out
	}, slices.Equal)
	tokensForKey := func(segKey string) int {
		info := v.usage.Get().info
		if segKey == "used" && len(info.Segments) == 0 {
			return info.UsedTokens
		}
		for _, seg := range info.Segments {
			if seg.Key == segKey {
				return seg.Tokens
			}
		}
		return 0
	}
	totalFn := func() int { return v.usage.Get().info.WindowTotal }

	ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
		ui.For(segKeysMemo, func(k string) string { return k }, func(segKey string) {
			if segKey == "memoryFiles" {
				v.renderMemoryFilesSegment(func() int { return tokensForKey("memoryFiles") }, totalFn)
				return
			}
			colorKey := segKey
			if segKey == "used" {
				colorKey = "messages"
			}
			v.renderMetricRow("ctx-seg-"+segKey, ctxSwatchSquare,
				func(cur theme.Palette) s.Color { return kit.ContextSegmentColor(colorKey, cur) },
				func(m locales.Messages) string {
					if segKey == "used" {
						return m.ContextUsedLabel()
					}
					return popoverSegmentLabel(m, segKey)
				},
				func() int { return tokensForKey(segKey) }, totalFn, v.activeMain, segKey)
		})
		v.renderMetricRow("ctx-seg-free", ctxSwatchFreeSquare, nil,
			func(m locales.Messages) string { return m.ContextSegFree() },
			func() int {
				info := v.usage.Get().info
				return max(0, info.WindowTotal-info.UsedTokens)
			}, totalFn, v.activeMain, "free")
	})
}

func (v *ctxPopoverView) renderCacheSection() {
	stepTotalFn := func() int { return v.usage.Get().stepTotal }
	ui.Column().Key("ctx-cache-section").Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, 8)).Children(func() {
			barWrap := ui.Box().Style(
				s.Width(s.Fill), s.Padding(theme.Space10, 0, 0, 0),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			)
			barWrap.OnPointerMove(func(x, _ float32) {
				snap := v.usage.Peek()
				segs := buildCacheBarSegments(snap, v.r.Peek())
				if key, hit := display.HitTestSegmentedBar(barWrap.Bounds().W, ctxCacheBarGap, float32(max(1, snap.stepTotal)), segs, x); hit {
					v.activeCache.Set(key)
				} else {
					v.activeCache.Set("")
				}
			})
			barWrap.OnHover(func(in bool) {
				if !in {
					v.activeCache.Set("")
				}
			})
			barWrap.Children(func() {
				v.buildReactiveSegmentedBar("ctx-pop-cachebar", ctxMainBarHeight, ctxCacheBarGap,
					func() float32 { return float32(max(1, v.usage.Peek().stepTotal)) },
					func(cur theme.Palette) []display.BarSegment { return buildCacheBarSegments(v.usage.Peek(), cur) },
					func(cur theme.Palette, _ string) s.Color { return cur.Ink.Alpha(0.10) },
					v.activeCache)
			})
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
			v.renderMetricRow("ctx-cache-reuse", ctxSwatchCircle,
				func(cur theme.Palette) s.Color { return kit.ContextSegmentColor("cacheReuse", cur) },
				locales.Messages.ContextCacheReuse,
				func() int { return v.usage.Get().cacheReused }, stepTotalFn, v.activeCache, "cacheReuse")
			v.renderMetricRow("ctx-cache-new", ctxSwatchCircle,
				func(cur theme.Palette) s.Color { return kit.ContextSegmentColor("newInput", cur) },
				locales.Messages.ContextNewInput,
				func() int { return v.usage.Get().newInput }, stepTotalFn, v.activeCache, "newInput")
		})
	})
}

func (v *ctxPopoverView) renderMetricRow(
	key string, kind ctxSwatchKind, colFn func(theme.Palette) s.Color,
	labelFn func(locales.Messages) string, tokensFn, totalFn func() int,
	activeSig *ui.Signal[string], selfKey string,
) {
	v.renderMetricRowEl(key, kind, colFn, labelFn, tokensFn, totalFn, activeSig, selfKey, nil)
}

func (v *ctxPopoverView) renderMetricRowEl(
	key string, kind ctxSwatchKind, colFn func(theme.Palette) s.Color,
	labelFn func(locales.Messages) string, tokensFn, totalFn func() int,
	activeSig *ui.Signal[string], selfKey string, expandableFn func() bool,
) ui.Element {
	controlCursor := theme.ControlCursor()

	opAnim := anim.AnimateToOrJump(func() float32 {
		act := activeSig.Get()
		if act != "" && act != selfKey {
			return ctxDimRowOpacity
		}
		return 1
	}, anim.HoverFadeAnimation(), v.reducedFn)

	inkCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMutedCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	row := ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(5, 8),
		s.Align(s.Center), s.Gap(theme.Space8),
		ui.LiveOpacity(opAnim),
		s.Dynamic(func() s.Attr {
			if expandableFn != nil && expandableFn() {
				return s.Cursor(controlCursor())
			}
			return s.Attr{}
		}),
		theme.StyleOf(v.r, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if activeSig.Get() == selfKey {
				bg = cur.Ink.Alpha(theme.Lerp(0.06, 0.085, cur.DarkMix))
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), theme.HoverAttr(cur.Animating))
		}),
	)
	row.OnHover(func(in bool) {
		if in {
			activeSig.Set(selfKey)
		} else if activeSig.Peek() == selfKey {
			activeSig.Set("")
		}
	})

	row.Children(func() {
		buildContextSwatch(v.r, kind, colFn)
		ui.Text(func() string { return labelFn(locales.In(v.c.Locale())) }).Style(
			s.FontSize(theme.FontControl), s.TextColor(inkCol), s.SingleLine(true),
		)
		if expandableFn != nil {
			ui.Show(expandableFn, func() {
				ui.Icon(func() *ui.SVG {
					if v.memoryFilesOpen.Get() {
						return icons.ChevronDown
					}
					return icons.Chevron
				}).Style(s.Width(12), s.Height(12), s.TextColor(inkFaintCol), s.NoShrink(true))
			})
		}
		ui.Spacer()
		ui.Row().Style(s.Width(ctxTokenColWidth), s.Justify(s.End), s.NoShrink(true)).Children(func() {
			ui.Text(func() string { return kit.FormatTokens(tokensFn()) }).Style(
				s.FontSize(theme.FontSmall), s.TextColor(inkMutedCol),
				s.FontFeatures("tnum"), s.SingleLine(true),
			)
		})
		ui.Row().Style(s.Width(ctxPctColWidth), s.Justify(s.End), s.NoShrink(true)).Children(func() {
			ui.Text(func() string { return formatContextPercent(tokensFn(), totalFn()) }).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold),
				s.TextColor(inkCol), s.FontFeatures("tnum"), s.SingleLine(true),
			)
		})
	})
	return row
}

func (v *ctxPopoverView) renderMemoryFilesSegment(tokensFn, totalFn func() int) {
	controlCursor := theme.ControlCursor()

	hasFiles := func() bool { return len(v.usage.Get().info.MemoryFiles) > 0 }
	row := v.renderMetricRowEl("ctx-seg-memoryFiles", ctxSwatchSquare,
		func(cur theme.Palette) s.Color { return kit.ContextSegmentColor("memoryFiles", cur) },
		func(m locales.Messages) string { return popoverSegmentLabel(m, "memoryFiles") },
		tokensFn, totalFn, v.activeMain, "memoryFiles", hasFiles)
	row.OnClick(func() {
		if len(v.usage.Peek().info.MemoryFiles) > 0 {
			v.memoryFilesOpen.Set(!v.memoryFilesOpen.Peek())
		}
	})
	pathsMemo := ui.NewMemoFunc(func() []string {
		files := v.usage.Get().info.MemoryFiles
		out := make([]string, len(files))
		for i, f := range files {
			out[i] = f.Path
		}
		return out
	}, slices.Equal)
	inkMutedCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(v.r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Show(func() bool { return v.memoryFilesOpen.Get() && hasFiles() }, func() {
		ui.Column().Key("ctx-mem-files").Style(s.Width(s.Fill), s.Padding(2, 2, 4, 22), s.Gap(2)).Children(func() {
			ui.For(pathsMemo, func(p string) string { return p }, func(filePath string) {
				fRow := ui.Row().Key("ctx-mf-"+filePath).Style(
					s.Width(s.Fill), s.Padding(3, 6), s.Align(s.Center), s.Gap(theme.Space6), s.Cursor(controlCursor),
					theme.StyleOf(v.r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
					}),
				)
				theme.AttachTooltip(fRow, filePath, theme.TooltipTop)
				fRow.OnClick(func() {
					if v.onOpenFile != nil {
						v.onOpenFile(filePath, filepath.Base(filePath))
					}
				})
				fRow.Children(func() {
					ui.Text(kit.ShortenHomePath(filePath)).Style(
						s.FontSize(theme.FontMicro), s.TextColor(inkMutedCol),
						s.Grow(1), s.MinWidth(0), s.SingleLine(true),
					).TruncateStart()
					ui.Text(func() string {
						for _, f := range v.usage.Get().info.MemoryFiles {
							if f.Path == filePath {
								return kit.FormatTokens(f.Tokens)
							}
						}
						return "0"
					}).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaintCol), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
				})
			})
		})
	})
}

func (v *ctxPopoverView) buildReactiveSegmentedBar(
	key string, h, gap float32, totalFn func() float32,
	segsFn func(theme.Palette) []display.BarSegment,
	trackColorFn func(theme.Palette, string) s.Color, activeSig *ui.Signal[string],
) {
	bar := ui.Box().Key(key).Style(
		s.Width(s.Fill), s.Height(h), s.Radius(h/2), s.Overflow(s.Clip),
		s.Background(func() s.Color { return trackColorFn(v.r.Get(), activeSig.Get()) }),
	)
	bar.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := v.r.Peek()
		segs := dimBarSegments(segsFn(cur), activeSig.Peek())
		paintSegmentedBarRects(painter, rect, gap, totalFn(), segs, cur.Accent)
	})
	theme.RepaintOn(bar, v.r)
	ui.Watch(activeSig.Get, func(_, _ string) {
		if bar.Valid() {
			bar.Repaint()
		}
	})
	ui.Effect(func() {
		_ = v.usage.Get()
		if bar.Valid() {
			bar.Repaint()
		}
	})
}
