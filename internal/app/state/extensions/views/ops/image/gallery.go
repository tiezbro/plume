// gallery.go 提供图片画廊独立页唯一导出入口 BuildGallery(v pluginsurface.View, deps Deps)（V17）：
// 1:1 复刻 c9e681b7 相册主舞台（常驻按天等高相册、随内容滚动页头与多词搜索、空库与无匹配区分、
// 局部错误反馈条、全页详情覆盖层）以及基于 L2 overlay/lightbox 的全屏缩放与平移灯箱。
package image

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay/lightbox"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var (
	galleryLBGlassBg     = s.RGBA(20, 20, 22, 0.72)
	galleryLBGlassBorder = s.RGBA(255, 255, 255, 0.14)
	galleryLBWhite       = s.RGB(255, 255, 255)
	galleryLBIconBtnAttr = s.Of(
		s.Width(30), s.Height(30), s.Radius(15), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(theme.ControlCursor()), s.Hover(s.Background(s.RGBA(255, 255, 255, 0.16))),
	)
)

// BuildGallery 渲染内置图片插件的「画廊」独立页（V17），经 pluginsurface.View 与 deps
// 绑定异步 media_gallery.* / image.{get,set}_panel_width RPC、事件订阅、位图、批注与飞入动效。
// 须在 MyGo UI 主线程调用，所有视图状态归属本次挂载并在卸载时自动回收。
func BuildGallery(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	st := newGalleryState(v, deps, c)
	st.mountMotionLoop(theme.ReducedOf(r))

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			st.handleEvent(topic, payload)
		})
	}
	ui.OnCleanup(func() {
		if unsub != nil {
			unsub()
		}
		st.dispose()
	})

	// 监听页面可见性恢复（跳过挂载首帧）：回到画廊页时异步刷新权威列表。
	if v.Shown != nil {
		firstShown := true
		ui.Watch(v.Shown.Get, func(shown, prev bool) {
			if firstShown {
				firstShown = false
				return
			}
			if st.disposed || !shown || prev {
				return
			}
			st.loadList(true)
		})
	}

	// 在首帧后发起异步初始化 RPC，避免视图构建体同步回调写 Signal 触发 OwnedWrites。
	if c != nil {
		c.Post(func() {
			if st.disposed {
				return
			}
			st.loadPanelWidth()
			st.loadList(false)
		})
	}

	var pageBox ui.Element
	pageBox = ui.Box().Key("gallery-page").Ref(&pageBox).Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	)
	pageSize := pageBox.Size()

	viewDims := func() (float32, float32) {
		var w, h float32
		if v.Width != nil {
			w = v.Width.Get()
		}
		if v.Height != nil {
			h = v.Height.Get()
		}
		sz := pageSize.Get()
		if w <= 0 {
			w = sz.Width
		}
		if h <= 0 {
			h = sz.Height
		}
		if (w <= 0 || h <= 0) && c != nil {
			csz := c.Size().Get()
			if w <= 0 {
				w = csz.Width
			}
			if h <= 0 {
				h = csz.Height
			}
		}
		return w, h
	}
	narrowMemo := ui.NewMemo(func() bool {
		w, _ := viewDims()
		return w > 0 && w < galleryNarrowBreakpoint
	})
	shownMemo := ui.NewMemo(func() *[]pluginapi.MediaGalleryItem {
		_ = st.dataRevSig.Get()
		q := st.searchQuerySig.Get()
		shown := st.visibleItemsFor(q)
		return &shown
	})

	type galleryGridKey struct {
		rev    uint64
		query  string
		narrow bool
		gridWQ int
	}
	type galleryDetailKey struct {
		itemID  string
		leaving bool
		narrow  bool
	}

	pageBox.Children(func() {
		// 第一层：相册层常驻挂载，打开详情时仅忽略输入以完整保留滚动位置。
		album := ui.Column().Key("gallery-album").Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
		).IgnoreInput(func() bool {
			return st.openItemIDSig.Get() != ""
		})
		album.Draw(func(_ *ui.Painter, rect ui.Rect) {
			st.detailMotion.albumBounds = rect
		})
		album.Children(func() {
			layout.NativeScroll("gallery-scroll", st.galleryScroll, layout.NativeScrollOptions{
				TopInset:    6,
				BottomInset: func() float32 { return 6 },
			}, func() {
				ui.Column().Key("gallery-center").Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Column().Key("gallery-content").Style(
						s.Width(s.Fill), s.MaxWidth(galleryMaxContentWidth),
						s.Dynamic(func() s.Attr {
							padX := float32(32)
							if narrowMemo.Get() {
								padX = 16
							}
							return s.Padding(24, padX, 40, padX)
						}),
					).Children(func() {
						st.buildGalleryAlbumHeader(viewDims, narrowMemo)
						st.buildGalleryErrorBanner()
						ui.DynamicOn(func() galleryGridKey {
							rev := st.dataRevSig.Get()
							q := st.searchQuerySig.Get()
							narrow := narrowMemo.Get()
							w, _ := viewDims()
							padX := float32(32)
							if narrow {
								padX = 16
							}
							contentW := w
							if contentW <= 0 {
								contentW = 960
							}
							if contentW > galleryMaxContentWidth {
								contentW = galleryMaxContentWidth
							}
							gridW := max(float32(120), contentW-2*padX)
							return galleryGridKey{rev: rev, query: q, narrow: narrow, gridWQ: int(gridW)}
						}, func(k galleryGridKey) {
							shown := *ui.Untrack(shownMemo.Get)
							switch {
							case st.emptyLibrary && len(st.allItems) == 0:
								st.buildGalleryEmptyState()
							case len(shown) == 0:
								st.buildGalleryNoMatchState()
							default:
								st.buildGalleryGrid(shown, k.narrow, float32(k.gridWQ))
							}
						})
					})
				})
			})
		})

		// 第二层：全页作品详情覆盖层（含关闭飞回缩略图阶段的只读退场层）。
		ui.DynamicOn(func() galleryDetailKey {
			openID := st.openItemIDSig.Get()
			closing := st.closingDetailSig.Get()
			if openID == "" && !closing {
				return galleryDetailKey{}
			}
			narrow := narrowMemo.Get()
			if openID != "" {
				if _, ok := st.findItemByID(openID); ok {
					return galleryDetailKey{itemID: openID, narrow: narrow}
				}
				return galleryDetailKey{}
			}
			if st.detailMotion.closingActive() {
				return galleryDetailKey{itemID: st.detailMotion.closingItem.ID, leaving: true, narrow: narrow}
			}
			return galleryDetailKey{}
		}, func(dk galleryDetailKey) {
			if dk.itemID == "" {
				return
			}
			if !dk.leaving {
				if opened, ok := st.findItemByID(dk.itemID); ok {
					st.buildGalleryDetail(opened, shownMemo, dk.narrow, viewDims, false)
				}
				return
			}
			if st.detailMotion.closingActive() {
				st.buildGalleryDetail(st.detailMotion.closingItem, shownMemo, dk.narrow, viewDims, true)
			}
		})

		// 第三层：全屏灯箱（缩放、平移、快捷键导航与原位回飞）。
		st.buildGalleryLightbox(shownMemo)
	})
}

func (st *galleryState) buildGalleryAlbumHeader(
	viewDims func() (float32, float32),
	narrowMemo *ui.Memo[bool],
) {
	c := ui.Current()
	r := theme.Reader()
	ui.Row().Key("gallery-header").Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.End), s.Justify(s.SpaceBetween),
		s.Gap(12), s.Padding(0, 0, 8, 0),
	).Children(func() {
		ui.Column().Key("gallery-heading").Style(s.MinWidth(0)).Children(func() {
			ui.Text(func() string { return liveMessages(c).GalleryPageTitle() }).Style(
				s.FontSize(theme.FontH1), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
			ui.Text(func() string {
				_ = st.dataRevSig.Get()
				return liveMessages(c).GalleryCountLabel(len(st.allItems))
			}).Style(
				s.Margin(6, 0, 0, 0), s.FontSize(theme.FontControl), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
		})

		ui.Show(func() bool {
			_ = st.dataRevSig.Get()
			return !st.emptyLibrary && len(st.allItems) > 0
		}, func() {
			wrap := ui.Row().Key("gallery-search-wrap").Style(
				s.NoShrink(true),
				s.Width(func() s.Length {
					w, _ := viewDims()
					padX := float32(32)
					if narrowMemo.Get() {
						padX = 16
					}
					searchW := float32(240)
					if w > 0 {
						searchW = min(float32(240), max(float32(140), w-2*padX))
					}
					return s.Px(searchW)
				}),
			)
			// 搜索框聚焦且不在详情层时按 Esc 立即清空查询。
			wrap.OnKey(func(ev ui.KeyEvent) bool {
				if ev.Mods == 0 && ev.Key == ui.KeyEscape && st.openItemID == "" && st.searchQuery != "" {
					st.setSearchQuery("")
					return true
				}
				return false
			})
			wrap.Children(func() {
				ui.DynamicOn(c.Locale, func(loc string) {
					lm := locales.In(loc)
					form.SearchBox(form.SearchBoxSpec{
						BoxKey:      "gallery-search-box",
						InputKey:    "gallery-search-input",
						ClearKey:    "gallery-search-clear",
						Query:       st.searchQuerySig,
						Label:       lm.GallerySearchPlaceholder(),
						Placeholder: lm.GallerySearchPlaceholder(),
						ClearLabel:  func() string { return lm.CommonClearSearch() },
						Ref:         &st.searchEl,
						OnChange:    st.setSearchQuery,
					})
				})
			})
		})
	})
}

func (st *galleryState) buildGalleryErrorBanner() {
	c := ui.Current()
	r := theme.Reader()
	ui.Show(func() bool { return st.errorTextSig.Get() != "" }, func() {
		ui.Row().Key("gallery-error-banner").Style(
			s.Width(s.Fill), s.Margin(8, 0, 4, 0), s.Padding(8, 12), s.Gap(8),
			s.Align(s.Center), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RBtn),
					s.Background(cur.Danger.Alpha(0.10)),
					s.BorderColor(cur.Danger.Alpha(0.32)),
				)
			}),
		).Children(func() {
			ui.Text(st.errorTextSig.Get).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontSmall),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
			action.Button(action.ButtonSpec{
				Key:     "gallery-error-retry",
				Label:   func() string { return liveMessages(c).CommonRetry() },
				Size:    action.SizeXS,
				Tone:    action.ToneGhost,
				OnClick: func() { st.loadList(true) },
			})
			action.IconButton(action.IconSpec{
				Key:      "gallery-error-dismiss",
				Icon:     icons.Close,
				Label:    func() string { return liveMessages(c).LightboxCloseLabel() },
				Size:     theme.HeightXS,
				IconSize: 12,
				Tone:     action.IconToneMuted,
				OnClick:  func() { st.setError("") },
			})
		})
	})
}

func (st *galleryState) buildGalleryLightbox(shownMemo *ui.Memo[*[]pluginapi.MediaGalleryItem]) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := theme.ReducedOf(r)

	resolveItem := func(idx int) pluginapi.MediaGalleryItem {
		list := *shownMemo.Peek()
		if len(list) > 0 && idx >= 0 && idx < len(list) && (st.lb.itemID == "" || list[idx].ID == st.lb.itemID) {
			return list[idx]
		}
		if it, ok := st.findItemByID(st.lb.itemID); ok {
			return it
		}
		if len(list) > 0 {
			return list[max(0, min(len(list)-1, idx))]
		}
		return pluginapi.MediaGalleryItem{}
	}
	itemCount := func() int {
		list := *shownMemo.Get()
		for _, it := range list {
			if it.ID == st.lb.itemID {
				return len(list)
			}
		}
		if st.lb.itemID != "" {
			return 1
		}
		return 0
	}
	syncTransform := func() {
		st.lb.scaleSig.Set(st.lb.scale)
		st.lb.offXSig.Set(st.lb.offX)
		st.lb.offYSig.Set(st.lb.offY)
		st.lb.transformedSig.Set(lightbox.IsTransformed(st.lb.scale, st.lb.offX, st.lb.offY))
	}
	setScale := func(next float32) {
		if st.lb.slide.Active {
			st.lb.slide.Reset()
			st.lb.slidingSig.Set(false)
		}
		st.lb.scale = min(galleryLightboxMaxScale, max(galleryLightboxMinScale, next))
		if st.lb.scale <= 1.01 {
			st.lb.offX, st.lb.offY = 0, 0
		}
		syncTransform()
	}
	panBy := func(dx, dy float32) {
		st.lb.offX += dx
		st.lb.offY += dy
		syncTransform()
	}
	resetTransform := func() {
		st.lb.scale, st.lb.offX, st.lb.offY = 1, 0, 0
		syncTransform()
	}
	stepIndex := func(delta int) {
		list := *shownMemo.Peek()
		if len(list) <= 1 {
			return
		}
		nextIdx := (st.lb.indexSig.Peek() + delta + len(list)) % len(list)
		nextItem := list[nextIdx]
		st.lb.itemID = nextItem.ID
		st.lb.indexSig.Set(nextIdx)
		st.lb.ownedIDSig.Set(nextItem.ID)
		st.syncLightboxOwner(nextItem.MediaRef)
		resetTransform()
		if st.openItemID != "" {
			st.openDetailSettled(nextItem.ID)
		}
	}
	closeLB := func() {
		cur := resolveItem(st.lb.indexSig.Peek())
		st.closeLightboxAnimated(cur, r.Peek().RCard, ui.Untrack(reducedFn))
	}

	lightbox.View(lightbox.ViewSpec{
		Key:     "gallery-lightbox",
		Flight:  &st.lb.flight,
		Slide:   &st.lb.slide,
		Open:    st.lb.openSig.Get,
		Reduced: reducedFn,
		Index:   st.lb.indexSig.Get,
		Count:   itemCount,
		Scale:   st.lb.scaleSig.Get,
		OffsetX: st.lb.offXSig.Get,
		OffsetY: st.lb.offYSig.Get,
		RenderRevision: func() [2]uint64 {
			cur := resolveItem(st.lb.indexSig.Get())
			var bmpReady uint64
			if st.flightBitmap(cur) != nil {
				bmpReady = 1
			}
			return [2]uint64{st.dataRevSig.Get(), (st.detailRevSig.Get() << 1) | bmpReady}
		},
		ResolveSource: func(idx int) (ui.ImageSource, bool, string) {
			cur := resolveItem(idx)
			title := firstNonEmpty(itemDisplayWords(cur), itemFallbackFilename(cur.MediaRef), cur.ID)
			if cur.MediaRef == "" {
				return nil, false, title
			}
			type lbBmpRes struct {
				bmp     *ui.Bitmap
				loading bool
			}
			res := ui.Untrack(func() lbBmpRes {
				if full, fullLoading := st.bitmapState(cur.MediaRef, 0); full != nil {
					return lbBmpRes{bmp: full}
				} else if thumb, thumbLoading := st.bitmapState(firstNonEmpty(cur.ThumbRef, cur.MediaRef), galleryTileThumb); thumb != nil {
					return lbBmpRes{bmp: thumb}
				} else {
					return lbBmpRes{loading: fullLoading || thumbLoading}
				}
			})
			return res.bmp, res.loading, title
		},
		FallbackView: func(loading bool, title string) {
			ui.Box().Style(s.Padding(24, 32), theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Float))
			})).Children(func() {
				ui.Text(func() string {
					if loading {
						return liveMessages(c).CommonLoading()
					}
					return liveMessages(c).LightboxLoadFailed(title)
				}).Style(s.FontSize(13), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
			})
		},
		OnRestRectUpdated: func(rest ui.Rect) {
			if !st.lb.openSent && st.lb.openSig.Peek() && rest.W > 0 && rest.H > 0 {
				st.lb.openSent = true
				cur := resolveItem(st.lb.indexSig.Peek())
				if st.deps.Flight != nil {
					st.deps.Flight("lightbox:"+cur.ID, cur.MediaRef, st.lb.openRect, rest, true)
				}
			}
		},
		OnFitScaleChanged: func(fit float32) {
			if math.Abs(float64(fit-st.lb.fitScaleSig.Peek())) > 0.005 {
				st.lb.fitScaleSig.Set(fit)
			}
		},
		OnRequestClose:   closeLB,
		OnSetScale:       setScale,
		OnPanDelta:       panBy,
		OnResetTransform: resetTransform,
		OnStepIndex:      stepIndex,
		OnCloseComplete: func() {
			st.lb.ownedIDSig.Set("")
			st.syncLightboxOwner("")
		},
		AnimatingSig: st.lb.animSig,
		SlidingSig:   st.lb.slidingSig,
		LastSource:   &st.lb.lastSource,
		LastRest:     &st.lb.lastRest,
		Labels: lightbox.Labels{
			DialogLabel: func() string {
				cur := resolveItem(st.lb.indexSig.Get())
				title := firstNonEmpty(itemDisplayWords(cur), itemFallbackFilename(cur.MediaRef), cur.ID)
				return liveMessages(c).LightboxLabel(title)
			},
		},
		RenderChrome: func(zoomIn, zoomOut func()) {
			st.buildGalleryLightboxChrome(resolveItem, zoomIn, zoomOut, resetTransform, closeLB)
		},
	})
}

func (st *galleryState) buildGalleryLightboxChrome(
	resolveItem func(int) pluginapi.MediaGalleryItem,
	zoomIn, zoomOut, resetTransform, closeLB func(),
) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := theme.ReducedOf(r)
	locStr := func(fn func(locales.Messages) string) func() string {
		return func() string { return fn(liveMessages(c)) }
	}
	chromeMotionAttr := s.Dynamic(func() s.Attr {
		return theme.MotionAttr(galleryLightboxChromeSpec(reducedFn()))
	})
	hoverAttr := theme.HoverOf(r)
	glassBtn := func(key string, ic *ui.SVG, label, tip func(locales.Messages) string, tipSide theme.TooltipPlacement, onClick func()) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key, Label: locStr(label), Tooltip: locStr(tip), TooltipPlacement: tipSide,
			Tone: primitive.ToneBare, Width: 30, Height: 30, CustomRadius: 15, Justify: s.Center,
			ExtraStyle: []s.Attr{galleryLBIconBtnAttr, hoverAttr}, OnClick: onClick,
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup(key+"-ic", ic, 15, galleryLBWhite)
			},
		})
	}

	ui.Row().Key("gallery-lb-topbar").Style(
		s.Position(s.Absolute), s.Top(16), s.Right(20), s.Align(s.Center), chromeMotionAttr,
	).PassThrough(true).Children(func() {
		ui.Row().Key("gallery-lb-toolbar").Style(
			s.Padding(4), s.Gap(2), s.Radius(19), s.Background(galleryLBGlassBg),
			s.BorderWidth(1), s.BorderColor(galleryLBGlassBorder), s.Align(s.Center),
		).Children(func() {
			if st.deps.Annotate != nil {
				glassBtn(
					"gallery-lb-annotate", icons.Pencil,
					locales.Messages.AnnotateButton, locales.Messages.AnnotateButtonTooltip,
					theme.TooltipBottom,
					func() {
						cur := resolveItem(st.lb.indexSig.Peek())
						st.closeLightboxImmediate()
						st.triggerAnnotate(cur)
					},
				)
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: "gallery-lb-copy", Label: locStr(locales.Messages.LightboxCopyLabel),
				Tooltip: locStr(locales.Messages.LightboxCopyTooltip), TooltipPlacement: theme.TooltipBottom,
				Tone: primitive.ToneBare, Width: 30, Height: 30, CustomRadius: 15, Justify: s.Center,
				ExtraStyle: []s.Attr{galleryLBIconBtnAttr, hoverAttr},
				OnClick: func() {
					cur := resolveItem(st.lb.indexSig.Peek())
					st.runGalleryAction(cur.ID, actionGalleryCopy, nil, func(resp pluginapi.MediaGalleryActionResponse) {
						if _, ok := st.applyHostResult(resp); ok {
							st.markLightboxCopied()
						}
					})
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Show(st.lb.copiedSig.Get, func() {
						ui.Icon(icons.Check).Style(s.Width(15), s.Height(15), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })))
					}, func() {
						action.AnimatedIconGroup("gallery-lb-copy-ic", icons.Copy, 15, galleryLBWhite)
					})
				},
			})
			glassBtn(
				"gallery-lb-save", icons.Download,
				locales.Messages.LightboxSaveAsLabel, locales.Messages.LightboxSaveAsTooltip,
				theme.TooltipBottom,
				func() { st.downloadItem(resolveItem(st.lb.indexSig.Peek())) },
			)
			glassBtn(
				"gallery-lb-close", icons.Close,
				locales.Messages.LightboxCloseLabel, locales.Messages.SettingsCloseTooltip,
				theme.TooltipBottom, closeLB,
			)
		})
	})

	ui.Row().Key("gallery-lb-zoombar").Style(
		s.Position(s.Absolute), s.Left(20), s.Bottom(20), s.Padding(4, 6), s.Gap(2), s.Radius(19),
		s.Background(galleryLBGlassBg), s.BorderWidth(1), s.BorderColor(galleryLBGlassBorder),
		s.Align(s.Center), chromeMotionAttr,
	).Children(func() {
		glassBtn(
			"gallery-lb-zoom-out", icons.ZoomOut,
			locales.Messages.LightboxZoomOutLabel, locales.Messages.LightboxZoomOutTooltip,
			theme.TooltipTop, zoomOut,
		)
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "gallery-lb-zoom-pct", Label: locStr(locales.Messages.LightboxZoomResetLabel),
			Tooltip: locStr(locales.Messages.LightboxZoomResetTooltip), TooltipPlacement: theme.TooltipTop,
			Tone: primitive.ToneBare, Height: 28, Padding: s.Padding(0, 8), CustomRadius: 14, Justify: s.Center,
			ExtraStyle: []s.Attr{s.Hover(s.Background(s.RGBA(255, 255, 255, 0.14))), hoverAttr},
			OnClick:    resetTransform,
			Children: func(_ primitive.InteractiveState) {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", max(1, int(math.Round(float64(st.lb.fitScaleSig.Get()*st.lb.scaleSig.Get())*100))))
				}).Style(s.FontSize(12), s.TextColor(galleryLBWhite), s.FontFeatures("tnum"), s.SingleLine(true))
			},
		})
		glassBtn(
			"gallery-lb-zoom-in", icons.ZoomIn,
			locales.Messages.LightboxZoomInLabel, locales.Messages.LightboxZoomInTooltip,
			theme.TooltipTop, zoomIn,
		)
		ui.Show(st.lb.transformedSig.Get, func() {
			glassBtn(
				"gallery-lb-zoom-fit", icons.Maximize2,
				locales.Messages.LightboxZoomFitLabel, locales.Messages.LightboxZoomFitTooltip,
				theme.TooltipTop, resetTransform,
			)
		})
	})
}

func (st *galleryState) markLightboxCopied() {
	st.lb.copiedSig.Set(true)
	if st.lb.cancelCopy != nil {
		st.lb.cancelCopy()
		st.lb.cancelCopy = nil
	}
	if st.ctx != nil {
		st.lb.cancelCopy = st.ctx.After(1500*time.Millisecond, func() {
			st.lb.cancelCopy = nil
			if !st.disposed {
				st.lb.copiedSig.Set(false)
			}
		})
	}
}
