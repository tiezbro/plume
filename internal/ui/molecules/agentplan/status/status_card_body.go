// status_card_body.go 渲染正上方锚定极简子智能体列表浮层：
// 运行中/等待审批子智能体稳定置顶，右侧呈现柔和呼吸强调色状态点与紧凑等宽耗时/运行标识；
// 已完成/失败/停止条目置于下方并以低对比度弱态图标克制区分，点击直达右侧子 Agent 详情并收起。
package status

import (
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	minimalPopoverRowH     float32 = 34
	minimalPopoverListMaxH float32 = 252
	runningPulsePeriodMs   float64 = 1600.0
)

func isActiveAgentItem(it AgentItem) bool {
	if it.State == StateWorking || it.State == StateNeedsInput || it.NeedsInput {
		return true
	}
	st := mascot.NormalizeState(it.MascotState)
	return st == mascot.StateThinking || st == mascot.StateWriting || st == mascot.StateListening
}

// orderedAgentItemIDs 将正在运行/等待输入的子智能体稳定排在列表顶部，已完结条目排在下方，各自保持原有相对顺序。
func orderedAgentItemIDs(items []AgentItem) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if isActiveAgentItem(it) {
			ids = append(ids, it.ID)
		}
	}
	for _, it := range items {
		if !isActiveAgentItem(it) {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

func buildMinimalPopoverBody(
	key string,
	pal ui.Reader[theme.Palette],
	snapMemo *ui.Memo[Snapshot],
	scrollSt *ui.ScrollState,
	readReduced func() bool,
	paused bool,
	labels labelSource,
	onSelect func(id string),
) {
	itemIDsMemo := ui.NewMemoFunc(func() []string {
		return orderedAgentItemIDs(snapMemo.Get().Items)
	}, slices.Equal)

	maxHAttr := func() s.Attr {
		mh := snapMemo.Get().ListMaxHeight
		if mh <= 0 || mh > minimalPopoverListMaxH {
			mh = minimalPopoverListMaxH
		}
		return s.MaxHeight(mh)
	}
	scopedPal, hasScoped := theme.Scoped()
	showBottomFade := ui.NewMemo(func() bool {
		maxY := scrollSt.MaxY()
		return maxY > 2 && maxY-scrollSt.Y() > 2
	})

	ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(6, 5, 5, 5), s.Gap(2)).Children(func() {
		titleStyle := s.Of(
			s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.Padding(2, 8, 3, 8), s.SingleLine(true),
		)
		ui.Show(func() bool { return labels.read().HeaderTitle != "" }, func() {
			ui.Text(func() string { return labels.read().HeaderTitle }).Key(key + "-title").Style(titleStyle)
		})

		ui.Box().Key(key+"-box").Style(s.Width(s.Fill), s.Dynamic(maxHAttr)).Children(func() {
			wrap := layout.NativeScroll(key+"-scroll", scrollSt, layout.NativeScrollOptions{
				FitContent: true, GuardNested: true, TopInset: 2, BottomInset: func() float32 { return 2 },
				OnScrollElement: func(sc ui.Element) { sc.Style(s.Dynamic(maxHAttr)) },
			}, func() {
				ui.Column().Key(key+"-items").Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
					ui.For(itemIDsMemo, func(id string) string { return id }, func(itemID string) {
						itemMemo := ui.NewMemoFunc(func() AgentItem {
							for _, it := range snapMemo.Get().Items {
								if it.ID == itemID {
									return it
								}
							}
							return AgentItem{ID: itemID}
						}, agentItemEqual)
						renderRow := func() {
							buildMinimalAgentRow(key+"-row-"+itemID, itemID, pal, itemMemo, readReduced, paused, labels, onSelect)
						}
						if hasScoped {
							theme.With(scopedPal, renderRow)
							return
						}
						renderRow()
					})
				})
			})
			wrap.Style(s.Dynamic(maxHAttr))

			// 仅当超出上限可滚动且未触底时叠加 18px 纯 GPU 柔和底渐隐（零 Element.Mask）。
			ui.Show(showBottomFade, func() {
				fadeBox := ui.Box().Key(key+"-fade-bot").Style(
					s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(18), s.ZIndex(8),
				).IgnoreInput(true)
				fadeBox.Draw(func(painter *ui.Painter, r ui.Rect) {
					painter.FillGradient(r, layout.EdgeFadeGradient(pal.Peek().Float, 0), 0)
				})
				theme.RepaintOn(fadeBox, pal)
			})
		})
	})
}

func buildMinimalAgentRow(
	rowKey, itemID string,
	pal ui.Reader[theme.Palette],
	itemMemo *ui.Memo[AgentItem],
	readReduced func() bool,
	paused bool,
	labels labelSource,
	onSelect func(id string),
) {
	scopedPal, hasScoped := theme.Scoped()
	rowHover := ui.NewSignal(false)
	activeMemo := ui.NewMemo(func() bool { return isActiveAgentItem(itemMemo.Get()) })

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        rowKey,
		Tone:       primitive.ToneGhost,
		Radius:     primitive.RadiusSM,
		Height:     minimalPopoverRowH,
		FillWidth:  true,
		ShrinkZero: true,
		Padding:    s.Padding(0, 8),
		Role:       ui.RoleButton,
		Selected:   func() bool { return itemMemo.Get().Selected },
		Label: func() string {
			it := itemMemo.Get()
			if it.Title != "" {
				return it.Title
			}
			return it.ID
		},
		OnHover: rowHover.Set,
		OnClick: func() {
			if onSelect != nil {
				onSelect(itemID)
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.DynamicOn(func() [2]string {
					it := itemMemo.Get()
					col := string(it.Avatar.Color)
					if col == "" {
						col = "blue"
					}
					return [2]string{col, string(resolveMascotVariant(it.Variant, it.Avatar))}
				}, func(mk [2]string) {
					render := func() {
						buildAvatarMascotRow(rowKey+"-mascot-"+mk[1]+"-"+mk[0], display.Avatar{Color: display.AvatarColor(mk[0])}, mk[1], func() mascot.State {
							return mascot.NormalizeState(itemMemo.Get().MascotState)
						}, rowHover, paused)
					}
					if hasScoped {
						theme.With(scopedPal, render)
						return
					}
					render()
				})

				ui.Text(func() string {
					it := itemMemo.Get()
					if it.Title != "" {
						return it.Title
					}
					return it.ID
				}).Style(
					s.FontSize(theme.FontCaption),
					s.FontWeight(func() s.Weight {
						if activeMemo.Get() {
							return theme.WeightMedium
						}
						return theme.WeightRegular
					}),
					s.TextColor(func() s.Color {
						cur := pal.Get()
						if activeMemo.Get() || itemMemo.Get().Selected {
							return cur.Ink
						}
						return cur.InkMuted
					}),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)

				buildMinimalAgentRowStateBadge(rowKey+"-state", pal, itemMemo, readReduced, paused, labels)
			})
		},
	})
}

func buildMinimalAgentRowStateBadge(
	key string,
	pal ui.Reader[theme.Palette],
	itemMemo *ui.Memo[AgentItem],
	readReduced func() bool,
	paused bool,
	labels labelSource,
) {
	stateKindMemo := ui.NewMemo(func() State {
		it := itemMemo.Get()
		if it.NeedsInput || it.State == StateNeedsInput {
			return StateNeedsInput
		}
		if isActiveAgentItem(it) {
			return StateWorking
		}
		return it.State
	})

	ui.Row().Key(key).Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
		ui.DynamicOn(stateKindMemo.Get, func(st State) {
			switch st {
			case StateWorking:
				buildRunningPulseDot(key+"-dot", pal, readReduced, paused, false)
				ui.Text(func() string {
					if el := itemMemo.Get().Elapsed; el != "" {
						return el
					}
					return labels.read().RunningLabel
				}).Key(key+"-run-txt").Style(
					s.FontSize(theme.FontMicro), s.FontFeatures("tnum"),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					s.SingleLine(true), s.NoShrink(true),
				)
			case StateNeedsInput:
				buildRunningPulseDot(key+"-wait-dot", pal, readReduced, paused, true)
				ui.Show(func() bool { return itemMemo.Get().StatusBadge != "" }, func() {
					ui.Text(func() string { return itemMemo.Get().StatusBadge }).Style(
						s.FontSize(theme.FontMicro),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })),
						s.SingleLine(true), s.NoShrink(true),
					)
				})
			case StateDone:
				ui.Icon(icons.Check).Key(key+"-done").Style(
					s.Width(12), s.Height(12), s.NoShrink(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ok.Alpha(0.75) })),
				)
			case StateFailed:
				ui.Icon(icons.CircleAlert).Key(key+"-fail").Style(
					s.Width(12), s.Height(12), s.NoShrink(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger.Alpha(0.82) })),
				)
			default:
				ui.Icon(icons.Pause).Key(key+"-paused").Style(
					s.Width(11), s.Height(11), s.NoShrink(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			}
		})
	})
}

func buildRunningPulseDot(key string, pal ui.Reader[theme.Palette], readReduced func() bool, paused, warning bool) {
	curReduced := readReduced != nil && ui.Untrack(readReduced)
	dot := ui.Box().Key(key).Style(s.Width(8), s.Height(8), s.NoShrink(true))
	_, isScoped := theme.Scoped()
	if readReduced != nil && !isScoped {
		ui.Watch(readReduced, func(next, _ bool) {
			curReduced = next
			dot.Repaint()
		})
	}
	theme.RepaintOn(dot, pal)
	dot.Draw(func(painter *ui.Painter, r ui.Rect) {
		cur := pal.Peek()
		baseCol := cur.Accent
		if warning {
			baseCol = cur.Warning
		}
		alpha := float32(0.85)
		haloAlpha := float32(0)
		if !paused && !curReduced && !cur.Reduced {
			painter.AnimationFrameRate(30)
			ms := math.Mod(float64(painter.Now().UnixMilli()), runningPulsePeriodMs)
			if ms < 0 {
				ms += runningPulsePeriodMs
			}
			wave := float32(0.5 + 0.5*math.Sin(2*math.Pi*ms/runningPulsePeriodMs))
			alpha = 0.58 + 0.42*wave
			haloAlpha = 0.24 * wave
		}
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		if haloAlpha > 0.01 {
			hr := float32(3.8)
			painter.Fill(ui.Rect{X: cx - hr, Y: cy - hr, W: hr * 2, H: hr * 2}, baseCol.Alpha(haloAlpha), hr)
		}
		cr := float32(2.4)
		painter.Fill(ui.Rect{X: cx - cr, Y: cy - cr, W: cr * 2, H: cr * 2}, baseCol.Alpha(alpha), cr)
	})
}
