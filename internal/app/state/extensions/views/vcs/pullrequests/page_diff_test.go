// page_diff_test.go 覆盖 PR「代码」Tab 的按文件懒加载、折叠文件绝不构造编辑器、
// DiffStateCache 按需取得与卸载释放、容器变窄自动回切统一视图及零盲目克隆多窗格同步。
package pullrequests

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

func TestDiffLazyLoadCollapsedNeverBuildsEditorAndCacheReleases(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts = []prWSAccountView{
		{ID: "acct-1", Platform: "github", Label: "GH", Username: "me", Enabled: true, HasToken: true},
	}
	prID := "acct-1::acme/core#99"
	pr := pluginapi.DiffWorkspaceItem{
		ID: prID, Title: "Lazy diff test", Repo: "acme/core", Number: 99, State: "open",
		Author: "bob", UpdatedAtUnix: now.Unix(), ChangedFiles: 4,
		Meta: map[string]string{"accountId": "acct-1", "platform": "github", "groups": "waiting_review"},
	}
	rpc.items = []pluginapi.DiffWorkspaceItem{pr}
	rpc.details[prID] = pluginapi.DiffWorkspaceDetailResponse{
		Item:       pr,
		TotalFiles: 4,
		Files: []pluginapi.DiffWorkspaceFile{
			{Path: "a_inline.go", Status: "modified", Added: 1, Removed: 1, Version: "v1", InlinePatch: "@@ -1 +1 @@\n-oldA\n+newA"},
			{Path: "b_remote.go", Status: "modified", Added: 1, Removed: 1, Version: "v1"},
			{Path: "c_cancel.go", Status: "modified", Added: 1, Removed: 1, Version: "v1"},
			{Path: "d_closed.go", Status: "added", Added: 2, Removed: 0, Version: "v1"},
		},
	}
	rpc.patches[prID+"\x00b_remote.go"] = pluginapi.DiffWorkspacePatchResponse{
		ItemID: prID, FilePath: "b_remote.go", Version: "v1",
		Patch: "@@ -1 +1 @@\n-oldB\n+newB",
	}
	rpc.patchDelay[prID+"\x00c_cancel.go"] = true

	cache := diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
	deps := Deps{
		NewDiffCache: func() *diffstream.DiffStateCache { return cache },
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-diff-lazy-load"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPage(rpc.view(winID, "pull-requests", "pr-page", map[string]any{
			"tab":           "code",
			"reducedMotion": true,
		}, nil), deps)
	}, 960, 720)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	// 1. 首屏所有文件均处于折叠态：严禁构造任何 DiffState，严禁发起任何 diff_workspace.patch！
	if st := cache.Stats(); st.Builds != 0 || st.Entries != 0 {
		t.Fatalf("折叠文件绝不得构造编辑器，实际 cache.Stats=%+v", st)
	}
	if len(rpc.patchCalls) != 0 {
		t.Fatalf("折叠文件绝不得拉取补丁，实际 patchCalls=%v", rpc.patchCalls)
	}

	// 2. 展开内联补丁文件 a_inline.go：命中 InlinePatch 构建 1 个 DiffState，零额外 patch RPC，并验证悬停复制文件路径。
	rowRect, ok := tt.Find("a_inline.go")
	if !ok {
		t.Fatalf("未找到文件行 a_inline.go，texts=%q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: rowRect.X + 12, Y: rowRect.Y + rowRect.H/2})
	prPageTestStepFrames(tt, 2)
	if err := tt.Click(locales.In("zh-Hans").GitDiffCopyPath()); err != nil {
		t.Fatalf("悬停文件行后点击复制路径按钮失败: %v", err)
	}
	prPageTestStepFrames(tt, 1)
	if got := tt.Clipboard(); got != "a_inline.go" {
		t.Fatalf("点击复制路径按钮应写入完整文件路径，got=%q", got)
	}

	if err := tt.Click("a_inline.go"); err != nil {
		t.Fatalf("展开 a_inline.go 失败: %v", err)
	}
	prPageTestStepFrames(tt, 3)
	if st := cache.Stats(); st.Builds != 1 || st.Entries != 1 {
		t.Fatalf("仅展开 a_inline.go 后应恰好构建 1 个 DiffState，got=%+v", st)
	}
	if len(rpc.patchCalls) != 0 {
		t.Fatalf("内联补丁文件不应发起 patch RPC，got=%v", rpc.patchCalls)
	}

	// 3. 展开远端按需补丁文件 b_remote.go：仅针对该文件发 1 次 diff_workspace.patch 并构建第 2 个 DiffState。
	if err := tt.Click("b_remote.go"); err != nil {
		t.Fatalf("展开 b_remote.go 失败: %v", err)
	}
	prPageTestStepFrames(tt, 3)
	if len(rpc.patchCalls) != 1 || rpc.patchCalls[0] != prID+"\x00b_remote.go" {
		t.Fatalf("应仅按需拉取 b_remote.go 补丁，got=%v", rpc.patchCalls)
	}
	if st := cache.Stats(); st.Builds != 2 || st.Entries != 2 {
		t.Fatalf("展开 b_remote.go 后应有 2 个缓存 DiffState，got=%+v", st)
	}

	// 4. 展开 c_cancel.go（飞行中挂起），在补丁返回前折叠它：补丁到达后因文件已折叠绝不构造编辑器！
	if err := tt.Click("c_cancel.go"); err != nil {
		t.Fatalf("展开 c_cancel.go 失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if err := tt.Click("c_cancel.go"); err != nil {
		t.Fatalf("折叠 c_cancel.go 失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)

	pendingDone := rpc.pendingPatches[prID+"\x00c_cancel.go"]
	if pendingDone == nil {
		t.Fatal("期望 c_cancel.go 的 patch RPC 正在飞行中")
	}
	cRaw, _ := json.Marshal(pluginapi.DiffWorkspacePatchResponse{
		ItemID: prID, FilePath: "c_cancel.go", Version: "v1",
		Patch: "@@ -1 +1 @@\n-oldC\n+newC",
	})
	pendingDone(cRaw, nil)
	prPageTestStepFrames(tt, 2)
	if st := cache.Stats(); st.Builds != 2 {
		t.Fatalf("已折叠文件的迟到补丁绝不得构造 DiffState，got Builds=%d", st.Builds)
	}
	prPageTestAssertCleanSignals(t, tt)

	// 5. 卸载页面后 DiffStateCache 必须自动清空释放全部缓存条目。
	tt.Close()
	if st := cache.Stats(); st.Entries != 0 || st.Bytes != 0 {
		t.Fatalf("页面卸载后 DiffStateCache 应清空释放，got=%+v", st)
	}
}

func TestDiffKeepsBatchedLayoutAndNarrowFallback(t *testing.T) {
	ws := acquirePRWorkspace("win-diff-layout-narrow", "")
	t.Cleanup(func() { releasePRWorkspace(ws) })

	ds := &editor.DiffState{
		Old:        editor.NewBuffer("旧行"),
		New:        editor.NewBuffer("新行"),
		FitContent: true,
	}
	canSplit := ui.NewSignal(true)
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	var ctx *ui.Context
	tt := ui.NewTester(func() {
		ctx = ui.Current()
		theme.Bind(palSig)
		mountPRDiffEditor(theme.Reader(), ctx, ws, Deps{}, "surf-1", "fk-1", "ck-1", 'M', ds, canSplit.Get)
	}, 900, 480)
	t.Cleanup(tt.Close)
	tt.SetLocale("en")
	tt.Frame()

	if !ds.Wrap {
		t.Fatal("初次挂载应开启自动换行")
	}
	ctx.Post(func() {
		ws.diffWrap = false
		ws.diffSplit = true
		ws.bump()
		ws.bump()
	})
	tt.Frame()
	tt.Frame()
	if ds.Wrap || ds.Layout != editor.DiffSplit {
		t.Fatalf("合批更新后应同步关闭换行并切入分栏模式，wrap=%v layout=%v", ds.Wrap, ds.Layout)
	}
	if !tt.HasText("Old text") || !tt.HasText("New text") {
		t.Fatalf("PR 切分栏后应挂载旧/新双侧编辑器，texts=%q", tt.Texts())
	}

	// 容器变窄后应响应式回切统一视图并卸载旧侧编辑器。
	canSplit.Set(false)
	tt.Frame()
	tt.Frame()
	if ds.Layout != editor.DiffUnified || tt.HasText("Old text") || !tt.HasText("New text") {
		t.Fatalf("容器变窄后应回切统一视图并卸载旧侧编辑器，layout=%v texts=%q", ds.Layout, tt.Texts())
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestDiffAcquireZeroBlindCloneAndSyncsClones(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts = []prWSAccountView{
		{ID: "acct-1", Platform: "github", Label: "GH", Username: "reviewer", Enabled: true, HasToken: true},
	}
	prID := "acct-1::acme/core#88"
	pr := pluginapi.DiffWorkspaceItem{
		ID: prID, Title: "Acquire diff state", Repo: "acme/core", Number: 88, State: "open",
		Author: "bob", UpdatedAtUnix: now.Unix(), ChangedFiles: 1,
		Meta: map[string]string{"accountId": "acct-1", "platform": "github", "groups": "waiting_review"},
	}
	rpc.items = []pluginapi.DiffWorkspaceItem{pr}
	rpc.details[prID] = pluginapi.DiffWorkspaceDetailResponse{
		Item:       pr,
		TotalFiles: 1,
		Files: []pluginapi.DiffWorkspaceFile{
			{
				Path:        "pkg/sync.go",
				Status:      "modified",
				Added:       2,
				Removed:     1,
				Version:     "sha-88",
				InlinePatch: "@@ -1 +1,2 @@\n-old\n+new1\n+new2",
			},
		},
	}

	cache := diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
	var themeCalls atomic.Int32
	deps := Deps{
		NewDiffCache: func() *diffstream.DiffStateCache { return cache },
		EditorTheme: func(cur theme.Palette) *editor.Theme {
			themeCalls.Add(1)
			return &editor.Theme{Background: cur.CodeBg}
		},
	}

	palLight := theme.Compute(false, theme.AccentBlue, 0.5)
	palLight.Reduced = true
	palDark := theme.Compute(true, theme.AccentBlue, 0.5)
	palDark.Reduced = true
	palDark.Epoch = 1
	palSig := ui.NewSignal(palLight)

	winID := "win-diff-acquire-sync"
	var secondPaneClone *editor.DiffState
	mountSecond := ui.NewSignal(false)

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPage(rpc.view(winID, "pull-requests", "pr-page", map[string]any{
			"tab":           "code",
			"reducedMotion": true,
		}, nil), deps)
		ui.Show(mountSecond.Get, func() {
			ws := prWorkspaces[winID]
			ck := ws.fileCacheKey(prID, "pkg/sync.go")
			if src, ok := cache.Get(ck, "sha-88"); ok && src != nil {
				secondPaneClone = ws.acquireDiffState("second-concurrent-pane", ck, src)
			}
		})
	}, 960, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	// 点击展开文件触发惰性构建。
	if err := tt.Click("sync.go"); err != nil {
		t.Fatalf("展开 pkg/sync.go 失败: %v", err)
	}
	prPageTestStepFrames(tt, 3)

	ws := prWorkspaces[winID]
	ck := ws.fileCacheKey(prID, "pkg/sync.go")
	srcDS, ok := cache.Get(ck, "sha-88")
	if !ok || srcDS == nil {
		t.Fatal("展开文件后 DiffStateCache 应已构建 DiffState")
	}

	// 1. 挂载第二并发窗格：主窗格零克隆持有 srcDS，第二窗格获得独立隔离副本 (!= srcDS)。
	mountSecond.Set(true)
	prPageTestStepFrames(tt, 2)
	if secondPaneClone == nil || secondPaneClone == srcDS {
		t.Fatalf("并发第二窗格应获得独立副本，got second=%p src=%p", secondPaneClone, srcDS)
	}

	// 2. 切换软换行并热切深色主题：原 srcDS 与并发副本同步更新，且不重建页面。
	beforeCalls := themeCalls.Load()
	ws.diffWrap = false
	ws.bump()
	palSig.Set(palDark)
	prPageTestStepFrames(tt, 3)

	if srcDS.Wrap != false || secondPaneClone.Wrap != false {
		t.Fatalf("切换换行后应同步至全部副本：src.Wrap=%v clone.Wrap=%v", srcDS.Wrap, secondPaneClone.Wrap)
	}
	if themeCalls.Load() <= beforeCalls {
		t.Fatalf("热切深色主题应触发 EditorTheme 重算，before=%d after=%d", beforeCalls, themeCalls.Load())
	}
	if secondPaneClone.Theme == nil || secondPaneClone.Theme.Background != palDark.CodeBg {
		t.Fatalf("深色主题应同步至并发副本，got=%+v wantBg=%+v", secondPaneClone.Theme, palDark.CodeBg)
	}
	prPageTestAssertCleanSignals(t, tt)
}
