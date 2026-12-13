// delivery_popover.go 实现文件交付卡的 700ms 悬停 Diff 预览弹层、右键菜单与紧凑 Diff 构建。
package cards

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	uiaction "plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	deliveryHoverOpenDelay = 700 * time.Millisecond
	deliveryHoverHideDelay = 160 * time.Millisecond
)

type deliveryHoverCtrl struct {
	c              *ui.Context
	entry          *statewf.DeliveryEntry
	previewPathSig *ui.Signal[string]
	ctxMenuSig     *ui.Signal[deliveryCtxMenuState]
	disposed       bool
	popHovered     bool
	openCancel     func()
	hideCancel     func()
}

func newDeliveryHoverCtrl(c *ui.Context, entry *statewf.DeliveryEntry) *deliveryHoverCtrl {
	return &deliveryHoverCtrl{
		c: c, entry: entry,
		previewPathSig: ui.NewSignal(entry.PreviewPath),
		ctxMenuSig:     ui.NewSignal(deliveryCtxMenuState{}),
	}
}

func cancelFn(fn *func()) {
	if *fn != nil {
		(*fn)()
		*fn = nil
	}
}

func (d *deliveryHoverCtrl) stopTimers() {
	cancelFn(&d.openCancel)
	cancelFn(&d.hideCancel)
}

func (d *deliveryHoverCtrl) dispose() {
	d.disposed = true
	d.popHovered = false
	d.stopTimers()
}

func (d *deliveryHoverCtrl) clear() {
	d.stopTimers()
	d.popHovered = false
	if d.entry != nil {
		d.entry.HoverPath, d.entry.PreviewPath, d.entry.PreviewFocus = "", "", false
		d.entry.HoverSince, d.entry.LeaveSince = time.Time{}, time.Time{}
	}
	d.previewPathSig.Set("")
}

func (d *deliveryHoverCtrl) setRowHover(path string, in bool) {
	if d.disposed || d.entry == nil {
		return
	}
	if in {
		if d.ctxMenuSig.Peek().Open {
			return
		}
		cancelFn(&d.hideCancel)
		d.entry.LeaveSince = time.Time{}
		expectedHover := d.c.Now()
		d.entry.HoverPath, d.entry.HoverSince = path, expectedHover
		if d.previewPathSig.Peek() == path || d.entry.PreviewFocus {
			return
		}
		cancelFn(&d.openCancel)
		d.openCancel = d.c.After(deliveryHoverOpenDelay, func() {
			d.openCancel = nil
			if !d.disposed && d.entry != nil && d.entry.HoverPath == path && d.entry.HoverSince.Equal(expectedHover) && !d.ctxMenuSig.Peek().Open {
				d.entry.PreviewPath = path
				d.previewPathSig.Set(path)
			}
		})
		return
	}
	if d.entry.HoverPath == path {
		d.entry.HoverPath, d.entry.HoverSince = "", time.Time{}
		cancelFn(&d.openCancel)
	}
	d.maybeScheduleHide()
}

func (d *deliveryHoverCtrl) setPopHover(in bool) {
	if d.disposed {
		return
	}
	d.popHovered = in
	if in {
		cancelFn(&d.hideCancel)
		if d.entry != nil {
			d.entry.LeaveSince = time.Time{}
		}
		return
	}
	d.maybeScheduleHide()
}

func (d *deliveryHoverCtrl) setRowFocus(path string, in bool) {
	if d.entry == nil {
		return
	}
	if in {
		if !d.ctxMenuSig.Peek().Open && path != d.entry.DismissedFocusPath {
			d.entry.DismissedFocusPath = ""
			d.stopTimers()
			d.entry.PreviewFocus, d.entry.PreviewPath, d.entry.LeaveSince = true, path, time.Time{}
			d.previewPathSig.Set(path)
		}
		return
	}
	if d.entry.DismissedFocusPath == path {
		d.entry.DismissedFocusPath = ""
	}
	if d.entry.PreviewFocus && d.entry.PreviewPath == path {
		d.entry.PreviewFocus = false
		if d.entry.HoverPath != path {
			d.entry.PreviewPath = ""
			d.previewPathSig.Set("")
		}
	}
}

func (d *deliveryHoverCtrl) dismissEscape(path string) {
	if d.entry != nil {
		if d.entry.PreviewFocus {
			d.entry.DismissedFocusPath = path
		}
		d.entry.PreviewPath, d.entry.PreviewFocus = "", false
	}
	d.stopTimers()
	d.popHovered = false
	d.previewPathSig.Set("")
}

func (d *deliveryHoverCtrl) openContextMenu(f filechanges.ChangedFile, pt ui.Point) {
	d.clear()
	d.ctxMenuSig.Set(deliveryCtxMenuState{
		Open: true, Path: f.Path, DisplayPath: f.DisplayPath, IsDeleted: f.IsDeleted, Point: pt,
	})
}

func (d *deliveryHoverCtrl) closeContextMenu() { d.ctxMenuSig.Set(deliveryCtxMenuState{}) }

func (d *deliveryHoverCtrl) maybeScheduleHide() {
	if d.disposed || d.entry == nil || d.entry.PreviewFocus || d.popHovered || d.hideCancel != nil {
		return
	}
	cur := d.previewPathSig.Peek()
	if cur == "" || d.entry.HoverPath == cur {
		return
	}
	expectedLeave := d.c.Now()
	d.entry.LeaveSince = expectedLeave
	d.hideCancel = d.c.After(deliveryHoverHideDelay, func() {
		d.hideCancel = nil
		if d.disposed || d.entry == nil || d.entry.PreviewFocus || d.popHovered || d.entry.HoverPath == cur || !d.entry.LeaveSince.Equal(expectedLeave) {
			return
		}
		d.entry.PreviewPath, d.entry.LeaveSince = "", time.Time{}
		d.previewPathSig.Set("")
	})
}

func buildDeliveryDiffPopover(
	ctx *deliveryCardCtx,
	f filechanges.ChangedFile,
	diffCacheKey *string,
	m locales.Messages,
) {
	h := ctx.host
	ctrl := ctx.ctrl
	entry := ctx.entry
	detailSize := ctx.detailSize
	captionSize := ctx.captionSize
	_ = m
	anchor := entry.RowHandles[f.Path]
	if anchor == nil || !anchor.Valid() {
		return
	}
	pal := theme.Reader()
	curP := pal.Peek()
	wantKey := f.Path + ":" + entry.Signature
	var (
		ds        *editor.DiffState
		mountedDS *editor.DiffState
		imgDiff   *statewf.ReviewImageDiff
	)
	if f.IsImage {
		if entry.PreviewImages == nil {
			entry.PreviewImages = map[string]*statewf.ReviewImageDiff{}
		}
		imgDiff = entry.PreviewImages[wantKey]
		if imgDiff == nil {
			oldBmp, oldW, oldH := kit.DecodeDiffImageBitmap(f.BeforeBytes)
			newBmp, newW, newH := kit.DecodeDiffImageBitmap(f.AfterBytes)
			imgDiff = &statewf.ReviewImageDiff{
				OldBmp:       oldBmp,
				OldW:         oldW,
				OldH:         oldH,
				OldSizeBytes: int64(len(f.BeforeBytes)),
				NewBmp:       newBmp,
				NewW:         newW,
				NewH:         newH,
				NewSizeBytes: int64(len(f.AfterBytes)),
			}
			entry.PreviewImages[wantKey] = imgDiff
		}
	} else {
		if entry.PreviewDiff == nil || *diffCacheKey != wantKey {
			entry.PreviewDiff, *diffCacheKey = buildCompactDiffState(f), wantKey
		}
		ds = entry.PreviewDiff
		if h.PlumeEditorTheme != nil {
			ds.Theme = h.PlumeEditorTheme(curP, curP.Float)
		}
		ds.Font = editor.Font{Family: ctx.resolvedCodeFont(), Size: max(float32(11), ctx.prefs.CodeFontSizeValue()-1.5)}
		ds.LineHeight = ctx.prefs.CodeLineHeightValue()
		ds.Indicators = ctx.prefs.DiffIndicators()
		ds.Wrap = ctx.prefs.DiffWrapEnabled()

		paneID := ""
		if pp := ctx.windowPopoutPane(); pp != nil {
			paneID = pp.ID
		} else if curWin := ctx.currentWindow(); curWin != nil && curWin.RenderPane != nil {
			paneID = curWin.RenderPane.ID
		}
		mountedDS = kit.AcquireDiffState(fmt.Sprintf("delivery-pop-%s-%s", paneID, entry.TurnKey), ds)
	}

	popW := anchor.Bounds().W
	if popW <= 0 {
		popW = 480
	}

	ui.AttachTo(*anchor, ui.Placement{
		Side: ui.SideTop, Align: s.Start, Offset: 6, EdgeMargin: overlay.PopoverEdgeMargin,
	}, func(panel ui.Element) {
		panel.OnHover(ctrl.setPopHover)
		panel.OverlayShortcut(0, ui.KeyEscape, func() { ctrl.dismissEscape(f.Path) })
		ui.OnCleanup(func() { ctrl.popHovered = false })

		motionWrap := theme.ApplyMotion(
			ui.Column().Key("delivery-pop-motion-"+entry.TurnKey).Style(s.Width(popW), s.MaxHeight(420), s.Overflow(s.Visible)),
			overlay.PopoverMotion(overlay.PlacementTop),
		)
		motionWrap.Children(func() {
			pop := ui.Column().Key("delivery-pop-"+entry.TurnKey).Style(
				s.Width(s.Fill), s.MaxHeight(420), s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Float), s.BorderColor(cur.LineFloat), theme.PopoverShadowAttr(cur.DarkMix))
				}),
			)
			pop.Children(func() {
				ui.Row().Style(
					s.Shrink(0), s.Width(s.Fill), s.Padding(8, 12), s.Gap(12), s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(palLineSoft(pal)),
				).Children(func() {
					buildDeliveryFileName(f.DisplayPath, detailSize)
					buildDeliveryCounts(f.Added, f.Removed, captionSize)
					if h.RequestDeliveryUndo != nil {
						tipFn := func() string {
							if !f.CanUndo && f.UndoReason != "" {
								return f.UndoReason
							}
							return locales.DeliveryUndoFileTip()
						}
						uiaction.IconButton(uiaction.IconSpec{
							Key:      "delivery-pop-undo-" + entry.TurnKey,
							Icon:     icons.Undo2,
							Label:    locales.DeliveryUndoButton,
							Tooltip:  tipFn,
							Size:     22,
							IconSize: 14,
							Radius:   curP.RBtn,
							Disabled: func() bool { return entry.Undoing || !f.CanUndo },
							OnClick: func() {
								ctrl.clear()
								h.RequestDeliveryUndo(entry.SessionID, entry.CWD, entry.TurnKey, f.DisplayPath, f.ChangeIDs)
							},
						})
					}
				})
				layout.NativeScroll("delivery-pop-scroll-"+entry.TurnKey, nil, layout.NativeScrollOptions{
					MaxHeight: 372, GuardNested: true, TopInset: 4, BottomInset: func() float32 { return 4 },
				}, func() {
					if f.IsImage && imgDiff != nil {
						buildDeliveryImagePreview(entry.TurnKey, f, imgDiff)
						return
					}
					diffEl := kit.DiffView(mountedDS).Key("delivery-pop-diff-" + entry.TurnKey).Style(s.Width(s.Fill))
					if h.PlumeEditorTheme != nil {
						firstThemeSync := true
						theme.WatchOn(pal, func(next, _ theme.Palette) {
							if firstThemeSync {
								firstThemeSync = false
								return
							}
							nextTheme := h.PlumeEditorTheme(next, next.Float)
							ds.Theme = nextTheme
							mountedDS.Theme = nextTheme
							mountedDS.Refresh()
							kit.SyncDiffClones(ds)
							diffEl.Repaint()
						})
					}
				})
			})
		})
	})
}

func buildDeliveryContextMenu(h *Host, ctrl *deliveryHoverCtrl, cacheKey string, st deliveryCtxMenuState, m locales.Messages) {
	addItem := func(key string, icon *ui.SVG, label string, action func()) {
		overlay.MenuItem(overlay.MenuItemSpec{
			Key:   key,
			Icon:  icon,
			Title: label,
			Label: label,
			OnClick: func() {
				ctrl.closeContextMenu()
				action()
			},
		})
	}
	overlay.ContextMenu(overlay.ContextMenuSpec{
		Key: "delivery-ctx-" + cacheKey, Point: st.Point, Label: st.DisplayPath, OnClose: ctrl.closeContextMenu,
		Body: func() {
			if h.OpenFilePreview != nil && !st.IsDeleted {
				addItem("dctx-open", icons.ExternalLink, m.MdContextOpenInFiles(), func() {
					h.OpenFilePreview(st.Path)
				})
			}
			if !st.IsDeleted {
				addItem("dctx-reveal", icons.FolderOpen, m.SettingsRevealInFinder(), func() {
					mygo.Shell.ShowItemInFolder(st.Path)
				})
			}
			overlay.MenuSeparator()
			addItem("dctx-copy-rel", icons.Copy, m.MdContextCopyRelPath(), func() {
				ui.Current().WriteClipboard(st.DisplayPath)
			})
			addItem("dctx-copy-abs", icons.Copy, m.MdContextCopyAbsPath(), func() {
				ui.Current().WriteClipboard(st.Path)
			})
		},
	})
}

func buildCompactDiffState(f filechanges.ChangedFile) *editor.DiffState {
	oldText, newText := "", ""
	if f.Before != nil {
		oldText = *f.Before
	}
	if f.After != nil {
		newText = *f.After
	}
	oldBuf, newBuf := editor.NewBuffer(oldText), editor.NewBuffer(newText)
	if lang := editor.LanguageFor(filepath.Base(f.Path)); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	return &editor.DiffState{
		Old: oldBuf, New: newBuf, Layout: editor.DiffUnified,
		Inline: editor.DiffInlineWordAlt, ContextLines: 2, FitContent: true,
	}
}

func buildDeliveryImagePreview(turnKey string, f filechanges.ChangedFile, img *statewf.ReviewImageDiff) {
	c, pal := ui.Current(), theme.Reader()
	ui.DynamicOn(c.Locale, func(loc string) {
		lm := locales.In(loc)
		if img.OldBmp == nil && img.NewBmp == nil {
			sz := max(img.OldSizeBytes, img.NewSizeBytes)
			msg := lm.GitDiffBinary()
			if sz > 0 {
				msg = lm.GitDiffBinarySized(kit.FormatByteSize(sz))
			}
			ui.Box().Key("delivery-pop-img-bin-"+turnKey).Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
				ui.Text(msg).Style(s.FontSize(theme.FontCaption), s.TextColor(palMuted(pal)))
			})
			return
		}
		renderPane := func(key, label string, bmp *ui.Bitmap, w, h int, bytes int64) {
			ui.Column().Key(key).Style(
				s.Grow(1), s.MinWidth(0), s.Gap(6), s.Padding(8), s.BorderWidth(1),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				meta := ""
				if w > 0 && h > 0 {
					meta = fmt.Sprintf("%d×%d", w, h)
				}
				if bytes > 0 {
					if meta != "" {
						meta += " · "
					}
					meta += kit.FormatByteSize(bytes)
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(label).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(pal)))
					if meta != "" {
						ui.Text(meta).Style(s.FontSize(theme.FontLabel), s.TextColor(palMuted(pal)))
					}
				})
				if bmp != nil {
					src := bmp
					ui.Box().Style(s.Width(s.Fill), s.MaxHeight(220), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Children(func() {
						ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.MaxWidth(s.Fill), s.MaxHeight(216))
					})
				} else {
					ui.Text(lm.GitP8ImageEmpty()).Style(s.FontSize(theme.FontCaption), s.TextColor(palMuted(pal)))
				}
			})
		}
		ui.Row().Key("delivery-pop-img-"+turnKey).Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			if !f.IsNew {
				renderPane("delivery-pop-img-old-"+turnKey, lm.GitP8ImageBefore(), img.OldBmp, img.OldW, img.OldH, img.OldSizeBytes)
			}
			if !f.IsDeleted {
				renderPane("delivery-pop-img-new-"+turnKey, lm.GitP8ImageAfter(), img.NewBmp, img.NewW, img.NewH, img.NewSizeBytes)
			}
		})
	})
}

func findChangedFile(files []filechanges.ChangedFile, path string) (filechanges.ChangedFile, bool) {
	for _, f := range files {
		if f.Path == path {
			return f, true
		}
	}
	return filechanges.ChangedFile{}, false
}

// buildDeliveryFileName 按旧版 FileName 渲染「dir/」(InkMuted) +「name」(Ink) 紧密拼接的单行路径。
func buildDeliveryFileName(displayPath string, fontSize float32) {
	pal := theme.Reader()
	dir, name := splitFileDisplay(displayPath)
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
		if dir != "" {
			ui.Text(dir+"/").Style(s.FontSize(fontSize), s.TextColor(palMuted(pal)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			ui.Text(name).Style(s.FontSize(fontSize), s.TextColor(palInk(pal)), s.SingleLine(true), s.Shrink(0))
		} else {
			ui.Text(name).Style(s.FontSize(fontSize), s.TextColor(palInk(pal)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
		}
	})
}

// buildDeliveryCounts 按旧版 Counts 渲染界面字体 + tnum 的 +added / −removed 统计。
func buildDeliveryCounts(added, removed int, fontSize float32) {
	pal := theme.Reader()
	ui.Row().Style(s.Shrink(0), s.Align(s.Center), s.Gap(5)).Children(func() {
		ui.Text(fmt.Sprintf("+%d", added)).Style(s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(palOk(pal)), s.SingleLine(true))
		ui.Text(fmt.Sprintf("−%d", removed)).Style(s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(palDanger(pal)), s.SingleLine(true))
	})
}

func splitFileDisplay(rel string) (dir, name string) {
	slash := filepath.ToSlash(rel)
	if idx := strings.LastIndex(slash, "/"); idx >= 0 {
		return slash[:idx], slash[idx+1:]
	}
	return "", slash
}

func focusMainFromPopoutPane(a *state.App, popoutPane *state.ChatPane) {
	if a == nil || popoutPane == nil {
		return
	}
	if a.RT.HasDispatch() {
		a.RT.Dispatch(func() {})
	}
	if a.Host.FocusMainWindow != nil {
		a.Host.FocusMainWindow()
	}
}

func markConfirmTargetForPane(a *state.App, popoutPane *state.ChatPane, sessionID string) {
	if a == nil {
		return
	}
	if popoutPane != nil {
		a.WindowForPane(popoutPane).SetConfirmTarget(popoutPane.ID, sessionID)
		return
	}
	a.CurrentWindow().SetConfirmTarget("", sessionID)
}

func BuildFloatingTodoCard(a *state.App, h *Host, view *state.SessionView, colWidth, colHeight float32) {
	BuildFloatingTodoCardLive(a, h, view, func() float32 { return colWidth }, func() float32 { return colHeight })
}

func BuildInlineTodoCard(a *state.App, h *Host, view *state.SessionView, colWidth float32) {
	BuildInlineTodoCardLive(a, h, view, func() float32 { return colWidth }, nil)
}
