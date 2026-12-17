// render_atomic.go 实现 v2.5 card_grid 的行虚拟化容器、紧凑双栏色块芯片与虚线新增卡片（画廊卡片与媒体节点见 render_card_gallery.go）。
package pluginsurface

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	cardGridCompactChipH     float32 = 34
	cardGridCompactGap       float32 = 6
	cardGridCompactMaxH      float32 = 268
	cardGridCardDefaultThumb float32 = 84
	cardGridCardNameH        float32 = 36
	cardGridCardGap          float32 = 12
	cardGridCardMinWidth     float32 = 120
	cardGridVirtualThreshold int     = 24
	cardGridCardMaxVirtualH  float32 = 460
)

type cardGridCell struct {
	id    string
	isAdd bool
}

type cardGridRow struct {
	key    string
	cols   int
	isLast bool
	cells  []cardGridCell
}

func cardGridRowsEqual(a, b []cardGridRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].key != b[i].key || a[i].cols != b[i].cols || a[i].isLast != b[i].isLast {
			return false
		}
		if !slices.Equal(a[i].cells, b[i].cells) {
			return false
		}
	}
	return true
}

func buildCardGridRows(g *uischema.CardGridSpec, cols int) []cardGridRow {
	if g == nil || cols < 1 {
		return nil
	}
	total := len(g.Items)
	hasAdd := g.AddCard != nil
	if hasAdd {
		total++
	}
	if total == 0 {
		return nil
	}
	rowCount := (total + cols - 1) / cols
	rows := make([]cardGridRow, 0, rowCount)
	for start := 0; start < total; start += cols {
		end := min(start+cols, total)
		cells := make([]cardGridCell, 0, end-start)
		for idx := start; idx < end; idx++ {
			if idx < len(g.Items) {
				cells = append(cells, cardGridCell{id: g.Items[idx].ID})
			} else {
				cells = append(cells, cardGridCell{id: g.AddCard.ID, isAdd: true})
			}
		}
		key := "add:" + cells[0].id
		if !cells[0].isAdd {
			key = "item:" + cells[0].id
		}
		rows = append(rows, cardGridRow{
			key:    key,
			cols:   cols,
			isLast: end >= total,
			cells:  cells,
		})
	}
	return rows
}

func findCardGridItem(node uischema.Node, itemID string) (uischema.CardGridItem, bool) {
	if node.CardGrid == nil {
		return uischema.CardGridItem{}, false
	}
	for i := range node.CardGrid.Items {
		if node.CardGrid.Items[i].ID == itemID {
			return node.CardGrid.Items[i], true
		}
	}
	return uischema.CardGridItem{}, false
}

func cardGridEffectiveGap(g *uischema.CardGridSpec, compact bool) float32 {
	if g != nil && g.Gap > 0 {
		return float32(g.Gap)
	}
	if compact {
		return cardGridCompactGap
	}
	return cardGridCardGap
}

func cardGridEffectiveThumbH(g *uischema.CardGridSpec) float32 {
	if g != nil && g.ThumbHeight > 0 {
		return float32(g.ThumbHeight)
	}
	return cardGridCardDefaultThumb
}

func cardGridResolveCols(g *uischema.CardGridSpec, availW float32, compact bool) int {
	if g != nil && g.Columns > 0 {
		return min(8, max(1, g.Columns))
	}
	if compact {
		return 2
	}
	minW := cardGridCardMinWidth
	if g != nil && g.MinCardWidth > 0 {
		minW = float32(g.MinCardWidth)
	}
	gap := cardGridEffectiveGap(g, false)
	if availW <= 0 {
		return 4
	}
	if availW < minW {
		return 1
	}
	cols := int((availW + gap) / (minW + gap))
	return min(8, max(1, cols))
}

func cardGridViewportHeight(g *uischema.CardGridSpec, rowCount int, compact bool, winH float32) float32 {
	if rowCount <= 0 {
		return 0
	}
	gap := cardGridEffectiveGap(g, compact)
	if compact {
		est := float32(rowCount)*(cardGridCompactChipH+gap) - gap + 4
		maxH := cardGridCompactMaxH
		if winH > 0 {
			maxH = min(maxH, max(float32(120), winH-180))
		}
		return min(est, maxH)
	}
	rowH := cardGridEffectiveThumbH(g) + cardGridCardNameH + 4
	if g != nil {
		for i := range g.Items {
			if g.Items[i].Subtitle != "" {
				rowH += 16
				break
			}
		}
	}
	est := float32(rowCount)*(rowH+gap) - gap + 4
	itemCount := 0
	if g != nil {
		itemCount = len(g.Items)
	}
	if itemCount > cardGridVirtualThreshold {
		maxH := cardGridCardMaxVirtualH
		if winH > 0 {
			maxH = min(maxH, max(float32(220), winH-220))
		}
		return min(est, maxH)
	}
	return est
}

// renderCardGridNodeReactive 渲染紧凑双栏色块网格（compact）或 84px 预览卡片画廊（card），
// 底层统一通过 ui.List 按行虚拟化并严格以业务 Item.ID 为稳定键，避免增删或选中变更时重建与滚动态跳变。
func (st *State) renderCardGridNodeReactive(
	nKey string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
	_ nodeRenderMode,
) {
	compact := initNode.CardGrid != nil && initNode.CardGrid.EffectiveLayout() == "compact"
	scrollSt := ui.NewScrollState()
	winSize := ui.Current().Size()
	var wrapSize ui.Reader[ui.Size]

	colsMemo := ui.NewMemo(func() int {
		g := nodeFn().CardGrid
		var availW float32
		if wrapSize != nil {
			availW = wrapSize.Get().Width
		}
		return cardGridResolveCols(g, availW, compact)
	})
	rowsMemo := ui.NewMemoFunc(func() []cardGridRow {
		return buildCardGridRows(nodeFn().CardGrid, colsMemo.Get())
	}, cardGridRowsEqual)

	heightFn := func() s.Length {
		g := nodeFn().CardGrid
		rows := rowsMemo.Get()
		h := cardGridViewportHeight(g, len(rows), compact, winSize.Get().Height)
		return s.Px(h)
	}

	wrap := ui.Box().Key(nKey+"-grid-wrap").Style(
		s.Width(s.Fill),
		s.Height(heightFn),
		s.Overflow(s.Clip),
	)
	wrapSize = wrap.Size()

	wrap.Children(func() {
		listEl := ui.List(rowsMemo, func(row cardGridRow) string { return row.key }, func(row cardGridRow, _ ui.ListRow) {
			st.renderCardGridRow(nKey, ms, nodeFn, row, compact)
		}).Overscan(2)
		listEl.Key(nKey+"-grid-list").Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
		)
		listEl.TrackScroll(scrollSt).Scrollbars(false)
		layout.AttachNativeListPhysics(nKey+"-grid-list", wrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
			GuardNested:   true,
			DisableBounce: true,
			TopInset:      2,
			BottomInset:   func() float32 { return 2 },
		})
	})
}

func (st *State) renderCardGridRow(
	nKey string,
	ms *mountedSurface,
	nodeFn func() uischema.Node,
	row cardGridRow,
	compact bool,
) {
	gapFn := func() s.Attr {
		gap := cardGridEffectiveGap(nodeFn().CardGrid, compact)
		padBot := gap
		if row.isLast {
			padBot = 0
		}
		return s.Of(s.Gap(gap), s.Padding(0, 0, padBot, 0))
	}
	ui.Row().Key(nKey+"-row-"+row.key).Style(
		s.Width(s.Fill),
		s.Align(s.Stretch),
		s.Dynamic(gapFn),
	).Children(func() {
		for _, cell := range row.cells {
			if cell.isAdd {
				st.renderCardGridAddCard(nKey, ms, nodeFn, compact)
				continue
			}
			if compact {
				st.renderCardGridCompactItem(nKey, ms, nodeFn, cell.id)
			} else {
				st.renderCardGridCardItem(nKey, ms, nodeFn, cell.id)
			}
		}
		for pad := len(row.cells); pad < row.cols; pad++ {
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
		}
	})
}

func swatchEquals(a, b uischema.SwatchPreview) bool {
	return a == b
}

func swatchValue(pv *uischema.SwatchPreview) (uischema.SwatchPreview, bool) {
	if pv == nil {
		return uischema.SwatchPreview{}, false
	}
	return *pv, true
}

func (st *State) renderCardGridCompactItem(
	nKey string,
	ms *mountedSurface,
	nodeFn func() uischema.Node,
	itemID string,
) {
	pal := theme.Reader()
	itemMemo := ui.NewMemoFunc(func() uischema.CardGridItem {
		it, _ := findCardGridItem(nodeFn(), itemID)
		return it
	}, cardGridItemEqual)
	isSelected := ui.NewMemo(func() bool { return itemMemo.Get().Selected })
	disabledFn := func() bool { return ms.surf().Document.Disabled }

	guard := newActionPressGuard()
	actionIDFn := func() string { return itemMemo.Peek().ActionID }

	el := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      nKey + "-chip-" + itemID,
		Label:    func() string { return itemMemo.Get().Title },
		Tooltip:  func() string { return itemMemo.Get().Subtitle },
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Height:   cardGridCompactChipH,
		Padding:  s.Padding(0, 7, 0, 7),
		Disabled: disabledFn,
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0), s.BorderWidth(1),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				selected := isSelected.Get()
				if selected {
					return s.Of(s.Radius(cur.RBtn), theme.HoverAttr(cur.Animating), s.Background(cur.AccentDim), s.BorderColor(cur.Accent))
				}
				return s.Of(
					s.Radius(cur.RBtn), theme.HoverAttr(cur.Animating),
					s.Background(s.Transparent), s.BorderColor(s.Transparent),
					s.Hover(s.Background(cur.CardHover), s.BorderColor(cur.LineSoft)),
					s.Pressed(s.Background(cur.Elevated), s.BorderColor(cur.LineSoft)),
				)
			}),
		},
		OnClick: func() { guard.submitClick(ms, actionIDFn) },
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
				renderCompactSwatch(nKey+"-sw-"+itemID, pal, itemMemo)
				ui.Text(func() string { return itemMemo.Get().Title }).Style(
					s.FontSize(theme.FontCaption), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						if isSelected.Get() {
							return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Accent))
						}
						return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.Ink))
					}),
				)
				ui.Show(isSelected, func() {
					ui.Icon(icons.Check).Style(
						s.Width(12), s.Height(12),
						s.TextColor(theme.ColorOf(pal, colorAccent)),
						s.NoShrink(true),
					)
				})
			})
		},
	})
	guard.attachPress(el, ms, actionIDFn)
}

func renderCompactSwatch(key string, pal ui.Reader[theme.Palette], itemMemo *ui.Memo[uischema.CardGridItem]) {
	hasPreview := ui.NewMemo(func() bool { return itemMemo.Get().Preview != nil })
	ui.Show(hasPreview, func() {
		pvMemo := ui.NewMemoFunc(func() uischema.SwatchPreview {
			pv, _ := swatchValue(itemMemo.Get().Preview)
			return pv
		}, swatchEquals)
		el := ui.Box().Key(key).Style(
			s.Width(18), s.Height(18), s.NoShrink(true), s.Radius(5), s.Overflow(s.Clip),
		).Draw(func(painter *ui.Painter, r ui.Rect) {
			pv := pvMemo.Peek()
			cur := pal.Peek()
			mainBg := theme.ParseHexOr(pv.Bg, cur.Shell)
			sideBg := theme.ParseHexOr(pv.Sidebar, cur.Sidebar)
			accent := theme.ParseHexOr(pv.Accent, cur.Accent)
			hasBD := pv.BackdropFrom != "" && pv.BackdropTo != ""
			var bdFrom, bdTo s.Color
			if hasBD {
				bdFrom = theme.ParseHexOr(pv.BackdropFrom, sideBg)
				bdTo = theme.ParseHexOr(pv.BackdropTo, mainBg)
			}
			painter.Clip(r, 5, func() {
				painter.Fill(r, mainBg, 0)
				sideW := r.W * 0.42
				sideRect := ui.Rect{X: r.X, Y: r.Y, W: sideW, H: r.H}
				if hasBD {
					painter.FillGradient(sideRect, ui.LinearGradient{From: bdFrom, To: bdTo, Angle: 160, Oklab: true}, 0)
				} else {
					painter.Fill(sideRect, sideBg, 0)
				}
				painter.Fill(ui.Rect{X: r.X + sideW + 2.5, Y: r.Y + r.H - 6.5, W: 5.5, H: 3.5}, accent, 1.75)
			})
			painter.Border(
				ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: max(float32(0), r.W-1), H: max(float32(0), r.H-1)},
				cur.Line, 1, 4.5,
			)
		})
		first := true
		ui.Watch(pvMemo.Get, func(_, _ uischema.SwatchPreview) {
			if first {
				first = false
				return
			}
			el.Repaint()
		})
		theme.RepaintOnTheme(el)
	})
}

func (st *State) renderCardGridAddCard(
	nKey string,
	ms *mountedSurface,
	nodeFn func() uischema.Node,
	compact bool,
) {
	pal := theme.Reader()
	disabledFn := func() bool { return ms.surf().Document.Disabled }
	addFn := func() uischema.CardAddSpec {
		if g := nodeFn().CardGrid; g != nil && g.AddCard != nil {
			return *g.AddCard
		}
		return uischema.CardAddSpec{}
	}
	initAdd := ui.Untrack(addFn)
	icon := icons.Plus
	if initAdd.Icon != "" {
		icon = resolveSurfaceIcon(initAdd.Icon)
	}
	minH := cardGridEffectiveThumbH(ui.Untrack(nodeFn).CardGrid) + cardGridCardNameH + 2
	if compact {
		minH = cardGridCompactChipH
	}
	guard := newActionPressGuard()
	actIDFn := func() string { return addFn().ID }

	el := action.CardSurface(primitive.ClickableBoxSpec{
		Key:       nKey + "-add-" + initAdd.ID,
		Label:     func() string { return addFn().Label },
		Tone:      primitive.ToneBare,
		Radius:    primitive.RadiusCard,
		MinHeight: minH,
		Padding:   s.Padding(8),
		Align:     s.Center,
		Justify:   s.Center,
		Disabled:  disabledFn,
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0), s.BorderWidth(1), s.BorderStyle(s.Dashed),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if disabledFn() {
					return s.Of(s.Radius(cur.RCard), s.BorderColor(cur.Line), s.Opacity(0.45))
				}
				return s.Of(
					s.Radius(cur.RCard), s.BorderColor(cur.Line),
					s.Hover(s.BorderColor(cur.Accent), s.Background(cur.CardHover)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() { guard.submitClick(ms, actIDFn) },
		Children: func(primitive.InteractiveState) {
			fgDyn := theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if !disabledFn() {
					return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Accent)))
				}
				return s.TextColor(cur.InkFaint)
			})
			ui.Column().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(icon).Style(s.Width(20), s.Height(20), fgDyn)
				ui.Text(func() string { return addFn().Label }).Style(s.FontSize(theme.FontControl), s.SingleLine(true), fgDyn)
			})
		},
	})
	guard.attachPress(el, ms, actIDFn)
}

func cardGridItemEqual(a, b uischema.CardGridItem) bool {
	if a.ID != b.ID || a.Title != b.Title || a.Subtitle != b.Subtitle ||
		a.Selected != b.Selected || a.BadgeIcon != b.BadgeIcon ||
		a.BadgeTooltip != b.BadgeTooltip || a.ActionID != b.ActionID ||
		a.RequiresGesture != b.RequiresGesture {
		return false
	}
	if (a.Preview == nil) != (b.Preview == nil) {
		return false
	}
	if a.Preview != nil && *a.Preview != *b.Preview {
		return false
	}
	return slices.Equal(a.CornerActions, b.CornerActions)
}
