// spans_style.go 负责将 Markdown 行内语义样式编译为 MyGo 1.0 的 style.Attr 组合并追加到段落。
package spans

import (
	"unicode/utf8"

	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func optAttr(ok bool, attr mygostyle.Attr) mygostyle.Attr {
	if !ok {
		return mygostyle.Attr{}
	}
	return attr
}

func (sb *Builder) addSpan(text string, src, end int, exact bool, s Style, link int, alpha float32) {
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
	)
	switch {
	case s.Code:
		font = th.CodeFont
		size = around * th.CodeSize
		if s.Heading {
			size, weight = around*0.85, 500
		} else if s.Strong {
			weight = 400
		}
		bg = th.CodeBackground
		radius = th.CodeRadius
		if radius <= 0 {
			radius = max(3, size/4)
		}
		padX = th.CodePaddingX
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
	if alpha < 1 {
		// Not quite transparent: a color of alpha 0 is none, the text's.
		alpha = max(alpha, 0.02)
		if col.A == 0 {
			col = th.Text
			if s.InLink {
				col = th.Link
			}
		}
		col = col.Alpha(alpha)
		if bg.IsSet() {
			bg = bg.Alpha(alpha)
		}
		if s.InLink && th.LinkUnderline > 0 {
			decColor = th.Link.Alpha(th.LinkUnderline * alpha)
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
	)
	sp := ui.Span{Text: text, Style: st}
	if sb.Fade != nil {
		sb.p.Fading = sb.p.Fading || alpha < 1
	}
	sb.pushSpan(link, sp)
	sb.p.Marks = append(sb.p.Marks, RunMark{Rune: sb.p.Runes, Src: src, End: end, Exact: exact})
	sb.p.Runes += utf8.RuneCountInString(text)
}
