// html.go 负责把 Markdown 中允许的 HTML 容器拆成安全的结构数据，不把不可信 HTML 交给原生控件。
package syntax

import (
	"html"
	"strings"
	"unicode"
)

// HTMLAlign 是 HTML 容器允许继承给内容的文本对齐方式。
type HTMLAlign uint8

const (
	HTMLAlignNone HTMLAlign = iota
	HTMLAlignLeft
	HTMLAlignCenter
	HTMLAlignRight
)

// HTMLContainer 是一个安全的块级 HTML 容器。Body 仍是 Markdown 源，渲染器应把它交回 Markdown 解析器。
type HTMLContainer struct {
	Tag   string
	Align HTMLAlign
	Body  string
}

// HTMLDetails 是 <details> 的安全结构。Summary 是 Markdown 源，而不是原始 HTML。
type HTMLDetails struct {
	Summary string
	Body    string
	Open    bool
}

var htmlContainerTags = map[string]struct{}{
	"article": {}, "aside": {}, "center": {}, "div": {}, "figure": {}, "figcaption": {},
	"footer": {}, "header": {}, "main": {}, "p": {}, "section": {},
}

// ParseHTMLContainer 解析一个完整的、单一的块级 HTML 容器。
//
// 只返回标签名、对齐方式和内部 Markdown；属性、脚本、事件处理器和未知标签不会进入结果。
// 容器必须首尾配对且不能在外层再拼接兄弟节点，避免把不可信 HTML 当作原生 UI。
func ParseHTMLContainer(source string) (HTMLContainer, bool) {
	text := strings.TrimSpace(source)
	open, ok := htmlTagAt(text, 0)
	if !ok || open.Closing || open.SelfClosing {
		return HTMLContainer{}, false
	}
	if _, allowed := htmlContainerTags[open.Name]; !allowed {
		return HTMLContainer{}, false
	}
	closeStart, closeEnd, ok := matchingHTMLClose(text, open)
	if !ok || strings.TrimSpace(text[closeEnd:]) != "" {
		return HTMLContainer{}, false
	}
	body := text[open.End:closeStart]
	return HTMLContainer{Tag: open.Name, Align: htmlAlign(open.Attrs), Body: body}, true
}

// DetailsOpenDelta 扫描源码片段中的 <details> 开闭标签，返回是否以未闭合的 <details> 开头及净开合深度差。
func DetailsOpenDelta(source string) (startsOpen bool, delta int) {
	trimmed := strings.TrimSpace(source)
	if first, ok := htmlTagAt(trimmed, 0); ok && first.Name == "details" && !first.Closing && !first.SelfClosing {
		startsOpen = true
	}
	for at := 0; at < len(source); {
		rel := strings.IndexByte(source[at:], '<')
		if rel < 0 {
			break
		}
		at += rel
		tag, ok := htmlTagAt(source, at)
		if !ok {
			at++
			continue
		}
		if tag.Name == "details" && !tag.SelfClosing {
			if tag.Closing {
				delta--
			} else {
				delta++
			}
		}
		at = tag.End
	}
	return startsOpen, delta
}

// ParseHTMLDetails 解析一个完整的、单一的 <details> 容器。
//
// summary 的实体会先还原为文字，再由调用方用 Markdown.View 渲染，因此不会产生可执行 HTML。
func ParseHTMLDetails(source string) (HTMLDetails, bool) {
	text := strings.TrimSpace(source)
	open, ok := htmlTagAt(text, 0)
	if !ok || open.Name != "details" || open.Closing || open.SelfClosing {
		return HTMLDetails{}, false
	}
	closeStart, closeEnd, ok := matchingHTMLClose(text, open)
	if !ok || strings.TrimSpace(text[closeEnd:]) != "" {
		return HTMLDetails{}, false
	}
	inner := text[open.End:closeStart]
	summary, body := splitHTMLSummary(inner)
	return HTMLDetails{
		Summary: sanitizeMarkdownInlineHTML(html.UnescapeString(strings.TrimSpace(summary))),
		Body:    body,
		Open:    htmlBoolAttr(open.Attrs, "open"),
	}, true
}

type htmlTag struct {
	Name        string
	Attrs       string
	End         int
	Closing     bool
	SelfClosing bool
}

func htmlTagAt(source string, start int) (htmlTag, bool) {
	if start >= len(source) || source[start] != '<' {
		return htmlTag{}, false
	}
	i := start + 1
	closing := false
	if i < len(source) && source[i] == '/' {
		closing = true
		i++
	}
	nameStart := i
	for i < len(source) && (unicode.IsLetter(rune(source[i])) || unicode.IsDigit(rune(source[i]))) {
		i++
	}
	if i == nameStart {
		return htmlTag{}, false
	}
	name := strings.ToLower(source[nameStart:i])
	quote := byte(0)
	end := i
	for ; end < len(source); end++ {
		switch source[end] {
		case '\'', '"':
			if quote == 0 {
				quote = source[end]
			} else if quote == source[end] {
				quote = 0
			}
		case '>':
			if quote == 0 {
				attrs := strings.TrimSpace(source[i:end])
				selfClosing := strings.HasSuffix(attrs, "/")
				if selfClosing {
					attrs = strings.TrimSpace(strings.TrimSuffix(attrs, "/"))
				}
				return htmlTag{Name: name, Attrs: attrs, End: end + 1, Closing: closing, SelfClosing: selfClosing}, true
			}
		}
	}
	return htmlTag{}, false
}

func advanceCodeFence(line string, fenceChar byte, fenceLen int) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return fenceChar, fenceLen, fenceLen > 0
	}
	if fenceLen == 0 {
		ch := line[i]
		if ch != '`' && ch != '~' {
			return 0, 0, false
		}
		n := 0
		for i+n < len(line) && line[i+n] == ch {
			n++
		}
		if n < 3 {
			return 0, 0, false
		}
		if ch == '`' && strings.ContainsRune(line[i+n:], '`') {
			return 0, 0, false
		}
		return ch, n, true
	}
	if line[i] == fenceChar {
		n := 0
		for i+n < len(line) && line[i+n] == fenceChar {
			n++
		}
		if n >= fenceLen && strings.TrimSpace(line[i+n:]) == "" {
			return 0, 0, true
		}
	}
	return fenceChar, fenceLen, true
}

func matchingHTMLClose(source string, opening htmlTag) (start, end int, ok bool) {
	depth := 1
	var fenceChar byte
	fenceLen := 0
	at := opening.End
	for at < len(source) {
		lineEnd := strings.IndexByte(source[at:], '\n')
		nextLine := len(source)
		if lineEnd >= 0 {
			lineEnd += at
			nextLine = lineEnd + 1
		} else {
			lineEnd = len(source)
		}
		line := strings.TrimSuffix(source[at:lineEnd], "\r")
		if at == opening.End || source[at-1] == '\n' {
			var skip bool
			fenceChar, fenceLen, skip = advanceCodeFence(line, fenceChar, fenceLen)
			if skip {
				at = nextLine
				continue
			}
		}
		for pos := at; pos < lineEnd; {
			rel := strings.IndexByte(source[pos:lineEnd], '<')
			if rel < 0 {
				break
			}
			pos += rel
			tag, found := htmlTagAt(source, pos)
			if !found {
				pos++
				continue
			}
			if tag.Name != opening.Name {
				pos = tag.End
				continue
			}
			if tag.Closing {
				depth--
				if depth == 0 {
					return pos, tag.End, true
				}
			} else if !tag.SelfClosing {
				depth++
			}
			pos = tag.End
		}
		at = nextLine
	}
	return 0, 0, false
}

func splitHTMLSummary(inner string) (summary, body string) {
	at := 0
	for at < len(inner) {
		rel := strings.IndexByte(inner[at:], '<')
		if rel < 0 {
			break
		}
		at += rel
		tag, ok := htmlTagAt(inner, at)
		if !ok {
			at++
			continue
		}
		if tag.Name != "summary" || tag.Closing || tag.SelfClosing {
			at = tag.End
			continue
		}
		closeStart, closeEnd, ok := matchingHTMLClose(inner, tag)
		if !ok {
			return "", inner
		}
		return inner[tag.End:closeStart], inner[:at] + inner[closeEnd:]
	}
	return "", inner
}

func htmlAlign(attrs string) HTMLAlign {
	value := strings.ToLower(strings.TrimSpace(htmlAttr(attrs, "align")))
	if value == "" {
		style := strings.ToLower(htmlAttr(attrs, "style"))
		if at := strings.Index(style, "text-align"); at >= 0 {
			style = style[at+len("text-align"):]
			if colon := strings.IndexByte(style, ':'); colon >= 0 {
				fields := strings.Fields(strings.TrimSpace(style[colon+1:]))
				if len(fields) > 0 {
					value = fields[0]
				}
			}
		}
	}
	switch value {
	case "center", "middle":
		return HTMLAlignCenter
	case "right":
		return HTMLAlignRight
	case "left":
		return HTMLAlignLeft
	default:
		return HTMLAlignNone
	}
}

func htmlBoolAttr(attrs, name string) bool {
	return htmlAttrPresent(attrs, name)
}

func htmlAttrPresent(attrs, name string) bool {
	wanted := strings.ToLower(name)
	for len(attrs) > 0 {
		attrs = strings.TrimLeft(attrs, " \t\r\n")
		if attrs == "" {
			return false
		}
		i := 0
		for i < len(attrs) && (unicode.IsLetter(rune(attrs[i])) || unicode.IsDigit(rune(attrs[i])) || attrs[i] == '-' || attrs[i] == '_') {
			i++
		}
		if i == 0 {
			attrs = attrs[1:]
			continue
		}
		key := strings.ToLower(attrs[:i])
		attrs = strings.TrimLeft(attrs[i:], " \t\r\n")
		if key == wanted {
			return true
		}
		if !strings.HasPrefix(attrs, "=") {
			continue
		}
		attrs = strings.TrimLeft(attrs[1:], " \t\r\n")
		if len(attrs) > 0 && (attrs[0] == '\'' || attrs[0] == '"') {
			quote := attrs[0]
			if end := strings.IndexByte(attrs[1:], quote); end >= 0 {
				attrs = attrs[end+2:]
			} else {
				return false
			}
			continue
		}
		if end := strings.IndexAny(attrs, " \t\r\n"); end >= 0 {
			attrs = attrs[end:]
		} else {
			return false
		}
	}
	return false
}

func sanitizeMarkdownInlineHTML(source string) string {
	// 保留 Markdown 文本和标记，只移除 HTML 标签本身，再交回 Markdown
	// 解析器；这样不可信属性和脚本不会进入原生 UI 或 HTML 解析路径。
	var out strings.Builder
	for at := 0; at < len(source); {
		rel := strings.IndexByte(source[at:], '<')
		if rel < 0 {
			out.WriteString(source[at:])
			break
		}
		out.WriteString(source[at : at+rel])
		start := at + rel
		tag, ok := htmlTagAt(source, start)
		if !ok {
			out.WriteString("&lt;")
			at = start + 1
			continue
		}
		at = tag.End
	}
	return out.String()
}

func htmlAttr(attrs, name string) string {
	for len(attrs) > 0 {
		attrs = strings.TrimLeft(attrs, " \t\r\n")
		if attrs == "" {
			return ""
		}
		i := 0
		for i < len(attrs) && (unicode.IsLetter(rune(attrs[i])) || unicode.IsDigit(rune(attrs[i])) || attrs[i] == '-' || attrs[i] == '_') {
			i++
		}
		if i == 0 {
			attrs = attrs[1:]
			continue
		}
		key := strings.ToLower(attrs[:i])
		attrs = strings.TrimLeft(attrs[i:], " \t\r\n")
		if !strings.HasPrefix(attrs, "=") {
			if key == strings.ToLower(name) {
				return ""
			}
			continue
		}
		attrs = strings.TrimLeft(attrs[1:], " \t\r\n")
		value := attrs
		if len(attrs) > 0 && (attrs[0] == '\'' || attrs[0] == '"') {
			quote := attrs[0]
			if end := strings.IndexByte(attrs[1:], quote); end >= 0 {
				value = attrs[1 : end+1]
				attrs = attrs[end+2:]
			} else {
				return ""
			}
		} else {
			end := strings.IndexAny(attrs, " \t\r\n")
			if end < 0 {
				value, attrs = attrs, ""
			} else {
				value, attrs = attrs[:end], attrs[end:]
			}
		}
		if key == strings.ToLower(name) {
			return html.UnescapeString(value)
		}
	}
	return ""
}
