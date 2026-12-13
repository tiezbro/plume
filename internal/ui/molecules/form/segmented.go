// segmented.go 提供液态双沿差速分段选择器（Segmented），用于 2~5 个互斥选项的即时切换。
package form

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// SegmentedOption 描述分段选择器中的单个选项（支持纯文字、图标+文字或纯图标紧凑模式）。
type SegmentedOption struct {
	Label    func() string // 选项文案读取器（nil 视为空串）
	Tooltip  func() string // 可选悬停提示读取器（nil 且 IconOnly 时回退 Label）
	Icon     *ui.SVG
	IconSize float32
	IconOnly bool
}

// Segmented 渲染无外描边、2px 同心内衬的纯文字分段选择器（compact=true 为 24px 紧凑档，false 为 30px 常规档）。
func Segmented(key string, selected *ui.Signal[int], labels []string, compact bool, onChange ...func(int)) ui.Element {
	opts := make([]SegmentedOption, len(labels))
	for i, l := range labels {
		lbl := l
		opts[i] = SegmentedOption{Label: func() string { return lbl }}
	}
	return SegmentedOptions(key, selected, opts, compact, onChange...)
}

// SegmentedOptions 基于 MyGo 1.0 原生 ui.SegmentedBase 渲染支持图标与文字选项的分段选择器：
// 自带单选组无障碍（RoleRadioGroup/RoleRadio）、方向键/Home/End 键盘导航与 NewSelector 精准响应；
// 液态指示块通过 motion.EdgeTrack 在 Draw 阶段基于无 Pose 布局相对坐标按 painter.Now() 推进，免疫离屏 Effect/Cache 与外层缩放偏移。
func SegmentedOptions(key string, selected *ui.Signal[int], opts []SegmentedOption, compact bool, onChange ...func(int)) ui.Element {
	controlCursor := theme.ControlCursor()

	n := len(opts)
	if n == 0 {
		return ui.Element{}
	}
	if selected == nil {
		selected = ui.NewSignal(-1)
	}
	pal := theme.Reader()
	isReducedFn := theme.ReducedOf(pal)

	trackH := theme.HeightDefault
	cellH := theme.HeightCompact
	padX := theme.Space12
	fontSize := theme.FontSmall
	defaultIconSize := float32(13.5)
	if compact {
		trackH = theme.HeightSM
		cellH = 20
		padX = theme.Space8
		fontSize = theme.FontLabel
		defaultIconSize = 12.5
	}
	outerRadius := func(cur theme.Palette) float32 {
		if compact {
			return primitive.ResolveRadius(cur, primitive.RadiusSM)
		}
		return primitive.ResolveRadius(cur, primitive.RadiusBtn)
	}
	railRadius := func(cur theme.Palette) float32 {
		return max(float32(0), outerRadius(cur)-2)
	}

	parts := ui.SegmentedBase(selected)
	edge := &motion.EdgeTrack{}
	track := parts.Group.Key(key).Style(
		s.Height(trackH), s.Padding(2), s.Gap(2),
		s.Align(s.Center), s.NoShrink(true),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(outerRadius(cur)), s.Background(cur.Ink.Alpha(0.06)))
		}),
	)
	if len(onChange) > 0 {
		track.OnChange(func() {
			idx := selected.Peek()
			for _, cb := range onChange {
				if cb != nil {
					cb(idx)
				}
			}
		})
	}

	segs := make([]ui.Element, n)
	track.Children(func() {
		for i, opt := range opts {
			idx := i
			cellPadX := padX
			if opt.IconOnly && opt.Icon != nil {
				cellPadX = 6
			}
			seg := parts.Segment().Key(fmt.Sprintf("%s-opt-%d", key, idx)).Group().Style(
				s.Height(cellH), s.Padding(0, cellPadX),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(controlCursor),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(railRadius(cur)),
						s.TextColor(cur.Icon),
						s.Hover(s.TextColor(cur.Ink)),
						s.Checked(s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			)
			primitive.ApplyFocusRing(seg, primitive.FocusRingSpec{})
			if opt.Label != nil {
				seg.Label(opt.Label)
			} else {
				seg.Label("")
			}
			if opt.Tooltip != nil {
				seg.Tooltip(opt.Tooltip)
			} else if opt.IconOnly && opt.Label != nil {
				seg.Tooltip(opt.Label)
			}
			icSize := opt.IconSize
			if icSize <= 0 {
				icSize = defaultIconSize
			}
			renderLabel := func() {
				if opt.Label != nil {
					ui.Text(opt.Label).Style(s.FontSize(fontSize), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
					return
				}
				ui.Text("").Style(s.FontSize(fontSize), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
			}
			seg.Children(func() {
				icoKey := fmt.Sprintf("%s-opt-%d-ico", key, idx)
				switch {
				case opt.Icon != nil && opt.IconOnly:
					action.AnimatedIconGroup(icoKey, opt.Icon, icSize, s.Color{})
				case opt.Icon != nil:
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						action.AnimatedIconGroup(icoKey, opt.Icon, icSize, s.Color{})
						renderLabel()
					})
				default:
					renderLabel()
				}
			})
			segs[idx] = seg
		}
	})

	trackSize := track.Size()
	ui.Effect(func() {
		_ = selected.Get()
		_ = trackSize.Get()
		track.Repaint()
	})

	track.Draw(func(painter *ui.Painter, tr ui.Rect) {
		cur := selected.Peek()
		if cur < 0 || cur >= n {
			*edge = motion.EdgeTrack{}
			return
		}
		origin := track.LayoutBounds()
		target := segs[cur].LayoutBounds()
		if target.W <= 0 || origin.W <= 0 || tr.W <= 0 {
			return
		}
		left := target.X - origin.X
		right := left + target.W
		now := painter.Now()
		edge.Sync(now, cur, left, right, ui.Untrack(isReducedFn), true)
		l, r, scaleY, moving := edge.Sample(now)
		if moving {
			painter.RepaintNext()
		}
		if r-l < 2 {
			return
		}
		h := (tr.H - 4) * scaleY
		kr := ui.Rect{X: tr.X + l, Y: tr.Y + (tr.H-h)/2, W: r - l, H: h}
		curPal := pal.Peek()
		d := curPal.DarkMix
		railR := railRadius(curPal)
		if shadowAlpha := 0.14 * (1 - d); shadowAlpha > 0.005 {
			painter.Shadow(kr, railR, 0, 1, 2.5, 0, s.RGBA(0, 0, 0, shadowAlpha))
		}
		painter.Fill(kr, curPal.Shell.MixOklab(curPal.Elevated, d), railR)
		if strokeAlpha := 0.06 * (1 - d); strokeAlpha > 0.005 {
			painter.Border(kr, curPal.Ink.Alpha(strokeAlpha), 0.5, railR)
		}
	})
	theme.RepaintOn(track, pal)
	return track
}
