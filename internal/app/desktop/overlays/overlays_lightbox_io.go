// overlays_lightbox_io.go 负责全屏图片灯箱的剪贴板/另存为/标注导出操作，以及工具条、缩放条、翻页控件与退场飞行层。
package overlays

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskannotate "plume/internal/app/desktop/annotate"
	"plume/internal/app/desktop/media"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func currentUIContextSafe() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}
func currentLocaleSafe() string {
	if c := currentUIContextSafe(); c != nil {
		return c.Locale()
	}
	return ""
}

func (a *view) readLightboxImageBytes(img state.LightboxImage) ([]byte, error) {
	return media.ReadLightboxImageBytes(a.app, img)
}

func (a *view) resolveLightboxSource(cur state.LightboxImage) (ui.ImageSource, bool) {
	return media.ResolveLightboxSource(a.app, cur)
}

func (a *view) markdownImageSourceState(root, path string) (ui.ImageSource, bool) {
	return media.MarkdownImageSourceState(a.app, root, path)
}

func (a *view) inlineImageSourceState(data string) (ui.ImageSource, bool) {
	return media.InlineImageSourceState(a.app, data)
}

func (a *view) inlineImageBitmapState(data string) (*ui.Bitmap, bool) {
	return media.InlineImageBitmapState(a.app, data)
}

func (a *view) writeImageToClipboard(raw []byte) error {
	if a.app.Host.WriteClipboardImage != nil {
		return a.app.Host.WriteClipboardImage(raw)
	}
	return mygo.Clipboard.WriteImage(raw)
}

func (a *view) saveLightboxImageWithBytes(cur state.LightboxImage, raw []byte) {
	if a.app.Host.SaveFileDialog == nil {
		return
	}
	saveDlg, update, defName := a.app.Host.SaveFileDialog, a.app.RT.Dispatch, cur.Title
	if defName == "" {
		defName = "image.png"
	}
	go func() {
		dst, err := saveDlg(mygo.SaveDialogOptions{Title: locales.LightboxSaveDialogTitle(), DefaultPath: defName})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		if wErr := media.WriteFileAtomic(dst, raw, 0o644); wErr != nil {
			update(func() { a.app.PushToast(ui.Toast{Title: locales.LightboxSaveFailedToast(wErr.Error()), Type: "error"}) })
			return
		}
		update(func() { a.app.PushToast(ui.Toast{Title: locales.LightboxSavedToast(filepath.Base(dst))}) })
	}()
}

func (a *view) copyLightboxImage(cur state.LightboxImage, m locales.Messages) bool {
	raw, err := a.readLightboxImageBytes(cur)
	if err != nil {
		a.app.PushToast(ui.Toast{Title: m.LightboxCopyFailedToast(err.Error()), Type: "error"})
		return false
	}
	if err := a.writeImageToClipboard(raw); err != nil {
		if a.app.Host.SaveFileDialog != nil {
			a.app.PushToast(ui.Toast{Title: m.LightboxCopyFallbackSaveToast()})
			a.saveLightboxImageWithBytes(cur, raw)
			return false
		}
		a.app.PushToast(ui.Toast{Title: m.LightboxCopyFailedToast(err.Error()), Type: "error"})
		return false
	}
	return true
}

func (a *view) openLightboxAnnotate(cur state.LightboxImage, m locales.Messages, openAnnotate func(string, bool, string)) {
	src := cur.Path
	if src == "" && cur.Data != "" {
		src = "data:image/png;base64," + cur.Data
	} else if cur.Root != "" {
		rel, err := filepath.Rel(cur.Root, cur.Path)
		if err != nil {
			a.app.PushToast(ui.Toast{Title: m.LightboxReadSourceFailedToast(err.Error()), Type: "error"})
			return
		}
		validated, err := markdown.FileImagePath(cur.Root, rel)
		if err != nil {
			a.app.PushToast(ui.Toast{Title: m.LightboxReadSourceFailedToast(err.Error()), Type: "error"})
			return
		}
		src = validated
	}
	host := a.host.orEmpty()
	if cur.OnAttach != nil && host.Annotate != nil {
		deskannotate.OpenWithCallback(host.Annotate, src, a.app.ActiveSessionID(), cur.OnAttach)
		return
	}
	openAnnotate(src, cur.FromBubble, a.app.ActiveSessionID())
}

func (a *view) saveLightboxImage(cur state.LightboxImage, m locales.Messages) {
	if a.app.Host.SaveFileDialog == nil {
		return
	}
	raw, err := a.readLightboxImageBytes(cur)
	if err != nil {
		a.app.PushToast(ui.Toast{Title: m.LightboxReadSourceFailedToast(err.Error()), Type: "error"})
		return
	}
	a.saveLightboxImageWithBytes(cur, raw)
}

func (a *view) openSingleMarkdownImageLightbox(root, path, title string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	a.app.OpenImageLightboxFor(WindowOverlayPaneID(a.app), []state.LightboxImage{{Title: title, Path: path, Root: root}}, 0)
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) openContentImagesLightbox(imgs []llm.Content, index int) {
	a.openContentImagesLightboxFor(WindowOverlayPaneID(a.app), imgs, index)
}

func (a *view) openContentImagesLightboxFor(paneID string, imgs []llm.Content, index int) {
	if len(imgs) == 0 {
		return
	}
	fallback := locales.ChatImageAttachmentFallback()
	if loc := currentLocaleSafe(); loc != "" {
		fallback = locales.In(loc).ChatImageAttachmentFallback()
	}
	lbImages := make([]state.LightboxImage, 0, len(imgs))
	for _, img := range imgs {
		p, d, title := strings.TrimSpace(img.Path), strings.TrimSpace(img.Data), strings.TrimSpace(img.Name)
		if title == "" {
			if p != "" {
				title = filepath.Base(p)
			} else {
				title = fallback
			}
		}
		lbImages = append(lbImages, state.LightboxImage{Title: title, Path: p, Data: d, FromBubble: true})
	}
	a.app.OpenImageLightboxFor(paneID, lbImages, index)
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) buildLightboxBars(ctrl *lightboxModalCtrl, zoomIn, zoomOut func()) {
	r, c := ctrl.r, ctrl.c
	curMsg := func() locales.Messages { return locales.In(ui.Untrack(c.Locale)) }
	locStr := func(fn func(locales.Messages) string) func() string {
		return func() string { return fn(locales.In(c.Locale())) }
	}
	chromeMotionAttr := s.Dynamic(func() s.Attr {
		return theme.MotionAttr(anim.LightboxChromeTransition(ctrl.watchReduced()))
	})
	hoverAttr := theme.HoverOf(r)
	glassIconBtn := func(key string, ic *ui.SVG, label, tip func(locales.Messages) string, tipSide theme.TooltipPlacement, onClick func()) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:              key,
			Label:            locStr(label),
			Tooltip:          locStr(tip),
			TooltipPlacement: tipSide,
			Tone:             primitive.ToneBare,
			Width:            30,
			Height:           30,
			CustomRadius:     15,
			Justify:          s.Center,
			ExtraStyle:       []s.Attr{lbIconBtnAttr, hoverAttr},
			OnClick:          onClick,
			Children: func(_ primitive.InteractiveState) {
				kit.AnimatedIconGroup(key+"-ic", ic, 15, lbWhite)
			},
		})
	}

	// 顶栏：仅右上角毛玻璃工具条（不渲染左上角文件名）。
	topBar := ui.Row().Key("lightbox-topbar").Style(
		s.Position(s.Absolute), s.Top(16), s.Right(20), s.Align(s.Center), chromeMotionAttr,
	).PassThrough(true)
	topBar.Children(func() {
		// 挂防穿透护盾拦截按钮间隙与毛玻璃内边距点击，避免穿透到底层 hitBg.OnClick 误关看图器。
		ui.Row().Key("lightbox-toolbar").Style(
			s.Padding(4), s.Gap(2), s.Radius(19), s.Background(lbGlassBg), s.BorderWidth(1), s.BorderColor(lbGlassBorder),
			s.Align(s.Center), overlay.BlockBackdropPointerAttr(),
		).Children(func() {
			host := a.host.orEmpty()
			openAnnotate := host.OpenLightboxAnnotate
			if openAnnotate == nil && host.Annotate != nil {
				openAnnotate = func(srcPath string, fromBubble bool, sessionID string) {
					deskannotate.Open(host.Annotate, srcPath, fromBubble, sessionID)
				}
			}
			if openAnnotate != nil {
				glassIconBtn("lightbox-annotate", icons.Pencil, locales.Messages.AnnotateButton, locales.Messages.AnnotateButtonTooltip, theme.TooltipBottom, func() {
					a.openLightboxAnnotate(ctrl.imageAt(ctrl.idxSig.Peek()), curMsg(), openAnnotate)
				})
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:              "lightbox-copy",
				Label:            locStr(locales.Messages.LightboxCopyLabel),
				Tooltip:          locStr(locales.Messages.LightboxCopyTooltip),
				TooltipPlacement: theme.TooltipBottom,
				Tone:             primitive.ToneBare,
				Width:            30,
				Height:           30,
				CustomRadius:     15,
				Justify:          s.Center,
				ExtraStyle:       []s.Attr{lbIconBtnAttr, hoverAttr},
				OnClick: func() {
					if a.copyLightboxImage(ctrl.imageAt(ctrl.idxSig.Peek()), curMsg()) {
						ctrl.markCopied()
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Show(ctrl.copiedSig.Get, func() {
						ui.Icon(icons.Check).Style(s.Width(15), s.Height(15), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })))
					}, func() {
						kit.AnimatedIconGroup("lightbox-copy-ic", icons.Copy, 15, lbWhite)
					})
				},
			})
			glassIconBtn("lightbox-save", icons.Download, locales.Messages.LightboxSaveAsLabel, locales.Messages.LightboxSaveAsTooltip, theme.TooltipBottom, func() {
				a.saveLightboxImage(ctrl.imageAt(ctrl.idxSig.Peek()), curMsg())
			})
			glassIconBtn("lightbox-close", icons.Close, locales.Messages.LightboxCloseLabel, locales.Messages.SettingsCloseTooltip, theme.TooltipBottom, a.app.CloseImageLightbox)
		})
	})

	// 左下角毛玻璃缩放条（- / 真实缩放% / + / 适应），挂防穿透护盾防止按钮间隙与内边距点击误关看图器。
	zoomBar := ui.Row().Key("lightbox-zoombar").Style(
		s.Position(s.Absolute), s.Left(20), s.Bottom(20), s.Padding(4, 6), s.Gap(2), s.Radius(19),
		s.Background(lbGlassBg), s.BorderWidth(1), s.BorderColor(lbGlassBorder), s.Align(s.Center),
		overlay.BlockBackdropPointerAttr(), chromeMotionAttr,
	)
	zoomBar.Children(func() {
		glassIconBtn("lightbox-zoom-out", icons.ZoomOut, locales.Messages.LightboxZoomOutLabel, locales.Messages.LightboxZoomOutTooltip, theme.TooltipTop, zoomOut)
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:              "lightbox-zoom-pct",
			Label:            locStr(locales.Messages.LightboxZoomResetLabel),
			Tooltip:          locStr(locales.Messages.LightboxZoomResetTooltip),
			TooltipPlacement: theme.TooltipTop,
			Tone:             primitive.ToneBare,
			Height:           28,
			Padding:          s.Padding(0, 8),
			CustomRadius:     14,
			Justify:          s.Center,
			ExtraStyle: []s.Attr{
				s.Hover(s.Background(s.RGBA(255, 255, 255, 0.14))),
				hoverAttr,
			},
			OnClick: ctrl.resetTransform,
			Children: func(_ primitive.InteractiveState) {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", max(1, int(math.Round(float64(ctrl.fitScaleSig.Get()*ctrl.scaleSig.Get())*100))))
				}).Style(s.FontSize(12), s.TextColor(lbWhite), s.FontFeatures("tnum"), s.SingleLine(true))
			},
		})
		glassIconBtn("lightbox-zoom-in", icons.ZoomIn, locales.Messages.LightboxZoomInLabel, locales.Messages.LightboxZoomInTooltip, theme.TooltipTop, zoomIn)
		ui.Show(ctrl.transformedSig.Get, func() {
			glassIconBtn("lightbox-zoom-fit", icons.Maximize2, locales.Messages.LightboxZoomFitLabel, locales.Messages.LightboxZoomFitTooltip, theme.TooltipTop, ctrl.resetTransform)
		})
	})

	ui.Show(func() bool {
		lb := ctrl.curLB()
		return lb != nil && len(lb.Images) > 1
	}, func() {
		a.buildLightboxPager(ctrl, chromeMotionAttr)
	})
}

func (a *view) buildLightboxPager(ctrl *lightboxModalCtrl, chromeMotionAttr s.Attr) {
	pagerWrap := ui.Row().Key("lightbox-pager-wrap").Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(22), s.Justify(s.Center), chromeMotionAttr,
	).PassThrough(true)
	pagerWrap.Children(func() {
		// 页码胶囊为静态文字容器，挂防穿透护盾拦截点击避免穿透到底层 hitBg.OnClick 误关看图器。
		ui.Row().Key("lightbox-pager").Style(
			s.Height(30), s.Padding(0, 12), s.Radius(15), s.Background(lbGlassBg),
			s.BorderWidth(1), s.BorderColor(lbGlassBorder), s.Align(s.Center), s.Justify(s.Center),
			overlay.BlockBackdropPointerAttr(),
		).Children(func() {
			ui.Text(func() string {
				total := 1
				if lb := ctrl.curLB(); lb != nil && len(lb.Images) > 0 {
					total = len(lb.Images)
				}
				return fmt.Sprintf("%d / %d", ctrl.idxSig.Get()+1, total)
			}).Style(s.FontSize(12.5), s.TextColor(s.RGBA(255, 255, 255, 0.88)), s.FontFeatures("tnum"), s.SingleLine(true))
		})
	})
	navTopFn := func() s.Length { return s.Px(max(float32(60), (ctrl.winSize.Get().Height-36)/2)) }
	buildNavBtn := func(key string, sideAttr s.Attr, ic *ui.SVG, labelFn func() string, delta int) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:          key,
			Label:        labelFn,
			Tone:         primitive.ToneBare,
			Width:        36,
			Height:       36,
			CustomRadius: 18,
			Justify:      s.Center,
			ExtraStyle: []s.Attr{
				s.Position(s.Absolute), sideAttr, s.Top(navTopFn),
				s.Background(lbGlassBg), s.BorderWidth(1), s.BorderColor(lbGlassBorder),
				s.Hover(s.Background(s.RGBA(255, 255, 255, 0.24))),
				chromeMotionAttr,
			},
			OnClick: func() { ctrl.stepIndex(delta) },
			Children: func(_ primitive.InteractiveState) {
				kit.AnimatedIconGroup(key+"-ic", ic, 18, lbWhite)
			},
		})
	}
	buildNavBtn("lightbox-prev", s.Left(20), icons.ChevronLeft, locales.LightboxPrev, -1)
	buildNavBtn("lightbox-next", s.Right(20), icons.Chevron, locales.LightboxNext, 1)
}

func (ctrl *lightboxModalCtrl) imageAt(i int) state.LightboxImage {
	if lb := ctrl.curLB(); lb != nil && len(lb.Images) > 0 {
		if i >= 0 && i < len(lb.Images) {
			return lb.Images[i]
		}
		return lb.Images[0]
	}
	return ctrl.st.lastImage
}

func (ctrl *lightboxModalCtrl) resetTransform() {
	if lb := ui.Untrack(ctrl.curLB); lb != nil {
		lb.Scale, lb.OffsetX, lb.OffsetY = 1, 0, 0
		ctrl.syncSignalsFromLB(lb)
	}
}

func (ctrl *lightboxModalCtrl) setScale(next float32) {
	lb := ui.Untrack(ctrl.curLB)
	if lb == nil {
		return
	}
	if ctrl.st.slide.Active {
		ctrl.st.slide.Reset()
		ctrl.slidingSig.Set(false)
	}
	lb.Scale = min(float32(5), max(float32(0.25), next))
	if lb.Scale <= 1.01 {
		lb.OffsetX, lb.OffsetY = 0, 0
	}
	ctrl.syncSignalsFromLB(lb)
}

func (ctrl *lightboxModalCtrl) stepIndex(delta int) {
	lb := ui.Untrack(ctrl.curLB)
	if lb == nil || len(lb.Images) <= 1 {
		return
	}
	ctrl.st.startSlideStep(ctrl.c, lb, delta, ctrl.winSize.Peek(), ctrl.r.Peek().RCard, ctrl.isReduced(), ctrl.v.resolveLightboxSource)
	ctrl.animSig.Set(false)
	ctrl.idxSig.Set(lb.Index)
	ctrl.resetTransform()
	ctrl.slidingSig.Set(ctrl.st.slide.Active)
}
