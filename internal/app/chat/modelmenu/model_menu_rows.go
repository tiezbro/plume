// model_menu_rows.go 渲染模型菜单虚拟列表可见行、分组折叠头及可收藏单条模型行（MyGo 1.0 Retained Mode）。
package modelmenu

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout/viewport"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// visibleRowRef 仅保留 ui.For 复用子树所需的稳定行身份（不含 flatIdx/sectionCount/topGap 等易变字段），
// 确保折叠上方分组或搜索过滤时下方行零重建，易变字段在行内按 key 响应式查询。
type visibleRowRef struct {
	key        string
	isHead     bool
	foldable   bool
	sectionKey string
	modelIndex int
}

type visibleMenuRowData struct {
	sectionTitle string
	sectionCount int
	modelID      string
	modelName    string
	displayLabel string
	window       string
	brand        kit.ModelBrand
	flatIdx      int
	topGap       float32
	shortcut     int
}

type visibleMenuWindow struct {
	topSpacer    float32
	bottomSpacer float32
	refs         []visibleRowRef
	byKey        map[string]visibleMenuRowData
}

func sameVisibleMenuWindow(a, b visibleMenuWindow) bool {
	if a.topSpacer != b.topSpacer || a.bottomSpacer != b.bottomSpacer || len(a.refs) != len(b.refs) {
		return false
	}
	for i := range a.refs {
		if a.refs[i] != b.refs[i] {
			return false
		}
		if a.byKey[a.refs[i].key] != b.byKey[b.refs[i].key] {
			return false
		}
	}
	return true
}

type menuSnapshot struct {
	sections    []modelMenuSection
	layout      modelMenuLayout
	selectedIdx int
	clashes     map[string]bool
	query       string
}

type menuRenderCtx struct {
	a           *view
	ps          *state.PaneScope
	paneSig     *state.PaneReactiveSignals
	pal         ui.Reader[theme.Palette]
	readRed     func() bool
	readMsgs    func() locales.Messages
	targetPane  *state.ChatPane
	searchable  bool
	querySig    *ui.Signal[string]
	keyedSig    *ui.Signal[bool]
	collapseRev *ui.Signal[int]
	snapMemo    *ui.Memo[menuSnapshot]
	windowMemo  *ui.Memo[visibleMenuWindow]
	activeSel   *ui.Selector[int]
	pointerGate *overlay.PointerHoverGate
	onRowHover  func(flatIdx int)
	chooseModel func(modelIndex int)
}

func buildVisibleMenuWindow(a *view, ps *state.PaneScope, snap menuSnapshot, searchable bool, scrollY, viewH float32) visibleMenuWindow {
	search := a.ensureModelMenuCacheFor(ps).Search
	items := snap.layout.items
	if len(items) == 0 {
		return visibleMenuWindow{}
	}
	clampedY := viewport.ClampScrollY(scrollY, snap.layout.totalH, viewH)
	bounds := func(i int) (float32, float32) {
		return items[i].top, items[i].top + items[i].height
	}
	startIdx, endIdx := viewport.VisibleRange(
		len(items),
		bounds,
		clampedY,
		max(viewH, modelMenuRowHeight),
		modelMenuOverscan,
	)
	if startIdx >= endIdx {
		return visibleMenuWindow{topSpacer: snap.layout.totalH}
	}
	n := endIdx - startIdx
	refs := make([]visibleRowRef, 0, n)
	byKey := make(map[string]visibleMenuRowData, n)
	models := a.models()
	for i := startIdx; i < endIdx; i++ {
		item := items[i]
		sec := snap.sections[item.sectionIdx]
		if item.isHead {
			key := "model-section-" + sec.key
			refs = append(refs, visibleRowRef{
				key:        key,
				isHead:     true,
				foldable:   sec.foldable,
				sectionKey: sec.key,
			})
			byKey[key] = visibleMenuRowData{
				sectionTitle: sec.title,
				sectionCount: len(sec.models),
			}
			continue
		}
		topGap := item.topGap
		if i == startIdx {
			topGap = 0
		}
		shortcut := 0
		if !searchable && snap.query == "" && item.flatIdx < modelMenuShortcuts {
			shortcut = item.flatIdx + 1
		}
		model := models[item.modelIndex]
		displayLabel := model.Name
		if snap.clashes[search[item.modelIndex].LowerName] {
			displayLabel = model.Name + " · " + model.Provider
		}
		key := fmt.Sprintf("model-row-%s-%d", sec.key, item.modelIndex)
		refs = append(refs, visibleRowRef{
			key:        key,
			sectionKey: sec.key,
			modelIndex: item.modelIndex,
		})
		byKey[key] = visibleMenuRowData{
			modelID:      model.Id,
			modelName:    model.Name,
			displayLabel: displayLabel,
			window:       model.Window,
			brand:        search[item.modelIndex].Brand,
			flatIdx:      item.flatIdx,
			topGap:       topGap,
			shortcut:     shortcut,
		}
	}
	last := items[endIdx-1]
	return visibleMenuWindow{
		topSpacer:    items[startIdx].top,
		bottomSpacer: max(float32(0), snap.layout.totalH-(last.top+last.height)),
		refs:         refs,
		byKey:        byKey,
	}
}

// buildModelSectionHead 渲染收藏列表小标题或可折叠供应商分组头。
func buildModelSectionHead(rc *menuRenderCtx, ref visibleRowRef) {
	pal := rc.pal
	inkFaintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	rowData := ui.NewMemo(func() visibleMenuRowData {
		return rc.windowMemo.Get().byKey[ref.key]
	})
	countFn := func() string { return fmt.Sprintf("%d", rowData.Get().sectionCount) }
	if !ref.foldable {
		ui.Row().Key(ref.key).Style(
			s.Width(s.Fill), s.Height(modelMenuFavHeadHeight),
			s.Padding(2, 8, 0, 8), s.Gap(6), s.Align(s.Center),
		).Children(func() {
			ui.Icon(icons.StarFilled).Style(s.Width(10), s.Height(10), s.TextColor(inkFaintCol), s.NoShrink(true))
			ui.Text(func() string { return rowData.Get().sectionTitle }).Style(s.FontSize(12), s.TextColor(inkFaintCol))
			ui.Text(countFn).Style(s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.7) })), s.FontFeatures("tnum"))
		})
		return
	}

	openFn := func() bool {
		_ = rc.collapseRev.Get()
		return rc.querySig.Get() != "" || !rc.ps.ModelMenu.Collapsed[ref.sectionKey]
	}
	head := ui.ButtonBase().Key(ref.key).Group().Style(
		s.Width(s.Fill), s.Height(modelMenuSectionHeadHeight), s.Padding(0, 8), s.Gap(6),
		s.Align(s.Center), s.Cursor(theme.ControlCursor()), s.Background(s.Transparent),
		theme.HoverOf(pal),
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Hover(s.Background(cur.CardHover))
		}),
	).Expanded(openFn)

	groupHoverMuted := theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
		return s.GroupHover(s.TextColor(cur.InkMuted))
	})
	head.Children(func() {
		anim.RotatingChevron(openFn, 11, inkFaintCol, 0, ui.Untrack(rc.readRed)).Style(
			groupHoverMuted,
			theme.HoverOf(pal),
		)
		ui.Text(func() string { return rowData.Get().sectionTitle }).Style(
			s.FontSize(12), s.TextColor(inkFaintCol), groupHoverMuted,
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			theme.HoverOf(pal),
		)
		ui.Text(countFn).Style(
			s.FontSize(12), s.TextColor(inkFaintCol), groupHoverMuted,
			s.FontFeatures("tnum"), s.NoShrink(true),
			theme.HoverOf(pal),
		)
	})
	head.OnClick(func() {
		folded := rc.querySig.Peek() == "" && rc.ps.ModelMenu.Collapsed[ref.sectionKey]
		if rc.ps.ModelMenu.Collapsed == nil {
			rc.ps.ModelMenu.Collapsed = map[string]bool{}
		}
		rc.ps.ModelMenu.Collapsed[ref.sectionKey] = !folded
		rc.collapseRev.Set(rc.collapseRev.Peek() + 1)
	})
}

func modelRowBackground(p theme.Palette, selected, isActive, hovered, useActive bool) s.Color {
	if useActive {
		switch {
		case selected && isActive:
			return p.Accent.Alpha(0.20)
		case selected:
			return p.Accent.Alpha(0.12)
		case isActive:
			return p.CardHover
		}
		return s.Transparent
	}
	switch {
	case selected && hovered:
		return p.Accent.Alpha(0.20)
	case selected:
		return p.Accent.Alpha(0.12)
	case hovered:
		return p.CardHover
	}
	return s.Transparent
}

// buildModelMenuRow 渲染 28px 单条模型行（厂商标、滚读名、数字快捷键、悬停窗口↔收藏星交换）。
func buildModelMenuRow(rc *menuRenderCtx, ref visibleRowRef) {
	controlCursor := theme.ControlCursor()

	pal := rc.pal
	inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	rowData := ui.NewMemo(func() visibleMenuRowData {
		return rc.windowMemo.Get().byKey[ref.key]
	})
	initData := ui.Untrack(rowData.Get)
	hovered := ui.NewSignal(false)
	isSelected := func() bool { return rc.snapMemo.Get().selectedIdx == ref.modelIndex }
	rowEl := ui.Row().Key(ref.key).Style(
		s.Width(s.Fill), s.Height(modelMenuRowHeight),
		s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		theme.HoverOf(pal),
		s.Radius(overlay.PopoverRowRadius()),
		s.Background(func() s.Color {
			cur := pal.Get()
			useAct := rc.searchable || rc.keyedSig.Get()
			idx := rowData.Get().flatIdx
			return modelRowBackground(cur, isSelected(), useAct && rc.activeSel.Is(idx), hovered.Get(), useAct)
		}),
		s.Dynamic(func() s.Attr {
			if g := rowData.Get().topGap; g > 0 {
				return s.Margin(g, 0, 0, 0)
			}
			return s.Margin(0)
		}),
	).Role(ui.RoleMenuItem).Label(func() string { return rowData.Get().displayLabel })
	rowEl.OnHover(func(in bool) {
		hovered.Set(in)
		if in && rc.pointerGate.CanHoverSelect() {
			rc.onRowHover(rowData.Peek().flatIdx)
		}
	})
	rowEl.OnPointerMove(func(lx, ly float32) {
		if rc.pointerGate.OnPointerMove(rowEl, lx, ly) {
			rc.onRowHover(rowData.Peek().flatIdx)
		}
	})
	rowEl.OnClick(func() {
		rc.chooseModel(ref.modelIndex)
	})

	swapProg := anim.AnimateToOrJump(func() float32 {
		if hovered.Get() {
			return 1
		}
		return 0
	}, anim.HoverFadeAnimation(), rc.readRed)

	starredMemo := ui.NewMemo(func() bool {
		_ = rc.paneSig.ModelMenuCatalogRev.Get()
		return rc.a.isModelStarred(rowData.Get().modelID)
	})
	starTipMemo := ui.NewMemo(func() string {
		m := rc.readMsgs()
		if starredMemo.Get() {
			return m.ModelMenuUnfavoriteTooltip()
		}
		return m.ModelMenuFavoriteTooltip()
	})

	rowEl.Children(func() {
		ui.Row().Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
			s.Padding(0, 4, 0, 8), s.Gap(8), s.Align(s.Center),
		).Children(func() {
			ui.Box().Style(s.Width(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				kit.BuildModelBrandIcon(initData.brand, 14)
			})
			anim.PlumeScrollText(ref.key+"-name", func() string { return rowData.Get().displayLabel }, 14, 400, inkCol, hovered, ui.Untrack(rc.readRed))
		})

		if !rc.searchable {
			ui.Show(func() bool { return rc.querySig.Get() == "" }, func() {
				ui.Box().Style(s.Width(13), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(func() string {
						if sc := rowData.Get().shortcut; sc > 0 {
							return fmt.Sprintf("%d", sc)
						}
						return ""
					}).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(inkFaintCol))
				})
			})
		}

		// 一格两用：窗口宽度占位，收藏星叠放，悬停时原地错位淡换。
		ui.Box().Style(s.Height(s.Fill), s.NoShrink(true), s.Padding(0, 12, 0, 10), s.Justify(s.Center)).Children(func() {
			ui.Text(func() string { return rowData.Get().window }).Style(
				s.Font("monospace"), s.FontSize(12), s.TextColor(inkFaintCol),
				ui.LivePose(func() s.Transform { return s.Transform{Y: -4 * swapProg.Get()} }),
				ui.LiveOpacity(func() float32 { return 1 - swapProg.Get() }),
			).IgnoreInput(true)

			starHovered := ui.NewSignal(false)
			star := ui.ButtonBase().Key(ref.key+"-star").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RSM) }),
				s.Padding(0, 12, 0, 0),
				s.Align(s.Center), s.Justify(s.End), s.Cursor(controlCursor),
				ui.LivePose(func() s.Transform { return s.Transform{Y: 4 * (1 - swapProg.Get())} }),
				ui.LiveOpacity(swapProg),
			).Label(func() string { return starTipMemo.Get() + " " + rowData.Get().modelName }).
				Tooltip(starTipMemo).IgnoreInput(func() bool { return !hovered.Get() })
			star.OnHover(starHovered.Set)
			star.Children(func() {
				ui.Icon(func() *ui.SVG {
					if starredMemo.Get() {
						return icons.StarFilled
					}
					return icons.Star
				}).Style(
					s.Width(12.5), s.Height(12.5),
					s.TextColor(func() s.Color {
						cur := pal.Get()
						if starredMemo.Get() {
							return cur.Accent
						}
						if starHovered.Get() {
							return cur.Ink
						}
						return cur.InkFaint
					}),
				)
			})
			star.OnClick(func() {
				rc.a.toggleModelStar(rowData.Peek().modelID)
				rc.ps.SyncModelMenuSignals()
			})
		})
	})
}
