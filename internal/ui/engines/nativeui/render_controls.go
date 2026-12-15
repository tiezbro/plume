// render_controls.go 实现 Slider（基于 MyGo 1.0 原生 ui.SliderBase 信号驱动）与 Button（send 回发 + 响应式已发送锁定与改值自动解锁）。
package nativeui

import (
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// renderSlider 基于 MyGo 1.0 原生 ui.SliderBase 实现步进连续滑杆，自动支持指针点击拖拽、键盘方向键步进与跨窗格同步。
func (r *renderCtx) renderSlider(n *ResolvedNode) {
	controlCursor := theme.ControlCursor()

	pal := r.reader()
	name := propString(n.Props, "name", "id")
	lbl := propString(n.Props, "label", "title")
	unit := propString(n.Props, "unit")
	minV := propFloat(n.Props, 0, "min")
	maxV := propFloat(n.Props, 100, "max")
	if maxV <= minV {
		maxV = minV + 100
	}
	step := propFloat(n.Props, 1, "step")
	if step <= 0 {
		step = 1
	}
	def := propFloat(n.Props, minV, "default", "value")
	cur := clampStep(toFloat(r.state.EnsureDefault(name, def)), minV, maxV, step)
	disabled := !r.interactive || propBool(n.Props, "disabled")
	key := r.nextKey("slider")

	valSig := ui.NewSignal(cur)
	if name != "" {
		ui.Watch(func() float64 {
			_ = r.state.Rev()
			return clampStep(toFloat(r.state.Values[name]), minV, maxV, step)
		}, func(next, _ float64) {
			valSig.Set(next)
		})
	}

	ui.Column().Key(key+"-wrap").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			if lbl != "" {
				ui.Text(lbl).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })))
			}
			ui.Text(func() string { return formatAny(valSig.Get()) + unit }).Style(
				s.FontSize(theme.FontSmall), s.FontFeatures("tnum"), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
		})

		trackAttrs := []s.Attr{s.Width(s.Fill), s.Height(24), s.Padding(0, theme.Space8)}
		if disabled {
			trackAttrs = append(trackAttrs, s.Opacity(0.45))
		} else {
			trackAttrs = append(trackAttrs, s.Cursor(controlCursor))
		}

		track := ui.SliderBase(valSig, minV, maxV, ui.SliderOptions{Step: step}).
			Key(key + "-track").Style(trackAttrs...).Label(lbl).Disabled(disabled)
		ctrl := form.AttachSliderInteraction(track, form.SliderInteractionConfig{
			Value:      valSig,
			Min:        minV,
			Max:        maxV,
			Step:       step,
			InsetLeft:  theme.Space8,
			InsetRight: theme.Space8,
			Disabled:   disabled,
			OnPreview: func(v float64) {
				next := clampStep(v, minV, maxV, step)
				r.state.SetValue(name, next)
			},
			OnCommit: func(v float64) {
				next := clampStep(v, minV, maxV, step)
				r.state.SetValue(name, next)
				r.persist()
			},
		})
		theme.RepaintOn(track, pal)
		track.Draw(func(painter *ui.Painter, rect ui.Rect) {
			curPal := pal.Peek()
			ratio := ctrl.VisualRatio()
			rtl := ctrl.IsRTL()
			tx, tw, cy := rect.X+theme.Space8, max(float32(1), rect.W-theme.Space16), rect.Y+rect.H/2
			painter.Fill(ui.Rect{X: tx, Y: cy - 2, W: tw, H: 4}, curPal.Line, 2)
			if rtl {
				fillW := tw * ratio
				painter.Fill(ui.Rect{X: tx + tw - fillW, Y: cy - 2, W: fillW, H: 4}, curPal.Accent, 2)
				cx := tx + tw*(1-ratio)
				form.DrawWhiteKnob(painter, ui.Rect{X: cx - 7, Y: cy - 7, W: 14, H: 14}, 7, curPal.DarkMix)
				return
			}
			painter.Fill(ui.Rect{X: tx, Y: cy - 2, W: tw * ratio, H: 4}, curPal.Accent, 2)
			cx := tx + tw*ratio
			form.DrawWhiteKnob(painter, ui.Rect{X: cx - 7, Y: cy - 7, W: 14, H: 14}, 7, curPal.DarkMix)
		})
	})
}

func clampStep(val, minV, maxV, step float64) float64 {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		val = minV
	}
	val = max(minV, min(maxV, val))
	if step > 0 && !math.IsNaN(step) && !math.IsInf(step, 0) {
		val = math.Round((minV+math.Round((val-minV)/step)*step)*1e6) / 1e6
		val = max(minV, min(maxV, val))
	}
	return val
}

func (r *renderCtx) renderButton(n *ResolvedNode) {
	lbl := propString(n.Props, "label", "text")
	if lbl == "" {
		lbl = n.Text
	}
	if lbl == "" {
		lbl = r.labels.Send
	}
	sendTpl := propString(n.Props, "send")
	primary := propBool(n.Props, "primary")
	nodeDisabled := propBool(n.Props, "disabled")
	key := r.nextKey("btn")
	btnID := propString(n.Props, "id", "name")
	if btnID == "" {
		btnID = fmt.Sprintf("%s:%s", lbl, sendTpl)
		if n.Path != "" {
			btnID += "@" + n.Path
		}
	} else if n.EachPath != "" {
		btnID += "@" + n.EachPath
	}

	sentMemo := ui.NewMemo(func() bool {
		_ = r.state.Rev()
		return r.state.IsButtonSent(btnID)
	})

	ui.DynamicOn(sentMemo.Get, func(sent bool) {
		disabled := !r.interactive || nodeDisabled || sent || strings.TrimSpace(sendTpl) == ""
		tone := action.ToneOutline
		if primary {
			tone = action.TonePrimary
		}
		if sent {
			tone = action.ToneSoft
		}
		btnLabel := lbl
		var ic *ui.SVG
		if sent {
			btnLabel = r.labels.Sent
			ic = icons.Check
		}
		action.Button(action.ButtonSpec{
			Key:      key,
			Label:    func() string { return btnLabel },
			Icon:     ic,
			Tone:     tone,
			Size:     action.SizeMD,
			Disabled: func() bool { return disabled },
			OnClick: func() {
				if disabled || r.opts.OnSend == nil {
					return
				}
				evalScope := make(map[string]any, len(n.DataScope)+len(r.state.Values)+len(n.LocalScope))
				for k, v := range n.DataScope {
					evalScope[k] = v
				}
				for k, v := range r.state.Values {
					evalScope[k] = v
				}
				for k, v := range n.LocalScope {
					evalScope[k] = v
				}
				disp, model := buildSendPayloadWithScope(sendTpl, lbl, evalScope, r.state.Values)
				if disp == "" {
					return
				}
				if !r.opts.OnSend(disp, model) {
					return
				}
				r.state.MarkButtonSent(btnID)
				r.persist()
			},
		})
	})
}
