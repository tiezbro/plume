// callbacks.go 组装单轮对话的 Approver 与 TurnCallbacks 回调，将引擎流式/工具/压缩事件回写到主线程 SessionView。
// Package turnhost 承接主应用单轮对话的审批器、回调装配与手动/空闲压缩编排，保持 shell/app_turn.go 精简高内聚。
package turnhost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// CallbackDeps 汇集构建单轮 TurnCallbacks 与 Approver 所需的宿主上下文及回调。
type CallbackDeps struct {
	App                     *state.App
	Host                    *Host
	View                    *state.SessionView
	CurReply                **state.ChatMessage
	ModelID, ScopeCWD       string
	SessionID               string
	ApprovalTimeout         time.Duration
	Update, UpdateAndNotify func(func())
	NewMessage              func(mine bool, text string, at time.Time) *state.ChatMessage
	MarkWaitingRetries      func(m *state.ChatMessage, outcome string)
	RecordRetryWaiting      func(m *state.ChatMessage, notice llm.RetryNotice, now time.Time)
	RecordTouchedFile       func(view *state.SessionView, cwd, toolName string, input json.RawMessage, diffPath string)
	OnSteeredRemoveItem     func(itemID string)
}

// isBackendSessionStewardActive 在后台审批协程通过原子探针与限时单行 SQLite 查询权威复核代管态；
// 遇库查询报错或超时时 fail-closed 返回 true，且绝不触碰 state.App 任何主线程 UI 字段。
func isBackendSessionStewardActive(rt *state.Runtime, sessionID string) bool {
	if rt == nil {
		return false
	}
	if rt.Ext != nil && rt.Ext.IsStewardActive() {
		return true
	}
	if rt.Data == nil || rt.Data.Store == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	qctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	steward, err := rt.Data.Store.SessionSteward(qctx, sessionID)
	if err != nil {
		return true
	}
	return steward != ""
}

// BuildApprover 构造阻塞等待人工审批卡片回复或超时的 Approver 回调。
func BuildApprover(d CallbackDeps) agent.Approver {
	var rt *state.Runtime
	if d.App != nil {
		rt = d.App.RT
	}
	return func(actx context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if req.SessionID == "" {
			req.SessionID = d.SessionID
		}
		// 后端硬门禁：Steward 代管激活期强制剥离 AllowAlways，并在结算时二次复核降级。
		if isBackendSessionStewardActive(rt, req.SessionID) {
			req.AllowAlways = false
		}
		respCh, timeout := make(chan agent.ApprovalDecision, 1), d.ApprovalTimeout
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		d.UpdateAndNotify(func() { chattools.EnqueueApproval(d.App, req, respCh, time.Now().Add(timeout)) })
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case dec := <-respCh:
			if dec == agent.DecisionAlwaysAllow && isBackendSessionStewardActive(rt, req.SessionID) {
				dec = agent.DecisionAllowOnce
			}
			return dec, nil
		case <-timer.C:
			d.UpdateAndNotify(func() {
				if d.Host != nil && d.Host.CancelApproval != nil {
					d.Host.CancelApproval(req.ID)
					return
				}
				chattools.CancelApproval(d.App, req.ID)
			})
			// 包装 context.DeadlineExceeded 以便插件网关识别为 CodeDeadlineExceeded，而非误判为用户主动拒绝。
			return agent.DecisionDeny, fmt.Errorf("%s: %w", locales.ApprovalTimedOut(), context.DeadlineExceeded)
		case <-actx.Done():
			d.UpdateAndNotify(func() {
				if d.Host != nil && d.Host.CancelApproval != nil {
					d.Host.CancelApproval(req.ID)
					return
				}
				chattools.CancelApproval(d.App, req.ID)
			})
			return agent.DecisionDeny, actx.Err()
		}
	}
}

// BuildTurnCallbacks 构造单轮推演的流式增量、多步切换、工具起止与重试回调。
func BuildTurnCallbacks(d CallbackDeps) agent.TurnCallbacks {
	var cb agent.TurnCallbacks
	attachStreamCallbacks(&cb, d)
	attachToolCallbacks(&cb, d)
	attachStatusCallbacks(&cb, d)
	return cb
}
func finishCurrentReply(d CallbackDeps, now time.Time) {
	cur := *d.CurReply
	state.CloseThinkingTimer(cur)
	cur.Done, cur.Retry, cur.FinishedAt = true, nil, now
	d.MarkWaitingRetries(cur, "recovered")
	// 切步或插话真正落入转录流时，兜底刷平尚未播完的残余时间线，杜绝两条助手回复并发打字。
	cur.FlushReveal()
	cur.SyncStream(false)
}
func recordUnread(d CallbackDeps) {
	if d.App != nil {
		d.App.RecordUnreadIfAwayForSession(d.View)
		return
	}
	d.View.RecordUnreadIfAway()
}

func attachStreamCallbacks(cb *agent.TurnCallbacks, d CallbackDeps) {
	cb.OnStepStart = func(_ int, replySeq int) {
		d.UpdateAndNotify(func() {
			now := time.Now()
			finishCurrentReply(d, now)
			next := d.NewMessage(false, "", now)
			next.Seq, next.ModelID, next.StartedAt = replySeq, d.ModelID, now
			next.ThinkingOpen, next.ThinkingPinned = false, true
			d.View.Messages = append(d.View.Messages, next)
			*d.CurReply = next
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	cb.OnStepSaved = func(_ int, replySeq int) {
		if replySeq >= 0 {
			d.UpdateAndNotify(func() {
				(*d.CurReply).Seq = replySeq
				notifyDomains(d.App, kit.DomainChat)
			})
		}
	}
	cb.OnSteered = func(item session.QueueItem, seq int) {
		if d.App != nil {
			sessionops.MarkHumanSteer(d.App.RT, d.SessionID)
		}
		copied := item
		done := make(chan struct{})
		d.UpdateAndNotify(func() {
			defer close(done)
			now := time.Now()
			finishCurrentReply(d, now)

			user := d.NewMessage(true, copied.Text, now)
			user.ClientID = copied.ID
			user.DisplayText, user.Seq = copied.DisplayText, seq
			user.Origin, user.FromPlugin = copied.Origin, copied.FromPlugin
			user.Images = append([]llm.Content(nil), copied.Attachments...)
			user.FileRefs = append([]llm.FileAttachment(nil), copied.FileRefs...)
			user.Steered, user.Done, user.SentAt = true, true, now
			if seq < 0 {
				user.PersistError = locales.ChatSteerPersistPendingNote()
			}
			d.View.Messages = append(d.View.Messages, user)
			if d.App != nil {
				d.App.AnchorTranscriptToSentMessageForSession(d.View, user.Id)
			} else {
				d.View.AnchorSentMessage(user.Id)
			}
			// 气泡已落库并推入转录流后再撤排队条，彻底消除排队条消失的真空闪烁。
			if d.OnSteeredRemoveItem != nil && copied.ID != "" {
				d.OnSteeredRemoveItem(copied.ID)
			}
			notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
		})
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
	cb.OnDelivery = func(text string, meta *session.RecordDeliveryMeta, seq int) {
		if meta == nil {
			return
		}
		metaCopy := *meta
		d.UpdateAndNotify(func() {
			now := time.Now()
			if cur := *d.CurReply; cur != nil && !cur.Done {
				state.CloseThinkingTimer(cur)
				cur.Done, cur.Retry, cur.FinishedAt = true, nil, now
				cur.SyncStream(false)
			}
			msg := d.NewMessage(true, text, now)
			msg.Seq, msg.Delivery, msg.Done = seq, &metaCopy, true
			d.View.Messages = append(d.View.Messages, msg)
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	cb.OnReset = func() {
		d.UpdateAndNotify(func() {
			cur := *d.CurReply
			cur.Text, cur.Thinking, cur.ToolCalls = "", "", nil
			cur.FirstWordAt, cur.ThinkingStartedAt, cur.ThinkingDurationMs = time.Time{}, time.Time{}, 0
			cur.SyncStream(true)
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	runUpdate := d.Update
	if runUpdate == nil {
		runUpdate = d.UpdateAndNotify
	}
	var lastTextNotify, lastThinkNotify time.Time
	cb.OnText = func(delta string) {
		if delta != "" && d.Host != nil && d.Host.OnAssistantDelta != nil && d.SessionID != "" {
			d.Host.OnAssistantDelta(d.SessionID, delta)
		}
		runUpdate(func() {
			cur := *d.CurReply
			hadRetry, firstWord := cur.Retry != nil || len(cur.Retries) > 0, cur.FirstWordAt.IsZero()
			cur.Retry = nil
			d.MarkWaitingRetries(cur, "recovered")
			state.CloseThinkingTimer(cur)
			nowDelta := time.Now()
			if firstWord {
				cur.FirstWordAt = nowDelta
			}
			cur.ProgressAt, cur.Text = nowDelta, cur.Text+delta
			beforeUnread := d.View.UnreadWhileAway
			recordUnread(d)
			cur.SyncStream(true)
			notifyStreamDelta(d.App, d.SessionID, cur, firstWord || hadRetry || d.View.UnreadWhileAway != beforeUnread, nowDelta, &lastTextNotify)
		})
	}
	cb.OnThinking = func(delta string) {
		runUpdate(func() {
			cur := *d.CurReply
			hadRetry, firstThink := cur.Retry != nil || len(cur.Retries) > 0, cur.ThinkingStartedAt.IsZero()
			cur.Retry = nil
			d.MarkWaitingRetries(cur, "recovered")
			nowDelta := time.Now()
			if firstThink {
				cur.ThinkingStartedAt = nowDelta
			}
			cur.ProgressAt, cur.Thinking = nowDelta, cur.Thinking+delta
			cur.SyncStream(true)
			notifyStreamDelta(d.App, d.SessionID, cur, firstThink || hadRetry, nowDelta, &lastThinkNotify)
		})
	}
}

func attachToolCallbacks(cb *agent.TurnCallbacks, d CallbackDeps) {
	cb.OnToolUseStart = func(id, name string) {
		d.UpdateAndNotify(func() {
			cur := *d.CurReply
			cur.Retry = nil
			d.MarkWaitingRetries(cur, "recovered")
			state.CloseThinkingTimer(cur)
			for _, tc := range cur.ToolCalls {
				if tc.Id == id {
					return
				}
			}
			cur.ToolCalls = append(cur.ToolCalls, &state.ToolCallEntry{Id: id, Name: name, Pending: true})
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	cb.OnToolUseDelta = func(id, partialJSON string) {
		d.Update(func() {
			now := time.Now()
			for _, tc := range (*d.CurReply).ToolCalls {
				if tc.Id == id {
					pathJustFound := tc.AppendPartialInput(partialJSON)
					notifyToolDelta(d.App, d.SessionID, pathJustFound && isTurnSessionVisible(d.App, d.SessionID), now, &tc.LastDeltaNotifyAt)
					return
				}
			}
		})
	}
	cb.OnToolUse = func(call llm.Content) {
		cCopy := call
		d.Update(func() {
			cur := *d.CurReply
			for _, tc := range cur.ToolCalls {
				if tc.Id == cCopy.ID {
					tc.SetFinalInput(cCopy.Input)
					notifyDomains(d.App, kit.DomainChat)
					return
				}
			}
			cur.ToolCalls = append(cur.ToolCalls, &state.ToolCallEntry{Id: cCopy.ID, Name: cCopy.Name, Input: cCopy.Input, Pending: true})
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	cb.OnToolStart = func(call llm.Content) {
		cCopy := call
		d.Update(func() {
			cur := *d.CurReply
			cur.Retry = nil
			d.MarkWaitingRetries(cur, "recovered")
			state.CloseThinkingTimer(cur)
			// 在工具开始时即更新当前步（不改写 LastToolFinishedAt），用与转录一致的「动词 + 对象」供 HandedOffStrip 实时展示。
			d.View.LastToolName, d.View.LastToolSummary = cCopy.Name, chattools.SummarizeToolInput(cCopy.Name, cCopy.Input)
			stepLbl := chattools.FormatToolCallLabel(&state.ToolCallEntry{Id: cCopy.ID, Name: cCopy.Name, Input: cCopy.Input}, true, d.ScopeCWD)
			d.View.ActiveToolStep = strings.TrimSpace(stepLbl.Verb + " " + stepLbl.Subject)
			started := time.Now()
			for _, tc := range cur.ToolCalls {
				if tc.Id == cCopy.ID {
					tc.Input, tc.Pending, tc.Done = cCopy.Input, false, false
					if tc.StartedAt.IsZero() {
						tc.StartedAt = started
					}
					notifyDomains(d.App, kit.DomainChat)
					return
				}
			}
			cur.ToolCalls = append(cur.ToolCalls, &state.ToolCallEntry{Id: cCopy.ID, Name: cCopy.Name, Input: cCopy.Input, StartedAt: started})
			recordUnread(d)
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	cb.OnToolOutputDelta = func(id, chunk string) {
		runUpdate := d.Update
		if runUpdate == nil {
			runUpdate = d.UpdateAndNotify
		}
		runUpdate(func() {
			// AppendLiveOutput 内部维持末尾滑动窗口，长命令不再攒满封顶后丢最新输出。
			if _, tc := sessionops.FindTurnToolCall(d.View, *d.CurReply, id); tc != nil {
				tc.AppendLiveOutput(chunk)
				notifyToolDelta(d.App, d.SessionID, false, time.Now(), &tc.LastDeltaNotifyAt)
			}
		})
	}
	cb.OnToolDone = func(call, tr llm.Content) {
		cCopy, rCopy := call, tr
		d.UpdateAndNotify(func() { applyToolDone(d, cCopy, rCopy) })
	}
}

func applyToolDone(d CallbackDeps, call, tr llm.Content) {
	cur := *d.CurReply
	owner, target := sessionops.FindTurnToolCall(d.View, cur, call.ID)
	if target == nil {
		owner, target = cur, &state.ToolCallEntry{Id: call.ID, Name: call.Name, Input: call.Input}
		cur.ToolCalls = append(cur.ToolCalls, target)
	}
	if len(call.Input) > 0 {
		target.Input = call.Input
	}
	if call.Name != "" {
		target.Name = call.Name
	}
	target.Pending = false
	target.Done = true
	target.FinishedAt = time.Now()
	target.Summary = tr.Summary
	target.Result = tr.Result
	target.IsError = tr.IsError
	target.Status = tr.Status
	target.DurationMs = tr.DurationMs
	target.DiffPath = tr.DiffPath
	target.DiffOld = tr.DiffOld
	target.DiffNew = tr.DiffNew
	target.Changes = tr.Changes
	target.Details = tr.Details
	target.AnsweredBy = tr.AnsweredBy
	if tr.Changes != nil {
		d.App.AgentRuntime.Workflow.EnsureInit()
		d.App.AgentRuntime.Workflow.Delivery.Bump()
	}
	if !tr.IsError && d.App != nil && (call.Name == "todo_write" || call.Name == "submit_plan") {
		d.App.AgentRuntime.Workflow.EnsureInit()
		d.App.AgentRuntime.Workflow.Plans.SyncFromToolDone(d.SessionID, d.ModelID, call.Name, tr.Details, call.Input)
	}
	if tr.DiffPath != "" && (tr.DiffOld != "" || tr.DiffNew != "") {
		target.DiffAdded, target.DiffRemoved = chattools.ComputeDiffCounts(tr.DiffOld, tr.DiffNew)
	}
	if len(tr.Images) > 0 && owner != nil {
		owner.ToolImages = append(owner.ToolImages, tr.Images...)
	}
	d.View.LastToolName = call.Name
	d.View.LastToolSummary = chattools.SummarizeToolInput(call.Name, call.Input)
	d.View.LastToolFinishedAt = target.FinishedAt
	d.RecordTouchedFile(d.View, d.ScopeCWD, call.Name, call.Input, tr.DiffPath)
	if !tr.IsError && (call.Name == "write" || call.Name == "edit" || call.Name == "bash" || tr.DiffPath != "" || (tr.Changes != nil && len(tr.Changes.IDs) > 0)) {
		touchedPath := tr.DiffPath
		if touchedPath == "" && (call.Name == "write" || call.Name == "edit") {
			touchedPath = chattools.ExtractToolJSONString(call.Input, "path")
		}
		persistSessionChatWorkspaceOnTouch(d.App, d.SessionID, d.ScopeCWD)
		RefreshWorkspaceAfterDiskChange(d.App, d.Host, d.ScopeCWD, touchedPath)
	}
	notifyDomains(d.App, kit.DomainChat)
}

func attachStatusCallbacks(cb *agent.TurnCallbacks, d CallbackDeps) {
	cb.OnRetry = func(notice llm.RetryNotice) {
		n := notice
		d.UpdateAndNotify(func() {
			cur := *d.CurReply
			cur.Retry = &n
			d.RecordRetryWaiting(cur, n, time.Now())
			notifyDomains(d.App, kit.DomainChat)
		})
	}
	cb.OnCompaction = func(run session.CompactionRun) {
		r := run
		d.UpdateAndNotify(func() {
			upsertCompactionRun(d.View, r)
			notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
		})
	}
	cb.OnCompactionProgress = func(ev agent.CompactionProgress) {
		e := ev
		d.UpdateAndNotify(func() {
			if d.Host != nil && d.Host.ApplyCompactionProgress != nil {
				d.Host.ApplyCompactionProgress(d.View, string(e.Stage), e.Manual, e.Via, e.Reason, e.Attempt, e.Error, e.BeforeMsgs, e.AfterMsgs, e.Run)
			}
			notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
		})
	}
	cb.OnContextEstimate = func(est session.ContextEstimate) {
		cp := est
		d.UpdateAndNotify(func() {
			d.View.ContextEstimate = &cp
			notifyDomains(d.App, kit.DomainChat, kit.DomainComposer)
		})
	}
	cb.OnWarning = func(msg string) {
		if text := strings.TrimSpace(msg); text != "" && d.App != nil {
			d.UpdateAndNotify(func() { pushEngineWarningToast(d.App, d.SessionID, text) })
		}
	}
}
func upsertCompactionRun(view *state.SessionView, run session.CompactionRun) {
	if view == nil || run.ID == "" {
		return
	}
	for i := range view.CompactionRuns {
		if view.CompactionRuns[i].ID == run.ID {
			view.CompactionRuns[i] = run
			return
		}
	}
	view.CompactionRuns = append(view.CompactionRuns, run)
}
