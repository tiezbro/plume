// expanding_search_panel.go 实现展开式搜索的结果相关性排序、建议/结果浮层与 200ms 底层滑行高亮列表。
package form

import (
	"fmt"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func rankExpandingSearchItems(items []ExpandingSearchItem, query string, limit int) []ExpandingSearchItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || len(items) == 0 {
		return nil
	}
	type scored struct {
		item  ExpandingSearchItem
		score int
		order int
	}
	var matches []scored
	for i, it := range items {
		tl := strings.ToLower(it.Title)
		at := strings.Index(tl, q)
		sc := -1
		if at == 0 {
			sc = 0
		} else if at > 0 && (tl[at-1] == ' ' || tl[at-1] == '-' || tl[at-1] == '/') {
			sc = 1
		} else if at > 0 {
			sc = 2
		} else if strings.Contains(strings.ToLower(it.Meta), q) {
			sc = 3
		} else {
			for _, kw := range it.Keywords {
				if strings.Contains(strings.ToLower(kw), q) {
					sc = 3
					break
				}
			}
		}
		if sc >= 0 {
			matches = append(matches, scored{item: it, score: sc, order: i})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score < matches[j].score
		}
		return matches[i].order < matches[j].order
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]ExpandingSearchItem, len(matches))
	for i, m := range matches {
		out[i] = m.item
	}
	return out
}

func buildExpandingSearchPanelBody(
	shellKey string,
	r ui.Reader[theme.Palette],
	isReducedFn func() bool,
	readDisplayItems func() (string, []ExpandingSearchItem),
	suggestionsTitleFn, emptyTitleFn, emptyHintFn func() string,
	activeIdxSig *ui.Signal[int],
	listKeyboard *bool,
	onChoose func(ExpandingSearchItem),
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	type panelKey struct {
		mode string
		sig  string
	}
	var cachedList []ExpandingSearchItem
	keyMemo := ui.NewMemo(func() panelKey {
		mode, list := readDisplayItems()
		cachedList = list
		var b strings.Builder
		for i, it := range list {
			if i > 0 {
				b.WriteByte('\x00')
			}
			b.WriteString(it.ID)
			b.WriteByte(':')
			b.WriteString(it.Title)
		}
		return panelKey{mode: mode, sig: b.String()}
	})

	ui.DynamicOn(keyMemo.Get, func(pk panelKey) {
		if pk.mode == "empty" {
			ui.Column().Key(shellKey+"-empty").Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space12), s.Gap(2)).Children(func() {
				ui.Text(func() string { return readSearchLabel(emptyTitleFn, "No results") }).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				if hint := readSearchLabel(emptyHintFn, ""); hint != "" {
					ui.Text(hint).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
				}
			})
			return
		}
		items := append([]ExpandingSearchItem(nil), cachedList...)
		if len(items) == 0 {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			if pk.mode == "suggestions" {
				if title := readSearchLabel(suggestionsTitleFn, ""); title != "" {
					ui.Text(title).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
						s.TextColor(inkFaint), s.Padding(theme.Space4, theme.Space10, theme.Space2, theme.Space10),
					)
				}
			}
			rowEls := make([]ui.Element, len(items))
			listCol := ui.Column().Key(shellKey+"-list").Style(s.Width(s.Fill), s.Gap(2))
			listCol.Children(func() {
				for i, item := range items {
					idx := i
					it := item
					rowEls[idx] = primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:       fmt.Sprintf("%s-opt-%d-%s", shellKey, idx, it.ID),
						Label:     func() string { return it.Title },
						Tone:      primitive.ToneBare,
						Radius:    primitive.RadiusSM,
						FillWidth: true,
						Padding:   s.Padding(6, theme.Space10),
						Align:     s.Center,
						Justify:   s.Start,
						OnHover: func(h bool) {
							if h {
								*listKeyboard = false
								activeIdxSig.Set(idx)
							}
						},
						OnClick: func() { onChoose(it) },
						Children: func(_ primitive.InteractiveState) {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.MinWidth(0)).Children(func() {
								if it.Bitmap != nil {
									ui.Box().Style(
										s.Width(18), s.Height(18), s.Radius(4), s.Overflow(s.Clip), s.NoShrink(true),
										s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
											return s.RGB(246, 246, 248).Alpha(theme.Lerp(0.0, 0.92, cur.DarkMix))
										})),
									).Children(func() {
										ui.Image(it.Bitmap).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
									})
								} else if it.Icon != nil {
									ui.Icon(it.Icon).Style(s.Width(15), s.Height(15), s.TextColor(inkFaint), s.NoShrink(true))
								}
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(it.Title).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true))
									if it.Meta != "" {
										ui.Text(it.Meta).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true))
									}
								})
							})
						},
					})
				}
			})

			ui.Effect(func() {
				_ = activeIdxSig.Get()
				listCol.Repaint()
			})
			var (
				hiInited, hiMoving bool
				hiLastIdx          = -1
				hiFromY, hiToY     float32
				hiToH              float32
				hiAt               time.Time
			)
			listCol.Draw(func(painter *ui.Painter, lr ui.Rect) {
				idx := ui.Untrack(activeIdxSig.Get)
				if idx < 0 || idx >= len(rowEls) || !rowEls[idx].Valid() {
					hiInited = false
					hiMoving = false
					hiLastIdx = -1
					return
				}
				origin := listCol.LayoutBounds()
				rb := rowEls[idx].LayoutBounds()
				if rb.H <= 0 || origin.W <= 0 {
					return
				}
				ty := rb.Y - origin.Y
				now := painter.Now()
				reduced := ui.Untrack(isReducedFn)
				if !hiInited || hiLastIdx < 0 || *listKeyboard || reduced {
					hiInited = true
					hiMoving = false
					hiLastIdx = idx
					hiFromY = ty
					hiToY = ty
					hiToH = rb.H
				} else if idx != hiLastIdx {
					curY := hiToY
					if hiMoving {
						p := float32(max(0.0, min(1.0, expandingSearchListSpring.Progress(max(time.Duration(0), now.Sub(hiAt))))))
						curY = hiFromY + (hiToY-hiFromY)*p
					}
					hiFromY = curY
					hiToY = ty
					hiToH = rb.H
					hiAt = now
					hiMoving = true
					hiLastIdx = idx
				} else {
					hiToY = ty
					hiToH = rb.H
				}
				drawY := hiToY
				if hiMoving {
					el := max(time.Duration(0), now.Sub(hiAt))
					rawP := expandingSearchListSpring.Progress(el)
					if el >= expandingSearchListSettle || rawP >= 0.9985 {
						hiMoving = false
						hiFromY = hiToY
					} else {
						drawY = hiFromY + (hiToY-hiFromY)*float32(max(0.0, min(1.0, rawP)))
						painter.RepaintNext()
					}
				}
				curPal := r.Peek()
				painter.Fill(ui.Rect{X: lr.X, Y: lr.Y + drawY, W: lr.W, H: hiToH}, curPal.Ink.Alpha(theme.Lerp(0.055, 0.095, curPal.DarkMix)), max(float32(4), curPal.RSM))
			})
			theme.RepaintOn(listCol, r)
		})
	})
}
