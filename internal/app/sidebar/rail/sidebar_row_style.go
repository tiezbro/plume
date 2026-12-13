// sidebar_row_style.go 将 PluginSurfaceStore 中的 session_mark 侧栏行装饰快照按当前主题色板动态映射为行底色、描边、语义计时胶囊与尾部图标，
// 同时承载会话状态点渲染与未发送草稿标识。
package rail

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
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

func (a *view) sessionWorktreeMark(sessionID string) (branch string, detached, conflict, ok bool) {
	if a.host.Worktree != nil {
		// 仅读取协调器原子指针内存快照，零 Git 与磁盘 I/O，严禁阻塞 UI 主线程。
		return a.host.Worktree.SessionMark(sessionID)
	}
	if a.host.SessionWorktreeMark != nil {
		return a.host.SessionWorktreeMark(sessionID)
	}
	return "", false, false, false
}

func (a *view) computeStatusMarkKey(summary session.Summary, locale string) statusMarkKey {
	rollup := a.sessionStatusRollup(summary.ID)
	k := statusMarkKey{
		mark: rollup.Mark, activeRun: rollup.ActiveRunCount, bgCount: rollup.BackgroundCount,
		visible: a.isSessionHighlighted(summary.ID), unread: summary.Unread,
		runStyle: a.prefs.RunningIndicatorStyle(), locale: locale,
	}
	k.wtBranch, k.wtDet, k.wtConf, k.wtOK = a.sessionWorktreeMark(summary.ID)
	return k
}

func sidebarRowTitleColor(_ pluginsurface.SessionRowDecoration, p theme.Palette) s.Color {
	return p.Ink
}

type sessionRowToneStyle struct {
	bg            s.Color
	border        s.Color
	pillText      s.Color
	pillBg        s.Color
	pillBorder    s.Color
	trailingColor s.Color
}

func resolveSessionRowToneStyle(tone pluginsurface.SessionMarkTone, p theme.Palette) sessionRowToneStyle {
	switch tone {
	case pluginsurface.ToneWarning:
		c := p.Warning
		return sessionRowToneStyle{
			bg:            c.Alpha(theme.Lerp(0.10, 0.15, p.DarkMix)),
			border:        c.Alpha(theme.Lerp(0.38, 0.50, p.DarkMix)),
			pillText:      c.MixOklab(p.Ink, theme.Lerp(0.12, 0, p.DarkMix)),
			pillBg:        c.Alpha(theme.Lerp(0.12, 0.18, p.DarkMix)),
			pillBorder:    c.Alpha(theme.Lerp(0.44, 0.56, p.DarkMix)),
			trailingColor: c.MixOklab(p.Icon, theme.Lerp(0.18, 0.28, p.DarkMix)),
		}
	case pluginsurface.ToneSuccess:
		c := p.Ok
		return sessionRowToneStyle{
			bg:            c.Alpha(theme.Lerp(0.09, 0.14, p.DarkMix)),
			border:        c.Alpha(theme.Lerp(0.34, 0.46, p.DarkMix)),
			pillText:      c.MixOklab(p.Ink, theme.Lerp(0.28, 0, p.DarkMix)),
			pillBg:        c.Alpha(theme.Lerp(0.11, 0.17, p.DarkMix)),
			pillBorder:    c.Alpha(theme.Lerp(0.42, 0.54, p.DarkMix)),
			trailingColor: c.MixOklab(p.Icon, theme.Lerp(0.18, 0.28, p.DarkMix)),
		}
	case pluginsurface.ToneDanger:
		c := p.Danger
		return sessionRowToneStyle{
			bg:            c.Alpha(theme.Lerp(0.08, 0.14, p.DarkMix)),
			border:        c.Alpha(theme.Lerp(0.30, 0.42, p.DarkMix)),
			pillText:      c,
			pillBg:        c.Alpha(theme.Lerp(0.10, 0.16, p.DarkMix)),
			pillBorder:    c.Alpha(theme.Lerp(0.36, 0.48, p.DarkMix)),
			trailingColor: c.MixOklab(p.Icon, theme.Lerp(0.18, 0.28, p.DarkMix)),
		}
	default:
		// ToneInfo 与 ToneNeutral 均映射到主题强调色，与既往外部 session_mark 插件表现保持一致。
		c := p.Accent
		return sessionRowToneStyle{
			bg:            c.Alpha(theme.Lerp(0.08, 0.14, p.DarkMix)),
			border:        c.Alpha(theme.Lerp(0.30, 0.42, p.DarkMix)),
			pillText:      c,
			pillBg:        c.Alpha(theme.Lerp(0.10, 0.16, p.DarkMix)),
			pillBorder:    c.Alpha(theme.Lerp(0.36, 0.48, p.DarkMix)),
			trailingColor: c.MixOklab(p.Icon, theme.Lerp(0.18, 0.28, p.DarkMix)),
		}
	}
}

func resolveSessionMarkIcon(name string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return nil
	case "check":
		return icons.Check
	case "circle-help", "help-circle":
		return icons.CircleHelp
	case "clock":
		return icons.Clock
	case "sparkles":
		return icons.Sparkles
	case "bell":
		return icons.Bell
	case "alert-circle", "circle-alert":
		return icons.CircleAlert
	case "alert-triangle", "triangle-alert":
		return icons.TriangleAlert
	case "info":
		return icons.Info
	case "check-circle":
		return icons.CheckCircle
	case "x-circle":
		return icons.XCircle
	case "git", "git-branch":
		return icons.GitBranch
	case "git-fork":
		return icons.GitFork
	case "terminal":
		return icons.Terminal
	case "code":
		return icons.Code2
	case "pin":
		return icons.Pin
	case "folder":
		return icons.FolderOpen
	case "file":
		return icons.FileText
	case "search":
		return icons.Search
	case "settings":
		return icons.Settings
	case "globe":
		return icons.Globe
	case "wrench":
		return icons.Wrench
	case "download":
		return icons.Download
	default:
		return icons.Puzzle
	}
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
	dec pluginsurface.SessionRowDecoration,
	reduced bool,
	widgetTick uint64,
	now time.Time,
	locale string,
) sidebarTrailKey {
	m := locales.In(locale)
	k := sidebarTrailKey{
		sel:        selected,
		col:        collapsed,
		showDraft:  !selected && a.hasSessionDraft(summary.ID),
		reduced:    reduced,
		widgetTick: widgetTick,
		locale:     locale,
	}
	if len(opts.children) > 0 && collapsed {
		h := uint64(14695981039346656037)
		h = kit.FnvMixUint64(h, uint64(len(opts.children)))
		for _, ch := range opts.children {
			r := a.sessionStatusRollup(ch.ID)
			h = kit.FnvMixString(h, string(r.Mark))
			h = kit.FnvMixUint64(h, uint64(r.WaitingCount))
			h = kit.FnvMixUint64(h, uint64(r.RunningCount))
		}
		k.foldedSig = h
	}
	if dec.Active {
		h := uint64(14695981039346656037)
		h = kit.FnvMixString(h, string(dec.Tone))
		h = kit.FnvMixBool(h, dec.HasPill)
		h = kit.FnvMixString(h, dec.PillText)
		h = kit.FnvMixString(h, dec.PillIcon)
		h = kit.FnvMixString(h, dec.PillTooltip)
		h = kit.FnvMixBool(h, dec.PillMono)
		h = kit.FnvMixString(h, dec.TrailingIcon)
		h = kit.FnvMixString(h, dec.TrailingTooltip)
		h = kit.FnvMixBool(h, dec.HideDefaultBadges)
		h = kit.FnvMixBool(h, dec.HideUpdatedAt)
		k.pillSig = h
	}
	if (!dec.Active || !dec.HideDefaultBadges) && a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		if badges := a.rt.Ext.Plugins.SidebarBadges(a.sidebarSessionReq(summary, false), m); len(badges) > 0 {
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
	selected, collapsed bool, dec pluginsurface.SessionRowDecoration, reduced bool,
	now time.Time, r ui.Reader[theme.Palette], m locales.Messages,
) {
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	if len(opts.children) > 0 && collapsed {
		a.buildThreadFoldedBadge(opts.children, reduced)
	}
	if dec.Active && dec.HasPill {
		buildSidebarRowPill(rowKey, dec, r)
	}
	if (!dec.Active || !dec.HideDefaultBadges) && a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		if badges := a.rt.Ext.Plugins.SidebarBadges(a.sidebarSessionReq(summary, false), m); len(badges) > 0 {
			sidebarsess.BuildSidebarBadges(rowKey, badges)
		}
	}
	if dec.Active && dec.TrailingIcon != "" {
		buildSidebarRowTrailingIcon(rowKey, dec, r)
	}
	showDraft := !selected && a.hasSessionDraft(summary.ID)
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

func buildSidebarRowTrailingIcon(rowKey string, dec pluginsurface.SessionRowDecoration, r ui.Reader[theme.Palette]) {
	svg := resolveSessionMarkIcon(dec.TrailingIcon)
	if svg == nil {
		return
	}
	box := ui.Box().Key(rowKey+"-mark-trailing").Style(
		s.Width(14), s.Height(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
	)
	if tip := strings.TrimSpace(dec.TrailingTooltip); tip != "" {
		box.Label(tip).Tooltip(tip)
	}
	tone := dec.Tone
	box.Children(func() {
		ui.Icon(svg).Style(
			s.Width(14), s.Height(14), s.NoShrink(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				return resolveSessionRowToneStyle(tone, cur).trailingColor
			})),
		)
	})
}

func buildSidebarRowPill(rowKey string, dec pluginsurface.SessionRowDecoration, r ui.Reader[theme.Palette]) {
	pillIcon := resolveSessionMarkIcon(dec.PillIcon)
	if dec.PillText == "" && pillIcon == nil {
		return
	}
	tone := dec.Tone
	fgFn := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		return resolveSessionRowToneStyle(tone, cur).pillText
	})
	attrs := []s.Attr{
		s.Height(20), s.Padding(0, 7), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(4),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			ts := resolveSessionRowToneStyle(tone, cur)
			return s.Of(s.Radius(cur.RPill), s.Background(ts.pillBg), s.BorderColor(ts.pillBorder))
		}),
	}
	badge := ui.Row().Key(rowKey + "-style-pill").Style(attrs...)
	if dec.PillTooltip != "" {
		badge.Tooltip(dec.PillTooltip)
	}
	badge.Children(func() {
		if pillIcon != nil {
			ui.Icon(pillIcon).Style(s.Width(10), s.Height(10), s.TextColor(fgFn), s.NoShrink(true))
		}
		if dec.PillText != "" {
			txtAttrs := []s.Attr{
				s.FontSize(11), s.FontWeight(600), s.LineHeight(1), s.FontFeatures("tnum"),
				s.TextColor(fgFn), s.SingleLine(true),
			}
			if dec.PillMono {
				txtAttrs = append(txtAttrs, s.Font("monospace"))
			}
			ui.Text(dec.PillText).Style(txtAttrs...)
		}
	})
}

func sidebarRowShellAttr(dec pluginsurface.SessionRowDecoration, selected, reveal, pressed bool, p theme.Palette) s.Attr {
	if !dec.Active {
		background := s.Transparent
		if pressed {
			background = p.Elevated
		} else if selected || reveal {
			background = p.CardHover
		}
		return s.Of(s.Radius(p.RBtn), s.Background(background), s.BorderWidth(0))
	}
	ts := resolveSessionRowToneStyle(dec.Tone, p)
	bg := ts.bg
	switch {
	case pressed:
		bg = bg.MixOklab(p.Ink, theme.Lerp(0.08, 0.12, p.DarkMix))
	case reveal:
		bg = bg.MixOklab(p.Ink, theme.Lerp(0.04, 0.07, p.DarkMix))
	}
	borderCol := ts.border
	if selected || reveal {
		borderCol = borderCol.MixOklab(p.Ink, theme.Lerp(0.08, 0.10, p.DarkMix))
	}
	return s.Of(s.Radius(p.RBtn), s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol))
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
	rollup := a.sessionStatusRollup(summary.ID)
	visible := a.isSessionHighlighted(summary.ID)
	slot := ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center))
	switch {
	case rollup.WaitingCount > 0:
		slot.Tooltip(m.SidebarStatusApproval()).Children(func() {
			reactiveStatusDot(7, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning }), false)
		})
	case rollup.ActiveRunCount > 0:
		reduced, tip := a.reduceMotion() || r.Peek().Reduced, m.SidebarStatusRunning()
		accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
		violet := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Violet })
		slot.Label(tip).Tooltip(tip).Children(func() {
			if a.prefs.RunningIndicatorStyle() == "spinner" {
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
		if branch, detached, conflict, ok := a.sessionWorktreeMark(summary.ID); ok {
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
	} else if a.currentID() == sid {
		return true
	}
	return slices.Contains(a.visibleStageSessionIDs(), sid)
}

func (a *view) buildFooterUpdateButton(r ui.Reader[theme.Palette], keyPrefix string) {
	readUpd := func() (state.UpdateStatus, string, int) {
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainSidebar)
		_ = a.signals.Watch(kit.DomainSettings)
		pct := 0
		if a.host.UpdateProgressRatio != nil {
			pct = int(math.Round(float64(a.host.UpdateProgressRatio() * 100)))
		}
		return a.hostBridge.Upd.Status, a.hostBridge.Upd.Version, pct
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
		win := a.mainWin
		win.CloseTransientPopovers()
		win.CmdK.Open = false
		win.SyncCmdKSignals()
		if a.host.OpenUpdateDialog != nil {
			a.host.OpenUpdateDialog()
			a.signals.Notify(kit.DomainOverlays)
			return
		}
		a.openSettings(state.SecAbout)
	})
}

func (a *view) buildProjectSortAction(keyPrefix string) {
	sortOpen := func() bool { return a.sessionList.ProjectSortMenuOpen }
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
			next := !a.sessionList.ProjectSortMenuOpen
			a.mainWin.CloseTransientPopovers()
			a.sessionList.ProjectSortMenuOpen = next
			a.signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		},
	})
	if prev := a.sessionList.ProjectSortBtnHandle; prev != sortBtn {
		a.sessionList.ProjectSortBtnHandle = sortBtn
		if a.sessionList.ProjectSortMenuOpen {
			ui.Current().Post(func() { a.signals.Notify(kit.DomainOverlays) })
		}
	}
}
