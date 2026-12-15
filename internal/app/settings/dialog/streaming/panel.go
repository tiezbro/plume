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
		// 左栏：当前效果大标题、两行说明、▷ 重播按钮与 ↻ 重置当前效果按钮。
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
				buildTuningIconButton("stream-btn-reset-effect", m.SettingsStreamingResetEffect(), icons.RotateCcw, func() {
					st.ResetCurrentEffect(c, m)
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

func buildTuningIconButton(key, ariaLabel string, icon *ui.SVG, onClick func()) {
	r := theme.Reader()
	iconCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:                  key,
		Label:                func() string { return ariaLabel },
		TooltipFallbackLabel: true,
		Tone:                 primitive.ToneBare,
		CustomRadius:         8,
		Width:                28,
		Height:               28,
		Align:                s.Center,
		Justify:              s.Center,
		ShrinkZero:           true,
		PressScale:           0.96,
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
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(iconCol))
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

	ui.Column().Key("stream-params-"+string(eff)).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		switch eff {
		case markdown.StreamEffectSoftEdge:
			def := markdown.DefaultSoftEdgeParams()
			buildTuningSliderRow(tuningSliderSpec{
				Key: "se-edge", Label: m.SettingsStreamingParamEdge(),
				Min: 2, Max: 40, Step: 1, DefaultVal: float64(def.Edge),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().SoftEdge.Edge) },
				FormatVal: fmtChars,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.SoftEdge.Edge = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "se-tint", Label: m.SettingsStreamingParamTint(),
				Min: 0, Max: 100, Step: 1, DefaultVal: float64(def.Tint),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().SoftEdge.Tint) },
				FormatVal: fmtPct,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.SoftEdge.Tint = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "se-colours", Label: m.SettingsStreamingParamColours(),
				Min: 0, Max: 240, Step: 1, DefaultVal: float64(def.Colours),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().SoftEdge.Colours) },
				FormatVal: fmtDeg,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.SoftEdge.Colours = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})

		case markdown.StreamEffectDecode:
			def := markdown.DefaultDecodeParams()
			buildTuningSliderRow(tuningSliderSpec{
				Key: "dec-tail", Label: m.SettingsStreamingParamTail(),
				Min: 2, Max: 30, Step: 1, DefaultVal: float64(def.Tail),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().Decode.Tail) },
				FormatVal: fmtChars,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.Decode.Tail = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "dec-flicker", Label: m.SettingsStreamingParamFlicker(),
				Min: 20, Max: 200, Step: 5, DefaultVal: float64(def.Flicker),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().Decode.Flicker) },
				FormatVal: fmtMs,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.Decode.Flicker = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "dec-strength", Label: m.SettingsStreamingParamStrength(),
				Min: 10, Max: 100, Step: 1, DefaultVal: float64(def.Strength),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().Decode.Strength) },
				FormatVal: fmtPct,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.Decode.Strength = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})

		case markdown.StreamEffectPixelTrail:
			def := markdown.DefaultPixelTrailParams()
			buildTuningSliderRow(tuningSliderSpec{
				Key: "px-width", Label: m.SettingsStreamingParamWidth(),
				Min: 1, Max: 12, Step: 1, DefaultVal: float64(def.Width),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().PixelTrail.Width) },
				FormatVal: fmtChars,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.PixelTrail.Width = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "px-pixel", Label: m.SettingsStreamingParamPixel(),
				Min: 1, Max: 5, Step: 1, DefaultVal: float64(def.Pixel),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().PixelTrail.Pixel) },
				FormatVal: fmtPxInt,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.PixelTrail.Pixel = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "px-tone", Label: m.SettingsStreamingParamTone(),
				Min: 10, Max: 100, Step: 1, DefaultVal: float64(def.Tone),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().PixelTrail.Tone) },
				FormatVal: fmtPct,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.PixelTrail.Tone = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "px-particles", Label: m.SettingsStreamingParamParticles(),
				Min: 0, Max: 8, Step: 1, DefaultVal: float64(def.Particles),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().PixelTrail.Particles) },
				FormatVal: fmtEach,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.PixelTrail.Particles = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})

		case markdown.StreamEffectBlurIn:
			def := markdown.DefaultBlurInParams()
			buildTuningSliderRow(tuningSliderSpec{
				Key: "blur-duration", Label: m.SettingsStreamingParamDuration(),
				Min: 100, Max: 1200, Step: 25, DefaultVal: float64(def.Duration),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().BlurIn.Duration) },
				FormatVal: fmtMs,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.BlurIn.Duration = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "blur-radius", Label: m.SettingsStreamingParamBlur(),
				Min: 0, Max: 8, Step: 0.5, DefaultVal: def.Blur,
				ReadVal:   func() float64 { return st.cfgSig.Get().BlurIn.Blur },
				FormatVal: fmtPxHalf,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.BlurIn.Blur = v
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})

		case markdown.StreamEffectRise:
			def := markdown.DefaultRiseParams()
			buildTuningSliderRow(tuningSliderSpec{
				Key: "rise-duration", Label: m.SettingsStreamingParamDuration(),
				Min: 100, Max: 1200, Step: 25, DefaultVal: float64(def.Duration),
				ReadVal:   func() float64 { return float64(st.cfgSig.Get().Rise.Duration) },
				FormatVal: fmtMs,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.Rise.Duration = int(math.Round(v))
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
			buildTuningSliderRow(tuningSliderSpec{
				Key: "rise-distance", Label: m.SettingsStreamingParamDistance(),
				Min: 0, Max: 10, Step: 0.5, DefaultVal: def.Distance,
				ReadVal:   func() float64 { return st.cfgSig.Get().Rise.Distance },
				FormatVal: fmtPxHalf,
				OnChange: func(v float64) {
					cfg := st.cfgSig.Peek()
					cfg.Rise.Distance = v
					st.ApplyConfig(c, m, cfg, false, true)
				},
			})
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
		FormatVal: func(v float64) string { return fmt.Sprintf("%d %s", int(math.Round(v)), speedUnit) },
		OnChange: func(v float64) {
			cfg := st.cfgSig.Peek()
			setActiveSpeed(&cfg, int(math.Round(v)))
			st.ApplyConfig(c, m, cfg, false, true)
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
