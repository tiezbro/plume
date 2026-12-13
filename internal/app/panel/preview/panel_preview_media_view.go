// panel_preview_media_view.go 渲染视频/纯音频播放控制条与全平台多页 PDF（WebView / 首帧降级）预览界面。
package preview

import (
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type mediaControlSpec struct {
	playing  func() bool
	pos      func() time.Duration
	dur      func() time.Duration
	muted    func() bool
	loop     func() bool
	rate     func() float64
	onToggle func()
	onSeek   func(time.Duration)
	onMute   func()
	onLoop   func()
	onRate   func(float64)
}

func (a *view) buildVideoPreviewPane(tab *state.PanelTab, st *state.PreviewPanelState) {
	vp := st.VideoPlayer
	if vp == nil {
		a.buildMediaFallbackPane(tab, st, icons.Film)
		return
	}
	ui.Column().Key(fmt.Sprintf("prev-video-wrap-%d", tab.Id)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		ui.Box().Key(fmt.Sprintf("prev-video-stage-%d", tab.Id)).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.RGB(10, 10, 12)),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Video(vp).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			ui.Show(func() bool { return !vp.Ready() && vp.Err() == nil }, func() {
				ui.Box().Style(
					s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
					s.Align(s.Center), s.Justify(s.Center),
				).IgnoreInput(true).Children(func() {
					ui.Text(locales.PreviewVideoLoading).Style(s.FontSize(12.5), s.TextColor(s.RGB(210, 210, 214)))
				})
			})
		})
		a.buildMediaControlBar(fmt.Sprintf("vctrl-%d", tab.Id), mediaControlSpec{
			playing: vp.Playing,
			pos:     vp.Position,
			dur:     vp.Duration,
			muted:   vp.Muted,
			loop:    vp.Loop,
			rate:    vp.Rate,
			onToggle: func() {
				if vp.Playing() {
					vp.Pause()
				} else {
					if vp.Ended() {
						vp.Seek(0)
					}
					vp.Play()
				}
			},
			onSeek: func(d time.Duration) { vp.Seek(d) },
			onMute: func() { vp.SetMuted(!vp.Muted()) },
			onLoop: func() { vp.SetLoop(!vp.Loop()) },
			onRate: func(r float64) { vp.SetRate(r) },
		})
	})
}

func (a *view) buildAudioPreviewPane(tab *state.PanelTab, st *state.PreviewPanelState) {
	c := ui.Current()
	pal := theme.Reader()
	ap := st.AudioPlayer
	if ap == nil {
		a.buildMediaFallbackPane(tab, st, icons.Music)
		return
	}
	tick := ui.NewSignal(0)
	var cancelPoll func()
	alive := true
	stopPoll := func() {
		if cancelPoll != nil {
			cancelPoll()
			cancelPoll = nil
		}
	}
	var schedulePoll func()
	schedulePoll = func() {
		stopPoll()
		if !alive || !ap.Playing() {
			return
		}
		cancelPoll = c.After(120*time.Millisecond, func() {
			if !alive {
				return
			}
			tick.Set(tick.Peek() + 1)
			if ap.Playing() {
				schedulePoll()
			}
		})
	}
	ui.OnCleanup(func() {
		alive = false
		stopPoll()
	})
	if ap.Playing() {
		schedulePoll()
	}
	bump := func() {
		tick.Set(tick.Peek() + 1)
		if ap.Playing() {
			schedulePoll()
		} else {
			stopPoll()
		}
	}

	ui.Column().Key(fmt.Sprintf("prev-audio-wrap-%d", tab.Id)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		ui.Column().Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(10),
		).Children(func() {
			ui.Box().Style(
				s.Width(64), s.Height(64), s.Radius(16), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Icon(icons.Music).Style(s.Width(28), s.Height(28), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })))
			})
			ui.Text(filepath.Base(st.Path)).Style(
				s.FontSize(14), s.FontWeight(600), s.SingleLine(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			ui.Text(func() string {
				return fmt.Sprintf("%s · %s", locales.PreviewAudioTitle(), kit.FormatByteSize(st.SizeBytes))
			}).Style(
				s.FontSize(12), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})
		a.buildMediaControlBar(fmt.Sprintf("actrl-%d", tab.Id), mediaControlSpec{
			playing: watchMediaTick(tick, ap.Playing),
			pos:     watchMediaTick(tick, ap.Position),
			dur:     watchMediaTick(tick, ap.Duration),
			muted:   watchMediaTick(tick, func() bool { return ap.Volume() <= 0.001 }),
			loop:    watchMediaTick(tick, ap.Loop),
			rate:    watchMediaTick(tick, ap.Speed),
			onToggle: func() {
				if ap.Playing() {
					ap.Pause()
				} else {
					if d := ap.Duration(); d > 0 && ap.Position() >= d-100*time.Millisecond {
						ap.Seek(0)
					}
					ap.Play()
				}
				bump()
			},
			onSeek: func(d time.Duration) {
				ap.Seek(d)
				bump()
			},
			onMute: func() {
				if ap.Volume() <= 0.001 {
					ap.SetVolume(1.0)
				} else {
					ap.SetVolume(0)
				}
				bump()
			},
			onLoop: func() {
				ap.SetLoop(!ap.Loop())
				bump()
			},
			onRate: func(r float64) {
				ap.SetSpeed(r)
				bump()
			},
		})
	})
}

func watchMediaTick[T any](tick ui.Reader[int], read func() T) func() T {
	return func() T {
		_ = tick.Get()
		return read()
	}
}

func (a *view) buildMediaControlBar(key string, ms mediaControlSpec) {
	controlCursor := theme.ControlCursor()

	cur := ui.Current()
	pal := theme.Reader()
	playingMemo := ui.NewMemo(ms.playing)
	mutedMemo := ui.NewMemo(ms.muted)
	loopMemo := ui.NewMemo(ms.loop)
	durSecMemo := ui.NewMemo(func() float64 {
		d := ms.dur().Seconds()
		if d <= 0 {
			return 1
		}
		return d
	})
	seekSig := ui.NewSignal(0.0)
	alive := true
	ui.OnCleanup(func() { alive = false })
	ui.Effect(func() {
		posSec := ms.pos().Seconds()
		maxSec := durSecMemo.Get()
		if posSec > maxSec {
			posSec = maxSec
		}
		if posSec < 0 {
			posSec = 0
		}
		cur.Post(func() {
			if alive && seekSig.Peek() != posSec {
				seekSig.Set(posSec)
			}
		})
	})

	mediaToggleBtn := func(btnKey string, labelFn func() string, iconFn func() *ui.SVG, onClick func()) {
		btn := ui.ButtonBase().Key(btnKey).Style(
			s.Width(24), s.Height(24), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
			theme.StyleOf(pal, func(cp theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cp.RSM), s.Background(s.Transparent), s.TextColor(cp.Icon),
					s.Hover(s.Background(cp.CardHover), s.TextColor(cp.Ink)),
					s.Pressed(s.Background(cp.Elevated), s.TextColor(cp.Ink)),
					theme.HoverAttr(cp.Animating),
				)
			}),
		).Label(labelFn).Tooltip(labelFn)
		btn.Children(func() {
			ui.Icon(iconFn).Style(s.Width(13), s.Height(13), s.NoShrink(true))
		})
		btn.OnClick(onClick)
	}

	ui.Row().Key(key).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0),
		theme.StyleOf(pal, func(cp theme.Palette) s.Attr {
			return s.Of(s.Background(cp.Card), s.BorderColor(cp.LineSoft))
		}),
	).Children(func() {
		mediaToggleBtn(key+"-play", func() string {
			if playingMemo.Get() {
				return locales.PreviewMediaPause()
			}
			return locales.PreviewMediaPlay()
		}, func() *ui.SVG {
			if playingMemo.Get() {
				return icons.Pause
			}
			return icons.Play
		}, ms.onToggle)

		ui.Text(func() string { return formatMediaDuration(ms.pos()) }).Style(
			s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true),
			s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkMuted })),
		)
		ui.Box().Style(s.Grow(1), s.MinWidth(40)).Children(func() {
			ui.DynamicOn(durSecMemo.Get, func(maxSec float64) {
				form.Slider(form.SliderSpec{
					Key:   key + "-seek",
					Label: locales.MediaSeekSliderLabel(),
					Value: seekSig,
					Min:   0,
					Max:   maxSec,
					OnChange: func(v float64) {
						if ms.dur() > 0 {
							ms.onSeek(time.Duration(v * float64(time.Second)))
						}
					},
				}).Style(s.Width(s.Fill))
			})
		})
		ui.Text(func() string { return formatMediaDuration(ms.dur()) }).Style(
			s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true),
			s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkFaint })),
		)

		mediaToggleBtn(key+"-mute", func() string {
			if mutedMemo.Get() {
				return locales.PreviewMediaUnmute()
			}
			return locales.PreviewMediaMute()
		}, func() *ui.SVG {
			if mutedMemo.Get() {
				return icons.VolumeX
			}
			return icons.Volume2
		}, ms.onMute)

		speedTipFn := locales.PreviewMediaSpeed
		rateBtn := ui.ButtonBase().Key(key+"-rate").Style(
			s.Height(24), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
			theme.StyleOf(pal, func(cp theme.Palette) s.Attr {
				return s.Of(s.Radius(cp.RSM), s.Background(s.Transparent), s.Hover(s.Background(cp.CardHover)), theme.HoverAttr(cp.Animating))
			}),
		).Label(speedTipFn).Tooltip(speedTipFn)
		rateBtn.Children(func() {
			ui.Text(func() string {
				r := ms.rate()
				if r <= 0 {
					r = 1
				}
				return strconv.FormatFloat(r, 'f', -1, 64) + "x"
			}).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkMuted })))
		})
		rateBtn.OnClick(func() {
			r := ms.rate()
			next := 1.0
			switch {
			case r < 1.25:
				next = 1.5
			case r < 1.75:
				next = 2.0
			}
			ms.onRate(next)
		})

		loopLabelFn := locales.PreviewMediaLoop
		action.IconButton(action.IconSpec{
			Key:      key + "-loop",
			Icon:     icons.Repeat,
			Label:    loopLabelFn,
			Tooltip:  loopLabelFn,
			Size:     24,
			IconSize: 13,
			Radius:   pal.Peek().RSM,
			Active:   loopMemo.Get,
			OnClick:  ms.onLoop,
		})
	})
}

func (a *view) buildMediaFallbackPane(tab *state.PanelTab, st *state.PreviewPanelState, ic *ui.SVG) {
	ui.DynamicOn(ui.Current().Locale, func(loc string) {
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key:      fmt.Sprintf("prev-media-fb-%d", tab.Id),
			Icon:     ic,
			Title:    func() string { return filepath.Base(st.Path) },
			Subtitle: func() string { return locales.In(loc).PreviewMediaUnsupported() },
			Actions:  func() { a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-mf-%d", tab.Id), st.Path, false, nil) },
		})
	})
}

func (a *view) buildPDFPreviewPane(tab *state.PanelTab, st *state.PreviewPanelState) {
	pal := theme.Reader()
	a.ensurePDFWebView(st)
	if st.PdfWebView != nil && !st.PdfWebView.IsDestroyed() {
		ui.WebView(st.PdfWebView).Key(fmt.Sprintf("prev-pdf-wv-%d", tab.Id)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return
	}
	layout.NativeScroll(fmt.Sprintf("prev-pdf-scroll-%d", tab.Id), nil, layout.NativeScrollOptions{
		TopInset: 6, BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(16), s.Gap(12)).Children(func() {
			if st.Bitmap != nil {
				ui.Box().Style(
					s.Width(s.Fill), s.BorderWidth(1), s.Padding(8), s.Align(s.Center), s.Justify(s.Center),
					theme.StyleOf(pal, func(cp theme.Palette) s.Attr {
						return s.Of(s.Radius(cp.RBtn), s.BorderColor(cp.LineSoft), s.Background(cp.Card))
					}),
				).Children(func() {
					ui.Image(st.Bitmap).Fit(ui.Contain).Style(s.MaxWidth(s.Percent(100)))
				})
				ui.Text(locales.PreviewPdfFirstPageNote).Style(s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkFaint })))
			} else {
				ui.Icon(icons.FileText).Style(s.Width(32), s.Height(32), s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkFaint })))
				ui.Text(filepath.Base(st.Path)).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.Ink })))
				ui.Text(func() string {
					return locales.PreviewPdfMeta(kit.FormatByteSize(st.SizeBytes))
				}).Style(
					s.FontSize(12.5),
					s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkMuted })),
				)
			}
			a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-pdf-%d", tab.Id), st.Path, false, nil)
		})
	})
}
