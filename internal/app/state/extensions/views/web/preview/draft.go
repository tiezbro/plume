// draft.go 实现流式未闭合 JSON 字符串字段提取、无脚本草稿纯文本清洗，以及卡片/面板 InitialContext 解码。
package preview

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

var (
	reScriptBlock    = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	reStyleBlock     = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	reScriptUnclosed = regexp.MustCompile(`(?is)<script\b[\s\S]*$`)
	reStyleUnclosed  = regexp.MustCompile(`(?is)<style\b[\s\S]*$`)
	reHTMLTags       = regexp.MustCompile(`(?s)<[^>]+>`)
	reTagUnclosed    = regexp.MustCompile(`(?s)<[^>]*$`)
	reMultiSpace     = regexp.MustCompile(`\s+`)
)

// cardDetails 对应 preview 工具写入 ToolResult.Details 的交互预览元数据。
type cardDetails struct {
	SnapshotID    string   `json:"snapshotId"`
	Title         string   `json:"title"`
	SourceKind    string   `json:"sourceKind,omitempty"`
	Height        int      `json:"height"`
	Check         bool     `json:"check,omitempty"`
	CheckedOK     bool     `json:"checkedOk"`
	Published     bool     `json:"published"`
	Exceptions    []string `json:"exceptions,omitempty"`
	ConsoleErrors []string `json:"consoleErrors,omitempty"`
	ScreenshotRef string   `json:"screenshotRef,omitempty"`
}

// cardInitContext 对应宿主 buildToolCardContext 注入 v.InitialContext 的标准工具卡输入载荷。
type cardInitContext struct {
	PaneID     string          `json:"paneId"`
	SessionID  string          `json:"sessionId"`
	CallID     string          `json:"callId"`
	ToolName   string          `json:"toolName"`
	Status     string          `json:"status"`
	Summary    string          `json:"summary"`
	Result     string          `json:"result"`
	Partial    string          `json:"partial"`
	LiveOutput string          `json:"liveOutput"`
	Pending    bool            `json:"pending"`
	Done       bool            `json:"done"`
	IsError    bool            `json:"isError"`
	Input      json.RawMessage `json:"input"`
	DetailsRaw json.RawMessage `json:"details"`
	// 兼容平铺上下文或直接传入快照标识的测试与宿主场景。
	ResourceID string `json:"resourceId"`
	SnapshotID string `json:"snapshotId"`
	ActiveID   string `json:"activeId"`
	Title      string `json:"title"`
	Details    cardDetails
}

func parseCardInitContext(raw json.RawMessage) cardInitContext {
	var out cardInitContext
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return out
	}
	_ = json.Unmarshal(trimmed, &out)
	if det := bytes.TrimSpace(out.DetailsRaw); len(det) > 0 && det[0] == '{' {
		_ = json.Unmarshal(det, &out.Details)
	}
	if out.Details.SnapshotID == "" {
		out.Details.SnapshotID = firstNonEmpty(out.SnapshotID, out.ResourceID, out.ActiveID)
	}
	if out.Details.Title == "" {
		out.Details.Title = strings.TrimSpace(out.Title)
	}
	return out
}

func parsePanelInitContext(raw json.RawMessage) (resourceID string, title string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", ""
	}
	var env struct {
		ResourceID string          `json:"resourceId"`
		SnapshotID string          `json:"snapshotId"`
		ActiveID   string          `json:"activeId"`
		ItemID     string          `json:"itemId"`
		Title      string          `json:"title"`
		Details    json.RawMessage `json:"details"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return "", ""
	}
	res := firstNonEmpty(env.ResourceID, env.SnapshotID, env.ActiveID, env.ItemID)
	ttl := strings.TrimSpace(env.Title)
	if (res == "" || ttl == "") && len(bytes.TrimSpace(env.Details)) > 0 {
		var det cardDetails
		if json.Unmarshal(env.Details, &det) == nil {
			res = firstNonEmpty(res, det.SnapshotID)
			ttl = firstNonEmpty(ttl, det.Title)
		}
	}
	if res != "" && !pluginapi.IsValidWebPreviewSnapshotID(res) {
		res = ""
	}
	return res, ttl
}

// stripScriptsForDraft 移除已闭合与未闭合脚本/样式块及 HTML 标签，产出安全的流式草稿纯文本摘要。
func stripScriptsForDraft(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 400
	}
	text := reScriptBlock.ReplaceAllString(raw, " ")
	text = reStyleBlock.ReplaceAllString(text, " ")
	text = reScriptUnclosed.ReplaceAllString(text, " ")
	text = reStyleUnclosed.ReplaceAllString(text, " ")
	text = reHTMLTags.ReplaceAllString(text, " ")
	text = reTagUnclosed.ReplaceAllString(text, " ")
	text = strings.TrimSpace(reMultiSpace.ReplaceAllString(text, " "))
	runes := []rune(text)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return text
}

// extractPartialJSONString 在不完整流式 JSON 中提取指定 key 的已写出字符串前缀，
// 正确解码 \uXXXX（含完整 UTF-16 代理对）并安全裁掉尾部残缺转义与半个代理对。
func extractPartialJSONString(raw, key string) string {
	if raw == "" || key == "" {
		return ""
	}
	needle := `"` + key + `"`
	for off := 0; off < len(raw); {
		idx := strings.Index(raw[off:], needle)
		if idx < 0 {
			return ""
		}
		pos := off + idx
		off = pos + len(needle)
		if precededByOddBackslashes(raw, pos) {
			continue
		}
		rest := strings.TrimLeft(raw[off:], " \t\r\n")
		if len(rest) == 0 || rest[0] != ':' {
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if len(rest) == 0 || rest[0] != '"' {
			continue
		}
		body := rest[1:]
		end := len(body)
		for i := 0; i < len(body); i++ {
			if body[i] == '\\' {
				i++
				continue
			}
			if body[i] == '"' {
				end = i
				break
			}
		}
		return decodePartialJSONString(body[:end])
	}
	return ""
}

func precededByOddBackslashes(src string, pos int) bool {
	n := 0
	for i := pos - 1; i >= 0 && src[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

func trimTrailingIncompleteJSONEscape(src string) string {
	if idx := strings.LastIndex(src, `\u`); idx >= 0 && len(src)-idx < 6 && !precededByOddBackslashes(src, idx) {
		if _, err := strconv.ParseUint(src[idx+2:], 16, 16); err == nil || idx+2 == len(src) {
			src = src[:idx]
		}
	}
	if len(src) > 0 && src[len(src)-1] == '\\' && !precededByOddBackslashes(src, len(src)-1) {
		src = src[:len(src)-1]
	}
	if len(src) >= 6 && src[len(src)-6] == '\\' && src[len(src)-5] == 'u' && !precededByOddBackslashes(src, len(src)-6) {
		if v, err := strconv.ParseUint(src[len(src)-4:], 16, 16); err == nil && v >= 0xD800 && v <= 0xDBFF {
			src = src[:len(src)-6]
		}
	}
	return src
}

func decodePartialJSONString(body string) string {
	chunk := trimTrailingIncompleteJSONEscape(body)
	if chunk == "" {
		return ""
	}
	var decoded string
	if err := json.Unmarshal([]byte(`"`+chunk+`"`), &decoded); err == nil {
		return decoded
	}
	var out strings.Builder
	out.Grow(len(chunk))
	for i := 0; i < len(chunk); i++ {
		if chunk[i] != '\\' || i+1 >= len(chunk) {
			out.WriteByte(chunk[i])
			continue
		}
		i++
		switch ch := chunk[i]; ch {
		case 'n':
			out.WriteByte('\n')
		case 't':
			out.WriteByte('\t')
		case 'r':
			out.WriteByte('\r')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case '"', '\\', '/':
			out.WriteByte(ch)
		case 'u':
			if i+4 < len(chunk) {
				if v1, err := strconv.ParseUint(chunk[i+1:i+5], 16, 16); err == nil {
					r1 := rune(v1)
					i += 4
					if r1 >= 0xD800 && r1 <= 0xDBFF && i+6 < len(chunk) && chunk[i+1] == '\\' && chunk[i+2] == 'u' {
						if v2, err2 := strconv.ParseUint(chunk[i+3:i+7], 16, 16); err2 == nil && v2 >= 0xDC00 && v2 <= 0xDFFF {
							out.WriteRune(utf16.DecodeRune(r1, rune(v2)))
							i += 6
							continue
						}
					}
					out.WriteRune(r1)
					continue
				}
			}
			out.WriteString(`\u`)
		default:
			out.WriteByte(ch)
		}
	}
	return out.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
