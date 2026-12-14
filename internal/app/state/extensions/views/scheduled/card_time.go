// card_time.go 实现定时任务卡片的每日时间双下拉选择器（小时/分钟触发器与菜单弹层）。
package scheduled

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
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

func buildTimeField(
	r ui.Reader[theme.Palette],
	st *pageState,
	keyPrefix string,
	initialTask pluginapi.ScheduledTask,
	draft *taskCardDraft,
	latestTask func() pluginapi.ScheduledTask,
) {
	taskID := initialTask.ID
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	hourOpen := ui.NewMemo(func() bool {
		menu := st.openTimeMenuSig.Get()
		return menu != nil && menu.taskID == taskID && menu.part == timePartHour
	})
	minOpen := ui.NewMemo(func() bool {
		menu := st.openTimeMenuSig.Get()
		return menu != nil && menu.taskID == taskID && menu.part == timePartMinute
	})
	hourText := func() string {
		h, _ := splitDailyTime(latestTask().DailyTime)
		return h
	}
	minText := func() string {
		_, m := splitDailyTime(latestTask().DailyTime)
		return m
	}

	ui.Row().Key(keyPrefix+"-time").Style(s.Align(s.Center), s.Gap(theme.Space4), s.NoShrink(true)).Children(func() {
		buildTimeSelectTrigger(r, keyPrefix+"-hour", func() string { return st.readCopy().hoursAria() }, hourText, hourOpen, &draft.hourAnchor, func() {
			if hourOpen.Peek() {
				st.openTimeMenuSig.Set(nil)
			} else {
				st.openTimeMenuSig.Set(&openTimeMenu{taskID: taskID, part: timePartHour, justOpened: true})
			}
		})
		ui.Text(":").Style(s.FontSize(theme.FontControl), s.TextColor(inkFaintCol), s.SingleLine(true))
		buildTimeSelectTrigger(r, keyPrefix+"-min", func() string { return st.readCopy().minutesAria() }, minText, minOpen, &draft.minAnchor, func() {
			if minOpen.Peek() {
				st.openTimeMenuSig.Set(nil)
			} else {
				st.openTimeMenuSig.Set(&openTimeMenu{taskID: taskID, part: timePartMinute, justOpened: true})
			}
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
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      key,
		Label:    label,
		Tone:     primitive.ToneSoft,
		Radius:   primitive.RadiusBtn,
		Height:   theme.HeightDefault,
		Padding:  s.Padding(0, theme.Space10, 0, theme.Space12),
		Align:    s.Center,
		Active:   open.Get,
		Expanded: open.Get,
		Ref:      anchor,
		OnClick:  onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Text(value).Style(
					s.FontSize(theme.FontControl), s.FontFeatures("tnum"),
					s.TextColor(inkCol), s.SingleLine(true),
				)
				action.DropdownChevron(key+"-chev", open, 13, inkFaintCol)
			})
		},
	})
}

func buildTimeMenuOverlay(st *pageState) {
	overlay.PopoverHostKeyed(func() string {
		menu := st.openTimeMenuSig.Get()
		if menu == nil {
			return ""
		}
		lang := "zh"
		if st.readCopy().English {
			lang = "en"
		}
		return menu.taskID + ":" + string(rune('0'+menu.part)) + ":" + lang
	}, overlay.PopoverHostOptions{}, func(string) {
		menu := st.openTimeMenuSig.Peek()
		if menu == nil {
			return
		}
		target, ok := st.taskByID(menu.taskID)
		if !ok || target.Kind != pluginapi.ScheduledTaskKindDaily {
			return
		}
		draft := st.drafts[target.ID]
		if draft == nil {
			return
		}

		cp := st.currentCopy()
		curHour, curMin := splitDailyTime(target.DailyTime)
		options := hourOptions
		selected := curHour
		anchor := draft.hourAnchor
		label := cp.hoursAria()
		popKey := "sched-time-pop-" + target.ID + "-h"
		if menu.part == timePartMinute {
			options = minuteOptions
			selected = curMin
			anchor = draft.minAnchor
			label = cp.minutesAria()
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
				st.openTimeMenuSig.Set(nil)
			},
			Body: func(_ ui.Element) {
				scrollSelected := menu.justOpened
				menu.justOpened = false
				for _, opt := range options {
					val := opt
					item := overlay.MenuItem(overlay.MenuItemSpec{
						Key:       popKey + "-" + val,
						Title:     val,
						Monospace: true,
						Selected:  func() bool { return val == selected },
						OnClick: func() {
							nextTime := val + ":" + curMin
							if menu.part == timePartMinute {
								nextTime = curHour + ":" + val
							}
							st.openTimeMenuSig.Set(nil)
							st.updateCardSchedule(target.ID, draft, pluginapi.ScheduledTaskKindDaily, nextTime, target.IntervalMinutes)
						},
					})
					if scrollSelected && val == selected {
						item.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center})
					}
				}
			},
		})
	})
}
