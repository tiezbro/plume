// chat_tools.go 定义工具调用状态模型、流式 JSON 参数增量解析缓存、分组快照计算与语义图标分类。
package tools

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type ToolCallLabel struct{ Verb, Subject, Note string }

// CountStreamedContentLines 轻量统计流式 write 参数 `"content"` 字段已写出的换行数（对齐 streamedLines）。
func CountStreamedContentLines(partial string) int {
	const needle = `"content"`
	idx := strings.Index(partial, needle)
	if idx < 0 {
		return 0
	}
	rest := partial[idx+len(needle):]
	colon := strings.IndexByte(rest, ':')
	if colon < 0 {
		return 0
	}
	rest = strings.TrimLeft(rest[colon+1:], " \t\r\n")
	if len(rest) == 0 || rest[0] != '"' {
		return 0
	}
	lines, hasChar := 1, false
	for i := 1; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			if rest[i+1] == 'n' {
				lines++
			}
			hasChar = true
			i++
			continue
		}
		if rest[i] == '"' {
			break
		}
		hasChar = true
	}
	if !hasChar {
		return 0
	}
	return lines
}

// IsUnclassifiedPendingTool 对齐 turn-blocks.ts unclassified：命令尚未出齐的 pending bash 暂缓上屏，防分类跳动。
func IsUnclassifiedPendingTool(tc *state.ToolCallEntry) bool {
	return tc != nil && tc.Pending && !tc.Done && tc.Name == "bash" && strings.TrimSpace(tc.EnsureParsedArgs().Command) == ""
}

var toolSemanticIcons = map[string]*ui.SVG{
	"read": icons.FileText, "write": icons.FilePlus, "edit": icons.FileCode, "ls": icons.FolderTree, "glob": icons.Search, "grep": icons.Search, "recall": icons.Search,
	"bash": icons.Terminal, "bash_output": icons.ListTodo, "bg_delivery": icons.Terminal, "monitor": icons.Eye, "schedule_wakeup": icons.AlarmClock,
	"cron_create": icons.Repeat, "cron_list": icons.Repeat, "cron_delete": icons.Repeat, "skill": icons.BookOpen, "web_search": icons.Globe, "web_fetch": icons.Globe,
	"browser_open": icons.Compass, "browser_read": icons.Compass, "browser_act": icons.Compass,
	"browser_tabs": icons.Compass, "browser_viewport": icons.Compass, "browser_screenshot": icons.Compass,
	"mcp_search": icons.Plug, "mcp_call": icons.Plug, "learn": icons.Brain, "lsp": icons.Code2, "symbol": icons.Code2, "skin_studio_theme": icons.Palette,
	"todo_write": icons.ListTodo, "ask_user": icons.Sparkles, "submit_plan": icons.FileText, "read_main_chat": icons.MessagesSquare, "control_main": icons.Sliders,
	"send_to_session": icons.Send, "spawn_session": icons.SquarePen, "hand_off_to_session": icons.Forward, "dismiss_task": icons.Undo2,
	"archive_session": icons.Archive, "stop_subagent": icons.UserX, "yield": icons.CornerLeftUp,
	"task": icons.Bot, "subagent": icons.Bot, "mcp__plume__task": icons.Bot, "mcp__plume_direct__task": icons.Bot, "mcp__plume-direct__task": icons.Bot,
}

// canonicalBuiltinToolName 剥离官方内置插件命名空间前缀（plume.<id>/<tool> -> <tool>）；
// 第三方外部插件保持原规范名不剥离，防止外置插件冒充内置工具分类或语义图标。
func canonicalBuiltinToolName(name string) string {
	trimmed := strings.TrimSpace(name)
	if strings.HasPrefix(trimmed, "plume.") {
		if _, local, ok := strings.Cut(trimmed, "/"); ok && local != "" {
			return local
		}
	}
	return trimmed
}

// ToolSemanticIcon 对齐旧 Plume tool-icons.tsx 的工具语义图标。
func ToolSemanticIcon(name string) *ui.SVG {
	canon := canonicalBuiltinToolName(name)
	if ic, ok := toolSemanticIcons[canon]; ok {
		return ic
	}
	if strings.HasPrefix(canon, "mcp__") {
		return icons.Plug
	}
	return icons.Terminal
}

// ToolCategory 返回工具在对话流中的分组类别：symbol 并入 explore，连续 mcp_* 合为 mcp，后台/监视归入 terminal。
func ToolCategory(tc *state.ToolCallEntry) string {
	if tc == nil {
		return ""
	}
	return toolKindCategory(tc.Name, tc.EffectiveInput())
}

// toolKindCategory 对齐旧 Plume tool-category.ts 的归类。
func toolKindCategory(name string, raw json.RawMessage) string {
	canon := canonicalBuiltinToolName(name)
	switch canon {
	case "read", "ls", "glob", "grep", "recall", "symbol":
		return "explore"
	case "write", "edit":
		return "files"
	case "bash", "bash_output", "monitor", "bg_delivery":
		if canon == "bash" && agent.IsReadOnlyShellCommand(ExtractToolJSONString(raw, "command")) {
			return "explore"
		}
		return "terminal"
	case "web_search", "web_fetch":
		return "web"
	case "browser_open", "browser_read", "browser_act", "browser_tabs", "browser_viewport", "browser_screenshot":
		return "browser"
	case "mcp_search", "mcp_call":
		return "mcp"
	default:
		if strings.HasPrefix(canon, "mcp__") {
			return "mcp"
		}
		return name
	}
}

// ToolCategoryMerges 控制连续工具调用是否聚合为同一颗高质感工具胶囊。
func ToolCategoryMerges(cat string) bool {
	switch cat {
	case "", "ask_user", "submit_plan", "todo_write", "skin_studio_theme":
		return false
	default:
		return true
	}
}

func toolDisplayNameFor(m locales.Messages, name string) string {
	canon := canonicalBuiltinToolName(name)
	if fixed, ok := fixedToolDisplayNames[canon]; ok {
		return fixed
	}
	switch canon {
	case "read":
		return m.ToolVerbRead()
	case "write":
		return m.ToolVerbCreate()
	case "edit":
		return m.ToolVerbEdit()
	case "ls":
		return m.ToolVerbList()
	case "glob":
		return m.ToolFoundFiles()
	case "grep":
		return m.ToolVerbSearch()
	case "recall":
		return m.ToolVerbRecall()
	case "bash":
		return m.ToolVerbRun()
	case "bash_output":
		return m.ToolVerbBashOutput()
	case "monitor":
		return m.ToolVerbMonitor()
	case "schedule_wakeup":
		return m.ToolVerbScheduleWakeup()
	case "cron_create":
		return m.ToolVerbCronCreate()
	case "cron_list":
		return m.ToolVerbCronList()
	case "cron_delete":
		return m.ToolVerbCronDelete()
	case "skill":
		return m.ToolVerbSkill()
	case "web_search":
		return m.ToolVerbWebSearch()
	case "web_fetch":
		return m.ToolVerbWebFetch()
	case "browser_open":
		return m.ToolVerbBrowserOpen()
	case "browser_read":
		return m.ToolVerbBrowserRead()
	case "browser_act":
		return m.BrowserPanelTitle()
	case "browser_tabs":
		return m.ToolVerbBrowserTabs()
	case "browser_viewport":
		return m.ToolVerbBrowserViewport()
	case "browser_screenshot":
		return m.ToolVerbBrowserScreenshot()
	case "mcp_search":
		return m.ToolVerbMCPSearch()
	case "mcp_call":
		return m.ToolVerbMCPCall()
	case "learn":
		return m.ToolVerbLearn()
	case "lsp":
		return m.ToolVerbLSP()
	case "symbol":
		return m.ToolVerbSymbol()
	case "skin_studio_theme":
		return m.SkinStudioToolVerb()
	case "todo_write":
		return m.ToolVerbTodoWrite()
	case "ask_user":
		return m.ToolVerbAskUser()
	case "submit_plan":
		return m.ToolVerbSubmitPlan()
	}
	if strings.HasPrefix(canon, "mcp__") {
		return m.ToolVerbMCPCall()
	}
	return canon
}

type toolGroupSnap struct {
	members                                                    []state.ToolGroupMember
	calls                                                      []*state.ToolCallEntry
	tailLiveThink                                              *state.ChatMessage
	completedThoughts, runningCount, failedCount, stoppedCount int
	deniedCount, totalAdded, totalRemoved                      int
	single, singleBgLive, isLive, expandable, open, tailLive   bool
	singleBgJob                                                bgjobs.JobSnapshot
	want                                                       string
}

type indexedToolMember struct {
	idx int
	mb  state.ToolGroupMember
}
type toolRowsView struct {
	total int
	shown []indexedToolMember
}
type toolRowSnap struct {
	live, running, expandable, expanded, waitingApproval bool
	bgLiveJobID, statusMark, iconKey                     string
	added, removed                                       int
	lbl                                                  ToolCallLabel
}

func memberStableKey(item indexedToolMember) string {
	if item.mb.Call != nil {
		return "c:" + item.mb.Call.Id
	}
	if item.mb.ThinkingMsg != nil {
		return fmt.Sprintf("t:%d", item.mb.ThinkingMsg.Id)
	}
	return fmt.Sprintf("e:%d", item.idx)
}

func (a *view) computeToolGroupSnap(sv *state.SessionView, sid, groupKey string, members []state.ToolGroupMember, tailLive bool) toolGroupSnap {
	sn := toolGroupSnap{members: members, tailLive: tailLive}
	for _, mb := range members {
		if mb.Call != nil && !IsUnclassifiedPendingTool(mb.Call) {
			sn.calls = append(sn.calls, mb.Call)
		} else if mb.Call == nil && mb.ThinkingMsg != nil {
			if mb.ThinkingLive {
				sn.tailLiveThink = mb.ThinkingMsg
			} else {
				sn.completedThoughts++
			}
		}
	}
	if len(sn.calls) == 0 {
		return sn
	}
	for _, tc := range sn.calls {
		if !tc.Done {
			sn.runningCount++
		}
		switch st := a.effectiveToolCallStatus(sid, tc); {
		case st == "stopped":
			sn.stoppedCount++
		case st == "denied":
			sn.deniedCount++
		case tc.IsRealFailure():
			sn.failedCount++
		}
		sn.totalAdded += tc.DiffAdded
		sn.totalRemoved += tc.DiffRemoved
	}
	sn.single = len(sn.calls) == 1 && sn.completedThoughts == 0 && sn.tailLiveThink == nil
	if sn.single && sv != nil {
		sn.singleBgJob, sn.singleBgLive = a.activeBgJobForCall(sv.Id, sn.calls[0])
	}
	sn.isLive = tailLive || sn.runningCount > 0 || sn.tailLiveThink != nil || sn.singleBgLive
	sn.expandable = (!sn.single || !sn.calls[0].Pending || sn.calls[0].Done) && !(sn.single && sn.calls[0].Name == "yield")
	sn.open = sn.expandable && ((sv != nil && sv.IsGroupOpen(groupKey)) || (sn.single && sn.calls[0].Expanded))
	sn.want = toolGroupSummaryKey
	if sn.single || (sn.isLive && len(sn.calls) == 1) {
		sn.want = "call:" + sn.calls[0].Id
	}
	return sn
}

func paneScopedKey(cp *state.ChatPane, name string) string {
	if cp != nil {
		return cp.ScopedKey(name)
	}
	return name
}
func (a *view) paneSessionID(cp *state.ChatPane) string {
	if cp != nil {
		if a != nil && cp.IsPrimary() && a.composer != nil && !a.composer.Panes.IsSplit() && a.ensurePanes != nil {
			a.ensurePanes()
		}
		return cp.SessionID
	}
	if a != nil && a.currentID != nil {
		return a.currentID()
	}
	return ""
}
func (a *view) paneCollapsedApprovalPtr(cp *state.ChatPane) *string {
	if cp == nil && a != nil && a.activePane != nil {
		cp = a.activePane()
	}
	if cp != nil {
		return &cp.CollapsedApprovalID
	}
	return nil
}
func (a *view) clearPaneCollapsedApproval(id string) {
	if a != nil && a.clearCollapsedApprovalID != nil {
		a.clearCollapsedApprovalID(id)
	}
}
func (a *view) focusPaneComposerInput(cp *state.ChatPane) {
	if cp != nil && cp.EnsureComposer().InputHandle != (ui.Element{}) {
		cp.EnsureComposer().InputHandle.Focus()
	} else if a != nil && a.composer != nil && a.composer.InputHandle != (ui.Element{}) {
		a.composer.InputHandle.Focus()
	}
}
func (a *view) paneColumnHandle(cp *state.ChatPane) ui.Element {
	if cp != nil && cp.PaneHandle != (ui.Element{}) {
		return cp.PaneHandle
	}
	if a != nil && a.chatPaneHandle != nil {
		return *a.chatPaneHandle
	}
	return ui.Element{}
}

func (a *view) planCardViewportCompactAndHeight(cp *state.ChatPane, winSize ui.Size) (compact bool, maxCardH, stageW float32) {
	winW, winH := winSize.Width, winSize.Height
	stageW = a.chatSplit.StageW
	if cp != nil && cp.StageW > 0 {
		stageW = cp.StageW
	}
	compact = (winW > 0 && winW < kit.CompactWindowWidth) || (a.composer.Panes.IsSplit() && stageW > 0 && stageW < kit.CompactWindowWidth)
	maxCardH = planCardMaxHeight
	if winH > 0 {
		maxCardH = min(planCardMaxHeight, max(float32(240), winH-planCardViewportMargin))
	}
	return compact, maxCardH, stageW
}

func (a *view) planCardActionMetrics(winW, cardW, stageW float32) (actionsW float32, showKeys bool) {
	if cardW <= 0 && stageW > 0 {
		pl, pr := kit.ChatColumnInsets(stageW, a.chatMaxWidth())
		cardW = min(planCardMaxWidth, max(0, stageW-pl-pr))
	} else if cardW <= 0 && winW > 0 {
		cardW = min(planCardMaxWidth, max(0, winW-96))
	}
	if cardW > 0 {
		actionsW = max(0, cardW-2*planCardMainPadX)
	}
	return actionsW, cardW <= 0 || actionsW > planCardHideKeysWidth
}

func buildAskReplyValues(ap *statewf.AskUserPayload, selected map[int]bool, customOn bool, customRaw string, isMulti bool) (statewf.AskUserReply, bool) {
	custom := strings.TrimSpace(customRaw)
	if isMulti {
		var vals []string
		for i, opt := range ap.Options {
			if selected[i] {
				vals = append(vals, opt.Label)
			}
		}
		if customOn && custom != "" {
			vals = append(vals, custom)
		}
		return statewf.AskUserReply{Answer: vals}, len(vals) > 0
	}
	if customOn {
		return statewf.AskUserReply{Answer: custom}, custom != ""
	}
	for i, opt := range ap.Options {
		if selected[i] {
			return statewf.AskUserReply{Answer: opt.Label}, true
		}
	}
	return statewf.AskUserReply{}, false
}

func planCommentKey(idx int, cm statewf.PlanComment) string {
	return cmp.Or(cm.ID, fmt.Sprintf("i%d", idx))
}
func findPlanComment(comments []statewf.PlanComment, key string) (int, statewf.PlanComment, bool) {
	for idx, cm := range comments {
		if planCommentKey(idx, cm) == key {
			return idx, cm, true
		}
	}
	return -1, statewf.PlanComment{}, false
}
func collapseShrinkHeight(shown ui.Reader[float32], bodyEl ui.Element) float32 {
	var h float32
	if shown != nil {
		h = ui.Untrack(shown.Get)
	}
	if bodyEl.Valid() {
		h = max(h, bodyEl.Bounds().H)
	}
	return h
}
