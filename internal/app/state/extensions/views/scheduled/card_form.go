// card_form.go 1:1 复刻 c9e681b7 定时任务卡片正文区域的提示词多行框、
// 每天/每隔分段切换与时间/间隔控件、工作区路径展示以及上次/下次运行与打开上次会话/失败原因行。
package scheduled

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type runsSnapshot struct {
	lastText    string
	nextText    string
	hasNext     bool
	lastSessID  string
	hasLastSess bool
	errText     string
	hasErr      bool
}

func buildCardPromptField(
	r ui.Reader[theme.Palette],
	cols cardColors,
	st *pageState,
	keyPrefix, taskID string,
	draft *taskCardDraft,
) {
	ui.Column().Key(keyPrefix+"-prompt-wrap").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		lbl := ui.Text(func() string { return st.readCopy().PromptLabel }).Style(
			s.FontSize(theme.FontSmall), s.TextColor(cols.inkMuted),
		)
		lbl.OnPress(func(down bool) {
			if down {
				draft.promptEl.Focus()
			}
		})

		pbox := ui.Box().Key(keyPrefix+"-prompt-box").Style(
			s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft),
					s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				)
			}),
			theme.HoverWithOf(r, motion.FieldFocusSpec()),
		)
		pbox.OnPress(func(down bool) {
			if down && !draft.promptEl.Focused() {
				draft.promptEl.Focus()
			}
		})
		pbox.Children(func() {
			ta := ui.TextAreaBase(draft.promptSig)
			ta.OnChange(func() {
				draft.promptDirty = true
				if draft.errSig.Peek() != "" {
					draft.errSig.Set("")
				}
			})
			ta.Key(keyPrefix+"-prompt").
				Style(
					s.Width(s.Fill), s.MinHeight(44), s.MaxHeight(140),
					s.FontSize(theme.FontControl), s.LineHeight(1.625), s.TextColor(cols.ink),
				).
				Label(func() string { return st.readCopy().PromptLabel }).
				Ref(&draft.promptEl).
				FocusBind(draft.focusSig, "prompt").
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).
				OnFocus(func(in bool) {
					draft.promptFocused = in
					if !in {
						st.commitCardDraft(taskID, draft, nil)
					}
				})
		})
	})
}

func buildScheduleRow(
	r ui.Reader[theme.Palette],
	cols cardColors,
	st *pageState,
	keyPrefix string,
	initialTask pluginapi.ScheduledTask,
	draft *taskCardDraft,
	latestTask func() pluginapi.ScheduledTask,
) {
	taskID := initialTask.ID
	ui.Row().Key(keyPrefix+"-row").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space12),
	).Children(func() {
		form.SegmentedOptions(keyPrefix+"-kind", draft.kindSig, []form.SegmentedOption{
			{Label: func() string { return st.readCopy().Daily }},
			{Label: func() string { return st.readCopy().Every }},
		}, false, func(kindIdx int) {
			if menu := st.openTimeMenuSig.Peek(); menu != nil && menu.taskID == taskID {
				st.openTimeMenuSig.Set(nil)
			}
			cur := ui.Untrack(latestTask)
			if kindIdx == 1 {
				draft.intervalSig.Set(float64(defaultIntervalMinutes))
				st.updateCardSchedule(taskID, draft, pluginapi.ScheduledTaskKindInterval, cur.DailyTime, defaultIntervalMinutes)
				return
			}
			st.updateCardSchedule(taskID, draft, pluginapi.ScheduledTaskKindDaily, defaultDailyTime, cur.IntervalMinutes)
		})

		type kindFieldKey struct {
			kind     int
			en       bool
			rollback uint64
		}
		ui.DynamicOn(func() kindFieldKey {
			return kindFieldKey{
				kind:     draft.kindSig.Get(),
				en:       st.readCopy().English,
				rollback: draft.scheduleRollbackRevSig.Get(),
			}
		}, func(k kindFieldKey) {
			if k.kind == 1 {
				cp := st.currentCopy()
				form.NumberField(form.NumberFieldSpec{
					Key:    keyPrefix + "-interval",
					Label:  cp.IntervalMinutes,
					Value:  draft.intervalSig,
					Min:    1,
					Max:    maxIntervalMinutes,
					Step:   1,
					Width:  76,
					Height: theme.HeightDefault,
					Unit:   cp.Minutes,
					OnChange: func(v float64) {
						clamped := max(1, min(maxIntervalMinutes, int(v)))
						cur := ui.Untrack(latestTask)
						st.updateCardSchedule(taskID, draft, pluginapi.ScheduledTaskKindInterval, cur.DailyTime, clamped)
					},
				})
				return
			}
			buildTimeField(r, st, keyPrefix, initialTask, draft, latestTask)
		})

		ui.Box().Style(s.Grow(1), s.MinWidth(0))

		ui.Text(func() string {
			cwdText := strings.TrimSpace(latestTask().CWD)
			if cwdText == "" {
				return st.readCopy().NoWorkspace
			}
			return cwdText
		}).Style(s.Font("monospace"), s.FontSize(theme.FontSmall), s.TextColor(cols.inkFaint))
	})
}

func buildCardInlineValidationError(r ui.Reader[theme.Palette], keyPrefix string, draft *taskCardDraft) {
	dangerCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	ui.Show(func() bool { return draft.errSig.Get() != "" }, func() {
		ui.Text(draft.errSig.Get).Style(s.FontSize(theme.FontSmall), s.TextColor(dangerCol))
	})
}

func buildCardRunsRow(
	r ui.Reader[theme.Palette],
	cols cardColors,
	st *pageState,
	keyPrefix, taskID string,
	latestTask func() pluginapi.ScheduledTask,
) {
	runsMemo := ui.NewMemo(func() runsSnapshot {
		cp := st.readCopy()
		cur := latestTask()
		now := st.now()
		nextStr, hasNext := describeNextRun(cur, now, cp)
		sid := strings.TrimSpace(cur.LastSessionID)
		hasLastSess := sid != ""
		if hasLastSess && st.sessionStatus != nil {
			if info, exists := st.sessionStatus[sid]; exists && !info.Exists {
				hasLastSess = false
			}
		}
		errStr := strings.TrimSpace(cur.LastError)
		return runsSnapshot{
			lastText:    cp.lastRunText(formatTimestampLocale(cur.LastRunAt, now, cp)),
			nextText:    cp.nextRunText(nextStr),
			hasNext:     hasNext,
			lastSessID:  sid,
			hasLastSess: hasLastSess,
			errText:     cp.failedBecause(errStr),
			hasErr:      errStr != "",
		}
	})

	ui.Row().Key(keyPrefix+"-runs").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space12),
	).Children(func() {
		ui.Text(func() string { return runsMemo.Get().lastText }).Style(
			s.FontSize(theme.FontSmall), s.TextColor(cols.inkFaint),
		)

		ui.Show(func() bool { return runsMemo.Get().hasNext }, func() {
			ui.Text(func() string { return runsMemo.Get().nextText }).Style(
				s.FontSize(theme.FontSmall), s.TextColor(cols.inkFaint),
			)
		})

		ui.Show(func() bool { return runsMemo.Get().hasLastSess }, func() {
			action.IconButton(action.IconSpec{
				Key:        keyPrefix + "-open-last",
				Icon:       icons.ExternalLink,
				Label:      func() string { return st.readCopy().OpenLast },
				Tooltip:    func() string { return st.readCopy().OpenLast },
				Size:       20,
				IconSize:   13,
				Tone:       action.IconToneGhost,
				ShrinkZero: true,
				OnClick: func() {
					sid := ui.Untrack(runsMemo.Get).lastSessID
					st.openTaskSession(taskID, sid)
				},
			})
		})

		ui.Show(func() bool { return runsMemo.Get().hasErr }, func() {
			ui.Text(func() string { return runsMemo.Get().errText }).Style(
				s.FontSize(theme.FontSmall), s.TextColor(cols.danger),
			)
		})
	})
}
