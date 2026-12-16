// surface.go 提供工具执行卡与输出卡统一表面色、细腻顶栏与稳态复制按钮原语。
package codeview

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// Labels 提供可本地化的卡片头部与底部交互文案（未填时自动回落简洁英文）。
type Labels struct {
	Shell             string
	JSON              string
	Result            string
	Error             string
	Directory         string
	Matches           string
	Output            string
	Copy              string
	Copied            string
	CopyCommand       string
	CopyOutput        string
	ExpandAllFmt      string // 例如 "展开全部（共 %d 行）"
	ExpandAllItemsFmt string // 例如 "展开全部（共 %d 项）"
	Collapse          string
	LinesFmt          string // 例如 "%d 行"
	ItemsFmt          string // 例如 "%d 项"
	TruncatedNotice   string
}

func (l Labels) resolved() Labels {
	if l.Shell == "" {
		l.Shell = "shell"
	}
	if l.JSON == "" {
		l.JSON = "json"
	}
	if l.Result == "" {
		l.Result = "Result"
	}
	if l.Error == "" {
		l.Error = "Error"
	}
	if l.Directory == "" {
		l.Directory = "Directory"
	}
	if l.Matches == "" {
		l.Matches = "Matches"
	}
	if l.Output == "" {
		l.Output = "Output"
	}
	if l.Copy == "" {
		l.Copy = "Copy"
	}
	if l.Copied == "" {
		l.Copied = "Copied"
	}
	if l.CopyCommand == "" {
		l.CopyCommand = l.Copy
	}
	if l.CopyOutput == "" {
		l.CopyOutput = l.Copy
	}
	if l.ExpandAllFmt == "" {
		l.ExpandAllFmt = "Show all (%d lines)"
	}
	if l.ExpandAllItemsFmt == "" {
		l.ExpandAllItemsFmt = "Show all (%d items)"
	}
	if l.Collapse == "" {
		l.Collapse = "Collapse"
	}
	if l.LinesFmt == "" {
		l.LinesFmt = "%d lines"
	}
	if l.ItemsFmt == "" {
		l.ItemsFmt = "%d items"
	}
	return l
}

// CardSurface 返回与对话主画布一致的清爽纯净卡片底色（去除灰底填色，由外边框与细腻分区线界定层次）。
func CardSurface(p theme.Palette, _ *editor.Theme) s.Color {
	return p.Shell
}

// CardBorder 返回工具详情卡片细腻的 1px 外描边色。
func CardBorder(p theme.Palette) s.Color {
	return p.LineSoft
}

// SectionDivider 返回一体化卡片内分区间的 1px 细腻横线色。
func SectionDivider(p theme.Palette) s.Color {
	return p.LineSoft.Alpha(theme.Lerp(0.85, 0.78, p.DarkMix))
}

func cardFrameStyle(r ui.Reader[theme.Palette], ct *editor.Theme, softFill bool) s.Attr {
	return s.Of(
		s.Width(s.Fill), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			if softFill {
				return s.Of(s.Background(cur.Card), s.Radius(cur.RBtn))
			}
			return s.Of(s.Background(CardSurface(cur, ct)), s.BorderWidth(1), s.BorderColor(CardBorder(cur)), s.Radius(cur.RBtn))
		}),
	)
}

func renderSectionDivider(r ui.Reader[theme.Palette]) {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(r, SectionDivider)))
}

func codeInkOf(ct *editor.Theme, p theme.Palette) s.Color {
	if ct != nil && ct.Text.A > 0 {
		return ct.Text
	}
	return p.Ink
}

func renderLiveSpans(
	r ui.Reader[theme.Palette], full, preview []ui.Span,
	clipped bool, expanded *ui.Signal[bool], lineHeight float32, grow bool,
	rebuild func(cur theme.Palette) ([]ui.Span, []ui.Span),
) {
	initP := r.Peek()
	attrs := []s.Attr{s.LineHeight(lineHeight), s.MinWidth(0)}
	if grow {
		attrs = append(attrs, s.Grow(1))
	} else {
		attrs = append(attrs, s.Width(s.Fill))
	}
	if !theme.IsBound() {
		if !clipped {
			ui.Spans(preview).Style(attrs...).Selectable()
			return
		}
		ui.Spans(func() []ui.Span {
			if expanded.Get() {
				return full
			}
			return preview
		}).Style(attrs...).Selectable()
		return
	}
	ui.Spans(func() []ui.Span {
		cur := r.Get()
		f, pv := full, preview
		if cur != initP && rebuild != nil {
			f, pv = rebuild(cur)
		}
		if clipped && !expanded.Get() {
			return pv
		}
		return f
	}).Style(attrs...).Selectable()
}

// buildSectionBar 渲染卡片顶部或分区标题栏（左端语义标题与计数微标，右端稳态复制按钮）。
func buildSectionBar(
	r ui.Reader[theme.Palette],
	key string,
	title, meta string,
	isErr bool,
	copyText, copyLabel, copyCaption, copiedCaption string,
	copied *ui.Signal[bool],
	ct *editor.Theme,
) {
	initP := r.Peek()
	ink := codeInkOf(ct, initP)
	ui.Row().Key(key+"-bar").Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 12), s.Gap(6), s.Align(s.Center)).Children(func() {
		if isErr {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Danger), s.NoShrink(true))
		}
		if title != "" {
			ui.Text(title).Style(s.Font("monospace"), s.FontSize(11.5), s.FontWeight(500), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				if isErr {
					return cur.Danger
				}
				return cur.InkFaint
			})), s.SingleLine(true), s.NoShrink(true)).Unselectable()
		}
		if meta != "" {
			ui.Text(meta).Style(
				s.FontSize(11),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.82) })),
				s.FontFeatures("tnum"),
				s.SingleLine(true),
				s.Shrink(1),
				s.MinWidth(0),
			).Unselectable()
		}
		ui.Spacer()
		if copyText != "" {
			action.CopyPillButton(action.CopyPillSpec{
				Key:        key + "-copy",
				Label:      func() string { return copyLabel },
				CopyText:   func() string { return copyCaption },
				CopiedText: func() string { return copiedCaption },
				Text:       func() string { return copyText },
				Copied:     copied,
				Height:     22,
				FontSize:   11.5,
				IconSize:   12,
				Radius:     initP.RSM,
				Ink:        ink,
			})
		}
	})
}

// ClipSpansForPreview 按真实行数、估算视觉折行与字符预算安全截断词法高亮 spans，返回预览片段、总行数与是否被截断。
func ClipSpansForPreview(spans []ui.Span, maxLines, maxChars int, ellipsisColor s.Color) (preview []ui.Span, totalLines int, clipped bool) {
	if len(spans) == 0 {
		return nil, 0, false
	}
	const softWrapCols = 88
	totalLines = 1
	visualLines := 1
	col := 0
	runeCount := 0
	for _, sp := range spans {
		if clipped {
			totalLines += strings.Count(sp.Text, "\n")
			continue
		}
		var kept strings.Builder
		for _, r := range sp.Text {
			if r == '\n' {
				totalLines++
				visualLines++
				col = 0
				if visualLines > maxLines {
					clipped = true
					continue
				}
				kept.WriteRune(r)
				runeCount++
				continue
			}
			if clipped {
				continue
			}
			col++
			if col > softWrapCols {
				visualLines++
				col = 1
			}
			runeCount++
			if (maxLines > 0 && visualLines > maxLines) || (maxChars > 0 && runeCount > maxChars) {
				clipped = true
				continue
			}
			kept.WriteRune(r)
		}
		if kept.Len() > 0 {
			cp := sp
			cp.Text = kept.String()
			preview = append(preview, cp)
		}
	}
	if !clipped {
		return spans, totalLines, false
	}
	if !ellipsisColor.IsSet() || ellipsisColor.A == 0 {
		ellipsisColor = s.RGBA(130, 130, 130, 0.75)
	}
	preview = append(preview, ui.Span{Text: " …", Style: s.Of(s.FontSize(12), s.TextColor(ellipsisColor))})
	return preview, totalLines, true
}

var expandChevronMotion = theme.MotionAttr(motion.Spec{
	Transition: ui.Transition{
		Animation: ui.Animation{
			Duration: 120 * time.Millisecond,
			Ease:     theme.EasePlumeOut,
		},
		Pose: true,
	},
})

func stringValueReader[V ui.StringValue](v V) func() string {
	switch x := any(v).(type) {
	case string:
		return func() string { return x }
	case func() string:
		if x == nil {
			return func() string { return "" }
		}
		return x
	case *ui.Signal[string]:
		if x == nil {
			return func() string { return "" }
		}
		return x.Get
	case *ui.Memo[string]:
		if x == nil {
			return func() string { return "" }
		}
		return x.Get
	case *ui.Async[string]:
		if x == nil {
			return func() string { return "" }
		}
		return x.Get
	default:
		return func() string { return "" }
	}
}

// BuildExpandToggleBar 渲染卡片或列表底部的极简「展开全部 / 收起」切换行（零灰底重框，与主画布清爽融合）。
// label 与 expanded 既可传静态值也可传函数/信号，便于 Retained 树中零重建原地切换与旋转。
func BuildExpandToggleBar[L ui.StringValue, E ui.BoolValue](
	key string, label L, expanded E, withTopBorder, reduced bool, onToggle func(),
) ui.Element {
	r := theme.Reader()
	readReduced := theme.ReducedOf(r)
	if withTopBorder {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(r, SectionDivider)))
	}
	rad := primitive.RadiusSM
	if withTopBorder {
		rad = primitive.RadiusNone
	}
	readExp, staticExp, isStatic := motion.BoolValueReader(expanded)
	return primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:       key,
		Label:     stringValueReader(label),
		Tone:      primitive.ToneSubtle,
		Radius:    rad,
		FillWidth: true,
		Height:    28,
		Padding:   s.Padding(0, 10),
		Gap:       4,
		Justify:   s.Center,
		Expanded:  readExp,
		OnClick:   onToggle,
		Children: func(_ primitive.InteractiveState) {
			ui.Text(label).Style(s.FontSize(11.5), s.SingleLine(true))
			icAttrs := []s.Attr{s.Width(12), s.Height(12), s.NoShrink(true)}
			if isStatic {
				if staticExp {
					icAttrs = append(icAttrs, s.Rotate(180))
				}
			} else {
				icAttrs = append(icAttrs, s.When(readExp, s.Rotate(180)))
				if !reduced {
					icAttrs = append(icAttrs, theme.StyleOf(r, func(_ theme.Palette) s.Attr {
						if readReduced() {
							return s.Attr{}
						}
						return expandChevronMotion
					}))
				}
			}
			ui.Icon(icons.ChevronDown).Style(icAttrs...)
		},
	})
}
