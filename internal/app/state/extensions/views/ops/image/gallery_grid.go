// gallery_grid.go 实现画廊相册按本地日分组、宽高比归一化、等高自适应排版（Justify）、
// 多词搜索过滤以及相册网格图块、空库态与无匹配空态渲染。
package image

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	galleryTileThumb         = 800
	galleryGridGap   float32 = 8
	galleryTargetW   float32 = 220
	galleryTargetN   float32 = 150
	minTileAspect            = 0.25
	maxTileAspect            = 4.0
)

var zhWeekdays = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

type placedTile struct {
	Index  int
	Width  float32
	Height float32
}

type placedRow struct {
	Tiles  []placedTile
	Height float32
}

type daySection struct {
	Day   time.Time
	Items []pluginapi.MediaGalleryItem
}

type localDayKey struct {
	year  int
	month time.Month
	day   int
}

func isDrawnItem(it pluginapi.MediaGalleryItem) bool {
	k := strings.ToLower(strings.TrimSpace(it.Kind))
	return k == "" || k == "drawn"
}

func isGivenItem(it pluginapi.MediaGalleryItem) bool {
	return strings.EqualFold(strings.TrimSpace(it.Kind), "given")
}

func itemCreatedTime(it pluginapi.MediaGalleryItem) time.Time {
	if it.CreatedAtUnix <= 0 {
		return time.Time{}
	}
	return time.Unix(it.CreatedAtUnix, 0)
}

func compareItemEarliest(a, b pluginapi.MediaGalleryItem) int {
	if a.CreatedAtUnix != b.CreatedAtUnix {
		if a.CreatedAtUnix < b.CreatedAtUnix {
			return -1
		}
		return 1
	}
	if a.BatchIndex != b.BatchIndex {
		if a.BatchIndex < b.BatchIndex {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func itemDisplayWords(it pluginapi.MediaGalleryItem) string {
	return firstNonEmpty(it.Title, it.Prompt)
}

func itemFallbackFilename(ref string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(ref), "media://")
	base := path.Base(strings.ReplaceAll(clean, `\`, "/"))
	if base == "." || base == "/" {
		return ""
	}
	return base
}

func matchesGalleryQuery(it pluginapi.MediaGalleryItem, query string) bool {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return true
	}
	prompt := ""
	if isDrawnItem(it) {
		prompt = it.Prompt
	}
	haystack := strings.ToLower(it.Title + "\n" + prompt + "\n" + it.Model + "\n" + it.SessionTitle)
	for _, word := range strings.Fields(needle) {
		if !strings.Contains(haystack, word) {
			return false
		}
	}
	return true
}

func aspectOfItem(width, height int, aspectRatio string) float32 {
	var ratio float64
	if width > 0 && height > 0 {
		ratio = float64(width) / float64(height)
	} else if parsed, ok := parseAspectRatioText(aspectRatio); ok {
		ratio = parsed
	} else {
		return 1.0
	}
	if ratio < minTileAspect {
		return minTileAspect
	}
	if ratio > maxTileAspect {
		return maxTileAspect
	}
	return float32(ratio)
}

func parseAspectRatioText(raw string) (float64, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, false
	}
	w, errW := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if errW != nil || errH != nil || w <= 0 || h <= 0 ||
		math.IsNaN(w) || math.IsNaN(h) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return 0, false
	}
	return w / h, true
}

// justifyRows 将一组宽高比排成接近 target 行高的等高行：非末行精确填满列宽，末行停在不超过 target 的高度靠左排布。
func justifyRows(aspects []float32, width, target, gap float32) []placedRow {
	if width <= 0 || target <= 0 || len(aspects) == 0 {
		return nil
	}
	safeAspect := func(i int) float64 {
		a := float64(aspects[i])
		if a <= 0 || math.IsNaN(a) || math.IsInf(a, 0) {
			return 1.0
		}
		return a
	}
	fit := func(from, to int) float64 {
		var sum float64
		for i := from; i < to; i++ {
			sum += safeAspect(i)
		}
		return (float64(width) - float64(gap)*float64(to-from-1)) / sum
	}
	rows := make([]placedRow, 0)
	closeRow := func(from, to int, height float64) {
		tiles := make([]placedTile, 0, to-from)
		h32 := float32(height)
		for i := from; i < to; i++ {
			tiles = append(tiles, placedTile{
				Index:  i,
				Width:  float32(safeAspect(i) * height),
				Height: h32,
			})
		}
		rows = append(rows, placedRow{Tiles: tiles, Height: h32})
	}

	target64 := float64(target)
	start := 0
	for start < len(aspects) {
		end := start + 1
		for end < len(aspects) && fit(start, end+1) >= target64 {
			end++
		}
		if end == len(aspects) {
			h := math.Min(target64, fit(start, end))
			closeRow(start, end, h)
			break
		}
		without := fit(start, end)
		withNext := fit(start, end+1)
		if math.Abs(withNext-target64) < math.Abs(without-target64) {
			end++
		}
		closeRow(start, end, fit(start, end))
		start = end
	}
	return rows
}

func groupByLocalDay(items []pluginapi.MediaGalleryItem) []daySection {
	if len(items) == 0 {
		return nil
	}
	sections := make([]daySection, 0)
	index := make(map[localDayKey]int)
	for _, item := range items {
		local := itemCreatedTime(item).In(time.Local)
		key := localDayKey{year: local.Year(), month: local.Month(), day: local.Day()}
		pos, exists := index[key]
		if !exists {
			dayStart := time.Date(key.year, key.month, key.day, 0, 0, 0, 0, time.Local)
			pos = len(sections)
			index[key] = pos
			sections = append(sections, daySection{Day: dayStart})
		}
		sections[pos].Items = append(sections[pos].Items, item)
	}
	sort.SliceStable(sections, func(i, j int) bool {
		return sections[i].Day.After(sections[j].Day)
	})
	return sections
}

func isGalleryZhLocale(locale string) bool {
	low := strings.ToLower(strings.TrimSpace(locale))
	return low == "" || strings.HasPrefix(low, "zh")
}

func formatGalleryDayHeading(locale string, m locales.Messages, day, now time.Time) string {
	nowLocal := now.In(time.Local)
	today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, time.Local)
	// 按日历退一天而非减 24 小时，确保夏令时切换日准确归为昨天。
	yesterday := today.AddDate(0, 0, -1)

	dayLocal := day.In(time.Local)
	dayStart := time.Date(dayLocal.Year(), dayLocal.Month(), dayLocal.Day(), 0, 0, 0, 0, time.Local)

	if dayStart.Equal(today) {
		return m.GalleryToday()
	}
	if dayStart.Equal(yesterday) {
		return m.GalleryYesterday()
	}
	sameYear := dayStart.Year() == today.Year()
	if isGalleryZhLocale(locale) {
		if sameYear {
			return fmt.Sprintf("%d月%d日 %s", int(dayStart.Month()), dayStart.Day(), zhWeekdays[dayStart.Weekday()])
		}
		return fmt.Sprintf("%d年%d月%d日", dayStart.Year(), int(dayStart.Month()), dayStart.Day())
	}
	if sameYear {
		return dayStart.Format("Mon, Jan 2")
	}
	return dayStart.Format("Jan 2, 2006")
}

func formatGalleryWhen(locale string, ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	local := ts.In(time.Local)
	if isGalleryZhLocale(locale) {
		return fmt.Sprintf("%d月%d日 %s", int(local.Month()), local.Day(), local.Format("15:04"))
	}
	return local.Format("Jan 2, 15:04")
}

func containStageBox(spaceW, spaceH, aspect float32, naturalW int) (float32, float32) {
	if spaceW <= 0 || spaceH <= 0 {
		return 0, 0
	}
	if aspect <= 0 {
		aspect = 1
	}
	w := min(spaceW, spaceH*aspect)
	if naturalW > 0 {
		w = min(w, float32(naturalW))
	}
	w = max(float32(0), w)
	return w, w / aspect
}

func (st *galleryState) buildGalleryGrid(items []pluginapi.MediaGalleryItem, narrow bool, gridW float32) {
	sections := groupByLocalDay(items)
	targetH := galleryTargetW
	if narrow {
		targetH = galleryTargetN
	}
	c := ui.Current()
	r := theme.Reader()
	now := st.now()
	st.detailMotion.beginTileFrame()

	ui.Column().Key("gallery-grid").Style(s.Width(s.Fill)).Children(func() {
		for _, sec := range sections {
			secDay := sec.Day
			dayKey := secDay.Format("2006-01-02")
			aspects := make([]float32, len(sec.Items))
			for i, item := range sec.Items {
				aspects[i] = aspectOfItem(item.Width, item.Height, item.AspectRatio)
			}
			rows := justifyRows(aspects, gridW, targetH, galleryGridGap)

			ui.Column().Key("gallery-day-"+dayKey).Style(
				s.Width(s.Fill), s.Padding(20, 0, 0, 0),
			).Children(func() {
				ui.Row().Key("gallery-day-head-"+dayKey).Style(
					s.Align(s.Baseline), s.Gap(8), s.Margin(0, 0, 10, 0),
				).Children(func() {
					ui.Text(func() string {
						loc := ""
						if c != nil {
							loc = c.Locale()
						}
						return formatGalleryDayHeading(loc, liveMessages(c), secDay, now)
					}).Style(
						s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					ui.Text(strconv.Itoa(len(sec.Items))).Style(
						s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				})

				ui.Column().Key("gallery-rows-"+dayKey).Style(s.Width(s.Fill), s.Gap(galleryGridGap)).Children(func() {
					for rIdx, row := range rows {
						ui.Row().Key(fmt.Sprintf("gallery-row-%s-%d", dayKey, rIdx)).Style(
							s.Width(s.Fill), s.Gap(galleryGridGap),
						).Children(func() {
							for _, placed := range row.Tiles {
								if placed.Index < 0 || placed.Index >= len(sec.Items) {
									continue
								}
								item := sec.Items[placed.Index]
								st.buildGalleryTile(item, placed.Width, placed.Height)
							}
						})
					}
				})
			})
		}
	})
}

func (st *galleryState) buildGalleryTile(item pluginapi.MediaGalleryItem, tileW, tileH float32) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := theme.ReducedOf(r)
	itemID := item.ID
	thumbRef := firstNonEmpty(item.ThumbRef, item.MediaRef)
	words := itemDisplayWords(item)
	sessTitle := strings.TrimSpace(item.SessionTitle)
	whiteText := s.RGBA(255, 255, 255, 0.96)

	hoveredSig := ui.NewSignal(false)
	var tile ui.Element
	hideForFlight := func() bool {
		_ = st.motionRevSig.Get()
		return st.detailMotion.hidesTile(itemID)
	}
	tile = primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "gtile-" + itemID,
		Ref:        &tile,
		Label:      func() string { return words },
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusBtn,
		Width:      tileW,
		Height:     tileH,
		ShrinkZero: true,
		ExtraStyle: []s.Attr{
			s.Overflow(s.Clip),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				bg := cur.Card
				if hideForFlight() {
					bg = s.Transparent
				}
				return s.Background(bg)
			}),
		},
		OnHover: hoveredSig.Set,
		OnClick: func() {
			rect := tile.Bounds()
			if rect.W <= 0 || rect.H <= 0 {
				rect = st.detailMotion.tileBounds[itemID]
			}
			st.openDetailFromTile(item, rect, r.Peek().RBtn, st.now(), ui.Untrack(reducedFn))
		},
	})
	st.detailMotion.registerTileElement(itemID, tile)
	tile.Draw(func(_ *ui.Painter, rect ui.Rect) {
		st.detailMotion.recordTileBounds(itemID, rect)
	})

	isActive := func() bool {
		return !hideForFlight() && (hoveredSig.Get() || tile.FocusWithin())
	}
	scaleAnim := theme.AnimateToOrJump(func() float32 {
		if isActive() {
			return 1.03
		}
		return 1.0
	}, ui.Animation{
		Duration: 260 * time.Millisecond,
		Ease:     theme.EasePlumeOut,
	}, reducedFn)

	capAlpha := theme.AnimateToOrJump(func() float32 {
		if isActive() {
			return 1
		}
		return 0
	}, ui.Animation{
		Duration:  140 * time.Millisecond,
		Ease:      theme.EasePlumeOut,
		NonMotion: true,
	}, reducedFn)

	tile.Children(func() {
		ui.Show(func() bool { return !hideForFlight() }, func() {
			imgWrap := ui.Box().Key("gtile-img-"+itemID).Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				ui.LivePose(ui.AnimatedPose{Scale: scaleAnim}),
			).IgnoreInput(true)
			imgWrap.Children(func() {
				ui.DynamicOn(func() *ui.Bitmap {
					return st.thumbBitmap(thumbRef, galleryTileThumb)
				}, func(bmp *ui.Bitmap) {
					if bmp != nil {
						ui.Image(bmp).Fit(ui.Cover).Style(
							s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
						)
					}
				})
			})

			if item.FamilySize > 1 {
				famSize := item.FamilySize
				tipFn := func() string { return liveMessages(c).GalleryChainTip(famSize) }
				ui.Row().Key("gtile-chip-"+itemID).Label(tipFn).Tooltip(tipFn).Style(
					s.Position(s.Absolute), s.Top(8), s.Left(8), s.Height(20),
					s.Padding(0, 7), s.Background(s.RGBA(0, 0, 0, 0.42)),
					s.Align(s.Center), s.Gap(3),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
				).Children(func() {
					ui.Icon(icons.Layers).Style(s.Width(11), s.Height(11), s.TextColor(whiteText))
					ui.Text(strconv.Itoa(famSize)).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightSemibold),
						s.FontFeatures("tnum"), s.TextColor(whiteText), s.SingleLine(true),
					)
				})
			}

			ui.Show(func() bool { return capAlpha.Get() > 0.01 }, func() {
				capBox := ui.Column().Key("gtile-cap-"+itemID).Style(
					s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
					s.Padding(28, 10, 9, 10),
					ui.LiveOpacity(capAlpha),
					ui.LivePose(func() s.Transform {
						return s.Transform{Y: (1 - capAlpha.Get()) * 4}
					}),
				).IgnoreInput(true)
				capBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
					painter.FillGradient(rect, ui.LinearGradient{
						Angle: 180,
						From:  s.Transparent,
						To:    s.RGBA(0, 0, 0, 0.62),
					}, 0)
				})
				capBox.Children(func() {
					if words != "" {
						ui.Text(words).Style(s.FontSize(theme.FontSmall), s.TextColor(whiteText), s.MaxLines(2))
					}
					if sessTitle != "" {
						ui.Text(sessTitle).Style(
							s.Margin(2, 0, 0, 0), s.FontSize(theme.FontCaption),
							s.TextColor(s.RGBA(255, 255, 255, 0.70)), s.SingleLine(true),
						)
					}
				})
			})
		})
	})
}

func (st *galleryState) buildGalleryEmptyState() {
	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("gallery-empty").Style(
		s.Width(s.Fill), s.Padding(112, 0), s.Align(s.Center), s.Gap(8),
	).Children(func() {
		ui.Icon(icons.Images).Style(
			s.Width(28), s.Height(28), s.Margin(0, 0, 8, 0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
		ui.Text(func() string { return liveMessages(c).GalleryEmptyTitle() }).Style(
			s.FontSize(theme.FontBody), s.TextAlign(s.Center),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
		ui.Text(func() string { return liveMessages(c).GalleryEmptyBody() }).Style(
			s.MaxWidth(360), s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextAlign(s.Center),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

func (st *galleryState) buildGalleryNoMatchState() {
	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("gallery-no-match").Style(
		s.Width(s.Fill), s.Padding(96, 0), s.Align(s.Center),
	).Children(func() {
		ui.Text(func() string { return liveMessages(c).GalleryNoMatch() }).Style(
			s.FontSize(theme.FontControl), s.TextAlign(s.Center),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

func (st *galleryState) visibleItemsFor(query string) []pluginapi.MediaGalleryItem {
	q := strings.TrimSpace(query)
	source := st.allItems
	if st.useServerList && q != "" {
		source = st.searchItems
	}
	if q == "" {
		out := make([]pluginapi.MediaGalleryItem, len(source))
		copy(out, source)
		return out
	}
	out := make([]pluginapi.MediaGalleryItem, 0, len(source))
	for _, it := range source {
		if matchesGalleryQuery(it, q) {
			out = append(out, it)
		}
	}
	return out
}

func liveMessages(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return locales.In("zh-Hans")
}

func decodeJSON(raw json.RawMessage, out any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || out == nil {
		return false
	}
	return json.Unmarshal(trimmed, out) == nil
}

func marshalJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func firstNonEmpty(vals ...string) string {
	for _, item := range vals {
		if clean := strings.TrimSpace(item); clean != "" {
			return clean
		}
	}
	return ""
}
