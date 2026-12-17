// highlight_detect.go 提供工具输出内容形态启发式判定与行内键值/grep 拆分纯函数。
package codeview

import (
	"path/filepath"
	"strings"
)

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func outputKindForFallback(isErr bool) OutputKind {
	if isErr {
		return KindError
	}
	return KindPlain
}

func outputTagForFallback(isErr bool) string {
	if isErr {
		return "error"
	}
	return ""
}

func countNonEmptyLines(s string) int {
	if s == "" {
		return 0
	}
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return n
}

func looksLikeDirectoryList(lines []string) bool {
	if len(lines) < 2 {
		return false
	}
	nonEmpty, dirOrFile := 0, 0
	hasSlash := false
	for _, raw := range lines {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		nonEmpty++
		if strings.ContainsAny(s, " \t") {
			return false
		}
		if strings.HasSuffix(s, "/") {
			hasSlash = true
			dirOrFile++
		} else if strings.Contains(s, ".") || strings.Contains(s, "/") {
			dirOrFile++
		}
	}
	return nonEmpty >= 2 && hasSlash && dirOrFile*4 >= nonEmpty*3
}

func looksLikeGrepLines(lines []string) bool {
	matched, nonEmpty := 0, 0
	for _, raw := range lines {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		nonEmpty++
		if _, _, _, ok := splitGrepLine(s); ok {
			matched++
		}
	}
	return nonEmpty >= 1 && matched*2 >= nonEmpty
}

func splitGrepLine(line string) (pathPart, lineNo, body string, ok bool) {
	c1 := strings.IndexByte(line, ':')
	if c1 <= 0 {
		return "", "", "", false
	}
	rest := line[c1+1:]
	c2 := strings.IndexByte(rest, ':')
	if c2 <= 0 {
		return "", "", "", false
	}
	num := rest[:c2]
	if !isAllDigits(num) {
		return "", "", "", false
	}
	p := line[:c1]
	if strings.ContainsAny(p, " \t") {
		return "", "", "", false
	}
	return p, num, rest[c2+1:], true
}

func isToolNameNotCodeLang(hint string) bool {
	switch hint {
	case "bash", "sh", "zsh", "shell", "console", "terminal", "monitor", "ls", "glob", "grep", "read", "write", "edit", "web_search", "web_fetch", "mcp_call":
		return true
	default:
		return false
	}
}

func isSectionHeadingLine(s string) bool {
	return (strings.HasPrefix(s, "===") && strings.HasSuffix(s, "===") && len(s) >= 6) ||
		(strings.HasPrefix(s, "---") && strings.HasSuffix(s, "---") && len(s) >= 6)
}

func isNumericValue(s string) bool {
	if s == "" {
		return false
	}
	start := 0
	if s[0] == '-' || s[0] == '+' {
		start = 1
		if len(s) == 1 {
			return false
		}
	}
	dot := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if ch == '.' && !dot {
			dot = true
			continue
		}
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func isPurePathLine(s string) bool {
	if strings.ContainsAny(s, " \t") {
		return false
	}
	return s == "/" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "~/")
}

func isSourceFilenameLine(s string) bool {
	if strings.ContainsAny(s, " \t/\\") {
		return false
	}
	ext := strings.ToLower(filepath.Ext(s))
	switch ext {
	case ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".rs", ".java", ".c", ".h", ".cpp", ".sql", ".json", ".yaml", ".yml", ".toml", ".md", ".sh", ".css", ".html":
		return len(s) > len(ext)
	default:
		return false
	}
}

func splitKeyValueLine(line string) (key, sep, val string, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return "", "", "", false
	}
	if idx := strings.Index(line, ": "); idx > 0 && idx <= 36 {
		k := strings.TrimSpace(line[:idx])
		if k != "" && !strings.ContainsAny(k, " \t/\\(){}") {
			return line[:idx], ": ", line[idx+2:], true
		}
	}
	return "", "", "", false
}
