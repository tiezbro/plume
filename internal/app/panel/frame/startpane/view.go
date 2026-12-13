// view.go 渲染右侧面板「开始」页的居中主界面：胶囊搜索/网址框 + ⋮ 按钮、快捷入口与插件扩展行。
package startpane

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	startPaneMaxWidth float32 = 480
	omniboxHeight     float32 = 36
	omniboxRadius     float32 = 18
	sectionRowHeight  float32 = 30
	quickRowHeight    float32 = theme.HeightLG
)

func resolveStartPaneRev(host Host) (*ui.Signal[uint64], func()) {
	rev := host.Revision
	if rev == nil {
		rev = ui.NewSignal[uint64](0)
	}
	notify := func() {
		if host.OnNotify != nil {
			host.OnNotify()
		}
		if host.Revision == nil || host.OnNotify == nil {
			rev.Set(rev.Peek() + 1)
		}
	}
	return rev, notify
}

// Build 渲染水平居中的右侧面板「开始」页内容区。
func Build(st *state.StartPaneState, data ViewData, host Host) {
	if st == nil {
		return
	}
	c := ui.Current()
	lblFn := func() Labels { return LabelsFor(c.Locale()) }
	rev, notify := resolveStartPaneRev(host)
	querySig := ui.NewSignal(st.Query)

	firstWatch := true
	ui.Watch(rev.Get, func(_, _ uint64) {
		if firstWatch {
			firstWatch = false
			return
		}
		if st.Query != querySig.Peek() {
			querySig.Set(st.Query)
		}
	})

	scrollSt := data.Scroll
	if scrollSt == nil {
		scrollSt = ui.NewScrollState()
	}

	resolveData := func(locale string) ViewData {
		if data.DataForLocale != nil {
			return data.DataForLocale(locale)
		}
		return data
	}

	layout.NativeScroll(data.ScrollKey, scrollSt, layout.NativeScrollOptions{
		TopInset:    6,
		BottomInset: func() float32 { return 10 },
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Column().Key(data.KeyPrefix+"panel-start-inner").Style(
				s.Width(s.Fill), s.MaxWidth(startPaneMaxWidth),
				s.Padding(theme.Space16, theme.Space16, theme.Space24, theme.Space16),
				s.Gap(theme.Space2),
			).Children(func() {
				buildSearchHeader(st, data, resolveData, lblFn, querySig, rev, notify, host)

				ui.Box().Style(s.Height(theme.Space6), s.NoShrink(true))

				quickMemo := ui.NewMemoFunc(func() []QuickEntry {
					_ = rev.Get()
					curData := resolveData(c.Locale())
					return FilterQuickEntries(curData.Quick, curData.PluginItems, querySig.Get())
				}, func(a, b []QuickEntry) bool {
					if len(a) != len(b) {
						return false
					}
					for i := range a {
						if a[i].Key != b[i].Key || a[i].Title != b[i].Title || a[i].Description != b[i].Description || a[i].ShortcutHint != b[i].ShortcutHint {
							return false
						}
					}
					return true
				})
				ui.For(quickMemo.Get, func(item QuickEntry) string {
					return item.Key + "\x00" + item.Title
				}, func(item QuickEntry) {
					buildQuickEntries(data.KeyPrefix, []QuickEntry{item}, data.Reduced)
				})

				ui.Show(func() bool { return strings.TrimSpace(querySig.Get()) == "" }, func() {
					buildPluginsRow(st, data.KeyPrefix, lblFn, rev, notify, data.Reduced)
				})

				type startSectionsKey struct {
					query       string
					locale      string
					sectionsSig uint64
				}
				ui.DynamicOn(func() startSectionsKey {
					_ = rev.Get()
					query := querySig.Get()
					loc := c.Locale()
					lbl := LabelsFor(loc)
					curData := resolveData(loc)
					filteredQuick := FilterQuickEntries(curData.Quick, curData.PluginItems, query)
					filteredSec := BuildFilteredSections(curData.Sections, host.IsSectionHidden, query, lbl)
					return startSectionsKey{
						query:       query,
						locale:      loc,
						sectionsSig: startSectionsSignature(st, filteredQuick, filteredSec, strings.TrimSpace(query) != ""),
					}
				}, func(k startSectionsKey) {
					lbl := LabelsFor(k.locale)
					curData := resolveData(k.locale)
					filteredQuick := FilterQuickEntries(curData.Quick, curData.PluginItems, k.query)
					filteredSec := BuildFilteredSections(curData.Sections, host.IsSectionHidden, k.query, lbl)
					searching := strings.TrimSpace(k.query) != ""

					for _, sec := range filteredSec.Sections {
						buildDynamicSection(st, data.KeyPrefix, sec, lbl, searching, notify, data.Reduced)
					}

					if searching && len(filteredQuick) == 0 && len(filteredSec.Sections) == 0 {
						buildBrowserFallbackRow(data.KeyPrefix, k.query, lbl, host, data.Reduced)
					} else if !searching && filteredSec.HasAnyNonEmpty && len(filteredSec.Sections) == 0 && filteredSec.HiddenNonEmpty > 0 {
						buildAllHiddenBanner(data.KeyPrefix, lbl, host, notify)
					}
				})
			})
		})
	})
}

func startFnvMixU64(h, v uint64) uint64 {
	const prime = 1099511628211
	h ^= v
	return h * prime
}

func startFnvMixStr(h uint64, s string) uint64 {
	const prime = 1099511628211
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime
	}
	return startFnvMixU64(h, 0xff)
}

func startSectionsSignature(st *state.StartPaneState, filteredQuick []QuickEntry, filteredSec FilteredResult, searching bool) uint64 {
	h := uint64(14695981039346656037)
	if len(filteredQuick) == 0 {
		h = startFnvMixU64(h, 1)
	}
	if filteredSec.HasAnyNonEmpty {
		h = startFnvMixU64(h, 2)
	}
	h = startFnvMixU64(h, uint64(filteredSec.HiddenNonEmpty))
	h = startFnvMixU64(h, uint64(len(filteredSec.Sections)))
	for _, sec := range filteredSec.Sections {
		expanded := searching || st.IsExpanded(string(sec.ID))
		h = startFnvMixStr(h, string(sec.ID))
		h = startFnvMixU64(h, uint64(sec.Count()))
		if sec.Running {
			h = startFnvMixU64(h, 3)
		}
		if expanded {
			h = startFnvMixU64(h, 4)
		}
		h = startFnvMixStr(h, sec.ViewAllLabel)
		if sec.OnViewAll != nil {
			h = startFnvMixU64(h, 5)
		}
		visible := sec.Items
		if !expanded && len(visible) > DefaultPreviewLimit {
			visible = visible[:DefaultPreviewLimit]
		} else if len(visible) > MaxExpandedItems {
			visible = visible[:MaxExpandedItems]
		}
		h = startFnvMixU64(h, uint64(len(visible)))
		for _, item := range visible {
			h = startFnvMixStr(h, item.Key)
			h = startFnvMixStr(h, item.Title)
			h = startFnvMixStr(h, item.Subtitle)
			h = startFnvMixStr(h, item.Trailing)
			h = startFnvMixStr(h, item.Tooltip)
			h = startFnvMixU64(h, uint64(item.Tone))
			if item.Running {
				h = startFnvMixU64(h, 6)
			}
		}
	}
	return h
}

func buildSearchHeader(
	st *state.StartPaneState,
	data ViewData,
	resolveData func(string) ViewData,
	lblFn func() Labels,
	querySig *ui.Signal[string],
	rev *ui.Signal[uint64],
	notify func(),
	host Host,
) {
	c := ui.Current()
	keyPrefix := data.KeyPrefix
	ui.Row().Key(keyPrefix+"panel-start-search-row").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			_, _ = form.TextField(form.TextFieldSpec{
				BoxKey:      keyPrefix + "panel-start-search-box",
				InputKey:    keyPrefix + "panel-start-search-input",
				ClearKey:    keyPrefix + "panel-start-search-clear",
				Value:       querySig,
				Label:       func() string { return lblFn().SearchPlaceholder },
				Placeholder: func() string { return lblFn().SearchPlaceholder },
				ClearLabel:  func() string { return lblFn().ClearSearch },
				PrefixIcon:  icons.Search,
				Height:      omniboxHeight,
				FontSize:    theme.FontBody,
				PadX:        theme.Space12,
				Radius:      omniboxRadius,
				CardBg:      true,
				FocusAccent: true,
				Clearable:   true,
				Ref:         &st.QueryHandle,
				OnChange: func(v string) {
					st.Query = v
					notify()
				},
				OnTextKey: func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEnter:
						curQ := k.Text()
						st.Query = curQ
						curLoc := ui.Untrack(c.Locale)
						curData := resolveData(curLoc)
						fq := FilterQuickEntries(curData.Quick, curData.PluginItems, curQ)
						fs := BuildFilteredSections(curData.Sections, host.IsSectionHidden, curQ, LabelsFor(curLoc))
						return HandleOmniboxSubmit(curQ, fq, fs.Sections, host)
					case ui.KeyEscape:
						if strings.TrimSpace(querySig.Peek()) != "" {
							st.Query = ""
							querySig.Set("")
							notify()
							return true
						}
					}
					return false
				},
			})
		})

		custLabelFn := func() string { return lblFn().CustomizeSections }
		action.IconButton(action.IconSpec{
			Key:      keyPrefix + "panel-start-customize-btn",
			Icon:     icons.MoreVertical,
			Label:    custLabelFn,
			Tooltip:  custLabelFn,
			Size:     30,
			IconSize: 15,
			Radius:   15,
			Active: func() bool {
				_ = rev.Get()
				return st.CustomizeMenuOpen
			},
			HasExpanded: true,
			ShrinkZero:  true,
			Ref:         &st.CustomizeBtnHandle,
			OnClick: func() {
				next := !st.CustomizeMenuOpen
				st.CloseMenus()
				st.CustomizeMenuOpen = next
				notify()
			},
		})
	})
}

func buildQuickEntries(
	keyPrefix string,
	entries []QuickEntry,
	reduced bool,
) {
	pal := theme.Reader()
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	for _, item := range entries {
		entry := item
		rowKey := keyPrefix + "panel-start-item-" + entry.Key
		row := ui.ButtonBase().Key(rowKey).Group().Label(entry.Title).Style(
			s.Width(s.Fill), s.Height(quickRowHeight),
			s.Padding(0, theme.Space10), s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RBtn), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)),
					theme.HoverAttr(cur.Animating),
				)
			}),
			theme.LivePressMotion(),
		)
		if entry.Description != "" {
			theme.AttachTooltip(row, entry.Description, theme.TooltipLeft)
		}

		row.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10)).Children(func() {
				ui.Box().Style(
					s.Width(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.TextColor(cur.Icon), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)),
							theme.HoverAttr(cur.Animating),
						)
					}),
				).Children(func() {
					action.AnimatedIconGroup(keyPrefix+"panel-start-ic-"+entry.Key, entry.Icon, 15, s.Color{})
				})
				ui.Text(entry.Title).Style(
					s.FontSize(theme.FontBody), s.FontWeight(theme.WeightRegular),
					s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				if entry.ShortcutHint != "" {
					ui.Text(entry.ShortcutHint).Style(
						s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(
								s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)), s.GroupPressed(s.TextColor(cur.InkMuted)),
								theme.HoverAttr(cur.Animating),
							)
						}),
					)
				}
			})
		})
		row.OnClick(func() {
			if entry.OnClick != nil {
				entry.OnClick()
			}
		})
	}
}

func buildPluginsRow(
	st *state.StartPaneState,
	keyPrefix string,
	lblFn func() Labels,
	rev *ui.Signal[uint64],
	notify func(),
	reduced bool,
) {
	pal := theme.Reader()
	pluginsOpen := ui.NewMemo(func() bool {
		_ = rev.Get()
		return st.PluginsMenuOpen
	})
	entryLabelFn := func() string { return lblFn().PluginsEntry }

	row := ui.ButtonBase().Key(keyPrefix+"panel-start-plugins-btn").Group().
		Label(entryLabelFn).Ref(&st.PluginsBtnHandle).Style(
		s.Width(s.Fill), s.Height(quickRowHeight),
		s.Padding(0, theme.Space10), s.Cursor(theme.ControlCursor()),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if pluginsOpen.Get() {
				bg = cur.Elevated
			}
			return s.Of(
				s.Radius(cur.RBtn), s.Background(bg),
				s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)),
				theme.HoverAttr(cur.Animating),
			)
		}),
		theme.LivePressMotion(),
	)

	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10)).Children(func() {
			ui.Box().Style(
				s.Width(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					col := cur.Icon
					if pluginsOpen.Get() {
						col = cur.Ink
					}
					return s.Of(s.TextColor(col), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
				}),
			).Children(func() {
				action.AnimatedIconGroup(keyPrefix+"panel-start-ic-plugins", icons.Puzzle, 15, s.Color{})
			})
			ui.Text(entryLabelFn).Style(
				s.FontSize(theme.FontBody), s.FontWeight(theme.WeightRegular),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			ui.Icon(icons.Chevron).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					col := cur.InkFaint
					if pluginsOpen.Get() {
						col = cur.InkMuted
					}
					return s.Of(s.TextColor(col), s.GroupHover(s.TextColor(cur.InkMuted)), s.GroupPressed(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
				}),
			)
		})
	})
	row.OnClick(func() {
		next := !st.PluginsMenuOpen
		st.CloseMenus()
		st.PluginsMenuOpen = next
		notify()
	})
}
