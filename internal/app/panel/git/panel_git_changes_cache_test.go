// panel_git_changes_cache_test.go 回归验证 Git 改动视图派生缓存内聚于 TabState、复用与失效条件及 Leaf.Dispose 清理。
package git

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/theme"
)

func TestGitChangesCacheReuseInvalidateAndDispose(t *testing.T) {
	stA := &TabState{
		Cwd:       "/repo-a",
		StatusRev: 2,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   "/repo-a",
			Changes: []gitutil.FileChange{
				{Path: "pkg/a.go", Index: 'M', Staged: true, StagedAdded: 3, StagedRemoved: 1},
				{Path: "pkg/b.go", WorkTree: 'M', Unstaged: true, UnstagedAdded: 5, UnstagedRemoved: 2},
			},
		},
	}
	stB := &TabState{
		Cwd:       "/repo-a",
		StatusRev: 2,
		Status:    stA.Status,
	}
	h := &Host{}
	h.setTabState(11, stA)
	h.setTabState(12, stB)
	a := &state.App{}
	v := newView(a, h)

	// 1. 首次计算落入 stA.changesCache，同 StatusRev + 同 Cwd 下再次读取直接复用不重算。
	c1, _, _ := v.ensureGitChangesCache(stA)
	if c1 != &stA.changesCache {
		t.Fatal("期望缓存直接内聚保存在 TabState.changesCache 中")
	}
	if len(c1.stagedItems) != 1 || c1.stagedAdded != 3 || c1.stagedRemoved != 1 {
		t.Fatalf("staged 缓存统计异常：%+v", c1)
	}
	if len(c1.unstagedItems) != 1 || c1.unstagedAdded != 5 || c1.unstagedRemoved != 2 {
		t.Fatalf("unstaged 缓存统计异常：%+v", c1)
	}
	c1.stagedTree = gitutil.BuildCompactTree(c1.stagedItems)
	c1.unstagedTree = gitutil.BuildCompactTree(c1.unstagedItems)
	prevStagedItemPtr := &c1.stagedItems[0]
	prevUnstagedItemPtr := &c1.unstagedItems[0]
	prevStagedTree := c1.stagedTree
	prevUnstagedTree := c1.unstagedTree

	c2, _, _ := v.ensureGitChangesCache(stA)
	if c2 != c1 || &c2.stagedItems[0] != prevStagedItemPtr || &c2.unstagedItems[0] != prevUnstagedItemPtr {
		t.Fatal("同 StatusRev 与同 Cwd 下应复用已派生缓存切片，不应重算")
	}
	if c2.stagedTree != prevStagedTree || c2.unstagedTree != prevUnstagedTree {
		t.Fatal("同 StatusRev 与同 Cwd 下应保留已构建目录树缓存")
	}

	// 2. 仅 Cwd 变化时（即便 StatusRev 与文件数不变）必须失效重建并清空目录树。
	stA.Cwd = "/repo-b"
	c3, _, _ := v.ensureGitChangesCache(stA)
	if c3.cwd != "/repo-b" || c3.stagedTree != nil || c3.unstagedTree != nil {
		t.Fatalf("Cwd 变更后应重建缓存并清空目录树：cwd=%q stagedTree=%v unstagedTree=%v", c3.cwd, c3.stagedTree, c3.unstagedTree)
	}
	if &c3.stagedItems[0] == prevStagedItemPtr {
		t.Fatal("Cwd 变更后应重新派生 stagedItems")
	}

	// 3. 仅 StatusRev 变化时必须失效重建并清空目录树。
	c3.stagedTree = gitutil.BuildCompactTree(c3.stagedItems)
	c3.unstagedTree = gitutil.BuildCompactTree(c3.unstagedItems)
	stA.StatusRev = 3
	c4, _, _ := v.ensureGitChangesCache(stA)
	if c4.rev != 3 || c4.stagedTree != nil || c4.unstagedTree != nil {
		t.Fatalf("StatusRev 变更后应重建缓存并清空目录树：rev=%d stagedTree=%v unstagedTree=%v", c4.rev, c4.stagedTree, c4.unstagedTree)
	}

	// 4. Leaf.Dispose 精确清空目标 tabID 并重置其 changesCache，不影响其它 tab。
	v.ensureGitChangesCache(stB)
	leaf := NewLeaf(a, h)
	leaf.Dispose(999)
	leaf.Dispose(11)
	if h.tabState(11) != nil {
		t.Fatal("Dispose(11) 后 Host 不应残留 tabID=11")
	}
	if len(stA.changesCache.stagedItems) != 0 || len(stA.changesCache.unstagedItems) != 0 {
		t.Fatal("Dispose(11) 应同步重置原 TabState.changesCache")
	}
	if h.tabState(12) == nil || len(stB.changesCache.stagedItems) != 1 {
		t.Fatal("Dispose(11) 不应误删其它 tab 的状态与缓存")
	}
}

func TestGitChangesCacheNilStateSafe(t *testing.T) {
	v := newView(&state.App{}, &Host{})
	cache, staged, unstaged := v.ensureGitChangesCache(nil)
	if cache == nil || len(staged) != 0 || len(unstaged) != 0 {
		t.Fatalf("nil TabState 下应安全返回空临时缓存，got=%+v", cache)
	}
}

func TestGitChangesTreeViewUsesTabCacheAndDisposesCleanly(t *testing.T) {
	repoRoot := t.TempDir()
	st := &TabState{
		Cwd:       repoRoot,
		StatusRev: 4,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   repoRoot,
			Branch: "main",
			Changes: []gitutil.FileChange{
				{Path: "dir/staged.go", Index: 'A', Staged: true, StagedAdded: 4},
				{Path: "dir/unstaged.go", WorkTree: 'M', Unstaged: true, UnstagedAdded: 2, UnstagedRemoved: 1},
			},
		},
	}
	st.EnsureMaps()
	a := &state.App{Prefs: state.Preferences{DiffTreeView: true}}
	h := &Host{
		PlumeEditorTheme: func(_ theme.Palette, bg s.Color) *editor.Theme { return &editor.Theme{Background: bg} },
	}
	h.setTabState(27, st)
	ref := statewf.PanelTabRef{ID: 27, Kind: string(state.PanelGit)}
	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))

	tt := ui.NewTesterWith(func() {
		theme.Bind(palSig)
		BuildGitPane(a, h, ref)
	}, 720, 560, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	assertP6ReactiveClean(t, tt)

	if st.changesCache.stagedTree == nil || st.changesCache.unstagedTree == nil {
		t.Fatalf("树形视图渲染后应在 TabState.changesCache 中缓存两棵目录树，got=%+v", st.changesCache)
	}
	NewLeaf(a, h).Dispose(27)
	if h.tabState(27) != nil || st.changesCache.stagedTree != nil || st.changesCache.unstagedTree != nil {
		t.Fatal("Dispose(27) 后应清空 TabState 及目录树缓存")
	}
}

func TestGitGraphCachePerTabReuseInvalidateAndDispose(t *testing.T) {
	commits := []gitutil.CommitEntry{
		{SHA: "aaaa1111", ShortSHA: "aaaa111", Subject: "feat: head", Parents: []string{"bbbb2222"}},
		{SHA: "bbbb2222", ShortSHA: "bbbb222", Subject: "chore: root"},
	}
	stA := &TabState{
		Cwd:           "/repo-graph",
		View:          ViewHistory,
		HistoryLoaded: true,
		CommitsRev:    1,
		Commits:       commits,
	}
	stB := &TabState{
		Cwd:           "/repo-graph",
		View:          ViewHistory,
		HistoryLoaded: true,
		CommitsRev:    1,
		Commits:       commits,
	}
	h := &Host{}
	h.setTabState(41, stA)
	h.setTabState(42, stB)
	a := &state.App{}
	v := newView(a, h)

	// 1. 首次构建写入 stA.changesCache.graph* 槽位，同版本复读直接命中同一底层切片。
	rows1, widths1 := v.ensureGitGraphCache(stA)
	if len(rows1) != 2 || len(widths1) != 2 {
		t.Fatalf("期望生成 2 行提交图布局，got rows=%d widths=%d", len(rows1), len(widths1))
	}
	if stA.changesCache.graphRev != 1 || stA.changesCache.graphCount != 2 || stA.changesCache.graphHeadSHA != "aaaa1111" {
		t.Fatalf("TabState.changesCache graph 元数据异常：%+v", stA.changesCache)
	}
	prevRowPtr := &rows1[0]
	prevWidthPtr := &widths1[0]

	rows2, widths2 := v.ensureGitGraphCache(stA)
	if &rows2[0] != prevRowPtr || &widths2[0] != prevWidthPtr {
		t.Fatal("CommitsRev/数量/headSHA 未变时应直接复用已缓存提交图切片")
	}

	// 2. headSHA 变化或 CommitsRev 递增时触发失效重算。
	stA.Commits = []gitutil.CommitEntry{
		{SHA: "cccc3333", ShortSHA: "cccc333", Subject: "fix: new head", Parents: []string{"aaaa1111"}},
		{SHA: "aaaa1111", ShortSHA: "aaaa111", Subject: "feat: head"},
	}
	rows3, _ := v.ensureGitGraphCache(stA)
	if &rows3[0] == prevRowPtr || stA.changesCache.graphHeadSHA != "cccc3333" {
		t.Fatal("headSHA 变化后应重建提交图缓存")
	}

	prevRow3Ptr := &rows3[0]
	stA.CommitsRev = 2
	rows4, _ := v.ensureGitGraphCache(stA)
	if &rows4[0] == prevRow3Ptr || stA.changesCache.graphRev != 2 {
		t.Fatal("CommitsRev 递增后应重建提交图缓存")
	}

	// 3. Dispose 同步释放目标 tab 的提交图缓存且不影响其它 tab。
	v.ensureGitGraphCache(stB)
	NewLeaf(a, h).Dispose(41)
	if h.tabState(41) != nil || len(stA.changesCache.graphRows) != 0 {
		t.Fatal("Dispose(41) 应释放提交图与改动联合缓存")
	}
	if stBLoaded := h.tabState(42); stBLoaded == nil || len(stBLoaded.changesCache.graphRows) != 2 {
		t.Fatalf("Dispose(41) 不应影响 tabID=42 的提交图缓存：%+v", stBLoaded)
	}
}
