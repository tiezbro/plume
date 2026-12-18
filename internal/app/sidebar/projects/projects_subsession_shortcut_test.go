package projects

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func assertCleanProjectSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestMoveSessionToProjectRejectsWhenHiddenSubsessionRunning(t *testing.T) {
	now := time.Now().UnixMilli()
	a := &state.App{
		Projects: []project.Project{
			{ID: "p1", Name: "项目甲", Path: "/tmp/p1"},
			{ID: "p2", Name: "项目乙", Path: "/tmp/p2"},
		},
		Views: map[string]*state.SessionView{
			"sub-run": {Id: "sub-run", Cancel: func() {}},
		},
		Sessions: []session.Summary{
			{ID: "parent-1", Title: "主会话", ProjectID: "p1", CWD: "/tmp/p1", CreatedAt: now - 2000, UpdatedAt: now - 2000},
			{ID: "sub-run", Title: "隐藏子智能体", ParentSessionID: "parent-1", Owner: "plume.subagents", CreatedAt: now - 1000, UpdatedAt: now - 1000},
		},
	}

	// 1. 主会话空闲，但隐藏子会话正在运行：应拒绝移动并弹错误提示。
	MoveSessionToProject(a, nil, "parent-1", "p2")
	if a.Sessions[0].ProjectID != "p1" {
		t.Fatalf("存在运行中隐藏子会话时应拒绝移动项目，实际 ProjectID=%q", a.Sessions[0].ProjectID)
	}
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" {
		t.Fatalf("拒绝移动应推送错误提示 Toast，got=%+v", a.PendingToasts)
	}

	// 2. 隐藏子会话结束后，允许移动并更新 ProjectID 与 CWD。
	delete(a.Views, "sub-run")
	a.PendingToasts = nil
	MoveSessionToProject(a, nil, "parent-1", "p2")
	if a.Sessions[0].ProjectID != "p2" || a.Sessions[0].CWD != "/tmp/p2" {
		t.Fatalf("隐藏子会话结束后应成功移至项目乙：got proj=%q cwd=%q", a.Sessions[0].ProjectID, a.Sessions[0].CWD)
	}
}

func TestWorkspaceBarGitShortcutTooltipUsesR(t *testing.T) {
	a := &state.App{
		Projects:  []project.Project{{ID: "p1", Name: "Plume", Path: "/tmp/plume"}},
		CurrentID: "s1",
		Sessions:  []session.Summary{{ID: "s1", Title: "测试", ProjectID: "p1", CWD: "/tmp/plume"}},
		Workspace: state.WorkspaceUIState{
			WorkspaceCache: map[string]*state.WorkspaceCacheEntry{
				"/tmp/plume": {
					HasGit:    true,
					GitStatus: gitutil.Status{IsRepo: true, Branch: "main", Added: 3, Removed: 1, Changes: []gitutil.FileChange{{Path: "a.go"}, {Path: "b.go"}}},
				},
			},
		},
	}
	h := &Host{OpenGitPanel: func(string) {}}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(600), s.Height(60)).Children(func() {
			BuildComposerWorkspaceBar(a, h)
		})
	}, 640, 80)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	label := locales.In("zh-Hans").WorkspaceOpenGitPanel()
	acc, ok := tester.AccessNamed(label)
	if !ok {
		t.Fatalf("工作区栏应渲染「%s」按钮，all=%+v", label, tester.AccessAll())
	}
	wantKey := kit.ShiftShortcutLabel("R")
	if !strings.Contains(acc.Description, wantKey) {
		t.Fatalf("Git 按钮提示应更新为 %q，实际=%q", wantKey, acc.Description)
	}
	assertCleanProjectSignals(t, tester)
}

func TestSidebarProjectGroupDragReorderAndZeroPxClickCleanup(t *testing.T) {
	a := &state.App{
		Projects: []project.Project{
			{ID: "p1", Name: "项目一", Path: "/tmp/p1"},
			{ID: "p2", Name: "项目二", Path: "/tmp/p2"},
		},
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	now := time.Now()

	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			_ = a.Signals.Watch(kit.DomainSidebar)
			ui.Column().Style(s.Width(240)).Children(func() {
				for idx, proj := range a.Projects {
					BuildSidebarProjectGroup(a, nil, "test-", idx, proj, nil, nil, nil, now, ProjectStickyHooks{})
				}
			})
		})
		BuildSidebarCarriedPill(a)
	}, 320, 200)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	r1, ok1 := tester.Find(locales.In("zh-Hans").SidebarProjectLabel("项目一"))
	r2, ok2 := tester.Find(locales.In("zh-Hans").SidebarProjectLabel("项目二"))
	if !ok1 || !ok2 {
		t.Fatalf("未找到项目分组头：ok=%v/%v", ok1, ok2)
	}

	// 1. 0px 原地单击应折叠项目且 ProjDrag 清零，不误抑点击。
	tester.ClickAt(r1.Center())
	tester.Frame()
	if a.SessionList.ProjDrag.Active || a.SessionList.ProjDrag.Started {
		t.Fatalf("0px 单击后 ProjDrag 必须彻底清零：%+v", a.SessionList.ProjDrag)
	}

	// 2. 向下拖过第二项中线并松手应完成项目重排并清态。
	tester.Drag(r1.Center(), ui.Point{X: r2.Center().X, Y: r2.Y + r2.H - 2})
	tester.Frame()
	if a.Projects[0].ID != "p2" || a.Projects[1].ID != "p1" {
		t.Fatalf("项目拖拽重排顺序不符：got=[%s, %s]", a.Projects[0].ID, a.Projects[1].ID)
	}
	if a.SessionList.ProjDrag.Active || a.SessionList.ProjDrag.Started {
		t.Fatalf("拖拽松手后 ProjDrag 必须彻底清零：%+v", a.SessionList.ProjDrag)
	}
	assertCleanProjectSignals(t, tester)
}
