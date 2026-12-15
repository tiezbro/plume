// group_merge.go 实现连续同 job_id bash_output 折叠、后台命令送达并入工作组、后台阻塞任务检测与未完成待办计数。
package cards

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"plume/internal/app/state"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

const bgDeliveredHeader = "[Background delivery — automated notification from a finished background task or subagent, not a direct user message.]"

// IsBackgroundCommandDelivery 报告消息是否仅为后台系统通知（后台命令/监视器/定时唤醒，不含人工正文、附件、同侪信或子 Agent 汇报）。
func IsBackgroundCommandDelivery(m *state.ChatMessage) bool {
	if m == nil || !m.Mine || m.Peer != nil || len(m.Images) > 0 || len(m.FileRefs) > 0 {
		return false
	}
	if m.Delivery != nil {
		k := strings.ToLower(strings.TrimSpace(m.Delivery.Kind))
		switch k {
		case "bg_job", "background_job", "background_command", "bgjob", "command",
			"bg_monitor", "background_monitor", "scheduled_wakeup", "background":
			return true
		default:
			return false
		}
	}
	raw := strings.TrimSpace(m.Text)
	if raw == "" {
		return false
	}
	if !strings.Contains(raw, "<background_job ") &&
		!strings.Contains(raw, "<background_monitor ") &&
		!strings.Contains(raw, "<scheduled_wakeup ") {
		return false
	}
	return isOnlyBackgroundJobBlocks(raw)
}

var bgSystemTagNames = []string{"background_job", "background_monitor", "scheduled_wakeup"}

func isOnlyBackgroundJobBlocks(raw string) bool {
	rest := strings.TrimSpace(raw)
	if strings.HasPrefix(rest, bgDeliveredHeader) {
		rest = strings.TrimSpace(strings.TrimPrefix(rest, bgDeliveredHeader))
	}
	count := 0
	for rest != "" {
		if strings.HasPrefix(rest, "- ") {
			rest = strings.TrimSpace(strings.TrimPrefix(rest, "- "))
		}
		matchedEnd := ""
		for _, tag := range bgSystemTagNames {
			if strings.HasPrefix(rest, "<"+tag+" ") {
				matchedEnd = "</" + tag + ">"
				break
			}
		}
		if matchedEnd == "" {
			return false
		}
		endIdx := strings.Index(rest, matchedEnd)
		if endIdx < 0 {
			return false
		}
		count++
		rest = strings.TrimSpace(rest[endIdx+len(matchedEnd):])
	}
	return count > 0
}

// CountBackgroundCommandDeliveries 统计单条后台系统通知消息包含的后台命令/监视器/唤醒块数量。
func CountBackgroundCommandDeliveries(m *state.ChatMessage) int {
	if m == nil {
		return 0
	}
	n := strings.Count(m.Text, "<background_job ") +
		strings.Count(m.Text, "<background_monitor ") +
		strings.Count(m.Text, "<scheduled_wakeup ")
	if n > 0 {
		return n
	}
	if IsBackgroundCommandDelivery(m) {
		return 1
	}
	return 0
}

// BuildBackgroundDeliveryToolCall 将一条或多条连续后台系统通知消息合并为一条可挂入工作组的清爽摘要工具条目，绝不裸露原始 XML 气泡。
func BuildBackgroundDeliveryToolCall(msgs []*state.ChatMessage) *state.ToolCallEntry {
	if len(msgs) == 0 {
		return nil
	}
	total, lastStatus := 0, ""
	var commands, bodies []string
	var blocks []bgJobBlockInfo
	for _, m := range msgs {
		total += CountBackgroundCommandDeliveries(m)
		parsed := parseBackgroundJobBlocks(m.Text)
		blocks = append(blocks, parsed...)
		for _, blk := range parsed {
			if blk.label() != "" {
				commands = append(commands, blk.label())
			}
			if blk.status != "" {
				lastStatus = blk.status
			}
		}
		if len(parsed) == 0 && m.Delivery != nil && strings.TrimSpace(m.Delivery.Summary) != "" {
			commands = append(commands, strings.TrimSpace(m.Delivery.Summary))
		}
		if txt := strings.TrimSpace(m.Text); txt != "" {
			bodies = append(bodies, txt)
		}
	}
	if total <= 0 {
		total = len(msgs)
	}
	summary := formatBackgroundDeliverySummary(total, blocks, commands)
	det, _ := json.Marshal(map[string]any{
		"kind":     "bg_delivery",
		"count":    total,
		"commands": commands,
		"status":   lastStatus,
	})
	return &state.ToolCallEntry{
		Id:      fmt.Sprintf("bgdeliv-%d-%d", msgs[0].Id, total),
		Name:    "bg_delivery",
		Summary: summary,
		Result:  strings.Join(bodies, "\n\n"),
		Details: det,
		Done:    true,
	}
}

func formatBackgroundDeliverySummary(total int, blocks []bgJobBlockInfo, commands []string) string {
	if total == 1 && len(blocks) == 1 {
		blk := blocks[0]
		lbl := truncateOneLine(blk.label(), 42)
		switch blk.tag {
		case "background_monitor":
			if lbl != "" {
				return fmt.Sprintf("后台监视「%s」更新", lbl)
			}
			return "后台监视更新"
		case "scheduled_wakeup":
			if lbl != "" {
				return fmt.Sprintf("定时唤醒「%s」", lbl)
			}
			return "定时唤醒触发"
		}
		if lbl != "" {
			return fmt.Sprintf("后台命令「%s」结束", lbl)
		}
		return "后台命令结束"
	}
	if total > 1 {
		onlyJobs := len(blocks) > 0
		for _, blk := range blocks {
			if blk.tag != "background_job" {
				onlyJobs = false
				break
			}
		}
		if onlyJobs || len(blocks) == 0 {
			return fmt.Sprintf("%d 个后台命令结束", total)
		}
		return fmt.Sprintf("%d 条后台通知", total)
	}
	if len(commands) == 1 && commands[0] != "" {
		return fmt.Sprintf("后台命令「%s」结束", truncateOneLine(commands[0], 42))
	}
	return "后台命令结束"
}

type bgJobBlockInfo struct {
	tag     string
	id      string
	command string
	reason  string
	status  string
}

func (b bgJobBlockInfo) label() string {
	if b.command != "" {
		return b.command
	}
	if b.reason != "" {
		return b.reason
	}
	return b.id
}

func parseBackgroundJobBlocks(text string) []bgJobBlockInfo {
	var out []bgJobBlockInfo
	rem := text
	for {
		start, matchedTag := -1, ""
		for _, tag := range bgSystemTagNames {
			if idx := strings.Index(rem, "<"+tag+" "); idx >= 0 && (start < 0 || idx < start) {
				start = idx
				matchedTag = tag
			}
		}
		if start < 0 {
			break
		}
		rem = rem[start+len(matchedTag)+2:]
		gt := findOpeningTagClose(rem)
		if gt < 0 {
			break
		}
		attrs := rem[:gt]
		out = append(out, bgJobBlockInfo{
			tag:     matchedTag,
			id:      extractAttrValue(attrs, "id"),
			command: extractAttrValue(attrs, "command"),
			reason:  extractAttrValue(attrs, "reason"),
			status:  extractAttrValue(attrs, "status"),
		})
		rem = rem[gt+1:]
	}
	return out
}

func findOpeningTagClose(s string) int {
	inQuote := false
	for i := 0; i < len(s); i++ {
		if inQuote {
			if s[i] == '\\' {
				i++
				continue
			}
			if s[i] == '"' {
				inQuote = false
			}
			continue
		}
		if s[i] == '"' {
			inQuote = true
			continue
		}
		if s[i] == '>' {
			return i
		}
	}
	return -1
}

func extractAttrValue(attrs, key string) string {
	needle := key + `="`
	idx := strings.Index(attrs, needle)
	if idx < 0 {
		return ""
	}
	raw := attrs[idx+len(key)+1:]
	for i := 1; i < len(raw); i++ {
		if raw[i] == '\\' {
			i++
			continue
		}
		if raw[i] == '"' {
			if unquoted, err := strconv.Unquote(raw[:i+1]); err == nil {
				return unquoted
			}
			return raw[1:i]
		}
	}
	return ""
}

// CollectJobDescriptions 从会话消息中收集各后台任务 ID 对应的人类可读说明（优先 description，其次命令首行）。
func CollectJobDescriptions(messages []*state.ChatMessage) map[string]string {
	descs := map[string]string{}
	for _, m := range messages {
		if m == nil || m.Mine {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc == nil {
				continue
			}
			if tc.Name != "bash" && tc.Name != "monitor" && tc.Name != "bash_output" {
				continue
			}
			jobID := extractJobIDFromToolCall(tc)
			if jobID == "" {
				continue
			}
			desc := extractJobDescFromToolCall(tc)
			if desc != "" && (descs[jobID] == "" || tc.Name != "bash_output") {
				descs[jobID] = desc
			}
		}
	}
	return descs
}

// MergeConsecutiveBashOutputs 将同一工作组内连续查看同一 job_id 的 bash_output 折叠为单条「查看『说明』的输出（N 次）」。
func MergeConsecutiveBashOutputs(members []state.ToolGroupMember, jobDescs map[string]string) []state.ToolGroupMember {
	if len(members) < 2 {
		return members
	}
	out := make([]state.ToolGroupMember, 0, len(members))
	for i := 0; i < len(members); {
		cur := members[i]
		if cur.Call == nil || cur.Call.Name != "bash_output" || isBashOutputKill(cur.Call) {
			out = append(out, cur)
			i++
			continue
		}
		jobID := extractJobIDFromToolCall(cur.Call)
		if jobID == "" {
			out = append(out, cur)
			i++
			continue
		}
		j := i + 1
		for j < len(members) &&
			members[j].Call != nil &&
			members[j].Call.Name == "bash_output" &&
			!isBashOutputKill(members[j].Call) &&
			extractJobIDFromToolCall(members[j].Call) == jobID {
			j++
		}
		count := j - i
		if count == 1 {
			out = append(out, cur)
			i = j
			continue
		}
		last := members[j-1].Call
		merged := *last
		var totalDur int64
		for k := i; k < j; k++ {
			totalDur += members[k].Call.DurationMs
		}
		merged.DurationMs = totalDur
		desc := jobDescs[jobID]
		if desc == "" {
			desc = extractJobDescFromToolCall(last)
		}
		if desc == "" {
			desc = jobID
		}
		merged.Summary = fmt.Sprintf("查看「%s」的输出（%d 次）", truncateOneLine(desc, 40), count)
		merged.Details = mergeBashOutputDetails(last.Details, jobID, desc, count)
		out = append(out, state.ToolGroupMember{Call: &merged})
		i = j
	}
	return out
}

func extractJobIDFromToolCall(tc *state.ToolCallEntry) string {
	if tc == nil {
		return ""
	}
	for _, raw := range []json.RawMessage{tc.Details, tc.EffectiveInput()} {
		if len(raw) == 0 {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		for _, k := range []string{"job_id", "jobId", "id"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func extractJobDescFromToolCall(tc *state.ToolCallEntry) string {
	if tc == nil {
		return ""
	}
	args := tc.EnsureParsedArgs()
	if d := strings.TrimSpace(args.Description); d != "" {
		return d
	}
	if cmd := strings.TrimSpace(args.Command); cmd != "" {
		return truncateOneLine(cmd, 48)
	}
	if len(tc.Details) > 0 {
		var m map[string]any
		if json.Unmarshal(tc.Details, &m) == nil {
			for _, k := range []string{"description", "command"} {
				if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
					return truncateOneLine(strings.TrimSpace(s), 48)
				}
			}
		}
	}
	return ""
}

func isBashOutputKill(tc *state.ToolCallEntry) bool {
	if tc == nil {
		return false
	}
	raw := tc.EffectiveInput()
	if len(raw) == 0 {
		return false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	if b, ok := m["kill"].(bool); ok {
		return b
	}
	return false
}

func mergeBashOutputDetails(orig json.RawMessage, jobID, desc string, count int) json.RawMessage {
	m := map[string]any{}
	if len(orig) > 0 {
		_ = json.Unmarshal(orig, &m)
	}
	m["kind"] = "bash_output"
	m["jobId"] = jobID
	m["jobDescription"] = desc
	m["mergedCount"] = count
	raw, _ := json.Marshal(m)
	return raw
}

func truncateOneLine(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if nl := strings.IndexAny(s, "\r\n"); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}

// HasBlockingBackgroundWork 报告指定会话是否存在未返回的子 Agent 或运行中的一次性后台命令
// （显式排除开发服务器 Standing/Advertised、monitor 与 schedule_wakeup）。
func HasBlockingBackgroundWork(a *state.App, sid string) bool {
	cleanID := strings.TrimSpace(sid)
	if a == nil || cleanID == "" {
		return false
	}
	if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.ChildTasks() != nil {
		if cnt, _ := a.RT.Collab.ChildTasks().PendingSummary(cleanID); cnt > 0 {
			return true
		}
	}
	if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.Waiters != nil {
		if cnt, _ := a.RT.Collab.Waiters.PendingSummary(cleanID); cnt > 0 {
			return true
		}
	}
	for _, s := range a.Sessions {
		if s.ParentSessionID == cleanID && isSubagentSummary(s) && a.IsRunning(s.ID) {
			return true
		}
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil {
		for _, job := range a.RT.Ext.BgJobs.List(cleanID) {
			if job.FinishedAt != nil {
				continue
			}
			st := strings.ToLower(strings.TrimSpace(string(job.Status)))
			if st != "running" && st != "stopping" {
				continue
			}
			if job.Standing || strings.EqualFold(strings.TrimSpace(string(job.Kind)), "monitor") || len(job.Advertised) > 0 {
				continue
			}
			if strings.Contains(strings.ToLower(job.Command), "schedule_wakeup") {
				continue
			}
			return true
		}
	}
	return false
}

func isSubagentSummary(s session.Summary) bool {
	return strings.TrimSpace(s.Owner) == "plume.subagents"
}

// CountIncompleteTodos 返回会话最新待办清单中尚未完结（非 completed/skipped）的条目数。
func CountIncompleteTodos(view *state.SessionView) (n int) {
	for _, it := range ExtractSessionTodos(view) {
		if !workflow.IsTodoSettled(it.Status) {
			n++
		}
	}
	return n
}

// HasRightDockedPlan 报告指定会话是否存在适合落位在宽屏右侧独立栏（环境卡片正下方）的执行/暂停态计划或待办。
// 草案审核态（Draft/Reviewing）、用户显式选择会话末尾嵌入态及已全部完成的计划不进入右侧独立栏。
func HasRightDockedPlan(a *state.App, view *state.SessionView, sid string) bool {
	if a == nil || view == nil || ShouldEmbedPlanInTranscript(a, view, sid) {
		return false
	}
	if HasActiveUnifiedPlan(a, view, sid) {
		if plans := a.AgentRuntime.Workflow.Plans; plans != nil {
			if isUnifiedPlanDone(plans.Get(planSessionKey(view, sid))) {
				return false
			}
		}
		return true
	}
	return workflow.HasOpenTodos(ExtractSessionTodosCached(a, view))
}

// HasDockedComposerPlan 报告是否应在底部输入框正上方专属停靠区挂载执行/暂停/收起态统一计划卡片（完成后自动隐藏）。
// 当宽屏右侧独立栏已承接计划卡（RightPlanDocked）时自动让位，确保同屏严格仅展示 1 张计划卡。
func HasDockedComposerPlan(a *state.App, view *state.SessionView, sid string) bool {
	if a == nil || view == nil || !HasActiveUnifiedPlan(a, view, sid) || ShouldEmbedPlanInTranscript(a, view, sid) {
		return false
	}
	if envState := a.EnvCardStateFor(a.CurrentWindow().RenderPane); envState != nil && envState.IsRightPlanDocked() {
		return false
	}
	if plans := a.AgentRuntime.Workflow.Plans; plans != nil {
		if isUnifiedPlanDone(plans.Get(planSessionKey(view, sid))) {
			return false
		}
	}
	return true
}
