// view_blocks.go 负责 Markdown 块级信号树同步、流式尾语法修整、自定义块钩子与各类块容器渲染。
package markdown

import (
	"hash/fnv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown/syntax"
)

type blockKey struct {
	gen, start, level, listDepth int
	kind                         parser.Kind
	ordered, header, images      bool
	alert                        parser.Alert
	lang                         string
}

type tableCellOverlayStyle struct {
	isCell bool
	header bool
	noWrap bool
	align  style.Alignment
}

type blockRow struct {
	key                                         blockKey
	i, pass, end, mergedEnd                     int
	top, alpha, width                           *ui.Signal[float32]
	rev                                         uint32
	taskRev                                     uint32
	taskEnd                                     int
	imageRev, linkIconRev, resolveRev, themeRev uint64
	resolveScope                                string
	base                                        spanStyle
	built, hasPtr, moveHooked                   bool
	para                                        para
	pieces                                      *ui.Signal[[]*pieceRow]
	plain, label, text                          *ui.Signal[string]
	textEl, el                                  ui.Element
	cellStyle                                   tableCellOverlayStyle
	overlay                                     *streamOverlayState
	ptrX, ptrY, linkLineH                       float32
	kids                                        *ui.Signal[[]*blockRow]
	kidMap                                      map[blockKey]*blockRow
	number, ver                                 *ui.Signal[int]
	task                                        *ui.Signal[parser.Task]
	listOrderedStart, listOrderedCount          int
	listOrderedMarker                           byte
	code                                        *codeState
	tab                                         *tableState
	imgs                                        *ui.Signal[[]imageRef]
	tableLinkVer                                uint64
	hookSeen                                    [5]uint64
}

func newRow(k blockKey) *blockRow {
	return &blockRow{key: k, top: ui.NewSignal(float32(0)), alpha: ui.NewSignal(float32(1)),
		kids: ui.NewSignalFunc[[]*blockRow](nil, rowSliceEqual), kidMap: map[blockKey]*blockRow{}}
}

func rowKey(r *blockRow) *blockRow { return r }

func (st *viewState) keyOf(i, listDepth int) blockKey {
	b := st.doc.Block(i)
	k := blockKey{
		gen: st.gen, start: b.Start, kind: b.Kind, level: b.Level, listDepth: listDepth,
		ordered: b.Ordered, header: b.Header, alert: b.Alert,
	}
	switch b.Kind {
	case parser.Paragraph:
		k.images = imagesOnly(st.doc.Inlines(i))
	case parser.CodeBlock:
		k.lang = b.Language()
	}
	return k
}

func (st *viewState) shows(j int) bool {
	b := st.doc.Block(j)
	return b.Kind != parser.FootnoteDefinition && b.Kind != parser.Frontmatter && (b.Kind != parser.Paragraph || st.doc.LineCount(j) != 0)
}

func (st *viewState) matchesBlockHook(kind parser.Kind) bool {
	return st.o.Block != nil && (st.o.BlockKinds == 0 || (kind >= 0 && kind < 32 && st.o.BlockKinds&(1<<uint(kind)) != 0))
}

func (st *viewState) update(text string, streaming bool) {
	now := st.c.Now()
	if st.reveal.Last.IsZero() {
		st.reveal.Last = now
	}
	if st.pass == 0 && st.initialShown > 0 {
		st.reveal.SeedShown(text, st.initialShown)
		st.initialShown = 0
	}
	shown, revealing := st.reveal.Step(text, streaming, st.o.Reveal)
	edited := st.reveal.LastEdited()
	activeStream := streaming || revealing
	st.doc.SetStreaming(activeStream)

	rawShown := text[:shown]
	prevRawLen := len(st.lastRaw)
	// 因为 Step 已比较过一次 text 与前次已展示前缀，未编辑且展示字节数不变时可直接判定原样未变。
	sameRaw := !edited && len(rawShown) == prevRawLen && (len(rawShown) == 0 || st.pass > 0)
	display, visibleEnd := rawShown, shown
	repairTail := activeStream && st.o.Reveal != nil && st.o.Reveal.CompleteTail
	if repairTail {
		if st.tailCached && sameRaw {
			display, visibleEnd = st.doc.Source(), st.tailEnd
		} else {
			display, visibleEnd = completeStreamTail(rawShown)
		}
	}
	st.tailCached, st.tailEnd = repairTail, visibleEnd
	if st.o.Reveal != nil && st.o.Reveal.CompleteTail {
		st.reveal.MarkVisible(now, visibleEnd, activeStream, st.o.Reveal)
	}
	if edited || len(rawShown) < prevRawLen {
		if rawShown == "" || st.lastRaw == "" || rawShown[0] != st.lastRaw[0] {
			st.gen++
		}
		if st.o.Anchor != nil {
			st.anchor = ui.Untrack(st.o.Anchor)
		}
	}
	old := st.doc.Source()
	st.lastRaw = rawShown
	// 纯追加且前后两帧均未启用尾语法改写时直接走 doc.Append，省去每帧 O(N) 全前缀字节比对；
	// 首次静态加载（非流式且旧文档为空）保留 doc.Set 避免多余底层缓冲拷贝。
	switch {
	case sameRaw && repairTail == st.lastTailModified:
	case !repairTail && !st.lastTailModified && !edited && len(old) == prevRawLen && len(display) >= len(old):
		if len(display) > len(old) {
			if len(old) == 0 && !activeStream {
				st.doc.Set(display)
			} else {
				st.doc.Append(display[len(old):])
			}
			st.docVersion++
		}
	case len(display) > len(old) && strings.HasPrefix(display, old):
		st.doc.Append(display[len(old):])
		st.docVersion++
	case display != old:
		st.doc.Set(display)
		st.docVersion++
	}
	st.lastTailModified = repairTail
	if st.o.Reveal != nil && st.o.Reveal.StreamEffect != nil {
		reduced := st.c.Preferences().ReduceMotion
		darkMix := textColorDarkMix(st.th.Text)
		st.fade = nil
		st.streamEffect = st.reveal.StreamEffectAt(now, reduced, darkMix, st.o.Reveal)
		st.streamOverlayActive = false
		if st.streamEffect != nil && !reduced {
			cfg := st.o.Reveal.StreamEffect().Normalized()
			if cfg.Effect == syntax.StreamEffectDecode || cfg.Effect == syntax.StreamEffectPixelTrail {
				st.streamOverlayActive = true
				st.streamOverlayCfg = cfg
				st.streamOverlayDark = darkMix
			}
		}
	} else {
		st.streamEffect = nil
		st.streamOverlayActive = false
		st.fade = st.reveal.FadeAt(now, st.c.Preferences().ReduceMotion, st.o.Reveal)
	}
	st.numberNotes()
	st.pass++
	st.texts = st.texts[:0]
	st.syncKids(st.root, 0, false, 0, spanStyle{})
	st.syncFootnotes()
	st.snapshotResolvers()
	if st.synced != nil {
		st.synced.Set(st.pass)
	}
	if st.anchor != "" {
		st.scrollToAnchor(st.anchor)
	}
	st.revealed.Set(st.reveal.Revealed())
	keepTick := revealing || st.reveal.Fading() || (activeStream && st.streamOverlayActive && st.streamOverlayCfg.Effect == syntax.StreamEffectDecode)
	if !keepTick {
		st.reveal.Last = time.Time{}
	} else if !st.ticking {
		st.ticking, st.stopTick = true, st.c.After(16*time.Millisecond, func() {
			st.ticking = false
			st.tick.Update(func(n int) int { return n + 1 })
		})
	}
}

func (st *viewState) syncKids(r *blockRow, parent int, tight bool, listDepth int, base spanStyle) {
	d, th := st.doc, &st.th
	kids := st.kidsOf(r)
	first, prevHeading := true, 0
	for j := parent + 1; j < d.Block(parent).Next; j = d.Block(j).Next {
		if !st.shows(j) {
			continue
		}
		b := d.Block(j)
		top := float32(0)
		if !first {
			top = th.Em(th.BlockSpacing)
			if tight {
				top = th.Em(th.ItemSpacing)
			}
			if listDepth == 0 {
				if prevHeading > 0 {
					top = th.Em(th.Headings[prevHeading-1].Bottom)
				}
				if b.Kind == parser.Heading {
					top = max(top, th.Em(th.Headings[b.Level-1].Top))
				}
			}
		}
		row := st.rowOf(r, j, listDepth)
		row.mergedEnd = 0
		advanceTo := j
		if b.Kind == parser.HTMLBlock && d.Block(parent).Kind != parser.Quote {
			if starts, delta := detailsOpenDelta(d.Lines(j)); starts && delta > 0 {
				depth := delta
				for k := b.Next; k < d.Block(parent).Next; k = d.Block(k).Next {
					kb := d.Block(k)
					// 跳过围栏代码块，避免示例代码中字面出现的 </details> 提前截断外层折叠块。
					if kb.Kind == parser.CodeBlock {
						continue
					}
					_, dDelta := detailsOpenDelta(d.Source()[kb.Start:kb.End])
					depth += dDelta
					if depth <= 0 {
						row.mergedEnd = kb.End
						advanceTo = k
						break
					}
				}
			}
		}
		row.top.Set(top)
		st.syncRow(row, j, listDepth, base)
		kids.add(row)
		prevHeading = 0
		if b.Kind == parser.Heading && listDepth == 0 {
			prevHeading = b.Level
		}
		first = false
		j = advanceTo
	}
	st.setKids(r, &kids)
}

func (st *viewState) rowOf(r *blockRow, j, listDepth int) *blockRow {
	k := st.keyOf(j, listDepth)
	row := r.kidMap[k]
	if row == nil {
		row = newRow(k)
		r.kidMap[k] = row
	}
	row.i, row.pass = j, st.pass
	return row
}

func fnv64aString(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

func (st *viewState) hookSignature(r *blockRow, j int, b *parser.Block) [5]uint64 {
	head := (uint64(b.End) << 32) | uint64(b.Revision())
	nextSlot := uint64(b.Next) << 32
	switch b.Kind {
	case parser.Table:
		if st.fade != nil || st.reveal.Active() {
			return [5]uint64{head, nextSlot | (r.tableLinkVer & 0xffffffff), uint64(st.pass), 1, st.imgTick.Peek()}
		}
		var rev, iconRev uint64
		var scope string
		ui.Untrack(func() struct{} {
			rev, scope, _ = st.o.readResolveMeta()
			iconRev = st.o.readLinkIconRev()
			return struct{}{}
		})
		return [5]uint64{head, nextSlot | (r.tableLinkVer & 0xffffffff), rev, iconRev ^ fnv64aString(scope), st.imgTick.Peek()}
	case parser.HTMLBlock:
		raw := ""
		if r.text != nil {
			raw = r.text.Peek()
		}
		var imgRev uint64
		if strings.Contains(raw, "<img") || strings.Contains(raw, "![") {
			imgRev = st.imgTick.Peek()
		}
		return [5]uint64{head, nextSlot, fnv64aString(raw), imgRev, uint64(r.mergedEnd)}
	default:
		var imgRev uint64
		if r.para.QueriedImage || r.key.images {
			imgRev = st.imgTick.Peek()
		}
		return [5]uint64{head, nextSlot, fnv64aString(st.doc.Lines(j)), imgRev, 0}
	}
}

func (st *viewState) syncRow(r *blockRow, j, listDepth int, base spanStyle) {
	d, th, b := st.doc, &st.th, st.doc.Block(j)
	switch b.Kind {
	case parser.Paragraph, parser.Heading, parser.List, parser.CodeBlock:
	default:
		a := float32(1)
		if st.streamEffect != nil {
			fx := st.streamEffect(b.Start, st.th.Text, st.th.FontSize)
			if !fx.Settled && !fx.Transparent {
				a = max(fx.Alpha, fx.ShadowAlpha)
			}
		} else if st.fade != nil {
			a = st.fade(b.Start)
		}
		r.alpha.Set(a)
	}
	switch b.Kind {
	case parser.Paragraph:
		if r.key.images {
			st.syncImages(r, j)
		} else {
			st.syncPara(r, j, base)
		}
	case parser.Heading:
		h := th.Headings[b.Level-1]
		s := base
		s.Heading = true
		if listDepth > 0 {
			s.Weight, s.Color = 600, h.Color
		} else {
			s.Weight, s.Size, s.Color = h.Weight, th.Em(h.Size), h.Color
			if h.LetterSpacing != 0 {
				s.LetterSpacing = s.Size * h.LetterSpacing
			}
		}
		st.syncPara(r, j, s)
	case parser.CodeBlock:
		st.syncCode(r, j)
	case parser.HTMLBlock, parser.MathBlock:
		if r.text == nil {
			r.text = ui.NewSignal("")
		}
		raw := d.Lines(j)
		if b.Kind == parser.HTMLBlock && r.mergedEnd > b.End && r.mergedEnd <= len(d.Source()) {
			raw = d.Source()[b.Start:r.mergedEnd]
		}
		r.text.Set(strings.TrimRight(raw, "\n"))
	case parser.Quote:
		s := base
		if b.Alert == parser.NoAlert {
			s.Color = th.QuoteText
		}
		st.syncKids(r, j, false, listDepth, s)
	case parser.List:
		st.syncList(r, j, listDepth, base)
	case parser.Table:
		st.syncTable(r, j, base)
	case parser.FootnoteDefinition:
		st.syncKids(r, j, false, 0, base)
	}
	if st.matchesBlockHook(b.Kind) {
		now := st.hookSignature(r, j, b)
		if r.ver == nil {
			r.ver, r.hookSeen = ui.NewSignal(0), now
		} else if now != r.hookSeen {
			r.hookSeen = now
			r.ver.Update(func(n int) int { return n + 1 })
		}
	}
}

func (st *viewState) blocks(r *blockRow) {
	ui.For(r.kids, rowKey, func(row *blockRow) { st.block(row) })
}

func (st *viewState) block(r *blockRow) {
	box := ui.Column().Style(style.Dynamic(func() style.Attr {
		s := style.Padding(r.top.Get(), 0, 0, 0)
		if a := r.alpha.Get(); a < 1 {
			return style.Of(s, style.Opacity(a))
		}
		return s
	}))
	r.el = box
	if !st.matchesBlockHook(r.key.kind) {
		box.Children(func() { st.making(r, func() { st.content(r) }) })
		return
	}
	box.Children(func() { st.blockHook(r) })
}

// CurrentHTMLBlockSource 返回当前正在构建的 HTMLBlock 的完整源码（含跨空行合并后的 <details> 区间）；
// 仅限 Options.Block 钩子同步调用，非 HTMLBlock 或无构建上下文时返回空串。
func CurrentHTMLBlockSource() string {
	if building == nil || building.cur == nil || building.cur.text == nil {
		return ""
	}
	return building.cur.text.Peek()
}

func (st *viewState) blockHook(r *blockRow) {
	ui.DynamicOn(r.ver.Get, func(int) {
		st.making(r, func() {
			made := false
			ui.Untrack(func() struct{} {
				made = st.o.Block(st.doc, r.i)
				return struct{}{}
			})
			if !made {
				st.content(r)
			}
		})
	})
}

func (st *viewState) content(r *blockRow) {
	th := &st.th
	switch r.key.kind {
	case parser.Paragraph:
		if r.key.images {
			st.images(r)
		} else {
			st.text(r, style.Attr{})
		}
	case parser.Heading:
		st.heading(r)
	case parser.ThematicBreak:
		ui.Show(func() bool {
			st.watchTheme()
			return !st.th.HideRule
		}, func() {
			ui.Box().Style(style.Height(0.5), style.Background(st.themeColor(func(t *Theme) style.Color { return t.Rule })), style.AlignSelf(style.Stretch), style.Width(style.Fill))
		})
	case parser.CodeBlock:
		st.codeBlock(r)
	case parser.HTMLBlock:
		if st.o.HTML != nil {
			ui.DynamicOn(r.text.Get, func(html string) {
				st.making(r, func() { st.o.HTML(html) })
			})
			return
		}
		st.note(
			ui.Text(r.text).Style(
				style.Font(th.CodeFont),
				style.FontSize(th.Em(th.CodeSize)),
				style.TextColor(st.mutedColor()),
				style.LetterSpacing(0),
			),
			r, nil, 0,
		)
	case parser.MathBlock:
		st.mathBlock(r)
	case parser.Quote:
		if r.key.alert != parser.NoAlert {
			st.alert(r)
			return
		}
		ui.Row().Style(style.Align(style.Stretch)).Children(func() {
			ui.Box().Style(style.Dynamic(func() style.Attr {
				st.watchTheme()
				return style.Of(style.Width(st.th.QuoteBarWidth), style.Background(st.th.QuoteBar), style.NoShrink(true))
			}))
			ui.Column().Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Padding(0, 0, 0, th.Em(0.85)),
				style.TextColor(st.themeColor(func(t *Theme) style.Color { return t.QuoteText })),
			).Children(func() { st.blocks(r) })
		})
	case parser.List:
		st.list(r)
	case parser.Table:
		st.table(r)
	}
}

func (st *viewState) heading(r *blockRow) {
	lvl := r.key.level - 1
	th, h := &st.th, st.th.Headings[lvl]
	colFn := st.themeColor(func(t *Theme) style.Color { return t.Headings[lvl].Color })
	if r.key.listDepth > 0 {
		st.text(r, style.Of(style.FontWeight(style.Weight(600)), style.TextColor(colFn))).Role(ui.RoleHeading).Level(r.key.level)
		return
	}
	s := style.Dynamic(func() style.Attr {
		st.watchTheme()
		curTh := &st.th
		curH := curTh.Headings[lvl]
		size := curTh.Em(curH.Size)
		return style.Of(
			style.FontSize(size),
			style.FontWeight(style.Weight(curH.Weight)),
			style.TextColor(curH.Color),
			optAttr(curH.LineHeight != 0, style.LineHeight(curH.LineHeight)),
			optAttr(curH.LetterSpacing != 0, style.LetterSpacing(size*curH.LetterSpacing)),
		)
	})
	if !h.Rule {
		st.text(r, s).Role(ui.RoleHeading).Level(r.key.level)
		return
	}
	ui.Column().Style(style.Gap(th.Em(0.3))).Children(func() {
		st.text(r, s).Role(ui.RoleHeading).Level(r.key.level)
		ui.Show(func() bool {
			st.watchTheme()
			return !st.th.HideRule
		}, func() {
			ui.Box().Style(style.Height(1), style.Background(st.themeColor(func(t *Theme) style.Color { return t.Rule })))
		})
	})
}

func (st *viewState) mathBlock(r *blockRow) {
	th := &st.th
	if st.o.Math != nil {
		ui.DynamicOn(r.text.Get, func(tex string) {
			st.making(r, func() { st.o.Math(tex) })
		})
		return
	}
	sc := ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.AlignSelf(style.Stretch))
	overX := layout.AttachNativeHorizontalPhysics(sc, nil, layout.NativeScrollHorizontalOptions{})
	sc.Children(func() {
		st.note(ui.Text(r.text).Style(
			style.Font(th.CodeFont),
			style.FontSize(th.Em(th.CodeSize)),
			style.TextColor(st.mutedColor()),
			style.LetterSpacing(0),
			style.NoWrap(true),
			ui.LivePose(func() style.Transform { return style.Transform{X: -overX.Get()} }),
		), r, nil, 0)
	})
}

func (st *viewState) mutedColor() func() style.Color {
	return st.themeColor(func(t *Theme) style.Color { return t.Muted })
}

func (st *viewState) alert(r *blockRow) {
	th, a := &st.th, r.key.alert
	colFn := st.themeColor(func(t *Theme) style.Color {
		if a >= 1 && int(a) <= len(t.Alerts) {
			return t.Alerts[a-1]
		}
		return t.Text
	})
	ui.Row().Style(style.Align(style.Stretch)).Children(func() {
		ui.Box().Style(style.Width(th.QuoteBarWidth), style.Background(colFn), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(0, 0, 0, th.Em(0.85))).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(th.Em(0.5)), style.TextColor(colFn), style.Padding(0, 0, th.Em(th.ItemSpacing*2), 0)).Children(func() {
				if icon := alertIcon(a); icon != nil {
					ui.Icon(icon)
				}
				ui.Text(a.String()).Style(style.FontWeight(style.Weight(th.StrongWeight)))
			})
			st.blocks(r)
		})
	})
}
