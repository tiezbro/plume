// plan_model_helpers.go 提供默认本地化文案兜底、耗时格式化、计划进度指标汇聚
// 与快照结构等值判定，保持数据模型零冗余渲染。
package agentplan

import (
	"fmt"
	"strings"
)

func (l Labels) withDefaults() Labels {
	l = l.withCoreDefaults()
	l = l.withDraftDefaults()
	return l
}

func (l Labels) withCoreDefaults() Labels {
	if l.PlanTitle == "" {
		l.PlanTitle = "Plan"
	}
	if l.StepCount == nil {
		l.StepCount = func(n int) string {
			if n == 1 {
				return "1 step"
			}
			return fmt.Sprintf("%d steps", n)
		}
	}
	if l.ProgressCount == nil {
		l.ProgressCount = func(done, total int) string {
			return fmt.Sprintf("%d of %d", done, total)
		}
	}
	if l.AddedByAgent == "" {
		l.AddedByAgent = "Added by agent"
	}
	if l.FailedBadge == "" {
		l.FailedBadge = "Failed"
	}
	if l.SkippedBadge == "" {
		l.SkippedBadge = "Skipped"
	}
	if l.Retry == "" {
		l.Retry = "Retry"
	}
	if l.RetryTip == "" {
		l.RetryTip = "Retry step"
	}
	if l.Skip == "" {
		l.Skip = "Skip"
	}
	if l.Pause == "" {
		l.Pause = "Pause"
	}
	if l.PendingCount == nil {
		l.PendingCount = func(n int) string { return fmt.Sprintf("%d to go", n) }
	}
	if l.SubstepCount == nil {
		l.SubstepCount = func(n int) string { return fmt.Sprintf("%d actions", n) }
	}
	if l.SubstepShowAll == nil {
		l.SubstepShowAll = func(n int) string { return fmt.Sprintf("Show all %d actions", n) }
	}
	if l.SubstepShowLess == "" {
		l.SubstepShowLess = "Show recent"
	}
	if l.CollapsePlan == "" {
		l.CollapsePlan = "Collapse plan"
	}
	if l.ExpandPlan == "" {
		l.ExpandPlan = "Expand plan"
	}
	return l
}

func (l Labels) withDraftDefaults() Labels {
	if l.AddStep == "" {
		l.AddStep = "Add step"
	}
	if l.AddStepPlaceholder == "" {
		l.AddStepPlaceholder = "Describe the step"
	}
	if l.CancelAddStep == "" {
		l.CancelAddStep = "Cancel"
	}
	if l.KeepPlanning == "" {
		l.KeepPlanning = "Keep planning"
	}
	if l.ReviewingPlan == "" {
		l.ReviewingPlan = "Reviewing…"
	}
	if l.ApprovePlan == "" {
		l.ApprovePlan = "Approve plan"
	}
	if l.SuggestedBadge == "" {
		l.SuggestedBadge = "Suggested"
	}
	if l.DragToReorder == "" {
		l.DragToReorder = "Drag to reorder"
	}
	if l.DeleteStep == "" {
		l.DeleteStep = "Remove step"
	}
	if l.StepTitleLabel == "" {
		l.StepTitleLabel = "Edit step title"
	}
	if l.InspectStep == "" {
		l.InspectStep = "Inspect step"
	}
	if l.OpenDetail == "" {
		l.OpenDetail = "Details"
	}
	if l.ToggleLabel == nil {
		l.ToggleLabel = func(sn Snapshot, open bool) string {
			m := computeMetrics(sn)
			if isDraftSnapshot(sn, false) {
				return fmt.Sprintf("%s · %s", l.PlanTitle, l.StepCount(m.total))
			}
			return fmt.Sprintf("%s · %s %s", l.PlanTitle, l.StepCount(m.total), l.ProgressCount(m.done, m.total))
		}
	}
	return l
}

// FormatDuration 将秒数格式化为紧凑等宽耗时文本（如 21s、1m 12s、1h 02m）。
func FormatDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	mins := sec / 60
	remS := sec % 60
	if mins < 60 {
		if remS == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, remS)
	}
	hrs := mins / 60
	remM := mins % 60
	return fmt.Sprintf("%dh %02dm", hrs, remM)
}

func isDraftSnapshot(sn Snapshot, optDraftMode bool) bool {
	return sn.Status == StatusDraft || (optDraftMode && sn.Status == StatusIdle)
}

type planMetrics struct {
	total         int
	done          int
	skipped       int
	failed        int
	settled       int
	pending       int
	totalDoneSec  int
	hasValidSteps bool
	activeTitle   string
	failedTitle   string
}

func computeMetrics(sn Snapshot) planMetrics {
	m := planMetrics{total: len(sn.Steps), totalDoneSec: sn.TotalDoneSec}
	var sumSec int
	for _, st := range sn.Steps {
		if strings.TrimSpace(st.Title) != "" {
			m.hasValidSteps = true
		}
		switch st.State {
		case StepActive, StepPaused:
			if m.activeTitle == "" {
				if t := strings.TrimSpace(st.ActiveTitle); t != "" && st.State == StepActive {
					m.activeTitle = t
				} else {
					m.activeTitle = strings.TrimSpace(st.Title)
				}
			}
		case StepDone:
			m.done++
			m.settled++
			if st.DurationSec > 0 {
				sumSec += st.DurationSec
			}
		case StepSkipped:
			m.skipped++
			m.settled++
		case StepFailed:
			m.failed++
			if m.failedTitle == "" {
				m.failedTitle = strings.TrimSpace(st.Title)
			}
		case StepPending:
			m.pending++
		}
	}
	if m.totalDoneSec <= 0 && sumSec > 0 {
		m.totalDoneSec = sumSec
	}
	return m
}

func stepEqual(a, b Step) bool {
	if a.ID != b.ID || a.Title != b.Title || a.ActiveTitle != b.ActiveTitle ||
		a.State != b.State || a.DurationSec != b.DurationSec ||
		a.AddedByAgent != b.AddedByAgent || a.Suggested != b.Suggested ||
		a.HasDetail != b.HasDetail || a.Note != b.Note ||
		a.Error != b.Error || a.CanAct != b.CanAct || len(a.Substeps) != len(b.Substeps) {
		return false
	}
	for i := range a.Substeps {
		if a.Substeps[i] != b.Substeps[i] {
			return false
		}
	}
	return true
}

func snapshotEqual(a, b Snapshot) bool {
	if a.Goal != b.Goal || a.Status != b.Status || a.TotalDoneSec != b.TotalDoneSec ||
		a.ListMaxHeight != b.ListMaxHeight || a.CompactHint != b.CompactHint ||
		a.ModelName != b.ModelName || a.Reviewing != b.Reviewing ||
		a.SelectedStepID != b.SelectedStepID || len(a.Steps) != len(b.Steps) {
		return false
	}
	for i := range a.Steps {
		if !stepEqual(a.Steps[i], b.Steps[i]) {
			return false
		}
	}
	return true
}
