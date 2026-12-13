// settings_models_fetch_list.go 渲染拉取模型弹窗中的手动添加行、分组标题与单模型勾选行。
package catalog

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildFetchAddRow 把搜索变成「添加这个模型」：放在最上面，因为它就是对输入的回答，回车也一样。
func buildFetchAddRow(name string, onAdd func(), m locales.Messages) {
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	row := ui.ButtonBase().Key("fetch-add-typed").Style(
		s.Width(s.Fill), s.Height(34), s.Padding(0, theme.Space10),
		s.Gap(theme.Space10), s.Align(s.Center), s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
		}),
	).Label(m.FetchModelsAddTyped() + " " + name)
	row.Children(func() {
		ui.Icon(icons.Plus).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
		ui.Text(name).Style(
			s.Font("monospace"),
			s.FontSize(theme.FontControl),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			s.SingleLine(true), s.MinWidth(0),
		)
		ui.Spacer()
		ui.Text(m.FetchModelsAddTyped()).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
		ui.Box().Style(s.Padding(0, theme.Space4), s.BorderWidth(1), s.NoShrink(true), theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RXS), s.BorderColor(cur.LineSoft))
		})).Children(func() {
			ui.Text("↵").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
		})
	})
	row.OnClick(onAdd)
}

// buildFetchGroup 渲染带标题的一组行，各组各有全选：两组取消勾选的意思相反（删掉已配置的 / 跳过新列出的），不能共用一颗。
func buildFetchGroup(
	groupKey, title string,
	rows []FetchSyncRow,
	baseURL string,
	unchecked map[string]bool,
	setChecked func([]string, bool),
	m locales.Messages,
) {
	r := theme.Reader()
	ids := make([]string, 0, len(rows))
	allOn := true
	for _, row := range rows {
		ids = append(ids, row.ModelID)
		if unchecked[row.ModelID] {
			allOn = false
		}
	}
	ui.Column().Key("fetch-grp-"+groupKey).Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, theme.Space6), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
			ui.Text(fmt.Sprintf("%d", len(rows))).Style(
				s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.Padding(0, 0, 0, theme.Space6),
			)
			ui.Spacer()
			if len(rows) > 1 {
				toggleLbl := m.SettingsArchivedSelectAll()
				if allOn {
					toggleLbl = m.SettingsArchivedDeselectAll()
				}
				action.Button(action.ButtonSpec{
					Key:     "fetch-all-" + groupKey,
					Label:   func() string { return toggleLbl },
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { setChecked(ids, !allOn) },
				})
			}
		})
		for _, row := range rows {
			buildFetchModelRow(groupKey, row, baseURL, !unchecked[row.ModelID], setChecked, m)
		}
	})
}

// buildFetchModelRow 一行就是一行而不是卡片；勾上不上色，应用后这一行会做什么只在不显而易见时用字说。
func buildFetchModelRow(
	groupKey string,
	row FetchSyncRow,
	baseURL string,
	checked bool,
	setChecked func([]string, bool),
	m locales.Messages,
) {
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	mid := row.ModelID
	removing := row.Existing != nil && !checked
	// 已配置的显示它自己的窗口；新的显示导入时会写的那个，出自同一次目录查询。
	window := ""
	image := false
	if row.Existing != nil {
		image = llm.IsImageModel(*row.Existing)
		window = kit.FormatWindow(row.Existing.ContextWindow)
	} else {
		model := catalog.DefaultProviderModel(baseURL, mid)
		image = llm.IsImageModel(model)
		window = kit.FormatWindow(model.ContextWindow)
	}
	if image {
		window = ""
	}
	name := mid
	if row.Existing != nil {
		name = row.Existing.Name
	}
	btn := ui.ButtonBase().Key("fetch-row-"+groupKey+"-"+mid).Style(
		s.Width(s.Fill), s.Height(32), s.Padding(0, theme.Space8),
		s.Gap(theme.Space8), s.Align(s.Center), s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
		}),
	).Label(mid).Checked(checked)
	btn.Children(func() {
		cbIc := icons.Square
		if checked {
			cbIc = icons.CheckSquare
		}
		ui.Icon(cbIc).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(func() s.Color {
			if checked {
				return r.Get().Accent
			}
			return r.Get().InkFaint
		}))
		kit.BuildModelBrandIcon(kit.BrandOfModel(mid, name), 13)
		lblAttrs := []s.Attr{s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
			if removing {
				return cur.InkFaint
			}
			return cur.Ink
		})), s.SingleLine(true), s.MinWidth(0)}
		if removing {
			lblAttrs = append(lblAttrs, s.Strikethrough(true))
		}
		ui.Text(mid).Style(lblAttrs...)
		switch {
		case image:
			display.Badge(display.BadgeSpec{
				Text:     func() string { return m.ModelCapImageOutput() },
				Tone:     display.BadgeInfo,
				FontSize: theme.FontMicro,
			})
		case removing:
			display.Badge(display.BadgeSpec{
				Text:     func() string { return m.FetchModelsWillRemove() },
				Tone:     display.BadgeDanger,
				FontSize: theme.FontMicro,
			})
		case row.Custom:
			display.Badge(display.BadgeSpec{
				Text:     func() string { return m.FetchModelsTyped() },
				Tone:     display.BadgeInfo,
				FontSize: theme.FontMicro,
			})
		case row.Existing != nil && !row.Listed:
			display.Badge(display.BadgeSpec{
				Text:     func() string { return m.FetchModelsUnlisted() },
				Tone:     display.BadgeNeutral,
				FontSize: theme.FontMicro,
			}).
				Tooltip(m.FetchModelsUnlistedDetail())
		}
		ui.Spacer()
		ui.Text(window).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.NoShrink(true))
	})
	btn.OnClick(func() { setChecked([]string{mid}, !checked) })
}
