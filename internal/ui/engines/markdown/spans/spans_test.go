package spans

import (
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/engines/markdown/syntax"
)

func TestStripEmojiAndBuilderSourceAlignment(t *testing.T) {
	if got := StripEmoji("🚀 启动完成 → ✓"); got != "启动完成 → ✓" {
		t.Fatalf("StripEmoji 结果异常：%q", got)
	}
	doc := parser.Parse("Hello **world** `x`")
	th := syntax.DefaultTheme(ui.LightTheme())
	var p Para
	sb := Builder{Doc: doc, Theme: th, Block: 1}
	sb.Build(&p, Style{})
	if len(p.Pieces) == 0 || p.Runes == 0 {
		t.Fatalf("Builder 未生成预期片段：pieces=%d runes=%d", len(p.Pieces), p.Runes)
	}
	if off := p.SourceAt(doc.Source(), 0, false); off != 0 {
		t.Fatalf("首字符源码偏移应为 0，实际 %d", off)
	}
}

func TestAppendCodeSpanFadeSplit(t *testing.T) {
	sp := ui.Span{Text: "abcdef", Style: s.TextColor(s.RGB(200, 200, 200))}
	fade := func(off int) float32 {
		if off < 3 {
			return 1
		}
		return 0.4
	}
	got, fading := AppendCodeSpan(nil, sp, 0, 0, 0, fade, s.RGB(255, 255, 255))
	if !fading || len(got) != 2 || got[0].Text != "abc" || got[1].Text != "def" {
		t.Fatalf("流式代码片段切分异常：fading=%v spans=%+v", fading, got)
	}
}

func TestInlineCodeMarginAtRunBoundaries(t *testing.T) {
	th := syntax.DefaultTheme(ui.LightTheme())
	th.FontSize = 16
	th.InlineCodeMargin = 0.125
	doc := parser.Parse("看`ab`，`x`和 `y` 好")
	sb := Builder{Doc: doc, Theme: th, Block: 1}
	sb.Fade = func(offset int) float32 {
		if doc.Source()[offset] == 'b' {
			return 0.5
		}
		return 1
	}
	var p Para
	sb.Build(&p, Style{})
	overhang := th.Em(th.CodeSize) * 0.22
	punctPad := float32(2) * 0.4
	want := map[string][2]float32{
		"a": {overhang + 2, 0},
		"b": {0, overhang + punctPad},
		"x": {overhang + punctPad, overhang + 2},
		"y": {overhang, overhang},
	}
	for _, span := range p.SpanPool {
		if margins, ok := want[span.Text]; ok {
			got := s.Resolve(span.Style).Margin()
			if math.Abs(float64(got.Left-margins[0])) > 1e-4 || math.Abs(float64(got.Right-margins[1])) > 1e-4 {
				t.Errorf("%q 边距为 %v，期望 %v", span.Text, got, margins)
			}
			delete(want, span.Text)
		}
	}
	if len(want) > 0 || p.Runes != 10 {
		t.Fatalf("流式切分或原文字数异常：缺失 %v，共 %d 字符", want, p.Runes)
	}
}

func TestInlineCodePaddingXAndOuterMargins(t *testing.T) {
	th := syntax.DefaultTheme(ui.LightTheme())
	th.FontSize = 16
	th.CodePaddingX = 5
	th.CodeRadius = 5.5
	th.InlineCodeMargin = 0.125
	doc := parser.Parse("看`ab`，`x`和 `y` 好")
	sb := Builder{Doc: doc, Theme: th, Block: 1}
	var p Para
	sb.Build(&p, Style{})

	wantMargin := map[string][2]float32{
		"ab": {2, 0.8},
		"x":  {0.8, 2},
		"y":  {0, 0},
	}
	for _, span := range p.SpanPool {
		if margins, ok := wantMargin[span.Text]; ok {
			res := s.Resolve(span.Style)
			gotM := res.Margin()
			gotP := res.Padding()
			if gotP.Left != 5 || gotP.Right != 5 {
				t.Errorf("%q 内边距为 %v，期望左右均为 5", span.Text, gotP)
			}
			if math.Abs(float64(gotM.Left-margins[0])) > 1e-4 || math.Abs(float64(gotM.Right-margins[1])) > 1e-4 {
				t.Errorf("%q 外边距为 %v，期望 %v", span.Text, gotM, margins)
			}
			delete(wantMargin, span.Text)
		}
	}
	if len(wantMargin) > 0 {
		t.Fatalf("缺失行内代码断言项：%v", wantMargin)
	}
}
