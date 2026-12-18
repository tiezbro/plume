// panel_plan_detail_overview.go 提供统一计划节点详情的进度概览条、执行记录列表、全部步骤大纲、草案输入外壳与耗时格式化辅助。
package plan

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statewf "plume/internal/app/state/workflow"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const planActivityPreviewLimit = 6

func buildPlanProgressBanner(
	key string,
	rc planReactiveColors,
	snapMemo *ui.Memo[execStepSnap],
	zhFn func() bool,
) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Show(func() bool { return snapMemo.Get().fullGoal != "" }, func() {
			ui.Text(func() string { return snapMemo.Get().fullGoal }).Style(
				s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.LineHeight(1.48),
				s.TextColor(rc.ink), s.Width(s.Fill), s.MinWidth(0),
			)
		})
		ui.Show(func() bool { return snapMemo.Get().total > 0 }, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				// 3px 极简进度轨道（无外框，全完成转 Ok 绿）
				ui.Box().Key(key+"-track").Style(
					s.Width(s.Fill), s.Height(3), s.Radius(2), s.Overflow(s.Clip),
					s.Background(theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				).Children(func() {
					ui.Box().Key(key+"-fill").Style(
						s.Height(s.Fill), s.Radius(2),
						s.Width(func() s.Length {
							sn := snapMemo.Get()
							if sn.total <= 0 {
								return s.Percent(0)
							}
							pct := float32(sn.doneCount) * 100 / float32(sn.total)
							if pct > 100 {
								pct = 100
							}
							return s.Percent(pct)
						}),
						s.Background(theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color {
							sn := snapMemo.Get()
							if sn.failedCount > 0 {
								return cur.Danger
							}
							if sn.total > 0 && sn.doneCount >= sn.total {
								return cur.Ok
							}
							return cur.Accent
						})),
					)
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Text(func() string {
						sn := snapMemo.Get()
						if zhFn() {
							return fmt.Sprintf("已完成 %d / %d 步", sn.doneCount, sn.total)
						}
						return fmt.Sprintf("%d of %d completed", sn.doneCount, sn.total)
					}).Style(
						s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
						s.TextColor(rc.inkMuted), s.SingleLine(true),
					)
					ui.Show(func() bool { return snapMemo.Get().totalDoneSec > 0 }, func() {
						ui.Text(func() string {
							dur := formatPlanDuration(snapMemo.Get().totalDoneSec)
							if zhFn() {
								return "· 累计 " + dur
							}
							return "· " + dur
						}).Style(
							s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
							s.TextColor(rc.inkFaint), s.SingleLine(true),
						)
					})
					ui.Show(func() bool { return snapMemo.Get().failedCount > 0 }, func() {
						ui.Text(func() string {
							n := snapMemo.Get().failedCount
							if zhFn() {
								return fmt.Sprintf("· %d 步失败", n)
							}
							return fmt.Sprintf("· %d failed", n)
						}).Style(
							s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
							s.TextColor(rc.danger), s.SingleLine(true),
						)
					})
				})
			})
		})
	})
}

func planSubstepTaskTarget(sub statewf.TodoSubstepMeta) string {
	if sub.Kind != "agent" {
		return ""
	}
	if id := strings.TrimSpace(sub.ID); id != "" && !strings.HasPrefix(id, "lit-") {
		return id
	}
	return strings.TrimSpace(sub.Target)
}

func buildPlanStepActivitySection(
	key string,
	rc planReactiveColors,
	subs []statewf.TodoSubstepMeta,
	showAllSig *ui.Signal[bool],
	msgsFn func() locales.Messages,
	zhFn func() bool,
	onOpenFile func(string),
	onOpenTask func(string),
) {
	showAll := showAllSig.Peek()
	visible := subs
	if !showAll && len(visible) > planActivityPreviewLimit {
		visible = visible[:planActivityPreviewLimit]
	}
	planSectionHeading(func() string {
		if zhFn() {
			return "执行记录"
		}
		return "Activity"
	}, fmt.Sprintf("%d", len(subs)), nil)

	subDupKey := func(sub statewf.TodoSubstepMeta) string {
		return sub.Kind + "\x00" + strings.TrimSpace(sub.Target) + "\x00" + strings.TrimSpace(sub.Literal)
	}
	subCounts := make(map[string]int, len(subs))
	for _, sItem := range subs {
		subCounts[subDupKey(sItem)]++
	}
	subSeen := make(map[string]int, len(subCounts))

	ui.Column().Key(key+"-list").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for idx, raw := range visible {
			sub := raw
			dk := subDupKey(sub)
			subSeen[dk]++
			occIdx, dupTotal := subSeen[dk], subCounts[dk]
			textFn := func() string { return formatPlanSubstepLabel(sub, msgsFn()) }
			fp := strings.TrimSpace(sub.FilePath)
			taskTarget := planSubstepTaskTarget(sub)
			var onClick func()
			var tipFn func() string
			switch {
			case taskTarget != "" && onOpenTask != nil:
				target := taskTarget
				onClick = func() { onOpenTask(target) }
				tipFn = func() string { return msgsFn().PlanNodeOpenSubagent() }
			case fp != "" && onOpenFile != nil:
				target := fp
				onClick = func() { onOpenFile(target) }
				tipFn = func() string { return target }
			}
			clickable := onClick != nil
			rowKey := fmt.Sprintf("%s-%d", key, idx)

			rowContent := func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
					ui.Icon(planSubstepIcon(sub.Kind)).Style(
						s.Width(13), s.Height(13), s.NoShrink(true),
						s.TextColor(theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color {
							switch sub.State {
							case statewf.TodoSubstepFailed:
								return cur.Danger
							case statewf.TodoSubstepRunning:
								return cur.Accent
							default:
								return cur.InkFaint
							}
						})),
					)
					ui.Text(textFn).Style(
						s.FontSize(theme.FontCaption), s.SingleLine(true), s.Ellipsis("…"),
						s.Grow(1), s.MinWidth(0),
						s.TextColor(theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color {
							if sub.State == statewf.TodoSubstepFailed {
								return cur.Danger
							}
							if clickable {
								return cur.Ink
							}
							return cur.InkMuted
						})),
					)
					metaTxt := formatPlanDuration(sub.DurationSec)
					if dupTotal > 1 {
						if metaTxt != "" {
							metaTxt = fmt.Sprintf("#%d · %s", occIdx, metaTxt)
						} else {
							metaTxt = fmt.Sprintf("#%d", occIdx)
						}
					}
					if metaTxt != "" {
						ui.Text(metaTxt).Style(
							s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
							s.TextColor(rc.inkFaint), s.SingleLine(true), s.NoShrink(true),
						)
					}
					if clickable {
						ui.Icon(icons.Chevron).Style(
							s.Width(11), s.Height(11), s.TextColor(rc.inkFaint), s.NoShrink(true),
						)
					}
				})
			}

			if clickable {
				action.RowSurface(primitive.ClickableBoxSpec{
					Key:       rowKey,
					Label:     textFn,
					Tooltip:   tipFn,
					Tone:      primitive.ToneGhost,
					Radius:    primitive.RadiusXS,
					MinHeight: 26,
					Padding:   s.Padding(3, 6),
					OnClick:   onClick,
					Children:  func(primitive.InteractiveState) { rowContent() },
				})
			} else {
				ui.Box().Key(rowKey).Style(
					s.Width(s.Fill), s.MinHeight(24), s.Padding(2, 6), s.Align(s.Center),
				).Children(rowContent)
			}
		}

		if len(subs) > planActivityPreviewLimit {
			rem := len(subs) - planActivityPreviewLimit
			toggleLbl := func() string {
				if showAll {
					if zhFn() {
						return "收起"
					}
					return "Show less"
				}
				if zhFn() {
					return fmt.Sprintf("展开其余 %d 条记录", rem)
				}
				return fmt.Sprintf("Show %d more", rem)
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     key + "-more",
				Label:   toggleLbl,
				Tone:    primitive.ToneGhost,
				Radius:  primitive.RadiusXS,
				Height:  24,
				Padding: s.Padding(0, 6),
				Align:   s.Center,
				OnClick: func() { showAllSig.Set(!showAllSig.Peek()) },
				Children: func(primitive.InteractiveState) {
					ui.Text(toggleLbl).Style(
						s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
						s.TextColor(rc.inkMuted), s.SingleLine(true),
					)
				},
			})
		}
	})
}

func buildPlanEmptyStepHint(
	key string,
	rc planReactiveColors,
	snapMemo *ui.Memo[execStepSnap],
	zhFn func() bool,
) {
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		theme.StyleOf(rc.pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(cur.CardHover.Alpha(0.65)))
		}),
	).Children(func() {
		ui.Icon(icons.Info).Style(s.Width(13), s.Height(13), s.TextColor(rc.inkFaint), s.NoShrink(true))
		ui.Text(func() string {
			st := effectiveStepStatus(snapMemo.Get().phase, snapMemo.Get().step.State)
			if zhFn() {
				switch st {
				case corewf.TodoInProgress:
					return "正在推进该步骤，操作记录与产出文件将实时同步至此。"
				case corewf.TodoCompleted:
					return "该步骤已完成，可在下方大纲切换查看其他步骤的执行详情。"
				case corewf.TodoSkipped:
					return "该步骤已跳过。"
				default:
					return "该步骤尚未开始执行，完成后将自动汇总操作记录、摘要与产出文件。"
				}
			}
			switch st {
			case corewf.TodoInProgress:
				return "In progress — activity and modified files will appear here."
			case corewf.TodoCompleted:
				return "Step completed. Select any step below to inspect its details."
			case corewf.TodoSkipped:
				return "This step was skipped."
			default:
				return "Pending — activity, summary, and files will appear once executed."
			}
		}).Style(
			s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(rc.inkMuted), s.Grow(1), s.MinWidth(0),
		)
	})
}

func buildPlanAllStepsOutline(
	key string,
	rc planReactiveColors,
	snapMemo *ui.Memo[execStepSnap],
	zhFn func() bool,
	reducedFn func() bool,
	onSelect func(string),
) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
		ui.Text(func() string {
			if zhFn() {
				return "全部步骤"
			}
			return "All Steps"
		}).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
			s.TextColor(rc.inkMuted),
		)
		ui.Text(func() string { return fmt.Sprintf("%d", len(snapMemo.Get().outline)) }).Style(
			s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.FontWeight(theme.WeightMedium), s.Padding(1, 6), s.SingleLine(true), s.NoShrink(true),
			theme.StyleOf(rc.pal, func(cur theme.Palette) s.Attr {
				fg := cur.Ink.Alpha(theme.Lerp(0.58, 0.78, cur.DarkMix))
				return s.Of(s.TextColor(fg), s.Radius(999), s.Background(cur.Elevated))
			}),
		)
	})

	outlineIDsMemo := ui.NewMemoFunc(func() []string {
		steps := snapMemo.Get().outline
		ids := make([]string, len(steps))
		for i, st := range steps {
			ids[i] = st.id
		}
		return ids
	}, slices.Equal)

	type outlineRowSnap struct {
		idx    int
		step   execOutlineStep
		active bool
	}

	// 按 step.id 稳定挂载每一行，避免状态/耗时刷新时重建行节点导致悬停 hover 态闪灭。
	ui.Column().Key(key+"-list").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.For(outlineIDsMemo, func(id string) string { return id }, func(itemID string) {
			rowMemo := ui.NewMemo(func() outlineRowSnap {
				sn := snapMemo.Get()
				for i, st := range sn.outline {
					if st.id == itemID {
						return outlineRowSnap{idx: i, step: st, active: st.id == sn.step.ID}
					}
				}
				return outlineRowSnap{step: execOutlineStep{id: itemID}}
			})
			rowKey := fmt.Sprintf("%s-step-%s", key, itemID)
			var onClick func()
			if onSelect != nil {
				targetID := itemID
				onClick = func() { onSelect(targetID) }
			}
			action.RowSurface(primitive.ClickableBoxSpec{
				Key:       rowKey,
				Label:     func() string { return rowMemo.Get().step.title },
				Tone:      primitive.ToneBare,
				Radius:    primitive.RadiusSM,
				MinHeight: 30,
				Padding:   s.Padding(5, 8),
				ExtraStyle: []s.Attr{
					theme.StyleOf(rc.pal, func(cur theme.Palette) s.Attr {
						bg := s.Transparent
						if rowMemo.Get().active {
							bg = cur.Accent.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix))
						}
						return s.Of(
							s.Radius(cur.RSM), s.Background(bg),
							s.Hover(s.Background(cur.CardHover)),
							s.Pressed(s.Background(cur.Elevated)),
							theme.HoverAttr(cur.Animating),
						)
					}),
				},
				OnClick: onClick,
				Children: func(primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
						ui.Box().Style(
							s.Width(2), s.Height(14), s.Radius(1), s.NoShrink(true),
							s.Background(theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color {
								if rowMemo.Get().active {
									return cur.Accent
								}
								return s.Transparent
							})),
						)
						planStatusGlyph(rowKey+"-st", func() corewf.TodoStatus { return rowMemo.Get().step.state }, reducedFn)
						ui.Text(func() string { return fmt.Sprintf("%02d", rowMemo.Get().idx+1) }).Style(
							s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
							s.TextColor(rc.inkFaint), s.SingleLine(true), s.NoShrink(true),
						)
						ui.Text(func() string { return rowMemo.Get().step.title }).Style(
							s.FontSize(theme.FontCaption),
							s.FontWeight(func() s.Weight {
								rs := rowMemo.Get()
								if rs.active || rs.step.state == corewf.TodoInProgress {
									return theme.WeightMedium
								}
								return theme.WeightRegular
							}),
							s.TextColor(theme.ColorOf(rc.pal, func(cur theme.Palette) s.Color {
								rs := rowMemo.Get()
								if rs.active || rs.step.state == corewf.TodoInProgress {
									return cur.Ink
								}
								if rs.step.state == corewf.TodoCompleted || rs.step.state == corewf.TodoSkipped {
									return cur.InkMuted
								}
								return cur.Ink.Alpha(0.88)
							})),
							s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
						)
						ui.Show(func() bool { return formatPlanDuration(rowMemo.Get().step.durationSec) != "" }, func() {
							ui.Text(func() string { return formatPlanDuration(rowMemo.Get().step.durationSec) }).Style(
								s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
								s.TextColor(rc.inkFaint), s.SingleLine(true), s.NoShrink(true),
							)
						})
					})
				},
			})
		})
	})
}

func planSubstepIcon(kind string) *ui.SVG {
	switch kind {
	case "create":
		return icons.FilePlus
	case "edit":
		return icons.Pencil
	case "read":
		return icons.FileText
	case "search":
		return icons.Search
	case "run":
		return icons.Terminal
	case "test":
		return icons.FlaskConical
	case "agent":
		return icons.Bot
	case "web":
		return icons.Globe
	default:
		return icons.Wrench
	}
}

func formatPlanSubstepLabel(sub statewf.TodoSubstepMeta, m locales.Messages) string {
	if sub.Literal != "" {
		return sub.Literal
	}
	tgt := strings.TrimSpace(sub.Target)
	if statewf.HasSubstepVerbPrefix(sub.Kind, tgt) {
		return tgt
	}
	switch sub.Kind {
	case "agent":
		if tgt == "" {
			return m.TodoSubstepAgentDefault()
		}
		return m.TodoSubstepAgent(tgt)
	case "test":
		return m.TodoSubstepTest(tgt)
	case "web":
		return m.TodoSubstepWeb(tgt)
	case "read":
		return m.TodoSubstepRead(tgt)
	case "create":
		return m.TodoSubstepCreate(tgt)
	case "edit":
		return m.TodoSubstepEdit(tgt)
	case "search":
		return m.TodoSubstepSearch(tgt)
	case "run":
		return m.TodoSubstepRun(tgt)
	default:
		return tgt
	}
}

func buildDraftModeTab(key string, labelFn func() string, activeFn func() bool, onClick func()) {
	pal := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusXS,
		Height:     theme.HeightXS,
		Padding:    s.Padding(0, 8),
		Align:      s.Center,
		Justify:    s.Center,
		ShrinkZero: true,
		ExtraStyle: []s.Attr{
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if activeFn() {
					return s.Of(
						s.Radius(cur.RXS), s.Background(cur.Float), s.TextColor(cur.Ink),
						s.BorderWidth(1), s.BorderColor(cur.LineSoft), theme.HoverAttr(cur.Animating),
					)
				}
				return s.Of(
					s.Radius(cur.RXS), s.Background(s.Transparent), s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: onClick,
		Children: func(primitive.InteractiveState) {
			ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.SingleLine(true))
		},
	})
}

func buildDraftInputShell(pal ui.Reader[theme.Palette], padY, padX float32, child func()) {
	ui.Box().Style(
		s.Grow(1), s.MinWidth(0), s.Width(s.Fill), s.Padding(padY, padX), s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RSM), s.Background(cur.Input), s.BorderColor(cur.Line),
				s.FocusWithin(s.BorderColor(cur.Accent)), theme.HoverAttr(cur.Animating),
			)
		}),
	).Children(child)
}

func formatPlanDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	mins, rem := sec/60, sec%60
	if mins < 60 {
		if rem == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, rem)
	}
	return fmt.Sprintf("%dh %02dm", mins/60, mins%60)
}
