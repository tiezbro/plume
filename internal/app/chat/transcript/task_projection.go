// task_projection.go 定义对话流消费的窄只读任务投影接口、三层确定性轮次归属与分组缓存，
// 核心入口为 TaskProjectionProvider、GroupTaskCapsulesByRound 与 TaskCapsuleGroupCache。
package transcript

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/ui/atoms/display"
)

// TaskCapsuleOriginProviderNative 标识由外部执行引擎原生托管、ChildSessionID 可为空的只读观测任务来源。
const TaskCapsuleOriginProviderNative = "provider_native"

// TaskCapsuleState 表示单个子任务在状态胶囊中的五态生命周期。
type TaskCapsuleState string

const (
	TaskCapsuleQueued  TaskCapsuleState = "queued"
	TaskCapsuleRunning TaskCapsuleState = "running"
	TaskCapsuleDone    TaskCapsuleState = "done"
	TaskCapsuleFailed  TaskCapsuleState = "failed"
	TaskCapsuleStopped TaskCapsuleState = "stopped"
)

// IsActive 报告任务是否仍处于运行中或排队状态。
func (s TaskCapsuleState) IsActive() bool {
	return s == TaskCapsuleQueued || s == TaskCapsuleRunning
}

// IsTerminal 报告任务是否已进入终态（已完成、失败或已停止）。
func (s TaskCapsuleState) IsTerminal() bool {
	return s == TaskCapsuleDone || s == TaskCapsuleFailed || s == TaskCapsuleStopped
}

// TaskCapsuleItem 描述对话流状态胶囊消费的单条窄只读任务快照，
// 统一覆盖本地子会话任务与 ChildSessionID 为空的 provider_native 外部引擎任务。
// 全部字段均可直接值比较，以便按回合执行零重建的切片等值拦截。
type TaskCapsuleItem struct {
	ID              string           // 任务唯一主键（点击定位与停止回调标识）
	ParentID        string           // 所属父会话 ID
	ChildSessionID  string           // 本地子会话 ID；provider_native 外部引擎任务可为空
	ToolCallID      string           // 触发该任务的父工具调用 ID（回合归属第一优先级）
	Origin          string           // 任务来源（空串为本地托管，"provider_native" 为外部引擎原生）
	Provider        string           // 可选外部执行引擎标识
	Agent           string           // 智能体角色名（用于头像派生与角色标注）
	Description     string           // 任务简短标题
	State           TaskCapsuleState // 任务生命周期五态
	Error           string           // 失败原因摘要（仅 failed 时有效）
	CurrentActivity string           // 实时活动短语
	ToolCallCount   int              // 已观测工具调用次数
	WaitingApproval bool             // 是否等待人工审批
	Reconnecting    bool             // 是否处于重连态
	CanStop         bool             // 是否显式允许在胶囊中停止
	Avatar          display.Avatar   // 可选显式头像（零值时按 Agent/ID 稳定哈希派生）
	CreatedAt       int64            // 创建时间戳（毫秒，回合时间窗归属主依据）
	StartedAt       int64            // 启动时间戳（毫秒，回退时间窗与耗时起点）
	UpdatedAt       int64            // 最近更新时间戳（毫秒）
	FinishedAt      int64            // 结束时间戳（毫秒，终态耗时终点）
}

// IsProviderNative 报告任务是否由外部执行引擎原生运行（通常无本地可写 ChildSessionID）。
func (t TaskCapsuleItem) IsProviderNative() bool {
	return strings.EqualFold(strings.TrimSpace(t.Origin), TaskCapsuleOriginProviderNative)
}

// TaskProjectionProvider 定义对话流对任务状态胶囊数据源的窄只读投影契约。
// 实现方须保证并发安全；Subscribe 返回取消订阅函数，回调可能在后台线程触发。
type TaskProjectionProvider interface {
	Version(parentID string) uint64
	ListTasks(parentID string) []TaskCapsuleItem
	Subscribe(fn func(parentID string)) func()
}

// TaskRoundWindow 描述单个对话回合的索引、工具调用集合与毫秒时间窗（直接复用 TranscriptRoundRef 避免零值拷贝）。
type TaskRoundWindow = stateplugins.TranscriptRoundRef

// TaskCapsuleRoundGroup 表示归属于某个对话回合的一组有序任务快照（RoundIdx < 0 表示未分组尾区）。
type TaskCapsuleRoundGroup struct {
	RoundIdx int
	GroupKey string
	Tasks    []TaskCapsuleItem
	TaskIDs  []string
}

// GroupTaskCapsulesByRound 按确定性三层规则将父会话下全部子任务归属到对应对话回合：
//  1. 优先按 ToolCallID 精准命中对应回合（覆盖本地子会话与无 ChildSessionID 的 provider_native 任务）；
//  2. 未命中 ToolCallID 时，按 CreatedAt（回退 StartedAt）落入的回合时间窗归属；
//  3. 仍无法匹配的孤立任务：活跃任务归尾轮，终态历史任务归首轮（绝不跨轮漂移到新回合下方）。
func GroupTaskCapsulesByRound(tasks []TaskCapsuleItem, rounds []TaskRoundWindow) []TaskCapsuleRoundGroup {
	if len(tasks) == 0 {
		return nil
	}
	if len(rounds) == 0 {
		ordered := orderTaskCapsules(tasks)
		return []TaskCapsuleRoundGroup{{
			RoundIdx: -1,
			Tasks:    ordered,
			TaskIDs:  extractTaskCapsuleIDs(ordered),
		}}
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

	firstRoundIdx := rounds[0].RoundIdx
	lastRoundIdx := rounds[len(rounds)-1].RoundIdx
	byRound := make(map[int][]TaskCapsuleItem, len(rounds))

	for _, t := range tasks {
		roundIdx, matched := matchTaskCapsuleRound(t, rounds, callToRound, hasTiming)
		if !matched {
			if t.State.IsActive() {
				roundIdx = lastRoundIdx
			} else {
				roundIdx = firstRoundIdx
			}
		}
		byRound[roundIdx] = append(byRound[roundIdx], t)
	}

	roundOrder := make([]int, 0, len(byRound))
	for rIdx := range byRound {
		roundOrder = append(roundOrder, rIdx)
	}
	slices.Sort(roundOrder)

	out := make([]TaskCapsuleRoundGroup, 0, len(roundOrder))
	for _, rIdx := range roundOrder {
		bucket := byRound[rIdx]
		if len(bucket) == 0 {
			continue
		}
		ordered := orderTaskCapsules(bucket)
		out = append(out, TaskCapsuleRoundGroup{
			RoundIdx: rIdx,
			GroupKey: fmt.Sprintf("r%d", rIdx),
			Tasks:    ordered,
			TaskIDs:  extractTaskCapsuleIDs(ordered),
		})
	}
	return out
}

func matchTaskCapsuleRound(t TaskCapsuleItem, rounds []TaskRoundWindow, callToRound map[string]int, hasTiming bool) (int, bool) {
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
		if r.StartMs <= 0 {
			continue
		}
		if ts >= r.StartMs && (r.EndMs <= 0 || ts < r.EndMs) {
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

func orderTaskCapsules(tasks []TaskCapsuleItem) []TaskCapsuleItem {
	out := append([]TaskCapsuleItem(nil), tasks...)
	sort.SliceStable(out, func(i, j int) bool {
		if ai, aj := out[i].State.IsActive(), out[j].State.IsActive(); ai != aj {
			return ai
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func extractTaskCapsuleIDs(tasks []TaskCapsuleItem) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}

func taskCapsuleSliceEqual(a, b []TaskCapsuleItem) bool {
	return slices.Equal(a, b)
}

// TaskCapsuleGroupCache 按 sessionID + Version + 回合指纹缓存任务分组结果（主线程 UI 独占，零锁），
// 确保滚动帧与无关域刷新期间零重复扫描 1,000+ 历史子任务。
type TaskCapsuleGroupCache struct {
	valid        bool
	sessionID    string
	version      uint64
	roundFP      uint64
	groups       []TaskCapsuleRoundGroup
	spliceGroups []stateplugins.TranscriptStatusGroup
}

// Reset 清空当前缓存状态。
func (c *TaskCapsuleGroupCache) Reset() {
	if c == nil {
		return
	}
	*c = TaskCapsuleGroupCache{}
}

// Resolve 返回指定父会话在当前消息回合下的分组缓存；当 sessionID、Version 与回合指纹均未变化时直接命中缓存。
func (c *TaskCapsuleGroupCache) Resolve(
	prov TaskProjectionProvider,
	sessionID string,
	messages []*state.ChatMessage,
) ([]TaskCapsuleRoundGroup, []stateplugins.TranscriptStatusGroup) {
	sid := strings.TrimSpace(sessionID)
	if prov == nil || sid == "" {
		return nil, nil
	}
	ver := prov.Version(sid)
	fp := taskRoundsFingerprint(messages)
	if c != nil && c.valid && c.sessionID == sid && c.version == ver && c.roundFP == fp {
		return c.groups, c.spliceGroups
	}

	tasks := prov.ListTasks(sid)
	var groups []TaskCapsuleRoundGroup
	var spliceGroups []stateplugins.TranscriptStatusGroup
	if len(tasks) > 0 {
		refs := cards.CollectTranscriptRoundRefs(messages)
		groups = GroupTaskCapsulesByRound(tasks, refs)
		if len(groups) > 0 {
			spliceGroups = make([]stateplugins.TranscriptStatusGroup, len(groups))
			for i, g := range groups {
				spliceGroups[i] = stateplugins.TranscriptStatusGroup{
					RoundIdx: g.RoundIdx,
					GroupKey: g.GroupKey,
					TaskIDs:  g.TaskIDs,
				}
			}
		}
	}

	if c != nil {
		c.valid = true
		c.sessionID = sid
		c.version = ver
		c.roundFP = fp
		c.groups = groups
		c.spliceGroups = spliceGroups
	}
	return groups, spliceGroups
}

// taskRoundsFingerprint 以零分配 FNV-64a 计算消息流回合切分、时间锚点与工具调用 ID 指纹，
// 仅在新增回合、回合时间戳就绪或工具调用 ID 变化时失效分组缓存。
func taskRoundsFingerprint(messages []*state.ChatMessage) uint64 {
	h := uint64(14695981039346656037)
	h = kit.FnvMixUint64(h, uint64(len(messages)))
	for _, m := range messages {
		if m == nil {
			h = kit.FnvMixUint64(h, 0)
			continue
		}
		h = kit.FnvMixBool(h, isRegularUserMsg(m))
		h = kit.FnvMixUint64(h, uint64(msgRoundStartMs(m)))
		h = kit.FnvMixUint64(h, uint64(len(m.ToolCalls)))
		for _, tc := range m.ToolCalls {
			if tc == nil {
				continue
			}
			if cid := strings.TrimSpace(tc.Id); cid != "" {
				h = kit.FnvMixString(h, cid)
			}
		}
	}
	return h
}

func msgRoundStartMs(m *state.ChatMessage) int64 {
	if !m.CreatedAt.IsZero() {
		return m.CreatedAt.UnixMilli()
	}
	if !m.StartedAt.IsZero() {
		return m.StartedAt.UnixMilli()
	}
	for _, tc := range m.ToolCalls {
		if tc != nil && !tc.StartedAt.IsZero() {
			return tc.StartedAt.UnixMilli()
		}
	}
	return 0
}

func taskStatusRowKey(sessionKey string, roundIdx int, groupKey string) string {
	if roundIdx < 0 {
		if groupKey != "" {
			return "agent-status-" + sessionKey + "-" + groupKey
		}
		return "agent-status-" + sessionKey
	}
	return "agent-status-" + sessionKey + "-" + groupKey
}

func mapTaskGroupsByRowKey(
	sessionKey string,
	groups []TaskCapsuleRoundGroup,
	spliced map[string][]string,
) map[string][]TaskCapsuleItem {
	if len(groups) == 0 || len(spliced) == 0 {
		return nil
	}
	out := make(map[string][]TaskCapsuleItem, len(spliced))
	for _, g := range groups {
		rowKey := taskStatusRowKey(sessionKey, g.RoundIdx, g.GroupKey)
		if _, present := spliced[rowKey]; present {
			out[rowKey] = g.Tasks
		}
	}
	return out
}

func formatTaskCapsuleElapsed(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < time.Second:
		return "<1s"
	}
	totalSec := int(d.Seconds())
	if totalSec < 60 {
		return fmt.Sprintf("%ds", totalSec)
	}
	mins, secs := totalSec/60, totalSec%60
	if mins < 60 && secs == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	if mins < 60 {
		return fmt.Sprintf("%dm %02ds", mins, secs)
	}
	return fmt.Sprintf("%dh %02dm", mins/60, mins%60)
}

func computeTaskCapsuleElapsed(t TaskCapsuleItem, now time.Time) time.Duration {
	startMs := t.StartedAt
	if startMs <= 0 {
		startMs = t.CreatedAt
	}
	if startMs <= 0 {
		return 0
	}
	endMs := now.UnixMilli()
	if t.State.IsTerminal() && t.FinishedAt > 0 {
		endMs = t.FinishedAt
	} else if t.State.IsTerminal() && t.UpdatedAt > startMs {
		endMs = t.UpdatedAt
	}
	if endMs <= startMs {
		return 0
	}
	return time.Duration(endMs-startMs) * time.Millisecond
}

// computeTaskGroupStats 按单个回合的任务子集独立计算汇总耗时与进度比例，绝不跨轮混算。
func computeTaskGroupStats(
	tasks []TaskCapsuleItem,
	running, queued, done, failed, stopped int,
	now time.Time,
) (elapsed string, prog float32) {
	if len(tasks) == 0 {
		return "", 0
	}
	var minStartMs, maxEndMs int64
	for _, t := range tasks {
		startMs := t.StartedAt
		if startMs <= 0 {
			startMs = t.CreatedAt
		}
		if startMs > 0 && (minStartMs == 0 || startMs < minStartMs) {
			minStartMs = startMs
		}
		endCandidate := t.FinishedAt
		if endCandidate <= 0 && t.State.IsTerminal() && t.UpdatedAt > startMs {
			endCandidate = t.UpdatedAt
		}
		if endCandidate > maxEndMs {
			maxEndMs = endCandidate
		}
	}
	if minStartMs > 0 {
		end := now
		if running == 0 && maxEndMs >= minStartMs {
			end = time.UnixMilli(maxEndMs)
		}
		if running > 0 || maxEndMs >= minStartMs {
			elapsed = formatTaskCapsuleElapsed(end.Sub(time.UnixMilli(minStartMs)))
		}
	}
	total := len(tasks)
	prog = float32(done+stopped) / float32(total)
	if running > 0 && prog < 0.94 {
		prog = min(float32(0.94), prog+0.35*float32(running)/float32(total))
	} else if running == 0 && queued == 0 && failed == 0 && done > 0 {
		prog = 1
	}
	return elapsed, prog
}
