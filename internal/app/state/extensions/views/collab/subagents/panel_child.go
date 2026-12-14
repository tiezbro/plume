// panel_child.go 实现子智能体面板嵌入式子会话窗格的 6 个 c9e681b7 行为钩子：
// ModelBadgeTip、Placeholder、EmptySlot、RenderFirstUserMsg、RenderTurnFooter 与 FilterReplyText。
package subagents

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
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

// buildWayBackRow 1:1 还原 c9e681b7 在失败/停止/可续跑未完成任务底部的续跑或重派按钮；
// 点击通过 deps.DraftInParent 填入父会话草稿（不自动发送）并原地切为禁用「已放入输入框」。
func buildWayBackRow(
	r ui.Reader[theme.Palette], deps Deps, key, parentID string, detail panelTaskDetail, draftedMap map[string]bool,
) {
	draftKey := fmt.Sprintf("%s:%d:%d", detail.ID, detail.ResumedCount, detail.FinishedAt)
	draftedSig, baseIcon := ui.NewSignal(draftedMap[draftKey]), icons.RotateCcw
	if detail.Resumable {
		baseIcon = icons.Play
	}
	labelFn := func() string {
		if draftedSig.Get() {
			return localeText("已放入输入框", "Placed in composer")
		}
		if detail.Resumable {
			return localeText("接着跑", "Continue")
		}
		return localeText("重新派发", "Re-dispatch")
	}
	tipFn := func() string {
		return localeText("填入主对话输入框，你可以修改后再发", "Places draft in main composer so you can edit before sending")
	}
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.Start)).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key + "-btn", Label: labelFn, Tooltip: tipFn, Tone: primitive.ToneSecondary,
			Radius: primitive.RadiusSM, Height: theme.HeightSM, Padding: s.Padding(0, theme.Space8),
			Justify: s.Center, Disabled: draftedSig.Get, ExtraStyle: []s.Attr{s.Disabled(s.Opacity(0.42))},
			OnClick: func() {
				if draftedSig.Peek() {
					return
				}
				draftedMap[draftKey] = true
				draftedSig.Set(true)
				if deps.DraftInParent != nil {
					deps.DraftInParent(strings.TrimSpace(parentID), wayBackDraftText(detail),
						localeText("已放入父会话输入框，确认后手动发送", "Draft placed in parent composer (press Enter to send)"))
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					ui.Show(draftedSig.Get, func() { buildSmallIcon(icons.Check, 12, palInk(r)) })
					ui.Show(func() bool { return !draftedSig.Get() }, func() { buildSmallIcon(baseIcon, 12, palInk(r)) })
					ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightRegular), s.SingleLine(true))
				})
			},
		})
	})
}

// buildEmptyState 在尚无子任务时优先通过 deps.BuildChild("", ...) 保持一致的禁用态子会话窗格底壳（对齐 c9e681b7）。
func (p *panelController) buildEmptyState() {
	hasSess := func() bool {
		return strings.TrimSpace(firstNonEmpty(p.stateMemo.Get().View.ParentSessionID, p.v.SessionID)) != ""
	}
	emptySlot := func() {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			feedback.EmptyState(feedback.EmptySpec{
				Key: p.viewKey + "-empty", Icon: icons.Bot,
				Title: func() string {
					if !hasSess() {
						return localeText("先打开一个对话", "Open a conversation first")
					}
					return firstNonEmpty(p.stateMemo.Get().View.EmptyTitle, localeText("还没有派出子 Agent", "No sub-agents yet"))
				},
				Subtitle: func() string {
					if !hasSess() {
						return ""
					}
					return firstNonEmpty(p.stateMemo.Get().View.EmptyDescription,
						localeText("可在输入框输入 @explore / @review 提及角色，或让助手并行派发后台子任务。",
							"Mention @explore, @review, or ask the assistant to delegate tasks in parallel."))
				},
			})
		})
	}
	if p.deps.BuildChild != nil {
		placeholder := ui.Untrack(func() string {
			if !hasSess() {
				return localeText("先打开一个对话", "Open a conversation first")
			}
			return localeText("派出子智能体后可在此查看并与运行中的任务插话", "Sub-agents will appear here once dispatched")
		})
		p.deps.BuildChild("", ChildPaneConfig{
			ComposerDisabled: true,
			Placeholder:      placeholder,
			EmptySlot:        emptySlot,
		})
		return
	}
	emptySlot()
}
