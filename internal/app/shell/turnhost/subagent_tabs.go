// subagent_tabs.go 管理子智能体右侧多标签页的 1:1 任务绑定、自动区分标题生成、悬停上下文提示与尾标签关闭抑制态。
package turnhost

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
)

const maxDerivedSubagentTabTitleRunes = 24

// SubagentTabBinder 在主线程维护子智能体顶层多标签页与任务 ID 的 1:1 映射、最近选中任务与手动关闭抑制态（零锁）。
type SubagentTabBinder struct {
	tabTasks     map[int]string
	selectedTask map[string]string
	manualClosed map[string]bool
}

// NewSubagentTabBinder 构造主线程独占的子智能体多标签绑定器。
func NewSubagentTabBinder() *SubagentTabBinder {
	return &SubagentTabBinder{
		tabTasks:     map[int]string{},
		selectedTask: map[string]string{},
		manualClosed: map[string]bool{},
	}
}

// BindTab 将指定面板标签页与任务 ID 建立 1:1 绑定，并同步更新会话选中任务与清除手动关闭抑制态。
func (b *SubagentTabBinder) BindTab(tabID int, parentID, taskID string) {
	if b == nil {
		return
	}
	pid, tid := strings.TrimSpace(parentID), strings.TrimSpace(taskID)
	if tabID > 0 && tid != "" {
		b.tabTasks[tabID] = tid
	}
	if pid != "" && tid != "" {
		b.selectedTask[pid] = tid
		delete(b.manualClosed, pid)
	}
}

// BoundTaskID 返回指定面板标签页当前已绑定的任务 ID。
func (b *SubagentTabBinder) BoundTaskID(tabID int) string {
	if b == nil || tabID <= 0 {
		return ""
	}
	return b.tabTasks[tabID]
}

// SetSelectedTask 更新指定父会话最近选中的子任务 ID。
func (b *SubagentTabBinder) SetSelectedTask(parentID, taskID string) {
	if b == nil {
		return
	}
	pid, tid := strings.TrimSpace(parentID), strings.TrimSpace(taskID)
	if pid == "" {
		return
	}
	if tid == "" {
		delete(b.selectedTask, pid)
		return
	}
	b.selectedTask[pid] = tid
}

// SelectedTaskID 返回指定父会话最近选中的子任务 ID。
func (b *SubagentTabBinder) SelectedTaskID(parentID string) string {
	if b == nil {
		return ""
	}
	return b.selectedTask[strings.TrimSpace(parentID)]
}

// ClearManualClosed 在用户显式点击打开任务时清除该会话的自动展板抑制标记。
func (b *SubagentTabBinder) ClearManualClosed(parentID string) {
	if b == nil {
		return
	}
	delete(b.manualClosed, strings.TrimSpace(parentID))
}

// IsManualClosed 返回该父会话是否因用户关完最后一个子智能体标签而处于抑制自动展板状态。
func (b *SubagentTabBinder) IsManualClosed(parentID string) bool {
	if b == nil {
		return false
	}
	return b.manualClosed[strings.TrimSpace(parentID)]
}

// CleanupTab 在关闭单个子智能体标签页时释放其任务绑定；仅当该会话不再有其他子智能体标签时才记录手动关闭抑制态。
func (b *SubagentTabBinder) CleanupTab(tabID int, parentID string, hasOtherSubagentTab bool) {
	if b == nil {
		return
	}
	if tabID > 0 {
		delete(b.tabTasks, tabID)
	}
	pid := strings.TrimSpace(parentID)
	if pid != "" && !hasOtherSubagentTab {
		b.manualClosed[pid] = true
	}
}

// ClearSessionBindings 在父会话删除或重置时清空关联的全部子智能体标签绑定与状态。
func (b *SubagentTabBinder) ClearSessionBindings(parentID string, resolveTabSession func(tabID int) string, ledger *delivery.TaskLedger) {
	if b == nil {
		return
	}
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return
	}
	delete(b.selectedTask, pid)
	delete(b.manualClosed, pid)
	for tabID, taskID := range b.tabTasks {
		if resolveTabSession != nil && strings.TrimSpace(resolveTabSession(tabID)) == pid {
			delete(b.tabTasks, tabID)
			continue
		}
		if ledger != nil && taskID != "" {
			if rec, ok := ledger.Get(taskID); ok && strings.TrimSpace(rec.ParentSessionID) == pid {
				delete(b.tabTasks, tabID)
			}
		}
	}
}

// OrderSubagentTasks 按「活跃中优先，其次创建时间升序，最后 ID 升序」稳定排列子任务列表，与远端 orderRosterTasks 一致。
func OrderSubagentTasks(tasks []delivery.TaskRecord) []delivery.TaskRecord {
	out := append([]delivery.TaskRecord(nil), tasks...)
	sort.SliceStable(out, func(i, j int) bool {
		ai, aj := out[i].State.IsActive(), out[j].State.IsActive()
		if ai != aj {
			return ai
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ResolveSelectedTask 返回当前会话优先选中的子智能体任务：若面板激活了绑定本会话任务的标签页，则与其同步。
func (b *SubagentTabBinder) ResolveSelectedTask(parentID string, activeSubagentTabID int, tasks []delivery.TaskRecord) (delivery.TaskRecord, bool) {
	if len(tasks) == 0 {
		return delivery.TaskRecord{}, false
	}
	if b != nil && activeSubagentTabID > 0 {
		if boundID := b.tabTasks[activeSubagentTabID]; boundID != "" {
			for _, t := range tasks {
				if t.ID == boundID {
					return t, true
				}
			}
		}
	}
	if b != nil {
		if selID := b.selectedTask[strings.TrimSpace(parentID)]; selID != "" {
			for _, t := range tasks {
				if t.ID == selID {
					return t, true
				}
			}
		}
	}
	return OrderSubagentTasks(tasks)[0], true
}

// ResolveTaskForTab 为指定顶层标签页解析并返回唯一归属的子智能体任务：
// 优先保持既有 1:1 绑定；未绑定时按持久化保存标题或未认领队列自动认领，杜绝「+」新建多个标签撞车同一任务。
func (b *SubagentTabBinder) ResolveTaskForTab(
	tabID int,
	parentID, savedTitle string,
	activeSubagentTabID int,
	siblingTabIDs []int,
	tasks []delivery.TaskRecord,
) (delivery.TaskRecord, bool) {
	if len(tasks) == 0 {
		return delivery.TaskRecord{}, false
	}
	if tabID <= 0 || b == nil {
		return b.ResolveSelectedTask(parentID, activeSubagentTabID, tasks)
	}
	if boundID := b.tabTasks[tabID]; boundID != "" {
		for _, t := range tasks {
			if t.ID == boundID {
				return t, true
			}
		}
	}

	claimed := make(map[string]bool, len(siblingTabIDs))
	for _, sid := range siblingTabIDs {
		if sid == tabID || sid <= 0 {
			continue
		}
		if tid := b.tabTasks[sid]; tid != "" {
			claimed[tid] = true
		}
	}
	ordered := OrderSubagentTasks(tasks)

	if st := strings.TrimSpace(savedTitle); st != "" {
		for _, t := range ordered {
			if claimed[t.ID] {
				continue
			}
			if FormatSubagentTaskTabTitle(t, tasks, false) == st ||
				FormatSubagentTaskTabTitle(t, tasks, true) == st ||
				sanitizeSubagentSingleLine(t.Description) == st {
				b.tabTasks[tabID] = t.ID
				return t, true
			}
		}
	}

	if selID := b.selectedTask[strings.TrimSpace(parentID)]; selID != "" && !claimed[selID] {
		for _, t := range ordered {
			if t.ID == selID {
				b.tabTasks[tabID] = t.ID
				return t, true
			}
		}
	}
	for _, t := range ordered {
		if !claimed[t.ID] {
			b.tabTasks[tabID] = t.ID
			return t, true
		}
	}
	picked, ok := b.ResolveSelectedTask(parentID, activeSubagentTabID, tasks)
	if ok {
		b.tabTasks[tabID] = picked.ID
	}
	return picked, ok
}

// BuildPanelTabMeta 生成单个子智能体顶层标签页的动态标题、完整悬停提示与精准待审批红点。
func (b *SubagentTabBinder) BuildPanelTabMeta(
	tabID int,
	parentID, savedTitle string,
	activeSubagentTabID int,
	siblingTabIDs []int,
	tasks []delivery.TaskRecord,
	pendingApproval func(childSessionID string) (bool, string),
	m locales.Messages,
) stateplugins.PanelTabMeta {
	en := isEnglishMessages(m)
	if task, ok := b.ResolveTaskForTab(tabID, parentID, savedTitle, activeSubagentTabID, siblingTabIDs, tasks); ok {
		title := FormatSubagentTaskTabTitle(task, tasks, en)
		waiting, detail := false, ""
		if task.State.IsActive() && pendingApproval != nil && strings.TrimSpace(task.ChildSessionID) != "" {
			waiting, detail = pendingApproval(strings.TrimSpace(task.ChildSessionID))
		}
		return stateplugins.PanelTabMeta{
			Title:   title,
			Tooltip: FormatSubagentTaskTabTooltip(task, title, waiting, detail, en),
			Unread:  waiting,
		}
	}
	anyWaiting := false
	if pendingApproval != nil {
		for _, t := range tasks {
			if t.State.IsActive() && strings.TrimSpace(t.ChildSessionID) != "" {
				if w, _ := pendingApproval(strings.TrimSpace(t.ChildSessionID)); w {
					anyWaiting = true
					break
				}
			}
		}
	}
	return stateplugins.PanelTabMeta{
		Title:  SubagentDefaultPanelTitle(en),
		Unread: anyWaiting,
	}
}

// SubagentDefaultPanelTitle 返回无绑定任务时的默认子智能体标签标题（统一「子智能体 / Sub-agents」）。
func SubagentDefaultPanelTitle(en bool) string {
	if en {
		return "Sub-agents"
	}
	return "子智能体"
}

func isEnglishMessages(m locales.Messages) bool {
	return strings.EqualFold(strings.TrimSpace(m.CommonStop()), "Stop")
}

// SubagentTaskDisplayTitle 返回单个子智能体任务的展示标题：优先使用 Description，其次提炼 Prompt 首句，再回退角色名或默认标题。
func SubagentTaskDisplayTitle(t delivery.TaskRecord, en bool) string {
	if desc := sanitizeSubagentSingleLine(t.Description); desc != "" {
		return desc
	}
	if derived := deriveSubagentTitleFromPrompt(t.Prompt); derived != "" {
		return derived
	}
	if ag := strings.TrimSpace(t.Agent); ag != "" {
		return "@" + ag
	}
	if en {
		return "Subtask"
	}
	return "子任务"
}

// FormatSubagentTaskTabTitle 为右侧面板顶栏生成易于区分的子智能体任务标题：
// 唯一标题直接展示任务名；重名任务优先附加角色名区分，同角色重名按创建顺序附加 #1/#2。
func FormatSubagentTaskTabTitle(t delivery.TaskRecord, tasks []delivery.TaskRecord, en bool) string {
	base := SubagentTaskDisplayTitle(t, en)
	if len(tasks) <= 1 {
		return base
	}
	sameBase := make([]delivery.TaskRecord, 0, 2)
	for _, cur := range tasks {
		if SubagentTaskDisplayTitle(cur, en) == base {
			sameBase = append(sameBase, cur)
		}
	}
	if len(sameBase) <= 1 {
		return base
	}
	sort.SliceStable(sameBase, func(i, j int) bool {
		if sameBase[i].CreatedAt != sameBase[j].CreatedAt {
			return sameBase[i].CreatedAt < sameBase[j].CreatedAt
		}
		return sameBase[i].ID < sameBase[j].ID
	})

	agent := strings.TrimSpace(t.Agent)
	sameAgent := make([]delivery.TaskRecord, 0, len(sameBase))
	for _, cur := range sameBase {
		if strings.TrimSpace(cur.Agent) == agent {
			sameAgent = append(sameAgent, cur)
		}
	}
	if agent != "" && len(sameAgent) < len(sameBase) {
		titled := base
		if base != "@"+agent {
			titled = base + " · @" + agent
		}
		if len(sameAgent) <= 1 {
			return titled
		}
		return fmt.Sprintf("%s #%d", titled, subagentTaskOrdinal(sameAgent, t.ID))
	}
	return fmt.Sprintf("%s #%d", base, subagentTaskOrdinal(sameBase, t.ID))
}

func subagentTaskOrdinal(group []delivery.TaskRecord, taskID string) int {
	for i, cur := range group {
		if cur.ID == taskID {
			return i + 1
		}
	}
	return 1
}

// FormatSubagentTaskTabTooltip 生成子智能体标签页悬停时的完整上下文提示（任务标题 · 角色 · 实时状态/审批摘要）。
func FormatSubagentTaskTabTooltip(t delivery.TaskRecord, title string, waiting bool, waitDetail string, en bool) string {
	parts := []string{title}
	if ag := strings.TrimSpace(t.Agent); ag != "" && title != "@"+ag && !strings.Contains(title, "@"+ag) {
		parts = append(parts, "@"+ag)
	}
	status := subagentStateLabel(t.State, en)
	if waiting {
		waitLabel := "等待审批"
		if en {
			waitLabel = "Waiting for approval"
		}
		if detail := strings.TrimSpace(waitDetail); detail != "" {
			status = waitLabel + " (" + detail + ")"
		} else {
			status = waitLabel
		}
	}
	if status != "" {
		parts = append(parts, status)
	}
	return strings.Join(parts, " · ")
}

func subagentStateLabel(st delivery.TaskState, en bool) string {
	if en {
		switch st {
		case delivery.TaskQueued:
			return "Queued"
		case delivery.TaskRunning:
			return "Running"
		case delivery.TaskDone:
			return "Done"
		case delivery.TaskFailed:
			return "Failed"
		case delivery.TaskStopped:
			return "Stopped"
		default:
			return ""
		}
	}
	switch st {
	case delivery.TaskQueued:
		return "排队中"
	case delivery.TaskRunning:
		return "进行中"
	case delivery.TaskDone:
		return "已完成"
	case delivery.TaskFailed:
		return "失败"
	case delivery.TaskStopped:
		return "已停止"
	default:
		return ""
	}
}

func sanitizeSubagentSingleLine(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return strings.Join(strings.Fields(trimmed), " ")
}

func deriveSubagentTitleFromPrompt(prompt string) string {
	inFence := false
	for _, line := range strings.Split(prompt, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || isSubagentDividerLine(s) {
			continue
		}
		s = stripSubagentMarkdownPrefix(s)
		s = sanitizeSubagentSingleLine(s)
		if s == "" {
			continue
		}
		s = firstSubagentSentence(s)
		s = strings.Trim(s, "：:，,、;；。！？.!?")
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		return truncateSubagentTitleRunes(s, maxDerivedSubagentTabTitleRunes)
	}
	return ""
}

func isSubagentDividerLine(s string) bool {
	if len(s) < 3 {
		return false
	}
	for _, r := range s {
		if r != '-' && r != '=' && r != '_' && r != '*' && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func stripSubagentMarkdownPrefix(s string) string {
	for {
		trimmed := strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(trimmed, "#"):
			s = strings.TrimLeft(trimmed, "#")
		case strings.HasPrefix(trimmed, ">"):
			s = strings.TrimPrefix(trimmed, ">")
		case strings.HasPrefix(trimmed, "- "), strings.HasPrefix(trimmed, "* "), strings.HasPrefix(trimmed, "• "):
			s = trimmed[2:]
		default:
			if rest, ok := stripSubagentOrderedListPrefix(trimmed); ok {
				s = rest
				continue
			}
			return trimmed
		}
	}
}

func stripSubagentOrderedListPrefix(s string) (string, bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(s) {
		return "", false
	}
	rest := s[i:]
	switch {
	case strings.HasPrefix(rest, ". "):
		return rest[2:], true
	case strings.HasPrefix(rest, ") "):
		return rest[2:], true
	case strings.HasPrefix(rest, "、"):
		return strings.TrimPrefix(rest, "、"), true
	default:
		return "", false
	}
}

func firstSubagentSentence(s string) string {
	for idx, r := range s {
		switch r {
		case '。', '？', '！':
			return s[:idx]
		case '.', '?', '!':
			next := idx + utf8.RuneLen(r)
			if next >= len(s) || s[next] == ' ' {
				return s[:idx]
			}
		}
	}
	return s
}

func truncateSubagentTitleRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	cut := runes[:maxRunes]
	if isSubagentASCIIAlnum(cut[len(cut)-1]) && isSubagentASCIIAlnum(runes[maxRunes]) {
		for i := len(cut) - 1; i >= maxRunes/2; i-- {
			if unicode.IsSpace(cut[i]) {
				return strings.TrimSpace(string(cut[:i]))
			}
		}
	}
	return strings.TrimSpace(string(cut))
}

func isSubagentASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}
