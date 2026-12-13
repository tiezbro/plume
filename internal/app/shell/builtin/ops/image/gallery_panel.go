// gallery_panel.go 实现画廊详情页右侧（窄屏折叠到底部）4 分区信息栏：
// 会话与快捷操作、衍生谱系入口、提示词展示与一键复制、生成参数事实表。
package image

import (
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (p *Plugin) buildGalleryDetailPanel(
	m locales.Messages,
	entry domain.GalleryEntry,
	idx domain.GalleryIndex,
	narrow bool,
	availDims func() (float32, float32),
	leaving bool,
) {
	r := theme.Reader()
	panelAttrs := []s.Attr{
		s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
		}),
		p.galleryChromeAttr(),
	}
	if narrow {
		panelAttrs = append(panelAttrs,
			s.Width(s.Fill),
			s.MaxHeight(func() s.Length {
				_, availH := availDims()
				return s.Px(max(float32(180), availH*0.46))
			}),
			s.BorderWidth(1, 0, 0, 0),
		)
	} else {
		panelAttrs = append(panelAttrs,
			s.Width(func() s.Length { return s.Px(p.panelWidthSig.Get()) }),
			s.Height(s.Fill),
			s.BorderWidth(0, 0, 0, 1),
		)
	}

	panel := ui.Column().Key("gallery-detail-panel").Style(panelAttrs...)
	if leaving {
		panel.IgnoreInput(true).AccessHidden(true)
	}
	panel.Children(func() {
		layout.NativeScroll("gallery-detail-scroll", kit.EnsureScroll(&p.detailScroll), layout.NativeScrollOptions{
			TopInset: 4, BottomInset: func() float32 { return 4 },
		}, func() {
			ui.Column().Key("gallery-detail-panel-content").Style(
				s.Width(s.Fill), s.Padding(16, 20, 32, 20), s.Gap(28),
			).Children(func() {
				p.buildGallerySessionSection(m, entry, idx)
				p.buildGalleryLineageSection(m, entry, idx)
				if entry.IsDrawn() {
					p.buildGalleryPromptSection(m, entry.Record)
					p.buildGalleryFactsSection(m, entry.Record)
				}
			})
		})
	})
}

func (p *Plugin) buildGallerySessionSection(
	m locales.Messages,
	entry domain.GalleryEntry,
	idx domain.GalleryIndex,
) {
	c := ui.Current()
	r := theme.Reader()
	drawing, hasDrawing := domain.DrawingFor(entry, idx)
	liveTitle := p.liveSessionTitle(entry.Record)
	sessTitleFn := func() string {
		if liveTitle != "" {
			return liveTitle
		}
		return liveMessages(c, m).GalleryUntitled()
	}
	projName := p.liveProjectName(entry.Record)
	whenFn := func() string {
		loc := ""
		if c != nil {
			loc = c.Locale()
		}
		when := formatGalleryWhen(loc, entry.Record.CreatedAt)
		if projName != "" {
			if when != "" {
				return when + " · " + projName
			}
			return projName
		}
		return when
	}
	hasWhen := !entry.Record.CreatedAt.IsZero() || projName != ""

	ui.Column().Key("gallery-detail-session-sec").Style(s.Width(s.Fill)).Children(func() {
		var onLocate func()
		if hasDrawing {
			onLocate = func() { p.locateInTranscript(drawing.Record) }
		}
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       "gallery-detail-session",
			Label:     sessTitleFn,
			Tone:      primitive.ToneBare,
			FillWidth: true,
			Justify:   s.Start,
			Align:     s.Center,
			Disabled:  func() bool { return !hasDrawing },
			OnClick:   onLocate,
			Children: func(_ primitive.InteractiveState) {
				tAttrs := []s.Attr{
					s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.SingleLine(true),
				}
				if hasDrawing {
					tAttrs = append(tAttrs, s.GroupHover(s.Underline(true)))
				}
				ui.Text(sessTitleFn).Style(tAttrs...)
			},
		})
		if hasWhen {
			ui.Text(whenFn).Style(
				s.Margin(4, 0, 0, 0), s.FontSize(theme.FontCaption), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		}

		ui.Row().Key("gallery-detail-actions").Style(
			s.Margin(12, 0, 0, 0), s.Gap(6), s.Align(s.Center),
		).Children(func() {
			action.Button(action.ButtonSpec{
				Key:      "gallery-detail-locate",
				Label:    func() string { return liveMessages(c, m).GalleryLocateChat() },
				Icon:     icons.ArrowUpRight,
				IconSize: 14,
				Size:     action.SizeMD,
				Tone:     action.ToneSoft,
				Disabled: func() bool { return !hasDrawing },
				OnClick:  func() { p.locateInTranscript(drawing.Record) },
			})
			action.IconButton(action.IconSpec{
				Key:      "gallery-detail-save",
				Icon:     icons.Download,
				Label:    func() string { return liveMessages(c, m).GallerySaveAs() },
				Size:     theme.HeightMD,
				IconSize: 15,
				Tone:     action.IconToneMuted,
				OnClick:  func() { p.downloadRecordImage(peekMessages(c, m), entry.Record) },
			})
		})
	})
}

func (p *Plugin) buildGalleryPromptSection(m locales.Messages, rec domain.Record) {
	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("gallery-prompt-sec").Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Key("gallery-prompt-head").Style(
			s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Margin(0, 0, 8, 0),
		).Children(func() {
			ui.Text(func() string { return liveMessages(c, m).GalleryDetailPrompt() }).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			ui.DynamicOn(c.Locale, func(loc string) {
				lbl := locales.In(loc).GalleryCopyPrompt()
				action.CopyButton(action.CopySpec{
					Key:      "gallery-copy-prompt",
					Label:    lbl,
					Tooltip:  lbl,
					Text:     func() string { return rec.Prompt },
					Copied:   p.copiedPromptSig,
					Size:     theme.HeightXS,
					IconSize: 13,
				})
			})
		})
		ui.Text(rec.Prompt).Style(
			s.FontSize(theme.FontControl), s.LineHeight(1.5),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		).Selectable()
		if rev := strings.TrimSpace(rec.RevisedPrompt); rev != "" && rev != strings.TrimSpace(rec.Prompt) {
			ui.Text(func() string { return liveMessages(c, m).GalleryRevisedPrefix() + rev }).Style(
				s.Margin(8, 0, 0, 0), s.FontSize(theme.FontSmall), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			).Selectable()
		}
	})
}

func (p *Plugin) ensureUISignals() {
	if p == nil {
		return
	}
	if p.uiRev == nil {
		p.uiRev = ui.NewSignal[uint64](0)
	}
	if p.searchQuerySig == nil {
		p.searchQuerySig = ui.NewSignal(p.searchQuery)
	}
	if p.openMediaSig == nil {
		p.openMediaSig = ui.NewSignal(p.openMedia)
	}
	if p.panelWidthSig == nil {
		initW := p.panelWidth
		if initW <= 0 {
			initW = galleryPanelDefaultW
		}
		p.panelWidthSig = ui.NewSignal(initW)
	}
	if p.editDraftSig == nil {
		p.editDraftSig = ui.NewSignal(p.editDraft)
	}
	if p.markedRev == nil {
		p.markedRev = ui.NewSignal[uint64](0)
	}
	if p.runningRev == nil {
		p.runningRev = ui.NewSignal[uint64](0)
	}
	if p.copiedPromptSig == nil {
		p.copiedPromptSig = ui.NewSignal(false)
	}
	if p.motionRev == nil {
		p.motionRev = ui.NewSignal[uint64](0)
	}
	if p.closingDetailSig == nil {
		p.closingDetailSig = ui.NewSignal(false)
	}
	if p.editFocusedSig == nil {
		p.editFocusedSig = ui.NewSignal(false)
	}
}

func (p *Plugin) watchUI() uint64 {
	p.ensureUISignals()
	p.uiMounted.Store(true)
	return p.uiRev.Get()
}

func (p *Plugin) notifyUI() {
	if p == nil || !p.uiMounted.Load() {
		return
	}
	if p.awaitEditFrom != "" {
		if st := p.Store(); st != nil {
			p.reconcileAwaitEdit(st.ListTopLevelRecords())
		}
	}
	if p.uiRev != nil {
		p.uiRev.Set(p.uiRev.Peek() + 1)
	}
}

func (p *Plugin) bumpMarked() {
	if p != nil && p.uiMounted.Load() && p.markedRev != nil {
		p.markedRev.Set(p.markedRev.Peek() + 1)
	}
}

func (p *Plugin) bumpRunning() {
	if p != nil && p.uiMounted.Load() && p.runningRev != nil {
		p.runningRev.Set(p.runningRev.Peek() + 1)
	}
}

func (p *Plugin) bumpMotion() {
	if p != nil && p.motionRev != nil {
		p.motionRev.Set(p.motionRev.Peek() + 1)
	}
}

func (p *Plugin) setClosingDetail(v bool) {
	if p != nil && p.closingDetailSig != nil && p.closingDetailSig.Peek() != v {
		p.closingDetailSig.Set(v)
	}
}

func (p *Plugin) dispatchUI(fn func()) {
	if p == nil || fn == nil || !p.uiMounted.Load() {
		return
	}
	if p.app != nil && p.app.RT != nil && p.app.RT.HasDispatch() {
		p.app.RT.PostUI(fn)
		return
	}
	fn()
}

func (p *Plugin) requestRepaint() {
	if rt := p.rt.Load(); rt != nil && rt.host != nil {
		rt.host.RequestRepaint()
	}
	p.dispatchUI(p.notifyUI)
}

func (p *Plugin) reduceMotion() bool {
	if r, ok := theme.BoundReader(); ok && r.Peek().Reduced {
		return true
	}
	if p != nil && p.app != nil {
		return p.app.ReduceMotion()
	}
	if c := ui.Current(); c != nil {
		return ui.Untrack(c.Preferences).ReduceMotion
	}
	return false
}

func (p *Plugin) setSearchQuery(q string) {
	if p == nil {
		return
	}
	p.searchQuery = q
	if p.searchQuerySig != nil && p.searchQuerySig.Peek() != q {
		p.searchQuerySig.Set(q)
	}
}

func (p *Plugin) setEditDraft(text string) {
	if p == nil {
		return
	}
	p.editDraft = text
	if p.editDraftSig != nil && p.editDraftSig.Peek() != text {
		p.editDraftSig.Set(text)
	}
}

func (p *Plugin) setOpenMedia(mediaPath string) {
	if p == nil {
		return
	}
	clean := filepath.Base(strings.TrimSpace(mediaPath))
	if clean == "." {
		clean = ""
	}
	p.openMedia = clean
	if p.openMediaSig != nil && p.openMediaSig.Peek() != clean {
		p.openMediaSig.Set(clean)
	}
}

func (p *Plugin) setPanelWidth(w float32) {
	if p == nil {
		return
	}
	p.panelWidth = w
	if p.panelWidthSig != nil && p.panelWidthSig.Peek() != w {
		p.panelWidthSig.Set(w)
	}
}

func (p *Plugin) setMarkedImage(rawPNG []byte) {
	if len(rawPNG) == 0 {
		return
	}
	cp := append([]byte(nil), rawPNG...)
	p.markedPNG = cp
	bmp, err := ui.DecodeBitmapScaled(cp, 128)
	if err != nil {
		bmp, _ = ui.DecodeBitmap(cp)
	}
	p.markedBmp = bmp
	p.bumpMarked()
	p.requestRepaint()
}

func (p *Plugin) clearMarkedImage() {
	p.markedPNG, p.markedBmp = nil, nil
	p.bumpMarked()
}

func (p *Plugin) clearDetailTransient() {
	p.clearMarkedImage()
	if p.copiedPromptSig != nil && p.uiMounted.Load() && p.copiedPromptSig.Peek() {
		p.copiedPromptSig.Set(false)
	}
}
