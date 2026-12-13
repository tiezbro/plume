// sidebar_show_more.go 实现项目内会话分页状态（「展开显示（N）」与「收起」）及三种形态的翻页行渲染。
package projects

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const sidebarSessionPage = 5

func (a *view) projectShownCount(projectID string) int {
	if a.sessionList.ShownByProject == nil {
		return sidebarSessionPage
	}
	if n := a.sessionList.ShownByProject[projectID]; n > sidebarSessionPage {
		return n
	}
	return sidebarSessionPage
}

func (a *view) expandProjectSessions(projectID string) {
	if a.sessionList.ShownByProject == nil {
		a.sessionList.ShownByProject = map[string]int{}
	}
	a.sessionList.ShownByProject[projectID] = a.projectShownCount(projectID) + sidebarSessionPage
	a.signals.Notify(kit.DomainSidebar)
}

func (a *view) collapseProjectSessions(projectID string) {
	if a.sessionList.ShownByProject == nil {
		return
	}
	a.sessionList.ShownByProject[projectID] = sidebarSessionPage
	a.signals.Notify(kit.DomainSidebar)
}

// buildProjectShowMore 对齐旧版 ProjectList.tsx 的 ShowMore：
// 只有文字、不铺底色、悬停字色加深一档；通过响应式颜色消除 hover ui.Dynamic，三种形态使用独立 key 防止悬停态串位。
func (a *view) buildProjectShowMore(
	keyPrefix string,
	hidden int,
	canCollapse, reduced bool,
	onShowMore, onCollapse func(),
) {
	controlCursor := theme.ControlCursor()

	if hidden <= 0 && !canCollapse {
		return
	}
	r := theme.Reader()
	moreText := func() string { return locales.ShowMoreExpand(hidden) }
	rollKey := fmt.Sprintf("%d", hidden)
	collapseText := locales.CommonCollapse
	linkStyle := func(smallRadius bool) s.Attr {
		return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			rad := cur.RBtn
			if smallRadius {
				rad = cur.RSM
			}
			return s.Of(s.Radius(rad), s.TextColor(cur.InkFaint), s.Hover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
		})
	}

	renderMoreContent := func(hovered *ui.Signal[bool]) {
		fg := func() s.Color {
			cur := r.Get()
			if hovered.Get() {
				return cur.InkMuted
			}
			return cur.InkFaint
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.ChevronDown).Style(s.Width(12), s.Height(12))
			})
			anim.PlumeRollText(keyPrefix+"-more-roll", rollKey, moreText, 13, fg, fg, false, reduced || r.Peek().Reduced)
		})
	}

	if hidden > 0 && !canCollapse {
		hov := ui.NewSignal(false)
		btn := ui.ButtonBase().Key(keyPrefix+"-more").Style(
			s.Width(s.Fill), s.Height(32), s.Padding(0, 8, 0, 10), s.Cursor(theme.ControlCursor()), linkStyle(false),
		).Label(moreText)
		btn.OnHover(func(in bool) { hov.Set(in) })
		btn.Children(func() { renderMoreContent(hov) })
		btn.OnClick(onShowMore)
		return
	}

	if hidden <= 0 {
		btn := ui.ButtonBase().Key(keyPrefix+"-collapse").Style(
			s.Width(s.Fill), s.Height(32), s.Padding(0, 8, 0, 10), s.Cursor(theme.ControlCursor()), linkStyle(false),
		).Label(collapseText)
		btn.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.ChevronUp).Style(s.Width(12), s.Height(12))
				})
				ui.Text(collapseText).Style(s.FontSize(13), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		})
		btn.OnClick(onCollapse)
		return
	}

	ui.Row().Key(keyPrefix+"-split").Style(s.Width(s.Fill), s.Height(32), s.Gap(4), s.Align(s.Center)).Children(func() {
		hov := ui.NewSignal(false)
		moreBtn := ui.ButtonBase().Key(keyPrefix+"-split-more").Style(
			s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 6, 0, 10), s.Cursor(controlCursor), linkStyle(false),
		).Label(moreText)
		moreBtn.OnHover(func(in bool) { hov.Set(in) })
		moreBtn.Children(func() { renderMoreContent(hov) })
		moreBtn.OnClick(onShowMore)

		colBtn := ui.ButtonBase().Key(keyPrefix+"-split-collapse").Style(
			s.NoShrink(true), s.Height(32), s.Padding(0, 6), s.Cursor(controlCursor), linkStyle(true),
		).Label(collapseText)
		colBtn.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Icon(icons.ChevronUp).Style(s.Width(12), s.Height(12))
				ui.Text(collapseText).Style(s.FontSize(13), s.SingleLine(true))
			})
		})
		colBtn.OnClick(onCollapse)
	})
}

type carriedPillKey struct {
	active    bool
	isProject bool
	title     string
}

// buildSidebarCarriedPill 在拖拽侧栏项目或会话时挂载单次 Overlay，并经独立 DragY 信号实时平滑跟随指针。
func (a *view) buildSidebarCarriedPill() {
	r := theme.Reader()
	winSize := ui.Current().Size()
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	projDragY := sidebarsess.EnsureDragY(&a.sessionList.ProjDrag.DragY, 0)
	sessDragY := sidebarsess.EnsureDragY(&a.sessionList.SessDrag.DragY, 0)

	ui.DynamicOn(func() carriedPillKey {
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainSidebar)
		switch {
		case a.sessionList.ProjDrag.Started && a.sessionList.ProjDrag.Title != "":
			return carriedPillKey{active: true, isProject: true, title: a.sessionList.ProjDrag.Title}
		case a.sessionList.SessDrag.Started && a.sessionList.SessDrag.Title != "":
			return carriedPillKey{active: true, isProject: false, title: a.sessionList.SessDrag.Title}
		default:
			return carriedPillKey{}
		}
	}, func(k carriedPillKey) {
		if !k.active {
			return
		}
		dragY := sessDragY
		ic := icons.MessageSquare
		if k.isProject {
			dragY = projDragY
			ic = icons.Folder
		}
		readPos := func() (float32, float32) {
			py := dragY.Get()
			px := a.sessionList.SessDrag.PointerX
			if k.isProject {
				px = a.sessionList.ProjDrag.PointerX
			}
			ws := winSize.Get()
			x, y := px+12, py+12
			if ws.Width > 0 {
				x = min(max(float32(8), x), max(float32(8), ws.Width-208))
			}
			if ws.Height > 0 {
				y = min(max(float32(8), y), max(float32(8), ws.Height-40))
			}
			return x, y
		}
		ui.Overlay(func() {
			pill := ui.Row().Key("sidebar-carried-pill").Style(
				s.Position(s.Absolute),
				s.Left(func() s.Length {
					x, _ := readPos()
					return s.Px(x)
				}),
				s.Top(func() s.Length {
					_, y := readPos()
					return s.Px(y)
				}),
				s.MaxWidth(200), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Float), s.BorderColor(cur.LineSoft))
				}),
			).IgnoreInput(true)
			kit.ApplyPopoverShadow(pill)
			pill.Children(func() {
				ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(accent), s.NoShrink(true))
				ui.Text(k.title).Style(s.FontSize(13), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			})
		})
	})
}
