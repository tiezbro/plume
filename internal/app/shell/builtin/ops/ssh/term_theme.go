// term_theme.go 基于 theme.Palette 与连续 p.DarkMix + theme.Lerp 派生 16 色终端配色，零硬编码 #hex，
// 并提供 plume.ssh 包内共用的 MyGo 1.0 响应式主题、语言与减弱动效读取辅助。
package ssh

import (
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func liveMessages(c *ui.Context, fallback locales.Messages) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return fallback
}

func peekMessages(c *ui.Context, fallback locales.Messages) locales.Messages {
	if c != nil {
		return locales.In(ui.Untrack(c.Locale))
	}
	return fallback
}

func (p *Plugin) reduceMotionFn(r ui.Reader[theme.Palette], extra ...bool) func() bool {
	forced := false
	for _, v := range extra {
		if v {
			forced = true
		}
	}
	themeReduced := theme.ReducedOf(r)
	return func() bool {
		return forced || themeReduced() || p.reduceMotion()
	}
}

func resolveStickyBg(reqBg s.Color, initPal, cur theme.Palette) s.Color {
	if !reqBg.IsSet() || reqBg == initPal.WindowBg {
		return cur.WindowBg
	}
	if reqBg == initPal.Sidebar {
		return cur.Sidebar
	}
	if reqBg == initPal.Shell {
		return cur.Shell
	}
	return reqBg
}

// buildSSHTerminalTheme 按当前 Palette 与连续 DarkMix 构建明暗无缝过渡的终端主题，
// 配合 terminal.Options.Theme/DarkTheme 与 term.SetTheme(th, th) 使用（严禁调用 term.UseTheme）。
func buildSSHTerminalTheme(pal theme.Palette) *terminal.Theme {
	bg := pal.Shell
	fg := pal.Ink
	mix := kit.QuantizedDarkMix(pal.DarkMix)
	sel := fg.Alpha(theme.Lerp(0.12, 0.16, mix))

	red := pal.Danger
	green := pal.Ok
	yellow := pal.Warning
	blue := theme.AccentBlue
	magenta := theme.AccentViolet
	cyan := theme.AccentBlue.MixOklab(theme.AccentEmerald, 0.50)

	bright := func(base s.Color) s.Color {
		return base.MixOklab(fg, theme.Lerp(0.14, 0.22, mix))
	}

	return &terminal.Theme{
		Background: bg,
		Foreground: fg,
		Cursor:     fg,
		CursorText: bg,
		Selection:  sel,
		Palette: [16]s.Color{
			bg.MixOklab(fg, 0.22), red, green, yellow,
			blue, magenta, cyan, pal.InkMuted,
			pal.InkFaint, bright(red), bright(green), bright(yellow),
			bright(blue), bright(magenta), bright(cyan), fg,
		},
	}
}

func (p *Plugin) buildNewHostCapsule(m locales.Messages, kp string) {
	c := ui.Current()
	r := theme.Reader()
	addLbl := func() string { return liveMessages(c, m).SshHostsAdd() }
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     kp + "ssh-add-host-btn",
		Label:   addLbl,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Height:  32,
		Padding: s.Padding(0, 10),
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				baseBg := cur.Ink.Alpha(theme.Lerp(0.045, 0.06, cur.DarkMix))
				hoverBg := cur.Ink.Alpha(theme.Lerp(0.08, 0.11, cur.DarkMix))
				return s.Of(
					s.Background(baseBg), s.TextColor(cur.Ink),
					s.Hover(s.Background(hoverBg)),
					s.Pressed(s.Background(cur.Elevated)),
					theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
				)
			}),
			theme.LivePressMotionState(),
		},
		OnClick: func() {
			p.openNewHostModal("")
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				kit.AnimatedIconGroup(kp+"ssh-add-host-plus", icons.Plus, 15, s.Color{})
				ui.Text(addLbl).Style(
					s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
			})
		},
	})
}

func (p *Plugin) buildSidebarSearchBox(m locales.Messages, kp string) {
	c := ui.Current()
	r := theme.Reader()
	phFn := func() string { return liveMessages(c, m).SshHostsSearchPlaceholder() }

	box := ui.Row().Key(kp+"ssh-host-search-box").Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(6),
		s.Align(s.Center), s.BorderWidth(1), s.BorderColor(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.Ink.Alpha(theme.Lerp(0.035, 0.08, cur.DarkMix))),
				s.Hover(s.Background(cur.Ink.Alpha(theme.Lerp(0.05, 0.105, cur.DarkMix)))),
				s.FocusWithin(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix))),
					s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix))),
				),
			)
		}),
		theme.HoverOf(r),
	)
	box.Children(func() {
		ui.Icon(icons.Search).Style(
			s.Width(13.5), s.Height(13.5), s.NoShrink(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
		ti := ui.TextInputBase(p.ui.hostSearch).
			Placeholder(phFn).
			OnChange(func() {
				p.hostSearch = p.ui.hostSearch.Peek()
			}).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Mods == 0 && k.Key == ui.KeyEscape && p.ui.hostSearch.Peek() != "" {
					k.SetText("")
					p.setHostSearch("")
					return true
				}
				return false
			})
		in := ti.Key(kp+"ssh-host-search-in").
			Label(phFn).
			Style(
				s.FontSize(12.5), s.Grow(1), s.MinWidth(0),
				s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		if kp == "" {
			in.Ref(&p.hostSearchEl)
		}
		ui.Show(func() bool { return p.ui.hostSearch.Get() != "" }, func() {
			clrLbl := func() string { return liveMessages(c, m).CommonCancel() }
			action.IconButton(action.IconSpec{
				Key:      kp + "ssh-host-search-clr",
				Icon:     icons.Close,
				Label:    clrLbl,
				Tooltip:  clrLbl,
				Size:     22,
				IconSize: 13,
				OnClick:  func() { p.setHostSearch("") },
			})
		})
	})
}

func (p *Plugin) buildSidebarOpsBar(m locales.Messages, kp string) {
	c := ui.Current()
	ui.Row().Key(kp+"ssh-left-actions").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
		p.buildSidebarOpsButton(kp+"ssh-batch-open-btn", func() string { return liveMessages(c, m).SshHostsBatch() }, icons.Terminal, func() {
			p.openBatchModal()
		})
		p.buildSidebarOpsButton(kp+"ssh-import-xlsx-btn", func() string { return liveMessages(c, m).SshHostsImport() }, icons.FileSpreadsheet, func() {
			p.openImportDialog(peekMessages(c, m))
		})
		expLbl := func() string { return liveMessages(c, m).SshHostsExportTemplate() }
		action.IconButton(action.IconSpec{
			Key:              kp + "ssh-export-tpl-btn",
			Icon:             icons.Download,
			Label:            expLbl,
			Tooltip:          expLbl,
			TooltipPlacement: theme.TooltipBottom,
			Size:             28,
			IconSize:         14,
			ShrinkZero:       true,
			OnClick:          func() { p.exportTemplateToDownloads(peekMessages(c, m)) },
		})
	})
}

func (p *Plugin) buildSidebarOpsButton(key string, labelFn func() string, icon *ui.SVG, onClick func()) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              key,
		Label:            labelFn,
		Tooltip:          labelFn,
		TooltipPlacement: theme.TooltipBottom,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           28,
		Padding:          s.Padding(0, 6),
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				return s.Of(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.025, 0.065, cur.DarkMix))),
					s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
					theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
				)
			}),
			theme.LivePressMotionState(),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				kit.AnimatedIconGroup(key+"-ic", icon, 13.5, s.Color{})
				ui.Text(labelFn).Style(s.FontSize(12), s.FontWeight(theme.WeightRegular), s.SingleLine(true), s.MinWidth(0))
			})
		},
	})
}
