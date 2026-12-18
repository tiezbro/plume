// plan_step_row.go 实现按 step.ID 稳定挂载的全生命周期步骤行（Draft ↔ Running/Paused/Done 原地零重建变形）：
// 左侧 16px 槽位（Draft 6 点拖拽手柄 ⋮⋮ ↔ Exec 6 态矢量图形 180ms 错峰交叉淡变）、
// 中间内容列（Draft 原地改名/Suggested 34ms 流现 ↔ Exec 单行安全截断扫光标题 + 模型微标徽章）、
// 右侧辅助列（Draft 详情指示+悬停删步 × ↔ Exec 紧凑 tnum 耗时 + 悬停 120ms 轻引导箭头）、
// 全生命周期 SelectedStepID 选中高亮、拖拽 260ms 临界阻尼让位/投放指示线与 1.8s 浅光洗入。
package agentplan

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const planHighlightDuration = 1700 * time.Millisecond

type stepRowArgs struct {
	cardKey         string
	stepID          string
	pal             ui.Reader[theme.Palette]
	readStep        func() Step
	indexFn         func() int
	selectedIDFn    func() string
	isDraftMemo     *ui.Memo[bool]
	morphAnim       *ui.Animated
	ctrl            *draftController
	openSig         *ui.Signal[bool]
	compactFn       func() bool
	reducedFn       func() bool
	isDynamicInsert bool
	isNewSuggested  bool
	labels          labelSource
	hooks           Hooks
	callbacks       Callbacks
}

func buildPlanStepRow(args stepRowArgs) {
	reducedInit := args.reducedFn != nil && ui.Untrack(args.reducedFn)
	liveSlide := (args.isDynamicInsert || args.isNewSuggested) && !reducedInit
	rowKey := args.cardKey + "-step-" + args.stepID
	if liveSlide {
		display.RevealEntrance(rowKey+"-enter", true, false, func() {
			buildPlanStepRowInner(args, rowKey, stepRowMotionOpts{
				playGlow:        true,
				streamSuggested: args.isNewSuggested,
			})
		})
		return
	}
	buildPlanStepRowInner(args, rowKey, stepRowMotionOpts{
		playGlow:        args.isNewSuggested && !reducedInit,
		streamSuggested: args.isNewSuggested,
	})
}

type stepRowMotionOpts struct {
	playGlow        bool
	streamSuggested bool
}

type planStepRowMemos struct {
	state      *ui.Memo[StepState]
	title      *ui.Memo[string]
	dur        *ui.Memo[string]
	suggested  *ui.Memo[bool]
	hasDetail  *ui.Memo[bool]
	isSelected *ui.Memo[bool]
	badge      *ui.Memo[string]
	isFailed   *ui.Memo[bool]
	errMsg     *ui.Memo[string]
	revealer   suggestedRevealer
	visTitle   *ui.Memo[string]
}

func buildPlanStepRowMemos(args stepRowArgs, streamSuggested bool, readReduced func() bool) planStepRowMemos {
	stateMemo := ui.NewMemo(func() StepState { return args.readStep().State })
	titleMemo := ui.NewMemo(func() string { return args.readStep().Title })
	revealer := newSuggestedRevealer(titleMemo, streamSuggested, readReduced)
	return planStepRowMemos{
		state:     stateMemo,
		title:     titleMemo,
		dur:       ui.NewMemo(func() string { return FormatDuration(args.readStep().DurationSec) }),
		suggested: ui.NewMemo(func() bool { return args.readStep().Suggested }),
		hasDetail: ui.NewMemo(func() bool { return args.readStep().HasDetail }),
		isSelected: ui.NewMemo(func() bool {
			if args.selectedIDFn == nil {
				return false
			}
			sel := args.selectedIDFn()
			return sel != "" && sel == args.stepID
		}),
		badge: ui.NewMemo(func() string {
			st := args.readStep()
			if st.Note != "" {
				return st.Note
			}
			if st.Suggested && args.isDraftMemo.Get() {
				return args.labels.read().SuggestedBadge
			}
			if st.AddedByAgent {
				return args.labels.read().AddedByAgent
			}
			return ""
		}),
		isFailed: ui.NewMemo(func() bool {
			return !args.isDraftMemo.Get() && stateMemo.Get() == StepFailed
		}),
		errMsg:   ui.NewMemo(func() string { return args.readStep().Error }),
		revealer: revealer,
		visTitle: ui.NewMemo(func() string {
			if args.isDraftMemo.Get() && revealer.streaming() {
				return revealer.shownText()
			}
			return titleMemo.Get()
		}),
	}
}

func attachStepRowDragShift(args stepRowArgs, readReduced func() bool) *ui.Animated {
	// 拖拽让位 260ms 临界阻尼弹簧位移（拖拽结束瞬归 0 与数据重排无缝落位，严禁回弹）。
	shiftSpring := ui.Animation{
		Spring:    ui.SpringOptions{Duration: planProgressSpringDur, Bounce: 0},
		NonMotion: true,
	}
	shiftAnim := ui.NewAnimated(float32(0), shiftSpring)
	if args.ctrl == nil {
		return shiftAnim
	}
	type shiftSample struct {
		active string
		shift  float32
	}
	ui.Watch(func() shiftSample {
		return shiftSample{
			active: args.ctrl.activeID.Get(),
			shift:  args.ctrl.shiftOffsetFor(args.stepID, args.indexFn()),
		}
	}, func(next, _ shiftSample) {
		if next.active == "" || readReduced() {
			shiftAnim.Jump(0)
			return
		}
		shiftAnim.Animate(next.shift, shiftSpring)
	})
	return shiftAnim
}

func attachStepRowOverlays(row ui.Element, args stepRowArgs, mot stepRowMotionOpts) {
	pal := args.pal
	needRepaint := false
	if mot.playGlow {
		// 1.8s Suggested 渐消洗入 / 1.7s AddedByAgent 强调微光（纯 GPU Draw，停稳 0 重绘）。
		glowDur := planHighlightDuration
		if mot.streamSuggested {
			glowDur = planSuggestedWashDuration
		}
		glowSpec := ui.Animation{Duration: glowDur, Ease: ui.Linear, NonMotion: true}
		glowAnim := ui.NewAnimated(float32(0), glowSpec)
		glowAnim.Animate(1, glowSpec)
		needRepaint = true
		row.Draw(func(painter *ui.Painter, r ui.Rect) {
			u := glowAnim.Peek()
			if u <= 0.001 || u >= 0.999 {
				return
			}
			cur := pal.Peek()
			washPeak := theme.Lerp(0.11, 0.16, cur.DarkMix)
			if !mot.streamSuggested {
				washPeak = 0.09
			}
			var alpha float32
			if u < 0.14 {
				alpha = u / 0.14
			} else {
				rem := 1 - (u-0.14)/0.86
				alpha = rem * rem
			}
			if alpha > 0.005 {
				painter.Fill(r, cur.Accent.Alpha(washPeak*alpha), cur.RSM)
			}
		})
		ui.Watch(glowAnim.Get, func(_, _ float32) { row.Repaint() })
	}

	// 拖拽投放指示线（纯 GPU DrawOver，0 布局抖动）。
	curDropEdge := 0
	if args.ctrl != nil {
		needRepaint = true
		ui.Watch(func() int {
			return args.ctrl.dropIndicatorEdge(args.stepID, args.indexFn())
		}, func(next, _ int) {
			curDropEdge = next
			row.Repaint()
		})
		row.DrawOver(func(painter *ui.Painter, r ui.Rect) {
			if curDropEdge == 0 || r.W <= 8 {
				return
			}
			accent := pal.Peek().Accent
			lineY := r.Y - 2
			if curDropEdge > 0 {
				lineY = r.Y + r.H + 1
			}
			painter.Fill(ui.Rect{X: r.X + 4, Y: lineY, W: r.W - 8, H: 2}, accent, 1)
			painter.Fill(ui.Rect{X: r.X + 1, Y: lineY - 1.5, W: 5, H: 5}, accent, 2.5)
		})
	}
	if needRepaint {
		theme.RepaintOn(row, pal)
	}
}

func buildStepRowExecTrailing(
	rowKey string, args stepRowArgs, m planStepRowMemos,
	hoveredSig *ui.Signal[bool], readReduced func() bool, faintCol func() s.Color,
) {
	pal := args.pal
	ui.Show(func() bool { return m.dur.Get() != "" }, func() {
		ui.Text(m.dur).Key(rowKey+"-dur").Style(
			s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
				return cur.Ink.Alpha(theme.Lerp(0.50, 0.70, cur.DarkMix))
			})),
			s.SingleLine(true), s.Shrink(0),
		)
	})
	if args.callbacks.OnSelectStep != nil {
		chevAlpha := theme.AnimateToOrJump(func() float32 {
			if hoveredSig.Get() || m.isSelected.Get() {
				return 1
			}
			return 0
		}, ui.Animation{Duration: 120 * time.Millisecond, Ease: theme.EasePlumeOut, NonMotion: true}, readReduced)
		ui.Icon(icons.Chevron).Key(rowKey+"-detail-chev").Style(
			s.Width(11.5), s.Height(11.5), s.NoShrink(true),
			s.TextColor(faintCol), ui.LiveOpacity(chevAlpha),
		)
	}
}

func buildPlanStepRowInner(args stepRowArgs, rowKey string, mot stepRowMotionOpts) {
	pal, labels := args.pal, args.labels
	withScope := theme.CaptureScope()
	readReduced := func() bool { return args.reducedFn != nil && args.reducedFn() }
	openFn := func() bool { return args.openSig == nil || args.openSig.Get() }

	hoveredSig := ui.NewSignal(false)
	// Draft ↔ Exec 原地变形切换时清零悬停态，避免鼠标未派发 leave 导致首帧残留行尾引导箭头与浅灰底。
	firstDraftHover := true
	ui.Watch(args.isDraftMemo.Get, func(nowDraft, wasDraft bool) {
		if firstDraftHover {
			firstDraftHover = false
			return
		}
		if nowDraft != wasDraft && hoveredSig.Peek() {
			hoveredSig.Set(false)
		}
	})
	m := buildPlanStepRowMemos(args, mot.streamSuggested, readReduced)
	shiftAnim := attachStepRowDragShift(args, readReduced)
	isDraggingMe := func() bool {
		return args.ctrl != nil && args.ctrl.activeID.Get() == args.stepID
	}

	var rowEl ui.Element
	row := ui.Column().Key(rowKey).Ref(&rowEl).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Gap(2),
		s.Radius(func() float32 { return pal.Get().RSM }),
		s.BorderWidth(func() float32 {
			if isDraggingMe() {
				return 1
			}
			return 0
		}),
		s.BorderColor(func() s.Color {
			if isDraggingMe() {
				return pal.Get().LineFloat
			}
			return s.Transparent
		}),
		s.Background(func() s.Color {
			if isDraggingMe() {
				return pal.Get().Elevated
			}
			return s.Transparent
		}),
		s.ZIndex(func() int {
			if isDraggingMe() {
				return 10
			}
			return 0
		}),
		ui.LivePose(func() s.Transform {
			if isDraggingMe() {
				return s.Transform{Y: args.ctrl.dragDeltaY.Get()}
			}
			if dy := shiftAnim.Get(); dy > 0.25 || dy < -0.25 {
				return s.Transform{Y: dy}
			}
			return s.Transform{}
		}),
		theme.HoverOf(pal),
	)
	if args.ctrl != nil {
		args.ctrl.registerRow(args.stepID, rowEl)
		ui.OnCleanup(func() { args.ctrl.unregisterRow(args.stepID) })
	}
	attachStepRowOverlays(row, args, mot)

	// 计算本行错峰交叉淡变进度（0 = Draft 手柄，1 = Exec 状态环；相邻行 16ms 瀑布微错峰）。
	localMorphFn := func() float32 {
		raw := args.morphAnim.Get()
		if raw <= 0.001 {
			return 0
		}
		if raw >= 0.999 {
			return 1
		}
		delay := min(float32(0.28), float32(max(0, args.indexFn()))*0.055)
		if raw <= delay {
			return 0
		}
		return min(float32(1), (raw-delay)/(1-delay))
	}
	faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })

	row.Children(func() {
		// 回归 Arc Agent Plan 极简无框行：常态纯底零边框，Hover 与选中态仅于单行标题施加极克制中性浅灰底，绝不包蓝框。
		headerWrap := ui.Box().Style(
			s.Width(s.Fill), s.Padding(5, 6),
			s.Radius(func() float32 { return pal.Get().RSM }),
			s.Background(func() s.Color {
				if isDraggingMe() {
					return s.Transparent
				}
				cur := pal.Get()
				if m.isSelected.Get() {
					return cur.CardHover.Alpha(theme.Lerp(0.85, 0.90, cur.DarkMix))
				}
				if hoveredSig.Get() {
					return cur.CardHover.Alpha(theme.Lerp(0.55, 0.65, cur.DarkMix))
				}
				return s.Transparent
			}),
			theme.HoverOf(pal),
		)
		headerWrap.OnHover(hoveredSig.Set)
		headerWrap.Children(func() {
			// 底层点击热区：用户主动点击步骤时直达右侧计划面板并高亮对应步骤（零行内抽屉折叠）。
			buildRowSelectBackdrop(rowKey, args, m.visTitle)

			// 上层三列主体（Draft 态 PassThrough 允许手柄/标题/删除钮独立交互，Exec 态 IgnoreInput 透传至整行热区）。
			// 与右列计时器/轻引导箭头恒保持 12px 呼吸间距，杜绝扫光标题与耗时重叠碰撞。
			ui.Row().Style(s.Width(s.Fill), s.ZIndex(1), s.Align(s.Start), s.Gap(12)).
				PassThrough(args.isDraftMemo.Get).
				IgnoreInput(func() bool { return !args.isDraftMemo.Get() }).
				Children(func() {
					// 左列 16×16 槽位：手柄 (⋮⋮) ↔ 状态环 180ms 错峰交叉淡变，同槽位零跳动。
					buildMorphedGlyphSlot(rowKey, args, m.visTitle, m.state, openFn, readReduced, localMorphFn, hoveredSig, labels)

					// 中列 Grow(1)：Draft 原地编辑/流现 ↔ Exec 安全单行截断/扫光标题 + 底部微标。
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).PassThrough(args.isDraftMemo.Get).Children(func() {
						ui.Show(args.isDraftMemo, func() {
							buildDraftTitleArea(rowKey, args.stepID, pal, m.title, m.revealer, args.ctrl, args.compactFn, labels)
						}, func() {
							withScope(func() {
								buildStepTitleLine(rowKey, pal, m.title, m.state, args.openSig, args.compactFn, readReduced, labels, args.hooks)
							})
						})
						ui.Show(func() bool { return m.badge.Get() != "" }, func() {
							withScope(func() {
								buildAgentAddedBadge(rowKey, pal, m.badge, m.suggested, args.isDraftMemo, args.hooks)
							})
						})
					})

					// 右列：Draft 详情轻指示 + 悬停删除钮 × ↔ Exec 紧凑 tnum 耗时 + 悬停柔和淡入行尾轻引导箭头。
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Shrink(0), s.Padding(1, 0, 0, 0)).
						PassThrough(args.isDraftMemo.Get).Children(func() {
						ui.Show(args.isDraftMemo, func() {
							buildDraftRowTrailingActions(rowKey, args.stepID, pal, m.visTitle, m.hasDetail, m.isSelected, hoveredSig, rowEl, args.ctrl, labels, args.callbacks)
						}, func() {
							buildStepRowExecTrailing(rowKey, args, m, hoveredSig, readReduced, faintCol)
						})
					})
				})
		})

		// 失败态内联 Retry/Skip 控制行（左缘与步骤标题严格对齐）。
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 6, 0, planGlyphSize+18)).Children(func() {
			springCollapse(rowKey+"-fail", pal, m.isFailed.Get, readReduced, nil, func() {
				buildFailedDetailBlock(rowKey, args.stepID, pal, m.errMsg, labels, args.callbacks)
			})
		})
	})
}

func buildMorphedGlyphSlot(
	rowKey string, args stepRowArgs, titleMemo *ui.Memo[string], stateMemo *ui.Memo[StepState],
	openFn, readReduced func() bool, localMorphFn func() float32, hoveredSig *ui.Signal[bool], labels labelSource,
) {
	showHandle := ui.NewMemo(func() bool { return args.isDraftMemo.Get() || localMorphFn() < 0.98 })
	showGlyph := ui.NewMemo(func() bool { return !args.isDraftMemo.Get() || localMorphFn() > 0.02 })

	ui.Box().Style(s.Width(planGlyphSize), s.Height(planGlyphSize+3), s.Padding(2, 0, 0, 0), s.Shrink(0)).
		PassThrough(args.isDraftMemo.Get).Children(func() {
		ui.Box().Style(s.Width(planGlyphSize), s.Height(planGlyphSize)).PassThrough(args.isDraftMemo.Get).Children(func() {
			ui.Show(showHandle, func() {
				h := buildDraftDragHandle(rowKey, args.stepID, args.pal, titleMemo, args.ctrl, args.isDraftMemo.Get, hoveredSig, labels)
				h.Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0),
					s.Opacity(func() float32 { return max(float32(0), 1-localMorphFn()) }),
				).IgnoreInput(func() bool { return !args.isDraftMemo.Get() })
			})
			ui.Show(showGlyph, func() {
				g := buildStepGlyph(rowKey+"-glyph", args.pal, stateMemo.Get, openFn, readReduced, labels)
				g.Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0),
					s.Opacity(localMorphFn),
				).IgnoreInput(true)
			})
		})
	})
}
