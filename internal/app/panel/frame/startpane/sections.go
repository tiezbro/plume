// sections.go 渲染开始页的 11 类会话动态分区、单条记录行、查看全部展开条、浏览器直搜建议与全隐藏提示。
package startpane

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildDynamicSection(
	st *state.StartPaneState,
	keyPrefix string,
	sec SectionSnapshot,
	lbl Labels,
	searching bool,
	notify func(),
	reduced bool,
) {
	pal := theme.Reader()
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	secKey := keyPrefix + "panel-start-sec-" + string(sec.ID)
	expanded := searching || st.IsExpanded(string(sec.ID))
	visible := sec.Items
	if !expanded && len(visible) > DefaultPreviewLimit {
		visible = visible[:DefaultPreviewLimit]
	} else if len(visible) > MaxExpandedItems {
		visible = visible[:MaxExpandedItems]
	}

	ui.Column().Key(secKey).Style(
		s.Width(s.Fill), s.Padding(theme.Space16, 0, 0, 0), s.Gap(theme.Space2),
	).Children(func() {
		// 分区标题行：淡灰标题 + 圆角数字计数徽章（带可选运行态圆点）。
		ui.Row().Key(secKey+"-hdr").Style(
			s.Width(s.Fill), s.Height(24), s.Padding(0, theme.Space10),
			s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			ui.Text(lbl.SectionTitle(sec.ID)).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
				s.TextColor(inkMuted), s.SingleLine(true), s.NoShrink(true),
			)
			if sec.Running {
				feedback.StatusDot(6, pal.Peek().Accent, false)
			}
			ui.Box().Key(secKey+"-cnt").Style(
				s.Padding(1, 6), s.Radius(999), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Elevated })), s.NoShrink(true),
			).Children(func() {
				ui.Text(strconv.Itoa(sec.Count())).Style(
					s.FontSize(11), s.FontFeatures("tnum"),
					s.FontWeight(theme.WeightMedium), s.TextColor(inkMuted), s.SingleLine(true),
				)
			})
		})

		for idx, rawItem := range visible {
			buildSectionItemRow(secKey, idx, rawItem, reduced)
		}

		// 超出 4 条时底部显示「查看全部 / 收起」（对齐参考图），展开时若存在专属面板则附轻量直达按钮。
		hasMore := !searching && len(sec.Items) > DefaultPreviewLimit
		if hasMore || (expanded && sec.OnViewAll != nil && sec.Count() > DefaultPreviewLimit) {
			buildSectionFooter(st, secKey, sec, lbl, expanded, hasMore, notify)
		}
	})
}

func buildSectionFooter(
	st *state.StartPaneState,
	secKey string,
	sec SectionSnapshot,
	lbl Labels,
	expanded, hasMore bool,
	notify func(),
) {
	controlCursor := theme.ControlCursor()

	pal := theme.Reader()
	ui.Row().Key(secKey+"-foot").Style(
		s.Width(s.Fill), s.Padding(theme.Space2, theme.Space10, 0, theme.Space10),
		s.Align(s.Center), s.Gap(theme.Space12),
	).Children(func() {
		if hasMore {
			toggleText := lbl.ViewAll
			if expanded {
				toggleText = lbl.ShowLess
			}
			btn := ui.ButtonBase().Key(secKey+"-toggle").Label(toggleText).Style(
				s.Height(24), s.Padding(0, theme.Space2), s.Cursor(controlCursor), s.Align(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.TextColor(cur.InkMuted), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
				}),
			)
			btn.Children(func() {
				ui.Text(toggleText).Style(
					s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
				)
			})
			btn.OnClick(func() {
				st.ToggleExpanded(string(sec.ID))
				notify()
			})
		}
		if expanded && sec.OnViewAll != nil {
			panelLabel := sec.ViewAllLabel
			if panelLabel == "" {
				panelLabel = lbl.OpenInPanel
			}
			openBtn := ui.ButtonBase().Key(secKey+"-open-panel").Label(panelLabel).Style(
				s.Height(24), s.Padding(0, theme.Space2), s.Cursor(controlCursor), s.Align(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.TextColor(cur.InkFaint), s.Hover(s.TextColor(cur.Accent)), s.Pressed(s.TextColor(cur.Accent)), theme.HoverAttr(cur.Animating))
				}),
			)
			openBtn.Children(func() {
				ui.Text(panelLabel).Style(s.FontSize(theme.FontLabel), s.SingleLine(true))
			})
			openBtn.OnClick(func() {
				sec.OnViewAll()
			})
		}
	})
}

func buildSectionItemRow(
	secKey string,
	idx int,
	item SectionItem,
	reduced bool,
) {
	pal := theme.Reader()
	itemKey := item.Key
	if itemKey == "" {
		itemKey = fmt.Sprintf("row-%d", idx)
	}
	rowKey := secKey + "-it-" + itemKey
	row := ui.ButtonBase().Key(rowKey).Group().Label(item.Title).Style(
		s.Width(s.Fill), s.Height(sectionRowHeight),
		s.Padding(0, theme.Space10), s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)),
				theme.HoverAttr(cur.Animating),
			)
		}),
		theme.LivePressMotion(),
	)
	if item.Tooltip != "" {
		theme.AttachTooltip(row, item.Tooltip, theme.TooltipLeft)
	}

	icon := item.Icon
	if icon == nil {
		icon = icons.FileText
	}
	iconAttrs := []s.Attr{s.Width(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)}
	if item.IconColor != nil {
		iconAttrs = append(iconAttrs, s.TextColor(theme.ColorOf(pal, item.IconColor)))
	} else {
		iconAttrs = append(iconAttrs, theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.TextColor(cur.Icon), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
		}))
	}

	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Box().Style(iconAttrs...).Children(func() {
				action.AnimatedIconGroup(rowKey+"-ic", icon, 14, s.Color{})
			})
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				titleEl := ui.Text(item.Title).Style(
					s.FontSize(theme.FontBody), s.FontWeight(theme.WeightRegular),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true),
				)
				if item.Subtitle == "" {
					titleEl.Style(s.Grow(1), s.MinWidth(0))
				} else {
					titleEl.Style(s.Shrink(1), s.MinWidth(0))
					ui.Text(item.Subtitle).Style(
						s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
						s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					)
				}
			})
			if item.Running {
				feedback.StatusDot(6, toneColor(pal.Peek(), item.Tone, pal.Peek().Accent), false)
			}
			if item.Trailing != "" {
				ui.Text(item.Trailing).Style(
					s.FontSize(11), s.FontFeatures("tnum"),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return toneColor(cur, item.Tone, cur.InkFaint) })),
					s.SingleLine(true), s.NoShrink(true),
				)
			}
		})
	})
	row.OnClick(func() {
		if item.OnClick != nil {
			item.OnClick()
		}
	})
}

func buildBrowserFallbackRow(
	keyPrefix, query string,
	lbl Labels,
	host Host,
	reduced bool,
) {
	pal := theme.Reader()
	trimmed := strings.TrimSpace(query)
	icon := icons.Search
	text := lbl.SearchInBrowser(trimmed)
	if LooksLikeDirectURL(trimmed) {
		icon = icons.Globe
		text = lbl.OpenURLInBrowser(trimmed)
	}
	row := ui.ButtonBase().Key(keyPrefix+"panel-start-browser-fallback").Group().Label(text).Style(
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

	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10)).Children(func() {
			ui.Box().Style(
				s.Width(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })),
			).Children(func() {
				action.AnimatedIconGroup(keyPrefix+"panel-start-fallback-ic", icon, 15, s.Color{})
			})
			ui.Text(text).Style(
				s.FontSize(theme.FontBody),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			ui.Icon(icons.ExternalLink).Style(s.Width(12), s.Height(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.NoShrink(true))
		})
	})
	row.OnClick(func() {
		if host.OpenBrowserOmnibox != nil {
			host.OpenBrowserOmnibox(trimmed)
		}
	})
}

func buildAllHiddenBanner(
	keyPrefix string,
	lbl Labels,
	host Host,
	notify func(),
) {
	pal := theme.Reader()
	ui.Row().Key(keyPrefix+"panel-start-all-hidden").Style(
		s.Width(s.Fill), s.Padding(theme.Space16, theme.Space10, 0, theme.Space10),
		s.Align(s.Center), s.Gap(theme.Space8),
	).Children(func() {
		ui.Text(lbl.AllHiddenHint).Style(
			s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		action.Button(action.ButtonSpec{
			Key:   keyPrefix + "panel-start-restore-all",
			Label: func() string { return lbl.RestoreAllSections },
			Icon:  icons.RotateCcw,
			Tone:  action.ToneGhost,
			Size:  action.SizeXS,
			OnClick: func() {
				if host.ShowAllSections != nil {
					host.ShowAllSections()
				}
				notify()
			},
		})
	})
}

func toneColor(p theme.Palette, tone ItemTone, fallback s.Color) s.Color {
	switch tone {
	case ToneAccent:
		return p.Accent
	case ToneOK:
		return p.Ok
	case ToneWarn:
		return p.Warning
	case ToneDanger:
		return p.Danger
	default:
		return fallback
	}
}
