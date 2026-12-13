package markdown

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func inlineSpans(st *viewState) []ui.Span {
	var spans []ui.Span
	for _, n := range st.elems {
		if n.row == nil || n.row.pass != st.pass {
			continue
		}
		for _, piece := range n.row.para.Pieces {
			spans = append(spans, piece.Spans...)
		}
	}
	return spans
}

func spanText(st *viewState, text string) *ui.Span {
	spans := inlineSpans(st)
	for i := range spans {
		if spans[i].Text == text {
			return &spans[i]
		}
	}
	return nil
}

func TestInlineHTMLPolishStyles(t *testing.T) {
	th := &Theme{
		Deleted:     style.RGB(180, 20, 30),
		Mark:        style.RGB(250, 220, 80),
		Kbd:         style.RGB(230, 230, 230),
		KbdPaddingX: 4,
	}
	o := &Options{Theme: func() *Theme { return th }}
	var v *ViewElement
	tt := ui.NewTester(func() {
		v = View("<del>gone</del> <mark>marked</mark> <sup>2</sup> <sub>n</sub> <kbd>Cmd</kbd>", o)
	}, 600, 120)
	st := v.st

	gone := spanText(st, "gone")
	marked := spanText(st, "marked")
	sup := spanText(st, "2")
	sub := spanText(st, "n")
	kbd := spanText(st, "Cmd")
	if gone == nil || marked == nil || sup == nil || sub == nil || kbd == nil {
		t.Fatalf("missing styled spans: %v", inlineSpans(st))
	}
	rg := style.Resolve(gone.Style)
	if !rg.Strikethrough() || rg.TextColor() != th.Deleted {
		t.Errorf("deleted span = %+v", *gone)
	}
	rm := style.Resolve(marked.Style)
	if rm.Background() != th.Mark || rm.Radius() == 0 || rm.Padding().Left == 0 {
		t.Errorf("mark span = %+v", *marked)
	}
	rsup := style.Resolve(sup.Style)
	if rsup.BaselineShift() <= 0 || rsup.FontSize() >= st.th.FontSize {
		t.Errorf("sup span = %+v", *sup)
	}
	rsub := style.Resolve(sub.Style)
	if rsub.BaselineShift() >= 0 || rsub.FontSize() >= st.th.FontSize {
		t.Errorf("sub span = %+v", *sub)
	}
	rkbd := style.Resolve(kbd.Style)
	if rkbd.Background() != th.Kbd || rkbd.FontSize() >= st.th.FontSize || rkbd.Padding().Left != th.KbdPaddingX {
		t.Errorf("kbd span = %+v", *kbd)
	}
	assertCleanTester(t, tt)
}

func TestStripEmojiOnlyChangesOrdinaryText(t *testing.T) {
	src := "🤖 ready 🎉\nnext → ✓ `keep 🎉` [docs 🎉](https://example.com/🎉)"
	o := &Options{StripEmoji: true}
	var v *ViewElement
	tt := ui.NewTester(func() {
		v = View(src, o)
	}, 700, 160)
	st := v.st
	var got strings.Builder
	for _, span := range inlineSpans(st) {
		got.WriteString(span.Text)
	}
	if strings.Contains(got.String(), "🤖") || strings.Count(got.String(), "🎉") != 1 {
		t.Fatalf("ordinary text retained emoji: %q", got.String())
	}
	if !strings.Contains(got.String(), "keep 🎉") || !strings.Contains(got.String(), "docs") {
		t.Fatalf("代码或链接正文显示异常：%q", got.String())
	}
	linkFound := false
	for _, in := range st.doc.Inlines(1) {
		if in.Dest == "https://example.com/🎉" {
			linkFound = true
		}
	}
	if !linkFound {
		t.Fatal("清理可见文字不应改写链接目的地")
	}
	if !strings.Contains(got.String(), "→") || !strings.Contains(got.String(), "✓") {
		t.Fatalf("typographic symbols were stripped: %q", got.String())
	}
	assertCleanTester(t, tt)
}

func TestHeadingInlineCodeUsesHeadingScale(t *testing.T) {
	var v *ViewElement
	tt := ui.NewTester(func() {
		v = View("# **title** `code`", nil)
	}, 500, 100)
	st := v.st
	title := spanText(st, "title")
	code := spanText(st, "code")
	if title == nil || code == nil {
		t.Fatalf("missing heading spans: %v", inlineSpans(st))
	}
	if got := int(style.Resolve(title.Style).FontWeight()); got != st.th.Headings[0].Weight {
		t.Errorf("heading strong weight = %d, want %d", got, st.th.Headings[0].Weight)
	}
	want := st.th.FontSize * st.th.Headings[0].Size * 0.85
	if got := style.Resolve(code.Style).FontSize(); got != want {
		t.Errorf("heading code size = %v, want %v", got, want)
	}
	assertCleanTester(t, tt)
}

func TestHardBreaksOptionRendersSoftBreakAsNewline(t *testing.T) {
	src := "line one\nline two\nline three"
	var softBox, hardBox ui.Element
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(600)).Children(func() {
			softBox = ui.Box().Style(style.Width(style.Fill)).Children(func() { View(src, &Options{HardBreaks: false}) })
			hardBox = ui.Box().Style(style.Width(style.Fill)).Children(func() { View(src, &Options{HardBreaks: true}) })
		})
	}, 600, 300)
	tt.Frame()
	if !(hardBox.Bounds().H > softBox.Bounds().H*2.2) {
		t.Fatalf("HardBreaks=true 应将三行软换行渲染为三行高度：softH=%.1f hardH=%.1f", softBox.Bounds().H, hardBox.Bounds().H)
	}
	assertCleanTester(t, tt)
}

func TestKbdBorderObjectCodeRadiusAndFileLinkEllipsis(t *testing.T) {
	th := &Theme{
		FontSize:         14,
		CodeRadius:       6,
		Kbd:              style.RGB(240, 240, 240),
		KbdBorder:        style.RGB(200, 200, 200),
		KbdRadius:        6,
		FileLinkMaxWidth: 12,
	}
	var v *ViewElement
	opts := &Options{
		Theme: func() *Theme { return th },
		FileLink: func(dest, label string) (FileLink, bool) {
			return FileLink{Label: "very_long_filename_for_file_chip_ellipsis_check.go", Line: ":42"}, true
		},
	}
	src := "Press <kbd>Cmd</kbd> with `code_val` and [x](foo.go)."
	tt := ui.NewTester(func() { v = View(src, opts) }, 700, 160)
	tt.Frame()

	codeSp := spanText(v.st, "code_val")
	if codeSp == nil || style.Resolve(codeSp.Style).Radius() != 6 {
		t.Fatalf("行内代码应使用 CodeRadius=6，got=%+v", codeSp)
	}
	paraRow := v.st.root.kids.Peek()[0]
	if len(paraRow.para.Objects) == 0 {
		t.Fatalf("设置 KbdBorder 时 <kbd> 应渲染为自绘键帽 InlineObject")
	}
	copied := v.st.copyText([]ui.SelectedText{{Element: paraRow.textEl, Text: paraPlainText(&paraRow.para), Start: 0, End: paraRow.para.Runes}})
	if !strings.Contains(copied, "Cmd") {
		t.Fatalf("实体键帽纯文本复制应完整保留按键字符 Cmd，got=%q", copied)
	}
	if !tt.HasText(":42") || !tt.HasText("…") {
		t.Fatalf("超长文件签应截断文件名并完整保留行号 :42，texts=%q", tt.Texts())
	}
	assertCleanTester(t, tt)
}

func TestFileLinkUnderlineHoverAndTaskCheckboxRadius(t *testing.T) {
	th := &Theme{
		FontSize:       14,
		LineHeight:     1.6,
		Link:           style.RGB(51, 156, 255),
		LinkUnderline:  0.4,
		Checkbox:       style.RGB(62, 207, 142),
		CheckboxBorder: style.RGB(200, 200, 200),
		CheckboxRadius: 6,
		CheckboxSize:   13,
	}
	var v *ViewElement
	opts := &Options{
		Theme: func() *Theme { return th },
		FileLink: func(dest, label string) (FileLink, bool) {
			if dest == "chip.go" {
				return FileLink{Label: "chip.go", Line: ":9"}, true
			}
			return FileLink{}, false
		},
	}
	src := "[chip.go](chip.go)\n\n[web](https://example.com)\n\n- [x] done task\n"
	tt := ui.NewTester(func() {
		ui.Current().Root().Style(style.Background(style.RGB(255, 255, 255)))
		v = View(src, opts)
	}, 640, 220)
	tt.Frame()

	// 1. 核对文件签具备 pieceFileLink 标记且 :9 行号使用淡化强调色 + tnum。
	paraRow := v.st.root.kids.Peek()[0]
	var foundFileChip bool
	for _, pc := range paraRow.pieces.Peek() {
		if pc.kind&pieceFileLink != 0 {
			foundFileChip = true
			spans := pc.spans.Peek()
			if len(spans) < 2 || spans[1].Text != ":9" {
				t.Fatalf("文件签应拆出独立行号 span，got=%+v", spans)
			}
			if gotCol := style.Resolve(spans[1].Style).TextColor(); gotCol != th.Link.Alpha(0.7) {
				t.Fatalf("文件签行号应使用 0.7 透明度强调色，got=%+v want=%+v", gotCol, th.Link.Alpha(0.7))
			}
		}
	}
	if !foundFileChip {
		t.Fatalf("文件签未打上 pieceFileLink 标记")
	}

	// 2. 像素验证：普通外链静止态有淡下划线，文件签静止态无下划线、悬停后浮现蓝色下划线。
	chipRect, ok := tt.Find("chip.go:9")
	if !ok {
		t.Fatalf("找不到文件签 chip.go:9，texts=%q", tt.Texts())
	}
	webRect, ok := tt.Find("web")
	if !ok {
		t.Fatalf("找不到普通外链 web，texts=%q", tt.Texts())
	}
	sampleBlueUnderline := func(rect ui.Rect) int {
		img := tt.Image()
		b := img.Bounds()
		x0 := max(b.Min.X, int(rect.X)+1)
		x1 := min(b.Max.X, int(rect.X)+80)
		// 下划线位于文字基线下 3px（约在 22.4px 行框的 y=18..22 区域）。
		y0 := max(b.Min.Y, int(rect.Y+rect.H)-4)
		y1 := min(b.Max.Y, int(rect.Y+rect.H)+2)
		hits := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				if bl>>8 > (r>>8)+20 && bl>>8 > 140 && g>>8 > 100 {
					hits++
				}
			}
		}
		return hits
	}
	restBlue := sampleBlueUnderline(chipRect)
	webRestBlue := sampleBlueUnderline(webRect)
	if webRestBlue <= restBlue {
		t.Fatalf("普通外链静止态应比无下划线文件签多出下划线像素：webRestBlue=%d restBlue=%d", webRestBlue, restBlue)
	}
	tt.MoveTo(ui.Point{X: chipRect.X + 18, Y: chipRect.Y + chipRect.H/2})
	tt.Frame()
	hoverBlue := sampleBlueUnderline(chipRect)
	if hoverBlue <= restBlue+20 {
		t.Fatalf("文件签悬停态应浮现 1px 蓝色下划线：restBlue=%d hoverBlue=%d rect=%+v", restBlue, hoverBlue, chipRect)
	}

	// 3. 验证任务复选框使用 6px 圆角（13x13 框内为绿色、最外角像素保持白色圆角裁切）。
	if v.st.th.CheckboxRadius != 6 {
		t.Fatalf("CheckboxRadius 应解析为 6，got=%v", v.st.th.CheckboxRadius)
	}
	cbRect, ok := tt.Find("done task")
	if !ok {
		t.Fatalf("找不到任务复选框 done task")
	}
	if cbRect.W != 13 || cbRect.H != 13 {
		t.Fatalf("任务复选框尺寸应为 13x13，got=%+v", cbRect)
	}
	img := tt.Image()
	b := img.Bounds()
	greenPixels := 0
	for y := max(b.Min.Y, int(cbRect.Y)); y < min(b.Max.Y, int(cbRect.Y+cbRect.H)); y++ {
		for x := max(b.Min.X, int(cbRect.X)); x < min(b.Max.X, int(cbRect.X+cbRect.W)); x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			if g>>8 > (r>>8)+40 && g>>8 > 150 && bl>>8 < 180 {
				greenPixels++
			}
		}
	}
	if greenPixels < 40 {
		t.Fatalf("任务复选框内部应渲染绿色勾选底色，greenPixels=%d cbRect=%+v", greenPixels, cbRect)
	}
	// 检查左上角最外像素（x0, y0）被 6px 圆角裁切为底色白，不是直角绿色。
	cr, cg, cbl, _ := img.At(int(cbRect.X), int(cbRect.Y)).RGBA()
	if cr>>8 < 230 || cg>>8 < 230 || cbl>>8 < 230 {
		t.Fatalf("6px 圆角任务复选框左上角像素应保持底色白，实际 rgb=(%d,%d,%d)", cr>>8, cg>>8, cbl>>8)
	}
	assertCleanTester(t, tt)
}
