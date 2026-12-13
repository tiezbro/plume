// inline_chips.go 提供带交互式行内附件芯片的纯 UI 富文本段落与选区纯文本还原工具（零业务依赖）。
package display

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	inlineChipMaxWidth  float32 = 240
	inlineChipMinMaxW   float32 = 96
	inlineChipMarginX   float32 = 2
	inlineChipPadX      float32 = 6
	inlineChipPadY      float32 = 2
	inlineChipHoverTime         = 120 * time.Millisecond
)

// InlineChipItem 描述嵌入只读富文本段落中的一枚交互式附件芯片。
type InlineChipItem struct {
	Key         string
	Label       string
	Tooltip     string
	Icon        *ui.SVG
	IconColor   s.Color
	Muted       bool
	OnClick     func()
	ContextMenu func(*ui.Menu)
}

// InlineChipSegment 表示段落中的一段纯文本或一枚内联芯片（二选一）。
type InlineChipSegment struct {
	Text string
	Chip *InlineChipItem
}

// InlineChipParagraphSpec 配置内联芯片段落的排版、主题与动效参数。
type InlineChipParagraphSpec struct {
	Key          string
	FontSize     float32
	LineHeight   float32
	MaxChipW     float32
	TextColor    s.Color
	ReduceMotion bool
	Segments     []InlineChipSegment
}

type drawnInlineChip struct {
	vis      inlineChipVisual
	bg       s.Color
	ink      s.Color
	inkMuted s.Color
	radius   float32
}

func inlineChipBgColor(cur theme.Palette, hovered bool) s.Color {
	if hovered {
		return cur.InkFaint.Alpha(theme.Lerp(0.22, 0.34, cur.DarkMix))
	}
	return cur.InkFaint.Alpha(theme.Lerp(0.13, 0.22, cur.DarkMix))
}

// InlineChipParagraph 渲染包含行内附件芯片的只读富文本段落，支持自动折行、悬停平滑底色、左键点击与右键菜单。
// 返回段落元素及「对象 rune 偏移 -> 【label】」映射，供外层容器在 CopyData 与划词引用中还原干净文本。
func InlineChipParagraph(spec InlineChipParagraphSpec) (ui.Element, map[int]string) {
	controlCursor := theme.ControlCursor()

	palReader := theme.Reader()
	fontSize := spec.FontSize
	if fontSize <= 0 {
		fontSize = theme.FontTitle
	}
	lineHeight := spec.LineHeight
	if lineHeight <= 0 {
		lineHeight = 24.0 / 14.0
	}
	hasCustomText := spec.TextColor.IsSet() && spec.TextColor.A != 0
	resolveInk := func(cur theme.Palette) s.Color {
		if hasCustomText {
			return spec.TextColor
		}
		return cur.Ink
	}

	var chipCache inlineChipCache
	var copyMap map[int]string
	runeOffset := 0

	para := ui.RichText(func() {
		for idx, seg := range spec.Segments {
			if seg.Chip == nil {
				if seg.Text == "" {
					continue
				}
				ui.Text(seg.Text)
				runeOffset += utf8.RuneCountInString(seg.Text)
				continue
			}
			chip := seg.Chip
			vis := chipCache.get(chip, spec.MaxChipW, fontSize, lineHeight)
			chipKey := chip.Key
			if chipKey == "" {
				chipKey = fmt.Sprintf("%s-chip-%d", spec.Key, idx)
			}

			hovered := ui.NewSignal(false)
			var bgAnim *ui.AnimatedColor
			if !spec.ReduceMotion {
				bgAnim = theme.AnimateColorTo(palReader, func() s.Color {
					return inlineChipBgColor(palReader.Get(), hovered.Get())
				}, ui.Animation{
					Duration: inlineChipHoverTime,
					Ease:     ui.EaseOut,
				})
			}

			var chipEl ui.Element
			chipEl = ui.Box().Key(chipKey).
				Role(ui.RoleButton).Label(chip.Label).Focusable().
				Style(
					s.Width(vis.width),
					s.Height(vis.height),
					s.BaselineShift(-vis.descent),
					s.Cursor(controlCursor),
				).
				OnHover(hovered.Set).
				Draw(func(pa *ui.Painter, rect ui.Rect) {
					cur := palReader.Peek()
					rad := cur.RXS
					if rad <= 0 {
						rad = 4
					}
					bg := inlineChipBgColor(cur, hovered.Peek())
					if bgAnim != nil {
						bg = bgAnim.Peek()
					}
					paintInlineChip(pa, rect, drawnInlineChip{
						vis:      vis,
						bg:       bg,
						ink:      resolveInk(cur),
						inkMuted: cur.InkMuted,
						radius:   rad,
					})
				})
			if bgAnim != nil {
				ui.Watch(bgAnim.Get, func(_, _ s.Color) { chipEl.Repaint() })
			} else {
				ui.Watch(hovered.Get, func(_, _ bool) { chipEl.Repaint() })
			}
			theme.RepaintOn(chipEl, palReader)

			if chip.OnClick != nil {
				chipEl.OnClick(chip.OnClick)
			}
			if chip.ContextMenu != nil {
				chipEl.ContextMenu(chip.ContextMenu)
			}
			if chip.Tooltip != "" {
				chipEl.Tooltip(chip.Tooltip)
			} else if vis.display != chip.Label && chip.Label != "" {
				chipEl.Tooltip(chip.Label)
			}

			if copyMap == nil {
				copyMap = make(map[int]string, 4)
			}
			copyMap[runeOffset] = "【" + chip.Label + "】"
			runeOffset++
		}
	})
	if spec.Key != "" {
		para.Key(spec.Key)
	}
	textColorAttr := s.TextColor(theme.ColorOf(palReader, resolveInk))
	if hasCustomText {
		textColorAttr = s.TextColor(spec.TextColor)
	}
	para.Style(s.FontSize(fontSize), s.LineHeight(lineHeight), textColorAttr)
	return para, copyMap
}

// FormatSelectedTexts 将容器选区切片整理为可读纯文本：
// 芯片占位符 U+FFFC 按 chipMap 还原为【label】，其余对象占位符与链接图标连接符 U+2060 统一剥离。
func FormatSelectedTexts(parts []ui.SelectedText, chipMap map[ui.Element]map[int]string) string {
	if len(parts) == 0 {
		return ""
	}
	var out []string
	for _, part := range parts {
		runes := []rune(part.Text)
		start := min(max(part.Start, 0), len(runes))
		end := min(max(part.End, start), len(runes))
		if end <= start {
			continue
		}
		byIdx := chipMap[part.Element]
		var b strings.Builder
		for idx := start; idx < end; idx++ {
			r := runes[idx]
			if r == '\uFFFC' {
				if rep, ok := byIdx[idx]; ok {
					b.WriteString(rep)
				}
				continue
			}
			if r == '\u2060' {
				continue
			}
			b.WriteRune(r)
		}
		if text := strings.TrimSpace(b.String()); text != "" {
			out = append(out, text)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// CopyDataForSelection 为 Selectable 容器生成带内联芯片文本还原能力的 CopyData 剪贴板数据。
func CopyDataForSelection(parts []ui.SelectedText, chipMap map[ui.Element]map[int]string) transfer.Data {
	return transfer.TextData(FormatSelectedTexts(parts, chipMap))
}
