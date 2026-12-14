// ui_docs.go 构造定时任务插件的双语文案、Cmd+K 命令声明、输入框上方失败提醒槽位（composer_above）
// 与原生插件设置表单（native_settings）声明式文档。
package scheduled

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	cmdOpenPage = "scheduled"
	cmdCheckDue = "scheduled-check"

	actionAlertLook    = "look"
	actionAlertDismiss = "dismiss"
	actionOpenPage     = "open_page"
	actionCheckDue     = "check_due"

	maxAlertSummaryRunes = 240
)

type scheduledTexts struct {
	pluginName         string
	alertTitle         string
	cmdOpenTitle       string
	cmdOpenDescEmpty   string
	cmdCheckTitle      string
	cmdCheckDesc       string
	settingsTotal      string
	settingsEnabled    string
	settingsUnseen     string
	policyTitle        string
	policyDesc         string
	openPageBtn        string
	checkNowBtn        string
	lookBtn            string
	dismissBtn         string
	notifyFailedTitle  string
	notifyNoDue        string
	notifyOpenPageHint string
	unknownError       string
	english            bool
}

func textsForLocale(locale string) scheduledTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return scheduledTexts{
			pluginName:         "Scheduled Tasks",
			alertTitle:         "Scheduled Status",
			cmdOpenTitle:       "Scheduled Tasks",
			cmdOpenDescEmpty:   "Open the scheduled tasks management page",
			cmdCheckTitle:      "Check Scheduled Tasks Now",
			cmdCheckDesc:       "Scan and catch up any enabled due tasks",
			settingsTotal:      "Total tasks",
			settingsEnabled:    "Enabled",
			settingsUnseen:     "Unseen failures",
			policyTitle:        "Scheduling & Catch-up Policy",
			policyDesc:         "Checks 5 seconds after launch and catches up missed enabled tasks once (no burst). Skips overlapping runs while the previous session is still active, and never holds keep-awake while idle.",
			openPageBtn:        "Open Scheduled Tasks",
			checkNowBtn:        "Check Due Now",
			lookBtn:            "View",
			dismissBtn:         "Got it",
			notifyFailedTitle:  "Scheduled task failed",
			notifyNoDue:        "No scheduled tasks are currently due.",
			notifyOpenPageHint: "Opened Scheduled Tasks page.",
			unknownError:       "unknown error",
			english:            true,
		}
	}
	return scheduledTexts{
		pluginName:         "定时任务",
		alertTitle:         "定时任务状态",
		cmdOpenTitle:       "定时任务",
		cmdOpenDescEmpty:   "打开定时任务独立管理页",
		cmdCheckTitle:      "立即检查定时任务",
		cmdCheckDesc:       "扫描并触发已到期的启用任务",
		settingsTotal:      "任务总数",
		settingsEnabled:    "已启用",
		settingsUnseen:     "未看失败",
		policyTitle:        "调度与补跑策略",
		policyDesc:         "应用启动 5 秒后检查一次，对关闭期间错过周期的启用任务仅补跑一次；若上次触发的会话仍在运行则跳过本轮不叠跑；空闲等待时不占用系统防休眠。",
		openPageBtn:        "打开定时任务",
		checkNowBtn:        "立即检查到期",
		lookBtn:            "查看",
		dismissBtn:         "知道了",
		notifyFailedTitle:  "定时任务失败",
		notifyNoDue:        "当前没有到期的定时任务。",
		notifyOpenPageHint: "已打开定时任务页面。",
		unknownError:       "未知错误",
		english:            false,
	}
}

func (t scheduledTexts) formatFailureLine(task pluginapi.ScheduledTask) string {
	name := sanitizeSingleLine(task.Name, 64)
	if name == "" {
		name = sanitizeSingleLine(task.ID, 64)
	}
	reason := sanitizeSingleLine(task.LastError, 160)
	if reason == "" {
		reason = t.unknownError
	}
	var line string
	if strings.TrimSpace(task.LastSessionID) == "" {
		if t.english {
			line = fmt.Sprintf("Scheduled task %q could not start: %s", name, reason)
		} else {
			line = fmt.Sprintf("定时任务「%s」无法启动：%s", name, reason)
		}
	} else {
		if t.english {
			line = fmt.Sprintf("Scheduled task %q failed: %s", name, reason)
		} else {
			line = fmt.Sprintf("定时任务「%s」失败：%s", name, reason)
		}
	}
	return truncateRunes(line, maxAlertSummaryRunes)
}

func (t scheduledTexts) formatOtherFailures(others int) string {
	if t.english {
		return fmt.Sprintf("+%d more", others)
	}
	return fmt.Sprintf("另有 %d 个失败", others)
}

func (t scheduledTexts) formatPageSummary(total, enabled int) string {
	if total <= 0 {
		return t.cmdOpenDescEmpty
	}
	if t.english {
		return fmt.Sprintf("%d enabled · %d total", enabled, total)
	}
	return fmt.Sprintf("已启用 %d / 共 %d 项", enabled, total)
}

func (t scheduledTexts) formatCheckResult(triggered int) string {
	if triggered <= 0 {
		return t.notifyNoDue
	}
	if t.english {
		if triggered == 1 {
			return "Triggered 1 due scheduled task."
		}
		return fmt.Sprintf("Triggered %d due scheduled tasks.", triggered)
	}
	return fmt.Sprintf("已触发 %d 个到期定时任务。", triggered)
}

func countTaskStats(tasks []pluginapi.ScheduledTask) (total, enabled, unseen int) {
	total = len(tasks)
	for _, item := range tasks {
		if item.Enabled {
			enabled++
		}
		if item.UnseenFailure {
			unseen++
		}
	}
	return total, enabled, unseen
}

// buildCommandDecls 返回本地化的 Cmd+K / 命令面板条目声明（打开独立页与立即检查到期）。
func buildCommandDecls(locale string, tasks []pluginapi.ScheduledTask) []pluginapi.CommandDecl {
	txt := textsForLocale(locale)
	total, enabled, _ := countTaskStats(tasks)
	return []pluginapi.CommandDecl{
		{
			Name:        cmdOpenPage,
			Prefix:      "/",
			Title:       txt.cmdOpenTitle,
			Description: txt.formatPageSummary(total, enabled),
		},
		{
			Name:        cmdCheckDue,
			Prefix:      "/",
			Title:       txt.cmdCheckTitle,
			Description: txt.cmdCheckDesc,
		},
	}
}

// buildSettingsDocument 构造「设置 › 插件 › 定时任务」原生轻设置槽位文档（统计徽标、补跑策略与快捷按钮）。
func buildSettingsDocument(locale string, tasks []pluginapi.ScheduledTask) uischema.Document {
	txt := textsForLocale(locale)
	total, enabled, unseen := countTaskStats(tasks)

	enabledTone := uischema.ToneNeutral
	if enabled > 0 {
		enabledTone = uischema.ToneSuccess
	}
	unseenTone := uischema.ToneNeutral
	if unseen > 0 {
		unseenTone = uischema.ToneDanger
	}

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.pluginName,
		Priority:      pageOrder,
		Icon:          "clock",
		Nodes: []uischema.Node{
			{
				Kind:  uischema.NodeRow,
				Gap:   8,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{
						Kind: uischema.NodeBadge,
						Text: fmt.Sprintf("%s %d", txt.settingsTotal, total),
						Tone: uischema.ToneNeutral,
					},
					{
						Kind: uischema.NodeBadge,
						Text: fmt.Sprintf("%s %d", txt.settingsEnabled, enabled),
						Tone: enabledTone,
					},
					{
						Kind: uischema.NodeBadge,
						Text: fmt.Sprintf("%s %d", txt.settingsUnseen, unseen),
						Tone: unseenTone,
					},
				},
			},
			{
				Kind: uischema.NodeDivider,
			},
			{
				Kind:  uischema.NodeCallout,
				Title: txt.policyTitle,
				Text:  txt.policyDesc,
				Tone:  uischema.ToneInfo,
				Icon:  "clock",
			},
			{
				Kind:  uischema.NodeRow,
				Gap:   8,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{
						Kind:            uischema.NodeButton,
						ID:              actionOpenPage,
						Label:           txt.openPageBtn,
						Icon:            "clock",
						Style:           uischema.StyleSecondary,
						RequiresGesture: true,
					},
					{
						Kind:  uischema.NodeButton,
						ID:    actionCheckDue,
						Label: txt.checkNowBtn,
						Icon:  "refresh-cw",
						Style: uischema.StyleGhost,
					},
				},
			},
		},
	}
}

// buildAlertDocument 构造输入框上方 composer_above 状态提醒文档。
// 当存在未查看失败任务时展示最近一条失败摘要、其余失败计数与「查看」「知道了」按钮；
// 当无未查看失败时返回 Disabled=true 且空 Nodes 的合法文档以清空槽位，避免常驻打扰。
func buildAlertDocument(locale string, tasks []pluginapi.ScheduledTask) uischema.Document {
	txt := textsForLocale(locale)
	unseen := sortUnseenFailures(tasks)
	if len(unseen) == 0 {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            AlertSlotID,
			Priority:      pageOrder,
			Icon:          "clock",
			Disabled:      true,
		}
	}

	latest := unseen[0]
	failureLine := txt.formatFailureLine(latest)
	rowChildren := []uischema.Node{
		{
			Kind:    uischema.NodeText,
			Text:    failureLine,
			Muted:   true,
			Tooltip: failureLine,
		},
	}
	if len(unseen) > 1 {
		rowChildren = append(rowChildren, uischema.Node{
			Kind:  uischema.NodeText,
			Text:  txt.formatOtherFailures(len(unseen) - 1),
			Muted: true,
		})
	}
	rowChildren = append(rowChildren,
		uischema.Node{
			Kind:            uischema.NodeButton,
			ID:              actionAlertLook,
			Label:           txt.lookBtn,
			Style:           uischema.StyleGhost,
			RequiresGesture: true,
		},
		uischema.Node{
			Kind:    uischema.NodeButton,
			ID:      actionAlertDismiss,
			Label:   txt.dismissBtn,
			Tooltip: txt.dismissBtn,
			Style:   uischema.StyleGhost,
		},
	)

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            AlertSlotID,
		Badge:         fmt.Sprintf("%d", len(unseen)),
		Priority:      pageOrder,
		Icon:          "clock",
		Tooltip:       failureLine,
		Disabled:      false,
		Nodes: []uischema.Node{
			{
				Kind:     uischema.NodeRow,
				Gap:      8,
				Align:    "center",
				Wrap:     false,
				Children: rowChildren,
			},
		},
	}
}

func makeBadgeNode(text string, tone uischema.Tone) uischema.Node {
	return uischema.Node{
		Kind: uischema.NodeBadge,
		Text: text,
		Tone: tone,
	}
}

func sanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return truncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}
