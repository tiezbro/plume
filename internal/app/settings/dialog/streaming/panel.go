// panel.go 实现「设置 › 流式对话」下半区深色调参面板（5 效果标签栏、说明与重播/重置按钮、各效果专属参数滑块及通用粒度与速率）。
package streaming

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildTuningPanel(m locales.Messages, st *State) {
	c := ui.Current()
	ui.Column().Key("stream-tuning-panel").Style(
		s.Width(s.Fill), s.Padding(6, 18, 18, 18), s.Gap(16),
	).Children(func() {
		buildEffectTabsBar(c, m, st)
		buildEffectControlsArea(c, m, st)
	})
}

func effectMeta(m locales.Messages, eff markdown.StreamEffectKind) (title, desc string, icon *ui.SVG) {
	switch eff {
	case markdown.StreamEffectDecode:
		return m.SettingsStreamingEffectDecode(), m.SettingsStreamingEffectDecodeDesc(), icons.Binary
	case markdown.StreamEffectPixelTrail:
		return m.SettingsStreamingEffectPixelTrail(), m.SettingsStreamingEffectPixelTrailDesc(), icons.LayoutGrid
	case markdown.StreamEffectBlurIn:
		return m.SettingsStreamingEffectBlurIn(), m.SettingsStreamingEffectBlurInDesc(), icons.Eye
	case markdown.StreamEffectRise:
		return m.SettingsStreamingEffectRise(), m.SettingsStreamingEffectRiseDesc(), icons.ArrowUpRight
	default:
		return m.SettingsStreamingEffectSoftEdge(), m.SettingsStreamingEffectSoftEdgeDesc(), icons.Sparkles
	}
}

func buildEffectTabsBar(c *ui.Context, m locales.Messages, st *State) {
	r := theme.Reader()
	ui.Row().Key("stream-effect-tabs").Role(ui.RoleRadioGroup).Label(m.SettingsStreamingTitle()).Style(
		s.Width(s.Fill), s.Height(36), s.Padding(3), s.Gap(3), s.Radius(10),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGBA(15, 23, 42, 0.045).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
			return s.Background(bg)
		}),
	).Children(func() {
		for _, eff := range markdown.AllStreamEffects {
			kind := eff
			label, _, icon := effectMeta(m, kind)
			isSel := func() bool { return st.cfgSig.Get().Effect == kind }
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:          "stream-tab-" + string(kind),
				Label:        func() string { return label },
				Tone:         primitive.ToneBare,
				CustomRadius: 7,
				Height:       30,
				Gap:          5,
				Align:        s.Center,
				Justify:      s.Center,
				Role:         ui.RoleRadio,
				Selected:     isSel,
				ExtraStyle: []s.Attr{
					s.Grow(1), s.Basis(0), s.MinWidth(0),
					s.Dynamic(func() s.Attr {
						cur := r.Get()
						if isSel() {
							activeBg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.14), cur.DarkMix)
							return s.Of(s.Background(activeBg), theme.PillShadowAttr(cur.DarkMix))
						}
						hoverBg := s.RGBA(15, 23, 42, 0.04).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
						return s.Of(
							s.Background(s.RGBA(0, 0, 0, 0)),
							s.Hover(s.Background(hoverBg)),
						)
					}),
				},
				OnClick: func() {
					cur := st.cfgSig.Peek()
					if cur.Effect == kind {
						st.StartReplay(c, m, true)
						return
					}
					cur.Effect = kind
					st.ApplyConfig(c, m, cur, true, false)
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icon).Style(
						s.Width(13), s.Height(13), s.NoShrink(true),
						s.TextColor(func() s.Color {
							cur := r.Get()
							if isSel() {
								return cur.Accent
							}
							return cur.IconMuted
						}),
					)
					ui.Text(label).Style(
						s.FontSize(12), s.SingleLine(true),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							if isSel() {
								return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Ink))
							}
							return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
						}),
					)
				},
			})
		}
	})
}

func buildEffectControlsArea(c *ui.Context, m locales.Messages, st *State) {
	r := theme.Reader()
	activeEffect := func() markdown.StreamEffectKind { return st.cfgSig.Get().Effect }
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	ui.Row().Key("stream-controls-body").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Start), s.GapX(24), s.GapY(16),
	).Children(func() {
		// 左栏：当前效果大标题、两行说明与 ▷ 重播按钮（恢复默认统一由页头承担，避免同上下文冗余按钮）。
		ui.Column().Key("stream-controls-left").Style(
			s.Grow(1), s.Basis(196), s.MinWidth(180), s.MaxWidth(232), s.Gap(10),
		).Children(func() {
			ui.DynamicOn(activeEffect, func(eff markdown.StreamEffectKind) {
				title, desc, _ := effectMeta(m, eff)
				ui.Column().Key("stream-meta-"+string(eff)).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Text(title).Style(
						s.FontSize(18), s.FontWeight(theme.WeightSemibold), s.LineHeight(1.25),
						s.TextColor(ink),
					)
					ui.Text(desc).Style(
						s.FontSize(12.5), s.LineHeight(1.5),
						s.TextColor(inkMuted),
					)
				})
			})

			ui.Row().Key("stream-actions-row").Style(s.Align(s.Center), s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
				buildTuningActionButton("stream-btn-replay", m.SettingsStreamingReplay(), icons.PlayOutline, m.SettingsStreamingReplay(), func() {
					st.StartReplay(c, m, true)
				})
			})
		})

		// 右栏：当前效果专属滑块（随 Tab 切换） + 通用 Unit 三段切换 + 通用 Speed 滑块。
		ui.Column().Key("stream-controls-right").Style(
			s.Grow(2), s.Basis(320), s.MinWidth(240), s.Gap(8),
		).Children(func() {
			ui.DynamicOn(activeEffect, func(eff markdown.StreamEffectKind) {
				buildEffectSpecificSliders(c, m, st, eff)
			})
			buildCommonControls(c, m, st)
		})
	})
}

func buildTuningActionButton(key, text string, icon *ui.SVG, ariaLabel string, onClick func()) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          key,
		Label:        func() string { return ariaLabel },
		Tone:         primitive.ToneBare,
		CustomRadius: 8,
		Height:       28,
		Padding:      s.Padding(0, 12),
		Gap:          6,
		Align:        s.Center,
		Justify:      s.Center,
		ShrinkZero:   true,
		PressScale:   0.97,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGB(246, 247, 250).Mix(s.RGBA(255, 255, 255, 0.08), cur.DarkMix)
				hoverBg := s.RGB(238, 240, 245).Mix(s.RGBA(255, 255, 255, 0.14), cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.08).Mix(s.RGBA(255, 255, 255, 0.12), cur.DarkMix)
				return s.Of(
					s.Background(bg),
					s.BorderWidth(1), s.BorderColor(bd),
					s.Hover(s.Background(hoverBg)),
				)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icon).Style(s.Width(11.5), s.Height(11.5), s.TextColor(ink))
			ui.Text(text).Style(s.FontSize(12), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.TextColor(ink))
		},
	})
}

func buildEffectSpecificSliders(c *ui.Context, m locales.Messages, st *State, eff markdown.StreamEffectKind) {
	charsUnit := m.SettingsStreamingUnitChars()
	eachUnit := m.SettingsStreamingUnitEach()
	fmtChars := func(v float64) string { return fmt.Sprintf("%d %s", int(math.Round(v)), charsUnit) }
	fmtPct := func(v float64) string { return fmt.Sprintf("%d%%", int(math.Round(v))) }
	fmtDeg := func(v float64) string { return fmt.Sprintf("%d°", int(math.Round(v))) }
	fmtMs := func(v float64) string { return fmt.Sprintf("%d ms", int(math.Round(v))) }
	fmtPxInt := func(v float64) string { return fmt.Sprintf("%d px", int(math.Round(v))) }
	fmtPxHalf := func(v float64) string {
		r := math.Round(v*2) / 2
		if math.Abs(r-math.Round(r)) < 1e-6 {
			return fmt.Sprintf("%d px", int(math.Round(r)))
		}
		return fmt.Sprintf("%.1f px", r)
	}
	fmtEach := func(v float64) string { return fmt.Sprintf("%d %s", int(math.Round(v)), eachUnit) }

	bindSlider := func(key, label string, minV, maxV, step, defVal float64, read func() float64, format func(float64) string, mutate func(*markdown.StreamTextConfig, float64)) {
		buildTuningSliderRow(tuningSliderSpec{
			Key: key, Label: label,
			Min: minV, Max: maxV, Step: step, DefaultVal: defVal,
			ReadVal: read, ResetGen: st.resetGenSig, FormatVal: format,
			OnPreview: func(v float64) {
				cfg := st.cfgSig.Peek()
				mutate(&cfg, v)
				st.PreviewConfig(c, m, cfg)
			},
			OnCommit: func(v float64) {
				cfg := st.cfgSig.Peek()
				mutate(&cfg, v)
				st.CommitConfig(c, m, cfg)
			},
		})
	}

	ui.Column().Key("stream-params-"+string(eff)).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		switch eff {
		case markdown.StreamEffectSoftEdge:
			def := markdown.DefaultSoftEdgeParams()
			bindSlider("se-edge", m.SettingsStreamingParamEdge(), 2, 40, 1, float64(def.Edge),
				func() float64 { return float64(st.cfgSig.Get().SoftEdge.Edge) }, fmtChars,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.SoftEdge.Edge = int(math.Round(v)) })
			bindSlider("se-tint", m.SettingsStreamingParamTint(), 0, 100, 1, float64(def.Tint),
				func() float64 { return float64(st.cfgSig.Get().SoftEdge.Tint) }, fmtPct,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.SoftEdge.Tint = int(math.Round(v)) })
			bindSlider("se-colours", m.SettingsStreamingParamColours(), 0, 240, 1, float64(def.Colours),
				func() float64 { return float64(st.cfgSig.Get().SoftEdge.Colours) }, fmtDeg,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.SoftEdge.Colours = int(math.Round(v)) })

		case markdown.StreamEffectDecode:
			def := markdown.DefaultDecodeParams()
			bindSlider("dec-tail", m.SettingsStreamingParamTail(), 2, 30, 1, float64(def.Tail),
				func() float64 { return float64(st.cfgSig.Get().Decode.Tail) }, fmtChars,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.Decode.Tail = int(math.Round(v)) })
			bindSlider("dec-flicker", m.SettingsStreamingParamFlicker(), 20, 200, 5, float64(def.Flicker),
				func() float64 { return float64(st.cfgSig.Get().Decode.Flicker) }, fmtMs,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.Decode.Flicker = int(math.Round(v)) })
			bindSlider("dec-strength", m.SettingsStreamingParamStrength(), 10, 100, 1, float64(def.Strength),
				func() float64 { return float64(st.cfgSig.Get().Decode.Strength) }, fmtPct,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.Decode.Strength = int(math.Round(v)) })

		case markdown.StreamEffectPixelTrail:
			def := markdown.DefaultPixelTrailParams()
			bindSlider("px-width", m.SettingsStreamingParamWidth(), 1, 12, 1, float64(def.Width),
				func() float64 { return float64(st.cfgSig.Get().PixelTrail.Width) }, fmtChars,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.PixelTrail.Width = int(math.Round(v)) })
			bindSlider("px-pixel", m.SettingsStreamingParamPixel(), 1, 5, 1, float64(def.Pixel),
				func() float64 { return float64(st.cfgSig.Get().PixelTrail.Pixel) }, fmtPxInt,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.PixelTrail.Pixel = int(math.Round(v)) })
			bindSlider("px-tone", m.SettingsStreamingParamTone(), 10, 100, 1, float64(def.Tone),
				func() float64 { return float64(st.cfgSig.Get().PixelTrail.Tone) }, fmtPct,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.PixelTrail.Tone = int(math.Round(v)) })
			bindSlider("px-particles", m.SettingsStreamingParamParticles(), 0, 8, 1, float64(def.Particles),
				func() float64 { return float64(st.cfgSig.Get().PixelTrail.Particles) }, fmtEach,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.PixelTrail.Particles = int(math.Round(v)) })

		case markdown.StreamEffectBlurIn:
			def := markdown.DefaultBlurInParams()
			bindSlider("blur-duration", m.SettingsStreamingParamDuration(), 100, 1200, 25, float64(def.Duration),
				func() float64 { return float64(st.cfgSig.Get().BlurIn.Duration) }, fmtMs,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.BlurIn.Duration = int(math.Round(v)) })
			bindSlider("blur-radius", m.SettingsStreamingParamBlur(), 0, 8, 0.5, def.Blur,
				func() float64 { return st.cfgSig.Get().BlurIn.Blur }, fmtPxHalf,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.BlurIn.Blur = v })

		case markdown.StreamEffectRise:
			def := markdown.DefaultRiseParams()
			bindSlider("rise-duration", m.SettingsStreamingParamDuration(), 100, 1200, 25, float64(def.Duration),
				func() float64 { return float64(st.cfgSig.Get().Rise.Duration) }, fmtMs,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.Rise.Duration = int(math.Round(v)) })
			bindSlider("rise-distance", m.SettingsStreamingParamDistance(), 0, 10, 0.5, def.Distance,
				func() float64 { return st.cfgSig.Get().Rise.Distance }, fmtPxHalf,
				func(cfg *markdown.StreamTextConfig, v float64) { cfg.Rise.Distance = v })
		}
	})
}

func buildCommonControls(c *ui.Context, m locales.Messages, st *State) {
	unitItems := []tuningSegmentItem{
		{Key: "letter", Label: m.SettingsStreamingUnitLetter()},
		{Key: "word", Label: m.SettingsStreamingUnitWord()},
		{Key: "phrase", Label: m.SettingsStreamingUnitPhrase()},
	}
	buildTuningSegmentRow("unit", m.SettingsStreamingParamUnit(), unitItems, func() int {
		switch st.cfgSig.Get().ActiveUnit() {
		case markdown.StreamUnitWord:
			return 1
		case markdown.StreamUnitPhrase:
			return 2
		default:
			return 0
		}
	}, func(idx int) {
		unit := markdown.AllStreamUnits[min(max(idx, 0), len(markdown.AllStreamUnits)-1)]
		cfg := st.cfgSig.Peek()
		setActiveUnit(&cfg, unit)
		st.ApplyConfig(c, m, cfg, false, false)
	})

	speedUnit := m.SettingsStreamingUnitChPerSec()
	buildTuningSliderRow(tuningSliderSpec{
		Key: "speed", Label: m.SettingsStreamingParamSpeed(),
		Min: 20, Max: 300, Step: 5, DefaultVal: 110,
		ReadVal:   func() float64 { return float64(st.cfgSig.Get().ActiveSpeed()) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d %s", int(math.Round(v)), speedUnit) },
		OnPreview: func(v float64) {
			cfg := st.cfgSig.Peek()
			setActiveSpeed(&cfg, int(math.Round(v)))
			st.PreviewConfig(c, m, cfg)
		},
		OnCommit: func(v float64) {
			cfg := st.cfgSig.Peek()
			setActiveSpeed(&cfg, int(math.Round(v)))
			st.CommitConfig(c, m, cfg)
		},
	})
}

func setActiveUnit(cfg *markdown.StreamTextConfig, unit markdown.StreamUnitKind) {
	switch cfg.Effect {
	case markdown.StreamEffectDecode:
		cfg.Decode.Unit = unit
	case markdown.StreamEffectPixelTrail:
		cfg.PixelTrail.Unit = unit
	case markdown.StreamEffectBlurIn:
		cfg.BlurIn.Unit = unit
	case markdown.StreamEffectRise:
		cfg.Rise.Unit = unit
	default:
		cfg.SoftEdge.Unit = unit
	}
}

func setActiveSpeed(cfg *markdown.StreamTextConfig, speed int) {
	switch cfg.Effect {
	case markdown.StreamEffectDecode:
		cfg.Decode.Speed = speed
	case markdown.StreamEffectPixelTrail:
		cfg.PixelTrail.Speed = speed
	case markdown.StreamEffectBlurIn:
		cfg.BlurIn.Speed = speed
	case markdown.StreamEffectRise:
		cfg.Rise.Speed = speed
	default:
		cfg.SoftEdge.Speed = speed
	}
}
