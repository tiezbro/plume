// sidebar_project_card.go 渲染侧栏项目悬停详情卡与极简 2-3 行会话悬停详情卡内容，含临时工作区过滤与高度估算。
package sessions

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	projectCardMinWidth      = float32(220)
	projectCardMaxWidth      = float32(340)
	sessionCardDefaultHeight = float32(78)
	tempChatWorkspacePrefix  = "chat-"
)

func computeHoverCardPosition(anchor ui.Rect, cardW, cardH, winW, winH, topInset float32) (x, y float32) {
	right := anchor.X + anchor.W + HoverCardGap
	left := right
	if winW > 0 && right+cardW > winW-HoverCardGap {
		left = anchor.X - HoverCardGap - cardW
	}
	x = max(HoverCardGap, left)
	minTop := max(HoverCardGap, topInset+HoverCardGap)
	desired := max(minTop, anchor.Y-6)
	if winH > 0 && cardH > 0 {
		maxTop := max(minTop, winH-cardH-HoverCardGap)
		y = min(desired, maxTop)
	} else {
		y = desired
	}
	return x, y
}

func hoverCardEnterTransition() motion.Spec {
	return motion.Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: HoverCardLeaveDuration, Ease: motion.EaseOutStrong},
			Opacity:   true,
			Pose:      true,
			Position:  true,
		},
		Enter:    s.Of(s.X(-4), s.Y(2), s.Opacity(0)),
		HasEnter: true,
	}
}

// estimateSessionCardHeight 按极简 2-3 行会话卡片排版精准估算首帧高度，消除假高度 224 导致的底部垂直跳动。
func estimateSessionCardHeight(title string, hasProject, hasSummary bool) float32 {
	// 上下内边距 20px + 上下边框 2px + 首行标题约 19px。
	h := float32(42)
	if utf8.RuneCountInString(strings.TrimSpace(title)) > 14 {
		h += 19
	}
	if hasProject {
		h += 22
	}
	if hasSummary {
		h += 22
	}
	return h
}

func isTempChatWorkspaceDirName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(trimmed), tempChatWorkspacePrefix)
}

func (a *view) isTempChatWorkspacePath(dir string) bool {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return false
	}
	if a != nil && a.app.IsChatWorkspacePath(trimmed) {
		return true
	}
	return isTempChatWorkspaceDirName(cardFolderName(trimmed))
}

// resolveSessionCardProjectName 仅返回会话绑定的真实已注册项目名；
// 散聊或 chat-* 临时工作区目录一律返回空字符串，整行隐藏且绝不泄露临时目录 UUID。
func (a *view) resolveSessionCardProjectName(summary session.Summary) string {
	if summary.ProjectID != "" {
		if proj, _ := a.app.FindProject(summary.ProjectID); proj != nil {
			name := strings.TrimSpace(proj.Name)
			if name != "" && !a.isTempChatWorkspacePath(proj.Path) && !isTempChatWorkspaceDirName(name) {
				return name
			}
		}
	}
	if summary.CWD != "" && !a.isTempChatWorkspacePath(summary.CWD) {
		if proj, _ := a.app.FindProjectByPath(summary.CWD); proj != nil {
			name := strings.TrimSpace(proj.Name)
			if name != "" && !a.isTempChatWorkspacePath(proj.Path) && !isTempChatWorkspaceDirName(name) {
				return name
			}
		}
	}
	return ""
}

// formatSessionCardSummaryLine 拼接极简单行轻量摘要：轮步 · tokens（仅当存在真实正费用时末尾轻带价格）。
func formatSessionCardSummaryLine(
	stats session.Stats,
	spend session.SpendSummary,
	hasSpend bool,
	loaded bool,
	providers []llm.ProviderConfig,
	m locales.Messages,
) string {
	if !loaded {
		return ""
	}
	parts := make([]string, 0, 3)
	if stats.Turns > 0 || stats.Steps > 0 {
		parts = append(parts, m.SessionCardTurnsSteps(stats.Turns, stats.Steps))
	}
	if tokens := sessionFreshTokens(stats); tokens > 0 {
		parts = append(parts, fmt.Sprintf("%s %s", FormatCardTokens(tokens), m.SessionCardTokens()))
	}
	if costStr := resolveSessionCardPositiveCost(stats, spend, hasSpend, providers); costStr != "" {
		parts = append(parts, costStr)
	}
	return strings.Join(parts, " · ")
}

func uniqueProjectFolders(proj project.Project) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(proj.Folders)+1)
	add := func(dir string) {
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, dir)
	}
	add(proj.Path)
	for _, f := range proj.Folders {
		add(f)
	}
	return out
}

// buildProjectHoverCard 渲染项目悬停卡（项目名、会话数与全部源文件夹路径），按项目类型原地保活并平滑跨行接力。
func (a *view) buildProjectHoverCard(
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

	localMeasuredH := ui.NewSignal[float32](0)
	measuredForID := ""
	effectiveHeight := func() float32 {
		curID := a.app.SessionList.HoverCard.ShownID
		if h := localMeasuredH.Get(); h > 0 && measuredForID == curID {
			return h
		}
		if proj, _ := a.app.FindProject(curID); proj != nil {
			return float32(72 + len(uniqueProjectFolders(*proj))*20)
		}
		return 92
	}

	ovSig := a.app.MainWindow().OverlaySignals()
	ui.Overlay(func() {
		card := ui.Column().Key("sidebar-project-card").Style(
			s.Position(s.Absolute),
			s.Left(func() s.Length {
				rect := ovSig.HoverCardRect.Get()
				_ = ovSig.HoverCardID.Get()
				ws := winSize.Get()
				h := effectiveHeight()
				x, _ := computeHoverCardPosition(rect, projectCardMaxWidth, h, ws.Width, ws.Height, topInset)
				return s.Px(x)
			}),
			s.Top(func() s.Length {
				rect := ovSig.HoverCardRect.Get()
				_ = ovSig.HoverCardID.Get()
				ws := winSize.Get()
				h := effectiveHeight()
				_, y := computeHoverCardPosition(rect, projectCardMaxWidth, h, ws.Width, ws.Height, topInset)
				return s.Px(y)
			}),
			s.MinWidth(projectCardMinWidth), s.MaxWidth(projectCardMaxWidth),
			s.Padding(10, 12), s.BorderWidth(1), s.Overflow(s.Clip),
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
			type projectCardKey struct {
				projectID string
				locale    string
				name      string
				chats     int
				folders   string
			}
			ui.DynamicOn(func() projectCardKey {
				pid := ovSig.HoverCardID.Get()
				_ = a.app.Signals.Watch(kit.DomainSidebar)
				pr, _ := a.app.FindProject(pid)
				if pr == nil {
					return projectCardKey{}
				}
				groups := a.sidebarGroups()
				return projectCardKey{
					projectID: pid,
					locale:    c.Locale(),
					name:      pr.Name,
					chats:     len(groups.ByProject[pid]),
					folders:   strings.Join(uniqueProjectFolders(*pr), "\x00"),
				}
			}, func(k projectCardKey) {
				if k.projectID == "" {
					return
				}
				pr, _ := a.app.FindProject(k.projectID)
				if pr == nil {
					return
				}
				m := locales.In(k.locale)
				folders := uniqueProjectFolders(*pr)
				ui.Text(pr.Name).Style(s.FontSize(14), s.TextColor(ink), s.SingleLine(true))
				ui.Row().Style(s.Margin(4, 0, 0, 0), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.MessageSquare).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Text(m.ProjectCardChats(k.chats)).Style(s.FontSize(13), s.TextColor(inkMuted), s.SingleLine(true))
				})
				if len(folders) > 0 {
					ui.Column().Style(s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.Gap(4)).Children(func() {
						for _, dir := range folders {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
								ui.Box().Style(s.Padding(3, 0, 0, 0), s.NoShrink(true)).Children(func() {
									ui.Icon(icons.Folder).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint))
								})
								ui.Text(dir).Style(s.FontSize(13), s.LineHeight(1.35), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0))
							})
						}
					})
				}
			})
		})
	})
}

func (a *view) renderSessionHoverCardBody(
	summary session.Summary,
	now time.Time,
	m locales.Messages,
	ink, inkMuted, inkFaint func() s.Color,
) {
	stats, spend, hasSpend, loaded := a.ensureSessionCardStats(summary)
	title := summary.Title
	if title == "" {
		title = m.TrayNewSessionFallback()
	}
	projectName := a.resolveSessionCardProjectName(summary)
	var allProviders []llm.ProviderConfig
	if a.host.AllDisplayProviders != nil {
		allProviders = a.host.AllDisplayProviders()
	}
	summaryLine := formatSessionCardSummaryLine(stats, spend, hasSpend, loaded, allProviders, m)

	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(5)).Children(func() {
		// 第 1 行：完整会话标题（最多 2 行优雅折行）+ 相对更新时间。
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
			ui.Text(title).Style(
				s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.LineHeight(1.35),
				s.TextColor(ink), s.MaxLines(2), s.Grow(1), s.MinWidth(0),
			)
			if summary.UpdatedAt > 0 {
				ui.Text(formatCardWhen(time.UnixMilli(summary.UpdatedAt), now, m)).Style(
					s.FontSize(11.5), s.Padding(1, 0, 0, 0), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
				)
			}
		})

		// 第 2 行（条件展示）：仅当绑定真实已注册项目且非 chat-* 临时工作区时展示。
		if projectName != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.Folder).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true))
				ui.Text(projectName).Style(s.FontSize(12), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		}

		// 第 3 行（条件展示）：单行极简轻量摘要（空统计时省略保持清爽）。
		if summaryLine != "" {
			ui.Text(summaryLine).Style(s.FontSize(12), s.TextColor(inkFaint), s.SingleLine(true))
		}
	})
}

func (a *view) buildGroupActivityMark(
	r ui.Reader[theme.Palette],
	mark GroupActivityMark,
	activeCount int,
	spinnerHeight float32,
	noShrink bool,
	reduced bool,
) bool {
	switch mark {
	case GroupMarkApproval:
		tip := func() string { return locales.SidebarGroupApproval(activeCount) }
		warnCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
		a.groupActivityDotLive(tip, warnCol)
		return true
	case GroupMarkRunning:
		tip := func() string { return locales.SidebarGroupRunning(activeCount) }
		attrs := []s.Attr{s.Width(14), s.Height(spinnerHeight), s.Justify(s.Center), s.Align(s.Center)}
		if noShrink {
			attrs = append(attrs, s.NoShrink(true))
		}
		accentCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
		ui.Box().Style(attrs...).Label(tip).Tooltip(tip).Children(func() {
			anim.DrawActionSpinner(14, accentCol, reduced || r.Peek().Reduced)
		})
		return true
	case groupMarkFailed:
		dangerCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
		a.groupActivityDotLive(locales.SidebarStatusFailedUnread, dangerCol)
		return true
	case groupMarkDone:
		okCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })
		a.groupActivityDotLive(locales.SidebarStatusDoneUnread, okCol)
		return true
	default:
		return false
	}
}

func (a *view) buildGroupActivity(sessions []session.Summary, count int, countColor s.Color) {
	r := theme.Reader()
	mark, activeCount := a.groupActivityOf(sessions)
	if a.buildGroupActivityMark(r, mark, activeCount, 14, false, a.app.ReduceMotion()) {
		return
	}
	if count > 0 {
		col := countColor
		initInkFaint := r.Peek().InkFaint
		ui.Text(fmt.Sprintf("%d", count)).Style(s.FontSize(12), s.TextColor(func() s.Color {
			cur := r.Get()
			if col == (s.Color{}) || col == initInkFaint {
				return cur.InkFaint
			}
			return col
		}), s.SingleLine(true))
	}
}

func (a *view) groupActivityDotLive(tip func() string, col func() s.Color) {
	ui.Box().Style(s.Width(14), s.Height(14), s.Justify(s.Center), s.Align(s.Center)).Label(tip).Tooltip(tip).Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true), s.Background(col))
	})
}
