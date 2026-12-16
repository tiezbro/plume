// chat_markdown_file_menu.go 渲染文件签悬停出口条、同名候选选单浮层与完整右键上下文菜单（含编辑器打开方式、默认浏览器探测与零吞错反馈）。
package filelink

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func FileKindSVGAndColor(ext string, p theme.Palette) (*ui.SVG, s.Color) {
	lower := strings.ToLower(ext)
	col := theme.FileExtColor(lower, p)
	switch lower {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".rs",
		".java", ".kt", ".swift", ".c", ".h", ".cpp", ".hpp", ".cs", ".rb", ".php", ".sql",
		".css", ".scss", ".less", ".html", ".htm", ".xml":
		return icons.FileCode, col
	case ".json", ".jsonc", ".yaml", ".yml", ".toml":
		return icons.FileJson, col
	case ".sh", ".bash", ".zsh":
		return icons.Terminal, col
	case ".md", ".mdx", ".txt":
		return icons.FileText, col
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return icons.Image, col
	default:
		return icons.File, col
	}
}

// applyTooltipLook 给 markdown Preview 浮层套上 Satin 实体卡片外观（p.Float + 1px 边框 + 浮层轻影），
// 确保浅/深色下文字对比清晰且不与反色 Tooltip 底色冲突。
func applyTooltipLook(tip ui.Element) {
	r := theme.Reader()
	t := ui.Untrack(ui.Current().Theme)
	tip.Style(
		s.MaxWidth(t.Space(80)), s.Padding(6, 10), s.BorderWidth(1), s.FontSize(t.FontSize-1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Float), s.BorderColor(cur.LineFloat), s.TextColor(cur.Ink), theme.PopoverShadowAttr(cur.DarkMix))
		}),
	)
}

func (a *view) openFilePreviewFromContext(target string, line int, fromPopout bool) {
	if a.host.OpenFilePreviewAtLine != nil {
		a.host.OpenFilePreviewAtLine(target, line)
	}
	if fromPopout {
		if a.rt != nil && a.rt.HasDispatch() {
			a.rt.Dispatch(func() {})
		}
		if a.hostBridge != nil && a.hostBridge.FocusMainWindow != nil {
			a.hostBridge.FocusMainWindow()
		}
	}
}

// buildFileRefPreviewTooltip 渲染文件签悬停出口条：展示完整相对路径（含行号）与直达操作提示。
func (a *view) buildFileRefPreviewTooltip(dest, cwd string) func(tip ui.Element) {
	return a.buildFileRefPreviewTooltipFor(dest, cwd, a.activeSessionID())
}

func (a *view) buildFileRefPreviewTooltipFor(dest, cwd, sessionID string) func(tip ui.Element) {
	c := ui.Current()
	r := theme.Reader()
	m := locales.In(c.Locale())
	makeTip := func(shown, hint string) func(tip ui.Element) {
		return func(tip ui.Element) {
			applyTooltipLook(tip)
			tip.Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text(shown).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
					ui.Text(hint).Style(s.FontSize(11), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
				})
			})
		}
	}
	if raw, line, cands, ok := DecodeCandidatesLinkDest(dest); ok {
		return makeTip(markdown.FormatPathWithLine(raw, line, 0), locales.MdFileHoverMultipleHint(len(cands)))
	}
	// 悬停预览处于渲染热路径：必须走快表缓存 resolveWorkspaceFileRefFor 与非阻塞 PreferredEditorCachedFor，严禁同步磁盘 I/O。
	ref := a.resolveWorkspaceFileRefFor(cwd, sessionID, dest, c)
	if !ref.Ok {
		return nil
	}
	shown := MarkdownFileRefTooltip(ref)
	if shown == "" {
		shown = markdown.FormatPathWithLine(ref.RelPath, ref.Line, ref.EndLine)
	}
	hint := locales.MdFileHoverOpenHint()
	if ref.IsDir || strings.TrimSpace(a.prefs.PreferredEditor) == kit.PreferredEditorReveal {
		hint = kit.PreferredEditorRevealLabel(m)
	} else if ed, ok := kit.PreferredEditorCachedFor(a.prefs.PreferredEditor); ok {
		hint = hint + " · " + ed.Name
	}
	return makeTip(shown, hint)
}

// handleMarkdownLinkClick 处理对话内文件签、同名候选签与外链点击，所有系统调用均检查错误。
func (a *view) handleMarkdownLinkClick(dest, cwd string) {
	a.handleMarkdownLinkClickFor(dest, cwd, a.activeSessionID())
}

func (a *view) handleMarkdownLinkClickFor(dest, cwd, sessionID string) {
	if raw, line, cands, ok := DecodeCandidatesLinkDest(dest); ok {
		safe := a.filterSafeCandidatePaths(cands)
		if len(safe) == 0 {
			return
		}
		win := a.currentWindow()
		win.CloseTransientPopovers()
		paneID := a.windowPopoutPaneID()
		win.FileCandidates = &state.FileCandidatesMenuState{
			PaneID:     paneID,
			Raw:        raw,
			Line:       line,
			Candidates: safe,
		}
		a.signals.Notify(kit.DomainOverlays)
		return
	}
	if ref := a.parseWorkspaceFileRefForSession(cwd, sessionID, dest, true); ref.Ok {
		if IsAppBundlePath(ref.AbsPath) {
			mygo.Shell.ShowItemInFolder(ref.AbsPath)
			return
		}
		if ref.IsDir {
			a.openLocalPath(ref.AbsPath)
			return
		}
		a.openFilePreviewFromContext(ref.AbsPath, ref.Line, a.windowPopout() != nil)
		return
	}
	if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "mailto:") {
		shiftHeld := a.currentWindow().ShiftHeld
		if a.host.OpenURL != nil && !strings.HasPrefix(dest, "mailto:") && !shiftHeld &&
			((a.host.IsPluginEnabled != nil && a.host.IsPluginEnabled("plume.browser")) || a.hasOpenExternalURL()) {
			targetSID := sessionID
			if targetSID == "" {
				targetSID = a.activeSessionID()
			}
			if err := a.host.OpenURL(dest, targetSID, shiftHeld); err != nil {
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		} else {
			ui.Current().OpenURL(dest)
		}
	}
}

// BuildEditorMenu 为已校验的普通文件添加首选编辑器与打开方式；无编辑器时由调用方决定默认项位置。
func BuildEditorMenu(
	menu *ui.Menu, ref state.WorkspaceFileRef, msgs locales.Messages,
	preferred string, notify func(ui.Toast), addDefault func(*ui.Menu),
) bool {
	editors := kit.DetectInstalledEditors()
	if len(editors) == 0 {
		return false
	}
	addEditor := func(parent *ui.Menu, label string, editor kit.DetectedEditor) {
		item := parent.Item(label)
		if editor.MenuIcon != nil {
			item.Icon(editor.MenuIcon)
		}
		item.OnClick(func() {
			if err := kit.OpenPathInEditor(editor, ref.AbsPath, ref.Line); err != nil {
				notify(ui.Toast{Title: err.Error(), Type: "error"})
			}
		})
	}
	if editor, ok := kit.SelectPreferredEditor(editors, preferred); ok {
		addEditor(menu, msgs.MdContextOpenInEditor(editor.Name), editor)
	}
	menu.Submenu(msgs.MdContextOpenWith(), func(sub *ui.Menu) {
		for _, editor := range editors {
			addEditor(sub, editor.Name, editor)
		}
		sub.Separator()
		addDefault(sub)
	})
	return true
}

// buildMarkdownLinkContextMenu 渲染文件签右键菜单（含「所选编辑器打开」「打开方式▸」与复制路径 Toast）及外链动态浏览器名菜单。
func (a *view) buildMarkdownLinkContextMenu(m *ui.Menu, dest, cwd string) {
	a.buildMarkdownLinkContextMenuFor(m, dest, cwd, a.activeSessionID())
}

func (a *view) buildMarkdownLinkContextMenuFor(m *ui.Menu, dest, cwd, sessionID string) {
	c := ui.Current()
	if raw, line, cands, ok := DecodeCandidatesLinkDest(dest); ok {
		for _, cand := range a.filterSafeCandidatePaths(cands) {
			target := cand
			label := target
			if a.host.PreviewRelPath != nil {
				label = a.host.PreviewRelPath(target)
			}
			m.Item(label).OnClick(func() {
				a.openFilePreviewFromContext(target, line, a.windowPopout() != nil)
			})
		}
		m.Separator()
		m.Item(locales.MdContextCopyRelPath()).OnClick(func() {
			c.WriteClipboard(markdown.FormatPathWithLine(raw, line, 0))
			a.pushToast(ui.Toast{Title: locales.MdContextCopiedPathToast(), Type: "success"})
		})
		m.Separator()
		m.EditItems()
		return
	}
	if ref := a.parseWorkspaceFileRefForSession(cwd, sessionID, dest, true); ref.Ok {
		relText := markdown.FormatPathWithLine(ref.RelPath, ref.Line, ref.EndLine)
		absText := markdown.FormatPathWithLine(ref.AbsPath, ref.Line, ref.EndLine)
		isBundle := IsAppBundlePath(ref.AbsPath)
		if ref.IsDir {
			if !isBundle {
				m.Item(locales.MdContextOpen()).OnClick(func() {
					a.openLocalPath(ref.AbsPath)
				})
			}
		} else {
			m.Item(locales.MdContextOpenInFiles()).OnClick(func() {
				a.openFilePreviewFromContext(ref.AbsPath, ref.Line, a.windowPopout() != nil)
			})
			if !isBundle {
				msgs := locales.In(c.Locale())
				addDefault := func(sub *ui.Menu) {
					sub.Item(msgs.MdContextOpenDefault()).OnClick(func() { a.openLocalPath(ref.AbsPath) })
				}
				if !BuildEditorMenu(m, ref, msgs, a.prefs.PreferredEditor, a.pushToast, addDefault) {
					m.Submenu(msgs.MdContextOpenWith(), addDefault)
				}
			}
		}
		m.Item(locales.SettingsRevealInFinder()).OnClick(func() {
			mygo.Shell.ShowItemInFolder(ref.AbsPath)
		})
		m.Separator()
		m.Item(locales.MdContextCopyRelPath()).OnClick(func() {
			c.WriteClipboard(relText)
			a.pushToast(ui.Toast{Title: locales.MdContextCopiedPathToast(), Type: "success"})
		})
		m.Item(locales.MdContextCopyAbsPath()).OnClick(func() {
			c.WriteClipboard(absText)
			a.pushToast(ui.Toast{Title: locales.MdContextCopiedPathToast(), Type: "success"})
		})
		m.Separator()
		m.EditItems()
		return
	}
	if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "mailto:") {
		browserLabel := locales.MdContextOpenBrowser()
		if bn := kit.DetectDefaultBrowserName(); bn != "" && !strings.HasPrefix(dest, "mailto:") {
			browserLabel = locales.MdContextOpenInBrowserName(bn)
		}
		m.Item(browserLabel).OnClick(func() {
			c.OpenURL(dest)
		})
		m.Item(locales.MdContextCopyLink()).OnClick(func() {
			c.WriteClipboard(dest)
			a.pushToast(ui.Toast{Title: locales.MdContextCopiedLinkToast(), Type: "success"})
		})
		m.Separator()
	}
	m.EditItems()
}

func (a *view) filterSafeCandidatePaths(cands []string) []string {
	out := make([]string, 0, len(cands))
	for _, cand := range cands {
		canon := workspace.Canonical(cand)
		if workspace.IsSecretPath(canon) || workspace.IsDataDirPath(a.dataDir, canon) {
			continue
		}
		if err := workspace.IsSafeLocalPreviewPath(cand, nil); err != nil {
			continue
		}
		out = append(out, cand)
	}
	return out
}

// buildFileCandidatesPopoverFor 在指定窗口作用域内弹出同名模糊文件签的候选路径列表，供用户直达目标文件。
func (a *view) buildFileCandidatesPopoverFor(win *state.WindowScope) {
	if win == nil {
		win = a.currentWindow()
	}
	if win == nil {
		return
	}
	menuMemo := ui.NewMemoFunc(func() *state.FileCandidatesMenuState {
		_ = a.signals.Watch(kit.DomainOverlays)
		st := win.FileCandidates
		if st == nil || len(st.Candidates) == 0 {
			return nil
		}
		return st
	}, func(x, y *state.FileCandidatesMenuState) bool {
		return x == y
	})

	ui.DynamicOn(menuMemo.Get, func(st *state.FileCandidatesMenuState) {
		if st == nil || len(st.Candidates) == 0 {
			return
		}
		a.renderFileCandidatesPopoverFor(win, st)
	})
}

func (a *view) renderFileCandidatesPopoverFor(win *state.WindowScope, st *state.FileCandidatesMenuState) {
	c := ui.Current()
	r := theme.Reader()
	winSize := c.Size()
	titleFn := locales.MdFileCandidatesTitle
	closeMenu := func() {
		win.FileCandidates = nil
		a.signals.Notify(kit.DomainOverlays)
	}

	kit.ModalDialog(kit.ModalDialogSpec{
		BackdropKey: "fcand-backdrop",
		DialogKey:   "fcand-card",
		Label:       titleFn,
		Width:       460,
		MinWidth:    280,
		OnClose:     closeMenu,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(6)).Children(func() {
				ui.Text(titleFn).Style(s.FontSize(13.5), s.FontWeight(600), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
				ui.Text(markdown.FormatPathWithLine(st.Raw, st.Line, 0)).Style(s.FontSize(12), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
				listMaxH := min(float32(320), max(float32(140), winSize.Peek().Height-200))
				layout.NativeScroll("fcand-scroll", nil, layout.NativeScrollOptions{
					MaxHeight: listMaxH, TopInset: 4, BottomInset: func() float32 { return 4 },
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(4, 0, 0, 0)).Children(func() {
						for _, cand := range st.Candidates {
							target := cand
							rel := target
							if a.host.PreviewRelPath != nil {
								rel = a.host.PreviewRelPath(target)
							}
							ext := strings.ToLower(filepath.Ext(target))
							overlay.MenuItemShell(overlay.MenuItemShellSpec{
								Key:     "fcand-item-" + target,
								Label:   func() string { return rel },
								Height:  30,
								Padding: []float32{0, 8},
								OnClick: func() {
									line := st.Line
									fromPopout := a.windowPopout() != nil || a.isPopoutPaneID(st.PaneID)
									closeMenu()
									a.openFilePreviewFromContext(target, line, fromPopout)
								},
							}, func() {
								ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
									ic, _ := FileKindSVGAndColor(ext, r.Peek())
									ui.Icon(ic).Style(
										s.Width(13.5), s.Height(13.5), s.NoShrink(true),
										s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
											return theme.FileExtColor(ext, cur)
										})),
									)
									ui.Text(rel).Style(
										s.FontSize(12.5),
										s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
											return cur.Ink
										})),
										s.SingleLine(true), s.Grow(1), s.MinWidth(0),
									).TruncateMiddle()
								})
							})
						}
					})
				})
			})
		},
	})
}
