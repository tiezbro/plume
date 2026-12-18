// panel_preview_video_stage.go 渲染视频播放器内联舞台、缓冲旋转圈、中央毛玻璃大播放键、双图标交叉微动效、HUD 与错误回退卡。
package preview

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (ctrl *videoPlayerCtrl) clearHoverStates() {
	ctrl.hoverCtrlSig.Set(false)
	ctrl.hoverVolSig.Set(false)
	ctrl.scrubHoverSig.Set(false)
}

func (ctrl *videoPlayerCtrl) wake() {
	if ctrl.idleSig.Peek() {
		ctrl.idleSig.Set(false)
	}
	ctrl.scheduleIdle()
}

func (ctrl *videoPlayerCtrl) scheduleIdle() {
	stopVideoTimer(&ctrl.cancelIdle)
	if !ctrl.alive || ctrl.ctx == nil || !ctrl.playingSig.Peek() || ui.Untrack(ctrl.hasErrMemo.Get) {
		return
	}
	ctrl.cancelIdle = ctrl.ctx.After(videoIdleDelay, func() {
		ctrl.cancelIdle = nil
		if !ctrl.alive || !ctrl.playingSig.Peek() {
			return
		}
		if ctrl.hoverCtrlSig.Peek() || ctrl.scrubbingSig.Peek() || ctrl.volDraggingSig.Peek() || ctrl.focusVolSig.Peek() {
			ctrl.scheduleIdle()
			return
		}
		ctrl.idleSig.Set(true)
	})
}

func (ctrl *videoPlayerCtrl) showHud(text string) {
	if text == "" {
		return
	}
	ctrl.hudTextSig.Set(text)
	ctrl.hudVisibleSig.Set(true)
	stopVideoTimer(&ctrl.cancelHud)
	if !ctrl.alive || ctrl.ctx == nil {
		return
	}
	ctrl.cancelHud = ctrl.ctx.After(videoHudDelay, func() {
		ctrl.cancelHud = nil
		if ctrl.alive {
			ctrl.hudVisibleSig.Set(false)
		}
	})
}

func (ctrl *videoPlayerCtrl) startBufferTimer() {
	stopVideoTimer(&ctrl.cancelBuf)
	if !ctrl.alive || ctrl.ctx == nil {
		return
	}
	ctrl.cancelBuf = ctrl.ctx.After(videoBufferDelay, func() {
		ctrl.cancelBuf = nil
		if ctrl.alive && ui.Untrack(ctrl.loadingMemo.Get) {
			ctrl.bufferingShownSig.Set(true)
		}
	})
}

func (ctrl *videoPlayerCtrl) syncBuffering(loading bool) {
	if !loading {
		stopVideoTimer(&ctrl.cancelBuf)
		if ctrl.bufferingShownSig.Peek() {
			ctrl.bufferingShownSig.Set(false)
		}
		if ctrl.playingSig.Peek() {
			ctrl.ensureClock()
		}
		return
	}
	if !ctrl.bufferingShownSig.Peek() {
		ctrl.startBufferTimer()
	}
}

func (ctrl *videoPlayerCtrl) handleKey(k ui.KeyEvent, allowEscape bool) bool {
	if k.Mods != 0 {
		return false
	}
	switch k.Key {
	case ui.KeySpace, ui.KeyK:
		ctrl.togglePlay()
		return true
	case ui.KeyLeft:
		ctrl.seekBy(-videoSeekStep)
		return true
	case ui.KeyRight:
		ctrl.seekBy(videoSeekStep)
		return true
	case ui.KeyUp:
		ctrl.stepVolume(videoVolumeStep)
		return true
	case ui.KeyDown:
		ctrl.stepVolume(-videoVolumeStep)
		return true
	case ui.KeyM:
		ctrl.toggleMute(true)
		return true
	case ui.KeyF:
		ctrl.toggleFullscreen()
		return true
	case ui.KeyEscape:
		if allowEscape && ctrl.fullscreenSig.Peek() {
			ctrl.exitFullscreen()
			return true
		}
	}
	return false
}

func (a *view) buildVideoPreviewPane(tabID int, st *TabState) {
	c := ui.Current()
	pal := theme.Reader()
	palReduced := theme.ReducedOf(pal)
	readReduced := func() bool {
		return (a != nil && a.reduceMotion != nil && a.reduceMotion()) || palReduced()
	}
	onRetry := func() {
		if a != nil && st != nil {
			a.loadFilePreviewForTab(tabID, st, previewLoadOpts{})
		}
	}
	onOpenExt := func() {
		if a != nil && st != nil {
			a.openPreviewExternally(st)
		}
	}

	vp := st.VideoPlayer
	if vp == nil {
		errDetail := strings.TrimSpace(st.MediaErr)
		buildVideoErrorPane(fmt.Sprintf("prev-video-err-%d", tabID), func() string { return errDetail }, onRetry, onOpenExt)
		return
	}

	ctrl := newVideoPlayerCtrl(vp, filepath.Base(st.Path), readReduced, onRetry, onOpenExt)
	ctrl.bind(c)
	// 视图卸载时（折叠面板、切走标签页、切会话、关 Tab、弹出/收回）清理定时器并暂停播放，杜绝后台续播。
	ui.OnCleanup(func() {
		ctrl.dispose()
		vp.Pause()
	})

	keyBase := fmt.Sprintf("prev-video-%d", tabID)
	buildVideoInlineStage(keyBase+"-inline", ctrl, pal, readReduced)
	buildVideoFullscreenOverlay(keyBase+"-fs", ctrl, pal, readReduced)
}

func buildVideoInlineStage(key string, ctrl *videoPlayerCtrl, pal ui.Reader[theme.Palette], readReduced func() bool) {
	var stageEl ui.Element
	stageEl = ui.Box().Key(key).Ref(&stageEl).Style(
		s.Background(s.RGB(0, 0, 0)),
		s.Overflow(s.Clip),
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Cursor(func() s.CursorShape {
			if ctrl.idleSig.Get() && !ctrl.hasErrMemo.Get() && !ctrl.fsMountedSig.Get() {
				return s.CursorNone
			}
			return s.CursorDefault
		}),
	).TabStop(true).
		Role(ui.RoleRegion).
		Label(locales.PreviewVideoPlayerLabel).
		OnPointerMove(func(_, _ float32) { ctrl.wake() }).
		OnKey(func(k ui.KeyEvent) bool { return ctrl.handleKey(k, false) })
	ctrl.inlineRoot = stageEl

	stageSize := stageEl.Size()
	narrowMemo := ui.NewMemo(func() bool {
		w := stageSize.Get().Width
		return w > 0 && w < videoNarrowWidth
	})
	veryNarrowMemo := ui.NewMemo(func() bool {
		w := stageSize.Get().Width
		return w > 0 && w < videoVeryNarrowWidth
	})
	videoLabel := func() string {
		if ctrl.title != "" {
			return ctrl.title
		}
		return locales.PreviewVideoPlayerLabel()
	}

	// 进入全屏时内联控件 48ms 利落轻沉淡出（早于全屏控件在进度 0.70 处淡入，留出纯净空白期绝不同框重影），
	// 退出落定归位后 140ms 轻盈上浮淡入。
	const inlineChromeOutDur = 48 * time.Millisecond
	inlineChromeAnim := ui.NewAnimated(float32(1), ui.Animation{Duration: motion.DurationSmallOut, Ease: motion.EaseOutStrong})
	watchVideoAfterFirst(func() [2]bool {
		return [2]bool{ctrl.fullscreenSig.Get(), ctrl.fsMountedSig.Get()}
	}, func(st [2]bool) {
		fs, mounted := st[0], st[1]
		reduced := ui.Untrack(readReduced)
		if fs {
			theme.JumpOrAnimate(inlineChromeAnim, 0, ui.Animation{Duration: inlineChromeOutDur, Ease: motion.EaseOut}, reduced)
			return
		}
		if !mounted {
			if reduced {
				inlineChromeAnim.Jump(1)
				return
			}
			if inlineChromeAnim.Peek() > 0.99 {
				inlineChromeAnim.Jump(0)
			}
			inlineChromeAnim.Animate(1, ui.Animation{Duration: motion.DurationSmallOut, Ease: motion.EaseOutStrong})
		}
	})
	inlineChromeShown := ui.NewMemo(func() bool {
		return !ctrl.hasErrMemo.Get() && (!ctrl.fsMountedSig.Get() || inlineChromeAnim.Get() > videoHideAlphaEps)
	})

	stageEl.Children(func() {
		// 独立底层点击热区承载单击播放/暂停（按 Satin 规范不做双击全屏）；全屏飞行期间内联视频同帧隐身防双影。
		ui.Box().Key(key+"-hit").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
			s.Align(s.Center), s.Justify(s.Center),
			ui.LiveOpacity(func() float32 {
				if ctrl.fsMountedSig.Get() {
					return 0
				}
				return 1
			}),
		).OnClick(func() {
			if ctrl.fsMountedSig.Peek() {
				return
			}
			ctrl.togglePlay()
			if stageEl.Valid() {
				stageEl.Focus()
			}
		}).Children(func() {
			ui.Video(ctrl.vp).Fit(ui.Contain).Label(videoLabel).Style(s.Width(s.Fill), s.Height(s.Fill))
		})

		ui.Show(inlineChromeShown, func() {
			ui.Box().Key(key+"-chrome").Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				ui.LiveOpacity(inlineChromeAnim),
				ui.LivePose(func() s.Transform {
					return s.Transform{Y: 6 * (1 - inlineChromeAnim.Get())}
				}),
			).PassThrough(true).IgnoreInput(ctrl.fsMountedSig.Get).Children(func() {
				buildVideoSpinner(key+"-spin", ctrl, readReduced)
				buildVideoBigPlay(key+"-bigplay", ctrl, readReduced, func() {
					ctrl.togglePlay()
					if stageEl.Valid() {
						stageEl.Focus()
					}
				})
				buildVideoHud(key+"-hud", ctrl, readReduced)
				buildVideoControlBar(key+"-ctrl", ctrl, pal, readReduced, narrowMemo.Get, veryNarrowMemo.Get, false)
			})
		})

		ui.Show(func() bool { return !ctrl.fsMountedSig.Get() && ctrl.hasErrMemo.Get() }, func() {
			ui.Box().Key(key+"-err-wrap").Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
			).Children(func() {
				buildVideoErrorPane(key+"-err", ctrl.errTextMemo.Get, ctrl.onRetry, ctrl.onOpenExt)
			})
		})
	})
}

func buildVideoSpinner(key string, ctrl *videoPlayerCtrl, readReduced func() bool) {
	ui.Show(ctrl.bufferingShownSig.Get, func() {
		ui.Box().Key(key+"-layer").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
			s.Align(s.Center), s.Justify(s.Center),
		).IgnoreInput(true).Children(func() {
			var ring ui.Element
			ring = ui.Box().Key(key).Ref(&ring).Style(s.Width(28), s.Height(28), s.NoShrink(true)).IgnoreInput(true)
			watchVideoAfterFirst(readReduced, func(bool) {
				if ring.Valid() {
					ring.Repaint()
				}
			})
			ring.Draw(func(painter *ui.Painter, r ui.Rect) {
				cx, cy := r.X+r.W/2, r.Y+r.H/2
				rad := max(float32(1), min(r.W, r.H)/2-1)
				ringRect := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
				painter.Border(ringRect, s.RGBA(255, 255, 255, 0.25), 2, rad)
				progress := float32(0)
				if !ui.Untrack(readReduced) {
					painter.AnimationFrameRate(60)
					ms := math.Mod(float64(painter.Now().UnixMilli()), videoSpinnerPeriodMS)
					if ms < 0 {
						ms += videoSpinnerPeriodMS
					}
					progress = float32(ms / videoSpinnerPeriodMS)
				}
				circum := float32(2 * math.Pi * float64(rad))
				arcLen := circum * 0.28
				arc := (&ui.Path{}).Circle(cx, cy, rad).Cap(ui.RoundCap).Dash(-progress*circum, arcLen, circum-arcLen)
				painter.StrokePath(arc, 2, s.RGB(255, 255, 255))
			})
		})
	})
}

func buildVideoBigPlay(key string, ctrl *videoPlayerCtrl, readReduced func() bool, onClick func()) {
	visibleMemo := ui.NewMemo(func() bool {
		return !ctrl.isPlayingMemo.Get() && !ctrl.loadingMemo.Get() && !ctrl.hasErrMemo.Get() && !ctrl.hudVisibleSig.Get()
	})
	hoveredSig := ui.NewSignal(false)
	fadeAnim := ui.Animation{Duration: videoBigPlayFadeDur, Ease: motion.EaseOutStrong}
	alphaAnim := theme.AnimateToOrJump(func() float32 {
		if visibleMemo.Get() {
			return 1
		}
		return 0
	}, fadeAnim, readReduced)
	scaleAnim := theme.AnimateToOrJump(func() float32 {
		if !visibleMemo.Get() {
			// 暂停→播放时向外轻盈呼吸散开，其余隐藏（如 HUD 让位/缓冲）轻微收敛。
			if ctrl.isPlayingMemo.Get() {
				return 1.12
			}
			return 0.90
		}
		if hoveredSig.Get() {
			return 1.06
		}
		return 1
	}, fadeAnim, readReduced)

	// 外层居中盒承载显隐透明度与呼吸缩放，内层 ClickableBox 专注 PressScale 按压缩弹，避免两套姿态叠加冲突。
	var btnEl ui.Element
	ui.Box().Key(key+"-layer").Style(
		s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
		s.Align(s.Center), s.Justify(s.Center),
	).PassThrough(true).Children(func() {
		ui.Box().Key(key+"-pose").Style(
			s.Width(videoBigPlaySize), s.Height(videoBigPlaySize),
			ui.LiveOpacity(alphaAnim),
			ui.LivePose(func() s.Transform {
				return s.Transform{Scale: max(float32(videoMinScale), scaleAnim.Get())}
			}),
		).IgnoreInput(func() bool { return !visibleMemo.Get() }).Children(func() {
			btnEl = primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:          key,
				Ref:          &btnEl,
				Label:        locales.PreviewMediaPlay,
				Tone:         primitive.ToneBare,
				Width:        videoBigPlaySize,
				Height:       videoBigPlaySize,
				CustomRadius: videoBigPlaySize / 2,
				Align:        s.Center,
				Justify:      s.Center,
				PressScale:   0.92,
				OnHover:      func(in bool) { hoveredSig.Set(in) },
				OnClick:      onClick,
				ExtraStyle: []s.Attr{
					s.Shadow(s.BoxShadow{Y: 6, Blur: 24, Color: s.RGBA(0, 0, 0, 0.30)}),
				},
				Children: func(primitive.InteractiveState) {
					// 播放三角形重心偏左，右移 2.5px 视觉居中。
					ui.Icon(icons.Play).Style(
						s.Width(26), s.Height(26), s.X(2.5), s.NoShrink(true),
						s.TextColor(s.RGBA(255, 255, 255, 0.94)),
					)
				},
			}).IgnoreInput(func() bool { return !visibleMemo.Get() })
		})
	})

	wasShown := alphaAnim.Peek() > videoHideAlphaEps
	watchVideoAfterFirst(alphaAnim.Get, func(a float32) {
		shown := a > videoHideAlphaEps
		if shown != wasShown {
			wasShown = shown
			if btnEl.Valid() {
				btnEl.Repaint()
			}
		}
	})
	btnEl.Draw(func(painter *ui.Painter, r ui.Rect) {
		if alphaAnim.Peek() <= videoHideAlphaEps {
			return
		}
		theme.DrawGlassSurface(painter, r, videoGlassSpec(videoBigPlaySize/2))
	})
}

func buildVideoHud(key string, ctrl *videoPlayerCtrl, readReduced func() bool) {
	alphaAnim := ui.NewAnimated(float32(0), ui.Animation{Duration: videoHudInDur, Ease: motion.EaseOut})
	watchVideoAfterFirst(ctrl.hudVisibleSig.Get, func(vis bool) {
		dur := videoHudOutDur
		target := float32(0)
		if vis {
			dur = videoHudInDur
			target = 1
		}
		theme.JumpOrAnimate(alphaAnim, target, ui.Animation{Duration: dur, Ease: motion.EaseOut}, ui.Untrack(readReduced))
	})

	ui.Box().Key(key+"-layer").Style(
		s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
		s.Align(s.Center), s.Justify(s.Center),
	).IgnoreInput(true).Children(func() {
		ui.Box().Key(key).Style(
			s.Padding(8, 14), s.Radius(10),
			s.Background(s.RGBA(0, 0, 0, 0.58)),
			ui.LiveOpacity(alphaAnim),
			ui.LivePose(func() s.Transform {
				return s.Transform{Scale: max(float32(videoMinScale), 0.96+0.04*alphaAnim.Get())}
			}),
		).IgnoreInput(true).Children(func() {
			ui.Text(ctrl.hudTextSig.Get).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
				s.FontFeatures("tnum"), s.SingleLine(true),
				s.TextColor(s.RGB(255, 255, 255)),
			)
		})
	})
}

func buildVideoErrorPane(key string, errDetail func() string, onRetry, onOpenExt func()) {
	ui.Column().Key(key).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.RGB(0, 0, 0)),
		s.Align(s.Center), s.Justify(s.Center),
		s.Padding(theme.Space24), s.Gap(theme.Space10),
	).Children(func() {
		ui.Box().Style(
			s.Width(48), s.Height(48), s.Radius(14),
			s.Background(s.RGBA(255, 255, 255, 0.08)),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(icons.Film).Style(s.Width(22), s.Height(22), s.TextColor(s.RGBA(255, 255, 255, 0.78)))
		})
		ui.Text(locales.PreviewVideoLoadFailed).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
			s.TextAlign(s.Center), s.TextColor(s.RGB(255, 255, 255)),
		)
		ui.Show(func() bool { return errDetail != nil && strings.TrimSpace(errDetail()) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(errDetail()) }).Style(
				s.FontSize(theme.FontCaption), s.MaxWidth(360), s.MaxLines(3),
				s.TextAlign(s.Center), s.TextColor(s.RGBA(255, 255, 255, 0.64)),
			)
		})
		ui.Text(locales.PreviewMediaUnsupported).Style(
			s.FontSize(theme.FontCaption), s.MaxWidth(360),
			s.TextAlign(s.Center), s.TextColor(s.RGBA(255, 255, 255, 0.50)),
		)
		ui.Row().Style(s.Gap(theme.Space8), s.Margin(theme.Space4, 0, 0, 0)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:     key + "-retry",
				Icon:    icons.RotateCw,
				Label:   locales.PreviewVideoRetry,
				Tone:    action.ToneSecondary,
				Size:    action.SizeMD,
				OnClick: onRetry,
			})
			action.Button(action.ButtonSpec{
				Key:     key + "-open",
				Label:   locales.PreviewOpenDefault,
				Tone:    action.ToneCard,
				Size:    action.SizeMD,
				OnClick: onOpenExt,
			})
		})
	})
}

func buildSwapIcon(key string, iconA, iconB *ui.SVG, showB func() bool, narrow func() bool, readReduced func() bool) {
	prog := theme.AnimateToOrJump(func() float32 {
		if showB() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: videoSwapDur, Ease: motion.EaseOutStrong}, readReduced)

	ui.Box().Key(key).Style(
		s.Width(func() s.Length { return s.Px(glassIconDim(narrow())) }),
		s.Height(func() s.Length { return s.Px(glassIconDim(narrow())) }),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	).Children(func() {
		ui.Icon(iconA).Style(
			s.Position(s.Absolute),
			s.Width(s.Fill), s.Height(s.Fill),
			s.TextColor(s.RGBA(255, 255, 255, 0.94)),
			ui.LiveOpacity(func() float32 { return 1 - prog.Get() }),
			ui.LivePose(func() s.Transform {
				t := 1 - prog.Get()
				return s.Transform{
					Scale:  max(float32(videoMinScale), 0.6+0.4*t),
					Rotate: 12 * (1 - t),
				}
			}),
		)
		ui.Icon(iconB).Style(
			s.Position(s.Absolute),
			s.Width(s.Fill), s.Height(s.Fill),
			s.TextColor(s.RGBA(255, 255, 255, 0.94)),
			ui.LiveOpacity(prog),
			ui.LivePose(func() s.Transform {
				t := prog.Get()
				return s.Transform{
					Scale:  max(float32(videoMinScale), 0.6+0.4*t),
					Rotate: -12 * (1 - t),
				}
			}),
		)
	})
}

func videoGlassSpec(radius float32) theme.GlassSurfaceSpec {
	return theme.GlassSurfaceSpec{
		Blur:       20,
		Saturation: 1.6,
		Brightness: 0.8,
		Tint:       s.RGBA(20, 20, 24, 0.38),
		Fallback:   s.RGBA(20, 20, 24, 0.78),
		Radius:     radius,
		Opacity:    1,
	}
}
