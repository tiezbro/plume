// preview.go 实现「设置 › 交互动效」上半区的原生微型工作台互动预览舞台：
// 通过 motion.With 注入局部隔离 Profile，实时复用生产 ContentReveal（内容与面包屑）、TabStrip、
// Switch 与 DialogMotionTrack（舞台内局部锚定菜单与居中确认卡），支持 740/560/480/360 DIP 自适应不截断。
package motion

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type previewLayoutMode uint8

const (
	previewModeRegular previewLayoutMode = iota // >= 560 DIP
	previewModeCompact                          // 400–559 DIP
	previewModeNarrow                           // < 400 DIP
)

func previewItemOrder(item previewNavItem) int {
	switch item {
	case previewAppearance:
		return 0
	case previewModels:
		return 1
	case previewNotes:
		return 2
	default:
		return 3
	}
}

func previewItemMeta(m locales.Messages, item previewNavItem) (label, cardTitle, cardBody string, icon *ui.SVG) {
	switch item {
	case previewModels:
		return m.SettingsMotionPreviewNavModels(),
			m.SettingsMotionPreviewCardTitleModels(),
			m.SettingsMotionPreviewCardBodyModels(),
			icons.Layers
	case previewNotes:
		return m.SettingsMotionPreviewSessNotes(),
			m.SettingsMotionPreviewCardTitleNotes(),
			m.SettingsMotionPreviewCardBodyNotes(),
			icons.FileText
	case previewPlan:
		return m.SettingsMotionPreviewSessPlan(),
			m.SettingsMotionPreviewCardTitlePlan(),
			m.SettingsMotionPreviewCardBodyPlan(),
			icons.ListChecks
	default:
		return m.SettingsMotionPreviewNavAppearance(),
			m.SettingsMotionPreviewCardTitleAppearance(),
			m.SettingsMotionPreviewCardBodyAppearance(),
			icons.Palette
	}
}

func buildPreviewStage(m locales.Messages, st *State) {
	r := theme.Reader()
	stageWrap := ui.Column().Key("motion-preview-stage").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(8),
	)
	stageSize := stageWrap.Size()
	modeMemo := ui.NewMemo(func() previewLayoutMode {
		w := stageSize.Get().Width
		if w <= 0 || w >= 560 {
			return previewModeRegular
		}
		if w >= 400 {
			return previewModeCompact
		}
		return previewModeNarrow
	})

	stageWrap.Style(s.Dynamic(func() s.Attr {
		switch modeMemo.Get() {
		case previewModeNarrow:
			return s.Padding(12, 10, 8, 10)
		case previewModeCompact:
			return s.Padding(14, 14, 10, 14)
		default:
			return s.Padding(14, 18, 10, 18)
		}
	}))

	// 用 motion.With 将微型工作台整体隔离到当前设置页局部 Profile，既复用生产组件数学又绝不干扰外层窗口。
	motion.With(st.previewProfSig, func() {
		stageWrap.Children(func() {
			buildPreviewWorkspaceCard(m, st, r, modeMemo)
			ui.Show(st.reducedSig.Get, func() {
				ui.Row().Key("motion-preview-reduced-note").Style(
					s.Width(s.Fill), s.Padding(6, 10), s.Radius(8), s.Gap(6), s.Align(s.Center),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						bg := s.RGBA(15, 23, 42, 0.045).Mix(s.RGBA(255, 255, 255, 0.08), cur.DarkMix)
						return s.Background(bg)
					}),
				).Children(func() {
					ui.Icon(icons.Info).Style(
						s.Width(13), s.Height(13), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
					)
					ui.Text(m.SettingsMotionPreviewReducedBanner()).Style(
						s.FontSize(11.5), s.LineHeight(1.4), s.Grow(1), s.MinWidth(0),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
				})
			})
		})
	})
}

func buildPreviewWorkspaceCard(
	m locales.Messages,
	st *State,
	r ui.Reader[theme.Palette],
	modeMemo *ui.Memo[previewLayoutMode],
) {
	// 舞台内部局部层开启时注册 Escape 优先收起模拟菜单或确认卡，不误关外层设置弹窗。
	hasOverlayMemo := ui.NewMemo(func() bool {
		return st.previewMenuOpenSig.Get() || st.previewConfirmOpenSig.Get()
	})
	ui.Show(hasOverlayMemo.Get, func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			st.CloseInternalOverlay()
		})
	})

	workspace := ui.Box().Key("motion-preview-workspace").Style(
		s.Width(s.Fill), s.Position(s.Relative),
		s.Overflow(s.Clip), s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			switch modeMemo.Get() {
			case previewModeNarrow:
				return s.Of(s.MinHeight(248), s.Radius(11))
			case previewModeCompact:
				return s.Of(s.Height(228), s.Radius(12))
			default:
				return s.Of(s.Height(228), s.Radius(13))
			}
		}),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			cardBg := s.RGB(255, 255, 255).Mix(cur.Shell.Mix(cur.Card, 0.45), cur.DarkMix)
			bd := s.RGBA(15, 23, 42, 0.065).Mix(cur.LineSoft, cur.DarkMix)
			return s.Of(s.Background(cardBg), s.BorderColor(bd), theme.CardShadowAttr(cur.DarkMix))
		}),
	)

	workspace.Children(func() {
		ui.DynamicOn(modeMemo.Get, func(mode previewLayoutMode) {
			if mode == previewModeNarrow {
				ui.Column().Key("motion-preview-narrow-layout").Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
					buildPreviewTopNavCompact(m, st, r)
					buildPreviewMainPane(m, st, r, mode)
				})
				return
			}
			ui.Row().Key("motion-preview-split-layout").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				buildPreviewSidebar(m, st, r, mode)
				buildPreviewMainPane(m, st, r, mode)
			})
		})

		// 舞台内部绝对定位层：复用生产 DialogMotionTrack，完整限制在工作台圆角裁切内，不抢全局模态锁。
		buildPreviewLocalMenuLayer(m, st, r)
		buildPreviewLocalConfirmLayer(m, st, r)
	})
}

func buildPreviewSidebar(m locales.Messages, st *State, r ui.Reader[theme.Palette], mode previewLayoutMode) {
	sideW := float32(128)
	if mode == previewModeCompact {
		sideW = 106
	}
	ui.Column().Key("motion-preview-sidebar").Style(
		s.Width(sideW), s.Height(s.Fill), s.NoShrink(true),
		s.Padding(10, 8), s.Gap(2), s.BorderWidth(0, 1, 0, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGB(248, 249, 251).Mix(cur.Sidebar, cur.DarkMix)
			bd := s.RGBA(15, 23, 42, 0.06).Mix(cur.LineSoft, cur.DarkMix)
			return s.Of(s.Background(bg), s.BorderColor(bd))
		}),
	).Children(func() {
		buildPreviewGroupLabel(r, m.SettingsMotionPreviewSettingsGroup())
		buildPreviewNavRow(m, st, r, previewAppearance, mode)
		buildPreviewNavRow(m, st, r, previewModels, mode)
		ui.Box().Style(s.Height(6), s.NoShrink(true))
		buildPreviewGroupLabel(r, m.SettingsMotionPreviewSessionsGroup())
		buildPreviewNavRow(m, st, r, previewNotes, mode)
		buildPreviewNavRow(m, st, r, previewPlan, mode)
	})
}

func buildPreviewGroupLabel(r ui.Reader[theme.Palette], title string) {
	ui.Text(title).Style(
		s.FontSize(10.5), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.Ellipsis("…"),
		s.Padding(2, 6, 3, 6),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
	)
}

func buildPreviewNavRow(m locales.Messages, st *State, r ui.Reader[theme.Palette], item previewNavItem, mode previewLayoutMode) {
	label, _, _, icon := previewItemMeta(m, item)
	rowH := float32(28)
	if mode == previewModeCompact {
		rowH = 27
	}
	isSel := func() bool { return st.previewItemSig.Get() == item }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "motion-preview-nav-" + string(item),
		Label:      func() string { return label },
		Tone:       primitive.ToneGhost,
		Radius:     primitive.RadiusSM,
		Height:     rowH,
		FillWidth:  true,
		Padding:    s.Padding(0, 7),
		Gap:        6,
		Align:      s.Center,
		Justify:    s.Start,
		Selected:   isSel,
		PressScale: motion.InteractiveRowPressScale,
		OnClick: func() {
			st.previewMenuOpenSig.Set(false)
			st.previewConfirmOpenSig.Set(false)
			st.previewItemSig.Set(item)
		},
		Children: func(ist primitive.InteractiveState) {
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(ist.IconColor))
			ui.Text(label).Style(
				s.FontSize(12), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if isSel() {
						return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Ink))
					}
					return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
				}),
			)
		},
	})
}

func buildPreviewTopNavCompact(m locales.Messages, st *State, r ui.Reader[theme.Palette]) {
	buildChip := func(item previewNavItem) {
		label, _, _, icon := previewItemMeta(m, item)
		isSel := func() bool { return st.previewItemSig.Get() == item }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        "motion-preview-narrow-" + string(item),
			Label:      func() string { return label },
			Tone:       primitive.ToneGhost,
			Radius:     primitive.RadiusSM,
			Height:     26,
			Padding:    s.Padding(0, 8),
			Gap:        5,
			Align:      s.Center,
			Justify:    s.Center,
			Selected:   isSel,
			PressScale: motion.InteractiveRowPressScale,
			ExtraStyle: []s.Attr{s.Grow(1), s.Basis(0), s.MinWidth(0)},
			OnClick: func() {
				st.previewMenuOpenSig.Set(false)
				st.previewConfirmOpenSig.Set(false)
				st.previewItemSig.Set(item)
			},
			Children: func(ist primitive.InteractiveState) {
				ui.Icon(icon).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(ist.IconColor))
				ui.Text(label).Style(s.FontSize(11.5), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(ist.Fg))
			},
		})
	}
	ui.Column().Key("motion-preview-top-nav").Style(
		s.Width(s.Fill), s.Padding(8, 10, 6, 10), s.Gap(4), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGB(248, 249, 251).Mix(cur.Sidebar, cur.DarkMix)
			bd := s.RGBA(15, 23, 42, 0.06).Mix(cur.LineSoft, cur.DarkMix)
			return s.Of(s.Background(bg), s.BorderColor(bd))
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			buildChip(previewAppearance)
			buildChip(previewModels)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			buildChip(previewNotes)
			buildChip(previewPlan)
		})
	})
}

func buildPreviewMainPane(m locales.Messages, st *State, r ui.Reader[theme.Palette], mode previewLayoutMode) {
	padX := float32(16)
	if mode == previewModeCompact {
		padX = 12
	} else if mode == previewModeNarrow {
		padX = 10
	}

	labelReveal := motion.NewContentRevealWithReader(motion.RevealLabel, st.previewProfSig)
	contentReveal := motion.NewContentRevealWithReader(motion.RevealContent, st.previewProfSig)

	type previewContentKey struct {
		item previewNavItem
		tab  string
	}
	lastKey := previewContentKey{
		item: ui.Untrack(st.previewItemSig.Get),
		tab:  ui.Untrack(st.previewTabSig.Get),
	}
	firstWatch := true
	ui.Watch(func() previewContentKey {
		return previewContentKey{
			item: st.previewItemSig.Get(),
			tab:  st.previewTabSig.Get(),
		}
	}, func(next, _ previewContentKey) {
		if firstWatch {
			firstWatch = false
			lastKey = next
			return
		}
		if next == lastKey {
			return
		}
		dir := 1
		if next.item != lastKey.item {
			if previewItemOrder(next.item) < previewItemOrder(lastKey.item) {
				dir = -1
			}
			labelReveal.Trigger(dir, st.reducedSig.Peek())
		} else if next.tab == "overview" {
			dir = -1
		}
		lastKey = next
		contentReveal.Trigger(dir, st.reducedSig.Peek())
	})

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Column().Key("motion-preview-main").Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(12, padX), s.Gap(8),
	).Children(func() {
		// 1. 顶栏：面包屑标题（RevealLabel 零位移） + 右侧更多选项按钮。
		ui.Row().Key("motion-preview-header").Style(
			s.Width(s.Fill), s.Height(26), s.Align(s.Center), s.Gap(6), s.NoShrink(true),
		).Children(func() {
			if mode == previewModeRegular {
				ui.Text(m.SettingsMotionPreviewWorkspace()).Style(
					s.FontSize(12), s.TextColor(inkMuted), s.SingleLine(true), s.NoShrink(true),
				)
				ui.Text("/").Style(s.FontSize(12), s.TextColor(inkFaint), s.NoShrink(true))
			}
			ui.Box().Key("motion-preview-crumb").Style(
				s.Grow(1), s.MinWidth(0), labelReveal.Attr(),
			).Children(func() {
				ui.Text(func() string {
					lbl, _, _, _ := previewItemMeta(m, st.previewItemSig.Get())
					return lbl
				}).Style(
					s.FontSize(13), s.FontWeight(theme.WeightSemibold), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(ink),
				)
			})
			action.IconButton(action.IconSpec{
				Key:      "motion-preview-more-btn",
				Icon:     icons.MoreHorizontal,
				Label:    func() string { return m.SettingsMotionPreviewMore() },
				Tooltip:  func() string { return m.SettingsMotionPreviewMore() },
				Size:     26,
				IconSize: 14,
				Active:   st.previewMenuOpenSig.Get,
				OnClick: func() {
					st.previewConfirmOpenSig.Set(false)
					st.previewMenuOpenSig.Set(!st.previewMenuOpenSig.Peek())
				},
			})
		})

		// 2. 二级滑动指示器 TabStrip（复用生产 form.TabStrip，直连局部 Profile.Tab）。
		form.TabStrip(form.TabStripSpec{
			Key:      "motion-preview-tabs",
			Variant:  form.TabVariantTrack,
			Height:   26,
			FontSize: 11.5,
			ItemPadX: 10,
			ActiveID: st.previewTabSig.Get,
			OnSelect: func(id string) {
				st.previewMenuOpenSig.Set(false)
				st.previewTabSig.Set(id)
			},
			Items: []form.TabItem{
				{ID: "overview", Label: func() string { return m.SettingsMotionPreviewTabOverview() }},
				{ID: "options", Label: func() string { return m.SettingsMotionPreviewTabOptions() }},
			},
		})

		// 3. 模拟主内容卡片（复用生产 ContentReveal + BindBounds 安全缩放上限 + Switch 控件反馈）。
		contentCard := ui.Column().Key("motion-preview-content-card").Style(
			s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(11, 13), s.Gap(8),
			s.Radius(10), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGB(249, 250, 252).Mix(cur.Card, cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.06).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Background(bg), s.BorderColor(bd))
			}),
			contentReveal.Attr(),
		)
		contentReveal.BindBounds(contentCard)
		contentCard.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					_, title, _, _ := previewItemMeta(m, st.previewItemSig.Get())
					return title
				}).Style(
					s.FontSize(13), s.FontWeight(theme.WeightSemibold), s.SingleLine(true), s.Ellipsis("…"),
					s.Grow(1), s.MinWidth(0), s.TextColor(ink),
				)
				ui.Show(st.previewPinnedSig.Get, func() {
					ui.Icon(icons.Check).Style(
						s.Width(12), s.Height(12), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
					)
				})
				form.Switch("motion-preview-switch", m.SettingsMotionPreviewToggle(), st.previewToggleSig, nil)
			})
			ui.Text(func() string {
				_, _, body, _ := previewItemMeta(m, st.previewItemSig.Get())
				return body
			}).Style(
				s.FontSize(12), s.LineHeight(1.45), s.TextColor(inkMuted),
			)
			ui.Show(func() bool { return st.previewTabSig.Get() == "options" }, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Box().Style(
						s.Grow(1), s.Height(6), s.Radius(3),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Background(cur.Accent.Alpha(0.22)) }),
					)
					ui.Box().Style(
						s.Width(48), s.Height(6), s.Radius(3),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Background(cur.Line) }),
					)
				})
			})
		})
	})
}
