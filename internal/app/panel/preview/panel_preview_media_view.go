// panel_preview_media_view.go 渲染视频/纯音频播放控制条与全平台多页 PDF（WebView / 首帧降级）预览界面。
package preview

import (
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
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

func (a *view) buildVideoPreviewPane(tabID int, st *TabState) {
	vp := st.VideoPlayer
	if vp == nil {
		a.buildMediaFallbackPane(tabID, st, icons.Film)
		return
	}
	// 视图卸载时（折叠面板、切走标签页、切会话、关 Tab、弹出/收回）立即暂停视频解码与音频输出，杜绝后台续播。
	ui.OnCleanup(func() { vp.Pause() })
	ui.Column().Key(fmt.Sprintf("prev-video-wrap-%d", tabID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		ui.Box().Key(fmt.Sprintf("prev-video-stage-%d", tabID)).Style(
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
		a.buildMediaControlBar(fmt.Sprintf("vctrl-%d", tabID), mediaControlSpec{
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

func (a *view) buildAudioPreviewPane(tabID int, st *TabState) {
	c := ui.Current()
	pal := theme.Reader()
	ap := st.AudioPlayer
	if ap == nil {
		a.buildMediaFallbackPane(tabID, st, icons.Music)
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
		ap.Pause()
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

	ui.Column().Key(fmt.Sprintf("prev-audio-wrap-%d", tabID)).Style(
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
		a.buildMediaControlBar(fmt.Sprintf("actrl-%d", tabID), mediaControlSpec{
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
	draggingSig := ui.NewSignal(false)
	var dragGen uint64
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
		if draggingSig.Peek() {
			return
		}
		gen := dragGen
		cur.Post(func() {
			// 拖动期间及已过期的异步进度回填一律丢弃，防止播放时钟把把手拉回旧位置。
			if alive && !draggingSig.Peek() && dragGen == gen && seekSig.Peek() != posSec {
				seekSig.Set(posSec)
			}
		})
	})

	mediaToggleBtn := func(btnKey string, labelFn func() string, iconFn func() *ui.SVG, onClick func()) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        btnKey,
			Label:      labelFn,
			Tooltip:    labelFn,
			Tone:       primitive.ToneGhost,
			Radius:     primitive.RadiusSM,
			Width:      24,
			Height:     24,
			ShrinkZero: true,
			Align:      s.Center,
			Justify:    s.Center,
			OnClick:    onClick,
			Children: func(ist primitive.InteractiveState) {
				ui.Icon(iconFn).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(ist.IconColor))
			},
		})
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

		ui.Text(func() string {
			if draggingSig.Get() {
				return formatMediaDuration(time.Duration(seekSig.Get() * float64(time.Second)))
			}
			return formatMediaDuration(ms.pos())
		}).Style(
			s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true),
			s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkMuted })),
		)
		ui.Box().Style(s.Grow(1), s.MinWidth(40)).Children(func() {
			ui.DynamicOn(durSecMemo.Get, func(maxSec float64) {
				form.Slider(form.SliderSpec{
					Key:          key + "-seek",
					Label:        locales.MediaSeekSliderLabel(),
					Value:        seekSig,
					Min:          0,
					Max:          maxSec,
					CancelPolicy: form.SliderCancelRevert,
					OnDragState: func(dragging bool) {
						dragGen++
						draggingSig.Set(dragging)
					},
					OnCommit: func(v float64) {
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
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     key + "-rate",
			Label:   speedTipFn,
			Tooltip: speedTipFn,
			Tone:    primitive.ToneGhost,
			Radius:  primitive.RadiusSM,
			Height:  24,
			Padding: s.Padding(0, 6),
			Align:   s.Center,
			Justify: s.Center,
			OnClick: func() {
				r := ms.rate()
				next := 1.0
				switch {
				case r < 1.25:
					next = 1.5
				case r < 1.75:
					next = 2.0
				}
				ms.onRate(next)
			},
			Children: func(primitive.InteractiveState) {
				ui.Text(func() string {
					r := ms.rate()
					if r <= 0 {
						r = 1
					}
					return strconv.FormatFloat(r, 'f', -1, 64) + "x"
				}).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(theme.ColorOf(pal, func(cp theme.Palette) s.Color { return cp.InkMuted })))
			},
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

func (a *view) buildMediaFallbackPane(tabID int, st *TabState, ic *ui.SVG) {
	ui.DynamicOn(ui.Current().Locale, func(loc string) {
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key:      fmt.Sprintf("prev-media-fb-%d", tabID),
			Icon:     ic,
			Title:    func() string { return filepath.Base(st.Path) },
			Subtitle: func() string { return locales.In(loc).PreviewMediaUnsupported() },
			Actions:  func() { a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-mf-%d", tabID), st.Path, false, nil) },
		})
	})
}

func (a *view) buildPDFPreviewPane(tabID int, st *TabState) {
	pal := theme.Reader()
	a.ensurePDFWebView(st)
	if st.PdfWebView != nil && !st.PdfWebView.IsDestroyed() {
		ui.WebView(st.PdfWebView).Key(fmt.Sprintf("prev-pdf-wv-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return
	}
	layout.NativeScroll(fmt.Sprintf("prev-pdf-scroll-%d", tabID), nil, layout.NativeScrollOptions{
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
			a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-pdf-%d", tabID), st.Path, false, nil)
		})
	})
}
