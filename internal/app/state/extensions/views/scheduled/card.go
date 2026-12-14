// card.go 1:1 复刻 c9e681b7 定时任务卡片外壳、高亮蓝框、入场动效、
// 顶行内联名称与运行/等待处理指示器、立即运行、启停开关与删除入口。
package scheduled

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	cardStatusIdle    uint8 = 0
	cardStatusRunning uint8 = 1
	cardStatusWaiting uint8 = 2
)

type cardColors struct {
	ink      func() s.Color
	inkMuted func() s.Color
	inkFaint func() s.Color
	accent   func() s.Color
	violet   func() s.Color
	warning  func() s.Color
	danger   func() s.Color
}

func resolveCardStatus(task pluginapi.ScheduledTask, sessMap map[string]sessionStatusItem) uint8 {
	if sid := strings.TrimSpace(task.LastSessionID); sid != "" && sessMap != nil {
		if info, ok := sessMap[sid]; ok && info.Exists {
			switch strings.ToLower(strings.TrimSpace(info.Status)) {
			case "waiting", "waiting_approval", "approval", "waiting_input", "ask_user":
				return cardStatusWaiting
			case "running", "streaming", "busy":
				return cardStatusRunning
			}
		}
	}
	if task.LastStatus == pluginapi.ScheduledTaskStatusRunning {
		return cardStatusRunning
	}
	return cardStatusIdle
}

func buildTaskCard(r ui.Reader[theme.Palette], st *pageState, initialTask pluginapi.ScheduledTask) {
	taskID := initialTask.ID
	keyPrefix := "sched-card-" + taskID
	draft := st.ensureDraft(initialTask)
	reducedFn := theme.ReducedOf(r)

	cols := cardColors{
		ink:      theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink }),
		inkMuted: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }),
		inkFaint: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint }),
		accent:   theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent }),
		violet:   theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Violet }),
		warning:  theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning }),
		danger:   theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger }),
	}

	latestTask := func() pluginapi.ScheduledTask {
		_ = st.dataRevSig.Get()
		if cur, ok := st.taskByID(taskID); ok {
			return cur
		}
		return initialTask
	}

	borderAnim := theme.AnimateColorTo(r, func() s.Color {
		cur := r.Get()
		if draft.litSig.Get() {
			return cur.Accent
		}
		return cur.Line
	}, ui.Animation{Duration: 300 * time.Millisecond, Ease: ui.CubicBezier(0.4, 0, 0.2, 1)})

	card := ui.Column().Key(keyPrefix).Style(
		s.Width(s.Fill), s.Overflow(s.Clip), s.BorderWidth(1), s.BorderColor(borderAnim.Get),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell.MixOklab(cur.Card, 0.40)))
		}),
	)

	draft.scrollInto = func() {
		var scrollAnim *ui.Animation
		if !ui.Untrack(reducedFn) {
			smooth := ui.Smooth
			scrollAnim = &smooth
		}
		card.ScrollIntoView(ui.ScrollIntoViewOptions{Animation: scrollAnim})
	}
	if draft.litSig.Peek() {
		rem := st.litUntil.Sub(st.ctxNow())
		if rem <= 0 {
			rem = focusLitDur
			st.litTaskID = taskID
			st.litUntil = st.ctxNow().Add(rem)
		}
		st.scheduleCardLitOff(draft, rem)
		if st.focusTaskID == taskID {
			st.focusTaskID = ""
			draft.scrollInto()
		}
	}
	if !ui.Untrack(reducedFn) {
		theme.ApplyMotion(card, motion.Spec{
			Transition: ui.Transition{
				Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: theme.EasePlumeOut},
				Opacity:   true,
				Pose:      true,
			},
			Enter:    s.Of(s.Y(4), s.Opacity(0)),
			HasEnter: true,
		})
	}

	ui.OnCleanup(func() {
		draft.scrollInto = nil
		draft.stopTimers()
	})

	statusMemo := ui.NewMemo(func() uint8 {
		return resolveCardStatus(latestTask(), st.sessionStatus)
	})
	busyMemo := ui.NewMemo(func() bool {
		_ = st.busyRevSig.Get()
		return st.isTaskBusy(taskID)
	})

	card.Children(func() {
		buildCardHeader(r, cols, st, keyPrefix, initialTask, draft, latestTask, statusMemo, busyMemo, reducedFn)
		ui.Column().Key(keyPrefix+"-body").Style(
			s.Width(s.Fill), s.Gap(theme.Space12), s.Padding(theme.Space12, theme.Space16),
		).Children(func() {
			buildCardPromptField(r, cols, st, keyPrefix, taskID, draft)
			buildScheduleRow(r, cols, st, keyPrefix, initialTask, draft, latestTask)
			buildCardInlineValidationError(r, keyPrefix, draft)
			buildCardRunsRow(r, cols, st, keyPrefix, taskID, latestTask)
		})
	})
}

func buildCardHeader(
	r ui.Reader[theme.Palette],
	cols cardColors,
	st *pageState,
	keyPrefix string,
	initialTask pluginapi.ScheduledTask,
	draft *taskCardDraft,
	latestTask func() pluginapi.ScheduledTask,
	statusMemo *ui.Memo[uint8],
	busyMemo *ui.Memo[bool],
	reducedFn func() bool,
) {
	taskID := initialTask.ID
	ui.Row().Key(keyPrefix+"-hdr").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10),
		s.Padding(theme.Space10, theme.Space16),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		ui.Icon(icons.Clock).Style(s.Width(14), s.Height(14), s.TextColor(cols.inkMuted), s.NoShrink(true))

		ti := ui.TextInputBase(draft.nameSig)
		ti.OnChange(func() {
			draft.nameDirty = true
			if draft.errSig.Peek() != "" {
				draft.errSig.Set("")
			}
		})
		ti.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEnter {
				draft.nameSig.Set(k.Text())
				draft.nameDirty = true
				st.commitCardDraft(taskID, draft, func(_ pluginapi.ScheduledTask, ok bool) {
					if ok {
						draft.focusSig.Set("")
					}
				})
				return true
			}
			return false
		})
		ti.Key(keyPrefix+"-name").
			Style(s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontBody), s.TextColor(cols.ink)).
			Label(func() string { return st.readCopy().NameAriaLabel }).
			Ref(&draft.nameEl).
			FocusBind(draft.focusSig, "name").
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).
			OnFocus(func(in bool) {
				draft.nameFocused = in
				if !in {
					st.commitCardDraft(taskID, draft, nil)
				}
			})

		ui.Show(func() bool { return statusMemo.Get() != cardStatusIdle }, func() {
			statusRow := ui.Row().Key(keyPrefix+"-status").Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true))
			if !ui.Untrack(reducedFn) {
				theme.ApplyMotion(statusRow, motion.Spec{
					Transition: ui.Transition{
						Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: theme.EasePlumeOut},
						Opacity:   true,
						Pose:      true,
					},
					Enter:    s.Of(s.Y(4), s.Opacity(0)),
					HasEnter: true,
				})
			}
			statusRow.Children(func() {
				ui.Box().Style(s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					ui.Show(func() bool { return statusMemo.Get() == cardStatusWaiting }, func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true), s.Background(cols.warning))
					})
					ui.Show(func() bool { return statusMemo.Get() == cardStatusRunning }, func() {
						buildBreatheDot(12, cols.accent, cols.violet, reducedFn)
					})
				})
				ui.Text(func() string {
					if statusMemo.Get() == cardStatusWaiting {
						return st.readCopy().Waiting
					}
					return st.readCopy().Running
				}).Style(s.FontSize(theme.FontSmall), s.TextColor(cols.inkMuted), s.SingleLine(true))
			})
		})

		action.IconButton(action.IconSpec{
			Key:     keyPrefix + "-run",
			Icon:    icons.PlayOutline,
			Label:   func() string { return st.readCopy().RunNow },
			Tooltip: func() string { return st.readCopy().RunNow },
			Size:    theme.HeightCompact, IconSize: 12,
			Tone: action.IconToneGhost, ShrinkZero: true,
			Disabled: func() bool {
				return busyMemo.Get() || draft.startingSig.Get() || statusMemo.Get() != cardStatusIdle
			},
			OnClick: func() {
				st.runTaskNow(taskID, draft)
			},
		})

		form.Switch(keyPrefix+"-enabled", func() string { return st.readCopy().EnabledAriaLabel }, draft.enabledSig, func(on bool) {
			st.toggleTaskEnabled(taskID, draft, on)
		})

		delLabel := func() string {
			name := strings.TrimSpace(latestTask().Name)
			if name == "" {
				name = taskID
			}
			return st.readCopy().deleteOne(name)
		}
		action.IconButton(action.IconSpec{
			Key:        keyPrefix + "-delete",
			Icon:       icons.Trash2,
			Label:      delLabel,
			Tooltip:    delLabel,
			Size:       theme.HeightXS,
			IconSize:   13,
			Radius:     r.Peek().RBtn,
			Tone:       action.IconToneDangerHover,
			ShrinkZero: true,
			Disabled:   busyMemo.Get,
			OnClick: func() {
				cur := ui.Untrack(latestTask)
				name := strings.TrimSpace(cur.Name)
				if name == "" {
					name = cur.ID
				}
				st.openTimeMenuSig.Set(nil)
				st.confirmDeleteSig.Set(&pendingDelete{taskID: cur.ID, taskName: name})
			},
		})
	})
}

func easeSineInOut(t float32) float32 {
	return float32(0.5 - 0.5*math.Cos(math.Pi*float64(t)))
}

// plumeBreatheHueMix 1:1 复刻 c9e681b7 DrawPlumeBreathe 色相曲线：0%/33% accent -> 66% violet -> 100% accent。
func plumeBreatheHueMix(t float32) float32 {
	switch {
	case t <= 0.33:
		return 0
	case t <= 0.66:
		return easeSineInOut((t - 0.33) / 0.33)
	default:
		return 1 - easeSineInOut((t-0.66)/0.34)
	}
}

func buildBreatheDot(size float32, accentFn, violetFn func() s.Color, reducedFn func() bool) {
	box := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	theme.RepaintOnTheme(box)
	box.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
		accent := ui.Untrack(accentFn)
		violet := ui.Untrack(violetFn)
		if ui.Untrack(reducedFn) {
			coreR := size * 0.29
			painter.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, accent, coreR)
			return
		}
		painter.AnimationFrameRate(60)
		t := float32(math.Mod(float64(painter.Now().UnixMilli()), 2400.0) / 2400.0)
		col := accent.MixOklab(violet, plumeBreatheHueMix(t))

		offsets := [2]float32{0, 0.5}
		for _, offset := range offsets {
			wt := t + offset
			if wt >= 1 {
				wt -= 1
			}
			k := easeSineInOut(wt)
			waveR := (size * 0.5) * (0.30 + 0.70*k)
			waveAlpha := 0.55 * (1.0 - k)
			if waveAlpha > 0.01 {
				waveCol := accent.MixOklab(violet, plumeBreatheHueMix(wt))
				painter.Border(
					ui.Rect{X: cx - waveR, Y: cy - waveR, W: waveR * 2, H: waveR * 2},
					waveCol.Alpha(waveAlpha), 1.35, waveR,
				)
			}
		}

		var coreScale float32
		switch {
		case t < 0.33:
			coreScale = 0.58 + 0.04*easeSineInOut(t/0.33)
		case t < 0.66:
			coreScale = 0.62 - 0.02*easeSineInOut((t-0.33)/0.33)
		default:
			coreScale = 0.60 - 0.02*easeSineInOut((t-0.66)/0.34)
		}
		coreR := (size * 0.5) * coreScale
		painter.Fill(ui.Rect{X: cx - coreR, Y: cy - coreR, W: coreR * 2, H: coreR * 2}, col, coreR)
	})
}
