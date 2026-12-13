// panel_skin_studio_popover_items.go 渲染换肤快捷浮层内的系统外观三态分段器与双列皮肤预览卡片（全响应式零重建）。
package skinstudio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildQuickSystemThemeSeg(pal ui.Reader[theme.Palette], m locales.Messages, ready bool, selMemo *ui.Memo[quickSelectionSnap]) {
	controlCursor := theme.ControlCursor()

	themeLabels := kit.ThemeOptionLabels(m)
	ui.Row().Key("skin-quick-sys-seg").Style(
		s.Width(s.Fill), s.Align(s.Center),
		s.Radius(func() float32 { return pal.Get().RBtn }),
		s.BorderWidth(1), s.BorderColor(func() s.Color { return pal.Get().Line }), s.Overflow(s.Clip),
	).Children(func() {
		for i, source := range kit.ThemeSources {
			idx, src, label := i, source, themeLabels[i]
			isSelected := ui.NewMemo(func() bool {
				sel := selMemo.Get()
				return !sel.hasActive && string(src) == sel.prefTheme
			})
			btn := ui.ButtonBase().Key("skin-quick-sys-"+string(src)).Group().Style(
				s.Grow(1), s.MinWidth(0), s.Height(theme.HeightMD),
				s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center),
				s.Dynamic(func() s.Attr {
					cur, selected := pal.Get(), isSelected.Get()
					attrs := []s.Attr{theme.HoverAttr(cur.Animating)}
					if idx > 0 {
						attrs = append(attrs, s.BorderWidth(0, 0, 0, 1), s.BorderColor(cur.Line))
					}
					switch {
					case !ready:
						attrs = append(attrs, s.Background(s.Transparent), s.Opacity(0.45))
					case selected:
						attrs = append(attrs, s.Background(cur.AccentDim), s.Cursor(controlCursor()))
					default:
						attrs = append(attrs, s.Background(s.Transparent), s.Cursor(controlCursor()),
							s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)))
					}
					return s.Of(attrs...)
				}),
			).Label(label).Disabled(!ready)
			btn.Children(func() {
				ui.Text(label).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), s.Dynamic(func() s.Attr {
					cur, selected := pal.Get(), isSelected.Get()
					if ready && selected {
						return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Accent))
					}
					if ready {
						return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted),
							s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)))
					}
					return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
				}))
			})
			if ready {
				btn.OnClick(func() { a.chooseSkinStudioSystemTheme(src) })
			}
		}
	})
}

func (a *view) buildQuickSkinChip(pal ui.Reader[theme.Palette], m locales.Messages, skin skinstudio.StudioSkin, selMemo *ui.Memo[quickSelectionSnap]) {
	name, skinID := SkinStudioDisplayName(m, skin), skin.ID
	isSelected := ui.NewMemo(func() bool {
		sel := selMemo.Get()
		return sel.hasActive && sel.activeSkinID == skinID
	})
	btn := ui.ButtonBase().Key("skin-quick-item-"+skinID).Style(
		s.Grow(1), s.MinWidth(0), s.Height(34),
		s.Padding(0, 7, 0, 7), s.Cursor(theme.ControlCursor()), s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			cur, selected := pal.Get(), isSelected.Get()
			if selected {
				return s.Of(s.Radius(cur.RBtn), theme.HoverAttr(cur.Animating), s.Background(cur.AccentDim), s.BorderColor(cur.Accent))
			}
			return s.Of(
				s.Radius(cur.RBtn), theme.HoverAttr(cur.Animating),
				s.Background(s.Transparent), s.BorderColor(s.Transparent),
				s.Hover(s.Background(cur.CardHover), s.BorderColor(cur.LineSoft)),
				s.Pressed(s.Background(cur.Elevated), s.BorderColor(cur.LineSoft)),
			)
		}),
	).Label(m.SkinStudioApply(name))
	btn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
			buildQuickSkinSwatchLive("skin-quick-sw-"+skinID, skin.ToSkin(), pal)
			ui.Text(name).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Dynamic(func() s.Attr {
				cur := pal.Get()
				if isSelected.Get() {
					return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Accent))
				}
				return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.Ink))
			}))
			ui.Show(isSelected, func() {
				ui.Icon(icons.Check).Style(s.Width(12), s.Height(12), s.TextColor(func() s.Color { return pal.Get().Accent }), s.NoShrink(true))
			})
		})
	})
	btn.OnClick(func() {
		if !isSelected.Peek() {
			id := skinID
			a.applySkinStudioID(&id)
		}
	})
}

// buildSkinStudioSystemThemeRow 渲染标签紧邻连通三态分段器（对齐 .skin-studio-row + .skin-studio-seg）。
func (a *view) buildSkinStudioSystemThemeRow(msgsFn func() locales.Messages, selMemo *ui.Memo[quickSelectionSnap]) {
	controlCursor := theme.ControlCursor()

	pal := theme.Reader()
	ui.Row().Key("skin-studio-default-row").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Text(func() string { return msgsFn().SkinStudioSystemTheme() }).Style(
			s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.SingleLine(true), s.NoShrink(true),
		)
		ui.Row().Key("skin-studio-seg").Style(
			s.Align(s.Center), s.BorderWidth(1), s.Overflow(s.Clip), s.NoShrink(true),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line)) }),
		).Children(func() {
			for i, source := range kit.ThemeSources {
				idx, src := i, source
				labelFn := func() string { return kit.ThemeOptionLabels(msgsFn())[idx] }
				isSelected := ui.NewMemo(func() bool {
					sel := selMemo.Get()
					return !sel.hasActive && string(src) == sel.prefTheme
				})
				btn := ui.ButtonBase().Key("skin-sys-theme-"+string(src)).Style(
					s.Height(theme.HeightDefault), s.Padding(0, 12), s.Align(s.Center), s.Justify(s.Center),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						ready, selected := selMemo.Get().ready, isSelected.Get()
						attrs := []s.Attr{theme.HoverAttr(cur.Animating)}
						if idx > 0 {
							attrs = append(attrs, s.BorderWidth(0, 0, 0, 1), s.BorderColor(cur.Line))
						}
						switch {
						case !ready:
							attrs = append(attrs, s.Background(s.Transparent), s.Opacity(0.45))
						case selected:
							attrs = append(attrs, s.Background(cur.AccentDim), s.Cursor(controlCursor()))
						default:
							attrs = append(attrs, s.Background(s.Transparent), s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)))
						}
						return s.Of(attrs...)
					}),
				).Label(labelFn).Disabled(func() bool { return !selMemo.Get().ready })
				btn.Children(func() {
					ui.Text(labelFn).Style(s.FontSize(theme.FontTitle), s.SingleLine(true), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						if selMemo.Get().ready && isSelected.Get() {
							return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Accent))
						}
						return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.Ink))
					}))
				})
				btn.OnClick(func() {
					if selMemo.Peek().ready {
						a.chooseSkinStudioSystemTheme(src)
					}
				})
			}
		})
	})
}

func (a *view) buildSkinStudioProblemBanner(msgsFn func() locales.Messages) {
	pal := theme.Reader()
	ui.Column().Key("skin-studio-problem").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
		ui.Text(func() string { return msgsFn().SkinStudioLoadFailed() }).Style(
			s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })),
		)
		ui.Text(func() string {
			_ = a.Signals.Watch(kit.DomainOverlays)
			_ = a.Signals.Watch(kit.DomainTheme)
			return skinStudioErrorText(msgsFn(), a.SkinStudio.LoadErr)
		}).Style(s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })))
		kit.PanelActionButton("skin-studio-retry", locales.SkinStudioRetry, a.reloadSkinStudio)
	})
}
