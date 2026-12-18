// windows_panel_tabs.go 为独立面板弹出窗顶栏提供一体化单行内联标签条渲染（如浏览器弹出窗零双重导航栏）。
package windows

import (
	"fmt"
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func popoutInlineSemanticColor(cur theme.Palette, idx int) s.Color {
	palette := [6]s.Color{
		cur.Accent,
		cur.Violet,
		cur.Ok,
		cur.Warning,
		cur.Chart5,
		cur.Chart2,
	}
	if idx < 0 {
		idx = -idx
	}
	return palette[idx%len(palette)]
}

func (a *view) popoutPluginTabMeta(ref statewf.PanelTabRef, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if a == nil || !ref.Valid() || a.host == nil || a.host.PanelTabMeta == nil {
		return stateplugins.PanelTabMeta{}, false
	}
	return a.host.PanelTabMeta(ref.ID, ref.Kind, m)
}

// buildPopoutHeaderTitleOrInlineTabs 在插件提供 InlineTabs 时直接把子标签铺入独立弹出窗顶栏，
// 否则回落为常规图标 + 标题，彻底消除独立浏览器弹出窗的双重导航栏。
func (a *view) buildPopoutHeaderTitleOrInlineTabs(pw *PanelPopoutWindow, pal ui.Reader[theme.Palette], c *ui.Context) {
	inlineVer := ui.NewSignal(uint64(0))
	// 挂载期严禁追踪 Locale 信号，避免切换语言导致整个弹出窗 body 重建。
	if meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(ui.Untrack(locales.ActiveLocale))); ok && meta.Watch != nil && c != nil {
		off := meta.Watch(c, func() {
			inlineVer.Set(inlineVer.Peek() + 1)
		})
		if off != nil {
			ui.OnCleanup(off)
		}
	}

	hasInlineMemo := ui.NewMemo(func() bool {
		_ = a.app.Signals.Watch(kit.DomainPanel)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		_ = inlineVer.Get()
		meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(locales.ActiveLocale()))
		return ok && len(meta.InlineTabs) > 0
	})

	ui.Show(hasInlineMemo.Get, func() {
		a.buildPopoutInlineTabStrip(pw, pal, inlineVer)
	}, func() {
		ui.Icon(func() *ui.SVG {
			a.app.Signals.Watch(kit.DomainPanel)
			if a.host.PanelTabIcon != nil {
				return a.host.PanelTabIcon(pw.TabRef)
			}
			return icons.Folder
		}).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(func() string {
			a.app.Signals.Watch(kit.DomainPanel)
			a.app.Signals.Watch(kit.DomainPlugins)
			m := locales.In(c.Locale())
			if meta, ok := a.popoutPluginTabMeta(pw.TabRef, m); ok && strings.TrimSpace(meta.Title) != "" {
				return strings.TrimSpace(meta.Title)
			}
			if a.host.PanelTabLabel != nil {
				return a.host.PanelTabLabel(pw.TabRef, m)
			}
			return ""
		}).Style(
			s.FontSize(13.5), s.FontWeight(600), s.TextColor(s.Palette.Text),
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
	})
}

func (a *view) buildPopoutInlineTabStrip(pw *PanelPopoutWindow, pal ui.Reader[theme.Palette], inlineVer *ui.Signal[uint64]) {
	scrollSt := ui.NewScrollState()
	idsMemo := ui.NewMemoFunc(func() []string {
		_ = a.app.Signals.Watch(kit.DomainPanel)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		_ = inlineVer.Get()
		meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(locales.ActiveLocale()))
		if !ok {
			return nil
		}
		ids := make([]string, len(meta.InlineTabs))
		for i, it := range meta.InlineTabs {
			ids[i] = it.ID
		}
		return ids
	}, slices.Equal)

	activeIDMemo := ui.NewMemo(func() string {
		_ = a.app.Signals.Watch(kit.DomainPanel)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		_ = inlineVer.Get()
		meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(locales.ActiveLocale()))
		if !ok || len(meta.InlineTabs) == 0 {
			return ""
		}
		for _, it := range meta.InlineTabs {
			if it.Active {
				return it.ID
			}
		}
		return meta.InlineTabs[0].ID
	})
	activeSel := ui.NewSelector[string](activeIDMemo)

	ui.Row().Key(fmt.Sprintf("pw-inline-heading-%d", pw.ID)).Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(2)).Children(func() {
		wrap := ui.Box().Key(fmt.Sprintf("pw-inline-wrap-%d", pw.ID)).Style(s.MinWidth(0), s.Align(s.Center))
		wrapSize := wrap.Size()
		wrap.Children(func() {
			scroll := ui.ScrollView().Key(fmt.Sprintf("pw-inline-scroll-%d", pw.ID)).Scrollbars(false).TrackScroll(scrollSt).
				Role(ui.RoleTabList).Label(locales.PanelTabListLabel).
				Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.MinWidth(0), s.Align(s.Center))
			overX := layout.AttachNativeHorizontalPhysics(scroll, scrollSt, layout.NativeScrollHorizontalOptions{})
			edgefade.Attach(scroll, func() edgefade.Spec {
				viewW, maxX, curX := wrapSize.Get().Width, scrollSt.MaxX(), scrollSt.X()
				if viewW <= 1 || maxX <= 1 {
					return edgefade.Spec{}
				}
				var leftPx, rightPx float32
				if curX > 0.5 {
					leftPx = min(float32(20), min(viewW/2, curX))
				}
				if rem := maxX - curX; maxX > 2 && rem > 2 {
					rightPx = min(float32(20), min(viewW/2, rem))
				}
				return edgefade.Spec{LeftFade: leftPx, RightFade: rightPx}
			})
			scroll.Children(func() {
				ui.Row().Key(fmt.Sprintf("pw-inline-inner-%d", pw.ID)).Style(
					s.Align(s.Center), s.Gap(2), s.NoShrink(true),
					ui.LivePose(func() s.Transform {
						if rx := float32(math.Round(float64(-overX.Get()))); rx != 0 {
							return s.Transform{X: rx}
						}
						return s.Transform{}
					}),
				).Children(func() {
					ui.For(idsMemo, func(id string) string { return id }, func(inlineID string) {
						a.buildPopoutInlineTabChip(pw, inlineID, inlineVer, func() bool { return activeSel.Is(inlineID) }, pal)
					})
				})
			})
		})

		action.IconButton(action.IconSpec{
			Key:              fmt.Sprintf("pw-inline-add-%d", pw.ID),
			Icon:             icons.Plus,
			Label:            locales.BrowserNewTab,
			Tooltip:          locales.BrowserNewTab,
			TooltipPlacement: kit.TooltipBottom,
			Size:             22,
			IconSize:         13,
			ShrinkZero:       true,
			OnClick: func() {
				if meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(ui.Untrack(locales.ActiveLocale))); ok && meta.OnNewInlineTab != nil {
					meta.OnNewInlineTab()
				}
			},
		}).Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) }))

		ui.Spacer().Style(s.MinWidth(8), s.Height(s.Fill)).DragWindow()
	})
}

func (a *view) buildPopoutInlineTabChip(
	pw *PanelPopoutWindow,
	inlineID string,
	inlineVer *ui.Signal[uint64],
	isCurrent func() bool,
	pal ui.Reader[theme.Palette],
) {
	controlCursor := theme.ControlCursor()
	readInline := func() (stateplugins.PanelInlineTab, bool) {
		_ = a.app.Signals.Watch(kit.DomainPanel)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		_ = inlineVer.Get()
		meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(locales.ActiveLocale()))
		if !ok {
			return stateplugins.PanelInlineTab{}, false
		}
		for _, it := range meta.InlineTabs {
			if it.ID == inlineID {
				return it, true
			}
		}
		return stateplugins.PanelInlineTab{}, false
	}
	peekInline := func() (stateplugins.PanelInlineTab, bool) {
		meta, ok := a.popoutPluginTabMeta(pw.TabRef, locales.In(ui.Untrack(locales.ActiveLocale)))
		if !ok {
			return stateplugins.PanelInlineTab{}, false
		}
		for _, it := range meta.InlineTabs {
			if it.ID == inlineID {
				return it, true
			}
		}
		return stateplugins.PanelInlineTab{}, false
	}
	labelFn := func() string {
		if it, ok := readInline(); ok && it.Title != "" {
			return it.Title
		}
		return ""
	}
	tooltipFn := func() string {
		if it, ok := readInline(); ok && it.Tooltip != "" {
			return it.Tooltip
		}
		return labelFn()
	}

	keySuffix := fmt.Sprintf("%d-%s", pw.ID, inlineID)
	chipHoverSig := ui.NewSignal(false)
	chip := ui.Row().Key("pw-inline-tab-"+keySuffix).Group().Style(
		s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 2, 0, 0), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			bg, hoverBg := s.Transparent, cur.CardHover.Alpha(0.6)
			if it, ok := readInline(); ok && len(it.AgentColors) > 0 {
				agCol := popoutInlineSemanticColor(cur, it.AgentColors[0])
				if isCurrent() {
					bg, hoverBg = cur.CardHover.MixOklab(agCol, 0.16), cur.CardHover.MixOklab(agCol, 0.20)
				} else {
					bg, hoverBg = agCol.Alpha(0.09), agCol.Alpha(0.14)
				}
			} else if isCurrent() {
				bg, hoverBg = cur.CardHover, cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.Hover(s.Background(hoverBg)), theme.HoverAttr(cur.Animating))
		}),
	)
	chip.OnHover(func(in bool) { chipHoverSig.Set(in) })

	type leadingKey struct {
		favPtr    *ui.Bitmap
		badgeText string
		badgeIdx  int
		iconPtr   *ui.SVG
	}
	leadingMemo := ui.NewMemo(func() leadingKey {
		it, ok := readInline()
		if !ok {
			return leadingKey{iconPtr: icons.Globe}
		}
		if it.Favicon != nil {
			return leadingKey{favPtr: it.Favicon}
		}
		if it.BadgeText != "" {
			return leadingKey{badgeText: it.BadgeText, badgeIdx: it.BadgeColorIdx}
		}
		ic := it.Icon
		if ic == nil {
			ic = icons.Globe
		}
		return leadingKey{iconPtr: ic}
	})

	chip.Children(func() {
		sel := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "pw-inline-tab-sel-" + keySuffix, Role: ui.RoleTab, Label: labelFn,
			Tooltip: tooltipFn, TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneBare,
			OnClick: func() {
				if it, ok := peekInline(); ok && it.OnSelect != nil {
					it.OnSelect()
				}
			},
			ExtraStyle: []s.Attr{
				s.Height(s.Fill), s.Padding(0, 4, 0, 8), s.Align(s.Center), s.Cursor(controlCursor),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					fg := cur.Icon
					if isCurrent() {
						fg = cur.Ink
					}
					return s.Of(s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
				}),
			},
		}).AccessSelected(isCurrent)
		sel.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.DynamicOn(leadingMemo.Get, func(lk leadingKey) {
					if lk.favPtr != nil {
						ui.Box().Key("pw-inline-fav-"+keySuffix).Style(
							s.Width(14), s.Height(14), s.Radius(3), s.Overflow(s.Clip), s.NoShrink(true),
						).Children(func() {
							ui.Image(lk.favPtr).Fit(ui.Contain).Style(s.Width(14), s.Height(14), s.NoShrink(true))
						})
						return
					}
					if lk.badgeText != "" {
						badgeIdx := lk.badgeIdx
						ui.Box().Key("pw-inline-badge-"+keySuffix).Style(
							s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
								return s.Background(popoutInlineSemanticColor(cur, badgeIdx).Alpha(0.16))
							}),
						).Children(func() {
							ui.Text(lk.badgeText).Style(
								s.FontSize(9.5), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
								s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
									return popoutInlineSemanticColor(cur, badgeIdx)
								})),
							)
						})
						return
					}
					ic := lk.iconPtr
					if ic == nil {
						ic = icons.Globe
					}
					ui.Icon(ic).Key("pw-inline-ico-"+keySuffix).Style(s.Width(13), s.Height(13), s.NoShrink(true))
				})
				ui.Text(labelFn).Style(
					s.FontSize(13), s.MaxWidth(156), s.SingleLine(true), s.Ellipsis("…"),
				)
			})
		})

		closableMemo := ui.NewMemo(func() bool {
			if it, ok := readInline(); ok {
				return it.Closable
			}
			return true
		})
		ui.Show(closableMemo.Get, func() {
			closeLabelFn := func() string { return locales.PanelCloseTabLabel(labelFn()) }
			closeHoverSig := ui.NewSignal(false)
			closeBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: "pw-inline-tab-close-" + keySuffix, Label: closeLabelFn, Tooltip: closeLabelFn,
				TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneBare,
				OnHover: closeHoverSig.Set,
				OnClick: func() {
					if it, ok := peekInline(); ok && it.Closable && it.OnClose != nil {
						it.OnClose()
					}
				},
				ExtraStyle: []s.Attr{
					s.Width(16), s.Height(16), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						ch := closeHoverSig.Get()
						bgCol := s.Transparent
						if ch {
							bgCol = cur.Elevated
						}
						fg := cur.Icon
						if isCurrent() {
							fg = cur.Ink
						}
						opacity := float32(0)
						switch {
						case ch:
							opacity = 1
						case isCurrent() || chipHoverSig.Get():
							opacity = 0.60
						}
						return s.Of(s.Radius(cur.RSM), s.Background(bgCol), s.TextColor(fg), s.Opacity(opacity), theme.HoverAttr(cur.Animating))
					}),
				},
			})
			closeBtn.Children(func() {
				kit.AnimatedIcon("pw-inline-tab-close-ico-"+keySuffix, icons.Close, 11, s.Color{}, closeHoverSig)
			})
		})
	})
}
