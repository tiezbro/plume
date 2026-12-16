// panel_messages.go 提供子智能体面板与任务卡共用的结构化 yield 报告解析、
// 响应式本地化辅助、Satin 主题色板提取、Markdown 渲染及受控 UI 线程调度工具。
package subagents

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// StructuredFlag 表示结构化 yield 报告顶部的布尔标记（如 passed / approved）。
type StructuredFlag struct {
	Key             string
	Value, IsPassed bool
}

// StructuredKV 表示结构化 yield 报告中的键值条目。
type StructuredKV struct {
	Key, Value string
}

// StructuredRecordItem 表示对象数组中的单条结构化记录。
type StructuredRecordItem struct {
	Severity, Path, Title, Prose string
	SeverityRank                 int
	Texts, Extras                []StructuredKV
	Chips                        []string
	Nested                       []StructuredNested
}

// StructuredList 表示结构化报告中的对象列表、纯文本列表或显式空数组区块。
type StructuredList struct {
	Key            string
	Empty, Ordered bool
	Records        []StructuredRecordItem
	PlainItems     []string
}

// StructuredNested 表示可递归展示的嵌套对象区块。
type StructuredNested struct {
	Key  string
	Body StructuredReport
}

// StructuredReport 是不依赖固定 Schema 的通用结构化 yield 展示与复制提取模型。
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

var zhStructuredKeyLabels = map[string]string{
	"summary": "结论", "conclusion": "结论", "findings": "发现的问题", "files": "相关文件",
	"architecture": "结构关系", "report": "报告", "failures": "失败项", "command": "命令",
	"steps": "步骤", "stages": "阶段", "plan": "计划", "risks": "风险", "unknowns": "待确认",
	"problem": "问题", "failure": "失败", "why": "原因", "message": "信息",
	"location": "位置", "name": "名称", "what": "内容", "passed": "结果", "verdict": "结论",
}

var zhSeverityLabels = map[string]string{
	"critical": "严重", "blocker": "严重", "p0": "严重", "high": "高", "p1": "高",
	"error": "错误", "medium": "中", "moderate": "中", "p2": "中",
	"warning": "警告", "warn": "警告", "low": "低", "minor": "低", "p3": "低",
	"info": "提示", "note": "备注",
}

var rawBadgeToneMap = map[string]display.BadgeTone{
	"info": display.BadgeInfo, "accent": display.BadgeInfo,
	"success": display.BadgeSuccess, "ok": display.BadgeSuccess,
	"warning": display.BadgeWarning, "warn": display.BadgeWarning,
	"danger": display.BadgeDanger, "error": display.BadgeDanger,
}

// StructuredSeverityRank 返回 8 级严重度排序权重（越小越靠前）。
func StructuredSeverityRank(sev string) int {
	if rank, ok := structuredSeverityRanks[strings.ToLower(strings.TrimSpace(sev))]; ok {
		return rank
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
			str := strings.TrimSpace(val)
			if str == "" {
				continue
			}
			if (lk == "summary" || lk == "conclusion") && depth == 0 && out.Summary == "" {
				out.Summary = str
			} else if strings.Contains(str, "\n") || utf8.RuneCountInString(str) > 160 {
				out.LongTexts = append(out.LongTexts, StructuredKV{Key: k, Value: str})
			} else {
				out.Scalars = append(out.Scalars, StructuredKV{Key: k, Value: str})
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
	list := StructuredList{Key: key, Ordered: lk == "steps" || lk == "stages"}
	hasSeverity := false
	for _, elem := range arr {
		switch item := elem.(type) {
		case map[string]any:
			rec := parseStructuredRecordItem(item, depth)
			hasSeverity = hasSeverity || rec.Severity != ""
			list.Records = append(list.Records, rec)
		case string:
			if str := strings.TrimSpace(item); str != "" {
				list.PlainItems = append(list.PlainItems, str)
			}
		default:
			if b, err := json.Marshal(item); err == nil {
				list.PlainItems = append(list.PlainItems, string(b))
			}
		}
	}
	if hasSeverity && len(list.Records) > 1 {
		sort.SliceStable(list.Records, func(i, j int) bool { return list.Records[i].SeverityRank < list.Records[j].SeverityRank })
	}
	list.Empty = len(list.Records) == 0 && len(list.PlainItems) == 0
	return list
}

func parseStructuredRecordItem(m map[string]any, depth int) StructuredRecordItem {
	used := map[string]bool{}
	pickStr := func(names ...string) string {
		for _, n := range names {
			if str, ok := m[n].(string); ok && strings.TrimSpace(str) != "" {
				used[n] = true
				return strings.TrimSpace(str)
			}
		}
		return ""
	}
	sev := pickStr("severity", "level", "priority")
	loc := pickStr("path", "file", "location")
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
				if str, ok := e.(string); ok && strings.TrimSpace(str) != "" {
					item.Chips = append(item.Chips, strings.TrimSpace(str))
				}
			}
		case string:
			if str := strings.TrimSpace(x); str != "" {
				if item.Prose == "" {
					item.Prose = str
				} else {
					item.Texts = append(item.Texts, StructuredKV{Key: k, Value: str})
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

// BuildReportCopyText 从结构化 yield、结果正文与错误文本中提取完整可读报告复制文本。
func BuildReportCopyText(yielded json.RawMessage, resultText, errText string) string {
	if sr, ok := ParseStructuredReport(yielded); ok {
		var lines []string
		appendStructuredCopy(&lines, sr, "")
		if txt := strings.TrimSpace(strings.Join(lines, "\n")); txt != "" {
			return txt
		}
	}
	return firstNonEmpty(resultText, errText)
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

// isEnglishUI 仅在响应式闭包（func() string、ui.NewMemo 或交互回调）内调用，实现语言热切零重建。
func isEnglishUI() bool { return strings.HasPrefix(locales.MenuAboutApp(), "About") }

func localeText(zh, en string) string {
	if isEnglishUI() {
		return en
	}
	return zh
}

func taskStateLabel(st pluginapi.CollabTaskState) string {
	switch st {
	case pluginapi.CollabTaskStateQueued:
		return localeText("排队中", "Queued")
	case pluginapi.CollabTaskStateRunning:
		return locales.NotifyStatusRunning()
	case pluginapi.CollabTaskStateDone:
		return locales.CommonDone()
	case pluginapi.CollabTaskStateFailed:
		return locales.NotifyStatusFailed()
	case pluginapi.CollabTaskStateStopped:
		return strings.Trim(locales.SessionExportStopped(), "()（）")
	default:
		return string(st)
	}
}

func severityLabel(sev string) string {
	if !isEnglishUI() {
		if zh, ok := zhSeverityLabels[strings.ToLower(strings.TrimSpace(sev))]; ok {
			return zh
		}
	}
	return strings.ToUpper(strings.TrimSpace(sev))
}

func structuredKeyLabel(key string) string {
	trimmed := strings.TrimSpace(key)
	if !isEnglishUI() {
		if zh, ok := zhStructuredKeyLabels[strings.ToLower(trimmed)]; ok {
			return zh
		}
	}
	var b strings.Builder
	prevLower := false
	for _, r := range trimmed {
		if r == '_' || r == '-' {
			b.WriteByte(' ')
			prevLower = false
			continue
		}
		if prevLower && unicode.IsUpper(r) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
		prevLower = unicode.IsLower(r)
	}
	return strings.TrimSpace(b.String())
}

func warningsSummaryText(n int) string {
	return localeText(fmt.Sprintf("这份结果有 %d 处不符合约定的格式", n), fmt.Sprintf("This result has %d schema mismatch(es)", n))
}

func looksLikePathOrCmd(str string) bool {
	if str == "" || strings.Contains(str, "\n") {
		return false
	}
	if strings.Contains(str, "/") && !strings.Contains(str, " ") {
		return true
	}
	for _, pfx := range []string{"go ", "npm ", "pnpm ", "cargo ", "pytest ", "git ", "bash ", "make "} {
		if strings.HasPrefix(str, pfx) {
			return true
		}
	}
	return false
}

func incompleteReportNote(errText, answer string) string {
	if errText != "" {
		return errText
	}
	if idx := strings.Index(answer, "\n\n"); idx >= 0 {
		answer = answer[:idx]
	}
	return strings.TrimSpace(answer)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sanitizeKeySeg(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "v"
	}
	return b.String()
}

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func uiNow() time.Time {
	if c := currentUIContext(); c != nil {
		return c.Now()
	}
	return time.Now()
}

// postToUI 确保异步回调或事件通知经受控 UI 队列回到主线程，并在视图已卸载后静默丢弃。
func postToUI(c *ui.Context, alive *bool, fn func()) {
	if fn == nil {
		return
	}
	run := func() {
		if alive == nil || *alive {
			fn()
		}
	}
	if c != nil {
		c.Post(run)
		return
	}
	run()
}

// mountSecondTicker 在存在活跃任务时每秒递增节拍信号，无活跃任务或卸载后立即停钟零空转。
func mountSecondTicker(activeFn func() bool) *ui.Signal[uint64] {
	tickSig, c := ui.NewSignal[uint64](0), currentUIContext()
	if c == nil {
		return tickSig
	}
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	var schedule func()
	schedule = func() {
		stop()
		cancel = c.After(time.Second, func() {
			if activeFn != nil && !ui.Untrack(activeFn) {
				stop()
				return
			}
			tickSig.Update(func(v uint64) uint64 { return v + 1 })
			schedule()
		})
	}
	ui.OnCleanup(stop)
	if activeFn == nil {
		schedule()
		return tickSig
	}
	ui.Watch(activeFn, func(active, _ bool) {
		if active && cancel == nil {
			schedule()
		} else if !active {
			stop()
		}
	})
	return tickSig
}

func palInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
}
func palMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })
}
func palFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkFaint })
}
func palDanger(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Danger })
}
func palLineSoft(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.LineSoft })
}
func palLine(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Line })
}
func palShell(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Shell })
}

func cardSurfaceAttr(r ui.Reader[theme.Palette], danger bool) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		border := cur.LineSoft
		if danger {
			border = cur.Danger.Alpha(0.55)
		}
		return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(border))
	})
}

func headerBadgeColors(st pluginapi.CollabTaskState, waiting, reconnecting bool, pal theme.Palette) (bg, fg s.Color) {
	switch {
	case st == pluginapi.CollabTaskStateFailed:
		return pal.Danger.Alpha(0.14), pal.Danger
	case waiting:
		return pal.Accent.Alpha(0.14), pal.Accent
	case reconnecting:
		return pal.Warning.Alpha(0.14), pal.Warning
	case st == pluginapi.CollabTaskStateDone:
		return pal.Ok.Alpha(0.14), pal.Ok
	case st == pluginapi.CollabTaskStateRunning:
		return pal.Ink.Alpha(0.08), pal.InkMuted
	default:
		return pal.Ink.Alpha(0.06), pal.InkFaint
	}
}

func severityColors(sev string, pal theme.Palette) (bg, fg s.Color) {
	if rank := StructuredSeverityRank(sev); rank <= 2 {
		return pal.Danger.Alpha(0.14), pal.Danger
	} else if rank <= 4 {
		return pal.Ink.Alpha(0.10), pal.Ink
	}
	return pal.Ink.Alpha(0.06), pal.InkMuted
}

func parseBadgeTone(raw string) display.BadgeTone {
	if tone, ok := rawBadgeToneMap[strings.ToLower(strings.TrimSpace(raw))]; ok {
		return tone
	}
	return display.BadgeNeutral
}

func toneColorForPalette(cur theme.Palette, tone display.BadgeTone) s.Color {
	switch tone {
	case display.BadgeInfo:
		return cur.Accent
	case display.BadgeSuccess:
		return cur.Ok
	case display.BadgeWarning:
		return cur.Warning
	case display.BadgeDanger:
		return cur.Danger
	default:
		return cur.InkFaint
	}
}

func markdownThemeFromPalette(cur theme.Palette) *markdown.Theme {
	return &markdown.Theme{
		FontSize: theme.FontCaption, LineHeight: 1.5, CodeFont: "monospace", CodeLineHeight: 1.4,
		Text: cur.Ink, Muted: cur.InkMuted, Link: cur.Accent, Strong: cur.Ink,
		StrongWeight: int(theme.WeightSemibold), Deleted: cur.InkMuted,
		Code: cur.Ink, CodeBackground: cur.Ink.Alpha(theme.Lerp(0.05, 0.075, cur.DarkMix)), CodeSize: 0.86,
		CodePaddingX: 5, CodeRadius: 5.5, InlineCodeMargin: 0.22,
		BlockSpacing: 0.65, ItemSpacing: 0.25, QuoteBar: cur.Line, QuoteText: cur.InkMuted, QuoteBarWidth: 2,
		Rule: cur.LineSoft, CodeBlockBackground: cur.Elevated, CodeBlockBorder: cur.LineSoft,
		CodeBlockRadius: cur.RSM, CodeBlockPadding: 0.75, TableBorder: cur.LineSoft, TableHeader: cur.Elevated,
	}
}

func buildRichMarkdown(r ui.Reader[theme.Palette], key, text string) {
	opts := &markdown.Options{
		HardBreaks: true,
		Theme:      func() *markdown.Theme { return markdownThemeFromPalette(r.Get()) },
	}
	markdown.View(text, opts).Key(key)
}

func buildSmallIcon(ic *ui.SVG, size float32, colorFn func() s.Color) {
	ui.Icon(ic).Style(s.Width(size), s.Height(size), s.TextColor(colorFn), s.NoShrink(true))
}

func buildFaintLabel(r ui.Reader[theme.Palette], textFn func() string, extra ...s.Attr) {
	attrs := append([]s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true)}, extra...)
	ui.Text(textFn).Style(attrs...)
}

func wayBackDraftText(d panelTaskDetail) string {
	agent := normalizeAgentName(d.Agent)
	desc := firstNonEmpty(d.Description, "@"+agent)
	if d.Resumable {
		if isEnglishUI() {
			return fmt.Sprintf("Continue sub-agent @%s (resume %s): %s", agent, d.ID, desc)
		}
		return fmt.Sprintf("请用 task 的 resume 继续子智能体「%s」（ID：%s），保留它的上下文与原身份，接着完成未做完的工作。", desc, d.ID)
	}
	head := fmt.Sprintf(localeText("请重新派发 @%s 子任务：%s", "Re-dispatch a fresh @%s sub-agent task: %s"), agent, desc)
	if prompt := strings.TrimSpace(d.Prompt); prompt != "" {
		return head + "\n\n" + prompt
	}
	return head
}
