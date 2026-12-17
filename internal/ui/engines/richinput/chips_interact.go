// chips_interact.go 实现富文本输入框内联芯片的光标插入、原地刷新与去重、悬停/右键坐标命中及剪贴板外拷保真。
package richinput

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"
)

// PresentChipIDs 按正文出现顺序返回当前文档中全部内联芯片的 ID。
func (s *State) PresentChipIDs() []string {
	doc := s.EnsureDoc()
	var ids []string
	for _, para := range doc.Text().Paragraphs() {
		for _, r := range para.Runs {
			if meta, ok := chipMetaOf(r.Attributes); ok {
				ids = append(ids, meta.ID)
			}
		}
	}
	return ids
}

// InsertChipsAtCaret 在当前光标/选区处插入一组原子内联芯片，光标落于末枚芯片之后并同步写回 value。
// 若光标前紧贴非空白普通字符，则自动补一个前置空格。
func (s *State) InsertChipsAtCaret(chips []InlineChip, availW, fontSize, lineHeight float32, value *string) {
	if len(chips) == 0 {
		return
	}
	doc := s.EnsureDoc()
	if !s.initialized {
		s.SyncExternalWithChips(value, chips, availW, fontSize, lineHeight)
	}
	t := doc.Text()
	anchor, caret := doc.Selection()
	start, end := min(anchor, caret), max(anchor, caret)
	start = max(0, min(start, t.Len()))
	end = max(start, min(end, t.Len()))

	needLeadSpace := false
	if start > 0 {
		prevStr := t.Slice(start-1, start).String()
		prevRune, _ := utf8.DecodeRuneInString(prevStr)
		if prevRune != utf8.RuneError && !unicode.IsSpace(prevRune) && prevRune != richtext.ObjectReplacement {
			needLeadSpace = true
		}
	}

	obj := string(richtext.ObjectReplacement)
	doc.Edit(func(e *richtext.Edit) {
		pos := start
		if end > start {
			e.ReplaceString(start, end, "", richtext.Attributes{})
		}
		if needLeadSpace {
			e.ReplaceString(pos, pos, " ", richtext.Attributes{})
			pos++
		}
		for _, chip := range chips {
			at, _ := s.ensureChipAttachment(chip, availW, fontSize, lineHeight)
			attrs := richtext.Attributes{
				Attachment: at,
				Link:       chipLinkPrefix + chip.ID,
			}
			e.ReplaceString(pos, pos, obj, attrs)
			pos++
		}
		e.Select(pos, pos)
	})
	doc.SetTypingAttributes(richtext.Attributes{})
	s.writeBackMarkdown(value)
	s.bumpChips()
}

type chipEditOp struct {
	pos         int
	end         int
	replacement string
}

// SyncChipsInDoc 将当前文档内已有芯片的外观、标签与尺寸同步到最新 chips 清单，同时强制去重（每个 ID 仅保留首个）。
// 当 removeMissing 为 true 时，会从文档中删除已不在 chips 清单中的芯片并清理产生的相邻多余空格。
// 仅在存在结构删除/去重时产生单步 doc.Edit，纯改名/改宽度/改图标零污染撤销栈。
func (s *State) SyncChipsInDoc(chips []InlineChip, removeMissing bool, availW, fontSize, lineHeight float32, value *string) bool {
	doc := s.EnsureDoc()
	byID := make(map[string]InlineChip, len(chips))
	for _, ch := range chips {
		byID[ch.ID] = ch
	}

	t := doc.Text()
	seen := make(map[string]bool, len(chips))
	var ops []chipEditOp
	visualChanged := false

	for paraStart, para := range t.Paragraphs() {
		pos := paraStart
		paraEnd := paraStart
		for _, r := range para.Runs {
			paraEnd += utf8.RuneCountInString(r.Text)
		}
		for _, r := range para.Runs {
			n := utf8.RuneCountInString(r.Text)
			meta, ok := chipMetaOf(r.Attributes)
			if !ok {
				pos += n
				continue
			}
			target, exists := byID[meta.ID]
			if !exists {
				if removeMissing {
					delStart, delEnd := expandChipDeleteGap(t, paraStart, paraEnd, pos, pos+n)
					ops = append(ops, chipEditOp{pos: delStart, end: delEnd, replacement: ""})
				}
				pos += n
				continue
			}
			if seen[meta.ID] {
				// 同一附件或引文在正文中最多绑定 1 枚芯片；重复粘贴出的克隆降级为普通占位文本。
				rep := target.CopyText
				if rep == "" {
					rep = PlaceholderFor(target.PlaceholderToken())
				}
				ops = append(ops, chipEditOp{pos: pos, end: pos + n, replacement: rep})
				pos += n
				continue
			}
			seen[meta.ID] = true
			at, changed := s.ensureChipAttachment(target, availW, fontSize, lineHeight)
			if changed {
				visualChanged = true
			}
			// 若文档持有历史撤销/重做带来的旧指针，原地同步字段并收编进缓存表，避免新增撤销步或每帧重复触发重排。
			if prevAt := r.Attributes.Attachment; prevAt != nil && prevAt != at {
				if prevAt.Name != at.Name || prevAt.Width != at.Width || prevAt.Height != at.Height {
					visualChanged = true
				}
				prevAt.Name = at.Name
				prevAt.Width = at.Width
				prevAt.Height = at.Height
				prevAt.Data = at.Data
				prevAt.Draw = at.Draw
				s.chipAttachments[target.ID] = prevAt
			}
			pos += n
		}
	}

	if len(ops) > 0 {
		anchor, caret := doc.Selection()
		doc.Edit(func(e *richtext.Edit) {
			for i := len(ops) - 1; i >= 0; i-- {
				op := ops[i]
				oldLen := op.end - op.pos
				newLen := utf8.RuneCountInString(op.replacement)
				e.ReplaceString(op.pos, op.end, op.replacement, richtext.Attributes{})
				anchor = remapRuneOffset(anchor, op.pos, oldLen, newLen)
				caret = remapRuneOffset(caret, op.pos, oldLen, newLen)
			}
			n := e.Text().Len()
			anchor = max(0, min(anchor, n))
			caret = max(0, min(caret, n))
			e.Select(anchor, caret)
		})
		s.writeBackMarkdown(value)
		s.bumpChips()
		return true
	}

	if visualChanged {
		s.writeBackMarkdown(value)
		s.bumpChips()
		return true
	}
	return false
}

// expandChipDeleteGap 在删除 [start, end) 芯片时顺带吸收因此产生的双空格或段首/段尾孤立单空格。
func expandChipDeleteGap(t richtext.Text, paraStart, paraEnd, start, end int) (int, int) {
	prevSpace := start > paraStart && isHorizontalSpaceRune(runeAt(t, start-1))
	nextSpace := end < paraEnd && isHorizontalSpaceRune(runeAt(t, end))
	switch {
	case prevSpace && nextSpace:
		return start, end + 1
	case prevSpace && end == paraEnd:
		return start - 1, end
	case nextSpace && start == paraStart:
		return start, end + 1
	default:
		return start, end
	}
}

func runeAt(t richtext.Text, idx int) rune {
	if idx < 0 || idx >= t.Len() {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(t.Slice(idx, idx+1).String())
	return r
}

func isHorizontalSpaceRune(r rune) bool {
	return r == ' ' || r == '\t'
}

func remapRuneOffset(offset, start, oldLen, newLen int) int {
	if offset <= start {
		return offset
	}
	if offset < start+oldLen {
		return start + newLen
	}
	return offset + (newLen - oldLen)
}

func (s *State) writeBackMarkdown(value *string) {
	doc := s.EnsureDoc()
	md := SerializeMarkdown(doc.Text())
	if value != nil {
		*value = md
	}
	s.LastSyncedMD = md
	s.LastDocVersion = doc.Version()
	s.initialized = true
	s.pruneDrawnChips()
}

func (s *State) upsertDrawnChip(id string, rect ui.Rect) {
	for i := range s.drawnChips {
		if s.drawnChips[i].ID == id {
			s.drawnChips[i].Rect = rect
			return
		}
	}
	s.drawnChips = append(s.drawnChips, drawnChipRect{ID: id, Rect: rect})
}

func (s *State) pruneDrawnChips() {
	if len(s.drawnChips) == 0 {
		return
	}
	ids := s.PresentChipIDs()
	if len(ids) == 0 {
		s.drawnChips = s.drawnChips[:0]
		return
	}
	keep := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		keep[id] = struct{}{}
	}
	out := s.drawnChips[:0]
	for _, dc := range s.drawnChips {
		if _, ok := keep[dc.ID]; ok {
			out = append(out, dc)
		}
	}
	s.drawnChips = out
}

func (s *State) hitChipAtWindowPoint(wx, wy float32) (string, ui.Rect, bool) {
	for i := len(s.drawnChips) - 1; i >= 0; i-- {
		dc := s.drawnChips[i]
		if dc.Rect.W > 0 && dc.Rect.H > 0 &&
			wx >= dc.Rect.X && wx <= dc.Rect.X+dc.Rect.W &&
			wy >= dc.Rect.Y && wy <= dc.Rect.Y+dc.Rect.H {
			return dc.ID, dc.Rect, true
		}
	}
	return "", ui.Rect{}, false
}

func (s *State) chipRectByID(id string) ui.Rect {
	for i := len(s.drawnChips) - 1; i >= 0; i-- {
		if s.drawnChips[i].ID == id {
			return s.drawnChips[i].Rect
		}
	}
	return ui.Rect{}
}

// ChipRect 返回指定 ID 内联芯片最近一帧绘制的窗口坐标矩形（若尚未绘制则返回零矩形）。
func (s *State) ChipRect(id string) ui.Rect {
	return s.chipRectByID(id)
}

// chipAwarePlainText 将 richtext.Text 转为保留【label】占位符的纯文本（解决 MyGo 默认复制清空 U+FFFC 问题）。
func chipAwarePlainText(t richtext.Text) string {
	var b strings.Builder
	first := true
	for _, para := range t.Paragraphs() {
		if !first {
			b.WriteByte('\n')
		}
		first = false
		for _, r := range para.Runs {
			if at := r.Attributes.Attachment; at != nil {
				if meta, ok := chipMetaOf(r.Attributes); ok {
					if meta.CopyText != "" {
						b.WriteString(meta.CopyText)
					} else {
						b.WriteString(PlaceholderFor(at.Name))
					}
					continue
				}
			}
			b.WriteString(strings.ReplaceAll(r.Text, string(richtext.ObjectReplacement), ""))
		}
	}
	return b.String()
}

func selectionHasChip(t richtext.Text) bool {
	for _, para := range t.Paragraphs() {
		for _, r := range para.Runs {
			if _, ok := chipMetaOf(r.Attributes); ok {
				return true
			}
		}
	}
	return false
}

func selectedChipIDs(t richtext.Text) []string {
	var ids []string
	for _, para := range t.Paragraphs() {
		for _, r := range para.Runs {
			if meta, ok := chipMetaOf(r.Attributes); ok {
				ids = append(ids, meta.ID)
			}
		}
	}
	return ids
}

// handleChipCopyOrCut 当选区包含内联芯片时接管 copy/cut，确保外部粘贴保留【label】且不克隆重复的内部 ID；
// 若调用方提供 buildCopyData（如携带图片附件的多格式载荷），优先使用其返回的剪贴板数据。
func handleChipCopyOrCut(
	doc *richtext.Document,
	c *ui.Context,
	isCut bool,
	buildCopyData func(plain, markdown string, chipIDs []string) (transfer.Data, bool),
) bool {
	if doc == nil {
		return false
	}
	anchor, caret := doc.Selection()
	a, z := min(anchor, caret), max(anchor, caret)
	if a == z {
		return false
	}
	slice := doc.Text().Slice(a, z)
	if !selectionHasChip(slice) {
		return false
	}
	plain := chipAwarePlainText(slice)
	md := SerializeMarkdown(slice)
	wroteCustom := false
	if buildCopyData != nil {
		if data, ok := buildCopyData(plain, md, selectedChipIDs(slice)); ok {
			c.Clipboard().SetData(data)
			wroteCustom = true
		}
	}
	if !wroteCustom {
		c.Clipboard().SetData(transfer.New(transfer.NewItem(
			transfer.Bytes(transfer.Text, []byte(plain)),
			transfer.Bytes(transfer.Markdown, []byte(md)),
		)))
	}
	if isCut {
		doc.Edit(func(e *richtext.Edit) {
			e.ReplaceString(a, z, "", richtext.Attributes{})
			e.Select(a, a)
		})
	}
	return true
}
