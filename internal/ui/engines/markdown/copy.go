// copy.go 负责 Markdown 选区元素登记、纯文本与 Markdown 剪贴板数据构建。
package markdown

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// elemNote 记录已挂载文本元素在块树中的归属（含代码块分块指针），节点卸载时由 OnCleanup 自动回收。
type elemNote struct {
	el    ui.Element
	row   *blockRow
	chunk *codeChunk
	line  int
}

type elemInfo struct {
	row         *blockRow
	block, line int
}

func (st *viewState) note(el ui.Element, r *blockRow, chunk *codeChunk, line int) {
	id := el.ID()
	if st.elems == nil {
		st.elems = map[uint64]elemNote{}
	}
	st.elems[id] = elemNote{el: el, row: r, chunk: chunk, line: line}
	ui.OnCleanup(func() { delete(st.elems, id) })
}

func (st *viewState) elem(id uint64) (elemInfo, bool) {
	n, ok := st.elems[id]
	if !ok || n.row == nil || n.row.pass != st.pass {
		return elemInfo{}, false
	}
	inf := elemInfo{row: n.row, block: n.row.i, line: n.line}
	if n.chunk != nil {
		k := -1
		if n.row.code != nil {
			k = slices.Index(n.row.code.chunks, n.chunk)
		}
		if k < 0 {
			return elemInfo{}, false
		}
		inf.line = k * chunkLines
	}
	return inf, true
}

func (st *viewState) copyText(parts []ui.SelectedText) string {
	var b strings.Builder
	var prev elemInfo
	for k, p := range parts {
		inf, ok := st.elem(p.Element.ID())
		if k > 0 {
			if ok {
				b.WriteString(st.separator(prev, inf))
			} else {
				b.WriteString("\n")
			}
		}
		if ok {
			st.writeText(&b, inf, p)
		} else {
			b.WriteString(runeSlice(p.Text, p.Start, p.End))
		}
		prev = inf
	}
	return b.String()
}

func (st *viewState) writeText(b *strings.Builder, inf elemInfo, p ui.SelectedText) {
	text := runeSlice(p.Text, p.Start, p.End)
	if inf.line != -1 || inf.row == nil || len(inf.row.para.Objects) == 0 {
		b.WriteString(text)
		return
	}
	objects := inf.row.para.Objects
	src := st.doc.Source()
	r := p.Start
	for _, c := range text {
		if c == linkIconJoiner {
			if k, found := slices.BinarySearchFunc(objects, r-1, func(o mathObject, r int) int { return o.Rune - r }); found && objects[k].Src == objects[k].End {
				r++
				continue
			}
		}
		k, found := slices.BinarySearchFunc(objects, r, func(o mathObject, r int) int { return o.Rune - r })
		if found && c == '\uFFFC' && objects[k].End <= len(src) {
			b.WriteString(src[objects[k].Src:objects[k].End])
		} else {
			b.WriteRune(c)
		}
		r++
	}
}

func (st *viewState) copyData(parts []ui.SelectedText) transfer.Data {
	md := st.copyMarkdown(parts)
	d := parser.New(st.doc.Extensions() &^ parser.ExtFrontmatter)
	d.Set(md)
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(st.copyText(parts))),
		transfer.Bytes(transfer.HTML, []byte(`<meta charset="utf-8">`+d.HTML())),
		transfer.Bytes(transfer.Markdown, []byte(md)),
	))
}

func markdownData(md string) transfer.Data {
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(md)),
		transfer.Bytes(transfer.Markdown, []byte(md)),
	))
}

func runeSlice(s string, from, to int) string {
	i, n := 0, 0
	a, z := len(s), len(s)
	for i < len(s) {
		if n == from {
			a = i
		}
		if n == to {
			z = i
			break
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
		n++
	}
	if from >= n && a == len(s) {
		a = len(s)
	}
	return s[a:max(a, z)]
}

func (st *viewState) separator(a, b elemInfo) string {
	d := st.doc
	if a.block == b.block {
		return "\n"
	}
	ab, bb := d.Block(a.block), d.Block(b.block)
	if ab.Kind == parser.TableCell && bb.Kind == parser.TableCell {
		if ab.Parent == bb.Parent {
			return "\t"
		}
		return "\n"
	}
	if l := st.listOf(b.block); l > 0 && d.Block(l).Tight && st.listOf(a.block) == l ||
		st.listOf(a.block) > 0 && d.Block(st.listOf(a.block)).Tight && st.within(b.block, st.listOf(a.block)) {
		return "\n"
	}
	return "\n\n"
}

func (st *viewState) listOf(i int) int {
	for p := st.doc.Block(i).Parent; p > 0; p = st.doc.Block(p).Parent {
		if st.doc.Block(p).Kind == parser.List {
			return p
		}
	}
	return 0
}

func (st *viewState) within(i, anc int) bool {
	for p := st.doc.Block(i).Parent; p >= 0; p = st.doc.Block(p).Parent {
		if p == anc {
			return true
		}
	}
	return false
}

func (st *viewState) srcAt(inf elemInfo, r int, end bool) int {
	d := st.doc
	b := d.Block(inf.block)
	switch b.Kind {
	case parser.CodeBlock, parser.HTMLBlock, parser.MathBlock:
		n := d.LineCount(inf.block)
		for k := max(inf.line, 0); k < n; k++ {
			line, at := d.Line(inf.block, k)
			c := utf8.RuneCountInString(line)
			if r <= c || k == n-1 {
				pad := linePad(d.Source(), line, at)
				off := at
				for j := pad; j < r && off < len(d.Source()); j++ {
					_, w := utf8.DecodeRuneInString(d.Source()[off:])
					off += w
				}
				return off
			}
			r -= c + 1
		}
		return b.Start
	}
	if inf.row != nil && inf.row.built {
		return inf.row.para.SourceAt(d.Source(), r, end)
	}
	return b.Start
}

func (st *viewState) copyMarkdown(parts []ui.SelectedText) string {
	if len(parts) == 0 {
		src := st.doc.Source()
		return st.hardBreaks(src, 0, len(src))
	}
	runs := st.runs(parts)
	if len(runs) == 1 && runs[0].st == st {
		return st.ownMarkdown(parts)
	}
	if len(runs) == 0 {
		return st.copyText(parts)
	}
	var b strings.Builder
	for k, r := range runs {
		if k > 0 {
			b.WriteString(st.separator(runs[k-1].last, r.first))
		}
		b.WriteString(r.st.copyMarkdown(parts[r.from:r.to]))
	}
	return b.String()
}

// hardBreaks 在 HardBreaks 开启时将选区 [a, b) 内段落、标题与表格单元格中的软换行转为硬换行（\\\n），
// 确保复制为 Markdown 粘贴到外部渲染器时保留界面所见的换行效果。
func (st *viewState) hardBreaks(src string, a, b int) string {
	if !st.o.HardBreaks || b <= a {
		return src[a:b]
	}
	var at []int
	for i := range st.doc.Len() {
		blk := st.doc.Block(i)
		switch blk.Kind {
		case parser.Paragraph, parser.Heading, parser.TableCell:
		default:
			continue
		}
		if blk.End < a || blk.Start > b {
			continue
		}
		for _, inl := range st.doc.Inlines(i) {
			if inl.Kind == parser.SoftBreak && inl.Start >= a && inl.Start < b {
				at = append(at, inl.Start)
			}
		}
	}
	if len(at) == 0 {
		return src[a:b]
	}
	var out strings.Builder
	prev := a
	for _, o := range at {
		out.WriteString(src[prev:o])
		out.WriteString("\\\n")
		if o+1 < b && src[o] == '\r' && src[o+1] == '\n' {
			prev = o + 2
		} else {
			prev = o + 1
		}
	}
	out.WriteString(src[prev:b])
	return out.String()
}
