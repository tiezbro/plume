package projects

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestP5ProjectDragUsesLiveBoundsAndDragYWithoutOverlayStorm(t *testing.T) {
	a := &state.App{
		Projects: []project.Project{
			{ID: "p1", Name: "项目一", Path: "/tmp/p1"},
			{ID: "p2", Name: "项目二", Path: "/tmp/p2"},
		},
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	now := time.Now()
	overlayNotifies := 0

	tester := ui.NewTester(func() {
		firstOv := true
		ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainOverlays) }, func(_, _ uint64) {
			if firstOv {
				firstOv = false
				return
			}
			overlayNotifies++
		})
		ui.DynamicOn(func() int {
			_ = a.Signals.Watch(kit.DomainSidebar)
			return len(a.Projects)
		}, func(_ int) {
			ui.Column().Style(s.Width(240)).Children(func() {
				for idx, proj := range a.Projects {
					BuildSidebarProjectGroup(a, nil, "p5-", idx, proj, nil, nil, nil, now, ProjectStickyHooks{})
				}
			})
		})
		BuildSidebarCarriedPill(a)
	}, 320, 220)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	if !a.SessionList.ProjEls["p1"].Valid() || !a.SessionList.ProjEls["p2"].Valid() {
		t.Fatalf("项目分组挂载期应登记有效 ProjEls：%+v", a.SessionList.ProjEls)
	}
	if len(a.SessionList.ProjRects) != 0 {
		t.Fatalf("不得再在 Draw 中写入 ProjRects：%+v", a.SessionList.ProjRects)
	}

	r1, ok1 := tester.Find(locales.In("zh-Hans").SidebarProjectLabel("项目一"))
	r2, ok2 := tester.Find(locales.In("zh-Hans").SidebarProjectLabel("项目二"))
	if !ok1 || !ok2 {
		t.Fatalf("未找到项目行：ok=%v/%v", ok1, ok2)
	}

	// 启动拖拽。
	startPt := r1.Center()
	tester.Press(startPt, 0)
	tester.MoveTo(ui.Point{X: startPt.X, Y: startPt.Y + 6})
	tester.Frame()
	if !a.SessionList.ProjDrag.Started || a.SessionList.ProjDrag.DragY == nil {
		t.Fatalf("项目拖拽越过阈值应启动并初始化 DragY：%+v", a.SessionList.ProjDrag)
	}
	notifiesAfterStart := overlayNotifies

	// 同槽位内多次逐像素移动：DragY 实时更新，但 DomainOverlays 不得每像素广播。
	for _, dy := range []float32{8, 10, 12} {
		y := startPt.Y + dy
		tester.MoveTo(ui.Point{X: startPt.X, Y: y})
		tester.Frame()
		if got := a.SessionList.ProjDrag.DragY.Peek(); got != y {
			t.Fatalf("ProjDrag.DragY 未跟手更新：want=%.1f got=%.1f", y, got)
		}
	}
	if overlayNotifies != notifiesAfterStart {
		t.Fatalf("同槽像素移动不得广播 DomainOverlays：before=%d after=%d", notifiesAfterStart, overlayNotifies)
	}

	// 拖过第二项中线并松手，依托 ProjEls.Bounds() 完成项目重排。
	dropPt := ui.Point{X: r2.Center().X, Y: r2.Y + r2.H - 2}
	tester.MoveTo(dropPt)
	tester.Frame()
	tester.Release(dropPt)
	tester.Frame()
	if a.Projects[0].ID != "p2" || a.Projects[1].ID != "p1" {
		t.Fatalf("基于 ProjEls.Bounds() 重排失败：got=[%s, %s]", a.Projects[0].ID, a.Projects[1].ID)
	}
	assertCleanProjectSignals(t, tester)
}

func TestP5WorkspaceBarPreservesAnchorOnComposerNotify(t *testing.T) {
	repoDir := t.TempDir()
	a := &state.App{
		Projects: []project.Project{{ID: "p1", Name: "Repo", Path: repoDir}},
		Prefs:    state.DefaultPreferences(),
	}
	a.Prefs.SelectedProjectID = "p1"
	a.Workspace.WorkspaceCache = map[string]*state.WorkspaceCacheEntry{
		repoDir: {
			HasGit:    true,
			GitStatus: gitutil.Status{IsRepo: true, Root: repoDir, Branch: "main"},
			HasCfg:    true,
		},
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(600), s.Height(60)).Children(func() {
			BuildComposerWorkspaceBar(a, &Host{})
		})
	}, 640, 80)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	beforeProj := a.Workspace.ProjectPickerHandle
	beforeBranch := a.Workspace.BranchChipHandle
	if !beforeProj.Valid() || !beforeBranch.Valid() {
		t.Fatalf("工作区条应挂载有效项目/分支锚点：proj=%v branch=%v", beforeProj.Valid(), beforeBranch.Valid())
	}

	// 模拟输入框频繁打字触发 DomainComposer：快照未变时工作区条零重建，锚点句柄保持同一实例。
	for range 5 {
		a.Signals.Notify(kit.DomainComposer)
		tester.Frame()
	}
	if a.Workspace.ProjectPickerHandle != beforeProj || a.Workspace.BranchChipHandle != beforeBranch {
		t.Fatal("无关 DomainComposer 刷新不得重建工作区条或替换锚点句柄")
	}
	assertCleanProjectSignals(t, tester)
}
