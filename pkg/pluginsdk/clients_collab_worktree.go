// clients_collab_worktree.go 定义受管工作树能力（workspace.worktree）与持久化定时唤醒能力（wakeups.schedule）的 Go SDK 类型化客户端及 Host/ToolRun 挂载方法。
package pluginsdk

import (
	"context"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// Worktree 返回绑定到当前 Host 的受管工作树能力客户端（workspace.worktree）。
func (h *Host) Worktree() *WorktreeClient { return &WorktreeClient{host: h} }

// Wakeups 返回绑定到当前 Host 的持久化定时唤醒能力客户端（wakeups.schedule）。
func (h *Host) Wakeups() *WakeupsClient { return &WakeupsClient{host: h} }

// Worktree 返回绑定当次工具调用上下文的受管工作树能力客户端（workspace.worktree）。
func (r ToolRun) Worktree() *WorktreeClient {
	return &WorktreeClient{host: r.Host, callID: r.Call.CallID, sessionID: r.Call.SessionID}
}

// Wakeups 返回绑定当次工具调用上下文的持久化定时唤醒能力客户端（wakeups.schedule）。
func (r ToolRun) Wakeups() *WakeupsClient {
	return &WakeupsClient{host: r.Host, callID: r.Call.CallID, sessionID: r.Call.SessionID}
}

// WorktreeClient 封装受管 Git 工作树的状态查询、配置读写、项目勾选、同步、合并、移除与清理能力（workspace.worktree）。
type WorktreeClient struct {
	host      *Host
	callID    string
	sessionID string
}

func (c *WorktreeClient) call(ctx context.Context, action string, req, dst any) error {
	if c == nil || c.host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	return c.host.callCapabilityJSON(ctx, pluginapi.CapWorktree, action, c.callID, c.sessionID, req, dst)
}

// Status 查询指定会话或项目的工作树映射记录、项目勾选态与实时 Git 探测状态（workspace.worktree/status）。
func (c *WorktreeClient) Status(ctx context.Context, req pluginapi.WorktreeStatusRequest) (pluginapi.WorktreeStatusResponse, error) {
	var out pluginapi.WorktreeStatusResponse
	return out, c.call(ctx, pluginapi.WorktreeActionStatus, req, &out)
}

// List 列举全部受管工作树清单、当前全局配置与宿主机解析后存放根目录（workspace.worktree/list）。
func (c *WorktreeClient) List(ctx context.Context, req pluginapi.WorktreeListRequest) (pluginapi.WorktreeListResponse, error) {
	var out pluginapi.WorktreeListResponse
	return out, c.call(ctx, pluginapi.WorktreeActionList, req, &out)
}

// GetConfig 读取受管工作树全局配置与解析后的存放根目录（workspace.worktree/get_config）。
func (c *WorktreeClient) GetConfig(ctx context.Context) (pluginapi.WorktreeConfigResponse, error) {
	var out pluginapi.WorktreeConfigResponse
	return out, c.call(ctx, pluginapi.WorktreeActionGetConfig, pluginapi.WorktreeGetConfigRequest{}, &out)
}

// SaveConfig 保存并规范化受管工作树全局配置（workspace.worktree/save_config）。
func (c *WorktreeClient) SaveConfig(ctx context.Context, req pluginapi.WorktreeSaveConfigRequest) (pluginapi.WorktreeConfigResponse, error) {
	var out pluginapi.WorktreeConfigResponse
	return out, c.call(ctx, pluginapi.WorktreeActionSaveConfig, req, &out)
}

// SetProjectPick 设置指定项目在新会话创建时的独立工作树勾选状态（workspace.worktree/set_project_pick）。
func (c *WorktreeClient) SetProjectPick(ctx context.Context, req pluginapi.WorktreeSetProjectPickRequest) (pluginapi.WorktreeSetProjectPickResponse, error) {
	if strings.TrimSpace(req.ProjectID) == "" {
		return pluginapi.WorktreeSetProjectPickResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.worktree set_project_pick requires non-empty projectId")
	}
	var out pluginapi.WorktreeSetProjectPickResponse
	return out, c.call(ctx, pluginapi.WorktreeActionSetProjectPick, req, &out)
}

// Sync 将基分支最新提交同步至目标会话工作树，或在 Abort 为 true 时中止未完成的同步冲突（workspace.worktree/sync）。
func (c *WorktreeClient) Sync(ctx context.Context, req pluginapi.WorktreeSyncRequest) (pluginapi.WorktreeSyncResponse, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		return pluginapi.WorktreeSyncResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.worktree sync requires non-empty sessionId")
	}
	var out pluginapi.WorktreeSyncResponse
	return out, c.call(ctx, pluginapi.WorktreeActionSync, req, &out)
}

// Merge 将指定会话的工作树分支合并回其基分支（workspace.worktree/merge）。
func (c *WorktreeClient) Merge(ctx context.Context, req pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		return pluginapi.WorktreeMergeResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.worktree merge requires non-empty sessionId")
	}
	var out pluginapi.WorktreeMergeResponse
	return out, c.call(ctx, pluginapi.WorktreeActionMerge, req, &out)
}

// Remove 安全移除、强制移除指定会话的工作树，或在 ClearErrorOnly 为 true 时仅清理建树失败记录（workspace.worktree/remove）。
func (c *WorktreeClient) Remove(ctx context.Context, req pluginapi.WorktreeRemoveRequest) (pluginapi.WorktreeRemoveResponse, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		return pluginapi.WorktreeRemoveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.worktree remove requires non-empty sessionId")
	}
	var out pluginapi.WorktreeRemoveResponse
	return out, c.call(ctx, pluginapi.WorktreeActionRemove, req, &out)
}

// Clean 按配置或强制触发清理闲置且干净的受管工作树目录（workspace.worktree/clean）。
func (c *WorktreeClient) Clean(ctx context.Context, req pluginapi.WorktreeCleanRequest) (pluginapi.WorktreeCleanResponse, error) {
	var out pluginapi.WorktreeCleanResponse
	return out, c.call(ctx, pluginapi.WorktreeActionClean, req, &out)
}

// WakeupsClient 封装宿主持久化定时唤醒任务的查询、保存、删除、立即触发与到期扫描能力（wakeups.schedule）。
type WakeupsClient struct {
	host      *Host
	callID    string
	sessionID string
}

func (c *WakeupsClient) call(ctx context.Context, action string, req, dst any) error {
	if c == nil || c.host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	return c.host.callCapabilityJSON(ctx, pluginapi.CapWakeupsSchedule, action, c.callID, c.sessionID, req, dst)
}

// ListTasks 列举全部持久化定时唤醒任务及未查看失败数（wakeups.schedule/list，固定携带 scope="tasks"）。
func (c *WakeupsClient) ListTasks(ctx context.Context) (pluginapi.ScheduledTaskListResponse, error) {
	req := pluginapi.ScheduledTaskListRequest{Scope: pluginapi.WakeupScopeTasks}
	var out pluginapi.ScheduledTaskListResponse
	return out, c.call(ctx, pluginapi.WakeupActionList, req, &out)
}

// SaveTask 创建或更新持久化定时任务，或按请求标志执行单条/批量失败已读与启停切换（wakeups.schedule/save）。
func (c *WakeupsClient) SaveTask(ctx context.Context, req pluginapi.ScheduledTaskSaveRequest) (pluginapi.ScheduledTaskSaveResponse, error) {
	if !req.MarkAllSeen {
		if req.MarkSeen || req.ToggleEnabled != nil {
			if strings.TrimSpace(req.Task.ID) == "" {
				return pluginapi.ScheduledTaskSaveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule save requires non-empty task.id")
			}
		} else if strings.TrimSpace(req.Task.Name) == "" || strings.TrimSpace(req.Task.Prompt) == "" {
			return pluginapi.ScheduledTaskSaveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule save requires non-empty task.name and task.prompt")
		}
	}
	var out pluginapi.ScheduledTaskSaveResponse
	return out, c.call(ctx, pluginapi.WakeupActionSave, req, &out)
}

// RemoveTask 删除指定 ID 的持久化定时唤醒任务（wakeups.schedule/remove）。
func (c *WakeupsClient) RemoveTask(ctx context.Context, req pluginapi.ScheduledTaskRemoveRequest) (pluginapi.ScheduledTaskRemoveResponse, error) {
	if strings.TrimSpace(req.TaskID) == "" {
		return pluginapi.ScheduledTaskRemoveResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule remove requires non-empty taskId")
	}
	var out pluginapi.ScheduledTaskRemoveResponse
	return out, c.call(ctx, pluginapi.WakeupActionRemove, req, &out)
}

// RunNow 立即手动触发执行指定 ID 的持久化定时唤醒任务（wakeups.schedule/run_now）。
func (c *WakeupsClient) RunNow(ctx context.Context, req pluginapi.ScheduledTaskRunNowRequest) (pluginapi.ScheduledTaskRunNowResponse, error) {
	if strings.TrimSpace(req.TaskID) == "" {
		return pluginapi.ScheduledTaskRunNowResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "wakeups.schedule run_now requires non-empty taskId")
	}
	var out pluginapi.ScheduledTaskRunNowResponse
	return out, c.call(ctx, pluginapi.WakeupActionRunNow, req, &out)
}

// CheckDue 立即扫描并补跑到期或错过的持久化定时唤醒任务（wakeups.schedule/check_due）。
func (c *WakeupsClient) CheckDue(ctx context.Context) (pluginapi.ScheduledTaskCheckDueResponse, error) {
	var out pluginapi.ScheduledTaskCheckDueResponse
	return out, c.call(ctx, pluginapi.WakeupActionCheckDue, pluginapi.ScheduledTaskCheckDueRequest{}, &out)
}
