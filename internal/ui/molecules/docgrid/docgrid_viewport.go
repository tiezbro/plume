// docgrid_viewport.go 提供虚拟化数据网格的主滚动视口、固定表头与 0 竖线/1px 行横线数据行渲染。
package docgrid

import (
	"fmt"
	"math"
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/theme"
)

type rowWindow struct {
	start int
	end   int
}

var (
	dgEmptyBodyStyle    = s.Of(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center))
	dgHostStyle         = s.Of(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip))
	dgHScrollStyle      = s.Of(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill), s.Height(s.Fill))
	dgHeaderBaseStyle   = s.Of(s.NoShrink(true), s.Height(HeaderHeight), s.BorderWidth(0, 0, 1, 0), s.Align(s.Center))
	dgRowNumCellStyle   = s.Of(s.Width(RowNumColWidth), s.NoShrink(true), s.Padding(0, 10, 0, 8), s.Justify(s.End))
	dgRowNumHeadText    = s.Of(s.FontSize(11.5), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"), s.SingleLine(true))
	dgRowNumBodyText    = s.Of(s.FontSize(11.5), s.FontFeatures("tnum"), s.SingleLine(true))
	dgHeaderCellBase    = s.Of(s.NoShrink(true), s.Padding(0, 10), s.Align(s.Center))
	dgHeaderTextBase    = s.Of(s.FontSize(12), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
	dgDataRowBaseStyle  = s.Of(s.Height(RowHeight), s.NoShrink(true), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0))
	dgDataCellStartBase = s.Of(s.NoShrink(true), s.Padding(0, 10), s.Align(s.Center), s.Justify(s.Start))
	dgDataCellEndBase   = s.Of(s.NoShrink(true), s.Padding(0, 10), s.Align(s.Center), s.Justify(s.End))
	dgCellTextBase      = s.Of(s.FontSize(12.5), s.SingleLine(true))
	dgCellNumTextBase   = s.Of(dgCellTextBase, s.FontFeatures("tnum"))
)

func buildGridViewport(r ui.Reader[theme.Palette], st *State, spec Spec, tabIdx int, tbl TableData, colWidths []float32) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	if len(tbl.Headers) == 0 || len(tbl.Rows) == 0 {
		emptyText := spec.Labels.EmptyTable
		if emptyText == "" {
			emptyText = "Empty"
		}
		ui.Column().Key(spec.Key + "-empty-body").Style(dgEmptyBodyStyle).Children(func() {
			ui.Text(emptyText).Style(s.FontSize(13), s.TextColor(inkFaint))
		})
		return
	}

	var totalW float32
	if tbl.ShowRowNumbers {
		totalW += RowNumColWidth
	}
	for _, w := range colWidths {
		totalW += w
	}

	host := ui.Box().Key(spec.Key + "-grid-host").Style(dgHostStyle)
	hostHoveredSig := ui.NewSignal(false)
	host.OnHover(hostHoveredSig.Set)
	hostSize := host.Size()

	rowStyle := s.Of(
		dgDataRowBaseStyle,
		s.Width(totalW),
		s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.BorderColor(cur.LineSoft),
				s.Hover(s.Background(cur.CardHover)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	)

	host.Children(func() {
		hsc := ui.ScrollView().Key(spec.Key + "-hscroll").Scrollbars(false).TrackScroll(st.HScroll).Style(dgHScrollStyle)
		overX := layout.AttachNativeHorizontalPhysics(hsc, st.HScroll, layout.NativeScrollHorizontalOptions{})
		hsc.Children(func() {
			ui.Column().Key(spec.Key+"-hinner").Style(
				s.MinWidth(s.Percent(100)),
				s.Width(totalW),
				s.Height(s.Fill),
				ui.LivePose(func() s.Transform {
					rx := float32(math.Round(float64(-overX.Get())))
					if rx == 0 {
						return s.Transform{}
					}
					return s.Transform{X: rx}
				}),
			).Children(func() {
				// 固定列头（0 竖线，仅 1px 底横线）
				buildHeaderRow(r, spec.Key, tbl, colWidths, totalW)

				// 竖向滚动正文：全站统一 layout.NativeScroll + ui.For 虚拟化行窗口切片
				layout.NativeScroll(fmt.Sprintf("%s-vscroll-%d", spec.Key, tabIdx), st.VScroll, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 10 },
				}, func() {
					visWindow := ui.NewMemo(func() rowWindow {
						viewH := hostSize.Get().Height
						if viewH <= HeaderHeight+8 {
							viewH = 560
						}
						start, end := VisibleRange(st.VScroll.Y(), viewH-HeaderHeight, RowHeight, len(tbl.Rows), VirtualOverscan)
						return rowWindow{start: start, end: end}
					})
					visibleRows := ui.NewMemoFunc(func() []int {
						w := visWindow.Get()
						if w.end <= w.start {
							return nil
						}
						ids := make([]int, w.end-w.start)
						for i := range ids {
							ids[i] = w.start + i
						}
						return ids
					}, slices.Equal)

					ui.Column().Key(fmt.Sprintf("%s-vrows-%d", spec.Key, tabIdx)).Style(s.Width(totalW)).Children(func() {
						ui.Box().Key("dg-sp-top").Style(
							s.Width(totalW),
							s.NoShrink(true),
							s.Height(func() s.Length { return s.Px(float32(visWindow.Get().start) * RowHeight) }),
						)
						ui.For(visibleRows, func(rIdx int) int { return rIdx }, func(rIdx int) {
							buildDataRow(spec.Key, tabIdx, rIdx, tbl, colWidths, rowStyle, inkFaint)
						})
						ui.Box().Key("dg-sp-bot").Style(
							s.Width(totalW),
							s.NoShrink(true),
							s.Height(func() s.Length { return s.Px(float32(len(tbl.Rows)-visWindow.Get().end) * RowHeight) }),
						)
					})
				})
			})
		})
		hscSize := hsc.Size()
		table.HorizontalScrollThumb(
			spec.Key+"-hthumb", st.HScroll,
			func() float32 { return hscSize.Get().Width },
			totalW,
			hostHoveredSig,
			spec.Reduced,
		)
	})
}

func buildHeaderRow(r ui.Reader[theme.Palette], key string, tbl TableData, colWidths []float32, totalW float32) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Key(key+"-hdr").Style(
		dgHeaderBaseStyle,
		s.Width(totalW),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		if tbl.ShowRowNumbers {
			ui.Row().Style(dgRowNumCellStyle).Children(func() {
				ui.Text("#").Style(dgRowNumHeadText, s.TextColor(inkFaint))
			})
		}
		for i, h := range tbl.Headers {
			ui.Row().Key(fmt.Sprintf("%s-hc-%d", key, i)).Style(dgHeaderCellBase, s.Width(colWidths[i])).Children(func() {
				ui.Text(h).Style(dgHeaderTextBase, s.TextColor(s.Palette.TextMuted)).Tooltip(h)
			})
		}
	})
}

func buildDataRow(key string, tabIdx, rIdx int, tbl TableData, colWidths []float32, rowStyle s.Attr, inkFaint func() s.Color) {
	rowNum := rIdx + 1
	if rIdx < len(tbl.RowNumbers) && tbl.RowNumbers[rIdx] > 0 {
		rowNum = tbl.RowNumbers[rIdx]
	}
	cells := tbl.Rows[rIdx]
	rowEl := ui.Row().Key(fmt.Sprintf("%s-r-%d-%d", key, tabIdx, rIdx)).Style(rowStyle)
	rowEl.Children(func() {
		if tbl.ShowRowNumbers {
			ui.Row().Style(dgRowNumCellStyle).Children(func() {
				ui.Text(strconv.Itoa(rowNum)).Style(dgRowNumBodyText, s.TextColor(inkFaint))
			})
		}
		for cIdx, w := range colWidths {
			var cell Cell
			if cIdx < len(cells) {
				cell = cells[cIdx]
			}
			cellBase := dgDataCellStartBase
			if cell.Numeric {
				cellBase = dgDataCellEndBase
			}
			ui.Row().Key(fmt.Sprintf("%s-c-%d-%d-%d", key, tabIdx, rIdx, cIdx)).Style(cellBase, s.Width(w)).Children(func() {
				if cell.Text == "" {
					return
				}
				txtBase := dgCellTextBase
				if cell.Numeric {
					txtBase = dgCellNumTextBase
				}
				if cell.Null {
					ui.Text(cell.Text).Style(txtBase, s.TextColor(inkFaint))
					return
				}
				ui.Text(cell.Text).Style(txtBase, s.TextColor(s.Palette.Text))
			})
		}
	})
}
