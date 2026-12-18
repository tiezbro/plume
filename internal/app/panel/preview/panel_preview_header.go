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

	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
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

func previewShouldUseCodeEditor(mode Mode) bool {
	return mode == ModeCode || mode == ModeMarkdown
}

type previewHeaderSnap struct {
	path         string
	parentCrumb  string
	baseName     string
	canPickTree  bool
	mode         Mode
	sizeBytes    int64
	showSource   bool
	wrap         bool
	hasPluginDoc bool
}

func (a *view) buildPreviewHeader(tabID int, st *TabState) {
	c := ui.Current()
	pal := theme.Reader()
	hdrMemo := ui.NewMemo(func() previewHeaderSnap {
		_ = a.app.Signals.Watch(kit.DomainPanel)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		_, _, roots := a.workspaceForState(st)
		parentCrumb, baseName := previewHeaderCrumb(st.Path, roots)
		if baseName == "" {
			baseName = st.RelPath
		}
		canPick := len(roots) > 0 && a.host.BuildPreviewFileTree != nil && a.host.PreparePreviewFileTree != nil
		hasPlug := st.Mode != ModeLoading && st.Mode != ModeError && a.hasPluginDocumentViewer(st)
		return previewHeaderSnap{
			path: st.Path, parentCrumb: parentCrumb, baseName: baseName, canPickTree: canPick,
			mode: st.Mode, sizeBytes: st.SizeBytes, showSource: st.ShowSource, wrap: st.Wrap, hasPluginDoc: hasPlug,
		}
	})

	ui.Row().Key(fmt.Sprintf("preview-hdr-%d", tabID)).Style(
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
		ui.Row().Key(fmt.Sprintf("prev-crumb-%d", tabID)).Style(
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
					_ = a.app.Signals.Watch(kit.DomainOverlays)
					return st.TreePopoverOpen
				}
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        fmt.Sprintf("prev-tree-btn-%d", tabID),
					Label:      locales.MenuProjectFiles,
					Tone:       primitive.ToneGhost,
					Radius:     primitive.RadiusSM,
					Width:      20,
					Height:     20,
					ShrinkZero: true,
					Align:      s.Center,
					Justify:    s.Center,
					Active:     treeOpenReader,
					Expanded:   treeOpenReader,
					Tooltip: func() string {
						if treeOpenReader() {
							return ""
						}
						return locales.MenuProjectFiles()
					},
					Ref:     &st.TreeAnchorHandle,
					OnClick: func() { a.togglePreviewFileTree(tabID, st) },
					Children: func(primitive.InteractiveState) {
						action.DropdownChevron(
							fmt.Sprintf("prev-tree-ic-%d", tabID), treeOpenReader, 11,
							theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted }),
						)
					},
				})
			})
			ui.Spacer()
		})

		ui.Show(func() bool {
			snap := hdrMemo.Get()
			return snap.mode != ModeImage && snap.sizeBytes > 0
		}, func() {
			ui.Text(func() string { return kit.FormatByteSize(hdrMemo.Get().sizeBytes) }).Style(
				s.FontSize(11), s.FontFeatures("tnum"), s.NoShrink(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})

		ui.Show(func() bool {
			snap := hdrMemo.Get()
			return snap.mode == ModeMarkdown || snap.hasPluginDoc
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
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        fmt.Sprintf("prev-md-mode-%d", tabID),
				Label:      mdLabel,
				Tooltip:    mdTip,
				Tone:       primitive.ToneGhost,
				Radius:     primitive.RadiusSM,
				Width:      20,
				Height:     20,
				ShrinkZero: true,
				Align:      s.Center,
				Justify:    s.Center,
				Active:     func() bool { return hdrMemo.Get().showSource },
				OnClick: func() {
					st.ShowSource = !st.ShowSource
					if st.ShowSource {
						a.cleanupPluginDocumentViewer(tabID, st)
					}
					a.notifyPersistNeeded(tabID)
					a.app.Signals.Notify(kit.DomainPanel)
				},
				Children: func(ist primitive.InteractiveState) {
					ui.Icon(func() *ui.SVG {
						if hdrMemo.Get().showSource {
							return icons.Eye
						}
						return icons.Code
					}).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(ist.IconColor))
				},
			})
		})

		ui.Show(func() bool {
			snap := hdrMemo.Get()
			return snap.mode == ModeCode || (snap.mode == ModeMarkdown && snap.showSource)
		}, func() {
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("prev-wrap-%d", tabID),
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
					a.notifyPersistNeeded(tabID)
					a.app.Signals.Notify(kit.DomainPanel)
				},
			})
		})

		ui.Show(func() bool { return hdrMemo.Get().path != "" }, func() {
			openTipFn := func() string {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				_ = a.app.Signals.Watch(kit.DomainEditors)
				return a.previewExternalOpenTooltip(locales.In(c.Locale()), hdrMemo.Get().mode)
			}
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("prev-open-%d", tabID),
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
				Key:        fmt.Sprintf("prev-reveal-%d", tabID),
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
			Key:        fmt.Sprintf("prev-reload-%d", tabID),
			Icon:       icons.RefreshCw,
			Label:      locales.PreviewReloadLabel,
			Tooltip:    locales.PreviewReloadTooltip,
			Size:       20,
			IconSize:   12,
			Radius:     pal.Peek().RSM,
			ShrinkZero: true,
			OnClick: func() {
				isMedia := st.Mode == ModeVideo || st.Mode == ModeAudio
				if isMedia {
					if st.VideoPlayer != nil {
						st.VideoPlayer.Pause()
					}
					if st.AudioPlayer != nil {
						st.AudioPlayer.Pause()
					}
				}
				keep := !isMedia && st.Mode != ModeLoading && st.Mode != ModeError
				if keep {
					capturePreviewScroll(st)
				}
				a.loadFilePreviewForTab(tabID, st, previewLoadOpts{keepTextSlice: true, keepContent: keep})
			},
		})
	})
}

func (a *view) togglePreviewFileTree(tabID int, st *TabState) {
	if st == nil {
		return
	}
	if st.TreeKey == "" {
		st.TreeKey = previewTreeKey(tabID)
	}
	if st.TreePopoverOpen {
		st.TreePopoverOpen = false
		if st.TreeKey != "" && a.host.ResetPreviewFileTree != nil {
			a.host.ResetPreviewFileTree(st.TreeKey)
		}
		a.app.Signals.Notify(kit.DomainOverlays)
		return
	}
	if win := a.app.CurrentWindow(); win != nil {
		win.CloseTransientPopovers()
	}
	cwd, extra, roots := a.workspaceForState(st)
	if len(roots) == 0 || st.TreeKey == "" {
		return
	}
	if a.host.PreparePreviewFileTree != nil {
		a.host.PreparePreviewFileTree(st.TreeKey, cwd, extra, st.Path)
	}
	st.TreePopoverOpen = true
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) buildPreviewFileTreePopover(tabID int, st *TabState) {
	if st == nil || st.TreeKey == "" || a.host.BuildPreviewFileTree == nil {
		return
	}
	getQuery := func() string {
		if a.host.PreviewFileTreeQuery != nil {
			return a.host.PreviewFileTreeQuery(st.TreeKey)
		}
		return ""
	}
	setQuery := func(q string) {
		if a.host.SetPreviewFileTreeQuery != nil {
			a.host.SetPreviewFileTreeQuery(st.TreeKey, q)
			return
		}
		a.app.Signals.Notify(kit.DomainPanel)
	}
	querySig := ui.NewSignal(getQuery())
	closeTree := func() {
		st.TreePopoverOpen = false
		if st.TreeKey != "" && a.host.ResetPreviewFileTree != nil {
			a.host.ResetPreviewFileTree(st.TreeKey)
		}
		a.app.Signals.Notify(kit.DomainOverlays)
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:          fmt.Sprintf("prev-tree-pop-%d", tabID),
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
				if getQuery() != "" || querySig.Peek() != "" {
					querySig.Set("")
					setQuery("")
				} else {
					closeTree()
				}
			})
		},
		Header: func() {
			kit.BuildPopoverSearchBarEx(kit.PopoverSearchBarSpec{
				BarKey:      fmt.Sprintf("prev-tree-sbar-%d", tabID),
				InputKey:    fmt.Sprintf("prev-tree-sin-%d", tabID),
				ClearKey:    fmt.Sprintf("prev-tree-sclr-%d", tabID),
				Query:       querySig,
				Ref:         &st.TreeSearchInputHandle,
				Placeholder: locales.FilesFilterPlaceholder,
				ClearLabel:  locales.FilesFilterClear,
				FontSize:    12.5,
				AutoFocus:   true,
				OnEscape:    closeTree,
				OnChange: func(v string) {
					setQuery(v)
				},
				OnClear: func() {
					setQuery("")
				},
			})
		},
		Body: func(_ ui.Element) {
			a.host.BuildPreviewFileTree(fmt.Sprintf("prev-tree-%d", tabID), st.TreeKey, st.Path, func(picked string) {
				closeTree()
				a.pickPreviewFileFromTree(tabID, st, picked)
			})
		},
	})
}

func (a *view) pickPreviewFileFromTree(tabID int, st *TabState, filePath string) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" || clean == "." {
		return
	}
	// 独立弹出窗口内点击下拉树文件时原地切换当前窗口预览，避免把文件切去主窗口。
	if st != nil && st.isPopout() {
		if filepath.Clean(st.Path) == clean && st.Mode != ModeError {
			if st.Mode == ModeLoading && !st.Loading {
				a.loadFilePreviewForTab(tabID, st, previewLoadOpts{})
			} else if st.Mode != ModeLoading {
				a.refreshPreviewIfChangedAt(tabID, st, 0)
			}
			a.app.Signals.Notify(kit.DomainPanel)
			return
		}
		_, _, roots := a.workspaceForState(st)
		st.Path, st.RelPath = clean, previewRelPathInRoots(clean, roots)
		st.TargetLine, st.RevealLine, st.PendingScrollY, st.ShowSource = 0, 0, 0, false
		st.RevealAt, st.ModTime, st.ScrollState = time.Time{}, time.Time{}, ui.NewScrollState()
		a.loadFilePreviewForTab(tabID, st, previewLoadOpts{})
		if ws := a.app.Window(st.Owner.WindowID); ws != nil && ws.Win != nil {
			if setter, ok := ws.Win.(interface{ SetTitle(string) }); ok {
				setter.SetTitle(filepath.Base(clean) + " — Plume")
			}
		}
		a.notifyPopoutWindows()
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	a.openFilePreview(clean)
}
