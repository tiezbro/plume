// copy_syntax.go 负责跨块与跨视图选区的 Markdown 源码归属拆分、行内语法包裹补全与边界空白处理。
package markdown

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type mdRun struct {
	st          *viewState
	from, to    int
	first, last elemInfo
}

func (st *viewState) runs(parts []ui.SelectedText) []mdRun {
	var runs []mdRun
	for k, p := range parts {
		owner, at, ok := st.owner(p.Element.ID())
		if !ok {
			continue
		}
		if n := len(runs); n > 0 && runs[n-1].st == owner {
			runs[n-1].to, runs[n-1].last = k+1, at
			continue
		}
		runs = append(runs, mdRun{st: owner, from: k, to: k + 1, first: at, last: at})
	}
	return runs
}

func (st *viewState) owner(id uint64) (*viewState, elemInfo, bool) {
	if inf, ok := st.elem(id); ok {
		return st, inf, true
	}
	for _, n := range st.nested {
		if n.st.knows(id) {
			return n.st, elemInfo{row: n.row, block: n.row.i, line: -1}, true
		}
	}
	return nil, elemInfo{}, false
}

func (st *viewState) knows(id uint64) bool {
	_, _, ok := st.owner(id)
	return ok
}

func (st *viewState) ownMarkdown(parts []ui.SelectedText) string {
	d := st.doc
	first, last := parts[0], parts[len(parts)-1]
	fi, ok1 := st.elem(first.Element.ID())
	li, ok2 := st.elem(last.Element.ID())
	if !ok1 || !ok2 {
		return st.copyText(parts)
	}
	fb, lb := d.Block(fi.block), d.Block(li.block)
	a := st.srcAt(fi, first.Start, false)
	b := st.srcAt(li, last.End, true)
	atStart := first.Start == 0 && fi.line <= 0
	atEnd := last.End >= utf8.RuneCountInString(last.Text)
	if lb.Kind == parser.CodeBlock && atEnd {
		atEnd = li.line+chunkLines >= d.LineCount(li.block)
	}
	switch {
	case !atStart:
	case fb.Kind == parser.TableCell:
		if fi.block == fb.Parent+1 && li.block != fi.block {
			a = lineStartOf(d.Source(), fb.Start)
		}
	case fb.Kind == parser.CodeBlock:
		if fb.Fenced && atEnd && fi.block == li.block {
			a = lineStartOf(d.Source(), fb.Start)
		}
	default:
		a = lineStartOf(d.Source(), fb.Start)
	}
	switch {
	case !atEnd:
	case lb.Kind == parser.TableCell:
		if lb.Next == d.Block(lb.Parent).Next && li.block != fi.block {
			b = lineEndOf(d.Source(), lb.End)
		}
	case lb.Kind == parser.CodeBlock:
		if lb.Fenced && !lb.Open && atStart && fi.block == li.block {
			b = lb.End
		}
	default:
		b = lineEndOf(d.Source(), lb.End)
	}
	if b < a {
		a, b = b, a
	}
	body := st.hardBreaks(d.Source(), a, b)
	prefix := st.openAt(fi.block, a)
	suffix := st.closeAt(li.block, b)
	var lead, trail string
	if st.inEmphasis(fi.block, a) {
		rest := strings.TrimLeftFunc(body, unicode.IsSpace)
		lead, body = body[:len(body)-len(rest)], rest
	}
	if st.inEmphasis(li.block, b) {
		rest := strings.TrimRightFunc(body, unicode.IsSpace)
		trail, body = body[len(rest):], rest
	}
	if body == "" {
		return lead + trail
	}
	return lead + prefix + body + suffix + trail
}

func (st *viewState) inEmphasis(i, at int) bool {
	in := st.doc.Inlines(i)
	inner := -1
	for k := range in {
		if n := &in[k]; n.Start < at && at < n.End && st.openSyntax(in, k) != "" {
			inner = k
		}
	}
	if inner == -1 {
		return false
	}
	switch in[inner].Kind {
	case parser.Emphasis, parser.Strong, parser.Strikethrough:
		return true
	}
	return false
}

func lineEndOf(src string, off int) int {
	for off < len(src) && src[off] != '\n' && src[off] != '\r' {
		off++
	}
	return off
}

func (st *viewState) openAt(i, at int) string {
	in := st.doc.Inlines(i)
	var b strings.Builder
	for k := range in {
		n := &in[k]
		if n.Start < at && at < n.End {
			if open := st.openSyntax(in, k); open != "" {
				b.WriteString(open)
			}
		}
	}
	return b.String()
}

func (st *viewState) closeAt(i, at int) string {
	in := st.doc.Inlines(i)
	var closes []string
	for k := range in {
		n := &in[k]
		if n.Start < at && at < n.End {
			if c := st.closeSyntax(in, k); c != "" {
				closes = append(closes, c)
			}
		}
	}
	slices.Reverse(closes)
	return strings.Join(closes, "")
}

func (st *viewState) openSyntax(in []parser.Inline, k int) string {
	n := &in[k]
	src := st.doc.Source()
	switch n.Kind {
	case parser.Emphasis, parser.Strong, parser.Strikethrough, parser.Link:
		if k+1 < n.Next {
			return src[n.Start:in[k+1].Start]
		}
	case parser.Code:
		return src[n.Start:codeStart(src, n)]
	}
	return ""
}

func (st *viewState) closeSyntax(in []parser.Inline, k int) string {
	n := &in[k]
	src := st.doc.Source()
	switch n.Kind {
	case parser.Emphasis, parser.Strong, parser.Strikethrough, parser.Link:
		if k+1 < n.Next {
			end := in[k+1].End
			for j := k + 1; j < n.Next; j = in[j].Next {
				end = in[j].End
			}
			return src[end:n.End]
		}
	case parser.Code:
		ticks := codeStart(src, n) - n.Start
		return src[n.End-ticks : n.End]
	}
	return ""
}

func lineStartOf(src string, off int) int {
	for off > 0 && src[off-1] != '\n' && src[off-1] != '\r' {
		off--
	}
	return off
}
