// preview.go 实现「设置 › 流式对话」上半区渐变光晕舞台与实时对话预览卡片（EN/中文切换、灯塔对话、三叶玫瑰等待态与模拟底部输入栏）。
package streaming

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/thinking"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// stageBackdropShader 绘制流式对话一体化清透氛围舞台：
// 浅色模式采用晨雾珍珠乳白底座配上方极淡冰川晴空蓝与暖晨曦柔光，自然融于纯白调参台；
// 深色模式通过 DarkMix 丝滑过渡为静谧深炭玻璃底配冷蓝暖琥珀氛围光。
var stageBackdropShader = shader.MustCompile(`package main

var DarkMix float

func smooth01(t float) float {
	c := clamp(t, 0.0, 1.0)
	return c * c * (3.0 - 2.0*c)
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	u := pos.x / max(sz.x, 1.0)
	v := pos.y / max(sz.y, 1.0)

	dLeft := length(vec2((u-0.08)/0.52, (v-0.18)/0.38))
	dRight := length(vec2((u-0.92)/0.52, (v-0.18)/0.38))
	dWarm := length(vec2((u-0.48)/0.48, (v-0.02)/0.28))

	wLeft := smooth01(1.0 - dLeft)
	wRight := smooth01(1.0 - dRight)
	wWarm := smooth01(1.0 - dWarm)
	topFade := smooth01((0.64 - v) / 0.28)

	// 浅色模式：纯净雪白底座 + 极清雅的晨雾天蓝与暖杏珠光，零沉重黑块。
	lightCol := vec3(1.0, 1.0, 1.0)
	lightCol = mix(lightCol, vec3(0.915, 0.955, 0.996), wLeft*0.72*topFade)
	lightCol = mix(lightCol, vec3(0.918, 0.948, 0.996), wRight*0.66*topFade)
	lightCol = mix(lightCol, vec3(0.996, 0.946, 0.918), wWarm*0.58*topFade)

	// 深色模式：静谧深炭底座 + 柔和冷蓝与暖琥珀氛围光。
	darkCol := vec3(0.112, 0.116, 0.128)
	darkCol += vec3(0.19, 0.34, 0.50) * wLeft * topFade * 0.72
	darkCol += vec3(0.18, 0.31, 0.48) * wRight * topFade * 0.68
	darkCol = mix(darkCol, vec3(0.32, 0.16, 0.095), wWarm*0.65*topFade)

	col := clamp(mix(lightCol, darkCol, clamp(DarkMix, 0.0, 1.0)), vec3(0.0), vec3(1.0))
	return vec4(col, 1.0)
}
`)

var stageDarkMixUniform = stageBackdropShader.Uniform("DarkMix")

func buildPreviewStage(m locales.Messages, st *State, host Host) {
	c := ui.Current()
	r := theme.Reader()

	ui.Box().Key("stream-preview-stage").Style(
		s.Width(s.Fill), s.Padding(14, 18, 10, 18),
	).Children(func() {
		// 内嵌圆角对话预览卡片：浅色模式纯净高亮雪白配空气微影，深色模式柔和融于 Card 表面。
		ui.Column().Key("stream-preview-card").Style(
			s.Width(s.Fill), s.MinHeight(172), s.Padding(12, 16, 12, 16), s.Gap(8),
			s.Radius(13), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				cardBg := s.RGB(255, 255, 255).Mix(cur.Shell.Mix(cur.Card, 0.5), cur.DarkMix)
				border := s.RGBA(15, 23, 42, 0.055).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Background(cardBg), s.BorderColor(border), theme.CardShadowAttr(cur.DarkMix))
			}),
		).Children(func() {
			buildPreviewLangBar(c, m, st)
			buildPreviewTranscript(m, st, host)
			ui.Spacer()
			buildPreviewInputBar(c, m, st)
		})
	})
}

func buildPreviewLangBar(c *ui.Context, m locales.Messages, st *State) {
	r := theme.Reader()
	ui.Row().Key("stream-preview-topbar").Style(
		s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center),
	).Children(func() {
		ui.Row().Key("stream-preview-lang-pill").Role(ui.RoleRadioGroup).Label("Preview language").Style(
			s.Padding(2), s.Gap(2), s.Radius(999), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGB(241, 242, 245).Mix(cur.Shell, cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.08).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Background(bg), s.BorderColor(bd))
			}),
		).Children(func() {
			buildLangPillOption(c, m, st, "en", "EN", true)
			buildLangPillOption(c, m, st, "zh", "中文", false)
		})
	})
}

func buildLangPillOption(c *ui.Context, m locales.Messages, st *State, key, label string, targetEn bool) {
	r := theme.Reader()
	isSel := func() bool { return st.previewEnSig.Get() == targetEn }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          "stream-preview-lang-" + key,
		Label:        func() string { return label },
		Tone:         primitive.ToneBare,
		CustomRadius: 999,
		Height:       22,
		Padding:      s.Padding(0, 9),
		Align:        s.Center,
		Justify:      s.Center,
		ShrinkZero:   true,
		Role:         ui.RoleRadio,
		Selected:     isSel,
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				if isSel() {
					activeBg := s.RGB(255, 255, 255).Mix(cur.Card.Mix(s.RGB(255, 255, 255), 0.10), cur.DarkMix)
					bd := s.RGBA(15, 23, 42, 0.08).Mix(cur.Line, cur.DarkMix)
					return s.Of(s.Background(activeBg), s.BorderWidth(1), s.BorderColor(bd))
				}
				return s.Of(
					s.Background(s.RGBA(0, 0, 0, 0)),
					s.Hover(s.Background(cur.Ink.Alpha(0.05))),
				)
			}),
		},
		OnClick: func() {
			st.SetPreviewEnglish(c, m, targetEn)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Text(label).Style(
				s.FontSize(11.5), s.SingleLine(true),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if isSel() {
						fg := s.RGB(24, 24, 27).Mix(cur.Ink, cur.DarkMix)
						return s.Of(s.FontWeight(600), s.TextColor(fg))
					}
					fg := s.RGB(113, 113, 122).Mix(cur.InkMuted, cur.DarkMix)
					return s.Of(s.FontWeight(500), s.TextColor(fg))
				}),
			)
		},
	})
}

func buildPreviewTranscript(m locales.Messages, st *State, host Host) {
	r := theme.Reader()

	zhMsg := locales.In("zh-Hans")
	enMsg := locales.In("en")
	promptText := func() string {
		if st.previewEnSig.Get() {
			return enMsg.SettingsStreamingPreviewPromptEn()
		}
		return zhMsg.SettingsStreamingPreviewPromptZh()
	}
	thinkingLabel := func() string {
		if st.previewEnSig.Get() {
			return enMsg.SettingsStreamingPreviewThinkingEn()
		}
		return zhMsg.SettingsStreamingPreviewThinking()
	}

	// 1. 右对齐浅灰用户消息气泡。
	ui.Row().Key("stream-preview-user-row").Style(
		s.Width(s.Fill), s.Justify(s.End), s.Align(s.Start),
	).Children(func() {
		ui.Box().Key("stream-preview-user-bubble").Style(
			s.MaxWidth(s.Percent(84)), s.Padding(9, 14), s.Radius(14),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				darkBubble := cur.Card.Mix(s.RGB(255, 255, 255), 0.09)
				bg := s.RGB(242, 243, 245).Mix(darkBubble, cur.DarkMix)
				return s.Background(bg)
			}),
		).Children(func() {
			ui.Text(promptText).Style(
				s.FontSize(13.5), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					return s.RGB(32, 33, 36).Mix(cur.Ink, cur.DarkMix)
				})),
			)
		})
	})

	// 2. 左对齐 AI 流式回复舞台（固定最小高度防止重播或切换等待态时卡片高度跳动）。
	ui.Box().Key("stream-preview-reply-stage").Style(
		s.Width(s.Fill), s.MinHeight(68), s.Padding(2, 2, 2, 2),
	).Children(func() {
		type waitViewKey struct {
			waiting bool
			style   string
		}
		waitKeyFn := func() waitViewKey {
			if st.phaseSig.Get() != phaseWaiting {
				return waitViewKey{}
			}
			return waitViewKey{
				waiting: true,
				style:   markdown.NormalizeWaitIndicator(st.cfgSig.Get().WaitIndicator),
			}
		}
		ui.DynamicOn(waitKeyFn, func(wk waitViewKey) {
			if wk.waiting {
				inkFn := func() s.Color {
					cur := r.Get()
					return s.RGB(32, 33, 36).Mix(cur.Ink, cur.DarkMix)
				}
				mutedFn := func() s.Color {
					cur := r.Get()
					return s.RGBA(32, 33, 36, 0.48).Mix(cur.InkMuted, cur.DarkMix)
				}
				darkMixFn := func() float32 { return r.Get().DarkMix }
				reducedFn := func() bool { return host.ReduceMotion != nil && host.ReduceMotion() }
				if wk.style == markdown.StreamWaitBrand {
					modelID, modelName := host.activeModel()
					ui.Row().Key("stream-preview-wait-brand").Style(s.Align(s.Center), s.Gap(6), s.Height(21), s.NoShrink(true)).Children(func() {
						kit.DrawModelBrandMark("stream-preview-brand-mark", modelID, modelName, 20, true, false, reducedFn())
						thinking.DrawShimmerLabel("stream-preview-brand-label", thinkingLabel, 13.5, 21, inkFn, mutedFn, reducedFn)
					})
					return
				}
				thinking.DrawWaitIndicator(
					"stream-preview-wait-"+wk.style,
					wk.style,
					thinkingLabel,
					13.5,
					inkFn,
					mutedFn,
					darkMixFn,
					reducedFn,
				)
				return
			}
			// 每次重播递增 previewRunSig，以全新 RevealState 从首字完整播放当前流式效果。
			ui.DynamicOn(st.previewRunSig.Get, func(_ uint64) {
				opts := buildPreviewMarkdownOptions(st, r)
				ve := markdown.Stream(st.previewTextSig, st.previewDoneSig, opts)
				if rev := ve.Revealed(); rev != nil {
					ui.Watch(rev.Get, func(done, _ bool) {
						st.NotifyRevealed(done)
					})
				}
			})
		})
	})
}

func buildPreviewMarkdownOptions(st *State, r ui.Reader[theme.Palette]) *markdown.Options {
	return &markdown.Options{
		Theme: func() *markdown.Theme {
			cur := r.Get()
			return &markdown.Theme{
				FontSize:     13.5,
				LineHeight:   1.62,
				BlockSpacing: 0.6,
				Text:         s.RGB(28, 30, 34).Mix(cur.Ink, cur.DarkMix),
				Muted:        s.RGB(110, 114, 122).Mix(cur.InkMuted, cur.DarkMix),
				Link:         cur.Accent,
			}
		},
		Reveal: &markdown.Reveal{
			CompleteTail: true,
			StreamEffect: func() markdown.StreamTextConfig {
				return st.cfgSig.Peek()
			},
		},
	}
}

func buildPreviewInputBar(c *ui.Context, m locales.Messages, st *State) {
	r := theme.Reader()
	zhMsg := locales.In("zh-Hans")
	enMsg := locales.In("en")
	placeholder := func() string {
		if st.previewEnSig.Get() {
			return enMsg.SettingsStreamingPreviewPlaceholder()
		}
		return zhMsg.SettingsStreamingPreviewPlaceholder()
	}
	isPlaying := func() bool {
		ph := st.phaseSig.Get()
		return ph == phaseWaiting || ph == phaseStreaming
	}

	ui.Row().Key("stream-preview-input-bar").Style(
		s.Width(s.Fill), s.Height(38), s.Padding(0, 5, 0, 14), s.Gap(8),
		s.Align(s.Center), s.Radius(999),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGB(245, 246, 249).Mix(cur.Shell, cur.DarkMix)
			return s.Background(bg)
		}),
	).Children(func() {
		ui.Icon(icons.Plus).Style(
			s.Width(14), s.Height(14), s.NoShrink(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				return s.RGB(130, 134, 142).Mix(cur.InkFaint, cur.DarkMix)
			})),
		)
		ui.Text(placeholder).Style(
			s.FontSize(13), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				return s.RGB(150, 154, 162).Mix(cur.InkFaint, cur.DarkMix)
			})),
		)

		// 右侧动作圆钮：播放中显示深色实心停止按钮（■），停止/完成后切换为浅灰发送按钮（↑，点击即重播）。
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "stream-preview-action-btn",
			Label: func() string {
				if isPlaying() {
					return m.SettingsStreamingPreviewStopLabel()
				}
				return m.SettingsStreamingPreviewSendLabel()
			},
			TooltipFallbackLabel: true,
			Tone:                 primitive.ToneBare,
			CustomRadius:         999,
			Width:                30,
			Height:               30,
			Align:                s.Center,
			Justify:              s.Center,
			ShrinkZero:           true,
			PressScale:           0.96,
			ExtraStyle: []s.Attr{
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if isPlaying() {
						bg := s.RGB(52, 58, 70).Mix(cur.Ink, cur.DarkMix)
						return s.Of(s.Background(bg), s.Hover(s.Background(bg.Alpha(0.86))))
					}
					bg := s.RGB(228, 230, 235).Mix(cur.Card.Mix(cur.Ink, 0.14), cur.DarkMix)
					return s.Of(s.Background(bg), s.Hover(s.Background(bg.Mix(cur.Ink, 0.08))))
				}),
			},
			OnClick: func() {
				if isPlaying() {
					st.StopPreview()
					return
				}
				st.StartReplay(c, m, true)
			},
			Children: func(_ primitive.InteractiveState) {
				ui.DynamicOn(isPlaying, func(playing bool) {
					if playing {
						ui.Icon(icons.Stop).Style(
							s.Width(10), s.Height(10),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
								return s.RGB(255, 255, 255).Mix(cur.Card, cur.DarkMix)
							})),
						)
						return
					}
					ui.Icon(icons.Send).Style(
						s.Width(13), s.Height(13),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							return s.RGB(82, 86, 94).Mix(cur.InkMuted, cur.DarkMix)
						})),
					)
				})
			},
		})
	})
}
