// presets.go 渲染「设置 › 个性化」中的身份与准则预设列表区块、单行预设与右侧操作按钮。
package personalization

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/prompt"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildPresetsSection(m locales.Messages, st *State, host Host) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Column().Key("pers-presets-sec").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			ui.Text(m.PromptPresetsTitle()).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
			ui.Text(m.PromptPresetsIntro()).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
		})

		ui.DynamicOn(st.presetsRev.Get, func(uint64) {
			view := st.PresetsView

			if view.Problem != nil {
				msg := m.PromptPresetProblemMissing()
				if view.Problem.Reason == "invalid" {
					msg = m.PromptPresetProblemInvalid()
				}
				feedback.Banner(feedback.BannerSpec{
					Key:    "pers-preset-problem",
					Tone:   feedback.BannerInfo,
					Detail: func() string { return msg },
				})
			}
			if st.PresetsError != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "pers-preset-err",
					Tone:   feedback.BannerDanger,
					Detail: func() string { return st.PresetsError },
				})
			}

			ui.Column().Key("pers-presets-card").Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				for idx, rawItem := range view.Presets {
					item := rawItem
					buildPresetRow(r, m, st, host, item, item.ID == view.Selected, idx > 0)
				}

				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:       "pers-preset-create",
					Label:     func() string { return m.PromptPresetCreate() },
					Tone:      primitive.ToneGhost,
					Radius:    primitive.RadiusNone,
					FillWidth: true,
					Height:    theme.HeightLG,
					Padding:   s.Padding(0, theme.Space16),
					Align:     s.Center,
					ExtraStyle: []s.Attr{
						s.BorderWidth(1, 0, 0, 0),
						s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
					},
					OnClick: func() {
						if st.PresetsError != "" {
							st.PresetsError = ""
							st.notifyPresets()
						}
						st.OpenNewEditor(m.PromptPresetNewTitle())
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
							ui.Icon(icons.Plus).Style(s.Width(14), s.Height(14), s.TextColor(inkMuted))
							ui.Text(m.PromptPresetCreate()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
						})
					},
				})
			})
		})
	})
}

func buildPresetRow(r ui.Reader[theme.Palette], m locales.Messages, st *State, host Host, item prompt.PresetItem, selected, topDivider bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	rowAttrs := []s.Attr{
		s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16),
		s.Align(s.Center), s.Gap(theme.Space12), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Hover(s.Background(cur.CardHover.Alpha(0.6))), theme.HoverAttr(cur.Animating))
		}),
	}
	if topDivider {
		rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
	}
	row := ui.Row().Key("pers-preset-row-" + item.ID).Style(rowAttrs...)

	row.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:   "pers-preset-pick-" + item.ID,
			Label: func() string { return presetDisplayName(item, m) },
			Tone:  primitive.ToneBare,
			Align: s.Start,
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			},
			OnClick: func() {
				if selected || host.SelectPreset == nil {
					return
				}
				st.PresetsError = ""
				if err := host.SelectPreset(item.ID); err != nil {
					st.PresetsError = m.PromptPresetActionFailed(err.Error())
					st.notifyPresets()
					return
				}
				if host.LoadPresets != nil {
					st.PresetsView = host.LoadPresets()
				}
				st.notifyPresets()
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space10)).Children(func() {
					dotBorder := theme.ColorOf(r, func(cur theme.Palette) s.Color {
						if selected {
							return cur.Accent
						}
						return cur.Line
					})
					dotOuter := ui.Box().Style(
						s.Width(16), s.Height(16), s.Margin(2, 0, 0, 0), s.Radius(8),
						s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
						s.BorderWidth(1.5), s.BorderColor(dotBorder),
					)
					if selected {
						dotOuter.Children(func() {
							ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(accent))
						})
					}

					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
							ui.Text(presetDisplayName(item, m)).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
							kindLabel := m.PromptPresetCustom()
							if item.Builtin {
								kindLabel = m.PromptPresetBuiltin()
							}
							display.Badge(display.BadgeSpec{Text: func() string { return kindLabel }, Tone: display.BadgeNeutral})
							if item.Modified {
								display.Badge(display.BadgeSpec{
									Text: func() string { return m.PromptPresetModified() },
									Tone: display.BadgeInfo,
								})
							}
							if selected {
								display.Badge(display.BadgeSpec{
									Text: func() string { return m.PromptPresetInUse() },
									Tone: display.BadgeSuccess,
								})
							}
						})
						ui.Text(presetDetailLine(item, m)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true))
					})
				})
			},
		})

		buildPresetRowActions(m, st, item)
	})
}

func buildPresetRowActions(m locales.Messages, st *State, item prompt.PresetItem) {
	ui.Row().Key("pers-preset-acts-"+item.ID).Style(s.Align(s.Center), s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
		action.IconButton(action.IconSpec{
			Key:      "pers-preset-edit-" + item.ID,
			Icon:     icons.Pencil,
			Label:    func() string { return m.PromptPresetEdit() },
			Tooltip:  func() string { return m.PromptPresetEdit() },
			Size:     26,
			IconSize: 13,
			Tone:     action.IconToneMuted,
			OnClick: func() {
				if st.PresetsError != "" {
					st.PresetsError = ""
					st.notifyPresets()
				}
				st.OpenEditEditor(item, m.PromptPresetEditTitle(presetDisplayName(item, m)))
			},
		})
		action.IconButton(action.IconSpec{
			Key:      "pers-preset-copy-" + item.ID,
			Icon:     icons.Copy,
			Label:    func() string { return m.PromptPresetCopy() },
			Tooltip:  func() string { return m.PromptPresetCopy() },
			Size:     26,
			IconSize: 13,
			Tone:     action.IconToneMuted,
			OnClick: func() {
				if st.PresetsError != "" {
					st.PresetsError = ""
					st.notifyPresets()
				}
				st.OpenCopyEditor(item, m.PromptPresetCopyName(presetDisplayName(item, m)), m.PromptPresetNewTitle())
			},
		})
		if item.Builtin && item.Modified {
			action.IconButton(action.IconSpec{
				Key:      "pers-preset-reset-" + item.ID,
				Icon:     icons.RotateCcw,
				Label:    func() string { return m.PromptPresetReset() },
				Tooltip:  func() string { return m.PromptPresetReset() },
				Size:     26,
				IconSize: 13,
				Tone:     action.IconToneMuted,
				OnClick: func() {
					cp := item
					st.setResetTarget(&cp)
				},
			})
		}
		if !item.Builtin {
			action.IconButton(action.IconSpec{
				Key:      "pers-preset-del-" + item.ID,
				Icon:     icons.Trash2,
				Label:    func() string { return m.PromptPresetRemove() },
				Tooltip:  func() string { return m.PromptPresetRemove() },
				Size:     26,
				IconSize: 13,
				Tone:     action.IconToneDangerHover,
				OnClick: func() {
					cp := item
					st.setDeleteTarget(&cp)
				},
			})
		}
	})
}
