// todo_timeline.go 提供待办时间线纯 Go 原语：FNV-64a 并发工具状态签名哈希器、多步工具区间追踪器、
// todo_write / submit_plan JSON 解码与子活动动词前缀去重判断。
package workflow

import (
	"encoding/binary"
	"encoding/json"
	"hash"
	"hash/fnv"
	"math"
	"strings"
	"time"

	"plume/internal/core/agent/workflow"
)

// RoundTodoDurationSec 将步骤或工具耗时按四舍五入转为秒数；达到 300ms 时至少计为 1s，避免短步骤归零或被截断。
func RoundTodoDurationSec(d time.Duration) int {
	if d < 300*time.Millisecond {
		return 0
	}
	return max(1, int(math.Round(d.Seconds())))
}

// FirstNonZeroTime 返回参数序列中首个非零时间戳，全为零时返回零值。
func FirstNonZeroTime(ts ...time.Time) time.Time {
	for _, t := range ts {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

// TodoDurationEvent 描述消息流中一次成功的 submit_plan 或 todo_write 时间点，供多处复用同一套步骤耗时推导规则。
type TodoDurationEvent struct {
	IsSubmitPlan bool
	Timestamp    time.Time
	Goal         string
	Items        []workflow.TodoItem
	NewUserTurn  bool
}

// ComputeTodoStepDurations 从按时间排序的计划事件流推导每个最终步骤的耗时秒数；
// 若某步直接从 pending 跳至 completed 未经历 in_progress，则回退使用上一步完成时间或上一计划事件时间估算。
func ComputeTodoStepDurations(events []TodoDurationEvent) map[string]int {
	var (
		latestItems   []workflow.TodoItem
		todoGoal      string
		prevEventTime time.Time
		prevDoneTime  time.Time
	)
	startAt, doneAt := map[string]time.Time{}, map[string]time.Time{}
	reset := func() {
		startAt, doneAt = map[string]time.Time{}, map[string]time.Time{}
		todoGoal = ""
		prevEventTime, prevDoneTime = time.Time{}, time.Time{}
	}
	for _, ev := range events {
		if ev.IsSubmitPlan {
			if ev.NewUserTurn || len(latestItems) > 0 {
				reset()
				latestItems = nil
			}
			if !ev.Timestamp.IsZero() {
				prevEventTime = ev.Timestamp
			}
			continue
		}
		if ev.Items == nil {
			continue
		}
		if ShouldResetTodoCycle(latestItems, ev.Items, todoGoal, ev.Goal, ev.NewUserTurn) {
			reset()
		}
		if g := strings.TrimSpace(ev.Goal); g != "" {
			todoGoal = g
		}
		ts := ev.Timestamp
		completedAny := false
		for _, it := range ev.Items {
			switch it.Status {
			case workflow.TodoInProgress:
				if startAt[it.ID].IsZero() && !ts.IsZero() {
					startAt[it.ID] = ts
				}
			case workflow.TodoCompleted:
				if doneAt[it.ID].IsZero() && !ts.IsZero() {
					if startAt[it.ID].IsZero() {
						if fb := FirstNonZeroTime(prevDoneTime, prevEventTime); !fb.IsZero() && ts.After(fb) {
							startAt[it.ID] = fb
						}
					}
					doneAt[it.ID] = ts
					completedAny = true
				}
			}
		}
		if !ts.IsZero() {
			prevEventTime = ts
			if completedAny {
				prevDoneTime = ts
			}
		}
		latestItems = ev.Items
	}
	if len(latestItems) == 0 {
		return nil
	}
	out := make(map[string]int, len(latestItems))
	for _, it := range latestItems {
		if it.DurationSec > 0 {
			out[it.ID] = it.DurationSec
			continue
		}
		if t0, t1 := startAt[it.ID], doneAt[it.ID]; !t0.IsZero() && !t1.IsZero() && t1.After(t0) {
			out[it.ID] = RoundTodoDurationSec(t1.Sub(t0))
		}
	}
	return out
}

// TodoToolPos 表示某次工具调用在消息流中的位置索引。
type TodoToolPos struct {
	Msg  int
	Call int
}

// TodoToolSpan 表示某个步骤从进入 in_progress 到切出/完结之间涵盖的工具调用区间。
type TodoToolSpan struct {
	Start TodoToolPos // 不含 Start 本身（从触发该步的 todo_write 之后开始）
	End   TodoToolPos // 不含 End 本身（到切出该步的 todo_write 之前结束；Msg < 0 表示延续至末尾）
}

// StepSpanTracker 追踪每个步骤 ID 历次进入 in_progress 的全部工具区间，支持历史轨迹完整留存。
type StepSpanTracker struct {
	ActiveID string
	Spans    map[string][]TodoToolSpan
}

// NewStepSpanTracker 初始化步骤区间追踪器。
func NewStepSpanTracker() *StepSpanTracker {
	return &StepSpanTracker{Spans: map[string][]TodoToolSpan{}}
}

// Advance 根据本轮 todo_write 的唯一活跃步骤 ID 更新区间开闭状态。
func (t *StepSpanTracker) Advance(roundActive string, pos TodoToolPos) {
	if roundActive == t.ActiveID {
		return
	}
	if t.ActiveID != "" {
		spans := t.Spans[t.ActiveID]
		if n := len(spans); n > 0 && spans[n-1].End.Msg < 0 {
			spans[n-1].End = pos
			t.Spans[t.ActiveID] = spans
		}
	}
	if roundActive != "" {
		t.Spans[roundActive] = append(t.Spans[roundActive], TodoToolSpan{Start: pos, End: TodoToolPos{Msg: -1, Call: -1}})
	}
	t.ActiveID = roundActive
}

// TodoSigHasher 封装零额外分配的 FNV-64a 哈希写入，用于对并发工具状态变动生成抗碰撞签名。
type TodoSigHasher struct {
	h   hash.Hash64
	buf [8]byte
}

func NewTodoSigHasher() *TodoSigHasher { return &TodoSigHasher{h: fnv.New64a()} }
func (w *TodoSigHasher) WriteInt(v int64) {
	binary.LittleEndian.PutUint64(w.buf[:], uint64(v))
	_, _ = w.h.Write(w.buf[:])
}
func (w *TodoSigHasher) WriteStr(v string) {
	w.WriteInt(int64(len(v)))
	if len(v) > 0 {
		_, _ = w.h.Write([]byte(v))
	}
}
func (w *TodoSigHasher) WriteBytes(b []byte) {
	w.WriteInt(int64(len(b)))
	if len(b) > 0 {
		_, _ = w.h.Write(b)
	}
}
func (w *TodoSigHasher) Sum64() uint64 { return w.h.Sum64() }

// DecodeTodoDetails 优先从 tool_result.details 解码完整 TodoDetails（含 Goal/Phase/Todos），缺失时回退解码 input。
func DecodeTodoDetails(details, input json.RawMessage) (workflow.TodoDetails, bool) {
	if len(details) > 0 {
		var det workflow.TodoDetails
		if json.Unmarshal(details, &det) == nil && det.Todos != nil {
			return det, true
		}
	}
	if len(input) > 0 {
		var in workflow.TodoWriteInput
		if json.Unmarshal(input, &in) == nil && in.Todos != nil {
			return workflow.TodoDetails{PlanID: in.PlanID, Goal: in.Goal, Phase: in.Phase, Todos: in.Todos}, true
		}
	}
	return workflow.TodoDetails{}, false
}

// DecodeTodoItems 优先从 tool_result.details 解码待办清单，缺失时回退解码 tool_use.input。
func DecodeTodoItems(details, input json.RawMessage) []workflow.TodoItem {
	if det, ok := DecodeTodoDetails(details, input); ok {
		return det.Todos
	}
	return nil
}

// ResolveActivePlanSnapshot 以纯只读方式解析当前会话的统一计划视图（绝不在渲染/Memo 内修改 Signal）：
// 优先返回 UnifiedPlanManager 托管的实例，缺失时回退解析挂起的 PlanPayload 草案。
func ResolveActivePlanSnapshot(plans *UnifiedPlanManager, sid string, pendingPayload *PlanPayload) (*workflow.UnifiedPlan, *SessionPlanState) {
	if plans != nil && sid != "" {
		if st := plans.Get(sid); st != nil && st.Plan != nil {
			return st.Plan, st
		}
	}
	if pendingPayload != nil {
		if draft := pendingPayload.ToUnifiedPlan(sid); draft != nil {
			draft.Phase = workflow.PhaseDraft
			return draft, nil
		}
	}
	return nil, nil
}

// DecodeApprovedPlanTitle 从已批准的 submit_plan 详情中提取计划标题（优先 Title，其次首级 Markdown 标题）。
func DecodeApprovedPlanTitle(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var det workflow.PlanDetails
	if json.Unmarshal(raw, &det) != nil || det.Status != "approved" {
		return ""
	}
	if t := strings.TrimSpace(det.Title); t != "" {
		return t
	}
	for _, line := range strings.Split(det.Plan, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "#") {
			if heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#")); heading != "" {
				return heading
			}
		}
	}
	return ""
}

// HasSubstepVerbPrefix 判断目标短语是否已带该门类的语义动词前缀，避免本地化拼接成「运行 运行单测」等重复句式。
func HasSubstepVerbPrefix(kind, target string) bool {
	var prefixes []string
	switch kind {
	case "agent":
		prefixes = []string{"派发", "Delegated ", "Delegate "}
	case "test":
		prefixes = []string{"运行", "测试", "执行", "Ran ", "Run ", "Tested ", "Test "}
	case "web":
		prefixes = []string{"浏览", "打开", "抓取", "Browsed ", "Fetched "}
	case "run":
		prefixes = []string{"运行", "执行", "Ran ", "Run "}
	default:
		return false
	}
	for _, p := range prefixes {
		if strings.HasPrefix(target, p) {
			return true
		}
	}
	return false
}

// ProjectedPlanStatus 表示投影后的计划卡片阶段枚举，与 L2 agentplan.PlanStatus 一一对应。
type ProjectedPlanStatus uint8

const (
	ProjectedPlanIdle ProjectedPlanStatus = iota
	ProjectedPlanRunning
	ProjectedPlanPaused
	ProjectedPlanFailed
	ProjectedPlanCompleted
	ProjectedPlanDraft
)

// ProjectedStepState 表示投影后的单步状态枚举，与 L2 agentplan.StepState 一一对应。
type ProjectedStepState uint8

const (
	ProjectedStepPending ProjectedStepState = iota
	ProjectedStepActive
	ProjectedStepPaused
	ProjectedStepDone
	ProjectedStepFailed
	ProjectedStepSkipped
)

// ProjectedStep 是供 UI 卡片直接映射的纯 Go 步骤投影。
type ProjectedStep struct {
	ID, Title, ActiveTitle, Note, Error string
	State                               ProjectedStepState
	DurationSec                         int
	AddedByAgent, Suggested             bool
	HasDetail, CanAct                   bool
	TraceSubs                           []TodoSubstepMeta
	RawSubs                             []string
}

// ProjectedPlan 是供 UI 卡片直接映射的纯 Go 全生命周期计划投影。
type ProjectedPlan struct {
	Goal, ModelName, SelectedStepID string
	Status                          ProjectedPlanStatus
	Steps                           []ProjectedStep
	TotalDoneSec, ActiveStepNum     int
	HasHeadAction, Reviewing        bool
}

// ProjectUnifiedPlan 将 UnifiedPlan 与时间线追踪态合并为与 UI 框架解耦的纯 Go 展示投影。
func ProjectUnifiedPlan(up *workflow.UnifiedPlan, planSt *SessionPlanState, tl TodoTimelineSnap, fallbackModel string, running, paused, failed, canActGlobal bool) ProjectedPlan {
	if up == nil {
		return ProjectedPlan{}
	}
	selectedID := ""
	if planSt != nil {
		selectedID = planSt.SelectedStepID
	}
	modelName := strings.TrimSpace(up.ModelName)
	if modelName == "" {
		modelName = tl.ModelName
	}
	if modelName == "" {
		modelName = fallbackModel
	}
	goal := up.DisplayGoal()
	if goal == "" {
		goal = tl.PlanTitle
	}
	if up.Phase == workflow.PhaseDraft || up.Phase == workflow.PhaseReviewing {
		steps := make([]ProjectedStep, 0, len(up.Steps))
		for _, sp := range up.Steps {
			steps = append(steps, ProjectedStep{
				ID: sp.ID, Title: sp.Title, State: ProjectedStepPending, Suggested: sp.Suggested, Note: sp.Note,
				HasDetail: sp.DetailMarkdown != "" || len(sp.Files) > 0 || len(sp.Comments) > 0,
			})
		}
		return ProjectedPlan{Goal: goal, ModelName: modelName, SelectedStepID: selectedID, Status: ProjectedPlanDraft, Steps: steps, Reviewing: up.Phase == workflow.PhaseReviewing}
	}
	steps := make([]ProjectedStep, 0, len(up.Steps))
	hasActive := false
	hasFailed := false
	activeStepNum := 0
	allSettled := len(up.Steps) > 0
	totalDoneSec := tl.TotalDoneSec
	for i, sp := range up.Steps {
		meta := tl.StepMeta[sp.ID]
		stepState := projectUnifiedStepState(sp.State, up.Phase, running, paused, failed)
		switch sp.State {
		case workflow.TodoInProgress:
			allSettled, hasActive = false, true
			if activeStepNum == 0 {
				activeStepNum = i + 1
			}
		case workflow.TodoPending:
			allSettled = false
		case workflow.TodoFailed:
			allSettled, hasFailed = false, true
			if activeStepNum == 0 {
				activeStepNum = i + 1
			}
		}
		durSec := sp.DurationSec
		if durSec <= 0 {
			durSec = meta.DurationSec
		}
		if sp.State == workflow.TodoCompleted && durSec > 0 && tl.TotalDoneSec == 0 {
			totalDoneSec += durSec
		}
		errTxt := ""
		if stepState == ProjectedStepFailed {
			if errTxt = strings.TrimSpace(sp.Error); errTxt == "" {
				errTxt = meta.Error
			}
		}
		note := strings.TrimSpace(sp.Note)
		if note == "" {
			note = meta.Note
		}
		steps = append(steps, ProjectedStep{
			ID: sp.ID, Title: sp.Title, ActiveTitle: sp.ActiveForm, State: stepState, DurationSec: durSec,
			AddedByAgent: sp.AddedByAgent || meta.AddedByAgent, Suggested: sp.Suggested, Note: note, Error: errTxt,
			TraceSubs: meta.Substeps, RawSubs: sp.Substeps,
			HasDetail: sp.DetailMarkdown != "" || len(sp.Files) > 0 || len(sp.Comments) > 0 || len(meta.Substeps) > 0 || len(sp.Substeps) > 0 || errTxt != "",
			CanAct:    (sp.State == workflow.TodoInProgress || sp.State == workflow.TodoFailed) && canActGlobal,
		})
	}
	status := ProjectedPlanIdle
	switch {
	case up.Phase == workflow.PhaseDone || allSettled:
		status = ProjectedPlanCompleted
	case hasFailed || (hasActive && failed):
		status = ProjectedPlanFailed
	case up.Phase == workflow.PhasePaused || (hasActive && paused):
		status = ProjectedPlanPaused
	case up.Phase == workflow.PhaseRunning && (hasActive || running), hasActive && running:
		status = ProjectedPlanRunning
	}
	return ProjectedPlan{
		Goal: goal, ModelName: modelName, SelectedStepID: selectedID, Status: status, Steps: steps,
		TotalDoneSec: totalDoneSec, ActiveStepNum: activeStepNum, HasHeadAction: hasActive && canActGlobal,
	}
}

// ProjectLegacyTodos 将未接入 UnifiedPlanManager 的历史 todo_write 会话投影为统一结构。
func ProjectLegacyTodos(tl TodoTimelineSnap, running, paused, failed, canActGlobal bool) ProjectedPlan {
	steps := make([]ProjectedStep, 0, len(tl.Items))
	hasActive, hasFailed, activeStepNum, allSettled := false, false, 0, len(tl.Items) > 0
	for i, it := range tl.Items {
		meta, stepState := tl.StepMeta[it.ID], projectTodoItemState(it.Status, running, failed)
		switch it.Status {
		case workflow.TodoInProgress:
			allSettled, hasActive = false, true
			if activeStepNum == 0 {
				activeStepNum = i + 1
			}
		case workflow.TodoFailed:
			allSettled, hasFailed = false, true
			if activeStepNum == 0 {
				activeStepNum = i + 1
			}
		case workflow.TodoPending:
			allSettled = false
		}
		errTxt := ""
		if stepState == ProjectedStepFailed {
			errTxt = meta.Error
		}
		steps = append(steps, ProjectedStep{
			ID: it.ID, Title: it.Content, ActiveTitle: it.ActiveForm, State: stepState, DurationSec: meta.DurationSec,
			AddedByAgent: meta.AddedByAgent, Note: meta.Note, Error: errTxt, TraceSubs: meta.Substeps,
			HasDetail: len(meta.Substeps) > 0 || errTxt != "", CanAct: (it.Status == workflow.TodoInProgress || it.Status == workflow.TodoFailed) && canActGlobal,
		})
	}
	status := ProjectedPlanIdle
	switch {
	case allSettled:
		status = ProjectedPlanCompleted
	case hasFailed || (hasActive && failed):
		status = ProjectedPlanFailed
	case hasActive && running:
		status = ProjectedPlanRunning
	case hasActive && paused:
		status = ProjectedPlanPaused
	}
	return ProjectedPlan{
		Goal:          tl.PlanTitle,
		ModelName:     tl.ModelName,
		Status:        status,
		Steps:         steps,
		TotalDoneSec:  tl.TotalDoneSec,
		ActiveStepNum: activeStepNum,
		HasHeadAction: hasActive && canActGlobal,
	}
}

func projectUnifiedStepState(status workflow.TodoStatus, phase workflow.PlanPhase, running, paused, failed bool) ProjectedStepState {
	if status == workflow.TodoInProgress {
		switch {
		case failed:
			return ProjectedStepFailed
		case phase == workflow.PhasePaused || paused:
			return ProjectedStepPaused
		case running || phase == workflow.PhaseRunning:
			return ProjectedStepActive
		default:
			return ProjectedStepPaused
		}
	}
	return projectTodoItemState(status, running, failed)
}

func projectTodoItemState(status workflow.TodoStatus, running, failed bool) ProjectedStepState {
	switch status {
	case workflow.TodoCompleted:
		return ProjectedStepDone
	case workflow.TodoSkipped:
		return ProjectedStepSkipped
	case workflow.TodoFailed:
		return ProjectedStepFailed
	case workflow.TodoInProgress:
		if failed {
			return ProjectedStepFailed
		}
		if running {
			return ProjectedStepActive
		}
		return ProjectedStepPaused
	default:
		return ProjectedStepPending
	}
}
