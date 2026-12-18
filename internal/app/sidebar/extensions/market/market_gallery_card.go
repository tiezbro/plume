// market_gallery_card.go 实现复刻 Arc UI Agent gallery 风格的垂直三段式呼吸感画廊卡片外壳、
// 24×24 精致小图标、右上无框微标、右下 160ms EaseEnter + 2px 悬停/聚焦浮现动作容器与 1:1 6 卡骨架网格。
package market

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	// ArcGalleryCardH 统一市场与已安装插件/连接器画廊卡片高度，保证多列等高与窗口化滚动精准无漂移。
	ArcGalleryCardH float32 = 166
	arcGalleryIconS float32 = 24
	arcGalleryTitle float32 = 14.5
)

// ArcGallerySurfaceColors 计算 Arc UI 画廊卡片常态与悬停底色和描边色（浅色纯白净面、深色清晰轮廓与悬停提亮，零静止阴影）。
func ArcGallerySurfaceColors(p theme.Palette, hovered, selected bool) (bg, border s.Color) {
	bg = p.Float.MixOklab(p.Card, p.DarkMix)
	border = p.LineSoft.MixOklab(p.Ink.Alpha(0.115), p.DarkMix)
	if hovered {
		lightHoverBg := p.Float.MixOklab(p.Card, 0.55)
		darkHoverBg := p.Card.MixOklab(p.Float, 0.42)
		bg = lightHoverBg.MixOklab(darkHoverBg, p.DarkMix)
		border = p.Line.MixOklab(p.Ink.Alpha(0.20), p.DarkMix)
	}
	if selected {
		border = p.Accent.Alpha(0.58)
	}
	return bg, border
}

// ArcGalleryCardStyle 返回支持响应式选中态与明暗 Oklab 连续插值的 Arc UI 画廊卡片表面样式。
func ArcGalleryCardStyle(selectedFn func() bool) s.Attr {
	r := theme.Reader()
	isReduced := theme.ReducedOf(r)
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		selected := selectedFn != nil && selectedFn()
		bg, border := ArcGallerySurfaceColors(cur, false, selected)
		hbg, hborder := ArcGallerySurfaceColors(cur, true, selected)
		return s.Of(
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(border),
			s.Hover(s.Background(hbg), s.BorderColor(hborder)),
			theme.HoverAttr(cur.Animating || isReduced()),
		)
	})
}

// BuildLiveGalleryIcon 订阅 HubSignals.Rev，仅在目标位图或 SVG 指针变化时原地重建 24×24 画廊图标槽，不重建整张卡片。
func BuildLiveGalleryIcon(st *stateext.HubState, sig *HubSignals, id, name, root, iconURL string, dimmedFn func() bool) {
	if st == nil {
		BuildGalleryIcon(id, name, nil, nil, dimmedFn)
		return
	}
	if sig == nil {
		sig, _ = AcquireHubSignals(st)
	}
	ui.DynamicOn(func() entryIconKey {
		_ = sig.Rev.Get()
		return resolveLiveIconKey(st, id, root, iconURL)
	}, func(k entryIconKey) {
		BuildGalleryIcon(id, name, k.bmp, k.svg, dimmedFn)
	})
}

// BuildGalleryIcon 渲染 Arc UI 画廊卡片左上角 24×24 精致小图标：
// 优先真实位图 → 真实 SVG → 官方品牌矢量 SVG（无边框与硬白底板） → 23 枚官方 PNG → 语义线形图标。
func BuildGalleryIcon(id, name string, bmp *ui.Bitmap, svg *ui.SVG, dimmedFn func() bool) {
	if bmp == nil && svg != nil {
		buildVectorIconContainer(arcGalleryIconS, 0, false, dimmedFn, 0.45, func(iconSide float32) {
			ui.Image(svg).Fit(ui.Contain).Style(s.Width(iconSide), s.Height(iconSide), s.NoShrink(true))
		})
		return
	}
	if bmp == nil {
		if brand, _, ok := resolveBrandSpec(id, name); ok {
			buildVectorIconContainer(arcGalleryIconS, 0, false, dimmedFn, 0.45, func(iconSide float32) {
				kit.BuildModelBrandIcon(brand, iconSide)
			})
			return
		}
		bmp = OfficialPluginBitmapFor(name)
	}
	r := theme.Reader()
	if bmp != nil {
		attrs := []s.Attr{
			s.Width(arcGalleryIconS), s.Height(arcGalleryIconS),
			s.Radius(func() float32 { return r.Get().RXS }),
			s.BorderWidth(0.75),
			// 深色模式下为透明底单色深色品牌标（如 AWS/GitHub/Notion）垫一层柔和亮白圆角徽章底板；
			// 满幅不透明彩底图标会完全盖住该底板，零白边副作用。
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(s.RGB(246, 246, 248).Alpha(theme.Lerp(0.0, 0.92, cur.DarkMix))),
					s.BorderColor(cur.LineSoft.Alpha(theme.Lerp(0.45, 0.65, cur.DarkMix))),
				)
			}),
			s.Overflow(s.Clip), s.NoShrink(true),
		}
		if dimmedFn != nil {
			attrs = append(attrs, s.When(dimmedFn, s.Opacity(0.45)))
		}
		ui.Box().Style(attrs...).Children(func() {
			ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
		return
	}
	attrs := []s.Attr{
		s.Width(arcGalleryIconS), s.Height(arcGalleryIconS),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	}
	if dimmedFn != nil {
		attrs = append(attrs, s.When(dimmedFn, s.Opacity(0.45)))
	}
	ui.Box().Style(attrs...).Children(func() {
		ui.Icon(SemanticGlyphFor(name)).Style(
			s.Width(20), s.Height(20),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

// BuildGalleryMetaTag 渲染无外框、低噪声的右上微标或左下真实元信息项（小图标 + 单行淡色文字）。
func BuildGalleryMetaTag(
	r ui.Reader[theme.Palette],
	icon *ui.SVG,
	labelFn func() string,
	colorFn func(theme.Palette) s.Color,
	shrink bool,
) {
	if colorFn == nil {
		colorFn = func(cur theme.Palette) s.Color { return cur.InkFaint }
	}
	col := theme.ColorOf(r, colorFn)
	rowAttrs := []s.Attr{s.Align(s.Center), s.Gap(4)}
	if shrink {
		rowAttrs = append(rowAttrs, s.MinWidth(0), s.Shrink(1))
	} else {
		rowAttrs = append(rowAttrs, s.NoShrink(true))
	}
	ui.Row().Style(rowAttrs...).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(12), s.Height(12), s.TextColor(col), s.NoShrink(true))
		}
		textAttrs := []s.Attr{
			s.FontSize(11.5), s.FontWeight(theme.WeightRegular), s.FontFeatures("tnum"),
			s.TextColor(col), s.SingleLine(true), s.Ellipsis("…"),
		}
		if shrink {
			textAttrs = append(textAttrs, s.MinWidth(0), s.Shrink(1))
		}
		ui.Text(labelFn).Style(textAttrs...)
	})
}

// BuildGalleryActionReveal 包裹画廊卡片右下角动作按钮：
// alwaysVisible 为 false 时默认以 Opacity(0) + Y(2) 隐去保持画廊静谧，卡片悬停或焦点进入时 160ms EaseEnter 微升浮现；
// 安装中、可更新或展开态将 alwaysVisible 设为 true 常驻可见，减弱动效下瞬切且稳态 0fps。
func BuildGalleryActionReveal(key string, alwaysVisible bool, child func()) {
	r := theme.Reader()
	isReduced := theme.ReducedOf(r)
	attrs := []s.Attr{s.Align(s.Center), s.Gap(theme.Space4), s.NoShrink(true)}
	if !alwaysVisible {
		attrs = append(attrs,
			s.Opacity(0), s.Y(2),
			s.GroupHover(s.Opacity(1), s.Y(0)),
			s.FocusWithin(s.Opacity(1), s.Y(0)),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				if isReduced() {
					return ui.Animate(nil)
				}
				return theme.MotionAttr(motion.CardActionRevealSpec())
			}),
		)
	}
	ui.Row().Key(key).Style(attrs...).Children(child)
}

// buildArcGalleryTopBadge 仅在已安装且具备明确状态/来源时展示轻量右上微标；
// 未安装市场卡片右上角留白，避免重复堆叠无区分度的版本号或运行轨标签。
func buildArcGalleryTopBadge(r ui.Reader[theme.Palette], st CatalogItemState) {
	if !st.Installed || st.CanUpdate {
		return
	}
	switch {
	case st.Failed:
		BuildGalleryMetaTag(r, icons.CircleAlert, locales.ExtMarketStatusLoadFailed, func(cur theme.Palette) s.Color { return cur.Danger }, false)
	case st.Disabled:
		BuildGalleryMetaTag(r, icons.Pause, locales.ExtMarketStatusDisabled, func(cur theme.Palette) s.Color { return cur.InkFaint }, false)
	case hasCatalogOriginBadge(st.Origin):
		origin := st.Origin
		colFn := func(cur theme.Palette) s.Color { return cur.Accent }
		if origin == coremarket.OriginBuiltin {
			colFn = func(cur theme.Palette) s.Color { return cur.InkMuted }
		}
		BuildGalleryMetaTag(r, icons.Layers, func() string { return CatalogOriginLabel(origin) }, colFn, false)
	default:
		BuildGalleryMetaTag(r, icons.Check, locales.ExtFilterInstalled, func(cur theme.Palette) s.Color { return cur.InkFaint }, false)
	}
}

func buildArcGalleryFooterMeta(r ui.Reader[theme.Palette], item coremarket.Entry) {
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
		if author := strings.TrimSpace(item.Author); author != "" {
			BuildGalleryMetaTag(r, icons.User, func() string { return author }, nil, true)
		}
		if cat := strings.TrimSpace(item.Category); cat != "" && cat != coremarket.UnfiledCategory {
			BuildGalleryMetaTag(r, shelfIconFor(cat), func() string { return cat }, nil, false)
		}
	})
}

// buildArcGalleryHoverButton 渲染画廊卡片右下浮现动作钮，确保浅深双主题下均具备高对比文字与清晰描边。
func buildArcGalleryHoverButton(key string, labelFn func() string, disabled bool, onClick func()) {
	r := theme.Reader()
	isReduced := theme.ReducedOf(r)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusSM,
		Height:     theme.HeightSM,
		Padding:    s.Padding(0, theme.Space10),
		ShrinkZero: true,
		Disabled:   func() bool { return disabled },
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := cur.Float.MixOklab(cur.Float.Alpha(0.55), cur.DarkMix)
				hbg := cur.CardHover.MixOklab(cur.Elevated.Alpha(0.90), cur.DarkMix)
				border := cur.Line.MixOklab(cur.Ink.Alpha(0.22), cur.DarkMix)
				hborder := cur.InkFaint.Alpha(0.45).MixOklab(cur.Ink.Alpha(0.36), cur.DarkMix)
				return s.Of(
					s.Background(bg),
					s.BorderColor(border),
					s.Hover(s.Background(hbg), s.BorderColor(hborder)),
					theme.HoverAttr(cur.Animating || isReduced()),
				)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Text(labelFn).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if disabled {
						return cur.InkFaint
					}
					return cur.Ink
				})),
			)
		},
	})
}

func buildArcGalleryFooterAction(
	item coremarket.Entry,
	st CatalogItemState,
	busy bool,
	onInstall func(coremarket.Entry),
	onOpen func(coremarket.Entry),
) {
	if !st.Installed {
		if !item.CanDirectInstall() {
			BuildGalleryActionReveal("market-card-act-"+item.ID, false, func() {
				buildArcGalleryHoverButton("market-card-view-"+item.ID, locales.ExtMarketActionView, false, func() {
					if onOpen != nil {
						onOpen(item)
					}
				})
			})
			return
		}
		lblFn := locales.ExtMarketActionInstall
		if busy {
			lblFn = locales.ExtMarketInstalling
		}
		BuildGalleryActionReveal("market-card-act-"+item.ID, busy, func() {
			buildArcGalleryHoverButton("market-card-install-"+item.ID, lblFn, busy, func() {
				if onInstall != nil {
					onInstall(item)
				}
			})
		})
		return
	}
	if st.CanUpdate {
		lblFn := locales.ExtMarketActionUpdate
		if busy {
			lblFn = locales.ExtMarketUpdating
		}
		BuildGalleryActionReveal("market-card-act-"+item.ID, true, func() {
			action.Button(action.ButtonSpec{
				Key:      "market-card-update-" + item.ID,
				Label:    lblFn,
				Tone:     action.ToneAccent,
				Size:     action.SizeSM,
				Disabled: func() bool { return busy },
				OnClick: func() {
					if onInstall != nil {
						onInstall(item)
					}
				},
			})
		})
	}
}

func buildArcGalleryCatalogCard(
	r ui.Reader[theme.Palette],
	item coremarket.Entry,
	renderIcon func(),
	otherLabel string,
	cb CatalogCallbacks,
	readState func() (CatalogItemState, bool),
) {
	type cardStateKey struct {
		st   CatalogItemState
		busy bool
	}
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	openDetail := func() {
		if cb.OnOpenDetail != nil {
			cb.OnOpenDetail(item)
		}
	}

	card := ui.Column().Key("market-card-"+item.ID).Group().Style(
		s.Width(s.Fill), s.Height(ArcGalleryCardH),
		s.Padding(16, 18, 14, 18),
		s.Radius(func() float32 { return r.Get().RCard }),
		ArcGalleryCardStyle(nil),
	)
	card.Children(func() {
		// Band 1：顶部行（左 24×24 精致小图标，右仅在已安装态按需展示轻量状态微标）。
		ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        "market-card-ico-" + item.ID,
				Label:      func() string { return locales.ExtMarketViewDetailNamed(item.Name) },
				Tone:       primitive.ToneBare,
				ShrinkZero: true,
				OnClick:    openDetail,
				Children: func(_ primitive.InteractiveState) {
					if renderIcon != nil {
						renderIcon()
					}
				},
			})
			ui.DynamicOn(func() cardStateKey {
				st, busy := readState()
				return cardStateKey{st: st, busy: busy}
			}, func(sk cardStateKey) {
				buildArcGalleryTopBadge(r, sk.st)
			})
		})

		// Band 2：左对齐 Semibold 标题 + 2 行说明（独占全宽，与左上图标左缘严格齐平）。
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(5)).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:       "market-card-open-" + item.ID,
				Label:     func() string { return item.Name },
				Tone:      primitive.ToneBare,
				FillWidth: true,
				Align:     s.Stretch,
				OnClick:   openDetail,
				Children: func(_ primitive.InteractiveState) {
					ui.Text(item.Name).Style(
						s.FontSize(arcGalleryTitle), s.FontWeight(theme.WeightSemibold),
						s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Width(s.Fill),
					)
				},
			})
			rawDesc := strings.TrimSpace(item.Description)
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:       "market-card-desc-" + item.ID,
				Label:     func() string { return locales.ExtMarketViewDetailNamed(item.Name) },
				Tone:      primitive.ToneBare,
				FillWidth: true,
				Align:     s.Stretch,
				OnClick:   openDetail,
				Children: func(_ primitive.InteractiveState) {
					descStyle := []s.Attr{s.FontSize(marketFontDetail), s.LineHeight(1.48), s.TextColor(inkMuted), s.MaxLines(2), s.Ellipsis("…"), s.Width(s.Fill)}
					if rawDesc != "" {
						ui.Text(rawDesc).Style(descStyle...)
					} else {
						ui.Text(locales.ExtMarketNoDescription).Style(descStyle...)
					}
				},
			})
		})

		// Band 3：弹性呼吸留白 + 无分割线底栏（左双项真实元信息，右悬停/聚焦浮现动作）。
		ui.Spacer().Style(s.MinHeight(12))
		ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
			ui.DynamicOn(func() cardStateKey {
				st, busy := readState()
				return cardStateKey{st: st, busy: busy}
			}, func(sk cardStateKey) {
				buildArcGalleryFooterMeta(r, item)
				buildArcGalleryFooterAction(item, sk.st, sk.busy, cb.OnInstall, cb.OnOpenDetail)
			})
		})
	})
}

// BuildGallerySkeletonGrid 按响应式列数渲染 1:1 对齐 Arc UI 卡片几何（166px 高、14px 圆角、16/18px 内边距）的骨架屏网格。
func BuildGallerySkeletonGrid(key string, cols, count int) {
	if cols < 1 {
		cols = 3
	}
	if count <= 0 {
		count = 6
	}
	r := theme.Reader()
	cardStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		bg, border := ArcGallerySurfaceColors(cur, false, false)
		return s.Of(s.Background(bg), s.BorderWidth(1), s.BorderColor(border), s.Radius(cur.RCard))
	})
	BuildCardGrid(key, cols, count, func(idx int) {
		prefix := fmt.Sprintf("%s-sk-%d", key, idx)
		ui.Column().Key(prefix).Style(
			s.Width(s.Fill), s.Height(ArcGalleryCardH),
			s.Padding(16, 18, 14, 18),
			cardStyle,
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ico", Shape: feedback.SkeletonRect, Width: s.Px(arcGalleryIconS), Height: arcGalleryIconS, Radius: 6})
			})
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(8)).Children(func() {
				titleW := float32(58 + (idx%3)*12)
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-t", Shape: feedback.SkeletonText, Width: s.Percent(titleW), Height: 15})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-d1", Shape: feedback.SkeletonText, Width: s.Percent(92), Height: 11})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-d2", Shape: feedback.SkeletonText, Width: s.Percent(70), Height: 11})
			})
			ui.Spacer().Style(s.MinHeight(12))
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-m1", Shape: feedback.SkeletonText, Width: s.Px(56), Height: 11})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-m2", Shape: feedback.SkeletonText, Width: s.Px(48), Height: 11})
			})
		})
	})
}
