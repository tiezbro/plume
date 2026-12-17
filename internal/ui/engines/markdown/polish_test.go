package markdown

import (
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestRevealPhraseMergesWithinWindow(t *testing.T) {
	t.Run("merges inside phrase window and splits past it", func(t *testing.T) {
		m, tt := newRevealChat("abc", false, &Options{Reveal: &Reveal{
			Unit:    ByCharacter,
			CatchUp: time.Millisecond,
			Fade:    400 * time.Millisecond,
			Phrase:  100 * time.Millisecond,
		}}, 600, 300)
		if got := len(m.st().reveal.Marks); got != 1 {
			t.Fatalf("first burst marks = %d, want 1", got)
		}

		// 40ms < Phrase(100ms)：合并进同一个 mark，前后字节共享同一透明度。
		tt.Advance(40 * time.Millisecond)
		m.text.Set("abcdef")
		tt.Frame()
		if got := len(m.st().reveal.Marks); got != 1 {
			t.Fatalf("within phrase window marks = %d, want 1", got)
		}
		if m.st().fade == nil {
			t.Fatal("fade func is nil while fading")
		}
		if a0, a3 := m.st().fade(0), m.st().fade(3); a0 != a3 {
			t.Fatalf("same phrase bytes should share alpha: off0=%v off3=%v", a0, a3)
		}

		// 累计 100ms >= Phrase(100ms)：新开一个 mark，后到字节更透明。
		tt.Advance(60 * time.Millisecond)
		m.text.Set("abcdefghi")
		tt.Frame()
		if got := len(m.st().reveal.Marks); got != 2 {
			t.Fatalf("past phrase window marks = %d, want 2", got)
		}
		if a0, a6 := m.st().fade(0), m.st().fade(6); !(a0 > a6) {
			t.Fatalf("new phrase should be more transparent: off0=%v off6=%v", a0, a6)
		}
		assertCleanTester(t, tt)
	})

	t.Run("zero phrase keeps per-step marks", func(t *testing.T) {
		m, tt := newRevealChat("abc", false, &Options{Reveal: &Reveal{
			Unit:    ByCharacter,
			CatchUp: time.Millisecond,
			Fade:    400 * time.Millisecond,
		}}, 600, 300)
		tt.Advance(40 * time.Millisecond)
		m.text.Set("abcdef")
		tt.Frame()
		if got := len(m.st().reveal.Marks); got != 2 {
			t.Fatalf("with Phrase=0 marks = %d, want 2", got)
		}
		assertCleanTester(t, tt)
	})
}

func TestRevealRushMathAndCompatibility(t *testing.T) {
	base := time.Unix(2000, 0)
	const fade = 400 * time.Millisecond
	const rush = 120 * time.Millisecond

	endAt := base.Add(320 * time.Millisecond)
	makeState := func() revealState {
		return revealState{
			EndAt: endAt,
			Marks: []revealMark{
				{At: 0, T: base},
				{At: 10, T: base.Add(300 * time.Millisecond)},
			},
		}
	}

	rRush := &Reveal{Fade: fade, Rush: rush}

	rs := makeState()
	f := rs.FadeAt(base.Add(380*time.Millisecond), false, rRush)
	if f == nil {
		t.Fatal("expected active fade at base+380ms")
	}
	if got := f(0); math.Abs(float64(got-0.95)) > 1e-6 {
		t.Errorf("mark0 alpha at +380ms = %v, want 0.95", got)
	}
	if got := f(10); math.Abs(float64(got-0.53)) > 1e-6 {
		t.Errorf("mark1 alpha at +380ms = %v, want 0.53", got)
	}

	rs = makeState()
	f = rs.FadeAt(base.Add(400*time.Millisecond), false, rRush)
	if f == nil {
		t.Fatal("expected mark1 still fading at base+400ms")
	}
	if got := len(rs.Marks); got != 1 || rs.Marks[0].At != 10 {
		t.Fatalf("marks at +400ms = %+v, want only mark1", rs.Marks)
	}
	if got := f(0); got != 1 {
		t.Errorf("expired mark0 alpha = %v, want 1", got)
	}

	rs = makeState()
	if f := rs.FadeAt(base.Add(440*time.Millisecond), false, rRush); f != nil {
		t.Fatalf("expected nil fade at endAt+rush, got alpha=%v", f(10))
	}
	if !rs.EndAt.IsZero() || len(rs.Marks) != 0 {
		t.Fatalf("expected marks and endAt cleared, got marks=%d endAt=%v", len(rs.Marks), rs.EndAt)
	}

	rs = makeState()
	fNoRush := rs.FadeAt(base.Add(440*time.Millisecond), false, &Reveal{Fade: fade})
	if fNoRush == nil {
		t.Fatal("with Rush=0 mark1 should still fade at base+440ms")
	}
	if got := fNoRush(10); math.Abs(float64(got-0.35)) > 1e-6 {
		t.Errorf("with Rush=0 mark1 alpha = %v, want 0.35", got)
	}
}

func TestRevealRushStreamToViewAndResume(t *testing.T) {
	const fade = 400 * time.Millisecond
	const rush = 120 * time.Millisecond
	src := strings.Repeat("Quick brown fox jumps over the lazy dog. ", 6)
	m, tt := newRevealChat("", false, &Options{Reveal: &Reveal{
		Unit:    ByWord,
		CatchUp: 50 * time.Millisecond,
		Fade:    fade,
		Phrase:  100 * time.Millisecond,
		Rush:    rush,
	}}, 600, 600)
	for i := 0; i < len(src); {
		i = min(i+30, len(src))
		m.text.Set(src[:i])
		tt.Frame()
	}
	m.done.Set(true)
	tt.Frame()

	want := strings.TrimSpace(src)
	var allAt time.Time
	if shows(tt) == want {
		allAt = m.st().c.Now()
	}
	for range 200 {
		tt.Frame()
		if shows(tt) == want && allAt.IsZero() {
			allAt = m.st().c.Now()
		}
		if m.revealed() {
			break
		}
	}
	if !m.revealed() {
		t.Fatalf("never revealed with Rush enabled")
	}
	if d := m.st().c.Now().Sub(allAt); d < rush-20*time.Millisecond || d > rush+40*time.Millisecond {
		t.Errorf("rush finished in %v after all text shown, want about %v (not full fade %v)", d, rush, fade)
	}
	if tt.Timers() > 0 {
		t.Errorf("still has %d timers after rush revealed", tt.Timers())
	}
	assertCleanTester(t, tt)

	// 验证在 Rush 期间重新切回 streaming 并追加字节时，endAt 清零，不再沿用旧的收尾加速。
	m2, tt2 := newRevealChat("Hello world", false, &Options{Reveal: &Reveal{
		Unit:    ByCharacter,
		CatchUp: time.Millisecond,
		Fade:    fade,
		Rush:    rush,
	}}, 600, 300)
	m2.done.Set(true)
	tt2.Advance(20 * time.Millisecond)
	if m2.st().reveal.EndAt.IsZero() {
		t.Fatal("expected endAt set once stream finishes with active marks")
	}
	m2.done.Set(false)
	m2.text.Set(m2.text.Peek() + " again!")
	tt2.Advance(30 * time.Millisecond)
	if !m2.st().reveal.EndAt.IsZero() {
		t.Fatalf("expected endAt cleared on resumed streaming, got %v", m2.st().reveal.EndAt)
	}
	assertCleanTester(t, tt2)
}

func TestCodeBlockStreamingFadeIn(t *testing.T) {
	const fade = 300 * time.Millisecond
	part1 := "```go\npackage main\nfunc a() {}\n"
	part2 := part1 + "func b() { return }\n```"

	text := ui.NewSignal(part1)
	done := ui.NewSignal(false)
	o := &Options{Reveal: &Reveal{
		Unit:    ByCharacter,
		CatchUp: time.Millisecond,
		Fade:    fade,
	}}
	var v *ViewElement
	tt := ui.NewTester(func() { v = Stream(text, done, o) }, 600, 400)

	for range 30 {
		tt.Advance(20 * time.Millisecond)
	}
	cs := firstCodeState(v.st)
	if cs == nil || len(cs.chunks) == 0 {
		t.Fatal("missing codeState for code block")
	}
	if cs.chunks[0].fading || !cs.chunks[0].ok {
		t.Fatalf("settled code chunk should be cached: fading=%v ok=%v", cs.chunks[0].fading, cs.chunks[0].ok)
	}

	text.Set(part2)
	done.Set(true)
	tt.Frame()
	tt.Advance(20 * time.Millisecond)

	ch := cs.chunks[0]
	if !ch.fading || ch.ok {
		t.Fatalf("streaming new code line should mark chunk fading: fading=%v ok=%v", ch.fading, ch.ok)
	}

	var settledSolid, newLineFading bool
	for _, sp := range ch.spans.Peek() {
		col := style.Resolve(sp.Style).TextColor()
		if strings.Contains(sp.Text, "package") && col.A == 255 {
			settledSolid = true
		}
		if strings.Contains(sp.Text, "return") && col.A > 0 && col.A < 200 {
			newLineFading = true
		}
	}
	if !settledSolid {
		t.Errorf("earlier settled code line should remain solid, spans=%+v", ch.spans.Peek())
	}
	if !newLineFading {
		t.Errorf("newly revealed code line should fade in per span, spans=%+v", ch.spans.Peek())
	}

	for range 30 {
		tt.Advance(20 * time.Millisecond)
	}
	if ch.fading || !ch.ok {
		t.Fatalf("after fade completes chunk should recover cache: fading=%v ok=%v", ch.fading, ch.ok)
	}
	for _, sp := range ch.spans.Peek() {
		if sp.Text != "\n" && sp.Text != " " && style.Resolve(sp.Style).TextColor().A != 255 {
			t.Errorf("after fade completes span %q still transparent: A=%d", sp.Text, style.Resolve(sp.Style).TextColor().A)
		}
	}
	if tt.Timers() > 0 {
		t.Errorf("still has %d timers after code fade completes", tt.Timers())
	}
	assertCleanTester(t, tt)

	// 多 chunk 代码块（>32 行）流式追加新行时，前面的已淡完 chunk 保持缓存不重算。
	var longBuf strings.Builder
	longBuf.WriteString("```go\n")
	for i := range chunkLines + 2 {
		longBuf.WriteString("var x")
		longBuf.WriteString(itoa(i))
		longBuf.WriteString(" = 1\n")
	}
	longPart1 := longBuf.String()
	longPart2 := longPart1 + "var tail = 99\n```"
	longText := ui.NewSignal(longPart1)
	longDone := ui.NewSignal(false)
	var longV *ViewElement
	ttLong := ui.NewTester(func() { longV = Stream(longText, longDone, o) }, 600, 800)
	for range 40 {
		ttLong.Advance(20 * time.Millisecond)
	}
	longText.Set(longPart2)
	longDone.Set(true)
	ttLong.Frame()
	ttLong.Advance(20 * time.Millisecond)
	lcs := firstCodeState(longV.st)
	if lcs == nil || len(lcs.chunks) < 2 {
		t.Fatalf("expected >=2 code chunks, got %+v", lcs)
	}
	if !lcs.chunks[0].ok || lcs.chunks[0].fading {
		t.Errorf("first settled code chunk should stay cached: ok=%v fading=%v", lcs.chunks[0].ok, lcs.chunks[0].fading)
	}
	if lcs.chunks[1].ok || !lcs.chunks[1].fading {
		t.Errorf("last streaming code chunk should be fading: ok=%v fading=%v", lcs.chunks[1].ok, lcs.chunks[1].fading)
	}
	assertCleanTester(t, ttLong)
}

func TestCodeBlockHighlightLimitSkipsTokenize(t *testing.T) {
	line := "func main() { return 42 } // comment\n"
	smallCode := strings.Repeat(line, 4)
	largeCode := strings.Repeat(line, (codeHighlightLimit/len(line))+10)
	if len(largeCode) <= codeHighlightLimit {
		t.Fatalf("test setup error: largeCode len=%d <= %d", len(largeCode), codeHighlightLimit)
	}

	var smallV *ViewElement
	ui.NewTester(func() { smallV = View("```go\n"+smallCode+"```\n", nil) }, 600, 400)
	smallCS := firstCodeState(smallV.st)
	if smallCS == nil || smallCS.plain || len(smallCS.toks) == 0 {
		t.Fatalf("small code block should be highlighted: cs=%+v", smallCS)
	}

	var largeV *ViewElement
	tt := ui.NewTester(func() { largeV = View("```go\n"+largeCode+"```\n", nil) }, 600, 400)
	largeCS := firstCodeState(largeV.st)
	if largeCS == nil {
		t.Fatal("missing codeState for large code block")
	}
	if !largeCS.plain {
		t.Fatal("large code block (>60KB) should set plain=true")
	}
	if len(largeCS.toks) != 0 {
		t.Fatalf("large code block should skip tokenization, got %d token slices", len(largeCS.toks))
	}
	textColor := largeV.st.th.CodeColors.Text
	sawNewline := false
	for _, ch := range largeCS.chunks {
		for _, sp := range ch.spans.Peek() {
			if sp.Text == "\n" {
				sawNewline = true
				continue
			}
			rs := style.Resolve(sp.Style)
			if rs.TextColor() != textColor || rs.FontWeight() != 0 || rs.Italic() {
				t.Fatalf("plain large code span should use plain text style, got %+v (want color %+v)", sp, textColor)
			}
		}
	}
	if !sawNewline {
		t.Error("plain large code block should preserve line breaks")
	}
	if err := tt.Click("Copy code"); err != nil {
		t.Fatalf("clicking Copy on large code block failed: %v", err)
	}
	if got := tt.Clipboard(); got != largeCode {
		t.Errorf("copied large code len=%d, want %d", len(got), len(largeCode))
	}
	assertCleanTester(t, tt)

	src := ui.NewSignal("```go\n" + smallCode)
	var growV *ViewElement
	ttGrow := ui.NewTester(func() { growV = Stream(src, false, &Options{Reveal: &Reveal{Unit: AtOnce}}) }, 600, 400)
	if firstCodeState(growV.st).plain {
		t.Fatal("initially small streaming code block should be highlighted")
	}
	src.Set("```go\n" + largeCode)
	ttGrow.Frame()
	gcs := firstCodeState(growV.st)
	if !gcs.plain || len(gcs.toks) != 0 {
		t.Fatalf("streaming code block past 60KB should drop highlighting: plain=%v toks=%d", gcs.plain, len(gcs.toks))
	}
	assertCleanTester(t, ttGrow)
}

func TestListNestedHeadingFlattened(t *testing.T) {
	thCfg := &Theme{
		FontSize:      14,
		LetterSpacing: 0.012,
		Headings: [6]HeadingStyle{
			{Size: 1.5, Weight: 700, Color: style.RGB(20, 30, 40), Top: 2.0, Bottom: 1.0, LetterSpacing: -0.015},
		},
	}
	o := &Options{Theme: func() *Theme { return thCfg }}
	src := "# Top Title\n\n- # List Title\n\n  After list title\n\n- Normal first\n\n  After normal first\n"
	var v *ViewElement
	tt := ui.NewTester(func() { v = View(src, o) }, 600, 600)
	st := v.st

	topSp := spanText(st, "Top Title")
	listSp := spanText(st, "List Title")
	if topSp == nil || listSp == nil {
		t.Fatalf("missing heading spans: top=%v list=%v", topSp, listSp)
	}
	rTop, rList := style.Resolve(topSp.Style), style.Resolve(listSp.Style)

	if math.Abs(float64(rTop.FontSize()-14*1.5)) > 1e-4 {
		t.Errorf("top heading size = %v, want %v", rTop.FontSize(), 14*1.5)
	}
	if rTop.FontWeight() != 700 {
		t.Errorf("top heading weight = %d, want 700", rTop.FontWeight())
	}
	if wantLS := float32(14 * 1.5 * -0.015); math.Abs(float64(rTop.LetterSpacing()-wantLS)) > 1e-5 {
		t.Errorf("top heading letter spacing = %v, want %v", rTop.LetterSpacing(), wantLS)
	}

	if math.Abs(float64(rList.FontSize()-14)) > 1e-4 && rList.FontSize() != 0 {
		t.Errorf("list heading size = %v, want 14 or inherited 0", rList.FontSize())
	}
	if rList.FontWeight() != 600 {
		t.Errorf("list heading weight = %d, want 600", rList.FontWeight())
	}
	if rList.TextColor() != style.RGB(20, 30, 40) {
		t.Errorf("list heading color = %+v, want heading color %+v", rList.TextColor(), style.RGB(20, 30, 40))
	}
	if wantBodyLS := float32(14 * 0.012); math.Abs(float64(rList.LetterSpacing()-wantBodyLS)) > 1e-5 {
		t.Errorf("list heading letter spacing = %v, want body %v", rList.LetterSpacing(), wantBodyLS)
	}

	rListTitle, ok1 := tt.Find("List Title")
	rAfterListTitle, ok2 := tt.Find("After list title")
	rNormalFirst, ok3 := tt.Find("Normal first")
	rAfterNormal, ok4 := tt.Find("After normal first")
	if !(ok1 && ok2 && ok3 && ok4) {
		t.Fatalf("failed to locate list paragraphs: %v %v %v %v", ok1, ok2, ok3, ok4)
	}
	gapAfterListHeading := rAfterListTitle.Y - (rListTitle.Y + rListTitle.H)
	gapAfterNormalPara := rAfterNormal.Y - (rNormalFirst.Y + rNormalFirst.H)
	if math.Abs(float64(gapAfterListHeading-gapAfterNormalPara)) > 1.5 {
		t.Errorf("list heading kept extra spacing: afterHeading=%v afterNormal=%v", gapAfterListHeading, gapAfterNormalPara)
	}
	assertCleanTester(t, tt)
}

func TestNestedListMarkers(t *testing.T) {
	src := strings.Join([]string{
		"- u0",
		"  - u1",
		"    - u2",
		"      - u3",
		"",
		"1. o0-1",
		"   1. o1-a",
		"      1. o2-i",
		"      2. o2-ii",
		"      3. o2-iii",
		"      4. o2-iv",
		"         1. o3-i",
		"   2. o1-b",
		"2. o0-2",
	}, "\n")
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Background(style.RGB(255, 255, 255)), style.Grow(1)).Children(func() {
			View(src, nil)
		})
	}, 600, 800)
	tt.SetScale(2)
	tt.Frame()
	texts := tt.Texts()
	for _, want := range []string{"1.", "2.", "a.", "b.", "i.", "ii.", "iii.", "iv."} {
		if !tt.HasText(want) {
			t.Errorf("missing ordered list marker %q in %q", want, texts)
		}
	}
	for _, legacy := range []string{"•", "◦", "▪"} {
		if tt.HasText(legacy) {
			t.Errorf("unordered marker should render as vector geometry instead of glyph %q", legacy)
		}
	}
	img := tt.Image()
	measureBullet := func(label string) (w, h int, centerDark bool) {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing list item %q", label)
		}
		const scale = 2
		b := img.Bounds()
		x0 := max(b.Min.X, int(r.X*scale)-48)
		x1 := max(x0, int(r.X*scale)-4)
		y0 := max(b.Min.Y, int(r.Y*scale))
		y1 := min(b.Max.Y, int((r.Y+r.H)*scale))
		isInk := func(x, y int) bool {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			return cr>>8 < 235 || cg>>8 < 235 || cb>>8 < 235
		}
		minX, maxX := x1, x0-1
		minY, maxY := y1, y0-1
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if isInk(x, y) {
					minX, maxX = min(minX, x), max(maxX, x)
					minY, maxY = min(minY, y), max(maxY, y)
				}
			}
		}
		if maxX < minX || maxY < minY {
			t.Fatalf("no geometric bullet rendered to the left of %q (scan=%v)", label, image.Rect(x0, y0, x1, y1))
		}
		return maxX - minX + 1, maxY - minY + 1, isInk((minX+maxX)/2, (minY+maxY)/2)
	}
	w0, h0, solid0 := measureBullet("u0")
	if w0 < 7 || h0 < 7 || !solid0 {
		t.Errorf("depth-0 bullet should be solid disc >=7px@2x, got %dx%d solid=%v", w0, h0, solid0)
	}
	w1, h1, solid1 := measureBullet("u1")
	if w1 < 7 || h1 < 7 || solid1 {
		t.Errorf("depth-1 bullet should be hollow circle >=7px@2x, got %dx%d solid=%v", w1, h1, solid1)
	}
	w2, h2, solid2 := measureBullet("u2")
	w3, h3, solid3 := measureBullet("u3")
	if w2 < 6 || h2 < 6 || !solid2 || !solid3 || math.Abs(float64(w2-w3)) > 1 || math.Abs(float64(h2-h3)) > 1 {
		t.Errorf("depth-2/3 bullets should be matching solid squares >=6px@2x, got d2=%dx%d(%v) d3=%dx%d(%v)",
			w2, h2, solid2, w3, h3, solid3)
	}
	assertCleanTester(t, tt)

	for n, want := range map[int]string{
		0: "0", 1: "a", 26: "z", 27: "aa", 28: "ab", 52: "az", 53: "ba",
	} {
		if got := lowerAlpha(n); got != want {
			t.Errorf("lowerAlpha(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{
		0: "0", 1: "i", 4: "iv", 8: "viii", 9: "ix", 14: "xiv", 42: "xlii", 1994: "mcmxciv", 4000: "4000",
	} {
		if got := lowerRoman(n); got != want {
			t.Errorf("lowerRoman(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestThemeLetterSpacing(t *testing.T) {
	src := "# Heading\n\nBody text with `inlineCode`.\n\n```go\nconst x = 1\n```\n"
	oSpaced := &Options{Theme: func() *Theme {
		return &Theme{
			FontSize:      16,
			LetterSpacing: 0.2,
			Headings:      [6]HeadingStyle{{Size: 1.5, LetterSpacing: -0.05}},
		}
	}}
	oPlain := &Options{Theme: func() *Theme {
		return &Theme{
			FontSize: 16,
			Headings: [6]HeadingStyle{{Size: 1.5}},
		}
	}}

	var vSpaced, vPlain *ViewElement
	ttSpaced := ui.NewTester(func() { vSpaced = View(src, oSpaced) }, 800, 400)
	ttPlain := ui.NewTester(func() { vPlain = View(src, oPlain) }, 800, 400)
	stSpaced, stPlain := vSpaced.st, vPlain.st

	bodySp := spanText(stSpaced, "Body text with ")
	codeSp := spanText(stSpaced, "inlineCode")
	headSp := spanText(stSpaced, "Heading")
	plainBodySp := spanText(stPlain, "Body text with ")
	if bodySp == nil || codeSp == nil || headSp == nil || plainBodySp == nil {
		t.Fatalf("missing spans: body=%v code=%v head=%v plainBody=%v", bodySp, codeSp, headSp, plainBodySp)
	}

	rBody, rCode, rHead, rPlain := style.Resolve(bodySp.Style), style.Resolve(codeSp.Style), style.Resolve(headSp.Style), style.Resolve(plainBodySp.Style)
	if want := float32(16 * 0.2); math.Abs(float64(rBody.LetterSpacing()-want)) > 1e-4 {
		t.Errorf("body span spacing = %v, want %v", rBody.LetterSpacing(), want)
	}
	if rCode.LetterSpacing() != 0 {
		t.Errorf("inline code span should disable letter spacing: %v", rCode.LetterSpacing())
	}
	if want := float32(16 * 1.5 * -0.05); math.Abs(float64(rHead.LetterSpacing()-want)) > 1e-4 {
		t.Errorf("heading span spacing = %v, want %v", rHead.LetterSpacing(), want)
	}
	if rPlain.LetterSpacing() != 0 {
		t.Errorf("zero Theme.LetterSpacing should leave span untracked: %v", rPlain.LetterSpacing())
	}

	measureWidth := func(st *viewState) float32 {
		var w float32
		for _, n := range st.elems {
			if n.row == nil || n.row.pass != st.pass || n.row.key.kind != parser.Paragraph {
				continue
			}
			for _, pc := range n.row.para.Pieces {
				for _, sp := range pc.Spans {
					w += st.c.ShapeText(sp.Text, sp.Style, 0).Width
				}
			}
		}
		return w
	}
	bodyWSpaced := measureWidth(stSpaced)
	bodyWPlain := measureWidth(stPlain)
	if bodyWSpaced <= bodyWPlain+10 {
		t.Errorf("tracked body should be wider than plain body: spaced=%v plain=%v", bodyWSpaced, bodyWPlain)
	}
	rCodeSpaced, ok3 := ttSpaced.Find("const x = 1")
	rCodePlain, ok4 := ttPlain.Find("const x = 1")
	if !(ok3 && ok4) {
		t.Fatalf("failed to find code elements: %v %v", ok3, ok4)
	}
	if math.Abs(float64(rCodeSpaced.W-rCodePlain.W)) > 0.5 {
		t.Errorf("code block width should ignore body LetterSpacing: spaced=%v plain=%v", rCodeSpaced.W, rCodePlain.W)
	}
	assertCleanTester(t, ttSpaced)
	assertCleanTester(t, ttPlain)
}

func TestTableMeasureAndRenderCellStreaming(t *testing.T) {
	const fade = 300 * time.Millisecond
	text := ui.NewSignal("| Name | Value |\n|---|---|\n| item | 1")
	done := ui.NewSignal(false)

	var lastWidths []float32
	var lastStreaming bool
	var v *ViewElement

	o := &Options{
		Reveal: &Reveal{
			Unit:    ByCharacter,
			CatchUp: time.Millisecond,
			Fade:    fade,
		},
		Block: func(d *parser.Document, i int) bool {
			b := d.Block(i)
			if b.Kind != parser.Table {
				return false
			}
			lastStreaming = StreamingActive()
			lastWidths = make([]float32, len(b.Align))
			ui.Column().Children(func() {
				for r := i + 1; r < b.Next; r = d.Block(r).Next {
					rb := d.Block(r)
					ui.Row().Children(func() {
						k := 0
						for cell := r + 1; cell < rb.Next && k < len(lastWidths); cell = d.Block(cell).Next {
							w := MeasureCell(cell, rb.Header)
							lastWidths[k] = max(lastWidths[k], w)
							RenderCell(cell, rb.Header, style.Start, false)
							k++
						}
					})
				}
			})
			return true
		},
	}

	tt := ui.NewTester(func() { v = Stream(text, done, o) }, 800, 400)

	tt.Advance(20 * time.Millisecond)
	if len(lastWidths) != 2 || lastWidths[1] <= 0 {
		t.Fatalf("initial measured widths invalid: %v", lastWidths)
	}
	if !lastStreaming {
		t.Error("StreamingActive should be true while table is streaming/fading")
	}
	w1 := lastWidths[1]

	for range 25 {
		tt.Advance(20 * time.Millisecond)
	}
	text.Set("| Name | Value |\n|---|---|\n| item | 12345678901234567890 |")
	tt.Frame()
	tt.Advance(20 * time.Millisecond)

	w2 := lastWidths[1]
	if w2 <= w1+30 {
		t.Fatalf("MeasureCell did not re-measure grown streaming cell: w1=%v w2=%v", w1, w2)
	}

	sawFadingCell := false
	for _, n := range v.st.elems {
		if n.row == nil || n.row.pass != v.st.pass || n.row.key.kind != parser.TableCell {
			continue
		}
		for _, pc := range n.row.para.Pieces {
			for _, sp := range pc.Spans {
				col := style.Resolve(sp.Style).TextColor()
				if col.IsSet() && col.A > 0 && col.A < 220 {
					sawFadingCell = true
				}
			}
		}
	}
	if !sawFadingCell {
		t.Error("expected newly streamed table cell spans to fade in via RenderCell")
	}

	done.Set(true)
	tt.Frame()
	for range 25 {
		tt.Advance(20 * time.Millisecond)
	}
	if lastStreaming {
		t.Error("StreamingActive should turn false once table finishes revealing and fading")
	}
	if !tt.HasText("12345678901234567890") {
		t.Errorf("final table cell text missing in %q", tt.Texts())
	}
	assertCleanTester(t, tt)
}
