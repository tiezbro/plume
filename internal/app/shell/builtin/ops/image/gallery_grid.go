// gallery_grid.go 实现画廊相册按本地日分组与等高自适应排版（Justify）网格：
// 对齐旧版 Electron GalleryGrid.tsx：本地化日标题（今天/昨天/同年/跨年）、无框圆角图块、
// 悬停 1.03 柔缓缩放、左上多步谱系角标及底部双行渐变悬浮说明条。
package image

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	galleryTileThumb         = 800
	galleryGridGap   float32 = 8
	galleryTargetW   float32 = 220
	galleryTargetN   float32 = 150
)

var zhWeekdays = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

func formatGalleryDayHeading(locale string, m locales.Messages, day, now time.Time) string {
	nowLocal := now.In(time.Local)
	today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, time.Local)
	// 按日历退一天，不减 24 小时，兼容夏令时切换日。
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

func (p *Plugin) buildGalleryGrid(
	m locales.Messages,
	entries []domain.GalleryEntry,
	idx domain.GalleryIndex,
	narrow bool,
	gridW float32,
) {
	sections := domain.GroupByLocalDay(entries)
	targetH := galleryTargetW
	if narrow {
		targetH = galleryTargetN
	}
	c := ui.Current()
	r := theme.Reader()
	now := c.Now()
	p.detailMotion.beginTileFrame()

	ui.Column().Key("gallery-grid").Style(s.Width(s.Fill)).Children(func() {
		for _, sec := range sections {
			secDay := sec.Day
			dayKey := secDay.Format("2006-01-02")
			aspects := make([]float32, len(sec.Items))
			for i, item := range sec.Items {
				aspects[i] = domain.AspectOf(item.Record.Width, item.Record.Height, item.Record.AspectRatio)
			}
			rows := domain.Justify(aspects, gridW, targetH, galleryGridGap)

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
						return formatGalleryDayHeading(loc, liveMessages(c, m), secDay, now)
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
								entry := sec.Items[placed.Index]
								p.buildGalleryTile(m, entry, placed.Width, placed.Height, idx.FamilySizes[entry.Record.MediaPath])
							}
						})
					}
				})
			})
		}
	})
}

func (p *Plugin) buildGalleryTile(
	m locales.Messages,
	entry domain.GalleryEntry,
	tileW, tileH float32,
	familySize int,
) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := p.reduceMotionFn(r)
	media := entry.Record.MediaPath
	words := entryAskWords(entry.Record)
	sessTitle := p.liveSessionTitle(entry.Record)
	whiteText := s.RGBA(255, 255, 255, 0.96)

	hoveredSig := ui.NewSignal(false)
	var tile ui.Element
	hideForFlight := func() bool {
		_ = p.motionRev.Get()
		return p.detailMotion.hidesTile(media)
	}
	tile = primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "gtile-" + media,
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
				rect = p.detailMotion.tileBounds[media]
			}
			curNow := time.Now()
			if ctx := ui.Current(); ctx != nil {
				curNow = ctx.Now()
			}
			p.openGalleryMediaFrom(media, rect, r.Peek().RBtn, curNow, ui.Untrack(reducedFn))
		},
	})
	tile.Draw(func(_ *ui.Painter, rect ui.Rect) {
		p.detailMotion.recordTileBounds(media, rect)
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
			imgWrap := ui.Box().Key("gtile-img-"+media).Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				ui.LivePose(ui.AnimatedPose{Scale: scaleAnim}),
			).IgnoreInput(true)
			imgWrap.Children(func() {
				if bmp, _ := p.thumbBitmapState(media, galleryTileThumb); bmp != nil {
					ui.Image(bmp).Fit(ui.Cover).Style(
						s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
					)
				}
			})

			if familySize > 1 {
				tipFn := func() string { return liveMessages(c, m).GalleryChainTip(familySize) }
				ui.Row().Key("gtile-chip-"+media).Label(tipFn).Tooltip(tipFn).Style(
					s.Position(s.Absolute), s.Top(8), s.Left(8), s.Height(20),
					s.Padding(0, 7), s.Background(s.RGBA(0, 0, 0, 0.42)),
					s.Align(s.Center), s.Gap(3),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
				).Children(func() {
					ui.Icon(icons.Layers).Style(s.Width(11), s.Height(11), s.TextColor(whiteText))
					ui.Text(strconv.Itoa(familySize)).Style(
						s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightSemibold),
						s.FontFeatures("tnum"), s.TextColor(whiteText), s.SingleLine(true),
					)
				})
			}

			ui.Show(func() bool { return capAlpha.Get() > 0.01 }, func() {
				capBox := ui.Column().Key("gtile-cap-"+media).Style(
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

func (p *Plugin) buildGalleryEmptyState(m locales.Messages) {
	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("gallery-empty").Style(
		s.Width(s.Fill), s.Padding(112, 0), s.Align(s.Center), s.Gap(8),
	).Children(func() {
		ui.Icon(icons.Images).Style(
			s.Width(28), s.Height(28), s.Margin(0, 0, 8, 0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
		ui.Text(func() string { return liveMessages(c, m).GalleryEmptyTitle() }).Style(
			s.FontSize(theme.FontBody), s.TextAlign(s.Center),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
		ui.Text(func() string { return liveMessages(c, m).GalleryEmptyBody() }).Style(
			s.MaxWidth(360), s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextAlign(s.Center),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

func (p *Plugin) buildGalleryNoMatchState(m locales.Messages) {
	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("gallery-no-match").Style(
		s.Width(s.Fill), s.Padding(96, 0), s.Align(s.Center),
	).Children(func() {
		ui.Text(func() string { return liveMessages(c, m).GalleryNoMatch() }).Style(
			s.FontSize(theme.FontControl), s.TextAlign(s.Center),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}

func isGalleryZhLocale(locale string) bool {
	low := strings.ToLower(strings.TrimSpace(locale))
	return low == "" || strings.HasPrefix(low, "zh")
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

func (p *Plugin) resolvedPanelWidth(availW float32) (curW, maxW float32) {
	if p.panelWidth <= 0 {
		if saved := p.Store().PanelWidth(); saved >= galleryPanelMinW && saved <= galleryPanelMaxW {
			p.panelWidth = saved
		} else {
			p.panelWidth = galleryPanelDefaultW
		}
	}
	maxW = galleryPanelMaxW
	if availW > 0 {
		maxW = min(galleryPanelMaxW, max(galleryPanelMinW, availW*0.48))
	}
	return min(max(p.panelWidth, galleryPanelMinW), maxW), maxW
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
