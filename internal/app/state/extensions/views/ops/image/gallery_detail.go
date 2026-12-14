// gallery_detail.go 实现画廊全页作品详情覆盖层（顶栏翻页、主图舞台、焦点门控快捷键、
// 右侧信息栏分割线拖拽调宽与 image.{get,set}_panel_width 持久化）及全屏灯箱状态定义。
package image

import (
	"encoding/json"
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay/lightbox"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type galleryLightboxState struct {
	flight         lightbox.FlightController
	slide          lightbox.SlideTrack
	lastSource     ui.ImageSource
	lastRest       ui.Rect
	openRect       ui.Rect
	openSent       bool
	itemID         string
	scale          float32
	offX           float32
	offY           float32
	cancelCopy     func()
	openSig        *ui.Signal[bool]
	animSig        *ui.Signal[bool]
	slidingSig     *ui.Signal[bool]
	ownedIDSig     *ui.Signal[string]
	indexSig       *ui.Signal[int]
	scaleSig       *ui.Signal[float32]
	offXSig        *ui.Signal[float32]
	offYSig        *ui.Signal[float32]
	fitScaleSig    *ui.Signal[float32]
	transformedSig *ui.Signal[bool]
	copiedSig      *ui.Signal[bool]
}

func newGalleryLightboxState() galleryLightboxState {
	return galleryLightboxState{
		scale:          1,
		openSig:        ui.NewSignal(false),
		animSig:        ui.NewSignal(false),
		slidingSig:     ui.NewSignal(false),
		ownedIDSig:     ui.NewSignal(""),
		indexSig:       ui.NewSignal(0),
		scaleSig:       ui.NewSignal[float32](1),
		offXSig:        ui.NewSignal[float32](0),
		offYSig:        ui.NewSignal[float32](0),
		fitScaleSig:    ui.NewSignal[float32](1),
		transformedSig: ui.NewSignal(false),
		copiedSig:      ui.NewSignal(false),
	}
}

func (st *galleryState) resolvedPanelWidth(availW float32) (curW, maxW float32) {
	if !validPanelWidth(st.panelWidth) {
		st.panelWidth = galleryPanelDefaultW
	}
	maxW = galleryPanelMaxW
	if availW > 0 {
		maxW = min(galleryPanelMaxW, max(galleryPanelMinW, availW*0.48))
	}
	return clampPanelWidth(st.panelWidth, maxW), maxW
}

func (st *galleryState) loadPanelWidth() {
	if st.view.Call == nil {
		return
	}
	st.panelWidthGen++
	gen := st.panelWidthGen
	st.callRPC(rpcImageGetPanelWidth, struct{}{}, func(raw json.RawMessage, err error) {
		if gen != st.panelWidthGen || err != nil || st.panelWidthUser {
			return
		}
		var resp panelWidthPayload
		if !decodeJSON(raw, &resp) || !validPanelWidth(resp.Width) {
			return
		}
		w := clampPanelWidth(resp.Width, galleryPanelMaxW)
		st.panelWidth = w
		st.persistedPanelWidth = w
		setSignalIfChanged(st.panelWidthSig, w)
	})
}

func (st *galleryState) persistPanelWidth(width float32) {
	if !validPanelWidth(width) {
		return
	}
	w := clampPanelWidth(width, galleryPanelMaxW)
	st.panelWidthUser = true
	st.panelWidth = w
	if st.view.Call == nil {
		st.persistedPanelWidth = w
		return
	}
	st.panelWidthGen++
	gen := st.panelWidthGen
	st.callRPC(rpcImageSetPanelWidth, panelWidthPayload{Width: w}, func(raw json.RawMessage, err error) {
		if gen != st.panelWidthGen {
			return
		}
		if err != nil {
			// 写盘失败时回滚至最近一次持久化成功的宽度，保持 UI 与后端存储一致。
			st.panelWidth = st.persistedPanelWidth
			setSignalIfChanged(st.panelWidthSig, st.persistedPanelWidth)
			st.setError(err.Error())
			return
		}
		saved := w
		var resp panelWidthPayload
		if decodeJSON(raw, &resp) && validPanelWidth(resp.Width) {
			saved = clampPanelWidth(resp.Width, galleryPanelMaxW)
		}
		st.persistedPanelWidth = saved
		st.panelWidth = saved
		setSignalIfChanged(st.panelWidthSig, saved)
	})
}

func (st *galleryState) buildGalleryDetail(
	item pluginapi.MediaGalleryItem,
	shownMemo *ui.Memo[*[]pluginapi.MediaGalleryItem],
	narrow bool,
	viewDims func() (float32, float32),
	leaving bool,
) {
	step := func(delta int) {
		if leaving {
			return
		}
		order := *shownMemo.Peek()
		at := -1
		for i, cur := range order {
			if cur.ID == item.ID {
				at = i
				break
			}
		}
		if at < 0 || len(order) < 2 {
			return
		}
		next := order[(at+delta+len(order))%len(order)]
		st.openDetailSettled(next.ID)
	}

	c := ui.Current()
	r := theme.Reader()
	reducedFn := theme.ReducedOf(r)
	closeAnimated := func() {
		if leaving {
			return
		}
		cur := r.Peek()
		st.closeDetailAnimated(item, st.now(), cur.RBtn, cur.RCard, ui.Untrack(reducedFn))
	}

	var detailBox ui.Element
	detailBox = ui.Box().Key("gallery-detail").Ref(&detailBox).Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
		s.ZIndex(30),
	)
	theme.RepaintOn(detailBox, r)
	detailBox.Draw(func(painter *ui.Painter, rect ui.Rect) {
		st.paintGalleryBackdrop(painter, rect, r.Peek().Shell)
	})
	if leaving {
		detailBox.IgnoreInput(true).AccessHidden(true)
	} else {
		detailBox.OnClick(func() {}) // 阻断点击穿透到底层相册
		// 用 ui.Show 门控全局快捷键：编辑框聚焦或全屏灯箱打开时彻底卸载快捷键，绝不误触吞键。
		ui.Show(func() bool { return st.canHandleDetailNav(leaving) }, func() {
			ui.Shortcut(0, ui.KeyEscape, func() {
				if st.canHandleDetailNavNow(leaving) {
					closeAnimated()
				}
			})
			ui.Shortcut(0, ui.KeyLeft, func() {
				if st.canHandleDetailNavNow(leaving) {
					step(-1)
				}
			})
			ui.Shortcut(0, ui.KeyRight, func() {
				if st.canHandleDetailNavNow(leaving) {
					step(1)
				}
			})
		})
	}

	availDims := func() (float32, float32) {
		w, h := viewDims()
		if w <= 0 {
			w = max(float32(960), detailBox.Bounds().W)
		}
		if h <= 0 {
			h = max(float32(640), detailBox.Bounds().H)
		}
		return w, h
	}
	untrackAvailW := func() float32 {
		return ui.Untrack(func() float32 {
			w, _ := availDims()
			return w
		})
	}
	initW := untrackAvailW()
	curPanelW, panelMaxW := st.resolvedPanelWidth(initW)

	detailBox.Children(func() {
		persistWidth := func() { st.persistPanelWidth(st.panelWidth) }
		if !leaving && !narrow {
			ui.DynamicOn(c.Locale, func(loc string) {
				layout.EdgeResizer(&st.panelResizer, layout.EdgeResizerSpec{
					Key:          "gallery-panel-resizer",
					Label:        locales.In(loc).GalleryResizePanel(),
					Enabled:      true,
					CurWidth:     curPanelW,
					MinWidth:     galleryPanelMinW,
					MaxWidth:     panelMaxW,
					DefaultWidth: galleryPanelDefaultW,
					Width:        st.panelWidthSig,
					PrefWidth:    &st.panelWidth,
					InvertDelta:  true,
					LeftX: func(w float32) float32 {
						avW, _ := availDims()
						return avW - w - 4
					},
					Recompute: func() float32 {
						cur, _ := st.resolvedPanelWidth(untrackAvailW())
						return cur
					},
					OnReset:  persistWidth,
					OnCommit: persistWidth,
				})
			})
		} else {
			st.panelResizer.Finish(persistWidth)
		}

		var body ui.Element
		if narrow {
			body = ui.Column().Key("gallery-detail-layout").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch),
			)
		} else {
			body = ui.Row().Key("gallery-detail-layout").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch),
			)
		}
		body.Children(func() {
			st.buildGalleryDetailMain(item, shownMemo, step, closeAnimated, narrow, availDims, leaving)
			st.buildGalleryDetailPanel(item, narrow, availDims, leaving)
		})

		st.buildGalleryFlightLayer(item)
	})

	if st.pendingDetailBack {
		st.pendingDetailBack = false
		if c != nil {
			cancel := c.After(0, func() {
				if st.editFocusedSig.Peek() || (st.editEl.Valid() && ui.Untrack(st.editEl.Focused)) {
					return
				}
				if st.detailBackEl.Valid() {
					st.detailBackEl.Focus()
				}
			})
			ui.OnCleanup(cancel)
		}
	}
}

func (st *galleryState) buildGalleryDetailMain(
	item pluginapi.MediaGalleryItem,
	shownMemo *ui.Memo[*[]pluginapi.MediaGalleryItem],
	step func(int),
	onClose func(),
	narrow bool,
	availDims func() (float32, float32),
	leaving bool,
) {
	mainAttrs := []s.Attr{s.Grow(1), s.MinWidth(0), s.MinHeight(0)}
	if narrow {
		mainAttrs = append(mainAttrs, s.Width(s.Fill))
	} else {
		mainAttrs = append(mainAttrs, s.Height(s.Fill))
	}
	ui.Column().Key("gallery-detail-main").Style(mainAttrs...).Children(func() {
		st.buildGalleryDetailTopBar(item.ID, shownMemo, step, onClose, leaving)
		st.buildGalleryDetailStage(item, shownMemo, narrow, availDims, leaving)

		editPad := s.Padding(16, 32, 24, 32)
		if narrow {
			editPad = s.Padding(12)
		}
		editRow := ui.Column().Key("gallery-edit-row").Style(
			s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true), editPad, st.galleryChromeAttr(),
		)
		if leaving {
			editRow.IgnoreInput(true).AccessHidden(true)
		}
		editRow.Children(func() {
			st.buildGalleryEditBar(item)
		})
	})
}

func (st *galleryState) buildGalleryDetailTopBar(
	curID string,
	shownMemo *ui.Memo[*[]pluginapi.MediaGalleryItem],
	step func(int),
	onClose func(),
	leaving bool,
) {
	c := ui.Current()
	r := theme.Reader()
	bar := ui.Row().Key("gallery-detail-bar").Style(
		s.Width(s.Fill), s.Height(44), s.NoShrink(true),
		s.Padding(0, 14), s.Align(s.Center), s.Gap(4), st.galleryChromeAttr(),
	)
	if leaving {
		bar.IgnoreInput(true).AccessHidden(true)
	}
	bar.Children(func() {
		action.IconButton(action.IconSpec{
			Key:       "gallery-detail-back",
			Icon:      icons.ArrowLeft,
			Label:     func() string { return liveMessages(c).GalleryCloseDetail() },
			NoTooltip: true,
			Size:      theme.HeightMD,
			IconSize:  16,
			Tone:      action.IconToneMuted,
			Ref:       &st.detailBackEl,
			OnClick:   onClose,
		})
		ui.Spacer()
		posMemo := ui.NewMemo(func() [2]int {
			order := *shownMemo.Get()
			at := -1
			for i, it := range order {
				if it.ID == curID {
					at = i
					break
				}
			}
			return [2]int{at, len(order)}
		})
		ui.Show(func() bool {
			pos := posMemo.Get()
			return pos[0] >= 0 && pos[1] > 1
		}, func() {
			ui.Row().Key("gallery-detail-steps").Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text(func() string {
					pos := posMemo.Get()
					return fmt.Sprintf("%d / %d", pos[0]+1, pos[1])
				}).Style(
					s.Margin(0, 4, 0, 0), s.FontSize(theme.FontCaption),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					s.FontFeatures("tnum"), s.SingleLine(true),
				)
				action.IconButton(action.IconSpec{
					Key:      "gallery-detail-prev",
					Icon:     icons.ChevronLeft,
					Label:    func() string { return liveMessages(c).GalleryPrevious() },
					Size:     theme.HeightMD,
					IconSize: 16,
					Tone:     action.IconToneMuted,
					OnClick:  func() { step(-1) },
				})
				action.IconButton(action.IconSpec{
					Key:      "gallery-detail-next",
					Icon:     icons.Chevron,
					Label:    func() string { return liveMessages(c).GalleryNext() },
					Size:     theme.HeightMD,
					IconSize: 16,
					Tone:     action.IconToneMuted,
					OnClick:  func() { step(1) },
				})
			})
		})
	})
}

func (st *galleryState) buildGalleryDetailStage(
	item pluginapi.MediaGalleryItem,
	shownMemo *ui.Memo[*[]pluginapi.MediaGalleryItem],
	narrow bool,
	availDims func() (float32, float32),
	leaving bool,
) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := theme.ReducedOf(r)

	var stage ui.Element
	stage = ui.Box().Key("gallery-detail-stage").Ref(&stage).Style(
		s.Grow(1), s.Width(s.Fill), s.MinHeight(0),
		s.Align(s.Center), s.Justify(s.Center),
	)
	stageSize := stage.Size()

	padX := float32(40)
	if narrow {
		padX = 16
	}
	aspect := float32(1.0)
	if isDrawnItem(item) {
		aspect = aspectOfItem(item.Width, item.Height, item.AspectRatio)
	} else if item.Width > 0 && item.Height > 0 {
		aspect = aspectOfItem(item.Width, item.Height, "")
	}

	boxDims := ui.NewMemo(func() [2]float32 {
		availW, availH := availDims()
		panelW := st.panelWidthSig.Get()
		estW := availW
		if !narrow {
			estW = max(float32(0), availW-panelW)
		}
		estH := stageSize.Get().Height
		if estH <= 0 {
			if narrow {
				estH = max(float32(120), availH-max(float32(180), availH*0.46)-44-68)
			} else {
				estH = max(float32(120), availH-44-84)
			}
		}
		bw, bh := containStageBox(max(float32(0), estW-2*padX), max(float32(0), estH-24), aspect, item.Width)
		return [2]float32{bw, bh}
	})

	thumbRef := firstNonEmpty(item.ThumbRef, item.MediaRef)
	stage.Children(func() {
		ui.Show(func() bool {
			d := boxDims.Get()
			return d[0] > 0 && d[1] > 0
		}, func() {
			hideStatic := func() bool {
				_ = st.motionRevSig.Get()
				return leaving || st.detailMotion.flyingOpen() || st.lb.ownedIDSig.Get() == item.ID
			}
			var frame ui.Element
			var onClick func()
			if !leaving {
				onClick = func() {
					rect := frame.Bounds()
					if rect.W <= 0 || rect.H <= 0 {
						rect = st.detailMotion.stageRect
					}
					st.openLightboxFromStage(item, *shownMemo.Peek(), rect, r.Peek().RCard, ui.Untrack(reducedFn))
				}
			}
			frame = primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:    "gallery-stage-frame-" + item.ID,
				Ref:    &frame,
				Label:  func() string { return liveMessages(c).GalleryZoom() },
				Tone:   primitive.ToneBare,
				Radius: primitive.RadiusCard,
				ExtraStyle: []s.Attr{
					s.Width(func() s.Length { return s.Px(boxDims.Get()[0]) }),
					s.Height(func() s.Length { return s.Px(boxDims.Get()[1]) }),
					s.Overflow(s.Clip), s.Cursor(s.CursorZoomIn),
					s.Dynamic(func() s.Attr {
						cur := r.Get()
						bg := cur.Card
						if hideStatic() {
							bg = s.Transparent
						}
						return s.Background(bg)
					}),
				},
				OnClick: onClick,
				Children: func(_ primitive.InteractiveState) {
					ui.Show(func() bool { return !hideStatic() }, func() {
						type stageBitmaps struct {
							thumb *ui.Bitmap
							full  *ui.Bitmap
						}
						ui.DynamicOn(func() stageBitmaps {
							return stageBitmaps{
								thumb: st.thumbBitmap(thumbRef, galleryTileThumb),
								full:  st.fullBitmap(item.MediaRef),
							}
						}, func(bmps stageBitmaps) {
							if bmps.thumb != nil {
								ui.Image(bmps.thumb).Fit(ui.Cover).Style(
									s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
								)
							}
							if bmps.full != nil {
								ui.Image(bmps.full).Fit(ui.Cover).Style(
									s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
								)
							}
							if bmps.thumb == nil && bmps.full == nil {
								ui.Box().Style(
									s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
									s.Align(s.Center), s.Justify(s.Center),
								).Children(func() {
									ui.Icon(icons.Images).Style(
										s.Width(28), s.Height(28),
										s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
									)
								})
							}
						})
					})
				},
			})
			if !leaving {
				st.stageEl = frame
				frame.Draw(func(_ *ui.Painter, rect ui.Rect) {
					st.detailMotion.stageRect = rect
					if st.detailMotion.flyingOpen() {
						st.detailMotion.track.setTarget(rect, r.Peek().RCard)
					}
					st.notifyDetailOpenFlight(item, rect)
				})
			}
		})
	})
}

func (st *galleryState) openLightboxFromStage(
	item pluginapi.MediaGalleryItem,
	shown []pluginapi.MediaGalleryItem,
	originRect ui.Rect,
	originRadius float32,
	reduced bool,
) {
	if item.ID == "" {
		return
	}
	if originRect.W <= 0 || originRect.H <= 0 {
		originRect = st.detailMotion.stageRect
	}
	idx := 0
	for i, cur := range shown {
		if cur.ID == item.ID {
			idx = i
			break
		}
	}
	st.lb.itemID = item.ID
	st.lb.openRect = originRect
	st.lb.openSent = false
	st.lb.scale, st.lb.offX, st.lb.offY = 1, 0, 0
	st.lb.indexSig.Set(idx)
	st.lb.scaleSig.Set(1)
	st.lb.offXSig.Set(0)
	st.lb.offYSig.Set(0)
	st.lb.transformedSig.Set(false)
	st.lb.copiedSig.Set(false)
	st.lb.lastSource = ui.Untrack(func() *ui.Bitmap { return st.flightBitmap(item) })
	st.lb.flight.StartOpen(st.now(), lightbox.Origin{Rect: originRect, Radius: originRadius}, reduced)
	st.lb.slide.Reset()
	st.lb.slidingSig.Set(false)
	st.lb.ownedIDSig.Set(item.ID)
	st.syncLightboxOwner(item.MediaRef)
	st.lb.animSig.Set(st.lb.flight.Animating())
	st.lb.openSig.Set(true)
	if reduced && st.deps.Flight != nil && originRect.W > 0 && originRect.H > 0 {
		st.lb.openSent = true
		st.deps.Flight("lightbox:"+item.ID, item.MediaRef, originRect, st.lb.lastRest, true)
	}
}

func (st *galleryState) closeLightboxImmediate() {
	st.lb.flight.Reset()
	st.lb.slide.Reset()
	st.lb.animSig.Set(false)
	st.lb.slidingSig.Set(false)
	st.lb.openSig.Set(false)
	st.lb.ownedIDSig.Set("")
	st.syncLightboxOwner("")
}

func (st *galleryState) closeLightboxAnimated(curItem pluginapi.MediaGalleryItem, stageRadius float32, reduced bool) {
	if !st.lb.openSig.Peek() {
		return
	}
	var targetRect ui.Rect
	if st.openItemID == curItem.ID {
		if st.stageEl.Valid() {
			targetRect = st.stageEl.Bounds()
		}
		if targetRect.W <= 0 || targetRect.H <= 0 {
			targetRect = st.detailMotion.stageRect
		}
	}
	fromRect := lightbox.TransformedPose(st.lb.lastRest, stageRadius, st.lb.scale, st.lb.offX, st.lb.offY).Rect
	if st.deps.Flight != nil {
		st.deps.Flight(
			"lightbox:"+curItem.ID,
			curItem.MediaRef,
			ui.Rect{X: fromRect.X, Y: fromRect.Y, W: fromRect.W, H: fromRect.H},
			targetRect,
			false,
		)
	}
	origin := lightbox.Origin{Rect: targetRect, Radius: stageRadius}
	st.lb.flight.StartClose(st.now(), st.lb.lastRest, stageRadius, st.lb.scale, st.lb.offX, st.lb.offY, origin, reduced)
	st.lb.animSig.Set(st.lb.flight.Animating())
	st.lb.openSig.Set(false)
	if !st.lb.flight.Animating() {
		st.lb.ownedIDSig.Set("")
		st.syncLightboxOwner("")
	}
}

func validPanelWidth(w float32) bool {
	return !math.IsNaN(float64(w)) && !math.IsInf(float64(w), 0) && w >= galleryPanelMinW && w <= galleryPanelMaxW
}

func clampPanelWidth(w, maxW float32) float32 {
	if maxW < galleryPanelMinW {
		maxW = galleryPanelMinW
	}
	return min(max(w, galleryPanelMinW), maxW)
}
