// preview_overlays.go 实现交互动效预览工作台内部的局部锚定菜单与居中确认卡片层：
// 复用生产 theme.DialogMotionTrack（直连局部 Profile.Menu 与 Profile.Dialog），
// 完整限制在工作台圆角裁切范围之内，不抢占外层设置弹窗的全局模态锁。
package motion

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildPreviewLocalMenuLayer(m locales.Messages, st *State, r ui.Reader[theme.Palette]) {
	track := &theme.DialogMotionTrack{}
	mounted, animating := bindLocalPreviewTrack(track, st.previewMenuOpenSig.Get, st.previewProfSig, false)

	ui.Show(mounted.Get, func() {
		ui.Box().Key("motion-preview-menu-backdrop").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		).OnPress(func(down bool) {
			if down {
				st.previewMenuOpenSig.Set(false)
			}
		})

		menu := ui.Column().Key("motion-preview-local-menu").Style(
			s.Position(s.Absolute), s.Top(38), s.Right(12), s.Width(156),
			s.Padding(4), s.Gap(2), s.Radius(9), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGB(255, 255, 255).Mix(cur.Float, cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.10).Mix(cur.LineFloat, cur.DarkMix)
				return s.Of(s.Background(bg), s.BorderColor(bd), theme.PopoverShadowAttr(cur.DarkMix))
			}),
		)
		ui.Effect(func() {
			if animating.Get() || !st.previewMenuOpenSig.Get() {
				menu.Effect(theme.DialogScaleFadeEffectAt(track, 1, 0, ui.Point{X: 20, Y: 20}))
			} else {
				menu.Effect(nil)
			}
		})
		menu.Children(func() {
			buildPreviewMenuItem("motion-preview-menu-pin", m.SettingsMotionPreviewMenuPin(), func() {
				st.previewPinnedSig.Set(!st.previewPinnedSig.Peek())
				st.previewMenuOpenSig.Set(false)
			})
			buildPreviewMenuItem("motion-preview-menu-confirm", m.SettingsMotionPreviewMenuConfirm(), func() {
				st.previewMenuOpenSig.Set(false)
				st.previewConfirmOpenSig.Set(true)
			})
		})
	})
}

func buildPreviewMenuItem(key, label string, onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      func() string { return label },
		Tone:       primitive.ToneGhost,
		Radius:     primitive.RadiusSM,
		Height:     28,
		FillWidth:  true,
		Padding:    s.Padding(0, 8),
		Align:      s.Center,
		Justify:    s.Start,
		PressScale: motion.InteractiveRowPressScale,
		OnClick:    onClick,
		Children: func(ist primitive.InteractiveState) {
			ui.Text(label).Style(s.FontSize(12), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(ist.Fg))
		},
	})
}

func buildPreviewLocalConfirmLayer(m locales.Messages, st *State, r ui.Reader[theme.Palette]) {
	track := &theme.DialogMotionTrack{}
	mounted, animating := bindLocalPreviewTrack(track, st.previewConfirmOpenSig.Get, st.previewProfSig, true)

	ui.Show(mounted.Get, func() {
		// 使用 ui.Column 作为绝对铺满遮罩宿主，确保 card 作为子节点在微型工作台内部严格水平垂直居中，不被底边裁切。
		backdrop := ui.Column().Key("motion-preview-confirm-backdrop").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center), s.Padding(12),
		)
		backdrop.Draw(func(p *ui.Painter, rect ui.Rect) {
			prog, moving, _ := track.Sample(p.Now())
			if moving {
				p.RepaintNext()
			}
			if prog <= 0.001 {
				return
			}
			cur := r.Peek()
			alpha := theme.Lerp(0.22, 0.48, cur.DarkMix) * prog
			p.Fill(rect, s.RGBA(15, 23, 42, alpha), 0)
		})
		backdrop.OnPress(func(down bool) {
			if down {
				st.previewConfirmOpenSig.Set(false)
			}
		})

		backdrop.Children(func() {
			card := ui.Column().Key("motion-preview-confirm-card").Style(
				s.Width(282), s.MaxWidth(s.Fill), s.Padding(14, 16), s.Gap(8),
				s.Radius(11), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					bg := s.RGB(255, 255, 255).Mix(cur.Float, cur.DarkMix)
					bd := s.RGBA(15, 23, 42, 0.10).Mix(cur.LineFloat, cur.DarkMix)
					return s.Of(s.Background(bg), s.BorderColor(bd), theme.DialogShadowAttr(cur.DarkMix))
				}),
			)
			card.OnPress(func(bool) {})
			ui.Effect(func() {
				if animating.Get() || !st.previewConfirmOpenSig.Get() {
					card.Effect(theme.DialogScaleFadeEffect(track, ui.Point{X: 24, Y: 24}))
				} else {
					card.Effect(nil)
				}
			})
			card.Children(func() {
				ui.Text(m.SettingsMotionPreviewConfirmTitle()).Style(
					s.FontSize(13), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				ui.Text(m.SettingsMotionPreviewConfirmDesc()).Style(
					s.FontSize(11.5), s.LineHeight(1.45),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Margin(2, 0, 0, 0)).Children(func() {
					action.Button(action.ButtonSpec{
						Key:   "motion-preview-confirm-done",
						Label: func() string { return m.SettingsMotionPreviewConfirmDone() },
						Tone:  action.TonePrimary,
						Size:  action.SizeSM,
						OnClick: func() {
							st.previewConfirmOpenSig.Set(false)
						},
					})
				})
			})
		})
	})
}

func bindLocalPreviewTrack(
	track *theme.DialogMotionTrack,
	open func() bool,
	profSig ui.Reader[motion.Profile],
	isDialog bool,
) (mounted ui.Reader[bool], animating ui.Reader[bool]) {
	c := ui.Current()
	syncWithProf := func(now time.Time, isOpen bool, prof motion.Profile) (float32, bool, time.Duration) {
		surf := prof.Menu
		if isDialog {
			surf = prof.Dialog
		}
		instant := prof.IsInstant() || surf.Enter <= 0
		return track.SyncWithSurface(now, isOpen, instant, surf.Enter, surf.Exit, surf.StartScale)
	}
	initOpen := ui.Untrack(open)
	prog, moving, rem := syncWithProf(c.Now(), initOpen, profSig.Peek())
	mountedSig := ui.NewSignal(initOpen || moving || prog > 0.001)
	animatingSig := ui.NewSignal(moving || (initOpen && prog < 0.999))
	curOpen := initOpen
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	var schedule func(time.Duration)
	schedule = func(d time.Duration) {
		stop()
		if d <= 0 {
			d = 16 * time.Millisecond
		}
		cancel = c.After(d, func() {
			cancel = nil
			pNow, still, nextRem, pending := track.Status(c.Now())
			if pending {
				pNow, still, nextRem = track.Sample(c.Now())
			}
			if still {
				schedule(nextRem)
				return
			}
			animatingSig.Set(curOpen && pNow < 0.999)
			if !curOpen && pNow <= 0.001 {
				mountedSig.Set(false)
			}
		})
	}
	if moving {
		schedule(rem)
	}
	first := true
	ui.Watch(open, func(nextOpen, _ bool) {
		if first {
			first = false
			return
		}
		curOpen = nextOpen
		stop()
		pNow, isMoving, nextRem := syncWithProf(c.Now(), nextOpen, profSig.Peek())
		if !nextOpen && !isMoving && pNow <= 0.001 {
			mountedSig.Set(false)
			animatingSig.Set(false)
			return
		}
		mountedSig.Set(true)
		animatingSig.Set(isMoving || pNow < 0.999)
		if isMoving {
			schedule(nextRem)
		}
	})
	return mountedSig, animatingSig
}
