// page.go 提供定时任务原生独立页唯一导出入口 BuildPage(v pluginsurface.View)，
// 1:1 复刻 c9e681b7 原生页结构（整页可滚动：标题/说明 + 26×26 描边方形「+」按钮 + 空态或卡片列表 + 页内浮层）。
package scheduled

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	pageContentMaxW = float32(880)
	narrowThreshold = float32(760)
)

// BuildPage 渲染「定时任务」独立管理页（V03），通过 pluginsurface.View 绑定宿主 RPC、事件订阅与手势签发。
// 须在 MyGo UI 主线程调用，所有状态归属本次挂载实例并在卸载时自动清理。
func BuildPage(v pluginsurface.View) {
	c := ui.Current()
	r := theme.Reader()
	st := newPageState(v, c)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed {
				return
			}
			if strings.TrimSpace(topic) == topicScheduledChanged {
				if fid := parseInitialFocusTaskID(payload); fid != "" {
					if _, ok := st.taskByID(fid); ok {
						st.activateFocusHighlight(fid)
					} else {
						st.focusTaskID = fid
					}
				}
				st.loadTasks(false)
			}
		})
	}
	ui.OnCleanup(func() {
		if unsub != nil {
			unsub()
		}
		st.dispose()
	})

	// 监听页面可见性恢复（首帧跳过）：重新回到页面时重查权威列表并同步进页已读。
	if v.Shown != nil {
		firstShown := true
		ui.Watch(v.Shown.Get, func(shown, prev bool) {
			if firstShown {
				firstShown = false
				return
			}
			if st.disposed {
				return
			}
			if !shown {
				st.pendingAutoRd = false
				return
			}
			if !prev {
				st.pendingAutoRd = true
				st.loadTasks(false)
			}
		})
	}

	// 因为在视图构建体同步触发回调写 Signal 会触发 OwnedWrites，所以首屏拉取经 c.Post 在首帧后发起。
	if c != nil {
		c.Post(func() {
			if !st.disposed {
				st.loadTasks(true)
			}
		})
	}

	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	taskIDsMemo := ui.NewMemoFunc(func() []string {
		_ = st.dataRevSig.Get()
		ids := make([]string, len(st.tasks))
		for i, item := range st.tasks {
			ids[i] = item.ID
		}
		return ids
	}, slices.Equal)
	hasTasksMemo := ui.NewMemo(func() bool {
		return len(taskIDsMemo.Get()) > 0
	})

	widthFn := func() float32 {
		if v.Width != nil {
			return v.Width.Get()
		}
		if c != nil {
			return c.Size().Get().Width
		}
		return 0
	}

	ui.Column().Key("scheduled-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		layout.NativeScroll("scheduled-page-scroll", st.scroll, layout.NativeScrollOptions{
			TopInset:    6,
			BottomInset: func() float32 { return 6 },
		}, func() {
			ui.Column().Key("scheduled-page-center").Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Key("scheduled-page-content").Style(
					s.Width(s.Fill), s.MaxWidth(pageContentMaxW),
					s.Dynamic(func() s.Attr {
						w := widthFn()
						padX := theme.Space32
						if w > 0 && w < narrowThreshold {
							padX = theme.Space16
						}
						return s.Padding(theme.Space24, padX, theme.Space24, padX)
					}),
				).Children(func() {
					// 1. 页头：左为大标题 + 简介，右为 26×26 描边方形「+」新建按钮（随内容一起滚动，无底部分隔线）。
					ui.Row().Key("scheduled-page-header").Style(
						s.Width(s.Fill), s.Wrap(true),
						s.Align(s.Start), s.Justify(s.SpaceBetween), s.Gap(theme.Space12),
						s.Padding(0, 0, theme.Space24, 0),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
							ui.Text(func() string { return st.readCopy().Title }).Style(
								s.FontSize(theme.FontH1), s.FontWeight(theme.WeightSemibold),
								s.LineHeight(1.3), s.TextColor(inkCol),
							)
							ui.Box().Style(s.MaxWidth(560), s.Margin(theme.Space6, 0, 0, 0)).Children(func() {
								ui.Text(func() string { return st.readCopy().Intro }).Style(
									s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextColor(inkMutedCol),
								)
							})
						})
						buildHeaderAddButton(r, st)
					})

					// 仅当异步 RPC 操作失败（如网络/存储错误或执行会话不存在）时按需呈现轻量错误条，常态零占位。
					buildErrorNotice(st)

					// 2. 首屏骨架屏与 180ms 交叉淡出：首次 loadTasks 完成前绝不先误闪「暂无定时任务」空态。
					feedback.SkeletonCrossFade(feedback.SkeletonCrossFadeSpec{
						Key: "scheduled-list-cf",
						Loading: func() bool {
							return !st.initialLoadedSig.Get()
						},
						Skeleton: func() {
							buildScheduledSkeletonList(r, "scheduled-sk")
						},
						Content: func() {
							ui.Show(func() bool { return !hasTasksMemo.Get() }, func() {
								ui.Column().Key("scheduled-empty-state").Style(
									s.Width(s.Fill), s.Padding(64, 0), s.Align(s.Center), s.Gap(theme.Space2),
								).Children(func() {
									ui.Text(func() string { return st.readCopy().Empty }).Style(
										s.FontSize(theme.FontControl), s.LineHeight(1.5),
										s.TextColor(inkFaintCol), s.TextAlign(s.Center),
									)
									ui.Text(func() string { return st.readCopy().EmptyHint }).Style(
										s.FontSize(theme.FontControl), s.LineHeight(1.5),
										s.TextColor(inkFaintCol), s.TextAlign(s.Center),
									)
								})
							})

							ui.Show(hasTasksMemo, func() {
								ui.Column().Key("scheduled-list").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
									ui.For(taskIDsMemo, func(id string) string { return id }, func(taskID string) {
										if item, ok := st.taskByID(taskID); ok {
											buildTaskCard(r, st, item)
										}
									})
								})
							})
						},
					})
				})
			})
		})
	})

	// 3. 页内浮层：时间选择下拉弹层与删除确认弹窗按各自状态细粒度门控。
	buildTimeMenuOverlay(st)
	buildDeleteDialogOverlay(st)
}

func buildScheduledSkeletonList(r ui.Reader[theme.Palette], prefix string) {
	cardStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(
			s.Background(cur.Float.MixOklab(cur.Card, cur.DarkMix)),
			s.BorderColor(cur.LineSoft),
			s.Radius(cur.RCard),
		)
	})
	ui.Column().Key(prefix).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		for i := range 3 {
			ui.Column().Key(fmt.Sprintf("%s-card-%d", prefix, i)).Style(
				s.Width(s.Fill), s.Padding(theme.Space16, theme.Space20), s.Gap(theme.Space12),
				s.BorderWidth(1), cardStyle,
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-t-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(36 + float32(i)*8), Height: 16})
					ui.Spacer()
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-sw-%d", prefix, i), Shape: feedback.SkeletonPill, Width: s.Px(34), Height: 18})
				})
				feedback.SkeletonLines(fmt.Sprintf("%s-p-%d", prefix, i), 2, 12, 8)
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-sch-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Px(140), Height: 26, Radius: 6})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-tm-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Px(84), Height: 26, Radius: 6})
					ui.Spacer()
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-run-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Px(68), Height: 26, Radius: 6})
				})
			})
		}
	})
}

func buildHeaderAddButton(r ui.Reader[theme.Palette], st *pageState) {
	newLbl := func() string { return st.readCopy().NewBtn }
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
		Disabled:   st.creatingSig.Get,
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
		OnClick: st.createTask,
		Children: func(_ primitive.InteractiveState) {
			action.AnimatedIconGroup("scheduled-new-task-ico", icons.Plus, 12, s.Color{})
		},
	})
}

func buildErrorNotice(st *pageState) {
	ui.Show(func() bool { return st.errorBannerSig.Get() != "" }, func() {
		ui.Box().Style(s.Width(s.Fill), s.Margin(0, 0, theme.Space12, 0)).Children(func() {
			feedback.Banner(feedback.BannerSpec{
				Key:    "scheduled-error-banner",
				Tone:   feedback.BannerDanger,
				Icon:   icons.TriangleAlert,
				Detail: st.errorBannerSig.Get,
				Actions: func() {
					action.IconButton(action.IconSpec{
						Key:        "scheduled-error-dismiss",
						Icon:       icons.Close,
						Label:      func() string { return st.readCopy().DismissErrorLabel },
						Tooltip:    func() string { return st.readCopy().DismissErrorLabel },
						Size:       22,
						IconSize:   12,
						Tone:       action.IconToneGhost,
						ShrinkZero: true,
						OnClick:    func() { st.errorBannerSig.Set("") },
					})
				},
			})
		})
	})
}

func buildDeleteDialogOverlay(st *pageState) {
	type deleteDialogKey struct {
		taskID   string
		taskName string
		deleting bool
		en       bool
	}
	ui.DynamicOn(func() deleteDialogKey {
		p := st.confirmDeleteSig.Get()
		if p == nil {
			return deleteDialogKey{}
		}
		return deleteDialogKey{
			taskID:   p.taskID,
			taskName: p.taskName,
			deleting: st.deletingSig.Get(),
			en:       st.readCopy().English,
		}
	}, func(k deleteDialogKey) {
		if k.taskID == "" {
			return
		}
		cp := st.currentCopy()
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			BackdropKey:     "scheduled-delete-backdrop",
			DialogKey:       "scheduled-delete-confirm",
			Width:           400,
			BlockClose:      st.deletingSig.Get,
			Icon:            icons.TriangleAlert,
			IconSize:        20,
			Title:           cp.deleteConfirm(k.taskName),
			Detail:          cp.DeleteDetail,
			CancelKey:       "scheduled-delete-cancel",
			CancelLabel:     func() string { return cp.CancelBtn },
			CancelDisabled:  k.deleting,
			ConfirmKey:      "scheduled-delete-ok",
			ConfirmLabel:    cp.DeleteBtn,
			ConfirmTone:     overlay.DialogToneDanger,
			ConfirmDisabled: k.deleting,
			OnCancel: func() {
				if !st.deletingSig.Peek() {
					st.confirmDeleteSig.Set(nil)
				}
			},
			OnConfirm: st.confirmDeleteTask,
		})
	})
}
