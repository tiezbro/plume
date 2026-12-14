// panel_git_leaf_test.go 验证 Git 叶子面板四方法生命周期（Restore/Snapshot/SetVisible/Dispose）与宿主辅助入口。
package git

import (
	"context"
	"encoding/json"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
)

func TestGitLeafRestoreSnapshotSetVisibleAndDispose(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	fallbackRepo := t.TempDir()
	initTempGitRepo(t, fallbackRepo)

	uiQueue := make(chan func(), 16)
	a := &state.App{
		RT:       &state.Runtime{},
		Sessions: []session.Summary{{ID: "s-fallback", CWD: fallbackRepo}},
	}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{}
	leaf := NewLeaf(a, h)

	// 1. 校验非法 ref、不支持 kind、不支持 version 与损坏 JSON 均报错且不写入 Host。
	if err := leaf.Restore(statewf.PanelTabRef{ID: 0, Kind: string(state.PanelGit)}, 1, nil); err == nil {
		t.Fatal("非法 tabID=0 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}, 1, nil); err == nil {
		t.Fatal("非 git kind 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelGit)}, 2, nil); err == nil {
		t.Fatal("不支持的版本号 2 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelGit)}, -1, nil); err == nil {
		t.Fatal("负数版本号 -1 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelGit)}, 1, json.RawMessage(`{bad`)); err == nil {
		t.Fatal("损坏 JSON 应返回错误")
	}
	if len(h.tabs) != 0 {
		t.Fatalf("失败恢复不应在 Host 残留条目，got=%d", len(h.tabs))
	}

	// 2. 显式 dir 恢复：写入 TabState、触发异步刷新并支持 Snapshot 往返。
	ref1 := statewf.PanelTabRef{
		ID:    10,
		Kind:  string(state.PanelGit),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-1"},
	}
	blob1 := json.RawMessage(`{"dir":` + mustJSONQuote(t, repo) + `}`)
	if err := leaf.Restore(ref1, statewf.PanelRestoreVersionV1, blob1); err != nil {
		t.Fatalf("显式 dir 恢复失败：%v", err)
	}
	st1 := h.tabState(10)
	if st1 == nil || st1.Cwd != repo || st1.Owner.SessionID != "s-1" {
		t.Fatalf("恢复后的 TabState 异常：%+v", st1)
	}
	drainUntil(t, uiQueue, func() bool { return !st1.Loading })
	if !st1.Status.IsRepo {
		t.Fatalf("恢复后应完成仓库状态刷新，status=%+v", st1.Status)
	}

	snap1, ok := leaf.Snapshot(10)
	if !ok || snap1.RestoreVersion != statewf.PanelRestoreVersionV1 {
		t.Fatalf("Snapshot(10) 异常：ok=%v snap=%+v", ok, snap1)
	}
	var decoded gitRestoreBlobV1
	if err := json.Unmarshal(snap1.RestoreBlob, &decoded); err != nil || decoded.Dir != repo {
		t.Fatalf("Snapshot(10) RestoreBlob 不符：raw=%s err=%v", snap1.RestoreBlob, err)
	}
	if _, found := leaf.Snapshot(999); found {
		t.Fatal("未知 tabID 的 Snapshot 应返回 false")
	}

	// 3. 空 dir 恢复回退到 ref.Owner.SessionID 对应会话 CWD；空目录状态 Snapshot 省略 blob。
	ref2 := statewf.PanelTabRef{
		ID:    11,
		Kind:  string(state.PanelGit),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-fallback"},
	}
	if err := leaf.Restore(ref2, statewf.PanelRestoreVersionV1, nil); err != nil {
		t.Fatalf("空 blob 恢复失败：%v", err)
	}
	st2 := h.tabState(11)
	if st2 == nil || st2.Cwd != fallbackRepo {
		t.Fatalf("空 dir 应回退到会话 CWD %q，got=%+v", fallbackRepo, st2)
	}
	drainUntil(t, uiQueue, func() bool { return !st2.Loading })

	st2.Cwd = ""
	snapEmpty, ok := leaf.Snapshot(11)
	if !ok || len(snapEmpty.RestoreBlob) != 0 {
		t.Fatalf("空目录 Snapshot 应省略 RestoreBlob，got ok=%v blob=%q", ok, snapEmpty.RestoreBlob)
	}

	// 4. SetVisible(false) 取消静默 fetch 并收起所有瞬态下拉菜单；SetVisible(true) 仅恢复可见标记。
	silentCanceled := false
	st1.SilentFetching = true
	st1.SilentFetchCancel = func() { silentCanceled = true }
	st1.RepoMenuOpen = true
	st1.CommitBranchMenuOpen = true
	st1.CommitLangMenuOpen = true
	st1.CompareBaseMenuOpen = true
	st1.CompareHeadMenuOpen = true

	leaf.SetVisible(10, true)
	if !st1.Visible {
		t.Fatal("SetVisible(true) 应将 Visible 置为 true")
	}
	leaf.SetVisible(10, false)
	if st1.Visible || !silentCanceled || st1.SilentFetching {
		t.Fatalf("SetVisible(false) 应置不可见并取消静默 fetch：vis=%v canceled=%v fetching=%v", st1.Visible, silentCanceled, st1.SilentFetching)
	}
	if st1.RepoMenuOpen || st1.CommitBranchMenuOpen || st1.CommitLangMenuOpen || st1.CompareBaseMenuOpen || st1.CompareHeadMenuOpen {
		t.Fatal("SetVisible(false) 应关闭全部瞬态下拉菜单")
	}

	// 5. Dispose 递增全部世代号、取消在途同步与静默 fetch、释放 DiffState/位图/缓存/草稿并幂等。
	syncCanceled := false
	silentCanceled2 := false
	st1.SyncKind = "fetch"
	st1.SyncCancel = func() { syncCanceled = true }
	st1.SilentFetching = true
	st1.SilentFetchCancel = func() { silentCanceled2 = true }
	diffEntry := &DiffEntry{
		DiffState: &editor.DiffState{},
		OldImage:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 4, 4))),
		NewImage:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 4, 4))),
		Gen:       3,
	}
	st1.DiffCache["u:a.go"] = diffEntry
	st1.changesCache.stagedItems = []gitutil.DiffItem{{Path: "a.go"}}
	newView(a, h).setDiffDraftFor(st1.Status.Root, &diffCommentDraft{repoRoot: st1.Status.Root, path: "a.go"})

	prevGen, prevHistGen, prevBrGen, prevCmpGen := st1.Gen, st1.HistoryGen, st1.BranchesGen, st1.CompareGen
	leaf.Dispose(10)
	if h.tabState(10) != nil {
		t.Fatal("Dispose(10) 后应从 Host.tabs 移除")
	}
	if !syncCanceled || !silentCanceled2 || st1.SyncKind != "" || st1.SilentFetching {
		t.Fatalf("Dispose(10) 应取消全部后台同步与静默 fetch：sync=%v silent=%v", syncCanceled, silentCanceled2)
	}
	if st1.Gen <= prevGen || st1.HistoryGen <= prevHistGen || st1.BranchesGen <= prevBrGen || st1.CompareGen <= prevCmpGen {
		t.Fatal("Dispose(10) 应递增全部异步世代号")
	}
	if diffEntry.DiffState != nil || diffEntry.OldImage != nil || diffEntry.NewImage != nil || diffEntry.Gen <= 3 {
		t.Fatalf("Dispose(10) 应释放 DiffEntry 中的 DiffState 与位图并递增世代号：%+v", diffEntry)
	}
	if len(st1.changesCache.stagedItems) != 0 || len(h.diffDrafts) != 0 {
		t.Fatal("Dispose(10) 应重置 changesCache 并清理仓库 diffDrafts")
	}
	// 二次 Dispose 必须严格幂等无副作用。
	leaf.Dispose(10)
	if h.tabState(11) == nil {
		t.Fatal("Dispose(10) 不应影响其他标签")
	}
}

func TestGitHostHelpersEnvCommitAndVisibleLookup(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)

	a := &state.App{}
	persistedID := 0
	menuClosed := false
	h := &Host{
		ClosePanelAddMenu: func() { menuClosed = true },
		OnPersistNeeded:   func(tabID int) { persistedID = tabID },
		EnsureGitTab: func() (statewf.PanelTabRef, bool) {
			return statewf.PanelTabRef{
				ID:    5,
				Kind:  string(state.PanelGit),
				Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-main"},
			}, true
		},
		VisibleTabIDs: func() []int { return []int{5} },
	}

	OpenGitPanelFor(a, h, repo)
	if !menuClosed || persistedID != 5 {
		t.Fatalf("OpenGitPanelFor 应关闭添加菜单并触发持久化回调：closed=%v persisted=%d", menuClosed, persistedID)
	}
	if tip := TabTooltip(h, 5); tip == "" || tip == "Git" {
		t.Fatalf("TabTooltip(5) 应返回工作区路径，got=%q", tip)
	}
	if tip := TabTooltip(h, 999); tip != "Git" {
		t.Fatalf("未知标签 TabTooltip 应回退 Git，got=%q", tip)
	}

	// 可见同仓库 Git 面板存在时，环境卡片打开提交弹窗应直接复用该标签状态。
	OpenEnvCommitDialog(a, h, repo)
	if !TabHasDialog(h, 5) || !HasMainGitDialog(h, []int{5}) || HasEnvCommitDialog(h) {
		t.Fatal("可见同仓库 Git 面板应直接接管环境卡片提交弹窗")
	}
	if HasMainGitDialog(h, nil) {
		t.Fatal("未传入主窗 tabID 且无独立 envCommit 弹窗时不应误报主窗存在弹窗")
	}

	// 无可见同仓库面板时启用 Host.envCommit，完全由 git Host 自治持有。
	h.VisibleTabIDs = func() []int { return nil }
	OpenEnvCommitDialog(a, h, repo)
	if !HasEnvCommitDialog(h) || EnvCommitState(h) == nil || !HasMainGitDialog(h, nil) {
		t.Fatal("无可见面板时应使用 Host 私有 envCommit 承载提交弹窗")
	}
	if ConsumesEscape(h, 5) {
		t.Fatal("无聚焦输入控件时 ConsumesEscape 应返回 false")
	}

	// UpdateTabOwner 与 RefreshTab。
	UpdateTabOwner(h, 5, statewf.PanelOwnerKey{WindowID: "popout:panel:5", SessionID: "s-moved"})
	if st := h.tabState(5); st == nil || !st.isPopout() || st.Owner.SessionID != "s-moved" {
		t.Fatalf("UpdateTabOwner 未生效：%+v", st)
	}
	otherRepo := t.TempDir()
	RefreshTab(a, h, 5, otherRepo, false)
	if st := h.tabState(5); st == nil || st.Cwd != otherRepo {
		t.Fatalf("RefreshTab 应切换仓库目录至 %q，got=%+v", otherRepo, st)
	}
}

func TestGitLeafDisposeSuppressesInflightCallbacksAndPreservesSiblingDraft(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)

	uiQueue := make(chan func(), 32)
	a := &state.App{RT: &state.Runtime{}}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{}
	leaf := NewLeaf(a, h)

	// 1. 在途 runGitMutation 与 runGitRemoteSync 尚未返回时调用 Dispose，其主线程回调必须被 st.disposed 拦截，绝不复活僵尸刷新或静默 fetch。
	st1 := &TabState{
		Cwd:              repo,
		Visible:          true,
		Status:           gitutil.Status{IsRepo: true, Root: repo, RemoteState: gitutil.RemoteTracking},
		CommitDialogOpen: true,
		DiscardConfirm:   &gitutil.FileChange{Path: "a.go"},
		RepoMenuOpen:     true,
	}
	st1.EnsureMaps()
	h.setTabState(1, st1)

	mutStarted := make(chan struct{})
	mutRelease := make(chan struct{})
	syncStarted := make(chan struct{})
	afterOKCalled := false
	v := newView(a, h)
	v.runGitMutation(st1, "stage", func(context.Context, string) error {
		close(mutStarted)
		<-mutRelease
		return nil
	}, func() {
		afterOKCalled = true
	})
	v.runGitRemoteSync(st1, "fetch", "fetch", func(ctx context.Context, _ string) error {
		close(syncStarted)
		<-ctx.Done()
		return ctx.Err()
	})
	<-mutStarted
	<-syncStarted

	leaf.Dispose(1)
	if !st1.disposed || st1.Visible || st1.CommitDialogOpen || st1.DiscardConfirm != nil || st1.RepoMenuOpen || st1.Busy || st1.Loading {
		t.Fatalf("Dispose 应置 disposed 并清理可见态与弹窗菜单：%+v", st1)
	}
	genAfterDispose := st1.Gen
	close(mutRelease)

	// 等待两个在途 goroutine 的主线程回调全部进入队列并执行，验证零复活。
	for i := 0; i < 2; i++ {
		select {
		case fn := <-uiQueue:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("等待第 %d 个在途回调超时", i+1)
		}
	}
	if afterOKCalled {
		t.Fatal("已 Dispose 的标签不应执行 runGitMutation.afterOK")
	}
	if st1.Loading || st1.Gen != genAfterDispose || st1.SilentFetching || st1.SilentFetchCancel != nil {
		t.Fatalf("已 Dispose 的标签回调不得触发僵尸 refreshGitPanel 或静默 fetch：loading=%v gen=%d->%d silent=%v",
			st1.Loading, genAfterDispose, st1.Gen, st1.SilentFetching)
	}
	// 直接再次调用 refreshGitPanel / syncGitPanelAndWorkspace 亦必须静默忽略。
	v.refreshGitPanel(st1)
	v.syncGitPanelAndWorkspace(st1)
	if st1.Loading || st1.Gen != genAfterDispose {
		t.Fatalf("直接对已 Dispose 状态调用刷新/同步应为 no-op：loading=%v gen=%d", st1.Loading, st1.Gen)
	}
	select {
	case <-uiQueue:
		t.Fatal("已 Dispose 状态的回调与直接刷新不应再向 UI 队列投递任何任务")
	default:
	}

	// 2. 同仓库存在多个存活 Git 标签时，Dispose 其一不得误删兄弟标签编辑中的 Diff 评论草稿；全部销毁后才清理。
	st2 := &TabState{Cwd: repo, Status: gitutil.Status{IsRepo: true, Root: repo}}
	st3 := &TabState{Cwd: repo, Status: gitutil.Status{IsRepo: true, Root: repo}}
	st2.EnsureMaps()
	st3.EnsureMaps()
	h.setTabState(2, st2)
	h.setTabState(3, st3)
	v.setDiffDraftFor(repo, &diffCommentDraft{repoRoot: repo, path: "main.go"})

	leaf.Dispose(2)
	if v.diffDraftFor(repo) == nil {
		t.Fatal("同仓库仍有兄弟标签存活时，Dispose 不应误删 diffDrafts")
	}
	leaf.Dispose(3)
	if v.diffDraftFor(repo) != nil {
		t.Fatal("最后一个引用该仓库的标签 Dispose 后应清理对应 diffDrafts")
	}
}

func mustJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func drainUntil(t *testing.T, ch <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !done() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatal("等待异步 UI 回调超时")
		}
	}
}
