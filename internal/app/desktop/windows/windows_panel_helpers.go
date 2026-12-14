// windows_panel_helpers.go 承载独立面板弹出窗的预览资源重置、浮层/对话框挂载、插件快捷键派发、Toast 排空与焦点同步辅助。
package windows

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// resetPreviewPopoutState 在预览标签跨窗口弹出或收回时释放 PDF/Doc WebView 句柄并重置失败标志与瞬态交互状态。
func resetPreviewPopoutState(st *state.PreviewPanelState) {
	if st == nil {
		return
	}
	st.TreePopoverOpen = false
	if st.TreeState != nil {
		st.TreeState.TreeGen++
		st.TreeState.StopSearch()
	}
	st.ImgView.Dragging, st.ImgView.Gliding = false, false
	st.ImgView.LastViewW, st.ImgView.LastViewH = 0, 0
	if st.PdfWebView != nil && !st.PdfWebView.IsDestroyed() {
		st.PdfWebView.Destroy()
	}
	st.PdfWebView = nil
	st.PdfWebViewFailed = false
	if st.DocWebView != nil && !st.DocWebView.IsDestroyed() {
		st.DocWebView.Destroy()
	}
	st.DocWebView = nil
	st.DocWebViewFailed = false
	st.NewWebView = nil
}

// dispatchPanelWindowShortcuts 在独立面板弹出窗内挂载已启用插件的全局快捷键（如弹出浏览器窗 ⌘T 新建标签页）。
func (a *view) dispatchPanelWindowShortcuts(pw *state.PanelPopoutWindow) {
	if a == nil || !a.ready || pw == nil || a.host.HandlePluginGlobalShortcut == nil {
		return
	}
	sid := pw.OwnerSessionID
	if sid == "" {
		sid = a.activeSessionID()
	}
	a.host.HandlePluginGlobalShortcut(sid)
}

// popoutHeaderButton 渲染独立弹出窗顶栏单态纯图标按钮（文案、Tooltip 与色板全响应式零重建）。
func (a *view) popoutHeaderButton(key string, tipFn func() string, icon *ui.SVG, palReader ui.Reader[theme.Palette], onClick func()) {
	action.IconButton(action.IconSpec{
		Key:      key,
		Icon:     icon,
		Label:    tipFn,
		Tooltip:  tipFn,
		Size:     26,
		IconSize: 13.5,
		Tone:     action.IconToneActiveAccent,
		OnClick:  onClick,
	})
}

// popoutPinButton 渲染独立弹出窗置顶切换按钮：保持单一稳定节点与 Tooltip nodeID 不重建，内部用 ui.Show 切换 Pin/PinOff 图标。
func (a *view) popoutPinButton(key string, pinnedSig *ui.Signal[bool], palReader ui.Reader[theme.Palette], onClick func()) {
	tipFn := func() string {
		if pinnedSig.Get() {
			return locales.WindowUnpin()
		}
		return locales.WindowPin()
	}
	reducedFn := theme.ReducedOf(palReader)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              key,
		Label:            tipFn,
		Tooltip:          tipFn,
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusSM,
		Width:            26,
		Height:           26,
		Justify:          s.Center,
		Active:           pinnedSig.Get,
		ExtraStyle: []s.Attr{
			theme.StyleOf(palReader, func(cur theme.Palette) s.Attr {
				pinned := pinnedSig.Get()
				bg, hoverBg, pressBg := s.Transparent, cur.CardHover, cur.Elevated
				fg, hoverFg, pressFg := cur.Icon, cur.Ink, cur.Ink
				if pinned {
					bg, hoverBg, pressBg = cur.AccentDim, cur.AccentDim, cur.AccentDim
					fg, hoverFg, pressFg = cur.Accent, cur.Accent, cur.Accent
				}
				attrs := []s.Attr{
					s.Background(bg), s.TextColor(fg),
					s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
				}
				if !reducedFn() {
					attrs = append(attrs,
						s.Pressed(s.Background(pressBg), s.TextColor(pressFg), s.Scale(theme.PressScaleDown)),
						theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
					)
				} else {
					attrs = append(attrs,
						s.Pressed(s.Background(pressBg), s.TextColor(pressFg)),
						theme.HoverAttr(cur.Animating),
					)
				}
				return s.Of(attrs...)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Show(pinnedSig.Get, func() {
				kit.AnimatedIconGroup(key+"-unpin", icons.PinOff, 13.5, s.Color{})
			}, func() {
				kit.AnimatedIconGroup(key+"-pin", icons.Pin, 13.5, s.Color{})
			})
		},
	})
}

// buildPanelWindowExtras 为独立面板弹出窗挂载插件面板关闭确认浮层。
func (a *view) buildPanelWindowExtras(pw *state.PanelPopoutWindow, m locales.Messages) {
	if a == nil || !a.ready || pw == nil || a.host.BuildPluginPanelOverlays == nil {
		return
	}
	a.host.BuildPluginPanelOverlays(m)
}

// watchPopoutPendingToasts 在独立弹出窗根作用域挂载待展示 Toast 消费者，确认目标窗仍挂载存活后按原路由消费一次。
func (a *view) watchPopoutPendingToasts(c *ui.Context, ownerKey any, pending *[]ui.Toast, allow func() bool) {
	a.mountPendingToastConsumer(c, ownerKey, pending, allow)
}

// attachPopoutFocusRefresh 监听独立会话弹出窗获焦/失焦事件，同步原子聚焦态并清理对应窗口 ShiftHeld。
func attachPopoutFocusRefresh(a *state.App, sw *state.SessionPopoutWindow, win state.PopoutWindow) {
	if a == nil || sw == nil || win == nil {
		return
	}
	if win.IsFocused() {
		a.SetPopoutWindowFocused(sw, true)
	}
	rt := a.RT
	winID := state.SessionWindowID(sw.SessionID)
	if bw, ok := win.(interface{ OnBlur(func()) func() }); ok {
		bw.OnBlur(func() {
			a.SetPopoutWindowFocused(sw, false)
			rt.PostUI(func() {
				if ws := a.Window(winID); ws != nil {
					ws.ShiftHeld = false
				}
			})
		})
	}
	if fw, ok := win.(interface{ OnFocus(func()) func() }); ok {
		fw.OnFocus(func() {
			a.SetPopoutWindowFocused(sw, true)
			rt.Dispatch(func() {})
		})
	}
}

// attachPanelPopoutFocus 监听独立面板弹出窗获焦/失焦事件，同步原子聚焦态、触发预览热刷新并清理对应窗口 ShiftHeld。
func (a *view) attachPanelPopoutFocus(pw *state.PanelPopoutWindow, win state.PopoutWindow) {
	if a == nil || !a.ready || pw == nil || win == nil {
		return
	}
	if win.IsFocused() {
		a.setPopoutWindowFocused(pw, true)
	}
	rt := a.rt
	host := a.host.orEmpty()
	winID := state.PanelWindowID(pw.Id)
	if fw, ok := win.(interface{ OnFocus(func()) func() }); ok {
		fw.OnFocus(func() {
			a.setPopoutWindowFocused(pw, true)
			rt.PostUI(func() {
				if !pw.Closing && !pw.Docking && pw.Tab != nil && pw.Tab.Kind == state.PanelPreview && pw.Tab.Preview != nil && host.Panels != nil {
					host.Panels.RefreshPreviewIfChanged(pw.Tab.Preview)
				}
			})
		})
	}
	if bw, ok := win.(interface{ OnBlur(func()) func() }); ok {
		bw.OnBlur(func() {
			a.setPopoutWindowFocused(pw, false)
			rt.PostUI(func() {
				if ws := a.windowByID(winID); ws != nil {
					ws.ShiftHeld = false
				}
			})
		})
	}
}

// isSingletonPanelKindFor 判断面板类型是否为单实例（含内建单实例面板与插件 Multiple==false 非多实例面板）。
func (a *view) isSingletonPanelKindFor(kind state.PanelTabKind) bool {
	if isSingletonPanelKind(kind) {
		return true
	}
	if a == nil || !a.ready || a.host.PluginPanelSpecs == nil || kind == "" {
		return false
	}
	if a.host.HasPluginPanelKind != nil && !a.host.HasPluginPanelKind(string(kind)) {
		return false
	}
	for _, spec := range a.host.PluginPanelSpecs(locales.In("")) {
		if state.PanelTabKind(spec.Kind) == kind {
			return !spec.Multiple
		}
	}
	return false
}

// dedupeSingletonPanelTabs 在弹出面板停靠回主窗或草稿槽前，清理同 Kind 的旧重复单实例标签。
func (a *view) dedupeSingletonPanelTabs(tabs []*state.PanelTab, incoming *state.PanelTab) []*state.PanelTab {
	if incoming == nil || !a.isSingletonPanelKindFor(incoming.Kind) {
		return tabs
	}
	host := a.host.orEmpty()
	kept := tabs[:0]
	for _, existing := range tabs {
		if existing != nil && existing.Kind == incoming.Kind && existing.Id != incoming.Id {
			if host.CleanupPanelTab != nil {
				host.CleanupPanelTab(existing)
			}
			continue
		}
		kept = append(kept, existing)
	}
	return kept
}
