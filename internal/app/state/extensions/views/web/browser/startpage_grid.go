// startpage_grid.go 渲染 Apple Safari / iTab 风格单层饱满大圆角快捷应用网格：
// 彻底去除双层套娃灰框、实现丝滑悬停微浮微放大、iOS 长按仅抖动图标块（文字静止锐利）、拖拽重排与右键/删除确认。
package browser

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	spAppTileWidth  float32 = 76
	spAppIconSize   float32 = 56
	spAppIconRadius float32 = 14
)

func (c *startPageController) buildAppsGrid(
	r ui.Reader[theme.Palette],
	uiCtx *ui.Context,
	panelKey string,
	compactWMemo *ui.Memo[bool],
) {
	reducedFn := theme.ReducedOf(r)
	jigglePhase := ui.NewSignal[float64](0)
	dragRev := ui.NewSignal[uint64](0)

	jiggleLoop := ui.OnFrame(func(f ui.Frame) bool {
		if !c.editSig.Peek() || ui.Untrack(reducedFn) {
			jigglePhase.Set(0)
			return false
		}
		dt := f.Delta.Seconds()
		if dt <= 0 {
			return true
		}
		if dt > 0.08 {
			dt = 0.08
		}
		jigglePhase.Set(jigglePhase.Peek() + dt)
		return true
	})
	if !c.editSig.Peek() || ui.Untrack(reducedFn) {
		jiggleLoop.Stop()
	}

	firstJiggle := true
	ui.Watch(func() [2]bool {
		return [2]bool{c.editSig.Get(), reducedFn()}
	}, func(cur, _ [2]bool) {
		if firstJiggle {
			firstJiggle = false
			return
		}
		if cur[0] && !cur[1] {
			jiggleLoop.Start()
		} else {
			jiggleLoop.Stop()
			jigglePhase.Set(0)
		}
	})
	ui.OnCleanup(func() {
		jiggleLoop.Stop()
		c.cancelAppLongPress()
		c.cancelDrag()
	})

	type appsKey struct {
		rev uint64
		sig string
	}
	appsMemo := ui.NewMemo(func() appsKey {
		rev := c.revSig.Get()
		apps := c.snapshot().Apps
		var sb strings.Builder
		for i, a := range apps {
			if i > 0 {
				sb.WriteByte('|')
			}
			sb.WriteString(a.ID)
			sb.WriteByte(':')
			sb.WriteString(a.Name)
			sb.WriteByte(':')
			sb.WriteString(a.IconMode)
			sb.WriteByte(':')
			sb.WriteString(a.IconText)
			sb.WriteByte(':')
			sb.WriteString(a.IconColor)
			sb.WriteByte(':')
			sb.WriteString(a.IconFile)
		}
		return appsKey{rev: rev, sig: sb.String()}
	})

	ui.DynamicOn(func() string { return appsMemo.Get().sig }, func(string) {
		apps := c.snapshot().Apps
		if len(apps) == 0 {
			return
		}
		ui.Row().Key("sp-apps-grid-"+panelKey).Style(
			s.Width(s.Fill), s.Wrap(true), s.Justify(s.Center), s.Padding(theme.Space4, 0, theme.Space4, 0),
			s.Dynamic(func() s.Attr {
				if compactWMemo != nil && compactWMemo.Get() {
					return s.Of(s.MaxWidth(368), s.Gap(theme.Space12))
				}
				return s.Of(s.MaxWidth(520), s.Gap(theme.Space16))
			}),
		).Children(func() {
			for idx, item := range apps {
				c.buildAppTile(r, uiCtx, panelKey, idx, item, reducedFn, jigglePhase, dragRev)
			}
		})
	})
}

func (c *startPageController) buildAppTile(
	r ui.Reader[theme.Palette],
	uiCtx *ui.Context,
	panelKey string,
	idx int,
	app StartPageAppItem,
	reducedFn func() bool,
	jigglePhase *ui.Signal[float64],
	dragRev *ui.Signal[uint64],
) {
	elRef := c.appEls[app.ID]
	if elRef == nil {
		elRef = new(ui.Element)
		c.appEls[app.ID] = elRef
	}
	hoveredSig := ui.NewSignal(false)
	pressedSig := ui.NewSignal(false)
	hoverAnim := ui.NewAnimated(float32(0), ui.Animation{Duration: 150 * time.Millisecond, Ease: theme.EasePlumeOut})
	pressAnim := ui.NewAnimated(float32(0), ui.Animation{Duration: 110 * time.Millisecond, Ease: theme.EasePlumeOut})

	firstHover := true
	ui.Watch(hoveredSig.Get, func(on, _ bool) {
		if firstHover {
			firstHover = false
			return
		}
		target := float32(0)
		if on && !c.editSig.Peek() {
			target = 1
		}
		theme.JumpOrAnimate(hoverAnim, target, ui.Animation{Duration: 150 * time.Millisecond, Ease: theme.EasePlumeOut}, ui.Untrack(reducedFn))
	})
	firstPress := true
	ui.Watch(pressedSig.Get, func(on, _ bool) {
		if firstPress {
			firstPress = false
			return
		}
		target := float32(0)
		if on && !c.editSig.Peek() {
			target = 1
		}
		theme.JumpOrAnimate(pressAnim, target, ui.Animation{Duration: 110 * time.Millisecond, Ease: theme.EasePlumeOut}, ui.Untrack(reducedFn))
	})

	// 外层 tile 承载拖拽位移与克制悬停微抬，标题文字绝不旋转避免发虚。
	tile := ui.Box().Key(fmt.Sprintf("sp-app-tile-%s-%s", panelKey, app.ID)).Ref(elRef).Style(
		s.Width(spAppTileWidth), s.NoShrink(true), s.Align(s.Center), s.Overflow(s.Visible),
		s.Origin(0.5, 0.42),
		ui.LivePose(func() s.Transform {
			_ = dragRev.Get()
			if c.drag.active && c.drag.moved && c.drag.appID == app.ID {
				return s.Transform{X: c.drag.offsetX, Y: c.drag.offsetY, Scale: 1.07}
			}
			return s.Transform{}
		}),
	)

	// 仅对单层图标方块本身施加悬停轻浮微放大 / 按压微缩 / 编辑态克制抖动。
	iconPose := ui.LivePose(func() s.Transform {
		_ = dragRev.Get()
		if c.drag.active && c.drag.moved && c.drag.appID == app.ID {
			return s.Transform{}
		}
		if c.editSig.Get() {
			if reducedFn() {
				return s.Transform{}
			}
			ph := jigglePhase.Get()
			wave := math.Sin(ph*11.0 + float64(idx)*1.47)
			bob := math.Cos(ph*11.0 + float64(idx)*1.47)
			return s.Transform{
				Y:      float32(0.55 * bob),
				Rotate: float32(1.85 * wave),
			}
		}
		hv := hoverAnim.Get()
		pv := pressAnim.Get()
		scale := 1.0 + 0.04*hv - 0.05*pv
		return s.Transform{
			Y:     -2.5*hv + 0.8*pv,
			Scale: scale,
		}
	})

	openAppCtxMenu := func(at ui.Point) {
		c.cancelAppLongPress()
		c.cancelBgLongPress()
		if at.X == 0 && at.Y == 0 && elRef.Valid() {
			b := elRef.Bounds()
			at = ui.Point{X: b.X + b.W/2, Y: b.Y + b.H}
		}
		c.openContextMenu(spCtxMenuState{point: at, appID: app.ID, appURL: app.URL})
	}

	tile.Children(func() {
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:              fmt.Sprintf("sp-app-btn-%s-%s", panelKey, app.ID),
			Label:            func() string { return app.Name },
			Tooltip:          func() string { return app.URL },
			TooltipPlacement: theme.TooltipBottom,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusCard,
			Padding:          s.Padding(theme.Space4, theme.Space2),
			OnHover:          hoveredSig.Set,
			OnClick: func() {
				if c.drag.suppressC || c.appLongFired {
					c.drag.suppressC = false
					c.appLongFired = false
					return
				}
				c.closeLightPopovers()
				if c.editSig.Peek() {
					c.openEditAppModal(app)
					return
				}
				if c.openInput != nil {
					c.openInput(app.URL)
				}
			},
			ExtraStyle: []s.Attr{s.Width(s.Fill), s.Align(s.Center)},
			Children: func(_ primitive.InteractiveState) {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Overflow(s.Visible)).Children(func() {
					ui.Box().Style(
						s.Width(spAppIconSize), s.Height(spAppIconSize), s.Origin(0.5, 0.5), iconPose,
					).Children(func() {
						c.renderAppIconBox(r, app, spAppIconSize, spAppIconRadius)
					})
					ui.Text(app.Name).Style(
						s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
						s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(spAppTileWidth-2), s.TextAlign(s.Center),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
				})
			},
		})
		btn.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 1 {
					openAppCtxMenu(ev.Window)
					return
				}
				if ev.Button != 0 {
					return
				}
				pressedSig.Set(true)
				c.cancelBgLongPress()
				c.appLongFired = false
				c.appPressStart = ev.Window
				if c.editSig.Peek() {
					c.drag = spDragReorderState{
						active:   true,
						appID:    app.ID,
						startWin: ev.Window,
						curWin:   ev.Window,
					}
					return
				}
				c.cancelAppLongPress()
				gen := c.appPressGen
				if uiCtx != nil {
					c.appPressCancel = uiCtx.After(spLongPressDuration, func() {
						if c.appPressGen != gen {
							return
						}
						pressedSig.Set(false)
						c.appLongFired = true
						c.drag.suppressC = true
						c.setEditMode(true)
					})
				}
			case ui.PointerMove:
				if c.appPressCancel != nil {
					dx := ev.Window.X - c.appPressStart.X
					dy := ev.Window.Y - c.appPressStart.Y
					if dx*dx+dy*dy >= spDragStartThreshold*spDragStartThreshold {
						c.cancelAppLongPress()
					}
				}
				if c.drag.active && c.drag.appID == app.ID {
					dx := ev.Window.X - c.drag.startWin.X
					dy := ev.Window.Y - c.drag.startWin.Y
					if !c.drag.moved && dx*dx+dy*dy >= spDragStartThreshold*spDragStartThreshold {
						c.drag.moved = true
						c.drag.suppressC = true
					}
					if c.drag.moved {
						c.drag.curWin = ev.Window
						c.drag.offsetX = dx
						c.drag.offsetY = dy
						if targetID := c.hitTestOtherApp(app.ID, ev.Window); targetID != "" {
							c.reorderApps(app.ID, targetID)
							c.drag.startWin = ev.Window
							c.drag.offsetX = 0
							c.drag.offsetY = 0
							c.bumpLocal()
						}
						dragRev.Set(dragRev.Peek() + 1)
					}
				}
			case ui.PointerRelease:
				pressedSig.Set(false)
				c.cancelAppLongPress()
				if c.drag.active && c.drag.appID == app.ID {
					suppress := c.drag.moved || c.appLongFired
					c.cancelDrag()
					c.drag.suppressC = suppress
					dragRev.Set(dragRev.Peek() + 1)
				}
			case ui.PointerCancel:
				pressedSig.Set(false)
				c.cancelAppLongPress()
				c.cancelDrag()
				dragRev.Set(dragRev.Peek() + 1)
			}
		})
		btn.OnMenuPress(openAppCtxMenu)

		ui.Show(c.editSig.Get, func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:              fmt.Sprintf("sp-app-del-%s-%s", panelKey, app.ID),
				Label:            func() string { return panelLocNow().BrowserStartMenuDeleteApp() + " " + app.Name },
				Tooltip:          panelLocFn(locales.Messages.BrowserStartMenuDeleteApp),
				TooltipPlacement: theme.TooltipTop,
				Tone:             primitive.ToneBare,
				Radius:           primitive.RadiusPill,
				Width:            20,
				Height:           20,
				Align:            s.Center,
				Justify:          s.Center,
				OnClick: func() {
					c.requestDeleteApp(app)
				},
				ExtraStyle: []s.Attr{
					s.Position(s.Absolute), s.Top(-2), s.Right(4), s.ZIndex(8),
					s.BorderWidth(1.5), theme.HoverOf(r),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						badgeBg := cur.Ink.Alpha(theme.Lerp(0.72, 0.86, cur.DarkMix))
						return s.Of(
							s.Background(badgeBg),
							s.BorderColor(cur.Shell.Alpha(0.92)),
							s.Hover(s.Background(cur.Danger), s.BorderColor(cur.Danger)),
							theme.PopoverShadowAttr(cur.DarkMix),
						)
					}),
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icons.Close).Style(
						s.Width(10), s.Height(10),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.TextColor(cur.Shell), s.GroupHover(s.TextColor(s.RGB(255, 255, 255))))
						}),
					)
				},
			})
		})
	})
}

func (c *startPageController) hitTestOtherApp(dragID string, winPt ui.Point) string {
	for id, ref := range c.appEls {
		if id == dragID || ref == nil || !ref.Valid() {
			continue
		}
		if spRectContains(ref.Bounds(), winPt) {
			return id
		}
	}
	return ""
}

func resolveFullBleedBrandAppIcon(rawURL string) (*icons.BrandBadge, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "github.com" || strings.HasSuffix(host, ".github.com") || host == "github.io" || strings.HasSuffix(host, ".github.io"):
		return icons.AppIconGitHub, true
	case host == "gitlab.com" || strings.HasSuffix(host, ".gitlab.com") || strings.Contains(host, "gitlab"):
		return icons.AppIconGitLab, true
	case host == "google.com" || strings.HasSuffix(host, ".google.com"):
		return icons.GlyphGoogle, false
	case host == "bing.com" || strings.HasSuffix(host, ".bing.com"):
		return icons.GlyphBing, false
	default:
		return nil, false
	}
}

// renderAppIconBox 渲染 Apple Safari / iTab 风格单层饱满大圆角 App 图标：
// 无外层灰边框与双层套娃，大圆角方块本身即为图标本体，仅带极轻悬浮漫阴影。
func (c *startPageController) renderAppIconBox(r ui.Reader[theme.Palette], app StartPageAppItem, size, radius float32) {
	mode := app.IconMode
	if mode == "" {
		mode = spIconModeAuto
	}

	// 1. 抓取/上传图片：单层 Full-Bleed Cover 铺满圆角方块，带极细 0.5px 发丝轮廓防纯白底融边
	if (mode == spIconModeImage || mode == spIconModeAuto) && app.IconFile != "" {
		if bmp := c.loadIconBitmap(app.IconFile); bmp != nil {
			ui.Box().Style(
				s.Width(size), s.Height(size), s.Radius(radius), s.Overflow(s.Clip), s.BorderWidth(0.5),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Background(cur.Float), s.BorderColor(cur.Ink.Alpha(theme.Lerp(0.08, 0.12, cur.DarkMix))), theme.PopoverShadowAttr(cur.DarkMix))
				}),
			).Children(func() {
				ui.Image(bmp).Fit(ui.Cover).Style(s.Width(size), s.Height(size))
			})
			return
		}
	}

	// 2. auto 模式优先命中全铺品牌矢量图标（GitHub / GitLab 无圆圈直接全铺，0.5px 极细发丝轮廓防白底融边）
	if mode == spIconModeAuto {
		if appIcon, fullBleed := resolveFullBleedBrandAppIcon(app.URL); appIcon != nil {
			ui.Box().Style(
				s.Width(size), s.Height(size), s.Radius(radius), s.Overflow(s.Clip),
				s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(0.5),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Background(cur.Float), s.BorderColor(cur.Ink.Alpha(theme.Lerp(0.08, 0.12, cur.DarkMix))), theme.PopoverShadowAttr(cur.DarkMix))
				}),
			).Children(func() {
				if fullBleed {
					renderStartPageBrandBadge(appIcon, size, true, r)
				} else {
					renderStartPageBrandBadge(appIcon, size*0.64, false, r)
				}
			})
			return
		}
		if badge := icons.ResolveBrandBadgeForHost(app.URL); badge != nil && badge != icons.BadgeWeb {
			ui.Box().Style(
				s.Width(size), s.Height(size), s.Radius(radius), s.Overflow(s.Clip),
				s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(0.5),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Background(cur.Float), s.BorderColor(cur.Ink.Alpha(theme.Lerp(0.08, 0.12, cur.DarkMix))), theme.PopoverShadowAttr(cur.DarkMix))
				}),
			).Children(func() {
				renderStartPageBrandBadge(badge, size*0.72, false, r)
			})
			return
		}
	}

	// 3. 文字图标（或 auto 兜底）：单层饱满语义色大圆角方块 + 清晰纯白字，零灰框套娃
	text := strings.TrimSpace(app.IconText)
	if text == "" {
		text = c.deriveIconText(app.Name, app.URL)
	}
	fontSz := size * 0.36
	if len([]rune(text)) >= 3 {
		fontSz = size * 0.27
	}
	ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(radius), s.Overflow(s.Clip),
		s.Align(s.Center), s.Justify(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			pair := resolveStartPageIconSwatch(cur, app.IconColor)
			return s.Of(s.Background(pair.bg), theme.PopoverShadowAttr(cur.DarkMix))
		}),
	).Children(func() {
		ui.Text(text).Style(
			s.FontSize(fontSz), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				return resolveStartPageIconSwatch(cur, app.IconColor).fg
			})),
		)
	})
}

func (c *startPageController) buildContextMenu(panelKey string) {
	st := c.ctxMenu
	m := panelLocNow()
	addItem := func(key string, icon *ui.SVG, title string, danger bool, onClick func()) {
		overlay.MenuItem(overlay.MenuItemSpec{
			Key:    key,
			Icon:   icon,
			Title:  title,
			Label:  title,
			Danger: danger,
			OnClick: func() {
				c.ctxMenuOpenSig.Set(false)
				onClick()
			},
		})
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "sp-ctx-menu-" + panelKey,
		FromPoint: true,
		Point:     st.point,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     168,
		MaxHeight: overlay.PopoverMaxHeight,
		Role:      ui.RoleMenu,
		Label:     func() string { return m.BrowserPluginName() },
		OnClose: func() {
			c.ctxMenuOpenSig.Set(false)
		},
		Body: func(_ ui.Element) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				if st.appID != "" {
					var target StartPageAppItem
					found := false
					for _, a := range c.snapshot().Apps {
						if a.ID == st.appID {
							target = a
							found = true
							break
						}
					}
					if found {
						addItem("sp-ctx-open", icons.ExternalLink, m.BrowserStartMenuOpenApp(), false, func() {
							if c.openInput != nil {
								c.openInput(target.URL)
							}
						})
						addItem("sp-ctx-edit", icons.Pencil, m.BrowserStartMenuEditApp(), false, func() {
							c.openEditAppModal(target)
						})
						arrangeLbl := m.BrowserStartMenuArrange()
						if c.editSig.Peek() {
							arrangeLbl = m.BrowserStartMenuDoneArrange()
						}
						addItem("sp-ctx-arr", icons.Grid2x2, arrangeLbl, false, func() {
							c.setEditMode(!c.editSig.Peek())
						})
						overlay.MenuSeparator()
						addItem("sp-ctx-del", icons.Trash2, m.BrowserStartMenuDeleteApp(), true, func() {
							c.requestDeleteApp(target)
						})
						return
					}
				}

				addItem("sp-ctx-add", icons.Plus, m.BrowserStartMenuAddApp(), false, func() {
					c.openAddAppModal()
				})
				arrangeLbl := m.BrowserStartMenuArrange()
				if c.editSig.Peek() {
					arrangeLbl = m.BrowserStartMenuDoneArrange()
				}
				addItem("sp-ctx-arrange", icons.Grid2x2, arrangeLbl, false, func() {
					c.setEditMode(!c.editSig.Peek())
				})
				overlay.MenuSeparator()
				addItem("sp-ctx-bg", icons.Image, m.BrowserStartMenuBackground(), false, func() {
					c.openBackgroundPanel()
				})
			})
		},
	})
}

func (c *startPageController) buildDeleteConfirmDialog() {
	st := c.delConfirm
	m := panelLocNow()
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		DialogKey:    "sp-delete-confirm",
		Icon:         icons.Trash2,
		Title:        m.BrowserStartDeleteConfirmTitle(st.appName),
		Detail:       m.BrowserStartDeleteConfirmDetail(),
		Width:        360,
		CancelKey:    "sp-delete-cancel",
		CancelLabel:  panelLocFn(locales.Messages.CommonCancel),
		ConfirmKey:   "sp-delete-ok",
		ConfirmLabel: m.CommonDelete(),
		ConfirmTone:  overlay.DialogToneDanger,
		OnCancel: func() {
			c.delConfirmOpenSig.Set(false)
		},
		OnConfirm: func() {
			targetID := st.appID
			c.delConfirmOpenSig.Set(false)
			c.deleteApp(targetID)
			delete(c.appEls, targetID)
			c.bumpLocal()
		},
	})
}
