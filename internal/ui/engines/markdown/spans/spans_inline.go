// spans_inline.go 负责行内 AST 遍历、链接图标、公式对象及行内 HTML 样式解析。
package spans

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/engines/markdown/syntax"
)

func (sb *Builder) inlines(from, to int, s Style) {
	in := sb.in
	link := -1
	if s.InLink {
		link = sb.linkIndex
	}
	for k := from; k < to; k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Text:
			hs := sb.htmlStyle(s)
			if hs.Kbd && sb.Kbd != nil && !hs.InLink && strings.TrimSpace(n.Text) != "" {
				if sb.kbdObject(n, hs, link) {
					continue
				}
			}
			exact := n.End-n.Start == len(n.Text) && sb.Doc.Source()[n.Start:n.End] == n.Text
			sb.addPlainText(n, exact, hs, link)
		case parser.SoftBreak:
			if sb.HardBreaks {
				sb.add("\n", n.Start, n.End, false, s, link)
			} else {
				sb.add(" ", n.Start, n.End, false, s, link)
			}
		case parser.LineBreak:
			sb.add("\n", n.Start, n.End, false, s, link)
		case parser.Mention, parser.Reference:
			exact := n.End-n.Start == len(n.Text) && sb.Doc.Source()[n.Start:n.End] == n.Text
			dest, ok := "", false
			if sb.Resolve != nil {
				dest, ok = sb.Resolve(*n)
				if !ok {
					dest = ""
				}
			}
			sb.p.Refs = append(sb.p.Refs, k)
			sb.p.Resolved = append(sb.p.Resolved, dest)
			if dest == "" || s.InLink {
				sb.addText(n, exact, sb.htmlStyle(s), link)
				continue
			}
			cs := sb.htmlStyle(s)
			cs.InLink, cs.Color = true, syntax.Color{}
			if n.Kind == parser.Mention {
				// As GitHub shows them.
				cs.Weight = sb.Theme.StrongWeight
			}
			prev := sb.cur
			sb.addText(n, exact, cs, k)
			if sb.cur != nil && sb.cur != prev {
				sb.cur.Dest = dest
			}
		case parser.Code:
			cs := sb.htmlStyle(s)
			cs.Code = true
			// The code's text is its source's bytes but for the spaces
			// stripped at its ends and line endings as spaces.
			a, z := CodeStart(sb.Doc.Source(), n), n.End-(CodeStart(sb.Doc.Source(), n)-n.Start)
			if z-a == len(n.Text)+2 && sb.Doc.Source()[a] == ' ' {
				a++
			}
			dest := ""
			if sb.Resolve != nil && sb.Resolvers&2 != 0 {
				if d, ok := sb.Resolve(*n); ok {
					dest = d
				}
				sb.p.Refs = append(sb.p.Refs, k)
				sb.p.Resolved = append(sb.p.Resolved, dest)
			}
			if dest == "" || s.InLink {
				sb.add(n.Text, a, min(a+len(n.Text), z), z-a == len(n.Text), cs, link)
				continue
			}
			// A link of its own that keeps the code's look.
			cs.InLink = true
			prev := sb.cur
			sb.add(n.Text, a, min(a+len(n.Text), z), z-a == len(n.Text), cs, k)
			if sb.cur != nil && sb.cur != prev {
				sb.cur.Dest = dest
			}
		case parser.Emphasis:
			cs := s
			cs.Italic = true
			sb.inlines(k+1, n.Next, cs)
		case parser.Strong:
			cs := s
			cs.Strong = true
			if !cs.Heading {
				cs.Weight = sb.Theme.StrongWeight
				if cs.Color.A == 0 && !cs.InLink && sb.Theme.Strong != sb.Theme.Text {
					cs.Color = sb.Theme.Strong
				}
			}
			sb.inlines(k+1, n.Next, cs)
		case parser.Strikethrough:
			cs := s
			cs.Strike = true
			if !cs.InLink {
				cs.Color = sb.Theme.Deleted
			}
			sb.inlines(k+1, n.Next, cs)
		case parser.Link:
			if s.InLink {
				sb.inlines(k+1, n.Next, s)
				continue
			}
			cs := s
			cs.InLink, cs.PendingLink = true, n.Pending
			cs.Color = syntax.Color{} // the link's
			save := sb.linkIndex
			sb.linkIndex = k
			sb.addLinkIcon(n, cs, k)
			sb.inlines(k+1, n.Next, cs)
			sb.linkIndex = save
		case parser.Image:
			// Block-only image paragraphs are rendered by images. Other images
			// stay in the paragraph as native inline objects; a standalone image
			// gets its own link piece so clicking it can open the lightbox, while
			// an image nested in a link keeps the link's existing behavior.
			alt := parser.PlainText(in[k+1 : n.Next])
			if sb.Image != nil {
				sb.p.QueriedImage = true
				size := sb.Theme.FontSize
				if s.Size != 0 {
					size = s.Size
				}
				if object, ok := sb.Image(n, size); ok {
					imageLink := link
					if imageLink < 0 {
						imageLink = k
					}
					sp := ui.Span{Text: "\uFFFC", ObjectWidth: object.Width, ObjectHeight: object.Height, ObjectDescent: object.Depth, Style: style.FontSize(size)}
					pc := sb.pushSpan(imageLink, sp, false, 0)
					sb.p.Objects = append(sb.p.Objects, MathObject{Rune: sb.p.Runes, Src: n.Start, End: n.End, Draw: object.Draw})
					sb.p.Marks = append(sb.p.Marks, RunMark{Rune: sb.p.Runes, Src: n.Start, End: n.End})
					sb.p.Runes++
					if imageLink == k {
						pc.Dest = n.Dest
					}
					continue
				}
			}
			cs := s
			cs.Color = sb.Theme.Muted
			if alt == "" {
				alt = "image"
			}
			sb.add("["+alt+"]", n.Start, n.End, false, cs, link)
		case parser.HTML:
			if !sb.inlineHTML(n.Text) {
				sb.add(n.Text, n.Start, n.End, true, s, link)
			}
		case parser.Math:
			if sb.mathObject(n, sb.htmlStyle(s), link) {
				continue
			}
			cs := s
			cs.Font = sb.Theme.CodeFont
			cs.Color = sb.Theme.Muted
			if !cs.Italic {
				cs.Size = sb.Theme.Em(sb.Theme.CodeSize)
			}
			sb.add(n.Text, mathStart(sb.Doc.Source(), n), n.End, false, cs, link)
		case parser.FootnoteRef:
			cs := s
			cs.Sub, cs.Shift = true, 1
			cs.Color = sb.Theme.Link
			num := 0
			if sb.Notes != nil {
				num = sb.Notes(n.Text)
			}
			label := n.Text
			if num > 0 {
				label = Itoa(num)
			}
			sb.add("["+label+"]", n.Start, n.End, false, cs, -2-k)
		}
	}
}

// LinkIconJoiner, a word joiner, keeps a link's icon on the line of its
// first word: lines break around an object. It copies as nothing, as the
// icon does.
const LinkIconJoiner = '\u2060'

// addLinkIcon adds the object Options.LinkIcon makes for link n, the
// inline k of its block, in style s. It comes from no source, so that it
// copies as nothing.
func (sb *Builder) addLinkIcon(n *parser.Inline, s Style, k int) {
	if sb.LinkIcon == nil || n.Pending {
		return
	}
	size := sb.Theme.FontSize
	if s.Size != 0 {
		size = s.Size
	}
	if s.Sub {
		size *= 0.75
	}
	sb.p.QueriedLinkIcon = true
	o, ok := sb.LinkIcon(n.Dest, size)
	if !ok || !(o.Width > 0) {
		return
	}
	p := sb.p
	p.Objects = append(p.Objects, MathObject{Rune: p.Runes, Src: n.Start, End: n.Start, Draw: o.Draw})
	sp := ui.Span{Text: "\uFFFC", ObjectWidth: o.Width, ObjectHeight: max(o.Height, 0), ObjectDescent: max(o.Depth, 0), Style: style.FontSize(size)}
	if sb.Fade != nil {
		p.Fading = p.Fading || sb.Fade(n.Start) < 1
	}
	sb.pushSpan(k, sp, false, 0)
	p.Marks = append(p.Marks, RunMark{Rune: p.Runes, Src: n.Start, End: n.Start})
	p.Runes++
	sb.addSpan(string(LinkIconJoiner), n.Start, n.Start, false, s, k, 1)
}

// mathObject adds math n, within text of style s, as the object
// Options.InlineMath makes of it, and reports whether it made one.
func (sb *Builder) mathObject(n *parser.Inline, s Style, link int) bool {
	if sb.Math == nil {
		return false
	}
	size := sb.Theme.FontSize
	if s.Size != 0 {
		size = s.Size
	}
	if s.Sub {
		size *= 0.75
	}
	o, ok := sb.Math(n.Text, size)
	if !ok || !(o.Width > 0) {
		return false
	}
	p := sb.p
	p.Objects = append(p.Objects, MathObject{Rune: p.Runes, Src: n.Start, End: n.End, Draw: o.Draw})
	sp := ui.Span{Text: "\uFFFC", ObjectWidth: o.Width, ObjectHeight: max(o.Height, 0), ObjectDescent: max(o.Depth, 0), Style: style.FontSize(size)}
	if sb.Fade != nil {
		sb.p.Fading = sb.p.Fading || sb.Fade(n.Start) < 1
	}
	sb.pushSpan(link, sp, false, 0)
	p.Marks = append(p.Marks, RunMark{Rune: p.Runes, Src: n.Start, End: n.End})
	p.Runes++
	return true
}

func (sb *Builder) kbdObject(n *parser.Inline, s Style, link int) bool {
	if sb.Kbd == nil {
		return false
	}
	size := sb.Theme.FontSize
	if s.Size != 0 {
		size = s.Size
	}
	if s.Sub {
		size *= 0.75
	}
	o, ok := sb.Kbd(n.Text, size)
	if !ok || !(o.Width > 0) {
		return false
	}
	p := sb.p
	p.Objects = append(p.Objects, MathObject{Rune: p.Runes, Src: n.Start, End: n.End, Draw: o.Draw})
	sp := ui.Span{Text: "\uFFFC", ObjectWidth: o.Width, ObjectHeight: max(o.Height, 0), ObjectDescent: max(o.Depth, 0), Style: style.FontSize(size)}
	if sb.Fade != nil {
		sb.p.Fading = sb.p.Fading || sb.Fade(n.Start) < 1
	}
	sb.pushSpan(link, sp, false, 0)
	p.Marks = append(p.Marks, RunMark{Rune: p.Runes, Src: n.Start, End: n.End})
	p.Runes++
	return true
}

// CodeStart returns where a code span's text starts in the source.
func CodeStart(src string, n *parser.Inline) int {
	i := n.Start
	for i < n.End && src[i] == '`' {
		i++
	}
	return i
}

func mathStart(src string, n *parser.Inline) int {
	i := n.Start
	for i < n.End && (src[i] == '$' || src[i] == '\\' || src[i] == '(' || src[i] == '[') && i-n.Start < 2 {
		i++
	}
	return i
}

// Itoa formats an integer as base-10 text.
func Itoa(n int) string {
	return strconv.Itoa(n)
}

// inlineHTML applies the inline HTML tags of formatting language models
// write, <b>, <i>, <code>, <br> and the like, and reports whether tag was
// one: others show as text.
func (sb *Builder) inlineHTML(tag string) bool {
	t := strings.ToLower(strings.Trim(tag, "<>/ \t\n"))
	if i := strings.IndexAny(t, " \t\n"); i >= 0 {
		t = t[:i]
	}
	closing := strings.HasPrefix(tag, "</")
	switch t {
	case "br":
		sb.add("\n", 0, 0, false, sb.style, -1)
		return true
	case "b", "strong", "i", "em", "u", "ins", "s", "del", "strike", "code", "kbd", "samp", "mark", "sub", "sup", "small":
	default:
		return false
	}
	if closing {
		for i := len(sb.html) - 1; i >= 0; i-- {
			if sb.html[i] == t {
				sb.html = append(sb.html[:i], sb.html[i+1:]...)
				break
			}
		}
	} else if !strings.HasSuffix(tag, "/>") {
		sb.html = append(sb.html, t)
	}
	return true
}

// htmlStyle returns s with the inline HTML tags open applied.
func (sb *Builder) htmlStyle(s Style) Style {
	for _, t := range sb.html {
		switch t {
		case "b", "strong":
			if !s.Heading {
				s.Weight = sb.Theme.StrongWeight
			}
			s.Strong = true
		case "i", "em":
			s.Italic = true
		case "u", "ins":
			s.Underline = true
		case "s", "del", "strike":
			s.Strike = true
			if !s.InLink {
				s.Color = sb.Theme.Deleted
			}
		case "code", "samp":
			s.Code = true
		case "kbd":
			s.Kbd = true
		case "mark":
			s.Mark = true
		case "sup":
			s.Sub, s.Shift = true, 1
			if !s.InLink {
				s.Color = sb.Theme.Muted
			}
		case "sub":
			s.Sub, s.Shift = true, -1
		case "small":
			s.Sub = true
		}
	}
	return s
}

// ImagesOnly reports whether the inlines are images, and the spaces
// between them, alone: a paragraph showing them as images.
func ImagesOnly(in []parser.Inline) bool {
	n := 0
	for k := 0; k < len(in); k = in[k].Next {
		switch in[k].Kind {
		case parser.Image:
			n++
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(in[k].Text) != "" {
				return false
			}
		default:
			return false
		}
	}
	return n > 0
}
