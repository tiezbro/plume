// task_projection.go 实现面向对话流任务状态胶囊的只读 TaskLedger 投影适配器与各父会话选中任务 ID 跟踪（零锁）。
package collab

import (
	"strings"
	"sync"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
)

// IsSubagentCapsuleRecord 判断任务账本记录是否属于应在对话流任务胶囊展示的子智能体任务。
func IsSubagentCapsuleRecord(rec delivery.TaskRecord) bool {
	return rec.Origin == "" || rec.Origin == delivery.TaskOriginLocal || rec.Origin == delivery.TaskOriginProviderNative
}

// TaskProjection 将宿主 TaskLedger 以零写入窄只读契约投影给对话流 120fps 任务状态胶囊，
// 并以纯 string 键 sync.Map 跟踪各父会话当前选中的子智能体任务 ID。
type TaskProjection struct {
	rt            *state.Runtime
	selectedTasks sync.Map // parentSessionID(string) -> taskID(string)
}

var _ chattranscript.TaskProjectionProvider = (*TaskProjection)(nil)

// NewTaskProjection 构造只读任务投影适配器。
func NewTaskProjection(rt *state.Runtime) *TaskProjection {
	return &TaskProjection{rt: rt}
}

func (p *TaskProjection) ledger() *delivery.TaskLedger {
	if p == nil || p.rt == nil || p.rt.Collab == nil {
		return nil
	}
	return p.rt.Collab.Tasks()
}

// Version 返回指定父会话在任务账本中的单调递增版本号。
func (p *TaskProjection) Version(parentID string) uint64 {
	return p.ledger().ParentVersion(parentID)
}

// ListTasks 返回指定父会话应渲染在对话流胶囊中的只读子智能体任务快照列表。
func (p *TaskProjection) ListTasks(parentID string) []chattranscript.TaskCapsuleItem {
	records := p.ledger().ListForParent(parentID)
	if len(records) == 0 {
		return nil
	}
	out := make([]chattranscript.TaskCapsuleItem, 0, len(records))
	for _, rec := range records {
		if !IsSubagentCapsuleRecord(rec) {
			continue
		}
		origin := ""
		if rec.IsProviderNative() {
			origin = chattranscript.TaskCapsuleOriginProviderNative
		}
		out = append(out, chattranscript.TaskCapsuleItem{
			ID:              rec.ID,
			ParentID:        rec.ParentSessionID,
			ChildSessionID:  rec.ChildSessionID,
			ToolCallID:      rec.ToolCallID,
			Origin:          origin,
			Provider:        rec.Provider,
			Agent:           rec.Agent,
			Description:     rec.Description,
			State:           chattranscript.TaskCapsuleState(rec.State),
			Error:           rec.Error,
			CurrentActivity: rec.CurrentActivity,
			ToolCallCount:   rec.ToolCallCount,
			CanStop:         !rec.IsProviderNative() && rec.State.IsActive(),
			CreatedAt:       rec.CreatedAt,
			StartedAt:       rec.StartedAt,
			UpdatedAt:       rec.UpdatedAt,
			FinishedAt:      rec.FinishedAt,
		})
	}
	return out
}

// Subscribe 订阅任务账本变更并返回幂等取消函数。
func (p *TaskProjection) Subscribe(fn func(parentID string)) func() {
	if l := p.ledger(); l != nil {
		return l.Subscribe(fn)
	}
	return func() {}
}

// SelectedTaskID 返回指定父会话当前选中的子智能体任务 ID。
func (p *TaskProjection) SelectedTaskID(parentID string) string {
	if pid := strings.TrimSpace(parentID); p != nil && pid != "" {
		raw, _ := p.selectedTasks.Load(pid)
		tid, _ := raw.(string)
		return tid
	}
	return ""
}

// SetSelectedTaskID 更新指定父会话当前选中的子智能体任务 ID，返回选中值是否发生变化。
func (p *TaskProjection) SetSelectedTaskID(parentID, taskID string) bool {
	if pid := strings.TrimSpace(parentID); p != nil && pid != "" {
		tid := strings.TrimSpace(taskID)
		prev, _ := p.selectedTasks.Swap(pid, tid)
		return prev != tid
	}
	return false
}

// SelectedSubagentTaskID 返回指定父会话当前高亮选中的子智能体任务 ID。
func (h *Host) SelectedSubagentTaskID(parentID string) string {
	if h == nil || h.projection == nil {
		return ""
	}
	return h.projection.SelectedTaskID(parentID)
}

// SetSelectedSubagentTaskID 同步更新子智能体标签绑定器与对话流任务胶囊的选中任务 ID，变化时经 PostUI 通知对话域重绘。
func (h *Host) SetSelectedSubagentTaskID(parentID, taskID string) {
	if h == nil {
		return
	}
	pid, tid := strings.TrimSpace(parentID), strings.TrimSpace(taskID)
	if pid == "" {
		return
	}
	if h.subagentTabs != nil {
		h.subagentTabs.SetSelectedTask(pid, tid)
	}
	if h.projection != nil && h.projection.SetSelectedTaskID(pid, tid) {
		// 因为 OpenSubagentTask 可在非渲染期回调中触发，所以经 RT.PostUI 切回主线程通知，避免裸调 ui.Current() panic。
		if h.rt != nil {
			h.rt.PostUI(func() {
				if h.app != nil {
					h.app.Signals.Notify(kit.DomainChat)
				}
			})
		} else if h.app != nil {
			h.app.Signals.Notify(kit.DomainChat)
		}
	}
}
