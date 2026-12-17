// desktop.go 实现叠加在纯后端 Backend 之上的桌面 UI 能力宿主 Desktop，
// 通过结构体嵌入直接复用 Backend 全部纯后端方法，仅覆盖需要受控 UI 调度的会话、模型、变更与计划操作。
package capabilities

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/llm/images"
	"plume/internal/plugin/runtime/capext"
)

// UIDispatchErr 在受控 UI 调度器不可用或调用上下文已取消时返回统一错误。
// 若 ctx 已经取消或超时，优先返回 ctx.Err() 以便上层区分取消与调度不可用。
func UIDispatchErr(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("ui dispatch unavailable")
}

// DesktopDeps 汇集 Desktop 在纯后端能力之上所需的桌面应用状态与窄业务域回调（零垂直业务域直接导入）。
type DesktopDeps struct {
	App                  *state.App
	Steward              *Steward
	SendToSession        func(sessionID, text string, deliver commands.Delivery) (string, error)
	ApplyComposerDraft   func(sessionID, text string, appendText bool, attachPaths []string)
	StopSession          func(sessionID string)
	CompactSession       func(sessionID, instructions string)
	ReloadSessions       func()
	OpenPlanPanel        func(sessionID, reqID, title, filePath, markdown string)
	FormatModels         func([]state.ComposerModel) []map[string]any
	ResolveTurnModel     func(want string) (agent.Model, string)
	RunTextCompletion    func(ctx context.Context, model agent.Model, system string, msgs []llm.Message, maxTokens int) (text string, inTok, outTok int, err error)
	ResolveImageEndpoint func(want string) (baseURL, apiKey, modelID string)
}

// Desktop 在纯后端 *Backend 之上叠加需经 Runtime.CallUI 切回主线程的桌面会话、模型与计划面板能力。
// 嵌入 *Backend 使所有纯后端方法（Jobs/Wakeups/Scratch/Usage/Wait/Report/List/Include/DeliverLetter）零转发直达。
type Desktop struct {
	*Backend
	app  *state.App
	deps DesktopDeps
}

var (
	_ capext.SessionOps = (*Desktop)(nil)
	_ capext.PeerOps    = (*Desktop)(nil)
	_ capext.ModelOps   = (*Desktop)(nil)
	_ capext.ChangesOps = (*Desktop)(nil)
)

// NewDesktop 基于既有 *Backend 构造桌面能力宿主。若 backend 为 nil，将自动基于 deps.App 构造最小纯后端实例以防空指针解引用。
func NewDesktop(backend *Backend, deps DesktopDeps) *Desktop {
	if backend == nil {
		var rt *state.Runtime
		dataDir := ""
		if deps.App != nil {
			rt = deps.App.RT
			dataDir = ResolveAppDataDir(deps.App)
		}
		backend = NewBackend(BackendDeps{RT: rt, DataDir: dataDir})
	}
	return &Desktop{
		Backend: backend,
		app:     deps.App,
		deps:    deps,
	}
}

func (d *Desktop) ui(ctx context.Context, fn func() error) (err error) {
	if d == nil || d.Backend == nil || d.rt == nil || d.app == nil {
		return ErrUIControllerUnavailable
	}
	if !d.rt.CallUI(ctx, func() { err = fn() }) {
		return UIDispatchErr(ctx)
	}
	return err
}

func (d *Desktop) runUI(ctx context.Context, fn func()) error {
	return d.ui(ctx, func() error {
		fn()
		return nil
	})
}

// Revert 在主线程采集除当前会话外正在运行的全部工作目录后，委托纯后端执行带运行锁保护的文件撤销。
func (d *Desktop) Revert(ctx context.Context, sid, path string) error {
	var running []string
	if err := d.runUI(ctx, func() { running = turnhost.RunningCWDs(d.app, sid) }); err != nil {
		return err
	}
	return d.Backend.revertWithRunningCWDs(ctx, sid, path, running)
}

// OnLetterSent 在同伴来信成功发出后经受控调度器通知主线程刷新聊天信号域。
func (d *Desktop) OnLetterSent(_ delivery.PeerLetter, _ delivery.LetterReceipt) {
	if d == nil || d.Backend == nil || d.rt == nil || d.app == nil {
		return
	}
	app := d.app
	d.rt.Dispatch(func() { app.Signals.Notify(kit.DomainChat) })
}

// LiveStatuses 在主线程汇总目标会话的运行态、工作树分支与待审批状态；主线程不可达时回落纯后端运行态查询。
func (d *Desktop) LiveStatuses(ctx context.Context, sessionIDs []string) map[string]capext.PeerLiveInfo {
	if len(sessionIDs) == 0 {
		return map[string]capext.PeerLiveInfo{}
	}
	if d == nil || d.Backend == nil {
		return map[string]capext.PeerLiveInfo{}
	}
	if d.rt == nil || d.app == nil {
		return d.Backend.LiveStatuses(ctx, sessionIDs)
	}
	out := make(map[string]capext.PeerLiveInfo, len(sessionIDs))
	if err := d.runUI(ctx, func() {
		for _, sid := range sessionIDs {
			v := d.app.Views[sid]
			info := capext.PeerLiveInfo{Running: v != nil && (v.Cancel != nil || v.Loading)}
			cwd := strings.TrimSpace(d.app.SessionCWD(sid))
			if ent := d.app.Workspace.WorkspaceCache[cwd]; ent != nil && ent.GitStatus.IsRepo {
				info.WorktreeBranch = strings.TrimSpace(ent.GitStatus.Branch)
			}
			if info.Running || info.WorktreeBranch != "" {
				out[sid] = info
			}
		}
		for _, pa := range d.app.AgentRuntime.Approvals {
			if pa == nil {
				continue
			}
			if sid := strings.TrimSpace(pa.Req.SessionID); slices.Contains(sessionIDs, sid) {
				info := out[sid]
				info.WaitingApproval = true
				info.WaitingReason = cmp.Or(
					info.WaitingReason,
					strings.TrimSpace(pa.Req.Title),
					strings.TrimSpace(pa.Req.Summary),
					strings.TrimSpace(pa.Req.ToolName),
				)
				out[sid] = info
			}
		}
	}); err != nil {
		return d.Backend.LiveStatuses(ctx, sessionIDs)
	}
	return out
}

// SteerSession 在主线程以插话（steer）模式向目标会话投递消息。
func (d *Desktop) SteerSession(ctx context.Context, sid, text string) error {
	return d.ui(ctx, func() error {
		if d.deps.SendToSession == nil {
			return ErrUIControllerUnavailable
		}
		_, err := d.deps.SendToSession(sid, text, commands.DeliverySteer)
		return err
	})
}

// DraftSession 在主线程更新目标会话输入框草稿（不切换窗口焦点）。
func (d *Desktop) DraftSession(ctx context.Context, sid, text string) error {
	return d.ui(ctx, func() error {
		if d.deps.ApplyComposerDraft == nil {
			return ErrUIControllerUnavailable
		}
		d.deps.ApplyComposerDraft(sid, text, false, nil)
		return nil
	})
}

// SendSession 在主线程以跟进（follow-up）模式向目标会话投递消息并返回轮次标识。
func (d *Desktop) SendSession(ctx context.Context, sid, text string) (turnID string, err error) {
	err = d.ui(ctx, func() error {
		if d.deps.SendToSession == nil {
			return ErrUIControllerUnavailable
		}
		turnID, err = d.deps.SendToSession(sid, text, commands.DeliveryFollowUp)
		return err
	})
	return turnID, err
}

// StopSession 在主线程中止目标会话正在运行的轮次。
func (d *Desktop) StopSession(ctx context.Context, sid string) error {
	return d.ui(ctx, func() error {
		if d.deps.StopSession == nil {
			return ErrUIControllerUnavailable
		}
		d.deps.StopSession(sid)
		return nil
	})
}

// CompactSession 在主线程为目标会话触发一次上下文压缩任务。
func (d *Desktop) CompactSession(ctx context.Context, sid, inst string) (any, error) {
	err := d.ui(ctx, func() error {
		if d.deps.CompactSession == nil {
			return ErrUIControllerUnavailable
		}
		d.deps.CompactSession(sid, inst)
		return nil
	})
	return map[string]any{"scheduled": err == nil, "sessionId": sid}, err
}

// ListProjects 在主线程复制并返回当前已登记的工作区项目列表快照。
func (d *Desktop) ListProjects(ctx context.Context) (out any, err error) {
	err = d.runUI(ctx, func() { out = slices.Clone(d.app.Projects) })
	return out, err
}

// LaunchSession 在会话库创建新会话记录并通知主线程重载列表；若附带初始提示词，
// 按是否存在可信 Steward 归属分别经 Steward.PostMessage 或 StartSession 启动首轮。
func (d *Desktop) LaunchSession(ctx context.Context, params json.RawMessage) (any, error) {
	if d == nil || d.Backend == nil {
		return nil, ErrUIControllerUnavailable
	}
	sum, prompt, steward, err := d.Backend.createSessionRecord(ctx, params)
	if err != nil {
		return nil, err
	}
	if d.rt != nil && d.deps.ReloadSessions != nil {
		d.rt.Dispatch(d.deps.ReloadSessions)
	}
	if prompt != "" {
		if steward != "" {
			if d.deps.Steward == nil {
				return sum, ErrUIControllerUnavailable
			}
			_, err = d.deps.Steward.PostMessage(ctx, steward, sum.ID, prompt, "")
		} else {
			_, err = d.StartSession(ctx, sum.ID, prompt)
		}
	}
	return sum, err
}

// StartSession 先核验目标会话存在于存储中，再经 SendSession 启动对话轮次。
func (d *Desktop) StartSession(ctx context.Context, sid, prompt string) (any, error) {
	if d == nil || d.Backend == nil {
		return nil, ErrUIControllerUnavailable
	}
	if d.store != nil {
		if _, err := d.store.Get(ctx, sid); err != nil {
			return nil, err
		}
	}
	turnID, err := d.SendSession(ctx, sid, prompt)
	return map[string]any{"started": err == nil, "sessionId": sid, "turnId": turnID}, err
}

// ListModels 在主线程读取并格式化当前可用的桌面模型目录（含外部引擎元数据）；未注入格式化器时回退纯后端供应商列表。
func (d *Desktop) ListModels(ctx context.Context) (out any, err error) {
	if d == nil || d.deps.FormatModels == nil {
		return d.Backend.ListModels(ctx)
	}
	err = d.runUI(ctx, func() { out = d.deps.FormatModels(d.app.Models) })
	return out, err
}

// PendingApproval 在主线程收集指定会话（或全部会话）当前挂起的审批与人工请求只读摘要。
func (d *Desktop) PendingApproval(ctx context.Context, sid string) (any, error) {
	out := make([]map[string]any, 0)
	err := d.runUI(ctx, func() {
		for _, pa := range d.app.AgentRuntime.Approvals {
			if pa == nil || (sid != "" && pa.Req.SessionID != sid) {
				continue
			}
			out = append(out, map[string]any{
				"id":        pa.Req.ID,
				"callId":    pa.Req.CallID,
				"sessionId": pa.Req.SessionID,
				"kind":      string(pa.Kind),
				"toolName":  pa.Req.ToolName,
				"title":     pa.Req.Title,
				"summary":   pa.Req.Summary,
				"expiresAt": pa.ExpiresAt.UTC().Format(time.RFC3339),
			})
		}
	})
	return out, err
}

// Complete 在主线程解析可用的直连 API 文本模型，并在后台协程执行无重试纯文本补全。
func (d *Desktop) Complete(ctx context.Context, req capext.ModelCompleteRequest) (capext.ModelCompleteResponse, error) {
	if d == nil || d.deps.ResolveTurnModel == nil || d.deps.RunTextCompletion == nil {
		return capext.ModelCompleteResponse{}, ErrNoModelConfigured
	}
	var (
		model   agent.Model
		modelID string
	)
	if err := d.runUI(ctx, func() {
		model, modelID = d.deps.ResolveTurnModel(req.Model)
	}); err != nil || model == nil {
		return capext.ModelCompleteResponse{}, cmp.Or(err, ErrNoModelConfigured)
	}
	text, inTok, outTok, err := d.deps.RunTextCompletion(ctx, model, req.System, req.Messages, req.MaxTokens)
	return capext.ModelCompleteResponse{
		Text:         text,
		Model:        modelID,
		InputTokens:  inTok,
		OutputTokens: outTok,
	}, err
}

// GenerateImage 在主线程解析生效的图像生成端点与 HTTP 客户端，并在后台执行受控参考图校验与落盘生成。
func (d *Desktop) GenerateImage(ctx context.Context, req capext.ModelImageRequest) (capext.ModelImageResponse, error) {
	if d == nil || d.deps.ResolveImageEndpoint == nil {
		return capext.ModelImageResponse{}, ErrNoImageModelConfigured
	}
	var (
		client                   *images.Client
		baseURL, apiKey, modelID string
	)
	if err := d.runUI(ctx, func() {
		baseURL, apiKey, modelID = d.deps.ResolveImageEndpoint(req.Model)
		if baseURL != "" && modelID != "" {
			client = images.NewClient(d.app.ProviderHTTPClient)
		}
	}); err != nil || client == nil {
		return capext.ModelImageResponse{}, cmp.Or(err, ErrNoImageModelConfigured)
	}
	mediaStore := sessionops.PluginMediaStore{DataDir: d.dataDir}
	return capext.ExecuteImageGeneration(ctx, req, client, baseURL, apiKey, modelID, sessionops.ImageGenMediaSessionID, mediaStore)
}

func (d *Desktop) queryOrOpenPlan(ctx context.Context, _, sid string, open bool) (json.RawMessage, error) {
	var plan *workflow.UnifiedPlan
	if err := d.runUI(ctx, func() {
		if strings.TrimSpace(sid) == "" {
			sid = d.app.ActiveSessionID()
		}
		if d.app.AgentRuntime.Workflow.Plans != nil {
			plan = d.app.AgentRuntime.Workflow.Plans.ActivePlan(sid)
		}
	}); err != nil {
		return nil, err
	}
	if plan == nil && d.store != nil && sid != "" {
		messages, err := d.store.Messages(ctx, sid)
		if err != nil {
			return nil, err
		}
		plan = workflow.LatestUnifiedPlan(messages)
	}
	if open && plan != nil {
		if d.deps.OpenPlanPanel == nil {
			return nil, ErrUIPlanPanelUnavailable
		}
		if err := d.runUI(ctx, func() {
			d.deps.OpenPlanPanel(sid, "", plan.Title, plan.PlanFile, plan.RenderMarkdown())
		}); err != nil {
			return nil, err
		}
	}
	return json.Marshal(map[string]any{
		"sessionId": sid,
		"plan":      plan,
		"opened":    open && plan != nil,
	})
}
