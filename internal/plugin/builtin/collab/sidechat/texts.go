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

	closeConfirmTitle   string
	closeConfirmDetail  string
	closeConfirmButton  string
	closeDontAskButton  string
	cancelLabel         string
	confirmToggleLabel  string
	confirmToggleTipOn  string
	confirmToggleTipOff string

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
	dispatchOpenMain    string
	dispatchOpenSession string
	bannerRunNow        string
	bannerWithdraw      string
	bannerCancel        string
	bannerRetry         string
	bannerDismiss       string

	settingsDefaultModelLabel  string
	settingsDefaultModelHint   string
	settingsDefaultModelFollow string
	settingsConfirmCloseLabel  string
	settingsConfirmCloseHint   string
	settingsSaveLabel          string
	settingsSavedToast         string
	settingsShortcutsDivider   string
	settingsShortcutSideBadge  string
	settingsShortcutBtwBadge   string
	settingsShortcutQuoteBadge string
	settingsShortcutQueueBadge string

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

	closeConfirmTitle:   "关闭侧边聊天？",
	closeConfirmDetail:  "该侧边聊天已有消息，关闭后将删除此子会话且无法恢复。",
	closeConfirmButton:  "关闭并删除",
	closeDontAskButton:  "不再询问并关闭",
	cancelLabel:         "取消",
	confirmToggleLabel:  "关闭确认",
	confirmToggleTipOn:  "关闭非空侧聊标签前弹出确认（点击关闭确认）",
	confirmToggleTipOff: "直接关闭侧聊标签不确认（点击开启确认）",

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
	dispatchOpenMain:    "查看主会话",
	dispatchOpenSession: "打开目标会话",
	bannerRunNow:        "立即执行",
	bannerWithdraw:      "撤回",
	bannerCancel:        "取消",
	bannerRetry:         "重试",
	bannerDismiss:       "移除",

	settingsDefaultModelLabel:  "默认模型",
	settingsDefaultModelHint:   "新建侧聊子会话默认使用的模型 ID，留空则跟随当前主会话模型。",
	settingsDefaultModelFollow: "跟随主会话模型",
	settingsConfirmCloseLabel:  "关闭标签前确认",
	settingsConfirmCloseHint:   "关闭已有消息的侧聊标签会删除子会话，开启后关闭前先确认。",
	settingsSaveLabel:          "保存设置",
	settingsSavedToast:         "侧边聊天设置已保存",
	settingsShortcutsDivider:   "快捷入口",
	settingsShortcutSideBadge:  "/side [问题]",
	settingsShortcutBtwBadge:   "/btw [问题]",
	settingsShortcutQuoteBadge: "划选文本 → 侧聊提问",
	settingsShortcutQueueBadge: "排队条 → 转入侧聊",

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

	closeConfirmTitle:   "Close side chat?",
	closeConfirmDetail:  "This side chat has messages. Closing it deletes the child session permanently.",
	closeConfirmButton:  "Close and delete",
	closeDontAskButton:  "Don't ask again & close",
	cancelLabel:         "Cancel",
	confirmToggleLabel:  "Confirm close",
	confirmToggleTipOn:  "Confirm before closing non-empty side-chat tabs (click to disable)",
	confirmToggleTipOff: "Close side-chat tabs immediately without asking (click to enable)",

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
	dispatchOpenMain:    "Open main chat",
	dispatchOpenSession: "Open session",
	bannerRunNow:        "Run now",
	bannerWithdraw:      "Withdraw",
	bannerCancel:        "Cancel",
	bannerRetry:         "Retry",
	bannerDismiss:       "Dismiss",

	settingsDefaultModelLabel:  "Default model",
	settingsDefaultModelHint:   "Model ID for new side-chat sessions; leave empty to follow the parent session.",
	settingsDefaultModelFollow: "Follow main session",
	settingsConfirmCloseLabel:  "Confirm before closing tab",
	settingsConfirmCloseHint:   "Show a confirmation prompt before closing a side-chat tab with messages.",
	settingsSaveLabel:          "Save settings",
	settingsSavedToast:         "Side-chat settings saved",
	settingsShortcutsDivider:   "Quick entries",
	settingsShortcutSideBadge:  "/side [question]",
	settingsShortcutBtwBadge:   "/btw [question]",
	settingsShortcutQuoteBadge: "Selection -> Ask in side chat",
	settingsShortcutQueueBadge: "Queue item -> Open in side chat",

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
