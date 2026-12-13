// chat_tools_permission.go 渲染工具权限模式切换触发器、下拉菜单与完全访问确认弹窗。
package tools

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	uiaction "plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func PermissionModeLabelFor(m locales.Messages, mode agent.PermissionMode) string {
	switch agent.NormalizePermissionMode(mode) {
	case agent.PermissionAsk:
		return m.SettingsPermissionAsk()
	case agent.PermissionFull:
		return m.SettingsPermissionFull()
	}
	return m.SettingsPermissionAuto()
}
func permissionModeDescFor(m locales.Messages, mode agent.PermissionMode) string {
	switch agent.NormalizePermissionMode(mode) {
	case agent.PermissionAsk:
		return m.PermAskDetail()
	case agent.PermissionFull:
		return m.PermFullDetail()
	}
	return m.PermAutoDetail()
}
func permissionMenuIcon(mode agent.PermissionMode) *ui.SVG {
	switch agent.NormalizePermissionMode(mode) {
	case agent.PermissionAsk:
		return icons.Hand
	case agent.PermissionFull:
		return icons.CircleAlert
	}
	return icons.SquareTerminal
}

// buildPermissionTriggerFor 为指定 ChatPane 渲染按会话工作区生效的权限切换触发器（对齐 PermissionChip）。
// 仅在图标形态真正变化时切换图标，悬停/配色完全响应式绑定，避免 ui.Dynamic 打断 AnimatedIcon 微动效。
func (a *view) buildPermissionTriggerFor(iconOnly bool, cp *state.ChatPane) {
	c, pal, hoveredSig := ui.Current(), theme.Reader(), ui.NewSignal(false)
	readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
	type permSnap struct {
		eff                 agent.PermissionMode
		tightened, menuOpen bool
	}
	snapMemo := ui.NewMemo(func() permSnap {
		_, _, _ = a.Signals.Watch(kit.DomainOverlays), a.Signals.Watch(kit.DomainSettings), a.Signals.Watch(kit.DomainChat)
		eff, tightened, _ := a.effectivePermissionForCWD(a.SessionCWD(paneSessionID(a.App, cp)))
		menuOpen := a.Overlays.Popovers.PermOpen && (a.Overlays.Popovers.AnchorPaneID == "" || cp == nil || a.Overlays.Popovers.AnchorPaneID == cp.ID)
		return permSnap{eff, tightened, menuOpen}
	})
	activeHover := ui.NewMemo(func() bool { return snapMemo.Get().menuOpen || hoveredSig.Get() })
	iconKindMemo := ui.NewMemo(func() *ui.SVG {
		if sn := snapMemo.Get(); sn.tightened {
			return icons.FolderLock
		} else if sn.eff == agent.PermissionFull {
			return icons.ShieldAlert
		}
		return icons.Shield
	})
	attrs := []s.Attr{
		s.Height(28), s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		s.Dynamic(func() s.Attr {
			cur, sn, bg := pal.Get(), snapMemo.Get(), s.Transparent
			if sn.menuOpen || hoveredSig.Get() {
				if bg = cur.CardHover; sn.eff == agent.PermissionFull {
					bg = cur.Danger.Alpha(0.10)
				}
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), theme.HoverAttr(cur.Animating))
		}),
	}
	if iconOnly {
		attrs = append(attrs, s.Width(28), s.Justify(s.Center))
	} else {
		attrs = append(attrs, s.Padding(0, 7), s.Gap(4))
	}
	btn := ui.ButtonBase().Key(paneScopedKey(cp, "composer-perm-btn")).Style(attrs...).
		Label(func() string {
			m := readMsgs()
			return m.PermTriggerLabel(PermissionModeLabelFor(m, snapMemo.Get().eff))
		}).
		Tooltip(func() string {
			m, sn := readMsgs(), snapMemo.Get()
			if lbl := PermissionModeLabelFor(m, sn.eff); sn.tightened {
				return m.PermRestrictedTooltip(lbl)
			} else {
				return lbl
			}
		}).OnHover(hoveredSig.Set)
	if cp != nil {
		cp.PermBtnHandle = btn
	}
	if cp == nil || (cp.IsPrimary() && !a.Composer.Panes.IsSplit()) {
		a.Overlays.Popovers.PermBtnHandle = btn
	}
	permFg := func(useHover bool, normal func(theme.Palette) s.Color) func() s.Color {
		return func() s.Color {
			cur := pal.Get()
			if snapMemo.Get().eff == agent.PermissionFull {
				return cur.Danger
			}
			if useHover && activeHover.Get() {
				return cur.Ink
			}
			return normal(cur)
		}
	}
	btn.Children(func() {
		ui.Box().Style(s.TextColor(permFg(true, func(cur theme.Palette) s.Color { return cur.Icon })), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(iconKindMemo.Get, func(icon *ui.SVG) {
				kit.AnimatedIcon(paneScopedKey(cp, "composer-perm-ico"), icon, 14, s.Color{}, activeHover)
			})
		})
		if !iconOnly {
			ui.Text(func() string {
				return PermissionModeLabelFor(readMsgs(), snapMemo.Get().eff)
			}).Style(
				s.FontSize(theme.FontControl),
				s.TextColor(permFg(true, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				s.SingleLine(true),
			)
			kit.DropdownChevron(
				paneScopedKey(cp, "composer-perm-chev"),
				func() bool { return snapMemo.Get().menuOpen },
				12,
				permFg(false, func(cur theme.Palette) s.Color { return cur.IconMuted }),
			)
		}
	})
	btn.OnClick(func() {
		open := !snapMemo.Peek().menuOpen
		a.CloseTransientPopovers()
		a.Overlays.Popovers.PermOpen = open
		if open {
			a.SetAnchorPane(cp)
		} else {
			a.ClearAnchorPane()
		}
		a.Signals.Notify(kit.DomainOverlays)
	})
}

func (a *view) watchPermOverlayLocale(isOpen func() bool, body func(locales.Messages)) {
	c := ui.Current()
	ui.DynamicOn(func() [2]string {
		if _ = a.Signals.Watch(kit.DomainOverlays); !isOpen() {
			return [2]string{}
		}
		return [2]string{"1", c.Locale()}
	}, func(k [2]string) {
		if k[0] != "" {
			body(locales.In(k[1]))
		}
	})
}

// buildPermissionMenu 对齐旧 Plume PermissionPicker 弹出菜单，按来源窗格锚定列宽与按钮句柄。
func (a *view) buildPermissionMenu() {
	pal := theme.Reader()
	permMenuOpen := func() bool {
		_ = a.Signals.Watch(kit.DomainOverlays)
		return a.Overlays.Popovers.PermOpen
	}
	overlay.PopoverHost(permMenuOpen, overlay.PopoverHostOptions{}, func() {
		c := ui.Current()
		sid := state.AnchorSessionID(a.App)
		eff, tightened, warnings := a.effectivePermissionForCWD(a.SessionCWD(sid))
		globalMode, anchorPaneID := a.Prefs.ResolvedPermissionMode(), a.Overlays.Popovers.AnchorPaneID
		opts := []agent.PermissionMode{agent.PermissionAsk, agent.PermissionAuto, agent.PermissionFull}
		anchorBtn := state.AnchorButtonHandle(a.App, func(cp *state.ChatPane) ui.Element { return cp.PermBtnHandle }, a.Overlays.Popovers.PermBtnHandle)
		overlay.Popover(overlay.PopoverSpec{
			Key:       "permission-menu",
			Anchor:    anchorBtn,
			Column:    state.AnchorPaneHandle(a.App),
			Placement: overlay.PlacementTop,
			Align:     overlay.AlignEnd,
			Width:     overlay.PopoverWidthWide,
			Role:      ui.RoleMenu,
			Label:     locales.PermMenuLabel,
			OnClose: func() {
				a.Overlays.Popovers.PermOpen = false
				a.ClearAnchorPane()
				a.Signals.Notify(kit.DomainOverlays)
			},
			Body: func(_ ui.Element) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					overlay.MenuSection("", locales.PermSectionTitle, 4)
					if tightened {
						ui.Row().Style(
							s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Align(s.Start),
							s.Radius(overlay.PopoverRowRadius()),
							s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Card })),
						).Children(func() {
							muted := palMuted(pal)
							ui.Icon(icons.FolderLock).Style(s.Width(13), s.Height(13), s.TextColor(muted), s.NoShrink(true))
							ui.Text(func() string {
								m := locales.In(c.Locale())
								return m.PermProjectConstraintNote(PermissionModeLabelFor(m, eff))
							}).Style(s.FontSize(12), s.LineHeight(1.4), s.TextColor(muted), s.Grow(1), s.MinWidth(0))
						})
					}
					ui.DynamicOn(c.Locale, func(loc string) {
						m := locales.In(loc)
						for _, opt := range opts {
							mode := opt
							overlay.MenuItem(overlay.MenuItemSpec{
								Key:               "perm-opt-" + string(mode),
								Icon:              permissionMenuIcon(mode),
								IconSize:          14,
								IconSlotWidth:     -1,
								Title:             PermissionModeLabelFor(m, mode),
								Subtitle:          permissionModeDescFor(m, mode),
								MultilineSubtitle: true,
								TitleSize:         13.5,
								Selected:          func() bool { return mode == globalMode },
								ReserveCheckSlot:  true,
								Danger:            mode == agent.PermissionFull,
								OnClick: func() {
									a.Overlays.Popovers.PermOpen = false
									a.ClearAnchorPane()
									if mode == agent.PermissionFull {
										a.SetConfirmTarget(anchorPaneID, sid)
									}
									a.requestPermissionModeChange(mode)
									a.Signals.Notify(kit.DomainOverlays)
								},
							})
						}
					})
					if len(warnings) > 0 {
						ui.Column().Style(s.Width(s.Fill), s.Padding(6, 10, 4, 10), s.Gap(2), s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(pal))).Children(func() {
							ui.Text(warnings[0]).Style(s.FontSize(11.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })))
						})
					}
				})
			},
		})
	})
}

// buildFullAccessConfirmDialog 对齐旧 Plume PermissionPicker.tsx 的「开启完全访问？」确认框（480px、bg-card 三项说明）。
func (a *view) buildFullAccessConfirmDialog() {
	pal := theme.Reader()
	a.watchPermOverlayLocale(func() bool { return a.Overlays.Confirms.FullAccess }, func(m locales.Messages) {
		curP := pal.Peek()
		inkCol := palInk(pal)
		faintCol := palFaint(pal)
		accentCol := palAccent(pal)
		mutedCol := palMuted(pal)
		kit.ConfirmDialog(kit.ConfirmDialogSpec{
			BackdropKey: "fullaccess-backdrop", DialogKey: "fullaccess-dialog",
			Width: 480, MinWidth: 320, EstHeight: 340, Icon: icons.TriangleAlert, IconSize: 17, IconColor: curP.Danger,
			Title: m.PermFullConfirmTitle(), TitleSize: 15, Detail: m.PermFullConfirmDetail(), DetailSize: 13.5,
			Body: func() {
				scopeRow := func(ic *ui.SVG, icCol func() s.Color, title, detail string) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
						ui.Box().Style(s.Padding(1, 0, 0, 0), s.NoShrink(true)).Children(func() { ui.Icon(ic).Style(s.Width(20), s.Height(20), s.TextColor(icCol)) })
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(inkCol))
							ui.Text(detail).Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(faintCol))
						})
					})
				}
				ui.Column().Style(
					s.Width(s.Fill), s.Gap(12), s.Padding(14, 16),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RCard), s.Background(cur.Card)) }),
				).Children(func() {
					scopeRow(icons.Folder, accentCol, m.PermFullScopeFilesTitle(), m.PermFullScopeFilesDetail())
					scopeRow(icons.Terminal, mutedCol, m.PermFullScopeTerminalTitle(), m.PermFullScopeTerminalDetail())
					scopeRow(icons.Globe, accentCol, m.PermFullScopeNetworkTitle(), m.PermFullScopeNetworkDetail())
				})
				ui.Text(m.PermFullConfirmWarning()).Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(faintCol))
			},
			CancelKey: "fullaccess-cancel", ConfirmKey: "fullaccess-ok",
			ConfirmLabel: m.PermFullConfirmButton(), ConfirmTone: kit.DialogToneDanger,
			OnCancel: func() {
				a.Overlays.Confirms.FullAccess = false
				a.ClearConfirmTarget()
				a.Signals.Notify(kit.DomainOverlays)
			},
			OnConfirm: a.confirmEnableFullAccess,
		})
	})
}

func permModeRank(m agent.PermissionMode) int {
	switch agent.NormalizePermissionMode(m) {
	case agent.PermissionFull:
		return 2
	case agent.PermissionAuto:
		return 1
	}
	return 0
}

func (a *view) requestPermissionModeChange(mode agent.PermissionMode) {
	mode = agent.NormalizePermissionMode(mode)
	cur := a.Prefs.ResolvedPermissionMode()
	if mode == cur {
		return
	}
	if a.IsSessionStewardActive(a.ActiveSessionID()) && permModeRank(mode) > permModeRank(cur) {
		a.PushToast(ui.Toast{Title: "远程代管期间仅允许收紧权限，禁止提升为自动或完全访问", Type: "warning"})
		return
	}
	if mode == agent.PermissionFull {
		a.Overlays.Confirms.FullAccess = true
		a.Signals.Notify(kit.DomainOverlays)
		return
	}
	a.Prefs.PermissionMode = string(mode)
	a.SavePreferences()
	if cwd := a.CurrentSessionCWD(); cwd != "" && a.host.RefreshProjectConfigFor != nil {
		a.host.RefreshProjectConfigFor(cwd)
	}
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

func (a *view) confirmEnableFullAccess() {
	sid := a.Overlays.Confirms.TargetSessionID
	if sid == "" {
		sid = a.ActiveSessionID()
	}
	a.Overlays.Confirms.FullAccess = false
	a.ClearConfirmTarget()
	if a.IsSessionStewardActive(sid) {
		a.Signals.Notify(kit.DomainOverlays)
		a.PushToast(ui.Toast{Title: "远程代管期间禁止启用完全访问权限", Type: "warning"})
		return
	}
	a.Prefs.PermissionMode = string(agent.PermissionFull)
	a.SavePreferences()
	if cwd := a.SessionCWD(sid); cwd != "" && a.host.RefreshProjectConfigFor != nil {
		a.host.RefreshProjectConfigFor(cwd)
	}
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	a.PushToast(ui.Toast{Title: locales.PermFullEnabledToast()})
}

func parseSafeAskActionHost(rawURL string) (string, bool) {
	if rawURL == "" || len(rawURL) > 2048 || !strings.HasPrefix(rawURL, "https://") || !utf8.ValidString(rawURL) {
		return "", false
	}
	for _, r := range rawURL {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", false
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return "", false
	}
	if port := u.Port(); port != "" && port != "443" {
		return u.Host, true
	}
	return u.Hostname(), true
}

func formatAskActionLabel(raw string) string {
	label := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw))
	if runes := []rune(label); len(runes) > 80 {
		label = strings.TrimSpace(string(runes[:80]))
	}
	if label == "" {
		return "打开链接"
	}
	return label
}

func buildAskActionURLRow(cp *state.ChatPane, a *view, pa *state.PendingApproval) {
	if pa == nil || pa.AskPayload == nil {
		return
	}
	rawURL := pa.AskPayload.ActionURL
	displayHost, ok := parseSafeAskActionHost(rawURL)
	if !ok {
		return
	}
	pal, reqID := theme.Reader(), pa.Req.ID
	muted := palMuted(pal)
	ui.Row().Key(paneScopedKey(cp, "ask-action-row-"+reqID)).Style(
		s.Width(s.Fill), s.Margin(10, 0, 0, 0), s.Padding(8, 12), s.Gap(10), s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.Globe).Style(s.Width(14), s.Height(14), s.TextColor(muted), s.NoShrink(true))
			ui.Text(displayHost).Style(s.FontSize(12.5), s.TextColor(muted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
		uiaction.Button(uiaction.ButtonSpec{
			Key:        paneScopedKey(cp, "ask-action-btn-"+reqID),
			Label:      func() string { return formatAskActionLabel(pa.AskPayload.ActionLabel) },
			Tooltip:    func() string { return displayHost },
			Icon:       icons.ExternalLink,
			IconSize:   13,
			Tone:       uiaction.ToneSecondary,
			Size:       uiaction.SizeMD,
			FontWeight: 500,
			Disabled:   func() bool { return pa.Answering },
			OnClick: func() {
				if a == nil || a.App == nil {
					return
				}
				if a.OpenExternalURL == nil {
					a.PushToast(ui.Toast{Title: "无法打开外部链接", Type: "warning"})
				} else if err := a.OpenExternalURL(rawURL); err != nil {
					a.PushToast(ui.Toast{Title: "打开外部链接失败：" + err.Error(), Type: "warning"})
				}
			},
		})
	})
}

func (a *view) effectivePermissionForCWD(cwd string) (agent.PermissionMode, bool, []string) {
	if a == nil || a.App == nil {
		return agent.PermissionAuto, false, nil
	}
	if a.host.EffectivePermission != nil {
		return a.host.EffectivePermission(cwd)
	}
	return a.Prefs.ResolvedPermissionMode(), false, nil
}
