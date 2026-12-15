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
func (a *view) buildPanelToggle(top, right float32) {
	openFn := func() bool {
		_ = a.signals.Watch(kit.DomainPanel)
		return a.panels.PanelOpen
	}
	labelFn := func() string {
		if openFn() {
			return locales.PanelToggleClose()
		}
		return locales.PanelToggleOpen()
	}
	kit.SplitPaneToggleButton("panel-toggle", labelFn, labelFn, openFn, true, func() {
		a.togglePanel()
	}).Style(s.Position(s.Absolute), s.Top(top), s.Right(right), s.ZIndex(30))
}

type panelTopRowMetrics struct {
	panelW, panelProgress, maxProgress, leftPad, rightPad float32
	fullInnerW, innerW, fullClipW, clipW, dividerAlpha    float32
	fullyMaximized, collapsed, compact, animating         bool
}

// buildPanelTopRowLive 响应式渲染 macOS 顶行里右侧面板上方的标签条与右端操作区：
// 拖拽调宽与滑行期间仅更新宽度/内边距/透明度和分隔线重绘，零重建保留横向滚动位置与动画连续性。
func (a *view) buildPanelTopRowLive(live PanelTopRowLiveLayout) {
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
		_ = a.signals.Watch(kit.DomainPanel)
		pw := readF(live.PanelW)
		pp := readF(live.PanelProgress)
		mp := readF(live.MaxProgress)
		lp := readF(live.LeftPad)
		rp := readF(live.RightPad)
		fullyMax := mp >= 1 && pp >= 1 && a.panels.PanelOpen && a.panels.PanelHeader.Maximized
		fullInnerW := kit.SplitShellWidth(max(float32(0), pw-1), 1)
		innerW := kit.SplitShellWidth(max(float32(0), pw-1), pp)
		collapsed := !fullyMax && innerW < 0.5 && !a.panels.PanelOpen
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
			panelW: pw, panelProgress: pp, maxProgress: mp, leftPad: lp, rightPad: rp,
			fullInnerW: fullInnerW, innerW: innerW,
			fullClipW: max(float32(0), 1+fullInnerW-rp), clipW: max(float32(0), 1+innerW-rp),
			dividerAlpha: divA, fullyMaximized: fullyMax, collapsed: collapsed,
			compact: readB(live.Compact), animating: pp < 1 || (mp > 0 && !fullyMax),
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
					_ = a.signals.Watch(kit.DomainPanel)
					return !a.panels.PanelOpen
				}).Children(func() {
					a.buildPanelHeaderControls(mode.compact, false, animatingFn)
				})
			})
		})
	})
}

// buildPanelHeaderControls 按旧版 Electron PanelArea.tsx 对齐顶栏分区：
// 左侧 [横滚标签条 + 加号按钮]，中间可拖窗口留白，右侧靠右固定 [弹出独立窗口, 全屏/退出全屏]。
func (a *view) buildPanelHeaderControls(compact, inCardHeader bool, maxMoving func() bool) {
	a.buildPanelHeaderControlsLive(func() bool { return compact }, inCardHeader, maxMoving)
}

func (a *view) buildPanelHeaderControlsLive(compactFn func() bool, inCardHeader bool, maxMoving func() bool) {
	pal := theme.Reader()
	reducedFn := theme.ReducedOf(pal)
	isReduced := func() bool { return reducedFn() || a.reduceMotion() }
	scrollSt := kit.EnsureScroll(&a.panels.PanelTabScroll)
	animatingMemo := ui.NewMemo(func() bool { return maxMoving != nil && maxMoving() })
	inlineVer := ui.NewSignal(uint64(0))

	pluginWatchSigMemo := ui.NewMemo(func() uint64 {
		_, _ = a.signals.Watch(kit.DomainPanel), a.signals.Watch(kit.DomainPlugins)
		h := uint64(14695981039346656037)
		for _, tab := range a.panels.PanelTabs {
			if tab != nil && !isBuiltinPanelKind(tab.Kind) {
				h = kit.FnvMixUint64(h, uint64(tab.Id))
				h = kit.FnvMixString(h, string(tab.Kind))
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
	c := currentUIContext()
	bindInlineSubs := func() {
		clearInlineSubs()
		if c == nil {
			return
		}
		m := locales.In(ui.Untrack(locales.ActiveLocale))
		for _, tab := range a.panels.PanelTabs {
			if tab == nil || isBuiltinPanelKind(tab.Kind) {
				continue
			}
			if meta, ok := a.panelTabMeta(tab, m); ok && meta.Watch != nil {
				off := meta.Watch(c, func() {
					inlineVer.Set(inlineVer.Peek() + 1)
				})
				if off != nil {
					inlineUnsubs = append(inlineUnsubs, off)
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
		_, _, _ = a.signals.Watch(kit.DomainPanel), a.signals.Watch(kit.DomainPlugins), inlineVer.Get()
		m := locales.In(locales.ActiveLocale())
		out := make([]panelHeaderSlot, 0, len(a.panels.PanelTabs))
		for _, tab := range a.panels.PanelTabs {
			if tab == nil {
				continue
			}
			if !isBuiltinPanelKind(tab.Kind) {
				if meta, ok := a.panelTabMeta(tab, m); ok && len(meta.InlineTabs) > 0 {
					for _, inline := range meta.InlineTabs {
						out = append(out, panelHeaderSlot{
							key: panelHeaderSlotKey{id: tab.Id, kind: tab.Kind, inlineID: inline.ID},
							tab: tab,
						})
					}
					continue
				}
			}
			out = append(out, panelHeaderSlot{
				key: panelHeaderSlotKey{id: tab.Id, kind: tab.Kind},
				tab: tab,
			})
		}
		return out
	}, func(x, y []panelHeaderSlot) bool { return slices.Equal(x, y) })
	activeKeyMemo := ui.NewMemo(func() panelHeaderSlotKey {
		_, _, _ = a.signals.Watch(kit.DomainPanel), a.signals.Watch(kit.DomainPlugins), inlineVer.Get()
		act := a.activePanelTab()
		if act == nil {
			return panelHeaderSlotKey{}
		}
		if !isBuiltinPanelKind(act.Kind) {
			if meta, ok := a.panelTabMeta(act, locales.In(locales.ActiveLocale())); ok && len(meta.InlineTabs) > 0 {
				for _, inline := range meta.InlineTabs {
					if inline.Active {
						return panelHeaderSlotKey{id: act.Id, kind: act.Kind, inlineID: inline.ID}
					}
				}
				return panelHeaderSlotKey{id: act.Id, kind: act.Kind, inlineID: meta.InlineTabs[0].ID}
			}
		}
		return panelHeaderSlotKey{id: act.Id, kind: act.Kind}
	})
	activeSel := ui.NewSelector[panelHeaderSlotKey](activeKeyMemo)
	multiTabMemo := ui.NewMemo(func() bool { return len(slotsMemo.Get()) > 1 })
	revealSeq := ui.NewSignal(uint64(0))
	initNeedReveal := false
	firstReveal := true
	ui.Watch(func() revealTrigger {
		return revealTrigger{
			panelVer:  a.signals.Watch(kit.DomainPanel),
			pluginVer: a.signals.Watch(kit.DomainPlugins),
			inlineVer: inlineVer.Get(),
			activeKey: activeKeyMemo.Get(),
			animating: animatingMemo.Get(),
			locale:    locales.ActiveLocale(),
		}
	}, func(cur, prev revealTrigger) {
		_, need := a.syncPanelHeaderRevealState(locales.In(cur.locale), cur.animating)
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
					return a.handlePanelTabScrollInput(ev, ui.Untrack(isReduced))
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
							a.buildPanelInlineTabChip(ent.tab, slotKey.inlineID, inlineVer, isCurrent, initNeedReveal, revealSeq, multiTabMemo.Get, edgePos, scroll, scrollSt, wrapSize)
							return
						}
						a.buildPanelTabChip(ent.tab, isCurrent, initNeedReveal, revealSeq, multiTabMemo.Get, edgePos, scroll, scrollSt, wrapSize)
					})
				})
			})
			a.attachPanelTabEdgeFades(scroll, scrollSt, wrapSize)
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
			Ref:              &a.panels.PanelAddBtnHandle,
			OnClick:          func() { a.openNewStartTab() },
		}).Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) }))
	})

	ui.Spacer().Style(s.MinWidth(4), s.Height(s.Fill)).DragWindow()

	showPopout := ui.NewMemo(func() bool {
		_ = a.signals.Watch(kit.DomainPanel)
		active := a.activePanelTab()
		return active != nil && active.Kind != state.PanelStart
	})
	showFullScreen := ui.NewMemo(func() bool {
		_ = a.signals.Watch(kit.DomainPanel)
		_ = a.signals.Watch(kit.DomainLayout)
		return (compactFn == nil || !compactFn()) || a.panels.PanelHeader.Maximized
	})
	maximizedMemo := ui.NewMemo(func() bool {
		_ = a.signals.Watch(kit.DomainPanel)
		return a.panels.PanelHeader.Maximized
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
						if active := a.activePanelTab(); active != nil && a.host.PopoutPanelTab != nil {
							a.host.PopoutPanelTab(active.Id)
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
					Key: "panel-maximize-tab", Label: fullLabelFn, Tooltip: fullLabelFn,
					TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneGhost, Radius: primitive.RadiusSM,
					Width: 20, Height: 20, Justify: s.Center,
					OnHover: hoverSig.Set, OnClick: func() { a.togglePanelMaximized() },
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

func (a *view) syncPanelHeaderRevealState(m locales.Messages, animating bool) (activeID int, needReveal bool) {
	active := a.activePanelTab()
	activeLabel := ""
	if active != nil {
		activeID = active.Id
		activeLabel = a.panelTabLabelFor(active, m)
	}
	changed := a.panels.PanelHeader.RevealActiveTab ||
		activeID != a.panels.PanelHeader.LastActiveTabID ||
		len(a.panels.PanelTabs) != a.panels.PanelHeader.LastTabCount ||
		activeLabel != a.panels.PanelHeader.LastActiveLabel ||
		(a.panels.PanelOpen && !a.panels.PanelHeader.LastPanelOpen) ||
		a.panels.PanelHeader.Maximized != a.panels.PanelHeader.LastMaximized ||
		(a.panels.PanelHeader.LastMaxMoving && !animating)
	if a.panels.PanelOpen {
		if animating {
			if changed {
				a.panels.PanelHeader.RevealActiveTab = true
			}
			a.panels.PanelHeader.LastMaxMoving = true
			return activeID, false
		}
		a.panels.PanelHeader.RevealActiveTab = false
		a.panels.PanelHeader.LastActiveTabID = activeID
		a.panels.PanelHeader.LastTabCount = len(a.panels.PanelTabs)
		a.panels.PanelHeader.LastActiveLabel = activeLabel
		a.panels.PanelHeader.LastPanelOpen = true
		a.panels.PanelHeader.LastMaximized = a.panels.PanelHeader.Maximized
		a.panels.PanelHeader.LastMaxMoving = false
		return activeID, changed
	}
	a.panels.PanelHeader.LastPanelOpen = false
	a.panels.PanelHeader.LastMaxMoving = false
	return activeID, false
}
