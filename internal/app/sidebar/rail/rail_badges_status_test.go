package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/session"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/locales"
)

func assertCleanRailSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected signal writes inside reactive body: %v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects without dependencies: %v", se)
	}
}

func TestSidebarStatusExcludesRunningMonitorsAndDistinguishesBackground(t *testing.T) {
	mgr := bgjobs.NewManager(scratch.NewManager(t.TempDir()), nil, nil)
	mgr.SetSoftStopGrace(50 * time.Millisecond)
	t.Cleanup(mgr.CloseAll)

	cwd := t.TempDir()
	monSnap, err := mgr.Launch(bgjobs.LaunchRequest{
		SessionID:       "s-mon",
		ToolCallID:      "call-mon",
		Kind:            bgjobs.KindMonitor,
		Command:         "sleep 30",
		CWD:             cwd,
		TopLevelDeliver: true,
		Policy:          sandbox.Policy{Mode: sandbox.ModeFullAccess, WorkspaceRoot: cwd},
	})
	if err != nil {
		t.Fatalf("launch monitor failed: %v", err)
	}
	cmdSnap, err := mgr.Launch(bgjobs.LaunchRequest{
		SessionID:       "s-bg",
		ToolCallID:      "call-bg",
		Kind:            bgjobs.KindCommand,
		Command:         "sleep 30",
		CWD:             cwd,
		TopLevelDeliver: true,
		Policy:          sandbox.Policy{Mode: sandbox.ModeFullAccess, WorkspaceRoot: cwd},
	})
	if err != nil {
		t.Fatalf("launch command failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mgr.Kill(monSnap.ID, true)
		_ = mgr.Kill(cmdSnap.ID, true)
	})

	now := time.Now().UnixMilli()
	a := &state.App{
		SidebarOpen: true,
		Views: map[string]*state.SessionView{
			"s-active": {Id: "s-active", Cancel: func() {}},
		},
		Sessions: []session.Summary{
			{ID: "s-mon", Title: "常驻监控会话", MessageCount: 1, CreatedAt: now - 3000, UpdatedAt: now - 3000},
			{ID: "s-bg", Title: "后台命令会话", MessageCount: 1, CreatedAt: now - 2000, UpdatedAt: now - 2000},
			{ID: "s-active", Title: "主动推理会话", MessageCount: 1, CreatedAt: now - 1000, UpdatedAt: now - 1000},
		},
		SessionList: sidebarsess.NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{BgJobs: mgr}},
	}
	sessHost := &sidebarsess.Host{
		HasAnyOverlayOpen:            func() bool { return false },
		HasPendingApprovalForSession: func(string) bool { return false },
	}
	h := &Host{
		Sessions:                      sessHost,
		IsSessionHighlightedInSidebar: func(string) bool { return false },
	}

	// 1. 仅常驻 monitor 不计入 RunningCount。
	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-mon"); st.RunningCount != 0 || st.BackgroundCount != 0 {
		t.Fatalf("常驻 RunningMonitorsCount 不应计入运行中状态点：got=%+v", st)
	}
	// 2. 遗留后台命令仅统计 BackgroundCount，绝不触发 RunningCount / 呼吸灯 Loading（#030 解耦）。
	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-bg"); st.RunningCount != 0 || st.ActiveRunCount != 0 || st.BackgroundCount != 1 || st.Mark != sidebarsess.GroupMarkNone {
		t.Fatalf("仅有后台命令且主回合未推演时应仅记录 BackgroundCount=1 且不进入 Running：got=%+v", st)
	}
	// 3. 直接推理轮次命中 ActiveRunCount 与 RunningCount。
	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-active"); st.RunningCount != 1 || st.ActiveRunCount != 1 || st.Mark != sidebarsess.GroupMarkRunning {
		t.Fatalf("主动推理会话应命中 ActiveRunCount=1 与 GroupMarkRunning：got=%+v", st)
	}

	// 4. 验证侧栏状态点悬停：仅有后台命令不弹出运行中提示，主动推理会话弹出「正在执行」。
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(260), s.Height(320)).Children(func() {
			BuildSidebar(a, h, 260, 1, 0)
		})
	}, 280, 360)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	bgRow, ok := tester.Find("后台命令会话")
	if !ok {
		t.Fatal("侧栏应渲染「后台命令会话」行")
	}
	wantRun := locales.In("zh-Hans").SidebarStatusRunning()
	countRunningLabels := func() int {
		n := 0
		for _, txt := range tester.Texts() {
			if txt == wantRun {
				n++
			}
		}
		return n
	}
	if got := countRunningLabels(); got != 1 {
		t.Fatalf("仅主动推理会话应有运行指示器（期望 1 个，后台命令与常驻监控会话均不应有），got=%d", got)
	}
	tester.MoveTo(ui.Point{X: bgRow.X + 16, Y: bgRow.Y + bgRow.H/2})
	tester.Advance(700 * time.Millisecond)
	tester.Frame()
	if tester.HasText("等待后台任务") {
		t.Fatalf("仅有后台进程的已完结会话不应弹出「等待后台任务」呼吸提示，texts=%q", tester.Texts())
	}

	actRow, ok := tester.Find("主动推理会话")
	if !ok {
		t.Fatal("侧栏应渲染「主动推理会话」行")
	}
	tester.MoveTo(ui.Point{X: actRow.X + 16, Y: actRow.Y + actRow.H/2})
	tester.Advance(700 * time.Millisecond)
	tester.Frame()
	if !tester.HasText(wantRun) {
		t.Fatalf("悬停主动推理会话状态点应弹出「%s」提示，texts=%q", wantRun, tester.Texts())
	}
	assertCleanRailSignals(t, tester)
}

func TestStandaloneTopToolbarKeepsNavAndPageToolbarSlot(t *testing.T) {
	var stepped []int
	a := &state.App{
		SidebarOpen: true,
		History:     []string{"", "s1"},
		HistoryIdx:  1,
		Sessions:    []session.Summary{{ID: "s1", Title: "会话一", MessageCount: 1}},
	}
	a.MainWindow().ActivePluginRailPage = "scheduled"
	h := &Host{
		StepHistory:        func(delta int) { stepped = append(stepped, delta) },
		ToggleSidebarClean: func() {},
	}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(420), s.Height(60)).Children(func() {
			BuildTopToolbarForPage(a, h, 12, 40, false, func() {
				ui.Text("PAGE-TOOLBAR-SLOT").Style(s.FontSize(12), s.TextColor(p.Ink))
			})
		})
	}, 440, 80)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	m := locales.In("zh-Hans")
	if _, ok := tester.Find(m.ToolbarBack()); !ok {
		t.Fatal("独立页应保留后退按钮")
	}
	if _, ok := tester.Find(m.ToolbarForward()); !ok {
		t.Fatal("独立页应保留前进按钮")
	}
	if _, ok := tester.Find(m.RailSearch()); !ok {
		t.Fatal("独立页应保留顶栏搜索按钮")
	}
	if _, ok := tester.Find(m.ToolbarCollapseSidebar(kit.ShortcutLabel("B"))); ok {
		t.Fatal("独立页应隐藏切换侧栏按钮")
	}
	if !tester.HasText("PAGE-TOOLBAR-SLOT") {
		t.Fatalf("独立页顶栏应渲染 PageToolbar 扩展槽，texts=%q", tester.Texts())
	}
	if err := tester.Click(m.ToolbarBack()); err != nil {
		t.Fatalf("点击后退按钮失败: %v", err)
	}
	if a.MainWindow().ActivePluginRailPage != "" || len(stepped) != 1 || stepped[0] != -1 {
		t.Fatalf("在独立页点击后退应退出独立页并步进历史：page=%q stepped=%v", a.MainWindow().ActivePluginRailPage, stepped)
	}
	assertCleanRailSignals(t, tester)
}
