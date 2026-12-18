// sidebar_session_card.go 管理侧栏悬停卡的隔离状态机（420ms 打开 / 60ms 跨行接力 / 160ms 保活淡出 / 点击抑制与微移唤醒）、
// 精准初始高度定位与会话悬停详情卡渲染。
package sessions

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

const (
	hoverCardOpenDelay          = 420 * time.Millisecond
	hoverCardRelayDelay         = 60 * time.Millisecond
	hoverCardPressLeaveDuration = 140 * time.Millisecond
	HoverCardLeaveDuration      = 160 * time.Millisecond
	hoverCardClickCooldown      = 150 * time.Millisecond
	hoverCardWakeMoveThreshold  = float32(3)
	HoverCardGap                = float32(8)
	sessionCardWidth            = float32(260)
)

type sessionCardContentKey struct {
	sessionID  string
	locale     string
	title      string
	updatedAt  int64
	projectID  string
	cwd        string
	projectStr string
	loaded     bool
	turns      int
	steps      int
	tokens     int
	costStr    string
}

func ensureHoverCardSignals(hc *state.SidebarHoverCardState) (*ui.Signal[float32], *ui.Signal[bool]) {
	if hc.MeasuredHSig == nil {
		hc.MeasuredHSig = ui.NewSignal(hc.MeasuredH)
	}
	if hc.LeavingSig == nil {
		hc.LeavingSig = ui.NewSignal(hc.Leaving)
	}
	return hc.MeasuredHSig, hc.LeavingSig
}

func hoverCardNow(c *ui.Context) time.Time {
	if c != nil {
		return c.Now()
	}
	return time.Now()
}

func (a *view) isSidebarDragging() bool {
	return a.app.SessionList.ProjDrag.Started || a.app.SessionList.SessDrag.Started
}

func (a *view) isWindowFocused() bool {
	return a.app.Host.IsWindowFocused == nil || a.app.Host.IsWindowFocused()
}

func (a *view) isHoverMotionReduced() bool {
	return a.app.ReduceMotion() || theme.Peek().Reduced
}

func (a *view) hasHoverCardBlocker() bool {
	if a.host.HasAnyOverlayOpen != nil && a.host.HasAnyOverlayOpen() {
		return true
	}
	return a.app.HasProjectDialog() || a.isSidebarDragging()
}

// clearShownHoverCardOnly 仅卸载当前展示中的旧卡片，严禁触碰 Hover* 意图层或清零 ShownRect/MeasuredHSig/反转 LeavingSig。
func (a *view) clearShownHoverCardOnly() {
	hc := &a.app.SessionList.HoverCard
	if hc.ShownKind == state.HoverCardNone && hc.ShownID == "" && !hc.Leaving {
		return
	}
	hc.ShownKind = state.HoverCardNone
	hc.ShownID = ""
	hc.Leaving = false
	hc.LeaveSince = time.Time{}
	a.app.MainWindow().SyncHoverCardSignals()
}

func (a *view) showHoverCardNow(
	kind state.SidebarHoverCardKind,
	id string,
	rect ui.Rect,
	leavingSig *ui.Signal[bool],
) {
	hc := &a.app.SessionList.HoverCard
	a.host.cancelHoverLeave()
	hc.LeaveGen++
	hc.ShownKind = kind
	hc.ShownID = id
	hc.ShownRect = rect
	hc.Leaving = false
	hc.LeaveSince = time.Time{}
	leavingSig.Set(false)
	a.app.MainWindow().SyncHoverCardSignals()
}

func (a *view) finishHoverCardLeave(expectedLeaveGen uint64) {
	a.host.hoverLeaveCancel = nil
	hc := &a.app.SessionList.HoverCard
	if !hc.Leaving || hc.LeaveGen != expectedLeaveGen {
		return
	}
	a.clearShownHoverCardOnly()
}

// beginHoverCardLeave 驱动已挂载卡片原地平滑淡出；
// 若卡片已处于 Leaving=true 淡出态，则严格保持 Leaving=true 不反转、不重置坐标，仅在缺少卸载定时时兜底补挂。
func (a *view) beginHoverCardLeave(c *ui.Context, now time.Time, leavingSig *ui.Signal[bool], dur time.Duration) {
	hc := &a.app.SessionList.HoverCard
	if hc.ShownKind == state.HoverCardNone {
		return
	}
	if hc.Leaving {
		if !leavingSig.Peek() {
			leavingSig.Set(true)
		}
		if c != nil && a.host.hoverLeaveCancel == nil {
			expectedGen := hc.LeaveGen
			a.host.hoverLeaveCancel = c.After(dur, func() {
				a.finishHoverCardLeave(expectedGen)
			})
		}
		return
	}
	if a.isHoverMotionReduced() {
		a.host.cancelHoverLeave()
		hc.LeaveGen++
		a.clearShownHoverCardOnly()
		return
	}
	hc.Leaving = true
	hc.LeaveSince = now
	hc.LeaveGen++
	expectedGen := hc.LeaveGen
	leavingSig.Set(true)
	a.host.cancelHoverLeave()
	if c != nil {
		a.host.hoverLeaveCancel = c.After(dur, func() {
			a.finishHoverCardLeave(expectedGen)
		})
	}
}

func clearClickSuppression(hc *state.SidebarHoverCardState) {
	hc.ClickSuppressedKind = state.HoverCardNone
	hc.ClickSuppressedID = ""
	hc.ClickSuppressedAt = time.Time{}
	hc.ClickPressPoint = ui.Point{}
	hc.HasClickPressPoint = false
}

func (a *view) trackSidebarHoverCard(kind state.SidebarHoverCardKind, id string, rect ui.Rect) {
	if id == "" || rect.W <= 0 || rect.H <= 0 || a.hasHoverCardBlocker() {
		return
	}
	if !a.isWindowFocused() {
		a.host.cancelHoverTimers()
		a.app.DismissSidebarHoverCard()
		return
	}
	c := ui.Current()
	now := hoverCardNow(c)
	hc := &a.app.SessionList.HoverCard
	_, leavingSig := ensureHoverCardSignals(hc)

	hc.PointerKind = kind
	hc.PointerID = id
	hc.PointerRect = rect
	hc.SeenThisFrame = true
	clearClickSuppression(hc)

	// 回到同一行（含退场前半程折返）：立即取消退场与其它待开定时，无缝恢复稳态展示。
	if hc.ShownKind == kind && hc.ShownID == id {
		a.host.cancelHoverTimers()
		hc.LeaveGen++
		hc.HoverGen++
		prevRect := hc.ShownRect
		hc.Leaving = false
		hc.LeaveSince = time.Time{}
		leavingSig.Set(false)
		hc.ShownRect = rect
		hc.HoverKind = kind
		hc.HoverID = id
		hc.HoverRect = rect
		if prevRect != rect {
			a.app.MainWindow().SyncHoverCardSignals()
		}
		return
	}

	if hc.HoverKind != kind || hc.HoverID != id {
		a.host.cancelHoverOpen()
		hc.HoverGen++
		expectedGen := hc.HoverGen
		hc.HoverKind = kind
		hc.HoverID = id
		hc.HoverRect = rect
		hc.HoverSince = now

		delay := hoverCardOpenDelay
		if hc.ShownKind != state.HoverCardNone {
			delay = hoverCardRelayDelay
		}
		if c != nil {
			expectedKind, expectedID := kind, id
			a.host.hoverOpenCancel = c.After(delay, func() {
				a.host.hoverOpenCancel = nil
				cur := &a.app.SessionList.HoverCard
				if cur.HoverGen != expectedGen || cur.HoverKind != expectedKind || cur.HoverID != expectedID {
					return
				}
				if a.hasHoverCardBlocker() || !a.isWindowFocused() {
					a.host.cancelHoverTimers()
					a.app.DismissSidebarHoverCard()
					return
				}
				a.showHoverCardNow(expectedKind, expectedID, cur.HoverRect, leavingSig)
			})
		}
		return
	}
	hc.HoverRect = rect
}

func (a *view) leaveSidebarHoverCard(kind state.SidebarHoverCardKind, id string) {
	hc := &a.app.SessionList.HoverCard
	if hc.PointerKind == kind && hc.PointerID == id {
		hc.PointerKind = state.HoverCardNone
		hc.PointerID = ""
		hc.PointerRect = ui.Rect{}
	}
	if hc.ClickSuppressedKind == kind && hc.ClickSuppressedID == id {
		clearClickSuppression(hc)
	}
	if hc.HoverKind == kind && hc.HoverID == id {
		a.host.cancelHoverOpen()
		hc.HoverGen++
		hc.HoverKind = state.HoverCardNone
		hc.HoverID = ""
		hc.HoverRect = ui.Rect{}
		hc.HoverSince = time.Time{}
		hc.SeenThisFrame = false
	}
	if hc.ShownKind != kind || hc.ShownID != id {
		return
	}
	c := ui.Current()
	now := hoverCardNow(c)
	_, leavingSig := ensureHoverCardSignals(hc)
	a.beginHoverCardLeave(c, now, leavingSig, HoverCardLeaveDuration)
}

func (a *view) pressSidebarHoverCard(kind state.SidebarHoverCardKind, id string, hasPt bool, pt ui.Point) {
	c := ui.Current()
	now := hoverCardNow(c)
	hc := &a.app.SessionList.HoverCard
	_, leavingSig := ensureHoverCardSignals(hc)

	a.host.cancelHoverOpen()
	hc.HoverGen++
	hc.HoverKind = state.HoverCardNone
	hc.HoverID = ""
	hc.HoverRect = ui.Rect{}
	hc.HoverSince = time.Time{}
	hc.SeenThisFrame = false

	sameRow := hc.ClickSuppressedKind == kind && hc.ClickSuppressedID == id
	hc.ClickSuppressedKind = kind
	hc.ClickSuppressedID = id
	hc.ClickSuppressedAt = now
	if hasPt {
		hc.ClickPressPoint = pt
		hc.HasClickPressPoint = true
	} else if !sameRow {
		hc.ClickPressPoint = ui.Point{}
		hc.HasClickPressPoint = false
	}

	if hc.ShownKind != state.HoverCardNone {
		a.beginHoverCardLeave(c, now, leavingSig, hoverCardPressLeaveDuration)
	}
}

func (a *view) moveSidebarHoverCard(kind state.SidebarHoverCardKind, id string, rect ui.Rect, pt ui.Point) {
	if id == "" || a.isSidebarDragging() {
		return
	}
	hc := &a.app.SessionList.HoverCard
	if hc.ShownKind == kind && hc.ShownID == id && !hc.Leaving {
		return
	}
	if hc.HoverKind == kind && hc.HoverID == id {
		return
	}
	if a.hasHoverCardBlocker() || !a.isWindowFocused() {
		return
	}
	c := ui.Current()
	now := hoverCardNow(c)
	if hc.ClickSuppressedKind == kind && hc.ClickSuppressedID == id {
		if now.Sub(hc.ClickSuppressedAt) < hoverCardClickCooldown {
			return
		}
		if hc.HasClickPressPoint {
			movedX := float32(math.Abs(float64(pt.X - hc.ClickPressPoint.X)))
			movedY := float32(math.Abs(float64(pt.Y - hc.ClickPressPoint.Y)))
			if movedX < hoverCardWakeMoveThreshold && movedY < hoverCardWakeMoveThreshold {
				return
			}
		}
		clearClickSuppression(hc)
	}
	a.trackSidebarHoverCard(kind, id, rect)
}

// buildSidebarHoverCard 订阅悬停卡状态、窗口活跃态与侧栏滚动，以按类型原地保活的单卡节点在 Overlay 中渲染会话/项目悬停卡。
func (a *view) buildSidebarHoverCard(topInset float32) {
	c := ui.Current()
	r := theme.Reader()
	measuredH, leavingSig := ensureHoverCardSignals(&a.app.SessionList.HoverCard)
	ui.OnCleanup(func() {
		a.host.cancelHoverTimers()
		a.app.SessionList.HoverCard.CancelLoad()
	})

	sbScroll := kit.EnsureScroll(&a.app.SidebarScroll)
	drScroll := kit.EnsureScroll(&a.app.SidebarDrawerScroll)
	type scrollPos struct{ mainY, drawerY float32 }
	firstScroll := true
	ui.Watch(func() scrollPos {
		return scrollPos{mainY: sbScroll.Y(), drawerY: drScroll.Y()}
	}, func(cur, prev scrollPos) {
		hc := &a.app.SessionList.HoverCard
		hc.LastScrollY = cur.mainY
		hc.LastDrawerScrollY = cur.drawerY
		if firstScroll {
			firstScroll = false
			return
		}
		if cur == prev {
			return
		}
		if hc.ShownKind != state.HoverCardNone || hc.HoverKind != state.HoverCardNone {
			a.host.cancelHoverTimers()
			a.app.DismissSidebarHoverCard()
		}
	})

	win := a.app.MainWindow()
	ovSig := win.OverlaySignals()
	win.WatchOverlaysDomainBridge()
	winActive := c.WindowActive()
	blockedMemo := ui.NewMemo(func() bool {
		_ = ovSig.AnyPanePopoverOpen.Get()
		_ = ovSig.CmdKOpen.Get()
		_ = ovSig.FullAccessConfirm.Get()
		_ = ovSig.RevertConfirm.Get()
		_ = ovSig.RetryConfirm.Get()
		_ = ovSig.StorageConfirmOpen.Get()
		_ = ovSig.TerminalCloseConfirm.Get()
		_ = ovSig.TerminalRename.Get()
		_ = ovSig.FilesConfirmOpen.Get()
		_ = ovSig.ModelSwitchConfirm.Get()
		_ = ovSig.WorkflowRevertOpen.Get()
		_ = ovSig.WorkflowUndoOpen.Get()
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		active := winActive.Get()
		if !a.isWindowFocused() {
			active = false
		}
		return !active || a.hasHoverCardBlocker()
	})
	firstGuard := true
	ui.Watch(blockedMemo.Get, func(blocked, _ bool) {
		if firstGuard {
			firstGuard = false
			return
		}
		if !blocked {
			return
		}
		hc := &a.app.SessionList.HoverCard
		if hc.ShownKind != state.HoverCardNone || hc.HoverKind != state.HoverCardNone {
			a.host.cancelHoverTimers()
			a.app.DismissSidebarHoverCard()
		}
	})

	ui.DynamicOn(func() state.SidebarHoverCardKind {
		if blockedMemo.Get() {
			return state.HoverCardNone
		}
		kind := ovSig.HoverCardKind.Get()
		shownID := ovSig.HoverCardID.Get()
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		if kind == state.HoverCardNone || shownID == "" {
			return state.HoverCardNone
		}
		switch kind {
		case state.HoverCardSession:
			if summary, ok := a.app.FindSession(shownID); !ok || summary.Archived {
				return state.HoverCardNone
			}
		case state.HoverCardProject:
			if proj, _ := a.app.FindProject(shownID); proj == nil {
				return state.HoverCardNone
			}
		default:
			return state.HoverCardNone
		}
		return kind
	}, func(kind state.SidebarHoverCardKind) {
		switch kind {
		case state.HoverCardSession:
			a.buildSessionHoverCard(measuredH, leavingSig, topInset, r)
		case state.HoverCardProject:
			a.buildProjectHoverCard(measuredH, leavingSig, topInset, r)
		}
	})
}

func (a *view) estimateCurrentSessionCardHeight() float32 {
	hc := &a.app.SessionList.HoverCard
	summary, ok := a.app.FindSession(hc.ShownID)
	if !ok {
		return sessionCardDefaultHeight
	}
	projectName := a.resolveSessionCardProjectName(summary)
	hasSummaryLine := false
	if cached, okC := hc.StatsCache[summary.ID]; okC && cached.Loaded {
		hasSummaryLine = cached.Stats.Turns > 0 || cached.Stats.Steps > 0 || sessionFreshTokens(cached.Stats) > 0
	} else if summary.MessageCount > 0 {
		hasSummaryLine = true
	}
	return estimateSessionCardHeight(summary.Title, projectName != "", hasSummaryLine)
}

func (a *view) buildSessionHoverCard(
	measuredH *ui.Signal[float32],
	leavingSig *ui.Signal[bool],
	topInset float32,
	r ui.Reader[theme.Palette],
) {
	c := ui.Current()
	winSize := c.Size()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	reducedFn := func() bool { return a.app.ReduceMotion() || theme.ReducedOf(r)() }

	ovSig := a.app.MainWindow().OverlaySignals()
	localMeasuredH := ui.NewSignal[float32](0)
	measuredForID := ""
	effectiveHeight := func() float32 {
		curID := ovSig.HoverCardID.Get()
		if h := localMeasuredH.Get(); h > 0 && measuredForID == curID {
			return h
		}
		return a.estimateCurrentSessionCardHeight()
	}

	ui.Overlay(func() {
		card := ui.Column().Key("sidebar-session-card").Style(
			s.Position(s.Absolute),
			s.Left(func() s.Length {
				rect := ovSig.HoverCardRect.Get()
				ws := winSize.Get()
				h := effectiveHeight()
				x, _ := computeHoverCardPosition(rect, sessionCardWidth, h, ws.Width, ws.Height, topInset)
				return s.Px(x)
			}),
			s.Top(func() s.Length {
				rect := ovSig.HoverCardRect.Get()
				ws := winSize.Get()
				h := effectiveHeight()
				_, y := computeHoverCardPosition(rect, sessionCardWidth, h, ws.Width, ws.Height, topInset)
				return s.Px(y)
			}),
			s.Width(sessionCardWidth), s.BorderWidth(1), s.Overflow(s.Clip),
			s.Opacity(func() float32 {
				if leavingSig.Get() {
					return 0
				}
				return 1
			}),
			s.X(func() float32 {
				if leavingSig.Get() && !reducedFn() {
					return -3
				}
				return 0
			}),
			s.Y(func() float32 {
				if leavingSig.Get() && !reducedFn() {
					return 1
				}
				return 0
			}),
			s.Dynamic(func() s.Attr {
				if reducedFn() {
					return ui.Animate(nil)
				}
				return theme.MotionAttr(hoverCardEnterTransition())
			}),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Float), s.BorderColor(cur.LineFloat))
			}),
		).IgnoreInput(true)
		kit.ApplyPopoverShadow(card)

		cardSz := card.Size()
		ui.Watch(cardSz.Get, func(sz, _ ui.Size) {
			if sz.Height <= 0 {
				return
			}
			hc := &a.app.SessionList.HoverCard
			measuredForID = hc.ShownID
			hc.MeasuredH = sz.Height
			if localMeasuredH.Peek() != sz.Height {
				localMeasuredH.Set(sz.Height)
			}
			if measuredH.Peek() != sz.Height {
				measuredH.Set(sz.Height)
			}
		})

		card.Children(func() {
			ui.DynamicOn(func() sessionCardContentKey {
				sid := ovSig.HoverCardID.Get()
				_ = ovSig.HoverCardStatsRev.Get()
				_ = a.app.Signals.Watch(kit.DomainSidebar)
				summary, ok := a.app.FindSession(sid)
				if !ok {
					return sessionCardContentKey{}
				}
				stats, spend, hasSpend, loaded := a.ensureSessionCardStats(summary)
				var allProviders []llm.ProviderConfig
				if a.host.AllDisplayProviders != nil {
					allProviders = a.host.AllDisplayProviders()
				}
				return sessionCardContentKey{
					sessionID:  summary.ID,
					locale:     c.Locale(),
					title:      summary.Title,
					updatedAt:  summary.UpdatedAt,
					projectID:  summary.ProjectID,
					cwd:        summary.CWD,
					projectStr: a.resolveSessionCardProjectName(summary),
					loaded:     loaded,
					turns:      stats.Turns,
					steps:      stats.Steps,
					tokens:     sessionFreshTokens(stats),
					costStr:    resolveSessionCardPositiveCost(stats, spend, hasSpend, allProviders),
				}
			}, func(k sessionCardContentKey) {
				if k.sessionID == "" {
					return
				}
				summary, ok := a.app.FindSession(k.sessionID)
				if !ok {
					return
				}
				a.renderSessionHoverCardBody(summary, c.Now(), locales.In(k.locale), ink, inkMuted, inkFaint)
			})
		})
	})
}
