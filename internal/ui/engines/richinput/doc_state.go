// Package richinput 提供面向对话输入框的 L2 原生富文本编辑引擎（基于 MyGo ui/richtext）。
// 本文件负责 State 文档状态机与外部 Markdown 字符串的双向同步、局部纯文本替换及光标上下文判定。
package richinput

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"plume/internal/ui/tokens/theme"
)

// State 持有富文本输入框的单一文档状态源、外部字符串同步游标与内联芯片渲染态。
type State struct {
	Doc            *richtext.Document
	LastSyncedMD   string
	LastDocVersion uint64
	LastHeight     float32
	initialized    bool

	renderPalette   theme.Palette
	drawnChips      []drawnChipRect
	hoveredChipID   string
	contextChipID   string
	wrapEl          ui.Element
	editorEl        ui.Element
	chipVisuals     map[string]*chipVisual
	chipAttachments map[string]*richtext.Attachment
	chipsLayoutGen  int
	chipsRev        *ui.Signal[int]
	composingSig    *ui.Signal[bool]
	preeditSig      *ui.Signal[string]
	viewGen         uint64
	imeGen          uint64
	onComposeChange func(string)
	lastAvailW      float32
	lastFontSize    float32
	lastLineHeight  float32
}

func (s *State) ensureSignals() {
	if s == nil {
		return
	}
	if s.chipsRev == nil {
		s.chipsRev = ui.NewSignal(s.chipsLayoutGen)
	}
	if s.composingSig == nil {
		s.composingSig = ui.NewSignal(false)
	}
	if s.preeditSig == nil {
		s.preeditSig = ui.NewSignal("")
	}
}

// Composing 报告输入框当前是否处于中文/日文等 IME 组合输入态（非响应式读取）。
func (s *State) Composing() bool {
	if s == nil || s.composingSig == nil {
		return false
	}
	return s.composingSig.Peek()
}

// PreeditText 返回当前 IME 组合态的预编辑文本（非响应式读取；非组合态为空串）。
func (s *State) PreeditText() string {
	if s == nil || s.preeditSig == nil {
		return ""
	}
	return s.preeditSig.Peek()
}

// WatchComposing 响应式读取当前 IME 组合输入态，供上层 ui.Watch/ui.Memo 订阅。
func (s *State) WatchComposing() bool {
	if s == nil {
		return false
	}
	s.ensureSignals()
	return s.composingSig.Get()
}

// WatchPreedit 响应式读取当前 IME 预编辑文本，供上层自动补全在组合输入期间实时筛选。
func (s *State) WatchPreedit() string {
	if s == nil {
		return ""
	}
	s.ensureSignals()
	return s.preeditSig.Get()
}

func (s *State) bumpChips() {
	if s == nil {
		return
	}
	s.chipsLayoutGen++
	if s.chipsRev != nil {
		s.chipsRev.Set(s.chipsLayoutGen)
	}
}

func (s *State) chipsVersion() int {
	if s == nil || s.chipsRev == nil {
		return 0
	}
	return s.chipsRev.Get()
}

// Editor 返回当前挂载的底层 richtext 编辑器元素（未挂载时 Valid() 为 false）。
func (s *State) Editor() ui.Element {
	if s == nil {
		return ui.Element{}
	}
	return s.editorEl
}

// EnsureDoc 懒初始化并返回非 nil 的底层 richtext.Document。
func (s *State) EnsureDoc() *richtext.Document {
	if s.Doc == nil {
		s.Doc = richtext.NewDocument(richtext.Text{})
	}
	return s.Doc
}

// SyncExternal 在编辑器文档与外部 Markdown 字符串指针 value 之间执行双向同步。
// 当用户在编辑器内产生新改动时将最新 Markdown 写回 *value 并返回 true；
// 首次初始化或检测到外部直接改写 *value 时同步到文档并返回 false。
func (s *State) SyncExternal(value *string) (userEdited bool) {
	return s.SyncExternalWithChips(value, nil, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
}

// SyncExternalWithChips 与 SyncExternal 相同，但在外部同步 Markdown 时按 chips 清单将【label】解析为原子内联芯片。
func (s *State) SyncExternalWithChips(value *string, chips []InlineChip, availW, fontSize, lineHeight float32) (userEdited bool) {
	s.rememberChipMetrics(availW, fontSize, lineHeight)
	doc := s.EnsureDoc()
	if !s.initialized {
		md := ""
		if value != nil {
			md = *value
		}
		doc.SetText(s.parseMarkdownWithChips(md, chips, s.lastAvailW, s.lastFontSize, s.lastLineHeight))
		s.LastSyncedMD = md
		s.LastDocVersion = doc.Version()
		s.initialized = true
		return false
	}
	if doc.Version() != s.LastDocVersion {
		md := SerializeMarkdown(doc.Text())
		if value != nil {
			*value = md
		}
		s.LastSyncedMD = md
		s.LastDocVersion = doc.Version()
		return true
	}
	if value != nil && *value != s.LastSyncedMD {
		s.SetMarkdownWithChips(*value, value, chips, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
		return false
	}
	return false
}

// SetMarkdown 用指定 Markdown 重置文档内容、清空撤销栈、将光标置于末尾并同步写回 value。
// 适用于会话切换或发送后清空等跨上下文重置场景。
func (s *State) SetMarkdown(md string, value *string) {
	s.SetMarkdownWithChips(md, value, nil, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
}

// ClearIMEPreedit 清空当前 IME 组合输入态与预编辑串，适用于跨会话复用输入框时的状态隔离。
func (s *State) ClearIMEPreedit() {
	if s == nil {
		return
	}
	if s.Composing() || s.PreeditText() != "" {
		s.setIMEPreedit("")
		return
	}
	s.imeGen++
}

// SetMarkdownWithChips 用指定 Markdown 与当前芯片清单重置文档内容、清空撤销栈并同步写回 value。
func (s *State) SetMarkdownWithChips(md string, value *string, chips []InlineChip, availW, fontSize, lineHeight float32) {
	s.rememberChipMetrics(availW, fontSize, lineHeight)
	doc := s.EnsureDoc()
	doc.SetText(s.parseMarkdownWithChips(md, chips, s.lastAvailW, s.lastFontSize, s.lastLineHeight))
	doc.SetTypingAttributes(richtext.Attributes{})
	n := doc.Text().Len()
	doc.SetSelection(n, n)
	if value != nil {
		*value = md
	}
	s.LastSyncedMD = md
	s.LastDocVersion = doc.Version()
	s.initialized = true
	s.ClearIMEPreedit()
	s.pruneDrawnChips()
}

// ReplaceMarkdown 将当前文档作为单步可撤销编辑替换为 md 解析出的富文本，光标落于末尾并同步写回 value。
// 适用于欢迎页建议芯片、Git 填词、撤回恢复与草稿推送等需要支持 Cmd+Z 撤销回原草稿的场景。
func (s *State) ReplaceMarkdown(md string, value *string) {
	s.ReplaceMarkdownWithChips(md, value, nil, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
}

// ReplaceMarkdownWithChips 与 ReplaceMarkdown 相同，但按 chips 清单将【label】解析为原子内联芯片。
func (s *State) ReplaceMarkdownWithChips(md string, value *string, chips []InlineChip, availW, fontSize, lineHeight float32) {
	s.rememberChipMetrics(availW, fontSize, lineHeight)
	doc := s.EnsureDoc()
	parsed := s.parseMarkdownWithChips(md, chips, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
	end := parsed.Len()
	doc.Edit(func(e *richtext.Edit) {
		e.Replace(0, e.Text().Len(), parsed)
		// richtext.Text.Replace 不继承替换文本的 ParagraphStyle.ID，且空替换会保留旧段样式；
		// 在同一步撤销内逐段回写目标样式（含代码块语言 ID），保证替换与撤销均无损。
		for start, para := range parsed.Paragraphs() {
			targetStyle := para.Style
			e.FormatParagraphs(start, start, func(ps *richtext.ParagraphStyle) {
				*ps = targetStyle
			})
		}
		e.Select(end, end)
	})
	doc.SetTypingAttributes(richtext.Attributes{})
	if value != nil {
		*value = md
	}
	s.LastSyncedMD = md
	s.LastDocVersion = doc.Version()
	s.initialized = true
	s.pruneDrawnChips()
}

// InsertMarkdownWithChipsAtCaret 在当前光标或选区处以单步可撤销编辑插入含原子内联芯片的 Markdown 片段，
// 光标落于插入内容末尾并同步写回 value。
func (s *State) InsertMarkdownWithChipsAtCaret(md string, chips []InlineChip, availW, fontSize, lineHeight float32, value *string) {
	s.rememberChipMetrics(availW, fontSize, lineHeight)
	doc := s.EnsureDoc()
	if !s.initialized {
		s.SyncExternalWithChips(value, chips, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
	}
	parsed := s.parseMarkdownWithChips(md, chips, s.lastAvailW, s.lastFontSize, s.lastLineHeight)
	t := doc.Text()
	anchor, caret := doc.Selection()
	start, end := min(anchor, caret), max(anchor, caret)
	start = max(0, min(start, t.Len()))
	end = max(start, min(end, t.Len()))
	replaceAll := start == 0 && end == t.Len()
	nextCaret := start + parsed.Len()
	doc.Edit(func(e *richtext.Edit) {
		e.Replace(start, end, parsed)
		if replaceAll {
			for pStart, para := range parsed.Paragraphs() {
				targetStyle := para.Style
				e.FormatParagraphs(pStart, pStart, func(ps *richtext.ParagraphStyle) {
					*ps = targetStyle
				})
			}
		}
		e.Select(nextCaret, nextCaret)
	})
	doc.SetTypingAttributes(richtext.Attributes{})
	s.writeBackMarkdown(value)
	s.bumpChips()
}

func (s *State) rememberChipMetrics(availW, fontSize, lineHeight float32) {
	if availW > 0 {
		s.lastAvailW = availW
	}
	if fontSize > 0 {
		s.lastFontSize = fontSize
	}
	if lineHeight > 0 {
		s.lastLineHeight = lineHeight
	}
}

func (s *State) parseMarkdownWithChips(md string, chips []InlineChip, availW, fontSize, lineHeight float32) richtext.Text {
	if len(chips) == 0 {
		return ParseMarkdown(md)
	}
	return ParseMarkdownWithChips(md, chips, func(ch InlineChip) *richtext.Attachment {
		at, _ := s.ensureChipAttachment(ch, availW, fontSize, lineHeight)
		return at
	})
}

// ReplacePlainRange 在文档 rune 坐标系中原地替换 [startRune, endRune) 为纯文本 replacement，
// 保留其余段落的富文本格式与撤销栈，并将光标定位到 cursorRune 后立即同步到 value。
func (s *State) ReplacePlainRange(startRune, endRune int, replacement string, cursorRune int, value *string) {
	doc := s.EnsureDoc()
	n := doc.Text().Len()
	startRune = max(0, min(startRune, n))
	endRune = max(startRune, min(endRune, n))
	if startRune != endRune || replacement != "" {
		doc.Edit(func(e *richtext.Edit) {
			e.ReplaceString(startRune, endRune, replacement, richtext.Attributes{})
			e.Select(cursorRune, cursorRune)
		})
	} else {
		doc.SetSelection(cursorRune, cursorRune)
	}
	md := SerializeMarkdown(doc.Text())
	if value != nil {
		*value = md
	}
	s.LastSyncedMD = md
	s.LastDocVersion = doc.Version()
	s.initialized = true
	s.pruneDrawnChips()
}

// PlainText 返回文档去除全部富文本属性后的纯文本内容。
func (s *State) PlainText() string {
	return s.EnsureDoc().Text().String()
}

// Markdown 返回当前文档经无损友好编解码器序列化后的 Markdown 文本。
func (s *State) Markdown() string {
	return SerializeMarkdown(s.EnsureDoc().Text())
}

// Selection 返回当前文档选区的锚点与光标 rune 偏移。
func (s *State) Selection() (anchor, caret int) {
	return s.EnsureDoc().Selection()
}

// SetCaret 将文档选区折叠到指定 rune 位置（自动钳制在文档长度范围内）。
func (s *State) SetCaret(pos int) {
	doc := s.EnsureDoc()
	n := doc.Text().Len()
	pos = max(0, min(pos, n))
	doc.SetSelection(pos, pos)
}

// SetCaretEnd 将文档选区折叠到文本末尾。
func (s *State) SetCaretEnd() {
	doc := s.EnsureDoc()
	n := doc.Text().Len()
	doc.SetSelection(n, n)
}

// CaretInCode 报告当前光标是否位于代码块段落或行内代码 run 内部。
func (s *State) CaretInCode() bool {
	doc := s.EnsureDoc()
	t := doc.Text()
	_, caret := doc.Selection()
	if t.ParagraphStyleAt(caret).CodeBlock {
		return true
	}
	return doc.TypingAttributes().Code
}

// CaretInPlainFirstPara 报告当前光标是否位于第 0 段且该段为普通正文样式（非标题/列表/引用/代码块），
// 供行首斜杠命令补全判定使用。
func (s *State) CaretInPlainFirstPara() bool {
	doc := s.EnsureDoc()
	t := doc.Text()
	_, caret := doc.Selection()
	ps, _ := t.ParagraphRange(caret)
	if ps != 0 {
		return false
	}
	st := t.ParagraphStyleAt(0)
	return st.Heading == 0 && st.List == richtext.NoList && !st.Quote && !st.CodeBlock && st.Indent == 0
}

// handleShiftEnter 在 Shift+Enter 时处理带语言的围栏开启（```<lang>）、代码块内围栏退出（```），
// 并在文末段落哨兵属性被上游行内快捷格式污染时单步换行并复位新段哨兵属性，防止格式泄漏到后续段落。
func handleShiftEnter(doc *richtext.Document) bool {
	anchor, caret := doc.Selection()
	if anchor != caret {
		return false
	}
	t := doc.Text()
	st := t.ParagraphStyleAt(caret)
	ps, pe := t.ParagraphRange(caret)
	line := t.Slice(ps, pe).String()

	if st.CodeBlock {
		if strings.TrimSpace(line) != "```" {
			return false
		}
		doc.Edit(func(e *richtext.Edit) {
			e.ReplaceString(ps, pe, "", richtext.Attributes{})
			e.FormatParagraphs(ps, ps, func(s *richtext.ParagraphStyle) {
				s.CodeBlock = false
				s.ID = ""
			})
			e.Select(ps, ps)
		})
		return true
	}

	if caret == pe && st.Heading == 0 && st.List == richtext.NoList {
		if lang, ok := strings.CutPrefix(line, "```"); ok && lang != "" &&
			!strings.Contains(lang, "`") && strings.IndexFunc(lang, unicode.IsSpace) < 0 {
			doc.Edit(func(e *richtext.Edit) {
				e.ReplaceString(ps, pe, "", richtext.Attributes{})
				e.FormatParagraphs(ps, ps, func(s *richtext.ParagraphStyle) {
					*s = richtext.ParagraphStyle{
						CodeBlock:  true,
						Indent:     s.Indent,
						Quote:      s.Quote,
						QuoteDepth: s.QuoteDepth,
						ID:         CodeBlockLangID(lang),
					}
				})
				e.Select(ps, ps)
			})
			return true
		}
	}

	// MyGo richtext 的 inlineShortcut 在文末调用 Format 会将结束哨兵 run 染成粗/斜/删除线；
	// 换行时若当前 typing 属性已回归普通态，则在同一步撤销内插入换行并清净新段哨兵。
	if caret == pe && ps < pe && caret == t.Len() {
		typing := doc.TypingAttributes()
		sentinel := t.AttributesAt(caret)
		if extendingAttrs(sentinel) != extendingAttrs(typing) {
			doc.Edit(func(e *richtext.Edit) {
				e.ReplaceString(caret, caret, "\n", typing)
				e.FormatParagraphs(caret+1, caret+1, func(s *richtext.ParagraphStyle) {
					if s.Heading > 0 {
						s.Heading = 0
					}
					s.Checked = false
				})
				e.Format(caret, caret+1, func(a *richtext.Attributes) { *a = typing })
				e.Select(caret+1, caret+1)
			})
			doc.SetTypingAttributes(typing)
			return true
		}
	}
	return false
}

func extendingAttrs(a richtext.Attributes) richtext.Attributes {
	a.Link = ""
	a.Code = false
	a.Tag = ""
	a.Attachment = nil
	return a
}
