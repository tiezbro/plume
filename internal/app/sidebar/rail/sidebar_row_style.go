// sidebar_row_style.go 桥接侧栏会话行与 SidebarRowStyleContributor 装饰插件：
// 负责汇总会话状态快照、渲染语义计时胶囊、未发送草稿图标与尾部组件，并计算外框底色、描边与悬停反馈属性。
package rail

import (
	"fmt"
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type statusMarkKey struct {
	mark      sidebarsess.GroupActivityMark
	activeRun int
	bgCount   int
	visible   bool
	unread    bool
	runStyle  string
	wtBranch  string
	wtDet     bool
	wtConf    bool
	wtOK      bool
	locale    string
}

func (a *view) computeStatusMarkKey(summary session.Summary, locale string) statusMarkKey {
	rollup := sidebarsess.SessionStatusRollup(a.App, a.host.Sessions, summary.ID)
	k := statusMarkKey{
		mark: rollup.Mark, activeRun: rollup.ActiveRunCount, bgCount: rollup.BackgroundCount,
		visible: a.isSessionHighlighted(summary.ID), unread: summary.Unread,
		runStyle: a.Prefs.RunningIndicatorStyle(), locale: locale,
	}
	if a.host.SessionWorktreeMark != nil {
		k.wtBranch, k.wtDet, k.wtConf, k.wtOK = a.host.SessionWorktreeMark(summary.ID)
	}
	return k
}

func sidebarRowTitleColor(dec stateplugins.SidebarRowDecoration, p theme.Palette) s.Color {
	if dec.Active && dec.TitleColor != (s.Color{}) {
		return dec.TitleColor
	}
	return p.Ink
}

type sidebarTrailKey struct {
	sel        bool
	col        bool
	showDraft  bool
	reduced    bool
	widgetTick uint64
	foldedSig  uint64
	pillSig    uint64
	badgesSig  uint64
	ageText    string
	locale     string
}

func (a *view) computeSidebarTrailKey(
	summary session.Summary,
	opts sessionRowOpts,
	selected, collapsed bool,
	dec stateplugins.SidebarRowDecoration,
	reduced bool,
	widgetTick uint64,
	now time.Time,
	locale string,
) sidebarTrailKey {
	m := locales.In(locale)
	k := sidebarTrailKey{
		sel:        selected,
		col:        collapsed,
		showDraft:  !selected && a.HasSessionDraft(summary.ID),
		reduced:    reduced,
		widgetTick: widgetTick,
		locale:     locale,
	}
	if len(opts.children) > 0 && collapsed {
		h := uint64(14695981039346656037)
		h = kit.FnvMixUint64(h, uint64(len(opts.children)))
		for _, ch := range opts.children {
			r := sidebarsess.SessionStatusRollup(a.App, a.host.Sessions, ch.ID)
			h = kit.FnvMixString(h, string(r.Mark))
			h = kit.FnvMixUint64(h, uint64(r.WaitingCount))
			h = kit.FnvMixUint64(h, uint64(r.RunningCount))
		}
		k.foldedSig = h
	}
	if dec.Active && dec.Pill != nil {
		p := *dec.Pill
		h := uint64(14695981039346656037)
		h = kit.FnvMixString(h, p.Text)
		h = kit.FnvMixString(h, p.Tooltip)
		h = kit.FnvMixBool(h, p.Mono)
		h = kit.FnvMixBool(h, p.Icon != nil)
		h = kit.FnvMixUint64(h, uint64(p.TextColor.R)<<24|uint64(p.TextColor.G)<<16|uint64(p.TextColor.B)<<8|uint64(p.TextColor.A))
		h = kit.FnvMixUint64(h, uint64(p.BgColor.R)<<24|uint64(p.BgColor.G)<<16|uint64(p.BgColor.B)<<8|uint64(p.BgColor.A))
		h = kit.FnvMixUint64(h, uint64(p.BorderColor.R)<<24|uint64(p.BorderColor.G)<<16|uint64(p.BorderColor.B)<<8|uint64(p.BorderColor.A))
		k.pillSig = h
	}
	if (!dec.Active || !dec.HideDefaultBadges) && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		if badges := a.RT.Ext.Plugins.SidebarBadges(sidebarsess.SidebarSessionReq(a.App, summary, false), m); len(badges) > 0 {
			h := uint64(14695981039346656037)
			h = kit.FnvMixUint64(h, uint64(len(badges)))
			for _, b := range badges {
				h = kit.FnvMixString(h, b.Key)
				h = kit.FnvMixString(h, b.Label)
				h = kit.FnvMixString(h, b.Tooltip)
				h = kit.FnvMixBool(h, b.Icon != nil)
				h = kit.FnvMixBool(h, b.Muted)
				h = kit.FnvMixUint64(h, uint64(b.Color.R)<<24|uint64(b.Color.G)<<16|uint64(b.Color.B)<<8|uint64(b.Color.A))
			}
			k.badgesSig = h
		}
	}
	if !k.showDraft && (!dec.Active || !dec.HideUpdatedAt) && summary.UpdatedAt > 0 {
		k.ageText = kit.SessionAgeFor(m, time.UnixMilli(summary.UpdatedAt), now)
	}
	return k
}

func (a *view) buildSidebarRowTrailing(
	rowKey string, summary session.Summary, opts sessionRowOpts,
	selected, collapsed bool, dec stateplugins.SidebarRowDecoration, reduced bool,
	now time.Time, r ui.Reader[theme.Palette], m locales.Messages,
) {
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	if len(opts.children) > 0 && collapsed {
		sidebarsess.BuildThreadFoldedBadge(a.App, a.host.Sessions, opts.children, reduced)
	}
	if dec.Active && dec.Pill != nil {
		buildSidebarRowPill(rowKey, *dec.Pill, r)
	}
	if (!dec.Active || !dec.HideDefaultBadges) && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		if badges := a.RT.Ext.Plugins.SidebarBadges(sidebarsess.SidebarSessionReq(a.App, summary, false), m); len(badges) > 0 {
			sidebarsess.BuildSidebarBadges(rowKey, badges)
		}
	}
	if dec.Active && dec.TrailingWidget != nil {
		dec.TrailingWidget(reduced)
	}
	showDraft := !selected && a.HasSessionDraft(summary.ID)
	if showDraft {
		tip := m.SidebarStatusDraft()
		ui.Box().Key(rowKey+"-draft").Style(
			s.Width(14), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
		).Label(tip).Tooltip(tip).Children(func() {
			ui.Icon(icons.PenLine).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted))
		})
	} else if (!dec.Active || !dec.HideUpdatedAt) && summary.UpdatedAt > 0 {
		at := time.UnixMilli(summary.UpdatedAt)
		ui.Text(kit.SessionAgeFor(m, at, now)).Style(
			s.FontSize(12), s.LineHeight(1.2), s.FontFeatures("tnum"),
			s.TextColor(inkMuted), s.Margin(0, 0, 0, 4), s.SingleLine(true), s.NoShrink(true),
		).Tooltip(sidebarsess.SessionExactTime(at))
	}
}

func (a *view) resolveSidebarRowDecoration(
	summary session.Summary, opts sessionRowOpts,
	selected, hovered, pressed, reveal, reduced bool,
	now time.Time, m locales.Messages,
) stateplugins.SidebarRowDecoration {
	if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return stateplugins.SidebarRowDecoration{}
	}
	rollup := sidebarsess.SessionStatusRollup(a.App, a.host.Sessions, summary.ID)
	status := mapRollupToRowStatus(rollup, selected)
	return a.RT.Ext.Plugins.DecorateSidebarRow(stateplugins.SidebarRowStyleReq{
		SessionID: summary.ID, ParentID: summary.ParentID(), ProjectID: summary.ProjectID, Title: summary.Title,
		Status: status, ActiveRunCount: rollup.ActiveRunCount, BackgroundCount: rollup.BackgroundCount, WaitingCount: rollup.WaitingCount,
		Selected: selected, Visible: selected, Hovered: hovered, Pressed: pressed, RevealActions: reveal,
		Nested: opts.nested, Pinned: summary.Pinned, Unread: summary.Unread, HasChildren: len(opts.children) > 0,
		ReducedMotion: reduced, Now: now,
	}, m)
}

func mapRollupToRowStatus(rollup sidebarsess.SessionRollupStatus, visible bool) stateplugins.SidebarRowStatus {
	switch {
	case rollup.WaitingCount > 0:
		return stateplugins.SidebarRowApproval
	case rollup.ActiveRunCount > 0:
		return stateplugins.SidebarRowRunning
	case !visible && rollup.HasFailed:
		return stateplugins.SidebarRowFailed
	case !visible && rollup.HasDone:
		return stateplugins.SidebarRowDone
	default:
		return stateplugins.SidebarRowIdle
	}
}

func buildSidebarRowPill(rowKey string, pill stateplugins.SidebarRowPill, r ui.Reader[theme.Palette]) {
	if pill.Text == "" && pill.Icon == nil {
		return
	}
	fgFn := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		if pill.TextColor != (s.Color{}) {
			return pill.TextColor
		}
		return cur.InkMuted
	})
	attrs := []s.Attr{
		s.Height(20), s.Padding(0, 7), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(4),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			fg := pill.TextColor
			if fg == (s.Color{}) {
				fg = cur.InkMuted
			}
			bg := pill.BgColor
			if bg == (s.Color{}) {
				bg = fg.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
			}
			return s.Of(s.Radius(cur.RPill), s.Background(bg))
		}),
	}
	if pill.BorderColor.A > 0 {
		attrs = append(attrs, s.BorderWidth(1), s.BorderColor(pill.BorderColor))
	}
	badge := ui.Row().Key(rowKey + "-style-pill").Style(attrs...)
	if pill.Tooltip != "" {
		badge.Tooltip(pill.Tooltip)
	}
	badge.Children(func() {
		if pill.Icon != nil {
			ui.Icon(pill.Icon).Style(s.Width(10), s.Height(10), s.TextColor(fgFn), s.NoShrink(true))
		}
		if pill.Text != "" {
			txtAttrs := []s.Attr{
				s.FontSize(11), s.FontWeight(600), s.LineHeight(1), s.FontFeatures("tnum"),
				s.TextColor(fgFn), s.SingleLine(true),
			}
			if pill.Mono {
				txtAttrs = append(txtAttrs, s.Font("monospace"))
			}
			ui.Text(pill.Text).Style(txtAttrs...)
		}
	})
}

func sidebarRowShellAttr(dec stateplugins.SidebarRowDecoration, selected, reveal, pressed bool, p theme.Palette) s.Attr {
	if !dec.Active {
		background := s.Transparent
		if pressed {
			background = p.Elevated
		} else if selected || reveal {
			background = p.CardHover
		}
		return s.Of(s.Radius(p.RBtn), s.Background(background), s.BorderWidth(0))
	}
	radius := p.RBtn
	if dec.Radius > 0 {
		radius = dec.Radius
	}
	bg := s.Transparent
	if dec.HasBackground {
		bg = dec.Background
	}
	switch {
	case pressed:
		if bg.A > 0 {
			bg = bg.MixOklab(p.Ink, theme.Lerp(0.08, 0.12, p.DarkMix))
		} else {
			bg = p.Elevated
		}
	case reveal:
		if bg.A > 0 {
			bg = bg.MixOklab(p.Ink, theme.Lerp(0.04, 0.07, p.DarkMix))
		} else {
			bg = p.CardHover
		}
	case selected && bg.A == 0:
		bg = p.CardHover
	}
	if dec.BorderWidth > 0 && dec.BorderColor.A > 0 {
		borderCol := dec.BorderColor
		if selected || reveal {
			borderCol = borderCol.MixOklab(p.Ink, theme.Lerp(0.08, 0.10, p.DarkMix))
		}
		return s.Of(s.Radius(radius), s.Background(bg), s.BorderWidth(dec.BorderWidth), s.BorderColor(borderCol))
	}
	return s.Of(s.Radius(radius), s.Background(bg), s.BorderWidth(0))
}

func reactiveStatusDot(size float32, col func() s.Color, hollow bool) ui.Element {
	attrs := []s.Attr{
		s.Width(size), s.Height(size), s.Radius(size / 2),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	}
	if hollow {
		attrs = append(attrs, s.BorderWidth(1.2), s.BorderColor(col))
	} else {
		attrs = append(attrs, s.Background(col))
	}
	return ui.Box().Style(attrs...)
}

// sessionStatusMark 画对齐旧 Plume SessionStatus 的 14×14 状态槽，并聚合隐藏子会话树冒泡状态。
func (a *view) sessionStatusMark(summary session.Summary, r ui.Reader[theme.Palette]) {
	m := locales.In(ui.Untrack(ui.Current().Locale))
	rollup := sidebarsess.SessionStatusRollup(a.App, a.host.Sessions, summary.ID)
	visible := a.isSessionHighlighted(summary.ID)
	slot := ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center))
	switch {
	case rollup.WaitingCount > 0:
		slot.Tooltip(m.SidebarStatusApproval()).Children(func() {
			reactiveStatusDot(7, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning }), false)
		})
	case rollup.ActiveRunCount > 0:
		reduced, tip := a.ReduceMotion() || r.Peek().Reduced, m.SidebarStatusRunning()
		accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
		violet := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Violet })
		slot.Label(tip).Tooltip(tip).Children(func() {
			if a.Prefs.RunningIndicatorStyle() == "spinner" {
				anim.DrawActionSpinner(12, accent, reduced)
				return
			}
			anim.DrawPlumeBreathe(12, accent, violet, reduced)
		})
	case !visible && rollup.HasFailed:
		slot.Tooltip(m.SidebarStatusFailedUnread()).Children(func() {
			reactiveStatusDot(7, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger }), false)
		})
	case !visible && rollup.HasDone:
		slot.Tooltip(m.SidebarStatusDoneUnread()).Children(func() {
			reactiveStatusDot(7, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok }), false)
		})
	case summary.Unread:
		slot.Tooltip(m.SidebarStatusUnread()).Children(func() {
			reactiveStatusDot(7, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent }), false)
		})
	default:
		if a.host.SessionWorktreeMark != nil {
			if branch, detached, conflict, ok := a.host.SessionWorktreeMark(summary.ID); ok {
				tip := m.WtSidebarTip(branch)
				if conflict {
					tip = m.WtSidebarConflictTip(branch)
				} else if detached {
					tip = m.WtSidebarDetachedTip(branch)
				}
				colFn := theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if conflict {
						return cur.Warning
					}
					if detached {
						return cur.InkFaint
					}
					return cur.InkMuted
				})
				slot.Tooltip(tip).Children(func() {
					attrs := []s.Attr{s.Width(12), s.Height(12), s.TextColor(colFn)}
					if detached {
						attrs = append(attrs, s.Opacity(0.45))
					}
					ui.Icon(icons.GitFork).Style(attrs...)
				})
				return
			}
		}
		slot.Children(func() {
			reactiveStatusDot(7, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat }), true)
		})
	}
}

func (a *view) isSessionHighlighted(sid string) bool {
	if sid == "" {
		return false
	}
	if a.host.IsSessionHighlightedInSidebar != nil {
		if a.host.IsSessionHighlightedInSidebar(sid) {
			return true
		}
	} else if a.CurrentID == sid {
		return true
	}
	return a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil && slices.Contains(a.RT.Ext.Plugins.VisibleStageSessionIDs(), sid)
}

func (a *view) buildFooterUpdateButton(r ui.Reader[theme.Palette], keyPrefix string) {
	readUpd := func() (state.UpdateStatus, string, int) {
		_ = a.Signals.Watch(kit.DomainOverlays)
		_ = a.Signals.Watch(kit.DomainSidebar)
		_ = a.Signals.Watch(kit.DomainSettings)
		pct := 0
		if a.host.UpdateProgressRatio != nil {
			pct = int(math.Round(float64(a.host.UpdateProgressRatio() * 100)))
		}
		return a.Host.Upd.Status, a.Host.Upd.Version, pct
	}
	statusCol := func(cur theme.Palette, st state.UpdateStatus) s.Color {
		switch st {
		case state.UpdatePaused:
			return cur.Warning
		case state.UpdateReady:
			return cur.Ok
		default:
			return cur.Accent
		}
	}
	tipFn := func() string {
		st, ver, pct := readUpd()
		switch st {
		case state.UpdateDownloading:
			return locales.SettingsAboutStatusDownloading(ver, pct)
		case state.UpdatePaused:
			return fmt.Sprintf("更新 v%s 已暂停（%d%%）", ver, pct)
		case state.UpdateReady:
			return locales.RailUpdateReadyTooltip(ver)
		default:
			return locales.SettingsAboutStatusAvailable(ver)
		}
	}
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: keyPrefix + "footer-update", Label: locales.RailUpdateLabel, Tooltip: tipFn,
		TooltipPlacement: theme.TooltipTop, Tone: primitive.ToneBare,
		ExtraStyle: []s.Attr{
			s.Width(28), s.Height(28), s.Radius(14), s.Justify(s.Center), s.Align(s.Center), s.NoShrink(true),
			s.Cursor(theme.ControlCursor()), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				st, _, _ := readUpd()
				col := statusCol(cur, st)
				return s.Of(
					s.Background(col.Alpha(0.14)), s.BorderColor(col.Alpha(0.42)), s.TextColor(col),
					s.Hover(s.Background(col.Alpha(0.24))), theme.HoverAttr(cur.Animating),
				)
			}),
		},
	})
	theme.ApplyPressMotion(btn)
	btn.Children(func() {
		kit.AnimatedIconGroup(keyPrefix+"footer-update-icon", icons.Download, 13.5, s.Color{})
	})
	btn.OnClick(func() {
		a.CloseTransientPopovers()
		a.Overlays.CmdK.Open = false
		if a.host.OpenUpdateDialog != nil {
			a.host.OpenUpdateDialog()
			a.Signals.Notify(kit.DomainOverlays)
			return
		}
		a.OpenSettings(state.SecAbout)
	})
}

func (a *view) buildProjectSortAction(keyPrefix string) {
	sortOpen := func() bool { return a.SessionList.ProjectSortMenuOpen }
	sortBtn := action.IconButton(action.IconSpec{
		Key:         keyPrefix + "sec-projects-sort",
		Icon:        icons.ListFilter,
		Label:       locales.SidebarProjectListSettings,
		Tooltip:     locales.SidebarProjectListSettings,
		Size:        22,
		IconSize:    13,
		Radius:      theme.Peek().RBtn,
		Active:      sortOpen,
		Expanded:    sortOpen,
		HasExpanded: true,
		OnClick: func() {
			next := !a.SessionList.ProjectSortMenuOpen
			a.CloseTransientPopovers()
			a.SessionList.ProjectSortMenuOpen = next
			a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		},
	})
	if prev := a.SessionList.ProjectSortBtnHandle; prev != sortBtn {
		a.SessionList.ProjectSortBtnHandle = sortBtn
		if a.SessionList.ProjectSortMenuOpen {
			ui.Current().Post(func() { a.Signals.Notify(kit.DomainOverlays) })
		}
	}
}
