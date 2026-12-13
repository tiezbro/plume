// index_page.go 渲染「设置 › 索引库与语言服务」页面主体（Satin 方案 A）：
// 简洁页头、工作区符号索引单卡（工作区切换 + 无框三栏统计 + 多色语言占比条 + 内嵌实时试搜栏）与 LSP 探测区块。
package searchindex

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/commands/symbols"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// BuildIndexPage 渲染「设置 › 索引库与语言服务」主体页面。
func BuildIndexPage(st *IndexState, host IndexHost) {
	if st == nil {
		return
	}
	st.ensureSignals()
	ui.OnCleanup(func() {
		st.cancelCopiedTimer()
	})
	ui.Watch(st.focusSig.Get, func(cur, _ string) {
		st.FocusField = cur
	})

	ic := host.Icons.Resolve()
	wsMemo := ui.NewMemo(func() string {
		_ = st.rev.Get()
		ws, _ := activeWorkspace(st, host)
		return ws
	})

	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Column().Key("index-settings-page").Style(s.Width(s.Fill), s.Gap(theme.Space20)).Children(func() {
		ui.Column().Key("index-header").Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
			ui.Text(locales.SidxIndexTitle).Style(s.FontSize(theme.FontH2), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(ink))
			ui.Text(locales.SidxIndexSubtitle).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
		})

		ui.DynamicOn(wsMemo.Get, func(wsRoot string) {
			_, wsName := activeWorkspace(st, host)
			ensureIndexLoaded(st, host, wsRoot)
			ensureLSPProbed(st, host, wsRoot)

			if wsRoot == "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "index-no-workspace",
					Tone:   feedback.BannerInfo,
					Icon:   ic.Folder,
					Detail: locales.SidxNoWorkspaceHint,
				})
			} else {
				type indexBannerKey struct {
					statsErr  string
					truncated bool
				}
				ui.DynamicOn(func() indexBannerKey {
					_ = st.rev.Get()
					return indexBannerKey{
						statsErr:  st.StatsError,
						truncated: st.HasStats && st.Stats.Truncated,
					}
				}, func(bk indexBannerKey) {
					if bk.statsErr != "" {
						feedback.Banner(feedback.BannerSpec{
							Key:    "index-stats-error",
							Tone:   feedback.BannerDanger,
							Icon:   ic.Alert,
							Detail: func() string { return bk.statsErr },
						})
					}
					if bk.truncated {
						feedback.Banner(feedback.BannerSpec{
							Key:    "index-truncated-banner",
							Tone:   feedback.BannerWarning,
							Icon:   ic.Alert,
							Title:  locales.SidxTruncatedTitle,
							Detail: locales.SidxTruncatedDetail,
						})
					}
				})
				buildWorkspaceIndexSection(st, host, wsRoot, wsName, ic)
			}

			buildLSPSection(st, host, wsRoot, ic)
		})
	})
}

func buildSectionTitle(r ui.Reader[theme.Palette], title func() string) {
	ui.Text(title).Style(
		s.FontSize(theme.FontSmall),
		s.FontWeight(s.Weight(theme.WeightMedium)),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		s.Padding(0, theme.Space2),
	)
}

func buildStatusDot(size float32, bg func() s.Color) {
	ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(size/2),
		s.Background(bg), s.NoShrink(true),
	)
}

func buildStatBigNumber(text string, ink func() s.Color) {
	ui.Text(text).Style(
		s.Font("monospace"), s.FontFeatures("tnum"),
		s.FontSize(17), s.FontWeight(s.Weight(theme.WeightSemibold)),
		s.TextColor(ink), s.SingleLine(true),
	)
}

func buildWorkspaceIndexSection(st *IndexState, host IndexHost, wsRoot, wsName string, ic Icons) {
	r := theme.Reader()
	ui.Column().Key("index-ws-section").Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		buildSectionTitle(r, locales.SidxIndexSectionTitle)
		ui.Column().Key("index-stats-card").Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			buildWorkspaceHeaderRow(st, host, wsRoot, wsName, ic)
			ui.DynamicOn(st.rev.Get, func(_ uint64) {
				buildStatsStrip(st)
				buildLanguageCoverage(st)
			})
			buildEmbeddedSearchFooter(st, host, wsRoot, ic)
		})
	})
}

func buildWorkspaceHeaderRow(st *IndexState, host IndexHost, wsRoot, wsName string, ic Icons) {
	r := theme.Reader()
	ui.Row().Key("index-ws-toolbar").Style(
		s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16),
		s.Align(s.Center), s.GapX(theme.Space12), s.GapY(theme.Space8), s.Wrap(true),
	).Children(func() {
		if len(host.Projects) > 1 {
			form.Select(form.SelectSpec{
				Key:     "index-ws-select",
				Value:   func() string { return wsName },
				Width:   240,
				Open:    st.projectMenuSig.Get,
				Ref:     &st.ProjectAnchor,
				OnClick: func() { st.setProjectMenu(!st.ProjectMenuOpen) },
			}).Label(locales.SidxWorkspaceLabel)
			ui.Spacer()
		} else {
			ui.Row().Style(s.Grow(1), s.Basis(200), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Icon(ic.Folder).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.NoShrink(true))
				ui.Text(wsName).Style(
					s.FontSize(theme.FontControl),
					s.FontWeight(s.Weight(theme.WeightMedium)),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.SingleLine(true), s.NoShrink(true),
				)
				ui.Text(wsRoot).Style(
					s.Font("monospace"),
					s.FontSize(theme.FontLabel),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
				)
			})
		}

		ui.DynamicOn(func() bool {
			_ = st.rev.Get()
			return st.Rebuilding
		}, func(rebuilding bool) {
			rebuildLabel := locales.SidxRebuildAction
			if rebuilding {
				rebuildLabel = locales.SidxRebuildingAction
			}
			action.Button(action.ButtonSpec{
				Key:      "index-rebuild-btn",
				Label:    rebuildLabel,
				Icon:     ic.Refresh,
				Tone:     action.ToneOutline,
				Size:     action.SizeMD,
				Disabled: func() bool { return wsRoot == "" || rebuilding },
				OnClick:  func() { _ = RebuildIndex(st, host, wsRoot) }, // 错误写入 st.StatsError 横幅。
			})
		})
	})
}

func buildStatsStrip(st *IndexState) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	cacheText, cacheSub := locales.SidxCacheColdText, locales.SidxCacheColdSub
	cacheDotFn := inkFaint
	if st.HasStats {
		if st.Stats.CacheHit {
			cacheText, cacheSub = locales.SidxCacheHitText, locales.SidxCacheHitSub
			cacheDotFn = theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })
		} else {
			cacheText, cacheSub = locales.SidxCacheReadyText, locales.SidxCacheReadySub
			cacheDotFn = theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
		}
	}
	pct := 0
	if symbols.MaxSymbols > 0 && st.Stats.SymbolCount > 0 {
		pct = min(100, int(math.Round(float64(st.Stats.SymbolCount)*100/float64(symbols.MaxSymbols))))
	}
	skippedLarge, skippedBinary := st.Stats.SkippedLarge, st.Stats.SkippedBinary

	ui.Row().Key("index-stats-strip").Style(
		s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16),
		s.GapX(theme.Space16), s.GapY(theme.Space10), s.Wrap(true),
		s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		s.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		ui.Column().Key("index-stat-files").Style(s.Grow(1), s.Basis(130), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Text(locales.SidxStatFilesLabel).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.SingleLine(true))
			buildStatBigNumber(formatGroupedInt(st.Stats.FileCount), ink)
			ui.Text(func() string {
				return locales.SidxSkippedSummary(skippedLarge, skippedBinary)
			}).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true), s.Ellipsis("…"))
		})

		ui.Column().Key("index-stat-symbols").Style(s.Grow(1), s.Basis(150), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Text(locales.SidxStatSymbolsLabel).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.SingleLine(true))
			ui.Row().Style(s.Align(s.Baseline), s.Gap(theme.Space4)).Children(func() {
				buildStatBigNumber(formatGroupedInt(st.Stats.SymbolCount), ink)
				ui.Text("/ "+formatGroupedInt(symbols.MaxSymbols)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true))
			})
			ui.Text(func() string { return locales.SidxCapacitySummary(pct) }).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true))
		})

		ui.Column().Key("index-stat-cache").Style(s.Grow(1), s.Basis(120), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Text(locales.SidxStatCacheLabel).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.SingleLine(true))
			ui.Row().Style(s.Height(22), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				buildStatusDot(6, cacheDotFn)
				ui.Text(cacheText).Style(s.FontSize(theme.FontControl), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(ink), s.SingleLine(true))
			})
			ui.Text(cacheSub).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true), s.Ellipsis("…"))
		})
	})
}

func buildLanguageCoverage(st *IndexState) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Column().Key("index-lang-dist").Style(s.Width(s.Fill), s.Padding(0, theme.Space16, theme.Space12, theme.Space16), s.Gap(theme.Space8)).Children(func() {
		if !st.HasStats || len(st.Stats.ByLanguage) == 0 {
			ui.Text(locales.SidxNoLanguagesHint).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
			return
		}
		type langPair struct {
			Lang  string
			Count int
		}
		pairs := make([]langPair, 0, len(st.Stats.ByLanguage))
		total := 0
		for k, v := range st.Stats.ByLanguage {
			if v > 0 {
				pairs = append(pairs, langPair{Lang: k, Count: v})
				total += v
			}
		}
		if total == 0 {
			ui.Text(locales.SidxNoLanguagesHint).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
			return
		}
		sort.Slice(pairs, func(i, j int) bool {
			if pairs[i].Count != pairs[j].Count {
				return pairs[i].Count > pairs[j].Count
			}
			return pairs[i].Lang < pairs[j].Lang
		})

		curPal := r.Peek()
		segments := make([]display.BarSegment, 0, len(pairs))
		for _, item := range pairs {
			segments = append(segments, display.BarSegment{Key: item.Lang, Value: float32(item.Count), Color: indexLanguageColor(item.Lang, curPal)})
		}
		display.SegmentedBar(display.SegmentedBarSpec{
			Key: "index-lang-bar", Height: 6, Gap: 2, TrackColor: curPal.Elevated, Total: float32(total), Segments: segments,
		})

		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.GapX(theme.Space12), s.GapY(theme.Space4)).Children(func() {
			for _, item := range pairs {
				langKey := item.Lang
				pct := float64(item.Count) * 100 / float64(total)
				ui.Row().Key("index-lang-"+langKey).Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					buildStatusDot(6, theme.ColorOf(r, func(cur theme.Palette) s.Color { return indexLanguageColor(langKey, cur) }))
					ui.Text(indexLanguageLabel(langKey)).Style(s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.SingleLine(true))
					ui.Textf("%s (%.1f%%)", formatGroupedInt(item.Count), pct).Style(
						s.Font("monospace"), s.FontFeatures("tnum"),
						s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true),
					)
				})
			}
		})
	})
}

func buildEmbeddedSearchFooter(st *IndexState, host IndexHost, wsRoot string, ic Icons) {
	c := ui.Current()
	winSize := c.Size()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	inputFocused := ui.NewSignal(false)
	boxHovered := ui.NewSignal(false)

	ui.Column().Key("index-trysearch-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16, theme.Space12, theme.Space16), s.Gap(theme.Space8), s.BorderWidth(1, 0, 0, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Elevated.Alpha(theme.Lerp(0.32, 0.28, cur.DarkMix))), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		box := ui.Row().Key("index-search-box").Style(
			s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space10), s.Gap(theme.Space6), s.Align(s.Center), s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				return s.Of(
					s.Radius(cur.RBtn),
					s.Background(cur.Input),
					s.BorderColor(fieldBorder(cur, inputFocused.Get(), boxHovered.Get())),
					theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
				)
			}),
		).OnHover(func(in bool) { boxHovered.Set(in) })
		box.Children(func() {
			ui.Icon(ic.Search).Style(s.Width(14), s.Height(14), s.TextColor(inkFaint), s.NoShrink(true))
			in := ui.TextInputBase(st.querySig).
				Placeholder(locales.SidxTrySearchPlaceholder).
				OnChange(func() {
					st.Query = st.querySig.Peek()
					_ = RunInteractiveSearch(st, host, wsRoot) // 提示与错误由界面内联展示。
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEscape {
						st.setFocus("")
						return true
					}
					if k.Mods == 0 && k.Key == ui.KeyEnter {
						st.Query = st.querySig.Peek()
						_ = RunInteractiveSearch(st, host, wsRoot) // 提示与错误由界面内联展示。
						return true
					}
					return false
				})
			in.Key("index-search-in").Ref(&st.SearchHandle).FocusBind(st.focusSig, "index-query").
				OnFocus(func(on bool) { inputFocused.Set(on) }).Label(locales.SidxTrySearchTitle).
				Style(s.PlaceholderColor(inkFaint), s.Font("monospace"), s.FontSize(theme.FontControl), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })

			ui.Show(func() bool { return st.querySig.Get() != "" }, func() {
				action.IconButton(action.IconSpec{
					Key:      "index-search-clear",
					Icon:     ic.Close,
					Label:    func() string { return "清空试搜词" },
					Size:     18,
					IconSize: 11,
					OnClick: func() {
						st.setQuery("")
						_ = RunInteractiveSearch(st, host, wsRoot)
					},
				})
			})
			ui.Show(func() bool {
				if st.querySig.Get() != "" {
					return false
				}
				w := winSize.Get().Width
				return w <= 0 || w >= 560
			}, func() {
				ui.Text(locales.SidxSearchLiveHint).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
			})
		})

		ui.DynamicOn(st.resultRev.Get, func(_ uint64) {
			if st.QueryHint != "" {
				ui.Text(st.QueryHint).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })))
			}
			if st.SearchError != "" {
				ui.Text(st.SearchError).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })))
			}
			if st.HasResult {
				buildSearchResultsList(st.Result, host, wsRoot)
			}
		})
	})
}

func buildSearchResultsList(res symbols.SearchResult, host IndexHost, wsRoot string) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	if len(res.Hits) == 0 {
		ui.Text(locales.SidxSearchNoResults).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
		return
	}
	ui.Column().Key("index-search-results").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		ui.Text(searchMatchSummaryText(len(res.Hits), res.TotalMatches)).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
		ui.Column().Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Gap(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
			}),
		).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
			for idx, raw := range res.Hits {
				sym := raw.Symbol
				loc := fmt.Sprintf("%s:%d", sym.File, sym.Line)
				symTitle := sym.Name
				if sym.Container != "" {
					symTitle = sym.Container + "." + sym.Name
				}
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:       fmt.Sprintf("index-hit-%d-%s-%d", idx, sym.File, sym.Line),
					Label:     func() string { return fmt.Sprintf("%s %s", symTitle, loc) },
					Tone:      primitive.ToneBare,
					Radius:    primitive.RadiusNone,
					FillWidth: true,
					Padding:   s.Padding(theme.Space8, theme.Space12),
					ExtraStyle: []s.Attr{
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Hover(s.Background(cur.CardHover.Alpha(0.7))), theme.HoverAttr(cur.Animating))
						}),
					},
					OnClick: func() {
						if host.OnOpenFileAtLine != nil {
							target := sym.File
							if wsRoot != "" {
								target = filepath.Join(wsRoot, filepath.FromSlash(sym.File))
							}
							host.OnOpenFileAtLine(target, sym.Line)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
							display.Badge(display.BadgeSpec{
								Text: func() string { return string(sym.Kind) },
								Tone: kindBadgeTone(sym.Kind),
							})
							ui.Text(symTitle).Style(
								s.Font("monospace"), s.FontSize(theme.FontSmall),
								s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(ink),
								s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(40),
							)
							ui.Spacer()
							ui.Text(loc).Style(
								s.Font("monospace"), s.FontFeatures("tnum"),
								s.FontSize(theme.FontLabel), s.TextColor(inkMuted),
								s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
							)
						})
					},
				})
			}
		})
	})
}
