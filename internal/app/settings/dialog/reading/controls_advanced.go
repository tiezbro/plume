// controls_advanced.go 实现「设置 › 阅读排版」可展开的「更多参数」四组进阶控件。
package reading

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

func buildAdvancedControls(m locales.Messages, st *State, r ui.Reader[theme.Palette]) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:         "reading-more-params-toggle",
		Label:       func() string { return m.SettingsReadingMoreParams() },
		Tone:        primitive.ToneBare,
		Radius:      primitive.RadiusSM,
		Height:      24,
		FillWidth:   true,
		Padding:     s.Padding(0, 0),
		Align:       s.Center,
		Justify:     s.SpaceBetween,
		Expanded:    st.moreOpenSig.Get,
		HasExpanded: true,
		OnClick:     func() { st.moreOpenSig.Set(!st.moreOpenSig.Peek()) },
		Children: func(ist primitive.InteractiveState) {
			ui.Text(m.SettingsReadingMoreParams()).Style(
				s.FontSize(12), s.FontWeight(theme.WeightMedium),
				s.TextColor(func() s.Color {
					cur := r.Get()
					if ist.Hovered() || st.moreOpenSig.Get() {
						return cur.Ink
					}
					return cur.InkMuted
				}),
			)
			ui.Icon(func() *ui.SVG {
				if st.moreOpenSig.Get() {
					return icons.ChevronUp
				}
				return icons.ChevronDown
			}).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(func() s.Color {
					cur := r.Get()
					if ist.Hovered() || st.moreOpenSig.Get() {
						return cur.InkMuted
					}
					return cur.InkFaint
				}),
			)
		},
	})

	ui.Show(st.moreOpenSig.Get, func() {
		ui.Column().Key("reading-advanced-panel").Style(
			s.Width(s.Fill), s.Gap(10), s.Padding(6, 0, 0, 0),
		).Children(func() {
			buildAdvGroupHeader(r, m.SettingsReadingGroupInline(), false)
			buildAdvInlineGroup(m, st)

			buildAdvGroupHeader(r, m.SettingsReadingGroupCode(), true)
			buildAdvCodeGroup(m, st)

			buildAdvGroupHeader(r, m.SettingsReadingGroupProse(), true)
			buildAdvProseGroup(m, st)

			buildAdvGroupHeader(r, m.SettingsReadingGroupElements(), true)
			buildAdvElementsGroup(m, st)
		})
	})
}

func buildAdvGroupHeader(r ui.Reader[theme.Palette], title string, withDivider bool) {
	if withDivider {
		ui.Box().Style(
			s.Width(s.Fill), s.Height(1), s.Margin(6, 0, 2, 0),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		)
	}
	ui.Text(title).Style(
		s.FontSize(11), s.FontWeight(theme.WeightSemibold), s.Padding(2, 0, 0, 0),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
	)
}

func buildSwitchRow(key, label string, read func() bool, onChange func(bool)) {
	r := theme.Reader()
	sig := ui.NewSignal(ui.Untrack(read))
	ui.Watch(read, func(next, _ bool) {
		if sig.Peek() != next {
			sig.Set(next)
		}
	})
	ui.Row().Key("reading-row-"+key).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.MinHeight(28)).Children(func() {
		ui.Text(label).Style(
			s.Width(ctrlLabelW), s.FontSize(12), s.SingleLine(true), s.NoShrink(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		ui.Spacer()
		form.Switch("reading-sw-"+key, label, sig, onChange)
	})
}

func buildAdvInlineGroup(m locales.Messages, st *State) {
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "inline-size", RowKey: "reading-row-inline-size", SliderKey: "reading-slider-inline-size",
		Label: m.SettingsReadingParamInlineSize(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinInlineSizePct, Max: markdownstyle.MaxInlineSizePct, Step: 1, DefaultValue: 86,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().InlineSizePct) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d%%", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.InlineSizePct = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineSizePct = int(math.Round(v)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "inline-pad", RowKey: "reading-row-inline-pad", SliderKey: "reading-slider-inline-pad",
		Label: m.SettingsReadingParamInlinePad(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinInlinePaddingX, Max: markdownstyle.MaxInlinePaddingX, Step: 1, DefaultValue: 4,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().InlinePaddingX) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d px", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.InlinePaddingX = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.InlinePaddingX = int(math.Round(v)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "inline-radius", RowKey: "reading-row-inline-radius", SliderKey: "reading-slider-inline-radius",
		Label: m.SettingsReadingParamInlineRadius(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinInlineRadius, Max: markdownstyle.MaxInlineRadius, Step: 1, DefaultValue: 4,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().InlineRadius) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d px", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.InlineRadius = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineRadius = int(math.Round(v)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "inline-margin", RowKey: "reading-row-inline-margin", SliderKey: "reading-slider-inline-margin",
		Label: m.SettingsReadingParamInlineMargin(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: 0, Max: 0.35, Step: 0.01, DefaultValue: 0.18,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().InlineMarginBp) / 100.0 },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%.2f em", v) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.InlineMarginBp = int(math.Round(v * 100)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineMarginBp = int(math.Round(v * 100)) })
		},
	})
	buildSwitchRow("inline-bold", m.SettingsReadingParamInlineBold(),
		func() bool { return st.paramsSig.Get().InlineInheritBold },
		func(on bool) { st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineInheritBold = on }) },
	)

	modes := []markdownstyle.InlineColorMode{markdownstyle.ColorApp, markdownstyle.ColorSyntax, markdownstyle.ColorCustom}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "inline-color", RowKey: "reading-row-inline-color", ItemPrefix: "reading-seg-icolor-",
		Label: m.SettingsReadingParamInlineColor(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "app", Label: m.SettingsInlineCodeApp()},
			{Key: "syntax", Label: m.SettingsInlineCodeSyntax()},
			{Key: "custom", Label: m.SettingsInlineCodeCustom()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().InlineColorMode
			for i, v := range modes {
				if v == cur {
					return i
				}
			}
			return 0
		},
		OnSelect: func(idx int) {
			chosen := modes[min(max(idx, 0), len(modes)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineColorMode = chosen })
		},
	})

	ui.Show(func() bool { return st.paramsSig.Get().InlineColorMode == markdownstyle.ColorCustom }, func() {
		r := theme.Reader()
		colorPair := func(key, label string, dark, isBg bool) {
			readHex := func() string {
				sp := st.inlineSpecSig.Get()
				if dark {
					if isBg {
						return sp.DarkBg
					}
					return sp.DarkFg
				}
				if isBg {
					return sp.LightBg
				}
				return sp.LightFg
			}
			sig := ui.NewSignal(ui.Untrack(readHex))
			ui.Watch(readHex, func(next, _ string) {
				if sig.Peek() != next {
					sig.Set(next)
				}
			})
			ui.Row().Key("reading-color-"+key).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Text(label).Style(
					s.Grow(1), s.FontSize(12), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				form.ColorField(form.ColorFieldSpec{
					Key:      "reading-cf-" + key,
					Label:    label,
					Value:    sig,
					Width:    128,
					OnChange: func(hex string) { st.SaveCustomInlineColors(dark, isBg, hex) },
				})
			})
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(2, 0, 2, 0)).Children(func() {
			colorPair("lbg", m.SettingsInlineCodeLightBg(), false, true)
			colorPair("lfg", m.SettingsInlineCodeLightFg(), false, false)
			colorPair("dbg", m.SettingsInlineCodeDarkBg(), true, true)
			colorPair("dfg", m.SettingsInlineCodeDarkFg(), true, false)
		})
	})
}

func buildAdvCodeGroup(m locales.Messages, st *State) {
	buildSwitchRow("code-hide-hdr", m.SettingsReadingParamCodeHideHeader(),
		func() bool { return st.paramsSig.Get().CodeHideEmptyHeader },
		func(on bool) { st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeHideEmptyHeader = on }) },
	)
	borders := []markdownstyle.BorderStrength{markdownstyle.BorderNone, markdownstyle.BorderSubtle, markdownstyle.BorderStandard}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "code-border", RowKey: "reading-row-code-border", ItemPrefix: "reading-seg-cborder-",
		Label: m.SettingsReadingParamCodeBorder(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "none", Label: m.SettingsReadingBorderNone()},
			{Key: "subtle", Label: m.SettingsReadingBorderSubtle()},
			{Key: "standard", Label: m.SettingsReadingBorderStandard()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().CodeBorder
			for i, v := range borders {
				if v == cur {
					return i
				}
			}
			return 1
		},
		OnSelect: func(idx int) {
			chosen := borders[min(max(idx, 0), len(borders)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeBorder = chosen })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "code-radius", RowKey: "reading-row-code-radius", SliderKey: "reading-slider-code-radius",
		Label: m.SettingsReadingParamCodeRadius(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinCodeRadius, Max: markdownstyle.MaxCodeRadius, Step: 1, DefaultValue: 10,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().CodeRadius) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d px", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.CodeRadius = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeRadius = int(math.Round(v)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "code-pad", RowKey: "reading-row-code-pad", SliderKey: "reading-slider-code-pad",
		Label: m.SettingsReadingParamCodePadding(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinCodePadding, Max: markdownstyle.MaxCodePadding, Step: 1, DefaultValue: 14,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().CodePadding) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d px", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.CodePadding = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.CodePadding = int(math.Round(v)) })
		},
	})
	surfaces := []markdownstyle.SurfaceContrast{markdownstyle.SurfaceBlend, markdownstyle.SurfaceSubtle, markdownstyle.SurfaceDistinct}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "code-surface", RowKey: "reading-row-code-surface", ItemPrefix: "reading-seg-csurf-",
		Label: m.SettingsReadingParamCodeSurface(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "blend", Label: m.SettingsReadingSurfaceBlend()},
			{Key: "subtle", Label: m.SettingsReadingSurfaceSubtle()},
			{Key: "distinct", Label: m.SettingsReadingSurfaceDistinct()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().CodeSurface
			for i, v := range surfaces {
				if v == cur {
					return i
				}
			}
			return 1
		},
		OnSelect: func(idx int) {
			chosen := surfaces[min(max(idx, 0), len(surfaces)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeSurface = chosen })
		},
	})
	buildSwitchRow("code-wrap", m.SettingsReadingParamCodeWrap(),
		func() bool { return st.paramsSig.Get().CodeWrap },
		func(on bool) { st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeWrap = on }) },
	)
}

func buildAdvProseGroup(m locales.Messages, st *State) {
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "block-gap", RowKey: "reading-row-block-gap", SliderKey: "reading-slider-block-gap",
		Label: m.SettingsReadingParamBlockGap(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: 0.50, Max: 1.30, Step: 0.02, DefaultValue: 0.86,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().BlockSpacingPct) / 100.0 },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%.2f em", v) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.BlockSpacingPct = int(math.Round(v * 100)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.BlockSpacingPct = int(math.Round(v * 100)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "item-gap", RowKey: "reading-row-item-gap", SliderKey: "reading-slider-item-gap",
		Label: m.SettingsReadingParamItemGap(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: 0.18, Max: 0.75, Step: 0.01, DefaultValue: 0.43,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().ItemSpacingPct) / 100.0 },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%.2f em", v) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.ItemSpacingPct = int(math.Round(v * 100)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.ItemSpacingPct = int(math.Round(v * 100)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "list-indent", RowKey: "reading-row-list-indent", SliderKey: "reading-slider-list-indent",
		Label: m.SettingsReadingParamListIndent(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: 1.10, Max: 2.00, Step: 0.05, DefaultValue: 1.55,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().ListIndentPct) / 100.0 },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%.2f em", v) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.ListIndentPct = int(math.Round(v * 100)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.ListIndentPct = int(math.Round(v * 100)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "tracking", RowKey: "reading-row-tracking", SliderKey: "reading-slider-tracking",
		Label: m.SettingsReadingParamTracking(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: -0.020, Max: 0.040, Step: 0.002, DefaultValue: 0,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().LetterSpacingBp) / 1000.0 },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%.3f em", v) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.LetterSpacingBp = int(math.Round(v * 1000)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.LetterSpacingBp = int(math.Round(v * 1000)) })
		},
	})
}

func buildAdvElementsGroup(m locales.Messages, st *State) {
	scales := []markdownstyle.HeadingScale{markdownstyle.HeadingSubtle, markdownstyle.HeadingStandard, markdownstyle.HeadingProminent}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "heading-scale", RowKey: "reading-row-heading-scale", ItemPrefix: "reading-seg-hscale-",
		Label: m.SettingsReadingParamHeadingScale(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "subtle", Label: m.SettingsReadingHeadingSubtle()},
			{Key: "standard", Label: m.SettingsReadingHeadingStandard()},
			{Key: "prominent", Label: m.SettingsReadingHeadingProminent()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().HeadingScale
			for i, v := range scales {
				if v == cur {
					return i
				}
			}
			return 1
		},
		OnSelect: func(idx int) {
			chosen := scales[min(max(idx, 0), len(scales)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.HeadingScale = chosen })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "heading-gap", RowKey: "reading-row-heading-gap", SliderKey: "reading-slider-heading-gap",
		Label: m.SettingsReadingParamHeadingGap(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinHeadingGapPct, Max: markdownstyle.MaxHeadingGapPct, Step: 5, DefaultValue: 100,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().HeadingGapPct) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d%%", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.HeadingGapPct = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.HeadingGapPct = int(math.Round(v)) })
		},
	})
	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "quote-w", RowKey: "reading-row-quote-w", SliderKey: "reading-slider-quote-w",
		Label: m.SettingsReadingParamQuoteWidth(), LabelWidth: ctrlLabelW, ValueWidth: ctrlValueW,
		Min: markdownstyle.MinQuoteBarWidth, Max: markdownstyle.MaxQuoteBarWidth, Step: 1, DefaultValue: 2,
		ReadVal:   func() float64 { return float64(st.paramsSig.Get().QuoteBarWidth) },
		ResetGen:  st.resetGenSig,
		FormatVal: func(v float64) string { return fmt.Sprintf("%d px", int(math.Round(v))) },
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *markdownstyle.Parameters) { p.QuoteBarWidth = int(math.Round(v)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *markdownstyle.Parameters) { p.QuoteBarWidth = int(math.Round(v)) })
		},
	})
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "quote-tone", RowKey: "reading-row-quote-tone", ItemPrefix: "reading-seg-qtone-",
		Label: m.SettingsReadingParamQuoteTone(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "neutral", Label: m.SettingsReadingQuoteNeutral()},
			{Key: "accent", Label: m.SettingsReadingQuoteAccent()},
		},
		ReadIndex: func() int {
			if st.paramsSig.Get().QuoteTone == markdownstyle.QuoteAccent {
				return 1
			}
			return 0
		},
		OnSelect: func(idx int) {
			tone := markdownstyle.QuoteNeutral
			if idx == 1 {
				tone = markdownstyle.QuoteAccent
			}
			st.CommitParam(func(p *markdownstyle.Parameters) { p.QuoteTone = tone })
		},
	})
	rules := []markdownstyle.RuleStrength{markdownstyle.RuleSubtle, markdownstyle.RuleStandard, markdownstyle.RuleHidden}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "rule", RowKey: "reading-row-rule", ItemPrefix: "reading-seg-rule-",
		Label: m.SettingsReadingParamRule(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "subtle", Label: m.SettingsReadingRuleSubtle()},
			{Key: "standard", Label: m.SettingsReadingRuleStandard()},
			{Key: "hidden", Label: m.SettingsReadingRuleHidden()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().RuleStrength
			for i, v := range rules {
				if v == cur {
					return i
				}
			}
			return 0
		},
		OnSelect: func(idx int) {
			chosen := rules[min(max(idx, 0), len(rules)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.RuleStrength = chosen })
		},
	})
	densities := []markdownstyle.TableDensity{markdownstyle.TableCompact, markdownstyle.TableStandard, markdownstyle.TableRelaxed}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "table-density", RowKey: "reading-row-table-density", ItemPrefix: "reading-seg-tdens-",
		Label: m.SettingsReadingParamTableDensity(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "compact", Label: m.SettingsReadingSpacingCompact()},
			{Key: "standard", Label: m.SettingsReadingSpacingComfort()},
			{Key: "relaxed", Label: m.SettingsReadingSpacingRelaxed()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().TableDensity
			for i, v := range densities {
				if v == cur {
					return i
				}
			}
			return 1
		},
		OnSelect: func(idx int) {
			chosen := densities[min(max(idx, 0), len(densities)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.TableDensity = chosen })
		},
	})
	buildSwitchRow("table-zebra", m.SettingsReadingParamTableZebra(),
		func() bool { return st.paramsSig.Get().TableZebra },
		func(on bool) { st.CommitParam(func(p *markdownstyle.Parameters) { p.TableZebra = on }) },
	)
	links := []markdownstyle.LinkUnderlineMode{markdownstyle.LinkUnderlineHover, markdownstyle.LinkUnderlineAlways, markdownstyle.LinkUnderlineNever}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key: "link-underline", RowKey: "reading-row-link-underline", ItemPrefix: "reading-seg-link-",
		Label: m.SettingsReadingParamLinkUnderline(), LabelWidth: ctrlLabelW,
		Items: []form.TuningSegmentItem{
			{Key: "hover", Label: m.SettingsReadingLinkHover()},
			{Key: "always", Label: m.SettingsReadingLinkAlways()},
			{Key: "never", Label: m.SettingsReadingLinkNever()},
		},
		ReadIndex: func() int {
			cur := st.paramsSig.Get().LinkUnderline
			for i, v := range links {
				if v == cur {
					return i
				}
			}
			return 0
		},
		OnSelect: func(idx int) {
			chosen := links[min(max(idx, 0), len(links)-1)]
			st.CommitParam(func(p *markdownstyle.Parameters) { p.LinkUnderline = chosen })
		},
	})
}
