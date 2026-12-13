// overlays.go 渲染环境卡片的全部子浮层菜单与确认弹窗（打开方式、Git 分支、Git 操作、分区显隐与默认分支确认）。
package environment

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	openInMenuIconSlotW   float32 = 18
	openInMenuBitmapSize  float32 = 16
	openInMenuSVGSize     float32 = 14
	openInMenuCheckSize   float32 = 13.5
	sectionsMenuHeaderPad float32 = 4
)

// BuildOverlays 在顶层 Overlay 中挂载当前已打开的环境卡片子菜单与默认分支确认弹窗，由主窗口全局浮层入口统一调用。
func BuildOverlays(m locales.Messages, st *State, host Host, sections []SectionSnapshot) {
	if st == nil {
		return
	}
	ui.Show(func() bool {
		_ = st.Version()
		return st.OpenInMenu
	}, func() {
		buildOpenInPopover(m, st, host)
	})
	ui.Show(func() bool {
		_ = st.Version()
		return st.BranchMenu
	}, func() {
		buildBranchPopover(m, st, host)
	})
	ui.Show(func() bool {
		_ = st.Version()
		return st.GitActionsMenu
	}, func() {
		buildGitActionsPopover(m, st, host)
	})
	type secAnchorKey struct {
		open     bool
		usePoint bool
	}
	ui.DynamicOn(func() secAnchorKey {
		_ = st.Version()
		return secAnchorKey{open: st.SectionsMenu, usePoint: st.UsePointAnchor}
	}, func(k secAnchorKey) {
		if k.open {
			buildSectionsPopover(m, st, host, sections)
		}
	})
	ui.Show(func() bool {
		_ = st.Version()
		return st.GitWork.ConfirmDefault != nil
	}, func() {
		buildDefaultBranchConfirmDialog(m, st, host)
	})
}

func buildOpenInPopover(m locales.Messages, st *State, host Host) {
	if len(host.OpenTargets) == 0 {
		ui.Current().Post(func() {
			st.OpenInMenu = false
			st.Touch()
		})
		return
	}
	cur := selectOpenTarget(host.OpenTargets, host.SelectedOpenID)

	overlay.Popover(overlay.PopoverSpec{
		Key:       "env-openin-popover",
		Anchor:    st.OpenInAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     overlay.PopoverWidthDefault,
		WidthMode: overlay.WidthMatchAnchor,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return m.EnvSectionOpenIn() },
		OnClose: func() {
			st.OpenInMenu = false
			st.Touch()
		},
		Body: func(ui.Element) {
			for _, target := range host.OpenTargets {
				t := target
				selected := t.ID == cur.ID
				onPick := func() {
					st.OpenInMenu = false
					st.Touch()
					if host.OnSelectOpenTarget != nil {
						host.OnSelectOpenTarget(t.ID)
					}
					if host.OnOpenProject != nil {
						host.OnOpenProject(t.ID, host.CWD)
					}
				}
				if t.Icon != nil {
					buildBitmapMenuItem("env-openin-item-"+t.ID, t.Label, t.Icon, selected, onPick)
					continue
				}
				iconSVG, _ := openTargetIcons(t)
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "env-openin-item-" + t.ID,
					Title:    t.Label,
					Icon:     iconSVG,
					IconSize: openInMenuSVGSize,
					Selected: func() bool { return selected },
					OnClick:  onPick,
				})
			}
		},
	})
}

func buildSectionsPopover(m locales.Messages, st *State, host Host, sections []SectionSnapshot) {
	controlCursor := theme.ControlCursor()

	catalog := MenuCatalog(sections)
	if len(catalog) == 0 {
		ui.Current().Post(func() {
			st.SectionsMenu = false
			st.UsePointAnchor = false
			st.Touch()
		})
		return
	}

	align := overlay.AlignEnd
	if st.UsePointAnchor {
		align = overlay.AlignStart
	}
	spec := overlay.PopoverSpec{
		Key:       "env-sections-popover",
		Placement: overlay.PlacementBottom,
		Align:     align,
		Width:     overlay.PopoverWidthDefault,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return m.EnvSectionsTitle() },
		OnClose: func() {
			st.SectionsMenu = false
			st.UsePointAnchor = false
			st.Touch()
		},
		Body: func(ui.Element) {
			r := theme.Reader()
			showAllText := "Show all"
			if m.EnvSectionsTitle() == "显示哪些内容" {
				showAllText = "全部显示"
			}
			ui.Row().Key("env-sections-hdr").Style(
				s.Width(s.Fill), s.Padding(sectionsMenuHeaderPad, theme.Space10, theme.Space4, theme.Space10),
				s.Align(s.Center), s.Gap(theme.Space6),
			).Children(func() {
				ui.Text(m.EnvSectionsTitle()).Style(
					s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				ui.Show(func() bool {
					return len(host.currentPrefs().Hidden) > 0 && host.OnSavePrefs != nil
				}, func() {
					resetBtn := ui.ButtonBase().Key("env-sec-show-all").Label(showAllText).Style(
						s.Height(20), s.Padding(0, theme.Space4), s.Cursor(controlCursor), s.Align(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(
								s.Radius(cur.RSM), s.Background(s.Transparent),
								s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating),
							)
						}),
					)
					resetBtn.Children(func() {
						ui.Text(showAllText).Style(
							s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
							s.SingleLine(true),
						)
					})
					resetBtn.OnClick(func() {
						next := host.currentPrefs().Normalized()
						next.Hidden = nil
						host.OnSavePrefs(next)
					})
				})
			})
			for _, meta := range catalog {
				secID := meta.ID
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "env-sec-toggle-" + string(secID),
					Title:    meta.Label,
					Selected: func() bool { return !host.currentPrefs().IsHidden(secID) },
					OnClick: func() {
						// 若菜单原本锚定空态按钮，恢复分区会让空态按钮卸载；提前固化为坐标锚点确保可连续勾选。
						if !st.UsePointAnchor && st.SectionsAnchor.Valid() {
							if r := st.SectionsAnchor.Bounds(); r.W > 0 || r.H > 0 {
								st.UsePointAnchor = true
								st.SectionsPoint = ui.Point{X: r.X, Y: r.Y + r.H + overlay.PopoverGap}
								st.Touch()
							}
						}
						if host.OnSavePrefs != nil {
							host.OnSavePrefs(host.currentPrefs().ToggleHidden(secID))
						}
					},
				})
			}
		},
	}
	if st.UsePointAnchor {
		spec.FromPoint = true
		spec.Point = st.SectionsPoint
	} else {
		spec.Anchor = st.SectionsAnchor
	}
	overlay.Popover(spec)
}

func buildBitmapMenuItem(key, title string, bmp *ui.Bitmap, selected bool, onClick func()) {
	r := theme.Reader()
	btn := ui.ButtonBase().Key(key).Style(
		s.Width(s.Fill), s.Height(overlay.PopoverMenuRowH),
		s.Padding(0, theme.Space8), s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Role(ui.RoleMenuItem).Label(title)
	btn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(openInMenuIconSlotW), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Image(bmp).Fit(ui.Contain).Style(s.Width(openInMenuBitmapSize), s.Height(openInMenuBitmapSize))
			})
			ui.Text(title).Style(
				s.FontSize(theme.FontTitle),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.SingleLine(true),
				s.Grow(1),
				s.MinWidth(0),
			)
			if selected {
				ui.Icon(icons.Check).Style(
					s.Width(openInMenuCheckSize),
					s.Height(openInMenuCheckSize),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
					s.NoShrink(true),
				)
			}
		})
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}
