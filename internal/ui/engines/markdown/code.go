// code.go 负责 Markdown 代码块的增量词法高亮、60KB 纯文本降级、流式分块淡入与 1.0 Retained 渲染。
package markdown

import (
	"plume/internal/ui/tokens/theme"
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/ui/atoms/layout"
)

// CodeBlockView 是传递给 Options.CodeBlock 与 Options.Code 的代码块视图句柄。
// 回调在代码块挂载时仅运行一次；请在绑定中读取 Code()、Open()、LineCount() 跟踪流式变化。
type CodeBlockView struct {
	Language, Info string
	// TabSize 指定代码块中制表符的列宽（<= 0 时默认 4 列），可在 CodeBlock / Code 钩子构建正文前设置。
	TabSize float32
	st      *viewState
	r       *blockRow
	cs      *codeState
}

func (b *CodeBlockView) tabSize() float32 {
	if b.TabSize > 0 {
		return b.TabSize
	}
	return 4
}

// Code 返回代码块全部文本（行尾带换行符）；在绑定中调用会自动订阅流式变更。
func (b *CodeBlockView) Code() string { return b.cs.text.Get() }

// Open 报告代码围栏是否尚未闭合；在绑定中调用会自动订阅闭合事件。
func (b *CodeBlockView) Open() bool { return b.cs.open.Get() }

// LineCount 返回当前代码块的行数；在绑定中调用会自动订阅行数增长。
func (b *CodeBlockView) LineCount() int { return b.cs.lineCount.Get() }

// Line 返回第 k 行代码文本（不含换行符），按需读取避免拼接整块字符串。
func (b *CodeBlockView) Line(k int) string {
	_ = b.cs.lineCount.Get()
	if k < 0 || k >= len(b.cs.lines) {
		return ""
	}
	return b.cs.lines[k]
}

// SourceLine 返回代码块在 Markdown 源码中的 1-based 起始行号（围栏首行或缩进代码首行）。
func (b *CodeBlockView) SourceLine() int { return lineAt(b.st.doc.Source(), b.r.key.start) }

type codeState struct {
	lang                            string
	tok                             editor.Tokenizer
	lines                           []string
	offs, pads                      []int
	ends                            []uint64
	toks                            [][]editor.Token
	chunks                          []*codeChunk
	plain                           bool
	docVersion                      uint64
	blockStart, blockEnd, lineCache int
	list                            *ui.Signal[[]*codeChunk]
	text                            *ui.Signal[string]
	open, copied                    *ui.Signal[bool]
	lineCount                       *ui.Signal[int]
}

type codeChunk struct {
	spans      *ui.Signal[[]ui.Span]
	n          int
	ok, fading bool
}

const (
	chunkLines         = 32
	codeHighlightLimit = 60_000
)

func (st *viewState) syncCode(r *blockRow, j int) {
	d, b := st.doc, st.doc.Block(j)
	cs, lang := r.code, b.Language()
	langChanged := cs == nil || cs.lang != lang
	if langChanged {
		if cs == nil {
			cs = &codeState{
				list: ui.NewSignalFunc[[]*codeChunk](nil, slices.Equal), text: ui.NewSignal(""),
				open: ui.NewSignal(false), lineCount: ui.NewSignal(0), copied: ui.NewSignal(false),
			}
			r.code = cs
		}
		cs.lang, cs.tok, cs.docVersion = lang, nil, 0
		cs.lines = cs.lines[:0]
		cs.offs = cs.offs[:0]
		cs.pads = cs.pads[:0]
		cs.ends = cs.ends[:0]
		cs.toks = cs.toks[:0]
		for _, ch := range cs.chunks {
			ch.ok = false
		}
		if l := codeLanguage(lang); l != nil && lang != "" {
			cs.tok = l.Tokenizer
		}
	}
	n := d.LineCount(j)
	themeChanged := r.themeRev != st.themeRev
	if themeChanged {
		r.themeRev = st.themeRev
		for _, ch := range cs.chunks {
			ch.ok = false
		}
	}
	sameRange := !langChanged && !themeChanged && cs.docVersion != 0 && cs.blockStart == b.Start && cs.blockEnd == b.End && cs.lineCache == n
	if sameRange && cs.open.Peek() == b.Open && st.fade == nil && !anyChunkDirty(cs.chunks) {
		return
	}
	if !sameRange {
		cs.text.Set(d.Lines(j))
		cs.lineCount.Set(n)
	}
	cs.open.Set(b.Open)
	st.highlight(cs, j, n)
}

func anyChunkDirty(chunks []*codeChunk) bool {
	for _, ch := range chunks {
		if !ch.ok || ch.fading {
			return true
		}
	}
	return false
}

func (st *viewState) highlight(cs *codeState, i, n int) {
	d, b := st.doc, st.doc.Block(i)
	wantChunks := max((n+chunkLines-1)/chunkLines, 1)
	if cs.docVersion != 0 && cs.blockStart == b.Start && cs.blockEnd == b.End && cs.lineCache == n && len(cs.chunks) == wantChunks {
		st.rebuildDirtyCodeChunks(cs, n)
		return
	}
	src := d.Source()
	k0, totalBytes, samePrefix := 0, 0, true
	for k := 0; k < n; k++ {
		line, off := d.Line(i, k)
		if k > 0 {
			totalBytes++
		}
		totalBytes += len(line)
		if samePrefix {
			if k < len(cs.lines) && line == cs.lines[k] && off == cs.offs[k] {
				k0++
			} else {
				samePrefix = false
			}
		}
	}
	plain := totalBytes > codeHighlightLimit
	plainChanged := plain != cs.plain
	if plainChanged {
		cs.plain, k0 = plain, 0
	}
	contentChanged := k0 < n || len(cs.lines) != n || plainChanged
	if contentChanged {
		cs.lines, cs.offs, cs.pads = cs.lines[:k0], cs.offs[:k0], cs.pads[:k0]
		state := uint64(0)
		if plain {
			cs.ends, cs.toks = cs.ends[:0], cs.toks[:0]
		} else {
			cs.ends, cs.toks = cs.ends[:k0], cs.toks[:k0]
			if k0 > 0 {
				state = cs.ends[k0-1]
			}
		}
		for k := k0; k < n; k++ {
			line, off := d.Line(i, k)
			cs.lines = append(cs.lines, line)
			cs.offs = append(cs.offs, off)
			cs.pads = append(cs.pads, linePad(src, line, off))
			if !plain {
				var toks []editor.Token
				if cs.tok != nil {
					toks, state = cs.tok.Tokenize(line, state, nil)
				}
				cs.ends = append(cs.ends, state)
				cs.toks = append(cs.toks, toks)
			}
		}
	}
	for len(cs.chunks) < wantChunks {
		cs.chunks = append(cs.chunks, &codeChunk{spans: ui.NewSignalFunc[[]ui.Span](nil, nil)})
	}
	cs.chunks = cs.chunks[:wantChunks]
	if contentChanged {
		for k := k0 / chunkLines; k < wantChunks; k++ {
			cs.chunks[k].ok = false
		}
	}
	cs.docVersion = max(st.docVersion, 1)
	cs.blockStart, cs.blockEnd, cs.lineCache = b.Start, b.End, n
	st.rebuildDirtyCodeChunks(cs, n)
	if !slices.Equal(cs.list.Peek(), cs.chunks) {
		cs.list.Set(slices.Clone(cs.chunks))
	}
}

func (st *viewState) rebuildDirtyCodeChunks(cs *codeState, n int) {
	ct := st.th.CodeColors
	fallback := ct.Text
	if !fallback.IsSet() {
		fallback = st.th.Text
	}
	fade := st.fade
	for k, ch := range cs.chunks {
		if ch.ok && !ch.fading && (fade == nil || !chunkFading(cs.lines, cs.offs, cs.pads, chunkLines, k, n, fade)) {
			continue
		}
		first, last := k*chunkLines, min((k+1)*chunkLines, n)
		buf := make([]ui.Span, 0, codeChunkSpanCap(cs, first, last))
		fading := false
		for l := first; l < last; l++ {
			if l > first {
				buf = append(buf, ui.Span{Text: "\n"})
			}
			line, off, pad := cs.lines[l], cs.offs[l], cs.pads[l]
			start := 0
			if !cs.plain && l < len(cs.toks) {
				for _, t := range cs.toks[l] {
					if end := min(t.End, len(line)); end > start {
						tokCol := ct.TokenColor(t.Kind)
						spStyle := style.TextColor(tokCol)
						if ts := ct.Tokens[t.Kind]; ts.Bold {
							spStyle = style.Of(spStyle, style.FontWeight(style.Semibold))
						} else if ts.Italic {
							spStyle = style.Of(spStyle, style.Italic(true))
						}
						var f bool
						buf, f = appendCodeSpan(buf, ui.Span{Text: line[start:end], Style: spStyle}, off, start, pad, fade, tokCol)
						fading = fading || f
					}
					start = max(start, min(t.End, len(line)))
				}
			}
			if start < len(line) {
				var f bool
				buf, f = appendCodeSpan(buf, ui.Span{Text: line[start:], Style: style.TextColor(ct.Text)}, off, start, pad, fade, fallback)
				fading = fading || f
			}
		}
		if len(buf) == 0 {
			buf = append(buf, ui.Span{Text: " "})
		}
		ch.n, ch.fading, ch.ok = last-first, fading, !fading
		ch.spans.Set(buf)
	}
}

func codeChunkSpanCap(cs *codeState, first, last int) int {
	n := 1
	for l := first; l < last; l++ {
		if !cs.plain && l < len(cs.toks) {
			n += len(cs.toks[l])
		}
		n += 2
	}
	return n
}

func (st *viewState) codeBlock(r *blockRow) {
	b := st.doc.Block(r.i)
	cb := &CodeBlockView{Language: b.Language(), Info: b.Info(), st: st, r: r, cs: r.code}
	if f := st.o.Code[cb.Language]; f != nil {
		f(cb)
		return
	}
	if st.o.CodeBlock != nil {
		st.o.CodeBlock(cb)
		return
	}
	DefaultCodeBlock(cb)
}

// DefaultCodeBlock 构建默认代码块卡片：语言标签、复制按钮与高亮代码正文。
func DefaultCodeBlock(b *CodeBlockView) ui.Element {
	st, th := b.st, &b.st.th
	box := ui.Column().Direction(ui.LeftToRight).Style(
		style.Background(st.themeColor(func(t *Theme) style.Color { return t.CodeBlockBackground })),
		style.BorderWidth(1),
		style.BorderColor(st.themeColor(func(t *Theme) style.Color { return t.CodeBlockBorder })),
		style.Radius(th.CodeBlockRadius), style.Overflow(style.Clip), style.AlignSelf(style.Stretch), style.Width(style.Fill),
	).Role(ui.RoleGroup).Label(codeLabel(b.Language))
	return box.Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Padding(th.Em(0.35), th.Em(0.4), 0, th.Em(th.CodeBlockPadding))).Children(func() {
			ui.Text(b.Language).Style(style.FontSize(th.Em(0.8)), style.TextColor(st.mutedColor())).Unselectable()
			ui.Spacer()
			b.CopyButton()
		})
		b.Body()
	})
}

func codeLabel(lang string) string {
	if lang == "" {
		return "Code"
	}
	return "Code, " + lang
}

var (
	copyIcon  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3"><rect x="5.5" y="5.5" width="8" height="8" rx="1.6"/><path d="M10.5 3.6V3.2A1.7 1.7 0 0 0 8.8 1.5H4.2A1.7 1.7 0 0 0 2.5 3.2v4.6a1.7 1.7 0 0 0 1.7 1.7h.4"/></svg>`))
	checkIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-7"/></svg>`))
)

// CopyButton 构建代码块复制按钮：代码围栏未闭合时禁用，点击后 2 秒内显示已复制反馈。
func (b *CodeBlockView) CopyButton() ui.Element {
	c, st, th, cs := ui.Current(), b.st, &b.st.th, b.cs
	btn := ui.Row().Style(
		style.Align(style.Center), style.Padding(th.Em(0.2), th.Em(0.45)), style.Radius(5), style.Gap(th.Em(0.3)),
		style.Cursor(theme.ControlCursor()), style.TextColor(st.mutedColor()), style.FontSize(th.Em(0.8)),
		style.Dynamic(func() style.Attr {
			st.watchTheme()
			return style.Hover(style.Background(st.th.Text.Alpha(0.08)))
		}),
		style.Disabled(style.Opacity(0.5), style.Background(style.Transparent)),
	).Role(ui.RoleButton).Label(func() string { return stringsForLocale(c.Locale()).CopyCode() }).Focusable().Disabled(cs.open)
	var cancel func()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	btn.OnClick(func() {
		c.WriteClipboard(cs.text.Peek())
		cs.copied.Set(true)
		if cancel != nil {
			cancel()
		}
		cancel = c.After(2*time.Second, func() { cs.copied.Set(false) })
	})
	return btn.Children(func() {
		size := th.Em(0.95)
		ui.Show(cs.copied, func() { ui.Icon(checkIcon).Style(style.Width(size), style.Height(size)) },
			func() { ui.Icon(copyIcon).Style(style.Width(size), style.Height(size)) })
		// 文案在绑定里按当前语言取，切语言时原地更新，不触发整窗视图重建。
		ui.Text(func() string {
			tx := stringsForLocale(c.Locale())
			if cs.copied.Get() {
				return tx.Copied()
			}
			return tx.Copy()
		})
	})
}

// Body 构建高亮可选中的代码块正文；未启用 Options.WrapCode 时支持原生横向滚动物理。
func (b *CodeBlockView) Body() ui.Element {
	pad := b.st.th.Em(b.st.th.CodeBlockPadding)
	size := b.st.th.Em(b.st.th.CodeSize)
	return b.bodyEdges(size, size*0.25, pad, pad, pad, true)
}

// BodyWithFontSize 使用独立绝对字号构建代码块正文，不改变行内代码使用的 Theme.CodeSize。
func (b *CodeBlockView) BodyWithFontSize(fontSize float32) ui.Element {
	pad := fontSize * b.st.th.CodeBlockPadding
	return b.bodyEdges(fontSize, fontSize*0.25, pad, pad, pad, true)
}

// BodyWithPadding 使用独立字号与四边内边距构建全宽撑满的代码块正文，供带自定义顶栏的代码块卡片复用。
func (b *CodeBlockView) BodyWithPadding(fontSize, padTop, padRight, padBottom, padLeft float32) ui.Element {
	return b.bodyEdges(fontSize, padTop, padRight, padBottom, padLeft, true)
}

func (b *CodeBlockView) bodyEdges(fontSize, padTop, padRight, padBottom, padLeft float32, stretch bool) ui.Element {
	st := b.st
	wrapMemo := ui.NewMemo(func() bool {
		st.watchTheme()
		if st.th.CodeWrapSet {
			return st.th.CodeWrap
		}
		return st.o.WrapCode
	})
	makeBase := func() style.Attr {
		th := &st.th
		base := style.Of(
			style.Font(th.CodeFont), style.FontSize(fontSize),
			style.LineHeight(th.CodeLineHeight), style.LetterSpacing(0), style.TabSize(b.tabSize()),
		)
		if stretch {
			return style.Of(base, style.AlignSelf(style.Stretch))
		}
		return style.Of(base, style.MinWidth(0), style.Shrink(1))
	}
	outer := ui.Box().Direction(ui.LeftToRight).Style(style.AlignSelf(style.Stretch), style.Width(style.Fill), style.MinWidth(0))
	outer.Children(func() {
		ui.DynamicOn(wrapMemo.Get, func(wrap bool) {
			b.buildBodyInner(makeBase, padTop, padRight, padBottom, padLeft, wrap)
		})
	})
	return outer
}

func (b *CodeBlockView) buildBodyInner(makeBase func() style.Attr, padTop, padRight, padBottom, padLeft float32, wrap bool) ui.Element {
	st := b.st
	if wrap {
		return ui.Column().Direction(ui.LeftToRight).Style(style.Width(style.Fill), style.Dynamic(func() style.Attr {
			st.watchTheme()
			return makeBase()
		})).Children(func() {
			ui.Column().Style(style.Padding(padTop, padRight, padBottom, padLeft), style.MinWidth(0), style.Width(style.Fill)).Children(func() {
				ui.For(b.cs.list, func(ch *codeChunk) *codeChunk { return ch }, func(ch *codeChunk) { st.note(ui.Spans(ch.spans), b.r, ch, 0) })
			})
		})
	}
	scrollSt := ui.NewScrollState()
	showRightFade := ui.NewMemo(func() bool {
		maxX := scrollSt.MaxX()
		return maxX > 2 && maxX-scrollSt.X() > 2
	})
	showLeftFade := ui.NewMemo(func() bool {
		return scrollSt.X() > 2
	})
	boxWrap := ui.Box().Direction(ui.LeftToRight).Style(style.AlignSelf(style.Stretch), style.Width(style.Fill), style.MinWidth(0))
	return boxWrap.Children(func() {
		sc := ui.ScrollView().TrackScroll(scrollSt).Direction(ui.LeftToRight).Style(
			style.Width(style.Fill), style.Direction(style.Horizontal), style.Overflow(style.ScrollX),
			style.Dynamic(func() style.Attr {
				st.watchTheme()
				return makeBase()
			}),
		)
		overX := layout.AttachNativeHorizontalPhysics(sc, scrollSt, layout.NativeScrollHorizontalOptions{})
		sc.Children(func() {
			// 右侧预留舒适缓冲（padRight+10），避免滚动到行末或横向溢出时字符紧贴外边框被半截切断。
			ui.Column().Style(
				style.Padding(padTop, padRight+10, padBottom, padLeft), style.NoShrink(true), style.Align(style.Start),
				ui.LivePose(func() style.Transform {
					if ox := overX.Get(); ox != 0 {
						return style.Transform{X: -ox}
					}
					return style.Transform{}
				}),
			).Children(func() {
				ui.For(b.cs.list, func(ch *codeChunk) *codeChunk { return ch }, func(ch *codeChunk) {
					st.note(ui.Spans(ch.spans).Style(style.NoWrap(true)), b.r, ch, 0)
				})
			})
		})
		// 横向溢出时于边缘叠加 24px 纯 GPU 柔和渐隐（零 Element.Mask），既直观提示可横滑又消除硬边截断。
		renderCodeEdgeFade := func(atLeft bool, angle float32, visible *ui.Memo[bool]) {
			edgeAttr := style.Right(0)
			if atLeft {
				edgeAttr = style.Left(0)
			}
			ui.Show(visible, func() {
				fadeEl := ui.Box().Style(
					style.Position(style.Absolute), edgeAttr, style.Top(0), style.Bottom(0),
					style.Width(24), style.ZIndex(6),
				).IgnoreInput(true)
				fadeEl.Draw(func(painter *ui.Painter, r ui.Rect) {
					bg := st.th.CodeBlockBackground
					if bg.A == 0 {
						return
					}
					painter.FillGradient(r, layout.EdgeFadeGradient(bg, angle), 0)
				})
				ui.Watch(func() style.Color {
					st.watchTheme()
					return st.th.CodeBlockBackground
				}, func(_, _ style.Color) { fadeEl.Repaint() })
			})
		}
		renderCodeEdgeFade(true, 90, showLeftFade)
		renderCodeEdgeFade(false, 270, showRightFade)
	})
}
