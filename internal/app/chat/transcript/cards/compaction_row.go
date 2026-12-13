// compaction_row.go 渲染自动压缩中间状态行（进行中/等重试/本地降级/失败）与手动 /compact 气泡+结果形态，并提供进度事件合入辅助。
package cards

import (
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// ApplyCompactionProgressToView 将 Wave 1 compaction.ProgressEvent 各阶段状态实时合入 SessionView.CompactionRuns：
// - running / retrying / fallback_local / failed / canceled 维持并更新在途自动/手动压缩行；
// - done 且携带正式 Run 时替换为最终压缩记录，转录自动转为分隔线形态。
func ApplyCompactionProgressToView(
	view *state.SessionView,
	stage string,
	manual bool,
	via, reason string,
	attempt int,
	errText string,
	beforeMsgs, afterMsgs int,
	run *session.CompactionRun,
) {
	if view == nil {
		return
	}
	normStage := strings.ToLower(strings.TrimSpace(stage))
	if normStage == "canceled" {
		normStage = "cancelled"
	}
	if normStage == "done" && run != nil {
		cp := *run
		if cp.Status == "" {
			cp.Status = "done"
		}
		replaceActiveCompactionRun(view, cp)
		view.Compacting = false
		return
	}
	afterSeq := -1
	for i := len(view.Messages) - 1; i >= 0; i-- {
		if view.Messages[i] != nil && view.Messages[i].Seq >= 0 {
			afterSeq = view.Messages[i].Seq
			break
		}
	}
	id := "cmp-auto-live"
	if manual {
		id = "cmp-manual-live"
	}
	if run != nil && run.ID != "" {
		id = run.ID
		if run.AfterSeq >= 0 {
			afterSeq = run.AfterSeq
		}
	}
	next := session.CompactionRun{
		ID:         id,
		At:         time.Now().UnixMilli(),
		AfterSeq:   afterSeq,
		Manual:     manual,
		Status:     normStage,
		Via:        via,
		Error:      strings.TrimSpace(errText),
		BeforeMsgs: beforeMsgs,
		AfterMsgs:  afterMsgs,
		Retries:    attempt,
	}
	if run != nil && strings.TrimSpace(run.Note) != "" {
		next.Note = strings.TrimSpace(run.Note)
	}
	switch normStage {
	case "running", "retrying", "fallback_local":
		view.Compacting = true
	case "failed", "cancelled", "done":
		view.Compacting = false
	}
	replaceActiveCompactionRun(view, next)
}

func replaceActiveCompactionRun(view *state.SessionView, next session.CompactionRun) {
	for i := len(view.CompactionRuns) - 1; i >= 0; i-- {
		cur := view.CompactionRuns[i]
		if cur.ID == next.ID || (isLiveCompactionStatus(cur.Status) && cur.Manual == next.Manual) {
			if next.Note == "" && cur.Note != "" {
				next.Note = cur.Note
			}
			if next.AfterSeq < 0 && cur.AfterSeq >= 0 {
				next.AfterSeq = cur.AfterSeq
			}
			view.CompactionRuns[i] = next
			return
		}
	}
	view.CompactionRuns = append(view.CompactionRuns, next)
}

func isLiveCompactionStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "retrying", "fallback_local":
		return true
	default:
		return false
	}
}

// BuildCompactionRow 根据自动/手动与当前阶段渲染压缩状态行：
// - 手动 /compact 渲染用户气泡 + 下方进度/结果行；
// - 自动压缩进行中/等重试/本地降级/失败渲染紧凑状态行，压完（done）转为分隔线。
func BuildCompactionRow(m locales.Messages, key string, run *session.CompactionRun, reduced bool) {
	if run == nil {
		return
	}
	pal := theme.Reader()
	if run.Manual {
		ui.Column().Key(key+"-manual").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			cmdText := "/compact"
			if note := strings.TrimSpace(run.Note); note != "" {
				cmdText += " " + note
			}
			ui.Row().Key(key+"-bubble-row").Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				ui.Box().Key(key+"-bubble").Style(
					s.Padding(8, 14),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(min(2*cur.RBtn, 16)), s.Background(cur.BubbleUserBg))
					}),
				).Children(func() {
					ui.Text(cmdText).Style(s.FontSize(13.5), s.TextColor(palInk(pal))).Selectable()
				})
			})
			buildCompactionStatusOrDivider(pal, m, key, run, reduced)
		})
		return
	}
	buildCompactionStatusOrDivider(pal, m, key, run, reduced)
}

func buildCompactionStatusOrDivider(pal ui.Reader[theme.Palette], m locales.Messages, key string, run *session.CompactionRun, reduced bool) {
	readMsgs := localeMsgsReader(ui.Current(), m)
	status := strings.ToLower(strings.TrimSpace(run.Status))
	detail := strings.TrimSpace(run.Note)
	if run.Manual {
		detail = ""
	}
	switch status {
	case "running":
		buildCompactionLiveRow(pal, key, func() string { return readMsgs().CompactRunning() }, detail, reduced)
	case "retrying":
		attempt := max(1, run.Retries)
		text := fmt.Sprintf("压缩上下文重试中（第 %d 次）…", attempt)
		if errMsg := strings.TrimSpace(run.Error); errMsg != "" {
			detail = errMsg
		}
		buildCompactionLiveRow(pal, key, func() string { return text }, detail, reduced)
	case "fallback_local":
		buildCompactionLiveRow(pal, key, func() string { return "正在切换本地降级压缩上下文…" }, detail, reduced)
	case "failed":
		textFn := func() string { return readMsgs().CompactFailed(run.Error) }
		ui.Row().Key(key+"-failed").Style(s.Width(s.Fill), s.Padding(4, 2), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.CircleAlert).Style(s.Width(13), s.Height(13), s.TextColor(palDanger(pal)), s.Shrink(0))
			ui.Text(textFn).Style(s.FontSize(12.5), s.TextColor(palDanger(pal)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(textFn)
		})
	case "cancelled", "canceled":
		cur := pal.Peek()
		display.DividerRow(display.DividerRowSpec{
			Key:    key,
			Icon:   icons.Minimize2,
			Text:   func() string { return readMsgs().CompactCancelled() },
			Detail: detail,
			Color:  cur.InkFaint,
		})
	default:
		cur := pal.Peek()
		textFn := func() string {
			curM := readMsgs()
			if run.Via == "fallback" || run.Via == "dropped" {
				return curM.CompactDoneLocal(run.BeforeMsgs, run.AfterMsgs)
			}
			return curM.CompactDoneSummary(run.BeforeMsgs, run.AfterMsgs)
		}
		display.DividerRow(display.DividerRowSpec{
			Key:    key,
			Icon:   icons.Minimize2,
			Text:   textFn,
			Detail: detail,
			Color:  cur.InkFaint,
		})
	}
}

func buildCompactionLiveRow(pal ui.Reader[theme.Palette], key string, textFn func() string, detail string, reduced bool) {
	ui.Row().Key(key+"-live").Style(s.Width(s.Fill), s.Padding(4, 2), s.Gap(8), s.Align(s.Center)).Children(func() {
		anim.DrawStatusSpinner(13, palAccent(pal), reduced)
		ui.Text(textFn).Style(s.FontSize(12.5), s.TextColor(palMuted(pal)), s.FontFeatures("tnum"), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(textFn)
		if detail != "" {
			ui.Text(detail).Style(s.FontSize(12), s.TextColor(palFaint(pal)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(detail)
		}
	})
}

func resolveRetryEntries(m *state.ChatMessage, now time.Time) []*state.RetryEntry {
	if m == nil {
		return nil
	}
	if len(m.Retries) > 0 {
		return m.Retries
	}
	if m.Retry != nil {
		n := m.Retry
		return []*state.RetryEntry{{
			Outcome:  "waiting",
			Attempt:  n.Attempt,
			MaxTries: n.MaxAttempts,
			Reason:   n.Reason,
			Detail:   n.Detail,
			Repeated: 1,
			Deadline: now.Add(max(time.Second, n.Delay)),
			Expanded: m.RetryExpanded,
		}}
	}
	return nil
}

func retryEntryWaiting(e *state.RetryEntry) bool {
	return e != nil && e.Outcome != "gave_up" && e.Outcome != "recovered" && e.Outcome != "stopped" && !e.Deadline.IsZero()
}

func hasActiveRetryEntries(entries []*state.RetryEntry) bool {
	for _, e := range entries {
		if retryEntryWaiting(e) {
			return true
		}
	}
	return false
}

// BuildRetryRowFor 渲染助手消息下方的自动重试状态行与可展开错误详情面板（保持无 *state.App 兼容签名）。
func BuildRetryRowFor(scopeKey func(string) string, reduced bool, m *state.ChatMessage, onHold func(time.Time, float32)) {
	BuildRetryRowForLive(nil, scopeKey, reduced, m, onHold)
}

// BuildRetryRowForLive 订阅 DomainChat 实时刷新自动重试状态行，并在所有重试完成后立即停掉 500ms 倒计时定时器。
func BuildRetryRowForLive(a *state.App, scopeKey func(string) string, reduced bool, m *state.ChatMessage, onHold func(time.Time, float32)) {
	if m == nil {
		return
	}
	c, pal := ui.Current(), theme.Reader()
	readRed := reducedReader(a, pal, reduced)
	readMsgs := localeMsgsReader(c, locales.Messages{})
	nowSig, localRevSig := ui.NewSignal(c.Now()), ui.NewSignal(0)
	mountNow := c.Now()

	type retryRenderKey struct {
		count     int
		hasActive bool
		hash      uint64
	}
	stateMemo := ui.NewMemo(func() retryRenderKey {
		if a != nil {
			_ = a.Signals.Watch(kit.DomainChat)
		}
		_ = localRevSig.Get()
		entries := resolveRetryEntries(m, mountNow)
		var h uint64 = 1
		visible, active := 0, false
		for _, e := range entries {
			if e == nil || e.Outcome == "gave_up" {
				continue
			}
			visible++
			if retryEntryWaiting(e) {
				active = true
			}
			h = kit.FnvMixString(h, e.Outcome)
			h = kit.FnvMixString(h, e.Reason)
			h = kit.FnvMixString(h, e.Detail)
			for _, v := range [4]int64{int64(e.Attempt), int64(e.MaxTries), int64(e.Repeated), e.Deadline.UnixMilli()} {
				h = (h ^ uint64(v)) * 1099511628211
			}
		}
		return retryRenderKey{count: visible, hasActive: active, hash: h}
	})

	var cancelTimer func()
	stopTimer := func() {
		if cancelTimer != nil {
			cancelTimer()
			cancelTimer = nil
		}
	}
	var scheduleTimer func()
	scheduleTimer = func() {
		if cancelTimer != nil {
			return
		}
		cancelTimer = c.After(500*time.Millisecond, func() {
			cancelTimer = nil
			now := c.Now()
			entries := resolveRetryEntries(m, mountNow)
			if !hasActiveRetryEntries(entries) {
				localRevSig.Set(localRevSig.Peek() + 1)
				return
			}
			nowSig.Set(now)
			scheduleTimer()
		})
	}
	ui.OnCleanup(stopTimer)
	activeMemo := ui.NewMemo(func() bool { return stateMemo.Get().hasActive })
	ui.Watch(activeMemo.Get, func(active, _ bool) {
		if active {
			scheduleTimer()
		} else {
			stopTimer()
		}
	})

	ui.DynamicOn(stateMemo.Get, func(rk retryRenderKey) {
		if rk.count == 0 {
			return
		}
		entries := resolveRetryEntries(m, mountNow)
		ui.Column().Key(scopeKey(fmt.Sprintf("retry-%d", m.Id))).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			for idx, item := range entries {
				entry := item
				if entry == nil || entry.Outcome == "gave_up" {
					continue
				}
				summaryFn := func() string {
					msgs := readMsgs()
					switch entry.Outcome {
					case "recovered":
						return msgs.ChatRetryRecovered(entry.Attempt, entry.Reason)
					case "stopped":
						if entry.MaxTries <= 0 {
							return msgs.ChatRetryStoppedUnlimited(entry.Attempt, entry.Reason)
						}
						return msgs.ChatRetryStopped(entry.Attempt, entry.MaxTries, entry.Reason)
					default:
						remSec, reason := int(math.Ceil(max(1.0, entry.Deadline.Sub(nowSig.Get()).Seconds()))), entry.Reason
						if entry.Repeated >= 3 {
							reason = msgs.ChatRetryRepeatedReason(entry.Repeated, reason)
						}
						if entry.MaxTries <= 0 {
							return msgs.ChatRetryWaitingUnlimited(entry.Attempt, reason, remSec)
						}
						return msgs.ChatRetryWaiting(entry.Attempt, entry.MaxTries, reason, remSec)
					}
				}
				expandable, rowKey := strings.TrimSpace(entry.Detail) != "" && strings.TrimSpace(entry.Detail) != strings.TrimSpace(entry.Reason), fmt.Sprintf("retry-%d-%d", m.Id, idx)
				renderLeadAndText := func() {
					switch entry.Outcome {
					case "recovered":
						ui.Icon(icons.CheckCircle).Style(s.Width(13), s.Height(13), s.TextColor(palFaint(pal)), s.NoShrink(true))
					case "stopped":
						ui.Icon(icons.CircleStop).Style(s.Width(13), s.Height(13), s.TextColor(palFaint(pal)), s.NoShrink(true))
					default:
						anim.DrawStatusSpinner(13, palFaint(pal), ui.Untrack(readRed))
					}
					ui.Text(summaryFn).Style(s.FontSize(13), s.TextColor(palFaint(pal)), s.FontFeatures("tnum"), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				}
				if !expandable {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 2)).Children(renderLeadAndText)
					continue
				}
				expSig, btnHovered := ui.NewSignal(entry.Expanded), ui.NewSignal(false)
				arrowCol := faintToMutedHoverColor(pal, btnHovered)
				var detailShown ui.Reader[float32]
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        scopeKey(rowKey + "-hdr"),
					Label:      summaryFn,
					Tone:       primitive.ToneBare,
					Padding:    s.Padding(2, 2),
					Expanded:   expSig.Get,
					OnHover:    btnHovered.Set,
					ExtraStyle: []s.Attr{s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100))},
					OnClick: func() {
						shrinking := float32(0)
						if entry.Expanded && detailShown != nil {
							shrinking = ui.Untrack(detailShown.Get)
						}
						if onHold != nil {
							onHold(c.Now(), shrinking)
						}
						entry.Expanded = !entry.Expanded
						m.RetryExpanded = entry.Expanded
						expSig.Set(entry.Expanded)
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.MaxWidth(s.Percent(100))).Children(func() {
							renderLeadAndText()
							anim.RotatingChevron(expSig, 10, arrowCol.Get, 0.25, ui.Untrack(readRed))
						})
					},
				})
				detailShown = anim.PlumeCollapseDynamic(scopeKey(rowKey+"-detail-collapse"), expSig, readRed, func() {
					ui.Box().Key(scopeKey(rowKey+"-detail")).Style(
						s.Width(s.Fill), s.Padding(8, 10), s.BorderWidth(1),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						ui.Text(entry.Detail).Style(s.Font("monospace"), s.FontSize(12), s.LineHeight(1.45), s.TextColor(palFaint(pal))).Selectable()
					})
				})
			}
		})
	})
}

// SpliceUnifiedPlanInContext 将唯一稳定计划卡片挂载在对话流最底端（仅在尾部 ItemSlack 之前）。
func SpliceUnifiedPlanInContext(items []state.TranscriptItem, card state.TranscriptItem) []state.TranscriptItem {
	i := len(items)
	for ; i > 0 && items[i-1].Kind == state.ItemSlack; i-- {
	}
	return append(append(append(make([]state.TranscriptItem, 0, len(items)+1), items[:i]...), card), items[i:]...)
}
