// card.go 实现 ChatCardContributor：
// 对齐旧版 Electron ImageCard.tsx 与 image.css：240px 定高多块占位、双层流动点阵与估算百分比、
// 顶部滚动阶段/模型尺寸标题、650ms 模糊显影过渡、底部两端毛玻璃悬停条、右键 5 项、中性分类错误卡与框外无抖动闪烁。
package image

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// MatchToolCard 声明接管对话流中 image_generate 工具调用卡片的自绘。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p != nil && p.enabled.Load() && req.ToolName == domain.ToolName
}

// MatchDeliveryRow 不接管投递行。
func (p *Plugin) MatchDeliveryRow(stateplugins.DeliveryRowReq) bool { return false }

// BuildDeliveryRow 为空实现。
func (p *Plugin) BuildDeliveryRow(locales.Messages, stateplugins.DeliveryRowReq) {}

// BuildToolCard 根据进行中/错误/完成态渲染对应生图对话卡。
func (p *Plugin) BuildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	c := ui.Current()
	r := theme.Reader()
	p.ensureUISignals()
	p.uiMounted.Store(true)
	mountedAt := c.Now()

	ui.Column().Key("imggen-card-"+req.CallID).Style(
		s.Width(s.Fill), s.Gap(8), s.Align(s.Start),
	).Children(func() {
		if !req.Done {
			p.buildGeneratingCard(r, m, req, mountedAt)
			return
		}
		var det domain.ToolOutputDetails
		if len(req.Details) > 0 {
			_ = json.Unmarshal(req.Details, &det)
		}
		if req.IsError || len(det.Records) == 0 {
			p.buildErrorOrFallbackCard(r, m, req, det)
			return
		}
		p.buildCompletedCard(r, m, req, det, mountedAt)
	})
}

func (p *Plugin) buildGeneratingCard(r ui.Reader[theme.Palette], m locales.Messages, req stateplugins.ToolCardReq, mountedAt time.Time) {
	c := ui.Current()
	reducedFn := p.reduceMotionFn(r)
	initReduced := ui.Untrack(reducedFn)
	info := parseRunningProgress(req, mountedAt)
	expected := estimateExpectedMs(info.Model, info.Quality, info.Count, info.Edit)

	nowSig := ui.NewSignal(c.Now())
	if !initReduced {
		// 对齐 Electron useNow(running, 400)：百分比是读数而非逐帧节拍。
		var cancel func()
		var schedule func()
		schedule = func() {
			cancel = c.After(400*time.Millisecond, func() {
				nowSig.Set(c.Now())
				schedule()
			})
		}
		schedule()
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
	}

	progressOf := func() float64 {
		elapsedMs := max(0.0, float64(nowSig.Get().Sub(info.StartedAt).Milliseconds()))
		return estimateProgressAt(elapsedMs, expected)
	}
	captionFn := func() string {
		lm := liveMessages(c, m)
		if info.Retrying {
			return lm.ImgGenRetrying()
		}
		return stageLabelForProgress(lm, progressOf())
	}
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	anim.PlumeRollText("imggen-cap-"+req.CallID, captionFn, captionFn, theme.FontControl, mutedCol, mutedCol, false, initReduced)

	tileW, tileH := cardCanvasDims(info.Ratio, cardRowMaxWidth(req.Width))
	ui.Row().Key("imggen-row-"+req.CallID).Style(
		s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Start),
	).Children(func() {
		for idx := 0; idx < info.Count; idx++ {
			box := ui.Box().Key("imggen-canvas-"+req.CallID+"-"+strconv.Itoa(idx)).
				Label(func() string { return liveMessages(c, m).ImgGenGenerating() }).
				Style(
					s.Width(tileW), s.Height(tileH), s.Overflow(s.Clip),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
				)
			theme.RepaintOn(box, r)
			box.Draw(func(painter *ui.Painter, rect ui.Rect) {
				cur := r.Peek()
				drawDotMatrixCanvas(painter, rect, cur.RCard, cur, ui.Untrack(reducedFn))
			})
			if idx == info.Count-1 {
				box.Children(func() {
					ui.Box().Key("imggen-pct-"+req.CallID).Style(
						s.Position(s.Absolute), s.Right(10), s.Bottom(10), s.Padding(2, 10),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							shadowAlpha := float32(0.12 + 0.20*cur.DarkMix)
							return s.Of(
								s.Radius(cur.RBtn), s.Background(cur.Float),
								s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, shadowAlpha)}),
							)
						}),
					).IgnoreInput(true).Children(func() {
						ui.Text(func() string {
							return fmt.Sprintf("%d%%", int(math.Round(progressOf()*100)))
						}).Style(
							s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
							s.FontFeatures("tnum"), s.SingleLine(true),
						)
					})
				})
			}
		}
	})
}

func (p *Plugin) buildCompletedCard(r ui.Reader[theme.Palette], m locales.Messages, req stateplugins.ToolCardReq, det domain.ToolOutputDetails, mountedAt time.Time) {
	c := ui.Current()
	reducedFn := p.reduceMotionFn(r)
	initReduced := ui.Untrack(reducedFn)
	if formatCompletedCaption(peekMessages(c, m), det) != "" {
		capFn := func() string { return formatCompletedCaption(liveMessages(c, m), det) }
		mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
		anim.PlumeRollText("imggen-cap-"+req.CallID, capFn, capFn, theme.FontControl, mutedCol, mutedCol, false, initReduced)
	}

	var row ui.Element
	row = ui.Row().Key("imggen-row-"+req.CallID).Ref(&row).Style(
		s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Start),
	)

	var flashStartAt time.Time
	var flashKey string
	flashActive := false
	refreshFlash := func() bool {
		flashing, needScroll := p.checkCardFlash(c.Now(), req.CallID, det.Records)
		if flashing {
			nextKey := p.flashCallID + "|" + p.flashMedia + "|" + strconv.FormatInt(p.flashUntil.UnixNano(), 10)
			if flashKey != nextKey {
				flashKey = nextKey
				flashStartAt = c.Now()
			}
		}
		flashActive = flashing
		if needScroll && row.Valid() {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
		return flashing
	}
	refreshFlash()

	maxW := cardRowMaxWidth(req.Width)
	fallbackRatio := parseRunningProgress(req, mountedAt).Ratio
	tiles := make([]ui.Element, 0, len(det.Records))
	row.Children(func() {
		for i, rec := range det.Records {
			tEl := p.buildCompletedShot(r, m, req.PaneID, req.CallID, i, det.Records, rec, fallbackRatio, maxW, &flashActive, &flashStartAt)
			tiles = append(tiles, tEl)
		}
	})

	ui.Effect(func() {
		_ = p.watchUI()
		if refreshFlash() {
			for _, tEl := range tiles {
				if tEl.Valid() {
					tEl.Repaint()
				}
			}
		}
	})
}

func (p *Plugin) buildCompletedShot(
	r ui.Reader[theme.Palette],
	m locales.Messages,
	paneID, callID string,
	idx int,
	allRecs []domain.Record,
	rec domain.Record,
	fallbackRatio, maxW float32,
	flashActive *bool,
	flashStartAt *time.Time,
) ui.Element {
	c := ui.Current()
	reducedFn := p.reduceMotionFn(r)
	ratio := recordAspectRatio(rec, fallbackRatio)
	targetW, targetH := cardCanvasDims(ratio, maxW)

	var bmp *ui.Bitmap
	var loading bool
	if p.shellHost.MediaThumbBitmapState != nil && strings.TrimSpace(rec.MediaPath) != "" {
		bmp, loading = p.shellHost.MediaThumbBitmapState(rec.MediaPath, 800)
	}
	loaded := bmp != nil
	failed := !loaded && !loading

	hoveredSig := ui.NewSignal(false)
	var tile ui.Element
	tile = ui.Box().Key("imggen-canvas-"+callID+"-"+strconv.Itoa(idx)).Ref(&tile).Style(
		s.Width(targetW), s.Height(targetH), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
	).OnHover(hoveredSig.Set)

	theme.RepaintOn(tile, r)
	tile.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		if !loaded && !failed {
			drawDotMatrixCanvas(painter, rect, cur.RCard, cur, ui.Untrack(reducedFn))
		} else {
			painter.Fill(rect, cur.Ink.Alpha(0.05), cur.RCard)
		}
	})
	tile.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		if !*flashActive {
			return
		}
		cur := r.Peek()
		elapsed := float64(painter.Now().Sub(*flashStartAt).Milliseconds())
		drawCardFlashOutline(painter, rect, cur.RCard, cur, elapsed, ui.Untrack(reducedFn))
	})

	// 右键 5 项完整对齐旧版 Electron。
	tile.ContextMenu(func(menu *ui.Menu) {
		lm := peekMessages(c, m)
		menu.Item(lm.ImgGenMenuOpenInTab()).OnClick(func() { p.openCardImageInTab(lm, rec) })
		menu.Item(lm.ImgGenMenuAddToChat()).OnClick(func() { p.addCardImageToChat(lm, rec) })
		menu.Item(lm.ImgGenMenuCopy()).OnClick(func() { p.copyRecordImage(lm, rec) })
		menu.Separator()
		menu.Item(cardRevealMenuLabel(lm)).OnClick(func() { p.revealCardImageInFileManager(rec) })
		menu.Item(lm.ImgGenMenuDownload()).OnClick(func() { p.downloadRecordImage(lm, rec) })
	})

	tile.Children(func() {
		if failed {
			ui.Row().Key("imggen-load-err-"+rec.ID).Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(0, 16),
			).Children(func() {
				muted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
				ui.Icon(icons.Image).Style(s.Width(14), s.Height(14), s.TextColor(muted), s.NoShrink(true))
				ui.Text(func() string { return liveMessages(c, m).ImgGenLoadFailed() }).Style(
					s.FontSize(theme.FontControl), s.TextColor(muted), s.SingleLine(true),
				)
			})
			return
		}

		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:   "imggen-open-" + rec.ID,
			Label: func() string { return liveMessages(c, m).ImgGenMenuView() },
			Tone:  primitive.ToneBare,
			ExtraStyle: []s.Attr{
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
			},
			OnClick: func() {
				p.openCardLightboxFor(paneID, peekMessages(c, m), allRecs, idx, tile.Bounds(), r.Peek().RCard)
			},
			Children: func(_ primitive.InteractiveState) {
				if !loaded {
					return
				}
				ui.Show(func() bool { return !anim.LightboxOwnsSource(c, rec.MediaPath) }, func() {
					imgEl := ui.Image(bmp).Fit(ui.Cover)
					attrs := []s.Attr{s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0)}
					if !ui.Untrack(reducedFn) {
						reveal := ui.NewAnimated(0, ui.Animation{
							Duration:  time.Duration(cardFadeDurMs) * time.Millisecond,
							Ease:      theme.EasePlumeOut,
							NonMotion: true,
						})
						cancelReveal := ui.Current().After(0, func() { reveal.Set(1) })
						ui.OnCleanup(cancelReveal)
						attrs = append(attrs, ui.LiveOpacity(reveal))
					}
					imgEl.Style(attrs...)
				})
			},
		})

		ui.Show(func() bool {
			return loaded && (hoveredSig.Get() || tile.FocusWithin())
		}, func() {
			buildCardHoverActionBar(m, rec, func() {
				p.editCardImageWithAnnotate(peekMessages(c, m), rec)
			}, func() {
				p.downloadRecordImage(peekMessages(c, m), rec)
			})
		})
	})
	return tile
}

func (p *Plugin) buildErrorOrFallbackCard(r ui.Reader[theme.Palette], m locales.Messages, req stateplugins.ToolCardReq, det domain.ToolOutputDetails) {
	if det.ErrorInfo == nil && req.BuildFallback != nil {
		req.BuildFallback()
		return
	}
	c := ui.Current()
	model := strings.TrimSpace(det.ModelName)
	if model == "" {
		model = strings.TrimSpace(det.Model)
	}
	resolveText := func(lm locales.Messages) (title, note, detail string) {
		title = lm.ImgGenFailedTitle()
		note = strings.TrimSpace(det.Error)
		if note == "" {
			note = strings.TrimSpace(req.Result)
		}
		if info := det.ErrorInfo; info != nil {
			note = strings.TrimSpace(info.Summary)
			detail = strings.TrimSpace(info.Detail)
			switch info.Hint {
			case domain.ErrorHintBilling:
				title = lm.ImgGenQuotaSpent(model)
				if info.RetryAfterMs > 0 {
					note = lm.ImgGenResetsIn(formatRetrySpan(info.RetryAfterMs))
				} else {
					note = ""
				}
			case domain.ErrorHintKey:
				title = lm.ImgGenNotAllowed(model)
				note = lm.ImgGenNotAllowedHint()
			case domain.ErrorHintBlocked:
				title = lm.ImgGenRefused()
				note = lm.ImgGenRefusedHint()
			}
		}
		return title, note, detail
	}
	_, initNote, detail := resolveText(peekMessages(c, m))

	ui.Row().Key("imggen-err-"+req.CallID).Style(
		s.MaxWidth(420), s.Padding(10, 12), s.Gap(10), s.BorderWidth(1), s.Align(s.Start),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		ui.Box().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() {
			ui.Icon(icons.Image).Style(
				s.Width(16), s.Height(16),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})
		ui.Column().Style(s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(func() string {
				t, _, _ := resolveText(liveMessages(c, m))
				return t
			}).Style(
				s.FontSize(theme.FontBody),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			if initNote != "" {
				line := ui.Text(func() string {
					_, n, _ := resolveText(liveMessages(c, m))
					return n
				}).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
				if detail != "" {
					line.Tooltip(detail)
				}
			}
		})
	})
}
