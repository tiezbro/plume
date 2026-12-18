// unified_plan_ops.go 实现统一计划状态管理器的 Draft 节点增删改重排、右侧详情双向同步与双栏选中视图切换操作。
package workflow

import (
	"fmt"
	"slices"
	"strings"

	corewf "plume/internal/core/agent/workflow"
)

// RenameStep 原地修改指定步骤标题并标 UserEdited=true，触发精准变更通知。
func (m *UnifiedPlanManager) RenameStep(sid, stepID, title string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	idx := findStepIndex(st.Plan.Steps, stepID)
	if idx < 0 {
		return false
	}
	next := strings.TrimSpace(title)
	if st.Plan.Steps[idx].Title == next {
		return false
	}
	st.Plan.Steps[idx].Title = next
	st.Plan.Steps[idx].UserEdited = true
	m.emit(st, PlanChangeStepRenamed, st.Plan.Steps[idx].ID)
	return true
}

// ReorderStep 将步骤从 fromIdx 拖拽/键盘移动到 toIdx，保持 SelectedStepID 稳定跟踪节点 ID。
func (m *UnifiedPlanManager) ReorderStep(sid string, fromIdx, toIdx int) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	n := len(st.Plan.Steps)
	if fromIdx < 0 || fromIdx >= n || toIdx < 0 || toIdx >= n || fromIdx == toIdx {
		return false
	}
	moved := st.Plan.Steps[fromIdx]
	moved.UserEdited = true
	without := append(append([]corewf.PlanStep(nil), st.Plan.Steps[:fromIdx]...), st.Plan.Steps[fromIdx+1:]...)
	steps := make([]corewf.PlanStep, 0, n)
	steps = append(steps, without[:toIdx]...)
	steps = append(steps, moved)
	steps = append(steps, without[toIdx:]...)
	st.Plan.Steps = steps
	m.emit(st, PlanChangeStepReordered, moved.ID)
	return true
}

// AddStep 在草案尾部追加一个新步骤节点并标 UserEdited=true，自动分配不冲突的稳定 ID。
func (m *UnifiedPlanManager) AddStep(sid, title string) (corewf.PlanStep, bool) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return corewf.PlanStep{}, false
	}
	id := nextUniqueStepID(st.Plan.Steps)
	step := corewf.PlanStep{
		ID:         id,
		Title:      strings.TrimSpace(title),
		State:      corewf.TodoPending,
		UserEdited: true,
	}
	st.Plan.Steps = append(st.Plan.Steps, step)
	if st.SelectedStepID == "" {
		st.SelectedStepID = id
	}
	m.emit(st, PlanChangeStepAdded, id)
	return corewf.ClonePlanStep(step), true
}

// DeleteStep 删除指定步骤节点；若删除的是当前选中节点，自动平滑移焦至相邻项并返回新的选中 ID。
func (m *UnifiedPlanManager) DeleteStep(sid, stepID string) (string, bool) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return "", false
	}
	idx := findStepIndex(st.Plan.Steps, stepID)
	if idx < 0 {
		return "", false
	}
	removedID := st.Plan.Steps[idx].ID
	st.Plan.Steps = append(st.Plan.Steps[:idx], st.Plan.Steps[idx+1:]...)
	delete(st.ExpandedSteps, removedID)

	if st.SelectedStepID == removedID {
		switch {
		case len(st.Plan.Steps) == 0:
			st.SelectedStepID = ""
		case idx < len(st.Plan.Steps):
			st.SelectedStepID = st.Plan.Steps[idx].ID
		default:
			st.SelectedStepID = st.Plan.Steps[len(st.Plan.Steps)-1].ID
		}
	}
	m.emit(st, PlanChangeStepDeleted, removedID)
	return st.SelectedStepID, true
}

// UpdateStepDetail 将右侧边栏对节点的详细 Markdown、目标文件清单与新增批注实时双向同步回草案并标 UserEdited=true。
func (m *UnifiedPlanManager) UpdateStepDetail(sid, stepID, detailMD string, files []string, comment string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	idx := findStepIndex(st.Plan.Steps, stepID)
	if idx < 0 {
		return false
	}
	cur := &st.Plan.Steps[idx]
	nextDetail := strings.TrimSpace(detailMD)
	nextFiles := dedupStrings(files)
	nextComment := strings.TrimSpace(comment)

	changed := false
	if cur.DetailMarkdown != nextDetail {
		cur.DetailMarkdown = nextDetail
		changed = true
	}
	if !slices.Equal(cur.Files, nextFiles) {
		cur.Files = nextFiles
		changed = true
	}
	if nextComment != "" {
		cur.Comments = append(cur.Comments, nextComment)
		changed = true
	}
	if !changed {
		return false
	}
	cur.UserEdited = true
	m.emit(st, PlanChangeStepDetail, cur.ID)
	return true
}

// UpdateStepComments 替换某节点的批注列表（用于右侧边栏编辑或删除批注）并标 UserEdited=true。
func (m *UnifiedPlanManager) UpdateStepComments(sid, stepID string, comments []string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	idx := findStepIndex(st.Plan.Steps, stepID)
	if idx < 0 {
		return false
	}
	clean := trimNonEmptyStrings(comments)
	if slices.Equal(st.Plan.Steps[idx].Comments, clean) {
		return false
	}
	st.Plan.Steps[idx].Comments = clean
	st.Plan.Steps[idx].UserEdited = true
	m.emit(st, PlanChangeStepDetail, st.Plan.Steps[idx].ID)
	return true
}

// UpdateGoal 修改计划总目标 Goal 文案。
func (m *UnifiedPlanManager) UpdateGoal(sid, goal string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	next := strings.TrimSpace(goal)
	if st.Plan.Goal == next {
		return false
	}
	st.Plan.Goal = next
	st.GoalUserEdited = true
	m.emit(st, PlanChangeGoalUpdated, "")
	return true
}

// SelectStep 更新中栏 ↔ 右侧栏双向选中节点 ID，并将右侧视图自动切至节点详情页（DetailTabNode）。
// 当用户主动选中的不是当前进行中步骤时，会置位 UserPinnedStep 暂停自动跟随；点回进行中步骤时恢复跟随。
func (m *UnifiedPlanManager) SelectStep(sid, stepID string) bool {
	return m.selectStep(sid, stepID, true)
}

// SelectStepAuto 以非钉选方式更新选中节点（供打开详情面板默认聚焦，后续仍随执行推进自动跟随当前步）。
func (m *UnifiedPlanManager) SelectStepAuto(sid, stepID string) bool {
	return m.selectStep(sid, stepID, false)
}

func (m *UnifiedPlanManager) selectStep(sid, stepID string, userInitiated bool) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil {
		return false
	}
	stepID = strings.TrimSpace(stepID)
	idx := -1
	if stepID != "" {
		idx = findStepIndex(st.Plan.Steps, stepID)
		if idx < 0 {
			return false
		}
	}
	if userInitiated {
		st.UserPinnedStep = idx >= 0 && st.Plan.Steps[idx].State != corewf.TodoInProgress
	} else {
		st.UserPinnedStep = false
	}
	if st.SelectedStepID == stepID && st.DetailTab == DetailTabNode {
		return false
	}
	st.SelectedStepID = stepID
	st.DetailTab = DetailTabNode
	m.emit(st, PlanChangeSelection, stepID)
	return true
}

// OpenReportView 将右侧边栏切换至完整结构化计划完成报告视图（DetailTabReport）。
func (m *UnifiedPlanManager) OpenReportView(sid string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil || st.DetailTab == DetailTabReport {
		return false
	}
	st.DetailTab = DetailTabReport
	m.emit(st, PlanChangeViewTab, "")
	return true
}

// OpenOverviewView 将右侧边栏切换至完整计划总览视图（DetailTabOverview）。
func (m *UnifiedPlanManager) OpenOverviewView(sid string) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil || st.DetailTab == DetailTabOverview {
		return false
	}
	st.DetailTab = DetailTabOverview
	m.emit(st, PlanChangeViewTab, "")
	return true
}

// SelectedStep 返回当前选中步骤的深拷贝、序号下标与命中标志。
func (m *UnifiedPlanManager) SelectedStep(sid string) (corewf.PlanStep, int, bool) {
	st := m.Get(sid)
	if st == nil || st.Plan == nil || st.SelectedStepID == "" {
		return corewf.PlanStep{}, -1, false
	}
	idx := findStepIndex(st.Plan.Steps, st.SelectedStepID)
	if idx < 0 {
		return corewf.PlanStep{}, -1, false
	}
	return corewf.ClonePlanStep(st.Plan.Steps[idx]), idx, true
}

// SetStepExpanded 切换中栏指定步骤的子活动明细展开/折叠态。
func (m *UnifiedPlanManager) SetStepExpanded(sid, stepID string, expanded bool) bool {
	st := m.Get(sid)
	if st == nil || st.Plan == nil || findStepIndex(st.Plan.Steps, stepID) < 0 {
		return false
	}
	if st.ExpandedSteps == nil {
		st.ExpandedSteps = map[string]bool{}
	}
	if st.ExpandedSteps[stepID] == expanded {
		return false
	}
	if expanded {
		st.ExpandedSteps[stepID] = true
	} else {
		delete(st.ExpandedSteps, stepID)
	}
	m.emit(st, PlanChangeExpanded, stepID)
	return true
}

// IsStepExpanded 报告指定步骤是否处于展开态。
func (m *UnifiedPlanManager) IsStepExpanded(sid, stepID string) bool {
	st := m.Get(sid)
	if st == nil || len(st.ExpandedSteps) == 0 {
		return false
	}
	return st.ExpandedSteps[stepID]
}

func findStepIndex(steps []corewf.PlanStep, stepID string) int {
	target := strings.TrimSpace(stepID)
	if target == "" {
		return -1
	}
	for i, st := range steps {
		if st.ID == target {
			return i
		}
	}
	return -1
}

func nextUniqueStepID(steps []corewf.PlanStep) string {
	seen := make(map[string]bool, len(steps))
	for _, st := range steps {
		seen[st.ID] = true
	}
	return nextUniqueStepIDExcluding(seen)
}

func nextUniqueStepIDExcluding(seen map[string]bool) string {
	for seq := len(seen) + 1; ; seq++ {
		cand := fmt.Sprintf("step-%d", seq)
		if !seen[cand] {
			return cand
		}
	}
}

func dedupStrings(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		t := strings.TrimSpace(v)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func trimNonEmptyStrings(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if t := strings.TrimSpace(v); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
