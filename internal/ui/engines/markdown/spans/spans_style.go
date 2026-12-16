// spans_style.go 负责将 Markdown 行内语义样式编译为 MyGo 1.0 的 style.Attr 组合并追加到段落。
package spans

import (
	"unicode/utf8"

	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/markdown/syntax"
)

func optAttr(ok bool, attr mygostyle.Attr) mygostyle.Attr {
	if !ok {
		return mygostyle.Attr{}
	}
	return attr
}

func (sb *Builder) resolveSpanBaseColor(s Style) mygostyle.Color {
	if s.Color.A > 0 {
		return s.Color
	}
	if s.Code && !s.InLink && sb.Theme.Code.A > 0 {
		return sb.Theme.Code
	}
	if s.InLink && sb.Theme.Link.A > 0 {
		return sb.Theme.Link
	}
	return sb.Theme.Text
}

func (sb *Builder) resolveSpanFontSize(s Style) float32 {
	size := sb.Theme.FontSize
	if s.Size != 0 {
		size = s.Size
	}
	if s.Code {
		around := size
		size = around * sb.Theme.CodeSize
		if s.Heading {
			size = around * 0.85
		}
	} else if s.Kbd {
		size *= 0.86
	}
	if s.Sub {
		size *= 0.75
	}
	if size <= 0 {
		return 14
	}
	return size
}

func (sb *Builder) addSpan(text string, src, end int, exact bool, s Style, link int, alpha float32) {
	fx := syntax.StreamSpanEffect{Settled: alpha >= 1, Alpha: alpha}
	sb.addSpanWithEffect(text, src, end, exact, s, link, fx)
}

func (sb *Builder) addSpanWithEffect(text string, src, end int, exact bool, s Style, link int, fx syntax.StreamSpanEffect) {
	th := sb.Theme
	font := th.Font
	if s.Font != "" {
		font = s.Font
	}
	size := th.FontSize
	if s.Size != 0 {
		size = s.Size
	}
	weight := s.Weight
	around := size
	var (
		col              mygostyle.Color
		bg               mygostyle.Color
		decColor         mygostyle.Color
		radius           float32
		padX             float32
		letterSpacing    float32
		hasLetterSpacing bool
		baselineShift    float32
		shadowAttr       mygostyle.Attr
	)
	switch {
	case s.Code:
		font = th.CodeFont
		size = around * th.CodeSize
		if s.Heading {
			if th.InlineCodeInheritBold {
				size = around * max(th.CodeSize, 0.85)
				if weight == 0 {
					weight = 600
				}
			} else {
				size, weight = around*0.85, 500
			}
		} else if s.Strong && !th.InlineCodeInheritBold {
			weight = 400
		}
		if !th.HideCodeBackground {
			bg = th.CodeBackground
			radius = th.CodeRadius
			if !th.CodeRadiusExplicit && radius <= 0 {
				radius = max(3, size/4)
			}
			padX = th.CodePaddingX
		}
		letterSpacing = 0
		hasLetterSpacing = true
		if !s.InLink {
			col = th.Code
		}
	case s.Kbd:
		size = around * 0.86
		bg = th.Kbd
		radius = th.KbdRadius
		padX = th.KbdPaddingX
	case s.LetterSpacing != 0:
		letterSpacing = s.LetterSpacing
		hasLetterSpacing = true
	case th.LetterSpacing != 0:
		letterSpacing = th.Em(th.LetterSpacing)
		hasLetterSpacing = true
	}
	if s.InLink && th.LinkWeight > weight {
		weight = th.LinkWeight
	}
	if s.Sub {
		size *= 0.75
		switch s.Shift {
		case 1:
			baselineShift = around/3 + 1
		case -1:
			baselineShift = -(around/5 + 1)
		}
	}
	if s.Mark {
		bg = th.Mark
		radius = 2
		padX = size * 0.125
	}
	if s.Color.A > 0 {
		col = s.Color
	}

	if !fx.Settled {
		baseCol := col
		if baseCol.A == 0 {
			baseCol = th.Text
			if s.InLink {
				baseCol = th.Link
			}
		}
		switch {
		case fx.Transparent:
			// Decode / Pixel trail 原位保留真实字符占位，由段落 DrawOver 叠加层绘制替身字符或像素块。
			col = mygostyle.Transparent
			if bg.IsSet() {
				bg = bg.Alpha(0.15)
			}
			if s.InLink && th.LinkUnderline > 0 {
				decColor = mygostyle.Transparent
			}
		case fx.Color.IsSet():
			col = fx.Color
			if bg.IsSet() {
				bg = bg.Alpha(max(fx.Alpha, 0.02))
			}
			if s.InLink && th.LinkUnderline > 0 {
				decColor = col.Alpha(th.LinkUnderline)
			}
		default:
			alpha := max(fx.Alpha, 0.01)
			col = baseCol.Alpha(alpha)
			if fx.ShadowAlpha > 0.005 && (fx.BlurPx > 0.05 || fx.OffsetY > 0.05) {
				// MyGo ShadowGlyph 内部以 blur/2 作为高斯 sigma，此处乘 2 对齐 CSS filter: blur(px)。
				shadowAttr = ui.TextShadow(0, fx.OffsetY, fx.BlurPx*2.0, baseCol.Alpha(fx.ShadowAlpha))
			}
			visA := max(alpha, fx.ShadowAlpha)
			if bg.IsSet() {
				bg = bg.Alpha(visA)
			}
			if s.InLink && th.LinkUnderline > 0 {
				decColor = th.Link.Alpha(th.LinkUnderline * visA)
			}
		}
	}

	st := mygostyle.Of(
		optAttr(font != "", mygostyle.Font(font)),
		optAttr(size != 0, mygostyle.FontSize(size)),
		optAttr(weight != 0, mygostyle.FontWeight(mygostyle.Weight(weight))),
		optAttr(s.Italic, mygostyle.Italic(true)),
		optAttr(s.Strike, mygostyle.Strikethrough(true)),
		optAttr(s.Underline, mygostyle.Underline(true)),
		optAttr(col.IsSet(), mygostyle.TextColor(col)),
		optAttr(bg.IsSet(), mygostyle.Background(bg)),
		optAttr(bg.IsSet() && radius > 0, mygostyle.Radius(radius)),
		optAttr(padX > 0, mygostyle.PaddingX(padX)),
		optAttr(hasLetterSpacing, mygostyle.LetterSpacing(letterSpacing)),
		optAttr(s.Features != "", mygostyle.FontFeatures(s.Features)),
		optAttr(baselineShift != 0, mygostyle.BaselineShift(baselineShift)),
		optAttr(decColor.IsSet(), mygostyle.DecorationColor(decColor)),
		shadowAttr,
	)
	sp := ui.Span{Text: text, Style: st}
	if sb.Fade != nil || sb.StreamEffect != nil {
		sb.p.Fading = sb.p.Fading || !fx.Settled
	}
	var overhang float32
	if s.Code && bg.IsSet() && padX == 0 {
		// MyGo 的圆角背景在无内边距时向两侧外扩，取值与 ui/spanpaint.go 一致。
		overhang = min(size*0.22, radius)
	}
	sb.pushSpan(link, sp, s.Code, overhang)
	sb.p.Marks = append(sb.p.Marks, RunMark{Rune: sb.p.Runes, Src: src, End: end, Exact: exact})
	sb.p.Runes += utf8.RuneCountInString(text)
}
