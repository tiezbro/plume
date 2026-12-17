// plan_mode.go 编排 /plan 斜杠命令、计划面板打开与顶层会话/草稿的计划模式开关持久化。
package turnhost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"strings"

	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	panelplan "plume/internal/app/panel/plan"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// PersistSessionContextAsync 将 sessions.context 更新提交到 Runtime.DBWriter 串行队列，保证写盘严格 FIFO 保序与退出排空。
func PersistSessionContextAsync(rt *state.Runtime, sessionID string, mutate func(*session.ContextRecord)) {
	if rt == nil || rt.Data == nil || rt.Data.Store == nil || sessionID == "" || mutate == nil {
		return
	}
	store := rt.Data.Store
	task := func() {
		if err := store.UpdateContext(context.Background(), sessionID, mutate); err != nil {
			log.Printf("plume: persist session context failed for %q: %v", sessionID, err)
		}
	}
	if rt.Data.DBWriter != nil {
		rt.Data.DBWriter.Submit(task)
		return
	}
	rt.Spawn(task)
}

// IsSessionPlanMode 返回当前会话（或未建会话草稿）是否处于计划模式。
func IsSessionPlanMode(a *state.App, sessionID string) bool {
	if a == nil {
		return false
	}
	a.AgentRuntime.Workflow.EnsureInit()
	if sessionID == "" {
		return a.AgentRuntime.Workflow.PlanDraftMode
	}
	return a.AgentRuntime.Workflow.PlanModeBySess[sessionID]
}

// SetSessionPlanMode 设置并持久化指定会话（或未建会话草稿）的计划模式开关；子会话静默忽略。
func SetSessionPlanMode(a *state.App, sessionID string, on bool) {
	if a == nil {
		return
	}
	if sessionID != "" {
		if sum, ok := a.FindSession(sessionID); ok && sum.IsSubsession() {
			return
		}
	}
	a.AgentRuntime.Workflow.EnsureInit()
	if sessionID == "" {
		a.AgentRuntime.Workflow.PlanDraftMode = on
		notifyDomains(a, kit.DomainComposer, kit.DomainChat)
		return
	}
	a.AgentRuntime.Workflow.PlanModeBySess[sessionID] = on
	a.AgentRuntime.Workflow.PlanModeRev[sessionID]++
	notifyDomains(a, kit.DomainComposer, kit.DomainChat)
	PersistSessionContextAsync(a.RT, sessionID, func(cur *session.ContextRecord) {
		cur.PlanMode = on
	})
}

// TogglePlanModeFor 切换指定会话（空 ID 表示未建会话草稿）的计划模式，并给出轻提示。
func TogglePlanModeFor(a *state.App, sessionID string) {
	if a == nil {
		return
	}
	if sessionID != "" {
		if sum, ok := a.FindSession(sessionID); ok && sum.IsSubsession() {
			a.PushToast(ui.Toast{Title: locales.PlanModeSubsessionDenied()})
			return
		}
	}
	next := !IsSessionPlanMode(a, sessionID)
	SetSessionPlanMode(a, sessionID, next)
	if next {
		a.PushToast(ui.Toast{Title: locales.PlanModeEnabledToast()})
	} else {
		a.PushToast(ui.Toast{Title: locales.PlanModeDisabledToast()})
	}
}

// ExecuteSlashPlan 对当前活跃会话执行 `/plan` 或 `/plan <任务>`。
func ExecuteSlashPlan(
	a *state.App,
	rest string,
	setText func(string),
	clearDraft func(setText func(string)),
	sendRest func(text string),
) {
	if a == nil {
		return
	}
	ExecuteSlashPlanFor(a, a.CurrentID, rest, setText, clearDraft, sendRest)
}

// ExecuteSlashPlanFor 对指定会话执行 `/plan` 或 `/plan <任务>`：无参仅切换并清空草稿；带任务时强开计划模式并立即发送任务。
func ExecuteSlashPlanFor(
	a *state.App,
	sessionID string,
	rest string,
	setText func(string),
	clearDraft func(setText func(string)),
	sendRest func(text string),
) {
	if a == nil {
		return
	}
	if sessionID != "" {
		if sum, ok := a.FindSession(sessionID); ok && sum.IsSubsession() {
			a.PushToast(ui.Toast{Title: locales.PlanModeSubsessionDenied()})
			return
		}
	}
	task := strings.TrimSpace(rest)
	if task == "" {
		TogglePlanModeFor(a, sessionID)
		if clearDraft != nil {
			clearDraft(setText)
		}
		return
	}
	SetSessionPlanMode(a, sessionID, true)
	if sendRest != nil {
		sendRest(task)
	}
}

// BuildPlanSessionLauncher 构造「在新会话中执行计划」启动器；任一步失败均返回 error 且绝不在原会话续跑。
func BuildPlanSessionLauncher(
	a *state.App,
	h *Host,
	startTurn sessionops.StartTurnFn,
) workflow.PlanSessionLauncher {
	return func(ctx context.Context, req workflow.PlanHandoffRequest) (string, error) {
		if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil || !a.RT.HasDispatch() || startTurn == nil {
			return "", fmt.Errorf("plan handoff host unavailable")
		}
		rt := a.RT
		store := rt.Data.Store
		src, err := store.Get(ctx, req.SourceSessionID)
		if err != nil {
			return "", err
		}
		title := strings.TrimSpace(req.Title)
		reqModelID := strings.TrimSpace(req.ModelID)
		chosenModelID := cmp.Or(reqModelID, strings.TrimSpace(src.Model))
		wantHarnessID := ""
		if reqModelID == "" || reqModelID == strings.TrimSpace(src.Model) {
			wantHarnessID = strings.TrimSpace(src.HarnessID)
		}
		toolCallID := strings.TrimSpace(req.ToolCallID)
		if toolCallID == "" {
			toolCallID = latestSubmitPlanCallID(ctx, store, src.ID)
		}
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID:                  src.ProjectID,
			CWD:                        src.CWD,
			Title:                      title,
			TitleEdited:                title != "",
			Model:                      chosenModelID,
			HarnessID:                  wantHarnessID,
			ThinkingEffort:             src.ThinkingEffort,
			SpawnedFrom:                &session.SpawnedFromInfo{SessionID: src.ID, ToolCallID: toolCallID, ReportBack: true},
			AllowReportWithoutToolCall: toolCallID == "",
		})
		if err != nil {
			return "", err
		}
		// CallUI 保证排队期取消的回调永不执行，已经取得提交权的回调完成后再判断是否补偿。
		var handoffErr error
		if !rt.CallUI(ctx, func() {
			handoffErr = startPlanHandoff(a, h, startTurn, src, created, req.Prompt)
		}) {
			handoffErr = cmp.Or(ctx.Err(), context.Canceled)
		}
		if handoffErr == nil {
			return created.ID, nil
		}
		delErr := store.DeleteOrphan(ctx, created.ID)
		rt.Dispatch(func() {
			if delErr != nil {
				a.PushToast(ui.Toast{Title: locales.AppHistoryUpdateFailedToast(delErr.Error()), Type: "error"})
			}
			if a.Host.ReloadSessions != nil {
				a.Host.ReloadSessions()
			}
		})
		if delErr != nil {
			return "", errors.Join(handoffErr, fmt.Errorf("delete orphan handoff session %s: %w", created.ID, delErr))
		}
		return "", handoffErr
	}
}

func startPlanHandoff(a *state.App, h *Host, startTurn sessionops.StartTurnFn, src, created session.Summary, prompt string) error {
	rt := a.RT
	chosenModelID, wantHarnessID := created.Model, created.HarnessID
	model, ok := resolveHandoffModel(a, chosenModelID, wantHarnessID)
	if !ok && (wantHarnessID != "" || chosenModelID != "") {
		return fmt.Errorf("plan handoff bound engine/model unavailable (harness=%q model=%q); refusing silent fallback", wantHarnessID, chosenModelID)
	}
	// 继承原会话审批档位，确保外部引擎与权限模式完整带入新执行会话。
	inheritedPerm := sessionops.ResolveSessionBasePermission(a, src.ID)
	view, createdView := a.EnsureSessionView(created.ID)
	if view == nil {
		return fmt.Errorf("plan handoff session view unavailable for %q", created.ID)
	}
	prevPerm := view.PermOverride
	view.PermOverride = inheritedPerm
	a.InsertSessionSummary(created, 0)
	rollbackUI := func(forgetReport bool) {
		if forgetReport && rt.Collab != nil && rt.Collab.SpawnedReports() != nil {
			rt.Collab.SpawnedReports().ForgetSession(created.ID)
		}
		if createdView {
			view.Disposed = true
			a.DetachSessionView(created.ID, view)
		} else {
			view.PermOverride = prevPerm
		}
		a.RemoveSessionSummaries(map[string]bool{created.ID: true})
	}
	if !ok {
		model, ok = a.ModelForSession(created.ID)
	}
	if !ok {
		model, ok = a.ActiveModel()
	}
	if !ok {
		rollbackUI(false)
		return fmt.Errorf("no available model for handoff session")
	}
	resolvedHarness := cmp.Or(composerModelHarnessID(model), wantHarnessID)
	needModelSync := model.Id != "" && created.Model != model.Id
	needHarnessSync := resolvedHarness != "" && created.HarnessID != resolvedHarness
	if needModelSync || needHarnessSync {
		created.Model = cmp.Or(model.Id, created.Model)
		created.HarnessID = resolvedHarness
		a.PatchSessionSummary(created.ID, func(row *session.Summary) {
			row.Model = created.Model
			row.HarnessID = created.HarnessID
		})
	}
	if createdView {
		view.Loading = false
	}
	if rt.Collab != nil && rt.Collab.SpawnedReports() != nil {
		rt.Collab.SpawnedReports().RegisterSibling(src.ID, created.ID, created.Title)
	}
	// 先校验并受理发轮，确认启动后再切换主窗，避免拒启前提前改写来源窗格、草稿、历史与面板作用域或误发 session.opened。
	if !startTurn(view, prompt, nil, false, model) {
		rollbackUI(true)
		notifyDomains(a, kit.DomainSidebar, kit.DomainChat, kit.DomainComposer)
		return fmt.Errorf("plan handoff start turn rejected")
	}
	if needModelSync || needHarnessSync {
		submitPlanHandoffModelSync(a, created.ID, created.Model, src.ThinkingEffort, created.HarnessID, needHarnessSync)
	}
	// 优先经标准 OpenSession 切换会话（保存旧草稿/面板、更新导航历史、清浮层）。
	if h != nil && h.OpenSession != nil {
		h.OpenSession(created.ID)
	} else {
		a.ActivePane().SessionID = created.ID
		a.CommitActiveSession(created.ID)
	}
	notifyDomains(a, kit.DomainSidebar, kit.DomainChat, kit.DomainComposer)
	deskwin.NotifyPopoutWindows(a)
	return nil
}

func submitPlanHandoffModelSync(a *state.App, sid, modelID, effort, harnessID string, updateHarness bool) {
	if a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	rt := a.RT
	store := rt.Data.Store
	hasDispatch := rt.HasDispatch()
	reportFailure := func(err error) {
		log.Printf("plume: plan handoff persist model/harness failed for %q: %v", sid, err)
		a.PushToast(ui.Toast{Title: locales.AppHistoryUpdateFailedToast(err.Error()), Type: "error"})
		if a.Host.ReloadSessions != nil {
			a.Host.ReloadSessions()
		}
	}
	task := func() {
		if _, err := store.SetModelThinkingAndHarness(context.Background(), sid, modelID, effort, harnessID, updateHarness); err != nil {
			if hasDispatch {
				rt.Dispatch(func() { reportFailure(err) })
				return
			}
			log.Printf("plume: plan handoff persist model/harness failed for %q: %v", sid, err)
		}
	}
	if rt.Data.DBWriter != nil {
		if !rt.Data.DBWriter.Submit(task) {
			reportFailure(context.Canceled)
		}
		return
	}
	rt.Spawn(task)
}

func composerModelHarnessID(m state.ComposerModel) string {
	if !m.EngineMeta().IsExternalEngine() {
		return ""
	}
	return cmp.Or(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ProviderID))
}

func resolveHandoffModel(a *state.App, wantModel, wantHarness string) (state.ComposerModel, bool) {
	wantModel, wantHarness = strings.TrimSpace(wantModel), strings.TrimSpace(wantHarness)
	if a == nil || len(a.Models) == 0 {
		return state.ComposerModel{}, false
	}
	if wantHarness != "" {
		for _, mdl := range a.Models {
			if composerModelHarnessID(mdl) == wantHarness && (wantModel == "" || mdl.Id == wantModel || mdl.ModelID == wantModel) {
				return mdl, true
			}
		}
		if wantModel == "" {
			for _, mdl := range a.Models {
				if composerModelHarnessID(mdl) == wantHarness {
					return mdl, true
				}
			}
		}
		return state.ComposerModel{}, false
	}
	if wantModel == "" {
		return state.ComposerModel{}, false
	}
	if idx := a.ModelIndexByID(wantModel); idx >= 0 {
		return a.Models[idx], true
	}
	for _, mdl := range a.Models {
		if mdl.ModelID == wantModel {
			return mdl, true
		}
	}
	return state.ComposerModel{}, false
}

// pushEngineWarningToast 将外部引擎告警规范为单行截断并带去重 ID 的非阻断提示；后台子会话静默记录不弹全局 Toast。
func pushEngineWarningToast(a *state.App, sessionID, raw string) {
	if a == nil {
		return
	}
	if sum, ok := a.FindSession(sessionID); ok && sum.IsSubsession() {
		log.Printf("plume: engine warning suppressed for subsession %q: %.200s", sessionID, strings.TrimSpace(raw))
		return
	}
	text := strings.Join(strings.Fields(raw), " ")
	if text == "" {
		return
	}
	if runes := []rune(text); len(runes) > 180 {
		text = string(runes[:177]) + "..."
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	a.PushToast(ui.Toast{ID: fmt.Sprintf("engine-warn:%s:%08x", sessionID, h.Sum32()), Title: text, Type: "warning"})
}

func resolvePlanRequestID(a *state.App, sid string) string {
	if st := a.AgentRuntime.Workflow.Plans.Get(sid); st != nil && strings.TrimSpace(st.RequestID) != "" {
		want := strings.TrimSpace(st.RequestID)
		for _, pa := range a.AgentRuntime.Approvals {
			if pa != nil && pa.Kind == statewf.RequestKindPlan && pa.Req.ID == want {
				return want
			}
		}
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Kind == statewf.RequestKindPlan && (pa.Req.SessionID == sid || pa.Req.SessionID == "") {
			return pa.Req.ID
		}
	}
	return ""
}

// RecoverReviewingOnTurnEnd 在一轮对话结束或中止后检查是否仍滞留 PhaseReviewing 且无挂起计划审批；
// 若 AI 未再次调用 submit_plan 即结束，回落 PhaseDraft 防止计划卡与右侧详情页永久锁死在复核中。
func RecoverReviewingOnTurnEnd(a *state.App, sid string) {
	if a == nil || strings.TrimSpace(sid) == "" || a.AgentRuntime.Workflow.Plans == nil {
		return
	}
	pst := a.AgentRuntime.Workflow.Plans.Get(sid)
	if pst == nil || pst.Plan == nil || pst.Plan.Phase != workflow.PhaseReviewing {
		return
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Kind == statewf.RequestKindPlan && (pa.Req.SessionID == sid || pa.Req.SessionID == "") {
			return
		}
	}
	a.AgentRuntime.Workflow.Plans.ClearRequestID(sid, "")
}

// TriggerPlanDecision 从右侧计划面板触发与中栏一致的审批回传（approve=false 为 Keep planning，true 为 Approve plan）。
func TriggerPlanDecision(a *state.App, h *Host, sid string, approve bool) {
	if a == nil || strings.TrimSpace(sid) == "" {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	reqID := resolvePlanRequestID(a, sid)
	if reqID == "" {
		return
	}
	rev := a.AgentRuntime.Workflow.PlanReviews[reqID]
	var reply statewf.PlanReply
	var ok bool
	if approve {
		note := ""
		if rev != nil {
			note = rev.CommentNotes()
		}
		reply, _, ok = a.AgentRuntime.Workflow.Plans.BuildPlanReplyForApprove(sid, false, false, "", note)
	} else {
		feedback := ""
		if rev != nil {
			feedback = rev.CombineNotes()
		}
		reply, ok = a.AgentRuntime.Workflow.Plans.BuildPlanReplyForKeepPlanning(sid, feedback)
	}
	if ok {
		ResolvePlanApproval(a, h, reqID, reply)
	}
}

// TriggerPlanStepAction 从右侧计划面板触发与中栏一致的节点动作（skip=false 重试，true 跳过）。
func TriggerPlanStepAction(a *state.App, sid, stepID string, skip bool, carryOn func(sessionID, prompt string)) {
	if a == nil || strings.TrimSpace(sid) == "" {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	stopReason := ""
	if v := a.Views[sid]; v != nil && v.LastStop != nil {
		stopReason = string(v.LastStop.Reason)
	}
	prompt := statewf.PreparePlanStepAction(a.AgentRuntime.Workflow.Plans, sid, stepID, skip, stopReason)
	if carryOn != nil {
		carryOn(sid, prompt)
	}
}

// OpenPlanPanel 打开或复用目标会话的右侧计划面板标签页；若目标为当前活跃会话且主面板作用域未同步，先激活对应作用域。
func OpenPlanPanel(
	a *state.App,
	panelCtrl *panelframe.Controller,
	planHost *panelplan.Host,
	sid, reqID, title, filePath, md string,
) {
	if a == nil {
		return
	}
	targetSID := strings.TrimSpace(sid)
	if targetSID == "" {
		targetSID = a.CurrentID
	}
	if panelCtrl != nil && a.CurrentID != "" && targetSID == a.CurrentID && panelCtrl.CurrentScope().SessionID != a.CurrentID {
		panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: a.CurrentID})
	}
	panelplan.OpenPlanPanel(a, planHost, sid, reqID, title, filePath, md)
}
