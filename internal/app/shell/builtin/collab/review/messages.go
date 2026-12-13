// messages.go 提供 plume.review 插件自包含的中英双语文案与语言环境判定辅助，避免修改全局 locales 生成文件。
package review

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	reviewdomain "plume/internal/plugin/builtin/collab/review"
)

type uiText struct {
	PluginName              string
	PluginDesc              string
	SlashDesc               string
	SlashArgHint            string
	CmdKTitle               string
	CmdKGroupFallback       string
	EffortLabel             string
	EffortLow               string
	EffortMedium            string
	EffortHigh              string
	EffortLowDesc           string
	EffortMediumDesc        string
	EffortHighDesc          string
	UsageLabel              string
	UsageHint               string
	BriefTitle              string
	BriefPending            string
	BriefFailed             string
	BriefReady              string
	BriefBackground         string
	BriefFocus              string
	BriefFiles              string
	BriefPlanBadge          string
	PreviewIntentBtn        string
	PreviewIntentTip        string
	InvalidArgsPrefix       string
	DispatchFailedText      string
	DelegateRequiredNotice  string
	SubagentSessionRejected string
	English                 bool
}

var zhText = uiText{
	PluginName:              "代码审阅",
	PluginDesc:              "通过 /review 编排多路审阅子智能体或主会话检查本地改动、PR 与指定文件，沉淀审阅简报并汇总决策。",
	SlashDesc:               "审阅本地改动、PR、分支或指定文件",
	SlashArgHint:            "[目标] [--effort low|medium|high] [--comment]",
	CmdKTitle:               "代码审阅",
	CmdKGroupFallback:       "操作",
	EffortLabel:             "默认审阅力度",
	EffortLow:               "轻量",
	EffortMedium:            "标准",
	EffortHigh:              "深度",
	EffortLowDesc:           "单路快速扫描，聚焦明显缺陷、边界错误与回归风险。",
	EffortMediumDesc:        "3 路并行审阅并做合并校验驳斥，保留原始发现并明确处置（默认）。",
	EffortHighDesc:          "全面多路审阅（4 路专项并行加逐条独立对抗驳斥），深挖并发、生命周期、安全边界与架构测试缺口。",
	UsageLabel:              "斜杠命令",
	UsageHint:               "/review [目标] [--effort low|medium|high] [--comment]",
	BriefTitle:              "审阅简报",
	BriefPending:            "正在写入简报…",
	BriefFailed:             "写入失败",
	BriefReady:              "已就绪",
	BriefBackground:         "背景",
	BriefFocus:              "关注点",
	BriefFiles:              "涉及文件",
	BriefPlanBadge:          "含已批准计划",
	PreviewIntentBtn:        "预览 intent.md",
	PreviewIntentTip:        "在右侧预览面板打开审阅简报 intent.md",
	InvalidArgsPrefix:       "/review 参数无效：",
	DispatchFailedText:      "无法在当前会话发起代码审阅，请先确认已选择可用模型。",
	DelegateRequiredNotice:  "当前未启用子智能体，请前往「设置 › 智能体」开启子智能体后再运行 /review。",
	SubagentSessionRejected: "子智能体会话不支持审阅自身改动，请回到主对话后执行 /review。",
	English:                 false,
}

var enText = uiText{
	PluginName:              "Code Review",
	PluginDesc:              "Orchestrates review subagents or single-session passes via /review for local changes, PRs, and files with a shared intent brief.",
	SlashDesc:               "Review local changes, PRs, refs, or specific files",
	SlashArgHint:            "[target] [--effort low|medium|high] [--comment]",
	CmdKTitle:               "Code Review",
	CmdKGroupFallback:       "Actions",
	EffortLabel:             "Default Review Effort",
	EffortLow:               "Low",
	EffortMedium:            "Medium",
	EffortHigh:              "High",
	EffortLowDesc:           "Single fast pass focusing on clear bugs, broken invariants, and regressions.",
	EffortMediumDesc:        "3 parallel review passes with consolidated rebuttal while preserving original findings (default).",
	EffortHighDesc:          "4 specialized parallel passes with per-finding adversarial rebuttal covering concurrency, security, and architecture.",
	UsageLabel:              "Slash Command",
	UsageHint:               "/review [target] [--effort low|medium|high] [--comment]",
	BriefTitle:              "Review Brief",
	BriefPending:            "Writing brief…",
	BriefFailed:             "Failed",
	BriefReady:              "Ready",
	BriefBackground:         "Background",
	BriefFocus:              "Focus",
	BriefFiles:              "Files",
	BriefPlanBadge:          "Approved Plan",
	PreviewIntentBtn:        "Preview intent.md",
	PreviewIntentTip:        "Open review brief intent.md in the preview panel",
	InvalidArgsPrefix:       "Invalid /review arguments: ",
	DispatchFailedText:      "Unable to start code review in the current session.",
	DelegateRequiredNotice:  "Subagents are disabled. Enable subagents in Settings › Agents before running /review.",
	SubagentSessionRejected: "Cannot run /review inside a subagent session to review its own changes. Return to the main conversation first.",
	English:                 true,
}

func isEnglishLocaleTag(tag string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(tag)), "en")
}

func isEnglishMessages(m locales.Messages) bool {
	return strings.EqualFold(strings.TrimSpace(m.MenuFile()), "file")
}

func textForMessages(m locales.Messages) uiText {
	if isEnglishMessages(m) {
		return enText
	}
	return zhText
}

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func currentUILocale() string {
	if c := currentUIContext(); c != nil {
		return strings.TrimSpace(ui.Untrack(c.Locale))
	}
	return ""
}

func readTextForUI(c *ui.Context, m locales.Messages) func() uiText {
	return func() uiText {
		if c != nil {
			if loc := strings.TrimSpace(c.Locale()); loc != "" {
				return textForMessages(locales.In(loc))
			}
		}
		return textForMessages(m)
	}
}

func textForUI(m locales.Messages) uiText {
	if loc := currentUILocale(); loc != "" {
		return textForMessages(locales.In(loc))
	}
	return textForMessages(m)
}

func textForApp(a *state.App) uiText {
	if a != nil && a.Host.ChosenLocale != nil {
		if loc := strings.TrimSpace(a.Host.ChosenLocale()); loc != "" {
			if isEnglishLocaleTag(loc) {
				return enText
			}
			return zhText
		}
	}
	if isEnglishLocaleTag(i18n.Locale()) {
		return enText
	}
	return zhText
}

func effortLabel(t uiText, eff reviewdomain.Effort) string {
	switch reviewdomain.NormalizeEffort(string(eff)) {
	case reviewdomain.EffortLow:
		return t.EffortLow
	case reviewdomain.EffortHigh:
		return t.EffortHigh
	default:
		return t.EffortMedium
	}
}

func effortDesc(t uiText, eff reviewdomain.Effort) string {
	switch reviewdomain.NormalizeEffort(string(eff)) {
	case reviewdomain.EffortLow:
		return t.EffortLowDesc
	case reviewdomain.EffortHigh:
		return t.EffortHighDesc
	default:
		return t.EffortMediumDesc
	}
}

func fileCountLabel(t uiText, n int) string {
	if t.English {
		if n == 1 {
			return "1 file"
		}
		return fmt.Sprintf("%d files", n)
	}
	return fmt.Sprintf("%d 个文件", n)
}
