// panel_header.go 渲染右侧面板折叠开关、macOS 顶行外框、顶栏控制分区与右端操作按钮。
package frame

import (
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildPanelToggle 画钉在工作区右上角的单颗面板开关，开合时留在原处，图标右侧那格随开合淡入淡出。
func (c *Controller) buildPanelToggle(top, right float32) {
	openFn := func() bool {
		_ = c.signals.Watch(kit.DomainPanel)
		return c.IsPanelOpen()
	}
	labelFn := func() string {
		if openFn() {
			return locales.PanelToggleClose()
		}
		return locales.PanelToggleOpen()
	}
	kit.SplitPaneToggleButton("panel-toggle", labelFn, labelFn, openFn, true, func() {
		c.togglePanel()
	}).Style(s.Position(s.Absolute), s.Top(top), s.Right(right), s.ZIndex(30))
}

type panelTopRowMetrics struct {
	panelW, panelProgress, maxProgress, leftPad, rightPad float32
	fullInnerW, innerW, fullClipW, clipW, dividerAlpha    float32
	fullyMaximized, collapsed, compact, animating         bool
}

// buildPanelTopRowLive 响应式渲染 macOS 顶行里右侧面板上方的标签条与右端操作区：
// 拖拽调宽与滑行期间仅更新宽度/内边距/透明度和分隔线重绘，零重建保留横向滚动位置与动画连续性。
func (c *Controller) buildPanelTopRowLive(live PanelTopRowLiveLayout) {
	readF := func(fn func() float32) float32 {
		if fn != nil {
			return fn()
		}
		return 0
	}
	readB := func(fn func() bool) bool {
		return fn != nil && fn()
	}
	metricsMemo := ui.NewMemo(func() panelTopRowMetrics {
		_ = c.signals.Watch(kit.DomainPanel)
		pw := readF(live.PanelW)
		pp := readF(live.PanelProgress)
		mp := readF(live.MaxProgress)
		lp := readF(live.LeftPad)
		rp := readF(live.RightPad)
		panelOpen := c.IsPanelOpen()
		fullyMax := mp >= 1 && pp >= 1 && panelOpen && c.header.Maximized
		fullInnerW := kit.SplitShellWidth(max(float32(0), pw-1), 1)
		innerW := kit.SplitShellWidth(max(float32(0), pw-1), pp)
		collapsed := !fullyMax && innerW < 0.5 && !panelOpen
		fadeEnd := min(fullInnerW, rp+48)
		var divA float32
		if innerW > rp {
			if span := fadeEnd - rp; span > 0 {
				divA = min(float32(1), (innerW-rp)/span)
			} else {
				divA = 1
			}
		}
		divA *= max(float32(0), 1-mp)
		return panelTopRowMetrics{
			panelW:         pw,
			panelProgress:  pp,
			maxProgress:    mp,
			leftPad:        lp,
			rightPad:       rp,
			fullInnerW:     fullInnerW,
			innerW:         innerW,
			fullClipW:      max(float32(0), 1+fullInnerW-rp),
			clipW:          max(float32(0), 1+innerW-rp),
			dividerAlpha:   divA,
			fullyMaximized: fullyMax,
			collapsed:      collapsed,
			compact:        readB(live.Compact),
			animating:      pp < 1 || (mp > 0 && !fullyMax),
		}
	})
	modeMemo := ui.NewMemo(func() panelShellMode {
		m := metricsMemo.Get()
		return panelShellMode{collapsed: m.collapsed, compact: m.compact}
	})
	animatingFn := func() bool { return metricsMemo.Get().animating }

	ui.DynamicOn(modeMemo.Get, func(mode panelShellMode) {
		if mode.collapsed {
			ui.Box().Key("panel-top-row").Style(s.Width(0), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip))
			return
		}

		pal := theme.Reader()
		topRow := ui.Row().Key("panel-top-row").Style(
			s.Width(func() s.Length { return s.Px(1 + metricsMemo.Get().innerW) }),
			s.NoShrink(true), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
		)
		topRow.DrawOver(func(painter *ui.Painter, r ui.Rect) {
			if a := metricsMemo.Peek().dividerAlpha; a > 0.005 {
				painter.Fill(ui.Rect{X: r.X, Y: r.Y + (r.H-20)/2, W: 1, H: 20}, pal.Peek().LineFloat.Alpha(a), 0)
			}
		})
		firstDiv := true
		ui.Watch(func() float32 { return metricsMemo.Get().dividerAlpha }, func(_, _ float32) {
			if firstDiv {
				firstDiv = false
				return
			}
			topRow.Repaint()
		})
		theme.RepaintOn(topRow, pal)
		topRow.Children(func() {
			clip := ui.Row().Key("panel-top-clip").Style(
				s.Width(func() s.Length { return s.Px(metricsMemo.Get().clipW) }),
				s.NoShrink(true), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
				ui.LiveOpacity(func() float32 {
					m := metricsMemo.Get()
					if m.panelProgress >= 0.999 {
						return 1
					}
					fadeSpan := min(m.fullClipW, float32(72))
					availAlpha := float32(0)
					if fadeSpan > 0 && m.clipW > 0 {
						availAlpha = min(float32(1), m.clipW/fadeSpan)
					}
					return min(m.panelProgress, availAlpha)
				}),
			)
			clip.Children(func() {
				ui.Row().Key("panel-top-inner").Style(
					s.Width(func() s.Length { return s.Px(metricsMemo.Get().fullClipW) }),
					s.NoShrink(true), s.Height(s.Fill), s.Align(s.Center),
					s.Padding(func() s.Edges { return s.Pad(0, 0, 0, metricsMemo.Get().leftPad) }),
				).IgnoreInput(func() bool {
					_ = c.signals.Watch(kit.DomainPanel)
					return !c.IsPanelOpen()
				}).Children(func() {
					c.buildPanelHeaderControls(mode.compact, false, animatingFn)
				})
			})
		})
	})
}

// buildPanelHeaderControls 按旧版 Electron PanelArea.tsx 对齐顶栏分区：
// 左侧 [横滚标签条 + 加号按钮]，中间可拖窗口留白，右侧靠右固定 [弹出独立窗口, 全屏/退出全屏]。
func (c *Controller) buildPanelHeaderControls(compact, inCardHeader bool, maxMoving func() bool) {
	c.buildPanelHeaderControlsLive(func() bool { return compact }, inCardHeader, maxMoving)
}

func (c *Controller) buildPanelHeaderControlsLive(compactFn func() bool, _ bool, maxMoving func() bool) {
	pal := theme.Reader()
	reducedFn := theme.ReducedOf(pal)
	isReduced := func() bool { return reducedFn() || c.reduceMotion() }
	scrollSt := kit.EnsureScroll(&c.tabScroll)
	animatingMemo := ui.NewMemo(func() bool { return maxMoving != nil && maxMoving() })

	type panelTabForKey struct {
		id   int
		kind string
	}
	type revealTrigger struct {
		panelVer, pluginVer uint64
		animating           bool
		locale              string
	}
	tabsMemo := ui.NewMemoFunc(func() []statewf.PanelTabRef {
		_ = c.signals.Watch(kit.DomainPanel)
		_ = c.signals.Watch(kit.DomainPlugins)
		layout := c.layouts[c.activeScope.SessionID]
		if layout == nil || len(layout.Tabs) == 0 {
			return nil
		}
		return slices.Clone(layout.Tabs)
	}, func(x, y []statewf.PanelTabRef) bool { return slices.Equal(x, y) })
	activeIDMemo := ui.NewMemo(func() int {
		_ = c.signals.Watch(kit.DomainPanel)
		_ = c.signals.Watch(kit.DomainPlugins)
		if act, ok := c.ActiveTab(); ok {
			return act.ID
		}
		return 0
	})
	activeSel := ui.NewSelector[int](activeIDMemo)
	multiTabMemo := ui.NewMemo(func() bool { return len(tabsMemo.Get()) > 1 })
	revealSeq := ui.NewSignal(uint64(0))
	initNeedReveal := false
	firstReveal := true
	ui.Watch(func() revealTrigger {
		return revealTrigger{
			panelVer:  c.signals.Watch(kit.DomainPanel),
			pluginVer: c.signals.Watch(kit.DomainPlugins),
			animating: animatingMemo.Get(),
			locale:    locales.ActiveLocale(),
		}
	}, func(cur, _ revealTrigger) {
		_, need := c.syncPanelHeaderRevealState(locales.In(cur.locale), cur.animating)
		if firstReveal {
			firstReveal = false
			initNeedReveal = need
			return
		}
		if need {
			revealSeq.Set(revealSeq.Peek() + 1)
		}
	})

	ui.Row().Key("panel-heading").Style(s.MinWidth(0), s.Align(s.Center), s.Gap(2)).Children(func() {
		wrap := ui.Box().Key("panel-tabs-wrap").Style(s.MinWidth(0), s.Align(s.Center))
		wrapSize := wrap.Size()
		wrap.Children(func() {
			scroll := ui.ScrollView().Key("panel-tabs-scroll").Scrollbars(false).TrackScroll(scrollSt).
				Role(ui.RoleTabList).Label(locales.PanelTabListLabel).
				Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.MinWidth(0), s.Align(s.Center))
			overX := layout.AttachNativeHorizontalPhysics(scroll, scrollSt, layout.NativeScrollHorizontalOptions{
				OnScroll: func(ev ui.ScrollEvent) bool {
					return c.handlePanelTabScrollInput(ev, ui.Untrack(isReduced))
				},
			})
			scroll.Children(func() {
				inner := ui.Row().Key("panel-tabs-inner").Style(
					s.Align(s.Center), s.Gap(2), s.NoShrink(true),
					ui.LivePose(func() s.Transform {
						if rx := float32(math.Round(float64(-overX.Get()))); rx != 0 {
							return s.Transform{X: rx}
						}
						return s.Transform{}
					}),
				)
				inner.Children(func() {
					ui.For(tabsMemo.Get, func(ref statewf.PanelTabRef) panelTabForKey {
						return panelTabForKey{id: ref.ID, kind: ref.Kind}
					}, func(ref statewf.PanelTabRef) {
						tabID := ref.ID
						isCurrent := func() bool { return activeSel.Is(tabID) }
						edgePos := func() (bool, bool) {
							ts := tabsMemo.Peek()
							return len(ts) > 0 && ts[0].ID == tabID, len(ts) > 0 && ts[len(ts)-1].ID == tabID
						}
						c.buildPanelTabChip(ref, isCurrent, initNeedReveal, revealSeq, multiTabMemo.Get, edgePos, scroll, scrollSt, wrapSize)
					})
				})
			})
			c.attachPanelTabEdgeFades(scroll, scrollSt, wrapSize)
		})

		addLabelFn := locales.PanelAddLabel
		action.IconButton(action.IconSpec{
			Key:              "panel-add-tab",
			Icon:             icons.Plus,
			Label:            addLabelFn,
			Tooltip:          addLabelFn,
			TooltipPlacement: kit.TooltipBottom,
			Size:             22,
			IconSize:         13,
			HasExpanded:      true,
			ShrinkZero:       true,
			Ref:              &c.addBtnHandle,
			OnClick:          func() { c.openNewStartTab() },
		}).Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) }))
	})

	ui.Spacer().Style(s.MinWidth(4), s.Height(s.Fill)).DragWindow()

	showPopout := ui.NewMemo(func() bool {
		_ = c.signals.Watch(kit.DomainPanel)
		active, ok := c.ActiveTab()
		return ok && active.Kind != string(state.PanelStart)
	})
	showFullScreen := ui.NewMemo(func() bool {
		_ = c.signals.Watch(kit.DomainPanel)
		_ = c.signals.Watch(kit.DomainLayout)
		return (compactFn == nil || !compactFn()) || c.header.Maximized
	})
	maximizedMemo := ui.NewMemo(func() bool {
		_ = c.signals.Watch(kit.DomainPanel)
		return c.header.Maximized
	})
	ui.Show(func() bool { return showPopout.Get() || showFullScreen.Get() }, func() {
		ui.Row().Key("panel-top-actions").Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(func() {
			ui.Show(showPopout, func() {
				popLabelFn := locales.PanelPopoutLabel
				action.IconButton(action.IconSpec{
					Key:              "panel-popout-tab",
					Icon:             icons.ExternalLink,
					Label:            popLabelFn,
					Tooltip:          popLabelFn,
					TooltipPlacement: kit.TooltipBottom,
					Size:             20,
					IconSize:         12,
					ShrinkZero:       true,
					OnClick: func() {
						if active, ok := c.ActiveTab(); ok && c.host != nil && c.host.PopoutPanelTab != nil {
							c.host.PopoutPanelTab(active.ID)
						}
					},
				})
			})
			ui.Show(showFullScreen, func() {
				fullLabelFn := func() string {
					if maximizedMemo.Get() {
						return locales.PanelExitFullScreenLabel()
					}
					return locales.PanelFullScreenLabel()
				}
				hoverSig := ui.NewSignal(false)
				btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:              "panel-maximize-tab",
					Label:            fullLabelFn,
					Tooltip:          fullLabelFn,
					TooltipPlacement: theme.TooltipBottom,
					Tone:             primitive.ToneGhost,
					Radius:           primitive.RadiusSM,
					Width:            20,
					Height:           20,
					Justify:          s.Center,
					OnHover:          hoverSig.Set,
					OnClick:          func() { c.togglePanelMaximized() },
					ExtraStyle: []s.Attr{theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.TextColor(cur.Icon), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
					})},
				})
				btn.Children(func() {
					ui.Show(maximizedMemo, func() {
						kit.AnimatedIcon("panel-max-ico-min", icons.Minimize2, 12, s.Color{}, hoverSig)
					}, func() {
						kit.AnimatedIcon("panel-max-ico-max", icons.Maximize2, 12, s.Color{}, hoverSig)
					})
				})
			})
		})
	})
}

func (c *Controller) syncPanelHeaderRevealState(m locales.Messages, animating bool) (activeID int, needReveal bool) {
	active, hasActive := c.ActiveTab()
	activeLabel := ""
	if hasActive {
		activeID = active.ID
		activeLabel = c.TabLabelFor(active, m)
	}
	tabCount := 0
	if layout := c.layouts[c.activeScope.SessionID]; layout != nil {
		tabCount = len(layout.Tabs)
	}
	panelOpen := c.IsPanelOpen()
	changed := c.header.RevealActiveTab ||
		activeID != c.header.LastActiveTabID ||
		tabCount != c.header.LastTabCount ||
		activeLabel != c.header.LastActiveLabel ||
		(panelOpen && !c.header.LastPanelOpen) ||
		c.header.Maximized != c.header.LastMaximized ||
		(c.header.LastMaxMoving && !animating)
	if panelOpen {
		if animating {
			if changed {
				c.header.RevealActiveTab = true
			}
			c.header.LastMaxMoving = true
			return activeID, false
		}
		c.header.RevealActiveTab = false
		c.header.LastActiveTabID = activeID
		c.header.LastTabCount = tabCount
		c.header.LastActiveLabel = activeLabel
		c.header.LastPanelOpen = true
		c.header.LastMaximized = c.header.Maximized
		c.header.LastMaxMoving = false
		return activeID, changed
	}
	c.header.LastPanelOpen = false
	c.header.LastMaxMoving = false
	return activeID, false
}
