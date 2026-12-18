// panel_files_leaf_test.go 覆盖文件树叶子面板 statewf.LeafPanel 四方法生命周期、监听暂停/恢复、确认弹窗无 St 耦合与预览下拉树托管。
package files

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func TestFilesLeafLifecycleRestoreSnapshotSetVisibleDisposeAndOwnerUpdate(t *testing.T) {
	mainDir := t.TempDir()
	extraDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mainDir, "hello.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	uiQueue := make(chan func(), 64)
	a := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) {
			select {
			case uiQueue <- fn:
			default:
			}
		}}),
		CurrentID: "sess-1",
		Sessions: []session.Summary{
			{ID: "sess-1", CWD: mainDir, ProjectID: "proj-1"},
		},
		Projects: []project.Project{
			{ID: "proj-1", Name: "Demo", Path: mainDir, Folders: []string{mainDir, extraDir}},
		},
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

	h := &Host{}
	leaf := NewLeaf(a, h)

	// 1. Restore 边界校验：非法 ref、不支持版本、畸形 JSON 必须报错且不写入表项。
	if err := leaf.Restore(statewf.PanelTabRef{ID: 0, Kind: "files"}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("tabID=0 的 Restore 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 5, Kind: ""}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("空 Kind 的 Restore 应返回错误")
	}
	ref := statewf.PanelTabRef{
		ID:    5,
		Kind:  "files",
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-1"},
	}
	if err := leaf.Restore(ref, 2, nil); err == nil {
		t.Fatal("不支持的版本应返回错误")
	}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, json.RawMessage(`{bad`)); err == nil {
		t.Fatal("非法 JSON 载荷应返回错误")
	}
	if h.tab(5) != nil {
		t.Fatal("失败的 Restore 不应残留 TabState")
	}

	// 2. 空 blob Restore 回退到 ref.Owner.SessionID 对应工作区并挂载额外项目目录，同时启动文件监听。
	if err := leaf.Restore(ref, 0, nil); err != nil {
		t.Fatalf("空 blob Restore 失败：%v", err)
	}
	st := h.tab(5)
	if st == nil || st.RootPath != filepath.Clean(mainDir) {
		t.Fatalf("空 blob 应回退会话目录：got=%+v want=%q", st, mainDir)
	}
	if len(st.ExtraRoots) != 1 || st.ExtraRoots[0] != filepath.Clean(extraDir) {
		t.Fatalf("应挂载项目额外目录：got=%v want=%q", st.ExtraRoots, extraDir)
	}
	watchCtx1 := st.watchCtx
	if watchCtx1 == nil || watchCtx1.Err() != nil {
		t.Fatal("Restore 后应已启动活跃文件监听 ctx")
	}

	// 3. Snapshot 往返校验（含有效目录与空目录省略 blob）。
	snap, ok := leaf.Snapshot(5)
	if !ok || snap.RestoreVersion != statewf.PanelRestoreVersionV1 {
		t.Fatalf("Snapshot 元信息不符：ok=%v snap=%+v", ok, snap)
	}
	var decoded filesRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(snap.RestoreBlob, &decoded); err != nil {
		t.Fatalf("解码 Snapshot 失败：%v", err)
	}
	if decoded.Dir != filepath.Clean(mainDir) {
		t.Fatalf("Snapshot.dir 不符：got=%q want=%q", decoded.Dir, filepath.Clean(mainDir))
	}
	if _, ok := leaf.Snapshot(999); ok {
		t.Fatal("未知 tabID 的 Snapshot 应返回 false")
	}
	if got := TabTooltip(h, 5, locales.In("")); got != kit.ShortenHomePath(st.RootPath) {
		t.Fatalf("TabTooltip 应返回缩短后的根目录：got=%q", got)
	}

	// 4. SetVisible(false) 清理拖拽态、取消搜索与文件监听并置位 WatchPaused；SetVisible(true) 恢复新监听。
	dragCanceled := false
	st.DragActivePath = filepath.Join(mainDir, "hello.go")
	st.DragHoverDir = mainDir
	st.DragHoverCancel = func() { dragCanceled = true }
	st.Query = "hello"
	RunFilesSearch(a, h, st)
	searchCtx := st.searchCtx
	if searchCtx == nil || st.SearchTimer == nil {
		t.Fatal("RunFilesSearch 应建立活跃 searchCtx 与 SearchTimer")
	}

	leaf.SetVisible(5, false)
	if st.Visible || !st.WatchPaused {
		t.Fatalf("SetVisible(false) 应置 Visible=false & WatchPaused=true：vis=%v paused=%v", st.Visible, st.WatchPaused)
	}
	if !dragCanceled || st.DragActivePath != "" || st.DragHoverDir != "" {
		t.Fatalf("SetVisible(false) 应重置拖拽态并取消悬停定时器：canceled=%v active=%q hover=%q", dragCanceled, st.DragActivePath, st.DragHoverDir)
	}
	if st.WatchCancel != nil || st.SearchCancel != nil || st.SearchTimer != nil {
		t.Fatal("SetVisible(false) 应清空 WatchCancel / SearchCancel / SearchTimer")
	}
	select {
	case <-watchCtx1.Done():
	case <-time.After(time.Second):
		t.Fatal("SetVisible(false) 应立即取消原 watchCtx")
	}
	select {
	case <-searchCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("SetVisible(false) 应立即取消原 searchCtx")
	}

	leaf.SetVisible(5, true)
	if !st.Visible || st.WatchPaused {
		t.Fatalf("SetVisible(true) 应恢复 Visible=true & WatchPaused=false：vis=%v paused=%v", st.Visible, st.WatchPaused)
	}
	watchCtx2 := st.watchCtx
	if watchCtx2 == nil || watchCtx2 == watchCtx1 || watchCtx2.Err() != nil {
		t.Fatal("SetVisible(true) 应恢复新的活跃文件监听")
	}

	// 5. UpdateTabOwner 更新归属键。
	UpdateTabOwner(h, 5, statewf.PanelOwnerKey{
		WindowID:  state.PanelWindowID(2),
		SessionID: "sess-adopted",
	})
	if st.Owner.SessionID != "sess-adopted" || st.Owner.WindowID != state.PanelWindowID(2) {
		t.Fatalf("UpdateTabOwner 未生效：%+v", st.Owner)
	}

	// 6. Dispose 彻底释放监听、搜索、拖拽并删除表项，二次调用幂等。
	disposeDragCanceled := false
	st.DragActivePath = filepath.Join(mainDir, "hello.go")
	st.DragHoverCancel = func() { disposeDragCanceled = true }
	st.Query = "hello"
	RunFilesSearch(a, h, st)
	searchCtx2 := st.searchCtx

	leaf.Dispose(5)
	if !disposeDragCanceled {
		t.Fatal("Dispose 应取消拖拽悬停定时器")
	}
	select {
	case <-watchCtx2.Done():
	case <-time.After(time.Second):
		t.Fatal("Dispose 应取消 watchCtx")
	}
	select {
	case <-searchCtx2.Done():
	case <-time.After(time.Second):
		t.Fatal("Dispose 应取消 searchCtx")
	}
	if h.tab(5) != nil {
		t.Fatal("Dispose 后应从私有表删除该标签")
	}
	// 二次 Dispose 幂等不 panic。
	leaf.Dispose(5)

	// 7. 空 RootPath 时 Snapshot 省略 RestoreBlob。
	emptyRef := statewf.PanelTabRef{ID: 6, Kind: "files"}
	a.CurrentID = ""
	if err := leaf.Restore(emptyRef, statewf.PanelRestoreVersionV1, nil); err != nil {
		t.Fatalf("空目录 Restore 失败：%v", err)
	}
	emptySnap, ok := leaf.Snapshot(6)
	if !ok || emptySnap.RestoreVersion != statewf.PanelRestoreVersionV1 || len(emptySnap.RestoreBlob) != 0 {
		t.Fatalf("空 RootPath 的 Snapshot 应省略 blob：ok=%v snap=%+v", ok, emptySnap)
	}
	leaf.Dispose(6)
}

func TestFilesConflictConfirmWithoutStFieldAndPreviewTreeLifecycle(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srcFile := filepath.Join(srcDir, "dup.txt")
	dstFile := filepath.Join(dstDir, "dup.txt")
	if err := os.WriteFile(srcFile, []byte("new-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstFile, []byte("old-content"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := &state.App{}
	var repathedOld, repathedNew string
	h := &Host{
		RepathPreviewTabs: func(oldPath, newPath string) {
			repathedOld, repathedNew = oldPath, newPath
		},
	}
	leaf := NewLeaf(a, h)
	ref := statewf.PanelTabRef{ID: 12, Kind: "files"}
	blob, _ := json.Marshal(filesRestoreBlobV1{Dir: root})
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("Restore 失败：%v", err)
	}
	defer leaf.Dispose(12)

	// 1. 触发同名冲突确认框：不写入 FileConflictConfirmState.St，确认后通过 Host.confirmConflictTabs 找回 tabID 完成覆盖移动与预览重路径回调。
	st := h.tab(12)
	if !MoveOrCopyFilePaths(a, h, st, []string{srcFile}, dstDir, true, false) {
		t.Fatal("存在同名文件时应触发冲突确认弹窗并返回 true")
	}
	fc := a.MainWindow().Confirms.FileConflict
	if fc == nil || fc.Name != "dup.txt" || h.confirmConflictTabs[state.MainWindowID] != 12 {
		t.Fatalf("冲突确认态未按 windowID->tabID 登记：fc=%+v map=%v", fc, h.confirmConflictTabs)
	}

	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0.5)
	p.Reduced = true
	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildFilesConfirmDialogs(a, h)
	}, 520, 360)
	tt.Frame()
	if err := tt.Click(locales.In("").FilesConflictReplace()); err != nil {
		t.Fatalf("点击替换确认失败：%v", err)
	}
	tt.Frame()

	gotBytes, err := os.ReadFile(dstFile)
	if err != nil || string(gotBytes) != "new-content" {
		t.Fatalf("确认覆盖移动后目标文件内容应更新为 new-content：err=%v content=%q", err, string(gotBytes))
	}
	if repathedOld != filepath.Clean(srcFile) || repathedNew != filepath.Clean(dstFile) {
		t.Fatalf("覆盖移动后应触发 RepathPreviewTabs：old=%q new=%q", repathedOld, repathedNew)
	}

	// 2. 预览顶栏快捷文件树按 treeKey 隔离托管：不启动 WatchFiles，支持查询设置、重置与幂等销毁。
	treeKey := "preview-tab-42"
	PreparePreviewFileTree(a, h, treeKey, root, nil, dstFile)
	treeSt := h.previewTree(treeKey)
	if treeSt == nil || treeSt.RootPath != filepath.Clean(root) {
		t.Fatalf("PreparePreviewFileTree 应建立私有预览树：%+v", treeSt)
	}
	if treeSt.WatchCancel != nil || treeSt.watchCtx != nil {
		t.Fatal("预览下拉文件树严禁启动后台 WatchFiles")
	}
	SetPreviewFileTreeQuery(a, h, treeKey, "dup")
	if got := PreviewFileTreeQuery(h, treeKey); got != "dup" {
		t.Fatalf("PreviewFileTreeQuery 应返回 dup，got=%q", got)
	}
	ResetPreviewFileTree(h, treeKey)
	if got := PreviewFileTreeQuery(h, treeKey); got != "" {
		t.Fatalf("ResetPreviewFileTree 后查询应清空，got=%q", got)
	}
	DisposePreviewFileTree(h, treeKey)
	if h.previewTree(treeKey) != nil {
		t.Fatal("DisposePreviewFileTree 后应从托管表移除")
	}
	DisposePreviewFileTree(h, treeKey)
}

func TestFilesLeafStaleInflightCallbacksDroppedAfterHideAndDispose(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	topFile := filepath.Join(root, "top.go")
	nestedFile := filepath.Join(subDir, "nested.go")
	for _, fp := range []string{topFile, nestedFile} {
		if err := os.WriteFile(fp, []byte("package demo\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	uiQueue := make(chan func(), 64)
	a := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) {
			uiQueue <- fn
		}}),
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

	popoutNotifies := 0
	h := &Host{
		NotifyPopoutWindows: func() { popoutNotifies++ },
	}
	leaf := NewLeaf(a, h)
	blob, err := json.Marshal(filesRestoreBlobV1{Dir: root})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 在途 loadFileTreeDir 回调在 Leaf.Dispose 之后到达主线程：TreeGen 已递增，必须被丢弃且不刷新面板。
	ref1 := statewf.PanelTabRef{ID: 21, Kind: "files"}
	if err := leaf.Restore(ref1, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("Restore ref1 失败：%v", err)
	}
	st1 := h.tab(21)
	if st1 == nil || len(st1.Roots) != 1 {
		t.Fatalf("Restore 后应建立根节点：%+v", st1)
	}
	rootNode1 := st1.Roots[0]
	var loadCB func()
	select {
	case loadCB = <-uiQueue:
	case <-time.After(3 * time.Second):
		t.Fatal("等待在途 loadFileTreeDir 回调入队超时")
	}
	treeGenBeforeDispose := st1.TreeGen
	leaf.Dispose(21)
	if st1.TreeGen <= treeGenBeforeDispose {
		t.Fatalf("Dispose 必须递增 TreeGen：before=%d after=%d", treeGenBeforeDispose, st1.TreeGen)
	}
	panelRevBefore := a.Signals.Signal(kit.DomainPanel).Peek()
	popoutBefore := popoutNotifies
	loadCB()
	if rootNode1.Loaded || len(rootNode1.Children) != 0 {
		t.Fatalf("Dispose 后到达的在途 loadFileTreeDir 回调不得改写已销毁节点：loaded=%v children=%d", rootNode1.Loaded, len(rootNode1.Children))
	}
	if a.Signals.Signal(kit.DomainPanel).Peek() != panelRevBefore || popoutNotifies != popoutBefore {
		t.Fatal("Dispose 后被丢弃的在途目录回调不得触发面板或弹出窗刷新")
	}

	// 2. 在途 runFilesSearch 回调在 SetVisible(false) 之后到达主线程：SearchGen 已递增，必须被丢弃且不覆盖 SearchHits。
	ref2 := statewf.PanelTabRef{ID: 22, Kind: "files"}
	if err := leaf.Restore(ref2, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("Restore ref2 失败：%v", err)
	}
	defer leaf.Dispose(22)
	select {
	case cb := <-uiQueue:
		cb()
	case <-time.After(3 * time.Second):
		t.Fatal("等待 ref2 初始目录加载回调超时")
	}

	st2 := h.tab(22)
	st2.Query = "top"
	RunFilesSearch(a, h, st2)
	var staleSearchCB func()
	select {
	case staleSearchCB = <-uiQueue:
	case <-time.After(3 * time.Second):
		t.Fatal("等待在途 runFilesSearch 回调入队超时")
	}
	searchGenBeforeHide := st2.SearchGen
	leaf.SetVisible(22, false)
	if st2.SearchGen <= searchGenBeforeHide {
		t.Fatalf("SetVisible(false) 经 StopSearch 必须递增 SearchGen：before=%d after=%d", searchGenBeforeHide, st2.SearchGen)
	}
	panelRevBefore = a.Signals.Signal(kit.DomainPanel).Peek()
	popoutBefore = popoutNotifies
	staleSearchCB()
	if len(st2.SearchHits) != 0 {
		t.Fatalf("SetVisible(false) 后到达的过期搜索回调不得写入 SearchHits：got=%+v", st2.SearchHits)
	}
	if a.Signals.Signal(kit.DomainPanel).Peek() != panelRevBefore || popoutNotifies != popoutBefore {
		t.Fatal("过期搜索回调被丢弃后不得触发额外刷新")
	}

	// 3. 正向验证：恢复可见后重新发起搜索（StopSearch 递增 SearchGen 后再捕获 gen），正常命中 top.go。
	leaf.SetVisible(22, true)
	st2.Query = "top"
	RunFilesSearch(a, h, st2)
	select {
	case liveSearchCB := <-uiQueue:
		liveSearchCB()
	case <-time.After(3 * time.Second):
		t.Fatal("等待恢复可见后的正常搜索回调超时")
	}
	if st2.Searching || len(st2.SearchHits) != 1 || st2.SearchHits[0].Path != topFile {
		t.Fatalf("正常搜索应返回 top.go 命中：searching=%v hits=%+v", st2.Searching, st2.SearchHits)
	}
}

func TestFilesWatcherRefreshesBoundDirNotCurrentSessionCWD(t *testing.T) {
	boundDir := t.TempDir()
	extraDir := t.TempDir()
	otherSessionDir := t.TempDir()

	uiQueue := make(chan func(), 64)
	a := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) {
			select {
			case uiQueue <- fn:
			default:
			}
		}}),
		CurrentID: "sess-other",
		Sessions: []session.Summary{
			{ID: "sess-bound", CWD: boundDir, ProjectID: "proj-bound"},
			{ID: "sess-other", CWD: otherSessionDir},
		},
		Projects: []project.Project{
			{ID: "proj-bound", Name: "Bound", Path: boundDir, Folders: []string{boundDir, extraDir}},
		},
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

	type gitRefreshCall struct {
		cwd   string
		force bool
	}
	var calls []gitRefreshCall
	h := &Host{
		RefreshGitStatusFor: func(cwd string, force bool) {
			calls = append(calls, gitRefreshCall{cwd: cwd, force: force})
		},
	}
	leaf := NewLeaf(a, h)
	ref := statewf.PanelTabRef{
		ID:    31,
		Kind:  "files",
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-bound"},
	}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, nil); err != nil {
		t.Fatalf("Restore 失败：%v", err)
	}
	defer leaf.Dispose(31)

	st := h.tab(31)
	if st == nil || st.RootPath != filepath.Clean(boundDir) {
		t.Fatalf("面板应绑定到 boundDir=%q，got=%+v", boundDir, st)
	}
	if a.CurrentSessionCWD() != otherSessionDir {
		t.Fatalf("当前会话应指向 otherSessionDir=%q，got=%q", otherSessionDir, a.CurrentSessionCWD())
	}

	// 1. 真实文件监听路径：startFilesWatchers 在后台 goroutine 注册 WatchFiles，
	//    写入周期（400ms）须大于 250ms 防抖窗口，确保事件能稳定越过防抖并回调主线程。
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(5 * time.Second)
	for seq := 0; len(calls) == 0; {
		select {
		case fn := <-uiQueue:
			fn()
		case <-ticker.C:
			seq++
			if err := os.WriteFile(filepath.Join(boundDir, "changed.txt"), []byte(fmt.Sprintf("v%d\n", seq)), 0o600); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatalf("等待 boundDir 文件监听触发 RefreshGitStatusFor 超时")
		}
	}
	cleanBound := filepath.Clean(boundDir)
	cleanOther := filepath.Clean(otherSessionDir)
	for _, call := range calls {
		if filepath.Clean(call.cwd) == cleanOther {
			t.Fatalf("文件监听回调误刷新了当前会话目录 otherSessionDir：%v", calls)
		}
		if filepath.Clean(call.cwd) != cleanBound || !call.force {
			t.Fatalf("文件监听回调刷新参数不符：got=%+v want=(%q, true)", call, cleanBound)
		}
	}

	// 2. 边界回归：额外监听目录、空 rootDir 回退 st.RootPath 以及过期 WatchGen 均不得读取 CurrentSessionCWD。
	v := newView(a, h)
	calls = nil
	v.onWatchedDirChanged(st, st.WatchGen, extraDir)
	v.onWatchedDirChanged(st, st.WatchGen, "")
	v.onWatchedDirChanged(st, st.WatchGen-1, extraDir)
	if len(calls) != 2 {
		t.Fatalf("期望 2 次有效刷新（extraDir 与 st.RootPath 回退），实际=%+v", calls)
	}
	if filepath.Clean(calls[0].cwd) != filepath.Clean(extraDir) || !calls[0].force {
		t.Fatalf("额外目录监听应刷新 extraDir：got=%+v want=%q", calls[0], filepath.Clean(extraDir))
	}
	if filepath.Clean(calls[1].cwd) != cleanBound || !calls[1].force {
		t.Fatalf("空 rootDir 应回退刷新 st.RootPath：got=%+v want=%q", calls[1], cleanBound)
	}
}
