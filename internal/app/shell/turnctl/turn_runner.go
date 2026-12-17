// turn_runner.go 实现单轮对话执行驱动 StartTurn、续跑/截断重发、队列去插话与空闲压缩调度。
package turnctl

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	turnengine "plume/internal/plugin/engine"
)

// turnLaunchMeta 描述出队或打断启动本轮时附加的来源与打断语义，与 Delivery 正交避免误标 Synthetic。
type turnLaunchMeta struct {
	queueItemID     string
	cause           delivery.TurnCauseKind
	origin          string
	fromPlugin      string
	interruptedPrev bool
}

// StartTurn 拍齐主线程不可变快照并在 Runtime.Spawn 中启动单轮 Agent 执行，结果仅经 rt.Dispatch 回流主线程。
// 返回 true 表示本轮已通过启动守卫并进入执行；返回 false 表示被前置守卫拒绝（如文件撤销锁定中）。
func (t *Controller) StartTurn(view *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment) bool {
	return t.startTurnCore(view, text, images, isContinue, model, nil, turnLaunchMeta{}, fileRefs...)
}

func (t *Controller) rejectIfUndoing() bool {
	a := t.App
	if fc := a.AgentRuntime.Workflow.FileChanges; fc != nil && fc.Lock.IsUndoing() {
		reason := "正在退回文件变更，请稍候完成后再试"
		if strings.HasPrefix(strings.ToLower(locales.AppToastJump()), "jump") {
			reason = "Reverting file changes, please wait and try again"
		}
		a.PushToast(ui.Toast{Title: locales.FileUndoFailedToast(reason), Type: "error"})
		return true
	}
	return false
}

// turnLaunchSnapshot 聚合主线程发轮前一次性拍齐的不可变状态快照，供后台协程零竞态执行。
type turnLaunchSnapshot struct {
	rt                  *state.Runtime
	UpdateAndNotify     func(func())
	view                *state.SessionView
	user                *state.ChatMessage
	reply               *state.ChatMessage
	text                string
	displayText         string
	images              []llm.Content
	fileRefs            []llm.FileAttachment
	deliveryMeta        *session.RecordDeliveryMeta
	launchMeta          turnLaunchMeta
	isContinue          bool
	sessionID           string
	turnID              string
	turnModel           agent.Model
	modelSnap           state.ComposerModel
	modelPricingSnap    *llm.ModelPricing
	streamOpts          llm.StreamOptions
	titleModel          agent.Model
	titleProv           string
	titleModID          string
	titlePricing        *llm.ModelPricing
	wantAutoTitle       bool
	wantEngineAutoTitle bool
	titleText           string
	chosenEffortSnap    string
	newProjectID        string
	newCWD              string
	scopeSnap           workspace.Scope
	chatWSSnap          turnChatWorkspaceSnap
	sessionsSnap        []session.Summary
	basePermSnap        agent.PermissionMode
	defaultPermSnap     agent.PermissionMode
	permTightenedSnap   bool
	globalProjectSnap   project.GlobalSnapshot
	parentIDSnap        string
	isSubsessionSnap    bool
	isStewardedSnap     bool
	planModeSnap        bool
	panelContextSnap    string
	timeout             time.Duration
	draftAdoptTimeout   time.Duration
	worktreeCoord       *wt.Coordinator
	runWorktreeInit     func(ctx context.Context, req corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error)
	onWorktreeCWDChange func(sessionID, projectID, newCWD string)
	onTurnStarted       func(sessionID, parentID, cwd string)
	worktreeProjectID   string
	worktreeProjectRoot string
	worktreeSelected    *bool
}

func (t *Controller) startTurnCore(
	view *state.SessionView,
	text string,
	images []llm.Content,
	isContinue bool,
	model state.ComposerModel,
	deliveryMeta *session.RecordDeliveryMeta,
	launchMeta turnLaunchMeta,
	fileRefs ...llm.FileAttachment,
) bool {
	a := t.App
	if view == nil || view.Disposed || a.SessionList.PendingDeletes[view.Id] {
		return false
	}
	if t.rejectIfUndoing() {
		return false
	}
	// 只有通过启动守卫且写队列受理了出队操作，才能开始消费该消息。
	if launchMeta.queueItemID != "" && !t.RemoveQueueItemDB(view.Id, launchMeta.queueItemID) {
		return false
	}
	// 通过启动守卫后才消费唤醒来源，拒启时不能改变当前轮次的派生权限。
	switch launchMeta.cause {
	case delivery.CauseHuman:
		sessionops.MarkHumanTurnStart(a.RT, view.Id)
	case delivery.CauseReport:
		sessionops.MarkBackgroundWakeCause(a.RT, view.Id)
	}
	if view.Id != "" && a.RT != nil && a.RT.Agent != nil {
		// 主线程入口即刻抢占取消在途空闲压缩，封死创建后台协程前的竞态窗口。
		a.RT.Agent.DeliveryBus().CancelIdle(view.Id)
	}
	t.cancelRevealPump(view)
	t.flushTrailingReplyReveal(view)
	user, reply, displayText, wasFirstTurn := t.appendTurnMessagesOnUI(view, text, images, isContinue, model, deliveryMeta, launchMeta, fileRefs)
	ctx := t.armTurnCancelOnUI(view)
	snap := t.captureTurnLaunchSnapshot(view, user, reply, text, displayText, images, isContinue, wasFirstTurn, model, deliveryMeta, launchMeta, fileRefs)
	snap.turnID = t.nextTurnID(snap.sessionID)
	if snap.sessionID != "" {
		t.setActiveTurnID(snap.sessionID, snap.turnID)
	}
	snap.UpdateAndNotify = func(fn func()) {
		snap.rt.Dispatch(func() {
			fn()
			if len(a.SessionWindows) > 0 {
				if t.NotifyPopoutWindows != nil {
					t.NotifyPopoutWindows()
				} else {
					deskwin.NotifyPopoutWindows(a)
				}
			}
		})
	}
	snap.rt.Spawn(func() {
		t.runTurnInBackground(ctx, snap)
	})
	return true
}

func (t *Controller) appendTurnMessagesOnUI(
	view *state.SessionView,
	text string,
	images []llm.Content,
	isContinue bool,
	model state.ComposerModel,
	deliveryMeta *session.RecordDeliveryMeta,
	launchMeta turnLaunchMeta,
	fileRefs []llm.FileAttachment,
) (user, reply *state.ChatMessage, displayText string, wasFirstTurn bool) {
	a := t.App
	now := time.Now()
	wasFirstTurn = len(view.Messages) == 0 && !isContinue
	fromWelcome := view.Id == "" && wasFirstTurn
	if !isContinue {
		if len(fileRefs) > 0 {
			displayText = kit.StripInlineAttachmentBlocks(text)
		}
		if stripped := kit.StripTrailingInterfaceValues(text); displayText == "" && stripped != text {
			displayText = stripped
		}
		user = t.NewMessage(true, text, now)
		user.DisplayText = displayText
		user.Images = images
		user.FileRefs = append([]llm.FileAttachment(nil), fileRefs...)
		user.Delivery = deliveryMeta
		user.Origin = launchMeta.origin
		user.FromPlugin = launchMeta.fromPlugin
		if user.FromPlugin == "" && deliveryMeta != nil {
			user.FromPlugin = deliveryMeta.FromPlugin
		}
		user.Done = true
		if !fromWelcome {
			user.SentAt = now
		}
		view.Messages = append(view.Messages, user)
		if deliveryMeta == nil {
			a.AnchorTranscriptToSentMessageForSession(view, user.Id)
		} else {
			a.ResetTranscriptToLatestForSession(view)
		}
	}
	reply = t.NewMessage(false, "", now)
	reply.StartedAt = now
	reply.ModelID, reply.ThinkingOpen = model.ModelID, false
	view.LastStop = nil
	view.Messages = append(view.Messages, reply)
	a.Signals.Notify(kit.DomainChat, kit.DomainComposer)
	return user, reply, displayText, wasFirstTurn
}

func (t *Controller) armTurnCancelOnUI(view *state.SessionView) context.Context {
	a := t.App
	parentCtx := a.RT.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	view.Cancel = cancel
	a.SyncKeepAwake()
	if view.Id != "" {
		a.ClearPendingDoneNotify(view.Id)
		sidebarsess.SetSessionActivity(a, view.Id, state.ActivityNone)
	}
	return ctx
}

func collectTurnAllowedPaths(scope *workspace.Scope, view *state.SessionView, fileRefs []llm.FileAttachment) {
	allowedSet := map[string]bool{}
	addAllowed := func(p string) {
		c := filepath.Clean(p)
		if c != "" && c != "." && !allowedSet[c] {
			allowedSet[c] = true
			scope.AllowedPaths = append(scope.AllowedPaths, c)
		}
	}
	for _, ref := range fileRefs {
		if ref.Path != "" {
			addAllowed(ref.Path)
		}
	}
	if view == nil {
		return
	}
	for _, m := range view.Messages {
		for _, ref := range m.FileRefs {
			if ref.Path != "" {
				addAllowed(ref.Path)
			}
		}
	}
}

func (t *Controller) buildTurnStreamOptionsOnUI(model state.ComposerModel, activeEffort llm.ThinkingEffort) llm.StreamOptions {
	a, rt := t.App, t.App.RT
	supportsThinking, supportsImages := model.SupportsThinking, model.SupportsImages
	return llm.StreamOptions{
		Thinking:         llm.EffectiveThinking(activeEffort, supportsThinking, model.ThinkingOptions),
		SupportsThinking: &supportsThinking,
		SupportsImages:   &supportsImages,
		ThinkingOptions:  model.ThinkingOptions,
		RetrySource:      rt.RetryPolicy,
		Route:            model.Route,
		MediaDir:         deskmedia.MediaDir(a),
	}
}

func (t *Controller) captureTurnLaunchSnapshot(
	view *state.SessionView,
	user, reply *state.ChatMessage,
	text, displayText string,
	images []llm.Content,
	isContinue, wasFirstTurn bool,
	model state.ComposerModel,
	deliveryMeta *session.RecordDeliveryMeta,
	launchMeta turnLaunchMeta,
	fileRefs []llm.FileAttachment,
) turnLaunchSnapshot {
	a, rt := t.App, t.App.RT
	sessionID := view.Id
	a.SyncRuntimeConfig()
	activeEffort := a.ThinkingEffortForSession(sessionID)
	titleText := text
	if displayText != "" {
		titleText = displayText
	}
	newProjectID, newCWD := t.captureNewSessionProjectOnUI(sessionID)
	scopeSnap := sidebarproj.ScopeForSession(a, sessionID)
	chatWSSnap := captureTurnChatWorkspaceSnap(a, sessionID, newProjectID, scopeSnap)
	collectTurnAllowedPaths(&scopeSnap, view, fileRefs)
	basePermSnap := sessionops.ResolveSessionBasePermission(a, sessionID)
	_, permTightenedSnap, _ := t.EffectivePermissionFor(scopeSnap.CWD)
	globalProjectSnap := a.GlobalProjectSnapshot()
	globalProjectSnap.PermissionMode = string(basePermSnap)
	parentIDSnap, isSubsessionSnap, isStewardedSnap := "", false, a.AgentRuntime.Steward.Active
	if sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok {
			parentIDSnap, isSubsessionSnap = s.ParentID(), s.IsSubsession()
			if s.Steward != "" {
				isStewardedSnap = true
			}
			if s.RequireWorktree {
				scopeSnap.ExtraRoots = nil
			}
		}
	}
	wtProjID, wtProjRoot, wtSelected := t.captureWorktreeLaunchOnUI(sessionID, newProjectID, newCWD)
	snap := turnLaunchSnapshot{
		rt:                  rt,
		view:                view,
		user:                user,
		reply:               reply,
		text:                text,
		displayText:         displayText,
		images:              images,
		fileRefs:            fileRefs,
		deliveryMeta:        deliveryMeta,
		launchMeta:          launchMeta,
		isContinue:          isContinue,
		sessionID:           sessionID,
		turnModel:           t.createTurnModelIfNeeded(model),
		modelSnap:           model,
		modelPricingSnap:    sidebarsess.ResolveComposerModelPricing(a, t.SidebarSess, model),
		streamOpts:          t.buildTurnStreamOptionsOnUI(model, activeEffort),
		titleText:           titleText,
		chosenEffortSnap:    string(activeEffort),
		newProjectID:        newProjectID,
		newCWD:              newCWD,
		scopeSnap:           scopeSnap,
		chatWSSnap:          chatWSSnap,
		sessionsSnap:        append([]session.Summary(nil), a.Sessions...),
		basePermSnap:        basePermSnap,
		defaultPermSnap:     a.Prefs.ResolvedPermissionMode(),
		permTightenedSnap:   permTightenedSnap,
		globalProjectSnap:   globalProjectSnap,
		parentIDSnap:        parentIDSnap,
		isSubsessionSnap:    isSubsessionSnap,
		isStewardedSnap:     isStewardedSnap,
		planModeSnap:        turnhost.IsSessionPlanMode(a, sessionID),
		panelContextSnap:    t.captureWorkspacePanelContextOnUI(a, sessionID),
		timeout:             t.approvalTimeout(),
		draftAdoptTimeout:   t.draftAdoptWait(),
		worktreeCoord:       t.Worktree,
		runWorktreeInit:     t.RunWorktreeInit,
		onWorktreeCWDChange: t.OnWorktreeCWDChanged,
		onTurnStarted:       t.OnTurnStarted,
		worktreeProjectID:   wtProjID,
		worktreeProjectRoot: wtProjRoot,
		worktreeSelected:    wtSelected,
	}
	if wasFirstTurn {
		snap.titleModel, snap.titleProv, snap.titleModID, snap.titlePricing, snap.wantAutoTitle = t.ResolveAutoTitleTarget(sessionID, titleText, model)
		snap.wantEngineAutoTitle = !snap.wantAutoTitle && t.shouldStartEngineAutoTitle(sessionID, titleText, model)
	}
	return snap
}

func (t *Controller) captureNewSessionProjectOnUI(sessionID string) (newProjectID, newCWD string) {
	if sessionID != "" {
		return "", ""
	}
	if curProj := t.App.CurrentProject(); curProj != nil {
		return curProj.ID, curProj.Path
	}
	return "", ""
}

func (t *Controller) ensureTurnSessionAndWorktree(
	ctx context.Context,
	snap *turnLaunchSnapshot,
	curReply *state.ChatMessage,
) (string, bool) {
	store, turnAgent := snap.rt.Data.Store, snap.rt.Agent
	sessionID := snap.sessionID
	if sessionID == "" {
		summary, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID:      snap.newProjectID,
			CWD:            snap.newCWD,
			Model:          snap.modelSnap.Id,
			HarnessID:      snap.modelSnap.EngineMeta().HarnessID(),
			ThinkingEffort: snap.chosenEffortSnap,
		})
		if err != nil {
			snap.UpdateAndNotify(func() {
				if errors.Is(err, context.Canceled) || ctx.Err() != nil {
					t.FinishReply(snap.view, curReply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
					return
				}
				t.FinishReply(snap.view, curReply, agent.TurnResult{}, err)
			})
			return "", false
		}
		if ctx.Err() != nil {
			// 因为新会话尚未交接给 UI，取消后经脱离超时上下文回收孤儿空会话，删库失败一并上报并触发重读。
			delErr := store.DeleteOrphan(ctx, summary.ID)
			snap.UpdateAndNotify(func() {
				t.FinishReply(snap.view, curReply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
				t.finishOrphanDeletionOnUI(summary.ID, delErr)
			})
			return "", false
		}
		sessionID = summary.ID
		if snap.planModeSnap {
			_ = store.UpdateContext(context.WithoutCancel(ctx), sessionID, func(cur *session.ContextRecord) {
				cur.PlanMode = true
			})
		}
		if !t.adoptDraftForTurn(ctx, snap, summary, curReply) {
			return "", false
		}
		t.setActiveTurnID(sessionID, snap.turnID)
	}
	// 先让草稿绑定新会话，等待条和「查看终端」才能命中正在初始化的会话。
	if !t.prepareTurnWorkspaceForTurn(ctx, snap, store, sessionID, curReply) {
		return "", false
	}
	if ctx.Err() == nil && snap.wantAutoTitle && snap.titleModel != nil {
		t.StartAutoTitleAsync(snap.view, turnAgent, snap.titleModel, sessionID, snap.titleText, snap.titleProv, snap.titleModID, snap.titlePricing, snap.UpdateAndNotify)
	} else if ctx.Err() == nil && snap.wantEngineAutoTitle {
		t.StartEngineAutoTitleAsync(snap.view, sessionID, snap.titleText, snap.modelSnap, snap.UpdateAndNotify)
	}
	return sessionID, true
}

func (t *Controller) runTurnInBackground(ctx context.Context, snap turnLaunchSnapshot) {
	store, turnAgent := snap.rt.Data.Store, snap.rt.Agent
	curReply := snap.reply
	sessionID, ok := t.ensureTurnSessionAndWorktree(ctx, &snap, curReply)
	if !ok {
		return
	}

	// 发送前实时按目标会话目录的 `.plume/config.json` 计算收紧后的权限、个性化覆写与重试策略。
	prepareTurnChatWorkspace(&snap.scopeSnap, sessionID, snap.chatWSSnap)
	promptParentID := ""
	if snap.isSubsessionSnap {
		promptParentID = snap.parentIDSnap
	}
	effPerm, projTightened, promptCfg, retrySrc := ResolveTurnProjectConfigWithTightened(
		snap.rt,
		sessionID,
		promptParentID,
		snap.scopeSnap.CWD,
		snap.modelSnap.Name,
		snap.globalProjectSnap,
		snap.basePermSnap,
	)
	if effPerm == "" {
		effPerm = snap.defaultPermSnap
	}
	promptCfg.ReadOnly = snap.planModeSnap
	promptCfg.IsSubsession = snap.isSubsessionSnap
	promptCfg.IsStewarded = snap.isStewardedSnap
	sessionops.PopulateLineageScratchDirs(snap.rt.Data.ScratchMgr, store, snap.sessionsSnap, &snap.scopeSnap, sessionID, promptCfg.ScratchDir)
	sessionops.EnsureTurnCauseForStart(snap.rt, sessionID)
	snap.streamOpts.RetrySource = retrySrc
	snap.UpdateAndNotify(func() {
		if snap.onTurnStarted != nil {
			snap.onTurnStarted(sessionID, snap.parentIDSnap, snap.scopeSnap.CWD)
		}
	})
	endTurn := turnAgent.DeliveryBus().BeginTurn(sessionID)
	var endOnce sync.Once
	finishBusTurn := func() {
		endOnce.Do(func() {
			endTurn()
			sessionops.MarkTurnFinishedCause(snap.rt, sessionID)
			if snap.rt.Ext.Wakeups != nil && sessionID != "" {
				snap.rt.Ext.Wakeups.MarkTurnEnded(sessionID, "")
			}
		})
	}
	defer finishBusTurn()

	deps, req := t.buildTurnExecutionRequest(ctx, &snap, sessionID, &curReply, effPerm, projTightened, promptCfg)
	recomputePerm := t.buildTurnPermRecomputer(snap.rt, sessionID, promptParentID, snap.modelSnap.Name, snap.globalProjectSnap, snap.basePermSnap, snap.defaultPermSnap)
	res, err := t.executeTurn(ctx, store, turnAgent, snap.turnModel, snap.modelSnap, req, turnhost.BuildTurnCallbacks(deps), recomputePerm)
	// 先于主线程 FinishReply 归还总线世代，确保续发新轮或调度空闲压缩时总线已干净回到 StateIdle。
	finishBusTurn()
	persistedChatCWD, wsErr := finalizeTurnChatWorkspace(store, sessionID, snap.scopeSnap, snap.chatWSSnap)
	snap.UpdateAndNotify(func() {
		a := t.App
		state.CloseThinkingTimer(curReply)
		if snap.user != nil && res.UserSeq >= 0 {
			snap.user.Seq = res.UserSeq
		}
		if wsErr == nil && persistedChatCWD != "" {
			sessionops.ApplyPersistedChatWorkspace(a, sessionID, persistedChatCWD)
		}
		t.FinishReply(snap.view, curReply, res, err)
		if wsErr != nil {
			log.Printf("plume: finalize turn chat workspace failed for session %q: %v", sessionID, wsErr)
			if !snap.view.Disposed && a.Views[sessionID] == snap.view {
				a.PushToast(ui.Toast{Title: locales.AppHistoryUpdateFailedToast(wsErr.Error()), Type: "error"})
			}
		}
		turnhost.RecoverReviewingOnTurnEnd(a, sessionID)
		setproviders.HandleTurnProviderFailure(a, snap.modelSnap.ProviderID, err)
		if t.Sessions != nil {
			t.Sessions.ReloadSessions()
		}
	})
}

func (t *Controller) buildTurnExecutionRequest(
	ctx context.Context,
	snap *turnLaunchSnapshot,
	sessionID string,
	curReply **state.ChatMessage,
	effPerm agent.PermissionMode,
	projTightened bool,
	promptCfg agent.PromptConfig,
) (turnhost.CallbackDeps, agent.TurnRequest) {
	a := t.App
	deps := turnhost.CallbackDeps{
		App:                a,
		Host:               t.TurnHost,
		View:               snap.view,
		CurReply:           curReply,
		ModelID:            snap.modelSnap.ModelID,
		ScopeCWD:           snap.scopeSnap.CWD,
		SessionID:          sessionID,
		ApprovalTimeout:    snap.timeout,
		Update:             snap.rt.Dispatch,
		UpdateAndNotify:    snap.UpdateAndNotify,
		NewMessage:         t.NewMessage,
		MarkWaitingRetries: sessionops.MarkWaitingRetries,
		RecordRetryWaiting: sessionops.RecordRetryWaiting,
		RecordTouchedFile:  sessionops.RecordTouchedFile,
		OnSteeredRemoveItem: func(itemID string) {
			sessionops.RemoveQueueItemMemory(snap.view, itemID)
		},
	}
	effReadOnly := turnengine.ResolveEffectiveTurnReadOnly(ctx, snap.rt.Data.Store, snap.rt.Agent, sessionID, snap.planModeSnap)
	req := agent.TurnRequest{
		SessionID:           sessionID,
		TurnID:              snap.turnID,
		Text:                snap.text,
		DisplayText:         snap.displayText,
		Attachments:         snap.images,
		FileRefs:            snap.fileRefs,
		Delivery:            snap.deliveryMeta,
		Origin:              snap.launchMeta.origin,
		FromPlugin:          snap.launchMeta.fromPlugin,
		InterruptedPrev:     snap.launchMeta.interruptedPrev,
		PanelContext:        snap.panelContextSnap,
		Continue:            snap.isContinue,
		Options:             snap.streamOpts,
		Scope:               snap.scopeSnap,
		Permission:          effPerm,
		PermissionTightened: snap.permTightenedSnap || projTightened || effPerm != snap.basePermSnap,
		Prompt:              promptCfg,
		WindowTokens:        snap.modelSnap.ContextTokens,
		Waiters:             snap.rt.Collab.Waiters,
		Approver:            turnhost.WrapExtensionsApprover(snap.rt, sessionID, snap.scopeSnap, effPerm, effReadOnly, turnhost.BuildApprover(deps)),
		HumanRequester:      turnhost.BuildHumanRequester(a, t.TurnHost, sessionID),
		LaunchPlanSession:   turnhost.BuildPlanSessionLauncher(a, t.TurnHost, t.StartTurn),
		OnPlanApproved: func(enableAuto bool) {
			snap.UpdateAndNotify(func() {
				a.AgentRuntime.Workflow.EnsureInit()
				a.AgentRuntime.Workflow.PlanModeBySess[sessionID] = false
				targetCWD := a.SessionCWD(sessionID)
				if targetCWD == "" {
					targetCWD = snap.scopeSnap.CWD
				}
				effMode, tightened, _ := t.EffectivePermissionFor(targetCWD)
				if enableAuto && !tightened && !projTightened && effMode == agent.PermissionAsk && !a.IsStewardActiveNow() {
					sessionops.SetSessionPermissionOverride(a, sessionID, agent.PermissionAuto)
				}
			})
		},
		ProviderID:     snap.modelSnap.ProviderID,
		ModelID:        snap.modelSnap.ModelID,
		Pricing:        snap.modelPricingSnap,
		ConsumeSteered: t.buildSteerRevealConsumer(ctx, snap, sessionID, curReply),
		RemoveQueueItem: func(itemID string) {
			t.RemoveQueueItemDB(sessionID, itemID)
		},
	}
	return deps, req
}

// NotifyQueueChanged 通知主窗口与所有独立会话弹出窗口重绘排队条。
func (t *Controller) NotifyQueueChanged() {
	t.App.Signals.Notify(kit.DomainChat, kit.DomainComposer)
	deskwin.NotifyPopoutWindows(t.App)
	if t.App.RT != nil && t.App.RT.HasDispatch() {
		t.App.RT.Dispatch(func() {})
	}
}

// ScheduleIdleCompactionForView 在本轮正常结束且队列为空时，检查上下文水位并调度热缓存空闲 L1 自动分叉压缩。
func (t *Controller) ScheduleIdleCompactionForView(view *state.SessionView) {
	a := t.App
	if view == nil || view.Id == "" || view.Disposed || view.Cancel != nil || view.Compacting || len(view.Queue) > 0 || len(view.Messages) <= 6 || a.RT == nil || a.RT.Agent == nil {
		return
	}
	mdl, ok := a.ModelForSession(view.Id)
	if !ok || !mdl.EngineMeta().SupportsIdleCompaction() {
		return
	}
	used := 0
	if info, ok := chatcomposer.ContextUsageForSession(a, t.ChatComposer, view.Id); ok {
		used = info.UsedTokens
	} else if view.ContextEstimate != nil {
		e := view.ContextEstimate
		used = e.SystemPrompt + e.Conventions + e.Memory + e.Tools + e.MCPTools + e.Subagents + e.Plugins + e.Skills + e.Messages
	}
	pricing := sidebarsess.ResolveComposerModelPricing(a, t.SidebarSess, mdl)
	if !turnhost.ShouldScheduleIdleCompaction(mdl.ContextTokens, used, pricing) {
		return
	}
	turnhost.ScheduleIdleCompaction(turnhost.IdleCompactDeps{
		App: a, View: view, Agent: a.RT.Agent, RunCompact: t.buildCompactFunc(view.Id, mdl),
		WindowTokens: mdl.ContextTokens, UsedTokens: used, Pricing: pricing, Update: a.RT.DispatchFn(),
	})
}
