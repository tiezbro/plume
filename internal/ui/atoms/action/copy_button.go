// copy_button.go 提供带 1.8s 对勾反馈与自动定时复位的复制图标/胶囊按钮。
package action

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// CopyFeedbackDuration 是复制成功后保持对勾状态的标准时长（对齐 Arc CopyButton 1800ms）。
const CopyFeedbackDuration = 1800 * time.Millisecond

var copyCheckPopAttr = s.Of(
	s.Enter(s.Scale(0.68)),
	ui.Animate(&ui.Transition{
		Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.25}},
		Pose:      true,
	}),
)

// CopySpec 描述复制按钮的尺寸、文本来源与外部状态信号。
type CopySpec struct {
	Key      string
	Label    string
	Tooltip  string
	Text     func() string    // 复制文本读取器，点击瞬间求值（nil 视为空串）
	Copied   *ui.Signal[bool] // 可选外部已复制状态信号（供父行保持悬停显示）；为 nil 时由组件内部托管
	Size     float32
	IconSize float32
	Radius   float32
	IdleBg   s.Color
	HoverBg  s.Color
	IdleFg   s.Color
	HoverFg  s.Color
	Ink      func(theme.Palette) s.Color // 可选动态前景色解析器；非 nil 时按该前景色派生常态/悬停/按压态配色
	OnWrite  func(text string)           // 可选自定义写入钩子（测试注入用，默认写系统剪贴板）
}

func bindCopyFeedback(external *ui.Signal[bool], textFn func() string, onWrite func(string)) (*ui.Signal[bool], func()) {
	c := ui.Current()
	copied := external
	if copied == nil {
		copied = ui.NewSignal(false)
	}
	var cancel func()
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stopTimer)
	trigger := func() {
		payload := ""
		if textFn != nil {
			payload = textFn()
		}
		if onWrite != nil {
			onWrite(payload)
		} else {
			c.WriteClipboard(payload)
		}
		copied.Set(true)
		stopTimer()
		cancel = c.After(CopyFeedbackDuration, func() {
			cancel = nil
			copied.Set(false)
		})
	}
	return copied, trigger
}

// CopyButton 渲染带 1.8s 已复制对勾反馈的复制图标按钮，返回按钮元素与已复制状态信号。
func CopyButton(spec CopySpec) (ui.Element, *ui.Signal[bool]) {
	r := theme.Reader()
	size := spec.Size
	if size <= 0 {
		size = theme.HeightSM
	}
	iconSize := spec.IconSize
	if iconSize <= 0 {
		switch {
		case size >= theme.HeightCompact:
			iconSize = 12.5
		case size >= theme.HeightSM:
			iconSize = 13.5
		default:
			iconSize = 12
		}
	}
	label := spec.Label
	if label == "" {
		label = "Copy"
	}
	tip := spec.Tooltip
	if tip == "" {
		tip = label
	}

	copied, onCopy := bindCopyFeedback(spec.Copied, spec.Text, spec.OnWrite)
	radTok := primitive.RadiusSM
	if size >= theme.HeightCompact {
		radTok = primitive.RadiusBtn
	}
	extra := []s.Attr{
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			fg := spec.IdleFg
			hoverFg := spec.HoverFg
			hoverBg := spec.HoverBg
			var pressBg s.Color
			if spec.Ink != nil {
				ink := spec.Ink(cur)
				if !ink.IsSet() || ink.A == 0 {
					ink = cur.Ink
				}
				if !fg.IsSet() {
					fg = ink.Alpha(0.65)
				}
				if !hoverFg.IsSet() {
					hoverFg = ink
				}
				if !hoverBg.IsSet() {
					hoverBg = ink.Alpha(0.08)
				}
				pressBg = ink.Alpha(0.14)
			}
			if !fg.IsSet() {
				fg = cur.Icon
			}
			if !hoverFg.IsSet() {
				hoverFg = cur.Ink
			}
			parts := make([]s.Attr, 0, 5)
			if spec.IdleBg.IsSet() {
				parts = append(parts, s.Background(spec.IdleBg))
			}
			hoverParts := []s.Attr{s.TextColor(hoverFg)}
			if hoverBg.IsSet() {
				hoverParts = append(hoverParts, s.Background(hoverBg))
			}
			pressParts := []s.Attr{s.TextColor(hoverFg)}
			if pressBg.IsSet() {
				pressParts = append(pressParts, s.Background(pressBg))
			}
			parts = append(parts,
				s.TextColor(fg),
				s.Hover(hoverParts...),
				s.Pressed(pressParts...),
				s.When(copied,
					s.TextColor(cur.Ok),
					s.Hover(s.TextColor(cur.Ok)),
					s.Pressed(s.TextColor(cur.Ok)),
				),
			)
			return s.Of(parts...)
		}),
	}

	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          spec.Key,
		Tone:         primitive.ToneGhost,
		Radius:       radTok,
		CustomRadius: spec.Radius,
		Width:        size,
		Height:       size,
		Justify:      s.Center,
		ShrinkZero:   true,
		PressScale:   theme.PressScaleDown,
		ExtraStyle:   extra,
		OnClick:      onCopy,
		Children: func(primitive.InteractiveState) {
			ui.Show(copied, func() {
				slotAttrs := []s.Attr{
					s.Width(iconSize), s.Height(iconSize),
					s.Align(s.Center), s.Justify(s.Center),
				}
				if !r.Peek().Reduced {
					slotAttrs = append(slotAttrs, copyCheckPopAttr)
				}
				ui.Box().Key(spec.Key + "-check").Style(slotAttrs...).Children(func() {
					ui.Icon(icons.Check).Style(s.Width(iconSize), s.Height(iconSize))
				})
			}, func() {
				AnimatedIconGroup(spec.Key+"-copy-anim", icons.Copy, iconSize, s.Color{})
			})
		},
	})
	// 因为调用方常直接传入经 i18n.Say 生成的本地化 string，所以须原样以 string 传给 Label/Tooltip，
	// 交由 MyGo bindString(sayAgain) 认领为语言响应式绑定，避免匿名闭包绕过认领导致整窗 langInBody 重载。
	btn.Label(label)
	btn.Tooltip(tip)
	return btn, copied
}

// CopyPillSpec 描述带文字标签的固定宽度复制按钮参数，用于代码块与工具卡片顶栏。
type CopyPillSpec struct {
	Key        string
	Label      func() string // 可选无障碍标签读取器（nil 时回退 CopyText）
	Tooltip    func() string // 可选提示文案读取器（nil 时回退 Label / CopyText）
	CopyText   func() string // 复制前按钮文案读取器（nil 或返回空串时默认 "Copy"）
	CopiedText func() string // 复制后按钮文案读取器（nil 或返回空串时默认 "Copied"）
	Text       func() string // 复制内容读取器，点击瞬间求值（nil 视为空串）
	Copied     *ui.Signal[bool]
	Height     float32
	FontSize   float32
	IconSize   float32
	Radius     float32
	Ink        s.Color
	OnWrite    func(text string)
}

// CopyPillButton 渲染锁定固定宽度、零横向跳动与零白色遮罩的图标+文字复制按钮（支持 Lucide Animated 与对勾弹性弹出）。
func CopyPillButton(spec CopyPillSpec) (ui.Element, *ui.Signal[bool]) {
	r := theme.Reader()
	copyTextFn := func() string {
		if spec.CopyText != nil {
			if v := spec.CopyText(); v != "" {
				return v
			}
		}
		return "Copy"
	}
	copiedTextFn := func() string {
		if spec.CopiedText != nil {
			if v := spec.CopiedText(); v != "" {
				return v
			}
		}
		return "Copied"
	}
	labelFn := copyTextFn
	if spec.Label != nil {
		labelFn = func() string {
			if v := spec.Label(); v != "" {
				return v
			}
			return copyTextFn()
		}
	}
	tipFn := labelFn
	if spec.Tooltip != nil {
		tipFn = func() string {
			if v := spec.Tooltip(); v != "" {
				return v
			}
			return labelFn()
		}
	}
	height := spec.Height
	if height <= 0 {
		height = 26
	}
	fontSize := spec.FontSize
	if fontSize <= 0 {
		fontSize = 12
	}
	iconSize := spec.IconSize
	if iconSize <= 0 {
		iconSize = 13.5
	}

	padX := float32(8)
	gap := float32(5)
	if height <= 22 {
		padX = 6
		gap = 4
	}
	// 按两种状态文案中较宽者锁定宽度，避免复制前后横向跳动；放在绑定里以便语言切换时重新量宽。
	stableW := func() s.Length {
		wCopy := ui.ShapeText(copyTextFn(), s.FontSize(fontSize), 0).Width
		wCopied := ui.ShapeText(copiedTextFn(), s.FontSize(fontSize), 0).Width
		return s.Px(float32(math.Ceil(float64(max(wCopy, wCopied)))) + iconSize + gap + padX*2 + 6)
	}

	copied, onCopy := bindCopyFeedback(spec.Copied, spec.Text, spec.OnWrite)
	extra := []s.Attr{
		s.Width(stableW),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			ink := spec.Ink
			if !ink.IsSet() || ink.A == 0 {
				ink = cur.Ink
			}
			return s.Of(
				s.TextColor(ink.Alpha(0.74)),
				s.Hover(s.Background(ink.Alpha(0.07)), s.TextColor(ink)),
				s.Pressed(s.Background(ink.Alpha(0.12)), s.TextColor(ink)),
				s.When(copied,
					s.TextColor(cur.Ok),
					s.Hover(s.TextColor(cur.Ok)),
					s.Pressed(s.TextColor(cur.Ok)),
				),
			)
		}),
	}

	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          spec.Key,
		Label:        labelFn,
		Tooltip:      tipFn,
		Tone:         primitive.ToneGhost,
		Radius:       primitive.RadiusSM,
		CustomRadius: spec.Radius,
		Height:       height,
		Padding:      s.Padding(0, padX),
		Justify:      s.Center,
		ShrinkZero:   true,
		PressScale:   theme.PressScaleDown,
		ExtraStyle:   extra,
		OnClick:      onCopy,
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Gap(gap), s.Align(s.Center)).Children(func() {
				ui.Show(copied, func() {
					slotAttrs := []s.Attr{
						s.Width(iconSize), s.Height(iconSize),
						s.Align(s.Center), s.Justify(s.Center),
						s.NoShrink(true),
					}
					if !r.Peek().Reduced {
						slotAttrs = append(slotAttrs, copyCheckPopAttr)
					}
					ui.Box().Key(spec.Key + "-ico-copied").Style(slotAttrs...).Children(func() {
						ui.Icon(icons.Check).Style(s.Width(iconSize), s.Height(iconSize))
					})
				}, func() {
					AnimatedIconGroup(spec.Key+"-ico-copy", icons.Copy, iconSize, s.Color{})
				})
				ui.Text(func() string {
					if copied.Get() {
						return copiedTextFn()
					}
					return copyTextFn()
				}).Key(spec.Key+"-txt").Style(s.FontSize(fontSize), s.SingleLine(true)).Unselectable()
			})
		},
	})
	return btn, copied
}
