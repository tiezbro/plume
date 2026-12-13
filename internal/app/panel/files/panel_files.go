// panel_files.go 管理文件面板树节点状态、文件系统监听与异步目录加载。
package files

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func (a *view) openFilesPanel() {
	cwd := a.currentSessionCWD()
	var extra []string
	if proj := a.currentProject(); proj != nil {
		extra = proj.ExtraFolders()
	}
	a.openFilesPanelFor(cwd, extra)
}

func (a *view) openFilesPanelFor(cwd string, extra []string) {
	a.closePanelAddMenu()
	a.panels.PanelOpen = true
	if existing := a.findPanelTabByKind(state.PanelFiles); existing != nil {
		a.dropActiveStartTab()
		a.panels.ActivePanelTabID = existing.Id
		if existing.Files == nil {
			existing.Files = &state.FilesPanelState{}
		}
		a.rebindFilesPanel(existing.Files, cwd, extra, false)
		if a.host.WindowSyncer != nil {
			a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
		}
		a.signals.Notify(kit.DomainPanel)
		return
	}
	a.panels.NextPanelTabID++
	st := &state.FilesPanelState{}
	tab := &state.PanelTab{
		Id:    a.panels.NextPanelTabID,
		Kind:  state.PanelFiles,
		Files: st,
	}
	a.insertPanelTab(tab)
	a.rebindFilesPanel(st, cwd, extra, true)
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
	}
	a.signals.Notify(kit.DomainPanel)
}

func (a *view) rebindFilesPanel(st *state.FilesPanelState, cwd string, extra []string, force bool) {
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
	same := st.RootPath == cleanCWD && slices.Equal(st.ExtraRoots, cleanExtra)
	if same && !force && len(st.Roots) > 0 {
		return
	}

	// 保留已展开目录的展开态，避免刷新或新增文件后树全部折回。
	openPaths := map[string]bool{}
	var collectOpen func(nodes []*state.FileTreeNode)
	collectOpen = func(nodes []*state.FileTreeNode) {
		for _, n := range nodes {
			if n.IsDir && n.Open {
				openPaths[n.Path] = true
			}
			if len(n.Children) > 0 {
				collectOpen(n.Children)
			}
		}
	}
	collectOpen(st.Roots)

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
	if !same {
		a.startFilesWatchers(st)
	}
	if strings.TrimSpace(st.Query) != "" {
		a.runFilesSearch(st)
	}
	a.signals.Notify(kit.DomainPanel)
}

func (a *view) startFilesWatchers(st *state.FilesPanelState) {
	st.StopWatchers()
	roots := st.AllRoots()
	if len(roots) == 0 || a.rt == nil {
		return
	}
	update := a.rt.DispatchFn()
	if update == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.WatchCancel = cancel
	st.WatchGen++
	gen := st.WatchGen

	for _, root := range roots {
		rootDir := root
		go func() {
			watcher, err := mygo.WatchFiles(ctx, rootDir, mygo.FileWatchOptions{Recursive: true})
			if err != nil {
				return
			}
			defer watcher.Close()
			var debounce *time.Timer
			trigger := func() {
				if debounce != nil {
					debounce.Stop()
				}
				debounce = time.AfterFunc(250*time.Millisecond, func() {
					update(func() {
						if st.WatchGen != gen {
							return
						}
						a.refreshFilesPanel(st)
						if a.workspace.GitStatusPath != "" && a.host.RefreshGitStatusFor != nil {
							a.host.RefreshGitStatusFor(a.workspace.GitStatusPath, true)
						}
					})
				})
			}
			for {
				events, err := watcher.Next(ctx)
				if err != nil {
					if debounce != nil {
						debounce.Stop()
					}
					return
				}
				relevant := false
				for _, ev := range events {
					if !shouldIgnoreWatchPath(ev.Path) {
						relevant = true
						break
					}
				}
				if relevant {
					trigger()
				}
			}
		}()
	}
}

func shouldIgnoreWatchPath(rel string) bool {
	if rel == "" {
		return true
	}
	slash := filepath.ToSlash(rel)
	for _, seg := range strings.Split(slash, "/") {
		switch seg {
		case ".git", "node_modules", ".DS_Store", "__pycache__":
			return true
		}
	}
	return false
}

func (a *view) refreshFilesPanel(st *state.FilesPanelState) {
	if st == nil {
		return
	}
	st.TreeGen++
	openPaths := map[string]bool{}
	var collect func(nodes []*state.FileTreeNode)
	collect = func(nodes []*state.FileTreeNode) {
		for _, n := range nodes {
			if n.IsDir && n.Open {
				openPaths[n.Path] = true
			}
			if len(n.Children) > 0 {
				collect(n.Children)
			}
		}
	}
	collect(st.Roots)
	for _, root := range st.Roots {
		a.loadFileTreeDir(st, root, openPaths)
	}
	if strings.TrimSpace(st.Query) != "" {
		a.runFilesSearch(st)
	}
	a.signals.Notify(kit.DomainPanel)
}

func (a *view) loadFileTreeDir(st *state.FilesPanelState, node *state.FileTreeNode, openPaths map[string]bool) {
	if st == nil || node == nil || !node.IsDir || a.rt == nil {
		return
	}
	update := a.rt.DispatchFn()
	if update == nil {
		return
	}
	gen := st.TreeGen
	node.Loading = true
	node.LoadErr = ""
	dirPath := node.Path
	go func() {
		entries, err := os.ReadDir(dirPath)
		var kids []*state.FileTreeNode
		if err == nil {
			for _, ent := range entries {
				name := ent.Name()
				if name == ".DS_Store" || name == ".git" {
					continue
				}
				full := filepath.Join(dirPath, name)
				isDir := ent.IsDir()
				if !isDir && ent.Type()&os.ModeSymlink != 0 {
					if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
						isDir = true
					}
				}
				kids = append(kids, &state.FileTreeNode{
					Name:  name,
					Path:  full,
					IsDir: isDir,
					Open:  openPaths != nil && openPaths[full],
				})
			}
			sort.Slice(kids, func(i, j int) bool {
				if kids[i].IsDir != kids[j].IsDir {
					return kids[i].IsDir
				}
				return strings.ToLower(kids[i].Name) < strings.ToLower(kids[j].Name)
			})
		}
		update(func() {
			if st.TreeGen != gen {
				return
			}
			node.Loading = false
			node.Loaded = true
			if err != nil {
				node.LoadErr = err.Error()
				a.signals.Notify(kit.DomainPanel)
				return
			}
			// 按路径复用已有节点指针并保留目录折叠/已加载态，防止后台刷新重建正在重命名或拖拽的列表行。
			if len(node.Children) > 0 {
				prevByPath := make(map[string]*state.FileTreeNode, len(node.Children))
				for _, prev := range node.Children {
					if prev != nil {
						prevByPath[prev.Path] = prev
					}
				}
				for i, child := range kids {
					if old, ok := prevByPath[child.Path]; ok && old.IsDir == child.IsDir {
						old.Name = child.Name
						kids[i] = old
					}
				}
			}
			node.Children = kids
			if openPaths != nil {
				for _, child := range kids {
					if child.IsDir && child.Open {
						a.loadFileTreeDir(st, child, openPaths)
					}
				}
			}
			a.signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
	}()
}

// allowedFilesRoots 返回文件树可操作白名单根目录：项目根、额外源目录与当前会话同脉 scratch 目录。
func (a *view) allowedFilesRoots(st *state.FilesPanelState) []string {
	var out []string
	seen := map[string]bool{}
	appendUnique := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		clean := filepath.Clean(raw)
		if clean == "" || clean == "." || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if st != nil {
		for _, r := range st.AllRoots() {
			appendUnique(r)
		}
	}
	if a.host.CurrentScope != nil {
		for _, dir := range a.host.CurrentScope().ScratchDirs {
			appendUnique(dir)
		}
	}
	for _, dir := range a.lineageScratchDirs() {
		appendUnique(dir)
	}
	return out
}

// lineageScratchDirs 计算当前会话及其同脉会话（父子/分叉/派生连通分量）对应的 scratch 目录列表。
func (a *view) lineageScratchDirs() []string {
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.ScratchMgr == nil {
		return nil
	}
	mgr := a.rt.Data.ScratchMgr
	sid := strings.TrimSpace(a.currentID())
	if sid == "" {
		return nil
	}
	live := a.sessions()
	if a.rt.Data.Store != nil {
		if listed, err := a.rt.Data.Store.List(context.Background()); err == nil && len(listed) > 0 {
			live = listed
		}
	}
	alive := make(map[string]bool, len(live))
	adj := make(map[string][]string, len(live))
	for _, s := range live {
		if id := strings.TrimSpace(s.ID); id != "" {
			alive[id] = true
		}
	}
	addEdge := func(u, v string) {
		u, v = strings.TrimSpace(u), strings.TrimSpace(v)
		if u == "" || v == "" || u == v || !alive[u] || !alive[v] {
			return
		}
		adj[u], adj[v] = append(adj[u], v), append(adj[v], u)
	}
	if alive[sid] {
		for _, s := range live {
			if id := strings.TrimSpace(s.ID); id != "" {
				addEdge(id, s.ParentSessionID)
				addEdge(id, s.ParentID())
				addEdge(id, s.ForkedFrom)
				addEdge(id, s.SpawnOriginID())
			}
		}
	}
	visited := map[string]bool{sid: true}
	ids := []string{sid}
	for head := 0; head < len(ids); head++ {
		for _, next := range adj[ids[head]] {
			if !visited[next] {
				visited[next] = true
				ids = append(ids, next)
			}
		}
	}
	dirs := make([]string, 0, len(ids))
	for _, id := range ids {
		if dir, err := mgr.SessionDir(id); err == nil && dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
