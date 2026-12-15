// page.go 渲染「设置 › 个性化」三段主体：全局自定义指令（带 2s 已保存反馈）、身份与准则预设列表入口与 5 档语气偏好。
package personalization

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const savedFeedbackDuration = 2 * time.Second

// BuildPage 渲染「设置 › 个性化」主内容区（浮层弹窗由 BuildOverlays 挂载）。
func BuildPage(m locales.Messages, st *State, host Host) {
	if st == nil {
		return
	}
	st.mount(host)
	ui.OnCleanup(st.cancelSavedFeedback)

	ui.Column().Key("pers-page").Style(s.Width(s.Fill), s.Gap(22)).Children(func() {
		table.PageHeader(table.PageHeaderSpec{
			Key:      "pers-header",
			Icon:     icons.Sparkles,
			Title:    func() string { return m.SettingsNavPersonalization() },
			Subtitle: func() string { return m.SettingsPersonalizationSubtitle() },
		})
		buildInstructionsSection(m, st, host)
		buildPresetsSection(m, st, host)
		buildToneSection(m, st, host)
	})
}

func buildInstructionsSection(m locales.Messages, st *State, host Host) {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	okColor := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	dirtyMemo := ui.NewMemo(func() bool {
		return st.instDraftSig.Get() != st.instCommittedSig.Get()
	})
	showSavedMemo := ui.NewMemo(func() bool {
		return !dirtyMemo.Get() && st.instSavedSig.Get()
	})

	type headerBtnState struct {
		showSaved bool
		dirty     bool
	}
	headerState := ui.NewMemo(func() headerBtnState {
		return headerBtnState{showSaved: showSavedMemo.Get(), dirty: dirtyMemo.Get()}
	})

	ui.Column().Key("pers-inst-sec").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(m.PersonalizationInstructionsTitle()).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				ui.Text(m.PersonalizationGlobalRules()).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted))
			})
			ui.DynamicOn(headerState.Get, func(hs headerBtnState) {
				if hs.showSaved {
					ui.Row().Key("pers-inst-saved").Style(
						s.Height(theme.HeightMD), s.Padding(0, theme.Space10), s.Gap(theme.Space4),
						s.Align(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Ok.Alpha(0.12)))
						}),
					).Children(func() {
						ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(okColor))
						ui.Text(m.CommonSaved()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(okColor))
					})
					return
				}
				action.Button(action.ButtonSpec{
					Key:      "pers-inst-save",
					Label:    func() string { return m.CommonSave() },
					Tone:     action.TonePrimary,
					Size:     action.SizeMD,
					Disabled: func() bool { return !hs.dirty },
					OnClick: func() {
						draft := st.instDraftSig.Peek()
						st.InstructionsDraft = draft
						st.InstructionsError = ""
						st.instErrSig.Set("")
						if host.SaveInstructions != nil {
							if err := host.SaveInstructions(draft); err != nil {
								st.InstructionsError = err.Error()
								st.instErrSig.Set(st.InstructionsError)
								return
							}
						}
						st.InstructionsSavedAt = c.Now()
						st.instCommittedSig.Set(draft)
						st.cancelSavedFeedback()
						st.instSavedSig.Set(true)
						st.cancelSavedTimer = c.After(savedFeedbackDuration, func() {
							st.cancelSavedTimer = nil
							st.instSavedSig.Set(false)
						})
					},
				})
			})
		})

		hasErr := func() bool { return st.instErrSig.Get() != "" }
		box := ui.Box().Key("pers-inst-box").Style(
			s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft),
					s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
					s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
					s.When(hasErr, s.BorderColor(cur.Danger)),
					theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
				)
			}),
		)
		box.Children(func() {
			ta := ui.TextAreaBase(st.instDraftSig).
				Placeholder(m.PersonalizationSampleRules()).
				OnChange(func() {
					st.InstructionsDraft = st.instDraftSig.Peek()
					st.InstructionsSavedAt = time.Time{}
					st.cancelSavedFeedback()
					if st.InstructionsError != "" {
						st.InstructionsError = ""
						st.instErrSig.Set("")
					}
				})
			ta.Key("pers-inst-input").
				Style(
					s.Width(s.Fill), s.MinHeight(140), s.MaxHeight(280),
					s.Font("monospace"), s.FontSize(theme.FontControl), s.LineHeight(1.5),
					s.TextColor(ink),
				).
				Ref(&st.InstructionsHandle).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		})

		ui.Show(hasErr, func() {
			ui.Text(st.instErrSig).Style(s.FontSize(theme.FontCaption), s.TextColor(danger))
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.Info).Style(s.Width(13), s.Height(13), s.TextColor(inkFaint), s.Margin(2, 0, 0, 0), s.NoShrink(true))
			ui.Text(m.PersonalizationCustomDetail()).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0))
		})
	})
}

func buildToneSection(m locales.Messages, st *State, _ Host) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Column().Key("pers-tone-sec").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			ui.Text(m.PersonalizationToneSection()).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
			ui.Text(m.PersonalizationToneIntro()).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted))
		})

		ui.Row().Key("pers-tone-card").Style(
			s.Width(s.Fill), s.Wrap(true), s.Padding(theme.Space12, theme.Space16),
			s.Align(s.Center), s.GapX(theme.Space12), s.GapY(theme.Space10), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft), theme.CardShadowAttr(cur.DarkMix))
			}),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(2)).Children(func() {
				ui.Text(m.PersonalizationToneTitle()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				ui.Text(m.PersonalizationToneDetail()).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted))
			})
			form.Select(form.SelectSpec{
				Key:   "pers-tone-select",
				Label: m.PersonalizationToneTitle(),
				Value: func() string { return toneLabel(st.toneSig.Get(), m) },
				Width: 210,
				Open:  st.toneMenuOpenSig.Get,
				Ref:   &st.ToneAnchor,
				OnClick: func() {
					st.setToneMenuOpen(!st.ToneMenuOpen)
				},
			})
		})
	})
}
