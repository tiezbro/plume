// view_lists.go 负责有序/无序列表的多级编号、任务复选框、文末脚注区与文档锚点滚动。
package markdown

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/tokens/theme"
)

func (st *viewState) syncList(r *blockRow, j, listDepth int, base spanStyle) {
	d, th, b := st.doc, &st.th, st.doc.Block(j)
	if r.width == nil {
		r.width = ui.NewSignal(th.Em(th.ListIndent))
	} else if !b.Ordered && r.themeRev != st.themeRev {
		r.width.Set(th.Em(th.ListIndent))
	}
	items := st.kidsOf(r)
	n := b.Number
	for k := j + 1; k < b.Next; k = d.Block(k).Next {
		item := st.rowOf(r, k, listDepth)
		if item.number == nil {
			item.number, item.task, item.label = ui.NewSignal(0), ui.NewSignal(parser.NoTask), ui.NewSignal("")
		}
		top := float32(0)
		if items.n > 0 {
			top = th.Em(th.ItemSpacing)
		}
		item.top.Set(top)
		ib := d.Block(k)
		a := float32(1)
		if st.fade != nil {
			a = st.fade(ib.Start)
		}
		item.alpha.Set(a)
		item.number.Set(n)
		item.task.Set(ib.Task)
		if ib.Task != parser.NoTask {
			// 任务项无障碍标签按首段修订号与终点缓存，避免流式每帧重复解析行内节点。
			rev, end := uint32(0), 0
			if k+1 < ib.Next && d.Block(k+1).Kind == parser.Paragraph {
				d.Inlines(k + 1)
				rev, end = d.Block(k+1).Revision(), d.Block(k+1).End
			}
			if rev != item.taskRev || end != item.taskEnd {
				item.taskRev, item.taskEnd = rev, end
				item.label.Set(st.taskName(k))
			}
		}
		itemBase := base
		if ib.Task == parser.Checked {
			itemBase.Color = th.TaskDone
		}
		st.syncKids(item, k, true, listDepth+1, itemBase)
		items.add(item)
		n++
	}
	st.setKids(r, &items)
	if b.Ordered && (r.listOrderedCount != items.n || r.listOrderedStart != b.Number || r.listOrderedMarker != b.Marker || r.themeRev != st.themeRev) {
		r.listOrderedCount, r.listOrderedStart, r.listOrderedMarker = items.n, b.Number, b.Marker
		widest := orderedMarker(b.Number, listDepth, b.Marker)
		if items.n > 1 {
			last := b.Number + items.n - 1
			if listDepth < 2 {
				widest = orderedMarker(last, listDepth, b.Marker)
			} else {
				for k := b.Number + 1; k <= last; k++ {
					if m := orderedMarker(k, listDepth, b.Marker); len(m) > len(widest) {
						widest = m
					}
				}
			}
		}
		l := st.c.ShapeText(widest, style.Of(style.Font(th.Font), style.FontSize(th.FontSize), style.FontFeatures("tnum")), 0)
		r.width.Set(max(th.Em(th.ListIndent), l.Width+th.Em(0.5)))
	}
	r.themeRev = st.themeRev
}

func (st *viewState) taskName(j int) string {
	d := st.doc
	if k := j + 1; k < d.Block(j).Next && d.Block(k).Kind == parser.Paragraph {
		return parser.PlainText(d.Inlines(k))
	}
	return ""
}

func (st *viewState) list(r *blockRow) {
	depth, ordered, marker := r.key.listDepth, r.key.ordered, st.doc.Block(r.i).Marker
	ui.Column().Role(ui.RoleList).Children(func() {
		ui.For(r.kids, rowKey, func(item *blockRow) {
			item.el = ui.Row().Role(ui.RoleListItem).Style(style.Dynamic(func() style.Attr {
				return style.Of(style.Align(style.Start), style.Padding(item.top.Get(), 0, 0, 0))
			}))
			item.el.Children(func() {
				st.marker(r, item, ordered, marker, depth)
				ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() { st.blocks(item) })
			})
		})
	})
}

func (st *viewState) marker(list, item *blockRow, ordered bool, marker byte, depth int) {
	th := &st.th
	box := ui.Row().Style(style.Dynamic(func() style.Attr {
		s := style.Of(style.Width(list.width.Get()), style.NoShrink(true))
		if a := item.alpha.Get(); a < 1 {
			s = style.Of(s, style.Opacity(a))
		}
		return s
	})).Unselectable()
	box.Children(func() {
		ui.DynamicOn(func() bool { return item.task.Get() != parser.NoTask }, func(task bool) {
			switch {
			case task:
				st.checkBox(item)
			case ordered:
				mutedCol := st.mutedColor()
				ui.Text(func() string { return orderedMarker(item.number.Get(), depth, marker) }).Style(style.Dynamic(func() style.Attr {
					return style.Of(
						style.TextColor(mutedCol()),
						style.Width(list.width.Get()-th.Em(0.4)),
						style.TextAlign(style.End),
						style.FontFeatures("tnum"),
					)
				}))
			default:
				st.bullet(depth)
			}
		})
	})
}

// bullet 直接用单个几何 Box 替代字体自带的 •/◦/▪ 字符绘制无序列表标记，
// 避免不同字体字形偏小或基线偏移，按嵌套层级依次渲染实心圆、空心圆与圆角方块。
func (st *viewState) bullet(depth int) {
	level := min(depth, 2)
	ui.Box().Style(style.Dynamic(func() style.Attr {
		st.watchTheme()
		d := max(float32(3.5), st.th.Em(0.30))
		size := d
		if level >= 2 {
			size = max(float32(3.2), d*0.86)
		}
		lineH := st.th.FontSize * st.th.LineHeight
		slotW := max(size, st.th.Em(st.th.ListIndent-0.5))
		top := max(float32(0), (lineH-size)/2)
		left := max(float32(0), (slotW-size)/2)
		base := style.Of(
			style.Width(size),
			style.Height(size),
			style.Margin(top, 0, top, left),
			style.NoShrink(true),
		)
		switch level {
		case 0:
			return style.Of(base, style.Radius(size/2), style.Background(st.th.Muted))
		case 1:
			stroke := max(float32(1.0), size*0.24)
			return style.Of(base, style.Radius(size/2), style.BorderWidth(stroke), style.BorderColor(st.th.Muted))
		default:
			rad := max(float32(0.75), size*0.2)
			return style.Of(base, style.Radius(rad), style.Background(st.th.Muted))
		}
	}))
}

func (st *viewState) checkBox(item *blockRow) {
	th := &st.th
	size, borderW := th.CheckboxSize, th.CheckboxBorderWidth
	if size <= 0 {
		size = th.Em(0.95)
	}
	if borderW <= 0 {
		borderW = 1.5
	}
	lineH := th.FontSize * th.LineHeight
	checked := func() bool { return item.task.Get() == parser.Checked }
	ui.Column().Style(style.Padding(max(0, (lineH-size)/2), 0, 0, 0), style.NoShrink(true)).Children(func() {
		cb := ui.Box().Style(style.Dynamic(func() style.Attr {
			st.watchTheme()
			rad := st.th.CheckboxRadius
			if rad <= 0 {
				rad = max(3, size/5)
			}
			s := style.Of(style.Width(size), style.Height(size), style.Radius(rad), style.NoShrink(true))
			if checked() {
				return style.Of(s, style.Background(st.th.Checkbox))
			}
			borderCol := st.th.CheckboxBorder
			if !borderCol.IsSet() {
				borderCol = st.th.Muted
			}
			return style.Of(s, style.BorderWidth(borderW), style.BorderColor(borderCol))
		})).Role(ui.RoleCheckBox).Checked(checked).Label(item.label)
		cb.Draw(func(p *ui.Painter, r ui.Rect) {
			if item.task.Peek() != parser.Checked {
				return
			}
			var path ui.Path
			path.MoveTo(r.X+r.W*0.25, r.Y+r.H*0.52)
			path.LineTo(r.X+r.W*0.43, r.Y+r.H*0.7)
			path.LineTo(r.X+r.W*0.76, r.Y+r.H*0.32)
			p.StrokePath(&path, max(1.5, r.W/9), style.RGB(255, 255, 255))
		})
		ui.Watch(checked, func(bool, bool) { cb.Repaint() })
		if onTask := st.o.OnTask; onTask != nil {
			cb.Style(style.Cursor(theme.ControlCursor())).Focusable().OnClick(func() {
				onTask(lineAt(st.doc.Source(), item.key.start), item.task.Peek() != parser.Checked)
			})
		} else {
			cb.ReadOnly(true)
		}
	})
}

// orderedMarker 按列表嵌套深度返回有序列表标记：0 级十进制（1.）、1 级小写字母（a.）、2 级及以上小写罗马数字（i.）。
func orderedMarker(n, depth int, marker byte) string {
	switch depth {
	case 0:
		return itoa(n) + string(marker)
	case 1:
		return lowerAlpha(n) + string(marker)
	default:
		return lowerRoman(n) + string(marker)
	}
}

func lowerAlpha(n int) string {
	if n <= 0 {
		return itoa(n)
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		n--
		i--
		buf[i] = byte('a' + n%26)
		n /= 26
	}
	return string(buf[i:])
}

func lowerRoman(n int) string {
	if n <= 0 || n >= 4000 {
		return itoa(n)
	}
	vals := [...]struct {
		v int
		s string
	}{
		{1000, "m"}, {900, "cm"}, {500, "d"}, {400, "cd"},
		{100, "c"}, {90, "xc"}, {50, "l"}, {40, "xl"},
		{10, "x"}, {9, "ix"}, {5, "v"}, {4, "iv"}, {1, "i"},
	}
	var b strings.Builder
	for _, item := range vals {
		for n >= item.v {
			b.WriteString(item.s)
			n -= item.v
		}
	}
	return b.String()
}

// lineAt 返回 byte 偏移 off 在 src 中的 1-based 行号，兼容 \n、\r\n 与 \r。
func lineAt(src string, off int) int {
	s := src[:off]
	n := 1 + strings.Count(s, "\n")
	if strings.IndexByte(s, '\r') >= 0 {
		n += strings.Count(s, "\r") - strings.Count(s, "\r\n")
		if s[len(s)-1] == '\r' && off < len(src) && src[off] == '\n' {
			n--
		}
	}
	return n
}

func (st *viewState) numberNotes() {
	if st.notesVersion == st.docVersion && st.docVersion != 0 {
		return
	}
	st.notesVersion = st.docVersion
	clear(st.notes)
	n := 0
	for i := 1; i < st.doc.Len(); i++ {
		if b := st.doc.Block(i); b.Kind == parser.FootnoteDefinition {
			if st.notes == nil {
				st.notes = map[string]int{}
			}
			key := parser.NormalizeLabel(b.Label())
			if _, ok := st.notes[key]; !ok {
				n++
				st.notes[key] = n
			}
		}
	}
}

func (st *viewState) noteNumber(label string) int { return st.notes[parser.NormalizeLabel(label)] }

func (st *viewState) syncFootnotes() {
	d, r := st.doc, st.footnotes
	rows := st.kidsOf(r)
	for i := 1; i < d.Len(); i++ {
		b := d.Block(i)
		if b.Kind != parser.FootnoteDefinition {
			continue
		}
		if first, _ := d.Footnote(b.Label()); first != i {
			continue
		}
		row := st.rowOf(r, i, 0)
		if row.number == nil {
			row.number = ui.NewSignal(0)
		}
		row.number.Set(st.notes[parser.NormalizeLabel(b.Label())])
		row.top.Set(st.th.Em(0.25))
		st.syncKids(row, i, false, 0, spanStyle{Color: st.th.Muted, Size: st.th.Em(0.875)})
		rows.add(row)
	}
	st.setKids(r, &rows)
}

func (st *viewState) footnote(r *blockRow) {
	th := &st.th
	r.el = ui.Row().Style(style.Align(style.Start), style.Padding(th.Em(0.25), 0, 0, 0)).Children(func() {
		mutedCol := st.mutedColor()
		ui.Textf("%d.", r.number).Style(
			style.TextColor(mutedCol),
			style.FontSize(th.Em(0.875)),
			style.Width(th.Em(1.6)),
			style.NoShrink(true),
		).Unselectable()
		ui.Column().Style(
			style.Grow(1),
			style.MinWidth(0),
			style.TextColor(mutedCol),
			style.FontSize(th.Em(0.875)),
		).Children(func() {
			st.blocks(r)
		})
	})
}

func (st *viewState) scrollToNote(label string) {
	if i, ok := st.doc.Footnote(label); ok {
		st.scrollToBlock(i)
	}
}

func (st *viewState) scrollToAnchor(name string) bool {
	name = strings.TrimPrefix(name, "#")
	i := st.anchorNamed(name)
	if i < 0 {
		st.anchor = name
		return false
	}
	st.anchor = ""
	st.scrollToBlock(i)
	return true
}

func (st *viewState) anchorNamed(name string) int {
	d := st.doc
	if find := st.o.AnchorBlock; find != nil {
		if i := find(d, name); i > 0 && i < d.Len() {
			for k := d.Block(i).Kind; k == parser.TableRow || k == parser.TableCell; k = d.Block(i).Kind {
				i = d.Block(i).Parent
			}
			return i
		}
	}
	return st.headingNamed(name)
}

func (st *viewState) headingNamed(name string) int {
	d := st.doc
	name = strings.ToLower(name)
	seen := map[string]int{}
	for i := 1; i < d.Len(); i++ {
		if d.Block(i).Kind != parser.Heading {
			continue
		}
		slug := Slug(parser.PlainText(d.Inlines(i)))
		anchor := slug
		for _, taken := seen[anchor]; taken; _, taken = seen[anchor] {
			seen[slug]++
			anchor = slug + "-" + itoa(seen[slug])
		}
		seen[anchor] = 0
		if anchor == name {
			return i
		}
	}
	return -1
}

func (st *viewState) scrollToBlock(i int) {
	r := st.rowOfBlock(st.root, i)
	if r == nil {
		r = st.rowOfBlock(st.footnotes, i)
	}
	if r == nil {
		return
	}
	if !r.el.Valid() {
		st.c.After(0, func() {
			if r.el.Valid() {
				r.el.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start})
			}
		})
		return
	}
	r.el.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start})
}

func (st *viewState) rowOfBlock(r *blockRow, i int) *blockRow {
	for _, k := range r.kids.Peek() {
		if k.pass != st.pass {
			continue
		}
		if k.i == i {
			return k
		}
		if k.i < i && i < st.doc.Block(k.i).Next {
			return st.rowOfBlock(k, i)
		}
	}
	return nil
}

// Slug 返回按 GitHub 规则生成的标题锚点（小写、空格转连字符、去除标点）。
func Slug(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || isAlnum(r) || unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}
