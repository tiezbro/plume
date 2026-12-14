// panel_preview_leaf_test.go 验证预览与审核叶子面板的四方法生命周期（Restore/Snapshot/SetVisible/Dispose）与跨包导出入口。
package preview

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

func TestPreviewLeafRestoreSnapshotSetVisibleAndDispose(t *testing.T) {
	ws := t.TempDir()
	codePath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(codePath, []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(ws, "README.md")
	if err := os.WriteFile(mdPath, []byte("# Title\n\n"+strings.Repeat("Body line content\n", 40)), 0o600); err != nil {
		t.Fatal(err)
	}

	uiQueue := make(chan func(), 16)
	a := &state.App{
		RT:       &state.Runtime{},
		Sessions: []session.Summary{{ID: "s1", CWD: ws}},
	}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })

	var resetTrees, disposedTrees, cleanedViewers []string
	h := &Host{
		ResetPreviewFileTree:   func(treeKey string) { resetTrees = append(resetTrees, treeKey) },
		DisposePreviewFileTree: func(treeKey string) { disposedTrees = append(disposedTrees, treeKey) },
		CleanupDocumentViewer:  func(viewerID string) { cleanedViewers = append(cleanedViewers, viewerID) },
	}
	leaf := NewLeaf(a, h)

	// 1. 缺文件、空路径、非法 ref 与不支持版本均报错且绝不创建坏标签。
	if err := leaf.Restore(statewf.PanelTabRef{ID: 0, Kind: string(state.PanelPreview)}, 1, nil); err == nil {
		t.Fatal("tabID=0 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelGit)}, 1, nil); err == nil {
		t.Fatal("不支持的 kind 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}, 2, nil); err == nil {
		t.Fatal("不支持的版本号 2 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}, -1, nil); err == nil {
		t.Fatal("负数版本号 -1 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}, 1, json.RawMessage(`{}`)); err == nil {
		t.Fatal("缺少 filePath 应返回错误")
	}
	missingBlob, _ := json.Marshal(previewRestoreBlobV1{FilePath: filepath.Join(ws, "missing.go")})
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}, 1, missingBlob); err == nil {
		t.Fatal("磁盘文件不存在应返回错误")
	}
	if len(h.tabs) != 0 {
		t.Fatalf("失败恢复绝不得写入 Host.tabs，got=%d", len(h.tabs))
	}

	// 2. 缺省 wrap 为 true，显式 wrap:false 与 showSource/scrollY 必须完整保留并完成加载。
	refDefault := statewf.PanelTabRef{
		ID:    10,
		Kind:  string(state.PanelPreview),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s1"},
	}
	blobDefault, _ := json.Marshal(previewRestoreBlobV1{FilePath: codePath})
	if err := leaf.Restore(refDefault, statewf.PanelRestoreVersionV1, blobDefault); err != nil {
		t.Fatalf("默认 wrap 恢复失败：%v", err)
	}
	stDef := h.tabState(10)
	if stDef == nil || !stDef.Wrap {
		t.Fatalf("缺省 wrap 应为 true，got=%+v", stDef)
	}
	drainPreviewQueueUntil(t, uiQueue, func() bool { return !stDef.Loading })
	if stDef.Mode != ModeCode || stDef.Ed == nil {
		t.Fatalf("恢复后应异步加载代码预览，got mode=%v ed=%v", stDef.Mode, stDef.Ed != nil)
	}

	wrapFalse := false
	refExplicit := statewf.PanelTabRef{
		ID:    11,
		Kind:  string(state.PanelPreview),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s1"},
	}
	blobExplicit, _ := json.Marshal(previewRestoreBlobV1{
		FilePath:   mdPath,
		ScrollY:    128.5,
		ShowSource: true,
		Wrap:       &wrapFalse,
	})
	if err := leaf.Restore(refExplicit, statewf.PanelRestoreVersionV1, blobExplicit); err != nil {
		t.Fatalf("显式 wrap:false 恢复失败：%v", err)
	}
	stExp := h.tabState(11)
	if stExp == nil || stExp.Wrap || !stExp.ShowSource {
		t.Fatalf("应严格保留显式 wrap:false 与 showSource:true，got=%+v", stExp)
	}
	drainPreviewQueueUntil(t, uiQueue, func() bool { return !stExp.Loading })
	if stExp.Mode != ModeMarkdown || stExp.Ed == nil {
		t.Fatalf("恢复后应完成 Markdown 预览加载，got mode=%v", stExp.Mode)
	}

	// 3. Snapshot 往返保留 scrollY/showSource/wrap:false；内存只读文档（Path==""）返回 false。
	stExp.Ed.SetScrollY(215)
	snap, ok := leaf.Snapshot(11)
	if !ok || snap.RestoreVersion != statewf.PanelRestoreVersionV1 {
		t.Fatalf("Snapshot(11) 失败：ok=%v snap=%+v", ok, snap)
	}
	var roundtrip previewRestoreBlobV1
	if err := json.Unmarshal(snap.RestoreBlob, &roundtrip); err != nil {
		t.Fatalf("解码 Snapshot(11) 失败：%v", err)
	}
	if roundtrip.FilePath != mdPath || !roundtrip.ShowSource || roundtrip.Wrap == nil || *roundtrip.Wrap || roundtrip.ScrollY != 215 {
		t.Fatalf("Snapshot(11) 往返字段异常：%+v", roundtrip)
	}

	// Markdown 渲染态（ShowSource=false）应采集已挂载滚动容器的 ScrollState.Y。
	stExp.ShowSource = false
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPreviewPane(a, h, refExplicit)
		})
	}, 480, 200)
	tester.Frame()
	stExp.ScrollState.ScrollTo(0, 180)
	tester.Frame()
	wantScrollY := ui.Untrack(stExp.ScrollState.Y)
	if wantScrollY <= 0 {
		t.Fatalf("Markdown 渲染态应产生正向滚动偏移，got=%v", wantScrollY)
	}
	snapMD, ok := leaf.Snapshot(11)
	if !ok {
		t.Fatal("Markdown 渲染态 Snapshot 应返回 true")
	}
	var mdBlob previewRestoreBlobV1
	if err := json.Unmarshal(snapMD.RestoreBlob, &mdBlob); err != nil || mdBlob.ScrollY != wantScrollY {
		t.Fatalf("Markdown 渲染态应采集 ScrollState.Y=%v，got=%+v err=%v", wantScrollY, mdBlob, err)
	}

	// MCP 内存只读文档（Path 为空）不可持久化。
	h.setTabState(12, &TabState{DocMemoryID: "doc-mem", DocMemoryName: "sheet.xlsx", Mode: ModeDocument})
	if _, ok := leaf.Snapshot(12); ok {
		t.Fatal("MCP 内存只读文档 Snapshot 必须返回 false")
	}
	if _, ok := leaf.Snapshot(999); ok {
		t.Fatal("未知 tabID 的 Snapshot 应返回 false")
	}

	// 4. SetVisible(false) 清零图片拖拽/滑行、关闭下拉树并调用 ResetPreviewFileTree；SetVisible(true) 置可见。
	stDef.ImgView.Dragging = true
	stDef.ImgView.Gliding = true
	stDef.TreePopoverOpen = true
	leaf.SetVisible(10, true)
	if !stDef.Visible {
		t.Fatal("SetVisible(10, true) 应置 Visible=true")
	}
	leaf.SetVisible(10, false)
	if stDef.Visible || stDef.ImgView.Dragging || stDef.ImgView.Gliding || stDef.TreePopoverOpen {
		t.Fatalf("SetVisible(10, false) 应清零拖拽/滑行并关闭下拉树：%+v", stDef)
	}
	if len(resetTrees) != 1 || resetTrees[0] != stDef.TreeKey {
		t.Fatalf("SetVisible(10, false) 应调用 ResetPreviewFileTree(%q)，got=%v", stDef.TreeKey, resetTrees)
	}

	// 5. Dispose 停止加载、清理位图/SVG/PixelatedBmp/Doc/内存字节、调用文件树与插件清理且二次调用幂等。
	loadCanceled := false
	prevLoadGen := stDef.LoadGen
	stDef.LoadCancel = func() { loadCanceled = true }
	stDef.Bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8)))
	stDef.ImgView.PixelatedBmp = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8)))
	stDef.Doc = &docPreviewRuntimeState{SessionID: "s1"}
	stDef.DocMemoryBytes = []byte("mem")
	treeKey10 := stDef.TreeKey

	leaf.Dispose(10)
	if h.tabState(10) != nil {
		t.Fatal("Dispose(10) 后应从 Host.tabs 删除")
	}
	if !loadCanceled || stDef.LoadGen <= prevLoadGen {
		t.Fatalf("Dispose(10) 应取消 LoadCancel 并递增 LoadGen：canceled=%v gen=%d", loadCanceled, stDef.LoadGen)
	}
	if stDef.Bitmap != nil || stDef.ImgView.PixelatedBmp != nil || stDef.Doc != nil || stDef.DocMemoryBytes != nil || stDef.Ed != nil {
		t.Fatalf("Dispose(10) 应释放全部媒体、文档缓存与编辑器引用：%+v", stDef)
	}
	if len(disposedTrees) != 1 || disposedTrees[0] != treeKey10 {
		t.Fatalf("Dispose(10) 应调用 DisposePreviewFileTree(%q)，got=%v", treeKey10, disposedTrees)
	}
	if len(cleanedViewers) != 1 || cleanedViewers[0] != "tab-10" {
		t.Fatalf("Dispose(10) 应调用 CleanupDocumentViewer(tab-10)，got=%v", cleanedViewers)
	}
	// 二次 Dispose 幂等，不重复触发清理回调。
	leaf.Dispose(10)
	if len(disposedTrees) != 1 || len(cleanedViewers) != 1 {
		t.Fatalf("二次 Dispose 应严格幂等：disposed=%v viewers=%v", disposedTrees, cleanedViewers)
	}
}

func TestPreviewLeafReviewLifecycleAndDeliverySync(t *testing.T) {
	ws := t.TempDir()
	a := &state.App{
		Sessions: []session.Summary{{ID: "s-rev", CWD: ws}},
	}
	h := &Host{}
	leaf := NewLeaf(a, h)

	ref := statewf.PanelTabRef{
		ID:    30,
		Kind:  string(state.PanelReview),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-rev"},
	}
	blob, _ := json.Marshal(reviewRestoreBlobV1{
		Title:      "本轮交付",
		TurnKey:    "s-rev:delivery-t1-999",
		SingleFile: "pkg/a.go",
	})
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("Restore review 失败：%v", err)
	}
	rst := h.reviewState(30)
	if rst == nil || rst.CWD != ws || rst.Title != "本轮交付" || rst.SingleFile != "pkg/a.go" {
		t.Fatalf("恢复 review 状态异常（空 dir 应回退会话 CWD）：%+v", rst)
	}

	// Snapshot 往返
	snap, ok := leaf.Snapshot(30)
	if !ok || snap.Title != "本轮交付" || snap.RestoreVersion != statewf.PanelRestoreVersionV1 {
		t.Fatalf("Review Snapshot 异常：ok=%v snap=%+v", ok, snap)
	}
	var decoded reviewRestoreBlobV1
	if err := json.Unmarshal(snap.RestoreBlob, &decoded); err != nil || decoded.Dir != ws || decoded.TurnKey != "s-rev:delivery-t1-999" {
		t.Fatalf("Review Snapshot RestoreBlob 异常：%+v err=%v", decoded, err)
	}

	// SetVisible
	leaf.SetVisible(30, true)
	if !rst.Visible {
		t.Fatal("Review SetVisible(true) 未生效")
	}
	leaf.SetVisible(30, false)
	if rst.Visible {
		t.Fatal("Review SetVisible(false) 未生效")
	}

	// SyncDeliveryReviewSummary（冷恢复按前缀水合）与 SetDeliveryReviewUndoing。
	SyncDeliveryReviewSummary(h, "s-rev", "s-rev:delivery-t1-12", filechanges.Summary{
		Files: []filechanges.ChangedFile{{Path: filepath.Join(ws, "pkg/a.go"), DisplayPath: "pkg/a.go", CanUndo: true}},
	}, false)
	if rst.TurnKey != "s-rev:delivery-t1-12" || len(rst.Summary.Files) != 1 || !rst.OpenFiles[filepath.Join(ws, "pkg/a.go")] {
		t.Fatalf("SyncDeliveryReviewSummary 水合失败：%+v", rst)
	}
	SetDeliveryReviewUndoing(h, "s-rev", "s-rev:delivery-t1-12", true)
	if !rst.Undoing {
		t.Fatal("SetDeliveryReviewUndoing(true) 未生效")
	}

	// Dispose 清理 DiffStates/ImageDiffs 并幂等。
	rst.DiffStates["pkg/a.go"] = &editor.DiffState{}
	rst.ImageDiffs = map[string]*statewf.ReviewImageDiff{"logo.png": {}}
	leaf.Dispose(30)
	if !rst.disposed || h.reviewState(30) != nil || rst.DiffStates != nil || rst.ImageDiffs != nil {
		t.Fatalf("Review Dispose(30) 应置 disposed、清空 DiffStates/ImageDiffs 并移除条目：%+v", rst)
	}
	leaf.Dispose(30)

	// 在途 prepareRestoredReview 异步回写遇到已 Dispose 的 ReviewTabState 必须被拦截，不污染已销毁对象。
	dataDir := t.TempDir()
	mgr := filechanges.NewManager(dataDir)
	filePath := filepath.Join(ws, "pkg", "a.go")
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, bPtr, bStat, warn, err := mgr.CaptureBeforeToolWrite(filePath, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	afterSrc := "package pkg\nfunc Demo() {}\n"
	if err := os.WriteFile(filePath, []byte(afterSrc), 0o600); err != nil {
		rel()
		t.Fatal(err)
	}
	fcRef := mgr.RecordAfterToolWrite("s-async", ws, filePath, bPtr, bStat, afterSrc, warn)
	rel()

	uiQueue := make(chan func(), 8)
	aAsync := &state.App{
		DataDir: dataDir,
		RT:      &state.Runtime{},
		Sessions: []session.Summary{
			{ID: "s-async", CWD: ws},
		},
		Views: map[string]*state.SessionView{
			"s-async": {
				Id: "s-async",
				Messages: []*state.ChatMessage{
					{Id: 1, Seq: 0, Mine: true, Text: "edit a.go", Done: true},
					{Id: 2, Seq: 1, Done: true, ToolCalls: []*state.ToolCallEntry{{Id: "tc-1", Name: "write", Done: true, Changes: fcRef}}},
				},
			},
		},
	}
	aAsync.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	aAsync.AgentRuntime.Workflow.FileChanges = mgr
	aAsync.AgentRuntime.Workflow.EnsureInit()

	hAsync := &Host{}
	leafAsync := NewLeaf(aAsync, hAsync)
	refAsync := statewf.PanelTabRef{
		ID:    31,
		Kind:  string(state.PanelReview),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-async"},
	}
	blobAsync, _ := json.Marshal(reviewRestoreBlobV1{Dir: ws, Title: "异步恢复", TurnKey: "s-async:delivery-t1-999"})
	if err := leafAsync.Restore(refAsync, statewf.PanelRestoreVersionV1, blobAsync); err != nil {
		t.Fatalf("Restore 异步 review 失败：%v", err)
	}
	rstAsync := hAsync.reviewState(31)
	if rstAsync == nil {
		t.Fatal("应创建 tab 31 的 ReviewTabState")
	}
	// 立即 Dispose，再放行后台已排队的回写闭包。
	leafAsync.Dispose(31)
	select {
	case fn := <-uiQueue:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("等待 prepareRestoredReview 异步回调超时")
	}
	if len(rstAsync.Summary.Files) != 0 {
		t.Fatalf("已 Dispose 的 ReviewTabState 不应被在途异步恢复回调写入 Summary：%+v", rstAsync.Summary.Files)
	}
}

func TestPreviewFileTreePopoverSearchHeaderAndEscape(t *testing.T) {
	ws := t.TempDir()
	codePath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(codePath, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &state.App{
		CurrentID: "s1",
		Sessions:  []session.Summary{{ID: "s1", CWD: ws}},
	}
	curQuery := "foo"
	var queryHistory []string
	resetCalls := 0
	h := &Host{
		PreparePreviewFileTree: func(string, string, []string, string) {},
		BuildPreviewFileTree: func(keyPrefix, treeKey, openPath string, onPick func(path string)) {
			ui.Text("tree-body").Key(keyPrefix + "-stub")
		},
		PreviewFileTreeQuery: func(treeKey string) string {
			return curQuery
		},
		SetPreviewFileTreeQuery: func(treeKey, query string) {
			curQuery = query
			queryHistory = append(queryHistory, query)
		},
		ResetPreviewFileTree: func(treeKey string) {
			resetCalls++
			curQuery = ""
		},
	}
	ref := statewf.PanelTabRef{
		ID:    40,
		Kind:  string(state.PanelPreview),
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s1"},
	}
	st := &TabState{
		Owner:           ref.Owner,
		TreeKey:         previewTreeKey(40),
		Path:            codePath,
		RelPath:         "main.go",
		Mode:            ModeCode,
		Text:            "package main\n",
		TreePopoverOpen: true,
	}
	h.setTabState(40, st)

	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPreviewPane(a, h, ref)
		})
	}, 640, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if st.TreeSearchInputHandle == (ui.Element{}) {
		t.Fatal("预览顶栏快捷文件树弹层必须渲染 Header 搜索输入框并绑定 TreeSearchInputHandle")
	}

	// 1. 输入追加字符应同步写入 SetPreviewFileTreeQuery。
	tester.Type("bar")
	tester.Frame()
	if curQuery != "foobar" {
		t.Fatalf("在顶部搜索框键入后应调用 SetPreviewFileTreeQuery，got curQuery=%q history=%v", curQuery, queryHistory)
	}

	// 2. 存在筛选词时首次按 Escape 仅清空筛选词，不关闭浮层、不调用 ResetPreviewFileTree。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if curQuery != "" || !st.TreePopoverOpen || resetCalls != 0 {
		t.Fatalf("非空搜索词时按 Escape 应优先清词并保持浮层开启：query=%q open=%v resets=%d", curQuery, st.TreePopoverOpen, resetCalls)
	}

	// 3. 搜索词已空时再次按 Escape 关闭浮层并调用 ResetPreviewFileTree。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.TreePopoverOpen || resetCalls != 1 {
		t.Fatalf("搜索词为空时再按 Escape 应关闭浮层并重置文件树：open=%v resets=%d", st.TreePopoverOpen, resetCalls)
	}
}

func TestPreviewHostExportedHelpers(t *testing.T) {
	ws := t.TempDir()
	a := &state.App{
		CurrentID: "s1",
		Sessions:  []session.Summary{{ID: "s1", CWD: ws}},
	}
	var resetKeys []string
	var persisted []int
	h := &Host{
		ResetPreviewFileTree: func(treeKey string) { resetKeys = append(resetKeys, treeKey) },
		OnPersistNeeded:      func(tabID int) { persisted = append(persisted, tabID) },
	}
	p1 := filepath.Join(ws, "dir", "a.go")
	p2 := filepath.Join(ws, "dir", "sub", "b.md")
	p3 := filepath.Join(ws, "other.txt")
	h.setTabState(1, &TabState{Path: p1, TreePopoverOpen: true, ImgView: ImageViewState{Dragging: true, Gliding: true}, PdfWebViewFailed: true, DocWebViewFailed: true})
	h.setTabState(2, &TabState{Path: p2})
	h.setTabState(3, &TabState{Path: p3})
	h.setReviewState(4, &ReviewTabState{Title: "审核 1"})

	m := locales.In("zh-Hans")
	ref1 := statewf.PanelTabRef{ID: 1, Kind: string(state.PanelPreview)}
	ref4 := statewf.PanelTabRef{ID: 4, Kind: string(state.PanelReview)}
	if got := TabLabel(h, ref1, m); got != "a.go" {
		t.Fatalf("TabLabel preview = %q, want a.go", got)
	}
	if got := TabLabel(h, ref4, m); got != "审核 1" {
		t.Fatalf("TabLabel review = %q, want 审核 1", got)
	}
	if got := TabIcon(h, ref4); got != icons.FileCode {
		t.Fatalf("TabIcon review 应为 icons.FileCode")
	}
	if got := TabIcon(h, ref1); got == nil {
		t.Fatal("TabIcon preview 不应为 nil")
	}
	if got := TabTooltip(h, ref4, m); got != "审核 1" {
		t.Fatalf("TabTooltip review = %q", got)
	}

	// HasOpenTreePopover / CloseTreePopovers / ResetImageInteraction / ResetPopoutState。
	if !HasOpenTreePopover(h, 1) || HasOpenTreePopover(h, 2) {
		t.Fatal("HasOpenTreePopover 判断异常")
	}
	CloseTreePopovers(h)
	if HasOpenTreePopover(h, 1) || len(resetKeys) == 0 {
		t.Fatalf("CloseTreePopovers 应关闭弹层并触发 ResetPreviewFileTree：resetKeys=%v", resetKeys)
	}
	ResetImageInteraction(h, 1)
	if h.tabState(1).ImgView.Dragging || h.tabState(1).ImgView.Gliding {
		t.Fatal("ResetImageInteraction 应清零拖拽与滑行")
	}
	customFactoryCalled := false
	ResetPopoutState(h, 1, func(mygo.WebViewOptions) (*mygo.WebView, error) {
		customFactoryCalled = true
		return nil, nil
	})
	st1 := h.tabState(1)
	if st1.PdfWebViewFailed || st1.DocWebViewFailed || st1.NewWebView == nil {
		t.Fatalf("ResetPopoutState 应重置 WebView 失败标志并写入新工厂：%+v", st1)
	}
	_, _ = st1.NewWebView(mygo.WebViewOptions{})
	if !customFactoryCalled {
		t.Fatal("ResetPopoutState 写入的新 WebView 工厂未生效")
	}

	// UpdateTabOwner / TabIDsUnderPaths / RepathTabs。
	UpdateTabOwner(h, 1, statewf.PanelOwnerKey{WindowID: "popout:panel:1", SessionID: "s-pop"})
	if !h.tabState(1).isPopout() || h.tabState(1).Owner.SessionID != "s-pop" {
		t.Fatalf("UpdateTabOwner 未生效：%+v", h.tabState(1).Owner)
	}
	under := TabIDsUnderPaths(h, []string{filepath.Join(ws, "dir")})
	if !slices.Equal(under, []int{1, 2}) {
		t.Fatalf("TabIDsUnderPaths 应命中 [1 2]，got=%v", under)
	}
	RepathTabs(a, h, filepath.Join(ws, "dir"), filepath.Join(ws, "renamed"))
	if h.tabState(1).Path != filepath.Join(ws, "renamed", "a.go") || h.tabState(2).Path != filepath.Join(ws, "renamed", "sub", "b.md") {
		t.Fatalf("RepathTabs 应更新目录及其子树内所有预览标签路径：p1=%q p2=%q", h.tabState(1).Path, h.tabState(2).Path)
	}
	if h.tabState(3).Path != p3 || !slices.Equal(persisted, []int{1, 2}) {
		t.Fatalf("RepathTabs 不应误改无关路径并应通知持久化 [1 2]，p3=%q persisted=%v", h.tabState(3).Path, persisted)
	}

	// FocusPreviewPanel 优先调用 FocusLatestPreviewTab，失败回落 OpenFilesPanel。
	focused, openedFiles := false, false
	h.FocusLatestPreviewTab = func() bool { focused = true; return true }
	h.OpenFilesPanel = func() { openedFiles = true }
	FocusPreviewPanel(a, h)
	if !focused || openedFiles {
		t.Fatalf("FocusPreviewPanel 命中现有预览标签时不应回落打开文件树：focused=%v openedFiles=%v", focused, openedFiles)
	}
	h.FocusLatestPreviewTab = func() bool { return false }
	FocusPreviewPanel(a, h)
	if !openedFiles {
		t.Fatal("FocusPreviewPanel 无预览标签时应回落调用 OpenFilesPanel")
	}
}

func drainPreviewQueueUntil(t *testing.T, ch <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !done() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatal("等待预览异步 UI 回调超时")
		}
	}
}
