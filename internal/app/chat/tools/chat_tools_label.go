// chat_tools_label.go 负责多语言工具显示名、单条调用摘要标签与工具分组标题拼装。
package tools

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/i18n"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

// ToolLineEvaluator 抽象外部插件零 IPC 工具行摘要求值回调（由壳层注入 pluginsurface.State.EvalToolLineFor）。
type ToolLineEvaluator func(toolName, lang string, args, details map[string]any) (verb, subject, note string, expandFields []ToolLineExpandField, ok bool)

var toolLineEval atomic.Pointer[ToolLineEvaluator]

// SetToolLineEvaluator 注册或清除外部插件零 IPC 工具行摘要求值器（无锁原子替换，传 nil 清除）。
func SetToolLineEvaluator(fn ToolLineEvaluator) {
	if fn == nil {
		toolLineEval.Store(nil)
		return
	}
	toolLineEval.Store(&fn)
}

func FormatToolCallLabel(tc *state.ToolCallEntry, running bool, cwd string) ToolCallLabel {
	return FormatToolCallLabelFor(locales.In(i18n.Locale()), tc, running, cwd)
}

func FormatToolCallLabelFor(m locales.Messages, tc *state.ToolCallEntry, running bool, cwd string) ToolCallLabel {
	args := tc.EnsureParsedArgs()

	switch canonicalBuiltinToolName(tc.Name) {
	case "read":
		fp := strings.TrimSpace(args.Path)
		if fp != "" {
			fp = filepath.Base(fp)
		}
		if fp == "" {
			if running {
				return ToolCallLabel{Verb: m.ToolReadingFile()}
			}
			return ToolCallLabel{Verb: m.ToolReadFile()}
		}
		verb := m.ToolVerbRead()
		if running {
			verb = m.ToolVerbReading()
		}
		var note string
		if (args.HasOffset && args.Offset > 0) || (args.HasLimit && args.Limit > 0) {
			from := 1
			if args.HasOffset && args.Offset > 0 {
				from = args.Offset
			}
			if args.HasLimit && args.Limit > 0 {
				note = fmt.Sprintf("(%d–%d)", from, from+args.Limit-1)
			} else {
				note = fmt.Sprintf("(%d–)", from)
			}
		}
		return ToolCallLabel{Verb: verb, Subject: fp, Note: note}
	case "write":
		fp := args.Path
		if fp != "" {
			fp = filepath.Base(fp)
		}
		var note string
		if tc.Pending && !tc.Done {
			lines := tc.StreamedLines
			if lines == 0 && tc.PartialInput != "" {
				lines = CountStreamedContentLines(tc.PartialInput)
			}
			if lines > 0 {
				note = m.ToolWriteLinesNote(lines)
			}
		}
		if fp == "" {
			if running {
				return ToolCallLabel{Verb: m.ToolCreatingFile(), Note: note}
			}
			return ToolCallLabel{Verb: m.ToolCreatedFile(), Note: note}
		}
		verb := m.ToolVerbCreate()
		if running {
			verb = m.ToolVerbCreating()
		}
		return ToolCallLabel{Verb: verb, Subject: fp, Note: note}
	case "edit":
		fp := args.Path
		if fp != "" {
			fp = filepath.Base(fp)
		}
		if fp == "" {
			if running {
				return ToolCallLabel{Verb: m.ToolEditingFile()}
			}
			return ToolCallLabel{Verb: m.ToolEditedFile()}
		}
		verb := m.ToolVerbEdit()
		if running {
			verb = m.ToolVerbEditing()
		}
		return ToolCallLabel{Verb: verb, Subject: fp}
	case "ls":
		fp := kit.RelativeDisplayPath(cwd, args.Path)
		if fp == "" {
			// 参数还在写且尚未收到目录时，不先猜成 ./（对齐 call-words.ts locationOf）。
			if tc.Pending && !tc.Done {
				return ToolCallLabel{Verb: m.ToolListingDir()}
			}
			fp = "./"
		} else if !strings.HasSuffix(fp, "/") {
			fp += "/"
		}
		verb := m.ToolVerbList()
		if running {
			verb = m.ToolVerbListing()
		}
		return ToolCallLabel{Verb: verb, Subject: fp}
	case "glob":
		// 对齐旧 Plume call-words.ts（lineNote）：模型写了 description 就直接说它，不拼动作前缀。
		if desc := strings.TrimSpace(args.Description); desc != "" {
			return ToolCallLabel{Verb: desc}
		}
		pat := strings.TrimSpace(args.Pattern)
		if pat == "" {
			if running {
				return ToolCallLabel{Verb: m.ToolFindingFiles()}
			}
			return ToolCallLabel{Verb: m.ToolFoundFiles()}
		}
		verb := m.ToolVerbFind()
		if running {
			verb = m.ToolVerbFinding()
		}
		return ToolCallLabel{Verb: verb, Subject: pat}
	case "grep":
		if desc := strings.TrimSpace(args.Description); desc != "" {
			return ToolCallLabel{Verb: desc}
		}
		pat := strings.TrimSpace(args.Pattern)
		if pat == "" {
			if running {
				return ToolCallLabel{Verb: m.ToolSearchingContent()}
			}
			return ToolCallLabel{Verb: m.ToolSearchedContent()}
		}
		verb := m.ToolVerbSearch()
		if running {
			verb = m.ToolVerbSearching()
		}
		return ToolCallLabel{Verb: verb, Subject: pat}
	case "recall":
		q := strings.TrimSpace(ExtractToolJSONString(args.Effective, "query"))
		verb := m.ToolVerbRecall()
		if running {
			verb = m.ToolVerbRecalling()
		}
		return ToolCallLabel{Verb: verb, Subject: q}
	case "bash":
		// 对齐旧 Plume call-words.ts（lineNote）：模型写了 description 就直接说它，不拼「运行 / 正在运行」前缀。
		if desc := strings.TrimSpace(args.Description); desc != "" {
			return ToolCallLabel{Verb: desc}
		}
		sub := args.BashSummary
		if sub == "" {
			if running {
				return ToolCallLabel{Verb: m.ToolRunningCommand()}
			}
			return ToolCallLabel{Verb: m.ToolRanCommand()}
		}
		verb := m.ToolVerbRun()
		if running {
			verb = m.ToolVerbRunning()
		}
		return ToolCallLabel{Verb: verb, Subject: sub}
	case "skin_studio_theme":
		verb := m.SkinStudioToolVerb()
		if running {
			verb = m.SkinStudioToolVerbRunning()
		}
		subj := strings.TrimSpace(ExtractToolJSONString(args.Effective, "name"))
		if subj == "" {
			subj = strings.TrimSpace(ExtractToolJSONString(args.Effective, "id"))
		}
		return ToolCallLabel{Verb: verb, Subject: subj}
	default:
		lang := toolLangFromMessages(m)
		if lbl, ok := formatSpecializedToolLabel(m, tc, running, strings.HasPrefix(lang, "zh")); ok {
			return lbl
		}
		if evalPtr := toolLineEval.Load(); evalPtr != nil && *evalPtr != nil {
			if verb, subject, note, _, ok := (*evalPtr)(tc.Name, lang, decodeToolJSONMap(args.Effective), decodeToolJSONMap(tc.Details)); ok && verb != "" {
				return ToolCallLabel{Verb: verb, Subject: subject, Note: note}
			}
		}
		verb := toolDisplayNameFor(m, tc.Name)
		if running {
			if strings.HasPrefix(lang, "zh") && len(verb) > 0 && verb[0] < 0x80 {
				verb = m.ToolVerbRunningGeneric(" " + verb)
			} else {
				verb = m.ToolVerbRunningGeneric(verb)
			}
		}
		return ToolCallLabel{Verb: verb, Subject: SummarizeToolInput(tc.Name, args.Effective)}
	}
}

func (l ToolCallLabel) plainText() string {
	var parts []string
	for _, s := range [3]string{l.Verb, l.Subject, l.Note} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

var fixedToolDisplayNames = map[string]string{
	"read_main_chat": "翻看主会话", "control_main": "控制主会话", "send_to_session": "发给其他会话",
	"spawn_session": "建议新会话", "hand_off_to_session": "移交给新会话", "dismiss_task": "撤回建议",
	"archive_session": "归档会话", "stop_subagent": "停止子任务", "yield": "提交结果", "bg_delivery": "后台命令结束",
	"guardian_review": "自动审批审查",
}

func ToolGroupHeadlineWithThoughtsFor(m locales.Messages, calls []*state.ToolCallEntry, thoughts int, thoughtFirst bool) string {
	type bucket struct {
		kind   string
		seen   map[string]bool
		count  int
		failed int
	}
	order := []string{}
	buckets := map[string]*bucket{}
	add := func(kind, key string, failed bool) {
		b, ok := buckets[kind]
		if !ok {
			b = &bucket{kind: kind, seen: map[string]bool{}}
			buckets[kind] = b
			order = append(order, kind)
		}
		if key != "" {
			if !b.seen[key] {
				b.seen[key] = true
				b.count++
			}
		} else {
			b.count++
		}
		if failed {
			b.failed++
		}
	}

	for _, tc := range calls {
		failed := tc.IsRealFailure()
		canon := canonicalBuiltinToolName(tc.Name)
		switch canon {
		case "read", "write", "edit":
			fp := tc.EnsureParsedArgs().Path
			// 流式 pending 还未出路径时不先占虚位，防数字回跳
			if fp == "" && tc.Pending && !tc.Done {
				continue
			}
			if fp == "" {
				fp = tc.Id
			}
			add(canon, fp, failed)
		case "web_search", "web_fetch":
			add("web", "", failed)
		case "browser_open", "browser_read", "browser_act", "browser_tabs", "browser_viewport", "browser_screenshot":
			add("browser", "", failed)
		case "ls", "glob", "grep", "bash", "bash_output", "recall", "symbol":
			add(canon, "", failed)
		case "bg_delivery":
			for n := extractBgDeliveryCount(tc); n > 0; n-- {
				add("bg_delivery", "", failed)
			}
		case "mcp_search", "mcp_call":
			add("mcp", "", failed)
		case "todo_write":
			add("todo_write", "", failed)
		default:
			if isSubagentDispatchTool(canon) {
				add("subagent", "", failed)
			} else if strings.HasPrefix(canon, "mcp__") {
				add("mcp", "", failed)
			} else {
				add("other", "", failed)
			}
		}
	}
	// 全员为尚未流出路径的 pending read/write/edit 时按调用兜底计数，杜绝工具胶囊出现无字空白帧。
	if len(order) == 0 && len(calls) > 0 && thoughts == 0 {
		for idx, tc := range calls {
			add(tc.Name, cmp.Or(tc.Id, fmt.Sprintf("#%d", idx)), tc.IsRealFailure())
		}
	}
	zh := strings.HasPrefix(toolLangFromMessages(m), "zh")
	hasOtherPeers := thoughts > 0
	for _, kind := range order {
		if kind == "other" || (kind == "todo_write" && len(order) > 1 && buckets[kind].failed == 0) {
			continue
		}
		hasOtherPeers = true
		break
	}
	var parts []string
	for _, kind := range order {
		b := buckets[kind]
		var phrase string
		switch kind {
		case "subagent":
			phrase = formatSubagentGroupPhrase(zh, b.count, false)
		case "web":
			phrase = m.ToolVerbWebSearch()
		case "browser":
			phrase = m.ToolGroupBrowserOps(b.count)
		case "read":
			phrase = m.ToolGroupReadFiles(b.count)
		case "ls":
			phrase = m.ToolGroupListDirs(b.count)
		case "glob":
			phrase = m.ToolGroupFindFiles(b.count)
		case "grep":
			phrase = m.ToolGroupSearch(b.count)
		case "write":
			phrase = m.ToolGroupCreateFiles(b.count)
		case "edit":
			phrase = m.ToolGroupEditFiles(b.count)
		case "bash":
			phrase = m.ToolGroupRunCommands(b.count)
		case "bash_output":
			phrase = m.ToolGroupBashOutput(b.count)
		case "recall":
			phrase = m.ToolGroupRecall(b.count)
		case "symbol":
			phrase = fmt.Sprintf("查看符号 %d 次", b.count)
		case "mcp":
			phrase = fmt.Sprintf("调用 MCP 工具 %d 次", b.count)
		case "bg_delivery":
			phrase = fmt.Sprintf("%d 个后台命令结束", b.count)
		case "todo_write":
			if len(order) > 1 && b.failed == 0 {
				continue
			}
			phrase = m.ToolVerbTodoWrite()
		default:
			if hasOtherPeers {
				phrase = m.ToolGroupOtherCalls(b.count)
			} else {
				phrase = m.ToolGroupCallsOnly(b.count)
			}
		}
		if b.failed > 0 {
			phrase += m.ToolGroupFailedSuffix(b.failed)
		}
		parts = append(parts, phrase)
	}
	if thoughts > 0 {
		thought := m.ToolGroupThoughts(thoughts)
		if thoughtFirst {
			parts = append([]string{thought}, parts...)
		} else {
			parts = append(parts, thought)
		}
	}
	return strings.Join(parts, m.ToolGroupListSep())
}

// describeRunningCalls 对齐旧 Plume RunningIndicator 的工具进行态短语。
func DescribeRunningCalls(active []*state.ToolCallEntry, cwd string) string {
	return DescribeRunningCallsFor(locales.In(i18n.Locale()), active, cwd)
}

// describeRunningCallsFor 对齐旧 Plume call-words.ts 的 describeRunning：
// 单个运行中调用直接说它自己；多个并行调用按固定种类顺序按次计数，避免先结束哪一个时前后半句换位。
func DescribeRunningCallsFor(m locales.Messages, active []*state.ToolCallEntry, cwd string) string {
	if len(active) == 0 {
		return ""
	}
	if len(active) == 1 {
		return FormatToolCallLabelFor(m, active[0], true, cwd).plainText()
	}
	counts := map[string]int{}
	for _, tc := range active {
		canon := canonicalBuiltinToolName(tc.Name)
		switch canon {
		case "read", "ls", "glob", "grep", "write", "edit", "bash", "recall", "symbol":
			counts[canon]++
		case "mcp_search", "mcp_call":
			counts["mcp"]++
		case "todo_write":
			counts["todo_write"]++
		case "browser_open", "browser_read", "browser_act", "browser_tabs", "browser_viewport", "browser_screenshot":
			counts["browser"]++
		default:
			if isSubagentDispatchTool(canon) {
				counts["subagent"]++
			} else if strings.HasPrefix(canon, "mcp__") {
				counts["mcp"]++
			} else {
				counts["other"]++
			}
		}
	}
	zh := strings.HasPrefix(toolLangFromMessages(m), "zh")
	var parts []string
	for _, item := range []struct {
		kind  string
		label func(int) string
	}{
		{"subagent", func(n int) string { return formatSubagentGroupPhrase(zh, n, true) }},
		{"browser", m.ToolGroupBrowserOps},
		{"read", m.ToolGroupReadFiles}, {"ls", m.ToolGroupListDirs}, {"glob", m.ToolGroupFindFiles},
		{"grep", m.ToolGroupSearch}, {"write", m.ToolGroupCreateFiles}, {"edit", m.ToolGroupEditFiles},
		{"bash", m.ToolGroupRunCommands}, {"bash_output", m.ToolGroupBashOutput}, {"recall", m.ToolGroupRecall},
		{"symbol", func(n int) string { return fmt.Sprintf("查看符号 %d 次", n) }},
		{"mcp", func(n int) string { return fmt.Sprintf("调用 MCP 工具 %d 次", n) }},
		{"todo_write", func(int) string {
			if len(counts) > 1 {
				return ""
			}
			return m.ToolVerbTodoWrite()
		}},
		{"other", func(n int) string {
			if len(parts) == 0 {
				return m.ToolGroupCallsOnly(n)
			}
			return m.ToolGroupOtherCalls(n)
		}},
	} {
		if n := counts[item.kind]; n > 0 {
			if phrase := item.label(n); phrase != "" {
				parts = append(parts, phrase)
			}
		}
	}
	return m.ToolGroupActivePrefix(strings.Join(parts, m.ToolGroupListSep()))
}

func formatSubagentGroupPhrase(zh bool, count int, running bool) string {
	if zh {
		return fmt.Sprintf("派发 %d 个子智能体", count)
	}
	if running {
		if count == 1 {
			return "dispatching 1 subagent"
		}
		return fmt.Sprintf("dispatching %d subagents", count)
	}
	if count == 1 {
		return "Dispatched 1 subagent"
	}
	return fmt.Sprintf("Dispatched %d subagents", count)
}
