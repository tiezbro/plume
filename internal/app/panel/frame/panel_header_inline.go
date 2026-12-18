// panel_header_inline.go 渲染右侧面板顶栏的内联子标签芯片（站点 Favicon/首字母徽章、
// Agent 协作氛围底色、16px 一键静音按钮与中键关闭），消除多子标签插件的双重导航栏。
package frame

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func inlineHeaderSemanticColor(cur theme.Palette, idx int) s.Color {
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

type inlineTabLeadingKey struct {
	favPtr    *ui.Bitmap
	badgeText string
	badgeIdx  int
	iconPtr   *ui.SVG
}

// buildInlineTabLeading 渲染内联顶栏标签左侧的页面标识：
// 永远优先展示真实站点 Favicon，其次柔和首字母站点徽章，最后回落到常规图标，
// 绝不用状态小圆点覆盖网站 Logo。
func buildInlineTabLeading(
	pal ui.Reader[theme.Palette],
	keySuffix string,
	readInline func() (stateplugins.PanelInlineTab, bool),
) {
	leadingMemo := ui.NewMemo(func() inlineTabLeadingKey {
		it, ok := readInline()
		if !ok {
			return inlineTabLeadingKey{iconPtr: icons.Globe}
		}
		if it.Favicon != nil {
			return inlineTabLeadingKey{favPtr: it.Favicon}
		}
		if it.BadgeText != "" {
			return inlineTabLeadingKey{badgeText: it.BadgeText, badgeIdx: it.BadgeColorIdx}
		}
		ic := it.Icon
		if ic == nil {
			ic = icons.Globe
		}
		return inlineTabLeadingKey{iconPtr: ic}
	})
	ui.DynamicOn(leadingMemo.Get, func(lk inlineTabLeadingKey) {
		if lk.favPtr != nil {
			ui.Box().Key("panel-inline-fav-"+keySuffix).Style(
				s.Width(14), s.Height(14), s.Radius(3), s.Overflow(s.Clip), s.NoShrink(true),
			).Children(func() {
				ui.Image(lk.favPtr).Fit(ui.Contain).Style(s.Width(14), s.Height(14), s.NoShrink(true))
			})
			return
		}
		if lk.badgeText != "" {
			badgeIdx := lk.badgeIdx
			ui.Box().Key("panel-inline-badge-"+keySuffix).Style(
				s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Background(inlineHeaderSemanticColor(cur, badgeIdx).Alpha(0.16))
				}),
			).Children(func() {
				ui.Text(lk.badgeText).Style(
					s.FontSize(9.5), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						return inlineHeaderSemanticColor(cur, badgeIdx)
					})),
				)
			})
			return
		}
		ic := lk.iconPtr
		if ic == nil {
			ic = icons.Globe
		}
		ui.Icon(ic).Key("panel-inline-ico-"+keySuffix).Style(s.Width(13), s.Height(13), s.NoShrink(true))
	})
}

// inlineTabSurfaceColors 返回顶栏内联网页标签的胶囊背景色与悬停色：
// 被 Agent 操作时叠加极克制柔和的专属氛围底色（零圆点、零底部线条），结束操作后自然恢复常规透明/浅灰胶囊。
func inlineTabSurfaceColors(cur theme.Palette, it stateplugins.PanelInlineTab, ok, active bool) (bg, hoverBg s.Color) {
	if ok && len(it.AgentColors) > 0 {
		agCol := inlineHeaderSemanticColor(cur, it.AgentColors[0])
		if active {
			return cur.CardHover.MixOklab(agCol, 0.16), cur.CardHover.MixOklab(agCol, 0.20)
		}
		return agCol.Alpha(0.09), agCol.Alpha(0.14)
	}
	if active {
		return cur.CardHover, cur.CardHover
	}
	return s.Transparent, cur.CardHover.Alpha(0.6)
}

// buildInlineTabAudioBtn 在内联网页标签发声或静音时渲染 16px 圆形一键静音/恢复按钮。
func buildInlineTabAudioBtn(
	pal ui.Reader[theme.Palette],
	keySuffix string,
	readInline func() (stateplugins.PanelInlineTab, bool),
	peekInline func() (stateplugins.PanelInlineTab, bool),
) {
	showAudioMemo := ui.NewMemo(func() bool {
		if it, ok := readInline(); ok {
			return it.Audible || it.AudioMuted
		}
		return false
	})
	ui.Show(showAudioMemo.Get, func() {
		mutedMemo := ui.NewMemo(func() bool {
			if it, ok := readInline(); ok {
				return it.AudioMuted
			}
			return false
		})
		ui.DynamicOn(mutedMemo.Get, func(muted bool) {
			ic := icons.Volume2
			if muted {
				ic = icons.VolumeX
			}
			action.IconButton(action.IconSpec{
				Key:        "panel-inline-audio-" + keySuffix,
				Icon:       ic,
				Label:      func() string { return "Audio" },
				Size:       16,
				IconSize:   10.5,
				NoTooltip:  true,
				ShrinkZero: true,
				OnClick: func() {
					if it, ok := peekInline(); ok && it.OnToggleMute != nil {
						it.OnToggleMute()
					}
				},
			}).Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RPill) }))
		})
	})
}

func (c *Controller) lookupInlinePanelTab(ref statewf.PanelTabRef, inlineID string, m locales.Messages) (stateplugins.PanelInlineTab, bool) {
	if !ref.Valid() || inlineID == "" {
		return stateplugins.PanelInlineTab{}, false
	}
	meta, ok := c.panelTabMeta(ref, m)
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

// buildPanelInlineTabChip 在顶层面板标签栏中直接渲染多子标签插件（如内置浏览器）的平级子标签芯片，
// 统一呈现站点 Favicon/彩色首字母徽章、页面标题、多 Agent 协作指示、静音开关与关闭交互，彻底消除双重导航栏。
func (c *Controller) buildPanelInlineTabChip(
	ref statewf.PanelTabRef,
	inlineID string,
	inlineVer ui.Reader[uint64],
	isCurrent func() bool,
	initNeedReveal bool,
	revealSeq ui.Reader[uint64],
	multiTabFn func() bool,
	edgePos func() (isFirst, isLast bool),
	scroll ui.Element,
	scrollSt *ui.ScrollState,
	wrapSize ui.Reader[ui.Size],
) {
	controlCursor := theme.ControlCursor()
	uiCtx := currentUIContext()
	pal := theme.Reader()
	msgsFn := func() locales.Messages {
		if uiCtx != nil {
			return locales.In(uiCtx.Locale())
		}
		return locales.In("")
	}
	readInline := func() (stateplugins.PanelInlineTab, bool) {
		_ = c.app.Signals.Watch(kit.DomainPanel)
		_ = c.app.Signals.Watch(kit.DomainPlugins)
		if inlineVer != nil {
			_ = inlineVer.Get()
		}
		return c.lookupInlinePanelTab(ref, inlineID, msgsFn())
	}
	peekInline := func() (stateplugins.PanelInlineTab, bool) {
		return c.lookupInlinePanelTab(ref, inlineID, locales.In(ui.Untrack(locales.ActiveLocale)))
	}
	labelFn := func() string {
		if it, ok := readInline(); ok && it.Title != "" {
			return it.Title
		}
		return c.TabLabelFor(ref, msgsFn())
	}
	tooltipFn := func() string {
		if it, ok := readInline(); ok && it.Tooltip != "" {
			return it.Tooltip
		}
		return labelFn()
	}

	tabID := ref.ID
	keySuffix := fmt.Sprintf("%d-%s", tabID, inlineID)
	chipHoverSig := ui.NewSignal(false)

	chip := ui.Row().Key("panel-inline-tab-"+keySuffix).Group().Style(
		s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 2, 0, 0), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			it, ok := readInline()
			bg, hoverBg := inlineTabSurfaceColors(cur, it, ok, isCurrent())
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.Hover(s.Background(hoverBg)), theme.HoverAttr(cur.Animating))
		}),
	)
	chip.OnHover(func(in bool) { chipHoverSig.Set(in) })
	attachTabRevealEffect(uiCtx, chip, isCurrent, initNeedReveal, revealSeq, edgePos, scroll, scrollSt, wrapSize)

	middleDown := false
	attachMiddleClose := func(el ui.Element) {
		el.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 2 {
					middleDown = true
				}
			case ui.PointerCancel:
				middleDown = false
			case ui.PointerRelease:
				if ev.Button != 2 {
					return
				}
				matched := middleDown
				middleDown = false
				r := chip.Bounds()
				if matched && r.W > 0 && r.H > 0 &&
					ev.Window.X >= r.X && ev.Window.Y >= r.Y &&
					ev.Window.X <= r.X+r.W && ev.Window.Y <= r.Y+r.H {
					if it, ok := peekInline(); ok && it.Closable && it.OnClose != nil {
						it.OnClose()
					}
				}
			}
		})
	}
	attachMiddleClose(chip)

	chip.Children(func() {
		sel := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "panel-inline-tab-sel-" + keySuffix, Role: ui.RoleTab, Label: labelFn,
			Tooltip: tooltipFn, TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneBare,
			OnClick: func() {
				c.Select(tabID)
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
				buildInlineTabLeading(pal, keySuffix, readInline)
				ui.Text(labelFn).Style(
					s.FontSize(13),
					s.MaxWidth(func() s.Length {
						if multiTabFn() && !isCurrent() {
							return s.Px(108)
						}
						return s.Px(144)
					}),
					s.SingleLine(true), s.Ellipsis("…"),
				)
			})
		})
		attachMiddleClose(sel)
		buildInlineTabAudioBtn(pal, keySuffix, readInline, peekInline)

		closableMemo := ui.NewMemo(func() bool {
			if it, ok := readInline(); ok {
				return it.Closable
			}
			return true
		})
		ui.Show(closableMemo.Get, func() {
			buildTabCloseButton(
				pal, controlCursor,
				"panel-inline-tab-close-"+keySuffix, "panel-inline-tab-close-ico-"+keySuffix,
				labelFn, isCurrent, chipHoverSig, func() {
					if it, ok := peekInline(); ok && it.Closable && it.OnClose != nil {
						it.OnClose()
					}
				}, attachMiddleClose,
			)
		})
	})
}
