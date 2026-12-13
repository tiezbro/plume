// revert_files.go 编排带文件快照预演的异步连文件撤回/编辑重发流程（交付卡撤销见 delivery_undo.go）。
package turnhost

import (
	"context"
	"log"
	"strings"

	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarext "plume/internal/app/sidebar/extensions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
)

// CollectChangeRefsFromSeq 收集指定消息序号起（含）截断区间内的全部文件快照引用与快照 ID。
func CollectChangeRefsFromSeq(view *state.SessionView, fromSeq int) ([]*llm.FileChangeRef, []string) {
	if view == nil {
		return nil, nil
	}
	var refs []*llm.FileChangeRef
	var ids []string
	for _, m := range view.Messages {
		if m == nil || (m.Seq >= 0 && m.Seq < fromSeq) {
			continue
		}
		if m.FileChanges != nil {
			refs = append(refs, m.FileChanges)
			ids = append(ids, m.FileChanges.IDs...)
		}
		for _, tc := range m.ToolCalls {
			if tc == nil || tc.Changes == nil {
				continue
			}
			refs = append(refs, tc.Changes)
			ids = append(ids, tc.Changes.IDs...)
		}
	}
	return refs, ids
}

// RunningCWDs 返回除 excludeSessionID 外所有正在运行的会话、独立后台任务与项目托管脚本的工作目录列表，供同项目运行锁校验。
func RunningCWDs(a *state.App, excludeSessionID string) []string {
	if a == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(dir string) {
		clean := strings.TrimSpace(dir)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	for sid, v := range a.Views {
		if sid == excludeSessionID || v == nil || v.Cancel == nil || v.Disposed {
			continue
		}
		add(a.SessionCWD(sid))
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.ListRunning() {
			if job.CWD != "" {
				add(job.CWD)
			} else if job.SessionID != "" {
				add(a.SessionCWD(job.SessionID))
			}
		}
	}
	for sid, sc := range a.AgentRuntime.RunningScripts {
		if sc == nil {
			continue
		}
		add(a.SessionCWD(sid))
	}
	return out
}

// hasActiveBackgroundWorkForUndo 核验目标会话或与 targetCWD 重叠目录下是否仍有运行中的独立后台任务（含 monitor）或托管项目脚本。
func hasActiveBackgroundWorkForUndo(a *state.App, sessionID, targetCWD string) bool {
	if a == nil {
		return false
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.ListRunning() {
			if sessionID != "" && job.SessionID == sessionID {
				return true
			}
			jobCWD := strings.TrimSpace(job.CWD)
			if jobCWD == "" && job.SessionID != "" {
				jobCWD = strings.TrimSpace(a.SessionCWD(job.SessionID))
			}
			if targetCWD != "" && jobCWD != "" && filechanges.HasOverlappingRunningSession(targetCWD, []string{jobCWD}) {
				return true
			}
		}
	}
	for sid, sc := range a.AgentRuntime.RunningScripts {
		if sc == nil {
			continue
		}
		if sessionID != "" && sid == sessionID {
			return true
		}
		if scCWD := strings.TrimSpace(a.SessionCWD(sid)); targetCWD != "" && scCWD != "" && filechanges.HasOverlappingRunningSession(targetCWD, []string{scCWD}) {
			return true
		}
	}
	return false
}

// RequestRevertWithFiles 处理用户消息撤回（兼容旧签名，自动按消息归属定位目标会话）。
func RequestRevertWithFiles(
	a *state.App,
	msg *state.ChatMessage,
	isLastUser bool,
	fallback func(msg *state.ChatMessage, isLastUser bool),
) {
	var wrapped func(string, *state.ChatMessage, bool)
	if fallback != nil {
		wrapped = func(_ string, m *state.ChatMessage, last bool) {
			fallback(m, last)
		}
	}
	RequestRevertWithFilesFor(a, "", msg, isLastUser, wrapped)
}

// RequestRevertWithFilesFor 按目标 sessionID 处理用户消息撤回：若截断区间包含文件变更则异步预演并弹出双按钮确认框，否则回落到原有快捷撤回。
func RequestRevertWithFilesFor(
	a *state.App,
	sessionID string,
	msg *state.ChatMessage,
	isLastUser bool,
	fallback func(sessionID string, msg *state.ChatMessage, isLastUser bool),
) {
	view := sessionops.ResolveViewForMessage(a, sessionID, msg)
	if view == nil || view.Disposed || view.Id == "" || view.Cancel != nil || view.Truncating || view.Compacting || msg == nil || !msg.Mine || msg.Seq < 0 {
		return
	}
	mgr := a.AgentRuntime.Workflow.FileChanges
	refs, ids := CollectChangeRefsFromSeq(view, msg.Seq)
	if mgr == nil || len(refs) == 0 {
		if fallback != nil {
			fallback(view.Id, msg, isLastUser)
		}
		return
	}
	preview := strings.TrimSpace(msg.SpokenText())
	if r := []rune(preview); len(r) > 60 {
		preview = string(r[:60]) + "…"
	}
	cwd := a.SessionCWD(view.Id)
	st := &statewf.RevertWithFilesState{
		SessionID:   view.Id,
		WindowID:    a.ResolveConfirmWindowID(view.Id),
		CWD:         cwd,
		Seq:         msg.Seq,
		Preview:     preview,
		RestoreText: msg.Text,
		ChangeIDs:   ids,
		Checking:    true,
	}
	a.AgentRuntime.Workflow.RevertModal = st
	notifyDomains(a, kit.DomainOverlays)
	computeRevertPlanAsync(a, mgr, st, refs)
}

// RequestEditResendWithFilesFor 按目标 sessionID 处理行内编辑重发：使用目标会话模型，有文件变更先弹双按钮确认框，否则直接截断重发。
func RequestEditResendWithFilesFor(
	a *state.App,
	h *Host,
	sessionID string,
	msg *state.ChatMessage,
	editedText string,
	fallback func(view *state.SessionView, fromSeq int, text string, images []llm.Content, model state.ComposerModel, fileRefs ...llm.FileAttachment),
) {
	view := sessionops.ResolveViewForMessage(a, sessionID, msg)
	if a == nil || a.RT.Agent == nil ||
		view == nil || view.Disposed || view.Id == "" ||
		view.Cancel != nil || view.Truncating || view.Compacting ||
		msg == nil || !msg.Mine || msg.Seq < 0 {
		return
	}
	model, ok := a.ModelForSession(view.Id)
	if !ok {
		return
	}
	mgr := a.AgentRuntime.Workflow.FileChanges
	refs, ids := CollectChangeRefsFromSeq(view, msg.Seq)
	if mgr == nil || len(refs) == 0 {
		if fallback != nil {
			fallback(view, msg.Seq, editedText, msg.Images, model, msg.FileRefs...)
		}
		return
	}
	cwd := a.SessionCWD(view.Id)
	st := &statewf.RevertWithFilesState{
		SessionID:      view.Id,
		WindowID:       a.ResolveConfirmWindowID(view.Id),
		CWD:            cwd,
		Seq:            msg.Seq,
		IsEditResend:   true,
		EditedText:     editedText,
		EditedImages:   append([]llm.Content(nil), msg.Images...),
		EditedFileRefs: append([]llm.FileAttachment(nil), msg.FileRefs...),
		ChangeIDs:      ids,
		Checking:       true,
	}
	a.AgentRuntime.Workflow.RevertModal = st
	notifyDomains(a, kit.DomainOverlays)
	computeRevertPlanAsync(a, mgr, st, refs)
}

func computeRevertPlanAsync(a *state.App, mgr *filechanges.Manager, st *statewf.RevertWithFilesState, refs []*llm.FileChangeRef) {
	if !a.RT.HasDispatch() {
		st.Plan = mgr.ComputeRevertPlan(st.SessionID, st.CWD, refs)
		st.Checking = false
		notifyDomains(a, kit.DomainOverlays)
		return
	}
	update := a.RT.Dispatch
	sid, cwd := st.SessionID, st.CWD
	refsCopy := append([]*llm.FileChangeRef(nil), refs...)
	doneTurn := a.RT.TrackTurn()
	go func() {
		defer doneTurn()
		plan := mgr.ComputeRevertPlan(sid, cwd, refsCopy)
		update(func() {
			if a.AgentRuntime.Workflow.RevertModal != st {
				return
			}
			st.Plan = plan
			st.Checking = false
			notifyDomains(a, kit.DomainOverlays)
		})
	}()
}

// ExecuteRevertWithFiles 严格按「先实测并全有或全无退回文件 -> 再截断会话记录 -> 最后确认更新界面与刷新面板」顺序执行。
func ExecuteRevertWithFiles(
	a *state.App,
	h *Host,
	undoFiles bool,
	startTurn func(view *state.SessionView, text string, images []llm.Content, isContinue bool, model state.ComposerModel, fileRefs ...llm.FileAttachment),
) {
	st := a.AgentRuntime.Workflow.RevertModal
	if st == nil || st.Checking || st.Submitting {
		return
	}
	view := a.Views[st.SessionID]
	if view == nil || view.Disposed || view.Cancel != nil || view.Truncating || view.Compacting || a.RT.Data.Store == nil {
		a.AgentRuntime.Workflow.RevertModal = nil
		notifyDomains(a, kit.DomainOverlays)
		return
	}
	st.Submitting = true
	view.Truncating = true
	notifyDomains(a, kit.DomainOverlays, kit.DomainChat)

	if a.RT.Agent != nil && st.SessionID != "" {
		a.RT.Agent.DeliveryBus().CancelIdle(st.SessionID)
	}
	// 重新从视图收集最新快照 ID，并在后台执行实时核验与原子退回，绝不盲信预演结果。
	_, liveIDs := CollectChangeRefsFromSeq(view, st.Seq)
	if len(liveIDs) == 0 {
		liveIDs = append([]string(nil), st.ChangeIDs...)
	}
	runningCWDs := RunningCWDs(a, st.SessionID)
	mgr := a.AgentRuntime.Workflow.FileChanges
	rt := a.RT
	store := rt.Data.Store
	presets := rt.Data.PromptPresets
	lifeCtx := rt.LifeCtx
	onTruncated := rt.Ext.OnSessionTruncated
	sid, cwd, seq := st.SessionID, st.CWD, st.Seq
	isEdit := st.IsEditResend
	editedText := st.EditedText
	editedImages := append([]llm.Content(nil), st.EditedImages...)
	editedFileRefs := append([]llm.FileAttachment(nil), st.EditedFileRefs...)
	restoreFallback := st.RestoreText

	run := func(async bool) {
		if lifeCtx != nil && lifeCtx.Err() != nil {
			return
		}
		var undoErr, truncErr error
		var restored []string
		var updated session.Summary
		var ctxRec session.ContextRecord
		commitTrunc := func() error {
			var cerr error
			updated, cerr = store.TruncateFrom(context.Background(), sid, seq)
			if cerr != nil {
				truncErr = cerr
				return cerr
			}
			ctxRec, _ = store.Context(context.Background(), sid)
			if updated.MessageCount == 0 && presets != nil {
				presets.Forget(sid)
			}
			return nil
		}
		if undoFiles && mgr != nil && len(liveIDs) > 0 {
			// 在单次独占撤销锁保护内完成「磁盘回滚 -> 截断数据库 -> 失败则同锁逆序补偿」，彻底消除无锁窗口与静默吞错。
			var err error
			if restored, err = mgr.UndoFilesWithCommit(sid, cwd, liveIDs, runningCWDs, commitTrunc); err != nil {
				if truncErr != nil {
					truncErr = err
					log.Printf("plume: revert truncate+rollback error for session %q: %v", sid, err)
				} else {
					undoErr = err
				}
			}
		} else if err := commitTrunc(); err != nil {
			log.Printf("plume: revert truncate error for session %q: %v", sid, err)
		}
		if undoErr == nil && truncErr == nil && onTruncated != nil && sid != "" {
			onTruncated(sid)
		}
		apply := func() {
			view.Truncating = false
			st.Submitting = false
			if view.Disposed || a.Views[sid] != view {
				if a.AgentRuntime.Workflow.RevertModal == st {
					a.AgentRuntime.Workflow.RevertModal = nil
				}
				notifyDomains(a, kit.DomainOverlays, kit.DomainChat)
				return
			}
			if undoErr != nil {
				a.PushToast(ui.Toast{Title: locales.FileUndoFailedToast(undoErr.Error()), Type: "error"})
				// 异步重新预演更新弹窗中受阻原因，绝不在主线程同步读盘，也不关闭弹窗方便用户选择「仅撤回消息」。
				refs, ids := CollectChangeRefsFromSeq(view, seq)
				st.ChangeIDs = ids
				if mgr != nil {
					st.Checking = true
					computeRevertPlanAsync(a, mgr, st, refs)
				}
				notifyDomains(a, kit.DomainOverlays, kit.DomainChat)
				return
			}
			if truncErr != nil {
				a.PushToast(ui.Toast{Title: locales.AppRevertFailedToast(truncErr.Error()), Type: "error"})
				notifyDomains(a, kit.DomainOverlays, kit.DomainChat)
				return
			}
			if a.AgentRuntime.Workflow.RevertModal == st {
				a.AgentRuntime.Workflow.RevertModal = nil
			}
			kept := make([]*state.ChatMessage, 0, len(view.Messages))
			var targetMsg *state.ChatMessage
			for _, m := range view.Messages {
				if m.Seq == seq {
					targetMsg = m
				}
				if m.Seq >= 0 && m.Seq < seq {
					kept = append(kept, m)
				}
			}
			view.Messages = kept
			sessionops.ApplyTruncatedHistory(a, view, updated, ctxRec)
			a.AgentRuntime.Workflow.EnsureInit()
			a.AgentRuntime.Workflow.Delivery.Bump()
			if undoFiles {
				if h != nil && h.OnWorkspaceMutated != nil {
					h.OnWorkspaceMutated(cwd, restored...)
				}
				refreshAfterDiskChange(a, h, cwd)
			}
			if isEdit {
				if model, ok := a.ModelForSession(sid); ok && startTurn != nil && view.Cancel == nil {
					startTurn(view, editedText, editedImages, false, model, editedFileRefs...)
				}
			} else {
				restoredDraft, restoredAtts := deskmedia.RestoreAttachmentsFromMessage(a, targetMsg)
				if targetMsg == nil {
					restoredDraft = restoreFallback
				}
				sessionops.RestoreSessionDraft(a, sid, restoredDraft, restoredAtts, true)
			}
			notifyDomains(a, kit.DomainOverlays, kit.DomainChat, kit.DomainSidebar)
			deskwin.NotifyPopoutWindows(a)
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}

func currentUILocale() (loc string) {
	defer func() { _ = recover() }()
	if cur := ui.Current(); cur != nil {
		return ui.Untrack(cur.Locale)
	}
	return ""
}

func writeCurrentClipboard(text string) (ok bool) {
	defer func() { _ = recover() }()
	if cur := ui.Current(); cur != nil {
		cur.WriteClipboard(text)
		return true
	}
	return false
}

func syncExtensionsHub(s *state.App) {
	if s == nil {
		return
	}
	sidebarext.SyncHubState(&s.AgentRuntime.ExtensionsHub)
	s.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays)
}

func cancelSessionElicitation(s *state.App, sessionID string) {
	if s == nil {
		return
	}
	s.AgentRuntime.Elicitation.CancelSession(sessionID)
	sidebarext.SyncElicitationState(&s.AgentRuntime.Elicitation)
	s.Signals.Notify(kit.DomainComposer)
}

func latestSubmitPlanCallID(ctx context.Context, store *session.Store, sessionID string) string {
	recs, err := store.Records(ctx, sessionID)
	if err != nil {
		return ""
	}
	for i := len(recs) - 1; i >= 0; i-- {
		for j := len(recs[i].Message.Content) - 1; j >= 0; j-- {
			if p := recs[i].Message.Content[j]; p.Type == "tool_use" && p.Name == "submit_plan" {
				if id := strings.TrimSpace(p.ID); id != "" {
					return id
				}
			}
		}
	}
	return ""
}
