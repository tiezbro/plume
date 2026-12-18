// panel_plan_detail_exec.go 实现充实克制的计划节点详情查看视图：
// 顶部呈现完整计划目标与进度概览，中部呈现当前步骤的 6 态矢量图标（进行中为 3×2 六点呼吸脉冲点阵）、
// 失败报错与 Retry/Skip、设计说明与 AI 交付摘要、本步执行记录与产出文件（点击直达预览），
// 底部呈现全部步骤大纲导航，点选任意步即时切换（零三 Tab 监控后台、零套娃外框）。
package plan

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type execOutlineStep struct {
	id          string
	title       string
	state       corewf.TodoStatus
	durationSec int
}

type execStepSnap struct {
	found        bool
	step         corewf.PlanStep
	index, total int
	phase        corewf.PlanPhase
	docDir       string
	fullGoal     string
	doneCount    int
	failedCount  int
	skippedCount int
	totalDoneSec int
	summary      string
	substeps     []statewf.TodoSubstepMeta
	mergedFiles  []string
	outline      []execOutlineStep
}

func execSnapEqual(a, b execStepSnap) bool {
	return a.found == b.found && a.index == b.index && a.total == b.total && a.phase == b.phase && a.docDir == b.docDir &&
		a.fullGoal == b.fullGoal && a.doneCount == b.doneCount && a.failedCount == b.failedCount &&
		a.skippedCount == b.skippedCount && a.totalDoneSec == b.totalDoneSec && a.summary == b.summary &&
		a.step.ID == b.step.ID && a.step.Title == b.step.Title && a.step.State == b.step.State &&
		a.step.DurationSec == b.step.DurationSec && a.step.Error == b.step.Error &&
		a.step.DetailMarkdown == b.step.DetailMarkdown && a.step.Note == b.step.Note &&
		a.step.AddedByAgent == b.step.AddedByAgent && a.step.UserEdited == b.step.UserEdited &&
		slices.Equal(a.mergedFiles, b.mergedFiles) && slices.Equal(a.step.Comments, b.step.Comments) &&
		slices.Equal(a.substeps, b.substeps) && slices.Equal(a.outline, b.outline)
}

func (a *view) lookupTodoTimeline(sid string) statewf.TodoTimelineSnap {
	if a == nil || a.agentRuntime == nil || sid == "" {
		return statewf.TodoTimelineSnap{}
	}
	if ent, ok := a.agentRuntime.Workflow.TodoCache[sid]; ok {
		return ent.Timeline
	}
	if sv := a.viewFor(sid); sv != nil {
		if uk := sv.UiKey(); uk != "" && uk != sid {
			if ent, ok := a.agentRuntime.Workflow.TodoCache[uk]; ok {
				return ent.Timeline
			}
		}
	}
	return statewf.TodoTimelineSnap{}
}

func mergeUniquePlanFiles(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, g := range groups {
		for _, raw := range g {
			fp := strings.TrimSpace(raw)
			if fp == "" {
				continue
			}
			if _, dup := seen[fp]; dup {
				continue
			}
			seen[fp] = struct{}{}
			out = append(out, fp)
		}
	}
	return out
}

func computeSessionStepDurations(sv *state.SessionView) map[string]int {
	if sv == nil || len(sv.Messages) == 0 {
		return nil
	}
	var events []statewf.TodoDurationEvent
	sawNewUserTurn, hasTodos := false, false
	for _, m := range sv.Messages {
		if m == nil {
			continue
		}
		if m.Mine {
			if !m.Steered && m.Delivery == nil && m.Peer == nil && hasTodos {
				sawNewUserTurn = true
			}
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc == nil || tc.IsError || !tc.Done {
				continue
			}
			ts := statewf.FirstNonZeroTime(tc.FinishedAt, tc.StartedAt, m.FinishedAt, m.StartedAt, m.CreatedAt)
			if tc.Name == "submit_plan" {
				events = append(events, statewf.TodoDurationEvent{IsSubmitPlan: true, Timestamp: ts, NewUserTurn: sawNewUserTurn})
				hasTodos, sawNewUserTurn = false, false
				continue
			}
			if tc.Name != "todo_write" {
				continue
			}
			if det, ok := statewf.DecodeTodoDetails(tc.Details, tc.Input); ok && det.Todos != nil {
				events = append(events, statewf.TodoDurationEvent{Timestamp: ts, Goal: det.Goal, Items: det.Todos, NewUserTurn: sawNewUserTurn})
				hasTodos, sawNewUserTurn = len(det.Todos) > 0, false
			}
		}
	}
	return statewf.ComputeTodoStepDurations(events)
}

func (a *view) readExecStepSnap(sid, stepID string, planRev func() uint64) execStepSnap {
	_ = planRev()
	_ = a.signals.Watch(kit.DomainChat)
	plans := a.agentRuntime.Workflow.Plans
	if plans == nil {
		return execStepSnap{}
	}
	st := plans.Get(sid)
	if st == nil || st.Plan == nil {
		return execStepSnap{}
	}
	up, docDir := st.Plan, ""
	if strings.TrimSpace(up.PlanFile) != "" {
		docDir = filepath.Dir(up.PlanFile)
	}
	tl := a.lookupTodoTimeline(sid)
	// 若 TodoCache 尚未刷新或缺失最后一步耗时，直接从会话消息流复用共享纯函数回填（不覆盖已有正值）。
	var fallbackDurs map[string]int
	if a.viewFor != nil {
		if sv := a.viewFor(sid); sv != nil {
			needDurs := len(tl.StepMeta) == 0
			if !needDurs {
				for _, step := range up.Steps {
					if step.State == corewf.TodoCompleted && step.DurationSec <= 0 && tl.StepMeta[step.ID].DurationSec <= 0 {
						needDurs = true
						break
					}
				}
			}
			if needDurs {
				fallbackDurs = computeSessionStepDurations(sv)
			}
		}
	}
	fullGoal := strings.TrimSpace(up.DisplayGoal())
	if fullGoal == "" {
		fullGoal = strings.TrimSpace(tl.FullGoal)
	}
	var (
		doneCnt, failCnt, skipCnt, totalSec int
		outline                             = make([]execOutlineStep, 0, len(up.Steps))
		selIdx                              = -1
		selStep                             corewf.PlanStep
	)
	for i, step := range up.Steps {
		meta := tl.StepMeta[step.ID]
		dur := step.DurationSec
		if dur <= 0 {
			dur = meta.DurationSec
		}
		if dur <= 0 && len(fallbackDurs) > 0 {
			dur = fallbackDurs[step.ID]
		}
		switch step.State {
		case corewf.TodoCompleted:
			doneCnt++
			if dur > 0 {
				totalSec += dur
			}
		case corewf.TodoFailed:
			failCnt++
		case corewf.TodoSkipped:
			skipCnt++
		}
		outline = append(outline, execOutlineStep{
			id: step.ID, title: step.Title, state: effectiveStepStatus(up.Phase, step.State), durationSec: dur,
		})
		if step.ID == stepID {
			selIdx = i
			selStep = corewf.ClonePlanStep(step)
			if selStep.DurationSec <= 0 && dur > 0 {
				selStep.DurationSec = dur
			}
			if selStep.Error == "" && meta.Error != "" {
				selStep.Error = meta.Error
			}
			if selStep.Note == "" && meta.Note != "" {
				selStep.Note = meta.Note
			}
		}
	}
	if totalSec <= 0 && tl.TotalDoneSec > 0 {
		totalSec = tl.TotalDoneSec
	}
	if selIdx < 0 {
		return execStepSnap{
			total: len(up.Steps), phase: up.Phase, docDir: docDir, fullGoal: fullGoal,
			doneCount: doneCnt, failedCount: failCnt, skippedCount: skipCnt, totalDoneSec: totalSec, outline: outline,
		}
	}
	selMeta := tl.StepMeta[selStep.ID]
	subs := slices.Clone(selMeta.Substeps)
	if len(subs) == 0 && len(selStep.Substeps) > 0 {
		for idx, raw := range selStep.Substeps {
			if txt := strings.TrimSpace(raw); txt != "" {
				subs = append(subs, statewf.TodoSubstepMeta{
					ID: fmt.Sprintf("lit-%s-%d", selStep.ID, idx), Kind: statewf.InferSubstepKindFromText(txt),
					Literal: txt, State: statewf.TodoSubstepDone,
				})
			}
		}
	}
	return execStepSnap{
		found: true, step: selStep, index: selIdx, total: len(up.Steps), phase: up.Phase, docDir: docDir,
		fullGoal: fullGoal, doneCount: doneCnt, failedCount: failCnt, skippedCount: skipCnt, totalDoneSec: totalSec,
		summary: strings.TrimSpace(selMeta.Summary), substeps: subs,
		mergedFiles: mergeUniquePlanFiles(selStep.Files, selMeta.Files), outline: outline,
	}
}

func (a *view) buildExecStepHeadCard(keyPrefix string, rc planReactiveColors, snapMemo *ui.Memo[execStepSnap], msgsFn func() locales.Messages) {
	planSectionCard(keyPrefix+"-head", func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(10), s.MinWidth(0)).Children(func() {
			ui.Box().Style(s.Margin(3, 0, 0, 0), s.NoShrink(true)).Children(func() {
				planStatusGlyph(keyPrefix+"-glyph", func() corewf.TodoStatus {
					sn := snapMemo.Get()
					return effectiveStepStatus(sn.phase, sn.step.State)
				}, a.reduceMotion)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
				ui.Text(func() string { return snapMemo.Get().step.Title }).Style(
					s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold), s.LineHeight(1.35),
					s.TextColor(rc.ink), s.Width(s.Fill), s.MinWidth(0),
				)
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(6)).Children(func() {
					planPillBadge(keyPrefix+"-pos", func() string {
						sn := snapMemo.Get()
						return msgsFn().PlanDetailStepCounter(sn.index+1, sn.total)
					}, false, planMutedBadgeColors)
					planPillBadge(keyPrefix+"-st", func() string {
						sn := snapMemo.Get()
						return planStepStateLabel(effectiveStepStatus(sn.phase, sn.step.State), msgsFn())
					}, true, func(cur theme.Palette) planBadgeColors {
						sn := snapMemo.Get()
						return planStepStateColors(effectiveStepStatus(sn.phase, sn.step.State), cur)
					})
					ui.Show(func() bool { return formatPlanDuration(snapMemo.Get().step.DurationSec) != "" }, func() {
						ui.Row().Style(s.Height(theme.HeightXS), s.Padding(0, 4), s.Gap(4), s.Align(s.Center)).Children(func() {
							ui.Icon(icons.Clock).Style(s.Width(11), s.Height(11), s.TextColor(rc.inkFaint), s.NoShrink(true))
							ui.Text(func() string { return formatPlanDuration(snapMemo.Get().step.DurationSec) }).Style(
								s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.TextColor(rc.inkMuted), s.SingleLine(true),
							)
						})
					})
				})
			})
		})
	})
}

func (a *view) buildExecStepErrorCard(keyPrefix, stepID string, rc planReactiveColors, snapMemo *ui.Memo[execStepSnap], msgsFn func() locales.Messages) {
	ui.Column().Key(keyPrefix+"-error-card").Style(
		s.Width(s.Fill), s.Padding(12, 14), s.Gap(9), s.BorderWidth(1), s.NoShrink(true),
		theme.StyleOf(rc.pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.Danger.Alpha(theme.Lerp(0.07, 0.13, cur.DarkMix))),
				s.BorderColor(cur.Danger.Alpha(theme.Lerp(0.28, 0.36, cur.DarkMix))),
			)
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(icons.CircleAlert).Style(s.Width(14), s.Height(14), s.TextColor(rc.danger), s.NoShrink(true))
			ui.Text(func() string { return msgsFn().PlanNodeErrorHeading() }).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightSemibold), s.TextColor(rc.danger), s.SingleLine(true),
			)
		})
		ui.Show(func() bool { return strings.TrimSpace(snapMemo.Get().step.Error) != "" }, func() {
			ui.Text(func() string { return snapMemo.Get().step.Error }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.48), s.TextColor(rc.ink), s.Width(s.Fill), s.MinWidth(0),
			)
		})
		if a.host.OnRetryStep != nil || a.host.OnSkipStep != nil {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				if a.host.OnRetryStep != nil {
					action.Button(action.ButtonSpec{
						Key: keyPrefix + "-retry", Icon: icons.RotateCcw,
						Label: func() string { return msgsFn().PlanNodeRetryButton() },
						Tone:  action.TonePrimary, Size: action.SizeMD, IconSize: 12,
						OnClick: func() { a.host.OnRetryStep(stepID) },
					})
				}
				if a.host.OnSkipStep != nil {
					action.Button(action.ButtonSpec{
						Key: keyPrefix + "-skip", Icon: icons.SkipForward,
						Label: func() string { return msgsFn().PlanNodeSkipButton() },
						Tone:  action.ToneOutline, Size: action.SizeMD, IconSize: 12,
						OnClick: func() { a.host.OnSkipStep(stepID) },
					})
				}
			})
		}
	})
}

func (a *view) buildExecStepDesignCard(
	keyPrefix, docDir string, rc planReactiveColors, snapMemo *ui.Memo[execStepSnap],
	designMDSig *ui.Signal[string], notesKey *ui.Memo[string], msgsFn func() locales.Messages, zhFn func() bool,
) {
	planSectionCard(keyPrefix+"-design", func() {
		planSectionHeading(func() string {
			sn := snapMemo.Get()
			if strings.TrimSpace(sn.step.DetailMarkdown) == "" && strings.TrimSpace(sn.step.Note) == "" && len(sn.step.Comments) == 0 && sn.summary != "" {
				if zhFn() {
					return "执行摘要"
				}
				return "Delivery Summary"
			}
			return msgsFn().PlanNodeDesignHeading()
		}, "", nil)
		ui.Show(func() bool { return strings.TrimSpace(designMDSig.Get()) != "" }, func() {
			a.buildPlanMarkdownBlock(keyPrefix+"-design-md", designMDSig, docDir)
		})
		ui.DynamicOn(notesKey.Get, func(_ string) {
			sn := ui.Untrack(snapMemo.Get)
			if strings.TrimSpace(sn.step.Note) != "" {
				ui.Text(sn.step.Note).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.5), s.TextColor(rc.inkMuted), s.Width(s.Fill))
			}
			if strings.TrimSpace(sn.step.DetailMarkdown) == "" && sn.summary != "" && sn.summary != strings.TrimSpace(sn.step.Note) {
				ui.Text(sn.summary).Style(s.FontSize(theme.FontBody), s.LineHeight(1.55), s.TextColor(rc.ink), s.Width(s.Fill))
			}
			for idx, cm := range sn.step.Comments {
				ui.Row().Style(s.Width(s.Fill), s.Padding(5, 6), s.Gap(6), s.Align(s.Start)).Children(func() {
					ui.Text(fmt.Sprintf("#%d", idx+1)).Style(s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.TextColor(rc.inkFaint), s.NoShrink(true))
					ui.Text(cm).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(rc.inkMuted), s.Grow(1), s.MinWidth(0))
				})
			}
		})
	})
}

func (a *view) buildExecNodeDetail(tabID int, sid, stepID string, planRev func() uint64, scrollSt *ui.ScrollState) {
	c := ui.Current()
	rc := newPlanReactiveColors()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	zhFn := func() bool {
		loc := strings.TrimSpace(strings.ToLower(c.Locale()))
		return loc == "" || strings.HasPrefix(loc, "zh")
	}
	plans := a.agentRuntime.Workflow.Plans
	readSnap := func() execStepSnap { return a.readExecStepSnap(sid, stepID, planRev) }

	initSnap := ui.Untrack(readSnap)
	if !initSnap.found {
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key: fmt.Sprintf("plan-exec-empty-%d", tabID), Icon: icons.ListChecks, IconSize: 26,
			Title: locales.PlanDetailNoStepSelected, PadBottom: 20,
		})
		return
	}

	snapMemo := ui.NewMemoFunc(readSnap, execSnapEqual)
	designMDSig := ui.NewSignal(initSnap.step.DetailMarkdown)
	firstDesign := true
	ui.Watch(func() string { return snapMemo.Get().step.DetailMarkdown }, func(next, _ string) {
		if firstDesign {
			firstDesign = false
			return
		}
		if designMDSig.Peek() != next {
			designMDSig.Set(next)
		}
	})

	notesKey := ui.NewMemo(func() string {
		sn := snapMemo.Get()
		return sn.step.Note + "\x1f" + sn.summary + "\x1f" + strings.Join(sn.step.Comments, "\x00")
	})
	filesKey := ui.NewMemo(func() string { return strings.Join(snapMemo.Get().mergedFiles, "\x00") })
	showAllSubs := ui.NewSignal(false)
	subsKey := ui.NewMemo(func() string {
		sn := snapMemo.Get()
		var b strings.Builder
		fmt.Fprintf(&b, "%t|%d", showAllSubs.Get(), len(sn.substeps))
		for _, sub := range sn.substeps {
			fmt.Fprintf(&b, "|%s:%s:%d:%d:%s:%s", sub.ID, sub.Kind, sub.State, sub.DurationSec, sub.Target, sub.Literal)
		}
		return b.String()
	})

	keyPrefix := fmt.Sprintf("plan-exec-%d-%s", tabID, stepID)
	a.buildPlanDetailScrollBody(keyPrefix+"-scroll", scrollSt, func() {
		ui.Show(func() bool {
			sn := snapMemo.Get()
			return sn.fullGoal != "" || sn.total > 1
		}, func() {
			buildPlanProgressBanner(keyPrefix+"-progress", rc, snapMemo, zhFn)
			planLineDivider()
		})

		a.buildExecStepHeadCard(keyPrefix, rc, snapMemo, msgsFn)

		ui.Show(func() bool {
			sn := snapMemo.Get()
			return sn.step.State == corewf.TodoFailed || strings.TrimSpace(sn.step.Error) != ""
		}, func() {
			a.buildExecStepErrorCard(keyPrefix, stepID, rc, snapMemo, msgsFn)
		})

		ui.Show(func() bool {
			sn := snapMemo.Get()
			return strings.TrimSpace(sn.step.DetailMarkdown) != "" || len(sn.step.Comments) > 0 ||
				strings.TrimSpace(sn.step.Note) != "" || sn.summary != ""
		}, func() {
			planLineDivider()
			a.buildExecStepDesignCard(keyPrefix, initSnap.docDir, rc, snapMemo, designMDSig, notesKey, msgsFn, zhFn)
		})

		ui.Show(func() bool { return len(snapMemo.Get().substeps) > 0 }, func() {
			planLineDivider()
			planSectionCard(keyPrefix+"-activity-card", func() {
				var onOpenTask func(string)
				if a.hasOpenTaskHandler() {
					onOpenTask = func(target string) { a.openPlanTask(sid, target) }
				}
				ui.DynamicOn(subsKey.Get, func(_ string) {
					sn := ui.Untrack(snapMemo.Get)
					buildPlanStepActivitySection(keyPrefix+"-act", rc, sn.substeps, showAllSubs, msgsFn, zhFn, a.host.OnOpenFile, onOpenTask)
				})
			})
		})

		ui.Show(func() bool { return len(snapMemo.Get().mergedFiles) > 0 }, func() {
			planLineDivider()
			planSectionCard(keyPrefix+"-files-card", func() {
				ui.DynamicOn(filesKey.Get, func(_ string) {
					files := ui.Untrack(snapMemo.Get).mergedFiles
					planSectionHeading(func() string { return msgsFn().PlanNodeFilesHeading() }, fmt.Sprintf("%d", len(files)), nil)
					ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
						cwd := a.sessionCWD(sid)
						for idx, fp := range files {
							if idx > 0 {
								planLineDivider()
							}
							planFileRowInDir(fmt.Sprintf("%s-cf-%d", keyPrefix, idx), fp, cwd, a.host.OnOpenFile, nil)
						}
					})
				})
			})
		})

		ui.Show(func() bool {
			sn := snapMemo.Get()
			return strings.TrimSpace(sn.step.DetailMarkdown) == "" && strings.TrimSpace(sn.step.Note) == "" &&
				len(sn.step.Comments) == 0 && sn.summary == "" && len(sn.substeps) == 0 && len(sn.mergedFiles) == 0
		}, func() {
			buildPlanEmptyStepHint(keyPrefix+"-hint", rc, snapMemo, zhFn)
		})

		ui.Show(func() bool { return len(snapMemo.Get().outline) > 1 }, func() {
			planLineDivider()
			planSectionCard(keyPrefix+"-outline-card", func() {
				buildPlanAllStepsOutline(keyPrefix+"-outline", rc, snapMemo, zhFn, a.reduceMotion, func(targetID string) {
					if plans != nil && targetID != "" && targetID != snapMemo.Peek().step.ID {
						plans.SelectStep(sid, targetID)
					}
				})
			})
		})
	})
}
