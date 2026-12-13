// page.go 实现 RailPageContributor（ID="scheduled"），按旧版 Electron ScheduledView 对齐布局、
// 即点即建任务、滚入聚焦高亮与删除确认弹窗。
package scheduled

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/scheduled"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	scheduledRailOrder       = 30
	scheduledContentMaxW     = float32(880)
	scheduledNarrowThreshold = float32(760)
	scheduledFocusLitDur     = 1200 * time.Millisecond
	scheduledRunCooldownDur  = 1500 * time.Millisecond
)

// RailPages 向左侧活动栏注册「定时任务 / Scheduled」独立页入口，并上报未查看失败角标计数。
func (p *Plugin) RailPages(m locales.Messages) []stateplugins.RailPageSpec {
	if !p.enabled.Load() {
		return nil
	}
	t := textForMessages(m)
	return []stateplugins.RailPageSpec{{
		ID:         domain.RailPageID,
		Title:      t.Title,
		Tooltip:    t.Title,
		Icon:       icons.Clock,
		BadgeCount: p.UnseenFailureCount(),
		Order:      scheduledRailOrder,
	}}
}

// BuildRailPage 渲染左侧活动栏「定时任务」主舞台页面（整页可滚动：标题/说明 + 新建方形图标钮 + 空态或卡片列表）。
// 进入页面时自动将当前未查看失败标为已查看（卡片上仍保留最近失败原因供排查）。
func (p *Plugin) BuildRailPage(m locales.Messages, pageID string, width, _ float32) {
	if !p.enabled.Load() || pageID != domain.RailPageID {
		return
	}
	st := p.Store()
	if st == nil {
		return
	}
	if st.UnseenFailureCount() > 0 {
		_, _ = st.MarkAllSeen()
	}

	r := theme.Reader()
	palRed := theme.ReducedOf(r)
	reducedFn := func() bool {
		return palRed() || (p.app != nil && p.app.ReduceMotion())
	}
	readText := textReaderForUI(m)
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	padX := theme.Space32
	if width > 0 && width < scheduledNarrowThreshold {
		padX = theme.Space16
	}

	taskIDsMemo := ui.NewMemoFunc(func() []string {
		_ = p.watchUI()
		items := st.List()
		ids := make([]string, len(items))
		for i, item := range items {
			ids[i] = item.ID
		}
		return ids
	}, slices.Equal)
	hasTasksMemo := ui.NewMemo(func() bool {
		return len(taskIDsMemo.Get()) > 0
	})
	if p.focusTaskID != "" {
		if _, ok := st.Get(p.focusTaskID); !ok {
			p.focusTaskID = ""
		}
	}
	ui.Watch(p.watchUI, func(_, _ [2]uint64) {
		if p.focusTaskID != "" {
			if _, ok := st.Get(p.focusTaskID); !ok {
				p.focusTaskID = ""
			}
		}
	})

	ui.Column().Key("scheduled-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		layout.NativeScroll("scheduled-page-scroll", kit.EnsureScroll(&p.pageScroll), layout.NativeScrollOptions{
			TopInset:    6,
			BottomInset: func() float32 { return 6 },
		}, func() {
			ui.Column().Key("scheduled-page-center").Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Key("scheduled-page-content").Style(
					s.Width(s.Fill), s.MaxWidth(scheduledContentMaxW),
					s.Padding(theme.Space24, padX, theme.Space24, padX),
				).Children(func() {
					// 1. 页头：左为大标题 + 简介，右为 26×26 描边方形「+」新建按钮（随内容一起滚动，无底部分隔线）。
					ui.Row().Key("scheduled-page-header").Style(
						s.Width(s.Fill), s.Wrap(true),
						s.Align(s.Start), s.Justify(s.SpaceBetween), s.Gap(theme.Space12),
						s.Padding(0, 0, theme.Space24, 0),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
							ui.Text(func() string { return readText().Title }).Style(
								s.FontSize(theme.FontH1), s.FontWeight(theme.WeightSemibold),
								s.LineHeight(1.3), s.TextColor(inkCol),
							)
							ui.Box().Style(s.MaxWidth(560), s.Margin(theme.Space6, 0, 0, 0)).Children(func() {
								ui.Text(func() string { return readText().Intro }).Style(
									s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextColor(inkMutedCol),
								)
							})
						})
						buildHeaderAddButton(r, readText, func() {
							p.createTaskImmediately(ui.Untrack(readText))
						})
					})

					// 2. 空态与任务卡片列表：列表用 ui.For 按任务 ID 精准保活，增删其它任务不销毁已有卡片输入框焦点。
					ui.Show(func() bool { return !hasTasksMemo.Get() }, func() {
						p.focusTaskID = ""
						ui.Column().Key("scheduled-empty-state").Style(
							s.Width(s.Fill), s.Padding(64, 0), s.Align(s.Center), s.Gap(theme.Space2),
						).Children(func() {
							ui.Text(func() string { return readText().Empty }).Style(
								s.FontSize(theme.FontControl), s.LineHeight(1.5),
								s.TextColor(inkFaintCol), s.TextAlign(s.Center),
							)
							ui.Text(func() string { return readText().EmptyHint }).Style(
								s.FontSize(theme.FontControl), s.LineHeight(1.5),
								s.TextColor(inkFaintCol), s.TextAlign(s.Center),
							)
						})
					})
					ui.Show(hasTasksMemo, func() {
						ui.Column().Key("scheduled-list").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
							ui.For(taskIDsMemo, func(id string) string { return id }, func(taskID string) {
								if item, ok := st.Get(taskID); ok {
									p.buildTaskCard(r, readText, item, reducedFn)
								}
							})
						})
					})
				})
			})
		})
	})

	// 4. 页内浮层：时间选择下拉弹层（受控完整退场）与删除确认弹窗按各自状态细粒度门控（受 HasRailPageOverlay 保护，Escape 先关浮层不离页）。
	overlay.PopoverHostKeyed(func() string {
		_ = p.watchOverlay()
		if p.openTimeMenu == nil {
			return ""
		}
		lang := "zh"
		if readText().English {
			lang = "en"
		}
		return p.openTimeMenu.taskID + ":" + string(rune('0'+p.openTimeMenu.part)) + ":" + lang
	}, overlay.PopoverHostOptions{}, func(string) {
		p.buildTimeFieldPopover(ui.Untrack(readText), st.List())
	})

	type deleteDialogKey struct {
		taskID   string
		taskName string
		en       bool
	}
	ui.DynamicOn(func() deleteDialogKey {
		_ = p.watchOverlay()
		if p.confirmDelete == nil {
			return deleteDialogKey{}
		}
		return deleteDialogKey{taskID: p.confirmDelete.taskID, taskName: p.confirmDelete.taskName, en: readText().English}
	}, func(k deleteDialogKey) {
		if k.taskID == "" {
			return
		}
		p.buildDeleteConfirmDialog(r, ui.Untrack(readText))
	})
}

func buildHeaderAddButton(r ui.Reader[theme.Palette], readText func() uiText, onClick func()) {
	newLbl := func() string { return readText().NewBtn }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "scheduled-new-task-btn",
		Label:      newLbl,
		Tooltip:    newLbl,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusBtn,
		Width:      26,
		Height:     26,
		Align:      s.Center,
		Justify:    s.Center,
		ShrinkZero: true,
		ExtraStyle: []s.Attr{
			s.Background(s.Transparent), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.BorderColor(cur.Line),
					s.TextColor(cur.Ink),
					s.Hover(s.Background(cur.CardHover), s.BorderColor(cur.InkFaint)),
					s.Pressed(s.Background(cur.Elevated), s.BorderColor(cur.InkFaint)),
				)
			}),
			theme.HoverOf(r),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			action.AnimatedIconGroup("scheduled-new-task-ico", icons.Plus, 12, s.Color{})
		},
	})
}

func (p *Plugin) createTaskImmediately(t uiText) {
	st := p.Store()
	if st == nil {
		return
	}
	projectID, cwd := resolveNewTaskWorkspace(p.app)
	agentID := ""
	if p.app != nil {
		if active, ok := p.app.ActiveModel(); ok {
			agentID = scheduledModelHarnessID(active)
		}
	}
	created, err := st.Create(domain.Task{
		Name:            t.NewTaskName,
		Prompt:          t.SamplePrompt,
		ProjectID:       projectID,
		CWD:             cwd,
		AgentID:         agentID,
		Enabled:         false,
		Kind:            domain.ScheduleDaily,
		DailyTime:       domain.DefaultDailyTime,
		IntervalMinutes: domain.DefaultIntervalMinutes,
	})
	if err != nil {
		p.notifyToast(t.ToastRunFailed+err.Error(), true)
		return
	}
	p.focusTaskID = created.ID
	p.notifyUI()
}

func (p *Plugin) buildDeleteConfirmDialog(r ui.Reader[theme.Palette], t uiText) {
	if p.confirmDelete == nil {
		return
	}
	pending := *p.confirmDelete
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:  "scheduled-delete-backdrop",
		DialogKey:    "scheduled-delete-confirm",
		Width:        400,
		Icon:         icons.TriangleAlert,
		IconSize:     20,
		IconColor:    r.Peek().Danger,
		Title:        t.deleteConfirm(pending.taskName),
		Detail:       t.DeleteDetail,
		CancelKey:    "scheduled-delete-cancel",
		CancelLabel:  func() string { return t.CancelBtn },
		ConfirmKey:   "scheduled-delete-ok",
		ConfirmLabel: t.DeleteBtn,
		ConfirmTone:  overlay.DialogToneDanger,
		OnCancel: func() {
			p.confirmDelete = nil
			p.notifyOverlay()
		},
		OnConfirm: func() {
			p.confirmDelete = nil
			if st := p.Store(); st != nil {
				if err := st.Delete(pending.taskID); err == nil {
					delete(p.drafts, pending.taskID)
					if p.openTimeMenu != nil && p.openTimeMenu.taskID == pending.taskID {
						p.openTimeMenu = nil
					}
					if p.litTaskID == pending.taskID {
						p.litTaskID = ""
						p.litUntil = time.Time{}
					}
				}
			}
			p.notifyAllUI()
		},
	})
}
