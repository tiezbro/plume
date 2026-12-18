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
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const sidebarSessionPage = 5

func (a *view) projectShownCount(projectID string) int {
	if a.app.SessionList.ShownByProject == nil {
		return sidebarSessionPage
	}
	if n := a.app.SessionList.ShownByProject[projectID]; n > sidebarSessionPage {
		return n
	}
	return sidebarSessionPage
}

func (a *view) expandProjectSessions(projectID string) {
	if a.app.SessionList.ShownByProject == nil {
		a.app.SessionList.ShownByProject = map[string]int{}
	}
	a.app.SessionList.ShownByProject[projectID] = a.projectShownCount(projectID) + sidebarSessionPage
	a.app.Signals.Notify(kit.DomainSidebar)
}

func (a *view) collapseProjectSessions(projectID string) {
	if a.app.SessionList.ShownByProject == nil {
		return
	}
	a.app.SessionList.ShownByProject[projectID] = sidebarSessionPage
	a.app.Signals.Notify(kit.DomainSidebar)
}

// buildProjectShowMore 对齐旧版 ProjectList.tsx 的 ShowMore：
// 只有文字、不铺底色、悬停字色加深一档；通过响应式颜色消除 hover ui.Dynamic，三种形态使用独立 key 防止悬停态串位。
func (a *view) buildProjectShowMore(
	keyPrefix string,
	hidden int,
	canCollapse, reduced bool,
	onShowMore, onCollapse func(),
) {
	if hidden <= 0 && !canCollapse {
		return
	}
	r := theme.Reader()
	moreText := func() string { return locales.ShowMoreExpand(hidden) }
	rollKey := fmt.Sprintf("%d", hidden)
	collapseText := locales.CommonCollapse
	linkStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.TextColor(cur.InkFaint), s.Hover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
	})

	renderMoreContent := func(hovered func() bool) {
		fg := func() s.Color {
			cur := r.Get()
			if hovered() {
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
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        keyPrefix + "-more",
			Label:      moreText,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			FillWidth:  true,
			Height:     32,
			Padding:    s.Padding(0, 8, 0, 10),
			ExtraStyle: []s.Attr{linkStyle},
			OnClick:    onShowMore,
			Children:   func(st primitive.InteractiveState) { renderMoreContent(st.Hovered) },
		})
		return
	}

	if hidden <= 0 {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        keyPrefix + "-collapse",
			Label:      collapseText,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			FillWidth:  true,
			Height:     32,
			Padding:    s.Padding(0, 8, 0, 10),
			ExtraStyle: []s.Attr{linkStyle},
			OnClick:    onCollapse,
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.ChevronUp).Style(s.Width(12), s.Height(12))
					})
					ui.Text(collapseText).Style(s.FontSize(13), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
			},
		})
		return
	}

	ui.Row().Key(keyPrefix+"-split").Style(s.Width(s.Fill), s.Height(32), s.Gap(4), s.Align(s.Center)).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        keyPrefix + "-split-more",
			Label:      moreText,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			Height:     32,
			Padding:    s.Padding(0, 6, 0, 10),
			ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0), linkStyle},
			OnClick:    onShowMore,
			Children:   func(st primitive.InteractiveState) { renderMoreContent(st.Hovered) },
		})

		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        keyPrefix + "-split-collapse",
			Label:      collapseText,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusSM,
			Height:     32,
			ShrinkZero: true,
			Padding:    s.Padding(0, 6),
			ExtraStyle: []s.Attr{linkStyle},
			OnClick:    onCollapse,
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Icon(icons.ChevronUp).Style(s.Width(12), s.Height(12))
					ui.Text(collapseText).Style(s.FontSize(13), s.SingleLine(true))
				})
			},
		})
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
	projDragY := sidebarsess.EnsureDragY(&a.app.SessionList.ProjDrag.DragY, 0)
	sessDragY := sidebarsess.EnsureDragY(&a.app.SessionList.SessDrag.DragY, 0)

	ui.DynamicOn(func() carriedPillKey {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		switch {
		case a.app.SessionList.ProjDrag.Started && a.app.SessionList.ProjDrag.Title != "":
			return carriedPillKey{active: true, isProject: true, title: a.app.SessionList.ProjDrag.Title}
		case a.app.SessionList.SessDrag.Started && a.app.SessionList.SessDrag.Title != "":
			return carriedPillKey{active: true, isProject: false, title: a.app.SessionList.SessDrag.Title}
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
			px := a.app.SessionList.SessDrag.PointerX
			if k.isProject {
				px = a.app.SessionList.ProjDrag.PointerX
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
