// highlight_output.go 为目录列表、grep 检索、JSON、错误堆栈与通用终端输出提供结构化格式化与词法高亮。
package codeview

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/syntax"

	"plume/internal/ui/tokens/theme"
)

// FormatOutput 识别工具输出语义并产出格式化文本、行数统计与语法高亮 Span 切片。
func FormatOutput(raw, toolHint string, isErr bool, maxRunes int, truncNotice, fontFamily string, size float32, ct *editor.Theme, p theme.Palette) FormattedOutput {
	text := strings.TrimRight(raw, "\r\n")
	if text == "" {
		text = raw
	}
	truncated := false
	if maxRunes > 0 {
		if runes := []rune(text); len(runes) > maxRunes {
			text = string(runes[:maxRunes])
			if truncNotice != "" {
				text += "\n" + truncNotice
			}
			truncated = true
		}
	}
	sp := resolveSyntaxPalette(ct, p)
	// 若整体是合法 JSON，优先自动缩进美化并做完整 JSON 词法高亮。
	if !truncated && len(text) <= maxHighlightBytes {
		if pretty, ok := PrettyJSON([]byte(text)); ok {
			return FormattedOutput{
				Kind:      KindJSON,
				KindTag:   "json",
				Text:      pretty,
				LineCount: countNonEmptyLines(pretty),
				Spans:     TokenizeJSON(pretty, fontFamily, size, ct, p),
			}
		}
	}
	lines := strings.Split(text, "\n")
	lineCount := len(lines)
	if len(text) > maxHighlightBytes {
		col := sp.text
		if isErr {
			col = sp.danger
		}
		return FormattedOutput{
			Kind:      outputKindForFallback(isErr),
			KindTag:   outputTagForFallback(isErr),
			Text:      text,
			LineCount: lineCount,
			Spans:     []ui.Span{{Text: text, Style: style.Of(style.Font(fontFamily), style.FontSize(size), style.TextColor(col))}},
			Truncated: truncated,
		}
	}

	if isErr {
		return FormattedOutput{
			Kind:      KindError,
			KindTag:   "error",
			Text:      text,
			LineCount: lineCount,
			Spans:     tokenizeErrorLines(lines, fontFamily, size, sp),
			Truncated: truncated,
		}
	}

	hint := strings.ToLower(strings.TrimSpace(toolHint))
	if hint == "ls" || hint == "glob" || looksLikeDirectoryList(lines) {
		return FormattedOutput{
			Kind:      KindDirectory,
			KindTag:   "dir",
			Text:      text,
			LineCount: countNonEmptyLines(text),
			Spans:     tokenizeDirectoryLines(lines, fontFamily, size, sp),
			Truncated: truncated,
		}
	}
	if hint == "grep" || looksLikeGrepLines(lines) {
		return FormattedOutput{
			Kind:      KindGrep,
			KindTag:   "grep",
			Text:      text,
			LineCount: countNonEmptyLines(text),
			Spans:     tokenizeGrepLines(lines, fontFamily, size, sp),
			Truncated: truncated,
		}
	}
	if hint != "" && !isToolNameNotCodeLang(hint) {
		if lang := syntax.LanguageNamed(hint); lang != nil && lang.Tokenizer != nil {
			return FormattedOutput{
				Kind:      KindCode,
				KindTag:   hint,
				Text:      text,
				LineCount: lineCount,
				Spans:     tokenizeSyntaxLines(lines, lang.Tokenizer, fontFamily, size, ct, sp),
				Truncated: truncated,
			}
		}
	}
	return FormattedOutput{
		Kind:      KindPlain,
		KindTag:   "",
		Text:      text,
		LineCount: lineCount,
		Spans:     tokenizeTerminalLines(lines, fontFamily, size, ct, p, sp),
		Truncated: truncated,
	}
}

func tokenizeDirectoryLines(lines []string, font string, size float32, sp syntaxPalette) []ui.Span {
	out := make([]ui.Span, 0, len(lines)*3)
	for i, line := range lines {
		if i > 0 {
			out = append(out, ui.Span{Text: "\n", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
			continue
		}
		lead := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if lead != "" {
			out = append(out, ui.Span{Text: lead, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
		}
		entry := strings.TrimLeft(line, " \t")
		switch {
		case strings.HasSuffix(entry, "/"):
			base := strings.TrimSuffix(entry, "/")
			out = append(out,
				ui.Span{Text: base, Style: style.Of(style.Font(font), style.FontSize(size), style.FontWeight(500), style.TextColor(sp.cmd))},
				ui.Span{Text: "/", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.faint))},
			)
		case strings.HasPrefix(entry, "."):
			out = append(out, ui.Span{Text: entry, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.muted))})
		default:
			ext := filepath.Ext(entry)
			if ext != "" && ext != entry {
				out = append(out,
					ui.Span{Text: entry[:len(entry)-len(ext)], Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))},
					ui.Span{Text: ext, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.prop))},
				)
			} else {
				out = append(out, ui.Span{Text: entry, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
			}
		}
	}
	return out
}

func tokenizeGrepLines(lines []string, font string, size float32, sp syntaxPalette) []ui.Span {
	out := make([]ui.Span, 0, len(lines)*5)
	for i, line := range lines {
		if i > 0 {
			out = append(out, ui.Span{Text: "\n", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
		}
		if pathPart, lineNo, body, ok := splitGrepLine(line); ok {
			out = append(out,
				ui.Span{Text: pathPart, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.cmd))},
				ui.Span{Text: ":", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.punc))},
				ui.Span{Text: lineNo, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.num))},
				ui.Span{Text: ":", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.punc))},
				ui.Span{Text: body, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))},
			)
			continue
		}
		out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.muted))})
	}
	return out
}

func tokenizeErrorLines(lines []string, font string, size float32, sp syntaxPalette) []ui.Span {
	out := make([]ui.Span, 0, len(lines)*3)
	for i, line := range lines {
		if i > 0 {
			out = append(out, ui.Span{Text: "\n", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.danger))})
		}
		if pathPart, lineNo, body, ok := splitGrepLine(line); ok {
			out = append(out,
				ui.Span{Text: pathPart, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.muted))},
				ui.Span{Text: ":", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.punc))},
				ui.Span{Text: lineNo, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.num))},
				ui.Span{Text: ":", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.punc))},
				ui.Span{Text: body, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.danger))},
			)
			continue
		}
		out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.danger))})
	}
	return out
}

func tokenizeTerminalLines(lines []string, font string, size float32, ct *editor.Theme, p theme.Palette, sp syntaxPalette) []ui.Span {
	out := make([]ui.Span, 0, len(lines)*3)
	for i, line := range lines {
		if i > 0 {
			out = append(out, ui.Span{Text: "\n", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
		case isSectionHeadingLine(trimmed):
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.FontWeight(600), style.TextColor(sp.keyword))})
		case (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
			(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")):
			out = append(out, TokenizeJSON(line, font, size, ct, p)...)
		case isNumericValue(trimmed):
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.num))})
		case isPurePathLine(trimmed):
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.str))})
		case strings.HasPrefix(trimmed, "PASS") || strings.HasPrefix(trimmed, "ok\t") || strings.HasPrefix(trimmed, "OK "):
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.ok))})
		case strings.HasPrefix(trimmed, "FAIL") || strings.HasPrefix(trimmed, "ERROR") || strings.HasPrefix(trimmed, "Error:") || strings.HasPrefix(trimmed, "panic:"):
			out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.danger))})
		case strings.HasSuffix(trimmed, "/") && !strings.ContainsAny(trimmed, " \t"):
			base := strings.TrimSuffix(line, "/")
			out = append(out,
				ui.Span{Text: base, Style: style.Of(style.Font(font), style.FontSize(size), style.FontWeight(500), style.TextColor(sp.cmd))},
				ui.Span{Text: "/", Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.faint))},
			)
		case isSourceFilenameLine(trimmed):
			ext := filepath.Ext(line)
			out = append(out,
				ui.Span{Text: line[:len(line)-len(ext)], Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))},
				ui.Span{Text: ext, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.prop))},
			)
		default:
			if k, sep, v, ok := splitKeyValueLine(line); ok {
				out = append(out,
					ui.Span{Text: k, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.prop))},
					ui.Span{Text: sep, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.punc))},
					ui.Span{Text: v, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))},
				)
			} else {
				out = append(out, ui.Span{Text: line, Style: style.Of(style.Font(font), style.FontSize(size), style.TextColor(sp.text))})
			}
		}
	}
	return out
}
