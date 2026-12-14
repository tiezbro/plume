// panel_child.go 实现子智能体面板嵌入式子会话窗格的 6 个 c9e681b7 行为钩子：
// ModelBadgeTip、Placeholder、EmptySlot、RenderFirstUserMsg、RenderTurnFooter 与 FilterReplyText。
package subagents

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/tokens/theme"
)

// reportMatchesProse 1:1 对齐 c9e681b7 ReportMatchesProse：当任务已结束且终末助手正文
// 与结构化/文本回报结论重复时，供 FilterReplyText 折叠去重，避免在回报卡上方重复铺屏。
func reportMatchesProse(det panelTaskDetail, replyText string) bool {
	if det.State.IsActive() {
		return false
	}
	norm := func(raw string) string { return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ") }
	rep := norm(replyText)
	if rep == "" {
		return false
	}
	if res := norm(det.ResultText); res != "" && (rep == res || strings.Contains(res, rep)) {
		return true
	}
	if sr, ok := ParseStructuredReport(det.Yielded); ok && sr.Summary != "" {
		sum := norm(sr.Summary)
		if rep == sum || strings.Contains(sum, rep) {
			return true
		}
	}
	return false
}

func subagentModelBadgeTip() string {
	return localeText("子智能体使用各自角色配置的模型", "Subagents use the model configured for their role")
}

func subagentComposerPlaceholder(det panelTaskDetail) string {
	if det.IsProviderNative() {
		return localeText("外部引擎子智能体为只读视图", "Provider-native subagents are read-only")
	}
	switch det.State {
	case pluginapi.CollabTaskStateRunning:
		return localeText("向运行中的子智能体插话调整方向…", "Steer the running subagent…")
	case pluginapi.CollabTaskStateQueued:
		return localeText("子智能体排队中，开始运行后可插话调整", "Subagent is queued; steering is available once running")
	default:
		return localeText("该子任务已结束", "This subtask has finished")
	}
}

func (p *panelController) liveTaskDetail(taskID string) panelTaskDetail {
	m := *p.stateMemo.Peek()
	det := selectedTaskDetail(m)
	if taskID == "" || det.ID == taskID {
		return det
	}
	for _, t := range m.Tasks {
		if t.ID == taskID {
			return panelTaskDetail{
				CollabTaskSnapshot: t,
				ReadOnly:           t.IsProviderNative() || strings.TrimSpace(t.ChildSessionID) == "",
			}
		}
	}
	return det
}

func (p *panelController) buildChildPaneConfig(taskID string) ChildPaneConfig {
	det := p.liveTaskDetail(taskID)
	isNative := det.IsProviderNative()
	briefPrefix := fmt.Sprintf("%s-brief-%s", p.viewKey, sanitizeKeySeg(taskID))
	// 因为 ModelBadgeTip 与 Placeholder 为 ChildPaneOptions 静态字符串字段，
	// 须经 ui.Untrack 读取当前语种文案，避免在 DynamicOn 构建体内产生外层信号依赖触发整树重建。
	badgeTip := ui.Untrack(subagentModelBadgeTip)
	placeholder := ui.Untrack(func() string { return subagentComposerPlaceholder(det) })
	return ChildPaneConfig{
		ComposerDisabled:   det.State != pluginapi.CollabTaskStateRunning || isNative,
		ReadOnlyModelBadge: !isNative,
		ModelBadgeTip:      badgeTip,
		Placeholder:        placeholder,
		EmptySlot: func() {
			p.buildScrollableDetail(taskID)
		},
		RenderFirstUserMsg: func(msgText string, msgID int, _ float32) bool {
			text := firstNonEmpty(strings.TrimSpace(msgText), strings.TrimSpace(p.liveTaskDetail(taskID).Prompt))
			if text == "" {
				return false
			}
			buildTaskBrief(p.r, fmt.Sprintf("%s-%d", briefPrefix, msgID), text, p.briefOpen)
			return true
		},
		RenderTurnFooter: func(_ float32) {
			p.buildChildTurnFooter(taskID)
		},
		FilterReplyText: func(_ int, isLastReply bool, text string) string {
			if isLastReply && reportMatchesProse(p.liveTaskDetail(taskID), text) {
				return ""
			}
			return text
		},
	}
}

// buildChildTurnFooter 在本地子会话消息流底部响应式渲染结构化回报卡与 WayBack 续跑/重派入口。
func (p *panelController) buildChildTurnFooter(taskID string) {
	footerKey := fmt.Sprintf("%s-turn-footer-%s", p.viewKey, sanitizeKeySeg(taskID))
	ui.DynamicOn(func() string {
		det := selectedTaskDetail(*p.stateMemo.Get())
		return fmt.Sprintf("%s|%s|%d|%d|%d|%d|%t|%d|%s|%t|%d",
			det.ID, det.State, len(det.ResultText), len(det.Error), len(det.Yielded), len(det.YieldWarnings),
			det.Resumable, det.ResumedCount, det.StopReason, det.Incomplete, det.FinishedAt)
	}, func(_ string) {
		m := *p.stateMemo.Peek()
		det := selectedTaskDetail(m)
		hasReport := det.hasReportOutput()
		showWB := det.showWayBack()
		if !hasReport && !showWB {
			return
		}
		parentID := firstNonEmpty(det.ParentSessionID, m.View.ParentSessionID, p.v.SessionID)
		ui.Column().Key(footerKey).Style(
			s.Width(s.Fill), s.Gap(theme.Space8), s.Padding(theme.Space6, 0, theme.Space4, 0),
		).Children(func() {
			if hasReport {
				buildReportSection(p.r, footerKey+"-report", det, p.copiedUntil)
			}
			if showWB {
				buildWayBackRow(p.r, p.deps, footerKey+"-wb", parentID, det, p.wayBackDrafted)
			}
		})
	})
}
