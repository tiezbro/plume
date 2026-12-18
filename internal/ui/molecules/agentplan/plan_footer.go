// plan_footer.go 实现 Draft 草案审核态专属的极简操作底栏：
// 柔和次按钮 Keep planning（含 Reviewing 柔态反馈）+ 高对比实心主按钮 Approve plan；
// 批准进入 Running/Paused/Failed 执行态后以 260ms 临界阻尼弹簧平滑折叠为 0 高度，使步骤列表直接清爽收底。
package agentplan

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const planDraftFooterBtnHeight float32 = 28

func buildPlanFooter(
	key string, pal ui.Reader[theme.Palette], snapMemo *ui.Memo[Snapshot],
	metricsMemo *ui.Memo[planMetrics], isDraftMemo *ui.Memo[bool],
	compactMemo *ui.Memo[bool], ctrl *draftController,
	readReduced func() bool, labels labelSource, hideFooterFn func() bool, cb Callbacks,
) {
	showFooter := ui.NewMemo(func() bool {
		return isDraftMemo.Get() && (hideFooterFn == nil || !hideFooterFn())
	})
	springCollapse(key+"-footer-wrap", pal, showFooter.Get, readReduced, nil, func() {
		ui.Column().Key(key+"-footer").Style(s.Width(s.Fill), s.Shrink(0)).Children(func() {
			buildDraftFooterBar(key, pal, snapMemo, metricsMemo, compactMemo, ctrl, readReduced, labels, cb)
		})
	})
}

func buildDraftFooterBar(
	key string, pal ui.Reader[theme.Palette], snapMemo *ui.Memo[Snapshot],
	metricsMemo *ui.Memo[planMetrics], compactMemo *ui.Memo[bool], ctrl *draftController,
	readReduced func() bool, labels labelSource, cb Callbacks,
) {
	mutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	reviewingMemo := ui.NewMemo(func() bool { return snapMemo.Get().Reviewing })
	canApproveMemo := ui.NewMemo(func() bool {
		if reviewingMemo.Get() {
			return false
		}
		if metricsMemo.Get().hasValidSteps {
			return true
		}
		return ctrl != nil && ctrl.addingStep.Get() && strings.TrimSpace(ctrl.addDraft.Get()) != ""
	})

	ui.Row().Key(key+"-ft-draft").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(8),
		s.Dynamic(func() s.Attr {
			if compactMemo.Get() {
				return s.Padding(8, 12)
			}
			return s.Padding(9, 16)
		}),
	).Children(func() {
		// 左侧：Reviewing 进行中微呼吸提示，或可选自定义轻提示。
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Show(reviewingMemo, func() {
				buildPulseDot(key+"-ft-review-dot", pal, reviewingMemo, readReduced)
				labels.text(func(l Labels) string { return l.ReviewingPlan }).Key(key+"-ft-reviewing").Style(
					s.FontSize(theme.FontCaption), s.TextColor(mutedCol),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0),
				)
			}, func() {
				ui.Show(func() bool { return labels.read().DraftFooterHint != "" }, func() {
					labels.text(func(l Labels) string { return l.DraftFooterHint }).Style(
						s.FontSize(theme.FontCaption), s.TextColor(faintCol),
						s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0),
					)
				})
			})
		})

		// 右侧双按钮：次按钮 Keep planning（柔和浅灰圆角）+ 主按钮 Approve plan（高对比实心圆角）。
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Shrink(0)).Children(func() {
			keepLabelFn := func() string {
				l := labels.read()
				if reviewingMemo.Get() {
					return l.ReviewingPlan
				}
				return l.KeepPlanning
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        key + "-ft-keep",
				Label:      keepLabelFn,
				Tone:       primitive.ToneCard,
				Radius:     primitive.RadiusSM,
				Height:     planDraftFooterBtnHeight,
				Padding:    s.Padding(0, 12),
				Gap:        5,
				Justify:    s.Center,
				ShrinkZero: true,
				PressScale: theme.PressScaleDown,
				Disabled:   reviewingMemo.Get,
				ExtraStyle: []s.Attr{
					s.Dynamic(func() s.Attr {
						cur := pal.Get()
						secBg := cur.CardHover.MixOklab(cur.Elevated, theme.Lerp(0.35, 0.55, cur.DarkMix))
						if reviewingMemo.Get() {
							return s.Of(
								s.Background(secBg), s.BorderWidth(1), s.BorderColor(cur.LineSoft), s.TextColor(cur.Ink),
								s.Opacity(0.55),
							)
						}
						secHover := cur.Elevated.MixOklab(cur.Ink, theme.Lerp(0.05, 0.08, cur.DarkMix))
						secPress := cur.Elevated.MixOklab(cur.Ink, theme.Lerp(0.09, 0.14, cur.DarkMix))
						return s.Of(
							s.Background(secBg), s.BorderWidth(1), s.BorderColor(cur.LineSoft), s.TextColor(cur.Ink),
							s.Opacity(1),
							s.Hover(s.Background(secHover), s.BorderColor(cur.Line)),
							s.Pressed(s.Background(secPress)),
						)
					}),
				},
				OnClick: func() {
					if reviewingMemo.Peek() {
						return
					}
					if ctrl != nil {
						ctrl.flushPendingEdits()
					}
					if cb.OnKeepPlanning != nil {
						cb.OnKeepPlanning()
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icons.Sparkles).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(mutedCol))
					ui.Text(keepLabelFn).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
					)
				},
			})

			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        key + "-ft-approve",
				Label:      func() string { return labels.read().ApprovePlan },
				Tone:       primitive.TonePrimary,
				Radius:     primitive.RadiusSM,
				Height:     planDraftFooterBtnHeight,
				Padding:    s.Padding(0, 13),
				Gap:        5,
				Justify:    s.Center,
				ShrinkZero: true,
				PressScale: theme.PressScaleDown,
				Disabled:   func() bool { return !canApproveMemo.Get() },
				ExtraStyle: []s.Attr{
					s.Dynamic(func() s.Attr {
						cur := pal.Get()
						if !canApproveMemo.Get() {
							return s.Of(s.Background(cur.Ink), s.TextColor(cur.Float), s.Opacity(0.42))
						}
						return s.Of(
							s.Background(cur.Ink), s.TextColor(cur.Float), s.Opacity(1),
							s.Hover(s.Background(cur.Ink.Alpha(0.86))),
							s.Pressed(s.Background(cur.Ink.Alpha(0.76))),
						)
					}),
				},
				OnClick: func() {
					if !canApproveMemo.Peek() {
						return
					}
					if ctrl != nil {
						ctrl.flushPendingEdits()
					}
					if cb.OnApprove != nil {
						cb.OnApprove()
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icons.Check).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Float })))
					labels.text(func(l Labels) string { return l.ApprovePlan }).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
					)
				},
			})
		})
	})
}

func buildPulseDot(key string, pal ui.Reader[theme.Palette], activeMemo *ui.Memo[bool], readReduced func() bool) {
	curReduced := readReduced != nil && ui.Untrack(readReduced)
	dot := ui.Box().Key(key).Style(s.Width(6), s.Height(6), s.Shrink(0))
	type dotSample struct {
		active  bool
		reduced bool
	}
	ui.Watch(func() dotSample {
		return dotSample{
			active:  activeMemo.Get(),
			reduced: readReduced != nil && readReduced(),
		}
	}, func(next, _ dotSample) {
		curReduced = next.reduced
		dot.Repaint()
	})
	theme.RepaintOn(dot, pal)
	const planPulsePeriodMs = 1500.0
	dot.Draw(func(painter *ui.Painter, r ui.Rect) {
		alpha := float32(0.78)
		if !curReduced {
			painter.AnimationFrameRate(planDecorativeFPS)
			ms := math.Mod(float64(painter.Now().UnixMilli()), planPulsePeriodMs)
			if ms < 0 {
				ms += planPulsePeriodMs
			}
			wave := 0.5 + 0.5*math.Sin(2*math.Pi*ms/planPulsePeriodMs)
			alpha = float32(0.35 + 0.55*wave)
		}
		cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
		const rad float32 = 2.4
		painter.Fill(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, pal.Peek().Accent.Alpha(alpha), rad)
	})
}
