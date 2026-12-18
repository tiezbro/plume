// todo_card_extract.go 负责从会话消息流带全量并发签名缓存自动推导待办时间线（多步历史轨迹、单步耗时、AddedByAgent、失败摘要、计划目标与模型标识）。
package cards

import (
	"fmt"
	"strings"
	"time"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
)

const (
	todoSafetyMaxSubsteps = 200
	todoMaxGoalRunes      = 64
	todoMaxErrRunes       = 140
)

// ExtractSessionTodos 从当前会话消息流逆序提取最新一次成功 todo_write 写入的任务清单。
func ExtractSessionTodos(view *state.SessionView) []workflow.TodoItem {
	if view == nil {
		return nil
	}
	for i := len(view.Messages) - 1; i >= 0; i-- {
		m := view.Messages[i]
		if m == nil || m.Mine {
			continue
		}
		for j := len(m.ToolCalls) - 1; j >= 0; j-- {
			tc := m.ToolCalls[j]
			if tc != nil && tc.Name == "todo_write" && !tc.IsError && tc.Done {
				if items := statewf.DecodeTodoItems(tc.Details, tc.Input); items != nil {
					return items
				}
			}
		}
	}
	return nil
}

// HasOpenSessionTodos 报告非统一计划会话是否存在尚未全部完结的旧待办清单（供输入框上方兼容回落条判断，统一计划永不占输入框上方）。
func HasOpenSessionTodos(a *state.App, view *state.SessionView) bool {
	return !HasActiveUnifiedPlan(a, view, "") && workflow.HasOpenTodos(ExtractSessionTodosCached(a, view))
}

// ExtractSessionTodosCached 带消息签名缓存提取待办清单，避免渲染热路径重复 json.Unmarshal。
func ExtractSessionTodosCached(a *state.App, view *state.SessionView) []workflow.TodoItem {
	return ExtractSessionTodoTimelineCached(a, view).Items
}

// ExtractSessionTodoTimelineCached 带全量并发签名缓存构建完整待办时间线快照，热路径零重复扫描且并发工具状态变动 0 漏刷。
func ExtractSessionTodoTimelineCached(a *state.App, view *state.SessionView) statewf.TodoTimelineSnap {
	if view == nil {
		return statewf.TodoTimelineSnap{}
	}
	sig, sid := computeTodoTimelineSignature(a, view), view.UiKey()
	if a != nil {
		a.AgentRuntime.Workflow.EnsureInit()
		if cached, ok := a.AgentRuntime.Workflow.TodoCache[sid]; ok && cached.Signature == sig && cached.Timeline.Signature == sig {
			return cached.Timeline
		}
	}
	snap, _ := buildTodoTimelineSnapEx(a, view, sig)
	if a != nil {
		a.AgentRuntime.Workflow.TodoCache[sid] = statewf.TodoCacheEntry{Signature: sig, Items: snap.Items, Timeline: snap}
	}
	return snap
}
func computeTodoTimelineSignature(a *state.App, view *state.SessionView) string {
	var (
		latestTodo    *state.ToolCallEntry
		lastAssistant *state.ChatMessage
		toolCount     int
		doneCount     int
		errCount      int
		lastModelID   string
	)
	todoMsgIdx, todoCallIdx := -1, -1
	h := statewf.NewTodoSigHasher()
	for mi, m := range view.Messages {
		if m == nil {
			continue
		}
		if m.Mine {
			if !m.Steered && m.Delivery == nil && m.Peer == nil {
				for _, n := range [3]int64{4, int64(mi), int64(len(m.Text))} {
					h.WriteInt(n)
				}
			}
			continue
		}
		lastAssistant = m
		if m.ModelID != "" {
			lastModelID = m.ModelID
		}
		if m.Done {
			if len(m.Text) > 0 {
				h.WriteInt(int64(len(m.Text)))
			}
		} else if len(m.Text) > 0 {
			h.WriteInt(-1)
		}
		for ci, tc := range m.ToolCalls {
			if tc == nil {
				continue
			}
			if tc.Name == "todo_write" && !tc.IsError && tc.Done {
				latestTodo, todoMsgIdx, todoCallIdx = tc, mi, ci
				for _, n := range [5]int64{1, int64(mi), int64(ci), tc.StartedAt.UnixMilli(), tc.FinishedAt.UnixMilli()} {
					h.WriteInt(n)
				}
				h.WriteStr(tc.Id)
				h.WriteBytes(tc.Details)
				h.WriteBytes(tc.Input)
				continue
			}
			if tc.Name == "submit_plan" && tc.Done && !tc.IsError {
				h.WriteInt(2)
				h.WriteBytes(tc.Details)
				continue
			}
			if tc.Name == "todo_write" {
				// 未完成的 todo_write 会作为栅栏阻断其后并发工具归入上一开放步骤，需写入签名确保出现即刷新缓存。
				if !tc.Done && !tc.IsError {
					for _, n := range [3]int64{5, int64(mi), int64(ci)} {
						h.WriteInt(n)
					}
				}
				continue
			}
			if tc.Name == "ask_user" {
				continue
			}
			toolCount++
			var flags int64
			if tc.Done {
				doneCount++
				flags |= 1
			}
			if tc.IsError {
				errCount++
				flags |= 2
			}
			if tc.Pending {
				flags |= 4
			}
			pa := tc.EnsureParsedArgs()
			for _, n := range [9]int64{3, int64(mi), int64(ci), flags, int64(pa.PartialLen), int64(len(tc.Result)), tc.DurationMs, tc.StartedAt.Unix(), tc.FinishedAt.Unix()} {
				h.WriteInt(n)
			}
			for _, str := range [7]string{tc.Id, tc.Name, tc.Status, tc.Summary, tc.StreamedPath, pa.Description, tc.PartialInput} {
				h.WriteStr(str)
			}
			h.WriteBytes(tc.Input)
			if tc.IsError && len(tc.Result) > 0 {
				h.WriteStr(statewf.TrimTodoLine(statewf.TodoFirstNonEmptyLine(tc.Result), todoMaxErrRunes))
			}
		}
	}
	if latestTodo == nil {
		return fmt.Sprintf("n:%d", len(view.Messages))
	}
	failSig := ""
	if lastAssistant != nil {
		failSig = fmt.Sprintf("%d:%t:%d:%t", lastAssistant.Id, lastAssistant.Done, len(lastAssistant.Failed), lastAssistant.Stopped)
	}
	if lastModelID == "" && a != nil && a.ModelIdx >= 0 && a.ModelIdx < len(a.Models) {
		lastModelID = a.Models[a.ModelIdx].ModelID
	}
	return fmt.Sprintf(
		"t:%d:%d:%d:%s:%x:%d:%d:%d|%s|%s",
		len(view.Messages), todoMsgIdx, todoCallIdx, latestTodo.Id,
		h.Sum64(), toolCount, doneCount, errCount, failSig, lastModelID,
	)
}

func buildTodoTimelineSnapEx(a *state.App, view *state.SessionView, sig string) (statewf.TodoTimelineSnap, bool) {
	snap := statewf.TodoTimelineSnap{Signature: sig}
	var (
		initialIDs        map[string]bool
		latestItems       []workflow.TodoItem
		approvedPlanTitle string
		todoGoal          string
		lastModelID       string
		sawNewUserTurn    bool
		cycleReset        bool
	)
	addedByAgent := map[string]bool{}
	donePos := map[string]statewf.TodoToolPos{}
	var durEvents []statewf.TodoDurationEvent
	tracker := statewf.NewStepSpanTracker()
	planCycleMsgIdx := -1
	resetCycle := func(mi int) {
		initialIDs = nil
		addedByAgent = map[string]bool{}
		donePos = map[string]statewf.TodoToolPos{}
		tracker = statewf.NewStepSpanTracker()
		approvedPlanTitle, todoGoal = "", ""
		planCycleMsgIdx, cycleReset = mi, true
	}
	for mi, m := range view.Messages {
		if m == nil {
			continue
		}
		if m.Mine {
			if !m.Steered && m.Delivery == nil && m.Peer == nil && len(latestItems) > 0 {
				sawNewUserTurn = true
			}
			continue
		}
		if m.ModelID != "" {
			lastModelID = m.ModelID
		}
		for ci, tc := range m.ToolCalls {
			if tc == nil || tc.IsError || !tc.Done {
				continue
			}
			if tc.Name == "submit_plan" {
				durEvents = append(durEvents, statewf.TodoDurationEvent{
					IsSubmitPlan: true,
					Timestamp:    todoEventTime(tc, m),
					NewUserTurn:  sawNewUserTurn,
				})
				if sawNewUserTurn || len(latestItems) > 0 {
					resetCycle(mi)
					latestItems = nil
				}
				if title := statewf.DecodeApprovedPlanTitle(tc.Details); title != "" {
					approvedPlanTitle = title
				}
				sawNewUserTurn = false
				continue
			}
			if tc.Name != "todo_write" {
				continue
			}
			det, ok := statewf.DecodeTodoDetails(tc.Details, tc.Input)
			if !ok || det.Todos == nil {
				continue
			}
			items := det.Todos
			ts, roundActive := todoEventTime(tc, m), ""
			durEvents = append(durEvents, statewf.TodoDurationEvent{
				Timestamp:   ts,
				Goal:        det.Goal,
				Items:       items,
				NewUserTurn: sawNewUserTurn,
			})
			if statewf.ShouldResetTodoCycle(latestItems, items, todoGoal, det.Goal, sawNewUserTurn) {
				resetCycle(mi)
			}
			sawNewUserTurn = false
			if g := strings.TrimSpace(det.Goal); g != "" {
				todoGoal = g
			}
			if planCycleMsgIdx < 0 {
				planCycleMsgIdx = mi
			}
			if initialIDs == nil && len(items) > 0 {
				initialIDs = make(map[string]bool, len(items))
				for _, it := range items {
					initialIDs[it.ID] = true
				}
			}
			for _, it := range items {
				if initialIDs != nil && !initialIDs[it.ID] {
					addedByAgent[it.ID] = true
				}
				if it.Status == workflow.TodoInProgress {
					roundActive = it.ID
				} else if it.Status == workflow.TodoCompleted {
					if _, seen := donePos[it.ID]; !seen {
						donePos[it.ID] = statewf.TodoToolPos{Msg: mi, Call: ci}
					}
				}
			}
			tracker.Advance(roundActive, statewf.TodoToolPos{Msg: mi, Call: ci})
			latestItems = items
		}
	}
	snap.Items = latestItems
	if len(latestItems) == 0 {
		return snap, cycleReset
	}
	if approvedPlanTitle == "" {
		approvedPlanTitle = todoGoal
	}
	snap.FullGoal = resolveTodoFullGoal(a, view, approvedPlanTitle, planCycleMsgIdx)
	snap.PlanTitle = statewf.TrimTodoLine(snap.FullGoal, todoMaxGoalRunes)
	snap.ModelID, snap.ModelName = resolveTodoModelBrand(a, lastModelID)
	stepDurs := statewf.ComputeTodoStepDurations(durEvents)
	stepMeta := make(map[string]statewf.TodoStepMeta, len(latestItems))
	prevFallbackPos := statewf.TodoToolPos{Msg: max(0, planCycleMsgIdx), Call: -1}
	for _, it := range latestItems {
		meta := statewf.TodoStepMeta{AddedByAgent: addedByAgent[it.ID], Note: strings.TrimSpace(it.Note), Error: strings.TrimSpace(it.Error), DurationSec: it.DurationSec}
		if meta.DurationSec <= 0 {
			meta.DurationSec = stepDurs[it.ID]
		}
		if it.Status == workflow.TodoCompleted && meta.DurationSec > 0 {
			snap.TotalDoneSec += meta.DurationSec
		}
		spans := tracker.Spans[it.ID]
		if len(spans) == 0 && it.Status == workflow.TodoCompleted {
			if endPos, ok := donePos[it.ID]; ok {
				spans = []statewf.TodoToolSpan{{Start: prevFallbackPos, End: endPos}}
				prevFallbackPos = endPos
			}
		} else if endPos, ok := donePos[it.ID]; ok {
			prevFallbackPos = endPos
		}
		traceSubs, traceFiles, traceSummary, traceErr := collectStepSpansTrace(view, spans)
		meta.Files = traceFiles
		meta.Summary = traceSummary
		if len(it.Substeps) > 0 {
			for idx, raw := range it.Substeps {
				if txt := strings.TrimSpace(raw); txt != "" {
					meta.Substeps = append(meta.Substeps, statewf.TodoSubstepMeta{
						ID:      fmt.Sprintf("lit-%s-%d", it.ID, idx),
						Kind:    statewf.InferSubstepKindFromText(txt),
						Literal: txt,
						State:   statewf.TodoSubstepDone,
					})
				}
			}
		} else if len(traceSubs) > 0 {
			meta.Substeps = traceSubs
		}
		if it.Status == workflow.TodoInProgress && meta.Error == "" {
			meta.Error = resolveTodoFailureSummary(view, traceErr)
		}
		stepMeta[it.ID] = meta
	}
	snap.StepMeta = stepMeta
	return snap, cycleReset
}

func collectStepSpansTrace(view *state.SessionView, spans []statewf.TodoToolSpan) (subs []statewf.TodoSubstepMeta, files []string, summary, lastErr string) {
	if view == nil || len(spans) == 0 {
		return nil, nil, "", ""
	}
	var all []statewf.TodoSubstepMeta
	seenFiles := map[string]struct{}{}
	var fileList []string
	var proseParts []string
	addFile := func(fp string) {
		fp = strings.TrimSpace(fp)
		if fp == "" {
			return
		}
		if _, dup := seenFiles[fp]; dup {
			return
		}
		seenFiles[fp] = struct{}{}
		fileList = append(fileList, fp)
	}
	for _, sp := range spans {
		if sp.Start.Msg < 0 || sp.Start.Msg >= len(view.Messages) {
			continue
		}
		endMsg := len(view.Messages) - 1
		if sp.End.Msg >= 0 && sp.End.Msg < len(view.Messages) {
			endMsg = sp.End.Msg
		}
		for mi := sp.Start.Msg; mi <= endMsg; mi++ {
			m := view.Messages[mi]
			if m == nil || m.Mine {
				continue
			}
			ciStart, ciEnd := 0, len(m.ToolCalls)
			if mi == sp.Start.Msg {
				ciStart = sp.Start.Call + 1
			}
			if sp.End.Msg >= 0 && mi == sp.End.Msg && sp.End.Call < ciEnd {
				ciEnd = sp.End.Call
			}
			hitPendingTodo := false
			for ci := ciStart; ci < ciEnd; ci++ {
				tc := m.ToolCalls[ci]
				if tc == nil || tc.Name == "ask_user" || tc.Name == "submit_plan" {
					continue
				}
				if tc.Name == "todo_write" {
					// 开放区间遇到尚未完成的 todo_write 时，暂不把其后的并发工具归入上一活跃步，避免跨步短暂误归属跳动。
					if sp.End.Msg < 0 && !tc.Done && !tc.IsError {
						hitPendingTodo = true
						break
					}
					continue
				}
				if isBareStreamingToolCall(tc) {
					continue
				}
				if sub, ok := buildSubstepFromToolCall(tc, fmt.Sprintf("m%d-c%d", mi, ci)); ok {
					if !tc.Done && sub.Kind != "agent" && sub.FilePath == "" && sub.Target == "" &&
						strings.TrimSpace(tc.Summary) == "" && len(tc.Input) == 0 {
						continue
					}
					all = append(all, sub)
					if sub.FilePath != "" && (sub.Kind == "create" || sub.Kind == "edit") {
						addFile(sub.FilePath)
					}
				}
				if tc.DiffPath != "" {
					addFile(tc.DiffPath)
				}
				if tc.IsRealFailure() {
					if errTxt := statewf.TodoFirstNonEmptyLine(tc.Result); errTxt != "" {
						lastErr = statewf.TrimTodoLine(errTxt, todoMaxErrRunes)
					} else if sum := strings.TrimSpace(tc.Summary); sum != "" {
						lastErr = statewf.TrimTodoLine(sum, todoMaxErrRunes)
					}
				}
			}
			if hitPendingTodo {
				break
			}
			if txt := strings.TrimSpace(m.SpokenText()); txt != "" {
				proseParts = append(proseParts, txt)
			}
		}
	}
	if len(all) > todoSafetyMaxSubsteps {
		all = all[len(all)-todoSafetyMaxSubsteps:]
	}
	return all, fileList, compactStepSummary(proseParts), lastErr
}

func compactStepSummary(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	// 优先保留该步最后两段有效 AI 交付正文，总长度上限 420 字符，避免长篇大论撑爆详情区。
	start := max(0, len(parts)-2)
	var kept []string
	for _, p := range parts[start:] {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	joined := strings.Join(kept, "\n\n")
	runes := []rune(joined)
	if len(runes) > 420 {
		return strings.TrimSpace(string(runes[:420])) + "…"
	}
	return joined
}
func isBareStreamingToolCall(tc *state.ToolCallEntry) bool {
	return !tc.Done && tc.Pending && len(tc.Input) == 0 &&
		strings.TrimSpace(tc.PartialInput) == "" &&
		strings.TrimSpace(tc.StreamedPath) == "" &&
		strings.TrimSpace(tc.Summary) == ""
}

func todoEventTime(tc *state.ToolCallEntry, m *state.ChatMessage) time.Time {
	if tc != nil {
		if ts := statewf.FirstNonZeroTime(tc.FinishedAt, tc.StartedAt); !ts.IsZero() {
			return ts
		}
	}
	if m != nil {
		return statewf.FirstNonZeroTime(m.FinishedAt, m.StartedAt, m.CreatedAt)
	}
	return time.Time{}
}
func resolveTodoFailureSummary(view *state.SessionView, toolErr string) string {
	for i := len(view.Messages) - 1; i >= 0; i-- {
		if m := view.Messages[i]; m != nil && !m.Mine {
			if m.Failed != "" && !m.Stopped {
				return statewf.TrimTodoLine(statewf.TodoFirstNonEmptyLine(m.Failed), todoMaxErrRunes)
			}
			break
		}
	}
	return toolErr
}

type todoCardMotionState struct {
	lastSID                string
	hadOpen, pendingAppear bool
}

func (m *todoCardMotionState) recordEmpty(sid string) {
	m.lastSID, m.hadOpen, m.pendingAppear = sid, false, false
}

func (m *todoCardMotionState) recordVisible(sid string) {
	if !m.hadOpen {
		m.pendingAppear = m.lastSID == sid
	}
	m.lastSID, m.hadOpen = sid, true
}
func planSessionKey(view *state.SessionView, sid string) string {
	if s := strings.TrimSpace(sid); s != "" {
		return s
	}
	if view == nil {
		return ""
	}
	if s := strings.TrimSpace(view.Id); s != "" {
		return s
	}
	return view.UiKey()
}

// FindPendingPlanForSession 返回指定会话队列中首个挂起的 submit_plan 请求（纯只读）。
func FindPendingPlanForSession(a *state.App, sid string) *state.PendingApproval {
	if a == nil {
		return nil
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Kind == statewf.RequestKindPlan && pa.PlanPayload != nil && (pa.Req.SessionID == "" || pa.Req.SessionID == sid) {
			return pa
		}
	}
	return nil
}

// HasActiveUnifiedPlan 报告指定会话是否存在活跃的统一计划（Draft/Reviewing/Running/Paused/Done）。
func HasActiveUnifiedPlan(a *state.App, view *state.SessionView, sid string) bool {
	if a == nil {
		return false
	}
	key := planSessionKey(view, sid)
	if FindPendingPlanForSession(a, key) != nil {
		return true
	}
	if plans := a.AgentRuntime.Workflow.Plans; plans != nil && key != "" {
		st := plans.Get(key)
		return st != nil && st.Plan != nil && len(st.Plan.Steps) > 0
	}
	return false
}

// isUnifiedPlanDone 报告统一计划是否已全部完结（PhaseDone 或非 Draft/Reviewing 态且全部步骤均已 settled）。
func isUnifiedPlanDone(st *statewf.SessionPlanState) bool {
	if st == nil || st.Plan == nil || len(st.Plan.Steps) == 0 {
		return false
	}
	ph := st.Plan.Phase
	if ph == workflow.PhaseDraft || ph == workflow.PhaseReviewing {
		return false
	}
	if ph == workflow.PhaseDone {
		return true
	}
	for _, sp := range st.Plan.Steps {
		if !workflow.IsTodoSettled(sp.State) {
			return false
		}
	}
	return true
}

// ShouldEmbedPlanInTranscript 仅在 Draft/Reviewing 草案审核或用户显式偏好会话末尾模式且计划未完成时在对话流挂载计划卡；
// 计划进入 PhaseDone 全部完成后自动消失不再常驻；常规执行/暂停/收起态计划卡回归底部输入框正上方专属停靠区。
func ShouldEmbedPlanInTranscript(a *state.App, view *state.SessionView, sid string) bool {
	if a == nil || view == nil {
		return false
	}
	key := planSessionKey(view, sid)
	if FindPendingPlanForSession(a, key) != nil {
		return true
	}
	if plans := a.AgentRuntime.Workflow.Plans; plans != nil && key != "" {
		if st := plans.Get(key); st != nil && st.Plan != nil && len(st.Plan.Steps) > 0 {
			if isUnifiedPlanDone(st) {
				return false
			}
			ph := st.Plan.Phase
			return ph == workflow.PhaseDraft || ph == workflow.PhaseReviewing || a.Prefs.TodoInTranscript()
		}
	}
	return a.Prefs.TodoInTranscript() && workflow.HasOpenTodos(ExtractSessionTodosCached(a, view))
}

// HasVisiblePlanCard 报告会话是否已在对话流、宽屏右上角栏或输入框正上方停靠区展示统一计划卡片（用于隐藏重复未完成提示行）。
func HasVisiblePlanCard(a *state.App, view *state.SessionView, sid string) bool {
	if ShouldEmbedPlanInTranscript(a, view, sid) || HasDockedComposerPlan(a, view, sid) {
		return true
	}
	if a != nil {
		if envState := a.EnvCardStateFor(a.CurrentWindow().RenderPane); envState != nil && envState.IsRightPlanDocked() && HasRightDockedPlan(a, view, sid) {
			return true
		}
	}
	return false
}
