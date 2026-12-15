// viewport_popover.go 实现内置浏览器工具栏的视口预设、自定义分辨率输入与页面缩放浮层：
// 采用零间隔线、正版 Lucide 图标严格左轴对齐与柔和微表面分层设计，并支持点击缩放比例一键重置 100%。
package browser

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	vpMenuWidth    float32 = 256
	vpMenuIconSlot float32 = 18
	vpMenuIconSize float32 = 15
	vpInputHeight  float32 = 26
)

// splitViewportPresetTitle 从本地化词条（如「桌面 1280×800」或「Desktop 1280×800」）剥离尾部分辨率，
// 使左侧名称保持精炼，右侧分辨率统一交由 MenuItem.TrailingText 垂直右对齐展示。
func splitViewportPresetTitle(raw, dims string) string {
	trimmed := strings.TrimSpace(raw)
	if dims != "" && strings.HasSuffix(trimmed, dims) {
		if base := strings.TrimSpace(strings.TrimSuffix(trimmed, dims)); base != "" {
			return base
		}
	}
	return trimmed
}

func (p *Plugin) syncCustomViewportDraft(vp domain.ViewportSpec) {
	p.ensureSignals()
	w, h := vp.Width, vp.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	p.vpCustomWSig.Set(strconv.Itoa(w))
	p.vpCustomHSig.Set(strconv.Itoa(h))
}

func (p *Plugin) buildViewportPopover(
	r ui.Reader[theme.Palette],
	sidMemo *ui.Memo[string], compactMemo *ui.Memo[bool], stateMemo *ui.Memo[*browserPanelSnap],
) {
	p.ensureSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	iconCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Icon })
	accentCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	anchor := p.viewportAnchor
	if compactMemo.Peek() && p.moreAnchor.Valid() {
		anchor = p.moreAnchor
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:          "browser-vp-popover",
		Anchor:       anchor,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignEnd,
		Width:        vpMenuWidth,
		HandleEscape: true,
		Label:        func() string { return locNow().BrowserViewportLabel() },
		OnClose: func() {
			p.viewportMenuOpen = false
			p.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			curM := locNow()
			presets := []struct {
				preset domain.ViewportPreset
				icon   *ui.SVG
				title  string
				dims   string
			}{
				{domain.ViewportResponsive, icons.Maximize2, curM.BrowserViewportResponsive(), ""},
				{domain.ViewportDesktop, icons.Monitor, splitViewportPresetTitle(curM.BrowserViewportDesktop(), "1280×800"), "1280×800"},
				{domain.ViewportTablet, icons.Tablet, splitViewportPresetTitle(curM.BrowserViewportTablet(), "768×1024"), "768×1024"},
				{domain.ViewportMobile, icons.Smartphone, splitViewportPresetTitle(curM.BrowserViewportMobile(), "390×844"), "390×844"},
			}
			for _, item := range presets {
				pr := item.preset
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              "browser-vp-" + string(pr),
					Icon:             item.icon,
					IconSize:         vpMenuIconSize,
					IconSlotWidth:    vpMenuIconSlot,
					Title:            item.title,
					TrailingText:     item.dims,
					ReserveCheckSlot: true,
					Selected:         func() bool { return stateMemo.Get().curVP.Preset == pr },
					OnClick: func() {
						if st := stateMemo.Peek(); st.activeTab != nil {
							p.applyViewportFromUI(sidMemo.Peek(), st.activeTab.ID, domain.ViewportSpec{Preset: pr, Zoom: st.curVP.Zoom})
						}
						p.viewportMenuOpen = false
						p.bumpOverlay()
						p.bumpPanel()
					},
				})
			}

			applyCustom := func() {
				w, wErr := strconv.Atoi(strings.TrimSpace(p.vpCustomWSig.Peek()))
				h, hErr := strconv.Atoi(strings.TrimSpace(p.vpCustomHSig.Peek()))
				if wErr != nil || hErr != nil || w <= 0 || h <= 0 {
					return
				}
				st := stateMemo.Peek()
				if st.activeTab == nil {
					return
				}
				norm := domain.NormalizeViewport(domain.ViewportSpec{
					Preset: domain.ViewportCustom, Width: w, Height: h, Zoom: st.curVP.Zoom,
				})
				p.vpCustomWSig.Set(strconv.Itoa(norm.Width))
				p.vpCustomHSig.Set(strconv.Itoa(norm.Height))
				p.applyViewportFromUI(sidMemo.Peek(), st.activeTab.ID, norm)
				p.viewportMenuOpen = false
				p.bumpOverlay()
				p.bumpPanel()
			}
			isCustomFn := func() bool { return stateMemo.Get().curVP.Preset == domain.ViewportCustom }

			// 自定义尺寸区：采用柔和微表面容器替代生硬间隔线，左图标槽与右勾选槽均严格对齐预设菜单列。
			ui.Column().Key("browser-vp-custom-box").Style(
				s.Width(s.Fill),
				s.Margin(theme.Space6, 0, 0, 0),
				s.Padding(theme.Space6, theme.Space8, theme.Space8, theme.Space8),
				s.Gap(theme.Space6),
				s.Radius(overlay.PopoverRowRadius()),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Background(cur.CardHover.Alpha(0.58))
				}),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					ui.Box().Style(s.Width(vpMenuIconSlot), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Icon(icons.Sliders).Style(
							s.Width(vpMenuIconSize), s.Height(vpMenuIconSize),
							s.TextColor(func() s.Color {
								if isCustomFn() {
									return ink()
								}
								return iconCol()
							}),
						)
					})
					ui.Text(locFn(locales.Messages.BrowserViewportCustom)).Style(
						s.FontSize(theme.FontTitle), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
						s.FontWeight(func() s.Weight {
							if isCustomFn() {
								return theme.WeightMedium
							}
							return theme.WeightRegular
						}),
						s.TextColor(func() s.Color {
							if isCustomFn() {
								return ink()
							}
							return inkMuted()
						}),
					)
					ui.Text(func() string {
						vp := stateMemo.Get().curVP
						if vp.Preset == domain.ViewportCustom && vp.Width > 0 && vp.Height > 0 {
							return fmt.Sprintf("%d×%d", vp.Width, vp.Height)
						}
						return ""
					}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
					ui.Box().Style(
						s.Width(overlay.MenuCheckSlotWidth), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					).Children(func() {
						ui.Show(isCustomFn, func() {
							ui.Icon(icons.Check).Style(s.Width(13.5), s.Height(13.5), s.TextColor(accentCol))
						})
					})
				})

				softDimFieldStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RSM),
						s.Background(cur.Shell),
						s.BorderWidth(0.5),
						s.BorderColor(cur.LineSoft.Alpha(0.45)),
						s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.45))),
						s.FocusWithin(s.BorderWidth(1), s.BorderColor(cur.Accent.Alpha(0.75))),
					)
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						box, in := form.TextField(form.TextFieldSpec{
							BoxKey:      "browser-vp-w-box",
							InputKey:    "browser-vp-w-in",
							Value:       p.vpCustomWSig,
							Label:       func() string { return "W" },
							Placeholder: func() string { return "1280" },
							Height:      vpInputHeight,
							FontSize:    theme.FontCaption,
							PadX:        theme.Space6,
							BorderWidth: 0.5,
							CardBg:      true,
							FocusAccent: true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
						box.Style(softDimFieldStyle)
						in.Style(s.TextAlign(s.Center), s.Font("monospace"))
					})
					ui.Text("×").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						box, in := form.TextField(form.TextFieldSpec{
							BoxKey:      "browser-vp-h-box",
							InputKey:    "browser-vp-h-in",
							Value:       p.vpCustomHSig,
							Label:       func() string { return "H" },
							Placeholder: func() string { return "800" },
							Height:      vpInputHeight,
							FontSize:    theme.FontCaption,
							PadX:        theme.Space6,
							BorderWidth: 0.5,
							CardBg:      true,
							FocusAccent: true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
						box.Style(softDimFieldStyle)
						in.Style(s.TextAlign(s.Center), s.Font("monospace"))
					})
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        "browser-vp-apply",
						Label:      locFn(locales.Messages.BrowserViewportApply),
						Tooltip:    locFn(locales.Messages.BrowserViewportApply),
						Tone:       primitive.ToneBare,
						Radius:     primitive.RadiusBtn,
						Width:      vpInputHeight,
						Height:     vpInputHeight,
						ShrinkZero: true,
						ExtraStyle: []s.Attr{
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(
									s.Radius(cur.RSM),
									s.Background(cur.Shell),
									s.BorderWidth(0.5),
									s.BorderColor(cur.LineSoft.Alpha(0.50)),
									s.TextColor(cur.InkMuted),
									theme.HoverAttr(cur.Animating),
									s.Hover(s.Background(cur.Accent.Alpha(0.18)), s.BorderColor(cur.Accent.Alpha(0.42)), s.TextColor(cur.Accent)),
									s.Pressed(s.Background(cur.Accent.Alpha(0.26)), s.TextColor(cur.Accent)),
								)
							}),
						},
						OnClick: applyCustom,
						Children: func(primitive.InteractiveState) {
							ui.Icon(icons.Check).Style(s.Width(13.5), s.Height(13.5))
						},
					})
				})
			})

			// 缩放控制行：左侧图标与文案严格对齐预设列，右侧柔和胶囊步进组且支持点击百分比一键重置 100%。
			ui.Row().Key("browser-zoom-row").Style(
				s.Width(s.Fill),
				s.Margin(theme.Space6, 0, 0, 0),
				s.Padding(theme.Space4, theme.Space8),
				s.Align(s.Center),
				s.Gap(theme.Space8),
			).Children(func() {
				ui.Box().Style(s.Width(vpMenuIconSlot), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Icon(icons.ZoomIn).Style(s.Width(vpMenuIconSize), s.Height(vpMenuIconSize), s.TextColor(iconCol))
				})
				ui.Text(locFn(locales.Messages.BrowserZoomLabel)).Style(
					s.FontSize(theme.FontTitle), s.TextColor(ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				)
				setZoom := func(next float64) {
					if st := stateMemo.Peek(); st.activeTab != nil {
						p.applyViewportFromUI(sidMemo.Peek(), st.activeTab.ID, domain.ViewportSpec{
							Preset: st.curVP.Preset, Width: st.curVP.Width, Height: st.curVP.Height, Zoom: next,
						})
						p.bumpPanel()
					}
				}
				updateZoom := func(delta float64) {
					if st := stateMemo.Peek(); st.activeTab != nil {
						setZoom(st.curVP.Zoom + delta)
					}
				}
				// 缩放加减采用稳重静态图标，避免 Plus 悬停 90° 旋转动画在中间帧被误看成斜叉 ×。
				ui.Row().Key("browser-zoom-stepper").Style(
					s.Height(vpInputHeight), s.Padding(2, 2), s.Align(s.Center), s.Gap(2), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RPill), s.Background(cur.CardHover.Alpha(0.75)))
					}),
				).Children(func() {
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        "browser-zoom-out",
						Label:      func() string { return "-" },
						Tone:       primitive.ToneGhost,
						Radius:     primitive.RadiusPill,
						Width:      22,
						Height:     22,
						ShrinkZero: true,
						OnClick:    func() { updateZoom(-0.1) },
						Children: func(st primitive.InteractiveState) {
							ui.Icon(icons.Minus).Style(s.Width(12), s.Height(12), s.TextColor(st.Fg))
						},
					})
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        "browser-zoom-reset",
						Label:      func() string { return locNow().BrowserZoomLabel() + " 100%" },
						Tooltip:    func() string { return locNow().BrowserZoomLabel() + " 100%" },
						Tone:       primitive.ToneGhost,
						Radius:     primitive.RadiusPill,
						Height:     22,
						Padding:    s.Padding(0, theme.Space6),
						ShrinkZero: true,
						ExtraStyle: []s.Attr{s.MinWidth(44)},
						OnClick:    func() { setZoom(1.0) },
						Children: func(primitive.InteractiveState) {
							ui.Text(func() string {
								return fmt.Sprintf("%.0f%%", stateMemo.Get().curVP.Zoom*100)
							}).Style(
								s.FontSize(theme.FontCaption),
								s.FontWeight(theme.WeightMedium),
								s.Font("monospace"),
								s.SingleLine(true),
								s.TextColor(func() s.Color {
									if math.Abs(stateMemo.Get().curVP.Zoom-1.0) > 0.005 {
										return accentCol()
									}
									return ink()
								}),
							)
						},
					})
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        "browser-zoom-in",
						Label:      func() string { return "+" },
						Tone:       primitive.ToneGhost,
						Radius:     primitive.RadiusPill,
						Width:      22,
						Height:     22,
						ShrinkZero: true,
						OnClick:    func() { updateZoom(0.1) },
						Children: func(st primitive.InteractiveState) {
							ui.Icon(icons.Plus).Style(s.Width(12), s.Height(12), s.TextColor(st.Fg))
						},
					})
				})
			})
		},
	})
}
