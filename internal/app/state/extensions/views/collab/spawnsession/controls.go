// controls.go 提供 spawnsession 三个视图共享的浮卡动效规格、按钮原语、工作树图标开关、
// 思考档位浮层选择器、无框 24px FlowRow 及携带手势令牌的 open_session 调用辅助函数。
package spawnsession

import (
	"encoding/json"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	floatCardEnterDuration = 200 * time.Millisecond
	floatCardExitDuration  = 150 * time.Millisecond
)

// floatCardTransition 返回浮动询问卡独立模式下的底部轻浮入场与轻落退场规格；
// reduced 为真时以负时长跳过出入场动画实现瞬切，防止零时长退化为 500ms 弹簧。
func floatCardTransition(reduced bool) motion.Spec {
	if reduced {
		return motion.Spec{
			Transition: ui.Transition{
				Animation:    ui.Animation{Duration: -1},
				Opacity:      true,
				Pose:         true,
				ExitDuration: -1,
			},
		}
	}
	return motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: floatCardEnterDuration, Ease: motion.EaseOutStrong},
			Opacity:      true,
			Pose:         true,
			ExitDuration: floatCardExitDuration,
			ExitEase:     motion.EaseIn,
		},
		Enter:    s.Of(s.Y(10), s.Opacity(0)),
		Exit:     s.Of(s.Y(8), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	}
}

type spawnBtnSpec struct {
	key      string
	label    func() string
	tooltip  func() string
	icon     *ui.SVG
	iconSize float32
	height   float32
	fontSize float32
	primary  bool
	disabled func() bool
	onClick  func()
}

// buildSpawnActionBtn 按 32px/26px 高度与主按钮/轻按钮语义组合 primitive.ClickableBox。
func buildSpawnActionBtn(r ui.Reader[theme.Palette], spec spawnBtnSpec) {
	h := spec.height
	if h <= 0 {
		h = theme.HeightForm
	}
	fs := spec.fontSize
	if fs <= 0 {
		fs = theme.FontBody
	}
	weight := theme.WeightRegular
	if spec.primary {
		weight = theme.WeightMedium
	}
	isDisabled := func() bool {
		if spec.disabled != nil {
			return spec.disabled()
		}
		return false
	}
	enabledFn := func() bool { return !isDisabled() }

	btnStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		var bg, fg, hoverBg, pressBg, hoverFg, pressFg s.Color
		if spec.primary {
			bg, fg = cur.Ink, cur.Shell
			hoverBg = cur.Ink.Mix(cur.Shell, 0.14)
			pressBg = cur.Ink.Mix(cur.Shell, 0.24)
			hoverFg, pressFg = cur.Shell, cur.Shell
		} else {
			bg, fg = s.Transparent, cur.InkMuted
			hoverBg, pressBg = cur.CardHover, cur.Elevated
			hoverFg, pressFg = cur.Ink, cur.Ink
		}
		return s.Of(
			s.Background(bg),
			s.TextColor(fg),
			s.When(enabledFn,
				s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
				s.Focused(s.Background(hoverBg), s.TextColor(hoverFg)),
				s.Pressed(s.Background(pressBg), s.TextColor(pressFg)),
			),
		)
	})

	fgStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		if spec.primary {
			return s.TextColor(cur.Shell)
		}
		return s.Of(
			s.TextColor(cur.InkMuted),
			s.When(enabledFn,
				s.GroupHover(s.TextColor(cur.Ink)),
				s.GroupFocusWithin(s.TextColor(cur.Ink)),
				s.GroupPressed(s.TextColor(cur.Ink)),
			),
		)
	})

	extra := []s.Attr{btnStyle, theme.HoverOf(r)}
	if spec.disabled != nil {
		extra = append(extra, s.Disabled(s.Opacity(0.42)))
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        spec.key,
		Label:      spec.label,
		Tooltip:    spec.tooltip,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusBtn,
		Height:     h,
		Padding:    s.Padding(0, theme.Space12),
		Align:      s.Center,
		Justify:    s.Center,
		ShrinkZero: true,
		Disabled:   spec.disabled,
		ExtraStyle: extra,
		OnClick:    spec.onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				if spec.icon != nil {
					sz := spec.iconSize
					if sz <= 0 {
						sz = 14
					}
					ui.Icon(spec.icon).Style(s.Width(sz), s.Height(sz), s.NoShrink(true), fgStyle)
				}
				if spec.label != nil {
					ui.Text(spec.label).Style(s.FontSize(fs), s.FontWeight(weight), s.SingleLine(true), fgStyle)
				}
			})
		},
	})
}

func buildWorktreeIconToggle(
	r ui.Reader[theme.Palette],
	key string,
	onFn, disabledFn func() bool,
	onChange func(bool),
) {
	enabledFn := func() bool { return disabledFn == nil || !disabledFn() }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:   key,
		Label: textWorktreeLabel,
		Tooltip: func() string {
			if onFn() {
				return textWorktreeOnTip()
			}
			return textWorktreeOffTip()
		},
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusBtn,
		Width:      theme.HeightCompact,
		Height:     theme.HeightCompact,
		Justify:    s.Center,
		ShrinkZero: true,
		Disabled:   disabledFn,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg, hoverBg := s.Transparent, cur.CardHover
				if onFn() {
					bg, hoverBg = cur.AccentDim, cur.Accent.Alpha(0.15)
				}
				return s.Of(
					s.Background(bg),
					s.When(enabledFn,
						s.Hover(s.Background(hoverBg)),
						s.Focused(s.Background(hoverBg)),
						s.Pressed(s.Background(cur.Elevated)),
					),
				)
			}),
			theme.HoverOf(r),
			s.Disabled(s.Opacity(0.42)),
		},
		OnClick: func() {
			if !enabledFn() {
				return
			}
			if onChange != nil {
				onChange(!onFn())
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icons.GitFork).Style(
				s.Width(16), s.Height(16),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					if onFn() {
						return s.TextColor(cur.Accent)
					}
					return s.Of(
						s.TextColor(cur.InkFaint),
						s.When(enabledFn,
							s.GroupHover(s.TextColor(cur.Ink)),
							s.GroupFocusWithin(s.TextColor(cur.Ink)),
						),
					)
				}),
				theme.HoverOf(r),
			)
		},
	})
}

func buildEffortSelector(
	r ui.Reader[theme.Palette],
	keyPrefix string,
	effortSig *ui.Signal[string],
	openSig *ui.Signal[bool],
	disabledFn func() bool,
	preferTop bool,
	onChoose func(string),
) {
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	isDisabled := func() bool { return disabledFn != nil && disabledFn() }

	var anchorEl ui.Element
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:   keyPrefix + "-effort-sel",
		Label: textEffortLabel,
		Tooltip: func() string {
			return textEffortLabel() + ": " + effortLabel(effortSig.Get())
		},
		Tone:       primitive.ToneGhost,
		Radius:     primitive.RadiusBtn,
		Height:     theme.HeightMD,
		Padding:    s.Padding(0, theme.Space6),
		Align:      s.Center,
		ShrinkZero: true,
		Active:     openSig.Get,
		Disabled:   isDisabled,
		Ref:        &anchorEl,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				if isDisabled() {
					return s.Attr{}
				}
				return s.Focused(s.Background(cur.CardHover))
			}),
			s.Disabled(s.Opacity(0.42)),
		},
		OnClick: func() {
			if isDisabled() {
				return
			}
			openSig.Set(!openSig.Peek())
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
				ui.Icon(icons.Brain).Style(s.Width(15), s.Height(15), s.TextColor(inkCol), s.NoShrink(true))
				ui.Text(func() string { return effortLabel(effortSig.Get()) }).Style(
					s.FontSize(theme.FontBody), s.TextColor(inkCol), s.SingleLine(true),
				)
				ui.Icon(icons.ChevronDown).Style(s.Width(14), s.Height(14), s.TextColor(mutedCol), s.NoShrink(true))
			})
		},
	})

	place := overlay.PlacementBottom
	if preferTop {
		place = overlay.PlacementTop
	}
	overlay.PopoverHost(openSig.Get, overlay.PopoverHostOptions{}, func() {
		shownEffort := ui.Untrack(effortSig.Get)
		if shownEffort == "" {
			shownEffort = "off"
		}
		overlay.Popover(overlay.PopoverSpec{
			Key:       keyPrefix + "-effort-pop",
			Anchor:    anchorEl,
			Placement: place,
			Width:     136,
			MaxHeight: 200,
			OnClose: func() {
				openSig.Set(false)
			},
			Body: func(_ ui.Element) {
				for _, opt := range thinkingEffortOptions {
					val := opt.value
					title := ui.Untrack(opt.label)
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:              keyPrefix + "-e-" + val,
						Title:            title,
						Selected:         func() bool { return strings.EqualFold(shownEffort, val) },
						ReserveCheckSlot: true,
						OnClick: func() {
							openSig.Set(false)
							effortSig.Set(val)
							if onChoose != nil {
								onChoose(val)
							}
						},
					})
				}
			},
		})
	})
}

type spawnFlowRowSpec struct {
	key            string
	verb           func() string
	summary        string
	trailing       func() string
	trailingDanger bool
	running        bool
	showChevron    bool
	label          func() string
	onClick        func()
}

// buildFlowRow 渲染无边框、无底色、按内容自适应宽度且固定 24px 高的过程行。
func buildFlowRow(r ui.Reader[theme.Palette], spec spawnFlowRowSpec) {
	reducedFn := theme.ReducedOf(r)
	hasVerb := spec.verb != nil
	hasTrailing := spec.trailing != nil

	renderInner := func(interactive bool) {
		fgAttr := func(base, hover func(theme.Palette) s.Color) s.Attr {
			if !interactive {
				return s.TextColor(theme.ColorOf(r, base))
			}
			return s.Of(
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					hc := hover(cur)
					return s.Of(
						s.TextColor(base(cur)),
						s.GroupHover(s.TextColor(hc)),
						s.GroupFocusWithin(s.TextColor(hc)),
					)
				}),
				theme.HoverOf(r),
			)
		}
		faintFn := func(cur theme.Palette) s.Color { return cur.InkFaint }
		mutedFn := func(cur theme.Palette) s.Color { return cur.InkMuted }

		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.Icon(icons.SquarePen).Style(s.Width(13), s.Height(13), fgAttr(faintFn, mutedFn), s.NoShrink(true))
			if spec.verb != nil {
				ui.Text(spec.verb).Style(s.FontSize(theme.FontControl), fgAttr(faintFn, mutedFn), s.SingleLine(true), s.NoShrink(true))
			}
			if hasVerb && spec.summary != "" {
				ui.Box().Style(
					s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						if interactive {
							return s.Of(
								s.Background(cur.InkFaint.Alpha(0.45)),
								s.GroupHover(s.Background(cur.InkMuted.Alpha(0.45))),
							)
						}
						return s.Background(cur.InkFaint.Alpha(0.45))
					}),
				)
			}
			if spec.summary != "" {
				if spec.running {
					summary := spec.summary
					ui.Box().Style(s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
						primitive.Text(primitive.TextSpec{
							Value:         func() string { return summary },
							FontSize:      theme.FontControl,
							Color:         theme.ColorOf(r, faintFn),
							GlideLitColor: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink }),
							TabularNums:   true,
							SingleLine:    true,
							Glide:         func() bool { return !reducedFn() },
						})
					})
				} else {
					ui.Text(spec.summary).Style(
						s.FontSize(theme.FontControl), fgAttr(faintFn, mutedFn),
						s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
					)
				}
			}
			if hasTrailing {
				trailAttr := fgAttr(faintFn, mutedFn)
				if spec.trailingDanger {
					trailAttr = s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger }))
				}
				ui.Text(spec.trailing).Style(
					s.FontSize(theme.FontControl), trailAttr,
					s.Margin(0, 0, 0, theme.Space2), s.SingleLine(true), s.NoShrink(true),
				)
			}
			if spec.showChevron {
				ui.Icon(icons.Chevron).Style(
					s.Width(12), s.Height(12),
					fgAttr(
						func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.80) },
						func(cur theme.Palette) s.Color { return cur.InkMuted.Alpha(0.80) },
					),
					s.NoShrink(true),
				)
			}
		})
	}

	if spec.onClick == nil {
		ui.Row().Key(spec.key).Style(
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(theme.HeightSM), s.Align(s.Center),
		).Role(ui.RoleStatus).Children(func() {
			renderInner(false)
		})
		return
	}

	labelFn := spec.label
	if labelFn == nil {
		if aria := strings.TrimSpace(spec.summary); aria != "" {
			labelFn = func() string { return aria }
		} else if spec.verb != nil {
			labelFn = spec.verb
		}
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:    spec.key,
		Label:  labelFn,
		Tone:   primitive.ToneBare,
		Radius: primitive.RadiusSM,
		Height: theme.HeightSM,
		Align:  s.Center,
		ExtraStyle: []s.Attr{
			s.AlignSelf(s.Start),
			s.MaxWidth(s.Percent(100)),
			theme.HoverOf(r),
		},
		OnClick: spec.onClick,
		Children: func(_ primitive.InteractiveState) {
			renderInner(true)
		},
	})
}

func invokeOpenSession(v pluginsurface.View, targetSessionID, proposalID string, onError func(string)) {
	targetID := strings.TrimSpace(targetSessionID)
	if targetID == "" || v.Call == nil {
		return
	}
	var token string
	if v.Gesture != nil {
		tok, err := v.Gesture(rpcOpenSession, targetID)
		if err != nil {
			if onError != nil {
				onError(err.Error())
			}
			return
		}
		token = strings.TrimSpace(tok)
	}
	args := marshalArgs(openSessionArgs{
		SessionID:       targetID,
		TargetSessionID: targetID,
		ProposalID:      strings.TrimSpace(proposalID),
		GestureToken:    token,
	})
	v.Call(rpcOpenSession, args, func(_ json.RawMessage, err error) {
		if err != nil && onError != nil {
			onError(err.Error())
		}
	})
}
