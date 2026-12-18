// panel_review.go 实现基于通用 DiffStream 分子组件的隐藏文件审核面板（供轮末文件交付卡「审核」与单文件深入查看打开）。
package preview

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// openReviewPanel 打开或复用隐藏的「审核变更」面板标签；不加入开始页或「+」菜单。
func (a *view) openReviewPanel(sessionID, cwd, turnKey, title, singleFile string, sum filechanges.Summary) {
	a.closePanelAddMenu()
	var ref statewf.PanelTabRef
	if a.host.EnsureReviewTab != nil {
		var ok bool
		ref, ok = a.host.EnsureReviewTab()
		if !ok || ref.ID <= 0 {
			return
		}
	} else {
		for _, id := range a.host.sortedReviewIDs() {
			rst := a.host.reviews[id]
			if rst != nil && (sessionID == "" || rst.SessionID == sessionID) {
				ref = statewf.PanelTabRef{ID: id, Kind: string(state.PanelReview), Owner: rst.Owner}
				break
			}
		}
		if ref.ID <= 0 {
			ref = statewf.PanelTabRef{
				ID:    a.host.allocLocalTabID(),
				Kind:  string(state.PanelReview),
				Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sessionID},
			}
		}
	}
	openFiles := map[string]bool{}
	for _, f := range sum.Files {
		if singleFile == "" || f.Path == singleFile || f.DisplayPath == singleFile {
			openFiles[f.Path] = true
		}
	}
	a.app.AgentRuntime.Workflow.EnsureInit()
	undoing := false
	if turnKey != "" && a.app.AgentRuntime.Workflow.Delivery != nil {
		if de, ok := a.app.AgentRuntime.Workflow.Delivery.Entries[turnKey]; ok && de != nil {
			undoing = de.Undoing
		}
	}
	owner := ref.Owner.Normalized()
	if owner.SessionID == "" && sessionID != "" {
		owner.SessionID = sessionID
	}
	st := &ReviewTabState{
		Owner: owner, Visible: true,
		SessionID: sessionID, CWD: cwd, Title: title, SingleFile: singleFile, TurnKey: turnKey,
		Summary: sum, OpenFiles: openFiles, DiffStates: map[string]*editor.DiffState{}, Undoing: undoing,
	}
	a.host.setReviewState(ref.ID, st)
	a.notifyPersistNeeded(ref.ID)
	a.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

type reviewStructKey struct {
	st                      *ReviewTabState
	fileCount, warningCount int
	singleFile              string
}
type reviewToolbarKey struct {
	anyExpanded, canSplit, split, wrap, undoing, reduced bool
	loc                                                  string
}
type reviewFileHdrKey struct {
	open bool
	loc  string
}

// buildReviewPane 渲染隐藏审核面板的固定 Diff 工具栏与可折叠吸顶文件 Diff 流（外壳常驻，单文件独立 ui.Show 展开不重建其他 DiffView）。
func (a *view) buildReviewPane(ref statewf.PanelTabRef) {
	if !ref.Valid() {
		return
	}
	tabID := ref.ID
	c, pal := ui.Current(), theme.Reader()
	host := ui.Column().Key(fmt.Sprintf("review-host-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	hostSize := host.Size()
	canSplitMemo := ui.NewMemo(func() bool {
		w := hostSize.Get().Width
		if w <= 0 && a.host.PanelBoundsWidth != nil {
			w = a.host.PanelBoundsWidth()
		}
		// 因为首帧尚未测宽时若默认放行分栏，窄面板会先按分栏挂载再立刻回切，未测出有效宽度一律先走统一视图。
		return w >= diffstream.SplitMinWidth
	})
	ctxMenu, panelRev := ui.NewSignal[*reviewCtxMenuState](nil), a.app.Signals.Signal(kit.DomainPanel)

	structKeyMemo := ui.NewMemo(func() reviewStructKey {
		_ = panelRev.Get()
		st := a.host.reviewState(tabID)
		if st == nil || len(st.Summary.Files) == 0 {
			return reviewStructKey{}
		}
		return reviewStructKey{st: st, fileCount: len(st.Summary.Files), singleFile: st.SingleFile, warningCount: len(st.Summary.Warnings)}
	})

	host.Children(func() {
		ui.DynamicOn(structKeyMemo.Get, func(sk reviewStructKey) {
			st := sk.st
			if st == nil || sk.fileCount == 0 {
				ui.DynamicOn(c.Locale, func(loc string) {
					kit.PanelPlaceholder(kit.PlaceholderSpec{
						Key:       fmt.Sprintf("review-empty-%d", tabID),
						Icon:      icons.Check,
						IconSize:  28,
						IconColor: pal.Peek().InkFaint,
						Title:     func() string { return locales.In(loc).DeliveryReviewEmpty() },
						PadBottom: 20,
					})
				})
				return
			}
			if st.OpenFiles == nil {
				st.OpenFiles = map[string]bool{}
			}
			if st.DiffStates == nil {
				st.DiffStates = map[string]*editor.DiffState{}
			}
			a.renderReviewContent(tabID, st, canSplitMemo, ctxMenu)
		})
	})

	overlay.PopoverHost(func() bool { return ctxMenu.Get() != nil }, overlay.PopoverHostOptions{}, func() {
		if st := a.host.reviewState(tabID); st != nil {
			a.buildReviewContextMenu(tabID, st, ctxMenu)
		}
	})
}

func (a *view) renderReviewContent(tabID int, st *ReviewTabState, canSplitMemo *ui.Memo[bool], ctxMenu *ui.Signal[*reviewCtxMenuState]) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	files := filterReviewFiles(st)
	totalAdded, totalRemoved := 0, 0
	var undoableIDs []string
	for _, f := range files {
		totalAdded += f.Added
		totalRemoved += f.Removed
		if f.CanUndo {
			undoableIDs = append(undoableIDs, f.ChangeIDs...)
		}
	}

	toolbarKeyMemo := ui.NewMemo(func() reviewToolbarKey {
		_ = panelRev.Get()
		anyExpanded := false
		for _, f := range files {
			if st.OpenFiles[f.Path] {
				anyExpanded = true
				break
			}
		}
		return reviewToolbarKey{
			anyExpanded: anyExpanded, canSplit: canSplitMemo.Get(), split: a.app.Prefs.DiffSplit,
			wrap: a.app.Prefs.DiffWrapEnabled(), undoing: st.Undoing, reduced: a.app.ReduceMotion() || pal.Get().Reduced, loc: c.Locale(),
		}
	})

	ui.DynamicOn(toolbarKeyMemo.Get, func(tk reviewToolbarKey) {
		m := locales.In(tk.loc)
		wrapTip := m.GitDiffWrap()
		if tk.wrap {
			wrapTip = m.GitDiffUnwrap()
		}
		diffstream.Toolbar(diffstream.ToolbarSpec{
			Key:            fmt.Sprintf("review-bar-%d", tabID),
			FileCountText:  m.GitDiffFileCount(len(files)),
			TotalAdded:     totalAdded,
			TotalRemoved:   totalRemoved,
			AnyExpanded:    tk.anyExpanded,
			CanSplit:       tk.canSplit,
			Split:          func() bool { return tk.split },
			Wrap:           tk.wrap,
			Reduced:        tk.reduced,
			ExpandAllTip:   m.GitDiffExpandAll(),
			CollapseAllTip: m.GitDiffCollapseAll(),
			UnifiedLabel:   m.GitDiffUnified(),
			SplitLabel:     m.GitDiffSplit(),
			WrapTip:        wrapTip,
			OnToggleAll: func() {
				next := !tk.anyExpanded
				for _, f := range files {
					st.OpenFiles[f.Path] = next
				}
				a.app.Signals.Notify(kit.DomainPanel)
			},
			OnSplitChange: func(split bool) {
				a.app.Prefs.DiffSplit = split
				a.app.SavePreferences()
				a.app.Signals.Notify(kit.DomainPanel)
			},
			OnWrapToggle: func() {
				a.app.Prefs.DiffWrap = state.BoolPtr(!a.app.Prefs.DiffWrapEnabled())
				a.app.SavePreferences()
				a.app.Signals.Notify(kit.DomainPanel)
			},
			TailSlot: func() {
				if len(undoableIDs) == 0 || a.host.RequestDeliveryUndo == nil {
					return
				}
				action.Button(action.ButtonSpec{
					Key:      fmt.Sprintf("review-undo-all-%d", tabID),
					Label:    func() string { return m.DeliveryUndoButton() },
					Icon:     icons.Undo,
					IconSize: 12,
					Tone:     action.ToneGhost,
					Size:     action.SizeSM,
					Disabled: func() bool { return tk.undoing },
					OnClick:  func() { a.host.RequestDeliveryUndo(st.SessionID, st.CWD, st.TurnKey, "", undoableIDs) },
				})
			},
		})
	})

	if len(st.Summary.Warnings) > 0 {
		ui.Row().Style(
			s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Warning.Alpha(0.08)), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })))
			ui.Text(strings.Join(st.Summary.Warnings, "；")).Style(
				s.FontSize(12),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				s.Grow(1), s.MinWidth(0),
			)
		})
	}

	undoingMemo := ui.NewMemo(func() bool {
		_ = panelRev.Get()
		return st.Undoing
	})
	layout.NativeScroll(fmt.Sprintf("review-scroll-%d", tabID), st.ScrollState(), layout.NativeScrollOptions{
		TopInset: 4, BottomInset: func() float32 { return 4 },
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 16, 0)).Children(func() {
			for idx, item := range files {
				f, rowKey := item, fmt.Sprintf("review-file-%d-%d", tabID, idx)
				openMemo := ui.NewMemo(func() bool {
					_ = panelRev.Get()
					return st.OpenFiles[f.Path]
				})
				ui.Column().Key(rowKey + "-sec").Style(s.Width(s.Fill)).Children(func() {
					ui.Box().Key(rowKey+"-stick").Style(
						s.Width(s.Fill), s.NoShrink(true), s.When(openMemo.Get, s.Position(s.Sticky), s.Top(0), s.ZIndex(10)),
					).Children(func() {
						ui.DynamicOn(func() reviewFileHdrKey { return reviewFileHdrKey{open: openMemo.Get(), loc: c.Locale()} }, func(hk reviewFileHdrKey) {
							m, curP := locales.In(hk.loc), pal.Peek()
							badge, badgeCol := reviewStatusBadge(f, curP)
							diffstream.FileItem(diffstream.FileItemSpec{
								Key: rowKey, Path: f.DisplayPath, Icon: icons.FileCode, IconColor: curP.InkMuted,
								Added: f.Added, Removed: f.Removed, StatusBadge: badge, StatusColor: badgeCol,
								Deleted: f.IsDeleted, Open: hk.open, ShowDir: true, CopyTip: m.GitDiffCopyPath(), CopiedTip: m.GitDiffCopiedPath(),
								OnToggle: func() {
									st.OpenFiles[f.Path] = !st.OpenFiles[f.Path]
									a.app.Signals.Notify(kit.DomainPanel)
								},
								OnCopy: func(rel string) { ui.Current().WriteClipboard(rel) },
								OnRightClick: func(x, y float32) {
									ctxMenu.Set(&reviewCtxMenuState{
										Point: ui.Point{X: x, Y: y}, Path: f.Path, DisplayPath: f.DisplayPath,
										IsDeleted: f.IsDeleted, CanUndo: f.CanUndo, ChangeIDs: append([]string(nil), f.ChangeIDs...),
									})
								},
								ExtraActions: func() {
									if !f.IsDeleted {
										action.IconButton(action.IconSpec{
											Key:        rowKey + "-open",
											Icon:       icons.ExternalLink,
											Label:      func() string { return m.MdContextOpenInFiles() },
											Tooltip:    func() string { return m.MdContextOpenInFiles() },
											Size:       22,
											IconSize:   12,
											Radius:     curP.RBtn,
											ShrinkZero: true,
											OnClick:    func() { a.openFilePreview(f.Path) },
										})
									}
									if f.CanUndo && a.host.RequestDeliveryUndo != nil {
										action.IconButton(action.IconSpec{
											Key:        rowKey + "-undo",
											Icon:       icons.Undo,
											Label:      func() string { return m.DeliveryUndoButton() },
											Tooltip:    func() string { return m.DeliveryUndoFileTip() },
											Size:       22,
											IconSize:   12,
											Radius:     curP.RBtn,
											Disabled:   undoingMemo.Get,
											ShrinkZero: true,
											OnClick:    func() { a.host.RequestDeliveryUndo(st.SessionID, st.CWD, st.TurnKey, f.DisplayPath, f.ChangeIDs) },
										})
									}
								},
							})
						})
					})
					ui.Show(openMemo.Get, func() { a.buildReviewDiffBody(tabID, st, f, rowKey, canSplitMemo) })
				})
			}
		})
	})
}

type reviewCtxMenuState struct {
	Point              ui.Point
	Path, DisplayPath  string
	IsDeleted, CanUndo bool
	ChangeIDs          []string
}

func (a *view) buildReviewContextMenu(tabID int, st *ReviewTabState, ctxMenu *ui.Signal[*reviewCtxMenuState]) {
	menu := ctxMenu.Peek()
	if menu == nil {
		return
	}
	closeMenu := func() { ctxMenu.Set(nil) }
	overlay.Popover(overlay.PopoverSpec{
		Key:       fmt.Sprintf("review-ctx-%d", tabID),
		FromPoint: true,
		Point:     menu.Point,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthCompact,
		MaxHeight: overlay.PopoverMaxHeight,
		Role:      ui.RoleMenu,
		Label:     func() string { return menu.DisplayPath },
		OnClose:   closeMenu,
		Body: func(_ ui.Element) {
			ui.DynamicOn(ui.Current().Locale, func(loc string) {
				m := locales.In(loc)
				addItem := func(key string, icon *ui.SVG, title string, run func()) {
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:   key,
						Icon:  icon,
						Title: title,
						OnClick: func() {
							closeMenu()
							run()
						},
					})
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					if !menu.IsDeleted {
						addItem("rctx-open", icons.ExternalLink, m.MdContextOpenInFiles(), func() {
							a.openFilePreview(menu.Path)
						})
						addItem("rctx-default", icons.FileCode, m.PreviewOpenDefault(), func() {
							a.app.OpenLocalPath(menu.Path)
						})
						addItem("rctx-reveal", icons.FolderOpen, m.SettingsRevealInFinder(), func() {
							mygo.Shell.ShowItemInFolder(menu.Path)
						})
						overlay.MenuSeparator()
					}
					addItem("rctx-copy-rel", icons.Copy, m.MdContextCopyRelPath(), func() {
						ui.Current().WriteClipboard(menu.DisplayPath)
					})
					addItem("rctx-copy-abs", icons.Copy, m.MdContextCopyAbsPath(), func() {
						ui.Current().WriteClipboard(menu.Path)
					})
					if menu.CanUndo && a.host.RequestDeliveryUndo != nil && !st.Undoing {
						overlay.MenuSeparator()
						addItem("rctx-undo", icons.Undo, m.DeliveryUndoButton(), func() {
							a.host.RequestDeliveryUndo(st.SessionID, st.CWD, st.TurnKey, menu.DisplayPath, menu.ChangeIDs)
						})
					}
				})
			})
		},
	})
}

func filterReviewFiles(st *ReviewTabState) []filechanges.ChangedFile {
	if st.SingleFile == "" {
		return st.Summary.Files
	}
	var out []filechanges.ChangedFile
	for _, f := range st.Summary.Files {
		if f.Path == st.SingleFile || f.DisplayPath == st.SingleFile {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return st.Summary.Files
	}
	return out
}

func reviewStatusBadge(f filechanges.ChangedFile, p theme.Palette) (string, s.Color) {
	switch {
	case f.IsNew:
		return "A", p.Ok
	case f.IsDeleted:
		return "D", p.Danger
	default:
		return "M", p.Accent
	}
}

func (a *view) buildReviewDiffBody(tabID int, st *ReviewTabState, f filechanges.ChangedFile, rowKey string, canSplitMemo *ui.Memo[bool]) {
	c, pal := ui.Current(), theme.Reader()
	if f.IsImage {
		a.buildReviewImageDiffBody(st, f, rowKey)
		return
	}
	ds := st.DiffStates[f.Path]
	if ds == nil {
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
		ds = &editor.DiffState{Old: oldBuf, New: newBuf, Inline: editor.DiffInlineWordAlt, ContextLines: 3, FitContent: true}
		st.DiffStates[f.Path] = ds
	}
	applyDS := func(curP theme.Palette, canSplit bool) {
		ds.Layout = editor.DiffUnified
		if canSplit && a.app.Prefs.DiffSplit && !f.IsNew && !f.IsDeleted {
			ds.Layout = editor.DiffSplit
		}
		ds.Wrap, ds.Indicators = a.app.Prefs.DiffWrapEnabled(), a.app.Prefs.DiffIndicators()
		if a.host.PlumeEditorTheme != nil {
			ds.Theme = a.host.PlumeEditorTheme(curP, curP.Shell)
		}
		ds.Font = editor.Font{Family: a.app.ResolvedCodeFont(), Size: max(float32(11.5), a.app.Prefs.CodeFontSizeValue()-1)}
		ds.LineHeight = a.app.Prefs.CodeLineHeightValue()
	}
	applyDS(pal.Peek(), canSplitMemo.Peek())
	mountedDS := kit.AcquireDiffState(fmt.Sprintf("win-%p-review-%d-%s", c, tabID, f.Path), ds)
	panelRev := a.app.Signals.Signal(kit.DomainPanel)
	settingsRev := a.app.Signals.Signal(kit.DomainSettings)
	firstSync := true
	type reviewDiffKey struct {
		panel, settings uint64
		palette         theme.Palette
		canSplit        bool
	}
	ui.Watch(func() reviewDiffKey {
		return reviewDiffKey{panelRev.Get(), settingsRev.Get(), pal.Get(), canSplitMemo.Get()}
	}, func(cur, _ reviewDiffKey) {
		if firstSync {
			firstSync = false
			return
		}
		applyDS(cur.palette, cur.canSplit)
		kit.RefreshDiffState(ds)
		kit.SyncDiffClones(ds)
	})
	ui.Column().Key(rowKey+"-body").Style(s.Width(s.Fill), s.Background(func() s.Color {
		curP := pal.Get()
		if a.host.PlumeEditorTheme != nil {
			if th := a.host.PlumeEditorTheme(curP, curP.Shell); th != nil && th.Background.IsSet() {
				return th.Background
			}
		}
		return curP.Shell
	})).Children(func() {
		if !f.CanUndo && f.UndoReason != "" {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(4, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft)) }),
			).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })))
				ui.Text(f.UndoReason).Style(s.FontSize(11.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.Grow(1), s.MinWidth(0))
				if f.Path != "" && !f.IsDeleted {
					action.Button(action.ButtonSpec{
						Key:     rowKey + "-reveal",
						Label:   locales.SettingsRevealInFinder,
						Tone:    action.ToneGhost,
						Size:    action.SizeSM,
						OnClick: func() { mygo.Shell.ShowItemInFolder(f.Path) },
					})
				}
			})
		}
		kit.DiffView(mountedDS).Key(rowKey + "-diff").Style(s.Width(s.Fill))
	})
}

func reviewImageDiffMode(f filechanges.ChangedFile) diffstream.ImageDiffMode {
	if f.IsNew {
		return diffstream.ImageDiffAfterOnly
	}
	if f.IsDeleted {
		return diffstream.ImageDiffBeforeOnly
	}
	return diffstream.ImageDiffSideBySide
}

func (a *view) buildReviewImageDiffBody(st *ReviewTabState, f filechanges.ChangedFile, rowKey string) {
	c, pal := ui.Current(), theme.Reader()
	if st.ImageDiffs == nil {
		st.ImageDiffs = map[string]*statewf.ReviewImageDiff{}
	}
	img := st.ImageDiffs[f.Path]
	if img == nil {
		oldBmp, oldW, oldH := kit.DecodeDiffImageBitmap(f.BeforeBytes)
		newBmp, newW, newH := kit.DecodeDiffImageBitmap(f.AfterBytes)
		img = &statewf.ReviewImageDiff{
			OldBmp:       oldBmp,
			OldW:         oldW,
			OldH:         oldH,
			OldSizeBytes: int64(len(f.BeforeBytes)),
			NewBmp:       newBmp,
			NewW:         newW,
			NewH:         newH,
			NewSizeBytes: int64(len(f.AfterBytes)),
		}
		st.ImageDiffs[f.Path] = img
	}
	mode := reviewImageDiffMode(f)
	sz := max(img.OldSizeBytes, img.NewSizeBytes)
	ui.Column().Key(rowKey+"-body").Style(
		s.Width(s.Fill),
		s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		if !f.CanUndo && f.UndoReason != "" {
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(4, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft)) }),
			).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })))
				ui.Text(f.UndoReason).Style(s.FontSize(11.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.Grow(1), s.MinWidth(0))
				if f.Path != "" && !f.IsDeleted {
					action.Button(action.ButtonSpec{
						Key:     rowKey + "-reveal",
						Label:   locales.SettingsRevealInFinder,
						Tone:    action.ToneGhost,
						Size:    action.SizeSM,
						OnClick: func() { mygo.Shell.ShowItemInFolder(f.Path) },
					})
				}
			})
		}
		ui.DynamicOn(c.Locale, func(loc string) {
			m := locales.In(loc)
			fallback := m.GitDiffBinary()
			if sz > 0 {
				fallback = m.GitDiffBinarySized(kit.FormatByteSize(sz))
			}
			diffstream.ImageDiff(diffstream.ImageDiffSpec{
				Key:                rowKey + "-img-diff",
				Mode:               mode,
				OldBmp:             img.OldBmp,
				OldWidth:           img.OldW,
				OldHeight:          img.OldH,
				OldSizeBytes:       img.OldSizeBytes,
				NewBmp:             img.NewBmp,
				NewWidth:           img.NewW,
				NewHeight:          img.NewH,
				NewSizeBytes:       img.NewSizeBytes,
				BeforeLabel:        m.GitP8ImageBefore(),
				AfterLabel:         m.GitP8ImageAfter(),
				EmptyLabel:         m.GitP8ImageEmpty(),
				BinaryFallbackText: fallback,
			})
		})
	})
}
