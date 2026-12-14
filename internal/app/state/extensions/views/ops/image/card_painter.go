// card_painter.go 实现对话流生图卡片的双层 9×9px 流动点阵绘制、指数进度估算、
// 5 阶段/错误分类文案映射、框外 4px 单次闪烁轮廓绘制、滚动字幕及画布尺寸计算纯函数。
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

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

var (
	cardLBGlassBg     = s.RGBA(20, 20, 22, 0.72)
	cardLBGlassBorder = s.RGBA(255, 255, 255, 0.14)
	cardLBWhite       = s.RGBA(255, 255, 255, 0.92)
	cardLBIconBtnAttr = s.Hover(s.Background(s.RGBA(255, 255, 255, 0.14)))
)

func cardParseRunningProgress(st cardState) cardRunningInfo {
	info := cardRunningInfo{
		Ratio:     1.0,
		Count:     1,
		StartedAt: st.mountedAt,
	}
	if !st.startedAt.IsZero() {
		info.StartedAt = st.startedAt
	}
	ratioStr := st.aspectRatio

	var prog cardProgressPayload
	hasProg := false
	if st.liveOverride != nil {
		prog = *st.liveOverride
		hasProg = true
	} else if p, ok := cardLastProgressPayload(st.liveOutput); ok {
		prog = p
		hasProg = true
	} else if p, ok := cardLastProgressPayload(st.partial); ok {
		prog = p
		hasProg = true
	}

	if hasProg {
		if prog.AspectRatio != "" {
			ratioStr = prog.AspectRatio
		}
		if prog.Count > 0 {
			info.Count = min(4, max(1, prog.Count))
		}
		info.Model = cardFirstNonEmpty(prog.Model, prog.ModelName)
		info.Quality = prog.Quality
		info.Edit = prog.Edit
		info.Retrying = prog.Retry != nil
		if prog.StartedAt > 0 {
			info.StartedAt = time.UnixMilli(prog.StartedAt)
		}
		if prog.ShapeHint > 0 && ratioStr == "" {
			info.Ratio = cardClampRatio(float32(prog.ShapeHint))
		}
	}

	if len(st.inputRaw) > 0 {
		var args struct {
			AspectRatio string   `json:"aspect_ratio"`
			Count       int      `json:"count"`
			Quality     string   `json:"quality"`
			Model       string   `json:"model"`
			Images      []string `json:"images"`
			References  []string `json:"references"`
		}
		if json.Unmarshal(st.inputRaw, &args) == nil {
			if ratioStr == "" {
				ratioStr = args.AspectRatio
			}
			if info.Count == 1 && args.Count > 0 {
				info.Count = min(4, max(1, args.Count))
			}
			if info.Quality == "" {
				info.Quality = args.Quality
			}
			if info.Model == "" {
				info.Model = args.Model
			}
			if !info.Edit && (len(args.Images) > 0 || len(args.References) > 0) {
				info.Edit = true
			}
		}
	}
	if parsed, ok := cardParseAspectRatioText(ratioStr); ok {
		info.Ratio = cardClampRatio(parsed)
	}
	return info
}

func cardBaseEstimateMs(modelID string) float64 {
	id := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case strings.Contains(id, "gpt-image"), strings.Contains(id, "chatgpt-image"), strings.Contains(id, "dall-e"):
		return 45_000
	case strings.Contains(id, "pro-image"), strings.Contains(id, "imagen-4.0-ultra"), strings.Contains(id, "seedream"):
		return 35_000
	default:
		return 22_000
	}
}

// cardEstimateExpectedMs 对齐旧版 Electron progress.ts 的生图预期耗时估算。
func cardEstimateExpectedMs(modelID, quality string, count int, edit bool) float64 {
	detail := 1.0
	switch strings.ToLower(strings.TrimSpace(quality)) {
	case "max":
		detail = 2.6
	case "high":
		detail = 1.5
	case "low":
		detail = 0.8
	}
	if count < 1 {
		count = 1
	}
	editFactor := 1.0
	if edit {
		editFactor = 1.15
	}
	return cardBaseEstimateMs(modelID) * detail * (1 + 0.12*float64(count-1)) * editFactor
}

// cardEstimateProgressAt 按指数曲线估算当前生图进度，上限 0.96 永不伪造 100%。
func cardEstimateProgressAt(elapsedMs, expectedMs float64) float64 {
	if elapsedMs <= 0 || expectedMs <= 0 {
		return 0
	}
	return cardEstimateCeiling * (1 - math.Exp((-elapsedMs*2)/expectedMs))
}

func cardStageLabelForProgress(m locales.Messages, progress float64) string {
	switch {
	case progress < 0.12:
		return m.ImgGenStageBrief()
	case progress < 0.38:
		return m.ImgGenStageDraft()
	case progress < 0.66:
		return m.ImgGenStageScene()
	case progress < 0.88:
		return m.ImgGenStageDetail()
	default:
		return m.ImgGenStageFinish()
	}
}

// cardFormatRetrySpan 按 45s / 12m / 1h 53m 格式输出额度恢复等待时长。
func cardFormatRetrySpan(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 60_000 {
		secs := int64(math.Round(float64(ms) / 1000.0))
		if secs < 1 {
			secs = 1
		}
		return fmt.Sprintf("%ds", secs)
	}
	minutes := int64(math.Round(float64(ms) / 60_000.0))
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
}

// cardRevealEaseOut 返回 [0, 1] 的显影/淡入进度与是否仍在动画中（cubic ease-out）。
func cardRevealEaseOut(elapsedMs, durMs float64, reduced bool) (progress float32, active bool) {
	if reduced || durMs <= 0 || elapsedMs >= durMs {
		return 1, false
	}
	if elapsedMs <= 0 {
		return 0, true
	}
	t := elapsedMs / durMs
	inv := 1.0 - t
	return float32(1.0 - inv*inv*inv), true
}

func cardFormatCompletedCaption(m locales.Messages, st cardState) string {
	var parts []string
	if model := st.displayModel(); model != "" {
		parts = append(parts, model)
	}
	if len(st.shots) == 1 && st.shots[0].Width > 0 && st.shots[0].Height > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", st.shots[0].Width, st.shots[0].Height))
	}
	if missing := st.requestedCount - len(st.shots); missing > 0 {
		parts = append(parts, m.ImgGenPartial(missing))
	}
	return strings.Join(parts, " · ")
}

func cardResolveErrorText(lm locales.Messages, st cardState) (title, note, detail string) {
	if st.sessionDeleted {
		return lm.ImgGenLoadFailed(), "", ""
	}
	title = lm.ImgGenFailedTitle()
	note = cardFirstNonEmpty(st.errorText, st.result, st.summary)
	model := st.displayModel()
	if info := st.errorInfo; info != nil {
		note = strings.TrimSpace(info.Summary)
		detail = strings.TrimSpace(info.Detail)
		switch info.Hint {
		case cardErrorHintBilling:
			title = lm.ImgGenQuotaSpent(model)
			if info.RetryAfterMs > 0 {
				note = lm.ImgGenResetsIn(cardFormatRetrySpan(info.RetryAfterMs))
			} else {
				note = ""
			}
		case cardErrorHintKey:
			title = lm.ImgGenNotAllowed(model)
			note = lm.ImgGenNotAllowedHint()
		case cardErrorHintBlocked:
			title = lm.ImgGenRefused()
			note = lm.ImgGenRefusedHint()
		}
	}
	return title, note, detail
}

func cardRowMaxWidth(reqWidth float32) float32 {
	if reqWidth > 0 {
		return max(float32(160), reqWidth)
	}
	return 560
}

func cardCanvasDims(ratio, maxW float32) (w, h float32) {
	if ratio <= 0 {
		ratio = 1.0
	}
	w = min(maxW, cardCanvasHeight*ratio)
	h = cardCanvasHeight
	if w < cardCanvasHeight*ratio {
		h = max(float32(120), w/ratio)
	}
	return w, h
}

func cardShotAspectRatio(sh cardShot, fallback float32) float32 {
	if sh.Width > 0 && sh.Height > 0 {
		return cardClampRatio(float32(sh.Width) / float32(sh.Height))
	}
	if parsed, ok := cardParseAspectRatioText(sh.AspectRatio); ok {
		return cardClampRatio(parsed)
	}
	if fallback > 0 {
		return cardClampRatio(fallback)
	}
	return 1.0
}

func cardParseAspectRatioText(ratio string) (float32, bool) {
	parts := strings.Split(strings.TrimSpace(ratio), ":")
	if len(parts) != 2 {
		return 0, false
	}
	a, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	b, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil || a <= 0 || b <= 0 {
		return 0, false
	}
	return float32(a / b), true
}

func cardClampRatio(r float32) float32 {
	return min(float32(3.0), max(float32(0.35), r))
}

func cardEaseInOutSine(t float64) float64 {
	return 0.5 - 0.5*math.Cos(math.Pi*t)
}

func cardLerpF64(a, b, t float64) float64 {
	return a + (b-a)*t
}

// drawCardDotMatrixCanvas 绘制与旧版 Electron image.css 及 c9e681b7 对齐的双层 9×9px 流动点阵画布：
// 底层淡点阵（42% ink，0.85px 半径）随两团柔边光斑 3.2s 交替漂移；
// 上层亮点阵（70% ink，1.15px 半径）随 135° 斜向光带 2.4s 从左上扫向右下；
// reduced 模式下停留在静态参考帧且零重绘。
func drawCardDotMatrixCanvas(painter *ui.Painter, r ui.Rect, radius float32, pal theme.Palette, reduced bool) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	painter.Fill(r, pal.Ink.Alpha(0.05), radius)

	var b1x, b1y, b2x, b2y float64
	sweepPos := -1.0
	if reduced {
		b1x, b1y = 1.0, 0.0
		b2x, b2y = 0.0, 0.75
	} else {
		nowMs := float64(painter.Now().UnixMilli())
		driftCycle := math.Mod(nowMs, 6400.0) / 3200.0
		if driftCycle > 1.0 {
			driftCycle = 2.0 - driftCycle
		}
		if driftCycle <= 0.5 {
			p := cardEaseInOutSine(driftCycle * 2.0)
			b1x = cardLerpF64(1.0, 0.35, p)
			b1y = cardLerpF64(0.0, 1.0, p)
			b2x = cardLerpF64(0.0, 0.75, p)
			b2y = cardLerpF64(0.75, 0.15, p)
		} else {
			p := cardEaseInOutSine((driftCycle - 0.5) * 2.0)
			b1x = cardLerpF64(0.35, 0.0, p)
			b1y = cardLerpF64(1.0, 0.15, p)
			b2x = cardLerpF64(0.75, 1.0, p)
			b2y = cardLerpF64(0.15, 1.0, p)
		}
		sweepT := cardEaseInOutSine(math.Mod(nowMs, 2400.0) / 2400.0)
		sweepPos = cardLerpF64(-0.32, 1.32, sweepT)
	}

	const step float32 = 9.0
	invW := 1.0 / float64(r.W)
	invH := 1.0 / float64(r.H)
	startX := r.X + float32(math.Mod(float64(r.W), float64(step)))*0.5 + step*0.5
	startY := r.Y + float32(math.Mod(float64(r.H), float64(step)))*0.5 + step*0.5

	painter.Clip(r, radius, func() {
		for y := startY; y < r.Y+r.H; y += step {
			v := (float64(y) - float64(r.Y)) * invH
			dy1 := (v - b1y) / 0.45
			dy2 := (v - b2y) / 0.375
			dy1Sq := dy1 * dy1
			dy2Sq := dy2 * dy2
			for x := startX; x < r.X+r.W; x += step {
				u := (float64(x) - float64(r.X)) * invW
				dx1 := (u - b1x) / 0.45
				dx2 := (u - b2x) / 0.375
				m1 := max(0.0, 1.0-math.Sqrt(dx1*dx1+dy1Sq))
				m2 := max(0.0, 1.0-math.Sqrt(dx2*dx2+dy2Sq))
				if baseMask := m1 + m2*(1.0-m1); baseMask > 0.03 {
					const rad float32 = 0.85
					dotRect := ui.Rect{X: x - rad, Y: y - rad, W: rad * 2, H: rad * 2}
					painter.Fill(dotRect, pal.Ink.Alpha(float32(0.42*baseMask)), rad)
				}
				if !reduced {
					if dist := math.Abs((u+v)*0.5 - sweepPos); dist < 0.24 {
						if sweepMask := 0.5 * (1.0 + math.Cos(math.Pi*dist/0.24)); sweepMask > 0.04 {
							const rad float32 = 1.15
							dotRect := ui.Rect{X: x - rad, Y: y - rad, W: rad * 2, H: rad * 2}
							painter.Fill(dotRect, pal.Ink.Alpha(float32(0.70*sweepMask)), rad)
						}
					}
				}
			}
		}
	})
	if !reduced {
		painter.AnimationFrameRate(30)
	}
}

// drawCardFlashOutline 在画布外缘绘制 4px 单次淡入淡出轮廓光圈，不改变任何布局尺寸避免抖动。
func drawCardFlashOutline(painter *ui.Painter, r ui.Rect, radius float32, pal theme.Palette, elapsedMs float64, reduced bool) {
	if reduced || elapsedMs < 0 || elapsedMs > cardFlashDelayMs+cardFlashDurMs {
		return
	}
	if elapsedMs < cardFlashDelayMs {
		painter.AnimationFrame()
		return
	}
	t := (elapsedMs - cardFlashDelayMs) / cardFlashDurMs
	var alpha float64
	if t <= 0.25 {
		alpha = 0.55 * (t / 0.25)
	} else {
		rem := 1.0 - (t-0.25)/0.75
		alpha = 0.55 * rem * rem
	}
	if alpha > 0.01 {
		outRect := ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}
		painter.Border(outRect, pal.Accent.Alpha(float32(alpha)), 4, radius+2)
	}
	painter.AnimationFrame()
}

// buildCardCaption 渲染顶部单行阶段/说明滚动字幕：文案切换时经 theme.MotionAttr 轻落过渡，减弱动效态瞬切。
func buildCardCaption(
	r ui.Reader[theme.Palette],
	key string,
	textFn func() string,
	reducedOf func() bool,
) {
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	rollAttr := theme.MotionAttr(motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: 160 * time.Millisecond, Ease: motion.EaseOutStrong},
			Opacity:      true,
			Pose:         true,
			ExitDuration: 70 * time.Millisecond,
			ExitEase:     motion.EaseIn,
			AfterExits:   true,
		},
		Enter:    s.Of(s.Y(-5), s.Opacity(0)),
		Exit:     s.Of(s.Y(5), s.Opacity(0)),
		HasEnter: true,
		HasExit:  true,
	})
	ui.Box().Key(key).Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(textFn, func(txt string) {
			if txt == "" {
				return
			}
			ui.Text(txt).Key(key+"-t-"+txt).Style(
				s.FontSize(theme.FontControl),
				s.FontFeatures("tnum"),
				s.TextColor(mutedCol),
				s.SingleLine(true),
				s.Dynamic(func() s.Attr {
					if reducedOf() {
						return s.Attr{}
					}
					return rollAttr
				}),
			)
		})
	})
}

func cardLightboxChromeSpec(reduced bool) motion.Spec {
	if reduced {
		return motion.Spec{
			Transition: ui.Transition{
				Animation:    ui.Animation{Duration: -1},
				Opacity:      true,
				Pose:         true,
				ExitDuration: -1,
			},
		}
	}
	return motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: motion.DurationLightboxBackdrop, Ease: motion.EaseOut},
			Opacity:      true,
			Pose:         true,
			ExitDuration: motion.DurationLightboxBackdrop,
			ExitEase:     motion.SatinBack,
		},
		Enter:    s.Opacity(0),
		Exit:     s.Opacity(0),
		HasEnter: true,
		HasExit:  true,
	}
}

func (ctrl *cardController) buildLightboxChrome(zoomIn, zoomOut func()) {
	c := ctrl.c
	r := ctrl.r
	locStr := func(fn func(locales.Messages) string) func() string {
		return func() string { return fn(cardLiveMessages(c)) }
	}
	chromeMotionAttr := s.Dynamic(func() s.Attr {
		return theme.MotionAttr(cardLightboxChromeSpec(ctrl.reducedOf()))
	})
	hoverAttr := theme.HoverOf(r)
	glassBtn := func(key string, ic *ui.SVG, label, tip func(locales.Messages) string, tipSide theme.TooltipPlacement, onClick func()) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key, Label: locStr(label), Tooltip: locStr(tip), TooltipPlacement: tipSide,
			Tone: primitive.ToneBare, Width: 30, Height: 30, CustomRadius: 15, Justify: s.Center,
			ExtraStyle: []s.Attr{cardLBIconBtnAttr, hoverAttr}, OnClick: onClick,
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup(key+"-ic", ic, 15, cardLBWhite)
			},
		})
	}
	curShot := func() (cardShot, bool) {
		st := ctrl.stateSig.Peek()
		idx := ctrl.lbIdxSig.Peek()
		if idx < 0 || idx >= len(st.shots) {
			return cardShot{}, false
		}
		return st.shots[idx], true
	}

	// 右上角毛玻璃工具条（批注 / 复制含 1500ms 绿勾 / 下载 / 关闭）。
	ui.Row().Key(ctrl.cardKey+"-lb-topbar").Style(
		s.Position(s.Absolute), s.Top(16), s.Right(20), s.Align(s.Center), chromeMotionAttr,
	).PassThrough(true).Children(func() {
		ui.Row().Key(ctrl.cardKey+"-lb-toolbar").Style(
			s.Padding(4), s.Gap(2), s.Radius(19), s.Background(cardLBGlassBg),
			s.BorderWidth(1), s.BorderColor(cardLBGlassBorder), s.Align(s.Center),
		).Children(func() {
			if ctrl.deps.Annotate != nil {
				glassBtn(
					ctrl.cardKey+"-lb-annotate", icons.Pencil,
					locales.Messages.AnnotateButton, locales.Messages.AnnotateButtonTooltip,
					theme.TooltipBottom,
					func() {
						if sh, ok := curShot(); ok {
							ctrl.closeLightbox()
							ctrl.triggerAnnotate(sh)
						}
					},
				)
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: ctrl.cardKey + "-lb-copy", Label: locStr(locales.Messages.LightboxCopyLabel),
				Tooltip: locStr(locales.Messages.LightboxCopyTooltip), TooltipPlacement: theme.TooltipBottom,
				Tone: primitive.ToneBare, Width: 30, Height: 30, CustomRadius: 15, Justify: s.Center,
				ExtraStyle: []s.Attr{cardLBIconBtnAttr, hoverAttr},
				OnClick: func() {
					if sh, ok := curShot(); ok {
						ctrl.dispatchActionWithApplied(sh, cardActionCopy, nil, ctrl.markLightboxCopied)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Show(ctrl.lbCopiedSig.Get, func() {
						ui.Icon(icons.Check).Style(s.Width(15), s.Height(15), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })))
					}, func() {
						action.AnimatedIconGroup(ctrl.cardKey+"-lb-copy-ic", icons.Copy, 15, cardLBWhite)
					})
				},
			})
			glassBtn(
				ctrl.cardKey+"-lb-save", icons.Download,
				locales.Messages.LightboxSaveAsLabel, locales.Messages.LightboxSaveAsTooltip,
				theme.TooltipBottom,
				func() {
					if sh, ok := curShot(); ok {
						ctrl.downloadShot(sh)
					}
				},
			)
			glassBtn(
				ctrl.cardKey+"-lb-close", icons.Close,
				locales.Messages.LightboxCloseLabel, locales.Messages.SettingsCloseTooltip,
				theme.TooltipBottom, ctrl.closeLightbox,
			)
		})
	})

	// 左下角毛玻璃缩放条（- / 真实缩放% / + / 适应）。
	ui.Row().Key(ctrl.cardKey+"-lb-zoombar").Style(
		s.Position(s.Absolute), s.Left(20), s.Bottom(20), s.Padding(4, 6), s.Gap(2), s.Radius(19),
		s.Background(cardLBGlassBg), s.BorderWidth(1), s.BorderColor(cardLBGlassBorder),
		s.Align(s.Center), chromeMotionAttr,
	).Children(func() {
		glassBtn(
			ctrl.cardKey+"-lb-zoom-out", icons.ZoomOut,
			locales.Messages.LightboxZoomOutLabel, locales.Messages.LightboxZoomOutTooltip,
			theme.TooltipTop, zoomOut,
		)
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: ctrl.cardKey + "-lb-zoom-pct", Label: locStr(locales.Messages.LightboxZoomResetLabel),
			Tooltip: locStr(locales.Messages.LightboxZoomResetTooltip), TooltipPlacement: theme.TooltipTop,
			Tone: primitive.ToneBare, Height: 28, Padding: s.Padding(0, 8), CustomRadius: 14, Justify: s.Center,
			ExtraStyle: []s.Attr{cardLBIconBtnAttr, hoverAttr}, OnClick: ctrl.resetLightboxTransform,
			Children: func(_ primitive.InteractiveState) {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", max(1, int(math.Round(float64(ctrl.lbFitScaleSig.Get()*ctrl.lbScaleSig.Get())*100))))
				}).Style(s.FontSize(12), s.TextColor(cardLBWhite), s.FontFeatures("tnum"), s.SingleLine(true))
			},
		})
		glassBtn(
			ctrl.cardKey+"-lb-zoom-in", icons.ZoomIn,
			locales.Messages.LightboxZoomInLabel, locales.Messages.LightboxZoomInTooltip,
			theme.TooltipTop, zoomIn,
		)
		ui.Show(ctrl.lbTransformedSig.Get, func() {
			glassBtn(
				ctrl.cardKey+"-lb-zoom-fit", icons.Maximize2,
				locales.Messages.LightboxZoomFitLabel, locales.Messages.LightboxZoomFitTooltip,
				theme.TooltipTop, ctrl.resetLightboxTransform,
			)
		})
	})

	// 多图时展示底部居中页码胶囊与左右翻页箭头。
	ui.Show(func() bool { return len(ctrl.stateSig.Get().shots) > 1 }, func() {
		ui.Row().Key(ctrl.cardKey+"-lb-pager-wrap").Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(22), s.Justify(s.Center), chromeMotionAttr,
		).PassThrough(true).Children(func() {
			ui.Row().Key(ctrl.cardKey+"-lb-pager").Style(
				s.Height(30), s.Padding(0, 12), s.Radius(15), s.Background(cardLBGlassBg),
				s.BorderWidth(1), s.BorderColor(cardLBGlassBorder), s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d / %d", ctrl.lbIdxSig.Get()+1, len(ctrl.stateSig.Get().shots))
				}).Style(s.FontSize(12.5), s.TextColor(s.RGBA(255, 255, 255, 0.88)), s.FontFeatures("tnum"), s.SingleLine(true))
			})
		})
		ctrl.buildLightboxNavButton(ctrl.cardKey+"-lb-prev", s.Left(20), icons.ChevronLeft, locStr(locales.Messages.LightboxPrev), -1, chromeMotionAttr)
		ctrl.buildLightboxNavButton(ctrl.cardKey+"-lb-next", s.Right(20), icons.Chevron, locStr(locales.Messages.LightboxNext), 1, chromeMotionAttr)
	})
}

func (ctrl *cardController) buildLightboxNavButton(
	key string,
	sideAttr s.Attr,
	ic *ui.SVG,
	labelFn func() string,
	delta int,
	chromeMotionAttr s.Attr,
) {
	ui.Box().Key(key+"-wrap").Style(
		s.Position(s.Absolute), sideAttr, s.Top(0), s.Bottom(0),
		s.Align(s.Center), s.Justify(s.Center), chromeMotionAttr,
	).PassThrough(true).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key, Label: labelFn, Tone: primitive.ToneBare, Width: 36, Height: 36, CustomRadius: 18, Justify: s.Center,
			ExtraStyle: []s.Attr{
				s.Background(cardLBGlassBg), s.BorderWidth(1), s.BorderColor(cardLBGlassBorder),
				s.Hover(s.Background(s.RGBA(255, 255, 255, 0.24))), theme.HoverOf(ctrl.r),
			},
			OnClick: func() { ctrl.stepLightbox(delta) },
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup(key+"-ic", ic, 18, cardLBWhite)
			},
		})
	})
}
