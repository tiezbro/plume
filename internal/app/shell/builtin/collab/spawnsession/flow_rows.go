// flow_rows.go 实现对齐 Electron FlowRow 的 24px 无框过程行（Writing 写参扫光、Started/HandOff 跳转、Noted 终态记录）。
package spawnsession

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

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

// buildSpawnActionBtn 按 Electron button.size.md(32px) / sm(26px) 与 primary / subtle 语义渲染按钮。
func buildSpawnActionBtn(r ui.Reader[theme.Palette], spec spawnBtnSpec) {
	h := spec.height
	if h <= 0 {
		h = 32
	}
	fs := spec.fontSize
	if fs <= 0 {
		fs = 13.5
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
			hoverBg, pressBg = cur.Ink.Mix(cur.Shell, 0.14), cur.Ink.Mix(cur.Shell, 0.24)
			hoverFg, pressFg = cur.Shell, cur.Shell
		} else {
			bg, fg = s.Transparent, cur.InkMuted
			hoverBg, pressBg = cur.CardHover, cur.Elevated
			hoverFg, pressFg = cur.Ink, cur.Ink
		}
		base := s.Of(s.Background(bg), s.TextColor(fg))
		return s.Of(
			base,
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
		base := s.TextColor(cur.InkMuted)
		return s.Of(
			base,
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
		Padding:    s.Padding(0, 12),
		Align:      s.Center,
		Justify:    s.Center,
		ShrinkZero: true,
		Disabled:   spec.disabled,
		ExtraStyle: extra,
		OnClick:    spec.onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				if spec.icon != nil {
					sz := spec.iconSize
					if sz <= 0 {
						sz = 14
					}
					ui.Icon(spec.icon).Style(s.Width(sz), s.Height(sz), s.NoShrink(true), fgStyle)
				}
				txtAttrs := []s.Attr{s.FontSize(fs), s.FontWeight(weight), s.SingleLine(true), fgStyle}
				if spec.label != nil {
					ui.Text(spec.label).Style(txtAttrs...)
				}
			})
		},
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
	appReduced     bool
	onClick        func()
}

// buildSpawnFlowRow 渲染无边框、无底色、按内容自适应宽度且固定 24px 高的过程行（对齐 Electron FlowRow + flow.css）。
func buildSpawnFlowRow(r ui.Reader[theme.Palette], spec spawnFlowRowSpec) {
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
					return s.Of(s.TextColor(base(cur)), s.GroupHover(s.TextColor(hc)), s.GroupFocusWithin(s.TextColor(hc)))
				}),
				theme.HoverOf(r),
			)
		}
		faintFn := func(cur theme.Palette) s.Color { return cur.InkFaint }
		mutedFn := func(cur theme.Palette) s.Color { return cur.InkMuted }
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.Icon(icons.SquarePen).Style(s.Width(13), s.Height(13), fgAttr(faintFn, mutedFn), s.NoShrink(true))
			if spec.verb != nil {
				ui.Text(spec.verb).Style(s.FontSize(13), fgAttr(faintFn, mutedFn), s.SingleLine(true), s.NoShrink(true))
			}
			if hasVerb && spec.summary != "" {
				ui.Box().Style(
					s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						if interactive {
							return s.Of(s.Background(cur.InkFaint.Alpha(0.45)), s.GroupHover(s.Background(cur.InkMuted.Alpha(0.45))))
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
							FontSize:      13,
							Color:         theme.ColorOf(r, faintFn),
							GlideLitColor: theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink }),
							TabularNums:   true,
							SingleLine:    true,
							Glide:         func() bool { return !spec.appReduced },
						})
					})
				} else {
					ui.Text(spec.summary).Style(
						s.FontSize(13), fgAttr(faintFn, mutedFn),
						s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
					)
				}
			}
			if hasTrailing {
				trailAttr := fgAttr(faintFn, mutedFn)
				if spec.trailingDanger {
					trailAttr = s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger }))
				}
				if spec.trailing != nil {
					ui.Text(spec.trailing).Style(s.FontSize(13), trailAttr, s.Margin(0, 0, 0, 2), s.SingleLine(true), s.NoShrink(true))
				}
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
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(24), s.Align(s.Center),
		).Role(ui.RoleStatus).Children(func() {
			renderInner(false)
		})
		return
	}

	labelFn := spec.label
	if labelFn == nil {
		if ariaLabel := strings.TrimSpace(spec.summary); ariaLabel != "" {
			labelFn = func() string { return ariaLabel }
		} else if spec.verb != nil {
			labelFn = spec.verb
		}
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:    spec.key,
		Label:  labelFn,
		Tone:   primitive.ToneBare,
		Radius: primitive.RadiusSM,
		Height: 24,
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

func (p *Plugin) buildWritingSpawnRow(r ui.Reader[theme.Palette], readTxt func() uiStrings, cardKey, title string) {
	appReduced := !theme.IsBound() && p.app != nil && p.app.ReduceMotion()
	buildSpawnFlowRow(r, spawnFlowRowSpec{
		key:        cardKey + "-writing",
		verb:       func() string { return readTxt().cardWritingPrefix },
		summary:    strings.TrimSpace(title),
		running:    true,
		appReduced: appReduced,
	})
}

func (p *Plugin) buildStartedFlowRow(r ui.Reader[theme.Palette], readTxt func() uiStrings, cardKey string, verbFn func() string, title, targetID string) {
	targetID = strings.TrimSpace(targetID)
	st := p.inspectStartedRowStatus(targetID)
	appReduced := !theme.IsBound() && p.app != nil && p.app.ReduceMotion()

	var trailingFn func() string
	labelFn := func() string {
		if st.failed {
			failed := readTxt().statusFailed
			if title != "" {
				return title + " · " + failed
			}
			return failed
		}
		if title != "" {
			return title
		}
		return verbFn()
	}
	if st.failed {
		trailingFn = func() string { return readTxt().statusFailed }
	}
	var onClick func()
	if targetID != "" {
		sid := targetID
		onClick = func() { p.openSession(sid) }
	}
	buildSpawnFlowRow(r, spawnFlowRowSpec{
		key:            cardKey + "-started",
		verb:           verbFn,
		summary:        strings.TrimSpace(title),
		trailing:       trailingFn,
		trailingDanger: st.failed,
		running:        st.running,
		showChevron:    targetID != "",
		label:          labelFn,
		appReduced:     appReduced,
		onClick:        onClick,
	})
}

func (p *Plugin) buildNotedFlowRow(r ui.Reader[theme.Palette], cardKey string, verbFn func() string, title string, trailingFn func() string) {
	buildSpawnFlowRow(r, spawnFlowRowSpec{
		key:      cardKey + "-noted",
		verb:     verbFn,
		summary:  strings.TrimSpace(title),
		trailing: trailingFn,
	})
}
