// view_link_tip.go 负责 Markdown 链接悬停提示的底部默认定位、跨行行带对齐、文件签出口条避让与链接解析器响应。
package markdown

import (
	"math"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type linkTipAnchor struct {
	wrapped   bool
	rowTop    float32
	rowBottom float32
	anchorX   float32
}

// LinkRowBounds 根据链接联合外接框、单行行高与局部纵坐标，返回当前命中的单行纵向区间
// [rowTop, rowBottom) 以及该链接是否跨行折断。
func LinkRowBounds(bounds ui.Rect, lineH, localY float32) (rowTop, rowBottom float32, wrapped bool) {
	if bounds.H <= 0 || lineH <= 0 || bounds.H <= lineH*1.45 {
		return 0, bounds.H, false
	}
	lines := max(2, int(math.Round(float64(bounds.H/lineH))))
	rowH := bounds.H / float32(lines)
	row := int(localY / rowH)
	if row < 0 {
		row = 0
	} else if row >= lines {
		row = lines - 1
	}
	return float32(row) * rowH, float32(row+1) * rowH, true
}

func (st *viewState) linkLineHeight(list []ui.Span) float32 {
	size := st.th.FontSize
	for i := range list {
		if list[i].ObjectWidth == 0 {
			if fs := style.Resolve(list[i].Style).FontSize(); fs > 0 {
				size = fs
				break
			}
		}
	}
	if size <= 0 {
		size = ui.Untrack(st.c.Theme).FontSize
	}
	lh := st.th.LineHeight
	if lh <= 0 {
		lh = 1.5
	}
	return size * lh
}

func (st *viewState) ensureWrappedLinkPointerTrack(r *blockRow) {
	if r == nil || r.moveHooked || r.linkLineH <= 0 || !r.textEl.Valid() {
		return
	}
	r.moveHooked = true
	textSize, lineH, attached := r.textEl.Size(), r.linkLineH, false
	ui.Watch(func() float32 { return textSize.Get().Height }, func(h, _ float32) {
		want := h > lineH*1.45
		if want == attached || !r.textEl.Valid() {
			return
		}
		attached = want
		if want {
			r.textEl.OnPointerMove(func(x, y float32) { r.ptrX, r.ptrY, r.hasPtr = x, y, true })
			return
		}
		r.textEl.OnPointerMove(nil)
		r.hasPtr = false
	})
}

// bindLinkTooltip 为链接挂载悬停提示或自定义 Preview；默认使用 Plume 底部气泡并在跨行或存在文件签出口条时精确对齐避让。
func (st *viewState) bindLinkTooltip(el ui.Element, r *blockRow, row *pieceRow) {
	ui.TooltipBase(el, row.tip, func(tip ui.Element) {
		if row.link.file == nil && st.o.Preview != nil && row.link.live {
			if fill := st.o.Preview(row.link.dest); fill != nil {
				fill(tip)
				return
			}
		}
		text := row.tip.Peek()
		if text == "" {
			return
		}
		bar := row.bar
		if bar.Resolve != nil {
			bar = bar.Resolve()
		}
		t := ui.Untrack(st.c.Theme)
		gap := t.Space(1.5)
		padY := t.Space(1.25)
		padX := t.Space(2)
		maxW := t.Space(80)
		fontSize := t.FontSize - 1
		anchor := resolveLinkTipAnchor(el.Bounds(), r, row.link.lineH, bar)
		winSize, elSize := st.c.Size(), el.Size()
		tipStyle := style.Of(
			style.MaxWidth(maxW), style.Padding(padY, padX), style.Radius(t.Space(1.25)),
			style.Background(func() style.Color {
				fill, _ := tooltipInverseColors(st.c.Theme())
				return fill
			}),
			style.TextColor(func() style.Color {
				_, fg := tooltipInverseColors(st.c.Theme())
				return fg
			}),
			style.FontSize(fontSize),
			style.Shadow(style.BoxShadow{Y: 2, Blur: 8, Color: style.RGBA(0, 0, 0, 0.2)}),
		)
		// 将 TooltipBase 默认浮层置零占位；标准单行无避让链接直接用 ui.AttachTo 自动跟随滚动/缩放，
		// 跨行或存在文件签出口条时响应式重算精确定位。
		tip.Style(style.Width(0), style.Height(0)).AccessHidden(true)
		ui.Box()
		if !anchor.wrapped && bar.Clearance <= 0 {
			ui.AttachTo(el, ui.Placement{Side: ui.SideBottom, Align: style.Center, Offset: gap, EdgeMargin: 4}, func(card ui.Element) {
				card.Style(tipStyle).PassThrough(true).Role(ui.RoleTooltip).Children(func() { ui.Text(text) })
			})
			return
		}
		lay := st.c.ShapeText(text, style.FontSize(fontSize), maxW-2*padX)
		tipW, tipH := min(maxW, lay.Width+2*padX+1), lay.Height+2*padY
		ui.Overlay(func() {
			ui.Box().Style(
				style.Position(style.Absolute),
				style.Dynamic(func() style.Attr {
					win := winSize.Get()
					_ = elSize.Get()
					curBounds, curBar := el.Bounds(), row.bar
					if curBar.Resolve != nil {
						curBar = curBar.Resolve()
					}
					left, top := computeLinkTipPos(curBounds, win, tipW, tipH, gap, curBar, resolveLinkTipAnchor(curBounds, r, row.link.lineH, curBar))
					return style.Of(style.Left(left), style.Top(top))
				}),
				tipStyle,
			).PassThrough(true).Role(ui.RoleTooltip).Children(func() { ui.Text(text) })
		})
	})
}

func resolveLinkTipAnchor(bounds ui.Rect, r *blockRow, lineH float32, bar FileActionPlacement) linkTipAnchor {
	if bar.Clearance > 0 {
		rowTop, rowBottom := bar.RowTop, bar.RowBottom
		if !bar.Wrapped {
			rowTop, rowBottom = 0, bounds.H
		}
		return linkTipAnchor{wrapped: bar.Wrapped, rowTop: rowTop, rowBottom: rowBottom, anchorX: bar.AnchorX}
	}
	if bounds.H <= 0 || lineH <= 0 || bounds.H <= lineH*1.45 {
		return linkTipAnchor{rowBottom: bounds.H}
	}
	var localX, localY float32
	if r != nil && r.hasPtr && r.textEl.Valid() {
		tb := r.textEl.Bounds()
		localX = (tb.X + r.ptrX) - bounds.X
		localY = (tb.Y + r.ptrY) - bounds.Y
	}
	rt, rb, wrapped := LinkRowBounds(bounds, lineH, localY)
	return linkTipAnchor{wrapped: wrapped, rowTop: rt, rowBottom: rb, anchorX: localX}
}

func computeLinkTipPos(bounds ui.Rect, win ui.Size, tipW, tipH, gap float32, bar FileActionPlacement, anchor linkTipAnchor) (left, top float32) {
	const margin float32 = 4
	minRoom := tipH + gap
	rowTop, rowBottom := float32(0), bounds.H
	if anchor.wrapped {
		rowTop, rowBottom = anchor.rowTop, anchor.rowBottom
	}
	spaceAbove := bounds.Y + rowTop
	spaceBelow := win.Height - (bounds.Y + rowBottom)
	placeAbove := false
	dist := gap
	if bar.Clearance > 0 {
		if bar.Below {
			if spaceAbove >= minRoom {
				placeAbove = true
			} else {
				dist = bar.Clearance + gap
			}
		} else if spaceBelow < minRoom && spaceBelow < spaceAbove-bar.Clearance {
			placeAbove = true
			dist = bar.Clearance + gap
		}
	} else if spaceBelow < minRoom && spaceAbove > spaceBelow {
		placeAbove = true
	}
	if placeAbove {
		top = bounds.Y + rowTop - dist - tipH
	} else {
		top = bounds.Y + rowBottom + dist
	}
	if win.Height > 0 {
		top = max(margin, min(top, win.Height-tipH-margin))
	}
	if anchor.wrapped {
		if anchor.anchorX > bounds.W/2 {
			left = bounds.X + anchor.anchorX + 60 - tipW
		} else {
			left = bounds.X + max(float32(0), anchor.anchorX-60)
		}
	} else {
		left = bounds.X + (bounds.W-tipW)/2
	}
	if win.Width > 0 {
		left = max(margin, min(left, win.Width-tipW-margin))
	}
	return left, top
}

func tooltipInverseColors(t *ui.Theme) (fill, text style.Color) {
	fill, text = t.Inverse, t.InverseText
	if !fill.IsSet() || fill == style.Transparent {
		fill = t.Text
	}
	if !text.IsSet() || text == style.Transparent {
		text = t.Background
	}
	return fill, text
}

func (o *Options) resolvers() uint8 {
	var r uint8
	if o.Resolve != nil {
		r |= 1
	}
	if o.CodeLink != nil {
		r |= 2
	}
	return r
}

func (o *Options) resolveInline(in parser.Inline) (string, bool) {
	switch in.Kind {
	case parser.Mention, parser.Reference:
		if o.Resolve != nil {
			return o.Resolve(in)
		}
	case parser.Code:
		if o.CodeLink != nil {
			return o.CodeLink(in.Text)
		}
	}
	return "", false
}

func (o *Options) linkColor(dest string) Color {
	if o.LinkColor == nil || dest == "" {
		return Color{}
	}
	if c, ok := o.LinkColor(dest); ok && c.IsSet() && c.A > 0 {
		return c
	}
	return Color{}
}

func (o *Options) readResolveMeta() (uint64, string, bool) {
	var rev uint64
	var scope string
	tracked := false
	if o.ResolveRevision != nil {
		rev = o.ResolveRevision()
		tracked = true
	}
	if o.ResolveScope != nil {
		scope = o.ResolveScope()
		tracked = true
	}
	return rev, scope, tracked
}

func (o *Options) readLinkIconRev() uint64 {
	if o.LinkIconRevision != nil {
		return o.LinkIconRevision()
	}
	return 0
}

func (st *viewState) snapshotResolvers() {
	rev, scope, _ := st.o.readResolveMeta()
	st.lastResolveRev, st.lastResolveScope, st.lastResolvers = rev, scope, st.o.resolvers()
	st.lastLinkIconRev, st.lastImageRev = st.o.readLinkIconRev(), st.o.ImageRevision()
}

// followResolvers 订阅 Resolve/CodeLink/LinkColor/LinkIconRevision 读取到的信号，变更时仅唤醒本视图增量重算。
func (st *viewState) followResolvers() {
	o := st.o
	if o.LinkColor == nil && o.resolvers() == 0 && o.ResolveRevision == nil && o.ResolveScope == nil && o.LinkIconRevision == nil {
		return
	}
	st.synced = ui.NewSignal(st.pass)
	ui.Effect(func() {
		st.synced.Get()
		changed := o.LinkIconRevision != nil && o.LinkIconRevision() != st.lastLinkIconRev
		rev, scope, tracked := o.readResolveMeta()
		if tracked && (rev != st.lastResolveRev || scope != st.lastResolveScope || o.resolvers() != st.lastResolvers) {
			changed = true
		}
		if !changed && (!tracked || o.LinkColor != nil) {
			for _, t := range st.texts {
				if t.r.built && !st.sameResolved(t.j, t.r) {
					changed = true
					break
				}
			}
		}
		if changed {
			ui.Untrack(func() struct{} {
				st.tick.Update(func(n int) int { return n + 1 })
				return struct{}{}
			})
		}
	})
}

func (st *viewState) sameResolved(i int, r *blockRow) bool {
	if st.o.LinkColor != nil && r.pieces != nil {
		for _, pc := range r.pieces.Peek() {
			if pc.kind&pieceLink != 0 && pc.link.live && pc.link.note == "" && st.o.linkColor(pc.link.dest) != pc.link.color {
				return false
			}
		}
	}
	p := &r.para
	if len(p.Refs) == 0 {
		return true
	}
	if st.o.resolvers() != p.Resolvers {
		return false
	}
	if p.Resolvers == 0 {
		return true
	}
	in := st.doc.Inlines(i)
	for k, x := range p.Refs {
		dest, ok := st.o.resolveInline(in[x])
		if !ok {
			dest = ""
		}
		if dest != p.Resolved[k] {
			return false
		}
	}
	return true
}

func sameSpan(a, b ui.Span) bool {
	return a.Text == b.Text && a.Style == b.Style &&
		a.ObjectWidth == b.ObjectWidth && a.ObjectHeight == b.ObjectHeight && a.ObjectDescent == b.ObjectDescent
}

func inlineContainsImage(inlines []parser.Inline, start, end int) bool {
	for at := start; at < end && at < len(inlines); at = inlines[at].Next {
		if inlines[at].Kind == parser.Image {
			return true
		}
	}
	return false
}

func (st *viewState) formatFileLinkSpans(list []ui.Span, label, line string) []ui.Span {
	if label == "" {
		return list
	}
	th := &st.th
	shownLabel := label
	if th.FileLinkMaxWidth > 0 && st.c != nil {
		spanStyle := style.Of(optAttr(th.Font != "", style.Font(th.Font)), style.FontSize(th.FontSize))
		maxW := th.Em(th.FileLinkMaxWidth)
		lineW := float32(0)
		if line != "" {
			lineW = st.c.ShapeText(line, style.Of(spanStyle, style.FontFeatures("tnum")), 0).Width
		}
		availW := max(th.Em(4), maxW-lineW)
		if st.c.ShapeText(shownLabel, spanStyle, 0).Width > availW {
			runes := []rune(shownLabel)
			lo, hi := 1, len(runes)
			for lo < hi {
				mid := (lo + hi + 1) / 2
				cand := string(runes[:mid]) + "…"
				if st.c.ShapeText(cand, spanStyle, 0).Width <= availW {
					lo = mid
				} else {
					hi = mid - 1
				}
			}
			shownLabel = string(runes[:lo]) + "…"
		}
	}
	out := make([]ui.Span, 0, len(list)+1)
	replaced := false
	for _, sp := range list {
		if sp.ObjectWidth > 0 || strings.Trim(sp.Text, string(linkIconJoiner)) == "" {
			out = append(out, sp)
			continue
		}
		if replaced {
			continue
		}
		replaced = true
		labelSp := sp
		labelSp.Text = shownLabel
		out = append(out, labelSp)
		if line != "" {
			lineSp := sp
			lineSp.Text = line
			lineSp.Style = style.Of(sp.Style, style.FontFeatures("tnum"), style.TextColor(th.Link.Alpha(0.7)))
			out = append(out, lineSp)
		}
	}
	if !replaced {
		return list
	}
	return out
}

func paraPlainText(p *para) string {
	n := 0
	for i := range p.Pieces {
		for _, sp := range p.Pieces[i].Spans {
			n += len(sp.Text)
		}
	}
	b := make([]byte, 0, n)
	for i := range p.Pieces {
		for _, sp := range p.Pieces[i].Spans {
			b = append(b, sp.Text...)
		}
	}
	return string(b)
}
