// panel_skin_studio_popover_items.go 渲染换肤快捷浮层内的系统外观三态分段器与双列皮肤预览卡片（全响应式零重建）。
package skinstudio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildQuickSystemThemeSeg(pal ui.Reader[theme.Palette], m locales.Messages, ready bool, selMemo *ui.Memo[quickSelectionSnap]) {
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
			var onClick func()
			if ready {
				onClick = func() { a.chooseSkinStudioSystemTheme(src) }
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      "skin-quick-sys-" + string(src),
				Label:    func() string { return label },
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusNone,
				Height:   theme.HeightMD,
				Padding:  s.Padding(0, 6),
				Align:    s.Center,
				Justify:  s.Center,
				Disabled: func() bool { return !ready },
				ExtraStyle: []s.Attr{
					s.Grow(1), s.MinWidth(0),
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
							attrs = append(attrs, s.Background(cur.AccentDim))
						default:
							attrs = append(attrs, s.Background(s.Transparent),
								s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)))
						}
						return s.Of(attrs...)
					}),
				},
				OnClick: onClick,
				Children: func(primitive.InteractiveState) {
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
				},
			})
		}
	})
}

func (a *view) buildQuickSkinChip(pal ui.Reader[theme.Palette], m locales.Messages, skin skinstudio.StudioSkin, selMemo *ui.Memo[quickSelectionSnap]) {
	name, skinID := SkinStudioDisplayName(m, skin), skin.ID
	isSelected := ui.NewMemo(func() bool {
		sel := selMemo.Get()
		return sel.hasActive && sel.activeSkinID == skinID
	})
	applyLabel := m.SkinStudioApply(name)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     "skin-quick-item-" + skinID,
		Label:   func() string { return applyLabel },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Height:  34,
		Padding: s.Padding(0, 7, 0, 7),
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0), s.BorderWidth(1),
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
		},
		OnClick: func() {
			if !isSelected.Peek() {
				id := skinID
				a.applySkinStudioID(&id)
			}
		},
		Children: func(primitive.InteractiveState) {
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
		},
	})
}

// buildSkinStudioSystemThemeRow 渲染标签紧邻连通三态分段器（对齐 .skin-studio-row + .skin-studio-seg）。
func (a *view) buildSkinStudioSystemThemeRow(msgsFn func() locales.Messages, selMemo *ui.Memo[quickSelectionSnap]) {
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
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:      "skin-sys-theme-" + string(src),
					Label:    labelFn,
					Tone:     primitive.ToneBare,
					Radius:   primitive.RadiusNone,
					Height:   theme.HeightDefault,
					Padding:  s.Padding(0, 12),
					Align:    s.Center,
					Justify:  s.Center,
					Disabled: func() bool { return !selMemo.Get().ready },
					ExtraStyle: []s.Attr{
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
								attrs = append(attrs, s.Background(cur.AccentDim))
							default:
								attrs = append(attrs, s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)))
							}
							return s.Of(attrs...)
						}),
					},
					OnClick: func() {
						if selMemo.Peek().ready {
							a.chooseSkinStudioSystemTheme(src)
						}
					},
					Children: func(primitive.InteractiveState) {
						ui.Text(labelFn).Style(s.FontSize(theme.FontTitle), s.SingleLine(true), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							if selMemo.Get().ready && isSelected.Get() {
								return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Accent))
							}
							return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.Ink))
						}))
					},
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
			_ = a.signals.Watch(kit.DomainOverlays)
			_ = a.signals.Watch(kit.DomainTheme)
			return skinStudioErrorText(msgsFn(), a.skinStudio.LoadErr)
		}).Style(s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })))
		kit.PanelActionButton("skin-studio-retry", locales.SkinStudioRetry, a.reloadSkinStudio)
	})
}
