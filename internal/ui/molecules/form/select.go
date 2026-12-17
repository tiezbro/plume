// select.go 提供扁平克制的标准下拉选择触发器（Select），组合 primitive.ClickableBox、primitive.Text
// 与全站统一 DropdownChevron（0°↔180° 对称旋转），与 overlay.Popover 组合承载选项菜单。
package form

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// SelectSpec 描述下拉选择框触发按钮的展示与交互状态。
type SelectSpec struct {
	Key              string
	Label            string
	Value            func() string // 当前展示文案读取器（nil 或返回空串时回退 Placeholder）
	Placeholder      string
	LeadingImage     ui.ImageSource // 可选前置应用/品牌图标，nil 时不占宽
	LeadingImageSize float32        // 0 时默认 15
	Width            float32        // >0 固定宽，否则按内容自适应或填满父容器
	FillWidth        bool
	Height           float32     // 0 时默认 HeightDefault (30)
	Open             func() bool // 可选弹层展开态读取器（nil 表示未展开）
	Disabled         bool
	Ref              *ui.Element // 可选触发按钮元素引用捕获
	OnClick          func()
}

func hasValidImage(src ui.ImageSource) bool {
	if src == nil {
		return false
	}
	switch img := src.(type) {
	case *ui.Bitmap:
		return img != nil
	case *ui.SVG:
		return img != nil
	default:
		w, h := ui.ImageSize(src)
		return w > 0 && h > 0
	}
}

// Select 渲染标准单行下拉选择触发器，组合 primitive.ClickableBox 统一悬停/按下/展开态反馈与 DropdownChevron 旋转。
func Select(spec SelectSpec) ui.Element {
	r := theme.Reader()
	h := spec.Height
	if h <= 0 {
		h = theme.HeightDefault
	}
	readValue := func() string {
		if spec.Value != nil {
			return spec.Value()
		}
		return ""
	}
	displayText := func() string {
		if v := readValue(); v != "" {
			return v
		}
		return spec.Placeholder
	}
	labelFn := displayText
	if spec.Label != "" {
		lbl := spec.Label
		labelFn = func() string { return lbl }
	}

	var disFn func() bool
	if spec.Disabled {
		disFn = func() bool { return true }
	}
	var extra []style.Attr
	if spec.Disabled {
		extra = append(extra, style.Opacity(0.45))
	} else if spec.Open != nil {
		extra = append(extra, style.Dynamic(func() style.Attr {
			if !spec.Open() {
				return style.Attr{}
			}
			cur := r.Get()
			return style.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix)))
		}))
	}

	return primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        spec.Key,
		Label:      labelFn,
		Tone:       primitive.ToneCard,
		Radius:     primitive.RadiusBtn,
		Height:     h,
		Width:      spec.Width,
		FillWidth:  spec.FillWidth,
		Padding:    style.Padding(0, theme.Space8, 0, theme.Space10),
		Active:     spec.Open,
		Expanded:   spec.Open,
		Disabled:   disFn,
		ExtraStyle: extra,
		Ref:        spec.Ref,
		OnClick:    spec.OnClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space6), style.MinWidth(0)).Children(func() {
				if hasValidImage(spec.LeadingImage) {
					imgSize := spec.LeadingImageSize
					if imgSize <= 0 {
						imgSize = 15
					}
					src := spec.LeadingImage
					ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(style.Width(imgSize), style.Height(imgSize), style.NoShrink(true))
				}
				primitive.Text(primitive.TextSpec{
					Value:      displayText,
					Size:       primitive.SizeControl,
					Tone:       primitive.TextCustom,
					SingleLine: true,
					Grow:       true,
					Color: func() style.Color {
						cur := r.Get()
						if readValue() == "" {
							return cur.InkFaint
						}
						return cur.Ink
					},
				})
				chevKey := spec.Key
				if chevKey == "" {
					chevKey = spec.Label
				}
				iconMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.IconMuted })
				if !spec.Disabled && spec.Open != nil {
					action.DropdownChevron(chevKey+"-chev", spec.Open, 14, iconMuted)
				} else {
					action.DropdownChevron(chevKey+"-chev", false, 14, iconMuted)
				}
			})
		},
	})
}
