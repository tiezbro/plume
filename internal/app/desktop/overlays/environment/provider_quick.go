// provider_quick.go 实现概览/环境卡片顶部的快捷面板入口（审查、文件、终端、插件 >）与零位移「插件」子菜单浮层。
package registry

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	quickPanelRowHeight float32 = 28
	quickPanelIconSize  float32 = 15
	pluginsPopoverWidth float32 = 268
	pluginsPopoverMaxH  float32 = 340
)

type quickPanelsProvider struct{}

// NewQuickPanelsProvider 返回概览卡片顶部快捷面板入口分节提供器（PlaceHead, Order -10）。
func NewQuickPanelsProvider() SectionProvider { return quickPanelsProvider{} }

func (quickPanelsProvider) ID() environment.SectionID { return SectionQuickPanels }
func (quickPanelsProvider) Place() environment.Place  { return environment.PlaceHead }
func (quickPanelsProvider) Order() int                { return -10 }
func (quickPanelsProvider) Title(ctx ProviderContext) string {
	return ctx.Messages.EnvRegSectionQuickPanels()
}
func (quickPanelsProvider) Attention(ProviderContext) string { return "" }

func (quickPanelsProvider) Build(ctx ProviderContext) environment.SectionSnapshot {
	snap := environment.SectionSnapshot{
		ID:    SectionQuickPanels,
		Place: environment.PlaceHead,
		Order: -10,
		Label: ctx.Messages.EnvRegSectionQuickPanels(),
	}
	if !ctx.QuickPanelsEnabled {
		return snap
	}
	snap.HasContent = true
	snap.Render = func() {
		renderQuickPanelsSection(ctx)
	}
	return snap
}

func renderQuickPanelsSection(ctx ProviderContext) {
	rt := ctx.Runtime
	badge := ""
	if ctx.ReviewBadgeCount > 0 {
		badge = strconv.Itoa(ctx.ReviewBadgeCount)
	}
	ui.Column().Key("env-quick-panels").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		renderQuickPanelRow("env-quick-review", icons.FileDiff, locales.EnvRegQuickReview(), badge, false, nil, nil, ctx.OnOpenReview)
		renderQuickPanelRow("env-quick-files", icons.FolderOpen, locales.EnvRegQuickFiles(), "", false, nil, nil, ctx.OnOpenFiles)
		renderQuickPanelRow("env-quick-terminal", icons.SquareTerminal, locales.EnvRegQuickTerminal(), "", false, nil, nil, ctx.OnOpenTerminal)

		var anchor *ui.Element
		var openFn func() bool
		if rt != nil {
			anchor = &rt.PluginsAnchor
			openFn = func() bool {
				_ = rt.Version()
				return rt.PluginsMenuOpen
			}
		}
		renderQuickPanelRow("env-quick-plugins", icons.Puzzle, locales.EnvRegQuickPlugins(), "", true, anchor, openFn, func() {
			if ctx.EnvState != nil {
				ctx.EnvState.CloseMenus()
			}
			if rt != nil {
				next := !rt.PluginsMenuOpen
				rt.CloseMenus()
				rt.PluginsMenuOpen = next
				rt.Touch()
			} else if ctx.OnOpenPluginMarket != nil {
				ctx.OnOpenPluginMarket()
			}
		})
	})
}

// renderQuickPanelRow 渲染概览卡片顶部高频快捷入口行；严格禁挂载 PressScale，防止「插件 >」子菜单弹出抖动。
func renderQuickPanelRow(
	key string,
	ic *ui.SVG,
	title, badge string,
	hasSubmenu bool,
	anchor *ui.Element,
	openFn func() bool,
	onClick func(),
) {
	r := theme.Reader()
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key, Label: func() string { return title },
		Tone: primitive.ToneGhost, Radius: primitive.RadiusBtn,
	}).Group().Style(
		s.Width(s.Fill), s.Height(quickPanelRowHeight),
		s.Padding(0, theme.Space10), s.Align(s.Center), s.Justify(s.Start),
		s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			baseBg := s.Transparent
			if openFn != nil && openFn() {
				baseBg = cur.CardHover
			}
			return s.Of(
				s.Radius(cur.RBtn), s.Background(baseBg),
				s.Hover(s.Background(cur.CardHover)),
				s.Pressed(s.Background(cur.Elevated)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)
	if anchor != nil {
		btn.Ref(anchor)
	}
	if openFn != nil {
		btn.Expanded(openFn)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10), s.MinWidth(0)).Children(func() {
			ui.Box().Style(
				s.Width(16), s.Height(16), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.TextColor(cur.InkMuted),
						s.GroupHover(s.TextColor(cur.Ink)),
						s.GroupPressed(s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			).Children(func() {
				action.AnimatedIconGroup(key+"-ic", ic, quickPanelIconSize, s.Color{})
			})
			ui.Text(title).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.TextColor(cur.Ink.Alpha(0.88)),
						s.GroupHover(s.TextColor(cur.Ink)),
						s.GroupPressed(s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
				s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)
			if badge != "" {
				ui.Box().Style(
					s.Padding(1, 6), s.Radius(999), s.NoShrink(true),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Elevated })),
				).Children(func() {
					ui.Text(badge).Style(
						s.FontSize(theme.FontMicro), s.FontFeatures("tnum"), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
						s.SingleLine(true),
					)
				})
			}
			if hasSubmenu {
				ui.Icon(icons.Chevron).Style(
					s.Width(12), s.Height(12), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.TextColor(cur.InkFaint),
							s.GroupHover(s.TextColor(cur.InkMuted)),
							theme.HoverAttr(cur.Animating),
						)
					}),
				)
			}
		})
	})
}

func buildPluginsMenuPopover(ctx ProviderContext) {
	rt := ctx.Runtime
	if rt == nil {
		return
	}
	closeMenu := func() {
		rt.PluginsMenuOpen = false
		rt.Touch()
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "env-plugins-popover",
		Anchor:    rt.PluginsAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     pluginsPopoverWidth,
		WidthMode: overlay.WidthMatchAnchor,
		MaxHeight: pluginsPopoverMaxH,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     locales.EnvRegQuickPlugins,
		OnClose:   closeMenu,
		Body: func(ui.Element) {
			if len(ctx.PluginEntries) == 0 {
				overlay.MenuEmpty(locales.EnvRegPluginsEmpty())
			} else {
				prevGroup := ""
				for _, raw := range ctx.PluginEntries {
					item := raw
					if prevGroup != "" && item.Group != "" && item.Group != prevGroup {
						overlay.MenuSeparator()
					}
					prevGroup = item.Group
					ic := item.Icon
					if ic == nil {
						ic = icons.Puzzle
					}
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:      "env-plug-item-" + item.Key,
						Title:    item.Title,
						Icon:     ic,
						IconSize: 14,
						OnClick: func() {
							closeMenu()
							if item.OnClick != nil {
								item.OnClick()
							}
						},
					})
				}
			}
			if ctx.OnOpenPluginMarket != nil {
				overlay.MenuSeparator()
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "env-plug-market",
					Title:    locales.EnvRegPluginsMarket(),
					Icon:     icons.Puzzle,
					IconSize: 14,
					OnClick: func() {
						closeMenu()
						ctx.OnOpenPluginMarket()
					},
				})
			}
		},
	})
}
