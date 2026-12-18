// panel_header.go 渲染右侧面板折叠开关、macOS 顶行外框、顶栏控制分区与右端操作按钮。
package frame

import (
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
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
		_ = c.app.Signals.Watch(kit.DomainPanel)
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
	panelW, panelProgress, maxProgress, leftPad, rightPad    float32
	fullInnerW, innerW, fullClipW, clipW, dividerAlpha       float32
	panelOpen, fullyMaximized, collapsed, compact, animating bool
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
		_ = c.app.Signals.Watch(kit.DomainPanel)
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
			panelOpen:      panelOpen,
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
			// 因为 MyGo 布局强制容器外宽不小于自身内边距，所以滑行宽小于 rightPad（如 panelTogglePad）时须同步钳制右内边距，
			// 避免 panel-top-row 卡死在 rightPad 宽并与 stage-top-host 补偿右内边距叠加导致顶栏图标反向回弹或尾帧瞬移。
			s.Padding(func() s.Edges {
				m := metricsMemo.Get()
				return s.Pad(0, min(m.rightPad, 1+m.innerW), 0, 0)
			}),
			s.NoShrink(true), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
		)
		topRow.DrawOver(func(painter *ui.Painter, r ui.Rect) {
			if a := metricsMemo.Peek().dividerAlpha; a > 0.005 {
				painter.Fill(ui.Rect{X: r.X, Y: r.Y + (r.H-18)/2, W: 0.5, H: 18}, pal.Peek().LineFloat.Alpha(0.70*a), 0)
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
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
				ui.LiveOpacity(func() float32 {
					m := metricsMemo.Get()
					return panelTopClipAlpha(m.clipW, m.panelProgress, m.panelOpen)
				}),
			)
			clip.Children(func() {
				// 始终自适应 panel-top-clip 实宽（Grow(1)+MinWidth(0)），使右端 [↗□]/[⤢] 完整贴靠永不被右缘硬竖切，
				// 左侧标签条由自身真 Alpha EdgeFade 顺滑羽化露出。
				ui.Row().Key("panel-top-inner").Style(
					s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center),
					s.Padding(func() s.Edges { return s.Pad(0, 0, 0, metricsMemo.Get().leftPad) }),
				).IgnoreInput(func() bool {
					_ = c.app.Signals.Watch(kit.DomainPanel)
					return !c.IsPanelOpen()
				}).Children(func() {
					c.buildPanelHeaderControls(mode.compact, false, animatingFn)
				})
			})
			if live.Trailing != nil {
				ui.Show(func() bool { return metricsMemo.Get().clipW > 0 }, func() {
					ui.Row().Key("panel-top-trailing").Style(s.NoShrink(true), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Center)).Children(live.Trailing)
				})
			}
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
	isReduced := func() bool { return reducedFn() || c.app.ReduceMotion() }
	scrollSt := kit.EnsureScroll(&c.tabScroll)
	animatingMemo := ui.NewMemo(func() bool { return maxMoving != nil && maxMoving() })
	inlineVer := ui.NewSignal(uint64(0))

	pluginWatchSigMemo := ui.NewMemo(func() uint64 {
		_, _ = c.app.Signals.Watch(kit.DomainPanel), c.app.Signals.Watch(kit.DomainPlugins)
		h := uint64(14695981039346656037)
		if layout := c.layouts[c.activeScope.SessionID]; layout != nil {
			for _, ref := range layout.Tabs {
				if ref.Valid() && !isBuiltinPanelKind(state.PanelTabKind(ref.Kind)) {
					h = kit.FnvMixUint64(h, uint64(ref.ID))
					h = kit.FnvMixString(h, ref.Kind)
				}
			}
		}
		return h
	})

	// 订阅带局部通知的插件（如内置浏览器）的高频元信息变更，仅局部刷新顶栏芯片而不触发 DomainPanel 全窗重排。
	var inlineUnsubs []func()
	clearInlineSubs := func() {
		for _, off := range inlineUnsubs {
			if off != nil {
				off()
			}
		}
		inlineUnsubs = nil
	}
	uiCtx := currentUIContext()
	bindInlineSubs := func() {
		clearInlineSubs()
		if uiCtx == nil {
			return
		}
		m := locales.In(ui.Untrack(locales.ActiveLocale))
		if layout := c.layouts[c.activeScope.SessionID]; layout != nil {
			for _, ref := range layout.Tabs {
				if !ref.Valid() || isBuiltinPanelKind(state.PanelTabKind(ref.Kind)) {
					continue
				}
				if meta, ok := c.panelTabMeta(ref, m); ok && meta.Watch != nil {
					off := meta.Watch(uiCtx, func() {
						inlineVer.Set(inlineVer.Peek() + 1)
					})
					if off != nil {
						inlineUnsubs = append(inlineUnsubs, off)
					}
				}
			}
		}
	}
	// 因为 ui.Watch 首次挂载不触发回调，所以挂载当下即对已有插件标签建立局部通知订阅。
	bindInlineSubs()
	ui.Watch(pluginWatchSigMemo.Get, func(_, _ uint64) { bindInlineSubs() })
	ui.OnCleanup(clearInlineSubs)

	type revealTrigger struct {
		panelVer, pluginVer, inlineVer uint64
		activeKey                      panelHeaderSlotKey
		animating                      bool
		locale                         string
	}
	slotsMemo := ui.NewMemoFunc(func() []panelHeaderSlot {
		_, _, _ = c.app.Signals.Watch(kit.DomainPanel), c.app.Signals.Watch(kit.DomainPlugins), inlineVer.Get()
		if out := c.buildHeaderSlotsSnapshot(locales.In(locales.ActiveLocale())); len(out) > 0 {
			return out
		}
		if g := c.activeClosingGhost(); g != nil {
			return g.slots
		}
		return nil
	}, func(x, y []panelHeaderSlot) bool { return slices.Equal(x, y) })
	activeKeyMemo := ui.NewMemo(func() panelHeaderSlotKey {
		_, _, _ = c.app.Signals.Watch(kit.DomainPanel), c.app.Signals.Watch(kit.DomainPlugins), inlineVer.Get()
		act, ok := c.ActiveTab()
		if !ok {
			if g := c.activeClosingGhost(); g != nil {
				return g.activeKey
			}
			return panelHeaderSlotKey{}
		}
		if !isBuiltinPanelKind(state.PanelTabKind(act.Kind)) {
			if meta, ok := c.panelTabMeta(act, locales.In(locales.ActiveLocale())); ok && len(meta.InlineTabs) > 0 {
				for _, inline := range meta.InlineTabs {
					if inline.Active {
						return panelHeaderSlotKey{id: act.ID, kind: act.Kind, inlineID: inline.ID}
					}
				}
				return panelHeaderSlotKey{id: act.ID, kind: act.Kind, inlineID: meta.InlineTabs[0].ID}
			}
		}
		return panelHeaderSlotKey{id: act.ID, kind: act.Kind}
	})
	activeSel := ui.NewSelector[panelHeaderSlotKey](activeKeyMemo)
	multiTabMemo := ui.NewMemo(func() bool { return len(slotsMemo.Get()) > 1 })
	revealSeq := ui.NewSignal(uint64(0))
	initNeedReveal := false
	firstReveal := true
	ui.Watch(func() revealTrigger {
		return revealTrigger{
			panelVer:  c.app.Signals.Watch(kit.DomainPanel),
			pluginVer: c.app.Signals.Watch(kit.DomainPlugins),
			inlineVer: inlineVer.Get(),
			activeKey: activeKeyMemo.Get(),
			animating: animatingMemo.Get(),
			locale:    locales.ActiveLocale(),
		}
	}, func(cur, prev revealTrigger) {
		_, need := c.syncPanelHeaderRevealState(locales.In(cur.locale), cur.animating)
		if firstReveal {
			firstReveal = false
			initNeedReveal = need
			return
		}
		if need || (cur.activeKey != prev.activeKey && !cur.animating) {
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
					ui.For(slotsMemo.Get, func(ent panelHeaderSlot) panelHeaderSlotKey {
						return ent.key
					}, func(ent panelHeaderSlot) {
						slotKey := ent.key
						isCurrent := func() bool { return activeSel.Is(slotKey) }
						edgePos := func() (bool, bool) {
							ts := slotsMemo.Peek()
							return len(ts) > 0 && ts[0].key == slotKey, len(ts) > 0 && ts[len(ts)-1].key == slotKey
						}
						if slotKey.inlineID != "" {
							c.buildPanelInlineTabChip(ent.ref, slotKey.inlineID, inlineVer, isCurrent, initNeedReveal, revealSeq, multiTabMemo.Get, edgePos, scroll, scrollSt, wrapSize)
							return
						}
						c.buildPanelTabChip(ent.ref, isCurrent, initNeedReveal, revealSeq, multiTabMemo.Get, edgePos, scroll, scrollSt, wrapSize)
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
		_ = c.app.Signals.Watch(kit.DomainPanel)
		active, ok := c.ActiveTab()
		if !ok {
			if g := c.activeClosingGhost(); g != nil {
				return g.showPopout
			}
			return false
		}
		return active.Kind != string(state.PanelStart)
	})
	showFullScreen := ui.NewMemo(func() bool {
		_ = c.app.Signals.Watch(kit.DomainPanel)
		_ = c.app.Signals.Watch(kit.DomainLayout)
		return (compactFn == nil || !compactFn()) || c.header.Maximized
	})
	maximizedMemo := ui.NewMemo(func() bool {
		_ = c.app.Signals.Watch(kit.DomainPanel)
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

func (c *Controller) buildHeaderSlotsSnapshot(m locales.Messages) []panelHeaderSlot {
	layout := c.layouts[c.activeScope.SessionID]
	if layout == nil || len(layout.Tabs) == 0 {
		return nil
	}
	out := make([]panelHeaderSlot, 0, len(layout.Tabs))
	for _, ref := range layout.Tabs {
		if !ref.Valid() {
			continue
		}
		if !isBuiltinPanelKind(state.PanelTabKind(ref.Kind)) {
			if meta, ok := c.panelTabMeta(ref, m); ok && len(meta.InlineTabs) > 0 {
				for _, inline := range meta.InlineTabs {
					out = append(out, panelHeaderSlot{
						key: panelHeaderSlotKey{id: ref.ID, kind: ref.Kind, inlineID: inline.ID},
						ref: ref,
					})
				}
				continue
			}
		}
		out = append(out, panelHeaderSlot{
			key: panelHeaderSlotKey{id: ref.ID, kind: ref.Kind},
			ref: ref,
		})
	}
	return out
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
