// wait_picker.go 实现「设置 › 流式对话」底部 5 款实时可视化等待指示器卡片选择器（模型 Logo / 经典思考球 / 三叶玫瑰 / 双轨星环 / 韵律矩阵）。
package streaming

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/thinking"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type waitIndicatorChoice struct {
	kind  string
	title func(locales.Messages) string
	desc  func(locales.Messages) string
}

var waitIndicatorChoices = []waitIndicatorChoice{
	{
		kind:  markdown.StreamWaitBrand,
		title: func(m locales.Messages) string { return m.SettingsStreamingWaitBrand() },
		desc:  func(m locales.Messages) string { return m.SettingsStreamingWaitBrandDesc() },
	},
	{
		kind:  markdown.StreamWaitOrb,
		title: func(m locales.Messages) string { return m.SettingsStreamingWaitOrb() },
		desc:  func(m locales.Messages) string { return m.SettingsStreamingWaitOrbDesc() },
	},
	{
		kind:  markdown.StreamWaitRose,
		title: func(m locales.Messages) string { return m.SettingsStreamingWaitRose() },
		desc:  func(m locales.Messages) string { return m.SettingsStreamingWaitRoseDesc() },
	},
	{
		kind:  markdown.StreamWaitOrbit,
		title: func(m locales.Messages) string { return m.SettingsStreamingWaitOrbit() },
		desc:  func(m locales.Messages) string { return m.SettingsStreamingWaitOrbitDesc() },
	},
	{
		kind:  markdown.StreamWaitPulse,
		title: func(m locales.Messages) string { return m.SettingsStreamingWaitPulse() },
		desc:  func(m locales.Messages) string { return m.SettingsStreamingWaitPulseDesc() },
	},
}

func buildWaitIndicatorSection(c *ui.Context, m locales.Messages, st *State, host Host) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	kit.SettingsSectionBlock(m.SettingsStreamingChatGroup(), func() {
		ui.Column().Key("stream-wait-section-body").Style(
			s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				ui.Text(m.SettingsStreamingWaitIndicatorTitle()).Style(
					s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(m.SettingsStreamingWaitIndicatorDetail()).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.48), s.TextColor(inkMuted),
				)
			})

			ui.Row().Key("stream-wait-picker-grid").Role(ui.RoleRadioGroup).Label(m.SettingsStreamingWaitIndicatorTitle()).Style(
				s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space10), s.Align(s.Stretch),
			).Children(func() {
				for _, ch := range waitIndicatorChoices {
					buildWaitIndicatorCard(c, m, st, host, ch)
				}
			})
		})
	})
}

func buildWaitIndicatorCard(c *ui.Context, m locales.Messages, st *State, host Host, ch waitIndicatorChoice) {
	r := theme.Reader()
	title := ch.title(m)
	desc := ch.desc(m)
	isSelected := func() bool {
		return markdown.NormalizeWaitIndicator(st.cfgSig.Get().WaitIndicator) == ch.kind
	}
	hovered := ui.NewSignal(false)
	reducedFn := func() bool { return host.ReduceMotion != nil && host.ReduceMotion() }

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "stream-wait-opt-" + ch.kind,
		Label:      func() string { return title },
		Role:       ui.RoleRadio,
		Selected:   isSelected,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusCard,
		Align:      s.Stretch,
		Justify:    s.Center,
		PressScale: 0.985,
		OnHover:    func(in bool) { hovered.Set(in) },
		ExtraStyle: []s.Attr{
			s.Grow(1), s.Basis(116), s.MinWidth(108),
			s.Padding(14, 10, 12, 10),
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				if isSelected() {
					return s.Of(
						s.Background(cur.Accent.Alpha(theme.Lerp(0.065, 0.12, cur.DarkMix))),
						s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.62, cur.DarkMix))),
					)
				}
				idleBg := s.RGB(247, 248, 250).Mix(cur.Shell.Alpha(0.55), cur.DarkMix)
				hoverBg := s.RGB(241, 243, 247).Mix(cur.CardHover, cur.DarkMix)
				return s.Of(
					s.Background(idleBg),
					s.BorderColor(s.RGBA(0, 0, 0, 0)),
					s.Hover(s.Background(hoverBg)),
					theme.HoverWithAttr(motion.HoverColorsSpec(), cur.Animating),
				)
			}),
		},
		OnClick: func() {
			cfg := st.cfgSig.Peek()
			cfg.WaitIndicator = ch.kind
			st.ApplyConfig(c, m, cfg, true, false)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				// 极简无多余方框的 32px 居中动效展示区 + 右上角精巧选中角标。
				ui.Box().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					buildWaitCardPreviewGlyph(c, ch.kind, host, hovered, reducedFn)

					ui.Show(isSelected, func() {
						ui.Box().Key("stream-wait-check-"+ch.kind).Style(
							s.Position(s.Absolute), s.Top(-4), s.Right(0),
							s.Width(16), s.Height(16), s.Radius(8),
							s.Align(s.Center), s.Justify(s.Center),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Background(cur.Accent)
							}),
						).Children(func() {
							ui.Icon(icons.CheckBold).Style(s.Width(9.5), s.Height(9.5), s.TextColor(s.RGB(255, 255, 255)))
						})
					})
				})

				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(2)).Children(func() {
					ui.Text(title).Style(
						s.FontSize(theme.FontSmall), s.SingleLine(true), s.TextAlign(s.Center),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							if isSelected() {
								return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Ink))
							}
							return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Ink))
						}),
					)
					ui.Text(desc).Style(
						s.FontSize(11), s.SingleLine(true), s.TextAlign(s.Center),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
				})
			})
		},
	})
}

func buildWaitCardPreviewGlyph(c *ui.Context, kind string, host Host, hovered *ui.Signal[bool], reducedFn func() bool) {
	if kind == markdown.StreamWaitBrand {
		modelID, modelName := host.activeModel()
		kit.DrawModelBrandMark("stream-wait-glyph-brand", modelID, modelName, 22, true, hovered, reducedFn())
		return
	}
	r := theme.Reader()
	origin := c.Now()
	scratch := &thinking.WaitGlyphScratch{}
	box := ui.Box().Key("stream-wait-glyph-"+kind).Style(s.Width(22), s.Height(22), s.NoShrink(true))
	box.AccessHidden(true)
	theme.RepaintOn(box, r)
	box.Draw(func(painter *ui.Painter, rect ui.Rect) {
		red := ui.Untrack(reducedFn) || painter.ReduceMotion()
		if !red {
			fps := float32(thinking.RoseFrameRate)
			if kind == markdown.StreamWaitOrb {
				fps = float32(thinking.FrameRate)
			}
			painter.AnimationFrameRate(fps)
		}
		elapsed := max(0.0, painter.Now().Sub(origin).Seconds())
		cur := r.Peek()
		thinking.PaintWaitGlyph(painter, rect, kind, "breathing", elapsed, cur.Ink, cur.DarkMix, red, scratch)
	})
}
