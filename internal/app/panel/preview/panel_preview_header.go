// panel_preview_header.go 渲染对齐 Electron FileHeader 的预览顶栏：彩色类型图标、路径面包屑、下拉文件树浮层、外部打开与访达定位。
package preview

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// previewHeaderCrumb 将文件路径拆分为「父目录面包屑 + 文件名」，对齐 Electron FileHeader.tsx：
// 工作区内展示相对父目录（根目录顶层文件展示根目录名）；工作区外仅展示所在上一级目录名。
func previewHeaderCrumb(filePath string, roots []string) (parent, base string) {
	raw := strings.TrimSpace(filePath)
	if raw == "" {
		return "", ""
	}
	clean := filepath.Clean(raw)
	if clean == "" || clean == "." {
		return "", ""
	}
	base = filepath.Base(clean)
	if base == string(filepath.Separator) {
		return "", base
	}
	formatMatch := func(r, rel string) (string, string) {
		if rel == "." {
			return "", base
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." || dir == "" {
			rootBase := filepath.Base(filepath.Clean(r))
			if rootBase == string(filepath.Separator) || rootBase == "." {
				return "", base
			}
			return rootBase, base
		}
		return strings.ReplaceAll(dir, "/", " / "), base
	}
	// 先做零 syscall 的词法匹配，未命中时再回退 Canonical 解析软链。
	for _, r := range roots {
		if rel, ok := previewRelToRootLex(r, clean); ok {
			return formatMatch(r, rel)
		}
	}
	if len(roots) > 0 {
		canonClean := workspace.Canonical(clean)
		for _, r := range roots {
			if rel, ok := previewRelToRoot(r, clean, canonClean); ok {
				return formatMatch(r, rel)
			}
		}
	}
	dir := filepath.Dir(clean)
	if dir != "" && dir != "." && dir != clean {
		pBase := filepath.Base(dir)
		if pBase != string(filepath.Separator) && pBase != "." {
			return pBase, base
		}
	}
	return "", base
}

func previewShouldUseCodeEditor(mode state.PreviewMode) bool {
	return mode == state.PreviewCode || mode == state.PreviewMarkdown
}

type previewHeaderSnap struct {
	path         string
	parentCrumb  string
	baseName     string
	canPickTree  bool
	mode         state.PreviewMode
	sizeBytes    int64
	showSource   bool
	wrap         bool
	hasPluginDoc bool
}

func (a *view) buildPreviewHeader(tab *state.PanelTab, st *state.PreviewPanelState) {
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	pal := theme.Reader()
	hdrMemo := ui.NewMemo(func() previewHeaderSnap {
		_ = a.signals.Watch(kit.DomainPanel)
		_ = a.signals.Watch(kit.DomainPlugins)
		_, _, roots := a.workspaceForTab(tab)
		parentCrumb, baseName := previewHeaderCrumb(st.Path, roots)
		if baseName == "" {
			baseName = st.RelPath
		}
		canPick := len(roots) > 0 && a.host.BuildPreviewFileTree != nil && a.host.PreparePreviewFileTree != nil
		hasPlug := st.Mode != state.PreviewLoading && st.Mode != state.PreviewError && a.hasPluginDocumentViewer(st)
		return previewHeaderSnap{
			path: st.Path, parentCrumb: parentCrumb, baseName: baseName, canPickTree: canPick,
			mode: st.Mode, sizeBytes: st.SizeBytes, showSource: st.ShowSource, wrap: st.Wrap, hasPluginDoc: hasPlug,
		}
	})

	ui.Row().Key(fmt.Sprintf("preview-hdr-%d", tab.Id)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Height(36), s.Padding(0, 8, 0, 12), s.Gap(4),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		ui.Icon(func() *ui.SVG {
			return icons.FileLookFor(hdrMemo.Get().baseName, false, false).Icon
		}).Style(
			s.Width(14), s.Height(14), s.NoShrink(true),
			s.TextColor(func() s.Color {
				return icons.FileLookFor(hdrMemo.Get().baseName, false, false).Color(pal.Get().DarkMix)
			}),
		)

		// 面包屑路径与快捷文件树下拉触发器（常驻挂载不随 DomainPanel 重建，彻底保住锚点与搜索焦点）
		ui.Row().Key(fmt.Sprintf("prev-crumb-%d", tab.Id)).Style(
			s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(4),
		).Children(func() {
			ui.Show(func() bool { return hdrMemo.Get().parentCrumb != "" }, func() {
				ui.Text(func() string { return hdrMemo.Get().parentCrumb }).Style(
					s.FontSize(12.5), s.SingleLine(true), s.Shrink(2), s.MinWidth(0),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				).Tooltip(func() string { return hdrMemo.Get().path })
				ui.Icon(icons.Chevron).Style(
					s.Width(11), s.Height(11), s.NoShrink(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
			ui.Text(func() string { return hdrMemo.Get().baseName }).Style(
				s.FontSize(12.5), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
			).Tooltip(func() string { return hdrMemo.Get().path })

			ui.Show(func() bool { return hdrMemo.Get().canPickTree }, func() {
				treeOpenReader := func() bool {
					_ = a.signals.Watch(kit.DomainOverlays)
					return st.TreePopoverOpen
				}
				treeBtn := ui.ButtonBase().Key(fmt.Sprintf("prev-tree-btn-%d", tab.Id)).Style(
					s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center),
					s.NoShrink(true), s.Cursor(controlCursor),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						bg := s.Transparent
						if treeOpenReader() {
							bg = cur.CardHover
						}
						return s.Of(s.Radius(cur.RSM), s.Background(bg), s.TextColor(cur.InkMuted), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
					}),
				).Label(locales.MenuProjectFiles).Expanded(treeOpenReader).Tooltip(func() string {
					if treeOpenReader() {
						return ""
					}
					return locales.MenuProjectFiles()
				}).Ref(&st.TreeAnchorHandle)
				treeBtn.Children(func() {
					action.DropdownChevron(fmt.Sprintf("prev-tree-ic-%d", tab.Id), treeOpenReader, 11, theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted }))
				})
				treeBtn.OnClick(func() { a.togglePreviewFileTree(tab, st) })
			})
			ui.Spacer()
		})

		ui.Show(func() bool {
			snap := hdrMemo.Get()
			return snap.mode != state.PreviewImage && snap.sizeBytes > 0
		}, func() {
			ui.Text(func() string { return kit.FormatByteSize(hdrMemo.Get().sizeBytes) }).Style(
				s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})

		ui.Show(func() bool {
			snap := hdrMemo.Get()
			return snap.mode == state.PreviewMarkdown || snap.hasPluginDoc
		}, func() {
			mdTip := func() string {
				if hdrMemo.Get().showSource {
					return locales.PreviewMarkdownToggleTooltip(locales.PreviewMarkdownRendered())
				}
				return locales.PreviewMarkdownToggleTooltip(locales.PreviewMarkdownSource())
			}
			mdLabel := func() string {
				if hdrMemo.Get().showSource {
					return locales.PreviewMarkdownToggleLabel(locales.PreviewMarkdownRendered())
				}
				return locales.PreviewMarkdownToggleLabel(locales.PreviewMarkdownSource())
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("prev-md-mode-%d", tab.Id)).Style(
				s.Width(20), s.Height(20), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					bg, fg := s.Transparent, cur.Icon
					if hdrMemo.Get().showSource {
						bg, fg = cur.CardHover, cur.Ink
					}
					return s.Of(
						s.Radius(cur.RSM),
						s.Background(bg),
						s.TextColor(fg),
						s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
						s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			).Label(mdLabel).Tooltip(mdTip)
			btn.Children(func() {
				ui.Icon(func() *ui.SVG {
					if hdrMemo.Get().showSource {
						return icons.Eye
					}
					return icons.Code
				}).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			})
			btn.OnClick(func() {
				st.ShowSource = !st.ShowSource
				if st.ShowSource {
					a.cleanupPluginDocumentViewer(tab, st)
				}
				if a.host.WindowSyncer != nil {
					a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
				}
				a.signals.Notify(kit.DomainPanel)
			})
		})

		ui.Show(func() bool {
			snap := hdrMemo.Get()
			return snap.mode == state.PreviewCode || (snap.mode == state.PreviewMarkdown && snap.showSource)
		}, func() {
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("prev-wrap-%d", tab.Id),
				Icon:       icons.WrapText,
				Label:      locales.PreviewWrapLabel,
				Tooltip:    locales.PreviewWrapTooltip,
				Size:       20,
				IconSize:   12,
				Radius:     pal.Peek().RSM,
				ShrinkZero: true,
				Active:     func() bool { return hdrMemo.Get().wrap },
				OnClick: func() {
					st.Wrap = !st.Wrap
					if st.Ed != nil {
						st.Ed.SoftWrap = st.Wrap
						st.Ed.Refresh()
						kit.SyncEditorClones(st.Ed)
					}
					if a.host.WindowSyncer != nil {
						a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
					}
					a.signals.Notify(kit.DomainPanel)
				},
			})
		})

		ui.Show(func() bool { return hdrMemo.Get().path != "" }, func() {
			openTipFn := func() string {
				_ = a.signals.Watch(kit.DomainSettings)
				_ = a.signals.Watch(kit.DomainEditors)
				return a.previewExternalOpenTooltip(locales.In(c.Locale()), hdrMemo.Get().mode)
			}
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("prev-open-%d", tab.Id),
				Icon:       icons.ExternalLink,
				Label:      openTipFn,
				Tooltip:    openTipFn,
				Size:       20,
				IconSize:   12,
				Radius:     pal.Peek().RSM,
				ShrinkZero: true,
				OnClick:    func() { a.openPreviewExternally(st) },
			})
			revealFn := func() string { return kit.PreferredEditorRevealLabel(locales.In(c.Locale())) }
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("prev-reveal-%d", tab.Id),
				Icon:       icons.FolderOpen,
				Label:      revealFn,
				Tooltip:    revealFn,
				Size:       20,
				IconSize:   12,
				Radius:     pal.Peek().RSM,
				ShrinkZero: true,
				OnClick:    func() { mygo.Shell.ShowItemInFolder(st.Path) },
			})
		})

		action.IconButton(action.IconSpec{
			Key:        fmt.Sprintf("prev-reload-%d", tab.Id),
			Icon:       icons.RefreshCw,
			Label:      locales.PreviewReloadLabel,
			Tooltip:    locales.PreviewReloadTooltip,
			Size:       20,
			IconSize:   12,
			Radius:     pal.Peek().RSM,
			ShrinkZero: true,
			OnClick: func() {
				keep := st.Mode != state.PreviewLoading && st.Mode != state.PreviewError
				if keep {
					capturePreviewScroll(st)
				}
				a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{keepTextSlice: true, keepContent: keep})
			},
		})
	})
}

func (a *view) togglePreviewFileTree(tab *state.PanelTab, st *state.PreviewPanelState) {
	if st == nil {
		return
	}
	if st.TreePopoverOpen {
		st.TreePopoverOpen = false
		if st.TreeState != nil {
			st.TreeState.TreeGen++
			st.TreeState.StopSearch()
		}
		a.signals.Notify(kit.DomainOverlays)
		return
	}
	a.currentWindow().CloseTransientPopovers()
	cwd, extra, roots := a.workspaceForTab(tab)
	if len(roots) == 0 {
		return
	}
	if st.TreeState == nil {
		st.TreeState = &state.FilesPanelState{}
	}
	if a.host.PreparePreviewFileTree != nil {
		a.host.PreparePreviewFileTree(st.TreeState, cwd, extra, st.Path)
	}
	st.TreePopoverOpen = true
	a.signals.Notify(kit.DomainOverlays)
}

func (a *view) buildPreviewFileTreePopover(tab *state.PanelTab, st *state.PreviewPanelState) {
	treeSt := st.TreeState
	if treeSt == nil {
		return
	}
	querySig := ui.NewSignal(treeSt.Query)
	closeTree := func() {
		st.TreePopoverOpen = false
		treeSt.TreeGen++
		treeSt.StopSearch()
		a.signals.Notify(kit.DomainOverlays)
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:          fmt.Sprintf("prev-tree-pop-%d", tab.Id),
		Anchor:       st.TreeAnchorHandle,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignStart,
		Width:        320,
		Height:       340,
		Surface:      overlay.SurfacePanel,
		NoScroll:     true,
		Role:         ui.RoleGroup,
		Label:        locales.MenuProjectFiles,
		HandleEscape: true,
		OnClose:      closeTree,
		OnCard: func(card ui.Element) {
			card.OverlayShortcut(0, ui.KeyEscape, func() {
				if treeSt.Query != "" {
					treeSt.Query = ""
					querySig.Set("")
					kit.EnsureScroll(&treeSt.SearchScroll).ScrollTo(0, 0)
					a.signals.Notify(kit.DomainPanel)
				} else {
					closeTree()
				}
			})
		},
		Header: func() {
			kit.BuildPopoverSearchBarEx(kit.PopoverSearchBarSpec{
				BarKey:      fmt.Sprintf("prev-tree-sbar-%d", tab.Id),
				InputKey:    fmt.Sprintf("prev-tree-sin-%d", tab.Id),
				ClearKey:    fmt.Sprintf("prev-tree-sclr-%d", tab.Id),
				Query:       querySig,
				Ref:         &treeSt.SearchInputHandle,
				Placeholder: locales.FilesFilterPlaceholder,
				ClearLabel:  locales.FilesFilterClear,
				FontSize:    12.5,
				AutoFocus:   true,
				OnEscape:    closeTree,
				OnChange: func(v string) {
					treeSt.Query = v
					a.signals.Notify(kit.DomainPanel)
				},
				OnClear: func() {
					treeSt.Query = ""
					kit.EnsureScroll(&treeSt.SearchScroll).ScrollTo(0, 0)
					a.signals.Notify(kit.DomainPanel)
				},
			})
		},
		Body: func(_ ui.Element) {
			a.host.BuildPreviewFileTree(fmt.Sprintf("prev-tree-%d", tab.Id), treeSt, st.Path, func(picked string) {
				closeTree()
				a.pickPreviewFileFromTree(tab, st, picked)
			})
		},
	})
}

func (a *view) pickPreviewFileFromTree(tab *state.PanelTab, st *state.PreviewPanelState, filePath string) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" || clean == "." {
		return
	}
	// 独立弹出窗口内点击下拉树文件时原地切换当前窗口预览，避免把文件切去主窗口。
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.Tab == tab {
			if filepath.Clean(st.Path) == clean && st.Mode != state.PreviewError {
				if st.Mode == state.PreviewLoading && !st.Loading {
					a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
				} else if st.Mode != state.PreviewLoading {
					a.refreshPreviewIfChangedAt(tab.Id, st, 0)
				}
				a.signals.Notify(kit.DomainPanel)
				return
			}
			_, _, roots := a.workspaceForTab(tab)
			st.Path, st.RelPath = clean, previewRelPathInRoots(clean, roots)
			st.TargetLine, st.RevealLine, st.PendingScrollY, st.ShowSource = 0, 0, 0, false
			st.RevealAt, st.ModTime, st.ScrollState = time.Time{}, time.Time{}, ui.NewScrollState()
			a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
			if setter, ok := pw.Win.(interface{ SetTitle(string) }); ok {
				setter.SetTitle(filepath.Base(clean) + " — Plume")
			}
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
			a.signals.Notify(kit.DomainPanel)
			return
		}
	}
	a.openFilePreview(clean)
}
