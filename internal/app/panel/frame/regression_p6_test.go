// regression_p6_test.go 回归测试 Phase P6 面板框架改造：诊断浮层零预拉取与切会话实时切换、PanelResizer 切会话写入新会话槽位且单点落盘。
package frame

import (
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/runtime/bgjobs"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func assertP6ReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图/绑定内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestFrameP6DiagnosticsSessionSwitchAndNoPrefetchWhenClosed(t *testing.T) {
	dir := t.TempDir()
	diagStore, err := corediag.Open(filepath.Join(dir, "diag.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer diagStore.Close()
	diagStore.RecordObservation(corediag.Observation{
		SessionID: "sess-A", At: 1000, Source: corediag.SourceLifecycle,
		Status: corediag.StatusDone, Summary: "AlphaTrace",
	})
	diagStore.RecordObservation(corediag.Observation{
		SessionID: "sess-B", At: 2000, Source: corediag.SourceLifecycle,
		Status: corediag.StatusDone, Summary: "BetaTrace",
	})

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	uiQueue := make(chan func(), 16)
	rt.BindDispatch(func(fn func()) { uiQueue <- fn })
	rt.Data.Diagnostics = diagStore
	rt.Ext.BgJobs = bgjobs.NewManager(nil, nil, nil)
	rt.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "tk-a", ParentID: "sess-A", ChildID: "c-a", Title: "TaskAlpha", Status: delivery.ChildTaskRunning,
	})
	rt.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "tk-b", ParentID: "sess-B", ChildID: "c-b", Title: "TaskBeta", Status: delivery.ChildTaskRunning,
	})

	a := &state.App{
		RT:        rt,
		CurrentID: "sess-A",
		Sessions: []session.Summary{
			{ID: "sess-A", Title: "会话A"},
			{ID: "sess-B", Title: "会话B"},
		},
		Views: map[string]*state.SessionView{},
	}
	h := &Host{
		SessionTitleByID: func(id string) string {
			for _, s := range a.Sessions {
				if s.ID == id {
					return s.Title
				}
			}
			return ""
		},
	}
	ctrl := NewController(a, h)

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildDiagnosticsOverlays(a, h)
	}, 900, 640, ui.TesterOptions{ReduceMotion: true})
	tt.Frame()

	// 1. 诊断浮层未打开时绝不预拉取 Trace DB。
	if len(a.AgentRuntime.TracePanel.Cache) != 0 {
		t.Fatalf("关闭态诊断浮层不应预拉取轨迹库，cache=%+v", a.AgentRuntime.TracePanel.Cache)
	}

	// 2. tasksHost / traceHost 闭包应实时读取最新会话 ID，切会话后立即指向 sess-B。
	th := ctrl.tasksHost(true)
	trh := ctrl.traceHost(true, 0)
	select {
	case fn := <-uiQueue:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待 sess-A 轨迹异步回调超时")
	}
	if th.SessionID() != "sess-A" || trh.SessionID() != "sess-A" {
		t.Fatalf("初始诊断宿主应指向 sess-A：tasks=%q trace=%q", th.SessionID(), trh.SessionID())
	}

	// 切换到 sess-B：闭包实时返回 sess-B。
	a.CurrentID = "sess-B"
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-B"})
	a.AgentRuntime.TracePanel.ActiveSessionID = ""
	a.Signals.Notify(kit.DomainChat, kit.DomainOverlays, kit.DomainPanel)
	tt.Frame()
	if th.SessionID() != "sess-B" || trh.SessionID() != "sess-B" {
		t.Fatalf("切会话后诊断宿主闭包应实时指向 sess-B：tasks=%q trace=%q", th.SessionID(), trh.SessionID())
	}
	if trh.SessionTitle() != "会话B" {
		t.Fatalf("切会话后 Trace 标题应实时指向 会话B，got=%q", trh.SessionTitle())
	}

	palSig.Set(darkPal)
	tt.Frame()
	assertP6ReactiveClean(t, tt)
}

func TestFrameP6PanelResizerSwitchesSessionSlotAndNoPanelRectWrite(t *testing.T) {
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-A",
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"sess-A": {Open: true, Width: 360, Tabs: []state.SavedPanelTab{{Kind: string(state.PanelFiles), Key: string(state.PanelFiles)}}},
				"sess-B": {Open: true, Width: 400, Tabs: []state.SavedPanelTab{{Kind: string(state.PanelFiles), Key: string(state.PanelFiles)}}},
			},
		},
	}
	h := &Host{
		SessionTitleByID: func(id string) string {
			for _, s := range a.Sessions {
				if s.ID == id {
					return s.Title
				}
			}
			return ""
		},
	}
	ctrl := NewController(a, h)
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-A"})

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]
	var widthSig *ui.Signal[float32]
	var activeSig *ui.Signal[bool]
	var resizerEl ui.Element

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		widthSig = ui.NewSignal(float32(400))
		activeSig = ui.NewSignal(false)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Height(s.Fill))
			BuildPanel(a, h, 400, 1, 0, false, false, 0)
		})
		resizerEl = BuildPanelResizer(a, h, 1000, 0, 400, 280, 680, 1, 0, 0, widthSig, activeSig)
	}, 1000, 600, ui.TesterOptions{ReduceMotion: true})
	tt.Frame()

	// 1. 在不重建 BuildPanelResizer 的前提下切换会话到 sess-B 并拖拽分隔条。
	a.CurrentID = "sess-B"
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-B"})
	a.Signals.Notify(kit.DomainChat, kit.DomainLayout)
	tt.Frame()

	rb := resizerEl.Bounds()
	if rb.W <= 0 || rb.H <= 0 {
		t.Fatalf("PanelResizer 应完成布局，got=%+v", rb)
	}
	start := ui.Point{X: rb.X + rb.W/2, Y: rb.Y + rb.H/2}
	end := ui.Point{X: start.X - 80, Y: start.Y}
	tt.MoveTo(start)
	tt.Press(start, 0)
	tt.MoveTo(end)
	tt.Release(end)
	tt.Frame()

	slotA := ctrl.LayoutSnapshot("sess-A")
	slotB := ctrl.LayoutSnapshot("sess-B")
	if slotA.Width != 360 {
		t.Fatalf("切会话后拖拽分隔条不得篡改旧会话 sess-A 槽位宽度：want=360 got=%v", slotA.Width)
	}
	if slotB.Width <= 400 {
		t.Fatalf("切会话后拖拽分隔条应更新新会话 sess-B 槽位宽度：got=%v", slotB.Width)
	}
	if savedB := a.Prefs.PanelSessions["sess-B"]; savedB.Width != slotB.Width {
		t.Fatalf("松手提交后应将 sess-B 新宽度落盘到 Prefs.PanelSessions：want=%v got=%v", slotB.Width, savedB.Width)
	}

	assertP6ReactiveClean(t, tt)
}
