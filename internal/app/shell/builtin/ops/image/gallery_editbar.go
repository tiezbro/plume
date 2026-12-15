// gallery_editbar.go 实现画廊详情底部的改图输入条与发往原会话逻辑：
// 对齐旧版 Electron EditBar.tsx 与 gallery/actions.ts：左侧标注按钮、标注副本缩略图及移除钮、
// 单行改图输入（Esc 退焦 / Enter 发送）、右侧 28×28 发送/停止切换钮，以及目标会话草稿保护与改图结果自动切图。
package image

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/atoms/action"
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

func (p *Plugin) buildGalleryEditBar(
	m locales.Messages,
	entry domain.GalleryEntry,
) {
	c := ui.Current()
	r := theme.Reader()
	placeholderFn := func() string {
		_ = p.markedRev.Get()
		lm := liveMessages(c, m)
		if len(p.markedPNG) > 0 {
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
			Label:      func() string { return liveMessages(c, m).GalleryAnnotate() },
			Tooltip:    func() string { return liveMessages(c, m).GalleryAnnotate() },
			OnClick:    func() { p.openGalleryAnnotate(entry) },
		})

		ui.Show(func() bool {
			_ = p.markedRev.Get()
			return len(p.markedPNG) > 0
		}, func() {
			ui.Box().Key("gallery-marked-wrap").Style(s.Width(32), s.Height(32), s.NoShrink(true)).Children(func() {
				ui.Box().Key("gallery-marked-img").Style(
					s.Width(32), s.Height(32), s.BorderWidth(1), s.Overflow(s.Clip),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line), s.Background(cur.Elevated))
					}),
				).Children(func() {
					ui.DynamicOn(func() *ui.Bitmap {
						_ = p.markedRev.Get()
						return p.markedBmp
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
				unmarkTip := func() string { return liveMessages(c, m).GalleryUnmark() }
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
					ExtraStyle:   []s.Attr{s.Position(s.Absolute), s.Top(-6), s.Right(-6)},
					OnClick:      p.clearMarkedImage,
					Children: func(_ primitive.InteractiveState) {
						ui.Icon(icons.Close).Style(
							s.Width(10), s.Height(10),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
						)
					},
				})
			})
		})

		inp := ui.TextInputBase(p.editDraftSig).Placeholder(placeholderFn).
			OnChange(func() { p.editDraft = p.editDraftSig.Peek() })
		inp.Key("gallery-edit-words").Ref(&p.editEl).
			Label(placeholderFn).
			FocusBind(p.editFocusedSig, true).
			Style(
				s.Grow(1), s.MinWidth(0), s.Padding(0, 6), s.FontSize(theme.FontBody),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		inp.OnTextKey(func(k ui.TextKey) bool {
			if k.Mods == 0 && k.Key == ui.KeyEscape {
				p.editFocusedSig.Set(false)
				if p.detailBackEl.Valid() {
					p.detailBackEl.Focus()
				}
				return true
			}
			if k.Mods == 0 && k.Key == ui.KeyEnter {
				words := k.Text()
				p.setEditDraft(words)
				if strings.TrimSpace(words) == "" && len(p.markedPNG) == 0 {
					return true
				}
				if p.submitGalleryEdit(peekMessages(c, m), entry, words) {
					k.SetText("")
					p.setEditDraft("")
				}
				return true
			}
			return false
		})

		modeFn := func() editActionMode {
			_ = p.runningRev.Get()
			_ = p.markedRev.Get()
			// 与全局聊天输入框保持一致：有编辑内容或标绘时优先展示发送按钮，空输入且运行中才展示停止按钮。
			if strings.TrimSpace(p.editDraftSig.Get()) != "" || len(p.markedPNG) > 0 {
				return editModeReady
			}
			if p.isSessionRunning(entry.Record.SessionID) {
				return editModeRunning
			}
			return editModeDisabled
		}
		ui.DynamicOn(modeFn, func(mode editActionMode) {
			switch mode {
			case editModeRunning:
				stopLbl := func() string { return liveMessages(c, m).CommonStop() }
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
					OnClick: func() {
						if p.shellHost.StopSession != nil && strings.TrimSpace(entry.Record.SessionID) != "" {
							p.shellHost.StopSession(entry.Record.SessionID)
						}
					},
					Children: func(_ primitive.InteractiveState) {
						action.AnimatedIconGroup("gallery-edit-stop-ic", icons.Stop, 15.5, s.Color{})
					},
				})
			case editModeReady:
				sendLbl := func() string { return liveMessages(c, m).GalleryEditSend() }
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
					OnClick: func() {
						p.submitGalleryEdit(peekMessages(c, m), entry, p.editDraft)
					},
					Children: func(_ primitive.InteractiveState) {
						action.AnimatedIconGroup("gallery-edit-send-ic", icons.Send, 15, s.Color{})
					},
				})
			default:
				sendLbl := func() string { return liveMessages(c, m).GalleryEditSend() }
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
		})
	})
}

// submitGalleryEdit 将改图指令与原图（或标注副本）送回所属对话：
// 失败时保留草稿；目标会话无草稿且视图就绪、有文字指令时直接发出并登记 awaitEdit；
// 目标会话已有草稿或仅有标注副本时仅追加到输入框不覆盖用户草稿也不误发。
func (p *Plugin) submitGalleryEdit(m locales.Messages, entry domain.GalleryEntry, rawWords string) bool {
	if p.app == nil {
		return false
	}
	text := strings.TrimSpace(rawWords)
	if text == "" && len(p.markedPNG) == 0 {
		return false
	}

	attachMedia, attachFull, mimeType, ok := p.prepareGalleryEditAttachment(m, entry)
	if !ok {
		return false
	}

	sid := strings.TrimSpace(entry.Record.SessionID)
	if !p.galleryTargetSessionExists(sid) {
		p.app.PushToast(ui.Toast{Title: m.GalleryConversationGone(), Type: "error"})
		return false
	}

	var targetView *state.SessionView
	if p.app.Views != nil {
		targetView = p.app.Views[sid]
	}

	if text != "" && !p.sessionHasNonEmptyDraft(sid) && targetView != nil && !targetView.Loading && p.shellHost.SendMessageToViewWithDelivery != nil {
		p.awaitEditFrom = entry.Record.MediaPath
		p.awaitEditSince = time.Now()
		p.setEditDraft("")
		p.clearMarkedImage()
		p.app.MainWindow().ActivePluginRailPage = ""
		if p.shellHost.OpenSession != nil {
			p.shellHost.OpenSession(sid)
		}
		att := state.PendingAttachment{
			IsImage:    true,
			Name:       filepath.Base(attachMedia),
			MediaPath:  attachMedia,
			MediaType:  mimeType,
			SourcePath: attachFull,
		}
		p.shellHost.SendMessageToViewWithDelivery(targetView, false, text, []state.PendingAttachment{att}, nil, commands.DeliveryDefault, false)
		p.requestRepaint()
		return true
	}

	p.setEditDraft("")
	p.clearMarkedImage()
	p.app.MainWindow().ActivePluginRailPage = ""
	if p.shellHost.OpenSession != nil {
		p.shellHost.OpenSession(sid)
	}
	if p.shellHost.ApplyComposerDraft != nil {
		p.shellHost.ApplyComposerDraft(sid, text, true, []string{attachFull})
	} else {
		if p.shellHost.AttachFilePaths != nil {
			p.shellHost.AttachFilePaths([]string{attachFull})
		}
		if text != "" {
			next := text
			if strings.TrimSpace(p.app.Composer.Input) != "" {
				next = strings.TrimRight(p.app.Composer.Input, "\n") + "\n" + text
			}
			p.app.Composer.Input = next
			p.app.Composer.PendingDraft = next
			p.app.Composer.PendingDraftSet = true
			p.app.Composer.PendingFocusEnd = true
			p.app.Composer.PendingFocus = true
		}
	}
	p.requestRepaint()
	return true
}

func (p *Plugin) prepareGalleryEditAttachment(m locales.Messages, entry domain.GalleryEntry) (media, full, mimeType string, ok bool) {
	if len(p.markedPNG) > 0 {
		savedName, w, h, resolvedMIME, err := domain.SaveContentAddressed(p.resolveDataDir(nil), p.markedPNG, "image/png")
		if err != nil {
			p.app.PushToast(ui.Toast{Title: m.GalleryUnreadable(), Type: "error"})
			return "", "", "", false
		}
		if st := p.Store(); st != nil {
			_ = st.EnsureGiven(domain.Record{
				Kind:            domain.RecordKindGiven,
				SessionID:       entry.Record.SessionID,
				ParentSessionID: entry.Record.ParentSessionID,
				SessionTitle:    p.liveSessionTitle(entry.Record),
				ProjectName:     p.liveProjectName(entry.Record),
				MediaPath:       savedName,
				MediaType:       resolvedMIME,
				Width:           w,
				Height:          h,
				FromMedia:       entry.Record.MediaPath,
				CreatedAt:       time.Now(),
			})
		}
		return savedName, p.galleryFullMediaPath(savedName), resolvedMIME, true
	}

	media = entry.Record.MediaPath
	full = p.galleryFullMediaPath(media)
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		p.app.PushToast(ui.Toast{Title: m.GalleryUnreadable(), Type: "error"})
		return "", "", "", false
	}
	return media, full, galleryMediaMIME(media, entry.Record.MediaType), true
}

func (p *Plugin) sessionHasNonEmptyDraft(sid string) bool {
	return p.app != nil && sid != "" && (p.app.SnapshotSessionDraft(sid).HasContent() || p.app.HasSessionDraft(sid))
}
