// card.go 实现 V18 生图工具卡原生视图入口 BuildCard：
// 1:1 还原 c9e681b7 对话流生图卡片（240px 定高多画布流动点阵、指数进度百分比与重试切换、
// 顶部模型/尺寸说明、异步位图显影、悬停毛玻璃工具栏、右键菜单、窗口隔离多图灯箱与中性分类错误卡）。
package image

import (
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildCard 渲染 plume.image 的 image_generate 原生工具调用卡片（V18）。
// 从 v.InitialContext 与 v.Subscribe 解析实时进度、重试、完成图集与错误/失效状态，
// 通过 deps.Bitmap、deps.Annotate、deps.ApplyResult、deps.Flight、deps.SaveMedia、deps.RevealMedia 与 media_gallery.action 完成全部交互。
func BuildCard(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	mountedAt := c.Now()

	fallbackSID := cardFirstNonEmpty(v.SessionID, v.OwnerSessionID)
	initState := cardParseInitialState(v.InitialContext, fallbackSID, v.PaneID, "", mountedAt)
	ctrl := newCardController(c, r, v, deps, initState)
	ui.OnCleanup(ctrl.dispose)

	if v.Subscribe != nil {
		unsub := v.Subscribe(func(topic string, payload json.RawMessage) {
			if ctrl.disposed {
				return
			}
			cur := *ctrl.stateSig.Peek()
			next, changed, flash := cardApplySubscribeEvent(cur, v.SurfaceID, topic, payload, c.Now())
			if changed {
				ctrl.stateSig.Set(&next)
				if next.sessionDeleted && ctrl.lbOpenSig.Peek() {
					ctrl.closeLightbox()
				}
				if !flash && next.phase() == cardPhaseCompleted && consumePendingCardLocate(next, c.Now()) {
					flash = true
				}
			}
			if flash {
				ctrl.triggerFlash(c.Now())
			}
		})
		if unsub != nil {
			ui.OnCleanup(unsub)
		}
	}
	if c != nil && initState.phase() == cardPhaseCompleted {
		c.Post(func() {
			if !ctrl.disposed && consumePendingCardLocate(*ctrl.stateSig.Peek(), c.Now()) {
				ctrl.triggerFlash(c.Now())
			}
		})
	}

	ui.Column().Key(ctrl.cardKey).Style(
		s.Width(s.Fill), s.Gap(8), s.Align(s.Start),
	).Children(func() {
		ui.DynamicOn(func() cardPhase {
			return ctrl.stateSig.Get().phase()
		}, func(phase cardPhase) {
			switch phase {
			case cardPhaseGenerating:
				ctrl.buildGeneratingCard()
			case cardPhaseCompleted:
				ctrl.buildCompletedCard()
			default:
				ctrl.buildErrorCard()
			}
		})

		ui.Show(func() bool { return ctrl.actionErrSig.Get() != "" }, func() {
			ctrl.buildActionErrorRow()
		})
	})

	ctrl.buildCardLightbox()
}

func (ctrl *cardController) readMaxWidth() float32 {
	if ctrl.v.Width != nil {
		return cardRowMaxWidth(ctrl.v.Width.Get())
	}
	return cardRowMaxWidth(0)
}

func buildCardRootKey(v pluginsurface.View, st cardState) string {
	panePfx := ""
	if pid := strings.TrimSpace(v.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	idSeg := cardFirstNonEmpty(st.callID, v.SurfaceID, st.sessionID, "image")
	return "imggen-card-" + panePfx + idSeg
}

func cardRevealMenuLabel(m locales.Messages) string {
	switch runtime.GOOS {
	case "darwin":
		return m.ImgGenMenuRevealFinder()
	case "windows":
		return m.ImgGenMenuRevealExplorer()
	default:
		return m.ImgGenMenuRevealOther()
	}
}

func (ctrl *cardController) triggerFlash(now time.Time) {
	if ctrl.disposed {
		return
	}
	ctrl.flashActive = true
	ctrl.flashStartAt = now
	ctrl.flashUntil = now.Add(2200 * time.Millisecond)
	ctrl.needScroll = true
	ctrl.flashRevSig.Set(ctrl.flashRevSig.Peek() + 1)
}

func (ctrl *cardController) isFlashing(now time.Time) bool {
	if !ctrl.flashActive || ctrl.flashUntil.IsZero() || now.After(ctrl.flashUntil) {
		ctrl.flashActive = false
		return false
	}
	return true
}

func (ctrl *cardController) setActionError(msg string) {
	if ctrl.disposed {
		return
	}
	ctrl.actionErrSig.Set(strings.TrimSpace(msg))
}

func (ctrl *cardController) clearActionError() {
	if ctrl.disposed {
		return
	}
	if ctrl.actionErrSig.Peek() != "" {
		ctrl.actionErrSig.Set("")
	}
}

func (ctrl *cardController) buildGeneratingCard() {
	c := ctrl.c
	r := ctrl.r
	nowSig := ui.NewSignal(c.Now())

	var cancelTick func()
	stopTick := func() {
		if cancelTick != nil {
			cancelTick()
			cancelTick = nil
		}
	}
	var scheduleTick func()
	scheduleTick = func() {
		stopTick()
		if ui.Untrack(ctrl.reducedOf) {
			return
		}
		// 对齐 Electron useNow(running, 400)：百分比为 400ms 读数节拍而非逐帧驱动。
		cancelTick = c.After(400*time.Millisecond, func() {
			nowSig.Set(c.Now())
			scheduleTick()
		})
	}
	scheduleTick()
	curReduced := ui.Untrack(ctrl.reducedOf)
	ui.Watch(ctrl.reducedOf, func(reduced, prev bool) {
		curReduced = reduced
		if reduced == prev {
			return
		}
		if reduced {
			stopTick()
			return
		}
		scheduleTick()
	})
	ui.OnCleanup(stopTick)

	infoMemo := ui.NewMemo(func() cardRunningInfo {
		return cardParseRunningProgress(*ctrl.stateSig.Get())
	})
	progressOf := func() float64 {
		info := infoMemo.Get()
		expected := cardEstimateExpectedMs(info.Model, info.Quality, info.Count, info.Edit)
		elapsedMs := max(0.0, float64(nowSig.Get().Sub(info.StartedAt).Milliseconds()))
		return cardEstimateProgressAt(elapsedMs, expected)
	}
	captionFn := func() string {
		lm := cardLiveMessages(c)
		if infoMemo.Get().Retrying {
			return lm.ImgGenRetrying()
		}
		return cardStageLabelForProgress(lm, progressOf())
	}
	buildCardCaption(r, ctrl.cardKey+"-cap", captionFn, ctrl.reducedOf)

	type canvasKey struct {
		count int
		w     int
		h     int
	}
	ui.DynamicOn(func() canvasKey {
		info := infoMemo.Get()
		tileW, tileH := cardCanvasDims(info.Ratio, ctrl.readMaxWidth())
		return canvasKey{
			count: info.Count,
			w:     int(math.Round(float64(tileW))),
			h:     int(math.Round(float64(tileH))),
		}
	}, func(ck canvasKey) {
		tileW, tileH := float32(ck.w), float32(ck.h)
		ui.Row().Key(ctrl.cardKey+"-row-gen").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Start),
		).Children(func() {
			for idx := 0; idx < ck.count; idx++ {
				box := ui.Box().Key(ctrl.cardKey+"-canvas-"+strconv.Itoa(idx)).
					Label(func() string { return cardLiveMessages(c).ImgGenGenerating() }).
					Style(
						s.Width(tileW), s.Height(tileH), s.Overflow(s.Clip),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
					)
				theme.RepaintOn(box, r)
				ui.Watch(ctrl.reducedOf, func(_, _ bool) {
					if box.Valid() {
						box.Repaint()
					}
				})
				box.Draw(func(painter *ui.Painter, rect ui.Rect) {
					cur := r.Peek()
					drawCardDotMatrixCanvas(painter, rect, cur.RCard, cur, curReduced)
				})
				if idx == ck.count-1 {
					box.Children(func() {
						ui.Box().Key(ctrl.cardKey+"-pct").Style(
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
	})
}

func (ctrl *cardController) buildCompletedCard() {
	c := ctrl.c
	r := ctrl.r

	captionFn := func() string {
		return cardFormatCompletedCaption(cardLiveMessages(c), *ctrl.stateSig.Get())
	}
	ui.Show(func() bool { return captionFn() != "" }, func() {
		buildCardCaption(r, ctrl.cardKey+"-cap", captionFn, ctrl.reducedOf)
	})

	type rowKey struct {
		rev  uint64
		maxW int
	}
	ui.DynamicOn(func() rowKey {
		return rowKey{
			rev:  ctrl.stateSig.Get().rev,
			maxW: int(math.Round(float64(ctrl.readMaxWidth()))),
		}
	}, func(rk rowKey) {
		st := *ctrl.stateSig.Peek()
		maxW := float32(rk.maxW)
		fallbackRatio := cardParseRunningProgress(st).Ratio
		ctrl.tileEls = make(map[int]ui.Element, len(st.shots))

		var row ui.Element
		row = ui.Row().Key(ctrl.cardKey+"-row").Ref(&row).Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Start),
		)
		tiles := make([]ui.Element, 0, len(st.shots))
		row.Children(func() {
			for i, sh := range st.shots {
				tEl := ctrl.buildCompletedShot(i, sh, fallbackRatio, maxW)
				ctrl.tileEls[i] = tEl
				tiles = append(tiles, tEl)
			}
		})

		ui.Watch(ctrl.flashRevSig.Get, func(rev, prev uint64) {
			if rev == prev || rev == 0 {
				return
			}
			if ctrl.needScroll && row.Valid() {
				ctrl.needScroll = false
				row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
			for _, tEl := range tiles {
				if tEl.Valid() {
					tEl.Repaint()
				}
			}
		})
	})
}

func (ctrl *cardController) buildCompletedShot(idx int, shot cardShot, fallbackRatio, maxW float32) ui.Element {
	c := ctrl.c
	r := ctrl.r
	ratio := cardShotAspectRatio(shot, fallbackRatio)
	targetW, targetH := cardCanvasDims(ratio, maxW)

	type shotBitmapState struct {
		bmp     *ui.Bitmap
		loading bool
	}
	timedOutSig := ui.NewSignal(false)
	bmpMemo := ui.NewMemo(func() shotBitmapState {
		if !shot.ValidMedia || ctrl.deps.Bitmap == nil {
			return shotBitmapState{}
		}
		bmp, loading := ctrl.deps.Bitmap(shot.MediaRef, 800)
		return shotBitmapState{bmp: bmp, loading: loading}
	})
	var cancelTimeout func()
	stopTimeout := func() {
		if cancelTimeout != nil {
			cancelTimeout()
			cancelTimeout = nil
		}
	}
	if initBmp := ui.Untrack(bmpMemo.Get); shot.ValidMedia && ctrl.deps.Bitmap != nil && initBmp.bmp == nil && initBmp.loading {
		// 位图仍在异步解码时启动兜底超时；若宿主明确回报 loading=false 且位图为空，立即收敛至失败态而不空转 8 秒。
		cancelTimeout = c.After(cardBitmapLoadTimeout, func() {
			cancelTimeout = nil
			if ctrl.disposed {
				return
			}
			if bmpMemo.Peek().bmp == nil {
				timedOutSig.Set(true)
			}
		})
	}
	ui.Watch(bmpMemo.Get, func(cur, _ shotBitmapState) {
		if cur.bmp != nil || !cur.loading {
			stopTimeout()
		}
	})
	ui.OnCleanup(stopTimeout)

	shotStateMemo := ui.NewMemo(func() uint8 {
		if !shot.ValidMedia || ctrl.deps.Bitmap == nil {
			return 2 // failed
		}
		cur := bmpMemo.Get()
		if cur.bmp != nil {
			return 1 // loaded
		}
		if !cur.loading || timedOutSig.Get() {
			return 2 // failed
		}
		return 0 // loading
	})

	hoveredSig := ui.NewSignal(false)
	curReduced := ui.Untrack(ctrl.reducedOf)
	var tile ui.Element
	tile = ui.Box().Key(ctrl.cardKey+"-canvas-"+strconv.Itoa(idx)).Ref(&tile).Style(
		s.Width(targetW), s.Height(targetH), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
	).OnHover(hoveredSig.Set)

	theme.RepaintOn(tile, r)
	ui.Watch(shotStateMemo.Get, func(_, _ uint8) {
		if tile.Valid() {
			tile.Repaint()
		}
	})
	ui.Watch(ctrl.reducedOf, func(reduced, _ bool) {
		curReduced = reduced
		if tile.Valid() {
			tile.Repaint()
		}
	})

	tile.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		if shotStateMemo.Peek() == 0 {
			drawCardDotMatrixCanvas(painter, rect, cur.RCard, cur, curReduced)
			return
		}
		painter.Fill(rect, cur.Ink.Alpha(0.05), cur.RCard)
	})
	tile.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		if !ctrl.isFlashing(painter.Now()) {
			return
		}
		cur := r.Peek()
		elapsed := float64(painter.Now().Sub(ctrl.flashStartAt).Milliseconds())
		drawCardFlashOutline(painter, rect, cur.RCard, cur, elapsed, curReduced)
	})

	if shot.ValidMedia {
		// 右键 5 项 1:1 还原 c9e681b7：新标签打开 / 加聊天 / 复制 | 访达显示 / 下载。
		tile.ContextMenu(func(menu *ui.Menu) {
			lm := cardPeekMessages(c)
			menu.Item(lm.ImgGenMenuOpenInTab()).OnClick(func() {
				ctrl.openShotInTab(idx, shot, tile.Bounds(), r.Peek().RCard)
			})
			menu.Item(lm.ImgGenMenuAddToChat()).OnClick(func() {
				ctrl.dispatchAction(shot, cardActionAttach, nil)
			})
			menu.Item(lm.ImgGenMenuCopy()).OnClick(func() {
				ctrl.dispatchAction(shot, cardActionCopy, nil)
			})
			menu.Separator()
			menu.Item(cardRevealMenuLabel(lm)).OnClick(func() {
				ctrl.revealShot(shot)
			})
			menu.Item(lm.ImgGenMenuDownload()).OnClick(func() {
				ctrl.downloadShot(shot)
			})
		})
	}

	tile.Children(func() {
		ui.DynamicOn(shotStateMemo.Get, func(state uint8) {
			if state == 2 {
				ui.Row().Key("imggen-load-err-"+shot.ID).Style(
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
					s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(0, 16),
				).Children(func() {
					muted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
					ui.Icon(icons.Image).Style(s.Width(14), s.Height(14), s.TextColor(muted), s.NoShrink(true))
					ui.Text(func() string { return cardLiveMessages(c).ImgGenLoadFailed() }).Style(
						s.FontSize(theme.FontControl), s.TextColor(muted), s.SingleLine(true),
					)
				})
				return
			}

			bmp := bmpMemo.Peek().bmp
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:   "imggen-open-" + shot.ID,
				Label: func() string { return cardLiveMessages(c).ImgGenMenuView() },
				Tone:  primitive.ToneBare,
				ExtraStyle: []s.Attr{
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				},
				OnClick: func() {
					if bmp == nil {
						return
					}
					ctrl.openLightboxAt(idx, tile.Bounds(), r.Peek().RCard)
				},
				Children: func(_ primitive.InteractiveState) {
					if bmp == nil {
						return
					}
					ui.Show(func() bool { return ctrl.lbHiddenRef.Get() != shot.MediaRef }, func() {
						imgEl := ui.Image(bmp).Fit(ui.Cover)
						attrs := []s.Attr{s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0)}
						if !ui.Untrack(ctrl.reducedOf) {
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
				return state == 1 && (hoveredSig.Get() || tile.FocusWithin())
			}, func() {
				buildCardHoverActionBar(c, r, shot,
					func() { ctrl.triggerAnnotate(shot) },
					func() { ctrl.downloadShot(shot) },
				)
			})
		})
	})

	return tile
}

func (ctrl *cardController) buildErrorCard() {
	c := ctrl.c
	r := ctrl.r
	_, _, initDetail := cardResolveErrorText(cardPeekMessages(c), *ctrl.stateSig.Peek())

	ui.Row().Key(ctrl.cardKey+"-err").Style(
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
				t, _, _ := cardResolveErrorText(cardLiveMessages(c), *ctrl.stateSig.Get())
				return t
			}).Style(
				s.FontSize(theme.FontBody),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			ui.Show(func() bool {
				_, n, _ := cardResolveErrorText(cardLiveMessages(c), *ctrl.stateSig.Get())
				return n != ""
			}, func() {
				line := ui.Text(func() string {
					_, n, _ := cardResolveErrorText(cardLiveMessages(c), *ctrl.stateSig.Get())
					return n
				}).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
				if initDetail != "" {
					line.Tooltip(initDetail)
				}
			})
		})
	})
}

func (ctrl *cardController) buildActionErrorRow() {
	r := ctrl.r
	ui.Row().Key(ctrl.cardKey+"-act-err").Style(
		s.MaxWidth(420), s.Padding(6, 10), s.Gap(6), s.Align(s.Center), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(cur.Danger.Alpha(0.10)), s.BorderColor(cur.Danger.Alpha(0.35)))
		}),
	).Children(func() {
		ui.Icon(icons.CircleAlert).Style(
			s.Width(13), s.Height(13), s.NoShrink(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
		)
		ui.Text(ctrl.actionErrSig.Get).Style(
			s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.Grow(1), s.MinWidth(0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
		)
	})
}

// buildCardHoverActionBar 1:1 还原 c9e681b7 底部两端毛玻璃悬停操作条：
// 左侧「编辑」（直达批注）与右侧「下载」2 钮，两端分布，无额外按钮与折叠分支。
func buildCardHoverActionBar(
	c *ui.Context,
	r ui.Reader[theme.Palette],
	shot cardShot,
	onEdit, onDownload func(),
) {
	ui.Row().Key("imggen-hover-acts-"+shot.ID).Style(
		s.Position(s.Absolute), s.Left(10), s.Right(10), s.Bottom(10),
		s.Align(s.End), s.Justify(s.SpaceBetween),
	).PassThrough(true).Children(func() {
		editLbl := func() string { return cardLiveMessages(c).ImgGenEditBtn() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "imggen-h-edit-" + shot.ID,
			Label:   editLbl,
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Height:  32,
			Padding: s.Padding(0, 12),
			Align:   s.Center,
			ExtraStyle: []s.Attr{
				s.Background(s.RGBA(0, 0, 0, 0.42)),
				s.Hover(s.Background(s.RGBA(0, 0, 0, 0.58))),
				theme.HoverOf(r),
			},
			OnClick: onEdit,
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					action.AnimatedIconGroup("imggen-h-edit-ic-"+shot.ID, icons.Pencil, 14, s.RGBA(255, 255, 255, 0.96))
					ui.Text(editLbl).Style(
						s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
						s.TextColor(s.RGBA(255, 255, 255, 0.96)), s.SingleLine(true),
					)
				})
			},
		})

		dlLbl := func() string { return cardLiveMessages(c).ImgGenDownloadBtn() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "imggen-h-dl-" + shot.ID,
			Label:   dlLbl,
			Tooltip: dlLbl,
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Width:   32,
			Height:  32,
			Align:   s.Center,
			Justify: s.Center,
			ExtraStyle: []s.Attr{
				s.Background(s.RGBA(0, 0, 0, 0.42)),
				s.Hover(s.Background(s.RGBA(0, 0, 0, 0.58))),
				theme.HoverOf(r),
			},
			OnClick: onDownload,
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup("imggen-h-dl-ic-"+shot.ID, icons.Download, 15, s.RGBA(255, 255, 255, 0.96))
			},
		})
	})
}
