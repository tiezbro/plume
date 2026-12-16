// controls.go 实现「设置 › 阅读排版」下半区控制台：5 套预设选项卡、皮肤推荐联动条、左栏说明与右栏 5 项常用控件。
package reading

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/prefs"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

const (
	ctrlLabelW float32 = 84
	ctrlValueW float32 = 64
)

func buildControlsPanel(m locales.Messages, st *State) {
	ui.Column().Key("reading-tuning-panel").Style(
		s.Width(s.Fill), s.Padding(6, 18, 18, 18), s.Gap(16),
	).Children(func() {
		buildPresetTabsBar(m, st)
		buildPluginSourceBar(m, st)
		buildControlsBody(m, st)
	})
}

func presetMeta(m locales.Messages, id markdownstyle.PresetID, isCustom bool) (title, desc string, icon *ui.SVG) {
	if isCustom {
		return m.SettingsReadingPresetCustom(), m.SettingsReadingPresetCustomDesc(), icons.Sliders
	}
	switch id {
	case markdownstyle.PresetCodex:
		return m.SettingsReadingPresetCodex(), m.SettingsReadingPresetCodexDesc(), icons.FileText
	case markdownstyle.PresetMinimal:
		return m.SettingsReadingPresetMinimal(), m.SettingsReadingPresetMinimalDesc(), icons.Minus
	case markdownstyle.PresetCompact:
		return m.SettingsReadingPresetCompact(), m.SettingsReadingPresetCompactDesc(), icons.Minimize2
	default:
		return m.SettingsReadingPresetAiry(), m.SettingsReadingPresetAiryDesc(), icons.Sparkles
	}
}

func buildPresetTabsBar(m locales.Messages, st *State) {
	r := theme.Reader()
	bar := ui.Row().Key("reading-preset-tabs").Role(ui.RoleRadioGroup).Label(m.SettingsReadingTitle()).Style(
		s.Width(s.Fill), s.Padding(3), s.Gap(3), s.Radius(10), s.Wrap(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGBA(15, 23, 42, 0.045).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
			return s.Background(bg)
		}),
	)

	buildTab := func(key, label string, icon *ui.SVG, selected func() bool, onClick func()) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:          "reading-tab-" + key,
			Label:        func() string { return label },
			Tone:         primitive.ToneBare,
			CustomRadius: 7,
			Height:       30,
			Padding:      s.Padding(0, 8),
			Gap:          5,
			Align:        s.Center,
			Justify:      s.Center,
			Role:         ui.RoleRadio,
			Selected:     selected,
			ExtraStyle: []s.Attr{
				s.Grow(1), s.Basis(92), s.MinWidth(76),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if selected() {
						activeBg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.14), cur.DarkMix)
						return s.Of(s.Background(activeBg), theme.PillShadowAttr(cur.DarkMix))
					}
					hoverBg := s.RGBA(15, 23, 42, 0.04).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
					return s.Of(s.Background(s.RGBA(0, 0, 0, 0)), s.Hover(s.Background(hoverBg)))
				}),
			},
			OnClick: onClick,
			Children: func(_ primitive.InteractiveState) {
				ui.Icon(icon).Style(
					s.Width(13), s.Height(13), s.NoShrink(true),
					s.TextColor(func() s.Color {
						cur := r.Get()
						if selected() {
							return cur.Accent
						}
						return cur.IconMuted
					}),
				)
				ui.Text(label).Style(
					s.FontSize(12), s.SingleLine(true),
					s.Dynamic(func() s.Attr {
						cur := r.Get()
						if selected() {
							return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Ink))
						}
						return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
					}),
				)
			},
		})
	}

	bar.Children(func() {
		for _, pid := range markdownstyle.AllPresets {
			id := pid
			label, _, icon := presetMeta(m, id, false)
			buildTab(string(id), label, icon, func() bool {
				snap := st.prefSig.Get()
				return snap.Source == prefs.MarkdownBuiltin && snap.Preset == id
			}, func() {
				st.SelectPreset(id)
			})
		}
		customLabel, _, customIcon := presetMeta(m, markdownstyle.PresetAiry, true)
		buildTab("custom", customLabel, customIcon, func() bool {
			return st.prefSig.Get().Source == prefs.MarkdownCustom
		}, func() {
			st.SelectCustom()
		})
	})
}

func buildPluginSourceBar(m locales.Messages, st *State) {
	r := theme.Reader()
	hasPluginSource := ui.NewMemo(func() bool {
		_ = st.skinRevSig.Get()
		snap := st.prefSig.Get()
		if snap.Source == prefs.MarkdownPlugin {
			return true
		}
		return len(st.readSkinView().ExternalMarkdownPresets()) > 0
	})
	ui.Show(hasPluginSource.Get, func() {
		ui.Column().Key("reading-plugin-source-bar").Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(10), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGBA(15, 23, 42, 0.03).Mix(s.RGBA(255, 255, 255, 0.045), cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.06).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Background(bg), s.BorderColor(bd))
			}),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(icons.Palette).Style(
					s.Width(13), s.Height(13), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
				ui.Text(m.SettingsReadingSourceRowTitle()).Style(
					s.FontSize(12), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
			})
			ui.DynamicOn(st.skinRevSig.Get, func(uint64) {
				presets := st.readSkinView().ExternalMarkdownPresets()
				if len(presets) == 0 {
					return
				}
				ui.Row().Key("reading-plugin-preset-chips").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
					for _, item := range presets {
						ext := item
						buildPluginPresetChip(st, r, ext)
					}
				})
			})
		})
	})
}

func buildPluginPresetChip(st *State, r ui.Reader[theme.Palette], ext skinstudio.ExternalMarkdownPreset) {
	isSel := func() bool {
		snap := st.prefSig.Get()
		return snap.Source == prefs.MarkdownPlugin && snap.PluginID == ext.PluginID && snap.SkinID == ext.SkinID
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          "reading-plugin-chip-" + ext.PluginID + "-" + ext.SkinID,
		Label:        func() string { return ext.SkinName },
		Tone:         primitive.ToneBare,
		CustomRadius: 999,
		Height:       24,
		Padding:      s.Padding(0, 10),
		Align:        s.Center,
		Justify:      s.Center,
		ShrinkZero:   true,
		Selected:     isSel,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				if isSel() {
					return s.Of(s.Background(cur.AccentDim), s.BorderColor(cur.Accent.Alpha(0.45)))
				}
				bg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.08).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Background(bg), s.BorderColor(bd))
			}),
		},
		OnClick: func() { st.SelectPluginPreset(ext.PluginID, ext.SkinID) },
		Children: func(_ primitive.InteractiveState) {
			ui.Text(ext.SkinName).Style(
				s.FontSize(11.5), s.SingleLine(true),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if isSel() {
						return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Accent))
					}
					return s.TextColor(cur.InkMuted)
				}),
			)
		},
	})
}

func buildControlsBody(m locales.Messages, st *State) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })

	followSig := ui.NewSignal(st.prefSig.Peek().Source == prefs.MarkdownSkin)
	ui.Watch(st.prefSig.Get, func(snap, _ prefs.MarkdownStyleSnapshot) {
		next := snap.Source == prefs.MarkdownSkin
		if followSig.Peek() != next {
			followSig.Set(next)
		}
	})

	ui.Row().Key("reading-controls-body").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Start), s.GapX(24), s.GapY(16),
	).Children(func() {
		// 左栏：当前方案标题、说明、「跟随当前皮肤」开关与来源提示。
		ui.Column().Key("reading-controls-left").Style(
			s.Grow(1), s.Basis(196), s.MinWidth(180), s.MaxWidth(232), s.Gap(8),
		).Children(func() {
			ui.Text(func() string {
				snap := st.prefSig.Get()
				if snap.Source == prefs.MarkdownCustom {
					t, _, _ := presetMeta(m, markdownstyle.PresetAiry, true)
					return t
				}
				if snap.Source == prefs.MarkdownPlugin || snap.Source == prefs.MarkdownSkin {
					_, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
					if meta.SkinName != "" {
						return meta.SkinName
					}
				}
				t, _, _ := presetMeta(m, snap.Preset, false)
				return t
			}).Style(s.FontSize(18), s.FontWeight(theme.WeightSemibold), s.LineHeight(1.25), s.TextColor(ink))

			ui.Text(func() string {
				_ = st.skinRevSig.Get()
				snap := st.prefSig.Get()
				switch snap.Source {
				case prefs.MarkdownCustom:
					_, d, _ := presetMeta(m, markdownstyle.PresetAiry, true)
					return d
				case prefs.MarkdownPlugin:
					_, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
					if meta.EffectiveSource == prefs.MarkdownPlugin && meta.SkinName != "" {
						return m.SettingsReadingPluginSourceActive(meta.SkinName)
					}
				case prefs.MarkdownSkin:
					_, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
					if meta.EffectiveSource == prefs.MarkdownSkin && meta.SkinName != "" {
						return m.SettingsReadingFollowSkinActive(meta.SkinName)
					}
					return m.SettingsReadingFollowSkinFallback(PresetDisplayName(m, meta.Preset))
				}
				_, d, _ := presetMeta(m, snap.Preset, false)
				return d
			}).Style(s.FontSize(12.5), s.LineHeight(1.5), s.TextColor(inkMuted))

			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				form.Switch("reading-follow-skin-switch", m.SettingsReadingFollowSkin(), followSig, func(on bool) {
					st.SetFollowSkin(on)
				})
				ui.Text(m.SettingsReadingFollowSkin()).Style(s.FontSize(12), s.TextColor(inkMuted))
			})

			ui.Show(func() bool {
				snap := st.prefSig.Get()
				return snap.Source == prefs.MarkdownPlugin || snap.Source == prefs.MarkdownSkin
			}, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Icon(icons.Sparkles).Style(s.Width(12), s.Height(12), s.TextColor(accent))
					ui.Text(m.SettingsReadingPluginBadge()).Style(s.FontSize(11.5), s.FontWeight(theme.WeightMedium), s.TextColor(accent))
				})
			})
		})

		// 右栏：5 项常用控件 + 可展开的「更多参数」进阶区。
		ui.Column().Key("reading-controls-right").Style(
			s.Grow(2), s.Basis(340), s.MinWidth(260), s.Gap(8),
		).Children(func() {
			buildBasicControls(m, st)
			buildAdvancedControls(m, st, r)
		})
	})
}

func buildBasicControls(m locales.Messages, st *State) {
	inlineStyles := []markdownstyle.InlineCodeStyle{
		markdownstyle.InlineNone,
		markdownstyle.InlineTint,
		markdownstyle.InlinePill,
		markdownstyle.InlineOutline,
	}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key:        "reading-inline-style",
		RowKey:     "reading-row-inline-style",
		ItemPrefix: "reading-seg-inline-",
		Label:      m.SettingsReadingParamInlineStyle(),
		LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "none", Label: m.SettingsReadingInlineNone()},
			{Key: "tint", Label: m.SettingsReadingInlineTint()},
			{Key: "pill", Label: m.SettingsReadingInlinePill()},
			{Key: "outline", Label: m.SettingsReadingInlineOutline()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().InlineStyle
			for i, v := range inlineStyles {
				if v == cur {
					return i
				}
			}
			return 1
		},
		OnSelect: func(idx int) {
			chosen := inlineStyles[min(max(idx, 0), len(inlineStyles)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) {
				p.InlineStyle = chosen
				if chosen != markdownstyle.InlineNone && p.InlineTintPct == 0 {
					p.InlineTintPct = 4
				}
				if chosen == markdownstyle.InlinePill {
					if p.InlineRadius < 5 {
						p.InlineRadius = 6
					}
					if p.InlinePaddingX < 5 {
						p.InlinePaddingX = 6
					}
				}
			})
		},
	})

	isInlineNone := ui.NewMemo(func() bool {
		return st.paramsSig.Get().InlineStyle == markdownstyle.InlineNone
	})
	ui.DynamicOn(isInlineNone.Get, func(disabled bool) {
		op := float32(1)
		if disabled {
			op = 0.45
		}
		ui.Box().Style(s.Width(s.Fill), s.Opacity(op)).Children(func() {
			form.TuningSliderRow(form.TuningSliderSpec{
				Key: "inline-tint", RowKey: "reading-row-inline-tint", SliderKey: "reading-slider-inline-tint",
				Label: m.SettingsReadingParamInlineTint(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
				Min: markdownstyle.MinInlineTintPct, Max: markdownstyle.MaxInlineTintPct, Step: 1, DefaultValue: 4,
				Disabled:  disabled,
				ReadVal:   func() float64 { return float64(st.paramsSig.Get().InlineTintPct) },
				ResetGen:  st.resetGenSig,
				FormatVal: func(v float64) string { return fmt.Sprintf("%d%%", int(math.Round(v))) },
				OnPreview: func(v float64) {
					st.PreviewParam(func(p *markdownstyle.Parameters) { p.InlineTintPct = int(math.Round(v)) })
				},
				OnCommit: func(v float64) {
					st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineTintPct = int(math.Round(v)) })
				},
			})
		})
	})

	codeStyles := []markdownstyle.CodeBlockStyle{
		markdownstyle.CodeCard,
		markdownstyle.CodeFloating,
		markdownstyle.CodeBorderless,
		markdownstyle.CodeTerminal,
	}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key:        "reading-code-style",
		RowKey:     "reading-row-code-style",
		ItemPrefix: "reading-seg-code-",
		Label:      m.SettingsReadingParamCodeStyle(),
		LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "card", Label: m.SettingsReadingCodeCard()},
			{Key: "floating", Label: m.SettingsReadingCodeFloating()},
			{Key: "borderless", Label: m.SettingsReadingCodeBorderless()},
			{Key: "terminal", Label: m.SettingsReadingCodeTerminal()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().CodeStyle
			for i, v := range codeStyles {
				if v == cur {
					return i
				}
			}
			return 0
		},
		OnSelect: func(idx int) {
			chosen := codeStyles[min(max(idx, 0), len(codeStyles)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeStyle = chosen })
		},
	})

	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "line-height", RowKey: "reading-row-line-height", SliderKey: "reading-slider-line-height",
		Label: m.SettingsReadingParamLineHeight(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: 1.45, Max: 1.95, Step: 0.01, DefaultValue: 1.68,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().LineHeightPct) / 100.0 },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%.2f", v) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.LineHeightPct = int(math.Round(v * 100)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.LineHeightPct = int(math.Round(v * 100)) })
		},
	})

	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key:        "reading-spacing",
		RowKey:     "reading-row-spacing",
		ItemPrefix: "reading-seg-spacing-",
		Label:      m.SettingsReadingParamSpacing(),
		LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "compact", Label: m.SettingsReadingSpacingCompact()},
			{Key: "comfort", Label: m.SettingsReadingSpacingComfort()},
			{Key: "relaxed", Label: m.SettingsReadingSpacingRelaxed()},
		},
		ReadIndex: func() int { return markdownstyle.SpacingTier(st.paramsSig.Get()) },
		OnSelect: func(idx int) {
			st.CommitParam(func(p *markdownstyle.Parameters) {
				markdownstyle.ApplySpacingTier(p, idx)
			})
			st.bumpResetGen()
		},
	})
}
