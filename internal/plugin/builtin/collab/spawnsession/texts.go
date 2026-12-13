// texts.go 维护 plume.spawn-session 的完整中英双语界面文案与状态标签格式化辅助函数。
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

	proposalPendingBadge   string
	proposalStartedBadge   string
	proposalDismissedBadge string
	proposalWithdrawnBadge string
	proposalExpiredBadge   string
	proposalInheritedBadge string
	offerPendingBadge      string
	offerAcceptedBadge     string
	offerDeclinedBadge     string
	handOffBadge           string

	btnStartProposal  string
	btnDismiss        string
	btnOpenSession    string
	btnBackOrigin     string
	btnOfferOpenNew   string
	btnOfferStayHere  string
	btnOfferNeverAsk  string
	labelWorktree     string
	labelWorktreeTip  string
	labelModel        string
	labelModelHint    string
	labelThinking     string
	labelContextFresh string
	labelContextFork  string
	labelOrigin       string
	labelLinkedCount  string
	labelWorktreeBr   string

	offerHeadline     string
	proposalCardTitle string
	handOffCardTitle  string
	startedCardTitle  string

	statusRunning  string
	statusWaiting  string
	statusDone     string
	statusStopped  string
	statusFailed   string
	statusStarted  string
	statusArchived string

	wtDirty      string
	wtConflicted string
	wtClean      string
	wtDetached   string

	effortDefault string
	effortOff     string
	effortLow     string
	effortMedium  string
	effortHigh    string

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

	proposalPendingBadge:   "待启动",
	proposalStartedBadge:   "已开启",
	proposalDismissedBadge: "已忽略",
	proposalWithdrawnBadge: "已撤回",
	proposalExpiredBadge:   "已过期",
	proposalInheritedBadge: "原对话建议",
	offerPendingBadge:      "等待选择",
	offerAcceptedBadge:     "另开会话",
	offerDeclinedBadge:     "就在这里做",
	handOffBadge:           "已移交",

	btnStartProposal:  "批准并开启",
	btnDismiss:        "忽略",
	btnOpenSession:    "打开会话",
	btnBackOrigin:     "回到来源会话",
	btnOfferOpenNew:   "开新会话",
	btnOfferStayHere:  "就在这里做",
	btnOfferNeverAsk:  "以后不再问",
	labelWorktree:     "使用独立工作树",
	labelWorktreeTip:  "在隔离 Git 工作树中运行新会话，避免与当前目录互相修改冲突",
	labelModel:        "覆盖模型（可选）",
	labelModelHint:    "留空使用默认模型",
	labelThinking:     "思考档位",
	labelContextFresh: "全新上下文",
	labelContextFork:  "继承当前上下文",
	labelOrigin:       "来源会话",
	labelLinkedCount:  "关联会话",
	labelWorktreeBr:   "工作树",

	offerHeadline:     "要另开一个会话吗？",
	proposalCardTitle: "建议新会话",
	handOffCardTitle:  "移交给新会话",
	startedCardTitle:  "新会话",

	statusRunning:  "进行中",
	statusWaiting:  "等待审批",
	statusDone:     "已完成",
	statusStopped:  "已停止",
	statusFailed:   "未完成",
	statusStarted:  "已开始",
	statusArchived: "已归档",

	wtDirty:      "有未提交改动",
	wtConflicted: "同步冲突",
	wtClean:      "工作树干净",
	wtDetached:   "工作树分离",

	effortDefault: "跟随默认",
	effortOff:     "关闭",
	effortLow:     "低",
	effortMedium:  "中",
	effortHigh:    "高",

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

	proposalPendingBadge:   "Pending",
	proposalStartedBadge:   "Started",
	proposalDismissedBadge: "Dismissed",
	proposalWithdrawnBadge: "Withdrawn",
	proposalExpiredBadge:   "Expired",
	proposalInheritedBadge: "From origin chat",
	offerPendingBadge:      "Waiting",
	offerAcceptedBadge:     "Separate chat",
	offerDeclinedBadge:     "Done here",
	handOffBadge:           "Handed off",

	btnStartProposal:  "Approve & Start",
	btnDismiss:        "Dismiss",
	btnOpenSession:    "Open chat",
	btnBackOrigin:     "Back to origin",
	btnOfferOpenNew:   "New chat",
	btnOfferStayHere:  "Do it here",
	btnOfferNeverAsk:  "Don't ask again",
	labelWorktree:     "Use isolated worktree",
	labelWorktreeTip:  "Run the spawned session in its own Git worktree to avoid editing conflicts",
	labelModel:        "Model override (optional)",
	labelModelHint:    "Leave blank for default model",
	labelThinking:     "Thinking effort",
	labelContextFresh: "Fresh context",
	labelContextFork:  "Forked context",
	labelOrigin:       "Origin chat",
	labelLinkedCount:  "Linked chats",
	labelWorktreeBr:   "Worktree",

	offerHeadline:     "Start a separate chat for this?",
	proposalCardTitle: "Suggested chat",
	handOffCardTitle:  "Handed off to a new chat",
	startedCardTitle:  "New chat",

	statusRunning:  "Running",
	statusWaiting:  "Waiting",
	statusDone:     "Done",
	statusStopped:  "Stopped",
	statusFailed:   "Failed",
	statusStarted:  "Started",
	statusArchived: "Archived",

	wtDirty:      "Dirty",
	wtConflicted: "Conflicted",
	wtClean:      "Clean",
	wtDetached:   "Detached",

	effortDefault: "Default",
	effortOff:     "Off",
	effortLow:     "Low",
	effortMedium:  "Medium",
	effortHigh:    "High",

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

func (t spawnTexts) proposalStatusLabel(st ProposalStatus) string {
	switch st {
	case ProposalStarted:
		return t.proposalStartedBadge
	case ProposalDismissed:
		return t.proposalDismissedBadge
	case ProposalWithdrawn:
		return t.proposalWithdrawnBadge
	case ProposalExpired:
		return t.proposalExpiredBadge
	case ProposalInherited:
		return t.proposalInheritedBadge
	case ProposalOfferAccepted:
		return t.offerAcceptedBadge
	case ProposalOfferDeclined:
		return t.offerDeclinedBadge
	default:
		return t.proposalPendingBadge
	}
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

func (t spawnTexts) effortLabel(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "":
		return t.effortDefault
	case "off":
		return t.effortOff
	case "low":
		return t.effortLow
	case "medium":
		return t.effortMedium
	case "high":
		return t.effortHigh
	default:
		return strings.TrimSpace(effort)
	}
}

func (t spawnTexts) formatDismissedCount(n int) string {
	return fmt.Sprintf("%s %d / %d", t.settingsDismissed, n, MaxDismissedIDs)
}

func (t spawnTexts) formatLinkedSummary(n int) string {
	if t.english {
		if n == 1 {
			return "1 linked chat"
		}
		return fmt.Sprintf("%d linked chats", n)
	}
	return fmt.Sprintf("%d 个关联会话", n)
}
