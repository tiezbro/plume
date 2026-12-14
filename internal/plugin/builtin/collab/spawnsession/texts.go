// texts.go 维护 plume.spawn-session 的声明式设置页、环境区与汇报文案及状态标签格式化辅助函数。
package spawnsession

import (
	"fmt"
	"strings"
)

type spawnTexts struct {
	english bool

	pluginName         string
	pluginDesc         string
	offerCardSlotTitle string
	toolCardSlotTitle  string
	composerAboveTitle string
	envSectionTitle    string

	settingsOffersLabel string
	settingsOffersDesc  string
	settingsDismissed   string
	settingsClearBtn    string
	settingsActiveLinks string
	settingsClearedMsg  string

	btnOpenSession       string
	waitingApprovalBadge string
	offerWaitingText     string
	cmdViewLinkedTitle   string
	cmdViewLinkedDesc    string
	cmdOpenLinkedTitle   string
	cmdOpenLinkedDesc    string
	cmdNoLinkedMsg       string

	statusRunning  string
	statusWaiting  string
	statusDone     string
	statusStopped  string
	statusFailed   string
	statusStarted  string
	statusArchived string

	emptyReportPlaceholder string
	reportHeaderDone       string
	reportHeaderFailed     string
}

var zhTexts = spawnTexts{
	english: false,

	pluginName:         "开新会话与移交",
	pluginDesc:         "允许助手按需建议或开启新顶层会话、移交进行中任务、自动回传阶段汇报并在完成后归档。",
	offerCardSlotTitle: "另开会话确认",
	toolCardSlotTitle:  "新会话卡片",
	composerAboveTitle: "关联会话联动",
	envSectionTitle:    "关联会话",

	settingsOffersLabel: "另开会话前先问我",
	settingsOffersDesc:  "你在对话里提了一件和手上的事无关的新任务时，先问你要另开一个会话，还是就在当前对话里做。",
	settingsDismissed:   "已忽略建议",
	settingsClearBtn:    "清空已忽略记录",
	settingsActiveLinks: "已绑定回传会话",
	settingsClearedMsg:  "已清空忽略的会话建议记录。",

	btnOpenSession:       "打开会话",
	waitingApprovalBadge: "等待审批",
	offerWaitingText:     "等你选要不要另开会话",
	cmdViewLinkedTitle:   "跳转到关联会话",
	cmdViewLinkedDesc:    "打开当前对话派生出的最高优先级关联会话（等待审批优先于运行中）",
	cmdOpenLinkedTitle:   "打开关联会话",
	cmdOpenLinkedDesc:    "按会话 ID 或短名跳转到指定关联会话",
	cmdNoLinkedMsg:       "当前会话暂无关联会话。",

	statusRunning:  "进行中",
	statusWaiting:  "等待审批",
	statusDone:     "已完成",
	statusStopped:  "已停止",
	statusFailed:   "未完成",
	statusStarted:  "已开始",
	statusArchived: "已归档",

	emptyReportPlaceholder: "（该派生会话本轮未产出文本回复）",
	reportHeaderDone:       "已完成汇报",
	reportHeaderFailed:     "异常结束汇报",
}

var enTexts = spawnTexts{
	english: true,

	pluginName:         "Spawn & Hand Off Sessions",
	pluginDesc:         "Propose or launch linked top-level sessions, hand off in-progress work, report summaries back, and archive on completion.",
	offerCardSlotTitle: "Separate Chat Prompt",
	toolCardSlotTitle:  "Spawned Session Card",
	composerAboveTitle: "Linked Session Bar",
	envSectionTitle:    "Related chats",

	settingsOffersLabel: "Ask before starting a separate chat",
	settingsOffersDesc:  "When you bring up a task unrelated to the current work, ask whether to start a separate chat or do it in this one.",
	settingsDismissed:   "Dismissed suggestions",
	settingsClearBtn:    "Clear dismissed list",
	settingsActiveLinks: "Linked report-back chats",
	settingsClearedMsg:  "Cleared dismissed session suggestions.",

	btnOpenSession:       "Open chat",
	waitingApprovalBadge: "Waiting approval",
	offerWaitingText:     "Waiting for your choice on a separate chat",
	cmdViewLinkedTitle:   "Jump to Linked Chat",
	cmdViewLinkedDesc:    "Open the highest-priority linked session (waiting approval > running > latest)",
	cmdOpenLinkedTitle:   "Open Linked Chat",
	cmdOpenLinkedDesc:    "Jump to a specific linked session by ID or handle",
	cmdNoLinkedMsg:       "No linked sessions for this chat.",

	statusRunning:  "Running",
	statusWaiting:  "Waiting",
	statusDone:     "Done",
	statusStopped:  "Stopped",
	statusFailed:   "Failed",
	statusStarted:  "Started",
	statusArchived: "Archived",

	emptyReportPlaceholder: "(No assistant reply text in this turn)",
	reportHeaderDone:       "Turn completed",
	reportHeaderFailed:     "Turn ended with error",
}

func textsForLocale(locale string) spawnTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return enTexts
	}
	return zhTexts
}

func (t spawnTexts) linkStatusLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "working", "active":
		return t.statusRunning
	case "waiting", "waiting_approval":
		return t.statusWaiting
	case "done", "completed":
		return t.statusDone
	case "stopped", "cancelled", "canceled":
		return t.statusStopped
	case "failed", "error":
		return t.statusFailed
	case "archived":
		return t.statusArchived
	default:
		return t.statusStarted
	}
}

func (t spawnTexts) formatDismissedCount(n int) string {
	return fmt.Sprintf("%s %d / %d", t.settingsDismissed, n, MaxDismissedIDs)
}
