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

	statewf "plume/internal/app/state/workflow"
)

func (a *view) openFilesPanel() {
	cwd := a.app.CurrentSessionCWD()
	var extra []string
	if proj := a.app.CurrentProject(); proj != nil {
		extra = proj.ExtraFolders()
	}
	a.openFilesPanelFor(cwd, extra)
}

func (a *view) openFilesPanelFor(cwd string, extra []string) {
	a.closePanelAddMenu()

	var (
		ref statewf.PanelTabRef
		ok  bool
	)
	if a.host.EnsureFilesTab != nil {
		ref, ok = a.host.EnsureFilesTab()
		if !ok || !ref.Valid() {
			a.notifyPanel()
			return
		}
	} else {
		sid := a.app.CurrentID
		if existing := a.host.findLocalTabForSession(sid); existing != nil {
			ref = statewf.PanelTabRef{
				ID:    existing.ID,
				Kind:  "files",
				Owner: existing.Owner,
			}
		} else {
			ref = a.host.allocLocalTabRef(sid)
		}
	}

	st, created := a.host.ensureTab(ref)
	if owner := ref.Owner.Normalized(); owner != (statewf.PanelOwnerKey{}) {
		st.Owner = owner
	}
	st.Visible = true
	st.WatchPaused = false
	a.rebindFilesPanel(st, cwd, extra, created)
	a.notifyPersist(ref.ID)
	a.notifyPanel()
}

func (a *view) rebindFilesPanel(st *TabState, cwd string, extra []string, force bool) {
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
	var collectOpen func(nodes []*FileTreeNode)
	collectOpen = func(nodes []*FileTreeNode) {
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
		node := &FileTreeNode{
			Name:  filepath.Base(r),
			Path:  r,
			IsDir: true,
			Open:  true,
		}
		st.Roots = append(st.Roots, node)
		a.loadFileTreeDir(st, node, openPaths)
	}
	if !same {
		if st.WatchPaused {
			// 面板处于隐藏暂停态时仅停旧监听，等待 SetVisible(true) 恢复。
			st.StopWatchers()
		} else {
			a.startFilesWatchers(st)
		}
	}
	if strings.TrimSpace(st.Query) != "" {
		a.runFilesSearch(st)
	}
	a.notifyPanel()
}

func (a *view) startFilesWatchers(st *TabState) {
	st.StopWatchers()
	roots := st.AllRoots()
	if len(roots) == 0 || a.app.RT == nil {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.watchCtx = ctx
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
						a.onWatchedDirChanged(st, gen, rootDir)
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

func (a *view) onWatchedDirChanged(st *TabState, gen int, rootDir string) {
	if st == nil || st.WatchGen != gen {
		return
	}
	a.refreshFilesPanel(st)
	if a.host.RefreshGitStatusFor == nil {
		return
	}
	// 因为文件面板可能独立于当前激活会话绑定其他项目目录，所以只刷新被监听目录而非 CurrentSessionCWD。
	targetDir := strings.TrimSpace(rootDir)
	if targetDir == "" {
		targetDir = strings.TrimSpace(st.RootPath)
	}
	if targetDir != "" {
		a.host.RefreshGitStatusFor(targetDir, true)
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

func (a *view) refreshFilesPanel(st *TabState) {
	if st == nil {
		return
	}
	st.TreeGen++
	openPaths := map[string]bool{}
	var collect func(nodes []*FileTreeNode)
	collect = func(nodes []*FileTreeNode) {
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
	a.notifyPanel()
}

func (a *view) loadFileTreeDir(st *TabState, node *FileTreeNode, openPaths map[string]bool) {
	if st == nil || node == nil || !node.IsDir || a.app.RT == nil {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	gen := st.TreeGen
	node.Loading = true
	node.LoadErr = ""
	dirPath := node.Path
	go func() {
		entries, err := os.ReadDir(dirPath)
		var kids []*FileTreeNode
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
				kids = append(kids, &FileTreeNode{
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
				a.notifyPanel()
				return
			}
			// 按路径复用已有节点指针并保留目录折叠/已加载态，防止后台刷新重建正在重命名或拖拽的列表行。
			if len(node.Children) > 0 {
				prevByPath := make(map[string]*FileTreeNode, len(node.Children))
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
			a.notifyPanel()
			a.notifyPopoutWindows()
		})
	}()
}

// allowedFilesRoots 返回文件树可操作白名单根目录：项目根、额外源目录与归属会话同脉 scratch 目录。
func (a *view) allowedFilesRoots(st *TabState) []string {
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
	for _, dir := range a.lineageScratchDirs(st) {
		appendUnique(dir)
	}
	return out
}

// lineageScratchDirs 计算目标会话及其同脉会话（父子/分叉/派生连通分量）对应的 scratch 目录列表。
func (a *view) lineageScratchDirs(st *TabState) []string {
	if a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.ScratchMgr == nil {
		return nil
	}
	mgr := a.app.RT.Data.ScratchMgr
	sid := strings.TrimSpace(a.ownerSessionID(st))
	if sid == "" {
		return nil
	}
	live := a.app.Sessions
	if a.app.RT.Data.Store != nil {
		if listed, err := a.app.RT.Data.Store.List(context.Background()); err == nil && len(listed) > 0 {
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
