// panel_git_changes_cache_test.go 回归验证 Git 改动视图派生缓存按 tab.Id 归属 Host、复用与失效条件及 DisposeTabCache 清理。
package git

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/theme"
)

func TestGitChangesCacheReuseInvalidateAndDispose(t *testing.T) {
	st := &state.GitPanelState{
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
	h := &Host{}
	v := &view{App: &state.App{}, host: h}
	tabA := &state.PanelTab{Id: 11, Kind: state.PanelGit, Git: st}
	tabB := &state.PanelTab{Id: 12, Kind: state.PanelGit, Git: st}

	// 1. 首次计算落入 h.changesCaches[11]，同 StatusRev + 同 Cwd 下再次读取直接复用不重算。
	c1, _, _ := v.ensureGitChangesCache(tabA, st)
	if h.changesCaches[11] != c1 {
		t.Fatalf("期望缓存按 tab.Id=11 登记在 Host.changesCaches 中")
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

	c2, _, _ := v.ensureGitChangesCache(tabA, st)
	if c2 != c1 || &c2.stagedItems[0] != prevStagedItemPtr || &c2.unstagedItems[0] != prevUnstagedItemPtr {
		t.Fatal("同 StatusRev 与同 Cwd 下应复用已派生缓存切片，不应重算")
	}
	if c2.stagedTree != prevStagedTree || c2.unstagedTree != prevUnstagedTree {
		t.Fatal("同 StatusRev 与同 Cwd 下应保留已构建目录树缓存")
	}

	// 2. 仅 Cwd 变化时（即便 StatusRev 与文件数不变）必须失效重建并清空目录树。
	st.Cwd = "/repo-b"
	c3, _, _ := v.ensureGitChangesCache(tabA, st)
	if c3.cwd != "/repo-b" || c3.stagedTree != nil || c3.unstagedTree != nil {
		t.Fatalf("Cwd 变更后应重建缓存并清空目录树：cwd=%q stagedTree=%v unstagedTree=%v", c3.cwd, c3.stagedTree, c3.unstagedTree)
	}
	if &c3.stagedItems[0] == prevStagedItemPtr {
		t.Fatal("Cwd 变更后应重新派生 stagedItems")
	}

	// 3. 仅 StatusRev 变化时必须失效重建并清空目录树。
	c3.stagedTree = gitutil.BuildCompactTree(c3.stagedItems)
	c3.unstagedTree = gitutil.BuildCompactTree(c3.unstagedItems)
	st.StatusRev = 3
	c4, _, _ := v.ensureGitChangesCache(tabA, st)
	if c4.rev != 3 || c4.stagedTree != nil || c4.unstagedTree != nil {
		t.Fatalf("StatusRev 变更后应重建缓存并清空目录树：rev=%d stagedTree=%v unstagedTree=%v", c4.rev, c4.stagedTree, c4.unstagedTree)
	}

	// 4. DisposeTabCache 精确清空目标 tabID，不影响其它 tab，且对 nil/不存在条目安全无副作用。
	v.ensureGitChangesCache(tabB, st)
	DisposeTabCache(nil, 11)
	DisposeTabCache(h, 999)
	DisposeTabCache(h, 11)
	if _, exists := h.changesCaches[11]; exists {
		t.Fatal("DisposeTabCache 后不应残留 tab.Id=11 的缓存条目")
	}
	if _, exists := h.changesCaches[12]; !exists {
		t.Fatal("DisposeTabCache(11) 不应误删其它 tab 的缓存条目")
	}
}

func TestGitChangesCacheSkipsNonPositiveTabIDAndNilHost(t *testing.T) {
	st := &state.GitPanelState{
		Cwd:       "/repo-tmp",
		StatusRev: 1,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   "/repo-tmp",
			Changes: []gitutil.FileChange{
				{Path: "main.go", WorkTree: 'M', Unstaged: true, UnstagedAdded: 2},
			},
		},
	}
	h := &Host{}
	v := &view{App: &state.App{}, host: h}

	for _, tab := range []*state.PanelTab{
		nil,
		{Id: 0, Kind: state.PanelGit, Git: st},
		{Id: -3, Kind: state.PanelGit, Git: st},
	} {
		cache, _, _ := v.ensureGitChangesCache(tab, st)
		if len(cache.unstagedItems) != 1 || cache.unstagedAdded != 2 {
			t.Fatalf("无效 tab.Id 临时缓存计算结果异常：tab=%+v cache=%+v", tab, cache)
		}
	}
	if len(h.changesCaches) != 0 {
		t.Fatalf("tab.Id <= 0 或 nil tab 不得写入 Host.changesCaches，got=%d", len(h.changesCaches))
	}

	nilHostView := &view{App: &state.App{}, host: nil}
	cache, _, _ := nilHostView.ensureGitChangesCache(&state.PanelTab{Id: 5, Kind: state.PanelGit, Git: st}, st)
	if len(cache.unstagedItems) != 1 {
		t.Fatalf("nil Host 下应安全回退局部缓存，got=%+v", cache)
	}
}

func TestGitChangesTreeViewUsesHostCacheAndDisposesCleanly(t *testing.T) {
	repoRoot := t.TempDir()
	st := &state.GitPanelState{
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
	tab := &state.PanelTab{Id: 27, Kind: state.PanelGit, Git: st}
	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))

	tt := ui.NewTesterWith(func() {
		theme.Bind(palSig)
		BuildGitPane(a, h, tab)
	}, 720, 560, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(tt.Close)
	tt.Frame()
	assertP6ReactiveClean(t, tt)

	cache := h.changesCaches[27]
	if cache == nil || cache.stagedTree == nil || cache.unstagedTree == nil {
		t.Fatalf("树形视图渲染后应在 Host.changesCaches[27] 中缓存两棵目录树，got=%+v", cache)
	}
	DisposeTabCache(h, 27)
	if _, exists := h.changesCaches[27]; exists {
		t.Fatal("DisposeTabCache 后 Host.changesCaches[27] 应已清空")
	}
}

func TestGitGraphCachePerTabReuseInvalidateAndDispose(t *testing.T) {
	st := &state.GitPanelState{
		Cwd:           "/repo-graph",
		View:          state.GitViewHistory,
		HistoryLoaded: true,
		CommitsRev:    1,
		Commits: []gitutil.CommitEntry{
			{SHA: "aaaa1111", ShortSHA: "aaaa111", Subject: "feat: head", Parents: []string{"bbbb2222"}},
			{SHA: "bbbb2222", ShortSHA: "bbbb222", Subject: "chore: root"},
		},
	}
	h := &Host{}
	v := &view{App: &state.App{}, host: h}
	tabA := &state.PanelTab{Id: 41, Kind: state.PanelGit, Git: st}
	tabB := &state.PanelTab{Id: 42, Kind: state.PanelGit, Git: st}

	// 1. 首次构建写入 Host.changesCaches[41] 的 graph* 槽位，同版本复读直接命中同一底层切片。
	rows1, widths1 := v.ensureGitGraphCache(tabA, st)
	if len(rows1) != 2 || len(widths1) != 2 {
		t.Fatalf("期望生成 2 行提交图布局，got rows=%d widths=%d", len(rows1), len(widths1))
	}
	c1 := h.changesCaches[41]
	if c1 == nil || c1.graphRev != 1 || c1.graphCount != 2 || c1.graphHeadSHA != "aaaa1111" {
		t.Fatalf("Host.changesCaches[41] graph 元数据异常：%+v", c1)
	}
	prevRowPtr := &rows1[0]
	prevWidthPtr := &widths1[0]

	rows2, widths2 := v.ensureGitGraphCache(tabA, st)
	if &rows2[0] != prevRowPtr || &widths2[0] != prevWidthPtr {
		t.Fatal("CommitsRev/数量/headSHA 未变时应直接复用已缓存提交图切片")
	}

	// 2. headSHA 变化或 CommitsRev 递增时触发失效重算。
	st.Commits = []gitutil.CommitEntry{
		{SHA: "cccc3333", ShortSHA: "cccc333", Subject: "fix: new head", Parents: []string{"aaaa1111"}},
		{SHA: "aaaa1111", ShortSHA: "aaaa111", Subject: "feat: head"},
	}
	rows3, _ := v.ensureGitGraphCache(tabA, st)
	if &rows3[0] == prevRowPtr || h.changesCaches[41].graphHeadSHA != "cccc3333" {
		t.Fatal("headSHA 变化后应重建提交图缓存")
	}

	prevRow3Ptr := &rows3[0]
	st.CommitsRev = 2
	rows4, _ := v.ensureGitGraphCache(tabA, st)
	if &rows4[0] == prevRow3Ptr || h.changesCaches[41].graphRev != 2 {
		t.Fatal("CommitsRev 递增后应重建提交图缓存")
	}

	// 3. tab.Id <= 0 或 nil Host 不写入 map；DisposeTabCache 同步释放对应 tab 的提交图缓存。
	for _, invalidTab := range []*state.PanelTab{nil, {Id: 0, Kind: state.PanelGit, Git: st}, {Id: -1, Kind: state.PanelGit, Git: st}} {
		rTmp, wTmp := v.ensureGitGraphCache(invalidTab, st)
		if len(rTmp) != 2 || len(wTmp) != 2 {
			t.Fatalf("非正数 tab.Id 仍应返回有效局部提交图结果，got=%d/%d", len(rTmp), len(wTmp))
		}
	}
	if len(h.changesCaches) != 1 {
		t.Fatalf("非正数 tab.Id 不应污染 Host.changesCaches，got=%d", len(h.changesCaches))
	}

	v.ensureGitGraphCache(tabB, st)
	DisposeTabCache(h, 41)
	if _, exists := h.changesCaches[41]; exists {
		t.Fatal("DisposeTabCache(41) 应释放提交图与改动联合缓存")
	}
	if cB := h.changesCaches[42]; cB == nil || len(cB.graphRows) != 2 {
		t.Fatalf("DisposeTabCache(41) 不应影响 tab.Id=42 的提交图缓存：%+v", cB)
	}
}
