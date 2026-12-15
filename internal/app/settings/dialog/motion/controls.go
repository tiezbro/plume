// controls.go 实现「设置 › 交互动效」下半区方案控制台：
// 5 套方案选项卡（清透/轻息/聚焦/瞬切/自定义）、可选皮肤插件建议联动条与常驻丝滑调参面板（切换自定义绝不重建失焦）。
package motion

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
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildMotionControlsPanel(m locales.Messages, st *State) {
	ui.Column().Key("motion-tuning-panel").Style(
		s.Width(s.Fill), s.Padding(6, 18, 18, 18), s.Gap(16),
	).Children(func() {
		buildPresetTabsBar(m, st)
		buildPluginMotionBar(m, st)
		buildMotionControlsBody(m, st)
	})
}

func presetMeta(m locales.Messages, id motion.PresetID, isCustom bool) (title, desc string, icon *ui.SVG) {
	if isCustom {
		return m.SettingsMotionPresetCustom(), m.SettingsMotionPresetCustomDesc(), icons.Sliders
	}
	switch id {
	case motion.PresetBreathe:
		return m.SettingsMotionPresetBreathe(), m.SettingsMotionPresetBreatheDesc(), icons.Activity
	case motion.PresetFocus:
		return m.SettingsMotionPresetFocus(), m.SettingsMotionPresetFocusDesc(), icons.ZoomIn
	case motion.PresetInstant:
		return m.SettingsMotionPresetInstant(), m.SettingsMotionPresetInstantDesc(), icons.Zap
	default:
		return m.SettingsMotionPresetClear(), m.SettingsMotionPresetClearDesc(), icons.Sparkles
	}
}

func buildPresetTabsBar(m locales.Messages, st *State) {
	r := theme.Reader()
	bar := ui.Row().Key("motion-preset-tabs").Role(ui.RoleRadioGroup).Label(m.SettingsMotionTitle()).Style(
		s.Width(s.Fill), s.Padding(3), s.Gap(3), s.Radius(10), s.Wrap(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGBA(15, 23, 42, 0.045).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
			return s.Background(bg)
		}),
	)

	buildTab := func(key, label string, icon *ui.SVG, selected func() bool, onClick func()) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:          "motion-tab-" + key,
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
					return s.Of(
						s.Background(s.RGBA(0, 0, 0, 0)),
						s.Hover(s.Background(hoverBg)),
					)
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
		for _, presetID := range motion.AllPresets {
			pid := presetID
			label, _, icon := presetMeta(m, pid, false)
			buildTab(string(pid), label, icon, func() bool {
				snap := st.prefSig.Get()
				return snap.Source == prefs.MotionBuiltin && snap.Preset == pid
			}, func() {
				st.SelectPreset(pid)
			})
		}
		customLabel, _, customIcon := presetMeta(m, motion.PresetClear, true)
		buildTab("custom", customLabel, customIcon, func() bool {
			return st.prefSig.Get().Source == prefs.MotionCustom
		}, func() {
			st.SelectCustom()
		})
	})
}

func buildPluginMotionBar(m locales.Messages, st *State) {
	r := theme.Reader()
	hasPluginSourceMemo := ui.NewMemo(func() bool {
		_ = st.skinRevSig.Get()
		snap := st.prefSig.Get()
		if snap.Source == prefs.MotionSkin || snap.Source == prefs.MotionPlugin {
			return true
		}
		return len(st.readSkinView().ExternalMotionPresets()) > 0
	})

	ui.Show(hasPluginSourceMemo.Get, func() {
		followSig := ui.NewSignal(st.prefSig.Peek().Source == prefs.MotionSkin)
		ui.Watch(st.prefSig.Get, func(snap, _ prefs.MotionSnapshot) {
			next := snap.Source == prefs.MotionSkin
			if followSig.Peek() != next {
				followSig.Set(next)
			}
		})

		ui.Column().Key("motion-plugin-source-bar").Style(
			s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(10), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGBA(15, 23, 42, 0.03).Mix(s.RGBA(255, 255, 255, 0.045), cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.06).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Background(bg), s.BorderColor(bd))
			}),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.GapX(10), s.GapY(6)).Children(func() {
				ui.Icon(icons.Palette).Style(
					s.Width(13), s.Height(13), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
				ui.Text(m.SettingsMotionSourceRowTitle()).Style(
					s.FontSize(12), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				ui.Spacer()
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(m.SettingsMotionFollowSkin()).Style(
						s.FontSize(11.5), s.SingleLine(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
					form.Switch("motion-follow-skin-switch", m.SettingsMotionFollowSkin(), followSig, func(on bool) {
						st.SetFollowSkin(on)
					})
				})
			})

			ui.DynamicOn(st.skinRevSig.Get, func(uint64) {
				presets := st.readSkinView().ExternalMotionPresets()
				if len(presets) == 0 {
					return
				}
				ui.Row().Key("motion-plugin-preset-chips").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
					for _, item := range presets {
						ext := item
						buildPluginPresetChip(m, st, r, ext)
					}
				})
			})
		})
	})
}

func buildPluginPresetChip(m locales.Messages, st *State, r ui.Reader[theme.Palette], ext skinstudio.ExternalMotionPreset) {
	isSel := func() bool {
		snap := st.prefSig.Get()
		return snap.Source == prefs.MotionPlugin && snap.PluginID == ext.PluginID && snap.SkinID == ext.SkinID
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          "motion-plugin-chip-" + ext.PluginID + "-" + ext.SkinID,
		Label:        func() string { return ext.SkinName },
		Tone:         primitive.ToneBare,
		CustomRadius: 999,
		Height:       24,
		Padding:      s.Padding(0, 10),
		Gap:          5,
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
		OnClick: func() {
			st.SelectPluginPreset(ext.PluginID, ext.SkinID)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Text(ext.SkinName).Style(
				s.FontSize(11.5), s.SingleLine(true),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if isSel() {
						return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Accent))
					}
					return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
				}),
			)
		},
	})
}

func buildMotionControlsBody(m locales.Messages, st *State) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })

	// 调参区左右双栏在窄屏自动换行；滑块控件常驻，绝不因首次拖动自动切入「自定义」而重建导致丢指针捕获。
	ui.Row().Key("motion-controls-body").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Start), s.GapX(24), s.GapY(16),
	).Children(func() {
		// 左栏：当前方案标题、说明与皮肤插件来源提示（零多余小图标按钮）。
		ui.Column().Key("motion-controls-left").Style(
			s.Grow(1), s.Basis(196), s.MinWidth(180), s.MaxWidth(232), s.Gap(8),
		).Children(func() {
			ui.Text(func() string {
				snap := st.prefSig.Get()
				if snap.Source == prefs.MotionCustom {
					t, _, _ := presetMeta(m, motion.PresetClear, true)
					return t
				}
				if snap.Source == prefs.MotionPlugin || snap.Source == prefs.MotionSkin {
					_, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), false)
					if meta.SkinName != "" {
						return meta.SkinName
					}
				}
				t, _, _ := presetMeta(m, snap.Preset, false)
				return t
			}).Style(
				s.FontSize(18), s.FontWeight(theme.WeightSemibold), s.LineHeight(1.25),
				s.TextColor(ink),
			)

			ui.Text(func() string {
				_ = st.skinRevSig.Get()
				snap := st.prefSig.Get()
				switch snap.Source {
				case prefs.MotionCustom:
					_, d, _ := presetMeta(m, motion.PresetClear, true)
					return d
				case prefs.MotionPlugin:
					_, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), false)
					if meta.EffectiveSource == prefs.MotionPlugin && meta.SkinName != "" {
						return m.SettingsMotionPluginSourceActive(meta.SkinName)
					}
				case prefs.MotionSkin:
					_, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), false)
					if meta.EffectiveSource == prefs.MotionSkin && meta.SkinName != "" {
						return m.SettingsMotionFollowSkinActive(meta.SkinName)
					}
					return m.SettingsMotionFollowSkinFallback(PresetDisplayName(m, meta.Preset))
				}
				_, d, _ := presetMeta(m, snap.Preset, false)
				return d
			}).Style(
				s.FontSize(12.5), s.LineHeight(1.5),
				s.TextColor(inkMuted),
			)

			ui.Show(func() bool {
				snap := st.prefSig.Get()
				return snap.Source == prefs.MotionPlugin || snap.Source == prefs.MotionSkin
			}, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Icon(icons.Sparkles).Style(s.Width(12), s.Height(12), s.TextColor(accent))
					ui.Text(m.SettingsMotionPluginBadge()).Style(s.FontSize(11.5), s.FontWeight(theme.WeightMedium), s.TextColor(accent))
				})
			})
		})

		// 右栏：常驻基础参数（最多 5 行）+ 可展开的「更多参数」进阶区。
		ui.Column().Key("motion-controls-right").Style(
			s.Grow(2), s.Basis(320), s.MinWidth(240), s.Gap(8),
		).Children(func() {
			buildBasicMotionControls(m, st)
			buildAdvancedMotionControls(m, st, r)
		})
	})
}

func buildBasicMotionControls(m locales.Messages, st *State) {
	styleItems := []form.TuningSegmentItem{
		{Key: "fade", Label: m.SettingsMotionStyleFade()},
		{Key: "shift", Label: m.SettingsMotionStyleShift()},
		{Key: "focus", Label: m.SettingsMotionStyleFocus()},
		{Key: "instant", Label: m.SettingsMotionStyleInstant()},
	}
	form.TuningSegmentRow(form.TuningSegmentSpec{
		Key:        "motion-style",
		RowKey:     "motion-row-style",
		ItemPrefix: "motion-seg-style-",
		Label:      m.SettingsMotionParamStyle(),
		LabelWidth: 72,
		Items:      styleItems,
		ReadIndex: func() int {
			switch st.paramsSig.Get().ContentStyle {
			case motion.ContentShift:
				return 1
			case motion.ContentFocus:
				return 2
			case motion.ContentInstant:
				return 3
			default:
				return 0
			}
		},
		OnSelect: func(idx int) {
			styles := []motion.ContentStyle{motion.ContentFade, motion.ContentShift, motion.ContentFocus, motion.ContentInstant}
			chosen := styles[min(max(idx, 0), len(styles)-1)]
			st.CommitParam(func(p *motion.Parameters) {
				p.ContentStyle = chosen
				switch chosen {
				case motion.ContentShift:
					if p.OffsetQuarterDIP == 0 {
						p.OffsetQuarterDIP = 8
					}
					if p.ContentMS == 0 {
						p.ContentMS = 190
					}
					if p.StartAlphaPct >= 100 {
						p.StartAlphaPct = 76
					}
				case motion.ContentFocus:
					if p.ScaleBasisPoints == 0 {
						p.ScaleBasisPoints = 50
					}
					if p.ContentMS == 0 {
						p.ContentMS = 180
					}
					if p.StartAlphaPct >= 100 {
						p.StartAlphaPct = 80
					}
				case motion.ContentFade:
					if p.ContentMS == 0 {
						p.ContentMS = 140
					}
					if p.StartAlphaPct >= 100 {
						p.StartAlphaPct = 84
					}
				}
			})
		},
	})

	isNotInstant := func() bool { return st.paramsSig.Get().ContentStyle != motion.ContentInstant }
	isShiftStyle := func() bool { return st.paramsSig.Get().ContentStyle == motion.ContentShift }
	isFocusStyle := func() bool { return st.paramsSig.Get().ContentStyle == motion.ContentFocus }

	ui.Show(isNotInstant, func() {
		ui.Column().Key("motion-content-sliders").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			form.TuningSliderRow(form.TuningSliderSpec{
				Key: "content-ms", RowKey: "motion-row-duration", SliderKey: "motion-slider-duration",
				Label: m.SettingsMotionParamDuration(), LabelWidth: 72, ValueWidth: 64,
				Min: motion.MinContentMS, Max: motion.MaxContentMS, Step: 5, DefaultValue: 140,
				ReadVal: func() float64 {
					ms := st.paramsSig.Get().ContentMS
					if ms <= 0 {
						return 140
					}
					return float64(ms)
				},
				ResetGen:  st.resetGenSig,
				FormatVal: func(v float64) string { return fmt.Sprintf("%d ms", int(math.Round(v))) },
				OnPreview: func(v float64) {
					st.PreviewParam(func(p *motion.Parameters) { p.ContentMS = int(math.Round(v)) })
				},
				OnCommit: func(v float64) {
					st.CommitParam(func(p *motion.Parameters) { p.ContentMS = int(math.Round(v)) })
				},
			})

			form.TuningSliderRow(form.TuningSliderSpec{
				Key: "start-alpha", RowKey: "motion-row-alpha", SliderKey: "motion-slider-alpha",
				Label: m.SettingsMotionParamAlpha(), LabelWidth: 72, ValueWidth: 64,
				Min: motion.MinStartAlphaPct, Max: motion.MaxStartAlphaPct, Step: 1, DefaultValue: 84,
				ReadVal:   func() float64 { return float64(st.paramsSig.Get().StartAlphaPct) },
				ResetGen:  st.resetGenSig,
				FormatVal: func(v float64) string { return fmt.Sprintf("%d%%", int(math.Round(v))) },
				OnPreview: func(v float64) {
					st.PreviewParam(func(p *motion.Parameters) { p.StartAlphaPct = int(math.Round(v)) })
				},
				OnCommit: func(v float64) {
					st.CommitParam(func(p *motion.Parameters) { p.StartAlphaPct = int(math.Round(v)) })
				},
			})

			// 位移距离与聚焦缩放严格互斥，仅在对应过渡样式下呈现。
			ui.Show(isShiftStyle, func() {
				form.TuningSliderRow(form.TuningSliderSpec{
					Key: "offset-dip", RowKey: "motion-row-offset", SliderKey: "motion-slider-offset",
					Label: m.SettingsMotionParamOffset(), LabelWidth: 72, ValueWidth: 64,
					Min: 0, Max: 3, Step: 0.25, DefaultValue: 2,
					ReadVal:  func() float64 { return float64(st.paramsSig.Get().OffsetQuarterDIP) * 0.25 },
					ResetGen: st.resetGenSig,
					FormatVal: func(v float64) string {
						q := math.Round(v*4) / 4
						if math.Abs(q-math.Round(q)) < 1e-6 {
							return fmt.Sprintf("%d px", int(math.Round(q)))
						}
						return fmt.Sprintf("%.2g px", q)
					},
					OnPreview: func(v float64) {
						st.PreviewParam(func(p *motion.Parameters) { p.OffsetQuarterDIP = int(math.Round(v * 4)) })
					},
					OnCommit: func(v float64) {
						st.CommitParam(func(p *motion.Parameters) { p.OffsetQuarterDIP = int(math.Round(v * 4)) })
					},
				})
			})

			ui.Show(isFocusStyle, func() {
				form.TuningSliderRow(form.TuningSliderSpec{
					Key: "focus-scale", RowKey: "motion-row-scale", SliderKey: "motion-slider-scale",
					Label: m.SettingsMotionParamScale(), LabelWidth: 72, ValueWidth: 64,
					Min: 0, Max: 0.6, Step: 0.05, DefaultValue: 0.5,
					ReadVal:  func() float64 { return float64(st.paramsSig.Get().ScaleBasisPoints) / 100.0 },
					ResetGen: st.resetGenSig,
					FormatVal: func(v float64) string {
						return fmt.Sprintf("%.2f%%", math.Round(v*20)/20)
					},
					OnPreview: func(v float64) {
						st.PreviewParam(func(p *motion.Parameters) { p.ScaleBasisPoints = int(math.Round(v * 100)) })
					},
					OnCommit: func(v float64) {
						st.CommitParam(func(p *motion.Parameters) { p.ScaleBasisPoints = int(math.Round(v * 100)) })
					},
				})
			})
		})
	})

	form.TuningSliderRow(form.TuningSliderSpec{
		Key: "speed-pct", RowKey: "motion-row-speed", SliderKey: "motion-slider-speed",
		Label: m.SettingsMotionParamSpeed(), LabelWidth: 72, ValueWidth: 64,
		Min: 0.80, Max: 1.40, Step: 0.05, DefaultValue: 1.00,
		ReadVal:  func() float64 { return float64(st.paramsSig.Get().SpeedPercent) / 100.0 },
		ResetGen: st.resetGenSig,
		FormatVal: func(v float64) string {
			return fmt.Sprintf("%.2f×", v)
		},
		OnPreview: func(v float64) {
			st.PreviewParam(func(p *motion.Parameters) { p.SpeedPercent = int(math.Round(v * 100)) })
		},
		OnCommit: func(v float64) {
			st.CommitParam(func(p *motion.Parameters) { p.SpeedPercent = int(math.Round(v * 100)) })
		},
	})
}

func buildAdvancedMotionControls(m locales.Messages, st *State, r ui.Reader[theme.Palette]) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:         "motion-more-params-toggle",
		Label:       func() string { return m.SettingsMotionMoreParams() },
		Tone:        primitive.ToneBare,
		Radius:      primitive.RadiusSM,
		Height:      24,
		FillWidth:   true,
		Padding:     s.Padding(0, 0),
		Align:       s.Center,
		Justify:     s.SpaceBetween,
		Expanded:    st.moreOpenSig.Get,
		HasExpanded: true,
		OnClick: func() {
			st.moreOpenSig.Set(!st.moreOpenSig.Peek())
		},
		Children: func(ist primitive.InteractiveState) {
			ui.Text(m.SettingsMotionMoreParams()).Style(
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
		ui.Column().Key("motion-advanced-panel").Style(
			s.Width(s.Fill), s.Gap(8), s.Padding(4, 0, 0, 0),
		).Children(func() {
			form.TuningSliderRow(form.TuningSliderSpec{
				Key: "nav-ms", RowKey: "motion-row-nav", SliderKey: "motion-slider-nav",
				Label: m.SettingsMotionParamNavMs(), LabelWidth: 72, ValueWidth: 64,
				Min: motion.MinNavigationMS, Max: motion.MaxNavigationMS, Step: 5, DefaultValue: 90,
				ReadVal: func() float64 {
					ms := st.paramsSig.Get().NavigationMS
					if ms <= 0 {
						return 90
					}
					return float64(ms)
				},
				ResetGen:  st.resetGenSig,
				FormatVal: func(v float64) string { return fmt.Sprintf("%d ms", int(math.Round(v))) },
				OnPreview: func(v float64) {
					st.PreviewParam(func(p *motion.Parameters) { p.NavigationMS = int(math.Round(v)) })
				},
				OnCommit: func(v float64) {
					st.CommitParam(func(p *motion.Parameters) { p.NavigationMS = int(math.Round(v)) })
				},
			})

			form.TuningSegmentRow(form.TuningSegmentSpec{
				Key: "rhythm", RowKey: "motion-row-rhythm", ItemPrefix: "motion-seg-rhythm-",
				Label: m.SettingsMotionParamRhythm(), LabelWidth: 72,
				Items: []form.TuningSegmentItem{
					{Key: "quick", Label: m.SettingsMotionRhythmQuick()},
					{Key: "standard", Label: m.SettingsMotionRhythmStandard()},
					{Key: "soft", Label: m.SettingsMotionRhythmSoft()},
				},
				ReadIndex: func() int {
					switch st.paramsSig.Get().SurfaceRhythm {
					case motion.RhythmQuick:
						return 0
					case motion.RhythmSoft:
						return 2
					default:
						return 1
					}
				},
				OnSelect: func(idx int) {
					vals := []motion.SurfaceRhythm{motion.RhythmQuick, motion.RhythmStandard, motion.RhythmSoft}
					chosen := vals[min(max(idx, 0), len(vals)-1)]
					st.CommitParam(func(p *motion.Parameters) { p.SurfaceRhythm = chosen })
				},
			})

			form.TuningSegmentRow(form.TuningSegmentSpec{
				Key: "feedback", RowKey: "motion-row-feedback", ItemPrefix: "motion-seg-feedback-",
				Label: m.SettingsMotionParamFeedback(), LabelWidth: 72,
				Items: []form.TuningSegmentItem{
					{Key: "off", Label: m.SettingsMotionFeedbackOff()},
					{Key: "subtle", Label: m.SettingsMotionFeedbackSubtle()},
					{Key: "standard", Label: m.SettingsMotionFeedbackStandard()},
				},
				ReadIndex: func() int {
					switch st.paramsSig.Get().Feedback {
					case motion.FeedbackOff:
						return 0
					case motion.FeedbackStandard:
						return 2
					default:
						return 1
					}
				},
				OnSelect: func(idx int) {
					vals := []motion.FeedbackLevel{motion.FeedbackOff, motion.FeedbackSubtle, motion.FeedbackStandard}
					chosen := vals[min(max(idx, 0), len(vals)-1)]
					st.CommitParam(func(p *motion.Parameters) { p.Feedback = chosen })
				},
			})

			form.TuningSegmentRow(form.TuningSegmentSpec{
				Key: "curve", RowKey: "motion-row-curve", ItemPrefix: "motion-seg-curve-",
				Label: m.SettingsMotionParamCurve(), LabelWidth: 72,
				Items: []form.TuningSegmentItem{
					{Key: "soft", Label: m.SettingsMotionCurveSoft()},
					{Key: "crisp", Label: m.SettingsMotionCurveCrisp()},
				},
				ReadIndex: func() int {
					if st.paramsSig.Get().Curve == motion.CurveCrisp {
						return 1
					}
					return 0
				},
				OnSelect: func(idx int) {
					chosen := motion.CurveSoft
					if idx == 1 {
						chosen = motion.CurveCrisp
					}
					st.CommitParam(func(p *motion.Parameters) { p.Curve = chosen })
				},
			})
		})
	})
}
