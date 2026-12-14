// copy.go 提供 sidechat 原生视图的零重建响应式双语文案辅助（组合 locales 通用词条与 i18n.Say）。
package sidechat

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/i18n"

	"plume/internal/infra/locales"
)

func isEnglishLocale(locale string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en")
}

func say(zh, en string) string {
	return i18n.Say(func(l string) string {
		if isEnglishLocale(l) {
			return en
		}
		return zh
	})
}

func sayFmt(zhFmt, enFmt string, args ...any) string {
	return i18n.Say(func(l string) string {
		if isEnglishLocale(l) {
			return fmt.Sprintf(enFmt, args...)
		}
		return fmt.Sprintf(zhFmt, args...)
	})
}

// --- 面板与空态文案 ---

func textPanelTitle() string { return say("侧边聊天", "Side chat") }
func textEmptySubtitle() string {
	return say("围绕当前对话聊一聊", "Talk about the current conversation")
}
func textComposerPlaceholder() string {
	return say("问点关于这个会话的事", "Ask something about this session")
}

// ComposerPlaceholder 返回侧边聊天子会话输入框的响应式中英占位文案。
func ComposerPlaceholder() string { return textComposerPlaceholder() }

func textStartSideChat() string { return say("开始侧边聊天", "Start side chat") }
func textSendLabel() string     { return locales.CommonSend() }

// --- 关闭确认弹窗文案 ---

func textCloseConfirmTitle() string { return say("关闭侧边聊天？", "Close the side chat?") }
func textCloseConfirmDetail() string {
	return say("这个侧边聊天将被删除，且无法恢复。", "This side chat will be deleted and can't be restored.")
}
func textCloseConfirmDontAsk() string { return say("不再询问", "Don't ask again") }
func textCloseAndDelete() string      { return say("关闭侧边聊天", "Close side chat") }
func textCancel() string              { return locales.CommonCancel() }

// --- 任务条（TaskStrip）文案 ---

func textRunNowTip() string     { return say("立即执行", "Run now") }
func textWithdrawTip() string   { return say("撤回这个任务", "Withdraw this task") }
func textRetryTaskTip() string  { return say("重试或继续", "Retry or continue") }
func textRemoveTaskTip() string { return say("从列表移除", "Remove from list") }

// --- 派单卡片（DispatchCard）文案 ---

func textDispatchBadge() string  { return say("任务交办", "Task dispatch") }
func textDispatchToMain() string { return say("交给主会话", "Main session") }
func textDispatchToMainTip() string {
	return say("排进主会话的队列，它做完手上的活再做", "Queue it on the main session, after what it is doing now")
}
func textDispatchContinue(title string) string {
	return sayFmt("交给「%s」接着做", "Continue in “%s”", title)
}
func textDispatchContinueTip() string {
	return say("把要改的发给这个会话，在它已有的改动上接着做", "Send the changes to this session and let it carry on from its earlier work")
}
func textDispatchToNew() string { return say("开新会话", "New session") }
func textDispatchToNewTip() string {
	return say("在这个项目里另开一个会话去做，主会话不动", "Do it in a separate conversation in this project; the main session is left alone")
}
func textDispatchDoHere() string { return say("在这里做", "Do it here") }
func textDispatchDoHereTip() string {
	return say("就在这个侧边聊天里做", "Do it in this side chat")
}
func textDispatchReportBack() string { return say("做完送回", "Report back") }
func textDispatchReportBackOnTip() string {
	return say(
		"做完送回：它每做完一轮，结果交回这个侧边聊天（点了关掉）",
		"Report back: each time it finishes a turn, the result comes back to this side chat (click to turn off)",
	)
}
func textDispatchReportBackOffTip() string {
	return say(
		"做完不送回：结果只留在那个会话里（点了打开）",
		"No report back: the result stays in that session (click to turn on)",
	)
}
func textDispatchModelLabel() string   { return say("模型", "Model") }
func textDispatchModelInherit() string { return say("默认模型", "Default model") }
func textDispatchEffortLabel() string  { return say("思考档位", "Thinking effort") }
func textDispatchEffortInherit() string {
	return say("默认档位", "Default effort")
}
func textDispatchDoneMain() string { return say("已交给主会话", "Sent to main session") }
func textDispatchDoneExisting(title string) string {
	return sayFmt("已交给「%s」", "Sent to “%s”", title)
}
func textDispatchDoneNew() string       { return say("新会话", "New chat") }
func textDispatchDoneHere() string      { return say("在这里做", "Do it here") }
func textDispatchDoneDismissed() string { return say("已忽略", "Dismissed") }
func textDispatchDoneStopped() string   { return say("已中断", "Interrupted") }
func textDispatchStatusFailed() string  { return say("没跑完", "Stopped short") }
func textDispatchOpenSession() string   { return say("打开目标会话", "Open session") }
func textDispatchPreparing() string {
	return say("准备任务交办…", "Preparing task dispatch…")
}

type effortOption struct {
	value string
	label func() string
}

var thinkingEffortOptions = []effortOption{
	{value: "", label: textDispatchEffortInherit},
	{value: "off", label: locales.SettingsThinkingOff},
	{value: "minimal", label: locales.SettingsThinkingMinimal},
	{value: "low", label: locales.SettingsThinkingLow},
	{value: "medium", label: locales.SettingsThinkingMedium},
	{value: "high", label: locales.SettingsThinkingHigh},
	{value: "xhigh", label: locales.SettingsThinkingXHigh},
}

func effortLabelFor(effort string) string {
	norm := strings.ToLower(strings.TrimSpace(effort))
	for _, opt := range thinkingEffortOptions {
		if opt.value == norm {
			return opt.label()
		}
	}
	return effort
}

// --- 设置页（Settings）文案 ---

func textSettingsFollowMainLabel() string {
	return say("跟随主会话模型", "Follow main session model")
}
func textSettingsFollowMainHint() string {
	return say(
		"开启后新建侧边聊天自动沿用当前主会话模型，关闭后使用下方指定的默认模型。",
		"New side chats inherit the active main session model when enabled.",
	)
}
func textSettingsDefaultModelLabel() string { return say("默认模型", "Default model") }
func textSettingsDefaultModelHint() string {
	return say(
		"新建侧边聊天默认使用的模型，留空时跟随当前主会话模型。",
		"Default model for new side-chat sessions; leave empty to follow the main session.",
	)
}
func textSettingsConfirmCloseLabel() string {
	return say("关闭标签前确认", "Confirm before closing tab")
}
func textSettingsConfirmCloseHint() string {
	return say(
		"关闭已有消息的侧边聊天会删除该子会话，开启后关闭前弹出确认框。",
		"Closing a side chat with messages deletes its sub-session. Show a confirmation dialog first.",
	)
}
func textSettingsSavedNotice() string {
	return say("侧边聊天设置已保存", "Side-chat settings saved")
}
func textSettingsShortcutsLabel() string { return say("快捷入口", "Shortcuts") }
func textSettingsShortcutPanel() string  { return say("开关面板", "Toggle panel") }
func textSettingsShortcutBtw() string    { return say("主框提问", "Quick ask") }
