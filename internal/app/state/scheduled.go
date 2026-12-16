// scheduled.go 提供定时任务工作区/模型解析、会话实时忙碌态判定与子智能体会话投影的纯值规则（零窗口、零 *App 依赖），
// 核心入口为 ResolveScheduledWorkspace、ResolveScheduledModel、EvalSessionLiveState 与 DeriveChildSessionLiveMeta。
package state

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"plume/internal/core/workspace/project"
)

var (
	// ErrScheduledBoundEngineMissing 表示定时任务绑定的外部引擎或显式模型已不可用，拒绝静默回退。
	ErrScheduledBoundEngineMissing = errors.New("scheduled: bound engine/model unavailable; refusing silent fallback")
	// ErrNoAvailableModel 表示当前模型目录为空，无法调度定时任务。
	ErrNoAvailableModel = errors.New("no available model configured")
)

// ScheduledModelInput 描述定时任务解析执行模型所需的最小不可变输入快照（零窗口、零 App 依赖）。
type ScheduledModelInput struct {
	TaskAgentID      string
	LastHarnessID    string
	LastModelID      string
	PreferredModelID string
	ActiveModelIndex int
}

// ResolveScheduledWorkspace 按项目 ID 优先、目录路径次之解析定时任务关联的项目 ID 与工作目录。
func ResolveScheduledWorkspace(projects []project.Project, projectID, cwd string) (string, string) {
	pid := strings.TrimSpace(projectID)
	dir := strings.TrimSpace(cwd)
	if pid != "" {
		for i := range projects {
			if projects[i].ID == pid {
				return projects[i].ID, cmp.Or(dir, projects[i].Path)
			}
		}
	}
	if dir != "" {
		clean := filepath.Clean(dir)
		for i := range projects {
			if filepath.Clean(projects[i].Path) == clean {
				pid = projects[i].ID
				break
			}
		}
	}
	return pid, dir
}

// ResolveScheduledModel 按定时任务确定性优先级解析可执行模型：
// 1. 绑定了外部引擎时优先匹配同引擎同模型，其次同引擎内切换其他可用模型，整引擎不可用时明确报错拒回退；
// 2. 未绑定外部引擎时按全局偏好、历史会话模型顺序精确匹配，显式绑定失效时明确报错拒回退；
// 3. 均未指定时回落到当前有效激活模型或目录首项，目录为空时返回 ErrNoAvailableModel。
func ResolveScheduledModel(models []ComposerModel, in ScheduledModelInput) (ComposerModel, error) {
	wantHarness := normalizeScheduledHarnessID(cmp.Or(strings.TrimSpace(in.TaskAgentID), strings.TrimSpace(in.LastHarnessID)))
	wantModel := strings.TrimSpace(in.LastModelID)
	if wantHarness != "" {
		if m, ok := findScheduledModel(models, wantModel, wantHarness); ok {
			return m, nil
		}
		// 因为同一外部引擎内切换模型不属于跨引擎静默计费回退，所以历史模型移除后允许落回同引擎其他可用模型。
		if wantModel != "" {
			if m, ok := findScheduledModel(models, "", wantHarness); ok {
				return m, nil
			}
		}
		return ComposerModel{}, fmt.Errorf("%w: harness=%q model=%q", ErrScheduledBoundEngineMissing, wantHarness, wantModel)
	}

	for _, want := range []string{strings.TrimSpace(in.PreferredModelID), wantModel} {
		if want == "" {
			continue
		}
		if m, ok := findScheduledModel(models, want, ""); ok {
			return m, nil
		}
		return ComposerModel{}, fmt.Errorf("%w: model=%q", ErrScheduledBoundEngineMissing, want)
	}

	if len(models) == 0 {
		return ComposerModel{}, ErrNoAvailableModel
	}
	if in.ActiveModelIndex >= 0 && in.ActiveModelIndex < len(models) {
		return models[in.ActiveModelIndex], nil
	}
	return models[0], nil
}

func normalizeScheduledHarnessID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "plume.default-harness" {
		return ""
	}
	return trimmed
}

func findScheduledModel(models []ComposerModel, wantModel, wantHarness string) (ComposerModel, bool) {
	wantModel = strings.TrimSpace(wantModel)
	wantHarness = strings.TrimSpace(wantHarness)
	if len(models) == 0 {
		return ComposerModel{}, false
	}
	if wantHarness != "" {
		idx := slices.IndexFunc(models, func(m ComposerModel) bool {
			return m.EngineMeta().HarnessID() == wantHarness && (wantModel == "" || m.Id == wantModel || m.ModelID == wantModel)
		})
		if idx >= 0 {
			return models[idx], true
		}
		return ComposerModel{}, false
	}
	if wantModel == "" {
		return ComposerModel{}, false
	}
	if idx := slices.IndexFunc(models, func(m ComposerModel) bool { return m.Id == wantModel }); idx >= 0 {
		return models[idx], true
	}
	if idx := slices.IndexFunc(models, func(m ComposerModel) bool { return m.ModelID == wantModel }); idx >= 0 {
		return models[idx], true
	}
	return ComposerModel{}, false
}

// ChildSessionLiveMeta 描述单个子智能体本地子会话的审批、重连、活跃工具与写入状态投影。
type ChildSessionLiveMeta struct {
	WaitingApproval bool
	Reconnecting    bool
	CurrentActivity string
	Writing         bool
}

// DeriveChildSessionLiveMeta 从审批列表与会话消息切片纯函数推导子智能体会话实时状态（零窗口、零 *App 依赖）。
func DeriveChildSessionLiveMeta(sessionID string, approvals []*PendingApproval, messages []*ChatMessage) ChildSessionLiveMeta {
	var meta ChildSessionLiveMeta
	cid := strings.TrimSpace(sessionID)
	if cid == "" {
		return meta
	}
	meta.WaitingApproval = HasPendingApproval(approvals, cid)
	if len(messages) == 0 {
		return meta
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m == nil {
			continue
		}
		meta.Reconnecting = meta.Reconnecting || m.Retry != nil
		for j := len(m.ToolCalls) - 1; meta.CurrentActivity == "" && j >= 0; j-- {
			tc := m.ToolCalls[j]
			if tc != nil && !tc.Done {
				// 值拷贝后再解析参数，避免纯函数投影改写调用方持有的 ToolCallEntry.ParsedArgs 缓存。
				tcCopy := *tc
				meta.CurrentActivity = cmp.Or(strings.TrimSpace(tcCopy.EnsureParsedArgs().Description), strings.TrimSpace(tc.Summary), tc.Name)
			}
		}
	}
	last := messages[len(messages)-1]
	meta.Writing = meta.CurrentActivity != "" || (last != nil && !last.Mine && (strings.TrimSpace(last.Text) != "" || len(last.ToolCalls) > 0))
	return meta
}

// ScheduledBgJobFact 描述定时任务叠跑守卫判定所需的后台作业最小只读快照（零 bgjobs 反向依赖）。
type ScheduledBgJobFact struct {
	Status        string
	Finished      bool
	Standing      bool
	Kind          string
	HasAdvertised bool
	Command       string
}

// SessionLiveFacts 聚合定时任务关联会话实时运行态与待审批状态判定所需的全部纯值事实。
type SessionLiveFacts struct {
	SelfRunning         bool
	SelfWaitingApproval bool
	TrackedRunning      bool
	AnySubagentRunning  bool
	AnySubagentWaiting  bool
	PendingCollab       bool
	BgJobs              []ScheduledBgJobFact
}

// HasPendingApproval 报告审批队列中是否存在目标会话的工具审批或人工问答请求。
func HasPendingApproval(approvals []*PendingApproval, sid string) bool {
	if sid == "" {
		return false
	}
	return slices.ContainsFunc(approvals, func(pa *PendingApproval) bool {
		return pa != nil && (pa.Req.SessionID == sid || (pa.HumanReq != nil && pa.HumanReq.SessionID == sid))
	})
}

// IsBlockingScheduledBgJob 判定后台作业是否属于应阻塞定时任务叠跑的一次性运行中命令。
// 常驻任务、monitor 监控、已宣告服务与 schedule_wakeup 唤醒命令不阻塞叠跑。
func IsBlockingScheduledBgJob(job ScheduledBgJobFact) bool {
	st := strings.ToLower(strings.TrimSpace(job.Status))
	return !job.Finished &&
		(st == "running" || st == "stopping") &&
		!job.Standing &&
		!strings.EqualFold(strings.TrimSpace(job.Kind), "monitor") &&
		!job.HasAdvertised &&
		!strings.Contains(strings.ToLower(job.Command), "schedule_wakeup")
}

// EvalSessionLiveState 纯函数汇总定时任务关联会话的实时运行态与待审批状态（零窗口、零 *App 依赖）。
func EvalSessionLiveState(f SessionLiveFacts) (running, waiting bool) {
	waiting = f.SelfWaitingApproval || f.AnySubagentWaiting
	running = f.SelfRunning || f.TrackedRunning || f.AnySubagentRunning ||
		f.PendingCollab || slices.ContainsFunc(f.BgJobs, IsBlockingScheduledBgJob)
	return running, waiting
}
