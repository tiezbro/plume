// card_time.go 实现定时任务卡片的每日时间双下拉选择器（小时/分钟触发器与菜单弹层）。
package scheduled

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	domain "plume/internal/plugin/builtin/scheduled"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

var (
	hourOptions   = makeTwoDigitOptions(24)
	minuteOptions = makeTwoDigitOptions(60)
)

func makeTwoDigitOptions(count int) []string {
	out := make([]string, count)
	for i := 0; i < count; i++ {
		out[i] = fmt.Sprintf("%02d", i)
	}
	return out
}

func splitDailyTime(raw string) (hour, minute string) {
	h, m, _, err := domain.ParseDailyTime(raw)
	if err != nil {
		return "00", "00"
	}
	return fmt.Sprintf("%02d", h), fmt.Sprintf("%02d", m)
}

func (p *Plugin) buildTimeField(
	r ui.Reader[theme.Palette],
	readText func() uiText,
	keyPrefix string,
	initialTask domain.Task,
	draft *taskCardDraft,
) {
	taskID := initialTask.ID
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	hourOpen := ui.NewMemo(func() bool {
		_ = p.watchOverlay()
		return p.openTimeMenu != nil && p.openTimeMenu.taskID == taskID && p.openTimeMenu.part == timePartHour
	})
	minOpen := ui.NewMemo(func() bool {
		_ = p.watchOverlay()
		return p.openTimeMenu != nil && p.openTimeMenu.taskID == taskID && p.openTimeMenu.part == timePartMinute
	})
	hourText := func() string {
		_ = p.watchUI()
		h, _ := splitDailyTime(p.latestTask(taskID, initialTask).DailyTime)
		return h
	}
	minText := func() string {
		_ = p.watchUI()
		_, m := splitDailyTime(p.latestTask(taskID, initialTask).DailyTime)
		return m
	}

	ui.Row().Key(keyPrefix+"-time").Style(s.Align(s.Center), s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
		buildTimeSelectTrigger(r, keyPrefix+"-hour", func() string { return readText().hoursAriaLabel() }, hourText, hourOpen, &draft.hourAnchor, func() {
			if hourOpen.Peek() {
				p.openTimeMenu = nil
			} else {
				p.openTimeMenu = &openTimePicker{taskID: taskID, part: timePartHour, justOpened: true}
			}
			p.notifyOverlay()
		})
		ui.Text(":").Style(s.FontSize(theme.FontControl), s.TextColor(inkFaintCol), s.SingleLine(true))
		buildTimeSelectTrigger(r, keyPrefix+"-min", func() string { return readText().minutesAriaLabel() }, minText, minOpen, &draft.minAnchor, func() {
			if minOpen.Peek() {
				p.openTimeMenu = nil
			} else {
				p.openTimeMenu = &openTimePicker{taskID: taskID, part: timePartMinute, justOpened: true}
			}
			p.notifyOverlay()
		})
	})
}

func buildTimeSelectTrigger(
	r ui.Reader[theme.Palette],
	key string,
	label func() string,
	value func() string,
	open *ui.Memo[bool],
	anchor *ui.Element,
	onClick func(),
) {
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	btn := ui.ButtonBase().Key(key).Style(
		s.Height(theme.HeightDefault),
		s.Padding(0, theme.Space10, 0, theme.Space12),
		s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.Card),
				s.Hover(s.Background(cur.CardHover)),
				s.When(open, s.Background(cur.CardHover)),
			)
		}),
		theme.HoverOf(r),
	).Label(label).Expanded(open).Ref(anchor)
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Text(value).Style(
				s.FontSize(theme.FontControl), s.FontFeatures("tnum"),
				s.TextColor(inkCol), s.SingleLine(true),
			)
			action.DropdownChevron(key+"-chev", open, 13, inkFaintCol)
		})
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}

func (p *Plugin) buildTimeFieldPopover(t uiText, tasks []domain.Task) {
	if p.openTimeMenu == nil {
		return
	}
	active := *p.openTimeMenu
	var target domain.Task
	found := false
	for _, item := range tasks {
		if item.ID == active.taskID {
			target = item
			found = true
			break
		}
	}
	if !found || target.Kind != domain.ScheduleDaily {
		p.openTimeMenu = nil
		return
	}
	draft := p.drafts[target.ID]
	if draft == nil {
		p.openTimeMenu = nil
		return
	}

	curHour, curMin := splitDailyTime(target.DailyTime)
	options := hourOptions
	selected := curHour
	anchor := draft.hourAnchor
	label := t.hoursAriaLabel()
	popKey := "sched-time-pop-" + target.ID + "-h"
	if active.part == timePartMinute {
		options = minuteOptions
		selected = curMin
		anchor = draft.minAnchor
		label = t.minutesAriaLabel()
		popKey = "sched-time-pop-" + target.ID + "-m"
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:       popKey,
		Anchor:    anchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     96,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return label },
		OnClose: func() {
			p.openTimeMenu = nil
			p.notifyOverlay()
		},
		Body: func(_ ui.Element) {
			scrollSelected := active.justOpened
			if p.openTimeMenu != nil && p.openTimeMenu.justOpened {
				p.openTimeMenu.justOpened = false
			}
			for _, opt := range options {
				val := opt
				item := overlay.MenuItem(overlay.MenuItemSpec{
					Key:       popKey + "-" + val,
					Title:     val,
					Monospace: true,
					Selected:  func() bool { return val == selected },
					OnClick: func() {
						nextTime := val + ":" + curMin
						if active.part == timePartMinute {
							nextTime = curHour + ":" + val
						}
						p.openTimeMenu = nil
						p.updateTaskSchedule(target.ID, draft, domain.ScheduleDaily, nextTime, target.IntervalMinutes)
						p.notifyAllUI()
					},
				})
				if scrollSelected && val == selected {
					item.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center})
				}
			}
		},
	})
}
