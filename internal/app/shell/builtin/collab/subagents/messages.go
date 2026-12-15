// Package subagents 实现 plume.subagents 内置插件的 L3 原生 MyGo UI 贡献与宿主运行时集成。
// 本包严禁反向导入 plume/internal/app/shell，亦严禁直引 internal/plugin/host 或 pkg/pluginsdk。
// messages.go 提供子智能体插件自包含的中英双语文案（对齐 Electron messages.ts）、状态/耗时格式化与响应式主题色辅助。
package subagents

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

type msgBundle struct {
	en                                                                       bool
	PluginName, PluginDesc, PanelTitle, PanelDesc, EmptyTitle, EmptySubtitle string
	NoSessionTitle, NoOutputTitle                                            string
	TaskBriefHeader, ExpandAll, CollapseText, DefaultTaskTitle               string
	ReportToParent, ReportIncomplete, ReportUnsent, EmptyValue               string
	ContinueBtn, RedispatchBtn, DraftedBtn, WayBackTip                       string
	StopBtn, StopTaskTip, OpenPanelTip, DraftFilledToast                     string
	StatusQueued, StatusRunning, StatusStarting, StatusDone, StatusFailed    string
	StatusStopped, StatusWaitingApproval, ReconnectingLabel                  string
	EnvSectionTitle, MentionCategory, CmdOpenPanel, CmdStopAll               string
	DeliveryFromOne, DeliveryFromMany, DeliveryFailedOne, DeliveryFailedMany string
	DeliveryIncomplete                                                       string
	SteerPlaceholderRunning, SteerPlaceholderFinished, SteerPlaceholderEmpty string
	SteerPlaceholderQueued, ModelBadgeTip                                    string
	CopyReportLabel, CopiedLabel, PassedTrue, PassedFalse, BoolYes, BoolNo   string
}

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

// watchMemo 在订阅版本信号变化后重新派生可比较快照，统一消除包内重复的 `_ = sig.Get(); return ...` 模板。
func watchMemo[T comparable](rev ui.Reader[uint64], read func() T) *ui.Memo[T] {
	return ui.NewMemo(func() T {
		_ = rev.Get()
		return read()
	})
}

func uiNow() time.Time {
	if c := currentUIContext(); c != nil {
		return c.Now()
	}
	return time.Now()
}

func mountDynamicSecondTicker(activeFn func() bool) *ui.Signal[uint64] {
	tickSig, c := ui.NewSignal[uint64](0), currentUIContext()
	if c == nil {
		return tickSig
	}
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	var schedule func()
	schedule = func() {
		stop()
		cancel = c.After(time.Second, func() {
			if activeFn != nil && !ui.Untrack(activeFn) {
				stop()
				return
			}
			tickSig.Update(func(v uint64) uint64 { return v + 1 })
			schedule()
		})
	}
	ui.OnCleanup(stop)
	if activeFn == nil {
		schedule()
		return tickSig
	}
	ui.Watch(activeFn, func(active, _ bool) {
		if active && cancel == nil {
			schedule()
		} else if !active {
			stop()
		}
	})
	return tickSig
}

func isEnglishLocale(m locales.Messages) bool {
	if c := currentUIContext(); c != nil {
		if loc := strings.ToLower(strings.TrimSpace(ui.Untrack(c.Locale))); loc != "" {
			return strings.HasPrefix(loc, "en")
		}
	}
	return strings.HasPrefix(m.MenuAboutApp(), "About")
}

func readBundleForUI(c *ui.Context, m locales.Messages) func() msgBundle {
	readM := kit.ReadLocalesForUI(c, m)
	return func() msgBundle { return bundleForLocales(readM()) }
}
func bundleForLocales(m locales.Messages) msgBundle {
	return bundleByLang(strings.HasPrefix(m.MenuAboutApp(), "About"))
}
func bundleFor(m locales.Messages) msgBundle { return bundleByLang(isEnglishLocale(m)) }

func bundleByLang(en bool) msgBundle {
	if en {
		return msgBundle{
			en: true, PluginName: "Sub-agents", PanelTitle: "Sub-agents", EnvSectionTitle: "Sub-agents", MentionCategory: "Sub-agents",
			PluginDesc: "Dispatch specialized background sub-agents in parallel with role personas, structured handoffs, and live inspection.",
			PanelDesc:  "Inspect background sub-agent runs, structured findings, and steer active tasks.",
			EmptyTitle: "No sub-agents yet", EmptySubtitle: "Mention @explore, @review, or ask the assistant to delegate tasks in parallel.",
			NoSessionTitle: "Open a conversation first", NoOutputTitle: "No final output", DefaultTaskTitle: "Subtask",
			TaskBriefHeader: "Task from the main agent", ExpandAll: "Show all", CollapseText: "Show less",
			ReportToParent: "Reported to the main agent", ReportIncomplete: "Incomplete report", ReportUnsent: "Saved, not delivered to the main agent", EmptyValue: "None",
			ContinueBtn: "Continue", RedispatchBtn: "Re-dispatch", DraftedBtn: "Placed in composer", WayBackTip: "Places draft in main composer so you can edit before sending",
			StopBtn: "Stop", StopTaskTip: "Stop this sub-agent (main chat continues)", OpenPanelTip: "View in panel",
			DraftFilledToast: "Draft placed in parent composer (press Enter to send)",
			StatusQueued:     "Queued", StatusRunning: "Working", StatusStarting: "Starting", StatusDone: "Done", StatusFailed: "Failed", StatusStopped: "Stopped",
			StatusWaitingApproval: "Awaiting approval", ReconnectingLabel: "Reconnecting",
			CmdOpenPanel: "Toggle Sub-agents Panel", CmdStopAll: "Stop All Running Sub-agents",
			DeliveryFromOne: "Message from @%s", DeliveryFromMany: "Messages from %d sub-agents",
			DeliveryFailedOne: "failed", DeliveryFailedMany: "%d failed", DeliveryIncomplete: "incomplete",
			SteerPlaceholderRunning: "Steer this sub-agent (attachments allowed)", SteerPlaceholderQueued: "Waiting in queue…",
			SteerPlaceholderFinished: "This sub-agent has finished", SteerPlaceholderEmpty: "No sub-agents yet",
			ModelBadgeTip:   "Fixed when dispatched and cannot be changed mid-run. Change defaults in Settings › Agents.",
			CopyReportLabel: "Copy report", CopiedLabel: "Copied", PassedTrue: "Passed", PassedFalse: "Failed", BoolYes: "Yes", BoolNo: "No",
		}
	}
	return msgBundle{
		en: false, PluginName: "子智能体", PanelTitle: "子智能体", EnvSectionTitle: "子智能体", MentionCategory: "子智能体角色",
		PluginDesc: "后台并行派发专职子智能体（内置 8 种角色、支持自定义 Markdown 角色、检查点护栏与实时插话查看）。",
		PanelDesc:  "查看后台子智能体运行进度、结构化结论与发现，并在运行中实时插话。",
		EmptyTitle: "还没有派出子智能体", EmptySubtitle: "可在输入框输入 @explore / @review 提及角色，或让助手并行派发后台子任务。",
		NoSessionTitle: "先打开一个对话", NoOutputTitle: "没有最终回报", DefaultTaskTitle: "子任务",
		TaskBriefHeader: "主智能体交代的任务", ExpandAll: "展开全部", CollapseText: "收起",
		ReportToParent: "回报给主智能体", ReportIncomplete: "未完成的回报", ReportUnsent: "已保存，未送达主智能体", EmptyValue: "无",
		ContinueBtn: "接着跑", RedispatchBtn: "重新派发", DraftedBtn: "已放入输入框", WayBackTip: "填入主对话输入框，你可以修改后再发",
		StopBtn: "停止", StopTaskTip: "停止这个子智能体（不会影响主对话）", OpenPanelTip: "在右侧面板查看",
		DraftFilledToast: "已放入父会话输入框，确认后手动发送",
		StatusQueued:     "排队中", StatusRunning: "进行中", StatusStarting: "正在启动", StatusDone: "已完成", StatusFailed: "失败", StatusStopped: "已停止",
		StatusWaitingApproval: "等待审批", ReconnectingLabel: "重连中",
		CmdOpenPanel: "打开 / 收起子智能体面板", CmdStopAll: "停止当前会话全部运行中子智能体",
		DeliveryFromOne: "消息来自 @%s", DeliveryFromMany: "消息来自 %d 个子智能体",
		DeliveryFailedOne: "出错", DeliveryFailedMany: "%d 个出错", DeliveryIncomplete: "没做完",
		SteerPlaceholderRunning: "插话给这个子智能体，可添加附件", SteerPlaceholderQueued: "排队等待开始…",
		SteerPlaceholderFinished: "这个子智能体已结束", SteerPlaceholderEmpty: "还没有派出子智能体",
		ModelBadgeTip:   "派它出去时定下的，跑着的时候换不了。要换，去 设置 › 智能体。",
		CopyReportLabel: "复制报告", CopiedLabel: "已复制", PassedTrue: "通过", PassedFalse: "没通过", BoolYes: "是", BoolNo: "否",
	}
}

func (b msgBundle) statusLabel(st domain.TaskState) string {
	switch st {
	case domain.TaskQueued:
		return b.StatusQueued
	case domain.TaskRunning:
		return b.StatusRunning
	case domain.TaskDone:
		return b.StatusDone
	case domain.TaskFailed:
		return b.StatusFailed
	}
	return b.StatusStopped
}

func (b msgBundle) warningsSummary(n int) string {
	return fmt.Sprintf(chooseStr(b.en, "This result has %d schema mismatch(es)", "这份结果有 %d 处不符合约定的格式"), n)
}
func (b msgBundle) countPhrase(n int, enWord, zhWord string) string {
	return fmt.Sprintf("%d %s", n, chooseStr(b.en, enWord, zhWord))
}
func (b msgBundle) envAttention(running, queued int) string {
	var parts []string
	if running > 0 {
		parts = append(parts, b.countPhrase(running, "running", "个运行中"))
	}
	if queued > 0 {
		parts = append(parts, b.countPhrase(queued, "queued", "个排队中"))
	}
	return strings.Join(parts, " · ")
}
func (b msgBundle) headerMetaLine(st domain.TaskState, metrics domain.TaskMetrics) string {
	var parts []string
	if dur := domain.FormatElapsed(metrics.Elapsed); dur != "" && st != domain.TaskQueued {
		parts = append(parts, chooseStr(b.en, dur, chooseStr(st.IsActive(), "已运行 "+dur, "运行了 "+dur)))
	}
	if st != domain.TaskQueued {
		parts = append(parts, chooseStr(b.en && metrics.ToolCalls == 1, "1 call", b.countPhrase(metrics.ToolCalls, "calls", "次调用")))
	}
	return strings.Join(parts, " · ")
}
func (b msgBundle) taskCardStatus(st domain.TaskState, waiting, showCalls bool, metrics domain.TaskMetrics) string {
	parts := []string{chooseStr(waiting, b.StatusWaitingApproval, chooseStr(metrics.Reconnecting, b.ReconnectingLabel, b.statusLabel(st)))}
	if dur := domain.FormatElapsed(metrics.Elapsed); dur != "" && st != domain.TaskQueued {
		parts = append(parts, chooseStr(b.en, dur, chooseStr(st.IsActive(), "已运行 "+dur, "运行了 "+dur)))
	}
	if showCalls && st != domain.TaskQueued {
		parts = append(parts, chooseStr(b.en && metrics.ToolCalls == 1, "1 call", b.countPhrase(metrics.ToolCalls, "calls", "次调用")))
	}
	return strings.Join(parts, " · ")
}

func (b msgBundle) deliveryTooltipLine(e domain.SubagentDeliveryEntry, outcome string) string {
	label := strings.TrimSpace(e.Description)
	if outcome == "" {
		if st := domain.TaskState(strings.TrimSpace(e.Status)); st != "" {
			outcome = b.statusLabel(st)
		}
	}
	head := "@" + e.Agent
	if label != "" {
		head = fmt.Sprintf(chooseStr(b.en, "%s (@%s)", "%s（@%s）"), label, e.Agent)
	}
	if outcome == "" {
		return head
	}
	return head + chooseStr(!b.en && strings.HasSuffix(head, "）"), "— ", " — ") + outcome
}

func (b msgBundle) formatClockElapsed(d time.Duration) string {
	if d < 0 {
		return ""
	}
	total := int(d.Seconds())
	if mins := total / 60; mins >= 60 {
		return fmt.Sprintf("%d:%02d", mins/60, mins%60)
	}
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func (b msgBundle) severityLabel(sev string) string {
	if !b.en {
		if zh, ok := zhSeverityLabels[strings.ToLower(strings.TrimSpace(sev))]; ok {
			return zh
		}
	}
	return strings.ToUpper(strings.TrimSpace(sev))
}

func (b msgBundle) structuredKeyLabel(key string) string {
	trimmed := strings.TrimSpace(key)
	if !b.en {
		if zh, ok := zhStructuredKeyLabels[strings.ToLower(trimmed)]; ok {
			return zh
		}
	}
	return humanizeKey(trimmed)
}

func (b msgBundle) continueDraft(t domain.TaskRecord) string {
	if b.en {
		return fmt.Sprintf("Continue sub-agent @%s (resume %s): %s", t.Agent, t.ID, t.Description)
	}
	return fmt.Sprintf("请用 task 的 resume 继续子智能体「%s」（ID：%s），保留它的上下文与原身份，接着完成未做完的工作。", t.Description, t.ID)
}

func (b msgBundle) redispatchDraft(t domain.TaskRecord) string {
	head := fmt.Sprintf(chooseStr(b.en, "Re-dispatch a fresh @%s sub-agent task: %s", "请重新派发 @%s 子任务：%s"), t.Agent, t.Description)
	if prompt := strings.TrimSpace(t.Prompt); prompt != "" {
		return head + "\n\n" + prompt
	}
	return head
}

func (b msgBundle) roleDesc(r domain.RoleSpec) string {
	if !b.en && strings.TrimSpace(r.DescriptionZH) != "" {
		return r.DescriptionZH
	}
	return chooseStr(strings.TrimSpace(r.Description) != "", r.Description, r.DescriptionZH)
}

func panelShortcutHint() string { return chooseStr(runtime.GOOS == "darwin", "⌥⌘U", "Ctrl+Alt+U") }

var zhStructuredKeyLabels = map[string]string{
	"summary": "结论", "conclusion": "结论", "findings": "发现的问题", "files": "相关文件",
	"architecture": "结构关系", "report": "报告", "failures": "失败项", "command": "命令",
	"steps": "步骤", "stages": "阶段", "plan": "计划", "risks": "风险", "unknowns": "待确认",
	"problem": "问题", "failure": "失败", "why": "原因", "message": "信息",
	"location": "位置", "name": "名称", "what": "内容", "passed": "结果", "verdict": "结论",
}

var zhSeverityLabels = map[string]string{
	"critical": "严重", "blocker": "严重", "p0": "严重", "high": "高", "p1": "高",
	"error": "错误", "medium": "中", "moderate": "中", "p2": "中",
	"warning": "警告", "warn": "警告", "low": "低", "minor": "低", "p3": "低",
	"info": "提示", "note": "备注",
}

func humanizeKey(k string) string {
	var b strings.Builder
	prevLower := false
	for _, r := range k {
		if r == '_' || r == '-' {
			b.WriteByte(' ')
			prevLower = false
			continue
		}
		if prevLower && unicode.IsUpper(r) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
		prevLower = unicode.IsLower(r)
	}
	return strings.TrimSpace(b.String())
}

func looksLikePathOrCmd(str string) bool {
	if str == "" || strings.Contains(str, "\n") {
		return false
	}
	if strings.Contains(str, "/") && !strings.Contains(str, " ") {
		return true
	}
	for _, pfx := range []string{"go ", "npm ", "pnpm ", "cargo ", "pytest ", "git ", "bash ", "make "} {
		if strings.HasPrefix(str, pfx) {
			return true
		}
	}
	return false
}

// severityStyle 返回对齐 Electron 三档严重度色标（high 红、medium 深字+10%底、low 浅字+6%底）。
func severityStyle(sev string, pal theme.Palette) (bg, fg s.Color) {
	switch rank := domain.StructuredSeverityRank(sev); {
	case rank <= 2:
		return pal.Danger.Alpha(0.14), pal.Danger
	case rank <= 4:
		return pal.Ink.Alpha(0.10), pal.Ink
	default:
		return pal.Ink.Alpha(0.06), pal.InkMuted
	}
}

func incompleteReportNote(errText, answer string) string {
	if errText != "" {
		return errText
	}
	if idx := strings.Index(answer, "\n\n"); idx >= 0 {
		answer = answer[:idx]
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(answer), "⚠"))
}

func orderRosterTasks(tasks []domain.TaskRecord) []domain.TaskRecord {
	out := append([]domain.TaskRecord(nil), tasks...)
	sort.SliceStable(out, func(i, j int) bool {
		if ai, aj := out[i].State.IsActive(), out[j].State.IsActive(); ai != aj {
			return ai
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func deliveryEntryMoodAndOutcome(e domain.SubagentDeliveryEntry, msg msgBundle) (display.AvatarMood, string, bool) {
	st, sr := domain.TaskState(strings.TrimSpace(e.Status)), domain.StopReason(strings.TrimSpace(e.StopReason))
	if st == domain.TaskFailed {
		return display.AvatarMoodFailed, msg.DeliveryFailedOne, true
	}
	if st == domain.TaskStopped || (sr != domain.StopNone && sr != domain.StopDone) {
		return display.AvatarMoodStopped, msg.DeliveryIncomplete, false
	}
	return display.AvatarMoodDone, "", false
}

func palInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
}
func palMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })
}
func palFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkFaint })
}
func palDanger(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Danger })
}
func palLineSoft(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.LineSoft })
}
func palLine(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Line })
}
func palShell(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Shell })
}
