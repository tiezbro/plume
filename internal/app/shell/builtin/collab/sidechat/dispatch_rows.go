// dispatch_rows.go 提供交办提案卡的通用去处行、已选定收束过程行与模型选择弹层辅助渲染。
package sidechat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildDispatchDestRow(
	r ui.Reader[theme.Palette],
	key string,
	icon *ui.SVG,
	labelFn, tipFn func() string,
	busyFn, disabledFn func() bool,
	appReduced bool,
	trailing func(),
	onPick func(),
) {
	controlCursor := theme.ControlCursor()

	enabledFn := func() bool { return !disabledFn() }
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	row := ui.Row().Key(key).Group().Style(
		s.Width(s.Fill), s.Height(34), s.Align(s.Center),
		s.Padding(0, theme.Space4, 0, theme.Space10), s.Gap(theme.Space8),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Card),
				s.When(enabledFn,
					s.Hover(s.Background(cur.CardHover)),
					s.Pressed(s.Background(cur.Elevated)),
				),
			)
		}),
		theme.HoverOf(r),
	)

	row.Children(func() {
		pick := ui.ButtonBase().Key(key+"-pick").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center),
			s.Dynamic(func() s.Attr { return s.When(enabledFn(), s.Cursor(controlCursor())) }),
		).Label(labelFn).Tooltip(tipFn).Disabled(disabledFn)
		pick.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Show(busyFn, func() {
					anim.DrawStatusSpinner(15, mutedCol, appReduced)
				}, func() {
					ui.Icon(icon).Style(s.Width(15), s.Height(15), s.TextColor(mutedCol), s.NoShrink(true))
				})
				ui.Text(labelFn).Style(
					s.FontSize(theme.FontSmall), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
			})
		})
		pick.OnClick(func() {
			if !disabledFn() && onPick != nil {
				onPick()
			}
		})

		if trailing != nil {
			trailing()
			return
		}

		goWrap := ui.Box().Style(
			s.Margin(0, theme.Space4, 0, 0), s.NoShrink(true),
			s.Opacity(0),
			s.When(enabledFn, s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1))),
			theme.HoverOf(r),
		)
		goWrap.Children(func() {
			ui.Icon(icons.Chevron).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		})
	})
}

func (p *Plugin) buildResolvedDispatchRow(
	r ui.Reader[theme.Palette],
	readTr func() sideMessages,
	cardKey, rawTitle string,
	st *dispatchCardUIState,
	phMemo *ui.Memo[dispatchViewPhase],
	targetID string,
	canJump bool,
) {
	appReduced := !theme.IsBound() && p.app != nil && p.app.ReduceMotion()
	initDest := phMemo.Peek().dest
	ic := icons.Forward
	switch initDest {
	case "existing":
		ic = icons.Repeat
	case "new":
		ic = icons.SquarePen
	case "here":
		ic = icons.MessageCircle
	}
	chosenTitleFn := func() string {
		ph := phMemo.Get()
		tr := readTr()
		switch ph.dest {
		case "existing":
			targetName := strings.TrimSpace(ph.targetTitle)
			if targetName == "" {
				if sum, ok := p.lookupSessionUI(ph.targetID); ok && strings.TrimSpace(sum.Title) != "" {
					targetName = sum.Title
				} else {
					targetName = ph.targetID
				}
			}
			return tr.DispatchDoneExisting(targetName)
		case "new":
			return tr.DispatchDoneNew()
		case "here":
			return tr.DispatchDoneHere()
		default:
			return tr.DispatchDoneMain()
		}
	}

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
		inkFn := func(cur theme.Palette) s.Color { return cur.Ink }
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.Icon(ic).Style(s.Width(13), s.Height(13), fgAttr(faintFn, mutedFn), s.NoShrink(true))
			ui.Text(chosenTitleFn).Style(s.FontSize(13), fgAttr(faintFn, mutedFn), s.SingleLine(true), s.NoShrink(true))
			ui.Box().Style(
				s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					if interactive {
						return s.Of(s.Background(cur.InkFaint.Alpha(0.45)), s.GroupHover(s.Background(cur.InkMuted.Alpha(0.45))))
					}
					return s.Background(cur.InkFaint.Alpha(0.45))
				}),
			)
			ui.Show(func() bool { return phMemo.Get().running }, func() {
				ui.Box().Style(s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					valFn := func() string { return readTr().DispatchCardBadge() }
					if rawTitle != "" {
						valFn = func() string { return rawTitle }
					}
					primitive.Text(primitive.TextSpec{
						Value:         valFn,
						FontSize:      13,
						Color:         theme.ColorOf(r, faintFn),
						GlideLitColor: theme.ColorOf(r, inkFn),
						TabularNums:   true,
						SingleLine:    true,
						Glide:         func() bool { return !appReduced },
					})
				})
			}, func() {
				titleStyle := s.Of(s.FontSize(13), fgAttr(faintFn, mutedFn), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				if rawTitle != "" {
					ui.Text(rawTitle).Style(titleStyle)
				} else {
					ui.Text(func() string { return readTr().DispatchCardBadge() }).Style(titleStyle)
				}
			})
			ui.Show(func() bool { return phMemo.Get().failed }, func() {
				ui.Text(func() string { return readTr().DispatchStatusFailed() }).Style(
					s.FontSize(13), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
					s.Margin(0, 0, 0, 2), s.SingleLine(true), s.NoShrink(true),
				)
			})
			if canJump {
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

	tipFn := func() string { return phMemo.Get().errText }
	if canJump {
		btn := ui.ButtonBase().Key(cardKey+"-jump-"+targetID).Group().Style(
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(24),
			s.Padding(0), s.Align(s.Center), s.Cursor(theme.ControlCursor()),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RSM) }),
			theme.HoverOf(r),
		).Label(func() string {
			tr := readTr()
			targetLabel := strings.TrimSpace(st.TargetTitle)
			if targetLabel == "" {
				targetLabel = rawTitle
			}
			if targetLabel == "" {
				targetLabel = tr.DispatchCardBadge()
			}
			return tr.DispatchOpenSessionTip() + ": " + targetLabel
		}).Tooltip(tipFn)
		btn.Children(func() {
			renderInner(true)
		})
		btn.OnClick(func() { p.openSession(targetID) })
		return
	}

	row := ui.Row().Key(cardKey+"-done").Style(
		s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(24), s.Align(s.Center),
	).Tooltip(tipFn)
	row.Children(func() {
		renderInner(false)
	})
}

func (p *Plugin) resolveDispatchModelInfo(modelID string) (state.ComposerModel, bool) {
	if p.app == nil {
		return state.ComposerModel{}, false
	}
	if id := strings.TrimSpace(modelID); id != "" {
		for _, m := range p.app.Models {
			if m.Id == id || m.ModelID == id {
				return m, true
			}
		}
	}
	return p.app.ActiveModel()
}

func (p *Plugin) modelDisplayLabel(modelID, fallback string) string {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return fallback
	}
	if p.app != nil {
		for _, m := range p.app.Models {
			if m.Id == id && strings.TrimSpace(m.Name) != "" {
				return m.Name
			}
		}
	}
	return id
}

func (p *Plugin) buildModelPickerPopover(
	key string,
	mp *modelpicker.State,
	selectedFunc func() string,
	followLabelFn func() string,
	onPick func(modelID string),
	onClose func(),
) {
	modelpicker.BuildPopover(mp, modelpicker.Spec{
		Key:           key,
		Label:         followLabelFn,
		PlainRowLabel: true,
		SelectedID:    selectedFunc,
		Options: func() []modelpicker.Option {
			if p.app == nil || len(p.app.Models) == 0 {
				return nil
			}
			opts := make([]modelpicker.Option, 0, len(p.app.Models))
			for _, mdl := range p.app.Models {
				id := strings.TrimSpace(mdl.Id)
				if id == "" {
					continue
				}
				opts = append(opts, modelpicker.Option{
					ID:       id,
					ModelID:  strings.TrimSpace(mdl.ModelID),
					Name:     strings.TrimSpace(mdl.Name),
					Provider: strings.TrimSpace(mdl.Provider),
					Window:   strings.TrimSpace(mdl.Window),
				})
			}
			return opts
		},
		FollowDefaultLabel: followLabelFn,
		Placement:          overlay.PlacementBottom,
		Align:              overlay.AlignEnd,
		Reduced:            !theme.IsBound() && p.app != nil && p.app.ReduceMotion(),
		OnSelect:           onPick,
		OnClose:            onClose,
	})
}

func (p *Plugin) buildNewSessionModelAndEffortControls(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readTr func() sideMessages,
	cardKey string,
	st *dispatchCardUIState,
	stRev *ui.Signal[uint64],
	enabledFn, disabledFn func() bool,
	mdlOpenSig *ui.Signal[bool],
) {
	controlCursor := theme.ControlCursor()

	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	// 模型选择按钮（对齐 Electron ui.ModelControls：厂商标 + Ink 字色 + 下拉箭头）
	mdlBtn := ui.ButtonBase().Key(cardKey+"-model-select").Style(
		s.Height(26), s.Padding(0, 6),
		s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			attrs := []s.Attr{s.Radius(cur.RBtn)}
			if enabledFn() {
				attrs = append(attrs, s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover)))
				if mdlOpenSig.Get() {
					attrs = append(attrs, s.Background(cur.CardHover))
				}
			}
			return s.Of(attrs...)
		}),
		theme.HoverOf(r),
	).Label(func() string {
		_ = stRev.Get()
		return p.modelDisplayLabel(st.ModelID, readTr().DispatchModelInherit())
	}).Tooltip(func() string { return readTr().DispatchModelLabel() }).Disabled(disabledFn).Ref(&st.mp.Anchor)
	mdlBtn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(3), s.MinWidth(0)).Children(func() {
			ui.DynamicOn(func() kit.ModelBrand {
				_ = stRev.Get()
				if mdlInfo, hasMdl := p.resolveDispatchModelInfo(st.ModelID); hasMdl {
					return kit.BrandOfModel(mdlInfo.ModelID, mdlInfo.Name)
				}
				return ""
			}, func(brand kit.ModelBrand) {
				if brand != "" {
					kit.BuildModelBrandIcon(brand, 12)
				}
			})
			ui.Text(func() string {
				_ = stRev.Get()
				return p.modelDisplayLabel(st.ModelID, readTr().DispatchModelInherit())
			}).Style(
				s.FontSize(12.5), s.TextColor(inkCol),
				s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(96),
			)
			ui.Icon(icons.ChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(mutedCol), s.NoShrink(true))
		})
	})
	mdlBtn.OnClick(func() {
		if !disabledFn() {
			st.EffortMenuOpen = false
			st.mp.Toggle()
			st.bump()
		}
	})

	// 思考档位选择按钮（对齐 Electron EffortTrigger：Brain 图标 + Ink 字色 + 下拉箭头）
	effBtn := ui.ButtonBase().Key(cardKey+"-effort-select").Style(
		s.Height(26), s.Padding(0, 6),
		s.Align(s.Center), s.NoShrink(true), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			attrs := []s.Attr{s.Radius(cur.RBtn)}
			_ = stRev.Get()
			if enabledFn() {
				attrs = append(attrs, s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover)))
				if st.EffortMenuOpen {
					attrs = append(attrs, s.Background(cur.CardHover))
				}
			}
			return s.Of(attrs...)
		}),
		theme.HoverOf(r),
	).Label(func() string {
		_ = stRev.Get()
		return p.effortDisplayLabel(st.ThinkingEffort, readTr(), readM())
	}).Tooltip(func() string { return readTr().DispatchEffortLabel() }).Disabled(disabledFn).Ref(&st.effortAnchor)
	effBtn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(3)).Children(func() {
			ui.Icon(icons.Brain).Style(s.Width(13), s.Height(13), s.TextColor(inkCol), s.NoShrink(true))
			ui.Text(func() string {
				_ = stRev.Get()
				return p.effortDisplayLabel(st.ThinkingEffort, readTr(), readM())
			}).Style(s.FontSize(12.5), s.TextColor(inkCol), s.SingleLine(true), s.MaxWidth(64))
			ui.Icon(icons.ChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(mutedCol), s.NoShrink(true))
		})
	})
	effBtn.OnClick(func() {
		if !disabledFn() {
			st.EffortMenuOpen = !st.EffortMenuOpen
			if st.EffortMenuOpen {
				st.mp.Close()
			}
			st.bump()
		}
	})
}
