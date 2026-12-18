// chat_user_bubble.go 渲染面向指定 ChatPane 的用户消息气泡及其原位行内编辑器。
package transcript

import (
	"fmt"
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chatmd "plume/internal/app/chat/markdown"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildStaticMarkdown 使用应用当前的 Markdown 主题渲染一段只读静态 Markdown 正文（供子会话任务简报与报告卡复用）。
func BuildStaticMarkdown(a *state.App, key, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	opts := &markdown.Options{HardBreaks: true}
	if a != nil {
		if theme.IsBound() {
			pal := theme.Reader()
			opts.Theme = func() *markdown.Theme { return chatmd.ReplyMarkdownTheme(a, pal.Get()) }
		} else if a.Composer.MdTheme != nil {
			mdTheme := a.Composer.MdTheme
			opts.Theme = func() *markdown.Theme { return mdTheme }
		}
	}
	markdown.View(text, opts).Key(key)
}

// isChildFirstUserMsg 判断 m 是否为子会话自定义任务简报钩子应当接管的主 Agent 派发消息（首条或 origin=="parent"）。
func isChildFirstUserMsg(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage) bool {
	if cp == nil || cp.Child.RenderFirstUserMsg == nil || m == nil || view == nil || !m.Mine {
		return false
	}
	if m.Origin == "parent" {
		return true
	}
	for _, other := range view.Messages {
		if other != nil && other.Mine {
			return other.Id == m.Id
		}
	}
	return false
}

// isLastAssistantMsg 判断 msgID 是否为当前会话视图中最后一条非用户消息。
func isLastAssistantMsg(view *state.SessionView, msgID int) bool {
	if view == nil {
		return false
	}
	for i := len(view.Messages) - 1; i >= 0; i-- {
		if m := view.Messages[i]; m != nil && !m.Mine {
			return m.Id == msgID
		}
	}
	return false
}

func isChildSuppressedReply(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage) bool {
	if cp == nil || cp.Child.FilterReplyText == nil || m == nil {
		return false
	}
	return strings.TrimSpace(cp.Child.FilterReplyText(m.Id, isLastAssistantMsg(view, m.Id), m.Text)) == ""
}

// buildUserBubbleFor 为目标 ChatPane 渲染用户消息气泡：
// 上方 80×80 正方形缩略图、SpokenText 行内附件芯片或 Markdown 气泡、超过 14 行自动折叠与原地行内编辑器。
func (a *view) buildUserBubbleFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	m *state.ChatMessage,
	readLastUser, readRunning func() bool,
	freshMount bool,
	arriveTracker *anim.UserBubbleArriveTracker,
	turnTracker *turnAnchorTracker,
	readColW func() float32,
	chipCopyMap map[ui.Element]map[int]string,
	chipMediaMap map[ui.Element]map[int]llm.Content,
) {
	c, pal := ui.Current(), theme.Reader()
	readMsgs := localeMsgsReader(c)
	readRed := a.reducedReader(pal)
	cwd, reduced := a.paneCWD(cp, view), ui.Untrack(readRed)

	row := ui.Column().Key(paneScopedKey(cp, fmt.Sprintf("msg-%d", m.Id))).Style(s.Width(s.Fill), s.Align(s.End))

	if !m.InlineEditing {
		vp := a.app.TranscriptViewportFor(cp, view)
		if !applyTurnAnchorBubbleArrive(turnTracker, vp, row, m.Id, m.SentAt, freshMount, reduced) {
			anim.ApplyUserBubbleArrive(arriveTracker, row, m.Id, m.SentAt, freshMount, reduced)
		}
	}

	type bubbleKey struct {
		editing    bool
		persistErr bool
		locale     string
		fromPlugin string
	}
	row.Children(func() {
		ui.DynamicOn(func() bubbleKey {
			a.watchDomains(kit.DomainChat)
			key := bubbleKey{editing: m.InlineEditing, persistErr: m.PersistError != "", fromPlugin: m.FromPlugin}
			if !key.editing && (len(m.Images) > 0 || len(m.FileRefs) > 0) {
				key.locale = c.Locale()
			}
			return key
		}, func(key bubbleKey) {
			if key.editing {
				a.buildInlineMessageEditorFor(view, cp, m, pal, readMsgs)
				return
			}
			messages := ui.Untrack(readMsgs)
			bubble := kit.ResolveSentBubble(m.Text, m.DisplayText, m.Images, m.FileRefs, messages)
			lbImages := make([]state.LightboxImage, 0, len(m.Images))
			for _, image := range m.Images {
				name := image.Name
				if name == "" {
					name = messages.ChatImageAttachmentFallback()
				}
				lbImages = append(lbImages, state.LightboxImage{Title: name, Path: image.Path, FromBubble: true})
			}
			// 将悬停命中收敛在紧贴气泡与操作条的内层列上，避免左侧空白区触发时间戳闪现，同时保持气泡移向操作条不断开。
			contentHovered := ui.NewSignal(false)
			content := ui.Column().Key(paneScopedKey(cp, fmt.Sprintf("msg-hit-%d", m.Id))).Style(
				s.Align(s.End), s.MaxWidth(s.Percent(100)),
			).OnHover(contentHovered.Set)
			content.Children(func() {
				if m.FromPlugin == "plume.side-chat" {
					ui.Text(func() string { return readMsgs().ChatFromSideChat() }).Style(s.FontSize(11), s.TextColor(palFaint(pal)))
				} else if m.FromPlugin != "" {
					ui.Text(func() string { return readMsgs().StewardRelaySource(m.FromPlugin) }).Style(s.FontSize(11), s.TextColor(palFaint(pal)))
				}
				a.buildUserBubbleImagesFor(cp, m, bubble.Files, lbImages, readMsgs, pal)
				a.buildUserBubbleBodyFor(view, cp, m, bubble, lbImages, cwd, readColW, readMsgs, readRed, pal, chipCopyMap, chipMediaMap)
				if key.persistErr {
					ui.Row().Style(s.Padding(4, 4, 0, 0), s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Text(func() string { return readMsgs().ChatSteerPersistPendingNote() }).Style(
							s.FontSize(theme.FontCaption),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })),
						)
					})
				}
				ui.Box().Style(s.Padding(4, 4, 0, 0)).Children(func() {
					a.buildUserMessageActionsFor(view, cp, m, content, contentHovered.Get, readLastUser, readRunning)
				})
			})
		})
	})
}

func (a *view) buildUserBubbleImagesFor(
	cp *pane.ChatPane,
	m *state.ChatMessage,
	sentFiles []kit.SentAttachment,
	lbImages []state.LightboxImage,
	readMsgs func() locales.Messages,
	pal ui.Reader[theme.Palette],
) {
	if len(m.Images) == 0 {
		return
	}
	c := ui.Current()
	ui.Row().Style(s.Wrap(true), s.GapX(8), s.GapY(12), s.Justify(s.End), s.Padding(0, 0, 8, 0), s.MaxWidth(s.Percent(85))).Children(func() {
		for idx, item := range m.Images {
			img, imgIdx := item, idx
			var sentImg kit.SentAttachment
			if idx < len(sentFiles) {
				sentImg = sentFiles[idx]
			}
			var tileEl ui.Element
			previewImg := func() {
				copied := append([]state.LightboxImage(nil), lbImages...)
				if imgIdx >= 0 && imgIdx < len(copied) && tileEl.Valid() {
					copied[imgIdx].OriginRect = tileEl.Bounds()
					copied[imgIdx].OriginRadius = pal.Peek().RBtn
				}
				a.app.OpenImageLightboxFor(paneID(cp), copied, imgIdx)
			}
			hovered := ui.NewSignal(false)
			tile := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     paneScopedKey(cp, fmt.Sprintf("uimg-%d-%d", m.Id, idx)),
				Label:   func() string { return readMsgs().ChatViewImageLabel(lbImages[imgIdx].Title) },
				Tooltip: func() string { return lbImages[imgIdx].Title },
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusBtn,
				Width:   80,
				Height:  80,
				Justify: s.Center,
				Ref:     &tileEl,
				OnHover: hovered.Set,
				ExtraStyle: []s.Attr{
					s.BorderWidth(1), s.Overflow(s.Clip),
					s.Opacity(func() float32 {
						if anim.LightboxOwnsSource(c, img.Path) {
							return 0
						}
						if hovered.Get() {
							return 0.92
						}
						return 1
					}),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						if hovered.Get() {
							return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineFloat))
						}
						return s.Of(s.Background(cur.Card), s.BorderColor(cur.Line))
					}),
				},
				OnClick: previewImg,
				Children: func(_ primitive.InteractiveState) {
					bmpMemo := ui.NewMemo(func() *ui.Bitmap {
						if a.host.MediaThumbBitmapState == nil {
							return nil
						}
						if bmp, _ := a.host.MediaThumbBitmapState(img.Path, state.MediaThumbCardMax); bmp != nil {
							return bmp
						}
						_ = a.app.Composer.MediaBitmaps.EnsureVersion().Get()
						bmp, _ := a.host.MediaThumbBitmapState(img.Path, state.MediaThumbCardMax)
						return bmp
					})
					ui.DynamicOn(bmpMemo.Get, func(bmp *ui.Bitmap) {
						if bmp != nil {
							ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
						} else {
							ui.Icon(icons.Image).Style(s.Width(18), s.Height(18), s.TextColor(palFaint(pal)))
						}
					})
				},
			})
			tile.ContextMenu(func(menu *ui.Menu) {
				composer.BuildSentAttachmentContextMenu(a.app, a.host.Composer, sentImg, previewImg, menu)
			})
		}
	})
}

func (a *view) buildUserBubbleBodyFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	m *state.ChatMessage,
	bubble kit.SentBubble,
	lbImages []state.LightboxImage,
	cwd string,
	readColW func() float32,
	readMsgs func() locales.Messages,
	readRed func() bool,
	pal ui.Reader[theme.Palette],
	chipCopyMap map[ui.Element]map[int]string,
	chipMediaMap map[ui.Element]map[int]llm.Content,
) {
	spoken := bubble.Spoken
	if strings.TrimSpace(spoken) == "" {
		return
	}
	c, curP := ui.Current(), pal.Peek()
	bodySize := a.app.Prefs.FontSizeValue()
	lineH := bodySize * (24.0 / 14.0)
	foldH := float32(bubbleFoldTo) * lineH
	calcMaxW := func() float32 {
		colW := readColW()
		if colW < 520 {
			return colW * 0.85
		}
		return colW * 0.75
	}
	initMaxW := ui.Untrack(calcMaxW)
	innerTextW := max(float32(140), initMaxW-32)
	explicitLines := strings.Count(spoken, "\n") + 1
	estLines := float32(explicitLines)
	if explicitLines > bubbleFoldAt || len(spoken) >= 240 {
		if m.BubbleMeasureText != spoken || math.Abs(float64(m.BubbleMeasureWidth-innerTextW)) > 0.5 || m.BubbleMeasureSize != bodySize {
			m.BubbleMeasuredH = c.ShapeText(spoken, s.FontSize(bodySize), innerTextW).Height
			m.BubbleMeasureText, m.BubbleMeasureWidth, m.BubbleMeasureSize = spoken, innerTextW, bodySize
		}
		estLines = max(estLines, m.BubbleMeasuredH/max(float32(12), bodySize*1.25))
	}
	foldable := estLines > bubbleFoldAt
	expandedSig := ui.NewSignal(m.BubbleExpanded)
	foldedFn := func() bool { return foldable && !expandedSig.Get() }

	ui.Column().Style(
		s.MaxWidth(func() s.Length { return s.Px(calcMaxW()) }), s.Padding(10, 16),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBubble), s.Background(cur.BubbleUserBg)) }),
	).Children(func() {
		bodyBox := ui.Box().Key(paneScopedKey(cp, fmt.Sprintf("ubody-%d", m.Id))).Style(s.Dynamic(func() s.Attr {
			if foldedFn() {
				return s.Of(s.MaxHeight(foldH), s.Overflow(s.Clip))
			}
			return s.Attr{}
		}))
		bodyBox.Children(func() {
			if bubble.HasChips {
				sid, msgs := paneSessionID(cp, view), ui.Untrack(readMsgs)
				chipSegs := make([]display.InlineChipSegment, 0, len(bubble.Segments))
				chipImages := make([]*llm.Content, 0, len(bubble.Segments))
				for segIdx, seg := range bubble.Segments {
					if seg.File == nil {
						chipSegs = append(chipSegs, display.InlineChipSegment{Text: seg.Text})
						continue
					}
					file := *seg.File
					ic, icCol := kit.AttachmentIconAndColor(file.Name, file.Kind, curP)
					tip := ""
					if file.Bodiless {
						tip = msgs.ChatAttachmentFilenameOnly()
					}
					var previewFn func()
					var imgCopy *llm.Content
					if file.IsImage && file.ImageIndex >= 0 && file.ImageIndex < len(lbImages) {
						targetIdx := file.ImageIndex
						previewFn = func() { a.app.OpenImageLightboxFor(paneID(cp), lbImages, targetIdx) }
					}
					if file.IsImage && file.ImageIndex >= 0 && file.ImageIndex < len(m.Images) {
						copiedImg := m.Images[file.ImageIndex]
						if strings.TrimSpace(copiedImg.Label) == "" {
							copiedImg.Label = file.Label
						}
						imgCopy = &copiedImg
					}
					chipImages = append(chipImages, imgCopy)
					chipSegs = append(chipSegs, display.InlineChipSegment{
						Chip: &display.InlineChipItem{
							Key: paneScopedKey(cp, fmt.Sprintf("ubchip-%d-%d", m.Id, segIdx)), Label: file.Label,
							Tooltip: tip, Icon: ic, IconColor: icCol, Muted: file.Bodiless,
							OnClick: func() { composer.OpenSentAttachmentTargetFor(a.app, a.host.Composer, sid, file, previewFn) },
							ContextMenu: func(menu *ui.Menu) {
								composer.BuildSentAttachmentContextMenu(a.app, a.host.Composer, file, previewFn, menu)
							},
						},
					})
				}
				paraEl, copyMap := display.InlineChipParagraph(display.InlineChipParagraphSpec{
					Key: paneScopedKey(cp, fmt.Sprintf("ubchips-%d", m.Id)), FontSize: bodySize, LineHeight: 24.0 / 14.0,
					MaxChipW: min(float32(240), max(float32(96), innerTextW-8)), TextColor: curP.Ink, ReduceMotion: ui.Untrack(readRed), Segments: chipSegs,
				})
				if len(copyMap) > 0 && chipCopyMap != nil {
					chipCopyMap[paraEl] = copyMap
					ui.OnCleanup(func() { delete(chipCopyMap, paraEl) })
				}
				if len(copyMap) > 0 && chipMediaMap != nil {
					if mediaByOffset := mapChipOffsetsToImages(copyMap, chipImages); len(mediaByOffset) > 0 {
						chipMediaMap[paraEl] = mediaByOffset
						ui.OnCleanup(func() { delete(chipMediaMap, paraEl) })
					}
				}
			} else {
				bubbleMD := chatmd.OptionsForPane(a.app, a.host.Markdown, cp, curP, cwd, m.Id, chatmd.KindBubble)
				markdown.View(spoken, bubbleMD).Key(paneScopedKey(cp, fmt.Sprintf("ubmd-%d", m.Id)))
			}
			ui.Show(foldedFn, func() {
				fadeBox := ui.Box().Key(paneScopedKey(cp, fmt.Sprintf("ubfade-%d", m.Id))).Style(
					s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(foldH*0.30), s.ZIndex(10),
				).IgnoreInput(true)
				fadeBox.Draw(func(painter *ui.Painter, r ui.Rect) {
					cur := pal.Peek()
					painter.FillGradient(r, anim.PlumeEdgeFadeGradient(cur.BubbleUserBg.Over(cur.Shell), 0), 0)
				})
				theme.RepaintOn(fadeBox, pal)
			})
		})

		if foldable {
			toggleLabel := func() string {
				if expandedSig.Get() {
					return readMsgs().ChatCollapse()
				}
				return readMsgs().ChatExpandFull()
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        paneScopedKey(cp, fmt.Sprintf("ubfold-%d", m.Id)),
				Label:      toggleLabel,
				Tone:       primitive.ToneGhost,
				Radius:     primitive.RadiusSM,
				Height:     22,
				Padding:    s.Padding(0, 6),
				Justify:    s.Center,
				ExtraStyle: []s.Attr{s.AlignSelf(s.Start), s.Margin(6, 0, 0, -6)},
				OnClick: func() {
					shrinking := float32(0)
					if m.BubbleExpanded {
						shrinking = bodyBox.Bounds().H
					}
					a.app.HoldTranscriptFor(cp, view, c.Now(), shrinking)
					m.BubbleExpanded = !m.BubbleExpanded
					expandedSig.Set(m.BubbleExpanded)
				},
				Children: func(st primitive.InteractiveState) {
					ui.Text(toggleLabel).Style(s.FontSize(12), s.FontWeight(theme.WeightMedium), s.TextColor(func() s.Color {
						cur := pal.Get()
						if st.Hovered() {
							return cur.Ink
						}
						return cur.InkMuted
					}))
				},
			})
		}
	})
}

// buildInlineMessageEditorFor 在用户气泡原地展开编辑框，提交时按显式窗格调用 SubmitInlineEdit。
func (a *view) buildInlineMessageEditorFor(view *state.SessionView, cp *pane.ChatPane, m *state.ChatMessage, pal ui.Reader[theme.Palette], readMsgs func() locales.Messages) {
	sid := paneSessionID(cp, view)
	draftSig := ui.NewSignal(m.InlineEditDraft)
	ui.Watch(draftSig.Get, func(val, _ string) { m.InlineEditDraft = val })

	submitEdit := func() {
		m.InlineEditDraft = draftSig.Peek()
		a.app.WindowForPane(cp).SetConfirmTarget(paneID(cp), sid)
		if a.host.SubmitInlineEdit != nil {
			a.host.SubmitInlineEdit(cp, m)
		}
		a.app.Signals.Notify(kit.DomainChat)
	}
	cancelEdit := func() {
		if a.host.CancelInlineEdit != nil {
			a.host.CancelInlineEdit(m)
		}
		a.app.Signals.Notify(kit.DomainChat)
	}

	box := ui.Column().Key(paneScopedKey(cp, fmt.Sprintf("msgedit-%d", m.Id))).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Padding(12, 16), s.Gap(8),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBubble), s.BorderColor(cur.LineFloat), s.Background(cur.Card))
		}),
	).OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			cancelEdit()
			return true
		}
		return false
	})
	box.Children(func() {
		in := ui.TextAreaBase(draftSig).Lines(1, 12)
		in.Key(paneScopedKey(cp, fmt.Sprintf("msgedit-in-%d", m.Id))).Label(func() string { return readMsgs().ChatEditMessageLabel() }).Style(
			s.FontSize(a.app.Prefs.FontSizeValue()), s.LineHeight(1.6), s.TextColor(palInk(pal)), s.CaretColor(palInk(pal)),
		).AutoFocus().ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		m.InlineEditHandle = in.Element
		if m.InlineEditFocus {
			m.InlineEditFocus = false
			in.Focus()
		}
		in.OnKey(func(ev ui.KeyEvent) bool {
			if ev.Key == ui.KeyEscape && ev.Mods == 0 {
				cancelEdit()
				return true
			}
			if ev.Key == ui.KeyEnter && ev.Mods == 0 {
				submitEdit()
				return true
			}
			return false
		})

		canSubmitMemo := ui.NewMemo(func() bool {
			return strings.TrimSpace(draftSig.Get()) != "" || len(m.Images) > 0 || len(m.FileRefs) > 0
		})
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(6), s.Align(s.Center)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:        paneScopedKey(cp, fmt.Sprintf("msgedit-cancel-%d", m.Id)),
				Label:      locales.CommonCancel,
				Tooltip:    locales.ChatCancelShortcut,
				Icon:       icons.Close,
				IconSize:   13,
				Tone:       action.ToneGhost,
				Size:       action.SizeMD,
				FontWeight: theme.WeightMedium,
				OnClick:    cancelEdit,
			})
			ui.DynamicOn(canSubmitMemo.Get, func(canSubmit bool) {
				action.Button(action.ButtonSpec{
					Key:        paneScopedKey(cp, fmt.Sprintf("msgedit-ok-%d", m.Id)),
					Label:      locales.CommonSend,
					Tooltip:    locales.ChatSendShortcut,
					Icon:       icons.Check,
					IconSize:   13,
					Tone:       action.TonePrimary,
					Size:       action.SizeMD,
					FontWeight: theme.WeightMedium,
					Disabled:   func() bool { return !canSubmit },
					OnClick:    submitEdit,
				})
			})
		})
	})
}

type transcriptChipRegistry struct {
	text  map[ui.Element]map[int]string
	media map[ui.Element]map[int]llm.Content
}

func newTranscriptChipRegistry() *transcriptChipRegistry {
	return &transcriptChipRegistry{
		text:  map[ui.Element]map[int]string{},
		media: map[ui.Element]map[int]llm.Content{},
	}
}

func mapChipOffsetsToImages(copyMap map[int]string, chipImages []*llm.Content) map[int]llm.Content {
	offsets := make([]int, 0, len(copyMap))
	for off := range copyMap {
		offsets = append(offsets, off)
	}
	slices.Sort(offsets)
	var out map[int]llm.Content
	for idx, off := range offsets {
		if idx >= len(chipImages) || chipImages[idx] == nil {
			continue
		}
		if out == nil {
			out = make(map[int]llm.Content, len(offsets))
		}
		out[off] = *chipImages[idx]
	}
	return out
}

func (a *view) copyDataForTranscriptSelection(
	parts []ui.SelectedText,
	chips *transcriptChipRegistry,
	msgs locales.Messages,
) transfer.Data {
	if chips == nil {
		return display.CopyDataForSelection(parts, nil)
	}
	if len(chips.media) > 0 && a.host.Composer != nil && a.host.Composer.BuildMessageClipboardData != nil {
		var selectedImgs []llm.Content
		for _, part := range parts {
			byOff := chips.media[part.Element]
			if len(byOff) == 0 {
				continue
			}
			var matched []int
			for off := range byOff {
				if off >= part.Start && off < part.End {
					matched = append(matched, off)
				}
			}
			slices.Sort(matched)
			for _, off := range matched {
				selectedImgs = append(selectedImgs, byOff[off])
			}
		}
		if len(selectedImgs) > 0 {
			selectedText := display.FormatSelectedTexts(parts, chips.text)
			if data, ok := a.host.Composer.BuildMessageClipboardData(selectedText, selectedImgs, nil, "", msgs); ok {
				return data
			}
		}
	}
	return display.CopyDataForSelection(parts, chips.text)
}
