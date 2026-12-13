package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/session"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// TestSidebarExitsBreathingAndShowsDoneWhenTurnFinishesWithLingeringBgJob 端到端回归 #030：
// 主回合启动后台进程 → 主回合完成（后台进程仍在运行）→ 侧栏立即退出呼吸灯并停钟，后台会话准确呈现 Done，可见会话呈现干净完结态。
func TestSidebarExitsBreathingAndShowsDoneWhenTurnFinishesWithLingeringBgJob(t *testing.T) {
	mgr := bgjobs.NewManager(scratch.NewManager(t.TempDir()), nil, nil)
	mgr.SetSoftStopGrace(50 * time.Millisecond)
	t.Cleanup(mgr.CloseAll)

	cwd := t.TempDir()
	for _, sid := range []string{"s-bg-done", "s-visible-done"} {
		if _, err := mgr.Launch(bgjobs.LaunchRequest{
			SessionID:       sid,
			ToolCallID:      "tc-" + sid,
			Kind:            bgjobs.KindCommand,
			Command:         "sleep 30",
			CWD:             cwd,
			TopLevelDeliver: true,
			Policy:          sandbox.Policy{Mode: sandbox.ModeFullAccess, WorkspaceRoot: cwd},
		}); err != nil {
			t.Fatalf("launch bg job for %s: %v", sid, err)
		}
	}

	now := time.Now().UnixMilli()
	a := &state.App{
		SidebarOpen: true,
		CurrentID:   "s-visible-done",
		Views: map[string]*state.SessionView{
			"s-bg-done":      {Id: "s-bg-done", Cancel: func() {}},
			"s-visible-done": {Id: "s-visible-done", Cancel: func() {}},
		},
		Sessions: []session.Summary{
			{ID: "s-visible-done", Title: "当前可见会话", MessageCount: 2, CreatedAt: now - 2000, UpdatedAt: now - 1000},
			{ID: "s-bg-done", Title: "后台完成会话", MessageCount: 2, CreatedAt: now - 3000, UpdatedAt: now - 2000},
		},
		SessionList: sidebarsess.NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{BgJobs: mgr}},
	}
	sessHost := &sidebarsess.Host{
		HasAnyOverlayOpen: func() bool { return false },
		HasPendingApprovalForSession: func(sid string) bool {
			for _, pa := range a.AgentRuntime.Approvals {
				if pa != nil && pa.Req.SessionID == sid {
					return true
				}
			}
			return false
		},
	}
	h := &Host{
		Sessions:                      sessHost,
		IsSessionHighlightedInSidebar: func(sid string) bool { return sid == a.CurrentID },
	}

	// 注意此处刻意开启 Reduced=false，以真实校验运行中开钟与结束后严格停钟（NeedsFrame 归零）。
	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = false
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Box().Style(s.Width(260), s.Height(320)).Children(func() {
				BuildSidebar(a, h, 260, 1, 0)
			})
		})
	}, 280, 360)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 主回合运行中：两行均处于运行态，呼吸动画激活。
	wantRunning := locales.In("zh-Hans").SidebarStatusRunning()
	if _, ok := tester.Find(wantRunning); !ok {
		t.Fatalf("主回合运行中侧栏应呈现运行指示器 %q，AccessAll=%+v", wantRunning, tester.AccessAll())
	}

	// 2. 两个主回合同时完成，但各自后台进程仍未退出（PendingCount > 0）：
	a.Views["s-visible-done"].Cancel = nil
	a.Views["s-bg-done"].Cancel = nil
	sidebarsess.SetSessionActivity(a, "s-bg-done", state.ActivityDone)
	a.Signals.Notify(kit.DomainSidebar)
	tester.Frame()
	tester.Frame()

	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-bg-done"); st.RunningCount != 0 || st.ActiveRunCount != 0 || st.BackgroundCount != 1 || !st.HasDone || st.Mark != sidebarsess.GroupMarkDone {
		t.Fatalf("后台完成会话在遗留后台进程时必须退出 Running 并显示 GroupMarkDone，got=%+v", st)
	}
	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-visible-done"); st.RunningCount != 0 || st.ActiveRunCount != 0 || st.BackgroundCount != 1 || st.HasDone || st.Mark != sidebarsess.GroupMarkNone {
		t.Fatalf("当前可见会话完成后必须退出 Running 并回到干净就绪态，got=%+v", st)
	}
	if _, stillRunning := tester.Find(wantRunning); stillRunning {
		t.Fatalf("主回合全部结束后侧栏严禁残留任何运行中呼吸指示器")
	}

	// 验证状态优先级：PendingApproval > Running > Failed > Done > Idle。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{Req: agent.ApprovalRequest{ID: "ap-1", SessionID: "s-bg-done"}}}
	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-bg-done"); st.WaitingCount != 1 || st.Mark != sidebarsess.GroupMarkApproval {
		t.Fatalf("待审批优先级应高于 Done，got=%+v", st)
	}
	a.AgentRuntime.Approvals = nil
	sidebarsess.SetSessionActivity(a, "s-bg-done", state.ActivityFailed)
	if st := sidebarsess.SessionStatusRollup(a, sessHost, "s-bg-done"); !st.HasFailed || st.Mark != sidebarsess.GroupMarkFailed {
		t.Fatalf("失败态优先级应高于 Done 且不被后台进程遮蔽，got=%+v", st)
	}
	assertCleanRailSignals(t, tester)
}
