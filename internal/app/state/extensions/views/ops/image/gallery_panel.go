// gallery_panel.go 实现画廊详情页右侧（窄屏折叠到底部）4 分区信息栏
// （会话与快捷操作、衍生谱系、提示词与复制、参数事实表）及底部改图输入条（批注、发送、停止）。
package image

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type editActionMode uint8

const (
	editModeDisabled editActionMode = iota
	editModeReady
	editModeRunning
)

func (st *galleryState) buildGalleryDetailPanel(
	item pluginapi.MediaGalleryItem,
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
		st.galleryChromeAttr(),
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
			s.Width(func() s.Length { return s.Px(st.panelWidthSig.Get()) }),
			s.Height(s.Fill),
			s.BorderWidth(0, 0, 0, 1),
		)
	}

	panel := ui.Column().Key("gallery-detail-panel").Style(panelAttrs...)
	if leaving {
		panel.IgnoreInput(true).AccessHidden(true)
	}
	panel.Children(func() {
		layout.NativeScroll("gallery-detail-scroll", st.detailScroll, layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
		}, func() {
			ui.Column().Key("gallery-detail-panel-content").Style(
				s.Width(s.Fill), s.Padding(16, 20, 32, 20), s.Gap(28),
			).Children(func() {
				// 仅信息栏四分区响应异步 detail 与 detail_meta 回包，避免刷新详情或元数据时重建详情层或打断改图输入焦点。
				ui.DynamicOn(st.detailRevSig.Get, func(_ uint64) {
					var detail *pluginapi.MediaGalleryDetailResponse
					if st.detail != nil && st.detail.Item.ID == item.ID {
						detail = st.detail
					}
					meta := st.detailMetaFor(item.ID)
					st.buildGallerySessionSection(item, detail, meta)
					st.buildGalleryLineageSection(item, detail)
					if isDrawnItem(item) {
						st.buildGalleryPromptSection(item, meta)
						st.buildGalleryFactsSection(item, meta)
					}
				})
			})
		})
	})
}

func (st *galleryState) buildGallerySessionSection(
	item pluginapi.MediaGalleryItem,
	detail *pluginapi.MediaGalleryDetailResponse,
	meta galleryDetailMeta,
) {
	c := ui.Current()
	r := theme.Reader()
	drawing, hasDrawing := drawingItemFor(item, detail)
	sessTitle := strings.TrimSpace(item.SessionTitle)
	if sessTitle == "" && hasDrawing {
		sessTitle = strings.TrimSpace(drawing.SessionTitle)
	}
	sessTitleFn := func() string {
		if sessTitle != "" {
			return sessTitle
		}
		return liveMessages(c).GalleryUntitled()
	}
	projName := strings.TrimSpace(meta.ProjectName)
	if projName == "" && hasDrawing {
		projName = strings.TrimSpace(st.detailMetaFor(drawing.ID).ProjectName)
	}
	createdAt := itemCreatedTime(item)
	whenFn := func() string {
		loc := ""
		if c != nil {
			loc = c.Locale()
		}
		when := formatGalleryWhen(loc, createdAt)
		if projName != "" {
			if when != "" {
				return when + " · " + projName
			}
			return projName
		}
		return when
	}
	hasWhen := !createdAt.IsZero() || projName != ""
	openTargetID := item.ID
	if hasDrawing && strings.TrimSpace(drawing.ID) != "" {
		openTargetID = drawing.ID
	}

	onLocate := func() {
		if !hasDrawing {
			return
		}
		targetMeta := st.detailMetaFor(openTargetID)
		targetCallID := firstNonEmpty(targetMeta.ToolCallID, meta.ToolCallID)
		targetMediaRef := firstNonEmpty(targetMeta.MediaRef, drawing.MediaRef, item.MediaRef)
		st.runGalleryAction(openTargetID, actionGalleryOpenSession, nil, func(resp pluginapi.MediaGalleryActionResponse) {
			if _, ok := st.applyHostResult(resp); ok && st.deps.LocateInSession != nil && strings.TrimSpace(resp.OpenSessionID) != "" {
				st.deps.LocateInSession(strings.TrimSpace(resp.OpenSessionID), targetCallID, targetMediaRef)
			}
		})
	}

	ui.Column().Key("gallery-detail-session-sec").Style(s.Width(s.Fill)).Children(func() {
		var titleClick func()
		if hasDrawing {
			titleClick = onLocate
		}
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       "gallery-detail-session",
			Label:     sessTitleFn,
			Tone:      primitive.ToneBare,
			FillWidth: true,
			Justify:   s.Start,
			Align:     s.Center,
			Disabled:  func() bool { return !hasDrawing },
			OnClick:   titleClick,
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
				Label:    func() string { return liveMessages(c).GalleryLocateChat() },
				Icon:     icons.ArrowUpRight,
				IconSize: 14,
				Size:     action.SizeMD,
				Tone:     action.ToneSoft,
				Disabled: func() bool { return !hasDrawing },
				OnClick:  onLocate,
			})
			action.IconButton(action.IconSpec{
				Key:      "gallery-detail-save",
				Icon:     icons.Download,
				Label:    func() string { return liveMessages(c).GallerySaveAs() },
				Size:     theme.HeightMD,
				IconSize: 15,
				Tone:     action.IconToneMuted,
				OnClick:  func() { st.downloadItem(item) },
			})
		})
	})
}

func (st *galleryState) buildGalleryPromptSection(item pluginapi.MediaGalleryItem, meta galleryDetailMeta) {
	c := ui.Current()
	r := theme.Reader()
	promptText := item.Prompt
	ui.Column().Key("gallery-prompt-sec").Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Key("gallery-prompt-head").Style(
			s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Margin(0, 0, 8, 0),
		).Children(func() {
			ui.Text(func() string { return liveMessages(c).GalleryDetailPrompt() }).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			ui.DynamicOn(c.Locale, func(loc string) {
				lbl := locales.In(loc).GalleryCopyPrompt()
				action.CopyButton(action.CopySpec{
					Key:      "gallery-copy-prompt",
					Label:    lbl,
					Tooltip:  lbl,
					Text:     func() string { return promptText },
					Copied:   st.copiedPromptSig,
					Size:     theme.HeightXS,
					IconSize: 13,
				})
			})
		})
		ui.Text(promptText).Style(
			s.FontSize(theme.FontControl), s.LineHeight(1.5),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		).Selectable()
		if rev := strings.TrimSpace(meta.RevisedPrompt); rev != "" && rev != strings.TrimSpace(promptText) {
			ui.Text(func() string { return liveMessages(c).GalleryRevisedPrefix() + rev }).Style(
				s.Margin(8, 0, 0, 0), s.FontSize(theme.FontSmall), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			).Selectable()
		}
	})
}

func (st *galleryState) buildGalleryFactsSection(item pluginapi.MediaGalleryItem, meta galleryDetailMeta) {
	c := ui.Current()
	r := theme.Reader()
	model := strings.TrimSpace(item.Model)
	sizeStr, durStr := "", ""
	if item.Width > 0 && item.Height > 0 {
		sizeStr = fmt.Sprintf("%d × %d", item.Width, item.Height)
	}
	if meta.DurationMs > 0 {
		durStr = fmt.Sprintf("%.1fs", float64(meta.DurationMs)/1000.0)
	}
	ratio, quality := strings.TrimSpace(item.AspectRatio), strings.TrimSpace(meta.Quality)

	facts := []struct {
		label func(locales.Messages) string
		val   string
		auto  bool
	}{
		{func(lm locales.Messages) string { return lm.GalleryDetailModel() }, model, false},
		{func(lm locales.Messages) string { return lm.GalleryFactSize() }, sizeStr, false},
		{func(lm locales.Messages) string { return lm.GalleryFactRatio() }, ratio, true},
		{func(lm locales.Messages) string { return lm.GalleryFactQuality() }, quality, true},
		{func(lm locales.Messages) string { return lm.GalleryFactDuration() }, durStr, false},
	}

	ui.Column().Key("gallery-facts-sec").Style(s.Width(s.Fill)).Children(func() {
		ui.Text(func() string { return liveMessages(c).GalleryDetailParams() }).Style(
			s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.Margin(0, 0, 8, 0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		ui.Column().Key("gallery-detail-facts").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			for _, entry := range facts {
				f := entry
				if f.val == "" && !f.auto {
					continue
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
					ui.Text(func() string { return f.label(liveMessages(c)) }).Style(
						s.Width(56), s.NoShrink(true), s.FontSize(theme.FontSmall), s.SingleLine(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
					ui.Text(func() string {
						if f.val != "" {
							return f.val
						}
						return liveMessages(c).GalleryFactAuto()
					}).Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontSmall), s.SingleLine(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
				})
			}
		})
	})
}

func (st *galleryState) buildGalleryEditBar(item pluginapi.MediaGalleryItem) {
	c := ui.Current()
	r := theme.Reader()
	placeholderFn := func() string {
		_ = st.markedRevSig.Get()
		lm := liveMessages(c)
		if st.markedMediaRef != "" {
			return lm.GalleryEditMarkedPlaceholder()
		}
		return lm.GalleryEditPlaceholder()
	}

	ui.Row().Key("gallery-editbar").Style(
		s.Width(s.Fill), s.MaxWidth(600), s.Padding(6, 6, 6, 8), s.Gap(6),
		s.Align(s.Center), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		action.IconButton(action.IconSpec{
			Key:        "gallery-annotate",
			Icon:       icons.PenLine,
			Size:       theme.HeightMD,
			IconSize:   16,
			Tone:       action.IconToneMuted,
			ShrinkZero: true,
			Label:      func() string { return liveMessages(c).GalleryAnnotate() },
			Tooltip:    func() string { return liveMessages(c).GalleryAnnotate() },
			OnClick:    func() { st.triggerAnnotate(item) },
		})

		ui.Show(func() bool {
			_ = st.markedRevSig.Get()
			return st.markedMediaRef != ""
		}, func() {
			ui.Box().Key("gallery-marked-wrap").Style(s.Width(32), s.Height(32), s.NoShrink(true)).Children(func() {
				ui.Box().Key("gallery-marked-img").Style(
					s.Width(32), s.Height(32), s.BorderWidth(1), s.Overflow(s.Clip),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line), s.Background(cur.Elevated))
					}),
				).Children(func() {
					ui.DynamicOn(func() *ui.Bitmap {
						_ = st.markedRevSig.Get()
						return st.thumbBitmap(st.markedMediaRef, lineageThumbPx)
					}, func(bmp *ui.Bitmap) {
						if bmp != nil {
							ui.Image(bmp).Fit(ui.Cover).Style(
								s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
							)
							return
						}
						ui.Box().Style(
							s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
							s.Align(s.Center), s.Justify(s.Center),
						).Children(func() {
							ui.Icon(icons.Images).Style(
								s.Width(14), s.Height(14),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
							)
						})
					})
				})
				unmarkTip := func() string { return liveMessages(c).GalleryUnmark() }
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:          "gallery-unmark",
					Label:        unmarkTip,
					Tooltip:      unmarkTip,
					Tone:         primitive.TonePrimary,
					CustomRadius: 8,
					Width:        16,
					Height:       16,
					Align:        s.Center,
					Justify:      s.Center,
					ExtraStyle:   []s.Attr{s.Position(s.Absolute), s.Top(0), s.Right(0), s.X(6), s.Y(-6)},
					OnClick:      st.clearMarkedMedia,
					Children: func(_ primitive.InteractiveState) {
						ui.Icon(icons.Close).Style(
							s.Width(10), s.Height(10),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
						)
					},
				})
			})
		})

		inp := ui.TextInputBase(st.editDraftSig).Placeholder(placeholderFn).
			OnChange(func() {
				next := st.editDraftSig.Peek()
				if next != st.editDraft {
					st.editDraft = next
					st.editDraftVer++
				}
			})
		inp.Key("gallery-edit-words").Ref(&st.editEl).
			Label(placeholderFn).
			FocusBind(st.editFocusedSig, true).
			Style(
				s.Grow(1), s.MinWidth(0), s.Padding(0, 6), s.FontSize(theme.FontBody),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		inp.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods == 0 && k.Key == ui.KeyEscape {
				st.editFocusedSig.Set(false)
				if st.detailBackEl.Valid() {
					st.detailBackEl.Focus()
				}
				return true
			}
			if k.Mods == 0 && k.Key == ui.KeyEnter {
				words := k.Text()
				st.setEditDraft(words)
				if strings.TrimSpace(words) == "" && st.markedMediaRef == "" {
					return true
				}
				st.submitEdit(item, words)
				return true
			}
			return false
		})

		modeFn := func() editActionMode {
			_ = st.runningRevSig.Get()
			_ = st.markedRevSig.Get()
			// 与全局聊天输入框保持一致：有编辑内容或标绘时优先展示发送按钮，空输入且运行中才展示停止按钮。
			if strings.TrimSpace(st.editDraftSig.Get()) != "" || st.markedMediaRef != "" {
				return editModeReady
			}
			if st.isSessionRunning(item.SessionID) {
				return editModeRunning
			}
			return editModeDisabled
		}
		ui.DynamicOn(modeFn, func(mode editActionMode) {
			st.buildGalleryEditActionButton(item, mode)
		})
	})
}

func (st *galleryState) buildGalleryEditActionButton(item pluginapi.MediaGalleryItem, mode editActionMode) {
	c := ui.Current()
	r := theme.Reader()
	switch mode {
	case editModeRunning:
		stopLbl := func() string { return liveMessages(c).CommonStop() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        "gallery-edit-action",
			Label:      stopLbl,
			Tooltip:    stopLbl,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			Width:      28,
			Height:     28,
			ShrinkZero: true,
			Align:      s.Center,
			Justify:    s.Center,
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Background(cur.Elevated),
						s.Hover(s.Background(cur.CardHover)),
						s.TextColor(cur.Ink),
					)
				}),
				theme.HoverOf(r),
			},
			OnClick: func() { st.stopSession(item) },
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup("gallery-edit-stop-ic", icons.Stop, 15.5, s.Color{})
			},
		})
	case editModeReady:
		sendLbl := func() string { return liveMessages(c).GalleryEditSend() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        "gallery-edit-action",
			Label:      sendLbl,
			Tooltip:    sendLbl,
			Tone:       primitive.TonePrimary,
			Radius:     primitive.RadiusBtn,
			Width:      28,
			Height:     28,
			ShrinkZero: true,
			Align:      s.Center,
			Justify:    s.Center,
			OnClick:    func() { st.submitEdit(item, st.editDraft) },
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup("gallery-edit-send-ic", icons.Send, 15, s.Color{})
			},
		})
	default:
		sendLbl := func() string { return liveMessages(c).GalleryEditSend() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        "gallery-edit-action",
			Label:      sendLbl,
			Tooltip:    sendLbl,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			Width:      28,
			Height:     28,
			ShrinkZero: true,
			Align:      s.Center,
			Justify:    s.Center,
			Disabled:   func() bool { return true },
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Background(cur.CardHover.Alpha(0.70))
				}),
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Icon(icons.Send).Style(
					s.Width(15), s.Height(15),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			},
		})
	}
}

func (st *galleryState) triggerAnnotate(item pluginapi.MediaGalleryItem) {
	if st.deps.Annotate == nil || strings.TrimSpace(item.MediaRef) == "" {
		return
	}
	st.deps.Annotate(item.MediaRef, func(derivedMediaRef string) {
		if st.disposed {
			return
		}
		ref := strings.TrimSpace(derivedMediaRef)
		if ref == "" {
			return
		}
		st.setMarkedMedia(ref, "")
		params := map[string]string{"mediaRef": ref}
		if sid := strings.TrimSpace(item.SessionID); sid != "" {
			params["sessionId"] = sid
		}
		st.runGalleryAction(item.ID, actionGalleryRecordAnnotation, params, func(resp pluginapi.MediaGalleryActionResponse) {
			if st.markedMediaRef == ref && resp.SelectItemID != "" {
				st.setMarkedMedia(ref, resp.SelectItemID)
			}
			if st.openItemID != "" {
				st.loadDetail(st.openItemID)
			}
		})
	})
}

func (st *galleryState) submitEdit(item pluginapi.MediaGalleryItem, rawWords string) bool {
	if st.editSubmitting || st.view.Call == nil {
		return false
	}
	text := strings.TrimSpace(rawWords)
	if text == "" && st.markedMediaRef == "" {
		return false
	}
	targetID := item.ID
	params := map[string]string{"mode": "edit"}
	if text != "" {
		params["draftText"] = text
		params["instruction"] = text
	}
	if sid := strings.TrimSpace(item.SessionID); sid != "" {
		params["sessionId"] = sid
	}
	if st.markedItemID != "" {
		targetID = st.markedItemID
	} else if st.markedMediaRef != "" {
		params["extraMediaRef"] = st.markedMediaRef
	}
	sourceID := item.ID
	markedID := st.markedItemID
	sendAt := st.now()
	submitDraftVer := st.editDraftVer
	submitMarkedVer := st.markedVer

	st.editSubmitting = true
	st.runGalleryAction(targetID, actionGalleryAttach, params, func(resp pluginapi.MediaGalleryActionResponse) {
		if resp.OpenSessionID == "" && strings.TrimSpace(item.SessionID) != "" {
			resp.OpenSessionID = strings.TrimSpace(item.SessionID)
		}
		outcome, ok := st.applyHostResult(resp)
		if !ok {
			return
		}
		// 仅在实际直发给来源会话模型时才登记自动切图等待态；仅追加草稿时不进入等待态。
		if outcome == ActionOutcomeDirectSent {
			st.awaitEditFromID = sourceID
			st.awaitEditMarkedID = markedID
			st.awaitEditSince = sendAt
		}
		// 仅清除本次提交冻结版本对应的草稿与涂鸦，防止异步回调误删用户在途新输入。
		if st.editDraftVer == submitDraftVer {
			st.setEditDraft("")
		}
		if st.markedVer == submitMarkedVer {
			st.clearMarkedMedia()
		}
	}, func() {
		st.editSubmitting = false
	})
	return true
}

func (st *galleryState) stopSession(item pluginapi.MediaGalleryItem) {
	sid := strings.TrimSpace(item.SessionID)
	if sid == "" {
		return
	}
	st.runGalleryAction(item.ID, actionGalleryStopSession, map[string]string{"sessionId": sid}, func(resp pluginapi.MediaGalleryActionResponse) {
		_, _ = st.applyHostResult(resp)
	})
}

func (st *galleryState) downloadItem(item pluginapi.MediaGalleryItem) {
	if strings.TrimSpace(item.ID) == "" {
		return
	}
	st.runGalleryAction(item.ID, actionGalleryDownload, nil, func(resp pluginapi.MediaGalleryActionResponse) {
		if _, ok := st.applyHostResult(resp); !ok {
			return
		}
		if st.deps.SaveMedia != nil && strings.TrimSpace(item.MediaRef) != "" {
			if err := st.deps.SaveMedia(item.MediaRef); err != nil {
				st.setError(err.Error())
			}
		}
	})
}
