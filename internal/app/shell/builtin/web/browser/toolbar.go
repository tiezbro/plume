// toolbar.go 实现内置浏览器常驻顶部工具栏：前进/后退/刷新、地址与书签搜索联想框、收藏星标、
// 视口预设与缩放菜单、DevTools、检查元素按钮与系统浏览器打开按钮（零整页重建、Tooltip 身份稳定）。
package browser

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (p *Plugin) buildToolbar(
	r ui.Reader[theme.Palette], c *ui.Context,
	sessionID, cwd string, stateMemo *ui.Memo[*browserPanelSnap],
) {
	initSnap := stateMemo.Peek()
	draftSig := p.addrDraftSig(sessionID, initSnap.curURL)
	autoFocus := p.addrFocused[sessionID] && initSnap.activeTab != nil
	if autoFocus {
		p.addrFocused[sessionID] = false
	}
	addrEl := p.addrEls[sessionID]
	if addrEl == nil {
		addrEl = new(ui.Element)
		p.addrEls[sessionID] = addrEl
	}
	ui.Watch(p.focusRev.Get, func(_, _ uint64) {
		if !p.addrFocused[sessionID] || stateMemo.Peek().activeTab == nil {
			return
		}
		p.addrFocused[sessionID] = false
		c.Post(func() {
			if addrEl.Valid() {
				addrEl.Focus()
			}
		})
	})

	loadingMemo := ui.NewMemo(func() bool { return stateMemo.Get().loading })
	lockedMemo := ui.NewMemo(func() bool { return stateMemo.Get().agentLock.Locked })
	noTabFn := func() bool { return stateMemo.Get().activeTab == nil }
	noURLFn := func() bool { return stateMemo.Get().curURL == "" }
	navDisabledFn := func() bool { return noTabFn() || lockedMemo.Get() }
	urlActionDisabledFn := func() bool { return noURLFn() || lockedMemo.Get() }
	bookmarkedMemo := ui.NewMemo(func() bool {
		_ = p.bookmarkRev.Get()
		u := stateMemo.Get().curURL
		return u != "" && p.settings.HasBookmark(u)
	})
	vpOpenMemo := ui.NewMemo(func() bool {
		_ = p.overlayRev.Get()
		return p.viewportMenuOpen && stateMemo.Get().activeTab != nil && !lockedMemo.Get()
	})
	inspectActiveMemo := ui.NewMemo(func() bool {
		_ = p.inspectRev.Get()
		return p.inspectActive && !lockedMemo.Get()
	})
	// 进入 Agent 独占锁定态时，自动把地址栏同步为当前操作页地址并收起冲突的视口/元素检查浮层。
	firstLockSync := true
	ui.Watch(func() string {
		st := stateMemo.Get()
		if !st.agentLock.Locked {
			return ""
		}
		return st.curURL
	}, func(cur, _ string) {
		if firstLockSync {
			firstLockSync = false
			return
		}
		if cur != "" {
			p.setAddrDraft(sessionID, cur)
		}
		if p.viewportMenuOpen {
			p.viewportMenuOpen = false
			p.bumpOverlay()
		}
		if p.inspectActive {
			p.inspectActive = false
			p.stopInspectPoller()
			p.bumpInspect()
		}
	})

	ui.Row().Key("browser-toolbar-"+sessionID).Style(
		s.Width(s.Fill), s.Height(40), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.BorderColor(cur.LineSoft), s.Background(cur.Shell)) }),
	).Children(func() {
		action.IconButton(action.IconSpec{
			Key:        "browser-back-" + sessionID,
			Icon:       icons.ArrowLeft,
			Label:      locFn(locales.Messages.BrowserBack),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserBack()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canBack || lockedMemo.Get() },
			OnClick: func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				p.runToolbarNavAction(stateMemo.Peek().handle, "back")
				p.bumpPanel()
			},
		})
		action.IconButton(action.IconSpec{
			Key:        "browser-fwd-" + sessionID,
			Icon:       icons.ArrowRight,
			Label:      locFn(locales.Messages.BrowserForward),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserForward()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Disabled:   func() bool { return !stateMemo.Get().canFwd || lockedMemo.Get() },
			OnClick: func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				p.runToolbarNavAction(stateMemo.Peek().handle, "forward")
				p.bumpPanel()
			},
		})
		buildReactiveToggleIconBtn(
			r, "browser-reload-"+sessionID, func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserReload()) },
			loadingMemo.Get, func() bool { return false }, navDisabledFn, icons.RefreshCw, icons.Close,
			func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				p.runToolbarNavAction(stateMemo.Peek().handle, "reload")
				p.bumpPanel()
			},
		)

		// 地址与书签搜索输入框（Agent 锁定时置灰禁用，防止人工改址打断自动化）。
		ui.Row().Key("browser-addr-wrap-"+sessionID).Style(s.Grow(1), s.MinWidth(120), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(lockedMemo.Get, func(locked bool) {
				_, _ = form.TextField(form.TextFieldSpec{
					BoxKey:      "browser-addr-box-" + sessionID,
					InputKey:    "browser-addr-in-" + sessionID,
					Value:       draftSig,
					Label:       locales.BrowserAddressPlaceholder,
					Placeholder: locales.BrowserAddressPlaceholder,
					PrefixIcon:  icons.Globe,
					Height:      theme.HeightSM,
					FontSize:    theme.FontCaption,
					CardBg:      true,
					Disabled:    locked,
					AutoFocus:   autoFocus && !locked,
					Ref:         addrEl,
					OnChange: func(v string) {
						if !stateMemo.Peek().agentLock.Locked {
							p.addrDrafts[sessionID] = v
						}
					},
					OnTextKey: func(k ui.TextKey) bool {
						if stateMemo.Peek().agentLock.Locked {
							return true
						}
						if k.Key == ui.KeyEnter {
							p.navigateFromOmnibox(locNow(), sessionID, cwd, draftSig.Peek(), p.consumePendingNewTab(sessionID))
							return true
						}
						return false
					},
				})
			})
		})

		// 收藏书签星标按钮（常驻 ButtonBase 保持稳定 nodeID 与 Tooltip）。
		starTip := func() string {
			if lockedMemo.Get() {
				return locales.BrowserAgentLockTooltip()
			}
			if bookmarkedMemo.Get() {
				return locales.BrowserBookmarkRemove()
			}
			return locales.BrowserBookmarkAdd()
		}
		buildReactiveToggleIconBtn(
			r, "browser-star-"+sessionID, starTip, bookmarkedMemo.Get, bookmarkedMemo.Get, urlActionDisabledFn,
			icons.Star, icons.StarFilled,
			func() {
				st := stateMemo.Peek()
				if st.curURL == "" || st.agentLock.Locked {
					return
				}
				if p.settings.HasBookmark(st.curURL) {
					_, _ = p.settings.RemoveBookmark(st.curURL)
				} else {
					_, _ = p.settings.AddBookmark(st.curTitle, st.curURL)
				}
				p.bumpBookmark()
			},
		)

		action.IconButton(action.IconSpec{
			Key:        "browser-vp-btn-" + sessionID,
			Icon:       icons.Monitor,
			Label:      locFn(locales.Messages.BrowserViewportLabel),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserViewportLabel()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Ref:        &p.viewportAnchor,
			Active:     vpOpenMemo.Get,
			Disabled:   navDisabledFn,
			OnClick: func() {
				st := stateMemo.Peek()
				if st.agentLock.Locked {
					return
				}
				p.viewportMenuOpen = !p.viewportMenuOpen
				if p.viewportMenuOpen {
					p.syncCustomViewportDraft(st.curVP)
				}
				p.bumpOverlay()
			},
		})
		action.IconButton(action.IconSpec{
			Key:        "browser-inspect-btn-" + sessionID,
			Icon:       icons.Telescope,
			Label:      locFn(locales.Messages.BrowserInspect),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserInspect()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Active:     inspectActiveMemo.Get,
			Disabled:   navDisabledFn,
			OnClick: func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				p.toggleInspectMode(sessionID, stateMemo.Peek().handle)
			},
		})
		action.IconButton(action.IconSpec{
			Key:        "browser-devtools-" + sessionID,
			Icon:       icons.Code2,
			Label:      locFn(locales.Messages.BrowserDevTools),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserDevTools()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Disabled:   navDisabledFn,
			OnClick: func() {
				if stateMemo.Peek().agentLock.Locked {
					return
				}
				if mp, ok := stateMemo.Peek().handle.(*mygoPage); ok {
					mp.ToggleDevTools()
				}
			},
		})
		action.IconButton(action.IconSpec{
			Key:        "browser-ext-open-" + sessionID,
			Icon:       icons.ExternalLink,
			Label:      locFn(locales.Messages.BrowserOpenExternal),
			Tooltip:    func() string { return lockAwareTip(lockedMemo.Get(), locales.BrowserOpenExternal()) },
			Size:       theme.HeightSM,
			IconSize:   13.5,
			ShrinkZero: true,
			Disabled:   urlActionDisabledFn,
			OnClick: func() {
				st := stateMemo.Peek()
				if st.agentLock.Locked || st.curURL == "" {
					return
				}
				if _, isLocal, vErr := domain.ValidateOpenURLScheme(st.curURL); vErr != nil || isLocal {
					p.notifyToast(locNow().BrowserSchemeBlocked(), true)
					return
				}
				if err := mygo.Shell.OpenExternal(st.curURL); err != nil {
					p.notifyToast(err.Error(), true)
				}
			},
		})
	})

	ui.Show(vpOpenMemo.Get, func() { p.buildViewportPopover(r, sessionID, stateMemo) })

	// 地址栏输入与当前 URL 不同且命中书签时，展示轻量书签联想快捷行（锁定期间隐藏）。
	type suggestKey struct {
		hasTab, locked bool
		draft, curURL  string
		bmRev          uint64
	}
	ui.DynamicOn(func() suggestKey {
		st := stateMemo.Get()
		return suggestKey{st.activeTab != nil, st.agentLock.Locked, draftSig.Get(), st.curURL, p.bookmarkRev.Get()}
	}, func(sk suggestKey) {
		if !sk.hasTab || sk.locked || sk.draft == "" || sk.draft == sk.curURL {
			return
		}
		hits := p.settings.MatchBookmarks(sk.draft, 5)
		if len(hits) == 0 {
			return
		}
		ui.Row().Key("browser-addr-suggest-"+sessionID).Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space8), s.Gap(theme.Space6),
			s.Align(s.Center), s.Wrap(true), s.BorderWidth(0, 0, 1, 0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft)) }),
		).Children(func() {
			for _, bm := range hits {
				b := bm
				action.Button(action.ButtonSpec{
					Key:     "browser-sug-" + b.ID,
					Label:   func() string { return b.Title },
					Icon:    icons.StarFilled,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { p.navigateFromOmnibox(locNow(), sessionID, cwd, b.URL, p.consumePendingNewTab(sessionID)) },
				})
			}
		})
	})
}

func lockAwareTip(locked bool, normal string) string {
	if locked {
		return locales.BrowserAgentLockTooltip()
	}
	return normal
}

// buildReactiveToggleIconBtn 保持外层 ButtonBase 常驻（稳定 nodeID 与 Tooltip），仅按状态切换内部图标与样式。
func buildReactiveToggleIconBtn(
	r ui.Reader[theme.Palette], key string, tipFn func() string,
	onFn, activeFn, disabledFn func() bool, offIcon, onIcon *ui.SVG, onClick func(),
) ui.Element {
	controlCursor := theme.ControlCursor()

	reducedFn := theme.ReducedOf(r)
	btn := ui.ButtonBase().Key(key).Group().Style(
		s.Width(theme.HeightSM), s.Height(theme.HeightSM), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			cur, dis, act := r.Get(), disabledFn(), activeFn()
			if dis {
				return s.Of(s.Radius(cur.RBtn), s.Background(s.Transparent), s.TextColor(cur.InkFaint), s.Cursor(s.CursorDefault), theme.HoverAttr(cur.Animating))
			}
			bg, fg := s.Transparent, cur.Icon
			if act {
				bg, fg = cur.CardHover, cur.Ink
			}
			parts := []s.Attr{s.Radius(cur.RBtn), s.Background(bg), s.TextColor(fg), s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink))}
			if !reducedFn() {
				parts = append(parts,
					s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink), s.Scale(theme.PressScaleDown)),
					theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
				)
			} else {
				parts = append(parts, s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
			}
			return s.Of(parts...)
		}),
	).Label(tipFn).Disabled(disabledFn).DimDisabled(false)
	theme.AttachTooltip(btn, tipFn, theme.TooltipTop)
	btn.Children(func() {
		ui.DynamicOn(onFn, func(on bool) {
			ic := offIcon
			if on {
				ic = onIcon
			}
			ui.Icon(ic).Style(s.Width(13.5), s.Height(13.5), s.NoShrink(true))
		})
	})
	btn.OnClick(func() {
		if !ui.Untrack(disabledFn) {
			onClick()
		}
	})
	return btn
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
	sessionID string, stateMemo *ui.Memo[*browserPanelSnap],
) {
	p.ensureSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	overlay.Popover(overlay.PopoverSpec{
		Key:          "browser-vp-popover",
		Anchor:       p.viewportAnchor,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignEnd,
		Width:        244,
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
				label  string
			}{
				{domain.ViewportResponsive, curM.BrowserViewportResponsive()},
				{domain.ViewportDesktop, curM.BrowserViewportDesktop()},
				{domain.ViewportTablet, curM.BrowserViewportTablet()},
				{domain.ViewportMobile, curM.BrowserViewportMobile()},
			}
			for _, item := range presets {
				pr := item.preset
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "browser-vp-" + string(pr),
					Title:    item.label,
					Selected: func() bool { return stateMemo.Get().curVP.Preset == pr },
					OnClick: func() {
						if st := stateMemo.Peek(); st.activeTab != nil {
							p.applyViewportFromUI(sessionID, st.activeTab.ID, domain.ViewportSpec{Preset: pr, Zoom: st.curVP.Zoom})
						}
						p.viewportMenuOpen = false
						p.bumpOverlay()
						p.bumpPanel()
					},
				})
			}
			overlay.MenuSeparator()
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
				p.applyViewportFromUI(sessionID, st.activeTab.ID, norm)
				p.viewportMenuOpen = false
				p.bumpOverlay()
				p.bumpPanel()
			}
			ui.Column().Key("browser-vp-custom-box").Style(s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(locFn(locales.Messages.BrowserViewportCustom)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1))
					ui.Text(func() string {
						vp := stateMemo.Get().curVP
						if vp.Preset == domain.ViewportCustom && vp.Width > 0 && vp.Height > 0 {
							return fmt.Sprintf("%d×%d", vp.Width, vp.Height)
						}
						return ""
					}).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					ui.Box().Style(s.Width(68)).Children(func() {
						_, _ = form.TextField(form.TextFieldSpec{
							BoxKey:      "browser-vp-w-box",
							InputKey:    "browser-vp-w-in",
							Value:       p.vpCustomWSig,
							Label:       func() string { return "W" },
							Placeholder: func() string { return "1280" },
							Height:      theme.HeightXS,
							FontSize:    theme.FontCaption,
							CardBg:      true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
					})
					ui.Text("×").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Box().Style(s.Width(68)).Children(func() {
						_, _ = form.TextField(form.TextFieldSpec{
							BoxKey:      "browser-vp-h-box",
							InputKey:    "browser-vp-h-in",
							Value:       p.vpCustomHSig,
							Label:       func() string { return "H" },
							Placeholder: func() string { return "800" },
							Height:      theme.HeightXS,
							FontSize:    theme.FontCaption,
							CardBg:      true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
					})
					action.Button(action.ButtonSpec{
						Key:     "browser-vp-apply",
						Label:   locFn(locales.Messages.BrowserViewportApply),
						Tone:    action.ToneOutline,
						Size:    action.SizeXS,
						OnClick: applyCustom,
					})
				})
			})
			overlay.MenuSeparator()
			ui.Row().Key("browser-zoom-row").Style(s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Text(locFn(locales.Messages.BrowserZoomLabel)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1))
				updateZoom := func(delta float64) {
					if st := stateMemo.Peek(); st.activeTab != nil {
						p.applyViewportFromUI(sessionID, st.activeTab.ID, domain.ViewportSpec{
							Preset: st.curVP.Preset, Width: st.curVP.Width, Height: st.curVP.Height, Zoom: st.curVP.Zoom + delta,
						})
						p.bumpPanel()
					}
				}
				action.IconButton(action.IconSpec{
					Key:      "browser-zoom-out",
					Icon:     icons.Minus,
					Label:    func() string { return "-" },
					Size:     theme.HeightXS,
					IconSize: 12,
					OnClick:  func() { updateZoom(-0.1) },
				})
				ui.Text(func() string { return fmt.Sprintf("%.0f%%", stateMemo.Get().curVP.Zoom*100) }).Style(s.FontSize(theme.FontCaption), s.TextColor(ink))
				action.IconButton(action.IconSpec{
					Key:      "browser-zoom-in",
					Icon:     icons.Plus,
					Label:    func() string { return "+" },
					Size:     theme.HeightXS,
					IconSize: 12,
					OnClick:  func() { updateZoom(0.1) },
				})
			})
		},
	})
}

func (p *Plugin) consumePendingNewTab(sessionID string) bool {
	openNew := p.pendingNewTab[sessionID]
	delete(p.pendingNewTab, sessionID)
	return openNew
}

func (p *Plugin) runToolbarNavAction(handle domain.PageHandle, actionName string) {
	if handle == nil {
		return
	}
	if mp, ok := handle.(*mygoPage); ok {
		switch actionName {
		case "back":
			mp.GoBackNonBlocking()
		case "forward":
			mp.GoForwardNonBlocking()
		case "reload":
			mp.ReloadNonBlocking()
		}
		return
	}
	p.runAsyncIfEnabled(func(runCtx context.Context) {
		ctx, cancel := context.WithTimeout(runCtx, browserAsyncOpTimeout)
		defer cancel()
		_, _ = handle.Act(ctx, domain.ActRequest{Action: actionName})
	})
}

func (p *Plugin) applyViewportFromUI(sessionID, tabID string, vp domain.ViewportSpec) {
	info, h, ok := p.mgr.UpdateViewportNonBlocking(sessionID, tabID, vp)
	if !ok || h == nil {
		return
	}
	norm := info.Viewport
	p.runAsyncIfEnabled(func(runCtx context.Context) {
		ctx, cancel := context.WithTimeout(runCtx, browserAsyncOpTimeout)
		defer cancel()
		_ = h.SetViewport(ctx, norm)
	})
}

func (p *Plugin) navigateFromOmnibox(m locales.Messages, sessionID, cwd, raw string, newTab bool) {
	dataDir := ""
	if p.app != nil {
		dataDir = p.app.DataDir
	}
	target, err := domain.ResolveOmniboxInput(raw, p.settings.Get(), domain.PolicyOptions{CWD: cwd, DataDir: dataDir})
	if err != nil {
		var sb *domain.SchemeBlockedError
		if errors.As(err, &sb) {
			p.notifyToast(m.BrowserSchemeBlocked(), true)
			return
		}
		p.notifyToast(err.Error(), true)
		return
	}
	if _, err := p.openTargetFromUI(sessionID, target, newTab, false); err != nil {
		p.notifyToast(err.Error(), true)
	}
}

func (p *Plugin) toggleInspectMode(sessionID string, handle domain.PageHandle) {
	next := !p.inspectActive
	p.inspectActive, p.inspectSession = next, sessionID
	if !next {
		p.inspectCard = nil
		p.stopInspectPoller()
	}
	if mp, ok := handle.(*mygoPage); ok {
		mp.SetInspectMode(next)
		if next {
			p.startInspectPoller(sessionID, mp)
		}
	}
	p.bumpInspect()
}
