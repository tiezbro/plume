// tuning_slider.go 提供明暗自适应的宽圆角竖条把手调参滑块行（TuningSliderRow）与同风格分段选择器行（TuningSegmentRow），
// 复用于「设置 › 流式对话」与「设置 › 交互动效」的实时控制台，具备像素级连续视觉跟手与默认值刻度定位。
package form

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

const (
	tuningDefaultLabelW float32 = 72
	tuningDefaultValueW float32 = 66
	tuningRowHeight     float32 = 26
	tuningTrackH        float32 = 18
	tuningTrackRad      float32 = 5
	tuningPadX          float32 = 3
	tuningThumbW        float32 = 4
	tuningThumbH        float32 = 20
	tuningThumbRad      float32 = 2
)

// TuningSliderSpec 描述单个实时调参滑块行的标签、范围、默认值刻度、格式化与预览/提交回调。
type TuningSliderSpec struct {
	Key          string
	RowKey       string
	SliderKey    string
	Label        string
	LabelWidth   float32
	ValueWidth   float32
	Min          float64
	Max          float64
	Step         float64
	DefaultValue float64
	Disabled     bool
	// ReadVal 用于外部响应式值同步（如恢复默认、切预设或跨窗口同步）。
	ReadVal   func() float64
	ResetGen  ui.Reader[uint64]
	FormatVal func(float64) string
	// OnPreview 在拖拽或按键产生新量化值时触发，仅刷新轻量预览草稿。
	OnPreview func(float64)
	// OnCommit 在一次有效编辑结束时触发，最多 1 次，用于正式落盘与跨窗口通知。
	OnCommit func(float64)
	OnAttach func(*SliderInteraction)
}

// TuningSegmentItem 描述调参面板内分段切换器的单个选项。
type TuningSegmentItem struct {
	Key   string
	Label string
}

// TuningSegmentSpec 描述调参面板内左标签 + 右胶囊分段选择器的整行配置。
type TuningSegmentSpec struct {
	Key        string
	RowKey     string
	ItemPrefix string
	Label      string
	LabelWidth float32
	Items      []TuningSegmentItem
	ReadIndex  func() int
	OnSelect   func(int)
}

// TuningSliderRow 渲染左标签 + 柔雅宽圆角轨道（带连续视觉把手与默认值刻度）+ 右对齐等宽读数的丝滑调参行。
func TuningSliderRow(spec TuningSliderSpec) *SliderInteraction {
	r := theme.Reader()
	labelW := spec.LabelWidth
	if labelW <= 0 {
		labelW = tuningDefaultLabelW
	}
	valueW := spec.ValueWidth
	if valueW <= 0 {
		valueW = tuningDefaultValueW
	}
	rowKey := spec.RowKey
	if rowKey == "" {
		rowKey = "tuning-row-" + spec.Key
	}
	sliderKey := spec.SliderKey
	if sliderKey == "" {
		sliderKey = "tuning-slider-" + spec.Key
	}

	minVal, maxVal := spec.Min, spec.Max
	if math.IsNaN(minVal) || math.IsInf(minVal, 0) || math.IsNaN(maxVal) || math.IsInf(maxVal, 0) || maxVal <= minVal {
		minVal, maxVal = 0, 1
	}
	initVal := spec.DefaultValue
	if spec.ReadVal != nil {
		initVal = ui.Untrack(spec.ReadVal)
	}
	initVal = QuantizeSliderValue(initVal, minVal, maxVal, spec.Step)

	sig := ui.NewSignal(initVal)
	hovered := ui.NewSignal(false)
	var ctrl *SliderInteraction

	if spec.ReadVal != nil {
		ui.Watch(spec.ReadVal, func(next, _ float64) {
			if ctrl != nil && ctrl.Dragging() {
				return
			}
			q := QuantizeSliderValue(next, minVal, maxVal, spec.Step)
			if math.Abs(q-sig.Peek()) <= sliderValueEpsilon {
				return
			}
			sig.Set(q)
		})
	}

	ui.Row().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(tuningRowHeight), s.Align(s.Center), s.Gap(10),
	).Children(func() {
		ui.Text(spec.Label).Style(
			s.Width(labelW), s.NoShrink(true), s.SingleLine(true), s.Ellipsis("…"),
			s.FontSize(12), s.FontWeight(theme.WeightRegular),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)

		var opts []ui.SliderOptions
		if spec.Step > 0 {
			opts = append(opts, ui.SliderOptions{Step: spec.Step})
		}
		sliderAttrs := []s.Attr{
			s.Grow(1), s.MinWidth(80), s.Height(tuningRowHeight),
			s.Padding(0, tuningPadX),
		}
		if spec.Disabled {
			sliderAttrs = append(sliderAttrs, s.Opacity(0.45))
		} else {
			sliderAttrs = append(sliderAttrs, s.Cursor(theme.ControlCursor()))
		}
		slider := ui.SliderBase(sig, minVal, maxVal, opts...).
			Key(sliderKey).
			Label(spec.Label).
			Disabled(spec.Disabled).
			Style(sliderAttrs...)

		ctrl = AttachSliderInteraction(slider, SliderInteractionConfig{
			Value:        sig,
			Min:          minVal,
			Max:          maxVal,
			Step:         spec.Step,
			InsetLeft:    tuningPadX,
			InsetRight:   tuningPadX,
			Disabled:     spec.Disabled,
			CancelPolicy: SliderCancelCommit,
			ResetGen:     spec.ResetGen,
			OnPreview:    spec.OnPreview,
			OnCommit:     spec.OnCommit,
		})
		if spec.OnAttach != nil {
			spec.OnAttach(ctrl)
		}

		theme.RepaintOn(slider, r)
		slider.OnHover(func(in bool) {
			hovered.Set(in)
			slider.Repaint()
		})

		defRatio := valueToRatio(QuantizeSliderValue(spec.DefaultValue, minVal, maxVal, spec.Step), minVal, maxVal)

		slider.Draw(func(painter *ui.Painter, rect ui.Rect) {
			if rect.W <= 0 || rect.H <= 0 {
				return
			}
			cur := r.Peek()
			ratio := ctrl.VisualRatio()
			rtl := ctrl.IsRTL()
			isHover := hovered.Peek() || ctrl.Dragging()

			trackY := rect.Y + (rect.H-tuningTrackH)*0.5
			trackRect := ui.Rect{X: rect.X, Y: trackY, W: rect.W, H: tuningTrackH}

			// 1. 极简无多余边框的柔雅底槽（浅色云灰，深色微亮玻璃）。
			trackBg := s.RGBA(15, 23, 42, 0.06).Mix(s.RGBA(255, 255, 255, 0.08), cur.DarkMix)
			if isHover {
				trackBg = s.RGBA(15, 23, 42, 0.09).Mix(s.RGBA(255, 255, 255, 0.12), cur.DarkMix)
			}
			painter.Fill(trackRect, trackBg, tuningTrackRad)

			// 2. 连续跟手填充条：严格对齐 SliderBase 的内边距内容区坐标。
			innerW := max(float32(1), rect.W-tuningPadX*2)
			drawRatio := ratio
			drawDefRatio := defRatio
			if rtl {
				drawRatio = 1 - ratio
				drawDefRatio = 1 - defRatio
			}
			thumbCX := rect.X + tuningPadX + drawRatio*innerW
			fillAlpha := theme.Lerp(0.18, 0.28, cur.DarkMix)
			if isHover {
				fillAlpha = theme.Lerp(0.25, 0.36, cur.DarkMix)
			}
			if rtl {
				fillW := max(float32(0), rect.X+rect.W-thumbCX)
				if fillW > 1 {
					painter.Fill(ui.Rect{X: thumbCX, Y: trackY, W: min(rect.W, fillW), H: tuningTrackH}, cur.Accent.Alpha(fillAlpha), tuningTrackRad)
				}
			} else {
				fillW := max(float32(0), thumbCX-rect.X)
				if fillW > 1 {
					painter.Fill(ui.Rect{X: rect.X, Y: trackY, W: min(rect.W, fillW), H: tuningTrackH}, cur.Accent.Alpha(fillAlpha), tuningTrackRad)
				}
			}

			// 3. 轨道内默认值刻度标记，方便定位推荐基准值。
			defX := rect.X + tuningPadX + drawDefRatio*innerW
			if math.Abs(float64(defX-thumbCX)) > float64(tuningThumbW+2) {
				tickRect := ui.Rect{X: defX - 0.75, Y: trackY + (tuningTrackH-8)*0.5, W: 1.5, H: 8}
				tickCol := s.RGBA(15, 23, 42, 0.20).Mix(s.RGBA(255, 255, 255, 0.30), cur.DarkMix)
				painter.Fill(tickRect, tickCol, 1)
			}

			// 4. 强调色圆润细竖条把手（拖动或悬停时微提亮增强触控反馈）。
			thumbRect := ui.Rect{
				X: thumbCX - tuningThumbW*0.5,
				Y: rect.Y + (rect.H-tuningThumbH)*0.5,
				W: tuningThumbW,
				H: tuningThumbH,
			}
			painter.Shadow(thumbRect, tuningThumbRad, 0, 1, 3, 0, s.RGBA(15, 23, 42, theme.Lerp(0.18, 0.42, cur.DarkMix)))
			thumbCol := cur.Accent
			if isHover {
				thumbCol = cur.Accent.Mix(s.RGB(255, 255, 255), 0.14)
			}
			painter.Fill(thumbRect, thumbCol, tuningThumbRad)
		})

		valText := func() string {
			v := sig.Get()
			if spec.FormatVal != nil {
				return spec.FormatVal(v)
			}
			return fmt.Sprintf("%.2g", v)
		}
		ui.Text(valText).Style(
			s.Width(valueW), s.NoShrink(true), s.SingleLine(true), s.TextAlign(s.End),
			s.FontSize(12), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
	})

	return ctrl
}

// TuningSegmentRow 渲染调参面板内左标签 + 右胶囊分段选择器的统一交互行。
func TuningSegmentRow(spec TuningSegmentSpec) {
	r := theme.Reader()
	labelW := spec.LabelWidth
	if labelW <= 0 {
		labelW = tuningDefaultLabelW
	}
	rowKey := spec.RowKey
	if rowKey == "" {
		rowKey = "tuning-row-" + spec.Key
	}
	itemPrefix := spec.ItemPrefix
	if itemPrefix == "" {
		itemPrefix = "tuning-seg-" + spec.Key + "-"
	}

	ui.Row().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(10),
	).Children(func() {
		ui.Text(spec.Label).Style(
			s.Width(labelW), s.NoShrink(true), s.SingleLine(true), s.Ellipsis("…"),
			s.FontSize(12), s.FontWeight(theme.WeightRegular),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)

		ui.Row().Key(rowKey+"-seg").Role(ui.RoleRadioGroup).Label(spec.Label).Style(
			s.Grow(1), s.Height(26), s.Padding(2), s.Gap(2), s.Radius(7),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGBA(15, 23, 42, 0.055).Mix(s.RGBA(255, 255, 255, 0.07), cur.DarkMix)
				return s.Background(bg)
			}),
		).Children(func() {
			for i, item := range spec.Items {
				idx := i
				it := item
				isSel := func() bool { return spec.ReadIndex != nil && spec.ReadIndex() == idx }
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:          itemPrefix + it.Key,
					Label:        func() string { return it.Label },
					Tone:         primitive.ToneBare,
					CustomRadius: 5,
					Height:       22,
					Align:        s.Center,
					Justify:      s.Center,
					Role:         ui.RoleRadio,
					Selected:     isSel,
					ExtraStyle: []s.Attr{
						s.Grow(1), s.Basis(0), s.MinWidth(0),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							if isSel() {
								activeBg := s.RGB(255, 255, 255).Mix(s.RGBA(255, 255, 255, 0.16), cur.DarkMix)
								return s.Of(s.Background(activeBg), theme.PillShadowAttr(cur.DarkMix))
							}
							hoverBg := s.RGBA(15, 23, 42, 0.04).Mix(s.RGBA(255, 255, 255, 0.06), cur.DarkMix)
							return s.Of(
								s.Background(s.RGBA(0, 0, 0, 0)),
								s.Hover(s.Background(hoverBg)),
							)
						}),
					},
					OnClick: func() {
						if spec.OnSelect != nil {
							spec.OnSelect(idx)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(it.Label).Style(
							s.FontSize(11.5), s.SingleLine(true),
							s.Dynamic(func() s.Attr {
								cur := r.Get()
								if isSel() {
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
