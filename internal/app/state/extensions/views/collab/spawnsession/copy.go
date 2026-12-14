// copy.go 提供遵循零重建语言切换契约的响应式文案解析、思考档位标签与工作树状态徽标格式化。
package spawnsession

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
)

type effortOption struct {
	value string
	label func() string
}

var thinkingEffortOptions = []effortOption{
	{value: "off", label: locales.SettingsThinkingOff},
	{value: "low", label: locales.SettingsThinkingLow},
	{value: "medium", label: locales.SettingsThinkingMedium},
	{value: "high", label: locales.SettingsThinkingHigh},
}

// localizedText 经 i18n.Say 响应窗口语言变化，仅应在 func() string / Memo / Watch 等响应式闭包内求值。
func localizedText(zh, en string) string {
	return i18n.Say(func(loc string) string {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(loc)), "en") {
			return en
		}
		return zh
	})
}

func textOfferHeadline() string {
	return localizedText("要另开一个会话吗？", "Start a separate chat for this?")
}
func textOfferNeverAsk() string { return localizedText("以后不再问", "Don't ask again") }
func textOfferNeverTip() string {
	return localizedText("以后都在当前对话里做，不再弹这张卡", "Always do it in the current chat and stop showing this card")
}
func textOfferStayHere() string { return localizedText("就在这里做", "Do it here") }
func textOfferOpenNew() string  { return localizedText("开新会话", "New chat") }
func textOfferNewTip() string {
	return localizedText("另开一个会话去做这件事，这个对话接着做手上的事", "Do it in a separate chat; this one keeps going with the current work")
}
func textOfferCollapseTip() string { return localizedText("收起卡片", "Collapse card") }
func textOfferExpandTip() string   { return localizedText("展开卡片", "Expand card") }
func textOfferOffered() string {
	return localizedText("问过要不要另开会话", "Asked about a separate chat")
}
func textOfferChoiceNew() string  { return localizedText("另开会话", "Separate chat") }
func textOfferChoiceHere() string { return localizedText("就在这里做", "Done here") }

func textCardWriting() string { return localizedText("建议新会话", "Suggesting a chat") }
func textCardNoted() string   { return localizedText("建议了新会话", "Suggested a chat") }
func textCardStarted() string { return locales.TrayNewSessionFallback() }
func textHandOffTitle() string {
	return localizedText("移交给新会话", "Handed off to a new chat")
}
func textWorktreeLabel() string { return locales.WtToggleLabel() }
func textWorktreeOnTip() string {
	return localizedText("将在独立工作树里开始这个会话（点击关闭）", "Starts in its own worktree (click to disable)")
}
func textWorktreeOffTip() string {
	return localizedText("在独立工作树里开始这个会话", "Start in an isolated worktree")
}
func textModelDefault() string { return localizedText("默认模型", "Default model") }
func textEffortLabel() string  { return localizedText("思考档位", "Thinking") }
func textCardStart() string    { return localizedText("开始", "Start") }
func textCardStarting() string { return localizedText("正在开启…", "Starting…") }
func textCardStartTip() string {
	return localizedText("在这个项目里另开一个会话去做，当前对话不动", "Runs it as a separate chat in this project. You stay where you are.")
}
func textCardDismissTip() string { return localizedText("收起这条建议", "Dismiss suggestion") }
func textCardInherited() string {
	return localizedText("在原对话里提的", "Made in the original chat")
}
func textCardDismissed() string  { return localizedText("已收起", "Dismissed") }
func textCardWithdrawn() string  { return localizedText("已撤回", "Withdrawn") }
func textCardExpired() string    { return localizedText("已过期", "Expired") }
func textCardFailed() string     { return localizedText("没跑完", "Stopped short") }
func textCardRetry() string      { return locales.CommonRetry() }
func textOriginBadge() string    { return localizedText("来源会话", "Origin chat") }
func textBackToOrigin() string   { return localizedText("回到来源会话", "Back to origin") }
func textOpenSessionTip() string { return localizedText("打开关联会话", "Open linked session") }
func textLinkedCount(n int) string {
	return i18n.Say(func(loc string) string {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(loc)), "en") {
			if n == 1 {
				return "1 linked chat"
			}
			return fmt.Sprintf("%d linked chats", n)
		}
		return fmt.Sprintf("%d 个关联会话", n)
	})
}

func effortLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "off":
		return locales.SettingsThinkingOff()
	case "minimal":
		return locales.SettingsThinkingMinimal()
	case "low":
		return locales.SettingsThinkingLow()
	case "medium":
		return locales.SettingsThinkingMedium()
	case "high":
		return locales.SettingsThinkingHigh()
	case "xhigh":
		return locales.SettingsThinkingXHigh()
	case "max":
		return locales.SettingsThinkingMax()
	case "ultra":
		return locales.SettingsThinkingUltra()
	default:
		return strings.TrimSpace(raw)
	}
}

func linkStatusLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "working", "active":
		return localizedText("进行中", "Running")
	case "waiting", "waiting_approval":
		return localizedText("等待处理", "Waiting")
	case "done", "completed":
		return localizedText("已完成", "Done")
	case "stopped", "cancelled", "canceled":
		return localizedText("已停止", "Stopped")
	case "failed", "error":
		return textCardFailed()
	case "archived":
		return localizedText("已归档", "Archived")
	default:
		return localizedText("已开始", "Started")
	}
}

func formatWorktreeBadge(wt *pluginapi.WorktreeStatusResponse, linkBranch string) (string, display.BadgeTone) {
	branch := strings.TrimSpace(linkBranch)
	if wt != nil && wt.HasActiveWorktree {
		branch = firstNonEmpty(wt.Branch, wt.CurrentBranch, branch)
		switch {
		case wt.Detached || !wt.Exists:
			return firstNonEmpty(branch, textWorktreeLabel()) + " · " + localizedText("工作树分离", "Detached"), display.BadgeWarning
		case wt.Conflicted:
			return firstNonEmpty(branch, textWorktreeLabel()) + " · " + localizedText("同步冲突", "Conflicted"), display.BadgeDanger
		case wt.Dirty || len(wt.Uncommitted) > 0:
			return firstNonEmpty(branch, textWorktreeLabel()) + " · " + localizedText("有未提交改动", "Dirty"), display.BadgeWarning
		default:
			return firstNonEmpty(branch, localizedText("工作树干净", "Clean")), display.BadgeSuccess
		}
	}
	if branch != "" {
		return branch, display.BadgeInfo
	}
	return "", display.BadgeNeutral
}
