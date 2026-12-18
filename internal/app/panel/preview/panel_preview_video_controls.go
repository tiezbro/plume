// panel_preview_video_controls.go 渲染视频播放器悬浮毛玻璃控制条、双图标交叉微动效、纯 GPU 进度条与左侧展开音量滑条。
package preview

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	videoCtrlHeight       float32 = 44
	videoCtrlRadius       float32 = 12
	videoCtrlInset        float32 = 12
	videoCtrlInsetFS      float32 = 24
	videoBtnSize          float32 = 32
	videoBtnSizeNarrow    float32 = 28
	videoBtnIconSize      float32 = 18
	videoBtnIconNarrow    float32 = 16
	videoScrubHitH        float32 = 24
	videoScrubTrackH      float32 = 4
	videoScrubTrackHoverH float32 = 6
	videoScrubKnobSize    float32 = 12
	videoVolTrackLeft     float32 = 6
	videoVolTrackW        float32 = 52
	videoVolOpenW         float32 = 68 // 64px 滑条热区 + 右侧 4px 视觉间距
	videoVolKnobSize      float32 = 10
	videoScrubAnimDur             = 150 * time.Millisecond
	videoVolExpandDur             = 200 * time.Millisecond
	videoSwapDur                  = 180 * time.Millisecond
)

func buildVideoControlBar(
	key string,
	ctrl *videoPlayerCtrl,
	pal ui.Reader[theme.Palette],
	readReduced func() bool,
	narrow func() bool,
	veryNarrow func() bool,
	fullscreen bool,
) {
	inset := videoCtrlInset
	if fullscreen {
		inset = videoCtrlInsetFS
	}
	ctrlAlpha := theme.AnimateToOrJump(func() float32 {
		if ctrl.idleSig.Get() {
			return 0
		}
		return 1
	}, ui.Animation{Duration: videoCtrlFadeDur, Ease: motion.EaseOut}, readReduced)

	var barEl ui.Element
	barEl = ui.Row().Key(key).Ref(&barEl).Style(
		s.Position(s.Absolute), s.Left(inset), s.Right(inset), s.Bottom(inset),
		s.Height(videoCtrlHeight), s.Padding(0, 6), s.Gap(4), s.Align(s.Center),
		s.Radius(videoCtrlRadius),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 24, Color: s.RGBA(0, 0, 0, 0.30)}),
		ui.LiveOpacity(ctrlAlpha),
		ui.LivePose(func() s.Transform {
			return s.Transform{Y: 6 * (1 - ctrlAlpha.Get())}
		}),
	).IgnoreInput(ctrl.idleSig.Get).
		OnHover(func(in bool) {
			ctrl.hoverCtrlSig.Set(in)
			if in {
				ctrl.wake()
			} else if !ctrl.scrubbingSig.Peek() {
				ctrl.scrubHoverSig.Set(false)
			}
		}).
		// 拦截控制条空白区域指针事件，避免点中按钮缝隙时穿透到底层热区误切播放。
		OnPointer(func(ui.PointerEvent) { ctrl.wake() })

	wasShown := ctrlAlpha.Peek() > videoHideAlphaEps
	ui.Watch(ctrlAlpha.Get, func(a, _ float32) {
		shown := a > videoHideAlphaEps
		if shown != wasShown {
			wasShown = shown
			if barEl.Valid() {
				barEl.Repaint()
			}
		}
	})
	barEl.Draw(func(painter *ui.Painter, r ui.Rect) {
		if ctrlAlpha.Peek() <= videoHideAlphaEps {
			return
		}
		theme.DrawGlassSurface(painter, r, videoGlassSpec(videoCtrlRadius))
	})

	barEl.Children(func() {
		playLabel := func() string {
			if ctrl.isPlayingMemo.Get() {
				return locales.PreviewMediaPause()
			}
			return locales.PreviewMediaPlay()
		}
		buildGlassIconButton(key+"-play", pal, narrow, playLabel, func() string {
			return videoTooltipWithKey(playLabel(), locales.PreviewVideoKeySpace())
		}, nil, ctrl.togglePlay, func(*ui.Signal[bool]) {
			buildSwapIcon(key+"-play-sw", icons.Play, icons.Pause, ctrl.isPlayingMemo.Get, narrow, readReduced)
		})

		ui.Text(ctrl.timeTextMemo.Get).Style(
			s.Padding(0, 6), s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
			s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
			s.TextColor(s.RGBA(255, 255, 255, 0.94)),
		)

		buildVideoScrubber(key+"-scrub", ctrl, readReduced)

		buildVideoVolumeControl(key+"-vol", ctrl, pal, narrow, readReduced)

		ui.Show(func() bool { return !veryNarrow() }, func() {
			buildVideoRateButton(key+"-rate", ctrl, pal, narrow, readReduced)
		})

		ui.Show(func() bool { return !narrow() }, func() {
			loopActive := ctrl.loopSig.Get
			loopDeg := float32(0)
			loopSpin := ui.NewAnimated(float32(0), ui.Animation{Duration: 260 * time.Millisecond, Ease: motion.EaseOutStrong})
			watchVideoAfterFirst(loopActive, func(bool) {
				loopDeg += 180
				theme.JumpOrAnimate(loopSpin, loopDeg, ui.Animation{Duration: 260 * time.Millisecond, Ease: motion.EaseOutStrong}, ui.Untrack(readReduced))
			})
			buildGlassIconButton(key+"-loop", pal, narrow, locales.PreviewMediaLoop, locales.PreviewMediaLoop, loopActive, ctrl.toggleLoop, func(*ui.Signal[bool]) {
				ui.Icon(icons.Repeat).Style(
					s.Width(func() s.Length { return s.Px(glassIconDim(narrow())) }),
					s.Height(func() s.Length { return s.Px(glassIconDim(narrow())) }),
					s.NoShrink(true),
					ui.LivePose(func() s.Transform { return s.Transform{Rotate: loopSpin.Get()} }),
					s.TextColor(func() s.Color {
						if loopActive() {
							return s.RGB(255, 255, 255)
						}
						return s.RGBA(255, 255, 255, 0.72)
					}),
				)
			})
		})

		fsLabel := func() string {
			if fullscreen {
				return locales.PreviewVideoExitFullscreen()
			}
			return locales.PreviewVideoFullscreen()
		}
		fsIcon := icons.Maximize2
		if fullscreen {
			fsIcon = icons.Minimize2
		}
		buildGlassIconButton(key+"-fs", pal, narrow, fsLabel, func() string {
			return videoTooltipWithKey(fsLabel(), "F")
		}, nil, ctrl.toggleFullscreen, func(hov *ui.Signal[bool]) {
			// 复用 Lucide Animated 部件级弹簧微动效：Maximize2 悬停向外张开，Minimize2 悬停向内收拢。
			ui.DynamicOn(narrow, func(isNarrow bool) {
				kit.AnimatedIcon(key+"-fs-ico", fsIcon, glassIconDim(isNarrow), s.RGBA(255, 255, 255, 0.94), hov)
			})
		})
	})
}

func glassBtnDim(isNarrow bool) float32 {
	if isNarrow {
		return videoBtnSizeNarrow
	}
	return videoBtnSize
}

func glassIconDim(isNarrow bool) float32 {
	if isNarrow {
		return videoBtnIconNarrow
	}
	return videoBtnIconSize
}

func buildGlassIconButton(
	key string,
	pal ui.Reader[theme.Palette],
	narrow func() bool,
	label func() string,
	tooltip func() string,
	active func() bool,
	onClick func(),
	content func(*ui.Signal[bool]),
) {
	hoveredSig := ui.NewSignal(false)
	extra := []s.Attr{
		s.Width(func() s.Length { return s.Px(glassBtnDim(narrow())) }),
		s.Height(func() s.Length { return s.Px(glassBtnDim(narrow())) }),
	}
	if active != nil {
		extra = append(extra, s.Dynamic(func() s.Attr {
			if active() {
				return s.Background(s.RGBA(255, 255, 255, 0.20))
			}
			return s.Background(s.Transparent)
		}))
	}
	extra = append(extra,
		s.Hover(s.Background(s.RGBA(255, 255, 255, 0.16))),
		s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.26))),
	)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      label,
		Tooltip:    tooltip,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusSM,
		ShrinkZero: true,
		Align:      s.Center,
		Justify:    s.Center,
		PressScale: 0.88,
		Active:     active,
		OnHover:    hoveredSig.Set,
		ExtraStyle: extra,
		OnClick:    onClick,
		Children: func(primitive.InteractiveState) {
			content(hoveredSig)
		},
	})
}

func buildVideoRateButton(key string, ctrl *videoPlayerCtrl, pal ui.Reader[theme.Palette], narrow func() bool, readReduced func() bool) {
	ratePop := ui.NewAnimated(float32(1), ui.Animation{Duration: 200 * time.Millisecond, Ease: motion.EaseOvershoot})
	watchVideoAfterFirst(ctrl.rateSig.Get, func(float64) {
		if ui.Untrack(readReduced) {
			ratePop.Jump(1)
			return
		}
		ratePop.Jump(0.78)
		ratePop.Animate(1, ui.Animation{Duration: 200 * time.Millisecond, Ease: motion.EaseOvershoot})
	})
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      locales.PreviewMediaSpeed,
		Tooltip:    locales.PreviewMediaSpeed,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusSM,
		ShrinkZero: true,
		Padding:    s.Padding(0, 6),
		Align:      s.Center,
		Justify:    s.Center,
		PressScale: 0.88,
		ExtraStyle: []s.Attr{
			s.Height(func() s.Length { return s.Px(glassBtnDim(narrow())) }),
			s.Hover(s.Background(s.RGBA(255, 255, 255, 0.16))),
			s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.26))),
		},
		OnClick: ctrl.cycleRate,
		Children: func(primitive.InteractiveState) {
			// 脉冲缩放挂在内层文本而非外层 ClickableBox，避免与外层 PressScale 的按压姿态互相覆盖。
			ui.Text(func() string { return formatVideoRate(ctrl.rateSig.Get()) }).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
				s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				ui.LivePose(func() s.Transform {
					return s.Transform{Scale: max(float32(videoMinScale), ratePop.Get())}
				}),
				s.TextColor(func() s.Color {
					if math.Abs(ctrl.rateSig.Get()-1) > 0.01 {
						return s.RGB(255, 255, 255)
					}
					return s.RGBA(255, 255, 255, 0.88)
				}),
			)
		},
	})
}

func buildVideoScrubber(key string, ctrl *videoPlayerCtrl, readReduced func() bool) {
	hasDurMemo := ui.NewMemo(func() bool { return ctrl.durSig.Get() > 0 })
	activeMemo := ui.NewMemo(func() bool {
		return hasDurMemo.Get() && (ctrl.scrubHoverSig.Get() || ctrl.scrubbingSig.Get())
	})
	trackHAnim := theme.AnimateToOrJump(func() float32 {
		if activeMemo.Get() {
			return videoScrubTrackHoverH
		}
		return videoScrubTrackH
	}, ui.Animation{Duration: videoScrubAnimDur, Ease: motion.EaseOut}, readReduced)
	knobScaleAnim := theme.AnimateToOrJump(func() float32 {
		if activeMemo.Get() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: videoScrubAnimDur, Ease: motion.EaseOutStrong}, readReduced)
	tipAlphaAnim := theme.AnimateToOrJump(func() float32 {
		if activeMemo.Get() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: 120 * time.Millisecond, Ease: motion.EaseOut}, readReduced)

	var scrubEl ui.Element
	scrubEl = ui.Box().Key(key).Ref(&scrubEl).Style(
		s.Grow(1), s.MinWidth(40), s.Height(videoScrubHitH), s.Margin(0, 4),
		s.Cursor(func() s.CursorShape {
			if hasDurMemo.Get() {
				return s.CursorPointer
			}
			return s.CursorDefault
		}),
	).Focusable().Role(ui.RoleSlider).Label(locales.MediaSeekSliderLabel).
		Range(0, 1000, func() float64 {
			dur := ctrl.durSig.Get()
			if dur <= 0 {
				return 0
			}
			return min(1000, max(0, float64(ctrl.displayPosSig.Get())/float64(dur)*1000))
		}).
		Value(func() string { return formatVideoDuration(ctrl.displayPosSig.Get()) })

	scrubSize := scrubEl.Size()
	readWidth := func() float32 {
		if w := scrubEl.Bounds().W; w > 0 {
			return w
		}
		return scrubSize.Peek().Width
	}
	updateHover := func(x float32) float64 {
		frac := clampVideoFraction(x, readWidth())
		dur := ctrl.durSig.Peek()
		ctrl.hoverFracSig.Set(frac)
		ctrl.hoverTimeSig.Set(time.Duration(frac * float64(dur)))
		return frac
	}

	scrubEl.OnHover(func(in bool) {
		ctrl.scrubHoverSig.Set(in)
	}).OnPointerMove(func(x, _ float32) {
		if ctrl.durSig.Peek() > 0 && !ctrl.scrubDown {
			if !ctrl.scrubHoverSig.Peek() {
				ctrl.scrubHoverSig.Set(true)
			}
			updateHover(x)
		}
		ctrl.wake()
	}).OnPointer(func(ev ui.PointerEvent) {
		dur := ctrl.durSig.Peek()
		if dur <= 0 {
			if ev.Kind == ui.PointerCancel || ev.Kind == ui.PointerRelease {
				ctrl.scrubDown = false
				ctrl.scrubbingSig.Set(false)
			}
			return
		}
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			frac := updateHover(ev.X)
			ctrl.scrubDown = true
			ctrl.scrubDownX = ev.X
			ctrl.scrubTarget = time.Duration(frac * float64(dur))
			ctrl.seekTo(ctrl.scrubTarget, true)
			ctrl.wake()
		case ui.PointerMove:
			if !ctrl.scrubDown {
				return
			}
			frac := updateHover(ev.X)
			if !ctrl.scrubbingSig.Peek() && math.Abs(float64(ev.X-ctrl.scrubDownX)) > videoDragThreshold {
				ctrl.scrubbingSig.Set(true)
				ctrl.seekAnimActive = false
			}
			if ctrl.scrubbingSig.Peek() {
				target := time.Duration(frac * float64(dur))
				ctrl.scrubTarget = target
				ctrl.displayPosSig.Set(target)
				now := ctrl.now()
				if ctrl.vp != nil && now.Sub(ctrl.lastSeekSentAt) >= videoSeekThrottle {
					ctrl.vp.Seek(target)
					ctrl.lastSeekSentAt = now
				}
			}
			ctrl.wake()
		case ui.PointerRelease, ui.PointerCancel:
			if !ctrl.scrubDown {
				return
			}
			wasDragging := ctrl.scrubbingSig.Peek()
			ctrl.scrubDown = false
			ctrl.scrubbingSig.Set(false)
			if wasDragging && ctrl.vp != nil {
				ctrl.vp.Seek(ctrl.scrubTarget)
				ctrl.lastSeekSentAt = ctrl.now()
				ctrl.resyncPosition()
			} else if ev.Kind == ui.PointerCancel {
				ctrl.resyncPosition()
			}
			ctrl.wake()
		}
	})

	repaint := func() {
		if scrubEl.Valid() {
			scrubEl.Repaint()
		}
	}
	watchRepaint(ctrl.displayPosSig.Get, repaint)
	watchRepaint(ctrl.durSig.Get, repaint)
	watchRepaint(trackHAnim.Get, repaint)
	watchRepaint(knobScaleAnim.Get, repaint)

	scrubEl.Draw(func(painter *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		th := trackHAnim.Peek()
		rad := th / 2
		ty := r.Y + (r.H-th)/2
		trackAlpha := float32(0.22)
		if ctrl.durSig.Peek() <= 0 {
			trackAlpha = 0.12
		}
		painter.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: th}, s.RGBA(255, 255, 255, trackAlpha), rad)
		frac := ctrl.displayFraction()
		if fillW := r.W * frac; frac > 0 && fillW >= 1 {
			painter.Fill(ui.Rect{X: r.X, Y: ty, W: min(r.W, max(th, fillW)), H: th}, s.RGB(255, 255, 255), rad)
		}
		if ks := knobScaleAnim.Peek(); ks > 0.01 {
			d := videoScrubKnobSize * ks
			kx := r.X + r.W*frac - d/2
			ky := r.Y + (r.H-d)/2
			kr := ui.Rect{X: kx, Y: ky, W: d, H: d}
			painter.Shadow(kr, d/2, 0, 1, 4, 0, s.RGBA(0, 0, 0, 0.30))
			painter.Fill(kr, s.RGB(255, 255, 255), d/2)
		}
	})

	scrubEl.Children(func() {
		var tipEl ui.Element
		tipEl = ui.Box().Key(key+"-tip").Ref(&tipEl).Style(
			s.Position(s.Absolute), s.Bottom(40), s.Left(0),
			s.Padding(4, 6), s.Radius(6),
			s.Background(s.RGBA(0, 0, 0, 0.72)),
			ui.LiveOpacity(tipAlphaAnim),
		).IgnoreInput(true).Children(func() {
			ui.Text(func() string { return formatVideoDuration(ctrl.hoverTimeSig.Get()) }).Style(
				s.FontSize(11), s.FontWeight(theme.WeightMedium),
				s.FontFeatures("tnum"), s.SingleLine(true),
				s.TextColor(s.RGB(255, 255, 255)),
			)
		})
		tipSize := tipEl.Size()
		tipEl.Style(ui.LivePose(func() s.Transform {
			w := scrubSize.Get().Width
			tw := tipSize.Get().Width
			if tw <= 0 {
				tw = 36
			}
			x := float32(ctrl.hoverFracSig.Get())*w - tw/2
			x = min(max(float32(0), x), max(float32(0), w-tw))
			return s.Transform{X: x, Y: 4 * (1 - tipAlphaAnim.Get())}
		}))
	})
}

func buildVideoVolumeControl(key string, ctrl *videoPlayerCtrl, pal ui.Reader[theme.Palette], narrow func() bool, readReduced func() bool) {
	openMemo := ui.NewMemo(func() bool {
		return !narrow() && (ctrl.hoverVolSig.Get() || ctrl.focusVolSig.Get() || ctrl.volDraggingSig.Get())
	})
	sliderWAnim := theme.AnimateToOrJump(func() float32 {
		if openMemo.Get() {
			return videoVolOpenW
		}
		return 0
	}, ui.Animation{Duration: videoVolExpandDur, Ease: motion.EaseOut}, readReduced)

	ui.Row().Key(key).Style(s.Align(s.Center), s.NoShrink(true)).
		OnHover(func(in bool) { ctrl.hoverVolSig.Set(in) }).
		Children(func() {
			// 音量滑条置于静音按钮左侧，展开时向进度条方向借宽，不推走右侧按钮。
			var vsEl ui.Element
			vsEl = ui.Box().Key(key+"-slider").Ref(&vsEl).Style(
				s.Width(func() s.Length { return s.Px(sliderWAnim.Get()) }),
				s.Height(videoScrubHitH), s.Overflow(s.Clip), s.NoShrink(true),
				ui.LiveOpacity(func() float32 {
					return min(float32(1), max(float32(0), sliderWAnim.Get()/videoVolOpenW))
				}),
				s.Cursor(s.CursorPointer),
			).Focusable().Role(ui.RoleSlider).Label(locales.PreviewVideoVolumeLabel).
				Range(0, 100, func() float64 {
					if ctrl.mutedSig.Get() {
						return 0
					}
					return math.Round(ctrl.volumeSig.Get() * 100)
				}).
				IgnoreInput(func() bool { return !openMemo.Get() }).
				Disabled(narrow).
				OnFocus(func(in bool) { ctrl.focusVolSig.Set(in) }).
				OnKey(func(k ui.KeyEvent) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyLeft, ui.KeyDown:
						ctrl.stepVolume(-videoVolumeFineStep)
						return true
					case ui.KeyRight, ui.KeyUp:
						ctrl.stepVolume(videoVolumeFineStep)
						return true
					}
					return false
				}).
				OnPointer(func(ev ui.PointerEvent) {
					applyAt := func(x float32) {
						ctrl.setVolume(clampVideoFraction(x-videoVolTrackLeft, videoVolTrackW), false)
						ctrl.wake()
					}
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button != 0 {
							return
						}
						ctrl.volDraggingSig.Set(true)
						applyAt(ev.X)
					case ui.PointerMove:
						if ctrl.volDraggingSig.Peek() {
							applyAt(ev.X)
						}
					case ui.PointerRelease, ui.PointerCancel:
						if ctrl.volDraggingSig.Peek() {
							ctrl.volDraggingSig.Set(false)
							ctrl.wake()
						}
					}
				})

			repaint := func() {
				if vsEl.Valid() {
					vsEl.Repaint()
				}
			}
			watchRepaint(ctrl.volumeSig.Get, repaint)
			watchRepaint(ctrl.mutedSig.Get, repaint)
			watchRepaint(sliderWAnim.Get, repaint)

			vsEl.Draw(func(painter *ui.Painter, r ui.Rect) {
				// MyGo 的 Overflow(Clip) 不裁切节点自身 Draw；按实时 r.W 同步收缩轨道并钳位圆点，避免收起时压盖右侧喇叭图标。
				if r.H <= 0 || r.W <= videoVolKnobSize+2 {
					return
				}
				tw := min(videoVolTrackW, r.W-videoVolTrackLeft-videoVolKnobSize/2-1)
				if tw <= 2 {
					return
				}
				tx := r.X + videoVolTrackLeft
				cy := r.Y + r.H/2
				painter.Fill(ui.Rect{X: tx, Y: cy - 1.5, W: tw, H: 3}, s.RGBA(255, 255, 255, 0.25), 1.5)
				v := float32(ctrl.effectiveVolume())
				if v > 0 {
					painter.Fill(ui.Rect{X: tx, Y: cy - 1.5, W: tw * v, H: 3}, s.RGB(255, 255, 255), 1.5)
				}
				kx := min(max(r.X, tx+tw*v-videoVolKnobSize/2), r.X+r.W-videoVolKnobSize)
				kr := ui.Rect{
					X: kx,
					Y: cy - videoVolKnobSize/2,
					W: videoVolKnobSize,
					H: videoVolKnobSize,
				}
				painter.Shadow(kr, videoVolKnobSize/2, 0, 1, 3, 0, s.RGBA(0, 0, 0, 0.30))
				painter.Fill(kr, s.RGB(255, 255, 255), videoVolKnobSize/2)
			})

			muteLabel := func() string {
				if ctrl.mutedSig.Get() {
					return locales.PreviewMediaUnmute()
				}
				return locales.PreviewMediaMute()
			}
			buildGlassIconButton(key+"-mute", pal, narrow, muteLabel, func() string {
				return videoTooltipWithKey(muteLabel(), "M")
			}, nil, func() { ctrl.toggleMute(false) }, func(hov *ui.Signal[bool]) {
				ui.DynamicOn(func() [2]int {
					n := 0
					if narrow() {
						n = 1
					}
					return [2]int{n, videoVolumeLevel(ctrl.mutedSig.Get(), ctrl.volumeSig.Get())}
				}, func(st [2]int) {
					sz := glassIconDim(st[0] == 1)
					fg := s.RGBA(255, 255, 255, 0.94)
					if st[1] == 2 {
						kit.AnimatedIcon(key+"-mute-v2", icons.Volume2, sz, fg, hov)
						return
					}
					ico := icons.VolumeX
					if st[1] == 1 {
						ico = icons.Volume1
					}
					ui.Icon(ico).Style(s.Width(sz), s.Height(sz), s.NoShrink(true), s.TextColor(fg))
				})
			})
		})
}

func watchRepaint[T comparable](read func() T, repaint func()) {
	watchVideoAfterFirst(read, func(T) { repaint() })
}
