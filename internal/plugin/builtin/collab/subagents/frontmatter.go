// frontmatter.go 实现纯 Go YAML Frontmatter 拆分、无损 Markdown 回写渲染与嵌套 YAML output Schema 解析。
package subagents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrBadFrontmatter 表示待更新的 Markdown 定义文件缺少合法的 YAML Frontmatter 块。
var ErrBadFrontmatter = errors.New("subagents: markdown definition is missing valid YAML frontmatter")

var (
	frontKeyRE     = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*:`)
	frontEndRE     = regexp.MustCompile(`\n---(?:\n|$)`)
	inlineCommRE   = regexp.MustCompile(`\s+#.*$`)
	blockListRE    = regexp.MustCompile(`^\s*-\s*(.*)$`)
	blockScalarRE  = regexp.MustCompile(`^[|>][+-]?$`)
	collapseWSRE   = regexp.MustCompile(`\s+`)
	plainNumberRE  = regexp.MustCompile(`^[-+]?(?:\d[\d_]*)?\.?\d+(?:[eE][-+]?\d+)?$`)
	plainBoolRE    = regexp.MustCompile(`^(?i)(?:true|false|yes|no|on|off|null|~)$`)
	safeToolNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	schemaKeyOrder = []string{"type", "required", "description", "enum", "items", "properties"}
)

type frontmatterEntry struct {
	key   string
	lines []string
}

func splitFrontmatterLines(raw string) ([]string, bool, string, bool) {
	text := strings.ReplaceAll(strings.TrimPrefix(raw, "\uFEFF"), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, false, text, false
	}
	loc := frontEndRE.FindStringIndex(text[3:])
	if loc == nil {
		return nil, false, text, true
	}
	var lines []string
	if end := 3 + loc[0]; end > 4 {
		lines = strings.Split(text[4:end], "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}
	return lines, true, text[3+loc[1]:], false
}

func parseFrontmatterEntries(front []string) []frontmatterEntry {
	out := make([]frontmatterEntry, 0, len(front))
	for _, line := range front {
		if m := frontKeyRE.FindStringSubmatch(line); m != nil {
			out = append(out, frontmatterEntry{key: m[1], lines: []string{line}})
		} else if len(out) > 0 && out[len(out)-1].key != "" &&
			(strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "- ") || line == "-") {
			out[len(out)-1].lines = append(out[len(out)-1].lines, line)
		} else {
			out = append(out, frontmatterEntry{lines: []string{line}})
		}
	}
	return out
}

func entryValue(e frontmatterEntry) (string, []string, bool) {
	if len(e.lines) == 0 {
		return "", nil, false
	}
	colon := strings.IndexByte(e.lines[0], ':')
	if colon < 0 {
		return "", nil, false
	}
	inline, rest := strings.TrimSpace(e.lines[0][colon+1:]), e.lines[1:]
	switch {
	case strings.HasPrefix(inline, "["):
		clean := strings.TrimSpace(inlineCommRE.ReplaceAllString(inline, ""))
		inner := strings.TrimSuffix(strings.TrimPrefix(clean, "["), "]")
		items := make([]string, 0)
		for _, part := range splitFlowTopLevel(inner, ',') {
			if item := unquoteFrontmatter(part); item != "" {
				items = append(items, item)
			}
		}
		return "", items, true
	case inline == "" && slices.ContainsFunc(rest, blockListRE.MatchString):
		items := make([]string, 0, len(rest))
		for _, line := range rest {
			if m := blockListRE.FindStringSubmatch(line); m != nil {
				if item := unquoteFrontmatter(m[1]); item != "" {
					items = append(items, item)
				}
			}
		}
		return "", items, true
	case blockScalarRE.MatchString(inline):
		return collectBlockScalar(rest, inline[0] == '|'), nil, false
	}
	parts := make([]string, 0, len(rest)+1)
	if inline != "" {
		parts = append(parts, inline)
	}
	for _, line := range rest {
		if t := strings.TrimSpace(line); t != "" {
			parts = append(parts, t)
		}
	}
	return unquoteFrontmatter(strings.Join(parts, " ")), nil, false
}

func collectBlockScalar(rest []string, literal bool) string {
	minIndent := -1
	for _, line := range rest {
		if strings.TrimSpace(line) != "" {
			if ind := leadingSpaces(line); minIndent < 0 || ind < minIndent {
				minIndent = ind
			}
		}
	}
	if minIndent < 0 {
		return ""
	}
	stripped := make([]string, len(rest))
	for i, line := range rest {
		if len(line) >= minIndent {
			stripped[i] = line[minIndent:]
		} else {
			stripped[i] = strings.TrimLeft(line, " \t")
		}
	}
	if literal {
		return strings.TrimSpace(strings.Join(stripped, "\n"))
	}
	return strings.TrimSpace(collapseWSRE.ReplaceAllString(strings.Join(stripped, " "), " "))
}

// RenderAgentMarkdown 无损渲染角色定义 Markdown：保留原注释、空行与表单外字段（model/output/schemaMode/maxTurns 等）。
func RenderAgentMarkdown(draft RoleDraft, raw string, builtin *RoleSpec) (string, error) {
	var list []frontmatterEntry
	if raw != "" {
		front, hasFront, _, _ := splitFrontmatterLines(raw)
		if !hasFront {
			return "", ErrBadFrontmatter
		}
		list = parseFrontmatterEntries(front)
	}
	setLines := func(key string, lines []string) {
		if idx := slices.IndexFunc(list, func(e frontmatterEntry) bool { return e.key == key }); idx >= 0 {
			list[idx] = frontmatterEntry{key: key, lines: lines}
			return
		}
		list = append(list, frontmatterEntry{key: key, lines: lines})
	}
	setScalar := func(key, val string) { setLines(key, []string{key + ": " + yamlScalar(val)}) }
	if builtin != nil {
		if strings.TrimSpace(builtin.Model) != "" {
			setScalar("model", builtin.Model)
		}
		if builtin.HasOutputSchema() {
			if lines := marshalYAMLSchema(builtin.OutputSchema); len(lines) > 0 {
				setLines("output", lines)
			}
		}
		if builtin.YieldMode != "" {
			setScalar("schemaMode", string(builtin.YieldMode))
		}
		if strings.TrimSpace(builtin.Avatar) != "" {
			setScalar("avatar", builtin.Avatar)
		}
	}
	setScalar("name", draft.Name)
	setScalar("description", draft.Description)
	if draft.ReadOnly {
		setLines("readOnly", []string{"readOnly: true"})
	}
	setLines("tools", []string{"tools: " + formatToolsYAML(draft.AllTools, draft.Tools)})
	if strings.TrimSpace(draft.Model) != "" {
		setScalar("model", draft.Model)
	}
	if strings.TrimSpace(draft.Thinking) != "" {
		setScalar("thinking", draft.Thinking)
	}
	if strings.TrimSpace(draft.Avatar) != "" {
		setScalar("avatar", draft.Avatar)
	}
	allLines := make([]string, 0, len(list)*2)
	for _, e := range list {
		allLines = append(allLines, e.lines...)
	}
	return "---\n" + strings.Join(allLines, "\n") + "\n---\n" + draft.Prompt + "\n", nil
}

func yamlScalar(value string) string {
	if value != "" && value == strings.TrimSpace(value) && !strings.ContainsAny(value, "\n\r:#") &&
		!strings.ContainsRune("-?:,[]{}#&*!|>'\"%@`", rune(value[0])) &&
		!plainBoolRE.MatchString(value) && !plainNumberRE.MatchString(value) {
		return value
	}
	return jsonQuoteString(value)
}

func formatToolsYAML(allTools bool, tools []string) string {
	if allTools {
		return `"*"`
	}
	parts := make([]string, 0, len(tools))
	for _, t := range tools {
		if safeToolNameRE.MatchString(t) {
			parts = append(parts, t)
		} else {
			parts = append(parts, jsonQuoteString(t))
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func jsonQuoteString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

func marshalYAMLSchema(raw json.RawMessage) []string {
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil || root == nil {
		return nil
	}
	lines := []string{"output:"}
	appendYAMLSchemaValue(&lines, root, 2)
	return lines
}

func appendYAMLSchemaValue(lines *[]string, v any, indent int) {
	pad := strings.Repeat(" ", indent)
	switch val := v.(type) {
	case map[string]any:
		for _, k := range orderedSchemaKeys(val) {
			switch c := val[k].(type) {
			case map[string]any:
				if len(c) == 0 {
					*lines = append(*lines, pad+yamlScalar(k)+": {}")
				} else {
					*lines = append(*lines, pad+yamlScalar(k)+":")
					appendYAMLSchemaValue(lines, c, indent+2)
				}
			case []any:
				if len(c) == 0 {
					*lines = append(*lines, pad+yamlScalar(k)+": []")
				} else {
					*lines = append(*lines, pad+yamlScalar(k)+":")
					appendYAMLSchemaValue(lines, c, indent+2)
				}
			default:
				*lines = append(*lines, pad+yamlScalar(k)+": "+formatYAMLPrimitive(c))
			}
		}
	case []any:
		for _, item := range val {
			switch c := item.(type) {
			case map[string]any, []any:
				*lines = append(*lines, pad+"-")
				appendYAMLSchemaValue(lines, c, indent+2)
			default:
				*lines = append(*lines, pad+"- "+formatYAMLPrimitive(c))
			}
		}
	}
}

func orderedSchemaKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	seen := make(map[string]bool, len(m))
	for _, k := range schemaKeyOrder {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	return append(keys, rest...)
}

func formatYAMLPrimitive(v any) string {
	switch c := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(c)
	case json.Number:
		return c.String()
	case float64:
		return strconv.FormatFloat(c, 'f', -1, 64)
	case string:
		return yamlScalar(c)
	default:
		return jsonQuoteString(fmt.Sprint(c))
	}
}

// --- 纯 Go 嵌套 YAML output Schema 解析 ---

func parseSchemaEntry(e frontmatterEntry) json.RawMessage {
	if len(e.lines) == 0 {
		return nil
	}
	if strVal, _, isList := entryValue(e); !isList {
		if trimmed := strings.TrimSpace(strVal); strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
				return json.RawMessage(trimmed)
			}
		}
	}
	colon := strings.IndexByte(e.lines[0], ':')
	if colon < 0 {
		return nil
	}
	inline := strings.TrimSpace(e.lines[0][colon+1:])
	var parsed any
	var err error
	if inline != "" {
		if !strings.HasPrefix(inline, "{") {
			return nil
		}
		parsed, err = parseYAMLValue(strings.Join(append([]string{inline}, e.lines[1:]...), " "))
	} else {
		parsed, _, err = parseYAMLBlock(e.lines[1:], 0, 1)
	}
	obj, ok := parsed.(map[string]any)
	if err != nil || !ok || obj == nil {
		return nil
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	return json.RawMessage(raw)
}

func parseYAMLBlock(lines []string, i, minIndent int) (any, int, error) {
	i = skipYAMLNoise(lines, i)
	if i >= len(lines) || leadingSpaces(lines[i]) < minIndent {
		return nil, i, nil
	}
	ind, trimmed := leadingSpaces(lines[i]), strings.TrimSpace(lines[i])
	if trimmed == "-" || strings.HasPrefix(trimmed, "- ") {
		return parseYAMLSeq(lines, i, ind)
	}
	return parseYAMLMap(lines, i, ind)
}

func parseYAMLSeq(lines []string, i, seqInd int) ([]any, int, error) {
	out := make([]any, 0)
	for i = skipYAMLNoise(lines, i); i < len(lines) && leadingSpaces(lines[i]) == seqInd; i = skipYAMLNoise(lines, i) {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "-" && !strings.HasPrefix(trimmed, "- ") {
			break
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		var val any
		var err error
		if rest == "" {
			val, i, err = parseYAMLBlock(lines, i+1, seqInd+1)
		} else if key, vp, ok := splitYAMLMapLine(rest); ok {
			itemInd := seqInd + 2
			synth := append([]string{strings.Repeat(" ", itemInd) + key + ": " + vp}, lines[i+1:]...)
			var n int
			val, n, err = parseYAMLMap(synth, 0, itemInd)
			i += n
		} else {
			val, err = parseYAMLValue(rest)
			i++
		}
		if err != nil {
			return nil, i, err
		}
		out = append(out, val)
	}
	return out, i, nil
}

func parseYAMLMap(lines []string, i, mapInd int) (map[string]any, int, error) {
	out := make(map[string]any)
	for i = skipYAMLNoise(lines, i); i < len(lines) && leadingSpaces(lines[i]) == mapInd; i = skipYAMLNoise(lines, i) {
		key, vp, ok := splitYAMLMapLine(strings.TrimSpace(lines[i]))
		if !ok {
			return nil, i, fmt.Errorf("invalid yaml mapping line: %q", lines[i])
		}
		i++
		var val any
		var err error
		switch {
		case vp == "":
			if p := skipYAMLNoise(lines, i); p < len(lines) {
				ni, nt := leadingSpaces(lines[p]), strings.TrimSpace(lines[p])
				if ni > mapInd || (ni == mapInd && (nt == "-" || strings.HasPrefix(nt, "- "))) {
					val, i, err = parseYAMLBlock(lines, p, ni)
				}
			}
		case blockScalarRE.MatchString(vp):
			start := i
			for i < len(lines) && (strings.TrimSpace(lines[i]) == "" || leadingSpaces(lines[i]) > mapInd) {
				i++
			}
			val = collectBlockScalar(lines[start:i], vp[0] == '|')
		default:
			joined := vp
			isFlow := strings.HasPrefix(vp, "{") || strings.HasPrefix(vp, "[")
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" && leadingSpaces(lines[i]) > mapInd {
				if isFlow && flowBalanced(joined) {
					break
				}
				nt := strings.TrimSpace(lines[i])
				if !isFlow {
					if _, _, isMap := splitYAMLMapLine(nt); isMap || strings.HasPrefix(nt, "- ") {
						break
					}
				}
				joined += " " + nt
				i++
			}
			val, err = parseYAMLValue(joined)
		}
		if err != nil {
			return nil, i, err
		}
		out[key] = val
	}
	return out, i, nil
}

func parseYAMLValue(s string) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return unquoteFrontmatter(s), nil
	}
	clean := strings.TrimSpace(inlineCommRE.ReplaceAllString(s, ""))
	if strings.HasPrefix(clean, "{") && strings.HasSuffix(clean, "}") {
		m := make(map[string]any)
		for _, part := range splitFlowTopLevel(strings.TrimSpace(clean[1:len(clean)-1]), ',') {
			k, vr, ok := splitYAMLMapLine(strings.TrimSpace(part))
			if !ok {
				return nil, fmt.Errorf("invalid yaml flow entry: %q", part)
			}
			v, err := parseYAMLValue(vr)
			if err != nil {
				return nil, err
			}
			m[k] = v
		}
		return m, nil
	}
	if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
		arr := make([]any, 0)
		for _, part := range splitFlowTopLevel(strings.TrimSpace(clean[1:len(clean)-1]), ',') {
			v, err := parseYAMLValue(strings.TrimSpace(part))
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	}
	switch strings.ToLower(clean) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null", "~":
		return nil, nil
	}
	if iv, err := strconv.ParseInt(clean, 10, 64); err == nil {
		return iv, nil
	}
	if fv, err := strconv.ParseFloat(clean, 64); err == nil && plainNumberRE.MatchString(clean) {
		return fv, nil
	}
	return clean, nil
}

func skipYAMLNoise(lines []string, i int) int {
	for i < len(lines) && (strings.TrimSpace(lines[i]) == "" || strings.HasPrefix(strings.TrimSpace(lines[i]), "#")) {
		i++
	}
	return i
}

func splitYAMLMapLine(s string) (string, string, bool) {
	colon := -1
	scanUnquoted(s, func(i int, ch byte, depth int) bool {
		if depth == 0 && ch == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			colon = i
			return true
		}
		return false
	})
	if colon <= 0 {
		return "", "", false
	}
	k := unquoteFrontmatter(s[:colon])
	return k, strings.TrimSpace(s[colon+1:]), k != ""
}

func unquoteFrontmatter(val string) string {
	val = strings.TrimSpace(val)
	if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
		var s string
		if json.Unmarshal([]byte(val), &s) == nil {
			return s
		}
		return val[1 : len(val)-1]
	}
	if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
		return strings.ReplaceAll(val[1:len(val)-1], "''", "'")
	}
	return strings.TrimSpace(inlineCommRE.ReplaceAllString(val, ""))
}

func scanUnquoted(s string, onChar func(i int, ch byte, depth int) bool) (depth int, closed bool) {
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case escaped:
			escaped = false
		case inDouble:
			escaped, inDouble = ch == '\\', ch != '"'
		case inSingle:
			inSingle = ch != '\''
		case ch == '"':
			inDouble = true
		case ch == '\'':
			inSingle = true
		case ch == '{' || ch == '[':
			depth++
		case ch == '}' || ch == ']':
			depth--
		case onChar != nil && onChar(i, ch, depth):
			return depth, true
		}
	}
	return depth, !inSingle && !inDouble
}

func splitFlowTopLevel(s string, sep byte) []string {
	var parts []string
	start := 0
	scanUnquoted(s, func(i int, ch byte, depth int) bool {
		if depth == 0 && ch == sep {
			parts, start = append(parts, s[start:i]), i+1
		}
		return false
	})
	if tail := s[start:]; strings.TrimSpace(tail) != "" {
		parts = append(parts, tail)
	}
	return parts
}

func flowBalanced(s string) bool {
	d, closed := scanUnquoted(s, nil)
	return d <= 0 && closed
}

func leadingSpaces(s string) int {
	n := 0
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}

func resolveParsedTools(present bool, strVal string, listVal []string) (allTools bool, tools []string) {
	if !present {
		return true, nil
	}
	if listVal != nil {
		return false, listVal
	}
	trimmed := strings.TrimSpace(strVal)
	if trimmed == "" || trimmed == "*" {
		return true, nil
	}
	items := make([]string, 0)
	for _, part := range splitFlowTopLevel(trimmed, ',') {
		if item := unquoteFrontmatter(part); item != "" {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return true, nil
	}
	return false, items
}

func resolveStringSliceField(strVal string, listVal []string) []string {
	if len(listVal) > 0 {
		return listVal
	}
	trimmed := strings.TrimSpace(strVal)
	if trimmed == "" {
		return nil
	}
	items := make([]string, 0)
	for _, part := range splitFlowTopLevel(trimmed, ',') {
		if item := unquoteFrontmatter(part); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func parseBoolField(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "1", "on":
		return true
	default:
		return false
	}
}
