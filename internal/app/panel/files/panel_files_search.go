// panel_files_search.go 实现工作区文件名实时检索与在面板内新建文件。
package files

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) runFilesSearch(st *state.FilesPanelState) {
	q := strings.ToLower(strings.TrimSpace(st.Query))
	st.SearchGen++
	gen := st.SearchGen
	st.StopSearch()
	if q == "" {
		st.Searching = false
		st.SearchHits = nil
		a.signals.Notify(kit.DomainPanel)
		return
	}
	roots := a.allowedFilesRoots(st)
	if st.SearchScope != "" && workspace.IsWithinRoots(roots, st.SearchScope) {
		roots = []string{filepath.Clean(st.SearchScope)}
	}
	if len(roots) == 0 {
		st.Searching = false
		st.SearchHits = nil
		a.signals.Notify(kit.DomainPanel)
		return
	}
	if a.rt == nil {
		st.Searching = false
		a.signals.Notify(kit.DomainPanel)
		return
	}
	update := a.rt.DispatchFn()
	if update == nil {
		st.Searching = false
		a.signals.Notify(kit.DomainPanel)
		return
	}
	st.Searching = true
	a.signals.Notify(kit.DomainPanel)
	ctx, cancel := context.WithCancel(context.Background())
	st.SearchCancel = cancel
	// 80ms 防抖 + context 取消旧搜索，大仓库快速打字不堆积并发全量 WalkDir。
	st.SearchTimer = time.AfterFunc(80*time.Millisecond, func() {
		if ctx.Err() != nil {
			return
		}
		const maxHits = 200
		var hits []state.FileSearchHit
		multiRoot := len(roots) > 1
		for _, root := range roots {
			if ctx.Err() != nil {
				return
			}
			base := filepath.Base(root)
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return fs.SkipAll
				}
				if err != nil {
					return nil
				}
				if len(hits) >= maxHits {
					return fs.SkipAll
				}
				name := d.Name()
				if d.IsDir() {
					switch name {
					case ".git", "node_modules", "dist", "build", ".next", "__pycache__", ".venv", "vendor":
						if p != root {
							return filepath.SkipDir
						}
					}
					return nil
				}
				if name == ".DS_Store" {
					return nil
				}
				rel, err := filepath.Rel(root, p)
				if err != nil {
					rel = name
				}
				display := filepath.ToSlash(rel)
				if multiRoot {
					display = base + "/" + display
				}
				if strings.Contains(strings.ToLower(display), q) {
					hits = append(hits, state.FileSearchHit{Rel: display, Path: p})
				}
				return nil
			})
		}
		if ctx.Err() != nil {
			return
		}
		update(func() {
			if st.SearchGen != gen {
				return
			}
			st.Searching = false
			st.SearchHits = hits
			a.signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
	})
}

func (a *view) createNewFileInFilesPanel(st *state.FilesPanelState) {
	if st == nil || (st.RootPath == "" && st.CreateBaseDir == "") {
		return
	}
	rel := strings.TrimSpace(st.NewFileDraft)
	if rel == "" {
		st.CreatingFile = false
		st.CreatingDir = false
		a.signals.Notify(kit.DomainPanel)
		return
	}
	baseDir := st.CreateBaseDir
	if baseDir == "" {
		baseDir = st.RootPath
	}
	target := rel
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseDir, filepath.FromSlash(rel))
	}
	// 用规范路径校验全部源目录及同脉 scratch 真实边界（穿透符号链接），禁止把任何源根目录当作文件创建。
	roots := a.allowedFilesRoots(st)
	cleanTarget := workspace.Canonical(target)
	if !workspace.IsWithinRoots(roots, cleanTarget) || workspace.IsProtectedRoot(roots, cleanTarget) {
		a.pushToast(ui.Toast{Title: locales.FilesOutsideProjectToast(), Type: "error"})
		return
	}
	if st.CreatingDir {
		if err := os.MkdirAll(cleanTarget, 0o755); err != nil {
			a.pushToast(ui.Toast{Title: locales.FilesCreateDirFailedToast(err.Error()), Type: "error"})
			return
		}
		st.CreatingFile = false
		st.CreatingDir = false
		st.CreateBaseDir = ""
		st.NewFileDraft = ""
		st.SelectedPath = cleanTarget
		a.refreshFilesPanel(st)
		return
	}
	if err := os.MkdirAll(filepath.Dir(cleanTarget), 0o755); err != nil {
		a.pushToast(ui.Toast{Title: locales.FilesCreateDirFailedToast(err.Error()), Type: "error"})
		return
	}
	if info, err := os.Stat(cleanTarget); err == nil {
		if info.IsDir() {
			a.pushToast(ui.Toast{Title: locales.FilesIsDirectoryError(), Type: "error"})
			return
		}
		a.pushToast(ui.Toast{Title: locales.FilesAlreadyExistsToast()})
		st.CreatingFile = false
		st.CreatingDir = false
		st.CreateBaseDir = ""
		st.NewFileDraft = ""
		a.signals.Notify(kit.DomainPanel)
		if a.host.OpenFilePreview != nil {
			a.host.OpenFilePreview(cleanTarget)
		}
		return
	}
	if err := os.WriteFile(cleanTarget, nil, 0o644); err != nil {
		a.pushToast(ui.Toast{Title: locales.FilesCreateFailedToast(err.Error()), Type: "error"})
		return
	}
	st.CreatingFile = false
	st.CreatingDir = false
	st.CreateBaseDir = ""
	st.NewFileDraft = ""
	st.SelectedPath = cleanTarget
	a.refreshFilesPanel(st)
	if a.host.OpenFilePreview != nil {
		a.host.OpenFilePreview(cleanTarget)
	}
}

func (a *view) selectedFilesBaseDir(st *state.FilesPanelState) string {
	if st == nil {
		return ""
	}
	if st.SelectedPath != "" {
		if n := findFileTreeNode(st.Roots, st.SelectedPath); n != nil {
			if n.IsDir {
				return n.Path
			}
			return filepath.Dir(n.Path)
		}
	}
	return st.RootPath
}

func findFileTreeNode(nodes []*state.FileTreeNode, path string) *state.FileTreeNode {
	for _, n := range nodes {
		if n.Path == path {
			return n
		}
		if len(n.Children) > 0 {
			if hit := findFileTreeNode(n.Children, path); hit != nil {
				return hit
			}
		}
	}
	return nil
}

type searchViewMode uint8

const (
	searchModeSearching searchViewMode = iota
	searchModeEmpty
	searchModeHits
)

func (a *view) buildFilesSearchResults(tab *state.PanelTab, st *state.FilesPanelState, panelRev *ui.Signal[uint64]) {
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
			ui.Box().Key(fmt.Sprintf("files-searching-%d", tab.Id)).Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(6, 6, 12, 6),
			).Children(func() {
				ui.Text(locales.FilesSearching).Style(
					s.FontSize(12.5), s.Padding(12, 8),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
		case searchModeEmpty:
			ui.Box().Key(fmt.Sprintf("files-nomatch-%d", tab.Id)).Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(6, 6, 12, 6),
			).Children(func() {
				ui.Text(locales.FilesNoMatch).Style(
					s.FontSize(12.5), s.Padding(12, 8),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
		case searchModeHits:
			hitsMemo := ui.NewMemoFunc(func() []state.FileSearchHit {
				_ = panelRev.Get()
				return st.SearchHits
			}, slices.Equal)
			scrollSt := kit.EnsureScroll(&st.SearchScroll)
			searchWrap := ui.Box().Key(fmt.Sprintf("files-search-wrap-%d", tab.Id)).Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
			)
			searchWrap.Children(func() {
				listEl := ui.List(hitsMemo, func(hit state.FileSearchHit) string { return hit.Path }, func(hit state.FileSearchHit, _ ui.ListRow) {
					action.RowSurface(primitive.ClickableBoxSpec{
						Key:     fmt.Sprintf("fhit-%d-%s", tab.Id, hit.Path),
						Label:   func() string { return hit.Rel },
						Tone:    primitive.ToneBare,
						Height:  28,
						Padding: s.Padding(0, 8),
						ExtraStyle: []s.Attr{
							s.Dynamic(func() s.Attr {
								_ = panelRev.Get()
								cur := pal.Get()
								bg := s.Transparent
								if st.SelectedPath == hit.Path {
									bg = cur.CardHover
								}
								return s.Of(
									s.Radius(cur.RSM),
									s.Background(bg),
									s.Hover(s.Background(cur.CardHover.Alpha(0.7))),
									theme.HoverAttr(cur.Animating),
								)
							}),
						},
						OnClick: func() {
							st.SelectedPath = hit.Path
							a.signals.Notify(kit.DomainPanel)
							if a.host.OpenFilePreview != nil {
								a.host.OpenFilePreview(hit.Path)
							}
						},
						Children: func(primitive.InteractiveState) {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								look := icons.FileLookFor(hit.Rel, false, false)
								ui.Icon(look.Icon).Style(
									s.Width(13), s.Height(13), s.NoShrink(true),
									s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return look.Color(cur.DarkMix) })),
								)
								ui.Text(hit.Rel).Style(
									s.FontSize(12.5), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
									s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
								)
							})
						},
					})
				})
				listEl.Key(fmt.Sprintf("files-search-list-%d", tab.Id))
				listEl.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6, 6, 12, 6), s.Gap(2))
				listEl.TrackScroll(scrollSt).Scrollbars(false)
				st.SearchScrollTo = func(i int) { listEl.ScrollTo(i, s.Center) }
				ui.OnCleanup(func() { st.SearchScrollTo = nil })
				layout.AttachNativeListPhysics(fmt.Sprintf("files-search-list-%d", tab.Id), searchWrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				})
			})
		}
	})
}
