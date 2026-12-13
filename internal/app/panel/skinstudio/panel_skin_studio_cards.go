// panel_skin_studio_cards.go 渲染换肤工坊自适应画廊网格、皮肤预览卡（悬停操作钮与选中内环）、虚线保存卡及全出血缩略图。
package skinstudio

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildSkinStudioGrid(msgsFn func() locales.Messages, cols int, selMemo *ui.Memo[quickSelectionSnap]) {
	skins := a.skinStudio.View.Skins
	totalItems := len(skins) + 1 // 最后一项为「保存当前皮肤」虚线卡
	ui.Column().Key("skin-studio-grid").Style(s.Width(s.Fill), s.Gap(skinStudioGridGap)).Children(func() {
		for start := 0; start < totalItems; start += cols {
			ui.Row().Key(fmt.Sprintf("skin-row-%d", start)).Style(
				s.Width(s.Fill), s.Gap(skinStudioGridGap), s.Align(s.Stretch),
			).Children(func() {
				for col := 0; col < cols; col++ {
					idx := start + col
					if idx < len(skins) {
						a.buildSkinStudioCard(msgsFn, skins[idx], selMemo)
					} else if idx == len(skins) {
						a.buildSkinStudioAddCard(msgsFn, selMemo)
					} else {
						ui.Box().Style(s.Grow(1), s.MinWidth(0))
					}
				}
			})
		}
	})
}

func (a *view) buildSkinStudioCard(msgsFn func() locales.Messages, skin skinstudio.StudioSkin, selMemo *ui.Memo[quickSelectionSnap]) {
	pal := theme.Reader()
	skinID := skin.ID
	nameFn := func() string { return SkinStudioDisplayName(msgsFn(), skin) }
	isSelected := ui.NewMemo(func() bool {
		sel := selMemo.Get()
		return sel.hasActive && sel.activeSkinID == skinID
	})
	card := ui.Box().Key("skin-card-"+skinID).Group().Style(
		s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			sel := isSelected.Get()
			borderCol := cur.Line
			if sel {
				borderCol = cur.Accent
			}
			attrs := []s.Attr{s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(borderCol), theme.HoverAttr(cur.Animating)}
			if !sel {
				attrs = append(attrs, s.Hover(s.BorderColor(cur.Accent)))
			}
			return s.Of(attrs...)
		}),
	)
	card.DrawOver(func(painter *ui.Painter, r ui.Rect) {
		if !isSelected.Peek() {
			return
		}
		cur := pal.Peek()
		inner := ui.Rect{X: r.X + 2, Y: r.Y + 2, W: max(float32(0), r.W-4), H: max(float32(0), r.H-4)}
		painter.Border(inner, cur.AccentDim, 2, max(float32(0), cur.RCard-2))
	})
	firstSel := true
	ui.Watch(isSelected.Get, func(_, _ bool) {
		if firstSel {
			firstSel = false
			return
		}
		card.Repaint()
	})
	theme.RepaintOn(card, pal)

	actionsW := float32(20)
	if !skin.IsReadOnly() {
		actionsW = 44
	}
	revealRightPad := 10 + actionsW + 6

	card.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       "skin-pick-" + skinID,
			Label:     func() string { return msgsFn().SkinStudioApply(nameFn()) },
			Tone:      primitive.ToneBare,
			FillWidth: true,
			Align:     s.Stretch,
			OnClick: func() {
				if !isSelected.Peek() {
					id := skinID
					a.applySkinStudioID(&id)
				}
			},
			Children: func(primitive.InteractiveState) {
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					buildSkinThumb("skin-thumb-"+skinID, skin.ToSkin(), skinStudioThumbHeight)
					ui.Row().Style(
						s.Width(s.Fill), s.MinHeight(skinStudioNameHeight),
						s.Padding(6, 10, 6, 10),
						s.GroupHover(s.Padding(6, revealRightPad, 6, 10)),
						s.GroupFocusWithin(s.Padding(6, revealRightPad, 6, 10)),
						s.Gap(5), s.Align(s.Center),
					).Children(func() {
						if skin.PluginID != "" {
							ui.Box().Key("skin-plugin-badge-" + skinID).Style(s.NoShrink(true)).Tooltip(skin.PluginID).Children(func() {
								ui.Icon(icons.Puzzle).Style(
									s.Width(12), s.Height(12),
									s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
								)
							})
						}
						ui.Text(nameFn).Style(
							s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
					})
				})
			},
		})

		ui.Show(isSelected, func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(6), s.Right(6), s.Width(18), s.Height(18), s.Radius(9),
				s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })), s.Align(s.Center), s.Justify(s.Center),
			).IgnoreInput(true).Children(func() {
				ui.Icon(icons.Check).Style(s.Width(12), s.Height(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.OnAccent })))
			})
		})

		// 复制/删除迷你圆按钮：常态透明、悬停或聚焦卡片时淡入（保持挂载以支持键盘焦点与测试点击）。
		actionsWrap := ui.Row().Key("skin-actions-"+skinID).Style(
			s.Position(s.Absolute), s.Right(10), s.Bottom(8),
			s.Height(20), s.Gap(4), s.Align(s.Center),
			s.Opacity(0),
			s.GroupHover(s.Opacity(1)),
			s.GroupFocusWithin(s.Opacity(1)),
			theme.HoverOf(pal),
		)
		actionsWrap.Children(func() {
			action.IconButton(action.IconSpec{
				Key:        "skin-copy-" + skinID,
				Icon:       icons.Copy,
				Label:      func() string { return msgsFn().SkinStudioCopyNamed(nameFn()) },
				Tooltip:    func() string { return msgsFn().SkinStudioCopy() },
				Size:       20,
				IconSize:   11,
				Radius:     10,
				Tone:       action.IconToneSubtle,
				ShrinkZero: true,
				OnClick:    func() { a.copySkinStudioJSON(msgsFn(), skin) },
			})
			if !skin.IsReadOnly() {
				target := skin.Clone()
				action.IconButton(action.IconSpec{
					Key:        "skin-del-" + skinID,
					Icon:       icons.Trash2,
					Label:      func() string { return msgsFn().SkinStudioRemoveNamed(nameFn()) },
					Tooltip:    func() string { return msgsFn().SkinStudioRemove() },
					Size:       20,
					IconSize:   11,
					Radius:     10,
					Tone:       action.IconToneSubtle,
					ShrinkZero: true,
					OnClick: func() {
						a.skinStudio.RemoveConfirm = &target
						a.signals.Notify(kit.DomainOverlays)
					},
				})
			}
		})
	})
}

func (a *view) buildSkinStudioAddCard(msgsFn func() locales.Messages, selMemo *ui.Memo[quickSelectionSnap]) {
	pal := theme.Reader()
	hasActiveMemo := ui.NewMemo(func() bool { return selMemo.Get().hasActive })
	saveLabelFn := func() string { return msgsFn().SkinStudioSaveCurrent() }
	action.CardSurface(primitive.ClickableBoxSpec{
		Key:       "skin-save-current",
		Label:     saveLabelFn,
		Tone:      primitive.ToneBare,
		Radius:    primitive.RadiusCard,
		MinHeight: skinStudioAddMinHeight,
		Padding:   s.Padding(8),
		Align:     s.Center,
		Justify:   s.Center,
		Disabled:  func() bool { return !hasActiveMemo.Get() },
		Tooltip: func() string {
			if hasActiveMemo.Get() {
				return ""
			}
			return msgsFn().SkinStudioSaveNeedsSkin()
		},
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0), s.BorderWidth(1), s.BorderStyle(s.Dashed),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if !hasActiveMemo.Get() {
					return s.Of(s.Radius(cur.RCard), s.BorderColor(cur.Line), s.Opacity(0.45))
				}
				return s.Of(
					s.Radius(cur.RCard), s.BorderColor(cur.Line),
					s.Hover(s.BorderColor(cur.Accent), s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			active, hasActive := a.activeStudioSkin()
			if !hasActive {
				return
			}
			m := msgsFn()
			a.skinStudio.ActionErr = nil
			baseName := SkinStudioDisplayName(m, active)
			if strings.TrimSpace(baseName) == "" {
				a.skinStudio.SaveName = m.SkinStudioCurrentCopyName()
			} else {
				a.skinStudio.SaveName = m.SkinStudioCopyName(baseName)
			}
			a.skinStudio.SaveDialogOpen = true
			a.skinStudio.SaveFocusPending = true
			a.signals.Notify(kit.DomainOverlays)
		},
		Children: func(primitive.InteractiveState) {
			fgDyn := theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if hasActiveMemo.Get() {
					return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Accent)))
				}
				return s.TextColor(cur.InkFaint)
			})
			ui.Column().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(icons.Plus).Style(s.Width(20), s.Height(20), fgDyn)
				ui.Text(saveLabelFn).Style(s.FontSize(theme.FontControl), s.SingleLine(true), fgDyn)
			})
		},
	})
}

func previewPaletteForSkin(skin skinstudio.Skin) theme.Palette {
	ov := buildThemeSkinOverrideFromSkin(skin.Name, skin)
	accent := ov.Accent
	if accent.A == 0 {
		accent = theme.AccentBlue
	}
	return theme.ApplySkin(theme.Compute(ov.Dark, accent, 0.5), ov)
}

// buildSkinThumb 通过 theme.ThemedBox 隔离每个皮肤的局部预览主题，渲染全出血 84px 双栏缩略图（左 30% 侧栏/160° 渐变，右 70% 两条文字条与强调色胶囊）。
func buildSkinThumb(key string, skin skinstudio.Skin, height float32) {
	previewPal := previewPaletteForSkin(skin)
	hasBD := skin.Backdrop != nil
	var bdFrom, bdTo s.Color
	if hasBD {
		bdFrom = theme.ParseHexOr(skin.Backdrop.From, previewPal.Sidebar)
		bdTo = theme.ParseHexOr(skin.Backdrop.To, previewPal.Shell)
	}
	theme.ThemedBox(previewPal, func() {
		tp := theme.Peek()
		ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(height)).Draw(func(painter *ui.Painter, r ui.Rect) {
			painter.Fill(r, tp.Shell, 0)

			sideW := r.W * 0.30
			sideRect := ui.Rect{X: r.X, Y: r.Y, W: sideW, H: r.H}
			if hasBD {
				painter.FillGradient(sideRect, ui.LinearGradient{From: bdFrom, To: bdTo, Angle: 160, Oklab: true}, 0)
			} else {
				painter.Fill(sideRect, tp.Sidebar, 0)
			}

			mx := r.X + sideW + 8
			mw := max(float32(12), r.W-sideW-16)
			painter.Fill(ui.Rect{X: mx, Y: r.Y + 10, W: mw * 0.70, H: 5}, tp.InkMuted.Alpha(0.55), 2.5)
			painter.Fill(ui.Rect{X: mx, Y: r.Y + 20, W: mw * 0.45, H: 5}, tp.InkFaint.Alpha(0.55), 2.5)
			painter.Fill(ui.Rect{X: mx, Y: r.Y + 34, W: min(float32(26), mw), H: 8}, tp.Accent, 4)
		})
	}).Style(s.Width(s.Fill), s.Height(height))
}

// buildQuickSkinSwatch 绘制 18×18 双栏迷你色块（左 42% 侧栏/渐变，右 58% 主底色与强调色点），直观区分浅/深与色调皮肤。
func buildQuickSkinSwatch(key string, skin skinstudio.Skin, border s.Color) {
	buildQuickSkinSwatchWithBorder(key, skin, func() s.Color { return border }, false)
}

func buildQuickSkinSwatchLive(key string, skin skinstudio.Skin, pal ui.Reader[theme.Palette]) {
	buildQuickSkinSwatchWithBorder(key, skin, func() s.Color { return pal.Peek().Line }, true)
}

func buildQuickSkinSwatchWithBorder(key string, skin skinstudio.Skin, readBorder func() s.Color, reactive bool) {
	res := skinstudio.ResolveSkinTokens(skin)
	col := func(tok, fallbackHex string) s.Color {
		if rgba, ok := res.Colors[tok]; ok {
			return studioRGBAToUI(rgba)
		}
		return theme.ParseHexOr(fallbackHex, s.Transparent)
	}
	sideBg := col("sidebar", skin.Colors.BgSidebar)
	mainBg := col("shell", skin.Colors.BgMain)
	accent := col("accent", skin.Colors.Accent)
	hasBD := skin.Backdrop != nil
	var bdFrom, bdTo s.Color
	if hasBD {
		bdFrom = theme.ParseHexOr(skin.Backdrop.From, sideBg)
		bdTo = theme.ParseHexOr(skin.Backdrop.To, mainBg)
	}

	el := ui.Box().Key(key).Style(s.Width(18), s.Height(18), s.NoShrink(true), s.Radius(5), s.Overflow(s.Clip)).Draw(func(painter *ui.Painter, r ui.Rect) {
		painter.Clip(r, 5, func() {
			painter.Fill(r, mainBg, 0)
			sideW := r.W * 0.42
			sideRect := ui.Rect{X: r.X, Y: r.Y, W: sideW, H: r.H}
			if hasBD {
				painter.FillGradient(sideRect, ui.LinearGradient{From: bdFrom, To: bdTo, Angle: 160, Oklab: true}, 0)
			} else {
				painter.Fill(sideRect, sideBg, 0)
			}
			painter.Fill(ui.Rect{X: r.X + sideW + 2.5, Y: r.Y + r.H - 6.5, W: 5.5, H: 3.5}, accent, 1.75)
		})
		painter.Border(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: max(float32(0), r.W-1), H: max(float32(0), r.H-1)}, readBorder(), 1, 4.5)
	})
	if reactive {
		theme.RepaintOnTheme(el)
	}
}
