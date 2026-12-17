// Package turnctl 负责单轮对话执行、草稿转正与回复收尾、排队与插话调度以及基于 Runtime.DBWriter 的队列写盘。
// controller.go 定义轮次控制器入口、项目权限/模型配置解析、压缩与消息构造辅助函数。
package turnctl

import (
	"cmp"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
	turnengine "plume/internal/plugin/engine"
)

// DefaultApprovalTimeout 是审批卡默认超时自动拒绝时长。
const DefaultApprovalTimeout = 5 * time.Minute

// defaultDraftAdoptTimeout 是首轮建库后等待主线程接管草稿会话与面板归属的默认超时上限。
const defaultDraftAdoptTimeout = 2 * time.Second

// Controller 封装无窗口依赖的轮次与发送队列核心状态机。
type Controller struct {
	App                         *state.App
	Sessions                    *sessionctl.Controller
	SidebarSess                 *sidebarsess.Host
	ChatComposer                *chatcomposer.Host
	TurnHost                    *turnhost.Host
	Worktree                    *wt.Coordinator
	RunWorktreeInit             func(ctx context.Context, req corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error)
	OnWorktreeCWDChanged        func(sessionID, projectID, newCWD string)
	WakeCollabSession           func(sessionID string)
	HasPluginSlashCommand       func(name string) bool
	ExecutePluginSlashCommand   func(sessionID, name, args string) bool
	HasPluginDollarCommand      func(name string) bool
	ExecutePluginDollarCommand  func(sessionID, name, args string) bool
	OnSessionOpened             func(sessionID string)
	AdoptDraftPanel             func(newSessionID string)
	SnapshotWorkspacePanelState func(sessionID string) turnhost.WorkspacePanelStateSnapshot
	SnapshotBrowserPanelContext func(sessionID string) []turnhost.BrowserPanelTabSnapshot
	ResolveComposerModelPricing func(model state.ComposerModel) *llm.ModelPricing
	NotifyPopoutWindows         func()
	OnTurnStarted               func(sessionID, parentID, cwd string)
	OnTurnFinished              func(sessionID, outcome string)
	ApprovalTimeout             time.Duration
	draftAdoptTimeout           time.Duration
	EngineRunner                turnengine.Runner
	activeEngines               sync.Map
	activeTurnIDs               sync.Map
	turnSeq                     atomic.Uint64
	pendingTransfers            sync.Map

	engineOnce      sync.Once
	sessionSyncOnce sync.Once
	resets          *turnengine.ResetTracker
	barrier         *turnengine.SessionSyncBarrier
}

// New 构造轮次控制器。
func New(app *state.App, sessions *sessionctl.Controller) *Controller {
	return &Controller{
		App:             app,
		Sessions:        sessions,
		ApprovalTimeout: DefaultApprovalTimeout,
	}
}

func (t *Controller) approvalTimeout() time.Duration {
	if t.ApprovalTimeout > 0 {
		return t.ApprovalTimeout
	}
	return DefaultApprovalTimeout
}

func (t *Controller) resolveModelPricing(model state.ComposerModel) *llm.ModelPricing {
	if t != nil && t.ResolveComposerModelPricing != nil {
		return t.ResolveComposerModelPricing(model)
	}
	return sidebarsess.ResolveComposerModelPricing(t.App, t.SidebarSess, model)
}

func (t *Controller) draftAdoptWait() time.Duration {
	if t.draftAdoptTimeout > 0 {
		return t.draftAdoptTimeout
	}
	return defaultDraftAdoptTimeout
}

// NewMessage 在主线程分配单调递增的消息 ID 并构造初始气泡状态。
func (t *Controller) NewMessage(mine bool, text string, at time.Time) *state.ChatMessage {
	t.App.NextMsgID++
	return &state.ChatMessage{Id: t.App.NextMsgID, Seq: -1, Mine: mine, Text: text, CreatedAt: at, ThinkingPinned: true}
}

// EffectivePermissionFor 按目标工作目录解析项目分层收紧后的实际权限档位，避免后台/分屏会话串读 CurrentID 权限。
func (t *Controller) EffectivePermissionFor(cwd string) (mode agent.PermissionMode, tightened bool, warnings []string) {
	a := t.App
	global := a.Prefs.ResolvedPermissionMode()
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return global, false, nil
	}
	cfg := sidebarproj.EffectiveProjectConfigFor(a, cwd)
	eff, tight := project.EffectivePermission(string(global), cfg.PermissionMode)
	return agent.NormalizePermissionMode(agent.PermissionMode(eff)), tight, cfg.Warnings
}

// ResolveTurnProjectConfigWithTightened 检测目标目录的项目配置是否收紧了权限（仅依赖并发安全的 *state.Runtime 与值快照）。
func ResolveTurnProjectConfigWithTightened(
	rt *state.Runtime,
	sessionID, parentID, cwd, modelName string,
	globalSnap project.GlobalSnapshot,
	basePerm agent.PermissionMode,
) (agent.PermissionMode, bool, agent.PromptConfig, func() llm.RetryPolicy) {
	effPerm := basePerm
	tightened := false
	inst := globalSnap.CustomInstructions
	tone := prompt.NormalizeTone(globalSnap.Tone)
	var retryOverride *project.RetryPolicyConfig

	if cwd = strings.TrimSpace(cwd); cwd != "" {
		cfg := project.LoadProjectConfigWithGlobal(cwd, globalSnap)
		eff, tight := project.EffectivePermission(string(basePerm), cfg.PermissionMode)
		effPerm = agent.NormalizePermissionMode(agent.PermissionMode(eff))
		tightened = tight
		if !tightened && basePerm == agent.PermissionAsk {
			probeSnap := globalSnap
			probeSnap.PermissionMode = project.PermAuto
			if _, autoTight := project.EffectivePermission(project.PermAuto, project.LoadProjectConfigWithGlobal(cwd, probeSnap).PermissionMode); autoTight {
				tightened = true
			}
		}
		if p := cfg.Effective.Personalization; p != nil {
			if p.CustomInstructions != nil {
				inst = *p.CustomInstructions
			}
			if p.Tone != nil {
				tone = prompt.NormalizeTone(*p.Tone)
			}
		}
		retryOverride = cfg.Effective.RetryPolicy
	}

	scratchDir := ""
	if rt != nil && rt.Data != nil && rt.Data.ScratchMgr != nil && sessionID != "" {
		if dir, err := rt.Data.ScratchMgr.SessionDir(sessionID); err == nil {
			scratchDir = dir
		}
	}
	promptCfg := agent.PromptConfig{
		Tone:               tone,
		CustomInstructions: inst,
		ScratchDir:         scratchDir,
		ModelName:          modelName,
		ParentID:           parentID,
	}
	retrySource := rt.RetryPolicy
	if retryOverride != nil {
		baseFn := rt.RetryPolicy
		ov := retryOverride
		retrySource = func() llm.RetryPolicy {
			return state.ApplyProjectRetryPolicy(baseFn(), ov)
		}
	}
	return effPerm, tightened, promptCfg, retrySource
}

// ResolveTurnProjectConfig 根据会话工作区加载完整项目级覆写，返回收紧后的权限模式、Prompt 个性化配置与动态重试策略源。
func (t *Controller) ResolveTurnProjectConfig(
	sessionID, parentID, cwd, modelName string,
	globalSnap project.GlobalSnapshot,
	globalPerm agent.PermissionMode,
) (agent.PermissionMode, agent.PromptConfig, func() llm.RetryPolicy) {
	effPerm, _, promptCfg, retrySrc := ResolveTurnProjectConfigWithTightened(t.App.RT, sessionID, parentID, cwd, modelName, globalSnap, globalPerm)
	return effPerm, promptCfg, retrySrc
}

// ResolveAutoTitleTarget 按独立 TitleModel 偏好解析标题生成目标模型；
// 若用户显式配置了独立标题模型但该模型当前不可用，记录警告日志并跳过生成，绝不静默回退到昂贵主模型。
func (t *Controller) ResolveAutoTitleTarget(sessionID, text string, mainModel state.ComposerModel) (agent.Model, string, string, *llm.ModelPricing, bool) {
	a := t.App
	trimmed := strings.TrimSpace(text)
	if !a.Prefs.AutoTitleEnabled() || !workflow.ShouldGenerateTitle(trimmed) {
		return nil, "", "", nil, false
	}
	if strings.HasPrefix(trimmed, delivery.DeliveredHeader) || strings.HasPrefix(trimmed, "<env>") || strings.HasPrefix(trimmed, "<system-update>") {
		return nil, "", "", nil, false
	}
	if sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok && s.SessionKind() != session.SessionKindTop {
			return nil, "", "", nil, false
		}
	}
	target := mainModel
	if prefID := strings.TrimSpace(a.Prefs.TitleModel); prefID != "" {
		idx := a.ModelIndexByID(prefID)
		if idx < 0 {
			log.Printf("plume: configured titleModel %q is unavailable; skipping auto-title without fallback", prefID)
			return nil, "", "", nil, false
		}
		target = a.Models[idx]
	}
	if !target.EngineMeta().CanDirectAPI() {
		return nil, "", "", nil, false
	}
	return setproviders.CreateTurnModel(a, target), target.ProviderID, target.ModelID, sidebarsess.ResolveComposerModelPricing(a, t.SidebarSess, target), true
}

// ExecuteBuiltinCompact 对当前会话执行 /compact 压缩并清空输入框。
func (t *Controller) ExecuteBuiltinCompact(note string, setText func(string)) {
	t.ExecuteCompactForSession(t.App.CurrentID, note, func() { chatcomposer.ClearComposerDraft(t.App, t.ChatComposer, setText) }, nil)
}

// ExecuteCompactForSession 对指定会话经统一 TurnEngine 执行上下文压缩。
func (t *Controller) ExecuteCompactForSession(sessionID, note string, clearDraft func(), pushToast func(ui.Toast)) {
	turnhost.ExecuteCompactForSession(t.App, t.TurnHost, sessionID, note, t.buildCompactFunc, clearDraft, pushToast)
}

// TruncateAndRunTurn 从指定消息序号截断历史并原位启动新一轮对话。
func (t *Controller) TruncateAndRunTurn(view *state.SessionView, fromSeq int, text string, images []llm.Content, model state.ComposerModel, fileRefs ...llm.FileAttachment) {
	ctx := context.Background()
	if t.App != nil && t.App.RT != nil && t.App.RT.LifeCtx != nil {
		ctx = t.App.RT.LifeCtx
	}
	sessionops.TruncateAndRunTurnWithHook(t.App, view, fromSeq, text, images, model, t.StartTurn, func(sid string) {
		t.HandleEngineSessionTruncated(ctx, sid)
	}, fileRefs...)
}

// ContinueCurrent 接着当前会话中断或失败的回复继续生成，不新增用户气泡。
func (t *Controller) ContinueCurrent() {
	t.ContinueSession(t.App.CurrentID)
}

// ContinueSession 接着指定会话中断或失败的回复继续生成。
func (t *Controller) ContinueSession(sessionID string) {
	sessionops.ContinueSession(t.App, sessionID, t.StartTurn)
}

// CarryOnSession 以界面合成续跑指令接着指定会话继续执行，不画成用户气泡。
func (t *Controller) CarryOnSession(sessionID, prompt string) {
	sessionops.CarryOnSession(t.App, sessionID, prompt, t.StartTurn)
}

// RetryLastTurn 从当前会话最近一条用户消息重新发出。
func (t *Controller) RetryLastTurn() {
	t.RetryLastTurnFor(t.App.CurrentID)
}

// RetryLastTurnFor 从指定会话最近一条用户消息重新发出。
func (t *Controller) RetryLastTurnFor(sessionID string) {
	sessionops.RetryLastTurnFor(t.App, sessionID, t.TruncateAndRunTurn)
}

func (t *Controller) buildTurnPermRecomputer(
	rt *state.Runtime,
	sessionID, parentID, modelName string,
	globalSnap project.GlobalSnapshot,
	basePerm, defaultPerm agent.PermissionMode,
) func(cwd string) (agent.PermissionMode, bool) {
	return func(cwd string) (agent.PermissionMode, bool) {
		rePerm, reTight, _, _ := ResolveTurnProjectConfigWithTightened(rt, sessionID, parentID, cwd, modelName, globalSnap, basePerm)
		if rePerm == "" {
			rePerm = defaultPerm
		}
		return rePerm, reTight || rePerm != basePerm
	}
}

func (t *Controller) createTurnModelIfNeeded(model state.ComposerModel) agent.Model {
	if !model.EngineMeta().CanDirectAPI() {
		return nil
	}
	return setproviders.CreateTurnModel(t.App, model)
}

func generateAutoTitle(
	ctx context.Context,
	fallbackStore *session.Store,
	k *agent.Kernel,
	model agent.Model,
	sid, firstText, providerID, modelID string,
	pricing *llm.ModelPricing,
) (session.Summary, bool, error) {
	store := fallbackStore
	var recordSpend workflow.TitleSpendRecorder
	if k != nil {
		if k.Store() != nil {
			store = k.Store()
		}
		recordSpend = func(rctx context.Context, rsid, rprov, rmdl string, rpr *llm.ModelPricing, reply llm.Message) {
			_ = k.RecordSpend(rctx, agent.SpendRecordFromReply(rsid, rprov, rmdl, rpr, reply))
		}
	}
	return workflow.GenerateTitleWithMeta(ctx, store, model, sid, firstText, providerID, modelID, pricing, recordSpend)
}

func (t *Controller) captureWorktreeLaunchOnUI(sessionID, newProjectID, newCWD string) (projID, projRoot string, selected *bool) {
	a := t.App
	if sessionID == "" {
		projID, projRoot = newProjectID, newCWD
		if t.Worktree != nil && projID != "" {
			sel := t.Worktree.ConsumePickForProject(projID)
			selected = &sel
			if sel {
				a.Signals.Notify(kit.DomainOverlays, kit.DomainComposer)
			}
		}
		return projID, projRoot, selected
	}
	if s, ok := a.FindSession(sessionID); ok && strings.TrimSpace(s.ProjectID) != "" {
		projID = strings.TrimSpace(s.ProjectID)
	} else if t.Worktree != nil {
		if wsSnap, ok := t.Worktree.SnapshotOf(sessionID); ok {
			projID = strings.TrimSpace(wsSnap.Record.Project)
		}
	}
	if projID != "" {
		if proj, _ := a.FindProject(projID); proj != nil {
			projRoot = proj.Path
		}
	}
	return projID, projRoot, nil
}

func (t *Controller) prepareTurnWorkspaceForTurn(
	ctx context.Context,
	snap *turnLaunchSnapshot,
	store *session.Store,
	sessionID string,
	curReply *state.ChatMessage,
) bool {
	wsReq := wt.TurnWorkspaceRequest{
		SessionID:        sessionID,
		ProjectID:        snap.worktreeProjectID,
		ProjectRoot:      snap.worktreeProjectRoot,
		FallbackCWD:      snap.scopeSnap.CWD,
		IsNewSession:     snap.sessionID == "",
		WorktreeSelected: snap.worktreeSelected,
	}
	if store != nil && sessionID != "" {
		if sum, sErr := store.Get(ctx, sessionID); sErr == nil && sum.RequireWorktree {
			wsReq.RequireWorktree = true
			snap.scopeSnap.ExtraRoots = nil
		}
	}
	if snap.runWorktreeInit != nil {
		initFn, projID := snap.runWorktreeInit, snap.worktreeProjectID
		wsReq.RunInit = func(initCtx context.Context, worktreePath, projectRoot string) error {
			_, initErr := initFn(initCtx, corescripts.WorktreeInitRequest{
				SessionID: sessionID, ProjectID: projID, ProjectRoot: projectRoot, WorktreePath: worktreePath,
			})
			return initErr
		}
	}
	wsRes, updatedSum, err := sessionops.PrepareTurnWorkspace(ctx, snap.worktreeCoord, store, wsReq)
	newCWD := strings.TrimSpace(wsRes.CWD)
	dirChanged := !errors.Is(err, context.Canceled) && (wsRes.Created || wsRes.Restored || wsRes.FellBack) && newCWD != ""
	if updatedSum != nil || dirChanged {
		targetProjID := cmp.Or(strings.TrimSpace(snap.worktreeProjectID), strings.TrimSpace(wsRes.Record.Project))
		var (
			updatedCopy session.Summary
			hasUpdated  = updatedSum != nil
		)
		if hasUpdated {
			updatedCopy = *updatedSum
			// 仅当目录落库成功时采用数据库返回的真实项目归属，失败时严禁伪造摘要。
			targetProjID = strings.TrimSpace(updatedCopy.ProjectID)
			if newCWD == "" {
				newCWD = strings.TrimSpace(updatedCopy.CWD)
			}
		}
		expectedProjID := strings.TrimSpace(snap.worktreeProjectID)
		snap.UpdateAndNotify(func() {
			if snap.view != nil && (snap.view.Disposed || (t.App.Views != nil && t.App.Views[sessionID] != nil && t.App.Views[sessionID] != snap.view)) {
				return
			}
			curSum, exists := t.App.FindSession(sessionID)
			if !exists || curSum.Archived || strings.TrimSpace(curSum.ProjectID) != expectedProjID || (curSum.CWD != wsReq.FallbackCWD && curSum.CWD != newCWD) {
				return
			}
			if hasUpdated {
				persistedProj, persistedCWD := strings.TrimSpace(updatedCopy.ProjectID), strings.TrimSpace(updatedCopy.CWD)
				t.App.PatchSessionSummary(sessionID, func(row *session.Summary) {
					if persistedProj != "" {
						row.ProjectID = persistedProj
					}
					if persistedCWD != "" {
						row.CWD = persistedCWD
					}
				})
			}
			if newCWD != "" && snap.onWorktreeCWDChange != nil {
				snap.onWorktreeCWDChange(sessionID, targetProjID, newCWD)
			}
			t.App.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
		})
	}
	if err != nil {
		snap.UpdateAndNotify(func() {
			t.App.Signals.Notify(kit.DomainSidebar, kit.DomainComposer, kit.DomainOverlays)
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				t.FinishReply(snap.view, curReply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
				return
			}
			t.FinishReply(snap.view, curReply, agent.TurnResult{}, err)
		})
		return false
	}
	if newCWD != "" {
		snap.scopeSnap.CWD = newCWD
	}
	return true
}
