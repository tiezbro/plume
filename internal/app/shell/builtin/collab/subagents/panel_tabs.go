// panel_tabs.go 管理子智能体右侧多标签页的 1:1 任务绑定、会话归属解析与自动区分标题生成。
package subagents

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/tokens/icons"
)

const maxDerivedTabTitleRunes = 24

func (p *Plugin) listTasksForSession(parentID string) []domain.TaskRecord {
	if p == nil || !p.enabled.Load() {
		return nil
	}
	sid := strings.TrimSpace(parentID)
	if sid == "" {
		return nil
	}
	reg := p.Registry()
	if reg == nil {
		return nil
	}
	return reg.Store().ListTasks(sid)
}

// resolveSessionForPanelTab 解析指定面板标签页所属父会话：
// 依次核对独立弹出窗、当前活跃面板栏、历史会话持久化面板槽与已绑定任务记录，避免主窗切会话后错读弹出窗标题。
func (p *Plugin) resolveSessionForPanelTab(tabID int) string {
	if p == nil {
		return ""
	}
	if p.app != nil && tabID > 0 {
		for _, pw := range p.app.Panels.PanelWindows {
			if pw != nil && pw.Tab != nil && pw.Tab.Id == tabID {
				if sid := strings.TrimSpace(pw.OwnerSessionID); sid != "" {
					return sid
				}
			}
		}
		for _, tab := range p.app.Panels.PanelTabs {
			if tab != nil && tab.Id == tabID {
				if sid := strings.TrimSpace(p.app.ActiveSessionID()); sid != "" {
					return sid
				}
				break
			}
		}
		for sid, sp := range p.app.Panels.SessionPanels {
			if sp == nil || strings.TrimSpace(sid) == "" {
				continue
			}
			for _, tab := range sp.Tabs {
				if tab != nil && tab.Id == tabID {
					return strings.TrimSpace(sid)
				}
			}
		}
	}
	if tid := p.panelTabTasks[tabID]; tid != "" {
		if reg := p.Registry(); reg != nil {
			if task, ok := reg.Store().GetTask(tid); ok && strings.TrimSpace(task.ParentID) != "" {
				return strings.TrimSpace(task.ParentID)
			}
		}
	}
	if p.app != nil {
		return strings.TrimSpace(p.app.ActiveSessionID())
	}
	return ""
}

func (p *Plugin) lookupPanelTab(tabID int) *state.PanelTab {
	if p == nil || p.app == nil || tabID <= 0 {
		return nil
	}
	for _, tab := range p.app.Panels.PanelTabs {
		if tab != nil && tab.Id == tabID {
			return tab
		}
	}
	for _, pw := range p.app.Panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Id == tabID {
			return pw.Tab
		}
	}
	for _, sp := range p.app.Panels.SessionPanels {
		if sp == nil {
			continue
		}
		for _, tab := range sp.Tabs {
			if tab != nil && tab.Id == tabID {
				return tab
			}
		}
	}
	return nil
}

// resolveSelectedTask 返回当前会话优先选中的子智能体任务；
// 若右侧面板正激活某个绑定了本会话任务的标签页，优先与顶栏当前标签同步，使灵动岛高亮保持一致。
func (p *Plugin) resolveSelectedTask(parentID string, tasks []domain.TaskRecord) domain.TaskRecord {
	if p != nil && p.app != nil && p.app.Panels.PanelOpen {
		if cur := p.app.ActivePanelTab(); cur != nil && cur.Kind == state.PanelTabKind(domain.PanelKind) {
			if boundID := p.panelTabTasks[cur.Id]; boundID != "" {
				for _, t := range tasks {
					if t.ID == boundID {
						return t
					}
				}
			}
		}
	}
	selID := p.selectedTask[parentID]
	for _, t := range tasks {
		if t.ID == selID {
			return t
		}
	}
	return orderRosterTasks(tasks)[0]
}

// claimedTaskIDsExcluding 统计当前窗口与独立弹出窗中除 excludeTabID 之外已被其他子智能体标签认领的任务 ID。
func (p *Plugin) claimedTaskIDsExcluding(excludeTabID int, parentID string) map[string]bool {
	claimed := map[string]bool{}
	if p == nil || p.app == nil {
		return claimed
	}
	kind := state.PanelTabKind(domain.PanelKind)
	record := func(tab *state.PanelTab) {
		if tab == nil || tab.Id == excludeTabID || tab.Kind != kind {
			return
		}
		if tid := p.panelTabTasks[tab.Id]; tid != "" {
			claimed[tid] = true
		}
	}
	for _, tab := range p.app.Panels.PanelTabs {
		record(tab)
	}
	for _, pw := range p.app.Panels.PanelWindows {
		if pw != nil && (parentID == "" || pw.OwnerSessionID == parentID) {
			record(pw.Tab)
		}
	}
	return claimed
}

// resolveTaskForPanelTab 为指定顶层标签页解析并返回唯一归属的子智能体任务：
// 优先保持既有 1:1 绑定；未绑定时按保存标题或未认领队列自动认领，杜绝「+」新建多个标签撞车同一任务。
func (p *Plugin) resolveTaskForPanelTab(tabID int, parentID string, tasks []domain.TaskRecord) (domain.TaskRecord, bool) {
	if len(tasks) == 0 {
		return domain.TaskRecord{}, false
	}
	if tabID <= 0 {
		return p.resolveSelectedTask(parentID, tasks), true
	}
	if boundID := p.panelTabTasks[tabID]; boundID != "" {
		for _, t := range tasks {
			if t.ID == boundID {
				return t, true
			}
		}
	}
	claimed := p.claimedTaskIDsExcluding(tabID, parentID)
	ordered := orderRosterTasks(tasks)

	// 重启恢复历史面板标签时，若持久化标题恰好命中某个未认领任务，则优先还原该绑定。
	if tab := p.lookupPanelTab(tabID); tab != nil {
		if savedTitle := strings.TrimSpace(tab.Title); savedTitle != "" {
			zhMsg, enMsg := bundleByLang(false), bundleByLang(true)
			for _, t := range ordered {
				if claimed[t.ID] {
					continue
				}
				if formatTaskTabTitle(t, tasks, zhMsg) == savedTitle ||
					formatTaskTabTitle(t, tasks, enMsg) == savedTitle ||
					sanitizeSingleLineTitle(t.Description) == savedTitle {
					p.panelTabTasks[tabID] = t.ID
					return t, true
				}
			}
		}
	}

	if selID := p.selectedTask[parentID]; selID != "" && !claimed[selID] {
		for _, t := range ordered {
			if t.ID == selID {
				p.panelTabTasks[tabID] = t.ID
				return t, true
			}
		}
	}
	for _, t := range ordered {
		if !claimed[t.ID] {
			p.panelTabTasks[tabID] = t.ID
			return t, true
		}
	}
	picked := p.resolveSelectedTask(parentID, tasks)
	p.panelTabTasks[tabID] = picked.ID
	return picked, true
}

func (p *Plugin) findPanelTabForTask(taskID string) *state.PanelTab {
	if p == nil || p.app == nil || taskID == "" {
		return nil
	}
	kind := state.PanelTabKind(domain.PanelKind)
	for _, tab := range p.app.Panels.PanelTabs {
		if tab != nil && tab.Kind == kind && p.panelTabTasks[tab.Id] == taskID {
			return tab
		}
	}
	return nil
}

func (p *Plugin) findUnboundSubagentTab(tasks []domain.TaskRecord) *state.PanelTab {
	if p == nil || p.app == nil {
		return nil
	}
	valid := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		valid[t.ID] = true
	}
	kind := state.PanelTabKind(domain.PanelKind)
	for _, tab := range p.app.Panels.PanelTabs {
		if tab == nil || tab.Kind != kind {
			continue
		}
		boundID := p.panelTabTasks[tab.Id]
		if boundID == "" || !valid[boundID] {
			return tab
		}
	}
	return nil
}

func (p *Plugin) findPreferredSubagentTab(sessionID string) *state.PanelTab {
	if p == nil || p.app == nil {
		return nil
	}
	kind := state.PanelTabKind(domain.PanelKind)
	if cur := p.app.ActivePanelTab(); cur != nil && cur.Kind == kind {
		return cur
	}
	if selID := p.selectedTask[sessionID]; selID != "" {
		if matched := p.findPanelTabForTask(selID); matched != nil {
			return matched
		}
	}
	return p.app.FindPanelTabByKind(kind)
}

func (p *Plugin) initialTabTitleForTask(taskID string, tasks []domain.TaskRecord) string {
	msg := bundleFor(locales.In(locales.ActiveLocale()))
	if taskID != "" {
		for _, t := range tasks {
			if t.ID == taskID {
				return formatTaskTabTitle(t, tasks, msg)
			}
		}
	}
	return msg.PanelTitle
}

func (p *Plugin) activatePanelTab(tab *state.PanelTab, sessionID, taskID string, tasks []domain.TaskRecord) {
	if p == nil || p.app == nil || tab == nil {
		return
	}
	a := p.app
	a.DropActiveStartTab()
	a.Panels.PanelOpen = true
	a.Panels.ActivePanelTabID = tab.Id
	if tab.Icon == nil {
		tab.Icon = icons.Bot
	}
	if title := p.initialTabTitleForTask(taskID, tasks); title != "" {
		tab.Title = title
	}
	if sessionID != "" && taskID != "" {
		p.selectedTask[sessionID] = taskID
	}
	if p.shellHost.SyncCurrentSessionPanelPersistence != nil {
		p.shellHost.SyncCurrentSessionPanelPersistence()
	}
}

func (p *Plugin) clearSessionTabBindings(parentID string) {
	if p == nil || strings.TrimSpace(parentID) == "" {
		return
	}
	reg := p.Registry()
	for tabID, taskID := range p.panelTabTasks {
		if p.resolveSessionForPanelTab(tabID) == parentID {
			delete(p.panelTabTasks, tabID)
			continue
		}
		if reg != nil && taskID != "" {
			if task, ok := reg.Store().GetTask(taskID); ok && task.ParentID == parentID {
				delete(p.panelTabTasks, tabID)
			}
		}
	}
}

// taskDisplayTitle 返回单个子智能体任务的展示标题：优先使用任务摘要描述，其次自动从首句提示词提炼，最后回退角色名或默认标题。
func taskDisplayTitle(t domain.TaskRecord, msg msgBundle) string {
	if desc := sanitizeSingleLineTitle(t.Description); desc != "" {
		return desc
	}
	if derived := deriveTitleFromPrompt(t.Prompt); derived != "" {
		return derived
	}
	if ag := strings.TrimSpace(t.Agent); ag != "" {
		return "@" + ag
	}
	return msg.DefaultTaskTitle
}

// formatTaskTabTitle 为右侧面板顶栏生成易于区分的子智能体任务标题：
// 唯一标题直接展示干净的任务名；同一会话出现重名任务时，优先附加角色名区分，同角色重名再按创建顺序附加 #1/#2。
func formatTaskTabTitle(t domain.TaskRecord, tasks []domain.TaskRecord, msg msgBundle) string {
	base := taskDisplayTitle(t, msg)
	if len(tasks) <= 1 {
		return base
	}
	sameBase := make([]domain.TaskRecord, 0, 2)
	for _, cur := range tasks {
		if taskDisplayTitle(cur, msg) == base {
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
	sameAgent := make([]domain.TaskRecord, 0, len(sameBase))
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
		return fmt.Sprintf("%s #%d", titled, taskOrdinalInGroup(sameAgent, t.ID))
	}
	return fmt.Sprintf("%s #%d", base, taskOrdinalInGroup(sameBase, t.ID))
}

func taskOrdinalInGroup(group []domain.TaskRecord, taskID string) int {
	for i, cur := range group {
		if cur.ID == taskID {
			return i + 1
		}
	}
	return 1
}

// formatTaskTabTooltip 生成标签页悬停时的完整上下文提示（完整任务标题、角色名、实时状态与待审批摘要）。
func formatTaskTabTooltip(t domain.TaskRecord, title string, waiting bool, waitDetail string, msg msgBundle) string {
	parts := []string{title}
	if ag := strings.TrimSpace(t.Agent); ag != "" && title != "@"+ag && !strings.Contains(title, "@"+ag) {
		parts = append(parts, "@"+ag)
	}
	status := msg.statusLabel(t.State)
	if waiting {
		status = chooseStr(waitDetail != "", msg.StatusWaitingApproval+" ("+waitDetail+")", msg.StatusWaitingApproval)
	}
	if status != "" {
		parts = append(parts, status)
	}
	return strings.Join(parts, " · ")
}

func sanitizeSingleLineTitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return strings.Join(strings.Fields(trimmed), " ")
}

// deriveTitleFromPrompt 在任务缺少显式 Description 时，从 Prompt 提取首句干净短标题用于区分标签页。
func deriveTitleFromPrompt(prompt string) string {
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
		if inFence || isDividerLine(s) {
			continue
		}
		s = stripMarkdownLinePrefix(s)
		s = sanitizeSingleLineTitle(s)
		if s == "" {
			continue
		}
		s = firstSentence(s)
		s = strings.Trim(s, "：:，,、;；。！？.!?")
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		return truncateTitleRunes(s, maxDerivedTabTitleRunes)
	}
	return ""
}

func isDividerLine(s string) bool {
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

func stripMarkdownLinePrefix(s string) string {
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
			if rest, ok := stripOrderedListPrefix(trimmed); ok {
				s = rest
				continue
			}
			return trimmed
		}
	}
}

func stripOrderedListPrefix(s string) (string, bool) {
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

func firstSentence(s string) string {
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

func truncateTitleRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	cut := runes[:maxRunes]
	if isASCIILetterOrDigit(cut[len(cut)-1]) && isASCIILetterOrDigit(runes[maxRunes]) {
		for i := len(cut) - 1; i >= maxRunes/2; i-- {
			if unicode.IsSpace(cut[i]) {
				return strings.TrimSpace(string(cut[:i]))
			}
		}
	}
	return strings.TrimSpace(string(cut))
}

func isASCIILetterOrDigit(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}
