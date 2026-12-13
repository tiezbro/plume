// report.go 实现通用结构化 yield 报告解析、按严重度排序与 <subagent_result> 纯文本渲染。
package subagents

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// StructuredFlag 表示结构化报告顶部的布尔标记（如 passed）。
type StructuredFlag struct {
	Key             string
	Value, IsPassed bool
}

// StructuredKV 表示结构化报告中的键值条目。
type StructuredKV struct {
	Key, Value string
}

// StructuredRecordItem 表示对象数组中的单条记录（自动抽取严重度、路径、标题、说明与嵌套对象）。
type StructuredRecordItem struct {
	Severity, Path, Title, Prose string
	SeverityRank                 int
	Texts                        []StructuredKV
	Chips                        []string
	Extras                       []StructuredKV
	Nested                       []StructuredNested
}

// StructuredList 表示结构化报告中的对象列表、纯文本列表或显式空数组区块。
type StructuredList struct {
	Key            string
	Empty, Ordered bool
	Records        []StructuredRecordItem
	PlainItems     []string
}

// StructuredNested 表示可递归渲染的嵌套对象区块。
type StructuredNested struct {
	Key  string
	Body StructuredReport
}

// StructuredReport 是不依赖固定 Schema 的通用结构化 yield 渲染与摘要提取模型。
type StructuredReport struct {
	Flags     []StructuredFlag
	Summary   string
	Scalars   []StructuredKV
	Lists     []StructuredList
	LongTexts []StructuredKV
	Nested    []StructuredNested
}

var structuredKeyPriority = map[string]int{
	"passed": 0, "approved": 0, "summary": 1, "conclusion": 1, "verdict": 2, "status": 3, "command": 4,
	"findings": 10, "blockers": 10, "failures": 11, "files": 12, "steps": 13, "stages": 13, "plan": 14,
	"architecture": 15, "report": 16, "risks": 17, "unknowns": 18,
}

var structuredSeverityRanks = map[string]int{
	"critical": 0, "blocker": 0, "p0": 0, "high": 1, "p1": 1, "error": 2,
	"medium": 3, "moderate": 3, "p2": 3, "warning": 4, "warn": 4,
	"low": 5, "minor": 5, "p3": 5, "info": 6, "note": 7,
}

// StructuredSeverityRank 返回 8 级严重度排序权重（越小越靠前）。
func StructuredSeverityRank(sev string) int {
	if r, ok := structuredSeverityRanks[strings.ToLower(strings.TrimSpace(sev))]; ok {
		return r
	}
	return 8
}

// ParseStructuredReport 将任意 JSON 对象 yield 载荷解析为通用分层结构化报告模型。
func ParseStructuredReport(raw json.RawMessage) (StructuredReport, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return StructuredReport{}, false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) == 0 {
		return StructuredReport{}, false
	}
	return parseStructuredMap(obj, 0)
}

func parseStructuredMap(obj map[string]any, depth int) (StructuredReport, bool) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		pi, okI := structuredKeyPriority[strings.ToLower(keys[i])]
		pj, okJ := structuredKeyPriority[strings.ToLower(keys[j])]
		if okI != okJ {
			return okI
		}
		if okI && pi != pj {
			return pi < pj
		}
		return keys[i] < keys[j]
	})

	var out StructuredReport
	for _, k := range keys {
		lk := strings.ToLower(k)
		switch val := obj[k].(type) {
		case bool:
			out.Flags = append(out.Flags, StructuredFlag{Key: k, Value: val, IsPassed: lk == "passed" || lk == "approved"})
		case string:
			if s := strings.TrimSpace(val); s == "" {
			} else if (lk == "summary" || lk == "conclusion") && depth == 0 && out.Summary == "" {
				out.Summary = s
			} else if strings.Contains(s, "\n") || utf8.RuneCountInString(s) > 160 {
				out.LongTexts = append(out.LongTexts, StructuredKV{Key: k, Value: s})
			} else {
				out.Scalars = append(out.Scalars, StructuredKV{Key: k, Value: s})
			}
		case float64:
			out.Scalars = append(out.Scalars, StructuredKV{Key: k, Value: fmt.Sprintf("%g", val)})
		case []any:
			out.Lists = append(out.Lists, parseStructuredList(k, val, depth))
		case map[string]any:
			if depth < 4 {
				if nested, ok := parseStructuredMap(val, depth+1); ok {
					out.Nested = append(out.Nested, StructuredNested{Key: k, Body: nested})
				}
			}
		}
	}
	hasAny := len(out.Flags) > 0 || out.Summary != "" || len(out.Scalars) > 0 ||
		len(out.Lists) > 0 || len(out.LongTexts) > 0 || len(out.Nested) > 0
	return out, hasAny
}

func parseStructuredList(key string, arr []any, depth int) StructuredList {
	lk := strings.ToLower(strings.TrimSpace(key))
	list := StructuredList{Key: key, Empty: len(arr) == 0, Ordered: lk == "steps" || lk == "stages"}
	hasSeverity := false
	for _, elem := range arr {
		switch item := elem.(type) {
		case map[string]any:
			rec := parseStructuredRecordItem(item, depth)
			if rec.Severity != "" {
				hasSeverity = true
			}
			list.Records = append(list.Records, rec)
		case string:
			if s := strings.TrimSpace(item); s != "" {
				list.PlainItems = append(list.PlainItems, s)
			}
		default:
			if b, err := json.Marshal(item); err == nil {
				list.PlainItems = append(list.PlainItems, string(b))
			}
		}
	}
	if hasSeverity && len(list.Records) > 1 {
		sort.SliceStable(list.Records, func(i, j int) bool {
			return list.Records[i].SeverityRank < list.Records[j].SeverityRank
		})
	}
	if len(list.Records) == 0 && len(list.PlainItems) == 0 {
		list.Empty = true
	}
	return list
}

func parseStructuredRecordItem(m map[string]any, depth int) StructuredRecordItem {
	used := map[string]bool{}
	pickStr := func(names ...string) string {
		for _, n := range names {
			if s, ok := m[n].(string); ok && strings.TrimSpace(s) != "" {
				used[n] = true
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	sev, loc := pickStr("severity", "level", "priority"), pickStr("path", "file", "location")
	if loc != "" {
		for _, lnKey := range []string{"line", "start_line", "startLine"} {
			if f, ok := m[lnKey].(float64); ok && f > 0 {
				used[lnKey] = true
				loc = fmt.Sprintf("%s:%d", loc, int(f))
				break
			}
		}
	}
	item := StructuredRecordItem{
		Severity: sev, SeverityRank: StructuredSeverityRank(sev), Path: loc,
		Title: pickStr("title", "name", "issue", "problem", "failure", "what", "step", "command"),
		Prose: pickStr("detail", "description", "explanation", "why", "message", "suggestion", "fix", "notes", "reason", "result", "output"),
	}
	extraKeys := make([]string, 0, len(m))
	for k := range m {
		if !used[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		switch x := m[k].(type) {
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
					item.Chips = append(item.Chips, strings.TrimSpace(s))
				}
			}
		case string:
			if s := strings.TrimSpace(x); s != "" {
				if item.Prose == "" {
					item.Prose = s
				} else {
					item.Texts = append(item.Texts, StructuredKV{Key: k, Value: s})
				}
			}
		case bool, float64:
			item.Extras = append(item.Extras, StructuredKV{Key: k, Value: fmt.Sprintf("%v", x)})
		case map[string]any:
			if depth < 4 {
				if sub, ok := parseStructuredMap(x, depth+1); ok {
					item.Nested = append(item.Nested, StructuredNested{Key: k, Body: sub})
				}
			}
		}
	}
	return item
}

// BuildReportCopyText 从任务快照中提取完整可读报告文本（优先结构化 yield，其次 ResultText 与 Error）。
func BuildReportCopyText(t pluginapi.CollabTaskSnapshot) string {
	if sr, ok := ParseStructuredReport(t.Yielded); ok {
		var lines []string
		appendStructuredCopy(&lines, sr, "")
		if txt := strings.TrimSpace(strings.Join(lines, "\n")); txt != "" {
			return txt
		}
	}
	if res := strings.TrimSpace(t.ResultText); res != "" {
		return res
	}
	return strings.TrimSpace(t.Error)
}

func appendStructuredCopy(lines *[]string, sr StructuredReport, indent string) {
	for _, fl := range sr.Flags {
		*lines = append(*lines, fmt.Sprintf("%s%s: %v", indent, fl.Key, fl.Value))
	}
	if sr.Summary != "" {
		*lines = append(*lines, indent+sr.Summary)
	}
	for _, kv := range sr.Scalars {
		*lines = append(*lines, fmt.Sprintf("%s%s: %s", indent, kv.Key, kv.Value))
	}
	for _, list := range sr.Lists {
		if list.Empty {
			*lines = append(*lines, fmt.Sprintf("%s%s: (none)", indent, list.Key))
			continue
		}
		*lines = append(*lines, fmt.Sprintf("%s%s:", indent, list.Key))
		for i, rec := range list.Records {
			pfx := "- "
			if list.Ordered {
				pfx = fmt.Sprintf("%d. ", i+1)
			}
			var parts []string
			if rec.Severity != "" {
				parts = append(parts, "["+strings.ToUpper(rec.Severity)+"]")
			}
			if rec.Title != "" {
				parts = append(parts, rec.Title)
			}
			if rec.Path != "" {
				parts = append(parts, "("+rec.Path+")")
			}
			entry := indent + "  " + pfx + strings.Join(parts, " ")
			if rec.Prose != "" {
				entry += ": " + rec.Prose
			}
			*lines = append(*lines, strings.TrimRight(entry, " "))
			for _, tx := range rec.Texts {
				*lines = append(*lines, fmt.Sprintf("%s    %s: %s", indent, tx.Key, tx.Value))
			}
			for _, n := range rec.Nested {
				*lines = append(*lines, fmt.Sprintf("%s    %s:", indent, n.Key))
				appendStructuredCopy(lines, n.Body, indent+"      ")
			}
		}
		for _, item := range list.PlainItems {
			*lines = append(*lines, indent+"  - "+item)
		}
	}
	for _, sec := range sr.LongTexts {
		*lines = append(*lines, fmt.Sprintf("%s%s:\n%s", indent, sec.Key, sec.Value))
	}
	for _, n := range sr.Nested {
		*lines = append(*lines, fmt.Sprintf("%s%s:", indent, n.Key))
		appendStructuredCopy(lines, n.Body, indent+"  ")
	}
}

// FormatSubagentResult 将任务终态产物包裹为 <subagent_result> 文本块供父会话消费。
func FormatSubagentResult(t pluginapi.CollabTaskSnapshot) string {
	body := firstNonEmpty(strings.TrimSpace(string(t.Yielded)), strings.TrimSpace(t.ResultText))
	if body == "" && strings.TrimSpace(t.Error) != "" {
		body = "Error: " + strings.TrimSpace(t.Error)
	}
	if body == "" {
		body = "(no textual output)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<subagent_result id=%q agent=%q status=%q>\n", t.ID, t.Agent, string(t.State))
	if strings.TrimSpace(t.Description) != "" {
		fmt.Fprintf(&b, "Description: %s\n", strings.TrimSpace(t.Description))
	}
	if len(t.YieldWarnings) > 0 {
		fmt.Fprintf(&b, "Warnings: %s\n", strings.Join(t.YieldWarnings, "; "))
	}
	b.WriteString(body + "\n</subagent_result>")
	return b.String()
}
