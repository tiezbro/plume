// panel_preview_video_flight.go 实现视频播放器应用内全屏的共享元素 FLIP 飞跃放大、缩小归位与半途折返动效。
// 复用 motion 包的 SatinOpen(320ms) / SatinBack(260ms) / FitStageRect 几何原语，全程纯 GPU LivePose/LiveOpacity 零重排。
package preview

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	videoFlightFallbackScale float32 = 0.92
	videoFlightEpsilon       float32 = 0.002
	videoFlightChromeOpenAt  float32 = 0.70
	videoFlightChromeCloseAt float32 = 0.72
	videoFlightUnmountPad            = 120 * time.Millisecond
)

type videoFlightOrigin struct {
	rect  ui.Rect
	valid bool
}

// computeVideoContentRect 计算 ui.Contain 下视频画面在容器 box 内的真实内容矩形（窗口 DIP 坐标）。
func computeVideoContentRect(box ui.Rect, natW, natH int) ui.Rect {
	if box.W <= 0 || box.H <= 0 {
		return ui.Rect{}
	}
	if natW <= 0 || natH <= 0 {
		return box
	}
	fit := motion.FitStageRect(float32(natW), float32(natH), box.W, box.H, 0, 0)
	return ui.Rect{X: box.X + fit.X, Y: box.Y + fit.Y, W: fit.W, H: fit.H}
}

// computeVideoFlightPose 求解进度 t∈[0,1] 下，以全屏目标矩形 target（居中于窗口）为基准的纯 GPU 变换与透明度。
// 当 origin 有效时：t=0 与内联真实画面矩形等比像素重合（不拉伸），t=1 精确落定 target；
// 当 origin 无效时：优雅降级为居中 0.92→1.0 微缩淡入/淡出。
func computeVideoFlightPose(origin videoFlightOrigin, target ui.Rect, t float32) (tr s.Transform, opacity float32) {
	u := min(float32(1), max(float32(0), t))
	if target.W <= 0 || target.H <= 0 {
		return s.Transform{Scale: 1}, 1
	}
	if !origin.valid || origin.rect.W <= 0 || origin.rect.H <= 0 {
		sc := videoFlightFallbackScale + (1-videoFlightFallbackScale)*u
		return s.Transform{Scale: max(float32(videoMinScale), sc)}, u
	}
	startScale := min(origin.rect.W/target.W, origin.rect.H/target.H)
	startScale = min(float32(4), max(float32(videoMinScale), startScale))
	sc := startScale + (1-startScale)*u
	fromCX := origin.rect.X + origin.rect.W*0.5
	fromCY := origin.rect.Y + origin.rect.H*0.5
	toCX := target.X + target.W*0.5
	toCY := target.Y + target.H*0.5
	return s.Transform{
		X:     (fromCX - toCX) * (1 - u),
		Y:     (fromCY - toCY) * (1 - u),
		Scale: max(float32(videoMinScale), sc),
	}, 1
}

// videoFlightChromeAlpha 计算全屏控件层（控制条/大播放键/HUD）在放大与缩小期间的错峰透明度与轻移距离。
// 放大时待画面腾空至 35% 后轻盈上浮淡入；缩小时在前 ~28% 行程迅速淡出轻沉，保证归位飞行画面纯净。
func videoFlightChromeAlpha(t float32, opening bool) (alpha, offsetY float32) {
	u := min(float32(1), max(float32(0), t))
	if opening {
		if u <= videoFlightChromeOpenAt {
			return 0, 10
		}
		k := (u - videoFlightChromeOpenAt) / (1 - videoFlightChromeOpenAt)
		return k, (1 - k) * 10
	}
	if u <= videoFlightChromeCloseAt {
		return 0, 8
	}
	k := (u - videoFlightChromeCloseAt) / (1 - videoFlightChromeCloseAt)
	return k, (1 - k) * 8
}

// videoFlightShadowAlpha 返回飞行途中悬浮景深阴影的钟形不透明度（sin(πt)）。
// 起飞 t=0 与落定 t=1 均为 0，防止视频紧贴面板边缘时在浅色对话区侧瞬间闪出黑影。
func videoFlightShadowAlpha(originValid bool, t float32) float32 {
	if !originValid {
		return 0
	}
	u := min(float32(1), max(float32(0), t))
	if u <= videoFlightEpsilon || u >= 1-videoFlightEpsilon {
		return 0
	}
	return float32(math.Sin(float64(u) * math.Pi))
}

func (ctrl *videoPlayerCtrl) naturalVideoSize() (int, int) {
	if ctrl.vp == nil {
		return 0, 0
	}
	var w, h int
	ui.Untrack(func() int {
		w, h = ctrl.vp.Size()
		return 0
	})
	return w, h
}

func (ctrl *videoPlayerCtrl) captureInlineOrigin() {
	if ctrl.fsOriginSig == nil {
		return
	}
	if !ctrl.inlineRoot.Valid() {
		ctrl.fsOriginSig.Set(videoFlightOrigin{})
		return
	}
	box := ctrl.inlineRoot.Bounds()
	if box.W <= 4 || box.H <= 4 {
		ctrl.fsOriginSig.Set(videoFlightOrigin{})
		return
	}
	natW, natH := ctrl.naturalVideoSize()
	ctrl.fsOriginSig.Set(videoFlightOrigin{
		rect:  computeVideoContentRect(box, natW, natH),
		valid: true,
	})
}

func (ctrl *videoPlayerCtrl) toggleFullscreen() {
	if ctrl.fullscreenSig.Peek() {
		ctrl.exitFullscreen()
		return
	}
	ctrl.enterFullscreen()
}

func (ctrl *videoPlayerCtrl) enterFullscreen() {
	if ctrl.fullscreenSig.Peek() {
		return
	}
	stopVideoTimer(&ctrl.cancelFsUnmount)
	ctrl.clearHoverStates()
	ctrl.captureInlineOrigin()
	ctrl.fullscreenSig.Set(true)
	ctrl.fsMountedSig.Set(true)
	if ctrl.isReduced() || ctrl.fsFlightAnim == nil || ctrl.fsBackdropAnim == nil {
		if ctrl.fsFlightAnim != nil {
			ctrl.fsFlightAnim.Jump(1)
		}
		if ctrl.fsBackdropAnim != nil {
			ctrl.fsBackdropAnim.Jump(1)
		}
		ctrl.wake()
		return
	}
	if ctrl.fsFlightAnim.Peek() <= videoFlightEpsilon {
		ctrl.fsFlightAnim.Jump(0)
		ctrl.fsBackdropAnim.Jump(0)
	}
	ctrl.fsFlightAnim.Animate(1, motion.FlightOpenAnim(false))
	ctrl.fsBackdropAnim.Animate(1, motion.FlightBackdropAnim(true, false))
	ctrl.wake()
}

func (ctrl *videoPlayerCtrl) exitFullscreen() {
	if !ctrl.fullscreenSig.Peek() {
		return
	}
	ctrl.clearHoverStates()
	ctrl.captureInlineOrigin()
	ctrl.fullscreenSig.Set(false)
	ctrl.wake()
	if ctrl.isReduced() || ctrl.fsFlightAnim == nil || ctrl.fsBackdropAnim == nil {
		if ctrl.fsFlightAnim != nil {
			ctrl.fsFlightAnim.Jump(0)
		}
		if ctrl.fsBackdropAnim != nil {
			ctrl.fsBackdropAnim.Jump(0)
		}
		ctrl.finishExitFullscreen()
		return
	}
	// 退出半途即可归还内联焦点，若用户立刻再按 F 可直接从当前飞行姿态半途折返放大。
	ctrl.focusInlineDeferred()
	ctrl.fsFlightAnim.Animate(0, motion.FlightBackAnim(false))
	ctrl.fsBackdropAnim.Animate(0, motion.FlightBackdropAnim(false, false))
	stopVideoTimer(&ctrl.cancelFsUnmount)
	if ctrl.alive && ctrl.ctx != nil {
		ctrl.cancelFsUnmount = ctrl.ctx.After(motion.DurationLightboxBack+videoFlightUnmountPad, ctrl.finishExitFullscreen)
	}
}

func (ctrl *videoPlayerCtrl) finishExitFullscreen() {
	stopVideoTimer(&ctrl.cancelFsUnmount)
	if ctrl.fullscreenSig.Peek() {
		return
	}
	if ctrl.fsMountedSig.Peek() {
		ctrl.fsMountedSig.Set(false)
	}
	ctrl.focusInlineDeferred()
}

func (ctrl *videoPlayerCtrl) focusInlineDeferred() {
	if ctrl.ctx == nil {
		return
	}
	ctrl.ctx.Post(func() {
		if ctrl.alive && !ctrl.fullscreenSig.Peek() && ctrl.inlineRoot.Valid() {
			ctrl.inlineRoot.Focus()
		}
	})
}

func buildVideoFullscreenOverlay(key string, ctrl *videoPlayerCtrl, pal ui.Reader[theme.Palette], readReduced func() bool) {
	c := ui.Current()
	winSize := c.Size()
	fullAbs := s.Of(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0))

	ui.Show(ctrl.fsMountedSig.Get, func() {
		// 监听飞行与暗幕动画双双归零的同一帧卸载 Overlay，确保与内联视频 0px 无缝交接。
		ui.Watch(func() [2]float32 {
			return [2]float32{ctrl.fsFlightAnim.Get(), ctrl.fsBackdropAnim.Get()}
		}, func(v, _ [2]float32) {
			if !ctrl.fullscreenSig.Peek() && v[0] <= videoFlightEpsilon && v[1] <= videoFlightEpsilon {
				c.Post(ctrl.finishExitFullscreen)
			}
		})

		targetMemo := ui.NewMemo(func() ui.Rect {
			sz := winSize.Get()
			var natW, natH int
			if ctrl.vp != nil {
				natW, natH = ctrl.vp.Size()
			}
			return computeVideoContentRect(ui.Rect{W: sz.Width, H: sz.Height}, natW, natH)
		})
		readPose := func() s.Transform {
			tr, _ := computeVideoFlightPose(ctrl.fsOriginSig.Get(), targetMemo.Get(), ctrl.fsFlightAnim.Get())
			return tr
		}
		videoLabel := func() string {
			if ctrl.title != "" {
				return ctrl.title
			}
			return locales.PreviewVideoPlayerLabel()
		}
		neverNarrow := func() bool { return false }

		// 单层常驻 Overlay（fsMountedSig 期间永不重建，层序永远固定为 暗幕→阴影→视频→模态热区→控件，杜绝半途折返倒挂）。
		// 因为 MyGo Element.Hidden 会触发 syncModal 动态启停 layerModal，所以退出当帧隐藏 stageEl 即立刻解除模态锁、
		// 恢复底层交互并允许半途按 F 折返；折返时取消隐藏自动恢复模态锁与焦点。
		ui.Overlay(func() {
			var stageEl ui.Element
			refocusStage := func() {
				if ctrl.fullscreenSig.Peek() && stageEl.Valid() {
					stageEl.Focus()
				}
			}
			ui.Box().Key(key+"-root").Style(fullAbs, s.Overflow(s.Clip)).
				IgnoreInput(func() bool { return !ctrl.fullscreenSig.Get() }).Children(func() {
				ui.Box().Key(key+"-backdrop").Style(
					fullAbs,
					s.Background(s.RGB(0, 0, 0)),
					ui.LiveOpacity(ctrl.fsBackdropAnim),
				).IgnoreInput(true).AccessHidden(true)

				// 独立悬浮景深阴影层：仅飞行途中淡现（sin(πt)），避免与下方视频混叠或在起飞瞬间向浅色面板溢出黑边。
				ui.Box().Key(key+"-shadow-wrap").Style(fullAbs, s.Align(s.Center), s.Justify(s.Center)).
					IgnoreInput(true).AccessHidden(true).Children(func() {
					ui.Box().Key(key+"-shadow").Style(
						s.Width(func() s.Length { return s.Px(targetMemo.Get().W) }),
						s.Height(func() s.Length { return s.Px(targetMemo.Get().H) }),
						s.Background(s.RGB(0, 0, 0)),
						s.Shadow(s.BoxShadow{Y: 16, Blur: 48, Color: s.RGBA(0, 0, 0, 0.56)}),
						ui.LivePose(readPose),
						ui.LiveOpacity(func() float32 {
							return videoFlightShadowAlpha(ctrl.fsOriginSig.Get().valid, ctrl.fsFlightAnim.Get())
						}),
					)
				})

				// 共享元素视频实体层：固定布局在全屏目标矩形，全程由纯 GPU LivePose 驱动等比飞跃（不挂 Radius 防 CPU ClipMask）。
				ui.Box().Key(key+"-media-wrap").Style(fullAbs, s.Align(s.Center), s.Justify(s.Center)).
					IgnoreInput(true).AccessHidden(true).Children(func() {
					ui.Box().Key(key+"-media").Style(
						s.Width(func() s.Length { return s.Px(targetMemo.Get().W) }),
						s.Height(func() s.Length { return s.Px(targetMemo.Get().H) }),
						s.Background(s.RGB(0, 0, 0)),
						s.Overflow(s.Clip),
						ui.LivePose(readPose),
						ui.LiveOpacity(func() float32 {
							_, op := computeVideoFlightPose(ctrl.fsOriginSig.Get(), targetMemo.Get(), ctrl.fsFlightAnim.Get())
							return op
						}),
					).Children(func() {
						ui.Video(ctrl.vp).Fit(ui.Contain).Label(videoLabel).Style(s.Width(s.Fill), s.Height(s.Fill))
					})
				})

				stageEl = ui.Box().Key(key).Ref(&stageEl).Style(
					fullAbs,
					s.Cursor(func() s.CursorShape {
						if ctrl.idleSig.Get() && !ctrl.hasErrMemo.Get() {
							return s.CursorNone
						}
						return s.CursorDefault
					}),
				).TabStop(true).
					Modal().
					Hidden(func() bool { return !ctrl.fullscreenSig.Get() }).
					Role(ui.RoleDialog).
					Label(locales.PreviewVideoPlayerLabel).
					OverlayShortcut(0, ui.KeyEscape, ctrl.exitFullscreen).
					AutoFocus().
					OnPointerMove(func(_, _ float32) { ctrl.wake() }).
					OnKey(func(k ui.KeyEvent) bool { return ctrl.handleKey(k, true) }).
					OnClick(func() {
						if !ctrl.fullscreenSig.Peek() || ui.Untrack(ctrl.hasErrMemo.Get) {
							return
						}
						ctrl.togglePlay()
						refocusStage()
					})

				ui.Show(func() bool { return !ctrl.hasErrMemo.Get() }, func() {
					ui.Box().Key(key+"-chrome").Style(
						fullAbs,
						ui.LiveOpacity(func() float32 {
							a, _ := videoFlightChromeAlpha(ctrl.fsFlightAnim.Get(), ctrl.fullscreenSig.Get())
							return a
						}),
						ui.LivePose(func() s.Transform {
							_, y := videoFlightChromeAlpha(ctrl.fsFlightAnim.Get(), ctrl.fullscreenSig.Get())
							return s.Transform{Y: y}
						}),
					).PassThrough(true).
						IgnoreInput(func() bool { return !ctrl.fullscreenSig.Get() }).
						OnPointerMove(func(_, _ float32) { ctrl.wake() }).
						OnKey(func(k ui.KeyEvent) bool {
							if !ctrl.fullscreenSig.Peek() {
								return false
							}
							return ctrl.handleKey(k, true)
						}).Children(func() {
						buildVideoSpinner(key+"-spin", ctrl, readReduced)
						buildVideoBigPlay(key+"-bigplay", ctrl, readReduced, func() {
							ctrl.togglePlay()
							refocusStage()
						})
						buildVideoHud(key+"-hud", ctrl, readReduced)
						buildVideoControlBar(key+"-ctrl", ctrl, pal, readReduced, neverNarrow, neverNarrow, true)
					})
				})

				ui.Show(ctrl.hasErrMemo.Get, func() {
					ui.Box().Key(key+"-err-wrap").Style(
						fullAbs,
						ui.LiveOpacity(ctrl.fsBackdropAnim),
					).IgnoreInput(func() bool { return !ctrl.fullscreenSig.Get() }).Children(func() {
						buildVideoErrorPane(key+"-err", ctrl.errTextMemo.Get, ctrl.onRetry, ctrl.onOpenExt)
					})
				})
			})
		})
	})
}
