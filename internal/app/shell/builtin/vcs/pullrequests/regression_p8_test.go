// regression_p8_test.go 覆盖 P8-W3 拉取请求插件 MyGo 1.0 保留模式回归验证：
// page_diff 使用 kit.AcquireDiffState 零盲目克隆并在配置/主题变化时调用 kit.SyncDiffClones、
// page_list 侧栏搜索筛选保焦与 ui.For 稳定行、响应式主题/多语言热切及零 Untracked/StaticEffects/OwnedWrites。
package pullrequests

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/tokens/theme"
)

func TestPRDiffKeepsBatchedDomainVersions(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	p := New(a, nil)
	ds := &editor.DiffState{Old: editor.NewBuffer("旧行"), New: editor.NewBuffer("新行"), FitContent: true}
	canSplit := ui.NewSignal(true)
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			p.buildPRDiffFileBody(theme.Reader(), "pr-file", forge.DiffFile{Status: 'M'}, ds, canSplit.Get)
		})
	}, 900, 480)
	t.Cleanup(tester.Close)
	tester.SetLocale("en")
	tester.Frame()
	if !ds.Wrap {
		t.Fatal("初次挂载应开启换行")
	}
	c.Post(func() {
		p.diffWrap, p.diffSplit = false, true
		p.bumpPage()
		p.bumpPage()
		a.Signals.Notify(kit.DomainSettings)
	})
	tester.Frame()
	tester.Frame()
	if ds.Wrap || ds.Layout != editor.DiffSplit {
		t.Fatal("代码页与设置合批后未同步分栏和换行")
	}
	if !tester.HasText("Old text") || !tester.HasText("New text") {
		t.Fatalf("PR 切分栏后应挂载旧/新双侧编辑器，texts=%q", tester.Texts())
	}
	// 容器变窄后应响应式回切统一视图并卸载旧侧编辑器。
	canSplit.Set(false)
	tester.Frame()
	tester.Frame()
	if ds.Layout != editor.DiffUnified || tester.HasText("Old text") || !tester.HasText("New text") {
		t.Fatalf("PR 变窄后应回切统一视图并卸载旧侧编辑器，layout=%v texts=%q", ds.Layout, tester.Texts())
	}
	assertCleanPRSignals(t, tester)
}

func TestP8PRDiffUsesAcquireDiffStateZeroBlindCloneAndSyncsClones(t *testing.T) {
	a := &state.App{DataDir: t.TempDir()}
	var themeCalls atomic.Int32
	mc := &mockClient{identity: forge.Identity{Username: "reviewer"}}
	p := New(a, &Host{
		PlumeEditorTheme: func(_ theme.Palette, bg s.Color) *editor.Theme {
			themeCalls.Add(1)
			return &editor.Theme{Background: bg}
		},
	})
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return mc, nil }, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	acct, err := p.Service().VerifyAndSaveAccount(context.Background(), domain.AccountDraft{
		Platform: forge.PlatformGitHub, BaseURL: "https://github.com", Token: "pat_ok", Label: "GH",
	})
	if err != nil {
		t.Fatal(err)
	}
	pr := forge.PRSummary{
		AccountID: acct.ID, Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
		RepoFullName: "acme/core", Number: 88, Title: "Acquire diff state", Author: "bob",
		UpdatedAt: time.Now().UTC(), Groups: []forge.PRGroup{forge.GroupWaitingReview},
	}
	mc.prs = []forge.PRSummary{pr}
	mc.details = map[int]forge.PRDetail{
		88: {
			Summary: pr,
			Body:    "Diff body",
			Diff: forge.PRDiff{
				TotalFiles: 1,
				Files: []forge.DiffFile{{
					Path: "pkg/sync.go", Status: 'M', Added: 2, Removed: 1,
					Patch: "@@ -1 +1,2 @@\n-old\n+new1\n+new2",
				}},
			},
		},
	}
	p.Service().RefreshAll(context.Background())
	p.detailTab = "code"

	palLight := theme.Compute(false, theme.AccentBlue, 0.5)
	palLight.Reduced = true
	palDark := theme.Compute(true, theme.AccentBlue, 0.5)
	palDark.Reduced = true
	palDark.Epoch = 1
	palSig := ui.NewSignal(palLight)
	msg := locales.In("zh-Hans")

	var secondPaneClone *editor.DiffState
	mountSecond := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		p.BuildRailPage(msg, domain.RailPageID, 960, 720)
		// 模拟并发第二窗格也挂载同一份 src DiffState，验证主窗格已通过 AcquireDiffState 注册为主持有者。
		ui.Show(mountSecond.Get, func() {
			fk := diffFileKey(pr.Key(), "pkg/sync.go")
			if src := p.diffStates[fk]; src != nil {
				secondPaneClone = kit.AcquireDiffState("second-concurrent-pane", src)
			}
		})
	}, 960, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	fk := diffFileKey(pr.Key(), "pkg/sync.go")
	srcDS := p.diffStates[fk]
	if srcDS == nil {
		t.Fatal("代码 Tab 应已构建 DiffState")
	}

	// 1. 挂载第二并发窗格：由于主窗格已用 AcquireDiffState 零克隆持有 srcDS，第二窗格必获隔离副本 (!= srcDS)。
	mountSecond.Set(true)
	tester.Frame()
	if secondPaneClone == nil || secondPaneClone == srcDS {
		t.Fatalf("主窗格应通过 kit.AcquireDiffState 持有 srcDS，并发第二窗格应获得独立克隆，got second=%p src=%p", secondPaneClone, srcDS)
	}

	// 2. 切换软换行并热切深色主题：原 srcDS 与并发副本均应通过 SyncDiffClones 同步更新，且不重建页面。
	beforeCalls := themeCalls.Load()
	p.diffWrap = false
	p.bumpPage()
	palSig.Set(palDark)
	tester.Frame()
	if srcDS.Wrap != false || secondPaneClone.Wrap != false {
		t.Fatalf("切换换行后应经 SyncDiffClones 同步至全部副本：src.Wrap=%v clone.Wrap=%v", srcDS.Wrap, secondPaneClone.Wrap)
	}
	if themeCalls.Load() <= beforeCalls {
		t.Fatalf("切换深色主题应触发 DiffView 主题重算，before=%d after=%d", beforeCalls, themeCalls.Load())
	}
	if secondPaneClone.Theme == nil || secondPaneClone.Theme.Background != palDark.CodeBg {
		t.Fatalf("深色主题应经 SyncDiffClones 同步到并发副本，got=%+v wantBg=%+v", secondPaneClone.Theme, palDark.CodeBg)
	}
	assertCleanPRSignals(t, tester)
}

func TestP8PRSidebarFilterPreservesSearchFocusAndReactiveLocale(t *testing.T) {
	a := &state.App{DataDir: t.TempDir()}
	mc := &mockClient{identity: forge.Identity{Username: "reviewer"}}
	p := New(a, nil)
	p.SetTestOverrides(func(forge.ClientOptions) (forge.Client, error) { return mc, nil }, nil, time.Now)
	if err := p.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	defer func() { _ = p.Deactivate(context.Background()) }()

	acct, err := p.Service().VerifyAndSaveAccount(context.Background(), domain.AccountDraft{
		Platform: forge.PlatformGitHub, BaseURL: "https://github.com", Token: "pat_ok", Label: "GH",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	mc.prs = []forge.PRSummary{
		{
			AccountID: acct.ID, Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
			RepoFullName: "acme/core", Number: 10, Title: "Fix deadlock", Author: "bob",
			UpdatedAt: now, Groups: []forge.PRGroup{forge.GroupWaitingReview},
		},
		{
			AccountID: acct.ID, Platform: forge.PlatformGitHub, BaseURL: "https://github.com",
			RepoFullName: "acme/web", Number: 11, Title: "Add sidebar", Author: "reviewer",
			UpdatedAt: now.Add(-time.Minute), Groups: []forge.PRGroup{forge.GroupAuthored},
		},
	}
	p.Service().RefreshAll(context.Background())

	palLight := theme.Compute(false, theme.AccentBlue, 0.5)
	palLight.Reduced = true
	palDark := theme.Compute(true, theme.AccentBlue, 0.5)
	palDark.Reduced = true
	palSig := ui.NewSignal(palLight)
	msg := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		p.BuildRailPageSidebar(msg, stateplugins.PageSidebarReq{
			PageID: domain.RailPageID, Width: 248, StickyBg: palLight.WindowBg, ReducedMotion: true,
		})
	}, 248, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if !p.searchEl.Valid() {
		t.Fatal("侧栏搜索输入框未挂载")
	}
	searchBefore := p.searchEl

	// 1. 聚焦搜索框并连续键入过滤关键字：搜索框元素身份不变、持续保焦，列表精准过滤。
	p.searchEl.Focus()
	tester.Frame()
	tester.Type("dead")
	tester.Frame()
	if p.searchEl != searchBefore {
		t.Fatal("搜索筛选期间侧栏搜索输入框被重建")
	}
	if !p.searchEl.Focused() {
		t.Fatal("搜索筛选期间侧栏搜索输入框丢失焦点")
	}
	if !tester.HasText("Fix deadlock") || tester.HasText("Add sidebar") {
		t.Fatalf("搜索 dead 后列表过滤结果异常，texts=%q", tester.Texts())
	}

	// 2. 清空搜索、热切主题与英文语言：搜索框仍为同一元素，分组标题实时切换为英文。
	p.setFilterQuery("")
	palSig.Set(palDark)
	tester.SetLocale("en")
	tester.Frame()
	if p.searchEl != searchBefore {
		t.Fatal("清空搜索或主题/语言热切不应重建侧栏搜索框")
	}
	if !tester.HasText(locales.In("en").PrGroupWaitingReview()) {
		t.Fatalf("切至英文后分组标题应实时更新，texts=%q", tester.Texts())
	}
	assertCleanPRSignals(t, tester)
}
