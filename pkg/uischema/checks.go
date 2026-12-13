// checks.go 集中提供标识符、文案、图标、色值、安全 URI、工具名与手势令牌的纯函数校验。
package uischema

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// isValidID 校验文档、槽位、控件与选项 ID：小写字母开头，仅含 [a-z0-9_-]，长度 1..MaxIDLen。
func isValidID(s string) bool {
	if len(s) == 0 || len(s) > MaxIDLen {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// isValidDocumentID 校验顶层文档 ID；除常规标识符外，session_mark 槽位额外允许 "row:<sessionID>" 形式的行装饰文档 ID。
func isValidDocumentID(slot SlotKind, s string) bool {
	if isValidID(s) {
		return true
	}
	if slot != SlotSessionMark || !strings.HasPrefix(s, "row:") {
		return false
	}
	return isValidSessionMarkRowID(s)
}

// isValidSessionMarkRowID 校验 session_mark 侧栏行装饰文档 ID（"row:<sessionID>"），
// 要求后缀非空、总长 <= MaxGestureTokenLen 且仅含安全可见 ASCII 字符 [A-Za-z0-9._:-]。
func isValidSessionMarkRowID(s string) bool {
	const prefix = "row:"
	if !strings.HasPrefix(s, prefix) || len(s) <= len(prefix) || len(s) > MaxGestureTokenLen {
		return false
	}
	return isValidGestureToken(s[len(prefix):])
}

// isValidLabel 校验单行短标题/标签：有效 UTF-8、无控制字符、1..MaxLabelRunes。
func isValidLabel(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
		n++
	}
	return n >= 1 && n <= MaxLabelRunes
}

// isValidTooltip 校验副标题、占位符与悬浮提示：有效 UTF-8、无控制字符、1..MaxTooltipRunes。
func isValidTooltip(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
		n++
	}
	return n >= 1 && n <= MaxTooltipRunes
}

// isValidText 校验多行正文与输入值：有效 UTF-8、允许 \n 与 \t，禁止其余控制字符，长度 <= MaxTextRunes。
func isValidText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := 0
	for _, r := range s {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			return false
		}
		n++
	}
	return n <= MaxTextRunes
}

// isValidIcon 校验内置图标标识符：小写字母开头，仅含 [a-z0-9_-]，长度 1..MaxIconLen。
func isValidIcon(s string) bool {
	if len(s) == 0 || len(s) > MaxIconLen {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// isValidHexColor 校验严格十六进制色值，仅允许 #RGB、#RRGGBB 或 #RRGGBBAA。
func isValidHexColor(s string) bool {
	if len(s) != 4 && len(s) != 7 && len(s) != 9 {
		return false
	}
	if s[0] != '#' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// isValidSafeURI 校验安全外部链接协议，仅放行 https://、http:// 与 mailto:，拒绝一切危险协议与空白控制符。
func isValidSafeURI(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	n := 0
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
		n++
	}
	if n > MaxURIRunes {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
		return u.Host != ""
	case "mailto":
		return u.Opaque != "" && !strings.ContainsAny(u.Opaque, " \t\r\n")
	default:
		return false
	}
}

// isValidGestureToken 校验短期用户点击手势令牌：仅允许可见安全 ASCII [A-Za-z0-9._:-]，长度 1..MaxGestureTokenLen。
func isValidGestureToken(s string) bool {
	if len(s) == 0 || len(s) > MaxGestureTokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// isValidToolName 校验工具名与别名：字母或数字开头，仅含 [a-zA-Z0-9_.:-]，长度 1..64。
func isValidToolName(s string) bool {
	if len(s) == 0 || len(s) > MaxIDLen {
		return false
	}
	first := s[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || (first >= '0' && first <= '9')) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '.' || c == ':' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func isValidAlign(s string) bool {
	switch s {
	case "", "start", "center", "end", "stretch", "between":
		return true
	default:
		return false
	}
}

func isValidSkinTokenKey(s string) bool {
	if len(s) == 0 || len(s) > MaxSkinTokenKeyLen {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func isValidFileExt(s string) bool {
	if len(s) < 2 || len(s) > 17 || s[0] != '.' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func isValidCodeLang(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	if !((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= '0' && s[0] <= '9')) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '+' || c == '#') {
			return false
		}
	}
	return true
}

func isValidBoundedText(s string, maxRunes int, allowNewlineTab bool) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := 0
	for _, r := range s {
		if r == 0x7f || (r < 0x20 && (!allowNewlineTab || (r != '\n' && r != '\t'))) {
			return false
		}
		n++
	}
	return n <= maxRunes
}

// isValidUIEntryPath 校验 HTML 视图入口是否为安全相对路径（形如 ui/index.html 或 ui/sub/panel.html）。
func isValidUIEntryPath(p string) bool {
	if len(p) < len("ui/a.htm") || len(p) > 256 || !utf8.ValidString(p) {
		return false
	}
	if !strings.HasPrefix(p, "ui/") || strings.HasSuffix(p, "/") {
		return false
	}
	if !strings.HasSuffix(p, ".html") && !strings.HasSuffix(p, ".htm") {
		return false
	}
	parts := strings.Split(p, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
				(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
			if !ok {
				return false
			}
		}
	}
	return true
}
