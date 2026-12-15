// round_grouping.go 提供子智能体任务的回合分组、子集过滤、独立耗时统计、
// 多轮自动打开状态机、动态引擎元数据解析、MCP/原生工具匹配与同角色头像分配。
package subagents

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/tokens/icons"
)

// RoundWindow 描述对话流中单个回合的索引、工具调用集合与毫秒时间起止窗口。
type RoundWindow struct {
	RoundIdx    int      `json:"roundIdx"`
	ToolCallIDs []string `json:"toolCallIds,omitempty"`
	StartMs     int64    `json:"startMs,omitempty"`
	EndMs       int64    `json:"endMs,omitempty"`
}

// RoundTaskGroup 表示归属于某个对话回合的一组子智能体任务（RoundIdx < 0 表示未分组尾区）。
type RoundTaskGroup struct {
	RoundIdx int
	GroupKey string
	TaskIDs  []string
}

// EngineDisplay 描述外部执行引擎面向界面展示的动态名称与图标名。
type EngineDisplay struct {
	Provider    string
	DisplayName string
	Icon        string
}

// RoleAvatarSpec 表示用于确定性形象分配的单个角色声明。
type RoleAvatarSpec struct {
	Name   string
	Avatar string
}

var taskIDInTextPattern = regexp.MustCompile(`\b(?:sa|task)-[A-Za-z0-9_-]+\b`)

var iconByName = map[string]*ui.SVG{
	"terminal": icons.Terminal, "square-terminal": icons.SquareTerminal,
	"sparkles": icons.Sparkles, "gemini": icons.Sparkles, "openai": icons.Brain,
	"bot": icons.Bot, "code": icons.Code2, "globe": icons.Globe,
	"wrench": icons.Wrench, "server": icons.Server, "search": icons.Search,
	"git": icons.GitBranch, "folder": icons.FolderOpen, "file": icons.FileText,
	"zap": icons.Zap, "layers": icons.Layers, "plug": icons.Plug,
	"grid": icons.LayoutGrid, "settings": icons.Settings, "bell": icons.Bell,
	"clock": icons.Clock, "list-todo": icons.ListTodo, "square": icons.Square,
}

var mascotHintMap = map[string]mascot.State{
	"working": mascot.StateThinking, "thinking": mascot.StateThinking,
	"writing": mascot.StateWriting, "listening": mascot.StateListening,
	"done": mascot.StateDone, "error": mascot.StateError, "stopped": mascot.StateStopped,
}

// GroupTasksByRound 按确定性三层规则将子智能体任务归属到对应对话回合：
// 1. 优先通过 ToolCallID 精确命中所属回合；
// 2. 缺失或未命中时按 CreatedAt（回退 StartedAt）落入回合时间窗；
// 3. 仍无法匹配的孤立记录：活跃任务归入最新回合，已终结历史任务归入首回合。
func GroupTasksByRound(tasks []pluginapi.CollabTaskSnapshot, rounds []RoundWindow) []RoundTaskGroup {
	if len(tasks) == 0 {
		return nil
	}
	if len(rounds) == 0 {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		return []RoundTaskGroup{{RoundIdx: -1, TaskIDs: ids}}
	}

	callToRound := make(map[string]int, len(rounds)*2)
	hasTiming := false
	for _, r := range rounds {
		if r.StartMs > 0 {
			hasTiming = true
		}
		for _, cid := range r.ToolCallIDs {
			if id := strings.TrimSpace(cid); id != "" {
				callToRound[id] = r.RoundIdx
			}
		}
	}

	firstRoundIdx, lastRoundIdx := rounds[0].RoundIdx, rounds[len(rounds)-1].RoundIdx
	byRound := make(map[int][]string, len(rounds))
	for _, t := range tasks {
		roundIdx, matched := matchTaskRound(t, rounds, callToRound, hasTiming)
		if !matched {
			if t.State.IsActive() {
				roundIdx = lastRoundIdx
			} else {
				roundIdx = firstRoundIdx
			}
		}
		byRound[roundIdx] = append(byRound[roundIdx], t.ID)
	}

	roundOrder := make([]int, 0, len(byRound))
	for rIdx := range byRound {
		roundOrder = append(roundOrder, rIdx)
	}
	slices.Sort(roundOrder)

	out := make([]RoundTaskGroup, 0, len(roundOrder))
	for _, rIdx := range roundOrder {
		if ids := byRound[rIdx]; len(ids) > 0 {
			out = append(out, RoundTaskGroup{RoundIdx: rIdx, GroupKey: fmt.Sprintf("r%d", rIdx), TaskIDs: ids})
		}
	}
	return out
}

func matchTaskRound(
	t pluginapi.CollabTaskSnapshot, rounds []RoundWindow, callToRound map[string]int, hasTiming bool,
) (int, bool) {
	if cid := strings.TrimSpace(t.ToolCallID); cid != "" {
		if rIdx, ok := callToRound[cid]; ok {
			return rIdx, true
		}
	}
	if !hasTiming {
		return -1, false
	}
	ts := t.CreatedAt
	if ts <= 0 {
		ts = t.StartedAt
	}
	if ts <= 0 {
		return -1, false
	}
	matchedIdx := -1
	for _, r := range rounds {
		if r.StartMs > 0 && ts >= r.StartMs && (r.EndMs <= 0 || ts < r.EndMs) {
			matchedIdx = r.RoundIdx
		}
	}
	if matchedIdx >= 0 {
		return matchedIdx, true
	}
	// 早于首轮带时间戳的消息时，按时间先后归入首轮而不漂移到末尾。
	if rounds[0].StartMs > 0 && ts < rounds[0].StartMs {
		return rounds[0].RoundIdx, true
	}
	return -1, false
}

// FilterTasksByIDs 按任务 ID 集合保序过滤子智能体任务。
// 当 roundScoped 为 true 且 allowed 为空时必须返回 nil，避免回合空子集退化为全会话任务。
func FilterTasksByIDs(
	tasks []pluginapi.CollabTaskSnapshot, allowed []string, roundScoped bool,
) []pluginapi.CollabTaskSnapshot {
	if len(tasks) == 0 {
		return nil
	}
	if len(allowed) == 0 {
		if roundScoped {
			return nil
		}
		return tasks
	}
	set := make(map[string]struct{}, len(allowed))
	for _, id := range allowed {
		set[id] = struct{}{}
	}
	out := make([]pluginapi.CollabTaskSnapshot, 0, len(allowed))
	for _, t := range tasks {
		if _, ok := set[t.ID]; ok {
			out = append(out, t)
		}
	}
	return out
}

// OrderRosterTasks 返回活跃任务置前、同组按创建时间升序排列的稳定副本。
func OrderRosterTasks(tasks []pluginapi.CollabTaskSnapshot) []pluginapi.CollabTaskSnapshot {
	out := append([]pluginapi.CollabTaskSnapshot(nil), tasks...)
	sort.SliceStable(out, func(i, j int) bool {
		if ai, aj := out[i].State.IsActive(), out[j].State.IsActive(); ai != aj {
			return ai
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

// ComputeGroupStats 计算单个回合任务子集的独立耗时文本与进度比例，绝不跨回合混算耗时。
func ComputeGroupStats(tasks []pluginapi.CollabTaskSnapshot, now time.Time) (elapsed string, progress float32) {
	if len(tasks) == 0 {
		return "", 0
	}
	var running, queued, done, failed, stopped int
	var minStartMs, maxEndMs int64
	for _, t := range tasks {
		switch t.State {
		case pluginapi.CollabTaskStateRunning:
			running++
		case pluginapi.CollabTaskStateQueued:
			queued++
		case pluginapi.CollabTaskStateDone:
			done++
		case pluginapi.CollabTaskStateFailed:
			failed++
		default:
			stopped++
		}
		startMs := t.StartedAt
		if startMs <= 0 {
			startMs = t.CreatedAt
		}
		if startMs > 0 && (minStartMs == 0 || startMs < minStartMs) {
			minStartMs = startMs
		}
		if t.FinishedAt > maxEndMs {
			maxEndMs = t.FinishedAt
		}
	}
	if minStartMs > 0 {
		end := now
		if running == 0 && maxEndMs >= minStartMs {
			end = time.UnixMilli(maxEndMs)
		}
		if running > 0 || maxEndMs >= minStartMs {
			elapsed = FormatElapsed(end.Sub(time.UnixMilli(minStartMs)))
		}
	}
	total := len(tasks)
	progress = float32(done+stopped) / float32(total)
	if running > 0 && progress < 0.94 {
		progress = min(float32(0.94), progress+0.35*float32(running)/float32(total))
	} else if running == 0 && queued == 0 && failed == 0 && done > 0 {
		progress = 1
	}
	return elapsed, progress
}

// FormatElapsed 将子任务运行时长格式化为紧凑等宽时长文本（如 15s、4m 31s、1h 05m）。
func FormatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins, remSecs := secs/60, secs%60
	if mins < 60 {
		if remSecs == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, remSecs)
	}
	return fmt.Sprintf("%dh %02dm", mins/60, mins%60)
}

func countTaskBuckets(tasks []pluginapi.CollabTaskSnapshot) (active, done, failed int) {
	for _, t := range tasks {
		if t.State.IsActive() {
			active++
		} else if t.State == pluginapi.CollabTaskStateDone {
			done++
		} else {
			failed++
		}
	}
	return active, done, failed
}

// AutoOpenTracker 管理多轮子智能体任务的自动展板状态机（仅在主线程使用，零锁）。
// 仅当会话内活跃任务总数由 0 跃迁至 >0 且未被用户手动关闭时返回 true；
// 存在历史已完成回合时刷新必须以整会话活跃数评估，绝不误清手动关闭标记。
type AutoOpenTracker struct {
	observed     map[string]bool
	lastActive   map[string]int
	manualClosed map[string]bool
}

// NewAutoOpenTracker 创建独立的多轮自动打开状态机实例。
func NewAutoOpenTracker() *AutoOpenTracker {
	return &AutoOpenTracker{
		observed:     map[string]bool{},
		lastActive:   map[string]int{},
		manualClosed: map[string]bool{},
	}
}

// ObserveBaseline 无副作用记录会话首次观测到的活跃基线，避免切入已有任务的会话时抢开面板。
func (tr *AutoOpenTracker) ObserveBaseline(parentID string, sessionTasks []pluginapi.CollabTaskSnapshot) {
	pid := strings.TrimSpace(parentID)
	if tr == nil || pid == "" || tr.observed[pid] {
		return
	}
	tr.observed[pid] = true
	tr.lastActive[pid], _, _ = countTaskBuckets(sessionTasks)
}

// MarkManualClosed 记录用户在当前活跃波次中手动关闭了子智能体面板。
func (tr *AutoOpenTracker) MarkManualClosed(parentID string) {
	if pid := strings.TrimSpace(parentID); tr != nil && pid != "" {
		tr.manualClosed[pid] = true
	}
}

// IsManualClosed 报告目标父会话当前是否处于用户手动关闭保护态。
func (tr *AutoOpenTracker) IsManualClosed(parentID string) bool {
	return tr != nil && tr.manualClosed[strings.TrimSpace(parentID)]
}

// ForgetSession 清理已删除会话的状态记录。
func (tr *AutoOpenTracker) ForgetSession(parentID string) {
	if pid := strings.TrimSpace(parentID); tr != nil && pid != "" {
		delete(tr.observed, pid)
		delete(tr.lastActive, pid)
		delete(tr.manualClosed, pid)
	}
}

// Evaluate 根据整会话最新任务列表判定本次刷新是否应自动打开面板，返回应聚焦的首个活跃任务 ID。
func (tr *AutoOpenTracker) Evaluate(parentID string, sessionTasks []pluginapi.CollabTaskSnapshot) (bool, string) {
	pid := strings.TrimSpace(parentID)
	if tr == nil || pid == "" {
		return false, ""
	}
	cur, _, _ := countTaskBuckets(sessionTasks)
	if !tr.observed[pid] {
		tr.observed[pid], tr.lastActive[pid] = true, cur
		return false, ""
	}
	prev := tr.lastActive[pid]
	tr.lastActive[pid] = cur
	if cur == 0 {
		// 仅整会话全部任务都归零时才复位手动关闭保护，使未来新一波 0→>0 再次自动展板。
		delete(tr.manualClosed, pid)
		return false, ""
	}
	if prev == 0 && cur > 0 && !tr.manualClosed[pid] {
		for _, t := range sessionTasks {
			if t.State.IsActive() {
				return true, t.ID
			}
		}
	}
	return false, ""
}

// MatchesTaskCardTool 判断给定工具名是否应由子智能体任务卡接管渲染（含 plume.subagents/task、MCP 别名与原生 subagent/Agent）。
func MatchesTaskCardTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "task", "plume.subagents/task", "subagent", "Agent", "mcp__plume__task", "mcp__plume_direct__task", "mcp__plume-direct__task":
		return true
	default:
		return false
	}
}

// IsNativeSubagentTool 报告工具名是否为外部执行引擎原生子智能体工具。
func IsNativeSubagentTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "subagent", "Agent":
		return true
	default:
		return false
	}
}

// ExtractTaskIDFromResult 从无 Details 的 MCP 文本输出中提取 sa-* 任务标识。
func ExtractTaskIDFromResult(result string) string {
	return taskIDInTextPattern.FindString(strings.TrimSpace(result))
}

// ResolveEngineDisplay 通过注入的 deps.EngineMeta 解析外部引擎展示名称与图标名，未命中时执行通用可读化回退。
func ResolveEngineDisplay(deps Deps, provider string) EngineDisplay {
	raw := strings.TrimSpace(provider)
	if raw == "" {
		return EngineDisplay{}
	}
	if deps.EngineMeta != nil {
		if name, icon, ok := deps.EngineMeta(raw); ok {
			return EngineDisplay{
				Provider:    raw,
				DisplayName: cmp.Or(strings.TrimSpace(name), humanizeProviderSlug(raw)),
				Icon:        strings.TrimSpace(icon),
			}
		}
	}
	return EngineDisplay{Provider: raw, DisplayName: humanizeProviderSlug(raw)}
}

// IconForName 将通用图标名映射为对应矢量图标；未知或空值返回 nil。
func IconForName(name string) *ui.SVG {
	return iconByName[strings.ToLower(strings.TrimSpace(name))]
}

// ProviderIcon 按动态引擎元数据返回矢量图标，未配置或无法识别时回退 icons.ListTodo。
func ProviderIcon(deps Deps, provider string) *ui.SVG {
	if svg := IconForName(ResolveEngineDisplay(deps, provider).Icon); svg != nil {
		return svg
	}
	return icons.ListTodo
}

// ComposerPlaceholderForNative 返回外部引擎原生只读子智能体底部的提示文案。
func ComposerPlaceholderForNative(en bool, deps Deps, provider string) string {
	name := ResolveEngineDisplay(deps, provider).DisplayName
	if en {
		if name != "" {
			return fmt.Sprintf("Managed by %s — message the parent chat instead", name)
		}
		return "Managed by external engine — message the parent chat instead"
	}
	if name != "" {
		return fmt.Sprintf("由 %s 自主运行，请在主对话中沟通", name)
	}
	return "由外部引擎自主运行，请在主对话中沟通"
}

func humanizeProviderSlug(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, r := range trimmed {
		if unicode.IsUpper(r) || unicode.IsSpace(r) {
			return trimmed
		}
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool { return r == '-' || r == '_' || r == '/' })
	if len(parts) == 0 {
		return trimmed
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if runes := []rune(part); len(runes) > 0 {
			runes[0] = unicode.ToUpper(runes[0])
			out = append(out, string(runes))
		}
	}
	return strings.Join(out, " ")
}

// AssignRoleAvatars 为一组角色分配确定性形象映射表。
func AssignRoleAvatars(roles []RoleAvatarSpec) map[string]display.Avatar {
	seeds := make([]display.AvatarSeed, 0, len(roles))
	for _, r := range roles {
		seeds = append(seeds, display.AvatarSeed{Name: r.Name, Avatar: r.Avatar})
	}
	return display.AssignAvatars(seeds, nil)
}

// TaskAvatarFor 计算单条任务的子智能体形象：多路同角色任务保留家族形状并按出现次序错开配色，首任务不跳变。
func TaskAvatarFor(
	tasks []pluginapi.CollabTaskSnapshot, taskID, agent string, avatars map[string]display.Avatar,
) display.Avatar {
	roleName := normalizeAgentName(agent)
	base, ok := avatars[roleName]
	if !ok {
		base = display.HashedAvatar(roleName, nil)
	}
	slot := 0
	if tid := strings.TrimSpace(taskID); tid != "" && len(tasks) > 0 {
		for _, t := range tasks {
			if normalizeAgentName(t.Agent) != roleName {
				continue
			}
			if t.ID == tid {
				break
			}
			slot++
		}
	}
	return display.DistinctAvatarVariant(base, slot)
}

// AvatarMoodForTask 将任务生命周期与等待审批标志映射为头像表情。
func AvatarMoodForTask(state pluginapi.CollabTaskState, waiting bool) display.AvatarMood {
	if waiting {
		return display.AvatarMoodWaiting
	}
	switch state {
	case pluginapi.CollabTaskStateQueued:
		return display.AvatarMoodWaiting
	case pluginapi.CollabTaskStateRunning:
		return display.AvatarMoodWorking
	case pluginapi.CollabTaskStateDone:
		return display.AvatarMoodDone
	case pluginapi.CollabTaskStateFailed:
		return display.AvatarMoodFailed
	case pluginapi.CollabTaskStateStopped:
		return display.AvatarMoodStopped
	default:
		return display.AvatarMoodIdle
	}
}

// MascotStateForTask 将任务状态、提示状态与实时活动映射为 6+1 态 AI Mascot 表情。
func MascotStateForTask(
	state pluginapi.CollabTaskState, mascotHint string, waiting bool, liveActivity string,
) mascot.State {
	if waiting {
		return mascot.StateListening
	}
	switch state {
	case pluginapi.CollabTaskStateRunning:
		if strings.TrimSpace(liveActivity) != "" || strings.EqualFold(strings.TrimSpace(mascotHint), string(mascot.StateWriting)) {
			return mascot.StateWriting
		}
		return mascot.StateThinking
	case pluginapi.CollabTaskStateDone:
		return mascot.StateDone
	case pluginapi.CollabTaskStateFailed:
		return mascot.StateError
	case pluginapi.CollabTaskStateStopped:
		return mascot.StateStopped
	}
	if mapped, ok := mascotHintMap[strings.ToLower(strings.TrimSpace(mascotHint))]; ok {
		return mapped
	}
	return mascot.StateIdle
}

func normalizeAgentName(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		return "general"
	}
	return strings.ToLower(trimmed)
}

func extractPanelTasks(view pluginapi.ChildSessionViewState, tasks []pluginapi.CollabTaskSnapshot) []pluginapi.CollabTaskSnapshot {
	if len(tasks) > 0 {
		return tasks
	}
	if len(view.Tabs) > 0 {
		out := make([]pluginapi.CollabTaskSnapshot, 0, len(view.Tabs))
		for idx, tab := range view.Tabs {
			origin, prov := pluginapi.CollabTaskOriginLocal, ""
			if strings.TrimSpace(tab.SessionID) == "" {
				origin = pluginapi.CollabTaskOriginProviderNative
			}
			if tab.ID == view.ActiveTabID || tab.TaskID == view.TaskID {
				prov = view.Provider
				if view.Origin != "" {
					origin = view.Origin
				}
			}
			out = append(out, pluginapi.CollabTaskSnapshot{
				ID: firstNonEmpty(tab.TaskID, tab.ID), ParentSessionID: view.ParentSessionID,
				ChildSessionID: strings.TrimSpace(tab.SessionID), Origin: origin,
				Agent: normalizeAgentName(tab.Subtitle), Description: tab.Title, State: tab.State,
				Provider: prov, CreatedAt: int64(idx + 1),
			})
		}
		return out
	}
	if strings.TrimSpace(view.TaskID) != "" || strings.TrimSpace(view.SessionID) != "" {
		return []pluginapi.CollabTaskSnapshot{{
			ID: firstNonEmpty(view.TaskID, view.SessionID), ParentSessionID: view.ParentSessionID,
			ChildSessionID: strings.TrimSpace(view.SessionID), Origin: view.Origin,
			Agent: normalizeAgentName(view.Subtitle), Description: view.Title,
			State: view.State, Provider: view.Provider,
		}}
	}
	return nil
}

func headerMetaText(snap pluginapi.CollabTaskSnapshot, now time.Time) string {
	var parts []string
	startMs := snap.StartedAt
	if startMs <= 0 {
		startMs = snap.CreatedAt
	}
	if snap.State != pluginapi.CollabTaskStateQueued && startMs > 0 {
		end := now
		if !snap.State.IsActive() && snap.FinishedAt >= startMs {
			end = time.UnixMilli(snap.FinishedAt)
		}
		if dur := FormatElapsed(end.Sub(time.UnixMilli(startMs))); dur != "" {
			zhPfx := "运行了 "
			if snap.State.IsActive() {
				zhPfx = "已运行 "
			}
			parts = append(parts, localeText(zhPfx+dur, dur))
		}
	}
	if snap.State != pluginapi.CollabTaskStateQueued {
		enCalls := fmt.Sprintf("%d calls", snap.ToolCallCount)
		if snap.ToolCallCount == 1 {
			enCalls = "1 call"
		}
		parts = append(parts, localeText(fmt.Sprintf("%d 次调用", snap.ToolCallCount), enCalls))
	}
	return strings.Join(parts, " · ")
}
