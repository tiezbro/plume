// unified_plan_store.go 提供 UI 主线程无锁的统一计划运行期状态管理器，托管 Draft/Reviewing/Running/Paused/Done 与双栏联动态。
package workflow

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	corewf "plume/internal/core/agent/workflow"
)

// PlanDetailTab 标识右侧边栏当前展示的计划详情子视图。
type PlanDetailTab string

const (
	DetailTabNode     PlanDetailTab = "node"     // 单个计划步骤节点详情（草案可编辑 / 运行期看执行档案）
	DetailTabReport   PlanDetailTab = "report"   // 完整结构化计划完成报告
	DetailTabOverview PlanDetailTab = "overview" // 完整计划总览
)

// PlanChangeKind 细分统一计划状态变更类型，供订阅方精准局部更新而非全量广播。
type PlanChangeKind string

const (
	PlanChangeLoaded        PlanChangeKind = "loaded"
	PlanChangeGoalUpdated   PlanChangeKind = "goal_updated"
	PlanChangeStepRenamed   PlanChangeKind = "step_renamed"
	PlanChangeStepReordered PlanChangeKind = "step_reordered"
	PlanChangeStepAdded     PlanChangeKind = "step_added"
	PlanChangeStepDeleted   PlanChangeKind = "step_deleted"
	PlanChangeStepDetail    PlanChangeKind = "step_detail"
	PlanChangeStepState     PlanChangeKind = "step_state"
	PlanChangeSelection     PlanChangeKind = "selection"
	PlanChangeViewTab       PlanChangeKind = "view_tab"
	PlanChangeExpanded      PlanChangeKind = "expanded"
	PlanChangeReviewing     PlanChangeKind = "reviewing"
	PlanChangeKeepPlanning  PlanChangeKind = "keep_planning"
	PlanChangeApproved      PlanChangeKind = "approved"
	PlanChangeExecutionSync PlanChangeKind = "execution_sync"
	PlanChangePhase         PlanChangeKind = "phase"
	PlanChangeReport        PlanChangeKind = "report"
	PlanChangeCleared       PlanChangeKind = "cleared"
)

// PlanChangeEvent 描述单次统一计划状态变更的最小精准上下文。
type PlanChangeEvent struct {
	SessionID string
	PlanID    string
	Kind      PlanChangeKind
	StepID    string
	Phase     corewf.PlanPhase
	Revision  uint64
}

// ApprovePlanResult 承载 ApprovePlan 原地锁定计划后的修订快照、结构化 Diff 与执行指令。
type ApprovePlanResult struct {
	Plan         *corewf.UnifiedPlan
	Diff         corewf.PlanRevisionDiff
	Prompt       string
	RemovedEmpty int
}

// SessionPlanState 托管单个会话从 Draft → Reviewing → Running → Paused → Done 全生命周期的统一计划状态。
type SessionPlanState struct {
	SessionID      string
	RequestID      string
	Baseline       *corewf.UnifiedPlan
	Plan           *corewf.UnifiedPlan
	GoalUserEdited bool
	SelectedStepID string
	UserPinnedStep bool // 用户手动选中非当前进行中步骤时为 true，避免执行推进时抢走阅读焦点
	DetailTab      PlanDetailTab
	ExpandedSteps  map[string]bool
	ReportExpanded bool
	Revision       uint64
}

// UnifiedPlanManager 在 UI 主线程无锁管理全部会话的统一计划运行态，并通过按会话隔离的 Signal 与精准事件回调驱动刷新。
type UnifiedPlanManager struct {
	sessions map[string]*SessionPlanState
	signals  map[string]*ui.Signal[uint64]
	onChange func(PlanChangeEvent)
	nowFn    func() time.Time
}

// NewUnifiedPlanManager 创建统一计划运行期状态管理器。
func NewUnifiedPlanManager() *UnifiedPlanManager {
	return &UnifiedPlanManager{
		sessions: map[string]*SessionPlanState{},
		signals:  map[string]*ui.Signal[uint64]{},
	}
}

func (m *UnifiedPlanManager) ensureInit() {
	if m.sessions == nil {
		m.sessions = map[string]*SessionPlanState{}
	}
	if m.signals == nil {
		m.signals = map[string]*ui.Signal[uint64]{}
	}
}

func (m *UnifiedPlanManager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// SetClock 注入确定性时钟（主要用于测试 1.8s SuggestedAtMs 与报告时间戳）。
func (m *UnifiedPlanManager) SetClock(fn func() time.Time) {
	if m != nil {
		m.nowFn = fn
	}
}

// SetOnChange 注册精准状态变更通知回调（仅在发生实质变更时触发）。
func (m *UnifiedPlanManager) SetOnChange(fn func(PlanChangeEvent)) {
	if m != nil {
		m.onChange = fn
	}
}

// SessionSignal 返回指定会话专属的细粒度版本号信号，仅该会话计划变化时递增，避免跨会话过度广播。
func (m *UnifiedPlanManager) SessionSignal(sid string) *ui.Signal[uint64] {
	if m == nil {
		return ui.NewSignal(uint64(0))
	}
	m.ensureInit()
	sid = strings.TrimSpace(sid)
	sig, ok := m.signals[sid]
	if !ok {
		var rev uint64
		if st := m.sessions[sid]; st != nil {
			rev = st.Revision
		}
		sig = ui.NewSignal(rev)
		m.signals[sid] = sig
	}
	return sig
}

func (m *UnifiedPlanManager) emit(st *SessionPlanState, kind PlanChangeKind, stepID string) {
	if m == nil || st == nil {
		return
	}
	st.Revision++
	if st.Plan != nil {
		st.Plan.Revision = st.Revision
		st.Plan.UpdatedAt = m.now().UnixMilli()
	}
	if sig, ok := m.signals[st.SessionID]; ok && sig != nil {
		sig.Set(st.Revision)
	}
	if m.onChange != nil {
		ev := PlanChangeEvent{
			SessionID: st.SessionID,
			Kind:      kind,
			StepID:    stepID,
			Revision:  st.Revision,
		}
		if st.Plan != nil {
			ev.PlanID = st.Plan.PlanID
			ev.Phase = st.Plan.Phase
		}
		m.onChange(ev)
	}
}

// Get 返回指定会话的统一计划运行态指针（不存在返回 nil）。
func (m *UnifiedPlanManager) Get(sid string) *SessionPlanState {
	if m == nil {
		return nil
	}
	return m.sessions[strings.TrimSpace(sid)]
}

// ActivePlan 返回指定会话当前活跃的统一计划深拷贝（无活跃计划返回 nil）。
func (m *UnifiedPlanManager) ActivePlan(sid string) *corewf.UnifiedPlan {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return nil
	}
	return st.Plan.Clone()
}

// Revision 返回指定会话当前计划状态代数。
func (m *UnifiedPlanManager) Revision(sid string) uint64 {
	if st := m.Get(sid); st != nil {
		return st.Revision
	}
	return 0
}

// LoadDraft 装载计划模式提交的 Draft 草案；若当前同会话正处于 PhaseReviewing（Keep planning 复核回传），则保留原实例并标记建议步。
func (m *UnifiedPlanManager) LoadDraft(sid, requestID string, draft *corewf.UnifiedPlan) *SessionPlanState {
	if m == nil || draft == nil {
		return nil
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		sid = strings.TrimSpace(draft.SessionID)
	}
	if sid == "" {
		return nil
	}
	m.ensureInit()

	incoming := draft.Clone()
	incoming.SessionID = sid
	incoming.Phase = corewf.PhaseDraft
	incoming.Steps = corewf.NormalizePlanSteps(incoming.Steps, false)
	if incoming.PlanID == "" {
		incoming.PlanID = "plan-" + sid
	}
	nowMs := m.now().UnixMilli()
	if incoming.CreatedAt == 0 {
		incoming.CreatedAt = nowMs
	}
	incoming.UpdatedAt = nowMs

	if existing := m.sessions[sid]; existing != nil && existing.Plan != nil && existing.Plan.Phase == corewf.PhaseReviewing {
		existing.RequestID = strings.TrimSpace(requestID)
		if incoming.Goal != "" && !existing.GoalUserEdited {
			existing.Plan.Goal = incoming.Goal
		}
		if incoming.Title != "" && !existing.GoalUserEdited {
			existing.Plan.Title = incoming.Title
		}
		if incoming.PlanFile != "" {
			existing.Plan.PlanFile = incoming.PlanFile
		}
		if incoming.ModelName != "" {
			existing.Plan.ModelName = incoming.ModelName
		}
		if incoming.ProviderID != "" {
			existing.Plan.ProviderID = incoming.ProviderID
		}
		// 传入保留原始空 ID 的克隆步骤，防止未带 ID 的 AI 建议步在匹配前被顺编撞上用户编辑步。
		m.ApplyKeepPlanningResponse(sid, corewf.ClonePlanSteps(draft.Steps))
		return existing
	}

	st := &SessionPlanState{
		SessionID:     sid,
		RequestID:     strings.TrimSpace(requestID),
		Baseline:      incoming.Clone(),
		Plan:          incoming,
		DetailTab:     DetailTabNode,
		ExpandedSteps: map[string]bool{},
	}
	if len(incoming.Steps) > 0 {
		st.SelectedStepID = incoming.Steps[0].ID
	}
	m.sessions[sid] = st
	m.emit(st, PlanChangeLoaded, st.SelectedStepID)
	return st
}

// SyncExecutionPlan 同步运行期计划状态（普通模式直进 PhaseRunning，或原地合并已批准计划的最新执行进度，保留 PlanID 与节点详案）。
func (m *UnifiedPlanManager) SyncExecutionPlan(sid string, exec *corewf.UnifiedPlan) *SessionPlanState {
	if m == nil || exec == nil {
		return nil
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		sid = strings.TrimSpace(exec.SessionID)
	}
	if sid == "" {
		return nil
	}
	m.ensureInit()

	existing := m.sessions[sid]
	startFresh := existing == nil || existing.Plan == nil
	if !startFresh && existing.Plan.Phase == corewf.PhaseDone {
		planIDChanged := strings.TrimSpace(exec.PlanID) != "" && existing.Plan.PlanID != "" && strings.TrimSpace(exec.PlanID) != existing.Plan.PlanID
		if planIDChanged || !corewf.AllCompleted(corewf.PlanStepsToTodos(exec.Steps)) {
			startFresh = true
		}
	}
	if startFresh {
		cp := exec.Clone()
		cp.SessionID = sid
		cp.Steps = corewf.NormalizePlanSteps(cp.Steps, false)
		if cp.PlanID == "" {
			cp.PlanID = "plan-" + sid
		}
		if cp.Phase == "" || cp.Phase == corewf.PhaseDraft {
			if corewf.AllCompleted(corewf.PlanStepsToTodos(cp.Steps)) {
				cp.Phase = corewf.PhaseDone
			} else {
				cp.Phase = corewf.PhaseRunning
			}
		}
		st := &SessionPlanState{
			SessionID:     sid,
			Plan:          cp,
			DetailTab:     DetailTabNode,
			ExpandedSteps: map[string]bool{},
		}
		if existing != nil {
			st.Revision = existing.Revision
		}
		if activeID := firstInProgressStepID(cp.Steps); activeID != "" {
			st.SelectedStepID = activeID
		} else if len(cp.Steps) > 0 {
			st.SelectedStepID = cp.Steps[0].ID
		}
		m.sessions[sid] = st
		m.emit(st, PlanChangeExecutionSync, st.SelectedStepID)
		return st
	}

	prevGoal := strings.TrimSpace(existing.Plan.Goal)
	prevTitle := strings.TrimSpace(existing.Plan.Title)
	lockGoal := (existing.Baseline != nil || existing.GoalUserEdited) && (prevGoal != "" || prevTitle != "")
	merged := corewf.MergePlanWithExecution(existing.Plan, exec)
	merged.SessionID = sid
	merged.PlanID = existing.Plan.PlanID // 原地演化绝不重置实例 ID
	// 已批准或用户手改过目标的计划在执行期保持主标题稳定，避免后续 todo_write 附带简短 goal 造成左右/前后标题突变。
	if lockGoal {
		merged.Goal = prevGoal
		merged.Title = prevTitle
	}
	if merged.Phase == corewf.PhaseDraft {
		merged.Phase = corewf.PhaseRunning
	}
	if corewf.AllCompleted(corewf.PlanStepsToTodos(merged.Steps)) {
		merged.Phase = corewf.PhaseDone
	}
	existing.Plan = merged
	existing.RequestID = ""
	if !existing.UserPinnedStep {
		if activeID := firstInProgressStepID(merged.Steps); activeID != "" {
			existing.SelectedStepID = activeID
		}
	}
	ensureValidSelection(existing)
	m.emit(existing, PlanChangeExecutionSync, existing.SelectedStepID)
	return existing
}

// SyncTodos 是普通自动模式与执行中 todo_write 直接同步到统一计划运行态的便捷入口。
func (m *UnifiedPlanManager) SyncTodos(sid, goal string, items []corewf.TodoItem) *SessionPlanState {
	det := corewf.TodoDetails{
		Goal:  strings.TrimSpace(goal),
		Todos: slices.Clone(items),
	}
	up := corewf.UpgradeLegacyTodoDetails(det, "", sid)
	return m.SyncExecutionPlan(sid, up)
}

// CleanupSession 清理指定会话的统一计划状态与细粒度信号，防止内存泄漏。
func (m *UnifiedPlanManager) CleanupSession(sessionID, uiKey string) {
	if m == nil {
		return
	}
	for _, key := range []string{strings.TrimSpace(sessionID), strings.TrimSpace(uiKey)} {
		if key == "" {
			continue
		}
		st := m.sessions[key]
		delete(m.sessions, key)
		if sig, ok := m.signals[key]; ok && sig != nil {
			sig.Set(sig.Peek() + 1)
		}
		delete(m.signals, key)
		if st != nil && m.onChange != nil {
			ev := PlanChangeEvent{SessionID: key, Kind: PlanChangeCleared, Revision: st.Revision + 1}
			if st.Plan != nil {
				ev.PlanID = st.Plan.PlanID
			}
			m.onChange(ev)
		}
	}
}

func firstInProgressStepID(steps []corewf.PlanStep) string {
	for _, step := range steps {
		if step.State == corewf.TodoInProgress {
			return step.ID
		}
	}
	return ""
}

func ensureValidSelection(st *SessionPlanState) {
	if st == nil || st.Plan == nil {
		return
	}
	if len(st.Plan.Steps) == 0 {
		st.SelectedStepID = ""
		return
	}
	for _, step := range st.Plan.Steps {
		if step.ID == st.SelectedStepID {
			return
		}
	}
	st.SelectedStepID = st.Plan.Steps[0].ID
}
