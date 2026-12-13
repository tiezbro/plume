// panel_files_popover.go 提供预览顶栏下拉菜单复用的精简嵌入式文件树（无 WatchFiles、无拖拽，自动展开当前文件祖先路径）。
package files

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// preparePreviewFileTree 为预览顶栏下拉文件树初始化工作区根节点并预展开当前文件祖先目录链（不启动后台 WatchFiles）。
func (a *view) preparePreviewFileTree(st *state.FilesPanelState, cwd string, extra []string, openPath string) {
	if st == nil {
		return
	}
	cleanCWD := ""
	if cwd != "" {
		cleanCWD = filepath.Clean(cwd)
	}
	cleanExtra := make([]string, 0, len(extra))
	for _, e := range extra {
		if e != "" {
			cleanExtra = append(cleanExtra, filepath.Clean(e))
		}
	}
	// 每次展开下拉文件树先停止并清空上次搜索态，防止防抖中途关闭后重开卡死在「搜索中...」或残留过期查询。
	st.StopSearch()
	st.Query, st.PrevQuery, st.SearchScope = "", "", ""
	st.SearchHits, st.Searching = nil, false
	kit.EnsureScroll(&st.SearchScroll).ScrollTo(0, 0)

	openPaths := collectAncestorDirs(cleanCWD, cleanExtra, openPath)
	same := st.RootPath == cleanCWD && slices.Equal(st.ExtraRoots, cleanExtra)
	if same && len(st.Roots) > 0 {
		// 保留已有展开态并同步展开当前文件祖先节点，递增 TreeGen 淘汰旧请求，刷新目录内容而不启动常驻监听器。
		st.TreeGen++
		var syncOpen func(nodes []*state.FileTreeNode)
		syncOpen = func(nodes []*state.FileTreeNode) {
			for _, n := range nodes {
				if n.IsDir {
					if openPaths[n.Path] {
						n.Open = true
					} else if n.Open {
						openPaths[n.Path] = true
					}
				}
				if len(n.Children) > 0 {
					syncOpen(n.Children)
				}
			}
		}
		syncOpen(st.Roots)
		for _, root := range st.Roots {
			a.loadFileTreeDir(st, root, openPaths)
		}
		a.signals.Notify(kit.DomainPanel)
		return
	}

	st.TreeGen++
	st.RootPath = cleanCWD
	st.ExtraRoots = cleanExtra
	st.Roots = nil
	for _, r := range st.AllRoots() {
		node := &state.FileTreeNode{
			Name:  filepath.Base(r),
			Path:  r,
			IsDir: true,
			Open:  true,
		}
		st.Roots = append(st.Roots, node)
		a.loadFileTreeDir(st, node, openPaths)
	}
	a.signals.Notify(kit.DomainPanel)
}

func collectAncestorDirs(cwd string, extra []string, openPath string) map[string]bool {
	out := map[string]bool{}
	cleanOpen := filepath.Clean(strings.TrimSpace(openPath))
	if cleanOpen == "" || cleanOpen == "." {
		return out
	}
	canonOpen := workspace.Canonical(cleanOpen)
	var roots []string
	if cwd != "" {
		roots = append(roots, cwd)
	}
	roots = append(roots, extra...)
	for _, root := range roots {
		rel, ok := relInsideRoot(root, cleanOpen, canonOpen)
		if !ok || rel == "." {
			continue
		}
		out[root] = true
		cur := root
		parts := strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/")
		for _, seg := range parts {
			if seg == "" || seg == "." {
				continue
			}
			cur = filepath.Join(cur, seg)
			out[cur] = true
		}
	}
	return out
}

func relInsideRoot(root, cleanPath, canonPath string) (string, bool) {
	if rel, err := filepath.Rel(root, cleanPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, true
	}
	canonRoot := workspace.Canonical(root)
	if canonRoot != "" && canonPath != "" {
		if rel, err := filepath.Rel(canonRoot, canonPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel, true
		}
	}
	return "", false
}

// buildPreviewFileTree 渲染预览顶栏下拉 Popover 内的紧凑文件树（顶部搜索已由 PopoverSpec.Header 承载，此处独占唯一滚动区）。
func (a *view) buildPreviewFileTree(keyPrefix string, st *state.FilesPanelState, openPath string, onPick func(path string)) {
	if st == nil {
		return
	}
	c := ui.Current()
	pal := theme.Reader()
	panelRev := a.signals.Signal(kit.DomainPanel)

	syncSearchQuery := func() {
		if st.Query != st.PrevQuery {
			st.PrevQuery = st.Query
			a.runFilesSearch(st)
		}
	}
	if st.Query != st.PrevQuery {
		c.Post(syncSearchQuery)
	}
	firstWatch := true
	ui.Watch(panelRev.Get, func(_, _ uint64) {
		if firstWatch {
			firstWatch = false
			return
		}
		syncSearchQuery()
	})

	cleanOpen := ""
	openBase := ""
	if strings.TrimSpace(openPath) != "" {
		cleanOpen = filepath.Clean(openPath)
		openBase = filepath.Base(cleanOpen)
	}
	var canonOpen string
	var canonOpenReady bool
	isSameOpenPath := func(candidate string) bool {
		if cleanOpen == "" {
			return false
		}
		cc := filepath.Clean(candidate)
		if cc == cleanOpen {
			return true
		}
		// 文件名不同立即短路，避免在每帧虚拟列表渲染热路径上对无关行调用 EvalSymlinks。
		if filepath.Base(cc) != openBase {
			return false
		}
		if !canonOpenReady {
			canonOpenReady = true
			canonOpen = workspace.Canonical(cleanOpen)
		}
		return canonOpen != "" && workspace.Canonical(cc) == canonOpen
	}

	ui.Column().Key(keyPrefix+"-root").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.DynamicOn(func() bool {
			_ = panelRev.Get()
			return strings.TrimSpace(st.Query) != ""
		}, func(inSearch bool) {
			if inSearch {
				a.buildEmbeddedFileSearchResults(keyPrefix, st, panelRev, isSameOpenPath, onPick)
				return
			}

			rowsMemo := ui.NewMemoFunc(func() []FlatFileRow {
				_ = panelRev.Get()
				rows, needLoad := collectFlatTreeRows(st, locales.In(c.Locale()), true)
				if len(needLoad) > 0 {
					c.Post(func() {
						for _, dir := range needLoad {
							if dir.Open && !dir.Loaded && !dir.Loading {
								a.loadFileTreeDir(st, dir, nil)
							}
						}
					})
				}
				return rows
			}, slices.Equal)

			scrollSt := kit.EnsureScroll(&st.TreeScroll)
			popTreeWrap := ui.Box().Key(keyPrefix+"-tree-wrap").Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
			)
			popTreeWrap.Children(func() {
				listEl := ui.List(rowsMemo, func(r FlatFileRow) string { return r.Key }, func(r FlatFileRow, _ ui.ListRow) {
					switch r.Kind {
					case flatFileLoading:
						ui.Text(r.Text).Style(s.FontSize(11.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.Padding(2, 8, 2, 24+14*float32(r.Depth)))
						return
					case flatFileErr:
						ui.Text(r.Text).Style(s.FontSize(11.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })), s.Padding(2, 8, 2, 24+14*float32(r.Depth)))
						return
					}
					n := r.Node
					multiRoot := len(st.Roots) > 1
					isCurrent := !n.IsDir && isSameOpenPath(n.Path)
					isOpen := func() bool {
						_ = panelRev.Get()
						return n.Open
					}
					var expandedFn func() bool
					if n.IsDir {
						expandedFn = isOpen
					}
					action.RowSurface(primitive.ClickableBoxSpec{
						Key:      keyPrefix + "-n-" + n.Path,
						Role:     ui.RoleTreeItem,
						Label:    func() string { return n.Name },
						Tone:     primitive.ToneBare,
						Height:   26,
						Padding:  s.Padding(0, 6, 0, 8+14*float32(r.Depth)),
						Expanded: expandedFn,
						ExtraStyle: []s.Attr{
							theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
								baseBg := s.Transparent
								if isCurrent {
									baseBg = cur.CardHover
								} else if multiRoot && r.IsRoot {
									baseBg = cur.Card.Alpha(0.75)
								}
								return s.Of(
									s.Radius(cur.RSM),
									s.Background(baseBg),
									s.Hover(s.Background(cur.CardHover.Alpha(0.65))),
									s.FocusVisible(s.Background(cur.CardHover.Alpha(0.65))),
									theme.HoverAttr(cur.Animating),
								)
							}),
						},
						OnClick: func() {
							if n.IsDir {
								n.Open = !n.Open
								if n.Open && !n.Loaded && !n.Loading {
									a.loadFileTreeDir(st, n, nil)
								}
								a.signals.Notify(kit.DomainPanel)
								return
							}
							if onPick != nil {
								onPick(n.Path)
							}
						},
						Children: func(primitive.InteractiveState) {
							ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
								if n.IsDir {
									anim.RotatingChevron(isOpen, 11, theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint }), 0, false)
									ui.Icon(func() *ui.SVG {
										_ = panelRev.Get()
										return icons.FileLookFor(n.Name, true, n.Open).Icon
									}).Style(
										s.Width(13.5), s.Height(13.5), s.NoShrink(true),
										s.TextColor(func() s.Color {
											_ = panelRev.Get()
											return icons.FileLookFor(n.Name, true, n.Open).Color(pal.Get().DarkMix)
										}),
									)
								} else {
									ui.Box().Style(s.Width(11), s.NoShrink(true))
									look := icons.FileLookFor(n.Name, false, false)
									ui.Icon(look.Icon).Style(
										s.Width(13.5), s.Height(13.5), s.NoShrink(true),
										s.TextColor(func() s.Color { return look.Color(pal.Get().DarkMix) }),
									)
								}
								isDot := strings.HasPrefix(n.Name, ".")
								nameAttrs := []s.Attr{
									s.FontSize(12.5), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
									s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
										if isDot {
											return cur.InkMuted
										}
										return cur.Ink
									})),
								}
								if isCurrent || (multiRoot && r.IsRoot) {
									nameAttrs = append(nameAttrs, s.FontWeight(theme.WeightMedium))
								}
								ui.Text(n.Name).Style(nameAttrs...)
							})
						},
					})
				})
				listEl.Key(keyPrefix + "-list")
				listEl.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(4, 6, 8, 6), s.Gap(1))
				listEl.TrackScroll(scrollSt).Scrollbars(false).Role(ui.RoleTree)
				layout.AttachNativeListPhysics(keyPrefix+"-list", popTreeWrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				})
			})
		})
	})
}

func (a *view) buildEmbeddedFileSearchResults(
	keyPrefix string,
	st *state.FilesPanelState,
	panelRev *ui.Signal[uint64],
	isSameOpenPath func(string) bool,
	onPick func(path string),
) {
	pal := theme.Reader()
	modeFn := func() searchViewMode {
		_ = panelRev.Get()
		if st.Searching {
			return searchModeSearching
		}
		if len(st.SearchHits) == 0 {
			return searchModeEmpty
		}
		return searchModeHits
	}

	ui.DynamicOn(modeFn, func(mode searchViewMode) {
		switch mode {
		case searchModeSearching:
			ui.Box().Key(keyPrefix+"-searching").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(8)).Children(func() {
				ui.Text(locales.FilesSearching).Style(s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.Padding(8, 6))
			})
		case searchModeEmpty:
			ui.Box().Key(keyPrefix+"-nomatch").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(8)).Children(func() {
				ui.Text(locales.FilesNoMatch).Style(s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.Padding(8, 6))
			})
		case searchModeHits:
			hitsMemo := ui.NewMemoFunc(func() []state.FileSearchHit {
				_ = panelRev.Get()
				return st.SearchHits
			}, slices.Equal)
			scrollSt := kit.EnsureScroll(&st.SearchScroll)
			popSearchWrap := ui.Box().Key(keyPrefix+"-search-wrap").Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
			)
			popSearchWrap.Children(func() {
				listEl := ui.List(hitsMemo, func(hit state.FileSearchHit) string { return hit.Path }, func(hit state.FileSearchHit, _ ui.ListRow) {
					same := isSameOpenPath(hit.Path)
					action.RowSurface(primitive.ClickableBoxSpec{
						Key:     fmt.Sprintf("%s-hit-%s", keyPrefix, hit.Path),
						Label:   func() string { return hit.Rel },
						Tone:    primitive.ToneBare,
						Height:  26,
						Padding: s.Padding(0, 8),
						ExtraStyle: []s.Attr{
							theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
								baseBg := s.Transparent
								if same {
									baseBg = cur.CardHover
								}
								return s.Of(
									s.Radius(cur.RSM),
									s.Background(baseBg),
									s.Hover(s.Background(cur.CardHover.Alpha(0.7))),
									theme.HoverAttr(cur.Animating),
								)
							}),
						},
						OnClick: func() {
							if onPick != nil {
								onPick(hit.Path)
							}
						},
						Children: func(primitive.InteractiveState) {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								look := icons.FileLookFor(hit.Rel, false, false)
								ui.Icon(look.Icon).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(func() s.Color { return look.Color(pal.Get().DarkMix) }))
								ui.Text(hit.Rel).Style(
									s.FontSize(12.5),
									s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
									s.SingleLine(true), s.Grow(1), s.MinWidth(0),
								)
							})
						},
					})
				})
				listEl.Key(keyPrefix + "-search-list")
				listEl.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(4, 6, 8, 6), s.Gap(1))
				listEl.TrackScroll(scrollSt).Scrollbars(false)
				layout.AttachNativeListPhysics(keyPrefix+"-search-list", popSearchWrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				})
			})
		}
	})
}
