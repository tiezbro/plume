// texts.go 提供 plume.side-chat 自包含的中英双语文案（zh-Hans / en）与格式化辅助。
package sidechat

import (
	"fmt"
	"strings"
)

type sideTexts struct {
	en bool

	pluginName string
	pluginDesc string

	panelTitle          string
	panelSubtitle       string
	emptySubtitle       string
	composerPlaceholder string
	newTabLabel         string
	defaultTabTitleFmt  string

	selectionAskLabel string
	queueOpenLabel    string
	slashSideDesc     string
	cmdToggleTitle    string
	cmdToggleDesc     string
	cmdNewTabTitle    string
	cmdNewTabDesc     string

	closeConfirmTitle  string
	closeConfirmDetail string
	closeConfirmButton string
	closeDontAskButton string
	cancelLabel        string

	dispatchCardTitle   string
	dispatchPending     string
	dispatchQueued      string
	dispatchRunning     string
	dispatchSteered     string
	dispatchSent        string
	dispatchDone        string
	dispatchFailed      string
	dispatchStopped     string
	dispatchDismissed   string
	dispatchActionQueue string
	dispatchActionSteer string
	dispatchActionSend  string
	dispatchActionDrop  string
	bannerRunNow        string
	bannerWithdraw      string
	bannerCancel        string
	bannerRetry         string
	bannerDismiss       string

	startPaneSummaryFmt string
	startPaneUnreadFmt  string
}

var zhTexts = sideTexts{
	en: false,

	pluginName: "侧边聊天",
	pluginDesc: "围绕当前主会话开启多标签旁路子会话，不污染主转录，支持 12,000 字增量同步、父会话队列交办与跨会话发信。",

	panelTitle:          "侧边聊天",
	panelSubtitle:       "围绕当前对话聊一聊，不进主会话转录",
	emptySubtitle:       "开启旁路标签向侧聊提问，不打断主会话节奏",
	composerPlaceholder: "问点关于这个会话的事",
	newTabLabel:         "新建侧聊标签",
	defaultTabTitleFmt:  "侧聊 %d",

	selectionAskLabel: "在侧边聊天中提问",
	queueOpenLabel:    "在侧边聊天中打开",
	slashSideDesc:     "在侧边聊天中开启或提问，不打断当前主会话",
	cmdToggleTitle:    "打开或收起侧边聊天",
	cmdToggleDesc:     "在右侧面板打开或收起当前主会话的侧边聊天",
	cmdNewTabTitle:    "新建侧边聊天标签",
	cmdNewTabDesc:     "围绕当前主会话新建一个独立的侧边聊天标签",

	closeConfirmTitle:  "关闭侧边聊天？",
	closeConfirmDetail: "该侧边聊天已有消息，关闭后将删除此子会话且无法恢复。",
	closeConfirmButton: "关闭并删除",
	closeDontAskButton: "不再询问并关闭",
	cancelLabel:        "取消",

	dispatchCardTitle:   "任务交办",
	dispatchPending:     "待确认",
	dispatchQueued:      "已排队",
	dispatchRunning:     "主会话执行中",
	dispatchSteered:     "已插话",
	dispatchSent:        "已立即发送",
	dispatchDone:        "已完成",
	dispatchFailed:      "失败",
	dispatchStopped:     "已中断",
	dispatchDismissed:   "已忽略",
	dispatchActionQueue: "排入主队列",
	dispatchActionSteer: "插话引导",
	dispatchActionSend:  "立即发送",
	dispatchActionDrop:  "忽略",
	bannerRunNow:        "立即执行",
	bannerWithdraw:      "撤回",
	bannerCancel:        "取消",
	bannerRetry:         "重试",
	bannerDismiss:       "移除",

	startPaneSummaryFmt: "%d 个侧边聊天",
	startPaneUnreadFmt:  "%d · 未读",
}

var enTexts = sideTexts{
	en: true,

	pluginName: "Side Chat",
	pluginDesc: "Run multi-tab side conversations alongside the main chat without polluting its transcript, with 12,000-char delta sync and parent dispatch.",

	panelTitle:          "Side Chat",
	panelSubtitle:       "Talk alongside the current conversation without polluting it",
	emptySubtitle:       "Open a side-chat tab to explore questions without interrupting the main chat",
	composerPlaceholder: "Ask something about this session",
	newTabLabel:         "New side-chat tab",
	defaultTabTitleFmt:  "Side chat %d",

	selectionAskLabel: "Ask in side chat",
	queueOpenLabel:    "Open in side chat",
	slashSideDesc:     "Open or ask in a side chat without interrupting the main session",
	cmdToggleTitle:    "Open or collapse side chat",
	cmdToggleDesc:     "Toggle the side chat panel for the active main session",
	cmdNewTabTitle:    "New side chat tab",
	cmdNewTabDesc:     "Open a new side chat tab for the active main session",

	closeConfirmTitle:  "Close side chat?",
	closeConfirmDetail: "This side chat has messages. Closing it deletes the child session permanently.",
	closeConfirmButton: "Close and delete",
	closeDontAskButton: "Don't ask again & close",
	cancelLabel:        "Cancel",

	dispatchCardTitle:   "Task Dispatch",
	dispatchPending:     "Pending",
	dispatchQueued:      "Queued",
	dispatchRunning:     "Running in main",
	dispatchSteered:     "Steered",
	dispatchSent:        "Sent now",
	dispatchDone:        "Done",
	dispatchFailed:      "Failed",
	dispatchStopped:     "Stopped",
	dispatchDismissed:   "Dismissed",
	dispatchActionQueue: "Enqueue",
	dispatchActionSteer: "Steer",
	dispatchActionSend:  "Send now",
	dispatchActionDrop:  "Dismiss",
	bannerRunNow:        "Run now",
	bannerWithdraw:      "Withdraw",
	bannerCancel:        "Cancel",
	bannerRetry:         "Retry",
	bannerDismiss:       "Dismiss",

	startPaneSummaryFmt: "%d side chats",
	startPaneUnreadFmt:  "%d · unread",
}

func textsForLocale(locale string) sideTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return enTexts
	}
	return zhTexts
}

func (t sideTexts) dispatchStatusLabel(status string) (label, tone string) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued":
		return t.dispatchQueued, "info"
	case "running":
		return t.dispatchRunning, "info"
	case "steered":
		return t.dispatchSteered, "info"
	case "sent":
		return t.dispatchSent, "success"
	case "done":
		return t.dispatchDone, "success"
	case "failed":
		return t.dispatchFailed, "danger"
	case "stopped", "cancelled":
		return t.dispatchStopped, "warning"
	case "dismissed", "ignored":
		return t.dispatchDismissed, "neutral"
	default:
		return t.dispatchPending, "warning"
	}
}

func (t sideTexts) defaultTabTitle(index int) string {
	if index < 1 {
		index = 1
	}
	return fmt.Sprintf(t.defaultTabTitleFmt, index)
}
