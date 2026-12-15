// slider.go 实现深色调参面板的宽圆角竖条把手滑块（含轨道默认值刻度标记）、等宽数值读数行与三段入场粒度切换器。
package streaming

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

type tuningSliderSpec struct {
	Key        string
	Label      string
	Min        float64
	Max        float64
	Step       float64
	DefaultVal float64
	ReadVal    func() float64
	FormatVal  func(float64) string
	OnChange   func(float64)
}

const (
	tuningLabelWidth float32 = 68
	tuningValueWidth float32 = 66
	tuningRowHeight  float32 = 24
	sliderTrackH     float32 = 18
	sliderTrackRad   float32 = 5
	sliderPadX       float32 = 3
	sliderThumbW     float32 = 4
	sliderThumbH     float32 = 20
	sliderThumbRad   float32 = 2
)

// buildTuningSliderRow 渲染明暗自适应调参滑块：左标签 + 柔雅宽圆角轨道（带默认值刻度与强调色细竖条把手）+ 右对齐等宽读数。
func buildTuningSliderRow(spec tuningSliderSpec) {
	r := theme.Reader()
	initVal := spec.DefaultVal
	if spec.ReadVal != nil {
		initVal = ui.Untrack(spec.ReadVal)
	}
	sig := ui.NewSignal(initVal)
	hovered := ui.NewSignal(false)
	syncing := false

	// 外部信号变更（如点重置按钮）时同步到滑块本地信号，避免自触发回环。
	if spec.ReadVal != nil {
		ui.Watch(spec.ReadVal, func(next, _ float64) {
			if math.Abs(next-sig.Peek()) < 1e-6 {
				return
			}
			syncing = true
			sig.Set(next)
			syncing = false
		})
	}

	ui.Row().Key("stream-row-"+spec.Key).Style(
		s.Width(s.Fill), s.Height(tuningRowHeight), s.Align(s.Center), s.Gap(10),
	).Children(func() {
		ui.Text(spec.Label).Style(
			s.Width(tuningLabelWidth), s.NoShrink(true), s.SingleLine(true),
			s.FontSize(12), s.FontWeight(theme.WeightRegular),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)

		slider := ui.SliderBase(sig, spec.Min, spec.Max, ui.SliderOptions{Step: spec.Step}).
			Key("stream-slider-"+spec.Key).
			Label(spec.Label).
			Style(
				s.Grow(1), s.MinWidth(80), s.Height(tuningRowHeight),
				s.Padding(0, sliderPadX),
				s.Cursor(theme.ControlCursor()),
			)
		theme.RepaintOn(slider, r)
		slider.OnHover(func(in bool) {
			hovered.Set(in)
			slider.Repaint()
		})
		ui.Watch(sig.Get, func(_, _ float64) { slider.Repaint() })

		slider.Draw(func(painter *ui.Painter, rect ui.Rect) {
			if rect.W <= 0 || rect.H <= 0 {
				return
			}
			cur := r.Peek()
			span := max(1e-6, spec.Max-spec.Min)
			curVal := clampFloat64(sig.Peek(), spec.Min, spec.Max)
			ratio := float32((curVal - spec.Min) / span)
			defRatio := float32((clampFloat64(spec.DefaultVal, spec.Min, spec.Max) - spec.Min) / span)
			isHover := hovered.Peek()

			trackY := rect.Y + (rect.H-sliderTrackH)*0.5
			trackRect := ui.Rect{X: rect.X, Y: trackY, W: rect.W, H: sliderTrackH}

			// 1. 极简无多余边框的柔雅底槽（浅色云灰，深色微亮玻璃）。
			trackBg := s.RGBA(15, 23, 42, 0.06).Mix(s.RGBA(255, 255, 255, 0.08), cur.DarkMix)
			if isHover {
				trackBg = s.RGBA(15, 23, 42, 0.09).Mix(s.RGBA(255, 255, 255, 0.12), cur.DarkMix)
			}
			painter.Fill(trackRect, trackBg, sliderTrackRad)

			// 2. 左侧填充条：严格对齐 SliderBase 的内边距内容区坐标，确保拖拽落点与竖条中心完全一致。
			innerW := max(float32(1), rect.W-sliderPadX*2)
			thumbCX := rect.X + sliderPadX + ratio*innerW
			fillW := max(float32(0), thumbCX-rect.X)
			if fillW > 1 {
				fillAlpha := theme.Lerp(0.18, 0.28, cur.DarkMix)
				if isHover {
					fillAlpha = theme.Lerp(0.25, 0.36, cur.DarkMix)
				}
				painter.Fill(ui.Rect{X: rect.X, Y: trackY, W: min(rect.W, fillW), H: sliderTrackH}, cur.Accent.Alpha(fillAlpha), sliderTrackRad)
			}

			// 3. 轨道内默认值刻度标记：帮助用户随时定位推荐基准值。
			defX := rect.X + sliderPadX + defRatio*innerW
			if math.Abs(float64(defX-thumbCX)) > float64(sliderThumbW+2) {
				tickRect := ui.Rect{X: defX - 0.75, Y: trackY + (sliderTrackH-8)*0.5, W: 1.5, H: 8}
				tickCol := s.RGBA(15, 23, 42, 0.20).Mix(s.RGBA(255, 255, 255, 0.30), cur.DarkMix)
				painter.Fill(tickRect, tickCol, 1)
			}

			// 4. 强调色圆润细竖条把手（配轻柔微影增加触控精度与立体感）。
			thumbRect := ui.Rect{
				X: thumbCX - sliderThumbW*0.5,
				Y: rect.Y + (rect.H-sliderThumbH)*0.5,
				W: sliderThumbW,
				H: sliderThumbH,
			}
			painter.Shadow(thumbRect, sliderThumbRad, 0, 1, 3, 0, s.RGBA(15, 23, 42, theme.Lerp(0.18, 0.42, cur.DarkMix)))
			thumbCol := cur.Accent
			if isHover {
				thumbCol = cur.Accent.Mix(s.RGB(255, 255, 255), 0.14)
			}
			painter.Fill(thumbRect, thumbCol, sliderThumbRad)
		})

		slider.OnChange(func() {
			if syncing {
				return
			}
			v := snapValue(sig.Peek(), spec.Min, spec.Max, spec.Step)
			if math.Abs(v-sig.Peek()) > 1e-6 {
				syncing = true
				sig.Set(v)
				syncing = false
			}
			if spec.OnChange != nil {
				spec.OnChange(v)
			}
		})

		valText := func() string {
			v := sig.Get()
			if spec.FormatVal != nil {
				return spec.FormatVal(v)
			}
			return ""
		}
		ui.Row().Style(s.Width(tuningValueWidth), s.NoShrink(true), s.Justify(s.End), s.Align(s.Center)).Children(func() {
			ui.Text(valText).Style(
				s.Font("monospace"), s.FontSize(11.5), s.FontWeight(theme.WeightMedium),
				s.SingleLine(true), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
		})
	})
}

type tuningSegmentItem struct {
	Key   string
	Label string
}

// buildTuningSegmentRow 渲染明暗自适应三段切换行（如 Unit: Letter / Word / Phrase），横向拉通与右侧数值边缘齐平。
func buildTuningSegmentRow(key, label string, items []tuningSegmentItem, activeIdx func() int, onSelect func(int)) {
	r := theme.Reader()
	ui.Row().Key("stream-seg-row-"+key).Style(
		s.Width(s.Fill), s.Height(tuningRowHeight+2), s.Align(s.Center), s.Gap(10),
	).Children(func() {
		ui.Text(label).Style(
			s.Width(tuningLabelWidth), s.NoShrink(true), s.SingleLine(true),
			s.FontSize(12), s.FontWeight(theme.WeightRegular),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		ui.Row().Key("stream-seg-track-"+key).Role(ui.RoleRadioGroup).Label(label).Style(
			s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(2), s.Gap(2), s.Radius(7),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGBA(15, 23, 42, 0.05).Mix(s.RGBA(255, 255, 255, 0.07), cur.DarkMix)
				return s.Background(bg)
			}),
		).Children(func() {
			for i, it := range items {
				idx, item := i, it
				isAct := func() bool { return activeIdx != nil && activeIdx() == idx }
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:          "stream-seg-" + key + "-" + item.Key,
					Label:        func() string { return item.Label },
					Tone:         primitive.ToneBare,
					CustomRadius: 5,
					Height:       22,
					Align:        s.Center,
					Justify:      s.Center,
					Role:         ui.RoleRadio,
					Selected:     isAct,
					ExtraStyle: []s.Attr{
						s.Grow(1), s.Basis(0), s.MinWidth(0),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							if isAct() {
								activeBg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.16), cur.DarkMix)
								return s.Of(s.Background(activeBg), theme.PillShadowAttr(cur.DarkMix))
							}
							hoverBg := s.RGBA(15, 23, 42, 0.04).Mix(s.RGBA(255, 255, 255, 0.07), cur.DarkMix)
							return s.Of(
								s.Background(s.RGBA(0, 0, 0, 0)),
								s.Hover(s.Background(hoverBg)),
							)
						}),
					},
					OnClick: func() {
						if onSelect != nil {
							onSelect(idx)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(item.Label).Style(
							s.FontSize(11.5), s.SingleLine(true),
							s.Dynamic(func() s.Attr {
								cur := r.Get()
								if isAct() {
									return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Ink))
								}
								return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
							}),
						)
					},
				})
			}
		})
	})
}

func clampFloat64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func snapValue(v, lo, hi, step float64) float64 {
	v = clampFloat64(v, lo, hi)
	if step <= 0 {
		return v
	}
	n := math.Round((v - lo) / step)
	res := lo + n*step
	// 消除浮点步长（如 0.5）带来的微小尾差。
	res = math.Round(res*1000) / 1000
	return clampFloat64(res, lo, hi)
}
