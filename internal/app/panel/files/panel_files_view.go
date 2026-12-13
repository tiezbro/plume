// panel_files_view.go 渲染文件树面板顶部工具栏、临时工作区与范围筛选副栏、新建输入条及树/搜索模式切换。
package files

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func collectFlatTreeRows(st *state.FilesPanelState, m locales.Messages, flattenSingleRoot bool) (rows []FlatFileRow, needLoad []*state.FileTreeNode) {
	if st == nil {
		return nil, nil
	}
	multiRoot := len(st.Roots) > 1
	var collect func(n *state.FileTreeNode, depth int, isRoot bool)
	collect = func(n *state.FileTreeNode, depth int, isRoot bool) {
		rows = append(rows, FlatFileRow{
			Key:    "node:" + n.Path,
			Kind:   FlatFileNode,
			Depth:  depth,
			IsRoot: isRoot,
			Node:   n,
		})
		if !n.IsDir || !n.Open {
			return
		}
		if !n.Loaded && !n.Loading {
			needLoad = append(needLoad, n)
		}
		if n.Loading && len(n.Children) == 0 {
			rows = append(rows, FlatFileRow{Key: "load:" + n.Path, Kind: flatFileLoading, Depth: depth, Text: m.CommonLoading()})
			return
		}
		if n.LoadErr != "" {
			rows = append(rows, FlatFileRow{Key: "err:" + n.Path, Kind: flatFileErr, Depth: depth, Text: n.LoadErr})
			return
		}
		for _, child := range n.Children {
			collect(child, depth+1, false)
		}
	}
	for _, root := range st.Roots {
		if !flattenSingleRoot || multiRoot {
			collect(root, 0, true)
			continue
		}
		if !root.Loaded && !root.Loading {
			needLoad = append(needLoad, root)
		}
		if root.Loading && len(root.Children) == 0 {
			rows = append(rows, FlatFileRow{Key: "load:" + root.Path, Kind: flatFileLoading, Depth: 0, Text: m.CommonLoading()})
			continue
		}
		if root.LoadErr != "" {
			rows = append(rows, FlatFileRow{Key: "err:" + root.Path, Kind: flatFileErr, Depth: 0, Text: root.LoadErr})
			continue
		}
		for _, child := range root.Children {
			collect(child, 0, false)
		}
	}
	return rows, needLoad
}

// buildFilesPane 渲染右侧「项目文件」树面板。
func (a *view) buildFilesPane(tab *state.PanelTab) {
	if tab == nil || tab.Files == nil {
		return
	}
	c := ui.Current()
	st := tab.Files
	panelRev := a.signals.Signal(kit.DomainPanel)
	querySig := ui.NewSignal(st.Query)

	if st.Query != st.PrevQuery {
		c.Post(func() {
			if st.Query != st.PrevQuery {
				st.PrevQuery = st.Query
				a.runFilesSearch(st)
			}
		})
	}
	watchFirst := true
	ui.Watch(panelRev.Get, func(_, _ uint64) {
		if watchFirst {
			watchFirst = false
			return
		}
		if st.Query != querySig.Peek() {
			querySig.Set(st.Query)
		}
		if st.Query != st.PrevQuery {
			st.PrevQuery = st.Query
			a.runFilesSearch(st)
		}
		if (len(st.Roots) == 0 || strings.TrimSpace(st.Query) != "") && st.DragActivePath != "" {
			ResetFilesDragState(st)
		}
	})

	ui.Show(func() bool {
		_ = panelRev.Get()
		return len(st.Roots) > 0
	}, func() {
		ui.Column().Key(fmt.Sprintf("files-pane-%d", tab.Id)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			a.buildFilesToolbar(tab, st, querySig)
			a.buildFilesSubBars(tab, st, panelRev)

			ui.DynamicOn(func() bool {
				_ = panelRev.Get()
				return strings.TrimSpace(querySig.Get()) != ""
			}, func(inSearch bool) {
				if inSearch {
					a.buildFilesSearchResults(tab, st, panelRev)
					return
				}
				a.buildFilesTreeList(tab, st, panelRev)
			})
		})
	})
}

func (a *view) buildFilesToolbar(tab *state.PanelTab, st *state.FilesPanelState, querySig *ui.Signal[string]) {
	pal := theme.Reader()
	ui.Row().Key(fmt.Sprintf("files-toolbar-%d", tab.Id)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(8, 10), s.Gap(6),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		kit.SearchInputBox(kit.SearchInputSpec{
			BoxKey:      fmt.Sprintf("files-search-box-%d", tab.Id),
			InputKey:    fmt.Sprintf("files-search-in-%d", tab.Id),
			ClearKey:    fmt.Sprintf("files-search-clr-%d", tab.Id),
			Query:       querySig,
			Ref:         &st.SearchInputHandle,
			Label:       locales.FilesFilterLabel(),
			Placeholder: locales.FilesFilterPlaceholder(),
			ClearLabel:  locales.FilesFilterClear,
			OnChange: func(v string) {
				st.Query = v
				st.PrevQuery = v
				a.runFilesSearch(st)
				a.signals.Notify(kit.DomainPanel)
			},
		})
		kit.PanelHeaderIconButton(fmt.Sprintf("files-new-%d", tab.Id), locales.FilesNewFileLabel, locales.FilesNewFileTooltip, icons.FilePlus, func() {
			if st.CreatingFile && !st.CreatingDir {
				st.CreatingFile = false
				a.signals.Notify(kit.DomainPanel)
				return
			}
			a.startFilesCreate(st, a.selectedFilesBaseDir(st), false)
		})
		kit.PanelHeaderIconButton(fmt.Sprintf("files-newdir-%d", tab.Id), locales.FilesNewFolderLabel, locales.FilesNewFolderLabel, icons.FolderPlus, func() {
			if st.CreatingFile && st.CreatingDir {
				st.CreatingFile = false
				st.CreatingDir = false
				a.signals.Notify(kit.DomainPanel)
				return
			}
			a.startFilesCreate(st, a.selectedFilesBaseDir(st), true)
		})
		kit.PanelHeaderIconButton(fmt.Sprintf("files-refresh-%d", tab.Id), locales.FilesRefreshLabel, locales.SettingsStorageRefresh, icons.RefreshCw, func() {
			a.refreshFilesPanel(st)
		})
	})
}

func (a *view) buildFilesSubBars(tab *state.PanelTab, st *state.FilesPanelState, panelRev *ui.Signal[uint64]) {
	pal := theme.Reader()
	// 无项目散聊的临时工作区操作条：提供访达直达与一键转为正式项目入口。
	ui.Show(func() bool {
		_ = panelRev.Get()
		return a.currentProject() == nil && a.isChatWorkspacePath(st.RootPath)
	}, func() {
		rootDir := st.RootPath
		sid := a.currentID()
		ui.Row().Key(fmt.Sprintf("files-chat-ws-bar-%d", tab.Id)).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 10), s.Gap(6),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Card })),
			s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Icon(icons.FolderOpen).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			c := ui.Current()
			ui.Text(func() string {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Locale())), "en") {
					return "Scratch workspace"
				}
				return "临时工作区"
			}).Tooltip(rootDir).Style(
				s.FontSize(11.5), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			kit.MiniActionButton(fmt.Sprintf("files-chat-ws-reveal-%d", tab.Id), icons.ExternalLink, locales.SettingsRevealInFinder, func() {
				mygo.Shell.ShowItemInFolder(rootDir)
			})
			if a.host.PromoteChatWorkspace != nil && sid != "" {
				kit.PanelActionButton(fmt.Sprintf("files-chat-ws-promote-%d", tab.Id), func() string {
					if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Locale())), "en") {
						return "Promote to project"
					}
					return "转为项目"
				}, func() {
					a.host.PromoteChatWorkspace(sid, rootDir)
				})
			}
		})
	})

	// 范围搜索胶囊（选定了「在此文件夹中搜索」时显示，可一键清除恢复全工作区搜索）。
	ui.Show(func() bool {
		_ = panelRev.Get()
		return st.SearchScope != ""
	}, func() {
		ui.Row().Key(fmt.Sprintf("files-scope-bar-%d", tab.Id)).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Padding(4, 10), s.Gap(6),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Card })),
			s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Icon(icons.FolderOpen).Style(
				s.Width(12), s.Height(12), s.NoShrink(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
			ui.Text(func() string {
				_ = panelRev.Get()
				return locales.FilesSearchScopePrefix(filepath.Base(st.SearchScope))
			}).Tooltip(func() string {
				_ = panelRev.Get()
				return st.SearchScope
			}).Style(
				s.FontSize(11.5), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			kit.MiniActionButton(fmt.Sprintf("files-scope-clr-%d", tab.Id), icons.Close, locales.FilesFilterClear, func() {
				st.SearchScope = ""
				if st.Query != "" {
					a.runFilesSearch(st)
				}
				a.signals.Notify(kit.DomainPanel)
			})
		})
	})

	// 内联新建文件/文件夹输入条。
	ui.DynamicOn(func() uint8 {
		_ = panelRev.Get()
		if !st.CreatingFile {
			return 0
		}
		if st.CreatingDir {
			return 2
		}
		return 1
	}, func(mode uint8) {
		if mode == 0 {
			return
		}
		// 只说实际展示的那组文案：说出却未原样交给 MyGo 属性的消息会被当作构建体读语言。
		var label, placeholder string
		if mode == 2 {
			label, placeholder = locales.FilesNewFolderLabel(), locales.FilesNewFolderPlaceholder()
		} else {
			label, placeholder = locales.FilesNewPathLabel(), locales.FilesNewPathPlaceholder()
		}
		draftSig := ui.NewSignal(st.NewFileDraft)
		ui.Row().Key(fmt.Sprintf("files-create-bar-%d", tab.Id)).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 10), s.Gap(6),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Card })),
			s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			box, _ := form.TextField(form.TextFieldSpec{
				InputKey:    fmt.Sprintf("files-create-in-%d", tab.Id),
				Value:       draftSig,
				Ref:         &st.NewFileInput,
				Label:       func() string { return label },
				Placeholder: func() string { return placeholder },
				Height:      26,
				FontSize:    12.5,
				AutoFocus:   true,
				OnChange:    func(v string) { st.NewFileDraft = v },
				OnTextKey: func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEnter {
						st.NewFileDraft = k.Text()
						a.createNewFileInFilesPanel(st)
						return true
					}
					if k.Mods == 0 && k.Key == ui.KeyEscape {
						st.CreatingFile = false
						st.CreatingDir = false
						a.signals.Notify(kit.DomainPanel)
						return true
					}
					return false
				},
			})
			box.Style(s.Grow(1), s.MinWidth(0))
			kit.PanelActionButton(fmt.Sprintf("files-create-ok-%d", tab.Id), locales.CommonCreate, func() {
				a.createNewFileInFilesPanel(st)
			})
		})
	})
}
